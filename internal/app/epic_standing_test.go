package app

import "testing"

// setStanding declares an epic standing via the same EpicSet path the CLI
// drives.
func setStanding(t *testing.T, a *App, id string) {
	t.Helper()
	if _, _, _, err := a.EpicSet(id, EpicSetOpts{Standing: ptr(true)}); err != nil {
		t.Fatalf("epic set %s: %v", id, err)
	}
}

// standing silences the lifecycle nags: all-done, dep-done, and stuck.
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

	// stuck is silenced too: deposits sitting non-actionable (an inbox full of
	// untriaged backlog) is a standing epic's other healthy resting state. The
	// epic is active here, since epic-stuck is said of no other.
	mustActivate(t, a, inbox)
	blocked := mustAddReady(t, a, "waits forever", inbox)
	gate := mustAdd(t, a, "the gate", AddOpts{Epic: inbox})
	if _, err := a.AddDep(blocked, gate.ID); err != nil {
		t.Fatal(err)
	}
	sum, err = a.RevisitSummary(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.EpicStuck) != 0 {
		t.Errorf("a standing epic must not report stuck: %v", sum.EpicStuck)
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
