package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// rewriteShardID rewrites the id the shard rel (under the board at dir) holds
// to id, as a hand edit does, keeping the file's name.
func rewriteShardID(t *testing.T, dir, rel, from, id string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	was := `"id": "` + from + `"`
	if !strings.Contains(string(b), was) {
		t.Fatalf("%s does not hold %s", rel, was)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), was, `"id": "`+id+`"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A case-folding disk (macOS's default) files t-abc and T-ABC as one shard, so
// a board where a hand edit gave one task the id of another in upper case had
// its next save — of a task with no part in it — write the one over the
// other: the victim was gone at exit 0 (t-knwc). An id is the same id in any
// letter case, so the save refuses it as an id held twice, names both files,
// and writes nothing; an epic's the same.
func TestAnIDHeldInTwoLetterCasesIsRefused(t *testing.T) {
	t.Run("tasks", func(t *testing.T) {
		a := newFSApp(t)
		victim := mustAdd(t, a, "victim", AddOpts{})
		other := mustAdd(t, a, "other", AddOpts{})
		rewriteShardID(t, a.Dir, core.TaskPath(other.ID), other.ID, strings.ToUpper(victim.ID))
		writer := locked(t, openBoard(t, a.Dir))
		before := storeFiles(t, a.Dir)

		_, err := writer.Add("third", AddOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindValidation || fe.Subject != victim.ID {
			t.Fatalf("add = %v; want the duplicate-id refusal about %s", err, victim.ID)
		}
		for _, w := range []string{core.TaskPath(victim.ID), core.TaskPath(other.ID) + " (id " + strings.ToUpper(victim.ID) + ")", "any letter case", "nothing was written"} {
			if !strings.Contains(fe.Msg, w) {
				t.Errorf("the refusal does not say %q: %s", w, fe.Msg)
			}
		}
		wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)

		// The repair it names keeps both: the other task is no copy, and
		// removing its file, which the refusal said first, lost it (t-2jx4).
		fix := `write the id "` + other.ID + `" (its file's name) in ` + core.TaskPath(other.ID)
		if !strings.Contains(fe.Msg, fix) || strings.Contains(fe.Msg, "remove ") {
			t.Errorf("the refusal must say %q, and not to remove a file: %s", fix, fe.Msg)
		}
		rewriteShardID(t, a.Dir, core.TaskPath(other.ID), strings.ToUpper(victim.ID), other.ID)
		b := openBoard(t, a.Dir)
		if _, err := b.Add("third", AddOpts{}); err != nil {
			t.Fatalf("add after the repair: %v", err)
		}
		for id, title := range map[string]string{victim.ID: "victim", other.ID: "other"} {
			if got, _, err := b.Get(id); err != nil || got.Title != title {
				t.Errorf("after the repair, %s = %+v (%v), want %q", id, got, err, title)
			}
		}
		noLintErrors(t, a.Dir)
	})
	t.Run("epics", func(t *testing.T) {
		a := newFSApp(t)
		victim := mustEpic(t, a, "victim", EpicAddOpts{})
		other := mustEpic(t, a, "other", EpicAddOpts{})
		rewriteShardID(t, a.Dir, core.EpicPath(other), other, strings.ToUpper(victim))
		before := storeFiles(t, a.Dir)

		_, err := openBoard(t, a.Dir).EpicAdd("third", EpicAddOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindValidation || fe.Subject != victim {
			t.Fatalf("epic add = %v; want the duplicate-id refusal about %s", err, victim)
		}
		if w := core.EpicPath(other) + " (id " + strings.ToUpper(victim) + ")"; !strings.Contains(fe.Msg, w) {
			t.Errorf("the refusal does not say %q: %s", w, fe.Msg)
		}
		wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)

		fix := `write the id "` + other + `" (its file's name) in ` + core.EpicPath(other)
		if !strings.Contains(fe.Msg, fix) || strings.Contains(fe.Msg, "remove ") {
			t.Errorf("the refusal must say %q, and not to remove a file: %s", fix, fe.Msg)
		}
		rewriteShardID(t, a.Dir, core.EpicPath(other), strings.ToUpper(victim), other)
		b := openBoard(t, a.Dir)
		if _, err := b.EpicAdd("third", EpicAddOpts{}); err != nil {
			t.Fatalf("epic add after the repair: %v", err)
		}
		epics, err := b.Store.LoadEpics()
		if err != nil || len(epics) != 3 {
			t.Fatalf("after the repair: %d epic(s) (%v), want 3", len(epics), err)
		}
		noLintErrors(t, a.Dir)
	})
}

// A task's id typed in upper case names the task, as an epic's does (t-ywmf):
// `show T-…` read "names no task and no epic", `done` and `move` "1 of 1 ids
// not found", `set` "task not found", `--add-dep` "does not exist", and
// `ls -q id:T-…` matched nothing at exit 0 (t-knwc). What the command writes —
// a dep edge, a body — is spelled as the task's own id.
func TestATaskIDInAnyLetterCaseNamesTheTask(t *testing.T) {
	a := newFSApp(t)
	tk := mustAdd(t, a, "victim", AddOpts{})
	dep := mustAdd(t, a, "dep", AddOpts{})
	up, upDep := strings.ToUpper(tk.ID), strings.ToUpper(dep.ID)

	if e, err := a.Show(up, false); err != nil || e.Task == nil || e.Task.Task.ID != tk.ID {
		t.Fatalf("Show(%s) = %+v, %v; want %s", up, e, err, tk.ID)
	}
	if items, missing, err := a.GetBatch([]string{up, tk.ID}, false); err != nil || len(missing) != 0 || len(items) != 1 {
		t.Fatalf("GetBatch(%s, %s) = %d items, missing %v, %v; want the one task", up, tk.ID, len(items), missing, err)
	}
	if got, err := a.List(QueryOpts{Query: "id:" + up}); err != nil || len(got) != 1 || got[0].ID != tk.ID {
		t.Fatalf("ls -q id:%s = %+v, %v; want %s", up, got, err, tk.ID)
	}

	set, _, err := a.SetMany([]string{up}, SetOpts{AddDeps: []string{upDep}})
	if err != nil || len(set) != 1 || !slices.Equal(set[0].Deps, []string{dep.ID}) {
		t.Fatalf("set %s --add-dep %s = %+v, %v; want the dep %s", up, upDep, set, err, dep.ID)
	}
	if got, err := a.List(QueryOpts{Query: "depends-on:" + upDep}); err != nil || len(got) != 1 || got[0].ID != tk.ID {
		t.Fatalf("ls -q depends-on:%s = %+v, %v; want %s", upDep, got, err, tk.ID)
	}
	if set, _, err = a.SetMany([]string{tk.ID}, SetOpts{RmDeps: []string{upDep}}); err != nil || len(set[0].Deps) != 0 {
		t.Fatalf("set --rm-dep %s = %+v, %v; want no dep", upDep, set, err)
	}

	if _, err := a.AddNote(up, "a note"); err != nil {
		t.Fatalf("note %s: %v", up, err)
	}
	if _, body, err := a.Get(tk.ID); err != nil || !strings.Contains(body, "a note") {
		t.Fatalf("the note is not in %s's body: %q, %v", tk.ID, body, err)
	}

	added, err := a.Add("waits", AddOpts{Deps: []string{up}})
	if err != nil || !slices.Equal(added.Deps, []string{tk.ID}) {
		t.Fatalf("add --dep %s = %+v, %v; want the dep %s", up, added, err, tk.ID)
	}

	done, _, err := a.DoneMany([]string{up}, nil)
	if err != nil || len(done) != 1 || done[0].ID != tk.ID || done[0].Closed == nil {
		t.Fatalf("done %s = %+v, %v; want %s closed", up, done, err, tk.ID)
	}

	// A miss is still a miss, named as it was typed.
	if _, err := a.Show("T-ZZZZZ", false); core.AsError(err) == nil || core.AsError(err).Subject != "T-ZZZZZ" {
		t.Errorf("Show(T-ZZZZZ) = %v; want not-found about T-ZZZZZ", err)
	}
}

// Two shards that hold one id — a hand copy, which lint reports and every
// save refuses — are read as one rule says for both kinds: the record in the
// shard named for the id, else the later. A task read handed out the first
// file by name and an epic read the last, so `show` of each showed a copy,
// not the file named for the id (t-knwc).
func TestADuplicateIDReadsTheShardNamedForIt(t *testing.T) {
	a := newFSApp(t)
	tk := mustAdd(t, a, "named", AddOpts{})
	ep := mustEpic(t, a, "named", EpicAddOpts{})
	for _, c := range []struct{ rel, from, as string }{
		{core.TaskPath(tk.ID), tk.ID, core.TaskPath("t-00000")},
		{core.TaskPath(tk.ID), tk.ID, core.TaskPath("t-zzzzz")},
		{core.EpicPath(ep), ep, core.EpicPath("e-00000")},
		{core.EpicPath(ep), ep, core.EpicPath("e-zzzzz")},
	} {
		b, err := os.ReadFile(filepath.Join(a.Dir, c.rel))
		if err != nil {
			t.Fatal(err)
		}
		copied := strings.Replace(string(b), `"title": "named"`, `"title": "copy `+c.as+`"`, 1)
		writeStoreFile(t, a.Dir, c.as, copied)
	}
	r := openBoard(t, a.Dir)
	if e, err := r.Show(tk.ID, false); err != nil || e.Task == nil || e.Task.Task.Title != "named" {
		t.Errorf("show %s = %+v, %v; want the task in %s", tk.ID, e.Task, err, core.TaskPath(tk.ID))
	}
	if d, err := r.EpicShow(ep); err != nil || d.Epic.Title != "named" {
		t.Errorf("epic show %s = %+v, %v; want the epic in %s", ep, d, err, core.EpicPath(ep))
	}
	if e, err := r.Show(ep, false); err != nil || e.Epic == nil || e.Epic.Epic.Title != "named" {
		t.Errorf("show %s = %+v, %v; want the epic in %s", ep, e.Epic, err, core.EpicPath(ep))
	}
}
