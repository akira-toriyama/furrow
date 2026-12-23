package app

import (
	"slices"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// groupIDs names the groups a Tree call produced, in order, using "(none)" for
// the trailing unfiled group — so a test can assert the ORDER, which is the one
// property a map-backed implementation would get wrong intermittently.
func taskTitles(g TreeGroup) []string {
	out := make([]string, 0, len(g.Tasks))
	for _, n := range g.Tasks {
		out = append(out, n.Task.Title)
	}
	return out
}

func findGroup(gs []TreeGroup, id string) *TreeGroup {
	for i := range gs {
		if gs[i].Epic != nil && gs[i].Epic.ID == id {
			return &gs[i]
		}
	}
	return nil
}

// The tree groups tasks by epic and orders the groups as `epic ls` orders its
// rows — lane by lane, by id inside a lane — then the unfiled tasks. That order
// must be total: a tie would make two runs print differently. The rows of
// `epic ls` are asked too: the tree once carried a rank of its own, and one
// board printed in two orders (t-bt89).
func TestTreeGroupsAndOrder(t *testing.T) {
	a := newApp()
	active := mustEpic(t, a, "active epic", EpicAddOpts{Repos: []string{"o/r"}})
	other := mustEpic(t, a, "other epic", EpicAddOpts{})
	later := mustEpic(t, a, "later epic", EpicAddOpts{})
	closed := mustEpic(t, a, "closed epic", EpicAddOpts{})
	if later < other {
		other, later = later, other
	}
	mustActivate(t, a, active)
	if _, _, err := epicDone(a, closed, ""); err != nil {
		t.Fatal(err)
	}

	mustAdd(t, a, "in active", AddOpts{Epic: active})
	mustAdd(t, a, "in other", AddOpts{Epic: other})
	mustAdd(t, a, "in later", AddOpts{Epic: later})
	mustAdd(t, a, "in closed", AddOpts{Epic: closed})
	mustAdd(t, a, "unfiled", AddOpts{NoEpic: true}) // meant unfiled; inheritance would file it under the active epic

	groups, err := a.Tree(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	got := idsOf(groups)
	want := []string{active, other, later, closed, "(none)"}
	if len(got) != len(want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("group %d = %s, want %s (active, someday by id, achieved, unfiled)", i, got[i], want[i])
		}
	}
	rows, err := a.EpicList(EpicQueryOpts{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if ls := idsOf(rows); !slices.Equal(ls, want[:len(want)-1]) {
		t.Errorf("epic ls --all = %v, want the tree's order %v", ls, want[:len(want)-1])
	}
	if g := findGroup(groups, active); g == nil || !g.Active {
		t.Error("the active epic's group must report Active")
	}
}

// An unfiled task is drawn in a trailing "(none)" group, never dropped. A tree
// that showed fewer tasks than the same flags without --tree would be worse than
// one with an extra group, and unfiled tasks are a lint error the reader has to
// be able to SEE in order to fix. So is a task whose epic does not exist, which
// a hand edit or a merge can leave: `ls` lists it, and no other group can.
func TestTreeKeepsUnfiledTasks(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "orphan", AddOpts{})
	mustAdd(t, a, "stray", AddOpts{})
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	idx.Tasks[slices.IndexFunc(idx.Tasks, func(t core.Task) bool { return t.Title == "stray" })].Epic = "e-gone"
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	listed, err := a.List(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}

	groups, err := a.Tree(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Epic != nil {
		t.Fatalf("want a single unfiled group, got %v", idsOf(groups))
	}
	if titles := taskTitles(groups[0]); len(listed) != 2 || !slices.Equal(titles, []string{"orphan", "stray"}) {
		t.Errorf("unfiled group = %v, want [orphan stray], the %d tasks ls lists", titles, len(listed))
	}
	if groups[0].Progress != nil {
		t.Error("the unfiled group must carry no progress — 'not in an epic' is not progress toward anything")
	}
}

// Progress is computed over the FULL index, never the filtered set: a read filter
// that hides some members must not make an epic look finished. This is the
// regression that matters most about the roll-up, and it is easy to reintroduce
// by counting the rows you are about to draw.
func TestTreeProgressIgnoresTheReadFilter(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	mustAdd(t, a, "m1", AddOpts{Epic: box, Lane: "ready"})
	m2 := mustAdd(t, a, "m2", AddOpts{Epic: box, Lane: "ready"})
	mustAdd(t, a, "m3", AddOpts{Epic: box, Lane: "ready"})
	if _, err := a.Done(m2.ID); err != nil {
		t.Fatal(err)
	}

	groups, err := a.Tree(QueryOpts{Lane: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	g := findGroup(groups, box)
	if g == nil {
		t.Fatal("epic group missing")
	}
	if len(g.Tasks) != 2 {
		t.Errorf("drawn tasks = %d, want 2 (the filter applies to the drawing)", len(g.Tasks))
	}
	if g.Progress == nil || g.Progress.Done != 1 || g.Progress.Total != 3 {
		t.Errorf("progress = %+v, want {Done:1 Total:3} over the FULL index", g.Progress)
	}
}

// An epic `next` reads with open members but not one actionable is stuck — the
// state next structurally cannot show (it would just return empty, which reads
// as "nothing to do" rather than "everything here is blocked"). The same shape
// in an epic next does not read is an epic waiting its turn.
func TestTreeStuck(t *testing.T) {
	a := newApp()
	gate := mustAdd(t, a, "gate", AddOpts{Lane: "backlog"}) // backlog is not a next lane
	stuck := mustEpic(t, a, "stuck epic", EpicAddOpts{Repos: []string{"o/s"}})
	mustAdd(t, a, "blocked member", AddOpts{Epic: stuck, Lane: "ready", Deps: []string{gate.ID}})
	mustActivate(t, a, stuck)
	parked := mustEpic(t, a, "parked epic", EpicAddOpts{Repos: []string{"o/p"}})
	mustAdd(t, a, "blocked member", AddOpts{Epic: parked, Lane: "ready", Deps: []string{gate.ID}})

	// Active too: without that, "not read by next" alone would explain the
	// missing flag and the actionable member would be untested.
	live := mustEpic(t, a, "live epic", EpicAddOpts{Repos: []string{"o/l"}})
	mustAdd(t, a, "ready member", AddOpts{Epic: live, Lane: "ready"})
	mustActivate(t, a, live)

	empty := mustEpic(t, a, "empty epic", EpicAddOpts{})

	groups, err := a.Tree(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if g := findGroup(groups, stuck); g == nil || !g.Stuck {
		t.Error("an active epic whose only open member is blocked must be stuck")
	}
	if g := findGroup(groups, parked); g == nil || g.Stuck {
		t.Error("the same epic, not read by next, must NOT be stuck — it is waiting its turn")
	}
	if g := findGroup(groups, live); g == nil || g.Stuck {
		t.Error("an active epic with an actionable member must NOT be stuck")
	}
	// An empty epic has a group only when it is named.
	groups, err = a.Tree(QueryOpts{Epic: empty})
	if err != nil {
		t.Fatal(err)
	}
	if g := findGroup(groups, empty); g == nil || g.Stuck {
		t.Error("an empty epic must NOT be stuck — declaring it before filling it is legitimate")
	}
}

// An epic none of whose tasks match has no group, whether it is empty, closed
// or its tasks are filtered out, and -n counts the groups that are left. The
// epic -e names keeps its group with nothing in it.
func TestTreeLeavesOutEpicsWithNoMatch(t *testing.T) {
	a := newApp()
	// Active, so its lane sorts first: a cap that still counted it would spend
	// its one group on a heading.
	empty := mustEpic(t, a, "empty", EpicAddOpts{Repos: []string{"o/e"}})
	mustActivate(t, a, empty)
	parked := mustEpic(t, a, "holds a backlog task", EpicAddOpts{})
	mustAdd(t, a, "later", AddOpts{Epic: parked, Lane: "backlog"})
	live := mustEpic(t, a, "holds a ready task", EpicAddOpts{})
	mustAdd(t, a, "now", AddOpts{Epic: live, Lane: "ready"})
	closed := mustEpic(t, a, "closed", EpicAddOpts{})
	finished := mustAdd(t, a, "finished", AddOpts{Epic: closed})
	if _, err := a.Done(finished.ID); err != nil {
		t.Fatal(err)
	}
	mustEpicDone(t, a, closed)

	for _, c := range []struct {
		name string
		o    QueryOpts
		want []string
	}{
		{"a filter", QueryOpts{Lane: "ready"}, []string{live}},
		{"-n", QueryOpts{Lane: "ready", Limit: 1}, []string{live}},
		{"the open tasks", QueryOpts{OpenOnly: true}, slices.Sorted(slices.Values([]string{parked, live}))},
		{"the done tasks", QueryOpts{Lane: "done"}, []string{closed}},
		{"-e on an empty epic", QueryOpts{Epic: empty}, []string{empty}},
		{"-e under a filter that matches none", QueryOpts{Epic: parked, Lane: "ready"}, []string{parked}},
	} {
		groups, err := a.Tree(c.o)
		if err != nil {
			t.Fatal(err)
		}
		if got := idsOf(groups); !slices.Equal(got, c.want) {
			t.Errorf("%s: groups = %v, want %v", c.name, got, c.want)
		}
	}
}

// ls --tree -e <epic> narrows to one group, and drops the unfiled group: the
// reader asked about one epic, not about the backlog of unfiled work.
func TestTreeSingleEpic(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "the epic", EpicAddOpts{})
	other := mustEpic(t, a, "another epic", EpicAddOpts{})
	mustAdd(t, a, "member", AddOpts{Epic: box})
	mustAdd(t, a, "elsewhere", AddOpts{Epic: other})
	mustAdd(t, a, "unfiled", AddOpts{})

	groups, err := a.Tree(QueryOpts{Epic: box})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(groups); len(got) != 1 || got[0] != box {
		t.Fatalf("groups = %v, want just %s", got, box)
	}

	// The reference resolves the same ways -e does: a title substring works too.
	byTitle, err := a.Tree(QueryOpts{Epic: "the epic"})
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(byTitle); len(got) != 1 || got[0] != box {
		t.Errorf("title-substring reference = %v, want just %s", got, box)
	}

	// An unknown reference is an error, never an empty tree that reads like "this
	// epic has nothing in it".
	if _, err := a.Tree(QueryOpts{Epic: "no-such-epic"}); err == nil {
		t.Error("an unknown epic reference must fail, not draw an empty tree")
	}
}

// -n caps the number of GROUPS, never the tasks: a limit that truncated
// mid-group would silently amputate members from an epic it did show.
func TestTreeLimitCapsGroups(t *testing.T) {
	a := newApp()
	for _, name := range []string{"epic a", "epic b", "epic c"} {
		id := mustEpic(t, a, name, EpicAddOpts{})
		mustAdd(t, a, name+" m1", AddOpts{Epic: id})
		mustAdd(t, a, name+" m2", AddOpts{Epic: id})
	}
	groups, err := a.Tree(QueryOpts{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(groups))
	}
	for _, g := range groups {
		if len(g.Tasks) != 2 {
			t.Errorf("group %s drew %d tasks, want both members (the limit caps groups, not tasks)", g.Epic.ID, len(g.Tasks))
		}
	}
}

// ★ is the TASK-level predicate and is deliberately NOT epic-scoped, so it stays
// a strict superset of what `next` hands you. A glyph whose meaning shifted with
// whichever epic happens to be open could not be read at a glance.
func TestTreeStarIsNotEpicScoped(t *testing.T) {
	a := newApp()
	active := mustEpic(t, a, "active epic", EpicAddOpts{Repos: []string{"o/r"}})
	other := mustEpic(t, a, "other epic", EpicAddOpts{})
	mustActivate(t, a, active)
	mustAdd(t, a, "in active", AddOpts{Epic: active, Lane: "ready"})
	mustAdd(t, a, "in other", AddOpts{Epic: other, Lane: "ready"})

	groups, err := a.Tree(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	g := findGroup(groups, other)
	if g == nil || len(g.Tasks) != 1 {
		t.Fatal("other epic's member missing")
	}
	if !g.Tasks[0].Actionable {
		t.Error("a ready task outside the active epic must still be ★ — ls is the board-wide view")
	}
}
