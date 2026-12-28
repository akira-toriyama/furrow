package app

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// revisitApp builds an app with a mutable clock so tests can age tasks.
func codesByID(items []RevisitItem) map[string][]string {
	m := map[string][]string{}
	for _, it := range items {
		cs := make([]string, len(it.Reasons))
		for i, r := range it.Reasons {
			cs[i] = r.Code
		}
		sort.Strings(cs)
		m[it.Task.ID] = cs
	}
	return m
}

// Three of the epic signals, and the two states that must stay QUIET.
//
// epic-all-done and epic-stuck are mutually exclusive by construction (all-done
// short-circuits). epic-stale is orthogonal and rides along: an ACTIVE epic can be
// both blocked and forgotten, and that is worth saying twice.
func TestRevisitEpicSignals(t *testing.T) {
	a, clk := revisitApp()
	mk := func(title string, o AddOpts) string {
		task, err := a.Add(title, o)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	allDone := mustEpic(t, a, "epic all done", EpicAddOpts{})
	mk("done member", AddOpts{Epic: allDone, Lane: "done"})
	stuck := mustEpic(t, a, "epic stuck", EpicAddOpts{})
	mk("backlog member", AddOpts{Epic: stuck, Lane: "backlog"}) // open, but backlog is not a next lane
	mustActivate(t, a, stuck)
	parked := mustEpic(t, a, "epic parked", EpicAddOpts{})
	mk("backlog member", AddOpts{Epic: parked, Lane: "backlog"})
	empty := mustEpic(t, a, "epic empty", EpicAddOpts{})

	sum, err := a.RevisitSummary(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	has := func(ids []string, id string) bool {
		for _, x := range ids {
			if x == id {
				return true
			}
		}
		return false
	}
	if !has(sum.EpicAllDone, allDone) || has(sum.EpicStuck, allDone) {
		t.Errorf("all-done epic: want epic-all-done only; done=%v stuck=%v", sum.EpicAllDone, sum.EpicStuck)
	}
	if !has(sum.EpicStuck, stuck) || has(sum.EpicAllDone, stuck) {
		t.Errorf("stuck epic: want epic-stuck only; done=%v stuck=%v", sum.EpicAllDone, sum.EpicStuck)
	}
	if has(sum.EpicAllDone, parked) || has(sum.EpicStuck, parked) {
		t.Errorf("an epic next does not read must get NEITHER signal — it is waiting its turn; done=%v stuck=%v", sum.EpicAllDone, sum.EpicStuck)
	}
	if has(sum.EpicAllDone, empty) || has(sum.EpicStuck, empty) {
		t.Error("an empty epic (zero members) must get NEITHER signal — declaring it first is legitimate")
	}

	// epic-stale fires only for the ACTIVE epic: a parked epic is SUPPOSED to sit
	// untouched, so flagging it would make the signal meaningless.
	active := mustEpic(t, a, "the active epic", EpicAddOpts{})
	mk("live member", AddOpts{Epic: active, Lane: "ready"})
	mustActivate(t, a, active)
	// A standing epic taken up for work is in the active lane, and is read the
	// same way; one left in the standing lane is not.
	standingActive := mustEpic(t, a, "a standing epic, active", EpicAddOpts{})
	setStanding(t, a, standingActive)
	mustActivate(t, a, standingActive)
	standingParked := mustEpic(t, a, "a standing epic, not active", EpicAddOpts{})
	setStanding(t, a, standingParked)
	clk.t = clk.t.AddDate(0, 0, 60)

	sum, err = a.RevisitSummary(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !has(sum.EpicStale, active) {
		t.Errorf("an active epic untouched for 60d must be epic-stale; got %v", sum.EpicStale)
	}
	if has(sum.EpicStale, parked) {
		t.Errorf("a NON-active epic must never be epic-stale (parked is not forgotten); got %v", sum.EpicStale)
	}
	if !has(sum.EpicStale, standingActive) || has(sum.EpicStale, standingParked) {
		t.Errorf("a standing epic is epic-stale once it is in the active lane and untouched, and only then; got %v", sum.EpicStale)
	}
}

// epic-all-done means every member is in the done lane, and epic-stuck means an
// epic `next` reads hands out nothing. Members parked outside the done lane are
// neither: they make an epic next reads stuck, and leave any other epic quiet.
func TestRevisitBoxSignalsFollowWhatNextReads(t *testing.T) {
	a := newApp()
	box := func(title string, lanes ...string) string {
		id := mustEpic(t, a, title, EpicAddOpts{})
		for _, lane := range lanes {
			mustAdd(t, a, title+" "+lane, AddOpts{Epic: id, Lane: lane})
		}
		return id
	}
	activeLeftover := box("active leftover", "done", "icebox")
	mustActivate(t, a, activeLeftover)
	parkedLeftover := box("parked leftover", "done", "icebox")
	activeQueued := box("active queued")
	queued := mustAdd(t, a, "active queued backlog", AddOpts{Epic: activeQueued, Lane: "backlog"}).ID
	mustActivate(t, a, activeQueued)
	activeDone := box("active done", "done", "done")
	mustActivate(t, a, activeDone)
	closed := box("closed", "backlog")
	mustEpicDone(t, a, closed)
	activeLive := box("active live", "ready", "icebox")
	mustActivate(t, a, activeLive)

	items, err := a.RevisitEpics(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, it := range items {
		for _, r := range it.Reasons {
			got[it.Epic.ID] += r.Code + ": " + r.Detail + "\n"
		}
	}
	want := map[string]string{
		activeLeftover: "epic-stuck: no open members, and 1 of 2 parked rather than done\n",
		activeQueued:   "epic-stuck: 1 open member but none actionable — only the lane holds " + queued + "\n",
		activeDone: "epic-all-done: all 2 members done — consider closing it (`furrow epic done " + activeDone + "`), or, if it is a permanent epic, " +
			"moving it back (`furrow epic move " + activeDone + " standing`)\n",
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: reasons = %q, want %q", id, got[id], w)
		}
	}
	for _, id := range []string{parkedLeftover, closed, activeLive} {
		if got[id] != "" {
			t.Errorf("%s must raise no epic signal, got %q", id, got[id])
		}
	}

	// The flag every read prints comes from the same definition.
	for id, wantStuck := range map[string]bool{activeLeftover: true, activeQueued: true, activeDone: false, parkedLeftover: false, activeLive: false} {
		if row := rowOf(t, a, id); row.Stuck != wantStuck {
			t.Errorf("%s: epic ls stuck = %v, want %v", row.Epic.Title, row.Stuck, wantStuck)
		}
	}
	all, err := a.EpicList(EpicQueryOpts{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range all {
		if it.Epic.ID == closed && it.Stuck {
			t.Error("a closed epic is not read by next, so it must not be stuck")
		}
	}
}

// epic-stuck's detail names the open members a lane move alone would make
// actionable: every dep done, and in no next lane. A member that waits on a dep
// is not one, whatever its lane, and neither is a parked one.
func TestEpicStuckNamesTheMembersOnlyTheirLaneHolds(t *testing.T) {
	a := newApp()
	outside := mustAdd(t, a, "open task of no epic", AddOpts{Lane: "backlog"}).ID
	closedDep := mustAdd(t, a, "closed task of no epic", AddOpts{Lane: "done"}).ID
	n := 0
	add := func(epic, lane string, deps ...string) string {
		n++
		return mustAdd(t, a, fmt.Sprintf("member %d", n), AddOpts{Epic: epic, Lane: lane, Deps: deps}).ID
	}
	epic := func(title string) string {
		id := mustEpic(t, a, title, EpicAddOpts{})
		mustActivate(t, a, id)
		return id
	}

	one := epic("one held by its lane")
	depDone := add(one, "backlog", closedDep)
	add(one, "backlog", depDone)
	add(one, "ready", outside)
	add(one, "icebox")

	none := epic("every open member waits on a dep")
	add(none, "backlog", outside)
	add(none, "ready", closedDep, outside)

	three := epic("three held by their lane")
	// Canonical order is the lane order, so the inbox member leads although it
	// was added last.
	b1, b2 := add(three, "backlog"), add(three, "backlog")
	i1 := add(three, "inbox")

	many := epic("more held than the detail names")
	m := []string{add(many, "backlog"), add(many, "backlog"), add(many, "backlog")}
	add(many, "backlog")
	add(many, "backlog")

	items, err := a.RevisitEpics(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, it := range items {
		for _, r := range it.Reasons {
			got[it.Epic.ID] += r.Code + ": " + r.Detail + "\n"
		}
	}
	for id, want := range map[string]string{
		one:   "epic-stuck: 3 open members but none actionable — only the lane holds " + depDone + "\n",
		none:  "epic-stuck: 2 open members but none actionable\n",
		three: "epic-stuck: 3 open members but none actionable — only the lane holds " + i1 + ", " + b1 + ", " + b2 + "\n",
		many:  "epic-stuck: 5 open members but none actionable — only the lane holds " + strings.Join(m, ", ") + ", +2 more\n",
	} {
		if got[id] != want {
			t.Errorf("%s: reasons = %q, want %q", id, got[id], want)
		}
	}

	// The detail's claim, acted on: the named member becomes actionable and the
	// epic is no longer stuck.
	if _, err := a.Move(depDone, "ready"); err != nil {
		t.Fatal(err)
	}
	if row := rowOf(t, a, one); row.Stuck {
		t.Errorf("moving the named %s to ready must unstick %s", depDone, one)
	}
}

// The summary's stale count skips the members of an epic waiting its turn; the
// revisit read lists them all the same.
func TestRevisitSummaryStaleSkipsParkedBoxMembers(t *testing.T) {
	a, clk := revisitApp()
	member := func(title, repo string) (box, task string) {
		box = mustEpic(t, a, title, EpicAddOpts{})
		return box, mustAdd(t, a, title+" member", AddOpts{Epic: box, Lane: "backlog", Repos: []string{repo}}).ID
	}
	_, parkedTask := member("parked", "o/a")
	active, activeTask := member("active", "o/b")
	mustActivate(t, a, active)
	standing, standingTask := member("standing", "o/d")
	setStanding(t, a, standing)
	closed, closedTask := member("closed", "o/e")
	mustEpicDone(t, a, closed)
	unfiled := mustAdd(t, a, "unfiled", AddOpts{Lane: "backlog", Repos: []string{"o/f"}}).ID
	clk.t = clk.t.AddDate(0, 0, 60)

	sum, err := a.RevisitSummary(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{activeTask, standingTask, closedTask, unfiled}
	sort.Strings(want)
	got := slices.Clone(sum.Stale)
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Errorf("summary stale = %v, want %v (everything but the parked epic's %s)", got, want, parkedTask)
	}

	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if codes := codesByID(items)[parkedTask]; !slices.Contains(codes, "stale") {
		t.Errorf("revisit must still list the parked epic's member as stale, got %v", codes)
	}
	// The two counts reconcile: what the summary left out is counted, so the
	// nudge can say `N stale (M more in epics waiting their turn)`.
	inRead := 0
	for _, codes := range codesByID(items) {
		if slices.Contains(codes, "stale") {
			inRead++
		}
	}
	if sum.StaleWaiting != 1 || len(sum.Stale)+sum.StaleWaiting != inRead {
		t.Errorf("summary: %d stale + %d waiting, the revisit read lists %d stale — the three must add up", len(sum.Stale), sum.StaleWaiting, inRead)
	}
}

func TestRevisitSignalsAndExclusions(t *testing.T) {
	a, clk := revisitApp()

	// At T0: a dependency we will finish, and a stale (but estimated) task.
	dep, _ := a.Add("dep", AddOpts{Lane: "ready", Value: ptr(1), Effort: ptr(1)})
	a.Done(dep.ID) // dep -> done lane (terminal)
	stale, _ := a.Add("stale", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}})
	a.Add("parked", AddOpts{Lane: "icebox"}) // terminal; unset estimates

	clk.t = clk.t.AddDate(0, 0, 60)
	fresh, _ := a.Add("fresh-needs-est", AddOpts{Lane: "ready", Repos: []string{"o/r"}}) // value+effort unset, fresh
	user, _ := a.Add("dep-user", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}, Deps: []string{dep.ID}})

	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	got := codesByID(items)

	if want := []string{"stale"}; !slices.Equal(got[stale.ID], want) {
		t.Errorf("stale task: codes = %v, want %v", got[stale.ID], want)
	}
	if want := []string{"effort-unset", "value-unset"}; !slices.Equal(got[fresh.ID], want) {
		t.Errorf("fresh-needs-est: codes = %v, want %v", got[fresh.ID], want)
	}
	if want := []string{"dep-done"}; !slices.Equal(got[user.ID], want) {
		t.Errorf("dep-user: codes = %v, want %v", got[user.ID], want)
	}
	// terminal (done dep, icebox parked) must never surface.
	if _, ok := got[dep.ID]; ok {
		t.Errorf("done dep must be excluded, got %v", got[dep.ID])
	}
	if len(items) != 3 {
		t.Errorf("expected exactly 3 items (stale, fresh, dep-user), got %d: %v", len(items), got)
	}
}

func TestRevisitStaleDaysZeroDisablesStale(t *testing.T) {
	a, clk := revisitApp()
	st, _ := a.Add("old-but-estimated", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}})
	clk.t = clk.t.AddDate(0, 0, 90)

	items, _ := a.Revisit(QueryOpts{}, 0) // staleDays 0 disables stale
	if got := codesByID(items); len(got[st.ID]) != 0 {
		t.Errorf("with staleDays=0 the estimated task should have no reasons, got %v", got[st.ID])
	}
}

func TestRevisitLabelFilterAndLimit(t *testing.T) {
	a, _ := revisitApp()
	a.Add("furrow task", AddOpts{Lane: "ready", Labels: []string{"furrow"}})
	a.Add("chord task", AddOpts{Lane: "ready", Labels: []string{"chord"}})

	only, _ := a.Revisit(QueryOpts{Label: "furrow"}, 30)
	if len(only) != 1 || only[0].Task.Labels[0] != "furrow" {
		t.Errorf("label filter should keep only furrow, got %+v", only)
	}

	a.Add("furrow task 2", AddOpts{Lane: "ready", Labels: []string{"furrow"}})
	limited, _ := a.Revisit(QueryOpts{Label: "furrow", Limit: 1}, 30)
	if len(limited) != 1 {
		t.Errorf("limit=1 should return 1 item, got %d", len(limited))
	}
}

func TestRevisitCanonicalOrderAndLimitIdentity(t *testing.T) {
	a, _ := revisitApp()
	// Added out of canonical order; all unestimated so all surface. Canonical
	// order is lane-rank -> priority -> id: ready (rank 2) sorts before
	// in-progress (rank 3), and within ready the sparse priority orders them.
	ip, _ := a.Add("in progress", AddOpts{Lane: "in-progress"})
	r1, _ := a.Add("ready a", AddOpts{Lane: "ready"}) // priority 100
	r2, _ := a.Add("ready b", AddOpts{Lane: "ready"}) // priority 110

	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	gotOrder := make([]string, len(items))
	for i, it := range items {
		gotOrder[i] = it.Task.ID
	}
	if want := []string{r1.ID, r2.ID, ip.ID}; !slices.Equal(gotOrder, want) {
		t.Errorf("revisit order = %v, want canonical %v", gotOrder, want)
	}

	// limit must return the canonical-FIRST item, not just any one.
	one, _ := a.Revisit(QueryOpts{Limit: 1}, 30)
	if len(one) != 1 || one[0].Task.ID != r1.ID {
		t.Errorf("limit=1 should return canonical-first %s, got %+v", r1.ID, one)
	}
}

func TestRevisitSummaryCountsScopedStaleAndLeavesDepDoneToRevisit(t *testing.T) {
	a, clk := revisitApp()

	// A dependency we finish, plus a stale in-scope task at T0.
	dep, _ := a.Add("dep", AddOpts{Lane: "ready", Value: ptr(1), Effort: ptr(1), Repos: []string{"o/r"}})
	a.Done(dep.ID) // -> done lane (terminal)
	staleIn, _ := a.Add("stale-in", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}})
	a.Add("stale-other", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"x/y"}}) // other repo
	a.Add("stale-draft", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2)})                         // draft (no repo)
	a.Add("parked", AddOpts{Lane: "icebox", Repos: []string{"o/r"}})                                    // terminal

	// Age everything 60d, then a fresh dependent (in scope) whose dep is done.
	clk.t = clk.t.AddDate(0, 0, 60)
	user, _ := a.Add("dep-user", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}, Deps: []string{dep.ID}})

	sum, err := a.RevisitSummary(QueryOpts{ScopeRepo: "o/r"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	// Only the in-scope stale task: other-repo, draft, terminal, and the fresh
	// dependent (updated 0d ago) are all excluded. The dependent's done dep is
	// not a nudge — it holds until the task closes — so the summary does not
	// count it; the read that answers when asked still lists it.
	if want := []string{staleIn.ID}; !slices.Equal(sum.Stale, want) {
		t.Errorf("Stale = %v, want %v", sum.Stale, want)
	}
	if sum.Empty() {
		t.Error("summary should not be Empty")
	}
	items, err := a.Revisit(QueryOpts{ScopeRepo: "o/r"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got := codesByID(items)[user.ID]; !slices.Equal(got, []string{"dep-done"}) {
		t.Errorf("revisit lists %s under %v, want [dep-done]", user.ID, got)
	}
}

func TestRevisitSummaryStaleDaysZeroDisablesStale(t *testing.T) {
	a, clk := revisitApp()
	a.Add("old", AddOpts{Lane: "ready", Value: ptr(1), Effort: ptr(1), Repos: []string{"o/r"}})
	clk.t = clk.t.AddDate(0, 0, 90)

	sum, err := a.RevisitSummary(QueryOpts{ScopeRepo: "o/r"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Stale) != 0 || !sum.Empty() {
		t.Errorf("staleDays=0 must disable stale; got %+v", sum)
	}
}

// TestRevisitSummaryStaleIsCanonicalAndIgnoresDoneDeps: Stale carries more
// than one id in canonical (lane-rank, priority, id) order, and a task that is
// stale AND has a done dependency is listed once, for being stale.
func TestRevisitSummaryStaleIsCanonicalAndIgnoresDoneDeps(t *testing.T) {
	a, clk := revisitApp()

	dep, _ := a.Add("dep", AddOpts{Lane: "ready", Value: ptr(1), Effort: ptr(1), Repos: []string{"o/r"}})
	a.Done(dep.ID) // -> done lane (terminal)

	// Out of priority order, so the order checked is the canonical one.
	second, _ := a.Add("stale-2", AddOpts{Lane: "ready", Priority: ptr(50), Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}})
	overlap, _ := a.Add("stale-with-done-dep", AddOpts{Lane: "ready", Priority: ptr(20), Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}, Deps: []string{dep.ID}})
	first, _ := a.Add("stale-1", AddOpts{Lane: "ready", Priority: ptr(10), Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}})

	clk.t = clk.t.AddDate(0, 0, 60) // past the 30d threshold

	// A fresh dependent: a done dep and nothing else.
	a.Add("fresh-dep-user", AddOpts{Lane: "ready", Value: ptr(3), Effort: ptr(2), Repos: []string{"o/r"}, Deps: []string{dep.ID}})

	sum, err := a.RevisitSummary(QueryOpts{ScopeRepo: "o/r"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{first.ID, overlap.ID, second.ID}; !slices.Equal(sum.Stale, want) {
		t.Errorf("Stale = %v, want canonical %v", sum.Stale, want)
	}
}

// watchWaiting is the board that asked revisit to keep reading its waiting
// lane ([revisit].watch_lanes = ["waiting"]).
func watchWaiting() appOpt {
	return withCfg(func(c *config.Config) { c.RevisitWatchLanes = map[string]bool{"waiting": true} })
}

// parkedFixture seeds one task per way a parked task can wait, all last
// touched 60 days before now, plus the two terminal lanes nobody asked about.
// The ids name the shape.
func parkedFixture(t *testing.T, a *App) {
	t.Helper()
	now := a.Clock.Now()
	old := now.AddDate(0, 0, -60)
	ahead, arrived := now.AddDate(0, 0, 10), now.AddDate(0, 0, -3)
	rr := []string{"o/r"}
	for _, task := range []core.Task{
		{ID: "t-event", Lane: "waiting", Repos: rr, Updated: old},                              // no due, no dep: the task nothing else brings back
		{ID: "t-noted", Lane: "waiting", Repos: rr, Updated: now.AddDate(0, 0, -5)},            // same, but someone looked 5 days ago
		{ID: "t-dated", Lane: "waiting", Repos: rr, Updated: old, Due: &ahead},                 // waits on a date still ahead
		{ID: "t-late", Lane: "waiting", Repos: rr, Updated: old, Due: &arrived},                // its date has come
		{ID: "t-blocked", Lane: "waiting", Repos: rr, Updated: old, Deps: []string{"t-open"}},  // waits on a task not yet done
		{ID: "t-chained", Lane: "waiting", Repos: rr, Updated: old, Deps: []string{"t-event"}}, // waits on a task that is itself watched
		{ID: "t-iced", Lane: "waiting", Repos: rr, Updated: old, Deps: []string{"t-frozen"}},   // waits on a task frozen where nobody looks
		{ID: "t-freed", Lane: "waiting", Repos: rr, Updated: old, Deps: []string{"t-closed"}},  // the task it waited on closed
		{ID: "t-frozen", Lane: "icebox", Repos: rr, Updated: old, Deps: []string{"t-closed"}},  // a parked lane nobody named
		{ID: "t-open", Lane: "ready", Repos: rr, Value: ptr(1), Effort: ptr(1), Updated: now},  // the open dep
		{ID: "t-closed", Lane: "done", Repos: rr, Updated: now.AddDate(0, 0, -1), Closed: ptr(now.AddDate(0, 0, -1))},
		// Two deps, one of them closed. The other is open in t-half, frozen in t-stuck.
		{ID: "t-half", Lane: "waiting", Repos: rr, Updated: old, Deps: []string{"t-closed", "t-open"}},
		{ID: "t-stuck", Lane: "waiting", Repos: rr, Updated: old, Deps: []string{"t-closed", "t-frozen"}},
	} {
		seedTask(t, a, task, "# "+task.ID+"\n")
	}
}

// A board that never set [revisit].watch_lanes reads as it always did: no
// terminal-lane task surfaces, in the list or in the summary.
func TestRevisitSkipsEveryTerminalLaneByDefault(t *testing.T) {
	a, _ := revisitApp()
	parkedFixture(t, a)

	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got := codesByID(items); len(got) != 0 {
		t.Errorf("no terminal-lane task may surface by default, got %v", got)
	}
	sum, err := a.RevisitSummary(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !sum.Empty() {
		t.Errorf("default summary must stay empty: %+v", sum)
	}
}

// With the waiting lane named, its tasks raise the two wait signals and only
// those: stale for the wait with no clock of its own, dep-done when the task it
// waited on closes. The estimate signals stay an open task's (every fixture
// task is unestimated), and the lanes nobody named stay out of sight.
func TestRevisitReadsWatchedLanes(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), watchWaiting())
	parkedFixture(t, a)

	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"t-event": {"stale"},
		"t-late":  {"stale"},
		"t-freed": {"dep-done", "stale"},
		"t-iced":  {"stale"}, // its dep will never report back, so it must not hold stale back
		"t-stuck": {"stale"}, // nor may the one of its two deps that is frozen
	}
	if got := codesByID(items); !reflect.DeepEqual(got, want) {
		t.Errorf("revisit = %v, want %v", got, want)
	}

	sum, err := a.RevisitSummary(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"t-event", "t-freed", "t-iced", "t-late", "t-stuck"}; !sameIDSet(sum.Stale, want) {
		t.Errorf("summary stale = %v, want %v", sum.Stale, want)
	}

	// --stale-days 0 turns stale off for the parked lane as for any other.
	items, err = a.Revisit(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := codesByID(items), (map[string][]string{"t-freed": {"dep-done"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("revisit with the stale signal off = %v, want %v", got, want)
	}
}

// "Seen it, still waiting" is the answer to a stale parked task: a note
// advances `updated`, and the task goes quiet until the next window.
func TestRevisitParkedStaleClearsOnANote(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), watchWaiting())
	parkedFixture(t, a)
	if _, err := a.AddNote("t-event", "still waiting — the upstream fix is not out"); err != nil {
		t.Fatal(err)
	}
	stale := func() bool {
		t.Helper()
		items, err := a.Revisit(QueryOpts{}, 30)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(codesByID(items)["t-event"], "stale")
	}
	if stale() {
		t.Error("a note must clear the stale signal")
	}
	// dep-done is not a clock: a note leaves it standing, as on an open task.
	if _, err := a.AddNote("t-freed", "the dep closed, but the release is still not out"); err != nil {
		t.Fatal(err)
	}
	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := codesByID(items)["t-freed"], []string{"dep-done"}; !slices.Equal(got, want) {
		t.Errorf("after a note the freed task carries %v, want %v", got, want)
	}
	clk.t = clk.t.AddDate(0, 0, 29)
	if stale() {
		t.Error("the task must stay quiet inside the window")
	}
	clk.t = clk.t.AddDate(0, 0, 1)
	if !stale() {
		t.Error("the task must come back once the window has passed again")
	}
}

// A due only counts as the parked task's own clock in a lane where its arrival
// raises something. icebox is in [due].ignore_lanes on the shipped config, so a
// board that names it gets stale on a dated task there — the date never speaks.
func TestRevisitParkedDueCountsOnlyWhereDuesAreTracked(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), withCfg(func(c *config.Config) {
		c.RevisitWatchLanes = map[string]bool{"waiting": true, "icebox": true}
	}))
	now := a.Clock.Now()
	old, ahead := now.AddDate(0, 0, -60), now.AddDate(0, 0, 10)
	seedTask(t, a, core.Task{ID: "t-wait", Lane: "waiting", Updated: old, Due: &ahead}, "# w\n")
	seedTask(t, a, core.Task{ID: "t-ice", Lane: "icebox", Updated: old, Due: &ahead}, "# i\n")

	items, err := a.Revisit(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := codesByID(items), (map[string][]string{"t-ice": {"stale"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("revisit = %v, want %v", got, want)
	}
}

// The summary leaves an epic-waiting-its-turn's OPEN members out of the stale
// count (they are unstarted work). A member parked in a lane revisit reads
// waits on something outside the epic, so it is counted whatever the epic is
// doing — the last waiting member of an epic nobody reopens is the task this
// read exists for.
func TestRevisitSummaryCountsParkedLaneMembersOfAnyBox(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), watchWaiting())
	member := func(title, repo, lane string) (box, task string) {
		box = mustEpic(t, a, title, EpicAddOpts{})
		return box, mustAdd(t, a, title+" member", AddOpts{Epic: box, Lane: lane, Repos: []string{repo}}).ID
	}
	turnBox, turnWaiting := member("waits its turn", "o/a", "waiting")
	turnBacklog := mustAdd(t, a, "unstarted", AddOpts{Epic: turnBox, Lane: "backlog", Repos: []string{"o/a"}}).ID
	active, activeWaiting := member("active", "o/b", "waiting")
	mustActivate(t, a, active)
	closed, closedWaiting := member("closed", "o/c", "waiting")
	mustEpicDone(t, a, closed)
	unfiled := mustAdd(t, a, "unfiled", AddOpts{Lane: "waiting", Repos: []string{"o/d"}}).ID
	clk.t = clk.t.AddDate(0, 0, 60)

	sum, err := a.RevisitSummary(QueryOpts{}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{turnWaiting, activeWaiting, closedWaiting, unfiled}; !sameIDSet(sum.Stale, want) {
		t.Errorf("summary stale = %v, want %v (every waiting member; not the unstarted %s)", sum.Stale, want, turnBacklog)
	}

	// A scoped read keeps to its repo, parked lane or not.
	sum, err = a.RevisitSummary(QueryOpts{Repo: "o/a"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{turnWaiting}; !sameIDSet(sum.Stale, want) {
		t.Errorf("scoped summary stale = %v, want %v", sum.Stale, want)
	}
}

// sameIDSet compares two id lists as sets.
func sameIDSet(got, want []string) bool {
	g, w := slices.Clone(got), slices.Clone(want)
	sort.Strings(g)
	sort.Strings(w)
	return slices.Equal(g, w)
}

// A parked draft has no repo, so it is in no scope: revisit lists it under any
// scope, as it lists every draft, with its wait signal and not no-repo. The
// scoped summary leaves it out, as it leaves every draft out.
func TestRevisitListsAWatchedParkedDraftUnderAnyScope(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), watchWaiting())
	old := a.Clock.Now().AddDate(0, 0, -60)
	seedTask(t, a, core.Task{ID: "t-draft", Lane: "waiting", Updated: old}, "# d\n")
	seedTask(t, a, core.Task{ID: "t-other", Lane: "waiting", Repos: []string{"o/other"}, Updated: old}, "# o\n")

	scoped := QueryOpts{Repo: "o/x"}
	items, err := a.Revisit(scoped, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := codesByID(items), (map[string][]string{"t-draft": {"stale"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("scoped revisit = %v, want %v", got, want)
	}
	sum, err := a.RevisitSummary(scoped, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Stale) != 0 {
		t.Errorf("scoped summary stale = %v, want none", sum.Stale)
	}
}

// is:stale is the age test alone. A watched parked task whose start is still
// ahead matches it and carries no stale signal: -q narrows which flagged rows
// come back, it does not add a signal.
func TestRevisitQueryIsStaleIsTheAgeTestAlone(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), watchWaiting())
	parkedFixture(t, a)
	seedTask(t, a, core.Task{ID: "t-both", Lane: "waiting", Repos: []string{"o/r"},
		Updated: a.Clock.Now().AddDate(0, 0, -60), Start: ptr(a.Clock.Now().AddDate(0, 0, 10)), Deps: []string{"t-closed"}}, "# b\n")

	items, err := a.Revisit(QueryOpts{Query: "is:stale lane:waiting"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	got := codesByID(items)
	if want := []string{"dep-done"}; !slices.Equal(got["t-both"], want) {
		t.Errorf("t-both = %v, want %v (is:stale matched it; the stale signal is held back)", got["t-both"], want)
	}
	if _, ok := got["t-blocked"]; ok {
		t.Errorf("t-blocked is is:stale but raises no signal, so it must not be listed: %v", got)
	}
}

// dep-done and the ready-blocked refusal are two answers to one question, so
// they never disagree: a task takes a move to ready exactly when it carries the
// signal, whatever each of its deps is — done, open, parked in a lane revisit
// reads or in one it does not, or naming no task.
func TestDepDoneIsOnTheTasksReadyTakes(t *testing.T) {
	deps := []string{"t-done1", "t-done2", "t-open", "t-parked", "t-frozen", "t-gone"}
	for _, lane := range []string{"backlog", "waiting"} {
		a, _ := newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), watchWaiting())
		now := a.Clock.Now()
		seed := func(id, lane string, deps ...string) {
			seedTask(t, a, core.Task{ID: id, Lane: lane, Repos: []string{"o/r"}, Value: ptr(1), Effort: ptr(1), Updated: now, Deps: deps}, "# "+id+"\n")
		}
		seed("t-done1", "done")
		seed("t-done2", "done")
		seed("t-open", "ready")
		seed("t-parked", "waiting")
		seed("t-frozen", "icebox")
		waits := map[string][]string{} // one task for every non-empty set of the deps
		for set := 1; set < 1<<len(deps); set++ {
			id := fmt.Sprintf("t-w%02d", set)
			for i, dep := range deps {
				if set&(1<<i) != 0 {
					waits[id] = append(waits[id], dep)
				}
			}
			seed(id, lane, waits[id]...)
		}

		items, err := a.Revisit(QueryOpts{}, 30)
		if err != nil {
			t.Fatal(err)
		}
		signals := codesByID(items)
		freed := 0
		for id, on := range waits {
			_, err := a.Move(id, "ready")
			if err != nil && core.AsError(err).Kind != core.KindReadyBlocked {
				t.Fatalf("%s: moving %s (deps %v): %v", lane, id, on, err)
			}
			want := []string{"dep-done"}
			if err != nil {
				want = nil
			} else {
				freed++
			}
			if !slices.Equal(signals[id], want) {
				t.Errorf("%s: %s (deps %v) carried %v, want %v (move to ready: %v)", lane, id, on, signals[id], want, err)
			}
		}
		if freed != 3 {
			t.Errorf("%s: ready took %d tasks, want the 3 whose deps are done1, done2 and both", lane, freed)
		}
	}
}
