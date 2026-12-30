package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// rewriteShard reads the shard at rel under dir as a JSON object, hands it to
// edit and writes the result to as (rel itself when as is ""): the hand edits
// that leave a shard under a name its id does not match.
func rewriteShard(t *testing.T, dir, rel, as string, edit func(m map[string]any)) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if as == "" {
		as = rel
	}
	writeStoreFile(t, dir, as, string(out)+"\n")
}

// wantShardRefusal checks err is the refusal of a shard the write would have
// misfiled: validation, exit 2, about subject, naming every file in want and
// saying that nothing was written.
func wantShardRefusal(t *testing.T, what string, err error, subject string, want ...string) {
	t.Helper()
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindValidation || fe.Code != core.CodeValidation || fe.Subject != subject {
		t.Fatalf("%s = %+v; want validation, exit 2, about %q", what, err, subject)
	}
	for _, w := range append(want, "nothing was written") {
		if !strings.Contains(fe.Msg, w) {
			t.Errorf("%s: the refusal does not say %q: %s", what, w, fe.Msg)
		}
	}
}

// `tidy --unknown-keys --yes` writes each epic it prunes under the epic's id.
// A hand copy that kept its id (and carried a key to prune) went over the epic
// it was copied from: FIRST and its goal were on no shard at exit 0, and the
// preview had listed the copy's key under the original's file (t-ayx8). The
// run is refused before anything is written, preview and --yes alike, as a
// task id held twice is. A shard under another name whose id is held once is
// not refused: the prune files it under its id (t-z4b1).
func TestTidyRefusesAnEpicIDHeldTwice(t *testing.T) {
	secondCopy := func(m map[string]any) {
		m["title"], m["goal"], m["zzz"] = "SECOND", "other", 1
	}
	t.Run("on the board", func(t *testing.T) {
		a := newFSApp(t)
		id := mustEpic(t, a, "FIRST", EpicAddOpts{Goal: "keep-me"})
		rewriteShard(t, a.Dir, core.EpicPath(id), "epics/e-zzzzz.json", secondCopy)
		// A task key of the same run: it must not be pruned by a run that is
		// refused for its epics.
		live := mustAdd(t, a, "live", AddOpts{})
		plantExtra(t, a.Dir, core.TaskPath(live.ID), "parent", "t-gone")
		before := storeFiles(t, a.Dir)
		for _, apply := range []bool{false, true} {
			_, err := openBoard(t, a.Dir).Tidy(TidyOpts{UnknownKeys: true, Apply: apply})
			wantShardRefusal(t, "tidy", err, id, "duplicate epic id "+id)
			wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)
		}
	})
	t.Run("in the archive", func(t *testing.T) {
		a := newFSApp(t)
		_, id := archivedBoard(t, a)
		rewriteShard(t, a.Dir, "archive/"+core.EpicPath(id), "archive/epics/e-zzzzz.json", secondCopy)
		live := mustAdd(t, a, "live", AddOpts{})
		plantExtra(t, a.Dir, core.TaskPath(live.ID), "parent", "t-gone")
		before := storeFiles(t, a.Dir)
		for _, apply := range []bool{false, true} {
			_, err := openBoard(t, a.Dir).Tidy(TidyOpts{UnknownKeys: true, Apply: apply})
			wantShardRefusal(t, "tidy", err, id, "archive store: duplicate epic id "+id)
			wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)
		}
	})
	t.Run("another name, the id held once", func(t *testing.T) {
		a := newFSApp(t)
		id := mustEpic(t, a, "FIRST", EpicAddOpts{Goal: "keep-me"})
		rewriteShard(t, a.Dir, core.EpicPath(id), "epics/e-zzzzz.json", func(m map[string]any) { m["zzz"] = 1 })
		if err := os.Remove(filepath.Join(a.Dir, core.EpicPath(id))); err != nil {
			t.Fatal(err)
		}
		if _, err := openBoard(t, a.Dir).Tidy(TidyOpts{UnknownKeys: true, Apply: true}); err != nil {
			t.Fatal(err)
		}
		after := storeFiles(t, a.Dir)
		if _, ok := after["epics/e-zzzzz.json"]; ok {
			t.Error("epics/e-zzzzz.json is still there")
		}
		if got := string(after[core.EpicPath(id)]); !strings.Contains(got, `"goal": "keep-me"`) || strings.Contains(got, "zzz") {
			t.Errorf("%s after the prune:\n%s", core.EpicPath(id), got)
		}
	})
	// With no epic to prune no epic is written, so the copy stops nothing:
	// the task's key goes and both epic shards stay as they were.
	t.Run("not asked when no epic is pruned", func(t *testing.T) {
		a := newFSApp(t)
		id := mustEpic(t, a, "FIRST", EpicAddOpts{Goal: "keep-me"})
		rewriteShard(t, a.Dir, core.EpicPath(id), "epics/e-zzzzz.json", func(m map[string]any) { m["title"] = "SECOND" })
		live := mustAdd(t, a, "live", AddOpts{})
		plantExtra(t, a.Dir, core.TaskPath(live.ID), "parent", "t-gone")
		before := storeFiles(t, a.Dir)
		rep, err := openBoard(t, a.Dir).Tidy(TidyOpts{UnknownKeys: true, Apply: true})
		if err != nil || !rep.Applied {
			t.Fatalf("tidy = %+v, %v; want the task's key pruned", rep, err)
		}
		after := storeFiles(t, a.Dir)
		for _, rel := range []string{core.EpicPath(id), "epics/e-zzzzz.json"} {
			if string(after[rel]) != string(before[rel]) {
				t.Errorf("%s changed in a run that prunes no epic", rel)
			}
		}
	})
}

// epicVerbs is every verb that writes an epic, each run on FIRST (or on DEP,
// the epic FIRST waits on).
var epicVerbs = []struct {
	name string
	run  func(a *App, dep string) error
}{
	{"epic move", func(a *App, _ string) error {
		_, err := a.EpicMove([]string{"FIRST"}, a.EpicLanes().Active, EpicMoveOpts{Note: "go"})
		return err
	}},
	{"epic done", func(a *App, _ string) error {
		_, err := a.EpicDone("FIRST", EpicMoveOpts{})
		return err
	}},
	{"epic set", func(a *App, _ string) error {
		goal := "changed"
		_, _, _, err := a.EpicSet("FIRST", EpicSetOpts{Goal: &goal})
		return err
	}},
	{"epic note", func(a *App, _ string) error {
		_, _, err := a.EpicNote("FIRST", "a line")
		return err
	}},
	{"epic add", func(a *App, _ string) error {
		_, err := a.EpicAdd("another", EpicAddOpts{})
		return err
	}},
	{"epic rm --force of the epic it waits on", func(a *App, dep string) error {
		_, err := a.RemoveEpic(dep, RemoveOpts{Force: true, Apply: true})
		return err
	}},
}

// epicBoard is a board of two epics, FIRST waiting on DEP.
func epicBoard(t *testing.T) (a *App, id, dep string) {
	t.Helper()
	a = newFSApp(t)
	dep = mustEpic(t, a, "DEP", EpicAddOpts{})
	id = mustEpic(t, a, "FIRST", EpicAddOpts{Goal: "keep-me"})
	if _, _, _, err := a.EpicSet(id, EpicSetOpts{AddDeps: []string{dep}}); err != nil {
		t.Fatal(err)
	}
	return a, id, dep
}

// Every write of an epic lands on epics/<id>.json. With a copy of an epic's
// shard under another name, `epic move` wrote the copy over the epic it was
// copied from (it judges the last epic holding the id), and `epic rm --force`
// did the same to an epic that waited on the removed one; a shard with no id
// was written to epics/.json — all at exit 0 (t-ayx8). Each epic verb refuses
// an id every write refuses, as a task write does, before its first write.
func TestEpicWritesRefuseAnEpicIDEveryWriteRefuses(t *testing.T) {
	shapes := []struct {
		name  string
		spoil func(t *testing.T, a *App, id string) (subject, says string)
	}{
		{"a copy that kept its id", func(t *testing.T, a *App, id string) (string, string) {
			rewriteShard(t, a.Dir, core.EpicPath(id), "epics/e-zzzzz.json", func(m map[string]any) {
				m["title"], m["goal"] = "SECOND", "other"
			})
			return id, "duplicate epic id " + id
		}},
		{"no id", func(t *testing.T, a *App, id string) (string, string) {
			rewriteShard(t, a.Dir, core.EpicPath(id), "", func(m map[string]any) { delete(m, "id") })
			return id, "epic shard with no id: " + core.EpicPath(id)
		}},
		{"an id that names a path", func(t *testing.T, a *App, id string) (string, string) {
			rewriteShard(t, a.Dir, core.EpicPath(id), "", func(m map[string]any) { m["id"] = "../escaped" })
			return id, "epic shard whose id names a path: " + core.EpicPath(id) + " (id ../escaped)"
		}},
	}
	for _, shape := range shapes {
		for _, verb := range epicVerbs {
			t.Run(shape.name+"/"+verb.name, func(t *testing.T) {
				a, id, dep := epicBoard(t)
				subject, says := shape.spoil(t, a, id)
				before := storeFiles(t, a.Dir)
				err := verb.run(openBoard(t, a.Dir), dep)
				wantShardRefusal(t, verb.name, err, subject, says)
				wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)
			})
		}
	}
}

// A shard under another name whose id is held once is filed under its id by
// the next write of an epic, whichever epic it writes, as a task's is by the
// next Save (t-z4b1): each verb finds FIRST by the id its shard holds, does
// its work, and leaves no file but epics/<id>.json for it.
func TestEpicWritesFileAMisnamedEpicShardUnderItsID(t *testing.T) {
	for _, verb := range epicVerbs {
		t.Run(verb.name, func(t *testing.T) {
			a, id, dep := epicBoard(t)
			if err := os.Rename(filepath.Join(a.Dir, core.EpicPath(id)), filepath.Join(a.Dir, "epics", "e-zzzzz.json")); err != nil {
				t.Fatal(err)
			}
			b := openBoard(t, a.Dir)
			if err := verb.run(b, dep); err != nil {
				t.Fatal(err)
			}
			after := storeFiles(t, a.Dir)
			if _, ok := after["epics/e-zzzzz.json"]; ok {
				t.Error("epics/e-zzzzz.json is still there")
			}
			e, ok, err := openBoard(t, a.Dir).Store.LoadEpic(id)
			if err != nil || !ok || e.Title != "FIRST" {
				t.Fatalf("LoadEpic(%s) = %+v, %v, %v; want FIRST under its id", id, e, ok, err)
			}
			if ps := problemsWithCode(mustLint(t, openBoard(t, a.Dir)), "shard-misnamed"); len(ps) != 0 {
				t.Errorf("shard-misnamed after the write: %+v", ps)
			}
		})
	}
}

// A file named .json or .md is no record with no id, so lint names it as it
// names any other file: a shard there that holds an id (shard-misnamed; the
// next write of its kind files it under the id) and a body there (orphan-body).
func TestLintNamesAFileWithAnEmptyName(t *testing.T) {
	a := newFSApp(t)
	for _, p := range []string{core.TaskPath(mustAdd(t, a, "a task", AddOpts{}).ID), core.EpicPath(mustEpic(t, a, "an epic", EpicAddOpts{}))} {
		rewriteShard(t, a.Dir, p, filepath.Dir(p)+"/.json", func(map[string]any) {})
		if err := os.Remove(filepath.Join(a.Dir, p)); err != nil {
			t.Fatal(err)
		}
	}
	writeStoreFile(t, a.Dir, "bodies/.md", "stray\n")
	ps := mustLint(t, openBoard(t, a.Dir))
	if got := problemsWithCode(ps, "shard-misnamed"); len(got) != 2 {
		t.Errorf("shard-misnamed = %+v, want tasks/.json and epics/.json", got)
	}
	if got := problemsWithCode(ps, "orphan-body"); len(got) != 1 || !strings.Contains(got[0].Msg, "bodies/.md") {
		t.Errorf("orphan-body = %+v, want bodies/.md", got)
	}
}

// A task shard with no id was filed as tasks/.json by the next write of any
// task — an `add` of another one, at exit 0 — and its own shard removed, which
// left the body under a name no task had (t-ayx8). The write is refused as a
// duplicate id is: every Save, of this task or another, until the shard is
// repaired. The upgrade refuses it too, in its preview as with --yes, and
// names the archive where the shard is there. So does every other write of
// archive/'s index: the path in the refusal is from that store's root, and
// read as the board's it named a file that is not there.
func TestAWriteRefusesATaskShardWithNoID(t *testing.T) {
	dropID := func(m map[string]any) { delete(m, "id") }
	noHiddenShard := func(t *testing.T, store string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(store, "tasks", ".json")); !os.IsNotExist(err) {
			t.Errorf("tasks/.json exists in %s (stat: %v)", store, err)
		}
	}

	t.Run("a write of another task", func(t *testing.T) {
		a := newFSApp(t)
		tk := mustAdd(t, a, "loses its id", AddOpts{Body: "kept\n"})
		rewriteShard(t, a.Dir, core.TaskPath(tk.ID), "", dropID)
		writer := locked(t, openBoard(t, a.Dir))
		before := storeFiles(t, a.Dir)
		_, err := writer.Add("another", AddOpts{})
		wantShardRefusal(t, "add", err, tk.ID, "task shard with no id: "+core.TaskPath(tk.ID))
		wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)
		noHiddenShard(t, a.Dir)
	})

	t.Run("upgrade", func(t *testing.T) {
		for _, c := range []struct {
			name string
			in   func(b moveBoard) (store, id, lead string)
		}{
			{"on the board", func(b moveBoard) (string, string, string) {
				return b.a.Dir, b.live, "task shard with no id: "
			}},
			{"in the archive", func(b moveBoard) (string, string, string) {
				return filepath.Join(b.a.Dir, "archive"), b.archived, "archive store: task shard with no id: "
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				b := newMoveBoard(t)
				outdate(t, b.a.Dir)
				outdate(t, filepath.Join(b.a.Dir, "archive"))
				store, id, lead := c.in(b)
				rewriteShard(t, store, core.TaskPath(id), "", dropID)
				before := storeFiles(t, b.a.Dir)
				for _, apply := range []bool{false, true} {
					_, err := openBoard(t, b.a.Dir).Upgrade(apply)
					wantShardRefusal(t, "upgrade", err, id, lead+core.TaskPath(id))
					wantSameStore(t, "after the refusal", storeFiles(t, b.a.Dir), before)
					noHiddenShard(t, store)
				}
			})
		}
	})

	t.Run("a write of the archive's index", func(t *testing.T) {
		b := newMoveBoard(t)
		arc := filepath.Join(b.a.Dir, "archive")
		rewriteShard(t, arc, core.TaskPath(b.stayArchived), "", dropID)
		plantExtra(t, arc, core.TaskPath(b.archived), "parent", "t-gone")
		before := storeFiles(t, b.a.Dir)
		for _, verb := range []struct {
			name string
			run  func(a *App) error
		}{
			{"archive", func(a *App) error { _, err := a.ArchiveIDs([]string{b.live}, false); return err }},
			{"unarchive", func(a *App) error { _, err := a.Unarchive([]string{b.archived}); return err }},
			{"tidy --unknown-keys", func(a *App) error { _, err := a.Tidy(TidyOpts{UnknownKeys: true, Apply: true}); return err }},
		} {
			err := verb.run(openBoard(t, b.a.Dir))
			wantShardRefusal(t, verb.name, err, b.stayArchived, "archive store: task shard with no id: "+core.TaskPath(b.stayArchived))
			wantSameStore(t, "after the refused "+verb.name, storeFiles(t, b.a.Dir), before)
			noHiddenShard(t, arc)
		}
	})
}
