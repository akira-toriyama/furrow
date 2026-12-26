package core

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// A store files two kinds of record one per shard: a task under
// tasks/<id>.json, an epic under epics/<id>.json. Each kind once had its own
// reader, writer and guards, and three times a guard the tasks had was missing
// for the epics: `upgrade` wrote one of two epics holding one id over the
// other, a hand copy of an epic shard went over the epic it was copied from
// (t-ayx8), and an epic shard without its lists read as null (t-mh2d).
//
// A kind is described once, here (Shards), and everything that reads,
// writes or checks a shard takes the description: the encoder and decoder
// (marshal.go), each store's one reader and one writer (fsstore's shards.go,
// memstore's), the rules below about a shard's name and its id, and lint's
// findings about them. A rule written for one kind is then there for the
// other. What the kinds still differ in is what a record is (its fields, its
// canonical form, what its decoder notes of the shard), never how a shard of
// it is named, read, written, refused or reported.

// Shards describes the shards of one kind of record: what a store files as
// <Dir>/<id>.json. (ShardKind, in merge.go, picks one of the two at run time
// for a path that sync read.)
type Shards[T any] struct {
	// Dir is the kind's directory under the store, and Noun what a message
	// calls one record of the kind.
	Dir, Noun string
	// ID and Title read the two fields a refusal names a record by.
	ID, Title func(*T) string

	canon func(*T) // the form a shard holds a record in
	// note keeps on the record what its shard held that the canonical form
	// it is read in does not show, for the readers that must see it (read
	// true, the decoder), and forgets it once the record is encoded (read
	// false); nil for a kind with nothing to keep.
	note   func(rec *T, read bool)
	extras func(*T) *extras // the record's parked keys (passthrough.go)
	known  []string         // the keys this binary knows
}

// TaskShards and EpicShards are the two kinds. ShardDirs names the directory
// of each, for a question asked of a whole store.
var (
	TaskShards = Shards[Task]{
		Dir: "tasks", Noun: "task",
		ID:     func(t *Task) string { return t.ID },
		Title:  func(t *Task) string { return t.Title },
		canon:  canonicalizeTask,
		note:   noteTaskShard,
		extras: func(t *Task) *extras { return &t.extras },
		known:  taskKnownKeys,
	}
	EpicShards = Shards[Epic]{
		Dir: "epics", Noun: "epic",
		ID:     func(e *Epic) string { return e.ID },
		Title:  func(e *Epic) string { return e.Title },
		canon:  canonicalizeEpic,
		extras: func(e *Epic) *extras { return &e.extras },
		known:  epicKnownKeys,
	}
	ShardDirs = []string{TaskShards.Dir, EpicShards.Dir}
)

// Path returns the store-relative path of the shard named stem:
// <Dir>/<stem>.json. The store owns this path; callers never assemble it.
func (k Shards[T]) Path(stem string) string { return k.Dir + "/" + stem + ".json" }

// ShardName is one shard as a store holds it: the name of its file without
// .json, and the id of the record in it.
type ShardName struct{ Stem, ID string }

// Misnamed reports a shard whose file is not named for the id it holds: a
// hand copy that kept its id, a shard renamed by hand, or a shard with no id.
// A save of the kind files the record under its id and drops this file
// (fsstore's saveShards), unless a refusal stops it first (CheckSave).
func (n ShardName) Misnamed() bool { return n.ID != n.Stem || n.ID == "" }

// CheckSave is what a store asks before it files recs as shards of the kind,
// after its write gate: the one home of the refusals about a record's id.
// Both stores call it for both kinds, and so does whatever must refuse
// exactly what a save would (the app's preview store, a command that asks
// ahead of its first write: CheckHeld). recs is every record of the kind the
// store will hold after the save: a task save is of the whole index, and an
// epic save of every epic as soon as one shard is not named for its id.
//
// held is the shards the store holds, each with the id in it, and names the
// files to repair. It is asked only where a refusal needs it.
//
//   - A record with no id. A save would file it as <Dir>/.json — a hidden
//     shard under no id — and sweep the shard it read: measured, an `add` of
//     another task moved a task shard there at exit 0, away from its body
//     (t-ayx8).
//   - An id that names a path. A save joins the id into the shard's path, so
//     a shard holding `../x` was moved to <store>/x.json the same way, and no
//     load read it again.
//   - One id held by two records. A save keys shards by id, so the two would
//     collapse into one file, and the sweep of stale shards then deletes the
//     loser's: measured on such a board (a hand-copied shard, same inner id
//     under another filename), one ordinary `furrow add` destroyed a task and
//     removed its shard at exit 0.
//
// Reads stay open on purpose — show and lint must keep working to diagnose
// the board — and a misnamed shard whose id is unique is not refused: the
// save files it under its id, which is repair, not loss.
func (k Shards[T]) CheckSave(recs []*T, held func() ([]ShardName, error)) error {
	ids := make([]string, len(recs))
	for i, rec := range recs {
		ids[i] = k.ID(rec)
	}
	return k.checkIDs(ids, func(i int) string { return k.Title(recs[i]) }, held)
}

// CheckHeld is CheckSave asked of the shards a store holds, as they are:
// what every save of the kind to that store refuses until the files are
// repaired. A command asks it of each store it is about to write, ahead of
// anything it writes before the records of the kind — a body line, a
// member's shard — so that its refusal leaves the board as it was.
func (k Shards[T]) CheckHeld(held []ShardName) error {
	ids := make([]string, len(held))
	for i, n := range held {
		ids[i] = n.ID
	}
	return k.checkIDs(ids, nil, func() ([]ShardName, error) { return held, nil })
}

// checkIDs is CheckSave over the ids of the records; title names the record
// at an index, for a refusal that no shard held names a file for.
func (k Shards[T]) checkIDs(ids []string, title func(i int) string, held func() ([]ShardName, error)) error {
	var titles, paths []string
	count := make(map[string]int, len(ids))
	for i, id := range ids {
		count[id]++
		switch {
		case id == "":
			if title != nil {
				titles = append(titles, fmt.Sprintf("%q", title(i)))
			}
		case idNamesPath(id):
			paths = append(paths, id)
		}
	}
	// The shards the save met that hold such an id are the files to repair,
	// and the refusal names them. A save that met none — of an index never
	// loaded, of one new record — names the record instead.
	holding := func(bad func(id string) bool) ([]ShardName, error) {
		names, err := held()
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(slices.Clone(names), func(n ShardName) bool { return !bad(n.ID) }), nil
	}
	if count[""] > 0 {
		why := fmt.Sprintf("a save files each %s under %s/<id>.json, so nothing was written", k.Noun, k.Dir)
		at, err := holding(func(id string) bool { return id == "" })
		if err != nil {
			return err
		}
		if len(at) == 0 {
			return Validationf("", "%s with no id (%s) — %s", k.Noun, strings.Join(titles, ", "), why)
		}
		files := make([]string, len(at))
		for i, n := range at {
			files[i] = k.Path(n.Stem)
		}
		// The name is the id the shard lost, except where an earlier write
		// already moved it to <Dir>/.json.
		hint := " (the file's name without .json)"
		if slices.ContainsFunc(at, func(n ShardName) bool { return n.Stem == "" }) {
			hint = ""
		}
		return Validationf(at[0].Stem,
			"%s shard with no id: %s — %s; repair each file by hand: write its `id`%s, or remove it — `furrow lint` reports each one",
			k.Noun, strings.Join(files, ", "), why, hint)
	}
	if len(paths) > 0 {
		sort.Strings(paths)
		why := fmt.Sprintf("a save files each %s under %s/<id>.json, which is not a file in %s/ for such an id, so nothing was written", k.Noun, k.Dir, k.Dir)
		at, err := holding(idNamesPath)
		if err != nil {
			return err
		}
		if len(at) == 0 {
			return Validationf(paths[0], "%s id that names a path: %s — %s", k.Noun, strings.Join(paths, ", "), why)
		}
		files := make([]string, len(at))
		for i, n := range at {
			files[i] = fmt.Sprintf("%s (id %s)", k.Path(n.Stem), n.ID)
		}
		return Validationf(at[0].Stem,
			"%s shard whose id names a path: %s — %s; repair each file by hand: correct its `id`, or remove it — `furrow lint` reports each one",
			k.Noun, strings.Join(files, ", "), why)
	}
	var dups []string
	for id, n := range count {
		if n > 1 {
			dups = append(dups, id)
		}
	}
	if len(dups) == 0 {
		return nil
	}
	sort.Strings(dups)
	plural := ""
	if len(dups) > 1 {
		plural = "s"
	}
	return Validationf(dups[0],
		"duplicate %s id%s %s — a save keeps one shard per id and DELETES the rest, so nothing was written; repair the extra shard by hand (give it its own id, or remove the file) — `furrow lint` flags every duplicate",
		k.Noun, plural, strings.Join(dups, ", "))
}

// idNamesPath reports an id that holds a path separator. A store joins the id
// into the shard's path, so such an id files the shard in another directory,
// where no load reads it.
func idNamesPath(id string) bool { return strings.ContainsAny(id, `/\`) }

// IDProblems is lint's findings about the ids of one store's records of the
// kind — the findings twin of CheckSave, which refuses a save on each of
// them:
//
//   - empty-id: a record with no id, one finding for all of them. Its id is
//     blank, so it names the files instead, where held finds them (a shard
//     called <Dir>/.json is not even misnamed). Every other finding about
//     such a record waits for the id (DropIDless).
//   - id-pattern: an id that pattern does not match (nil skips the check).
//   - duplicate-id: an id held by two records, once per id.
//
// held is asked only for a record with no id; nil names no file.
func (k Shards[T]) IDProblems(recs []*T, pattern *regexp.Regexp, held func() []ShardName) []Problem {
	var out []Problem
	seen := make(map[string]int, len(recs))
	for _, rec := range recs {
		id := k.ID(rec)
		seen[id]++
		switch {
		case id == "" && seen[id] == 1:
			msg := k.Noun + " has an empty id"
			var files []string
			if held != nil {
				for _, n := range held() {
					if n.ID == "" {
						files = append(files, k.Path(n.Stem))
					}
				}
			}
			if len(files) > 0 {
				msg += " (" + strings.Join(files, ", ") + ")"
			}
			out = append(out, Problem{SevError, "empty-id", id, msg})
		case id != "" && seen[id] == 2:
			out = append(out, Problem{SevError, "duplicate-id", id, fmt.Sprintf("duplicate %s id: %s", k.Noun, id)})
		case id != "" && seen[id] == 1 && pattern != nil && !pattern.MatchString(id):
			out = append(out, Problem{SevError, "id-pattern", id, fmt.Sprintf("%s id %q does not match the configured %s id pattern", k.Noun, id, k.Noun)})
		}
	}
	return out
}

// MisnamedProblems is lint's shard-misnamed for one store's shards of the
// kind: each file whose name is the id of no record of the kind there. dir is
// the store's place under the board directory ("" or "archive/"). A save
// files every record under its id and drops the file it read, so two shards
// that hold each other's id are put right by the next write, and only a name
// that is no record's id is reported. A second shard of one id is
// duplicate-id's as well, which names the id and no file.
func (k Shards[T]) MisnamedProblems(stems []string, isID func(id string) bool, dir string) []Problem {
	var out []Problem
	for _, stem := range stems {
		if !isID(stem) {
			out = append(out, Problem{SevError, "shard-misnamed", stem,
				fmt.Sprintf("%s shard %s's filename does not match the id it carries", k.Noun, dir+k.Path(stem))})
		}
	}
	return out
}

// DropIDless leaves out of ps every finding about a record with no id but
// the one that says so (empty-id, IDProblems). The others would name the
// record by its blank id, and the command one names would not reach it
// (`furrow set  -e <epic>`): they are made again once the id is back. A
// finding about a file is kept (fileFindings): its ID is the file's name, and
// a file called .json or .md is no record with no id.
func DropIDless(ps []Problem) []Problem {
	return slices.DeleteFunc(ps, func(p Problem) bool { return p.ID == "" && p.Code != "empty-id" && !fileFindings[p.Code] })
}

// fileFindings are lint's codes whose ID is the name of the file they are
// about: a shard's (shard-misnamed) or a body's.
var fileFindings = map[string]bool{"shard-misnamed": true, "orphan-body": true, "conflict-marker": true, "dangling-link": true, "asset-missing": true}

// ShardNames is the shards this index met, each with the id it holds, in name
// order: what a save of the index knows of the store (CheckSave's held). A
// shard whose bytes no longer parse is left out.
func (idx *Index) ShardNames() []ShardName {
	var names []ShardName
	for _, stem := range idx.SeenStems() {
		data, _ := idx.Seen(stem)
		if t, err := UnmarshalTask(data); err == nil {
			names = append(names, ShardName{Stem: stem, ID: t.ID})
		}
	}
	return names
}

// CheckSave is the prelude every Store.Save runs before it touches anything:
// the write gate (writable, the store's own Writable) and then the refusals
// about the ids (CheckUniqueIDs). One function so the stores — and the app's
// preview store, which must refuse exactly what the real Save would — cannot
// drift apart.
func CheckSave(idx *Index, writable func() error) error {
	if err := writable(); err != nil {
		return err
	}
	return CheckUniqueIDs(idx)
}

// CheckUniqueIDs is what Save asks of an index's ids: every task has one that
// names no path, and no two tasks share one — the write-side twin of lint's
// empty-id and duplicate-id errors (Shards.CheckSave has the rules and what
// each one prevents). A refusal names the shards to repair, where the index
// met them (Index.ShardNames); an index that met none is named by its tasks.
func CheckUniqueIDs(idx *Index) error {
	recs := make([]*Task, len(idx.Tasks))
	for i := range idx.Tasks {
		recs[i] = &idx.Tasks[i]
	}
	return TaskShards.CheckSave(recs, func() ([]ShardName, error) { return idx.ShardNames(), nil })
}

// CheckSaveEpics is CheckSave for Store.SaveEpic and Store.DeleteEpic: the
// write gate, then the same refusals over recs, every epic the store will
// hold after the write (Shards.CheckSave). held is the epic shards the store
// holds, which no epic carries with it as an index does.
func CheckSaveEpics(recs []*Epic, writable func() error, held func() ([]ShardName, error)) error {
	if err := writable(); err != nil {
		return err
	}
	return EpicShards.CheckSave(recs, held)
}
