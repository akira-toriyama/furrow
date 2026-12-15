package app

import (
	"strings"
	"testing"
)

// A lane change carries the task's priority along, but the destination lane
// respaces on its own, so the value may already be held there (the real
// board's t-8jpv/t-rgky): the mover lands at the lane's tail and says so.
func TestMoveRelocatesPriorityHeldInDestinationLane(t *testing.T) {
	a := newApp()
	anchor, err := a.Add("A", AddOpts{Lane: "backlog"})
	if err != nil {
		t.Fatal(err)
	}
	p := anchor.Priority
	mover, err := a.Add("C", AddOpts{Lane: "ready", Priority: &p})
	if err != nil {
		t.Fatal(err)
	}
	a.TakeNotes()
	moved, _, err := a.MoveMany([]string{mover.ID}, "backlog", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := moved[0].Priority; got == p || got != p+a.Cfg.PriorityStep {
		t.Fatalf("priority after move = %d, want the lane tail %d (not the tie %d)", got, p+a.Cfg.PriorityStep, p)
	}
	notes := a.TakeNotes()
	if len(notes) != 1 || !strings.Contains(notes[0], "placed at the lane's tail") {
		t.Fatalf("relocation note = %q, want one note naming the tail placement", notes)
	}
}

func TestMoveKeepsPriorityWhenDestinationIsFree(t *testing.T) {
	a := newApp()
	if _, err := a.Add("A", AddOpts{Lane: "backlog"}); err != nil {
		t.Fatal(err)
	}
	p := 300
	mover, err := a.Add("C", AddOpts{Lane: "ready", Priority: &p})
	if err != nil {
		t.Fatal(err)
	}
	a.TakeNotes()
	moved, _, err := a.MoveMany([]string{mover.ID}, "backlog", nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved[0].Priority != 300 {
		t.Fatalf("priority after move = %d, want 300 kept (no tie)", moved[0].Priority)
	}
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Fatalf("unexpected notes: %q", notes)
	}
}

func TestSetStatusRelocatesPriorityHeldInDestinationLane(t *testing.T) {
	a := newApp()
	anchor, err := a.Add("A", AddOpts{Lane: "backlog"})
	if err != nil {
		t.Fatal(err)
	}
	p := anchor.Priority
	mover, err := a.Add("C", AddOpts{Lane: "ready", Priority: &p})
	if err != nil {
		t.Fatal(err)
	}
	lane := "backlog"
	after, _, _, err := a.Set(mover.ID, SetOpts{Lane: &lane})
	if err != nil {
		t.Fatal(err)
	}
	if after.Priority == p {
		t.Fatalf("set --lane left the tie at %d in %q", p, lane)
	}
}

// An explicit priority is honoured as given — never rounded — but a tie it
// creates is disclosed, on every path that takes one.
func TestExplicitPriorityTieIsDisclosed(t *testing.T) {
	a := newApp()
	anchor, err := a.Add("A", AddOpts{Lane: "backlog"})
	if err != nil {
		t.Fatal(err)
	}
	p := anchor.Priority
	a.TakeNotes()
	added, err := a.Add("Y", AddOpts{Lane: "backlog", Priority: &p})
	if err != nil {
		t.Fatal(err)
	}
	if added.Priority != p {
		t.Fatalf("add -p %d was rounded to %d", p, added.Priority)
	}
	if notes := a.TakeNotes(); len(notes) != 1 || !strings.Contains(notes[0], "shared with "+anchor.ID) {
		t.Fatalf("add -p tie note = %q", notes)
	}
	q := p + 50
	if _, err := edit(a, added.ID, SetOpts{Priority: ptr(q)}); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Fatalf("reorder onto a free priority noted %q", notes)
	}
	if _, err := edit(a, added.ID, SetOpts{Priority: ptr(p)}); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); len(notes) != 1 || !strings.Contains(notes[0], "shared with "+anchor.ID) {
		t.Fatalf("reorder tie note = %q", notes)
	}
	if _, _, _, err := a.Set(anchor.ID, SetOpts{Priority: &q}); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Fatalf("set -p onto a free priority noted %q", notes)
	}
	if _, _, _, err := a.Set(anchor.ID, SetOpts{Priority: &p}); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); len(notes) != 1 || !strings.Contains(notes[0], "shared with "+added.ID) {
		t.Fatalf("set -p tie note = %q", notes)
	}
}

// A write note is printed for the index it describes, once that index is
// written — never for an edit that was dropped before its save, even when a
// later write of the same process lands.
func TestWriteNotesWaitForTheirOwnSave(t *testing.T) {
	a := newApp()
	if _, err := a.Add("A", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	a.TakeNotes()

	abandoned, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	a.noteWrite(abandoned, "an edit refused before its save")
	landed, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	a.noteWrite(landed, "an edit that was saved")
	if err := a.saveIndex(landed); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); len(notes) != 1 || notes[0] != "an edit that was saved" {
		t.Fatalf("notes after the save = %q, want only the saved edit's", notes)
	}

	unsaved, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	a.noteWrite(unsaved, "taken before any save")
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Fatalf("a note whose write has not landed was printed: %q", notes)
	}
	if err := a.saveIndex(unsaved); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Fatalf("a note dropped with its failed command came back on a later save: %q", notes)
	}
}
