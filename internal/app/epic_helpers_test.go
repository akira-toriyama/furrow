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

// mustEpicIn is mustEpic for an epic that is USING repos. An epic's repos are
// its tasks', so it gets one open task that names them: in the backlog, a lane
// `next` does not read and no board here passes over.
func mustEpicIn(t *testing.T, a *App, title string, repos ...string) string {
	t.Helper()
	id := mustEpic(t, a, title, EpicAddOpts{})
	mustAdd(t, a, title+" work", AddOpts{Epic: id, Repos: repos, Lane: "backlog"})
	return id
}

// mustMember files one task under the epic, in lane, naming repos (none = a
// draft).
func mustMember(t *testing.T, a *App, epic, lane string, repos ...string) *core.Task {
	t.Helper()
	return mustAdd(t, a, "work in "+lane, AddOpts{Epic: epic, Lane: lane, Repos: repos, Draft: len(repos) == 0})
}

// epicReposOf is an epic's repos as a read computes them.
func epicReposOf(t *testing.T, a *App, id string) core.EpicRepos {
	t.Helper()
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	return a.epicRepos(idx)[id]
}

// respellMembers rewrites the repos of every task of the epic in the store,
// as a hand edit or a merge does. `add` resolves a repo against the board's,
// so no command leaves two spellings of one.
func respellMembers(t *testing.T, a *App, epic string, repos ...string) {
	t.Helper()
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for i := range idx.Tasks {
		if idx.Tasks[i].Epic == epic {
			idx.Tasks[i].Repos = repos
		}
	}
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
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
