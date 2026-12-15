package app

import (
	"slices"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// assigneeBoard is two repos with one active epic each. o/home owns the work
// and o/worker is handed some of it. The tasks are added so that canonical
// order alone would put the unfiled and the handed task ahead of o/worker's
// focus — the bands, not insertion order, decide the result.
type assigneeBoard struct {
	a            *App
	homeBox      string // active for o/home
	workerBox    string // active for o/worker
	unfiled      string // o/worker, no epic
	handed       string // o/home's, in homeBox, assignee o/worker (delegated)
	narrowed     string // o/home + o/worker, in homeBox, assignee o/worker
	workerFocus  string // o/worker, in workerBox
	homeFocus    string // o/home, in homeBox
	handedQueued string // delegated to o/worker, backlog
}

func newAssigneeBoard(t *testing.T) assigneeBoard {
	t.Helper()
	a, _ := newAppWith(at(time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)))
	b := assigneeBoard{a: a}
	b.homeBox = mustEpic(t, a, "home plan", EpicAddOpts{Repos: []string{"o/home"}})
	b.workerBox = mustEpic(t, a, "worker plan", EpicAddOpts{Repos: []string{"o/worker"}})
	mustActivate(t, a, b.homeBox)
	mustActivate(t, a, b.workerBox)
	assign := func(id string) {
		t.Helper()
		if _, _, _, err := a.Set(id, SetOpts{AssigneeRepo: strp("o/worker")}); err != nil {
			t.Fatalf("set --assignee-repo on %s: %v", id, err)
		}
	}
	b.unfiled = mustAdd(t, a, "unfiled", AddOpts{Lane: "ready", Repos: []string{"o/worker"}, NoEpic: true}).ID
	b.handed = mustAdd(t, a, "handed", AddOpts{Lane: "ready", Repos: []string{"o/home"}, Epic: b.homeBox}).ID
	assign(b.handed)
	b.narrowed = mustAdd(t, a, "narrowed", AddOpts{Lane: "ready", Repos: []string{"o/home", "o/worker"}, Epic: b.homeBox}).ID
	assign(b.narrowed)
	b.workerFocus = mustAdd(t, a, "worker focus", AddOpts{Lane: "ready", Repos: []string{"o/worker"}, Epic: b.workerBox}).ID
	b.homeFocus = mustAdd(t, a, "home focus", AddOpts{Lane: "ready", Repos: []string{"o/home"}, Epic: b.homeBox}).ID
	b.handedQueued = mustAdd(t, a, "handed, queued", AddOpts{Lane: "backlog", Repos: []string{"o/home"}, Epic: b.homeBox}).ID
	assign(b.handedQueued)
	return b
}

func (b assigneeBoard) next(t *testing.T, o QueryOpts) []string {
	t.Helper()
	got, err := b.a.Next(o)
	if err != nil {
		t.Fatalf("next %+v: %v", o, err)
	}
	return idsOf(got)
}

// next's repo scope asks which checkout works a task. A task with an assignee
// repo is in that repo's next alone — it leaves the next of the repos it
// belongs to — and there it passes the active-epic scope, after the focus and
// before the unfiled pile.
func TestNextReadsTheAssigneeRepo(t *testing.T) {
	t.Run("the assignee's next: focus, then the handed tasks, then the unfiled pile", func(t *testing.T) {
		b := newAssigneeBoard(t)
		want := []string{b.workerFocus, b.handed, b.narrowed, b.unfiled}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Equal(got, want) {
			t.Fatalf("next in o/worker = %v, want %v (focus, assigned, rescue)", got, want)
		}
		// An explicit -r reads the same way as the board scope.
		if got := b.next(t, QueryOpts{Repo: "o/worker"}); !slices.Equal(got, want) {
			t.Fatalf("next -r o/worker = %v, want %v", got, want)
		}
	})

	t.Run("the repos a handed task belongs to lose it", func(t *testing.T) {
		b := newAssigneeBoard(t)
		want := []string{b.homeFocus}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/home"}); !slices.Equal(got, want) {
			t.Fatalf("next in o/home = %v, want %v (%s and %s are o/worker's to pick up)", got, want, b.handed, b.narrowed)
		}
		// --all-epics lifts the epic scope, not the hand-off.
		if got := b.next(t, QueryOpts{ScopeRepo: "o/home", AllEpics: true}); !slices.Equal(got, want) {
			t.Fatalf("next --all-epics in o/home = %v, want %v", got, want)
		}
	})

	t.Run("the cap applies after the bands: -n1 is the focus", func(t *testing.T) {
		b := newAssigneeBoard(t)
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker", Limit: 1}); !slices.Equal(got, []string{b.workerFocus}) {
			t.Fatalf("next -n1 in o/worker = %v, want the focus task %s", got, b.workerFocus)
		}
	})

	t.Run("no active epic here: the handed tasks alone, never the unfiled pile", func(t *testing.T) {
		b := newAssigneeBoard(t)
		if _, _, err := b.a.EpicDeactivate(b.workerBox, ""); err != nil {
			t.Fatal(err)
		}
		want := []string{b.handed, b.narrowed}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Equal(got, want) {
			t.Fatalf("next in o/worker with nothing active = %v, want %v", got, want)
		}
	})

	t.Run("the epic a handed task is filed under need not be active", func(t *testing.T) {
		b := newAssigneeBoard(t)
		if _, _, err := b.a.EpicDeactivate(b.homeBox, ""); err != nil {
			t.Fatal(err)
		}
		want := []string{b.workerFocus, b.handed, b.narrowed, b.unfiled}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Equal(got, want) {
			t.Fatalf("next in o/worker = %v, want %v", got, want)
		}
	})

	t.Run("a handed task filed under this repo's focus stays in the focus band", func(t *testing.T) {
		b := newAssigneeBoard(t)
		// Filed under o/worker's own active epic, the handed task is the plan's:
		// canonical order inside the focus puts it ahead of the later task.
		if _, _, _, err := b.a.Set(b.handed, SetOpts{Epic: strp(b.workerBox)}); err != nil {
			t.Fatal(err)
		}
		want := []string{b.handed, b.workerFocus, b.narrowed, b.unfiled}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Equal(got, want) {
			t.Fatalf("next in o/worker = %v, want %v", got, want)
		}
	})

	t.Run("a pinned epic leads the handed tasks too", func(t *testing.T) {
		b := newAssigneeBoard(t)
		on := true
		pinned := mustEpic(t, b.a, "channel", EpicAddOpts{Repos: []string{"o/worker"}})
		if _, _, _, err := b.a.EpicSet(pinned, EpicSetOpts{Pinned: &on}); err != nil {
			t.Fatal(err)
		}
		inPinned := mustAdd(t, b.a, "in the channel", AddOpts{Lane: "ready", Repos: []string{"o/worker"}, Epic: pinned}).ID
		want := []string{inPinned, b.workerFocus, b.handed, b.narrowed, b.unfiled}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Equal(got, want) {
			t.Fatalf("next in o/worker = %v, want %v (pinned, focus, assigned, rescue)", got, want)
		}
	})

	t.Run("a draft handed to a repo is in that repo's next", func(t *testing.T) {
		b := newAssigneeBoard(t)
		draft := mustAdd(t, b.a, "a draft", AddOpts{Lane: "ready", NoEpic: true}).ID
		if _, _, _, err := b.a.Set(draft, SetOpts{AssigneeRepo: strp("o/worker")}); err != nil {
			t.Fatal(err)
		}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Contains(got, draft) {
			t.Fatalf("next in o/worker = %v, want the handed draft %s in it", got, draft)
		}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/home"}); slices.Contains(got, draft) {
			t.Fatalf("next in o/home = %v: the draft was handed to o/worker", got)
		}
	})

	t.Run("a read of the whole board keeps every task once, under the epic scope", func(t *testing.T) {
		b := newAssigneeBoard(t)
		// A handed task in an epic nobody opened: its assignee's read passes it
		// through the epic scope; a read of the whole board is nobody's
		// checkout, so the scope holds.
		idle := mustEpic(t, b.a, "not started", EpicAddOpts{Repos: []string{"o/home"}})
		waitingForGo := mustAdd(t, b.a, "handed, epic not open", AddOpts{Lane: "ready", Repos: []string{"o/home"}, Epic: idle}).ID
		if _, _, _, err := b.a.Set(waitingForGo, SetOpts{AssigneeRepo: strp("o/worker")}); err != nil {
			t.Fatal(err)
		}
		if got := b.next(t, QueryOpts{ScopeRepo: "o/worker"}); !slices.Contains(got, waitingForGo) {
			t.Fatalf("next in o/worker = %v, want %s in it", got, waitingForGo)
		}
		want := []string{b.unfiled, b.handed, b.narrowed, b.workerFocus, b.homeFocus}
		got := b.next(t, QueryOpts{})
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("next over the whole board = %v, want %v (%s is outside every active epic)", got, want, waitingForGo)
		}
	})
}

// What the assignee rule takes out of a repo's next is counted, so the read
// can say so: the actionable tasks that belong to the read's repo, pass its
// epic scope, and are another repo's to work.
func TestNextWorkedElsewhereCountsWhatTheAssigneeRuleLeftOut(t *testing.T) {
	b := newAssigneeBoard(t)
	count := func(o QueryOpts) int {
		t.Helper()
		n, err := b.a.NextWorkedElsewhere(o)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	// handed and narrowed; the backlog one is not actionable.
	if got := count(QueryOpts{ScopeRepo: "o/home"}); got != 2 {
		t.Errorf("worked elsewhere, read in o/home = %d, want 2", got)
	}
	if got := count(QueryOpts{Repo: "o/home", Limit: 1}); got != 2 {
		t.Errorf("worked elsewhere, next -r o/home -n1 = %d, want 2 (the cap does not skew the count)", got)
	}
	if got := count(QueryOpts{ScopeRepo: "o/worker"}); got != 0 {
		t.Errorf("worked elsewhere, read in o/worker = %d, want 0 (they are its own to work)", got)
	}
	if got := count(QueryOpts{}); got != 0 {
		t.Errorf("worked elsewhere over the whole board = %d, want 0 (the rule narrows no such read)", got)
	}
	// With the epic closed to next, the epic scope is what keeps them out.
	if _, _, err := b.a.EpicDeactivate(b.homeBox, ""); err != nil {
		t.Fatal(err)
	}
	if got := count(QueryOpts{ScopeRepo: "o/home"}); got != 0 {
		t.Errorf("worked elsewhere with the epic inactive = %d, want 0", got)
	}
}

// Every read but next and brief's next-shaped bands keeps asking where a task
// belongs: `ls -r` is "what belongs to this repo".
func TestListKeepsReadingReposUnderAnAssignee(t *testing.T) {
	b := newAssigneeBoard(t)
	home, err := b.a.List(QueryOpts{ScopeRepo: "o/home"})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(home); !slices.Contains(got, b.handed) || !slices.Contains(got, b.narrowed) {
		t.Errorf("ls in o/home = %v, want the handed tasks %s and %s still listed where they belong", got, b.handed, b.narrowed)
	}
	worker, err := b.a.List(QueryOpts{ScopeRepo: "o/worker"})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(worker); slices.Contains(got, b.handed) {
		t.Errorf("ls in o/worker = %v: %s belongs to o/home alone, and ls asks where a task belongs", got, b.handed)
	}
}

// brief's delegated band is every task this checkout works for another repo
// in an open lane, whatever its epic and whatever next's cap — each with the
// title of the epic it is filed under. A parked one (a terminal lane) is out,
// as it is out of blocked_total.
func TestBriefListsTheDelegatedTasks(t *testing.T) {
	b := newAssigneeBoard(t)
	parked := mustAdd(t, b.a, "handed, parked", AddOpts{Lane: "waiting", Repos: []string{"o/home"}, Epic: b.homeBox}).ID
	if _, _, _, err := b.a.Set(parked, SetOpts{AssigneeRepo: strp("o/worker")}); err != nil {
		t.Fatal(err)
	}

	worker, err := b.a.Brief(QueryOpts{ScopeRepo: "o/worker"}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Canonical order, as ls lists them: the backlog row before the ready one.
	want := []string{b.handedQueued, b.handed}
	if got := idsOf(worker.Delegated); !slices.Equal(got, want) {
		t.Fatalf("delegated in o/worker = %v, want %v (the narrowed task %s belongs here, so it is not delegated)", got, want, b.narrowed)
	}
	for _, it := range worker.Delegated {
		if it.EpicTitle != "home plan" {
			t.Errorf("delegated %s: epic title %q, want the epic's %q", it.Task.ID, it.EpicTitle, "home plan")
		}
	}
	if worker.Delegated[0].Actionable || !worker.Delegated[1].Actionable {
		t.Errorf("delegated actionable = %v, %v; want the backlog one not actionable and the ready one actionable",
			worker.Delegated[0].Actionable, worker.Delegated[1].Actionable)
	}
	if worker.NextTotal != 4 {
		t.Errorf("next_total in o/worker = %d, want 4 (focus, two handed, unfiled)", worker.NextTotal)
	}

	home, err := b.a.Brief(QueryOpts{ScopeRepo: "o/home"}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(home.Delegated) != 0 {
		t.Errorf("delegated in o/home = %v, want none (it hands work out, nothing was handed to it)", idsOf(home.Delegated))
	}
	if home.NextTotal != 1 {
		t.Errorf("next_total in o/home = %d, want 1", home.NextTotal)
	}

	whole, err := b.a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if whole.Delegated != nil {
		t.Errorf("delegated over the whole board = %v, want nil (no repo to be delegated to)", idsOf(whole.Delegated))
	}

	// A closed task is no longer in the band.
	if _, err := b.a.Done(b.handed); err != nil {
		t.Fatal(err)
	}
	worker, err = b.a.Brief(QueryOpts{ScopeRepo: "o/worker"}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(worker.Delegated); !slices.Equal(got, []string{b.handedQueued}) {
		t.Errorf("delegated after done = %v, want only %s", got, b.handedQueued)
	}
}

// The blocked band is next's other half, so it reads the repo scope by who
// works the task as well.
func TestBriefBlockedReadsTheAssigneeRepo(t *testing.T) {
	b := newAssigneeBoard(t)
	blocked := mustAdd(t, b.a, "handed, blocked", AddOpts{
		Lane: "ready", Repos: []string{"o/home"}, Epic: b.homeBox, Deps: []string{b.homeFocus},
	}).ID
	if _, _, _, err := b.a.Set(blocked, SetOpts{AssigneeRepo: strp("o/worker")}); err != nil {
		t.Fatal(err)
	}

	worker, err := b.a.Brief(QueryOpts{ScopeRepo: "o/worker"}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(worker.Blocked); !slices.Equal(got, []string{blocked}) || worker.BlockedTotal != 1 {
		t.Errorf("blocked in o/worker = %v (total %d), want [%s] and 1", got, worker.BlockedTotal, blocked)
	}
	home, err := b.a.Brief(QueryOpts{ScopeRepo: "o/home"}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(home.Blocked) != 0 || home.BlockedTotal != 0 {
		t.Errorf("blocked in o/home = %v (total %d), want none: the task is o/worker's to unblock", idsOf(home.Blocked), home.BlockedTotal)
	}
}

// outsideNext names the scope that keeps a task out of next. For a task
// another repo works that is its assignee repo, whatever its own repos say;
// in the assignee's read nothing keeps it out, though its epic is not active
// there.
func TestOutsideNextNamesTheAssigneeRepo(t *testing.T) {
	b := newAssigneeBoard(t)
	idx, err := b.a.load()
	if err != nil {
		t.Fatal(err)
	}
	task := func(id string) *core.Task {
		tk, i := idx.Find(id)
		if i < 0 {
			t.Fatalf("task %s is gone", id)
		}
		return tk
	}
	reason := func(repo, id string) string {
		o := QueryOpts{ScopeRepo: repo}
		scope, err := b.a.NextScope(o)
		if err != nil {
			t.Fatal(err)
		}
		return outsideNext(o, scope, task(id))
	}
	for _, c := range []struct{ repo, id, want string }{
		{"o/home", b.handed, "assignee-repo o/worker"},
		{"o/home", b.narrowed, "assignee-repo o/worker"},
		{"o/home", b.homeFocus, ""},
		{"o/home", b.workerFocus, "repo o/worker"},
		{"o/worker", b.handed, ""},
		{"o/worker", b.narrowed, ""},
		{"o/worker", b.handedQueued, ""},
		{"o/worker", b.homeFocus, "repo o/home"},
	} {
		if got := reason(c.repo, c.id); got != c.want {
			t.Errorf("outsideNext in %s for %s = %q, want %q", c.repo, c.id, got, c.want)
		}
	}
}
