package core

import (
	"fmt"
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
// memstore's), and the rules below about a shard's name and its id. A rule
// written for one kind is then there for the other, and where the kinds differ
// the difference is a field of the description, beside its reason.

// Shards describes the shards of one kind of record: what a store files as
// <Dir>/<id>.json. (ShardKind, in merge.go, picks one of the two at run time
// for a path that sync read.)
type Shards[T any] struct {
	// Dir is the kind's directory under the store, and Noun what a message
	// calls one record of the kind.
	Dir, Noun string
	// ID and Title read the two fields a refusal names a record by.
	ID, Title func(*T) string

	// Refiles says what a save does with a record it read from a shard not
	// named for the record's id. True (tasks): a save holds every shard its
	// load met (Index.Seen), files the record under its id and removes the
	// shard it read, so a lone misnamed shard is repaired. False (epics): a
	// save writes one record to <Dir>/<id>.json and knows no other shard, so
	// it lands on the record a hand copy was made from, or beside the shard it
	// was read from — and a store holding such a shard takes no write of the
	// kind (CheckNames).
	Refiles bool

	// ReadsRaw says that Unmarshal returns a record as its shard holds it,
	// where the other kind's returns it in the form a write gives it (canon):
	// with the keys a hand edit left out, and its sets in order. True for
	// tasks alone, because lint reads a task's estimates as they are on disk
	// (EstimateProblems); every reader puts the index in that form after the
	// load (Canonicalize).
	ReadsRaw bool

	canon  func(*T)         // the form a shard holds a record in
	extras func(*T) *extras // the record's parked keys (passthrough.go)
	known  []string         // the keys this binary knows
	words  shardWords
}

// shardWords is the wording that the two kinds' refusals do not share.
type shardWords struct {
	// one is a record of the kind with its article.
	one string
	// noID and pathID begin the refusal of records, given by their quoted
	// titles and by their ids, that no shard the save met holds.
	noID, pathID func(names []string) string
}

// TaskShards and EpicShards are the two kinds. ShardDirs names the directory
// of each, for a question asked of a whole store.
var (
	TaskShards = Shards[Task]{
		Dir: "tasks", Noun: "task",
		ID:      func(t *Task) string { return t.ID },
		Title:   func(t *Task) string { return t.Title },
		Refiles: true, ReadsRaw: true,
		canon:  canonicalizeTask,
		extras: func(t *Task) *extras { return &t.extras },
		known:  taskKnownKeys,
		words: shardWords{
			one:    "a task",
			noID:   func(titles []string) string { return "task with no id (" + strings.Join(titles, ", ") + ")" },
			pathID: func(ids []string) string { return "task id that names a path: " + strings.Join(ids, ", ") },
		},
	}
	EpicShards = Shards[Epic]{
		Dir: "epics", Noun: "epic",
		ID:     func(e *Epic) string { return e.ID },
		Title:  func(e *Epic) string { return e.Title },
		canon:  canonicalizeEpic,
		extras: func(e *Epic) *extras { return &e.extras },
		known:  epicKnownKeys,
		words: shardWords{
			one:  "an epic",
			noID: func(titles []string) string { return "epic " + strings.Join(titles, ", ") + " has no id" },
			pathID: func(ids []string) string {
				quoted := make([]string, len(ids))
				for i, id := range ids {
					quoted[i] = fmt.Sprintf("%q", id)
				}
				return "epic id " + strings.Join(quoted, ", ") + " names a path"
			},
		},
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
// hand copy that kept its id, or a shard with none. Of two shards holding one
// id, at most one has its name, so this finds every duplicate too.
func (n ShardName) Misnamed() bool { return n.ID != n.Stem || n.ID == "" }

// ShardNameRepair is the hand repair that the refusal of a misnamed shard and
// lint's finding about it both ask for.
const ShardNameRepair = "correct its `id`, rename it to <id>.json if no shard has that name, or remove it if it is an extra copy"

// Misnamed returns the shards of held that are not named for the id they
// hold, in the order given.
func Misnamed(held []ShardName) []ShardName {
	var bad []ShardName
	for _, n := range held {
		if n.Misnamed() {
			bad = append(bad, n)
		}
	}
	return bad
}

// Describe names a shard of the kind as a message about its name does: its
// file under dir (the store's place under the board directory, "" or
// "archive/") and the id it holds.
func (k Shards[T]) Describe(n ShardName, dir string) string {
	if n.ID == "" {
		return dir + k.Path(n.Stem) + " (no id)"
	}
	return dir + k.Path(n.Stem) + " (id " + n.ID + ")"
}

// CheckNames refuses a store that holds a shard of the kind not named for the
// id it holds, for a kind whose save does not refile one (Refiles): writing a
// record read from such a shard lands on the record it was copied from — gone
// at exit 0, measured for `upgrade`, `tidy --unknown-keys`, `epic move` and
// `epic rm --force` — or beside the shard it was read from, which leaves the
// id held twice.
//
// Every write of the kind asks it (CheckSave, which each store calls), and a
// command asks it itself, of each store it is about to write, ahead of
// anything it writes before the record — a body line, a member's shard — so
// that its refusal leaves the board as it was. dir is that store's place
// under the board directory, which only the command knows.
func (k Shards[T]) CheckNames(held []ShardName, dir string) error {
	if k.Refiles {
		return nil
	}
	bad := Misnamed(held)
	if len(bad) == 0 {
		return nil
	}
	files := make([]string, len(bad))
	for i, n := range bad {
		files[i] = k.Describe(n, dir)
	}
	return Validationf(bad[0].Stem,
		"%s shard not named for the id it holds: %s — %s is written to %s/<id>.json, over any shard already there, so nothing was written; repair each file by hand: %s",
		k.Noun, strings.Join(files, ", "), k.words.one, k.Dir, ShardNameRepair)
}

// CheckSave is what a store asks before it files recs as shards of the kind,
// after its write gate: the one home of the refusals about a shard's name and
// its id. Both stores call it for both kinds, and so does whatever must refuse
// exactly what a save would (the app's preview store, a command that asks
// ahead of its first write).
//
// held is the shards the store holds, as the save knows them: for tasks the
// ones the index met (Index.ShardNames), for epics the directory. It is asked
// only where an answer needs it.
//
//   - A shard not named for its id, for a kind whose save does not refile it
//     (CheckNames).
//   - A record with no id. A save would file it as <Dir>/.json — a hidden
//     shard under no id — and, where it refiles, sweep the shard it read:
//     measured, an `add` of another task moved a task shard there at exit 0,
//     away from its body (t-ayx8).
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
// the board — and a misnamed shard whose id is unique is not refused where the
// save refiles it: that is repair, not loss.
func (k Shards[T]) CheckSave(recs []*T, held func() ([]ShardName, error)) error {
	if !k.Refiles {
		names, err := held()
		if err != nil {
			return err
		}
		if err := k.CheckNames(names, ""); err != nil {
			return err
		}
	}
	var titles, paths []string
	count := make(map[string]int, len(recs))
	for _, rec := range recs {
		id := k.ID(rec)
		count[id]++
		switch {
		case id == "":
			titles = append(titles, fmt.Sprintf("%q", k.Title(rec)))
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
	if len(titles) > 0 {
		why := fmt.Sprintf("a save files each %s under %s/<id>.json, so nothing was written", k.Noun, k.Dir)
		at, err := holding(func(id string) bool { return id == "" })
		if err != nil {
			return err
		}
		if len(at) == 0 {
			return Validationf("", "%s — %s", k.words.noID(titles), why)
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
			return Validationf(paths[0], "%s — %s", k.words.pathID(paths), why)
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

// CheckSaveEpic is CheckSave for Store.SaveEpic: the write gate, then the
// same refusals for the one epic (Shards.CheckSave). held is the epic
// shards the store holds, which no epic carries with it as an index does.
func CheckSaveEpic(e *Epic, writable func() error, held func() ([]ShardName, error)) error {
	if err := writable(); err != nil {
		return err
	}
	return EpicShards.CheckSave([]*Epic{e}, held)
}
