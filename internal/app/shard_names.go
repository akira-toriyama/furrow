package app

import (
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// epicIDs refuses a store whose epic shards hold an id that every write of an
// epic to it refuses: none, one that names a path, or one held twice
// (core.Shards.CheckHeld; the store's write asks the same, Store.SaveEpic).
// It is the epics' twin of core.CheckUniqueIDs, which a task write asks of
// the index it loaded; the epics have no index, so this reads the shards.
//
// A command asks it of each store it is about to write, before its first
// write of anything: `upgrade` and `tidy` of each store they rewrite, the epic
// verbs of the board (App.checkEpicIDs). The store's own refusal would come
// after the command's other writes — a body line, a member's shard, the
// followers an anchor move re-dates — and could not name the store.
//
// A shard not named for the id it holds is not refused: the write files it
// under its id, as a task Save does.
//
// archived says the store is archive/: the refusal and a shard a load here
// cannot parse are named as archive/'s (inArchiveStore, inArchive).
func epicIDs(s core.Store, archived bool) error {
	names, err := epicShardsHeld(s, archived)
	if err != nil {
		return err
	}
	err = core.EpicShards.CheckHeld(names)
	if archived {
		return inArchiveStore(err)
	}
	return err
}

// storeDir is a store's place under the board directory, as a message
// prefixes a file in it.
func storeDir(archived bool) string {
	if archived {
		return "archive/"
	}
	return ""
}

// epicShardsHeld lists the epic shards a store holds, each with the id in it,
// in filename order.
func epicShardsHeld(s core.Store, archived bool) ([]core.ShardName, error) {
	inStore := func(err error) error { return err }
	if archived {
		inStore = inArchive
	}
	stems, err := s.ListEpicIDs()
	if err != nil {
		return nil, inStore(err)
	}
	var names []core.ShardName
	for _, stem := range stems {
		e, ok, err := s.LoadEpic(stem)
		if err != nil {
			return nil, inStore(err)
		}
		if ok {
			// Its bytes as a save would write them, which a copy's are too:
			// what tells a copy from another epic (core's duplicate refusal).
			data, _ := core.MarshalEpic(e)
			names = append(names, core.ShardName{Stem: stem, ID: e.ID, Data: data})
		}
	}
	return names, nil
}

// lintShardNames is shard-misnamed for one store, both kinds of shard
// (core.Shards.MisnamedProblems): a file whose name is the id of no record of
// its kind there. taskIDs and epicIDs are the ids of the store's tasks and
// epics as its loads read them.
func lintShardNames(s core.Store, archived bool, taskIDs, epicIDs func(id string) bool) ([]core.Problem, error) {
	dir := storeDir(archived)
	stems, err := s.ListTaskIDs()
	if err != nil {
		return nil, err
	}
	ps := core.TaskShards.MisnamedProblems(stems, taskIDs, dir)
	if stems, err = s.ListEpicIDs(); err != nil {
		return nil, err
	}
	return append(ps, core.EpicShards.MisnamedProblems(stems, epicIDs, dir)...), nil
}

// checkEpicIDs is epicIDs for the board's own store. An epic verb asks it
// before anything it writes ahead of the epic (a body line, a member's shard),
// so that its refusal leaves the board as it was.
func (a *App) checkEpicIDs() error {
	return epicIDs(a.Store, false)
}

// checkEpicIDsIn is checkEpicIDs for a verb that holds the board's epics as
// one read found them. Each shard is one of them (Store.LoadEpics), so their
// ids alone say whether a write is refused; the shards are read again only
// to word the refusal, which names the files.
func (a *App) checkEpicIDsIn(epics []core.Epic) error {
	recs := make([]*core.Epic, len(epics))
	for i := range epics {
		recs[i] = &epics[i]
	}
	if core.EpicShards.CheckSave(recs, func() ([]core.ShardName, error) { return nil, nil }) == nil {
		return nil
	}
	return a.checkEpicIDs()
}

// heldEpicShards is the board's epic shards for lint's empty-id finding,
// which names the file of an epic with no id. Asked only when there is one,
// and a store it cannot list names none.
func (a *App) heldEpicShards() []core.ShardName {
	names, _ := epicShardsHeld(a.Store, false)
	return names
}

// epicRecordIn is resolveEpicIn that returns the epic itself, one of epics:
// found by the id its shard holds, as a task is, not by the name of its file —
// the store files it under its id at the next write (Store.SaveEpic), but
// until then a hand edit may have put it under another name.
func (a *App) epicRecordIn(ref string, epics []core.Epic) (*core.Epic, error) {
	id, err := a.resolveEpicIn(ref, epics)
	if err != nil {
		return nil, err
	}
	if e := findEpic(epics, id); e != nil {
		return e, nil
	}
	return nil, core.NotFound(id)
}

// epicToWrite is the epic ref names among epics — the board's, as one read
// found them — for the verb that goes on to write it (mutateEpic). u is that
// write, for the miss on a ref that is a task's id (epicSubjectMiss). The
// write is refused here, ahead of anything it writes before the epic, on a
// board every write of an epic is refused on (checkEpicIDsIn), and the read
// is kept as the epics before it (saveEpic), which is one read of the board
// fewer for each.
func (a *App) epicToWrite(ref string, u taskUse, epics []core.Epic) (*core.Epic, error) {
	e, err := a.epicRecordIn(ref, epics)
	if err != nil {
		return nil, a.epicSubjectMiss(ref, u, err)
	}
	if err := a.checkEpicIDsIn(epics); err != nil {
		return nil, err
	}
	// Copies: the write edits e, which is one of epics, in place.
	a.epicsFound = make([]core.Epic, len(epics))
	for i := range epics {
		a.epicsFound[i] = core.CloneEpic(epics[i])
	}
	return e, nil
}
