package app

import (
	"slices"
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
// and it never sees a write made after its first read of a store: a command
// that writes reads through the App. Each of the App's own reads of these
// names (List, Next, …) is one read of a run of its own.
//
// The -q of a `next` read is compiled for each of the run's reads, and reads
// what it asks for through the App: next asks for a body of a ready task
// alone, a handful where `ls -q` asks for the board's.
type ReadRun struct {
	snapshot
	lookup struct {
		once sync.Once
		idx  *core.Index
	}
}

// NewReadRun returns a run over the board; nothing is loaded until a read
// needs it.
func (a *App) NewReadRun() *ReadRun {
	return &ReadRun{snapshot: snapshot{a: a}}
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
	r.lookup.once.Do(func() { r.lookup.idx, _ = r.a.archiveLookup() })
	return r.lookup.idx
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

// Tree is App.Tree on the run's snapshot.
func (r *ReadRun) Tree(o QueryOpts) ([]TreeGroup, error) {
	a := r.a
	limit := o.Limit
	o.Limit = 0 // the limit is on groups, applied after they are built
	epics, err := r.epicList()
	if err != nil {
		return nil, err
	}
	if o.Epic != "" {
		if o.Epic, err = a.resolveEpicIn(o.Epic, epics); err != nil {
			return nil, err
		}
	}
	rootID := o.Epic
	tasks, idx, err := r.list(o)
	if err != nil {
		return nil, err
	}

	doneIDs, now := r.done(idx, o.Archived), a.Clock.Now()

	// members[epicID] preserves the incoming order, so tasks inside a group keep
	// whatever order the query produced (canonical lane->priority->id, or --sort's).
	members := map[string][]core.Task{}
	var unfiled []core.Task
	known := core.EpicsByID(epics)
	for _, t := range tasks {
		// An epic that does not exist (lint's epic-missing) has no group to hold
		// the task, so it is drawn with the unfiled ones rather than dropped.
		if known[t.Epic] == nil {
			unfiled = append(unfiled, t)
			continue
		}
		members[t.Epic] = append(members[t.Epic], t)
	}

	// Roll-ups run over the FULL index, never the filtered set, so `--lane ready` can
	// not make an epic look 1/1 when it is 1/7. The filtered `members` map drives
	// only what the tree DRAWS.
	in := a.membersIn(idx, epics, now)
	lanes := a.EpicLanes()

	groups := make([]TreeGroup, 0, len(members)+1)
	for i := range epics {
		e := &epics[i]
		if rootID != "" && e.ID != rootID {
			continue
		}
		if rootID == "" && len(members[e.ID]) == 0 {
			continue
		}
		st := in.stats[e.ID]
		p := st.progress()
		groups = append(groups, TreeGroup{
			Epic:     e,
			Repos:    in.repos[e.ID],
			Active:   e.IsActive(lanes),
			Progress: &p,
			Stuck:    st.stuck(e, lanes),
			OpenDeps: openEpicDeps(e, epics, lanes),
			Waiting:  st.waiting(),
			Tasks:    a.treeNodes(idx, members[e.ID], doneIDs, now),
		})
	}
	slices.SortStableFunc(groups, func(x, y TreeGroup) int { return compareEpics(x.Epic, y.Epic, lanes) })

	// The unfiled group is appended LAST and is suppressed when a single epic was
	// requested (`--tree -e <id>` asked about one epic, not about the backlog
	// of unfiled work; -e already filtered the unfiled tasks out).
	if rootID == "" && len(unfiled) > 0 {
		groups = append(groups, TreeGroup{Tasks: a.treeNodes(idx, unfiled, doneIDs, now)})
	}
	if limit > 0 && len(groups) > limit {
		groups = groups[:limit]
	}
	return groups, nil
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

// Next is App.Next on the run's snapshot.
func (r *ReadRun) Next(o QueryOpts) ([]core.Task, error) {
	tasks, _, err := r.NextAndHeld(o)
	return tasks, err
}

// NextAndHeld is App.NextAndHeld on the run's snapshot.
func (r *ReadRun) NextAndHeld(o QueryOpts) (tasks []core.Task, held int, err error) {
	idx, scope, err := r.scoped(o)
	if err != nil {
		return nil, 0, err
	}
	o.ByAssignee = true
	return r.a.nextIn(idx, scope, o)
}

// NextWorkedElsewhere is App.NextWorkedElsewhere on the run's snapshot.
func (r *ReadRun) NextWorkedElsewhere(o QueryOpts) (int, error) {
	if o.here() == "" {
		return 0, nil
	}
	idx, scope, err := r.scoped(o)
	if err != nil {
		return 0, err
	}
	return r.a.workedElsewhereIn(idx, scope, o)
}

// NextHiddenByRepo is App.NextHiddenByRepo on the run's snapshot.
func (r *ReadRun) NextHiddenByRepo(o QueryOpts) (RepoHidden, error) {
	if o.Epic == "" || o.here() == "" {
		return RepoHidden{}, nil
	}
	idx, err := r.board()
	if err != nil {
		return RepoHidden{}, err
	}
	return r.a.hiddenByRepoIn(idx, o)
}

// NextOutsideLanes is App.NextOutsideLanes on the run's snapshot.
func (r *ReadRun) NextOutsideLanes(o QueryOpts) (lanes []LaneCount, startAhead int, err error) {
	if len(o.Lanes) > 0 {
		return nil, 0, nil
	}
	idx, scope, err := r.scoped(o)
	if err != nil {
		return nil, 0, err
	}
	return r.a.nextOutsideLanesIn(idx, scope, o)
}

// NextHiddenByFocus is App.NextHiddenByFocus on the run's snapshot.
func (r *ReadRun) NextHiddenByFocus(o QueryOpts) (FocusHidden, error) {
	idx, scope, err := r.scoped(o)
	if err != nil {
		return FocusHidden{}, err
	}
	return r.a.hiddenByFocusIn(idx, scope, o)
}

// Due is App.Due on the run's snapshot.
func (r *ReadRun) Due(o QueryOpts) (DueSummary, error) {
	idx, err := r.board()
	if err != nil {
		return DueSummary{}, err
	}
	return r.a.dueIn(idx, o), nil
}
