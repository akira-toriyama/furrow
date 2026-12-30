package app

import (
	"path/filepath"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The forms the tests read naturally — one task in, one task out, or the tasks
// and their reports — over the two writes production has (moveMany, setMany),
// each on a read of its own. They live in the test binary only: production goes
// through Do, and the exported twins were dead weight the linter could not see
// (t-3gz4).

func (a *App) MoveMany(ids []string, lane string, note *string) ([]*core.Task, []*RepeatReport, error) {
	res, err := a.moveMany(a.load, ids, lane, note)
	return res.Tasks, res.Reports, err
}

func (a *App) DoneMany(ids []string, note *string) ([]*core.Task, []*RepeatReport, error) {
	return a.MoveMany(ids, a.Cfg.DoneLane, note)
}

func (a *App) SetMany(ids []string, o SetOpts) ([]*core.Task, []*RepeatReport, error) {
	res, err := a.setMany(a.load, ids, o)
	return res.Tasks, res.Reports, err
}

func (a *App) VetSet(o SetOpts) error { return a.NewReadRun().VetSet(o) }

func (a *App) moveOne(id, lane string) (*core.Task, *RepeatReport, error) {
	ts, reps, err := a.MoveMany([]string{id}, lane, nil)
	if err != nil {
		return nil, nil, err
	}
	return ts[0], reps[0], nil
}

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

// GetBatch is getBatchFrom over the hot index: the batch read the archive's
// GetBatchArchived makes of archive/, which no command makes of the board.
func (a *App) GetBatch(ids []string, withBody bool) ([]ShowItem, []string, error) {
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	return a.getBatchFrom(idx, a.doneSet(idx), a.Store.LoadBody, ids, withBody)
}

// The writes of a body by the id of its task or its epic. Production reads the
// ref first, as a task or an epic (App.Route), and asks the Route for the
// write; a test names the entity, and taskRoute and epicRoute are the Route of
// a ref no read has routed.
func taskRoute(a *App, id string) *Route  { return &Route{a: a, ref: id} }
func epicRoute(a *App, ref string) *Route { return &Route{Epic: true, a: a, ref: ref} }

func (a *App) AddNote(id, text string) (*core.Task, error) {
	w, err := taskRoute(a, id).AddNote(text)
	return w.Task, err
}

func (a *App) PrependNote(id, text string) (*core.Task, error) {
	w, err := taskRoute(a, id).PrependNote(text)
	return w.Task, err
}

func (a *App) AddNoteToSection(id, section, text string) (*core.Task, core.Section, error) {
	w, err := taskRoute(a, id).AddNoteToSection(section, text)
	return w.Task, w.Section, err
}

func (a *App) SetBody(id, text string, expectUpdated *time.Time) (*core.Task, bool, error) {
	w, err := taskRoute(a, id).SetBody(text, expectUpdated)
	return w.Task, w.Wrote, err
}

func (a *App) ReplaceInBody(id string, reps []core.Replacement, expectUpdated *time.Time) (*core.Task, bool, error) {
	w, err := taskRoute(a, id).ReplaceInBody(reps, expectUpdated)
	return w.Task, w.Wrote, err
}

func (a *App) EpicNote(ref, text string) (*core.Epic, *core.Epic, error) {
	w, err := epicRoute(a, ref).AddNote(text)
	return w.EpicBefore, w.Epic, err
}

func (a *App) EpicPrependNote(ref, text string) (*core.Epic, *core.Epic, error) {
	w, err := epicRoute(a, ref).PrependNote(text)
	return w.EpicBefore, w.Epic, err
}

func (a *App) EpicNoteToSection(ref, section, text string) (*core.Epic, *core.Epic, core.Section, error) {
	w, err := epicRoute(a, ref).AddNoteToSection(section, text)
	return w.EpicBefore, w.Epic, w.Section, err
}

func (a *App) EpicSetBody(ref, text string, expectUpdated *time.Time) (*core.Epic, *core.Epic, bool, error) {
	w, err := epicRoute(a, ref).SetBody(text, expectUpdated)
	return w.EpicBefore, w.Epic, w.Wrote, err
}

func (a *App) EpicReplaceInBody(ref string, reps []core.Replacement, expectUpdated *time.Time) (*core.Epic, *core.Epic, bool, error) {
	w, err := epicRoute(a, ref).ReplaceInBody(reps, expectUpdated)
	return w.EpicBefore, w.Epic, w.Wrote, err
}

// mutate is an edit of one task that asks nothing of it: a write for a test
// that needs one and none of a command's rules.
func (a *App) mutate(id string, fn func(*core.Task)) (*core.Task, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.mutateIn(idx, idx.ResolveID(id), a.Clock.Now(), func(t *core.Task) error {
		fn(t)
		return nil
	}, nil)
}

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

// Init is InitAt for dir/.furrow with no timezone declared: the board most tests
// start from, the same on every machine. The CLI's tests have it as initBoard.
func Init(dir string) (*App, error) { return InitAt(filepath.Join(dir, DirName), "") }

// AddMany is addMany, whose production callers are Add and AddBatch.
func (a *App) AddMany(specs []AddSpec, source string) ([]core.Task, error) {
	return a.addMany(specs, source)
}

// Each of these is one read of a run of its own. A command keeps the run, for
// the reads its notes make (NewReadRun, NewSearchRun).
func (a *App) Next(o QueryOpts) ([]core.Task, error) { return a.NewReadRun().Next(o) }

func (a *App) NextAndHeld(o QueryOpts) ([]core.Task, int, error) {
	return a.NewReadRun().NextAndHeld(o)
}

func (a *App) NextWorkedElsewhere(o QueryOpts) (int, error) {
	return a.NewReadRun().NextWorkedElsewhere(o)
}

func (a *App) NextOutsideLanes(o QueryOpts) ([]LaneCount, int, error) {
	return a.NewReadRun().NextOutsideLanes(o)
}

func (a *App) NextFocus(o QueryOpts) (NextFocus, error) { return a.NewReadRun().NextFocus(o) }
func (a *App) Tree(o QueryOpts) ([]TreeGroup, error)    { return a.NewReadRun().Tree(o) }
func (a *App) Due(o QueryOpts) (DueSummary, error)      { return a.NewReadRun().Due(o) }

func (a *App) Search(o QueryOpts, term string, regex bool) ([]SearchHit, error) {
	r, err := a.NewSearchRun(term, regex)
	if err != nil {
		return nil, err
	}
	return r.Tasks(o)
}

func (a *App) EpicSearch(o EpicSearchOpts, term string, regex bool) ([]EpicSearchHit, error) {
	r, err := a.NewSearchRun(term, regex)
	if err != nil {
		return nil, err
	}
	return r.Epics(o)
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

func (a *App) PreviousPassedAmong(id string, only []string) *PreviousPassed {
	return a.ReadEpics().PreviousPassedAmong(id, only)
}
