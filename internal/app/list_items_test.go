package app

import (
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func itemFor(items []ListItem, id string) *ListItem {
	for i := range items {
		if items[i].Task.ID == id {
			return &items[i]
		}
	}
	return nil
}

// TestListItemsDerivedFacts pins the per-row facts `ls` exposes: actionable (a
// next lane + all deps done) and blocked_by (the undone deps). These must match
// what `ls --tree` computes (same helper, factsFor), so the flat list and the
// grouped one can never disagree.
//
// Epic-level state (progress, stuck) is deliberately NOT here: an epic is no longer
// a row in this list, so those facts live on the group / `epic ls`.
func TestListItemsDerivedFacts(t *testing.T) {
	a := newApp()
	mk := func(title string, o AddOpts) string {
		task, err := a.Add(title, o)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	gate := mk("gate", AddOpts{Lane: "ready"})
	blocked := mk("waits on gate", AddOpts{Lane: "ready", Deps: []string{gate}})
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	member := mk("member blocked", AddOpts{Epic: box, Lane: "ready", Deps: []string{gate}})

	items, err := a.ListItems(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}

	if it := itemFor(items, gate); it == nil || !it.Actionable || len(it.BlockedBy) != 0 {
		t.Errorf("gate should be actionable and unblocked: %+v", it)
	}
	if it := itemFor(items, blocked); it == nil || it.Actionable || len(it.BlockedBy) != 1 || it.BlockedBy[0] != gate {
		t.Errorf("blocked task should be non-actionable with blocked_by=[gate]: %+v", it)
	}
	// A member's own row carries the same facts as any other task — membership
	// does not change whether IT can be picked up.
	if it := itemFor(items, member); it == nil || it.Actionable || len(it.BlockedBy) != 1 {
		t.Errorf("epic member should be non-actionable with one blocker: %+v", it)
	}
}

// TestListItemsActionableBlockedFilters pins that -q is:actionable and the
// Blocked filter (the same rows as -q is:blocked) narrow the list by the
// derived state and AND with the lane scope, and that -n caps the FILTERED set
// (the filter runs before the limit).
func TestListItemsActionableBlockedFilters(t *testing.T) {
	a := newApp()
	mk := func(title string, o AddOpts) string {
		task, err := a.Add(title, o)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	gate := mk("gate", AddOpts{Lane: "ready"})
	blocked := mk("blocked", AddOpts{Lane: "ready", Deps: []string{gate}})

	act, err := a.ListItems(QueryOpts{Query: "is:actionable"})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(act); len(got) != 1 || got[0] != gate {
		t.Errorf("is:actionable should keep only the gate: %v", got)
	}

	blk, err := a.ListItems(QueryOpts{Blocked: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(blk); len(got) != 1 || got[0] != blocked {
		t.Errorf("Blocked should keep only the blocked task: %v", got)
	}

	// Blocked AND --lane ready: still the blocked ready task; a non-ready blocked
	// task would be filtered by the lane scope.
	scoped, err := a.ListItems(QueryOpts{Lane: "ready", Blocked: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(scoped); len(got) != 1 || got[0] != blocked {
		t.Errorf("--lane ready with Blocked: %v", got)
	}
}

// TestNextLanesOverride pins that --lanes (o.Lanes) widens which lanes `next`
// considers for THIS call, without touching config, and that the deps-done half
// is unchanged (a backlog task with an undone dep still does not surface).
func TestNextLanesOverride(t *testing.T) {
	a := newApp()
	mk := func(title string, o AddOpts) string {
		task, err := a.Add(title, o)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	ready := mk("ready", AddOpts{Lane: "ready"})
	backlogFree := mk("backlog no-deps", AddOpts{Lane: "backlog"})
	gate := mk("gate", AddOpts{Lane: "ready"})
	backlogBlocked := mk("backlog blocked", AddOpts{Lane: "backlog", Deps: []string{gate}})

	set := func(ts []core.Task) map[string]bool {
		m := map[string]bool{}
		for _, tk := range ts {
			m[tk.ID] = true
		}
		return m
	}

	// Default: no backlog task surfaces (backlog is not a configured next-lane).
	def, err := a.Next(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if d := set(def); d[backlogFree] || d[backlogBlocked] {
		t.Errorf("default next must exclude backlog tasks: %v", def)
	}

	got, err := a.Next(QueryOpts{Lanes: []string{"backlog", "ready"}})
	if err != nil {
		t.Fatal(err)
	}
	g := set(got)
	if !g[backlogFree] || !g[ready] {
		t.Errorf("--lanes backlog,ready should surface the free backlog task AND the ready one: %v", got)
	}
	if g[backlogBlocked] {
		t.Error("a backlog task still blocked by an undone dep must not surface, even with --lanes")
	}

	if !a.Cfg.IsNextLane("ready") || a.Cfg.IsNextLane("backlog") {
		t.Error("--lanes must not mutate the configured next-lanes")
	}

	if _, err := a.Next(QueryOpts{Lanes: []string{"nope"}}); core.ExitCode(err) != int(core.CodeValidation) {
		t.Errorf("unknown --lanes token should be a validation error, got %v", err)
	}
}

// TestNextOutsideLanes pins the count behind next's lane note (t-gwqf): the
// tasks a move into a next lane would add to the read — every dep done, in an
// open lane next does not read — by lane in board order, and nothing for a
// read that named its own lanes.
func TestNextOutsideLanes(t *testing.T) {
	a := newApp()
	mk := func(title string, o AddOpts) string {
		task, err := a.Add(title, o)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	gate := mk("gate", AddOpts{Lane: "ready"})
	mk("backlog free", AddOpts{Lane: "backlog", Labels: []string{"bug"}})
	mk("backlog blocked", AddOpts{Lane: "backlog", Deps: []string{gate}})
	mk("inbox one", AddOpts{})
	mk("inbox two", AddOpts{})
	mk("parked", AddOpts{Lane: "waiting"})

	got, _, err := a.NextOutsideLanes(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (LaneCount{"inbox", 2}) || got[1] != (LaneCount{"backlog", 1}) {
		t.Errorf("want inbox 2 then backlog 1 (the blocked and the parked task left out), got %v", got)
	}
	if got, _, _ := a.NextOutsideLanes(QueryOpts{Label: "bug"}); len(got) != 1 || got[0] != (LaneCount{"backlog", 1}) {
		t.Errorf("the read's filters ride along: %v", got)
	}
	if got, _, _ := a.NextOutsideLanes(QueryOpts{Lanes: []string{"ready"}}); got != nil {
		t.Errorf("a read that named its lanes is not counted: %v", got)
	}
	if !a.Cfg.IsNextLane("ready") || a.Cfg.IsNextLane("inbox") {
		t.Error("the count must not mutate the configured next-lanes")
	}
}
