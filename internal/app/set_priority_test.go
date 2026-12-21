package app

import (
	"slices"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func TestSetPriorityAbsolute(t *testing.T) {
	a := newApp()
	tk, _ := a.Add("task", AddOpts{})

	got, changes, _, err := a.Set(tk.ID, SetOpts{Priority: ptr(42)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != 42 {
		t.Errorf("priority = %d, want 42", got.Priority)
	}
	if len(changes) != 0 {
		t.Errorf("an absolute priority must not renumber anything: %v", changes)
	}
}

func TestSetLanePlusRelativePositionIsOneWrite(t *testing.T) {
	a := newApp()
	b, _ := a.Add("b", AddOpts{Lane: "ready"}) // 100
	c, _ := a.Add("c", AddOpts{Lane: "ready"}) // 110
	x, _ := a.Add("x", AddOpts{})              // inbox

	// The cross-column drop: lane AND position land together.
	got, changes, _, err := a.Set(x.ID, SetOpts{Lane: ptr("ready"), Before: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Lane != "ready" {
		t.Errorf("lane = %q, want ready", got.Lane)
	}
	if got.Priority != 105 {
		t.Errorf("priority = %d, want 105 (midpoint of %s and %s)", got.Priority, b.ID, c.ID)
	}
	if len(changes) != 0 {
		t.Errorf("midpoint insert must not renumber: %v", changes)
	}
}

func TestSetRelativeRespaceReturnsRenumbered(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)))
	b, _ := a.Add("b", AddOpts{Lane: "ready"})
	c, _ := a.Add("c", AddOpts{Lane: "ready"})
	x, _ := a.Add("x", AddOpts{})
	if _, err := edit(a, b.ID, SetOpts{Priority: ptr(10)}); err != nil {
		t.Fatal(err)
	}
	if _, err := edit(a, c.ID, SetOpts{Priority: ptr(11)}); err != nil {
		t.Fatal(err)
	}
	baseline, _, _ := a.Get(b.ID)

	clk.t = clk.t.Add(time.Hour)
	got, changes, _, err := a.Set(x.ID, SetOpts{Lane: ptr("ready"), Before: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != 110 {
		t.Errorf("target priority = %d, want 110", got.Priority)
	}
	want := []core.PriorityChange{
		{ID: b.ID, From: 10, To: 100},
		{ID: c.ID, From: 11, To: 120},
	}
	if len(changes) != 2 || changes[0] != want[0] || changes[1] != want[1] {
		t.Errorf("changes = %v, want %v", changes, want)
	}
	// The respaced neighbors moved, but their Updated did not.
	nb, _, _ := a.Get(b.ID)
	if nb.Priority != 100 || !nb.Updated.Equal(baseline.Updated) {
		t.Errorf("neighbor: priority=%d updated moved=%v", nb.Priority, !nb.Updated.Equal(baseline.Updated))
	}
}

func TestSetRelativeValidation(t *testing.T) {
	a := newApp()
	b, _ := a.Add("b", AddOpts{Lane: "ready"})
	x, _ := a.Add("x", AddOpts{}) // inbox

	// A relative target must sit in the DESTINATION lane — here no --lane is given,
	// so the destination is x's own lane (inbox), and b is not there. Nothing
	// may be half-applied by the failure.
	_, _, _, err := a.Set(x.ID, SetOpts{Before: b.ID})
	if fe := core.AsError(err); fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("cross-lane target: err = %v, want validation", err)
	}
	nx, _, _ := a.Get(x.ID)
	if nx.Lane != "inbox" || nx.Priority != x.Priority {
		t.Errorf("failed set must not mutate: %+v", nx)
	}

	// --priority and --before are exclusive; --before and --after too.
	if _, _, _, err := a.Set(x.ID, SetOpts{Priority: ptr(5), Before: b.ID}); core.ExitCode(err) != int(core.CodeValidation) {
		t.Errorf("priority+before: err = %v, want validation", err)
	}
	if _, _, _, err := a.Set(x.ID, SetOpts{Before: b.ID, After: b.ID}); core.ExitCode(err) != int(core.CodeValidation) {
		t.Errorf("before+after: err = %v, want validation", err)
	}
	// Self-reference and a missing target keep their reorder semantics.
	if _, _, _, err := a.Set(x.ID, SetOpts{After: x.ID}); core.ExitCode(err) != int(core.CodeValidation) {
		t.Errorf("self target: err = %v, want validation", err)
	}
	if _, _, _, err := a.Set(x.ID, SetOpts{After: "t-none"}); core.ExitCode(err) != int(core.CodeNotFound) {
		t.Errorf("missing target: err = %v, want not-found", err)
	}
}

// SetMany is the bulk-triage twin of MoveMany: the same edits over several
// tasks in ONE all-or-nothing write, which is what a GUI multi-select needs
// instead of N calls.
func TestSetManyAppliesToAllInOneWrite(t *testing.T) {
	a := newApp()
	var ids []string
	for _, title := range []string{"a", "b", "c"} {
		task, err := a.Add(title, AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}

	got, _, err := a.SetMany(ids, SetOpts{Lane: ptr("ready"), Value: ptr(4), AddLabels: []string{"triaged"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("SetMany returned %d tasks, want 3", len(got))
	}
	for i, task := range got {
		if task.ID != ids[i] {
			t.Errorf("result %d = %s, want input order %s", i, task.ID, ids[i])
		}
		if task.Lane != "ready" || task.Value == nil || *task.Value != 4 || !slices.Equal(task.Labels, []string{"triaged"}) {
			t.Errorf("%s not fully set: %+v", task.ID, task)
		}
	}
	// The edits survive a fresh read (they were saved, not just returned).
	fresh, _, err := a.Get(ids[2])
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Lane != "ready" {
		t.Errorf("persisted lane = %q, want ready", fresh.Lane)
	}
}

// A miss sets NOTHING and reports every miss — MoveMany's contract, which is
// show's contract, so an agent branches on details.missing identically.
func TestSetManyMissChangesNothing(t *testing.T) {
	a := newApp()
	keep, err := a.Add("keep", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = a.SetMany([]string{keep.ID, "t-zzzz1", "t-zzzz2"}, SetOpts{Lane: ptr("ready")})
	if core.ExitCode(err) != int(core.CodeNotFound) {
		t.Fatalf("a batch with misses should exit 1, got %v", err)
	}
	fe := core.AsError(err)
	det, _ := fe.Details.(map[string]any)
	missing, _ := det["missing"].([]string)
	if !slices.Equal(missing, []string{"t-zzzz1", "t-zzzz2"}) {
		t.Errorf("details.missing = %v, want both misses", det["missing"])
	}
	after, _, err := a.Get(keep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Lane == "ready" {
		t.Error("a failed batch must change NOTHING, but the resolvable task moved")
	}
}

// A position applies to one task: --before/--after names a single neighbour and
// an absolute --priority over N tasks would deliberately tie them, which the
// sparse-priority model treats as unordered. Refusing is reversible.
func TestSetManyRefusesPositionFlags(t *testing.T) {
	a := newApp()
	one, _ := a.Add("one", AddOpts{})
	two, _ := a.Add("two", AddOpts{})
	ids := []string{one.ID, two.ID}

	for name, o := range map[string]SetOpts{
		"--priority": {Priority: ptr(50)},
		"--before":   {Before: one.ID},
		"--after":    {After: one.ID},
	} {
		if _, _, err := a.SetMany(ids, o); core.ExitCode(err) != int(core.CodeValidation) {
			t.Errorf("%s over 2 ids should be exit 2, got %v", name, err)
		}
	}
	if _, _, err := a.SetMany([]string{two.ID}, SetOpts{Priority: ptr(50)}); err != nil {
		t.Errorf("a single id must still accept a position: %v", err)
	}
}

// Duplicates collapse to their first occurrence, like MoveMany.
func TestSetManyDedupesIDs(t *testing.T) {
	a := newApp()
	task, _ := a.Add("dup", AddOpts{})
	got, _, err := a.SetMany([]string{task.ID, task.ID}, SetOpts{Lane: ptr("ready")})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Errorf("duplicate ids should collapse, got %d results", len(got))
	}
}
