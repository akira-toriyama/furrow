package app

import (
	"testing"
)

// neighbourhood is Show's task item: the read that carries both directions of
// a task's dependency edges (Deps and Blocks).
func neighbourhood(t *testing.T, a *App, id string) *ShowItem {
	t.Helper()
	e, err := a.Show(id, false)
	if err != nil {
		t.Fatal(err)
	}
	if e.Task == nil {
		t.Fatalf("show %s did not resolve a task", id)
	}
	return e.Task
}

func TestShowResolvesDepsBothDirections(t *testing.T) {
	a := newApp()
	base, _ := a.Add("base task", AddOpts{})
	mid, _ := a.Add("middle task", AddOpts{Deps: []string{base.ID}})
	top, _ := a.Add("top task", AddOpts{Deps: []string{mid.ID}})
	_ = top

	res := neighbourhood(t, a, mid.ID)
	if len(res.Deps) != 1 || res.Deps[0].ID != base.ID ||
		res.Deps[0].Title != "base task" || res.Deps[0].Lane != "inbox" {
		t.Errorf("deps should resolve base, got %+v", res.Deps)
	}
	// blocks (reverse): top waits on mid, and mid is the one thing in its way.
	if len(res.Blocks) != 1 || res.Blocks[0].ID != top.ID || res.Blocks[0].Title != "top task" ||
		len(res.Blocks[0].BlockedBy) != 1 || res.Blocks[0].BlockedBy[0] != mid.ID {
		t.Errorf("blocks should resolve top with its own blocked_by, got %+v", res.Blocks)
	}
}

func TestShowEmptyNeighborhoodIsNonNil(t *testing.T) {
	a := newApp()
	lone, _ := a.Add("lonely", AddOpts{})
	res := neighbourhood(t, a, lone.ID)
	// Non-nil empty slices so the JSON is [] not null.
	if res.Deps == nil || res.Blocks == nil {
		t.Fatalf("empty edges must be non-nil slices, got %+v", res)
	}
	if len(res.Deps) != 0 || len(res.Blocks) != 0 {
		t.Fatalf("a lone task should have no edges, got %+v", res)
	}
}

func TestShowDanglingDepResolvesToIDOnly(t *testing.T) {
	a := newApp()
	tk, _ := a.Add("has a dangling dep", AddOpts{})
	// Inject a dangling dep below the app layer (--add-dep would reject a missing
	// id); this is the shape lint reports as dangling-dep.
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	_, i := idx.Find(tk.ID)
	if i < 0 {
		t.Fatal("seed task vanished")
	}
	idx.Tasks[i].Deps = []string{"t-ghost"}
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	res := neighbourhood(t, a, tk.ID)
	if len(res.Deps) != 1 || res.Deps[0].ID != "t-ghost" ||
		res.Deps[0].Title != "" || res.Deps[0].Lane != "" {
		t.Errorf("a dangling dep should resolve to the id alone, got %+v", res.Deps)
	}
}
