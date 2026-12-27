package core

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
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
	setID     func(*T, string) // writes the id, for a comparison without it (sameRecord)

	canon func(*T) // the form a shard holds a record in
	// note keeps on the record what its shard held that the canonical form
	// it is read in does not show, for the readers that must see it (read
	// true, the decoder), and forgets it once the record is encoded (read
	// false); nil for a kind with nothing to keep.
	note     func(rec *T, read bool)
	extras   func(*T) *extras // the record's parked keys (passthrough.go)
	misfiled func(*T) *string // the shard it was read from, named for another id (NoteFile)
	known    []string         // the keys this binary knows
}

// TaskShards and EpicShards are the two kinds. ShardDirs names the directory
// of each, for a question asked of a whole store.
var (
	TaskShards = Shards[Task]{
		Dir: "tasks", Noun: "task",
		ID:       func(t *Task) string { return t.ID },
		Title:    func(t *Task) string { return t.Title },
		setID:    func(t *Task, id string) { t.ID = id },
		canon:    canonicalizeTask,
		note:     noteTaskShard,
		extras:   func(t *Task) *extras { return &t.extras },
		misfiled: func(t *Task) *string { return &t.misfiled },
		known:    taskKnownKeys,
	}
	EpicShards = Shards[Epic]{
		Dir: "epics", Noun: "epic",
		ID:       func(e *Epic) string { return e.ID },
		Title:    func(e *Epic) string { return e.Title },
		setID:    func(e *Epic, id string) { e.ID = id },
		canon:    canonicalizeEpic,
		extras:   func(e *Epic) *extras { return &e.extras },
		misfiled: func(e *Epic) *string { return &e.misfiled },
		known:    epicKnownKeys,
	}
	ShardDirs = []string{TaskShards.Dir, EpicShards.Dir}
)

// Path returns the store-relative path of the shard named stem:
// <Dir>/<stem>.json. The store owns this path; callers never assemble it.
func (k Shards[T]) Path(stem string) string { return k.Dir + "/" + stem + ".json" }

// NoteFile keeps on rec, read from the shard named stem, the shard where it
// is named for another id than rec's (Misfiled, File). Not on disk.
func (k Shards[T]) NoteFile(rec *T, stem string) {
	*k.misfiled(rec) = ""
	if k.ID(rec) != stem {
		*k.misfiled(rec) = k.Path(stem)
	}
}

// File is the shard rec was read from, as a message names it: <Dir>/<id>.json,
// or the name of the file where that is another (NoteFile). A finding about
// what a shard holds names the file it is in: one built from the id named a
// file that was not there, or the copy that had not said it (t-2jx4).
func (k Shards[T]) File(rec *T) string {
	if f := *k.misfiled(rec); f != "" {
		return f
	}
	return k.Path(k.ID(rec))
}

// Misfiled reports that rec was read from a shard named for another id (false
// for a record no shard was read for). It is what the one rule of every lookup
// by id asks where several records hold the id — a hand copy of a shard, which
// lint reports as duplicate-id and every save refuses: the last record that is
// not misfiled — of a store's, the one in the shard named for the id — else
// the last of them. A task read and an epic read handed out different copies,
// the first file by name and the last, and neither was the file named for the
// id, the one a reader opens (t-knwc).
func (k Shards[T]) Misfiled(rec *T) bool { return *k.misfiled(rec) != "" }

// ShardName is one shard as a store holds it: the name of its file without
// .json, the id of the record in it, and the shard's bytes, which tell a hand
// copy from another record under the id (nil where they were not read, which
// tells nothing).
type ShardName struct {
	Stem, ID string
	Data     []byte
}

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
	count := make(map[string]int, len(ids)) // by foldID: two spellings of one id are one id
	for i, id := range ids {
		count[foldID(id)]++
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
	// and the refusal names them, every one, and no `furrow lint`: `upgrade`
	// asks this of a board lint refuses to read until it is upgraded (t-knwc).
	// A save that met none — of an index never loaded, of one new record —
	// names the record instead.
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
			"%s shard with no id: %s — %s; repair each file by hand: write its `id`%s, or remove it",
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
			"%s shard whose id names a path: %s — %s; repair each file by hand: correct its `id`, or remove it",
			k.Noun, strings.Join(files, ", "), why)
	}
	dup := func(id string) bool { return count[foldID(id)] > 1 }
	var dups []string
	cased := false // two spellings of one of them
	for _, id := range ids {
		if !dup(id) {
			continue
		}
		if i := slices.IndexFunc(dups, func(d string) bool { return foldID(d) == foldID(id) }); i < 0 {
			dups = append(dups, id)
		} else {
			cased = cased || dups[i] != id
		}
	}
	if len(dups) == 0 {
		return nil
	}
	at, err := holding(dup)
	if err != nil {
		return err
	}
	return k.duplicateErr(dups, at, cased, func(id string) bool { return count[foldID(id)] > 0 })
}

// duplicateErr is checkIDs' refusal of an id two records hold: dups is one
// spelling of each such id, at the shards that hold them, as the save met
// them, cased whether an id is held in two letter cases, and taken whether
// an id is a record's. The refusal names every file and what to do by hand to
// each one but the one kept — and nothing else: `furrow upgrade` asks this of
// a board that `furrow lint` refuses to read until it is upgraded, where a
// pointer to lint led back to the refusal (t-knwc).
//
// What to do to a file depends on what it holds, which the refusal reads
// (sameRecord): a copy of the record kept is removed; any other record is
// given an id of its own, since removing it would lose it — in two letter
// cases of one id that is most often another record, whose id was written
// over (t-knwc's measured loss). The refusal said "remove" to both, and Claude
// Code runs what a refusal says (t-2jx4).
func (k Shards[T]) duplicateErr(dups []string, at []ShardName, cased bool, taken func(id string) bool) error {
	why := "a save keeps one shard per id and DELETES the rest, so nothing was written"
	if cased {
		// Two files on a disk that tells case apart, and one on macOS's
		// default disk, where a save of either writes over the other.
		why = "an id is the same id in any letter case, and " + why
	}
	// The files that hold each id: those named for their id first, then in
	// the order of the files' names, which a store reads them in (x-a-2.json
	// first).
	slices.SortStableFunc(at, func(a, b ShardName) int {
		if a.Misnamed() != b.Misnamed() {
			if a.Misnamed() {
				return 1
			}
			return -1
		}
		return strings.Compare(k.Path(a.Stem), k.Path(b.Stem))
	})
	type group struct {
		id    string
		files []ShardName
		keep  int // the file a repair keeps (keptShard)
	}
	var groups []group
	for _, n := range at {
		i := slices.IndexFunc(groups, func(g group) bool { return foldID(g.id) == foldID(n.ID) })
		if i < 0 {
			groups = append(groups, group{id: n.ID})
			i = len(groups) - 1
		}
		groups[i].files = append(groups[i].files, n)
	}
	if len(groups) < len(dups) || slices.ContainsFunc(groups, func(g group) bool { return len(g.files) < 2 }) {
		// A record the save files is one of the two, and no shard holds it
		// yet: there is no pair of files to name. Lint names the shards that
		// hold an id twice once the store holds them.
		sort.Strings(dups)
		plural := ""
		if len(dups) > 1 {
			plural = "s"
		}
		return Validationf(dups[0],
			"duplicate %s id%s %s — %s; repair the extra shard by hand (give it its own id, or remove the file) — `furrow lint` flags every duplicate",
			k.Noun, plural, strings.Join(dups, ", "), why)
	}
	for i := range groups {
		groups[i].keep = keptShard(groups[i].files)
		groups[i].id = groups[i].files[groups[i].keep].ID
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].id < groups[j].id })
	var held, copies, own []string
	for _, g := range groups {
		keep := g.keep
		files := make([]string, len(g.files))
		for i, n := range g.files {
			files[i] = k.Path(n.Stem)
			if n.Misnamed() {
				files[i] += " (id " + n.ID + ")"
			}
			switch {
			case i == keep:
			case k.sameRecord(n, g.files[keep]):
				copies = append(copies, k.Path(n.Stem))
			case idShaped(n.Stem, g.id) && !taken(n.Stem):
				own = append(own, fmt.Sprintf("write the id %q (its file's name) in %s", n.Stem, k.Path(n.Stem)))
			default:
				own = append(own, "write an id of its own in "+k.Path(n.Stem))
			}
		}
		held = append(held, g.id+" in "+joinAnd(files))
	}
	plural := ""
	if len(groups) > 1 {
		plural = "s"
	}
	var fix []string
	switch len(own) {
	case 0:
	case 1:
		fix = append(fix, own[0]+": it holds another "+k.Noun+", which removing the file would lose")
	default:
		fix = append(fix, joinAnd(own)+": each holds another "+k.Noun+", which removing the file would lose")
	}
	switch len(copies) {
	case 0:
	case 1:
		fix = append(fix, "remove "+copies[0]+", a copy of the shard kept")
	default:
		fix = append(fix, "remove each of "+joinAnd(copies)+", copies of the shards kept")
	}
	return Validationf(groups[0].id, "duplicate %s id%s %s — %s; repair by hand: %s",
		k.Noun, plural, strings.Join(held, "; "), why, strings.Join(fix, "; "))
}

// keptShard is the file of one id that a repair keeps, of files ordered as
// duplicateErr orders them: the id in lower case where a file holds it so,
// since that is the spelling the id pattern takes (but for a prefix the board
// sets in capitals) and a save files under, and of those the one named for the
// id, else the last — the copy a lookup reads (Misfiled) and the next save
// files under the id. Kept as the last file alone, an id held in upper case by
// the last file came out of the repair as tasks/T-ABC.json, which lint
// reports, its body under the other name (t-2jx4).
func keptShard(files []ShardName) int {
	lower := func(n ShardName) bool { return n.ID == foldID(n.ID) }
	if !slices.ContainsFunc(files, lower) {
		lower = func(ShardName) bool { return true }
	}
	keep := -1
	for i, n := range files {
		if !lower(n) {
			continue
		}
		if !n.Misnamed() {
			return i
		}
		keep = i
	}
	return keep
}

// idShaped reports that stem, a file's name, has the shape of id: id's prefix
// (up to its last dash), then digits and lower-case letters alone, as the id
// patterns ask. A copy's own name (t-abc-copy, "t-abc 2") written as its id is
// one lint reports as id-pattern, and no command changes an id.
func idShaped(stem, id string) bool {
	suffix, ok := strings.CutPrefix(stem, id[:strings.LastIndex(id, "-")+1])
	return ok && suffix != "" && !strings.ContainsFunc(suffix, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'z')
	})
}

// sameRecord reports that a and b hold one record, its id's letter case
// aside: a hand copy, which every save has refused to file beside its
// original since. A copy whose original a pull or an edit by hand has changed
// is another record here, and is kept. Shards whose bytes were not read are
// not the same.
func (k Shards[T]) sameRecord(a, b ShardName) bool {
	ca := k.content(a.Data)
	return ca != nil && bytes.Equal(ca, k.content(b.Data))
}

// content is a shard's record in its canonical encoding, with no id; nil for
// bytes not read, or not a record.
func (k Shards[T]) content(data []byte) []byte {
	if data == nil {
		return nil
	}
	rec, err := k.Unmarshal(data)
	if err != nil {
		return nil
	}
	k.setID(rec, "")
	canon, err := k.Marshal(rec)
	if err != nil {
		return nil
	}
	return canon
}

// joinAnd joins items as a sentence lists them: "a", "a and b", "a, b and c".
func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// foldID is the key two ids share when they differ only in letter case — the
// relation strings.EqualFold decides, as a string to count by: each rune is
// the least of its simple case-fold orbit, an ASCII capital lowered, so an id
// in lower case is its own key. Ids are case-insensitive: a case-folding disk
// (macOS's default) files t-abc and T-ABC as one shard, so a save of the one
// wrote over the other, a record with no part in the write lost at exit 0
// (t-knwc), and a reference reads either spelling as the id (Index.ResolveID,
// the epic resolver).
func foldID(id string) string {
	return strings.Map(func(r rune) rune {
		if r >= utf8.RuneSelf {
			for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
				r = min(r, f)
			}
		}
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, id)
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
//   - duplicate-id: an id held by two records, once per id — in any letter
//     case, as CheckSave counts it.
//
// held is asked only for a record with no id; nil names no file.
func (k Shards[T]) IDProblems(recs []*T, pattern *regexp.Regexp, held func() []ShardName) []Problem {
	var out []Problem
	seen := make(map[string]int, len(recs)) // by foldID, as CheckSave counts
	first := make(map[string]string, len(recs))
	for _, rec := range recs {
		id := k.ID(rec)
		key := foldID(id)
		seen[key]++
		if seen[key] == 1 {
			first[key] = id
		}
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
		case id != "" && seen[key] == 2:
			msg := fmt.Sprintf("duplicate %s id: %s", k.Noun, first[key])
			if id != first[key] {
				msg += fmt.Sprintf(", also held as %s (an id is the same id in any letter case)", id)
			}
			out = append(out, Problem{SevError, "duplicate-id", first[key], msg})
		case id != "" && seen[key] == 1 && pattern != nil && !pattern.MatchString(id):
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
			names = append(names, ShardName{Stem: stem, ID: t.ID, Data: data})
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
