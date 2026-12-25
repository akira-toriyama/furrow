package app

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epicShardNames refuses a store with an epic shard whose filename is not the
// id it holds: a hand copy that kept its id, or a shard with none. The rule
// and what it prevents are core's (core.Shards.CheckNames), and every write of
// an epic asks it of its own store (Store.SaveEpic, Store.DeleteEpic).
//
// A command asks it here as well, of each store it is about to write and
// before its first write of anything: `upgrade` and `tidy` of each store they
// rewrite, the epic verbs of the board (App.checkEpicShardNames). The store's
// own refusal would come after the command's other writes — a body line, a
// member's shard — and could not name the store.
//
// The tasks need only core.CheckUniqueIDs: a Save drops the misnamed file it
// read, and SaveEpic does not (core.Shards.Refiles).
//
// archived says the store is archive/: its shards are named under that
// directory, as is one a load here cannot parse (inArchive).
func epicShardNames(s core.Store, archived bool) error {
	names, err := epicShardsHeld(s, archived)
	if err != nil {
		return err
	}
	return core.EpicShards.CheckNames(names, storeDir(archived))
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
			names = append(names, core.ShardName{Stem: stem, ID: e.ID})
		}
	}
	return names, nil
}

// lintShardNames is shard-misnamed for one store, both kinds of shard: a file
// whose name is not the id it holds. taskIDs is the ids of the store's tasks
// as its index folded them.
//
// The two kinds are judged as their saves treat such a file
// (core.Shards.Refiles). A task's finding asks the set of ids: a Save files
// every task under its id and drops the file it read, so two shards that hold
// each other's id are put right by the next write, and only a name that is no
// task's id is reported. An epic's finding asks each shard: a write files an
// epic under its id and leaves the misnamed file, so those two shards are as
// broken as a copy, and every command that writes an epic is refused on the
// store (epicShardNames) — the finding says so before one of them is run. A
// second shard of one id is duplicate-id's or epic-duplicate-id's as well,
// which name the id and no file.
func lintShardNames(s core.Store, archived bool, taskIDs func(id string) bool) ([]core.Problem, error) {
	dir := storeDir(archived)
	stems, err := s.ListTaskIDs()
	if err != nil {
		return nil, err
	}
	var ps []core.Problem
	for _, stem := range stems {
		if !taskIDs(stem) {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "shard-misnamed", ID: stem,
				Msg: fmt.Sprintf("task shard %s's filename does not match the id it carries", dir+core.TaskPath(stem))})
		}
	}
	names, err := epicShardsHeld(s, archived)
	if err != nil {
		return nil, err
	}
	refused := "the commands that write an epic refuse"
	if archived {
		refused = "`furrow upgrade` and `furrow tidy --unknown-keys` refuse to write archive/'s epics"
	}
	for _, n := range core.Misnamed(names) {
		ps = append(ps, core.Problem{Severity: core.SevError, Code: "shard-misnamed", ID: n.Stem,
			Msg: fmt.Sprintf("epic shard %s is not named for the id it holds, so %s — %s", core.EpicShards.Describe(n, dir), refused, core.ShardNameRepair)})
	}
	return ps, nil
}

// checkEpicShardNames is epicShardNames for the board's own store. An epic
// verb asks it before anything it writes ahead of the epic (a body line, a
// member's shard), so that its refusal leaves the board as it was.
func (a *App) checkEpicShardNames() error {
	return epicShardNames(a.Store, false)
}
