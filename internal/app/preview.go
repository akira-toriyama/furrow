package app

import (
	"errors"
	"slices"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// A selection preview runs the write itself on a fork whose store absorbs it
// (previewStore), so what the preview promises is what the apply does — every
// refusal included — instead of a second copy of the apply's rules. The fork
// never leaves this package: a caller holds a Write and asks Do or
// PreviewWrite for it.

// Write is one selection write as a value. Only this package builds one (the
// runner is unexported), so a preview can only run a real apply path.
type Write struct {
	run func(a *App, board boardRead, ids []string) (WriteResult, error)
	// vet judges the write's options alone, before any row: PreviewWrite
	// returns its refusal as the error whatever the selection's size, so an
	// option the one-id apply would refuse under the row's id (Set's
	// validateSetOpts) never reads as a refusal of that row. nil = nothing to
	// judge apart from the rows.
	vet func(a *App) error
}

// WriteResult is what an apply returns: the saved tasks and their series
// reports in selection order, the respace a single-id set caused, and, from Do
// alone, the tasks the write unblocked (App.unblocked).
type WriteResult struct {
	Tasks      []*core.Task
	Reports    []*RepeatReport
	Renumbered []core.PriorityChange
	Unblocked  map[string][]TaskRef
}

// WritePreview is a preview's verdict: the refused rows, or — only when none
// was refused — the result the apply would return.
type WritePreview struct {
	Refusals []Refusal
	Result   *WriteResult
}

// Refusal is one refusal the apply raised and the rows it names; IDs is empty
// for a refusal that named no row once the named ones were narrowed away.
type Refusal struct {
	IDs []string
	Err *core.Error
}

// SetWrite is `set`.
func SetWrite(o SetOpts) Write {
	return Write{vet: func(a *App) error { return a.NewReadRun().VetSet(o) }, run: func(a *App, board boardRead, ids []string) (WriteResult, error) {
		return a.setMany(board, ids, o)
	}}
}

// MoveWrite is `move <lane>`.
func MoveWrite(lane string, note *string) Write {
	return Write{vet: func(a *App) error { return a.laneWritable("", lane) }, run: func(a *App, board boardRead, ids []string) (WriteResult, error) {
		return a.moveMany(board, ids, lane, note)
	}}
}

// DoneWrite is `done`: a move to the board's done lane.
func DoneWrite(note *string) Write {
	return Write{vet: func(a *App) error { return a.laneWritable("", a.Cfg.DoneLane) }, run: func(a *App, board boardRead, ids []string) (WriteResult, error) {
		return a.moveMany(board, ids, a.Cfg.DoneLane, note)
	}}
}

// Do runs w for real, on the tasks ids name.
func (a *App) Do(w Write, ids []string) (WriteResult, error) {
	return a.do(w, a.load, ids)
}

func (a *App) do(w Write, board boardRead, ids []string) (WriteResult, error) {
	res, err := w.run(a, board, ids)
	if err == nil {
		res.Unblocked = a.unblocked(res.Tasks)
	}
	return res, err
}

// Selection is the tasks a write's -q selects and the read of the board that
// found them, which their write starts from: a query names the tasks, so
// without it the board would be read once to select and again to write.
type Selection struct {
	Tasks []core.Task

	a *App
	// run holds the read, until a write takes it (board).
	run *ReadRun
}

// Select is List for a write, which goes on to the tasks it selected (Do).
func (r *ReadRun) Select(o QueryOpts) (*Selection, error) {
	tasks, err := r.List(o)
	if err != nil {
		return nil, err
	}
	return &Selection{Tasks: tasks, a: r.a, run: r}, nil
}

// IDs is the ids of the selected tasks, in the selection's order.
func (s *Selection) IDs() []string {
	ids := make([]string, len(s.Tasks))
	for i := range s.Tasks {
		ids[i] = s.Tasks[i].ID
	}
	return ids
}

// Do runs w for real, on the selected tasks. The run they were read in is
// spent then: the write edits the index the run holds.
func (s *Selection) Do(w Write) (WriteResult, error) {
	return s.a.do(w, s.board, s.IDs())
}

// board is the index the write starts from: the run's, handed out once. A write
// that is refused may leave its edit in the index it was given, so a later
// write of the same Selection loads the board again (Route.board's rule).
func (s *Selection) board() (*core.Index, error) {
	if run := s.run; run != nil {
		s.run = nil
		return run.board()
	}
	return s.a.load()
}

// PreviewWrite runs w on a fork and names every row the apply refuses. The
// apply stops at its first refusal, so the rows that refusal names are set
// aside and the write runs again on the rest, until it passes or refuses
// without naming a row. A refusal that names no row on the first pass is not
// about the selection (a bad option, the anchor epic's missing day over rows
// that all pass the rest) and comes back as the error, as does any error that
// is not exit 2: neither is a row the selection can be narrowed by.
func (a *App) PreviewWrite(w Write, ids []string) (*WritePreview, error) {
	fork := a.previewFork()
	if w.vet != nil {
		if err := w.vet(fork); err != nil {
			return nil, err
		}
	}
	// A board no save may land on (a duplicate id, a shard with none) is not a
	// row's fault, and no narrower selection passes it: the apply refuses that
	// board for any row at all.
	if err := fork.Store.(*previewStore).savable(); err != nil {
		return nil, err
	}
	rest := slices.Clone(ids)
	var refusals []Refusal
	for pass := 0; ; pass++ {
		if pass > 0 {
			fork = fork.previewPass()
		}
		res, err := w.run(fork, fork.load, rest)
		if err == nil {
			if len(refusals) > 0 {
				return &WritePreview{Refusals: refusals}, nil
			}
			return &WritePreview{Result: &res}, nil
		}
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.CodeValidation {
			return nil, err
		}
		rows := refusedRows(ce, rest)
		if len(rows) == 0 {
			if pass == 0 {
				return nil, err
			}
			return &WritePreview{Refusals: appendRefusal(refusals, Refusal{Err: ce})}, nil
		}
		refusals = appendRefusal(refusals, Refusal{IDs: rows, Err: ce})
		rest = slices.DeleteFunc(rest, func(id string) bool { return slices.Contains(rows, id) })
		if len(rest) == 0 {
			return &WritePreview{Refusals: refusals}, nil
		}
	}
}

// refusedRows is the rows of the selection a refusal names: its Subject when
// that is one of them, else the id lists in its details (refusedBatchErr's
// shape, which leaves Subject empty for a batch). Details are read only when
// the Subject is not a row: a refusal about one row may name others in its
// details (the series-fork refusals name the task to set instead).
//
// A ready-blocked refusal is the exception: its Subject is the task that would
// be blocked, which can be in the selection without being the row to set aside
// (blockedRow.atFault).
func refusedRows(ce *core.Error, rows []string) []string {
	details, ok := ce.Details.(map[string]any)
	blocked, _ := details["blocked"].([]blockedRow)
	if blocked == nil && slices.Contains(rows, ce.Subject) {
		return []string{ce.Subject}
	}
	if !ok {
		return nil
	}
	var named []string
	for _, b := range blocked {
		for _, id := range b.atFault() {
			if slices.Contains(rows, id) && !slices.Contains(named, id) {
				named = append(named, id)
			}
		}
	}
	for _, v := range details {
		ids, ok := v.([]string)
		if !ok {
			continue
		}
		for _, id := range ids {
			if slices.Contains(rows, id) && !slices.Contains(named, id) {
				named = append(named, id)
			}
		}
	}
	// Selection order, whatever order the details map was walked in.
	slices.SortFunc(named, func(x, y string) int { return slices.Index(rows, x) - slices.Index(rows, y) })
	return named
}

// appendRefusal merges r into the last refusal when both say the same thing
// (kind and message), so a refusal raised one row per pass reads as one.
func appendRefusal(rs []Refusal, r Refusal) []Refusal {
	if n := len(rs); n > 0 && rs[n-1].Err.Kind == r.Err.Kind && rs[n-1].Err.Msg == r.Err.Msg {
		rs[n-1].IDs = append(rs[n-1].IDs, r.IDs...)
		return rs
	}
	return append(rs, r)
}

// previewFork is a with its Store swapped for a previewStore over a's and its
// clock frozen at this instant — the snapshot every pass of one preview
// shares — and with none of a's per-process write state. Built field by field so a field added to App is
// zero here until it is classified (TestPreviewForkFieldsClassified).
func (a *App) previewFork() *App {
	return a.forkOnto(newPreviewStore(a.Store, a.refuseInCopy("write")), frozenClock(a.Clock.Now()))
}

// previewPass is the next pass of the preview f was forked for: the same
// board snapshot and clock, with what the last pass staged and queued
// dropped.
func (f *App) previewPass() *App {
	st := f.Store.(*previewStore)
	st.reset()
	return f.forkOnto(st, f.Clock)
}

func (a *App) forkOnto(st *previewStore, clk core.Clock) *App {
	return &App{
		// Replaced: the absorbing store, the frozen clock.
		Store: st,
		Clock: clk,
		// Copied: what Open resolved — read by the apply, never written by it.
		Cfg:           a.Cfg,
		Dir:           a.Dir,
		Warnings:      slices.Clone(a.Warnings),
		Loc:           a.Loc,
		DefaultRepo:   a.DefaultRepo,
		AutoFilter:    a.AutoFilter,
		ScopeWarnings: slices.Clone(a.ScopeWarnings),
		BoardRepos:    slices.Clone(a.BoardRepos),
		Source:        a.Source,
		ScopeDeclared: a.ScopeDeclared,
		DraftExits:    a.DraftExits,
		CopyOf:        a.CopyOf,
		As:            a.As,
		sleep:         a.sleep,
		// Zero: AutoCommit (a fork has nothing to commit) and every piece of
		// per-process write state — notes, bodiesTouched and bodyBefore, the
		// pre/post write snapshots, their epic twins and epicsFound — and boardLock: the
		// lock is the process's, held (or not) by a, and a fork writes nothing
		// to wait for, nor keeps a stdin (stdinKept). syncing and Waiting
		// likewise: a fork runs no Sync, and it opens no read of its own
		// (reading, readMark, askingLock).
	}
}

type frozenClock time.Time

func (c frozenClock) Now() time.Time { return time.Time(c) }
