package app

import "github.com/akira-toriyama/furrow/v11/internal/core"

// The single-target conveniences the tests read naturally — one task in, one
// task out — over the batch entry points production actually has. They live
// in the test binary only: production callers went through the batch/series
// forms, and the exported twins were dead weight the linter could not see
// (t-3gz4).

func first(ts []*core.Task) *core.Task {
	if len(ts) == 0 {
		return nil
	}
	return ts[0]
}

func (a *App) Move(id, lane string) (*core.Task, error) {
	ts, _, err := a.MoveMany([]string{id}, lane, nil)
	return first(ts), err
}

func (a *App) Done(id string) (*core.Task, error) {
	ts, _, err := a.DoneMany([]string{id}, nil)
	return first(ts), err
}

func (a *App) DoneNote(id, note string) (*core.Task, error) {
	ts, _, err := a.DoneMany([]string{id}, &note)
	return first(ts), err
}

func (a *App) DoneManyNote(ids []string, note string) ([]*core.Task, error) {
	ts, _, err := a.DoneMany(ids, &note)
	return ts, err
}

// The dep edits are flags of Set and EpicSet; these name the one edit a test
// is about.
func (a *App) AddDeps(id string, deps []string) (*core.Task, error) {
	return edit(a, id, SetOpts{AddDeps: deps})
}

func (a *App) RemoveDeps(id string, deps []string) (*core.Task, error) {
	return edit(a, id, SetOpts{RmDeps: deps})
}
func (a *App) AddDep(id, dep string) (*core.Task, error)    { return a.AddDeps(id, []string{dep}) }
func (a *App) RemoveDep(id, dep string) (*core.Task, error) { return a.RemoveDeps(id, []string{dep}) }

func (a *App) EpicAddDeps(ref string, deps []string) (*core.Epic, *core.Epic, error) {
	before, after, _, err := a.EpicSet(ref, EpicSetOpts{AddDeps: deps})
	return before, after, err
}

func (a *App) EpicRemoveDeps(ref string, deps []string) (*core.Epic, *core.Epic, error) {
	before, after, _, err := a.EpicSet(ref, EpicSetOpts{RmDeps: deps})
	return before, after, err
}
func (a *App) AddCheck(id, text string) (*core.Task, error) { return a.AddChecks(id, []string{text}) }

// Backlinks is BacklinksBatch for one id; an id the batch does not know is
// NotFound, the single-read contract the batch answers with omission.
func (a *App) Backlinks(id string) ([]core.Task, error) {
	m, err := a.BacklinksBatch([]string{id})
	if err != nil {
		return nil, err
	}
	links, ok := m[id]
	if !ok {
		return nil, core.NotFound(id)
	}
	return links, nil
}

// NextScope is the scope NextFocus explains, on its own.
func (a *App) NextScope(o QueryOpts) (EpicScope, error) {
	f, err := a.NextFocus(o)
	return f.Scope, err
}

// The suggestions a move prints, each asked of a read of its own: a test asks
// one at a time, between writes.
func (a *App) SuccessorSuggest(id string) *ResolvedSuccessor {
	return a.ReadEpics().SuccessorSuggest(id)
}

func (a *App) UncoveredRepos(s *ResolvedSuccessor, repos []string) []string {
	return a.ReadEpics().UncoveredRepos(s, repos)
}

func (a *App) SuccessorSpans(s *ResolvedSuccessor, repos []string) bool {
	return a.ReadEpics().SuccessorSpans(s, repos)
}

func (a *App) PreviousActiveSuggest(id string) (*PreviousActive, map[string][]string) {
	return a.ReadEpics().PreviousActiveSuggest(id)
}

func (a *App) PreviousActiveAmong(id string, only []string) (*PreviousActive, map[string][]string) {
	return a.ReadEpics().PreviousActiveAmong(id, only)
}

func (a *App) PreviousWaitingAmong(id string, only []string) *PreviousWaiting {
	return a.ReadEpics().PreviousWaitingAmong(id, only)
}
