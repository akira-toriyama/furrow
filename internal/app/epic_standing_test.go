package app

import "testing"

// setStanding moves an epic to the standing lane via the same EpicSet path
// the CLI drives.
func setStanding(t *testing.T, a *App, id string) {
	t.Helper()
	if _, _, _, err := a.EpicSet(id, EpicSetOpts{Standing: ptr(true)}); err != nil {
		t.Fatalf("epic set %s: %v", id, err)
	}
}

// The standing lane silences the lifecycle nags: all-done, dep-done, and
// stuck. (TestEpicSignalsByLane has every lane; this is the standing epic's
// own story, start to end.)
func TestStandingSilencesFinishNags(t *testing.T) {
	a := newApp()
	inbox := mustEpic(t, a, "standing inbox", EpicAddOpts{Repos: []string{"o/r"}})
	setStanding(t, a, inbox)

	// A drained inbox: its one member is done — open 0 is HEALTHY here.
	tsk := mustAddReady(t, a, "consumed instruction", inbox)
	if _, err := a.Done(tsk); err != nil {
		t.Fatal(err)
	}
	sum, err := a.RevisitSummary(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.EpicAllDone) != 0 {
		t.Errorf("a standing epic must not be nagged to close: %v", sum.EpicAllDone)
	}

	// dep-done: a standing epic waiting on a closed epic is NOT nudged to open.
	dep := mustEpic(t, a, "gone epic", EpicAddOpts{Repos: []string{"o/r2"}})
	if _, _, err := a.EpicAddDeps(inbox, []string{dep}); err != nil {
		t.Fatal(err)
	}
	mustEpicDone(t, a, dep)
	sum, err = a.RevisitSummary(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.EpicDepDone) != 0 {
		t.Errorf("a standing epic has no turn to open: %v", sum.EpicDepDone)
	}

	// stuck is said of an epic in the active lane only, so deposits sitting
	// non-actionable in the standing lane (an inbox full of untriaged
	// backlog) raise nothing.
	blocked := mustAddReady(t, a, "waits forever", inbox)
	gate := mustAdd(t, a, "the gate", AddOpts{Epic: inbox})
	if _, err := a.AddDep(blocked, gate.ID); err != nil {
		t.Fatal(err)
	}
	stuck := func() []string {
		t.Helper()
		sum, err := a.RevisitSummary(QueryOpts{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return sum.EpicStuck
	}
	if got := stuck(); len(got) != 0 {
		t.Errorf("an epic in the standing lane must not report stuck: %v", got)
	}
	// The exemption is the lane's. Taken up for work the epic is in the
	// active lane, where it is read like any other; moved back, it is quiet.
	mustActivate(t, a, inbox)
	if got := stuck(); len(got) != 1 || got[0] != inbox {
		t.Errorf("a standing epic moved to the active lane is stuck like any other: got %v, want %s", got, inbox)
	}
	setStanding(t, a, inbox)
	if got := stuck(); len(got) != 0 {
		t.Errorf("back in the standing lane the epic must be quiet again: %v", got)
	}
}

func mustAddReady(t *testing.T, a *App, title, epic string) string {
	t.Helper()
	task := mustAdd(t, a, title, AddOpts{Epic: epic})
	if _, err := a.Move(task.ID, "ready"); err != nil {
		t.Fatal(err)
	}
	return task.ID
}
