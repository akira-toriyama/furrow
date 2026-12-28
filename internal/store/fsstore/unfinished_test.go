package fsstore

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// guardedStore is a store with three saved tasks and a body, guarded the way
// the app guards one under the board lock.
func guardedStore(t *testing.T) (s *Store, record string) {
	t.Helper()
	s = newStore(t)
	idx := &core.Index{Tasks: []core.Task{
		mkTask("t-0001", "one", "ready", 100),
		mkTask("t-0002", "two", "ready", 110),
		mkTask("t-0003", "three", "ready", 120),
	}}
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBody("t-0001", "# one\n"); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(s.root, ".local")
	record = filepath.Join(s.root, filepath.FromSlash(recordName))
	s.GuardWrites(recordName, func() error { return os.MkdirAll(local, 0o755) })
	return s, record
}

// recordName is the record's name in the store, as the app names it to
// GuardWrites and UndoUnfinished; guardedStore returns its path.
const recordName = ".local/unfinished-write"

// files reads every file under the store but the record's directory.
func files(t *testing.T, s *Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(s.root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".local" {
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(s.root, p)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type killed struct{}

// killAt runs write as a process that is killed just before it changes its
// n-th file, and reports whether the write got that far.
func killAt(s *Store, n int, write func() error) (stopped bool, err error) {
	seen := 0
	s.CutWrites(func(string) error {
		if seen++; seen == n {
			panic(killed{})
		}
		return nil
	})
	defer func() {
		s.CutWrites(nil)
		if r := recover(); r != nil {
			if _, ok := r.(killed); !ok {
				panic(r)
			}
			stopped = true
		}
	}()
	return false, write()
}

// retitle changes every task of idx and adds one, so a Save writes one new
// shard and three changed ones.
func retitle(idx *core.Index) {
	for i := range idx.Tasks {
		idx.Tasks[i].Title += " (edited)"
	}
	idx.Add(mkTask("t-0004", "four", "ready", 130))
}

// A Save of several shards that is killed before any of them, between any two,
// or after the last and before its record is gone, is undone by
// UndoUnfinished: every file is back to the bytes the write found.
func TestSaveKilledAtAnyFileIsUndone(t *testing.T) {
	for n := 1; ; n++ {
		s, record := guardedStore(t)
		before := files(t, s)
		idx, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		retitle(idx)
		stopped, err := killAt(s, n, func() error { return s.Save(idx) })
		if !stopped {
			if err != nil {
				t.Fatal(err)
			}
			if n != 5 {
				t.Fatalf("the save changed %d files, want 4 (one new shard, three changed)", n-1)
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Errorf("a save that finished leaves no record (stat err = %v)", err)
			}
			return
		}
		if _, err := os.Stat(record); err != nil {
			t.Fatalf("killed before file %d: the record must be on disk before the first file changes: %v", n, err)
		}
		undone, err := s.UndoUnfinished(recordName)
		if err != nil {
			t.Fatalf("killed before file %d: %v", n, err)
		}
		if got := files(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("killed before file %d: the board is not back as the write found it:\n got %v\nwant %v", n, got, before)
		}
		if len(undone.Restored) != n-1 || len(undone.Kept) != 0 {
			t.Errorf("killed before file %d: restored %v kept %v, want %d restored", n, undone.Restored, undone.Kept, n-1)
		}
		if _, err := os.Stat(record); !os.IsNotExist(err) {
			t.Errorf("killed before file %d: the record outlived its undo (stat err = %v)", n, err)
		}
		if again, err := s.UndoUnfinished(recordName); again != nil || err != nil {
			t.Errorf("with no record there is nothing to undo, got %+v, %v", again, err)
		}
	}
}

// The new shard goes first. Where nothing undoes a stopped write, a write that
// makes one task out of another must stop with both on disk, never with
// neither.
func TestSaveWritesANewShardBeforeAChangedOne(t *testing.T) {
	s, _ := guardedStore(t)
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	retitle(idx)
	var order []string
	s.CutWrites(func(path string) error {
		order = append(order, filepath.Base(path))
		return nil
	})
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	want := []string{"t-0004.json", "t-0001.json", "t-0002.json", "t-0003.json"}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("write order = %v, want %v", order, want)
	}
}

// A write that fails part-way is undone before Save returns, and the index
// does not believe the store holds what was taken back: the same index, saved
// again, writes it all.
func TestSaveThatFailsPartWayIsUndoneAndCanBeSavedAgain(t *testing.T) {
	s, record := guardedStore(t)
	before := files(t, s)
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	retitle(idx)
	seen := 0
	s.CutWrites(func(string) error {
		if seen++; seen == 3 {
			return errors.New("disk full")
		}
		return nil
	})
	if err := s.Save(idx); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Save = %v, want the write's own failure", err)
	}
	if got := files(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("a failed save must leave the board as it found it:\n got %v\nwant %v", got, before)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Errorf("an undone write leaves no record (stat err = %v)", err)
	}
	s.CutWrites(nil)
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	got := files(t, s)
	for _, id := range []string{"t-0001", "t-0002", "t-0003"} {
		if !strings.Contains(got["tasks/"+id+".json"], "(edited)") {
			t.Errorf("%s was not written by the second save: the index kept a mark for bytes the undo took back", id)
		}
	}
	if _, ok := got["tasks/t-0004.json"]; !ok {
		t.Error("the new shard was not written by the second save")
	}
}

// Whole makes several store calls one write: a kill between two of them undoes
// the first as well.
func TestWholeSpansStoreCalls(t *testing.T) {
	for n := 1; n <= 4; n++ {
		s, _ := guardedStore(t)
		before := files(t, s)
		idx, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		idx.Tasks[0].Title = "one (edited)"
		stopped, err := killAt(s, n, func() error {
			return s.Whole(func() error {
				if err := s.SaveBodies(map[string]string{"t-0001": "# one\n\nnote\n", "t-0009": "previous: [[t-0001]]\n"}); err != nil {
					return err
				}
				if err := s.Save(idx); err != nil {
					return err
				}
				return s.DeleteBody("t-0001")
			})
		})
		// Two bodies, one shard, one removal: four files in all.
		if !stopped {
			t.Fatalf("killed before file %d: the write ended first (err %v)", n, err)
		}
		if _, err := s.UndoUnfinished(recordName); err != nil {
			t.Fatal(err)
		}
		if got := files(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("killed before file %d: not back as found:\n got %v\nwant %v", n, got, before)
		}
	}
}

// A file someone changed after the write stopped is not put back: it holds
// neither what the record found nor what the write left. It is reported, and
// the rest is undone.
func TestUndoKeepsAFileChangedSince(t *testing.T) {
	s, _ := guardedStore(t)
	before := files(t, s)
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	retitle(idx)
	if stopped, err := killAt(s, 4, func() error { return s.Save(idx) }); !stopped {
		t.Fatalf("the save ended before its fourth file (err %v)", err)
	}
	hand := filepath.Join(s.root, "tasks", "t-0001.json")
	if err := os.WriteFile(hand, []byte("edited by hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	undone, err := s.UndoUnfinished(recordName)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(undone.Kept, []string{"tasks/t-0001.json"}) {
		t.Errorf("kept = %v, want the hand-edited shard alone", undone.Kept)
	}
	if !reflect.DeepEqual(undone.Restored, []string{"tasks/t-0004.json", "tasks/t-0002.json"}) {
		t.Errorf("restored = %v, want the two other files the write had changed, in its order", undone.Restored)
	}
	got := files(t, s)
	if got["tasks/t-0001.json"] != "edited by hand\n" {
		t.Errorf("the hand edit was overwritten: %q", got["tasks/t-0001.json"])
	}
	delete(got, "tasks/t-0001.json")
	delete(before, "tasks/t-0001.json")
	if !reflect.DeepEqual(got, before) {
		t.Errorf("the other files are not back as found:\n got %v\nwant %v", got, before)
	}
}

// One file is whole by its rename, so it is not recorded: the commonest write
// pays nothing for the record. An unguarded store records nothing at all.
func TestOnlySeveralFilesOnAGuardedStoreAreRecorded(t *testing.T) {
	s, record := guardedStore(t)
	recorded := func(write func() error) bool {
		t.Helper()
		was := false
		s.CutWrites(func(string) error {
			if _, err := os.Stat(record); err == nil {
				was = true
			}
			return nil
		})
		defer s.CutWrites(nil)
		if err := write(); err != nil {
			t.Fatal(err)
		}
		return was
	}
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	idx.Tasks[0].Title = "one (edited)"
	if recorded(func() error { return s.Save(idx) }) {
		t.Error("a save of one shard was recorded")
	}
	if recorded(func() error { return s.SaveBody("t-0002", "# two\n") }) {
		t.Error("a write of one body was recorded")
	}
	retitle(idx)
	if !recorded(func() error { return s.Save(idx) }) {
		t.Error("a save of several shards was not recorded")
	}
	s.Unguard()
	retitle(idx)
	idx.Tasks = idx.Tasks[:4]
	if recorded(func() error { return s.Save(idx) }) {
		t.Error("an unguarded store recorded a write")
	}
}

// A record is read up to its last whole entry: one cut short names a file the
// write never reached. A file that is not a record of this version is refused,
// and nothing is changed.
func TestUndoReadsACutRecordAndRefusesAnUnknownOne(t *testing.T) {
	s, record := guardedStore(t)
	before := files(t, s)
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	retitle(idx)
	if stopped, _ := killAt(s, 3, func() error { return s.Save(idx) }); !stopped {
		t.Fatal("the save ended before its third file")
	}
	whole, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	entries, ok := parseRecord(whole)
	if !ok || len(entries) != 4 {
		t.Fatalf("the record holds %d entries (ok=%v), want one per file of the save", len(entries), ok)
	}
	for cut := 0; cut < len(whole); cut += 7 {
		got, ok := parseRecord(whole[:cut])
		if !ok {
			t.Fatalf("a record cut at byte %d must still read", cut)
		}
		if len(got) > len(entries) || (len(got) > 0 && !reflect.DeepEqual(got, entries[:len(got)])) {
			t.Fatalf("a record cut at byte %d read %d entries that are not a prefix of the whole", cut, len(got))
		}
	}

	if err := os.WriteFile(record, []byte("furrow unfinished write v9\n"+string(whole)), 0o644); err != nil {
		t.Fatal(err)
	}
	half := files(t, s)
	if _, err := s.UndoUnfinished(recordName); err == nil || !strings.Contains(err.Error(), record) {
		t.Fatalf("an unknown record must be refused by name, got %v", err)
	}
	if got := files(t, s); !reflect.DeepEqual(got, half) {
		t.Error("a refused record changed the board")
	}

	if err := os.WriteFile(record, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UndoUnfinished(recordName); err != nil {
		t.Fatal(err)
	}
	if got := files(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("not back as found:\n got %v\nwant %v", got, before)
	}
}

// A write whose record cannot be removed is undone on the spot: the next
// writer would undo it anyway, after its caller was told it had landed. Where
// that undo fails as well — it ends on the same record — the error said both
// that the write "has been undone and nothing is changed" and that its files
// "could not be put back". It gives one account: the next write undoes it.
func TestWholeGivesOneAccountOfAWriteWhoseRecordStays(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this process cannot remove a file from")
	}
	s, record := guardedStore(t)
	before := files(t, s)
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	retitle(idx)
	local := filepath.Dir(record)
	t.Cleanup(func() { _ = os.Chmod(local, 0o755) })
	err = s.Whole(func() error {
		if err := s.Save(idx); err != nil {
			return err
		}
		// The record is written by now; nothing can remove it from here on.
		return os.Chmod(local, 0o555)
	})
	if err == nil {
		t.Fatal("a write whose record stays must not report success: the next writer undoes it")
	}
	msg := err.Error()
	for _, want := range []string{"the write landed", "could not be removed", "undoing the write here failed too", "run this command again"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the error does not say %q: %s", want, msg)
		}
	}
	for _, not := range []string{"nothing is changed", "could not be put back"} {
		if strings.Contains(msg, not) {
			t.Errorf("the error says %q beside its other account: %s", not, msg)
		}
	}

	// What it promises: the record is still there, and the next writer's undo
	// leaves the board as the write found it.
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("the record is gone, so nothing undoes the write: %v", err)
	}
	if err := os.Chmod(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UndoUnfinished(recordName); err != nil {
		t.Fatal(err)
	}
	if got := files(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("after the next writer's undo the board is not the one the write found:\ngot  %v\nwant %v", got, before)
	}
}
