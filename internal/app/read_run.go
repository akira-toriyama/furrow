package app

import (
	"sync"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// ReadRun answers one command's reads of the board from one snapshot, as a
// SearchRun answers a search's: each store's index and the epics are loaded
// once, and each body a list's -q asks for is read once, however many reads
// the command makes. `ls` reads for its rows and again for the rows its notes
// count, and `next` for its tasks and then once for each of its notes, and
// every one of those reads loaded the board again: `ls` twice, `next` four
// times and more (t-b9rm). Each read still applies its own filters, order, -n
// cap and errors as a read on its own does; only the loads are shared, so no
// read can see a board another read of the same command did not.
//
// A run keeps what it read until it is dropped, so it lives for one command,
// and it never sees a write made after its first read of a store. A write whose
// tasks a query selects takes the run's read over (Select), and the run is
// spent with it.
//
// The -q of a `next` read is compiled for each of the run's reads, and reads
// what it asks for through the App: next asks for a body of a ready task
// alone, a handful where `ls -q` asks for the board's.
type ReadRun struct {
	snapshot
	archive func() *core.Index // the archive of a read that does not scan it: archiveLookup, once
}

// NewReadRun returns a run over the board; nothing is loaded until a read
// needs it.
func (a *App) NewReadRun() *ReadRun {
	return &ReadRun{
		snapshot: newSnapshot(a),
		archive: sync.OnceValue(func() *core.Index {
			idx, _ := a.archiveLookup()
			return idx
		}),
	}
}

// board is the run's snapshot of the hot index.
func (r *ReadRun) board() (*core.Index, error) {
	src, err := r.taskStore(false)
	if err != nil {
		return nil, err
	}
	return src.idx, nil
}

// other is App.otherIndex, once for the run: the store a read of one does not
// scan.
func (r *ReadRun) other(archived bool) *core.Index {
	if archived {
		return r.storeIndex(false)
	}
	return r.archive()
}

// ResolveRepo is App.ResolveRepo on the run's snapshot.
func (r *ReadRun) ResolveRepo(arg string) (string, error) {
	idx, err := r.board()
	if err != nil {
		return "", err
	}
	return resolveRepoIn(arg, "", repoUniverse(idx, r.a.BoardRepos))
}

// ResolveEpic is App.ResolveEpic on the run's snapshot.
func (r *ReadRun) ResolveEpic(ref string) (string, error) {
	epics, err := r.epicList()
	if err != nil {
		return "", err
	}
	id, err := r.a.resolveEpicIn(ref, epics)
	return id, r.a.epicRefMiss(ref, err)
}

// UnmatchedIDs is App.UnmatchedIDs on the run's snapshots.
func (r *ReadRun) UnmatchedIDs(o QueryOpts) (ids, elsewhere []string, err error) {
	return unmatchedIDs(o, func(archived bool) (*core.Index, error) {
		if archived != o.Archived {
			return r.other(o.Archived), nil
		}
		src, err := r.taskStore(archived)
		if err != nil {
			return nil, err
		}
		return src.idx, nil
	})
}

// List is App.List on the run's snapshot.
func (r *ReadRun) List(o QueryOpts) ([]core.Task, error) {
	tasks, _, err := r.list(o)
	return tasks, err
}

// list is List's engine, returning the matched, sorted and capped tasks and
// the index they were matched in, for ListItems and Tree to say more about
// the same rows.
func (r *ReadRun) list(o QueryOpts) ([]core.Task, *core.Index, error) {
	if err := r.a.validateLaneFilter(o.Lane); err != nil {
		return nil, nil, err
	}
	if err := validateSortField(o.Sort); err != nil {
		return nil, nil, err
	}
	src, err := r.taskStore(o.Archived)
	if err != nil {
		return nil, nil, err
	}
	tasks, err := r.a.matchWith(src.idx, o, queryRead{
		loadBody:   src.bodies.get,
		loadBodies: src.bodies.getAll,
		loadOther:  func() *core.Index { return r.other(o.Archived) },
		loadEpics:  r.epicList,
	})
	return tasks, src.idx, err
}

// done is the done set of a read of idx, one of the run's snapshots.
func (r *ReadRun) done(idx *core.Index, archived bool) map[string]bool {
	return r.a.readDone(idx, archived, func() *core.Index { return r.other(true) })
}

// ListItems is App.ListItems on the run's snapshot.
func (r *ReadRun) ListItems(o QueryOpts) ([]ListItem, error) {
	tasks, idx, err := r.list(o)
	if err != nil {
		return nil, err
	}
	return r.a.listItemsIn(idx, tasks, r.done(idx, o.Archived), r.a.Clock.Now()), nil
}

// nextScope is App.nextScopeIn over idx and the run's epics.
func (r *ReadRun) nextScope(idx *core.Index, o QueryOpts) (EpicScope, error) {
	if o.Epic != "" || o.AllEpics {
		return EpicScope{}, nil
	}
	epics, err := r.epicList()
	if err != nil {
		return EpicScope{}, err
	}
	return r.a.nextScopeIn(epics, r.a.epicRepos(idx), o), nil
}

// scoped is the run's hot index and the active-epic scope of a Next read
// with o: what each of next's reads starts from.
func (r *ReadRun) scoped(o QueryOpts) (*core.Index, EpicScope, error) {
	idx, err := r.board()
	if err != nil {
		return nil, EpicScope{}, err
	}
	scope, err := r.nextScope(idx, o)
	return idx, scope, err
}
