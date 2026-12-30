package app

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// saveIndex is the one write of the hot store's task index. The board as it
// stood before this process's first write is the copy load() kept (preWrite),
// so WriteFindings can tell what a write did from what the board already
// had; every call remembers the index it wrote as the board after.
// Every index write in this package goes through here except the ones that
// have no "before" worth comparing: Init and makeBoard stamping an empty
// store, and upgrade's layout rewrite. A writer that never went through load() (none today) gets
// its snapshot here, best effort. It is also where a write's notes become
// printable (landWriteNotes): a note about a result waits for the save.
func (a *App) saveIndex(idx *core.Index) error {
	if a.preWrite == nil {
		if before, err := a.Store.Load(); err == nil {
			a.preWrite = before
		}
	}
	err := a.Store.Save(idx)
	a.landWriteNotes(idx, err == nil)
	if err != nil {
		return err
	}
	a.postWrite = idx
	return nil
}

// saveEpic is saveIndex's epic twin: the one write of an epic shard this package
// makes (upgrade's layout rewrite aside, which has no "before"). The first
// call snapshots the epics as they still stand on disk — the read its verb
// kept for it (epicToWrite), else one of its own; every call folds the
// epic it wrote into the "after" set in memory — never a re-read, so a
// co-located writer landing in between is not blamed on this command. Without
// this, a write that changed only an epic was not compared at all: the first
// `epic add` on a board that requires an epic ([lint].epic_required) put every
// unfiled task into epic-required, and the note README promises for "every
// rule" stayed silent (t-dhzm).
//
// A board whose epic shards hold an id every epic write refuses (none, one
// that names a path, one twice) is refused by the store's own write
// (Store.SaveEpic), for a writer that did not ask before its other writes
// (checkEpicIDs).
func (a *App) saveEpic(e *core.Epic) error {
	if !a.epicsWritten {
		before, err := a.epicsFound, error(nil)
		if before == nil {
			before, err = a.Store.LoadEpics()
		}
		// Non-nil even for a board with no epic yet: nil is "no snapshot", and
		// the board's FIRST epic is exactly the write that must be compared.
		if err == nil {
			a.preEpics = append([]core.Epic{}, before...)
			a.postEpics = append([]core.Epic{}, before...)
		}
	}
	if err := a.Store.SaveEpic(e); err != nil {
		return err
	}
	a.epicsWritten = true
	replaced := false
	for i := range a.postEpics {
		if a.postEpics[i].ID == e.ID {
			a.postEpics[i] = *e
			replaced = true
			break
		}
	}
	if !replaced {
		a.postEpics = append(a.postEpics, *e)
	}
	return nil
}

// WriteFindings is what this App's writes did that their writer has to hear of
// in the same command.
type WriteFindings struct {
	// OverLimit is one line about the repos the writes took past
	// [epic].max_active_per_repo (overLimitNote), "" when there is none.
	OverLimit string
	// LintErrors is the lint errors the writes created (newLintErrors).
	LintErrors []core.Problem
}

// boardState is one side of a write: the tasks and the epics together.
type boardState struct {
	idx   *core.Index
	epics []core.Epic
}

// WriteFindings compares the board as it stood before this App's first write
// with the board as this App last wrote it — tasks AND epics, each side taken
// from the write funnels (saveIndex, saveEpic). The half this process never
// wrote is the same on both sides: the index as it was first read (load), or
// read from disk once here. "After" is what this process saved, not a
// re-read, so a co-located writer landing in between is never blamed on this
// command. The zero value when nothing was written.
//
// It reports, it never refuses: the write already happened, the state can be a
// deliberate step, and lint plus the board's pre-push check are the gate. What
// this buys is that the writer hears it in the same command instead of at push
// time (t-7vgb). Being the one place that holds both sides, it covers every
// command that writes, a repeating task's next occurrence included. One error an
// edit of a task never lands with, so it is reported for a new task and for the
// writers that call saveIndex themselves: ready-blocked (refuseReadyBlocked).
func (a *App) WriteFindings() (WriteFindings, error) {
	wroteIndex := a.preWrite != nil && a.postWrite != nil
	wroteEpics := a.epicsWritten && a.preEpics != nil
	if !wroteIndex && !wroteEpics {
		return WriteFindings{}, nil
	}
	before, after := boardState{a.preWrite, a.preEpics}, boardState{a.postWrite, a.postEpics}
	if !wroteIndex {
		idx := a.preWrite
		if idx == nil {
			var err error
			if idx, err = a.Store.Load(); err != nil {
				return WriteFindings{}, err
			}
		}
		before.idx, after.idx = idx, idx
	}
	if !wroteEpics {
		epics, err := a.Store.LoadEpics()
		if err != nil {
			return WriteFindings{}, err
		}
		before.epics, after.epics = epics, epics
	}
	return WriteFindings{OverLimit: a.overLimitNote(before, after), LintErrors: a.newLintErrors(before, after)}, nil
}

// activeByRepo is the active epics of each repo in one state of the board.
func (a *App) activeByRepo(b boardState) []core.RepoEpics {
	return core.ActiveEpicsByRepo(b.epics, a.epicRepos(b.idx), a.EpicLanes())
}

// overLimitNote tells the writer of a task that it gave a repo one more active
// epic than [epic].max_active_per_repo lets in. A move of an epic that would do
// that is refused (checkActiveEntry); a write to a task goes through, because a
// task that cannot be recorded is lost and an epic that cannot be opened is
// not.
//
// Only a repo that GAINS an epic counts: one more task of an epic already
// there changes nothing, and a line on every write is a line nobody reads. The
// state itself is lint's to repeat (epic-multi-active).
func (a *App) overLimitNote(before, after boardState) string {
	was := a.activeByRepo(before)
	limit := a.Cfg.EpicMaxActivePerRepo
	grown, _ := core.SplitOverLimit(was, a.activeByRepo(after), limit)
	if len(grown) == 0 {
		return ""
	}
	most := 0
	var tasks []string // the ones that hold the slots the write took
	for _, u := range grown {
		most = max(most, len(u.Epics))
		var had []string
		if i := slices.IndexFunc(was, func(w core.RepoEpics) bool { return strings.EqualFold(w.Repo, u.Repo) }); i >= 0 {
			had = was[i].Epics
		}
		for _, e := range u.Epics {
			if !slices.Contains(had, e) {
				tasks = append(tasks, core.SlotTasks(after.idx.Tasks, a.noSlotLanes(), e, u.Repo)...)
			}
		}
	}
	slices.Sort(tasks)
	tasks = slices.Compact(tasks)
	ids := strings.Join(tasks, " ")
	if _, more := CapNames(len(tasks)); more != "" {
		ids = "<id>..." // a command that names a part of them would not undo it
	}
	return fmt.Sprintf("this write goes over the limit of %d active epic(s) per repo: %s — file the work under another epic (`furrow set %s -e <epic>`), or raise the limit (`furrow config set epic.max_active_per_repo %d`)",
		limit, core.OverLimitList(grown), ids, most)
}

// newLintErrors is the lint ERRORS after has and before did not: lintIndex over
// both, leveled by the board's policy exactly as Lint levels it. An error is
// new when it is about a task (or board-level id) the earlier board had no
// error of that code about (errorMembers), so touching a task that was
// already in error says nothing, while a write that puts a DIFFERENT task in
// error (reopening a dep its dependent sits ready on, or declaring the
// board's first epic) is caught.
func (a *App) newLintErrors(before, after boardState) []core.Problem {
	had := map[[2]string]bool{}
	ps := a.indexErrors(before.idx, before.epics)
	members := a.errorMembers(before)
	for _, p := range ps {
		for _, m := range members(p) {
			had[[2]string{p.Code, m}] = true
		}
	}
	var out []core.Problem
	ps = a.indexErrors(after.idx, after.epics)
	members = a.errorMembers(after)
	for _, p := range ps {
		for _, m := range members(p) {
			if !had[[2]string{p.Code, m}] {
				out = append(out, p)
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// errorMembers says who a finding is about. Most findings are about their ID;
// a region finding — one per dep cycle or priority tie, filed under its
// smallest id — is about every task in the region, so a write that only
// shrinks or splits a region (moving its smallest id) is not a new error,
// while a task newly drawn into one is. epic-multi-active is a warn a board may
// raise to an error, and is about every repo over the limit: several are one
// finding, so its ID changes with their number. epic-no-active is the other such
// warn, about every idle repo.
func (a *App) errorMembers(b boardState) func(core.Problem) []string {
	var over []string
	for _, u := range core.OverActiveLimit(a.activeByRepo(b), a.Cfg.EpicMaxActivePerRepo) {
		over = append(over, strings.ToLower(u.Repo))
	}
	cycles := core.CycleRegions(b.idx)
	ties := map[string][]string{}
	for _, tie := range priorityTies(b.idx) {
		ties[tie.ids[0]] = tie.ids
	}
	return func(p core.Problem) []string {
		switch p.Code {
		case "dep-cycle":
			if m, ok := cycles[p.ID]; ok {
				return m
			}
		case "priority-duplicate":
			if m, ok := ties[p.ID]; ok {
				return m
			}
		case "epic-multi-active":
			return over
		case "epic-no-active":
			var idle []string
			for _, r := range a.idleRepos(b.idx, b.epics, a.epicRepos(b.idx)) {
				idle = append(idle, strings.ToLower(r.Repo))
			}
			return idle
		}
		return []string{p.ID}
	}
}

// indexErrors is lintIndex and epic-no-active under the board's lint policy,
// errors only. It runs twice in every write, so it reads no archive.
func (a *App) indexErrors(idx *core.Index, epics []core.Epic) []core.Problem {
	var out []core.Problem
	ps := a.lintIndex(idx, epics)
	ps = append(ps, a.idleRepoProblems(idx, epics, a.boardMembers(idx, a.Clock.Now()))...)
	for _, p := range a.applyLintPolicy(ps) {
		if p.Severity == core.SevError {
			out = append(out, p)
		}
	}
	return out
}
