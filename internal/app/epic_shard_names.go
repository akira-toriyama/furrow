package app

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epicShardNames refuses a store with an epic shard whose filename is not the
// id it holds: a hand copy that kept its id, or a shard with none. A store
// files an epic under its id (SaveEpic), so writing an epic read from such a
// shard lands on the epic it was copied from — gone at exit 0, measured for
// `upgrade`, `tidy --unknown-keys`, `epic move` and `epic rm --force` — or
// beside the shard it was read from, which leaves the id held twice. One
// comparison finds every duplicate too: of two shards holding one id, at most
// one has its name.
//
// Every command that writes an epic asks this of the store it writes, before
// its first write: `upgrade` and `tidy` of each store they rewrite, the epic
// verbs of the board (App.checkEpicShardNames), and saveEpic once more, for a
// writer that did not ask.
//
// The tasks need only core.CheckUniqueIDs: a Save drops the misnamed file it
// read, and SaveEpic does not.
//
// archived says the store is archive/: its shards are named under that
// directory, as is one a load here cannot parse (inArchive).
func epicShardNames(s core.Store, archived bool) error {
	dir, inStore := "", func(err error) error { return err }
	if archived {
		dir, inStore = "archive/", inArchive
	}
	stems, err := s.ListEpicIDs()
	if err != nil {
		return inStore(err)
	}
	var subject string
	var bad []string
	for _, stem := range stems {
		e, ok, err := s.LoadEpic(stem)
		if err != nil {
			return inStore(err)
		}
		if !ok || (e.ID == stem && e.ID != "") {
			continue
		}
		if len(bad) == 0 {
			subject = stem
		}
		holds := "no id"
		if e.ID != "" {
			holds = "id " + e.ID
		}
		bad = append(bad, fmt.Sprintf("%s%s (%s)", dir, core.EpicPath(stem), holds))
	}
	if len(bad) == 0 {
		return nil
	}
	return core.Validationf(subject,
		"epic shard not named for the id it holds: %s — an epic is written to epics/<id>.json, over any shard already there, so nothing was written; repair each file by hand: correct its `id`, rename it to <id>.json if no shard has that name, or remove it if it is an extra copy",
		strings.Join(bad, ", "))
}

// checkEpicShardNames is epicShardNames for the board's own store. An epic
// verb asks it before anything it writes ahead of the epic (a body line, a
// member's shard), so that its refusal leaves the board as it was.
func (a *App) checkEpicShardNames() error {
	return epicShardNames(a.Store, false)
}
