package app

import (
	"testing"
	"time"
)

// Removing a dep that is not held, and adding one that is, write nothing: the
// clock has moved on, and `updated` has not. The rule of every list `set` and
// `epic set` edit, held here for the edges (t-h47w: `dep --rm` refused the
// first where `label --rm` did not).
func TestRemovingADepNotHeldIsANoOp(t *testing.T) {
	a, clk := revisitApp()
	gate, _ := a.Add("gate", AddOpts{})
	other, _ := a.Add("other", AddOpts{})
	waits, _ := a.Add("waits", AddOpts{Deps: []string{gate.ID}})
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	first := mustEpic(t, a, "first", EpicAddOpts{Repos: []string{"o/r"}})
	unrelated := mustEpic(t, a, "unrelated", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, err := a.EpicAddDeps(box, []string{first}); err != nil {
		t.Fatal(err)
	}
	stamped, _, _ := a.Get(waits.ID)
	boxWas, _, err := a.Store.LoadEpic(box)
	if err != nil {
		t.Fatal(err)
	}

	clk.t = clk.t.Add(time.Hour)
	for name, o := range map[string]SetOpts{
		"--rm-dep of a dep not held": {RmDeps: []string{other.ID}},
		"--add-dep of a dep held":    {AddDeps: []string{gate.ID}},
		"a dep in both lists":        {AddDeps: []string{gate.ID}, RmDeps: []string{gate.ID}},
	} {
		got, err := edit(a, waits.ID, o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !got.Updated.Equal(stamped.Updated) || len(got.Deps) != 1 || got.Deps[0] != gate.ID {
			t.Errorf("%s moved the task: updated %v (was %v), deps %v", name, got.Updated, stamped.Updated, got.Deps)
		}
	}
	for name, o := range map[string]EpicSetOpts{
		"--rm-dep of an epic not waited on": {RmDeps: []string{unrelated}},
		"--add-dep of a dep held":           {AddDeps: []string{first}},
	} {
		_, after, _, err := a.EpicSet(box, o)
		if err != nil {
			t.Fatalf("epic %s: %v", name, err)
		}
		if !after.Updated.Equal(boxWas.Updated) || len(after.Deps) != 1 || after.Deps[0] != first {
			t.Errorf("epic %s moved the epic: updated %v (was %v), deps %v", name, after.Updated, boxWas.Updated, after.Deps)
		}
	}

	// The control: a real removal, an hour later, does stamp.
	got, err := edit(a, waits.ID, SetOpts{RmDeps: []string{gate.ID}})
	if err != nil || !got.Updated.After(stamped.Updated) {
		t.Errorf("a real removal must stamp: %v, %+v", err, got)
	}
}
