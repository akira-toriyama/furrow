package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic's state is its lane, and furrow reads a lane by its role. Every test
// here runs on the recommended lanes and on a board that changed every name
// (epicBoards): a reader that compares a lane with a name passes the first and
// fails the second.

// placeEpic puts an epic in a lane no command writes yet — one with no role,
// a second closed lane, a lane the config does not name — the way a hand edit
// or a merge would: on the shard.
func placeEpic(t *testing.T, a *App, id, lane string) {
	t.Helper()
	e := mustLoadEpic(t, a, id)
	e.EnterLane(a.EpicLanes(), lane, a.Clock.Now())
	if err := a.saveEpic(e); err != nil {
		t.Fatal(err)
	}
}

func epicLane(t *testing.T, a *App, id string) string {
	t.Helper()
	return mustLoadEpic(t, a, id).Lane
}

// Open and closed are the lane's: an epic in the done lane or in any other
// closed lane is closed, and one in a lane with no role is open. `epic ls`
// hides the closed ones, a closed epic is no successor, a dep on it is satisfied, and its open members are lint's
// epic-closed.
func TestEpicOpenAndClosedAreTheLanes(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			l := a.EpicLanes()
			noRole, otherClosed := l.Order[1], l.Order[5]
			queued := mustEpic(t, a, "queued", EpicAddOpts{Repos: []string{"o/q"}})
			placeEpic(t, a, queued, noRole)
			finished := mustEpic(t, a, "finished", EpicAddOpts{Repos: []string{"o/f"}})
			mustEpicDone(t, a, finished)
			dropped := mustEpic(t, a, "dropped", EpicAddOpts{Repos: []string{"o/d"}})
			placeEpic(t, a, dropped, otherClosed)
			if e := mustLoadEpic(t, a, dropped); e.Closed == nil {
				t.Error("an epic moved into a closed lane carries no closed stamp")
			}

			open, err := a.EpicList(EpicQueryOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if got := idsOf(open); !slices.Equal(got, []string{queued}) {
				t.Errorf("epic ls = %v, want only the open epic %s", got, queued)
			}
			all, err := a.EpicList(EpicQueryOpts{All: true})
			if err != nil || len(all) != 3 || all[0].Epic.ID != queued {
				t.Errorf("epic ls --all = %v (%v), want all three, the open one first", idsOf(all), err)
			}

			for _, closed := range []string{finished, dropped} {
				wantSetRefused(t, a, queued, EpicSetOpts{Successor: ptr(closed)}, "is closed")
				if d, err := a.EpicShow(closed); err != nil || d.Epic.ID != closed {
					t.Fatalf("epic show %s: %v", closed, err)
				}
			}
			// A dep on an epic in either closed lane is satisfied.
			waiting := mustEpic(t, a, "waits on both", EpicAddOpts{Repos: []string{"o/w"}})
			if _, _, err := a.EpicAddDeps(waiting, []string{finished, dropped}); err != nil {
				t.Fatal(err)
			}
			if _, _, deps, err := epicActivate(a, waiting, ""); err != nil || len(deps) != 0 {
				t.Errorf("activating an epic whose deps are both closed: open deps %v (%v), want none", deps, err)
			}
			if ps := problemsWithCode(mustLint(t, a), "epic-dep-open"); len(ps) != 0 {
				t.Errorf("epic-dep-open = %v, want none: both deps are closed", ps)
			}

			// An open member of an epic in either closed lane is epic-closed.
			inFinished := mustAdd(t, a, "left open", AddOpts{Epic: finished, Lane: "ready"}).ID
			inDropped := mustAdd(t, a, "left open too", AddOpts{Epic: dropped, Lane: "ready"}).ID
			mustAdd(t, a, "in an open epic", AddOpts{Epic: queued, Lane: "ready"})
			var got []string
			for _, p := range problemsWithCode(mustLint(t, a), "epic-closed") {
				got = append(got, p.ID)
			}
			slices.Sort(got)
			want := []string{inFinished, inDropped}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("epic-closed = %v, want the members of the two closed epics %v", got, want)
			}
		})
	}
}

// `next` reads the epics in the active lane and no other: not one in the
// default lane, the standing lane or a lane with no role. The active lane
// holds one epic per repo.
func TestNextReadsTheActiveLane(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			l := a.EpicLanes()
			repo := []string{"o/r"}
			ready := func(title, epic string) string {
				return mustAdd(t, a, title, AddOpts{Lane: "ready", Epic: epic, Repos: repo}).ID
			}
			focus := mustEpic(t, a, "focus", EpicAddOpts{Repos: repo})
			inFocus := ready("in the focus", focus)
			waiting := mustEpic(t, a, "waiting", EpicAddOpts{Repos: repo})
			ready("in the default lane", waiting)
			queued := mustEpic(t, a, "queued", EpicAddOpts{Repos: repo})
			placeEpic(t, a, queued, l.Order[1])
			ready("in a lane with no role", queued)
			inbox := mustEpic(t, a, "inbox", EpicAddOpts{Repos: repo})
			setStanding(t, a, inbox)
			inInbox := ready("in the standing lane", inbox)

			o := QueryOpts{ScopeRepo: "o/r"}
			if got, err := a.Next(o); err != nil || len(got) != 0 {
				t.Errorf("next with no epic in the active lane = %v (%v), want nothing", idsOf(got), err)
			}
			if ps := problemsWithCode(mustLint(t, a), "epic-no-active"); len(ps) != 1 || ps[0].ID != "o/r" {
				t.Errorf("epic-no-active = %v, want it for o/r", ps)
			}

			mustActivate(t, a, focus)
			if got, err := a.Next(o); err != nil || !slices.Equal(idsOf(got), []string{inFocus}) {
				t.Errorf("next = %v (%v), want the focus's task %s alone", idsOf(got), err, inFocus)
			}
			if sc, err := a.NextScope(o); err != nil || !sc.Engaged || len(sc.Active) != 1 || !sc.Active[focus] {
				t.Errorf("next scope = %+v (%v), want the focus alone", sc, err)
			}
			if ps := problemsWithCode(mustLint(t, a), "epic-no-active", "epic-multi-active"); len(ps) != 0 {
				t.Errorf("lint = %v, want neither finding with one epic in the active lane", ps)
			}

			// One epic per repo: a second activation is refused, naming the
			// holder, and the standing epic is no exception.
			for _, second := range []string{waiting, inbox} {
				if _, _, _, err := epicActivate(a, second, ""); err == nil || !strings.Contains(err.Error(), focus) {
					t.Errorf("activating %s beside the focus = %v, want exit 2 naming %s", second, err, focus)
				}
			}
			// A standing epic taken up for work moves to the active lane, and
			// its tasks are handed out like any other's.
			if _, _, err := epicPark(a, focus, ""); err != nil {
				t.Fatal(err)
			}
			mustActivate(t, a, inbox)
			if got := epicLane(t, a, inbox); got != l.Active {
				t.Errorf("an activated standing epic is in %q, want the active lane %q", got, l.Active)
			}
			if got, err := a.Next(o); err != nil || !slices.Equal(idsOf(got), []string{inInbox}) {
				t.Errorf("next = %v (%v), want the activated inbox's task %s alone", idsOf(got), err, inInbox)
			}

			// Two epics in the active lane for one repo — a merge's doing — is
			// lint's error.
			placeEpic(t, a, focus, l.Active)
			if ps := problemsWithCode(mustLint(t, a), "epic-multi-active"); len(ps) != 1 || ps[0].Severity != core.SevError {
				t.Errorf("epic-multi-active = %v, want one error", ps)
			}
		})
	}
}

// An epic in a lane the config does not name — the empty lane too — reads as
// open and in no role: listed, not read by `next`, holding no slot, raising no
// signal that belongs to a role.
func TestEpicInALaneTheConfigDoesNotName(t *testing.T) {
	for name, opts := range epicBoards() {
		for _, lane := range []string{"gone-from-config", ""} {
			t.Run(name+"/"+lane, func(t *testing.T) {
				a, _ := newAppWith(opts...)
				repo := []string{"o/r"}
				stray := mustEpic(t, a, "stray", EpicAddOpts{Repos: repo})
				placeEpic(t, a, stray, lane)
				task := mustAdd(t, a, "in the stray epic", AddOpts{Lane: "ready", Epic: stray, Repos: repo}).ID

				e := mustLoadEpic(t, a, stray)
				if l := a.EpicLanes(); !e.IsOpen(l) || e.IsActive(l) || e.IsStanding(l) || e.Closed != nil {
					t.Errorf("the stray epic reads open %v, active %v, standing %v, closed %v; want open and in no role", e.IsOpen(l), e.IsActive(l), e.IsStanding(l), e.Closed)
				}
				if open, err := a.EpicList(EpicQueryOpts{}); err != nil || !slices.Equal(idsOf(open), []string{stray}) {
					t.Errorf("epic ls = %v (%v), want the stray epic listed as open", idsOf(open), err)
				}
				o := QueryOpts{ScopeRepo: "o/r"}
				if got, err := a.Next(o); err != nil || len(got) != 0 {
					t.Errorf("next = %v (%v), want nothing: the stray epic is not in the active lane", idsOf(got), err)
				}
				if got, err := a.Next(QueryOpts{ScopeRepo: "o/r", AllEpics: true}); err != nil || !slices.Equal(idsOf(got), []string{task}) {
					t.Errorf("next --all-epics = %v (%v), want the task %s", idsOf(got), err, task)
				}

				// It holds no slot: another epic of the repo activates.
				focus := mustEpic(t, a, "focus", EpicAddOpts{Repos: repo})
				mustActivate(t, a, focus)
				if ps := problemsWithCode(mustLint(t, a), "epic-multi-active"); len(ps) != 0 {
					t.Errorf("epic-multi-active = %v, want none", ps)
				}
				// And it can be activated itself once the slot is free.
				if _, _, err := epicPark(a, focus, ""); err != nil {
					t.Fatal(err)
				}
				mustActivate(t, a, stray)
				if got := epicLane(t, a, stray); got != a.EpicLanes().Active {
					t.Errorf("the activated stray epic is in %q, want the active lane", got)
				}
			})
		}
	}
}

// The four epic signals, by lane. epic-all-done: every open lane but the
// standing one. epic-stuck and epic-stale: the active lane only. epic-dep-done:
// an open epic in neither the active nor the standing lane, with every dep in
// a closed lane — either of them. The standing lane's exemptions are the
// lane's: an epic moved from it to the active lane is read like any other,
// and moved back it is quiet again.
func TestEpicSignalsByLane(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, clk := newAppWith(append(opts, at(defaultNow))...)
			l := a.EpicLanes()
			sum := func(stale int) RevisitSummary {
				t.Helper()
				s, err := a.RevisitSummary(QueryOpts{}, stale)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			done := func(epic string) {
				mustAdd(t, a, "a done member", AddOpts{Epic: epic, Lane: "done"})
			}
			held := func(epic string) {
				mustAdd(t, a, "a member no lane hands out", AddOpts{Epic: epic, Lane: "backlog"})
			}

			// epic-all-done.
			finished := mustEpic(t, a, "all done, default lane", EpicAddOpts{Repos: []string{"o/1"}})
			done(finished)
			queued := mustEpic(t, a, "all done, a lane with no role", EpicAddOpts{Repos: []string{"o/2"}})
			done(queued)
			placeEpic(t, a, queued, l.Order[1])
			working := mustEpic(t, a, "all done, active lane", EpicAddOpts{Repos: []string{"o/3"}})
			done(working)
			mustActivate(t, a, working)
			inbox := mustEpic(t, a, "all done, standing lane", EpicAddOpts{Repos: []string{"o/4"}})
			done(inbox)
			setStanding(t, a, inbox)
			closed := mustEpic(t, a, "all done, closed", EpicAddOpts{Repos: []string{"o/5"}})
			done(closed)
			placeEpic(t, a, closed, l.Order[5])
			got := sum(0).EpicAllDone
			slices.Sort(got)
			want := []string{finished, queued, working}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("epic-all-done = %v, want %v: every open lane but the standing one", got, want)
			}
			mustActivate(t, a, inbox)
			if got := sum(0).EpicAllDone; !slices.Contains(got, inbox) {
				t.Errorf("epic-all-done = %v, want %s in it once it is in the active lane", got, inbox)
			}
			setStanding(t, a, inbox)
			if got := sum(0).EpicAllDone; slices.Contains(got, inbox) {
				t.Errorf("epic-all-done = %v, want %s out of it again back in the standing lane", got, inbox)
			}

			// epic-stuck.
			stuck := mustEpic(t, a, "stuck, active lane", EpicAddOpts{Repos: []string{"o/6"}})
			held(stuck)
			mustActivate(t, a, stuck)
			parked := mustEpic(t, a, "nothing handed out, default lane", EpicAddOpts{Repos: []string{"o/7"}})
			held(parked)
			channel := mustEpic(t, a, "nothing handed out, standing lane", EpicAddOpts{Repos: []string{"o/8"}})
			held(channel)
			setStanding(t, a, channel)
			if got := sum(0).EpicStuck; !slices.Equal(got, []string{stuck}) {
				t.Errorf("epic-stuck = %v, want only the epic in the active lane, %s", got, stuck)
			}
			mustActivate(t, a, channel)
			if got := sum(0).EpicStuck; !slices.Contains(got, channel) {
				t.Errorf("epic-stuck = %v, want %s in it once it is in the active lane", got, channel)
			}
			if items, err := a.EpicList(EpicQueryOpts{}); err != nil {
				t.Fatal(err)
			} else {
				for _, it := range items {
					if it.Epic.ID == channel && !it.Stuck {
						t.Errorf("epic ls: %s is not marked stuck while it is in the active lane", channel)
					}
				}
			}
			setStanding(t, a, channel)
			if got := sum(0).EpicStuck; slices.Contains(got, channel) {
				t.Errorf("epic-stuck = %v, want %s out of it again back in the standing lane", got, channel)
			}

			// epic-dep-done: the dep sits in a closed lane that is not the
			// done lane, which satisfies it all the same.
			gate := mustEpic(t, a, "the dep", EpicAddOpts{Repos: []string{"o/9"}})
			waits := func(title, repo string) string {
				id := mustEpic(t, a, title, EpicAddOpts{Repos: []string{repo}})
				if _, _, err := a.EpicAddDeps(id, []string{gate}); err != nil {
					t.Fatal(err)
				}
				return id
			}
			turn := waits("its turn, default lane", "o/10")
			turnQueued := waits("its turn, a lane with no role", "o/11")
			placeEpic(t, a, turnQueued, l.Order[1])
			turnActive := waits("already being worked", "o/12")
			mustActivate(t, a, turnActive)
			turnStanding := waits("has no turn", "o/13")
			setStanding(t, a, turnStanding)
			if got := sum(0).EpicDepDone; len(got) != 0 {
				t.Errorf("epic-dep-done = %v, want none while the dep is open", got)
			}
			placeEpic(t, a, gate, l.Order[5])
			got = sum(0).EpicDepDone
			slices.Sort(got)
			want = []string{turn, turnQueued}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("epic-dep-done = %v, want %v: open, in neither the active nor the standing lane", got, want)
			}

			// epic-stale: the active lane only.
			clk.t = clk.t.AddDate(0, 0, 60)
			got = sum(30).EpicStale
			slices.Sort(got)
			want = []string{working, stuck, turnActive}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("epic-stale = %v, want the three epics in the active lane %v", got, want)
			}
		})
	}
}

// While [epic.lanes] cannot be read, the lanes in force are furrow's defaults
// and not the board's, so every command that would write one into an epic is
// refused, naming the keys. Reads keep answering, and a write that sets no
// lane lands.
func TestEpicLaneWritesAreRefusedWhileTheTableIsBroken(t *testing.T) {
	a := newApp()
	id := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	active := mustEpic(t, a, "active", EpicAddOpts{Repos: []string{"o/a"}})
	mustActivate(t, a, active)
	closed := mustEpic(t, a, "closed", EpicAddOpts{Repos: []string{"o/c"}})
	mustEpicDone(t, a, closed)
	a.Cfg.EpicLanesBroken = []string{"epic.lanes.active", "epic.lanes.done"}
	before := epicBoardBytes(t, a)

	refused := func(what string, err error) {
		t.Helper()
		ce := core.AsError(err)
		if ce == nil || ce.Code != core.CodeValidation || ce.Kind != core.KindValidation {
			t.Errorf("%s = %v, want a validation refusal (exit 2)", what, err)
			return
		}
		for _, key := range a.Cfg.EpicLanesBroken {
			if !strings.Contains(ce.Msg, key) {
				t.Errorf("%s: %q does not name %s", what, ce.Msg, key)
			}
		}
		if strings.Contains(ce.Msg, "is set to") || strings.Contains(ce.Msg, "in the file") {
			t.Errorf("%s: %q says where the key is written; a key at fault need not be in the file", what, ce.Msg)
		}
	}
	_, err := a.EpicAdd("another", EpicAddOpts{})
	refused("epic add", err)
	_, err = a.EpicAdd("another", EpicAddOpts{Lane: "someday"})
	refused("epic add --lane", err)
	_, _, _, err = epicActivate(a, id, "")
	refused("epic move to the active lane", err)
	_, err = a.EpicMove([]string{active, closed}, "someday", EpicMoveOpts{Note: "why"})
	refused("epic move of several", err)
	_, err = a.EpicMove([]string{active}, "someday", EpicMoveOpts{Activate: &id})
	refused("epic move --activate", err)
	_, err = a.EpicMove([]string{id}, "nolane", EpicMoveOpts{})
	refused("epic move to a lane the defaults do not have", err)
	_, _, err = epicDone(a, id, "")
	refused("epic done", err)
	_, err = epicDoneActivate(a, active, id, "")
	refused("epic done --activate", err)
	if after := epicBoardBytes(t, a); after != before {
		t.Errorf("a refused write changed the board:\n%s\n--- was\n%s", after, before)
	}

	if _, after, _, err := a.EpicSet(id, EpicSetOpts{Title: ptr("renamed")}); err != nil || after.Title != "renamed" {
		t.Errorf("a retitle on the broken board = %v, want it to land: it writes no lane", err)
	}
	if items, err := a.EpicList(EpicQueryOpts{All: true}); err != nil || len(items) != 3 {
		t.Errorf("epic ls --all on the broken board = %d epic(s) (%v), want the three", len(items), err)
	}
	if _, err := a.Next(QueryOpts{}); err != nil {
		t.Errorf("next on the broken board: %v", err)
	}
}

// `epic ls`, `ls --tree`, `epic search` and `revisit --epics` go lane by lane in
// the board's own order, by id inside a lane, and an epic in a lane the config
// does not name comes last. The second board also lists its lanes in another order — a closed
// lane first, the active one near the end — so an order taken from the roles
// passes the first board and fails there. --lane names closed lanes too, and
// needs no --all for them.
func TestEpicsAreListedInTheBoardsLaneOrder(t *testing.T) {
	boards := []struct {
		name        string
		opts        []appOpt
		open, lanes []string
	}{
		{"recommended", nil,
			[]string{"active", "shortlist", "someday", "standing"},
			[]string{"active", "shortlist", "someday", "standing", "achieved", "dropped"}},
		{"renamed and reordered", []appOpt{renamedEpicLanes(), withCfg(func(c *config.Config) {
			c.EpicLanes.Order = []string{"lost", "queue", "keep", "won", "now", "pool"}
		})},
			[]string{"queue", "keep", "now", "pool"},
			[]string{"lost", "queue", "keep", "won", "now", "pool"}},
	}
	for _, b := range boards {
		t.Run(b.name, func(t *testing.T) {
			a, _ := newAppWith(b.opts...)
			const unknown = "gone"
			in := map[string][]string{}
			for _, lane := range append([]string{unknown}, b.lanes...) {
				for range 2 {
					id := mustEpic(t, a, "otter in "+lane, EpicAddOpts{})
					// Done, so every open epic outside the standing lane is
					// epic-all-done and `revisit --epics` lists it.
					if _, err := a.Done(mustAdd(t, a, "a task", AddOpts{Epic: id}).ID); err != nil {
						t.Fatal(err)
					}
					placeEpic(t, a, id, lane)
					in[lane] = append(in[lane], id)
				}
				slices.Sort(in[lane])
			}
			idsIn := func(lanes ...string) []string {
				var ids []string
				for _, l := range lanes {
					ids = append(ids, in[l]...)
				}
				return ids
			}
			every := idsIn(append(slices.Clone(b.lanes), unknown)...)

			for _, c := range []struct {
				name string
				o    EpicQueryOpts
				want []string
			}{
				{"epic ls", EpicQueryOpts{}, idsIn(append(slices.Clone(b.open), unknown)...)},
				{"--all", EpicQueryOpts{All: true}, every},
				// Two lanes, given against the board's order.
				{"--lane of two", EpicQueryOpts{Lane: b.lanes[3] + ", " + b.lanes[0]}, idsIn(b.lanes[0], b.lanes[3])},
				{"--lane with no name in it", EpicQueryOpts{Lane: " , "}, idsIn(append(slices.Clone(b.open), unknown)...)},
			} {
				rows, err := a.EpicList(c.o)
				if err != nil {
					t.Fatal(err)
				}
				if got := idsOf(rows); !slices.Equal(got, c.want) {
					t.Errorf("%s = %v, want %v", c.name, got, c.want)
				}
			}
			for _, lane := range b.lanes {
				for _, all := range []bool{false, true} {
					rows, err := a.EpicList(EpicQueryOpts{Lane: lane, All: all})
					if err != nil {
						t.Fatal(err)
					}
					if got := idsOf(rows); !slices.Equal(got, in[lane]) {
						t.Errorf("--lane %s (all %v) = %v, want %v", lane, all, got, in[lane])
					}
				}
			}
			_, err := a.EpicList(EpicQueryOpts{Lane: b.lanes[0] + "," + unknown})
			if ce := core.AsError(err); ce == nil || ce.Code != core.CodeValidation || ce.Kind != core.KindUnknownLane || !slices.Equal(ce.Candidates, b.lanes) {
				t.Errorf("--lane %s = %+v, want unknown-lane with the board's lanes %v", unknown, ce, b.lanes)
			}

			groups, err := a.Tree(QueryOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if got := idsOf(groups); !slices.Equal(got, every) {
				t.Errorf("ls --tree = %v, want epic ls's order %v", got, every)
			}
			items, err := a.RevisitEpics(QueryOpts{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			var flagged []string
			for _, it := range items {
				flagged = append(flagged, it.Epic.ID)
			}
			drained := slices.DeleteFunc(slices.Clone(b.open), func(l string) bool { return l == a.EpicLanes().Standing })
			if want := idsIn(append(drained, unknown)...); !slices.Equal(flagged, want) {
				t.Errorf("revisit --epics = %v, want epic ls's order %v", flagged, want)
			}
			hits, err := a.EpicSearch(EpicSearchOpts{}, "otter", false)
			if err != nil {
				t.Fatal(err)
			}
			var found []string
			for _, h := range hits {
				found = append(found, h.Item.Epic.ID)
			}
			if !slices.Equal(found, every) {
				t.Errorf("epic search = %v, want epic ls's order %v", found, every)
			}
		})
	}
}

// epic-dep-done names each dep with its lane: a dep that was dropped and one
// that was finished both open the way, and what comes next is not the same.
func TestDepDoneNamesTheLaneOfEachDep(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			l := a.EpicLanes()
			finished := mustEpic(t, a, "finished", EpicAddOpts{})
			mustEpicDone(t, a, finished)
			dropped := mustEpic(t, a, "dropped", EpicAddOpts{})
			placeEpic(t, a, dropped, l.Order[5])
			next := mustEpic(t, a, "next", EpicAddOpts{})
			if _, _, err := a.EpicAddDeps(next, []string{finished, dropped}); err != nil {
				t.Fatal(err)
			}
			items, err := a.RevisitEpics(QueryOpts{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != 1 || items[0].Epic.ID != next || len(items[0].Reasons) != 1 || items[0].Reasons[0].Code != core.RevisitEpicDepDone {
				t.Fatalf("revisit --epics = %+v, want epic-dep-done on %s", items, next)
			}
			for _, want := range []string{finished + " [" + l.Done + "]", dropped + " [" + l.Order[5] + "]"} {
				if d := items[0].Reasons[0].Detail; !strings.Contains(d, want) {
					t.Errorf("the detail does not name %q: %s", want, d)
				}
			}
		})
	}
}
