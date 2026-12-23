package app

import (
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// mustEpic creates an epic and fails the test on error — the epic twin of
// mustAdd, so a test that only needs "an epic to file this under" is one line.
func mustEpic(t *testing.T, a *App, title string, o EpicAddOpts) string {
	t.Helper()
	e, err := a.EpicAdd(title, o)
	if err != nil {
		t.Fatalf("epic add %q: %v", title, err)
	}
	return e.ID
}

func mustActivate(t *testing.T, a *App, id string) {
	t.Helper()
	if _, _, _, err := epicActivate(a, id, ""); err != nil {
		t.Fatalf("activate %s: %v", id, err)
	}
}

// The moves the tests make over and over, named by what they mean: an epic
// into the active lane, out of it to the default lane, into the done lane, and
// a closed one back to the default lane.

func epicMoveOne(a *App, ref, lane, note string) (EpicMoved, error) {
	res, err := a.EpicMove([]string{ref}, lane, EpicMoveOpts{Note: note})
	if err != nil {
		return EpicMoved{}, err
	}
	return res.Moved[0], nil
}

func epicActivate(a *App, ref, note string) (before, after *core.Epic, openDeps []string, err error) {
	m, err := epicMoveOne(a, ref, a.EpicLanes().Active, note)
	return m.Before, m.After, m.OpenDeps, err
}

func epicPark(a *App, ref, note string) (before, after *core.Epic, err error) {
	m, err := epicMoveOne(a, ref, a.EpicLanes().Default, note)
	return m.Before, m.After, err
}

func epicReopen(a *App, ref string) (before, after *core.Epic, err error) {
	return epicPark(a, ref, "")
}

func epicDone(a *App, ref, note string) (before, after *core.Epic, err error) {
	res, err := a.EpicDone(ref, EpicMoveOpts{Note: note})
	if err != nil {
		return nil, nil, err
	}
	return res.Moved[0].Before, res.Moved[0].After, nil
}

func epicDoneActivate(a *App, ref, next, note string) (*EpicMoveResult, error) {
	return a.EpicDone(ref, EpicMoveOpts{Note: note, Activate: &next})
}
