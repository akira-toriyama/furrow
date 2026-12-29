package fsstore

import (
	"bytes"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The one reader and the one writer of a shard. Tasks and epics are filed the
// same way — <dir>/<id>.json, one record a file — and everything here takes
// the kind (core.Shards) and is the same code for both: Load and LoadEpics
// read through readShards, Save and SaveEpic write through saveShards, and
// both ask core's one set of refusals first. A rule that is in one kind's path
// alone is how the epics came to lack three guards the tasks had (core's
// shard.go).

// shardRel is the name of the shard stem of the kind filed under dir,
// relative to the store's directory.
func (s *Store) shardRel(dir, stem string) string { return join(dir, stem+".json") }

// met is one shard as a read found it: its file's name without .json, the
// bytes in it, and the record they decode to.
type met[T any] struct {
	stem string
	data []byte
	rec  *T
}

// readErr is a failure to read the shard file of a kind: its subject is the
// file's stem, the id the shard is filed under.
func readErr[T any](k core.Shards[T], file string, err error) error {
	return failed(err, strings.TrimSuffix(file, ".json"), "read %s shard %s: %v", k.Noun, file, err)
}

// readShards reads every shard of a kind, in filename order (== id order),
// which is deterministic. A missing directory is not an error: it holds no
// shard. Each shard is its own entry, so two that hold one id (a hand copy)
// both come back, for lint to report and a save to refuse, and are not merged.
// A shard that does not parse fails the read and is named (shardErr).
//
// The shards are read and decoded on several goroutines (eachOf), through one
// open of their directory (tree.within), and the result is what reading them
// one after the other gives: the same order, and of several shards that fail,
// the error of the first by name.
func readShards[T any](s *Store, k core.Shards[T]) ([]met[T], error) {
	t, err := s.open()
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(err, k.Dir, "read %s/: %v", k.Dir, err)
	}
	defer t.close()
	entries, err := t.readDir(k.Dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(err, k.Dir, "read %s/: %v", k.Dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		names = append(names, e.Name())
	}
	read, done := t.within(k.Dir)
	defer done()
	out := make([]met[T], len(names))
	// One of the two per shard that failed. They are worded after the walk:
	// shardErr asks the app for the way out, which looks at the checkout.
	readErrs, parseErrs := make([]error, len(names)), make([]error, len(names))
	eachOf(len(names), func(i int) {
		b, err := read(names[i])
		if err != nil {
			readErrs[i] = err
			return
		}
		rec, err := k.Unmarshal(b)
		if err != nil {
			parseErrs[i] = err
			return
		}
		stem := strings.TrimSuffix(names[i], ".json")
		k.NoteFile(rec, stem)
		out[i] = met[T]{stem: stem, data: b, rec: rec}
	})
	for i, name := range names {
		if readErrs[i] != nil {
			return nil, readErr(k, name, readErrs[i])
		}
		if parseErrs[i] != nil {
			return nil, s.shardErr(k.Dir, name, parseErrs[i])
		}
	}
	return out, nil
}

// readShard reads the shard named stem, or ok=false when there is none.
func readShard[T any](s *Store, k core.Shards[T], stem string) (*T, bool, error) {
	b, err := s.readFile(s.shardRel(k.Dir, stem))
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, readErr(k, stem+".json", err)
	}
	rec, err := k.Unmarshal(b)
	if err != nil {
		return nil, false, s.shardErr(k.Dir, stem+".json", err)
	}
	k.NoteFile(rec, stem)
	return rec, true, nil
}

// staleShards returns the id of each shard of a kind whose bytes differ from
// what the kind's encoder writes for the record it decodes to. A shard whose
// filename is not the id it holds is left out: the first write of the kind
// files it under its id anyway (writeRecord).
func staleShards[T any](s *Store, k core.Shards[T]) ([]string, error) {
	shards, err := readShards(s, k)
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, m := range shards {
		if k.ID(m.rec) != m.stem {
			continue
		}
		data, err := k.Marshal(m.rec)
		if err != nil {
			// The caller refuses a flag day on this.
			return nil, s.shardErr(k.Dir, m.stem+".json", err)
		}
		if !bytes.Equal(m.data, data) {
			stale = append(stale, m.stem)
		}
	}
	sort.Strings(stale)
	return stale, nil
}

// holdsShards reports whether the store has a shard of any kind: what tells a
// board that lost its meta.json from a store nothing was ever written to. It
// counted the task shards alone, so a board of epics and no task read as new,
// and its next write stamped a meta.json over the layout it really had.
func (s *Store) holdsShards() (bool, error) {
	for _, dir := range core.ShardDirs {
		stems, err := s.listStems(dir, ".json")
		if err != nil || len(stems) > 0 {
			return len(stems) > 0, err
		}
	}
	return false, nil
}

// shardNames is the shards a read met, each with the id it holds: what core's
// refusals name a file to repair by.
func shardNames[T any](k core.Shards[T], shards []met[T]) []core.ShardName {
	names := make([]core.ShardName, len(shards))
	for i, m := range shards {
		names[i] = core.ShardName{Stem: m.stem, ID: k.ID(m.rec), Data: m.data}
	}
	return names
}

// writeRecord files one record of a kind (put), or drops the record with the
// id drop, for a kind a store writes a record at a time: the epics. A task
// Save is of the whole index, and that is what this is wherever it has to be.
//
// On a store whose every shard is named for the id it holds — once this store
// value has read that, it does not read the directory again (s.named) — it
// writes put's shard, or removes drop's, and touches nothing else. On any
// other store it writes the kind as a task Save writes the tasks: it reads
// every shard, refuses what a Save refuses of the ids of all of them
// (core.Shards.CheckSave: one with no id, one that names a path, one held
// twice), and files each record read from a shard not named for its id under
// that id, dropping the shard it was read from (saveShards). A shard named
// for its id that the write is not about is left as found, as a write of one
// epic always left the others.
//
// That repair is what makes a write by id safe: the shard under put's id may
// hold another record, which the write would otherwise go over, and the
// record put replaces may sit under another name, which it would leave beside
// it, its id held twice. Until a store refused every write of an epic while
// it held such a shard.
func writeRecord[T any](s *Store, k core.Shards[T], put *T, drop string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}
	if !s.named[k.Dir] {
		shards, err := readShards(s, k)
		if err != nil {
			return err
		}
		names := shardNames(k, shards)
		if slices.ContainsFunc(names, core.ShardName.Misnamed) || k.CheckHeld(names) != nil {
			return writeAll(s, k, shards, names, put, drop)
		}
		s.named[k.Dir] = true
	}
	if put == nil {
		if err := s.remove(s.shardRel(k.Dir, drop)); err != nil {
			return failed(err, drop, "delete %s shard: %v", k.Noun, err)
		}
		return nil
	}
	if err := k.CheckSave([]*T{put}, noShards); err != nil {
		return err
	}
	return saveShards(s, k, []*T{put}, unmet{})
}

// noShards is the shards that hold a bad id on a store where every shard is
// named for the id it holds: none.
func noShards() ([]core.ShardName, error) { return nil, nil }

// writeAll is writeRecord on a store with a shard not named for its id: the
// records the store holds after the write are every one shards holds — put in
// place of the ones holding its id, none under drop — and the ones it files
// are put and each read from a misnamed shard, which is marked met so that
// saveShards drops it once the record is under its id. Two shards that hold
// put's id, or drop's, are refused as a Save refuses an id held twice.
func writeAll[T any](s *Store, k core.Shards[T], shards []met[T], names []core.ShardName, put *T, drop string) error {
	var all, files, dropped []*T
	m := &core.Index{} // what this write meets: the shards it replaces or drops
	putIn := false
	for _, sh := range shards {
		id := k.ID(sh.rec)
		switch {
		case put != nil && id == k.ID(put):
			m.MarkSeen(sh.stem, sh.data)
			all = append(all, put) // once a shard: two shards of one id are refused
			if !putIn {
				files, putIn = append(files, put), true
			}
		case put == nil && id == drop:
			m.MarkSeen(sh.stem, sh.data)
			dropped = append(dropped, sh.rec) // asked below: two shards of one id are refused
		case id != sh.stem || id == "":
			m.MarkSeen(sh.stem, sh.data)
			all = append(all, sh.rec)
			files = append(files, sh.rec)
		default:
			all = append(all, sh.rec)
		}
	}
	if put != nil && !putIn {
		all = append(all, put)
		files = append(files, put)
	}
	if err := k.CheckSave(slices.Concat(all, dropped), func() ([]core.ShardName, error) { return names, nil }); err != nil {
		return err
	}
	if err := saveShards(s, k, files, m); err != nil {
		return err
	}
	s.named[k.Dir] = true
	return nil
}

// marks is what a save and the store agree on, shard by shard: the bytes at
// each name the save has met. core.Index is the one that remembers them (its
// doc has the contract); a save of one record that loaded nothing has met
// nothing (unmet).
type marks interface {
	Seen(stem string) ([]byte, bool)
	MarkSeen(stem string, data []byte)
	Forget(stem string)
	SeenStems() []string
}

// unmet is the marks of a save that met no shard: it writes a record whose
// bytes differ from the disk's, and deletes nothing.
type unmet struct{}

func (unmet) Seen(string) ([]byte, bool) { return nil, false }
func (unmet) MarkSeen(string, []byte)    {}
func (unmet) Forget(string)              {}
func (unmet) SeenStems() []string        { return nil }

// saveShards files recs as shards of a kind and deletes the shards m met that
// recs no longer hold. It is the one write of a shard: Save gives it the
// index's tasks and the index as m, an epic write the epics it files and the
// shards it replaces (writeRecord). The caller has passed the write gate and
// core's refusals.
//
// Five properties matter, and Save's doc tells what each one cost to learn:
//   - No churn: a record is written only when its bytes differ from the
//     disk's, so re-saving an untouched one rewrites nothing.
//   - Only what this save changed: a record is rewritten only when its bytes
//     moved from what m met, and a shard is deleted only when m met it and
//     recs dropped it. A shard m never met belongs to someone else and is left
//     as found.
//   - Atomicity: every file is written tmp+rename. A change of several files
//     is recorded on a guarded store (unfinished.go), and undone if it stops
//     part-way.
//   - Order: a shard m never met — a record the write creates — is written
//     before a shard it changes.
//   - A misnamed shard m met is refiled: its record is written under its id
//     and the shard it was read from is dropped, or respelled where the two
//     names are one file (caseAliasOf).
func saveShards[T any](s *Store, k core.Shards[T], recs []*T, m marks) error {
	if err := s.mkdirAll(k.Dir); err != nil {
		return failed(err, k.Dir, "create %s/: %v", k.Dir, err)
	}
	path := func(stem string) string { return s.shardRel(k.Dir, stem) }

	// Decide the whole change before any of it is written: a write that is
	// recorded names every file ahead of the first one.
	type shard struct {
		id   string
		data []byte
	}
	var created, changed []shard
	want := make(map[string]bool, len(recs))
	for _, rec := range recs {
		id := k.ID(rec)
		want[id] = true
		data, err := k.Marshal(rec)
		if err != nil {
			return err
		}
		prev, seen := m.Seen(id)
		if seen && bytes.Equal(prev, data) {
			continue // untouched by this save: whatever is on disk now stands
		}
		// Comparing with the disk first is what makes a no-op save produce
		// zero git churn: an unchanged shard keeps its contents and mtime.
		if cur, err := s.readFile(path(id)); err == nil && bytes.Equal(cur, data) {
			m.MarkSeen(id, data)
			continue
		}
		if seen {
			changed = append(changed, shard{id, data})
		} else {
			created = append(created, shard{id, data})
		}
	}
	writes := append(created, changed...)

	// The shards m met and recs let go of (done->archive, rm, a misnamed
	// shard now living under its id's own path) — and only those.
	//
	// A stem that differs from a wanted id only by letter case is, on a
	// case-insensitive filesystem (macOS's default), the SAME file the id's
	// path resolves to, so unlinking the stem would unlink the only copy. Its
	// spelling is fixed instead (respellShard).
	type alias struct{ stem, id string }
	var respelled []alias
	var dropped []string
	for _, stem := range m.SeenStems() {
		if want[stem] {
			continue
		}
		if id := s.caseAliasOf(k.Dir, stem, want); id != "" {
			respelled = append(respelled, alias{stem, id})
		} else {
			dropped = append(dropped, stem)
		}
	}

	write := func() error {
		// Respell first, outside the record. A respelling changes no byte, so
		// there is nothing to put back; and ahead of the first change, a stop
		// inside one leaves the board as the write found it, that shard under
		// another name aside (respellShard).
		for _, a := range respelled {
			if err := s.reach(path(a.stem)); err != nil {
				return err
			}
			if err := s.respellShard(k.Dir, a.stem, a.id); err != nil {
				return err
			}
			m.Forget(a.stem)
		}
		noted := make([]change, 0, len(writes)+len(dropped))
		for _, w := range writes {
			noted = append(noted, change{path: path(w.id), data: w.data})
		}
		for _, stem := range dropped {
			noted = append(noted, change{path: path(stem), gone: true})
		}
		if err := s.recordBefore(noted...); err != nil {
			return err
		}
		for _, w := range writes {
			if err := s.reach(path(w.id)); err != nil {
				return err
			}
			if err := s.write(path(w.id), w.data); err != nil {
				return err
			}
			s.remark(m, w.id, w.data)
		}
		for _, stem := range dropped {
			if err := s.reach(path(stem)); err != nil {
				return err
			}
			if err := s.unlink(path(stem)); err != nil {
				return failed(err, stem, "delete stale shard: %v", err)
			}
			s.remark(m, stem, nil)
		}
		return nil
	}
	return s.several(len(writes)+len(dropped)+len(respelled), write)
}

// caseAliasOf returns the wanted id whose shard path in dir is the same file
// as stem's (the two spellings differ only by case and the filesystem folds
// case), or "" when stem's file is its own. Ids are ASCII, so a case fold is
// the only alias a filesystem can create between two distinct stems.
func (s *Store) caseAliasOf(dir, stem string, want map[string]bool) string {
	stemInfo, err := s.stat(s.shardRel(dir, stem))
	if err != nil {
		return ""
	}
	for id := range want {
		if id == stem || !strings.EqualFold(id, stem) {
			continue
		}
		if idInfo, err := s.stat(s.shardRel(dir, id)); err == nil && os.SameFile(stemInfo, idInfo) {
			return id
		}
	}
	return ""
}

// respellShard renames the directory entry stem to id's canonical spelling
// through a third name: POSIX lets a rename between two spellings of one
// entry do nothing. (APFS performs it, measured 2026-12-24; no other
// case-folding filesystem was measured.) The third name is a shard's own: it
// ends in ".json", so a run that stops between the two renames leaves the
// record where every read finds it, in a shard not named for its id, which the
// next save files under <dir>/<id>.json as it does any such shard. The name
// used to be one no read looks at (.tmp-respell-<id>), and a stop there left
// a board without the task and nothing to say so (t-ayx8).
func (s *Store) respellShard(dir, stem, id string) error {
	t, err := s.open()
	if err != nil {
		return failed(err, stem, "respell shard: %v", err)
	}
	defer t.close()
	via := s.shardRel(dir, id+".respell")
	if err := t.rename(s.shardRel(dir, stem), via); err != nil {
		return failed(err, stem, "respell shard: %v", err)
	}
	if err := s.reach(s.shardRel(dir, id)); err != nil {
		return err
	}
	if err := t.rename(via, s.shardRel(dir, id)); err != nil {
		return failed(err, id, "respell shard: %v", err)
	}
	return nil
}
