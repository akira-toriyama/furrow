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
	bad, err := misnamedEpics(s, archived)
	if err != nil || len(bad) == 0 {
		return err
	}
	files := make([]string, len(bad))
	for i, b := range bad {
		files[i] = b.String()
	}
	return core.Validationf(bad[0].stem,
		"epic shard not named for the id it holds: %s — an epic is written to epics/<id>.json, over any shard already there, so nothing was written; repair each file by hand: %s",
		strings.Join(files, ", "), epicShardRepair)
}

// epicShardRepair is the hand repair that the refusal and lint both ask for.
const epicShardRepair = "correct its `id`, rename it to <id>.json if no shard has that name, or remove it if it is an extra copy"

// misnamedEpic is an epic shard whose filename is not the id it holds.
type misnamedEpic struct {
	stem string // the filename without .json
	file string // from the board directory
	id   string // "" = it holds none
}

func (m misnamedEpic) String() string {
	if m.id == "" {
		return m.file + " (no id)"
	}
	return m.file + " (id " + m.id + ")"
}

// misnamedEpics lists the shards epicShardNames refuses, in filename order.
func misnamedEpics(s core.Store, archived bool) ([]misnamedEpic, error) {
	dir, inStore := "", func(err error) error { return err }
	if archived {
		dir, inStore = "archive/", inArchive
	}
	stems, err := s.ListEpicIDs()
	if err != nil {
		return nil, inStore(err)
	}
	var bad []misnamedEpic
	for _, stem := range stems {
		e, ok, err := s.LoadEpic(stem)
		if err != nil {
			return nil, inStore(err)
		}
		if ok && (e.ID != stem || e.ID == "") {
			bad = append(bad, misnamedEpic{stem: stem, file: dir + core.EpicPath(stem), id: e.ID})
		}
	}
	return bad, nil
}

// lintEpicShardNames is shard-misnamed for the epic shards of one store: the
// board on which every command that writes an epic is refused (epicShardNames),
// said before one of them is run. A second shard of one id is
// epic-duplicate-id's as well, which names the id and no file.
func lintEpicShardNames(s core.Store, archived bool) ([]core.Problem, error) {
	bad, err := misnamedEpics(s, archived)
	if err != nil {
		return nil, err
	}
	refused := "the commands that write an epic refuse"
	if archived {
		refused = "`furrow upgrade` and `furrow tidy --unknown-keys` refuse to write archive/'s epics"
	}
	var ps []core.Problem
	for _, b := range bad {
		ps = append(ps, core.Problem{Severity: core.SevError, Code: "shard-misnamed", ID: b.stem,
			Msg: fmt.Sprintf("epic shard %s is not named for the id it holds, so %s — %s", b, refused, epicShardRepair)})
	}
	return ps, nil
}

// checkEpicShardNames is epicShardNames for the board's own store. An epic
// verb asks it before anything it writes ahead of the epic (a body line, a
// member's shard), so that its refusal leaves the board as it was.
func (a *App) checkEpicShardNames() error {
	return epicShardNames(a.Store, false)
}
