package fsstore

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// shardCase is one kind of shard as the table below drives it. Everything the
// store does with a shard is one piece of code that takes the kind
// (shards.go), and this is the proof: one table of damaged directories, run
// for tasks and for epics. A row that only one kind passed is how the epics
// came to lack three guards the tasks had (core's shard.go).
type shardCase struct {
	name string
	dir  string
	// seed files one well-formed record under each id.
	seed func(t *testing.T, s *Store, ids ...string)
	// read is a read of the kind as every reader makes it. It returns the ids
	// of the records, and whether any of them came back with a list that is
	// nil — what `--json` prints as null.
	read func(s *Store) (ids []string, nullList bool, err error)
	// touch is a write of the kind as a command makes it: read the kind,
	// retitle the record that holds id, save it.
	touch func(s *Store, id string) error
}

func shardCases() []shardCase {
	at := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	return []shardCase{
		{
			name: "tasks", dir: "tasks",
			seed: func(t *testing.T, s *Store, ids ...string) {
				t.Helper()
				idx := &core.Index{}
				for i, id := range ids {
					idx.Tasks = append(idx.Tasks, core.Task{ID: id, Title: "a task", Lane: "ready", Priority: 100 * (i + 1), Created: at, Updated: at})
				}
				if err := s.Save(idx); err != nil {
					t.Fatal(err)
				}
			},
			read: func(s *Store) ([]string, bool, error) {
				idx, err := s.Load()
				if err != nil {
					return nil, false, err
				}
				core.Canonicalize(idx, lanes)
				var ids []string
				null := false
				for _, tk := range idx.Tasks {
					ids = append(ids, tk.ID)
					null = null || tk.Labels == nil || tk.Deps == nil || tk.Repos == nil || tk.Refs == nil || tk.Checklist == nil
				}
				return ids, null, nil
			},
			touch: func(s *Store, id string) error {
				idx, err := s.Load()
				if err != nil {
					return err
				}
				for i := range idx.Tasks {
					if idx.Tasks[i].ID == id {
						idx.Tasks[i].Title = "retitled"
						break
					}
				}
				return s.Save(idx)
			},
		},
		{
			name: "epics", dir: "epics",
			seed: func(t *testing.T, s *Store, ids ...string) {
				t.Helper()
				for _, id := range ids {
					if err := s.SaveEpic(&core.Epic{ID: id, Title: "an epic", Lane: "open", Created: at, Updated: at}); err != nil {
						t.Fatal(err)
					}
				}
			},
			read: func(s *Store) ([]string, bool, error) {
				epics, err := s.LoadEpics()
				if err != nil {
					return nil, false, err
				}
				var ids []string
				null := false
				for _, e := range epics {
					ids = append(ids, e.ID)
					null = null || e.Labels == nil || e.Deps == nil || e.Meta == nil
				}
				return ids, null, nil
			},
			touch: func(s *Store, id string) error {
				epics, err := s.LoadEpics()
				if err != nil {
					return err
				}
				for i := range epics {
					if epics[i].ID == id {
						epics[i].Title = "retitled"
						return s.SaveEpic(&epics[i])
					}
				}
				return core.NotFound(id)
			},
		},
	}
}

// storeFiles is every file under root with its bytes: what a refused write
// must leave exactly as it was.
func storeFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		files[path] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A damaged directory is handled the same way whichever kind it holds: every
// read stays open, a write that would lose a record is refused with every
// byte left as it was, and a write that can put the directory right does so —
// a write of a task is of every task, and a write of one epic files every
// epic shard not named for its id under it, as a task write does.
//
// The stems x-a and x-b are the two well-formed shards each row starts from;
// touch is the id whose record the row's write changes.
func TestADamagedShardDirectoryIsHandledAlikeForBothKinds(t *testing.T) {
	const a, b = "x-a", "x-b"
	// after is how the directory stands once the row's write went through.
	type after map[string]string // stem -> the id its shard holds
	rows := []struct {
		name string
		// damage edits the kind's directory by hand.
		damage func(t *testing.T, dir string)
		// reads is the ids a read returns, sorted.
		reads []string
		touch string
		// refused says that the write is refused. refiled is the directory
		// after the write.
		refused bool
		refiled after
	}{
		{
			name:   "nothing is wrong",
			damage: func(*testing.T, string) {},
			reads:  []string{a, b}, touch: b,
			refiled: after{a: a, b: b},
		},
		{
			name: "a hand copy holds the id of the shard it was copied from",
			damage: func(t *testing.T, dir string) {
				copyFile(t, filepath.Join(dir, a+".json"), filepath.Join(dir, "x-copy.json"))
			},
			reads: []string{a, a, b}, touch: b,
			refused: true,
		},
		{
			name: "a shard is not named for the id it holds",
			damage: func(t *testing.T, dir string) {
				rename(t, filepath.Join(dir, a+".json"), filepath.Join(dir, "x-stray.json"))
			},
			reads: []string{a, b}, touch: b,
			refiled: after{a: a, b: b},
		},
		{
			name: "the written record is in a shard not named for its id",
			damage: func(t *testing.T, dir string) {
				rename(t, filepath.Join(dir, a+".json"), filepath.Join(dir, "x-stray.json"))
			},
			reads: []string{a, b}, touch: a,
			refiled: after{a: a, b: b},
		},
		{
			name: "the shard under the written record's id holds another record",
			damage: func(t *testing.T, dir string) {
				rename(t, filepath.Join(dir, b+".json"), filepath.Join(dir, "x-stray.json"))
				rename(t, filepath.Join(dir, a+".json"), filepath.Join(dir, b+".json"))
			},
			reads: []string{a, b}, touch: b,
			refiled: after{a: a, b: b},
		},
		{
			name: "two shards hold each other's id",
			damage: func(t *testing.T, dir string) {
				rename(t, filepath.Join(dir, a+".json"), filepath.Join(dir, "x-tmp.json"))
				rename(t, filepath.Join(dir, b+".json"), filepath.Join(dir, a+".json"))
				rename(t, filepath.Join(dir, "x-tmp.json"), filepath.Join(dir, b+".json"))
			},
			reads: []string{a, b}, touch: b,
			refiled: after{a: a, b: b},
		},
		{
			name: "a shard holds no id",
			damage: func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, a+".json"), `"id": "`+a+`"`, `"id": ""`)
			},
			reads: []string{"", b}, touch: b,
			refused: true,
		},
		{
			name: "a shard holds an id that names a path",
			damage: func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, a+".json"), `"id": "`+a+`"`, `"id": "../escaped"`)
			},
			reads: []string{"../escaped", b}, touch: b,
			refused: true,
		},
		{
			name: "a shard lacks the keys of its lists",
			damage: func(t *testing.T, dir string) {
				path := filepath.Join(dir, a+".json")
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var kept []string
				for _, line := range strings.SplitAfter(string(before), "\n") {
					if !strings.HasSuffix(strings.TrimSpace(line), "[],") && !strings.HasSuffix(strings.TrimSpace(line), "{},") {
						kept = append(kept, line)
					}
				}
				if len(kept) == strings.Count(string(before), "\n") {
					t.Fatalf("the shard has no empty list to take out:\n%s", before)
				}
				if err := os.WriteFile(path, []byte(strings.Join(kept, "")), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			reads: []string{a, b}, touch: a,
			refiled: after{a: a, b: b},
		},
	}
	for _, kc := range shardCases() {
		for _, row := range rows {
			t.Run(kc.name+"/"+row.name, func(t *testing.T) {
				root := filepath.Join(t.TempDir(), ".furrow")
				kc.seed(t, New(root, lanes, "t-", "e-", 5), a, b)
				dir := filepath.Join(root, kc.dir)
				seeded := map[string][]byte{}
				for _, id := range []string{a, b} {
					data, err := os.ReadFile(filepath.Join(dir, id+".json"))
					if err != nil {
						t.Fatal(err)
					}
					seeded[id] = data
				}
				row.damage(t, dir)
				before := storeFiles(t, root)
				// A command is a process of its own: it opens the store anew.
				s := New(root, lanes, "t-", "e-", 5)

				ids, nullList, err := kc.read(s)
				if err != nil {
					t.Fatalf("a read must stay open on a damaged directory: %v", err)
				}
				sort.Strings(ids)
				if !slices.Equal(ids, row.reads) {
					t.Errorf("a read returned the ids %q, want %q", ids, row.reads)
				}
				if nullList {
					t.Error("a read returned a record with a nil list: `--json` prints it as null")
				}

				err = kc.touch(s, row.touch)
				if row.refused {
					fe := core.AsError(err)
					if fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "nothing was written") {
						t.Fatalf("the write = %v, want a validation refusal that says nothing was written", err)
					}
					if after := storeFiles(t, root); !mapsEqual(before, after) {
						t.Errorf("the refused write changed the store:\nbefore %v\nafter  %v", names(before), names(after))
					}
					return
				}
				if err != nil {
					t.Fatalf("the write: %v", err)
				}
				// Every shard is under the name of the id it holds, in the form
				// a write gives it — the keys a hand edit took out included —
				// and the write changed the one record it was for.
				for stem, id := range row.refiled {
					want := seeded[id]
					if id == row.touch {
						want = retitled(want)
					}
					got, err := os.ReadFile(filepath.Join(dir, stem+".json"))
					if err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s/%s.json after the write: %v\n%s\nwant\n%s", kc.dir, stem, err, got, want)
					}
				}
				if entries, _ := os.ReadDir(dir); len(entries) != len(row.refiled) {
					t.Errorf("%s/ holds %d files after the write, want %d", kc.dir, len(entries), len(row.refiled))
				}
			})
		}
	}
}

// A write of one epic on a store with a misnamed epic shard is a write of
// the epics only as far as it must be: it files the misnamed shard under its
// id, and leaves an epic shard named for its id as it found it, even one a
// hand edit left out of canonical form — only a write of that epic rewrites
// it, as before. A delete is the same write with the epic left out: it
// removes the epic from the shard it is in, whatever that shard's name.
func TestAnEpicWriteFilesTheMisnamedShardsAndLeavesTheRestAsFound(t *testing.T) {
	at := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	root := filepath.Join(t.TempDir(), ".furrow")
	seed := New(root, lanes, "t-", "e-", 5)
	for _, id := range []string{"e-a", "e-b", "e-c"} {
		if err := seed.SaveEpic(&core.Epic{ID: id, Title: "an epic", Lane: "open", Created: at, Updated: at}); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "epics")
	rename(t, filepath.Join(dir, "e-a.json"), filepath.Join(dir, "e-stray.json"))
	rename(t, filepath.Join(dir, "e-c.json"), filepath.Join(dir, "e-gone.json"))
	edit(t, filepath.Join(dir, "e-b.json"), "  \"labels\": [],\n", "")
	handEdited, err := os.ReadFile(filepath.Join(dir, "e-b.json"))
	if err != nil {
		t.Fatal(err)
	}

	if err := New(root, lanes, "t-", "e-", 5).DeleteEpic("e-c"); err != nil {
		t.Fatal(err)
	}
	if err := New(root, lanes, "t-", "e-", 5).SaveEpic(&core.Epic{ID: "e-new", Title: "new", Lane: "open", Created: at, Updated: at}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "e-b.json")); err != nil || !bytes.Equal(got, handEdited) {
		t.Errorf("an epic the write is not about was rewritten: %v\n%s", err, got)
	}
	var files []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		files = append(files, e.Name())
	}
	if want := []string{"e-a.json", "e-b.json", "e-new.json"}; !slices.Equal(files, want) {
		t.Errorf("epics/ holds %q, want %q", files, want)
	}
	if e, ok, err := New(root, lanes, "t-", "e-", 5).LoadEpic("e-a"); err != nil || !ok || e.ID != "e-a" {
		t.Errorf("e-a after the write: %v %v %+v", ok, err, e)
	}

	// A delete of an id two shards hold is refused, as a write of it is: it
	// removed both, the copy with whatever a hand edit put in it.
	copyFile(t, filepath.Join(dir, "e-a.json"), filepath.Join(dir, "e-copy.json"))
	before := storeFiles(t, root)
	err = New(root, lanes, "t-", "e-", 5).DeleteEpic("e-a")
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "duplicate epic id e-a") {
		t.Errorf("DeleteEpic of an id two shards hold = %v, want the refusal of a duplicate epic id", err)
	}
	if !mapsEqual(storeFiles(t, root), before) {
		t.Error("the refused delete changed the store")
	}
}

// retitled is a seeded shard's bytes with the title the row's write gave it.
func retitled(shard []byte) []byte {
	out := bytes.Replace(shard, []byte(`"title": "a task"`), []byte(`"title": "retitled"`), 1)
	return bytes.Replace(out, []byte(`"title": "an epic"`), []byte(`"title": "retitled"`), 1)
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || v != w {
			return false
		}
	}
	return true
}

func names(files map[string]string) []string {
	out := make([]string, 0, len(files))
	for path := range files {
		out = append(out, filepath.Base(path))
	}
	sort.Strings(out)
	return out
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func edit(t *testing.T, path, old, new string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(old)) {
		t.Fatalf("%s does not hold %s:\n%s", path, old, b)
	}
	if err := os.WriteFile(path, bytes.Replace(b, []byte(old), []byte(new), 1), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A store that holds a shard and no meta.json is a board that lost its
// meta.json, whichever kind the shard is, and not a store nothing was written
// to: no read answers, no write goes through, and none of them writes a
// meta.json. The epics were not counted, so a board of epics and no task read
// as new, and its next write declared this binary's layout over the one the
// shards were written in.
func TestAShardOfEitherKindMakesAStoreWithoutMetaAnUnknownBoard(t *testing.T) {
	for _, kc := range shardCases() {
		t.Run(kc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), ".furrow")
			kc.seed(t, New(root, lanes, "t-", "e-", 5), "x-a")
			meta := filepath.Join(root, "meta.json")
			if err := os.Remove(meta); err != nil {
				t.Fatal(err)
			}
			s := New(root, lanes, "t-", "e-", 5)
			aboutMeta := func(what string, err error) {
				t.Helper()
				if fe := core.AsError(err); fe == nil || fe.Kind != core.KindMetaMissing || fe.Subject != "meta" || !strings.Contains(fe.Msg, "restore it from git") {
					t.Errorf("%s = %v, want the meta-missing refusal that asks for meta.json back from git", what, err)
				}
			}
			aboutMeta("Writable", s.Writable())
			_, err := s.Load()
			aboutMeta("Load", err)
			_, err = s.LoadEpics()
			aboutMeta("LoadEpics", err)
			aboutMeta("Save", s.Save(&core.Index{Tasks: []core.Task{{ID: "t-new01", Title: "new", Lane: "ready"}}}))
			aboutMeta("SaveEpic", s.SaveEpic(&core.Epic{ID: "e-new1", Title: "new"}))
			aboutMeta("SaveBody", s.SaveBody("x-a", "text"))
			if _, err := os.Stat(meta); !os.IsNotExist(err) {
				t.Error("a refused write must not write a meta.json")
			}
		})
	}
}
