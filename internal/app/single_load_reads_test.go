package app

import "testing"

// The read verbs load the index ONCE. Each of these used to read the board
// twice or more (Tree via List and a load of its own, EpicShow via load +
// ListItems, ShowBatch via EpicShow per epic ref, RevisitSummary via
// RevisitEpics) — a second load is a second snapshot, and on a shared board
// that a co-writer is syncing the two can disagree.
func TestReadVerbsLoadTheBoardOnce(t *testing.T) {
	a, spy := spyApp(t)
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	gate := mustAdd(t, a, "gate", AddOpts{Lane: "backlog"})
	mustAdd(t, a, "member", AddOpts{Epic: box, Lane: "ready", Deps: []string{gate.ID}})

	reads := map[string]func() error{
		"Tree":           func() error { _, err := a.Tree(QueryOpts{}); return err },
		"EpicList":       func() error { _, err := a.EpicList(EpicQueryOpts{}); return err },
		"EpicShow":       func() error { _, err := a.EpicShow(box); return err },
		"ShowBatch":      func() error { _, _, err := a.ShowBatch([]string{gate.ID, box}, true); return err },
		"RevisitSummary": func() error { _, err := a.RevisitSummary(QueryOpts{}, 0); return err },
	}
	for name, read := range reads {
		spy.loads = 0
		if err := read(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if spy.loads != 1 {
			t.Errorf("%s loaded the index %d times, want 1", name, spy.loads)
		}
	}
}

// A command's ReadRun answers every read it makes from one load of the index
// and one of the epics: `ls` read the board for its rows and again for the
// rows its notes count, and `next` once more for each of its notes (t-b9rm).
func TestAReadRunLoadsTheBoardOnce(t *testing.T) {
	a, spy := spyApp(t)
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	gate := mustAdd(t, a, "gate", AddOpts{Lane: "backlog", Repos: []string{"me/x"}})
	mustAdd(t, a, "member", AddOpts{Epic: box, Lane: "ready", Deps: []string{gate.ID}, Repos: []string{"me/x"}})
	mustAdd(t, a, "elsewhere", AddOpts{Lane: "ready", Repos: []string{"me/y"}})

	here := QueryOpts{Repo: "me/x"}
	reads := map[string]func(r *ReadRun) error{
		"ResolveRepo":         func(r *ReadRun) error { _, err := r.ResolveRepo("x"); return err },
		"ResolveEpic":         func(r *ReadRun) error { _, err := r.ResolveEpic(box); return err },
		"ListItems":           func(r *ReadRun) error { _, err := r.ListItems(here); return err },
		"List":                func(r *ReadRun) error { _, err := r.List(QueryOpts{}); return err },
		"Tree":                func(r *ReadRun) error { _, err := r.Tree(here); return err },
		"UnmatchedIDs":        func(r *ReadRun) error { _, _, err := r.UnmatchedIDs(QueryOpts{Query: "id:" + gate.ID}); return err },
		"DidYouMeanRepo":      func(r *ReadRun) error { return r.DidYouMeanRepo("no-such-label") },
		"NextAndHeld":         func(r *ReadRun) error { _, _, err := r.NextAndHeld(here); return err },
		"Next":                func(r *ReadRun) error { _, err := r.Next(QueryOpts{}); return err },
		"NextFocus":           func(r *ReadRun) error { _, err := r.NextFocus(here); return err },
		"NextHiddenByFocus":   func(r *ReadRun) error { _, err := r.NextHiddenByFocus(here); return err },
		"NextOutsideLanes":    func(r *ReadRun) error { _, _, err := r.NextOutsideLanes(here); return err },
		"NextWorkedElsewhere": func(r *ReadRun) error { _, err := r.NextWorkedElsewhere(here); return err },
		"NextHiddenByRepo":    func(r *ReadRun) error { _, err := r.NextHiddenByRepo(QueryOpts{Repo: "me/x", Epic: box}); return err },
		"Due":                 func(r *ReadRun) error { _, err := r.Due(here); return err },
	}
	spy.loads, spy.epicLoads = 0, 0
	run := a.NewReadRun()
	for name, read := range reads {
		if err := read(run); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if spy.loads != 1 || spy.epicLoads != 1 {
		t.Errorf("the reads of one run loaded the index %d times and the epics %d times; want 1 and 1", spy.loads, spy.epicLoads)
	}
}

// The lists of one run read a body once between them: `ls -q <word>` asks the
// word of its own rows, and then of the whole board for its notes.
func TestAReadRunReadsEachBodyOnce(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "open", AddOpts{Lane: "ready", Body: "an otter"})
	mustAdd(t, a, "also open", AddOpts{Lane: "ready"})
	closed := mustAdd(t, a, "closed", AddOpts{Lane: "ready", Body: "an otter"})
	if _, err := a.Done(closed.ID); err != nil {
		t.Fatal(err)
	}
	cs := &countingStore{Store: a.Store}
	a.Store = cs

	run := a.NewReadRun()
	rows, err := run.List(QueryOpts{Query: "otter", OpenOnly: true})
	if err != nil || len(rows) != 1 {
		t.Fatalf("the open rows = %v, %v; want 1", idsOf(rows), err)
	}
	if cs.loads != 2 || cs.batches != 1 {
		t.Errorf("the rows read %d bodies in %d calls, want the 2 open ones in 1", cs.loads, cs.batches)
	}
	whole, err := run.List(QueryOpts{Query: "otter"})
	if err != nil || len(whole) != 2 {
		t.Fatalf("the whole board = %v, %v; want 2", idsOf(whole), err)
	}
	if cs.loads != 3 || cs.batches != 2 {
		t.Errorf("both reads read %d bodies in %d calls, want 3 in 2: the closed task's alone the second time", cs.loads, cs.batches)
	}
}
