package app

import (
	"errors"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

func successorOf(t *testing.T, a *App, id string) string {
	t.Helper()
	e, ok, err := a.Store.LoadEpic(id)
	if err != nil || !ok {
		t.Fatalf("load %s: ok=%v err=%v", id, ok, err)
	}
	return e.Successor
}

// --splice puts an epic between a declarer and its successor in one call: the
// new epic takes over the old declaration, and is reported beside the edit.
func TestEpicSetSpliceHandsTheOldSuccessorToTheNewOne(t *testing.T) {
	a := newApp()
	ea := mustEpic(t, a, "first", EpicAddOpts{Repos: []string{"o/r"}})
	eb := mustEpic(t, a, "between", EpicAddOpts{Repos: []string{"o/r"}})
	es := mustEpic(t, a, "last", EpicAddOpts{Repos: []string{"o/r"}})
	mustSetSuccessor(t, a, ea, es)

	before, after, _, spliced, err := a.EpicSetSpliced(ea, EpicSetOpts{Successor: ptr(eb), Splice: true})
	if err != nil {
		t.Fatal(err)
	}
	if before.Successor != es || after.Successor != eb {
		t.Errorf("edited epic successor before/after = %q/%q, want %s/%s", before.Successor, after.Successor, es, eb)
	}
	if spliced == nil || spliced.After.ID != eb || spliced.Before.Successor != "" || spliced.After.Successor != es {
		t.Fatalf("spliced = %+v, want %s taking over %s", spliced, eb, es)
	}
	if got := []string{successorOf(t, a, ea), successorOf(t, a, eb), successorOf(t, a, es)}; got[0] != eb || got[1] != es || got[2] != "" {
		t.Errorf("stored chain = %v, want %s → %s → %s", got, ea, eb, es)
	}

	// The same command again changes nothing and reports no second epic.
	_, _, _, again, err := a.EpicSetSpliced(ea, EpicSetOpts{Successor: ptr(eb), Splice: true})
	if err != nil || again != nil {
		t.Errorf("a repeated splice must be a quiet no-op: spliced=%+v err=%v", again, err)
	}
}

// An epic that declares nothing takes --splice as a plain --successor.
func TestEpicSetSpliceOnABoxWithNoSuccessorIsAPlainDeclaration(t *testing.T) {
	a := newApp()
	ea := mustEpic(t, a, "first", EpicAddOpts{Repos: []string{"o/r"}})
	eb := mustEpic(t, a, "next", EpicAddOpts{Repos: []string{"o/r"}})
	_, after, _, spliced, err := a.EpicSetSpliced(ea, EpicSetOpts{Successor: ptr(eb), Splice: true})
	if err != nil {
		t.Fatal(err)
	}
	if after.Successor != eb || spliced != nil || successorOf(t, a, eb) != "" {
		t.Errorf("after=%q spliced=%+v next=%q: want a plain declaration", after.Successor, spliced, successorOf(t, a, eb))
	}
}

// What --splice refuses, and that a refusal writes neither epic.
func TestEpicSetSpliceRefusals(t *testing.T) {
	a := newApp()
	ea := mustEpic(t, a, "first", EpicAddOpts{Repos: []string{"o/r"}})
	eb := mustEpic(t, a, "between", EpicAddOpts{Repos: []string{"o/r"}})
	es := mustEpic(t, a, "last", EpicAddOpts{Repos: []string{"o/r"}})
	ex := mustEpic(t, a, "elsewhere", EpicAddOpts{Repos: []string{"o/r"}})
	mustSetSuccessor(t, a, ea, es)

	wantSetRefused(t, a, ea, EpicSetOpts{Splice: true, Title: ptr("t")}, "pass --successor")

	// The epic going in already has a plan of its own.
	mustSetSuccessor(t, a, eb, ex)
	wantSetRefused(t, a, ea, EpicSetOpts{Successor: ptr(eb), Splice: true}, "already declares "+ex)
	if successorOf(t, a, ea) != es || successorOf(t, a, eb) != ex {
		t.Errorf("a refused splice wrote an epic: %s→%q, %s→%q", ea, successorOf(t, a, ea), eb, successorOf(t, a, eb))
	}
	if _, _, _, err := a.EpicSet(eb, EpicSetOpts{ClearSuccessor: true}); err != nil {
		t.Fatal(err)
	}

	// The old successor already leads to the epic going in: a loop.
	mustSetSuccessor(t, a, es, eb)
	wantSetRefused(t, a, ea, EpicSetOpts{Successor: ptr(eb), Splice: true}, "close a loop")
	if _, _, _, err := a.EpicSet(es, EpicSetOpts{ClearSuccessor: true}); err != nil {
		t.Fatal(err)
	}

	// A standing epic never closes, so it cannot take over a declaration.
	if _, _, _, err := a.EpicSet(eb, EpicSetOpts{Standing: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	wantSetRefused(t, a, ea, EpicSetOpts{Successor: ptr(eb), Splice: true}, "is standing")
	if _, _, _, err := a.EpicSet(eb, EpicSetOpts{Standing: ptr(false)}); err != nil {
		t.Fatal(err)
	}

	// The old successor closed since it was declared: handing it on is the
	// declaration of a closed epic, refused like any other.
	mustEpicDone(t, a, es)
	wantSetRefused(t, a, ea, EpicSetOpts{Successor: ptr(eb), Splice: true}, "is closed")
	if successorOf(t, a, ea) != es || successorOf(t, a, eb) != "" {
		t.Errorf("a refused splice wrote an epic: %s→%q, %s→%q", ea, successorOf(t, a, ea), eb, successorOf(t, a, eb))
	}
}

// refusingOneEpicSave refuses the save of one epic and lets every other through.
type refusingOneEpicSave struct {
	Store
	id string
}

func (s refusingOneEpicSave) SaveEpic(e *core.Epic) error {
	if e.ID == s.id {
		return errors.New("epic refused")
	}
	return s.Store.SaveEpic(e)
}

// The epic going in is written first. When the edited epic's save then fails,
// the old successor is still declared — by both epics — and the same command
// again finishes the splice.
func TestEpicSetSpliceFailedSecondSaveKeepsTheChainAndReRuns(t *testing.T) {
	a := newApp()
	ea := mustEpic(t, a, "first", EpicAddOpts{Repos: []string{"o/r"}})
	eb := mustEpic(t, a, "between", EpicAddOpts{Repos: []string{"o/r"}})
	es := mustEpic(t, a, "last", EpicAddOpts{Repos: []string{"o/r"}})
	mustSetSuccessor(t, a, ea, es)

	inner := a.Store
	a.Store = refusingOneEpicSave{inner, ea}
	if _, _, _, _, err := a.EpicSetSpliced(ea, EpicSetOpts{Successor: ptr(eb), Splice: true}); err == nil {
		t.Fatal("the refused save of the edited epic must surface")
	}
	a.Store = inner
	if successorOf(t, a, ea) != es || successorOf(t, a, eb) != es {
		t.Fatalf("after the failure: %s→%q, %s→%q; want both to declare %s", ea, successorOf(t, a, ea), eb, successorOf(t, a, eb), es)
	}

	_, after, _, spliced, err := a.EpicSetSpliced(ea, EpicSetOpts{Successor: ptr(eb), Splice: true})
	if err != nil {
		t.Fatalf("the re-run must finish the splice: %v", err)
	}
	if after.Successor != eb || spliced != nil || successorOf(t, a, eb) != es {
		t.Errorf("after the re-run: %s→%q, %s→%q, spliced=%+v", ea, after.Successor, eb, successorOf(t, a, eb), spliced)
	}
}
