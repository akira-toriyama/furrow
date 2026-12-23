package app

import (
	"slices"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic's repos come from its tasks in two sets (core.EpicRepos), and every
// reader takes one of them. The tests in this file each build the state where
// the two sets DIFFER — a repo whose work is over — and pin which one the
// reader takes: read by the other set, each of them fails.

func wantClash(t *testing.T, err error, repo, holder string) {
	t.Helper()
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindEpicActiveClash {
		t.Fatalf("want epic-active-clash, got %v", err)
	}
	d, _ := fe.Details.(map[string]any)
	if held, _ := d["held"].(map[string][]string); len(held) != 1 || !slices.Equal(held[repo], []string{holder}) {
		t.Errorf("held = %v, want only %s by %s", d["held"], repo, holder)
	}
}

// The active lane's limit (here one epic per repo) counts the repos the epics are
// USING: a second epic for a repo is refused while a task of the first is
// unfinished there, and let in once that task is done or shelved. A waiting
// task is work in progress and keeps the slot.
func TestActivationCountsTheReposOfUnfinishedTasks(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			for _, c := range []struct {
				lane  string
				frees bool
			}{{"done", true}, {"icebox", true}, {"waiting", false}, {"backlog", false}} {
				a, _ := newAppWith(append(opts, activeLimit(1))...)
				holder := mustEpic(t, a, "holder", EpicAddOpts{})
				work := mustMember(t, a, holder, "ready", "o/r")
				mustActivate(t, a, holder)
				next := mustEpicIn(t, a, "next", "o/r")

				_, _, _, err := epicActivate(a, next, "")
				wantClash(t, err, "o/r", holder)

				if _, err := a.Move(work.ID, c.lane); err != nil {
					t.Fatal(err)
				}
				_, _, _, err = epicActivate(a, next, "")
				if c.frees && err != nil {
					t.Errorf("the holder's task is in %s, so o/r is free: activation refused: %v", c.lane, err)
				}
				if !c.frees {
					wantClash(t, err, "o/r", holder)
				}
			}
		})
	}
}

// The epic that ENTERS is counted the same way: its finished work in a repo
// another epic is using does not keep it out.
func TestActivationCountsTheEnteringEpicBySlotToo(t *testing.T) {
	a := newExclusiveApp()
	holder := mustEpicIn(t, a, "holder", "o/r")
	mustActivate(t, a, holder)
	next := mustEpic(t, a, "next", EpicAddOpts{})
	mustMember(t, a, next, "done", "o/r")
	mustMember(t, a, next, "ready", "o/x")
	if got := epicReposOf(t, a, next); !slices.Equal(got.Slot, []string{"o/x"}) || !slices.Equal(got.Member, []string{"o/r", "o/x"}) {
		t.Fatalf("fixture: next = %+v, want Slot [o/x] and Member [o/r o/x]", got)
	}
	if _, _, _, err := epicActivate(a, next, ""); err != nil {
		t.Errorf("next is finished with o/r and uses o/x alone: activation refused: %v", err)
	}
}

// A task in an [epic].dropped_task_lanes lane holds no slot, whatever
// ignore_task_lanes says: a board names its `bin` once. On a board that drops no
// lane it is a parked task like any other, and holds one.
func TestDroppedTaskLanesHoldNoSlot(t *testing.T) {
	noIgnore := withCfg(func(c *config.Config) { c.EpicIgnoreTaskLanes = map[string]bool{} })
	noDropped := withCfg(func(c *config.Config) { c.EpicDroppedTaskLanes = map[string]bool{} })
	for _, c := range []struct {
		name string
		opts []appOpt
		held bool
	}{
		{"the shipped lists", []appOpt{withBin()}, false},
		{"ignore_task_lanes emptied", []appOpt{withBin(), noIgnore}, false},
		{"dropped_task_lanes emptied", []appOpt{withBin(), noDropped}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newAppWith(append(c.opts, activeLimit(1))...)
			holder := mustEpic(t, a, "holder", EpicAddOpts{})
			mustMember(t, a, holder, "bin", "o/r")
			mustActivate(t, a, holder)
			next := mustEpicIn(t, a, "next", "o/r")
			_, _, _, err := epicActivate(a, next, "")
			if c.held {
				wantClash(t, err, "o/r", holder)
			} else if err != nil {
				t.Errorf("a dropped task holds no slot: %v", err)
			}
		})
	}
}

// [epic].ignore_task_lanes is the board's: with the list emptied, a shelved
// task keeps its repo's slot.
func TestIgnoreTaskLanesDecideWhichTasksHoldASlot(t *testing.T) {
	a, _ := newAppWith(activeLimit(1), withCfg(func(c *config.Config) { c.EpicIgnoreTaskLanes = map[string]bool{} }))
	holder := mustEpic(t, a, "holder", EpicAddOpts{})
	mustMember(t, a, holder, "icebox", "o/r")
	mustActivate(t, a, holder)
	next := mustEpicIn(t, a, "next", "o/r")
	_, _, _, err := epicActivate(a, next, "")
	wantClash(t, err, "o/r", holder)

	// The done lane is passed over whatever the list says.
	b, _ := newAppWith(activeLimit(1), withCfg(func(c *config.Config) { c.EpicIgnoreTaskLanes = map[string]bool{} }))
	holder = mustEpic(t, b, "holder", EpicAddOpts{})
	mustMember(t, b, holder, "done", "o/r")
	mustActivate(t, b, holder)
	next = mustEpicIn(t, b, "next", "o/r")
	if _, _, _, err := epicActivate(b, next, ""); err != nil {
		t.Errorf("a done task holds no slot on any board: %v", err)
	}
}

// An epic that uses no repo takes no slot, so it enters the active lane
// freely: one with no task at all, and one whose tasks are all drafts — beside
// each other, and beside an epic that is using a repo.
func TestAnEpicWithNoRepoEntersTheActiveLane(t *testing.T) {
	a := newExclusiveApp()
	using := mustEpicIn(t, a, "using", "o/r")
	empty := mustEpic(t, a, "no task", EpicAddOpts{})
	drafts := mustEpic(t, a, "drafts", EpicAddOpts{})
	mustMember(t, a, drafts, "ready")
	if got := epicReposOf(t, a, drafts); len(got.Slot) != 0 || len(got.Member) != 0 {
		t.Fatalf("fixture: an epic of drafts has repos %+v", got)
	}
	for _, id := range []string{using, empty, drafts} {
		if _, _, _, err := epicActivate(a, id, ""); err != nil {
			t.Errorf("activate %s: %v", id, err)
		}
	}
}

// next's scope is the active epics USING the read's repo. An active epic
// whose work there is done is not that repo's focus, though it still belongs
// to it.
func TestNextScopeTakesTheEpicsUsingTheRepo(t *testing.T) {
	a := newExclusiveApp()
	e := mustEpic(t, a, "half done", EpicAddOpts{})
	mustMember(t, a, e, "done", "o/r")
	mustMember(t, a, e, "ready", "o/x")
	mustActivate(t, a, e)

	scope, err := a.NextScope(QueryOpts{Repo: "o/x"})
	if err != nil || !scope.Active[e] {
		t.Errorf("scope of o/x = %+v (%v), want %s: it has unfinished work there", scope, err, e)
	}
	scope, err = a.NextScope(QueryOpts{Repo: "o/r"})
	if err != nil || !scope.Engaged || len(scope.Active) != 0 {
		t.Errorf("scope of o/r = %+v (%v), want engaged and empty: the epic's work there is done", scope, err)
	}
	// A read of the whole board takes every active epic, whatever it uses.
	scope, err = a.NextScope(QueryOpts{})
	if err != nil || !scope.Active[e] {
		t.Errorf("board-wide scope = %+v (%v), want %s", scope, err, e)
	}
}

// -r, brief's header and revisit's scope ask which epics BELONG to the repo:
// an active epic whose every task is done uses no repo, and it is the one
// those reads must keep showing, because closing it is the next move.
func TestAFinishedActiveEpicStaysInItsReposReads(t *testing.T) {
	a := newExclusiveApp()
	e := mustEpic(t, a, "finished", EpicAddOpts{})
	mustMember(t, a, e, "done", "o/r")
	mustActivate(t, a, e)
	if got := epicReposOf(t, a, e); len(got.Slot) != 0 || !slices.Equal(got.Member, []string{"o/r"}) {
		t.Fatalf("fixture: %+v, want no Slot and Member [o/r]", got)
	}

	items, err := a.EpicList(EpicQueryOpts{Repo: "o/r"})
	if err != nil || len(items) != 1 || items[0].Epic.ID != e {
		t.Errorf("epic ls -r o/r = %+v (%v), want %s", items, err, e)
	}
	if len(items) == 1 && (len(items[0].Repos.Slot) != 0 || !slices.Equal(items[0].Repos.Member, []string{"o/r"})) {
		t.Errorf("the row's repos = %+v, want no Slot and Member [o/r]", items[0].Repos)
	}
	if items, _ := a.EpicList(EpicQueryOpts{Repo: "o/elsewhere"}); len(items) != 0 {
		t.Errorf("epic ls -r o/elsewhere = %+v, want none", items)
	}

	b, err := a.Brief(QueryOpts{Repo: "o/r"}, 3, 30)
	if err != nil || len(b.Active) != 1 || b.Active[0].Epic.ID != e {
		t.Fatalf("brief -r o/r: active = %+v (%v), want %s", b.Active, err, e)
	}

	rs, err := a.RevisitEpics(QueryOpts{Repo: "o/r"}, 30)
	if err != nil || len(rs) != 1 || rs[0].Epic.ID != e || rs[0].Reasons[0].Code != core.RevisitEpicAllDone {
		t.Errorf("revisit --epics -r o/r = %+v (%v), want %s with epic-all-done", rs, err, e)
	}
	rs, err = a.RevisitEpics(QueryOpts{ScopeRepo: "o/r"}, 30)
	if err != nil || len(rs) != 1 || rs[0].Epic.ID != e {
		t.Errorf("revisit --epics in o/r's checkout = %+v (%v), want %s", rs, err, e)
	}
}

// Closing an epic whose every task is done still answers for its repos: the
// move reports them, the previous epic in them is named, and the declared
// successor is proposed. Read by the repos the epic was USING, the close would
// free nothing and propose nothing.
func TestClosingAFinishedEpicProposesForItsMemberRepos(t *testing.T) {
	a, clk := newAppWith(activeLimit(1), at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	before := mustEpicIn(t, a, "before", "o/r")
	activateAndLeave(t, a, before)
	clk.t = clk.t.Add(time.Hour)

	e := mustEpic(t, a, "finished", EpicAddOpts{})
	mustMember(t, a, e, "done", "o/r")
	// The plan's own work in o/r is shelved: it belongs there and uses nothing.
	after := mustEpic(t, a, "after", EpicAddOpts{})
	mustMember(t, a, after, "icebox", "o/r")
	mustSetSuccessor(t, a, e, after)
	mustActivate(t, a, e)

	res, err := a.EpicDone(e, EpicMoveOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Moved[0].MemberRepos; !slices.Equal(got, []string{"o/r"}) {
		t.Errorf("the move's MemberRepos = %v, want [o/r]", got)
	}
	if prev, held := a.PreviousActiveSuggest(e); prev == nil || prev.ID != before || held != nil {
		t.Errorf("previous = %+v, held = %v; want %s", prev, held, before)
	}
	s := a.SuccessorSuggest(e)
	if s == nil || s.ID != after || s.Reason != "" {
		t.Fatalf("successor = %+v, want %s proposed plainly", s, after)
	}
	// The plan covers o/r — by belonging to it — so nothing is left for the
	// previous line.
	if !a.SuccessorSpans(s, res.Moved[0].MemberRepos) {
		t.Errorf("the successor belongs to o/r and must span it")
	}
	if got := a.UncoveredRepos(s, res.Moved[0].MemberRepos); len(got) != 0 {
		t.Errorf("uncovered = %v, want none: the successor belongs to o/r", got)
	}
}

// The four reads of the previous suggestion, each in the state that tells its
// two sets apart.
func TestPreviousReadsPlaceByMembersAndUseBySlot(t *testing.T) {
	start := time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)

	// Who holds a repo is told by Slot: an active epic that is finished with
	// o/r does not hold it, so the epic that was there before can return.
	t.Run("an active epic finished with the repo does not hold it", func(t *testing.T) {
		a, _ := newAppWith(activeLimit(1), at(start))
		cand := mustEpicIn(t, a, "candidate", "o/r")
		activateAndLeave(t, a, cand)
		over := mustEpic(t, a, "over in o/r", EpicAddOpts{})
		mustMember(t, a, over, "done", "o/r")
		mustMember(t, a, over, "ready", "o/x")
		mustActivate(t, a, over)
		left := mustEpicIn(t, a, "left", "o/r")

		prev, held := a.PreviousActiveSuggest(left)
		if prev == nil || prev.ID != cand || held != nil {
			t.Fatalf("previous = %+v, held = %v; want %s, and o/r not held", prev, held, cand)
		}
		if _, _, _, err := epicActivate(a, cand, ""); err != nil {
			t.Errorf("the epic named must be one the active lane takes: %v", err)
		}
	})

	// An epic in the active lane is nowhere to return to. One that is finished
	// with the freed repo belongs to it and does not hold it, so its slots do
	// not rule it out: at work elsewhere it would be named as waiting on its
	// own slot, and finished everywhere as the epic to move to the lane it is
	// in.
	t.Run("an active epic is no candidate", func(t *testing.T) {
		for _, elsewhere := range []string{"ready", "done"} {
			a, _ := newAppWith(activeLimit(1), at(start))
			over := mustEpic(t, a, "over in o/r", EpicAddOpts{})
			mustMember(t, a, over, "done", "o/r")
			mustMember(t, a, over, elsewhere, "o/x")
			mustActivate(t, a, over)
			left := mustEpicIn(t, a, "left", "o/r")

			prev, held := a.PreviousActiveSuggest(left)
			if waiting := a.PreviousWaitingAmong(left, nil); prev != nil || held != nil || waiting != nil {
				t.Errorf("its work in o/x is %s: previous = %+v, held = %v, waiting = %+v; want none", elsewhere, prev, held, waiting)
			}
		}
	})

	// Which epics are candidates is told by Member: one whose work in the
	// freed repo is done still has its place there.
	t.Run("a candidate finished with the repo is still its epic", func(t *testing.T) {
		a, _ := newAppWith(activeLimit(1), at(start))
		cand := mustEpic(t, a, "candidate", EpicAddOpts{})
		mustMember(t, a, cand, "done", "o/r")
		mustMember(t, a, cand, "ready", "o/x")
		activateAndLeave(t, a, cand)
		left := mustEpicIn(t, a, "left", "o/r")

		if prev, _ := a.PreviousActiveSuggest(left); prev == nil || prev.ID != cand {
			t.Fatalf("previous = %+v, want %s", prev, cand)
		}
	})

	// Which repos a candidate NEEDS is told by Slot: a held repo it is
	// finished with does not keep it from opening.
	t.Run("a candidate needs only the repos it is using", func(t *testing.T) {
		a, _ := newAppWith(activeLimit(1), at(start))
		cand := mustEpic(t, a, "candidate", EpicAddOpts{})
		mustMember(t, a, cand, "ready", "o/r")
		mustMember(t, a, cand, "done", "o/x")
		activateAndLeave(t, a, cand)
		holder := mustEpicIn(t, a, "holder of o/x", "o/x")
		mustActivate(t, a, holder)
		left := mustEpicIn(t, a, "left", "o/r")

		prev, _ := a.PreviousActiveSuggest(left)
		if prev == nil || prev.ID != cand || a.PreviousWaitingAmong(left, nil) != nil {
			t.Fatalf("previous = %+v, waiting = %+v; want %s and nothing waiting", prev, a.PreviousWaitingAmong(left, nil), cand)
		}
		if _, _, _, err := epicActivate(a, cand, ""); err != nil {
			t.Errorf("the epic named must be one the active lane takes: %v", err)
		}
	})
}

// A declared successor is judged for the slot as its move will be: by the
// repos it is USING. One that is finished with a held repo is proposed
// plainly.
func TestSuccessorIsSlotHeldByTheReposItUses(t *testing.T) {
	a := newExclusiveApp()
	closing := mustEpicIn(t, a, "closing", "o/c")
	next := mustEpic(t, a, "next", EpicAddOpts{})
	mustMember(t, a, next, "done", "o/r")
	mustMember(t, a, next, "ready", "o/x")
	mustSetSuccessor(t, a, closing, next)
	holder := mustEpicIn(t, a, "holder of o/r", "o/r")
	mustActivate(t, a, holder)

	if s := a.SuccessorSuggest(closing); s == nil || s.ID != next || s.Reason != "" {
		t.Fatalf("successor = %+v, want %s proposed plainly", s, next)
	}
	other := mustEpicIn(t, a, "holder of o/x", "o/x")
	mustActivate(t, a, other)
	if s := a.SuccessorSuggest(closing); s == nil || s.Reason != SuccessorSlotHeld || len(s.Held) != 1 || !slices.Equal(s.Held["o/x"], []string{other}) {
		t.Fatalf("successor = %+v, want slot-held on o/x by %s alone", s, other)
	}
}

// brief names a closed epic's plan while nothing is active, for the repo the
// DECLARER belongs to and the proposed epic belongs to. Each side is told by
// Member here: the declarer is closed with its task done, and the successor's
// only task in the repo is done.
func TestBriefNamesAPlanByWhereItsEpicsBelong(t *testing.T) {
	a := newExclusiveApp()
	closing := mustEpic(t, a, "closing", EpicAddOpts{})
	mustMember(t, a, closing, "done", "o/r")
	next := mustEpic(t, a, "next", EpicAddOpts{})
	mustMember(t, a, next, "done", "o/r")
	mustSetSuccessor(t, a, closing, next)
	mustEpicDone(t, a, closing)

	b, err := a.Brief(QueryOpts{Repo: "o/r"}, 3, 30)
	if err != nil || b.Successor == nil || b.Successor.ID != next {
		t.Fatalf("brief -r o/r: successor = %+v (%v), want %s", b.Successor, err, next)
	}
	if b, _ := a.Brief(QueryOpts{Repo: "o/elsewhere"}, 3, 30); b.Successor != nil {
		t.Errorf("brief -r o/elsewhere names %+v, a plan that is none of its own", b.Successor)
	}
}

// A plain add files under the active epic USING the checkout's repo. Read by
// where an epic belongs, the task would land under an epic whose work in this
// repo is over.
func TestAddInheritsTheEpicUsingTheScopeRepo(t *testing.T) {
	scoped := func(t *testing.T) *App {
		t.Helper()
		a := newExclusiveApp()
		a.DefaultRepo, a.AutoFilter = "o/r", true
		return a
	}
	added := func(t *testing.T, a *App) string {
		t.Helper()
		return mustAdd(t, a, "captured", AddOpts{}).Epic
	}

	t.Run("the one using it", func(t *testing.T) {
		a := scoped(t)
		here := mustEpicIn(t, a, "here", "o/r")
		elsewhere := mustEpicIn(t, a, "elsewhere", "o/x")
		mustActivate(t, a, here)
		mustActivate(t, a, elsewhere)
		if got := added(t, a); got != here {
			t.Errorf("filed under %q, want %s", got, here)
		}
		// It has work going on, so it takes a task whatever repo that names.
		if got := mustAdd(t, a, "captured", AddOpts{Repos: []string{"o/new"}}).Epic; got != here {
			t.Errorf("a task of another repo is filed under %q, want %s", got, here)
		}
	})
	t.Run("not one that is finished with it", func(t *testing.T) {
		a := scoped(t)
		over := mustEpic(t, a, "over here", EpicAddOpts{})
		mustMember(t, a, over, "done", "o/r")
		mustMember(t, a, over, "ready", "o/x")
		mustActivate(t, a, over)
		if got := added(t, a); got != "" {
			t.Errorf("filed under %q, want unfiled: the epic uses o/x alone", got)
		}
	})
	// The one way in for a new epic's FIRST task: the board's only active
	// epic, while it uses no repo.
	t.Run("the only active epic, while it uses no repo", func(t *testing.T) {
		a := scoped(t)
		fresh := mustEpic(t, a, "fresh", EpicAddOpts{})
		mustActivate(t, a, fresh)
		if got := added(t, a); got != fresh {
			t.Errorf("filed under %q, want %s", got, fresh)
		}
		// The task gave the epic its repo, so the next one matches by it.
		if got := added(t, a); got != fresh {
			t.Errorf("the second task filed under %q, want %s", got, fresh)
		}
	})
	// An epic whose work is all done uses no repo either, and belongs to the
	// repos its tasks name: it takes the next task of one of those, and no
	// other repo's. Asked of the task, whatever checkout files it, and of each
	// task of a batch on its own.
	t.Run("the only active epic, with its work finished", func(t *testing.T) {
		for _, scope := range []string{"o/r", "o/x", ""} {
			a := newExclusiveApp()
			a.DefaultRepo, a.AutoFilter = scope, scope != ""
			over := mustEpic(t, a, "over", EpicAddOpts{})
			mustMember(t, a, over, "done", "O/X")
			mustActivate(t, a, over)
			got, err := a.AddMany([]AddSpec{
				{Title: "no repo named"},
				{Title: "its repo", AddOpts: AddOpts{Repos: []string{"o/x"}}},
				{Title: "another repo", AddOpts: AddOpts{Repos: []string{"o/y"}}},
				{Title: "both", AddOpts: AddOpts{Repos: []string{"o/x", "o/y"}}},
				{Title: "a draft", AddOpts: AddOpts{Draft: true}},
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range []bool{scope == "o/x", true, false, true, false} {
				if in := got[i].Epic == over; in != want || !in && got[i].Epic != "" {
					t.Errorf("scope %q: %s is filed under %q, want in the finished epic %v", scope, got[i].Title, got[i].Epic, want)
				}
			}
		}
	})
	t.Run("the only active epic, with no task, for any repo", func(t *testing.T) {
		for _, repo := range []string{"o/r", "o/x"} {
			a := scoped(t)
			fresh := mustEpic(t, a, "fresh", EpicAddOpts{})
			mustActivate(t, a, fresh)
			if got := mustAdd(t, a, "captured", AddOpts{Repos: []string{repo}}).Epic; got != fresh {
				t.Errorf("a first task of %s is filed under %q, want %s", repo, got, fresh)
			}
		}
	})
	t.Run("not between two active epics that use no repo", func(t *testing.T) {
		a := scoped(t)
		mustActivate(t, a, mustEpic(t, a, "one", EpicAddOpts{}))
		mustActivate(t, a, mustEpic(t, a, "two", EpicAddOpts{}))
		if got := added(t, a); got != "" {
			t.Errorf("filed under %q, want unfiled: furrow never guesses between two", got)
		}
	})
	t.Run("not when a second epic is active", func(t *testing.T) {
		a := scoped(t)
		fresh := mustEpic(t, a, "fresh", EpicAddOpts{})
		elsewhere := mustEpicIn(t, a, "elsewhere", "o/x")
		mustActivate(t, a, fresh)
		mustActivate(t, a, elsewhere)
		if got := added(t, a); got != "" {
			t.Errorf("filed under %q, want unfiled: furrow never guesses between two", got)
		}
	})
	t.Run("not the only active epic when it uses another repo", func(t *testing.T) {
		a := scoped(t)
		elsewhere := mustEpicIn(t, a, "elsewhere", "o/x")
		mustActivate(t, a, elsewhere)
		if got := added(t, a); got != "" {
			t.Errorf("filed under %q, want unfiled", got)
		}
	})
}

// lint reads the same lanes the move does: a shelved task holds no slot, so
// two active epics, one of them shelved in the repo, are no epic-multi-active
// — until the board empties [epic].ignore_task_lanes.
func TestLintCountsSlotsByTheBoardsIgnoredLanes(t *testing.T) {
	multiActive := func(t *testing.T, a *App) int {
		t.Helper()
		ps, err := a.Lint()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, p := range ps {
			if p.Code == "epic-multi-active" {
				n++
			}
		}
		return n
	}
	build := func(t *testing.T, opts ...appOpt) *App {
		t.Helper()
		a, _ := newAppWith(append(opts, activeLimit(1))...)
		one := mustEpicIn(t, a, "one", "o/r")
		two := mustEpic(t, a, "two", EpicAddOpts{})
		mustActivate(t, a, one)
		mustActivate(t, a, two)
		mustMember(t, a, two, "icebox", "o/r")
		return a
	}
	if n := multiActive(t, build(t)); n != 0 {
		t.Errorf("a shelved task holds no slot: %d epic-multi-active", n)
	}
	emptied := withCfg(func(c *config.Config) { c.EpicIgnoreTaskLanes = map[string]bool{} })
	if n := multiActive(t, build(t, emptied)); n != 1 {
		t.Errorf("with ignore_task_lanes emptied the shelved task holds o/r: %d epic-multi-active, want 1", n)
	}
}

// A write to a task is never refused for the slot rule, and the state it can
// reach — two active epics using one repo — is lint's to report.
func TestATaskWriteCanPutTwoActiveEpicsInOneRepo(t *testing.T) {
	a := newExclusiveApp()
	one := mustEpicIn(t, a, "one", "o/r")
	two := mustEpicIn(t, a, "two", "o/x")
	mustActivate(t, a, one)
	mustActivate(t, a, two)
	mustMember(t, a, two, "ready", "o/r")

	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	var got []core.Problem
	for _, p := range ps {
		if p.Code == "epic-multi-active" {
			got = append(got, p)
		}
	}
	if len(got) != 1 || got[0].ID != "o/r" {
		t.Errorf("epic-multi-active = %+v, want one for o/r", got)
	}
}
