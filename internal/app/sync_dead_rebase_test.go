package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// deadRebaseClone is a clone behind its upstream (which has pulled.txt) with
// two dirty tracked files, notes.md and plan.md, and the state git leaves when
// a rebase ends right after it stashed them: .git/rebase-merge holding
// `autostash` and nothing else, the dirty files still in place.
func deadRebaseClone(t *testing.T) (git, clone, autostash string) {
	t.Helper()
	git, other, clone := setupClones(t)
	writeFiles(t, clone, map[string]string{"notes.md": "notes\n", "plan.md": "plan\n"})
	gittest.RunGit(t, git, clone, "add", "-A")
	gittest.RunGit(t, git, clone, "commit", "-qm", "prose")
	gittest.RunGit(t, git, clone, "push", "-q")
	gittest.RunGit(t, git, other, "pull", "-q", "--rebase")
	writeFiles(t, other, map[string]string{"pulled.txt": "upstream\n"})
	gittest.RunGit(t, git, other, "add", "-A")
	gittest.RunGit(t, git, other, "commit", "-qm", "upstream")
	gittest.RunGit(t, git, other, "push", "-q")

	writeFiles(t, clone, map[string]string{"notes.md": "notes\nwip\n", "plan.md": "plan\nwip\n"})
	return git, clone, plantDeadRebase(t, git, clone)
}

func plantDeadRebase(t *testing.T, git, clone string) (autostash string) {
	t.Helper()
	autostash = strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create", "autostash"))
	if autostash == "" {
		t.Fatal("nothing to stash: the clone must be dirty")
	}
	if err := os.MkdirAll(filepath.Join(clone, ".git", "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, clone, map[string]string{".git/rebase-merge/autostash": autostash})
	return autostash
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// hookDir points clone's hooks at a new directory holding one hook, name, with
// that mode: git runs it only when it is executable.
func hookDir(t *testing.T, git, clone, name string, mode os.FileMode) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "config", "core.hooksPath", dir)
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A rebase that died right after its autostash stopped every sync in the
// checkout: sync-busy, however often it was run again, until somebody repaired
// .git by hand (t-z0q8). Sync clears it and goes on, and whatever was dirty is
// afterwards in the working tree or in the stash. died is how far git and the
// checkout's other writers had come.
func TestSyncClearsARebaseThatDiedBeforeItBegan(t *testing.T) {
	t.Parallel()
	const notes, plan = "notes\nwip\n", "plan\nwip\n"
	for _, tc := range []struct {
		name        string
		died        func(t *testing.T, git, clone string)
		notes, plan string // the working tree after the sync
		stashed     bool
		noAutostash bool
	}{
		{name: "before the reset", died: func(*testing.T, string, string) {}, notes: notes, plan: plan},
		{name: "after the reset", died: func(t *testing.T, git, clone string) {
			gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
		}, notes: "notes\n", plan: "plan\n", stashed: true},
		{name: "amid the reset", died: func(t *testing.T, _, clone string) {
			writeFiles(t, clone, map[string]string{"plan.md": "plan\n"})
		}, notes: notes, plan: "plan\n", stashed: true},
		{name: "and a file was written since", died: func(t *testing.T, _, clone string) {
			writeFiles(t, clone, map[string]string{"notes.md": "rewritten\n"})
		}, notes: "rewritten\n", plan: plan, stashed: true},
		{name: "before it wrote the autostash", died: func(t *testing.T, _, clone string) {
			if err := os.Remove(filepath.Join(clone, ".git", "rebase-merge", "autostash")); err != nil {
				t.Fatal(err)
			}
		}, notes: notes, plan: plan, noAutostash: true},
		// What a full disk left (t-pfkj), where the answer was sync-busy and the
		// `git rebase --abort` it sent its reader to failed as well.
		{name: "amid its state", died: func(t *testing.T, git, clone string) {
			gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
			writeFiles(t, clone, map[string]string{".git/rebase-merge/interactive": "", ".git/rebase-merge/head-name": "refs/heads/main\n"})
		}, notes: "notes\n", plan: "plan\n", stashed: true},
		{name: "amid its state, with nothing stashed", died: func(t *testing.T, _, clone string) {
			if err := os.Remove(filepath.Join(clone, ".git", "rebase-merge", "autostash")); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, clone, map[string]string{".git/rebase-merge/interactive": "", ".git/rebase-merge/head-name": "refs/heads/main\n"})
		}, notes: notes, plan: plan, noAutostash: true},
		{name: "amid its state, its hook long done", died: func(t *testing.T, git, clone string) {
			hookDir(t, git, clone, "pre-rebase", 0o755)
			writeFiles(t, clone, map[string]string{".git/rebase-merge/interactive": ""})
		}, notes: notes, plan: plan},
		// git passes over a hook file that is not executable, so no rebase is
		// held in one: the answer was sync-busy for as long as the file was
		// there (t-79qd).
		{name: "with a hook file git does not run", died: func(t *testing.T, git, clone string) {
			if runtime.GOOS == "windows" {
				t.Skip("no executable bit: git runs any file of the name")
			}
			hookDir(t, git, clone, "pre-rebase", 0o644)
		}, notes: notes, plan: plan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, clone, autostash := deadRebaseClone(t)
			tc.died(t, git, clone)
			a := openBoard(t, clone)
			var waited time.Duration
			a.sleep = func(d time.Duration) { waited += d }
			task, err := a.Add("written while every sync was stopped", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}

			p, err := a.Sync(context.Background(), SyncOpts{})
			if err != nil {
				t.Fatalf("sync must clear the dead rebase and go on, got %v", err)
			}
			if !p.Committed || !p.Pulled || !p.Pushed || p.Complete == tc.stashed {
				t.Errorf("progress = %+v; want a whole sync, complete unless something is in the stash", p)
			}
			// What tells a dead rebase from a starting one is that it outlasts
			// the backoff, so clearing it sooner would be a guess.
			if want := 4700 * time.Millisecond; waited != want {
				t.Errorf("waited %v before clearing, want the whole backoff, %v", waited, want)
			}
			if tc.noAutostash {
				autostash = ""
			}
			if c := p.ClearedRebase; c == nil || c.Autostash != autostash || c.Stashed != tc.stashed {
				t.Errorf("cleared_rebase = %+v; want autostash %q, stashed %v", c, autostash, tc.stashed)
			}
			if got := readFile(t, clone, "notes.md"); got != tc.notes {
				t.Errorf("notes.md = %q, want %q", got, tc.notes)
			}
			if got := readFile(t, clone, "plan.md"); got != tc.plan {
				t.Errorf("plan.md = %q, want %q", got, tc.plan)
			}
			if got := readFile(t, clone, "pulled.txt"); got != "upstream\n" {
				t.Errorf("pulled.txt = %q; want upstream's commit pulled", got)
			}
			if out := gittest.RunGit(t, git, clone, "ls-tree", "-r", "--name-only", "origin/main"); !strings.Contains(out, task.ID+".json") {
				t.Errorf("the task written meanwhile is not on the remote:\n%s", out)
			}

			if !tc.stashed {
				if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" || len(p.PendingStash) != 0 {
					t.Errorf("stash = %q, pending_stash = %+v; want no entry for what the working tree still has", out, p.PendingStash)
				}
				return
			}
			if len(p.PendingStash) != 1 || p.PendingStash[0].Commit != autostash {
				t.Fatalf("pending_stash = %+v; want the dead rebase's autostash", p.PendingStash)
			}
			for file, want := range map[string]string{"notes.md": notes, "plan.md": plan} {
				if got := gittest.RunGit(t, git, clone, "show", "stash@{0}:"+file); got != want {
					t.Errorf("stashed %s = %q, want %q", file, got, want)
				}
			}
		})
	}
}

// What was staged counts too: here the working tree has all the text, but the
// version somebody had staged is nowhere but in the autostash's index commit.
func TestSyncKeepsAStagedVersionOnlyTheDeadRebaseHas(t *testing.T) {
	t.Parallel()
	git, clone, _ := deadRebaseClone(t)
	writeFiles(t, clone, map[string]string{"notes.md": "staged\n"})
	gittest.RunGit(t, git, clone, "add", "notes.md")
	writeFiles(t, clone, map[string]string{"notes.md": "notes\nwip\n"})
	plantDeadRebase(t, git, clone)
	gittest.RunGit(t, git, clone, "reset", "-q")

	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.PendingStash) != 1 {
		t.Fatalf("pending_stash = %+v; want the autostash kept", p.PendingStash)
	}
	if got := gittest.RunGit(t, git, clone, "show", "stash@{0}^2:notes.md"); got != "staged\n" {
		t.Errorf("staged notes.md in the stash = %q, want the staged version", got)
	}
}

// So does a deletion: the reset has put the file back, and that it was deleted
// is nowhere but in the autostash.
func TestSyncKeepsADeletionOnlyTheDeadRebaseHas(t *testing.T) {
	t.Parallel()
	git, clone, _ := deadRebaseClone(t)
	writeFiles(t, clone, map[string]string{"plan.md": "plan\n"})
	if err := os.Remove(filepath.Join(clone, "notes.md")); err != nil {
		t.Fatal(err)
	}
	autostash := plantDeadRebase(t, git, clone)
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")

	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.PendingStash) != 1 || p.PendingStash[0].Commit != autostash {
		t.Fatalf("pending_stash = %+v; want the autostash kept", p.PendingStash)
	}
	if got := gittest.RunGit(t, git, clone, "diff", "--name-status", "stash@{0}^1", "stash@{0}"); got != "D\tnotes.md\n" {
		t.Errorf("the stash holds %q, want the deletion of notes.md", got)
	}
}

// A rebase that may still be running is somebody else's, also while it looks
// like a dead one: sync answers sync-busy and changes nothing.
func TestSyncLeavesALookalikeOfADeadRebaseAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// before runs before the sync, during at the last sleep of its backoff.
		before, during func(t *testing.T, git, clone string)
		says           string
	}{
		{name: "index.lock is held", before: func(t *testing.T, _, clone string) {
			writeFiles(t, clone, map[string]string{".git/index.lock": ""})
		}, says: "index.lock"},
		{name: "a pre-rebase hook file", before: func(t *testing.T, git, clone string) {
			hookDir(t, git, clone, "pre-rebase", 0o755)
		}, says: "rebase --quit"},
		{name: "a post-index-change hook", before: func(t *testing.T, git, clone string) {
			hookDir(t, git, clone, "post-index-change", 0o755)
		}, says: "a post-index-change hook"},
		{name: "a reference-transaction hook", before: func(t *testing.T, git, clone string) {
			hookDir(t, git, clone, "reference-transaction", 0o755)
		}, says: "a reference-transaction hook"},
		{name: "a pre-rebase hook in the configuration", before: func(t *testing.T, git, clone string) {
			gittest.RunGit(t, git, clone, "config", "hook.slow.event", "pre-rebase")
			gittest.RunGit(t, git, clone, "config", "hook.slow.command", "true")
			cmd := exec.Command(git, "hook", "list", "pre-rebase")
			cmd.Dir = clone
			if cmd.Run() != nil {
				t.Skip("this git takes no hook from the configuration")
			}
		}, says: "rebase --quit"},
		{name: "it writes its state during the wait", during: func(t *testing.T, _, clone string) {
			writeFiles(t, clone, map[string]string{".git/rebase-merge/git-rebase-todo": "pick 1\n"})
		}},
		{name: "another one starts during the wait", during: func(t *testing.T, git, clone string) {
			if err := os.RemoveAll(filepath.Join(clone, ".git", "rebase-merge")); err != nil {
				t.Fatal(err)
			}
			plantDeadRebase(t, git, clone)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, clone, _ := deadRebaseClone(t)
			if tc.before != nil {
				tc.before(t, git, clone)
			}
			a := openBoard(t, clone)
			sleeps := 0
			a.sleep = func(time.Duration) {
				if sleeps++; sleeps == defaultConcurrentWait.max && tc.during != nil {
					tc.during(t, git, clone)
				}
			}

			p, err := a.Sync(context.Background(), SyncOpts{})
			assertRebaseBusy(t, p, err)
			if err != nil && !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the message must name %q: %v", tc.says, err)
			}
			if p.ClearedRebase != nil {
				t.Errorf("cleared_rebase = %+v; want nothing cleared", p.ClearedRebase)
			}
			if readFile(t, clone, ".git/rebase-merge/autostash") == "" {
				t.Error("the autostash must still be in rebase-merge")
			}
			if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
				t.Errorf("stash = %q; want it untouched", out)
			}
		})
	}
}

// Sync's own rebase ends in the same state when another git holds index.lock at
// its reset. That git may be a `git status`, or a rebase that began a moment
// ago and has the same rebase-merge, so sync gives it the wait it gives one it
// meets at the pre-flight. Cleared at once, a rebase that was still running
// ended without putting its autostash back (measured).
func TestSyncWhoseOwnRebaseLosesTheLockAtItsReset(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		released bool // the lock is let go during the wait
	}{
		{name: "the lock is let go", released: true},
		{name: "the lock stays"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, clone, _ := deadRebaseClone(t)
			if err := os.RemoveAll(filepath.Join(clone, ".git", "rebase-merge")); err != nil {
				t.Fatal(err)
			}
			// The rebase runs a clean filter on the dirty notes.md to stash it, the
			// first git to do so once sync has recorded its pull: there the filter
			// takes the lock.
			filter := filepath.Join(t.TempDir(), "clean")
			gitDir := filepath.ToSlash(filepath.Join(clone, ".git"))
			record := filepath.ToSlash(pullRecordPath(filepath.Join(clone, DirName)))
			script := "#!/bin/sh\n[ -f '" + record + "' ] && [ ! -f '" + gitDir + "/taken' ] && : > '" + gitDir + "/taken' && : > '" + gitDir + "/index.lock'\nexec cat\n"
			if err := os.WriteFile(filter, []byte(script), 0o755); err != nil { //nolint:gosec // a filter must be executable
				t.Fatal(err)
			}
			writeFiles(t, clone, map[string]string{".git/info/attributes": "notes.md filter=lock\n"})
			gittest.RunGit(t, git, clone, "config", "filter.lock.clean", "'"+filepath.ToSlash(filter)+"'")

			a := openBoard(t, clone)
			a.sleep = func(time.Duration) {
				if tc.released {
					_ = os.Remove(filepath.Join(clone, ".git", "index.lock"))
				}
			}
			p, err := a.Sync(context.Background(), SyncOpts{})
			if _, serr := os.Stat(filepath.Join(clone, ".git", "taken")); serr != nil {
				t.Fatalf("the filter never took the lock: %v", serr)
			}
			_, serr := os.Stat(filepath.Join(clone, ".git", "rebase-merge", "autostash"))
			if tc.released {
				if err != nil || !p.Complete || p.ClearedRebase == nil || p.ClearedRebase.Stashed {
					t.Errorf("Sync = %+v, %v; want a whole sync that cleared its rebase and stashed nothing", p, err)
				}
				if serr == nil {
					t.Error("rebase-merge is still there: every later sync would meet it")
				}
			} else {
				assertRebaseBusy(t, p, err)
				if err != nil && !strings.Contains(err.Error(), "index.lock") {
					t.Errorf("the message must name index.lock: %v", err)
				}
				if serr != nil || p.ClearedRebase != nil {
					t.Errorf("autostash: %v, cleared_rebase: %+v; want the state left as it was", serr, p.ClearedRebase)
				}
			}
			if got := readFile(t, clone, "notes.md") + readFile(t, clone, "plan.md"); got != "notes\nwip\nplan\nwip\n" {
				t.Errorf("dirty files = %q; want them as they were", got)
			}
			if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
				t.Errorf("stash = %q; want it untouched", out)
			}
		})
	}
}

// The same with a real one: git holds its rebase in the pre-rebase hook, where
// rebase-merge has the autostash and nothing else, for as long as the hook runs.
// Sync meets it there, and the rebase then ends as if sync had not been run.
func TestSyncLeavesARebaseInItsHookAlone(t *testing.T) {
	t.Parallel()
	git, other, clone := setupClones(t)
	writeFiles(t, clone, map[string]string{"notes.md": "notes\n"})
	gittest.RunGit(t, git, clone, "add", "-A")
	gittest.RunGit(t, git, clone, "commit", "-qm", "prose")
	writeFiles(t, other, map[string]string{"pulled.txt": "upstream\n"})
	gittest.RunGit(t, git, other, "add", "-A")
	gittest.RunGit(t, git, other, "commit", "-qm", "upstream")
	gittest.RunGit(t, git, other, "push", "-q")
	gittest.RunGit(t, git, clone, "fetch", "-q")
	writeFiles(t, clone, map[string]string{"notes.md": "notes\nwip\n"})

	// The hook says it is running, then waits to be let go.
	dir := t.TempDir()
	hook := "#!/bin/sh\n: > '" + filepath.ToSlash(dir) + "/running'\n" +
		"i=0; while [ ! -f '" + filepath.ToSlash(dir) + "/go' ] && [ $i -lt 600 ]; do sleep 0.1; i=$((i+1)); done\n"
	if err := os.WriteFile(filepath.Join(dir, "pre-rebase"), []byte(hook), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "config", "core.hooksPath", dir)
	rebase := exec.Command(git, "rebase", "--autostash", "-q", "@{u}")
	rebase.Dir = clone
	if err := rebase.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, "running")); err == nil {
			break
		}
		if i == 600 {
			t.Fatal("the rebase never reached its hook")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if entries, err := os.ReadDir(filepath.Join(clone, ".git", "rebase-merge")); err != nil || len(entries) != 1 {
		t.Errorf("rebase-merge = %v (%v); want the autostash alone, the state this test is about", entries, err)
	}

	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), SyncOpts{})
	assertRebaseBusy(t, p, err)

	writeFiles(t, dir, map[string]string{"go": ""})
	if err := rebase.Wait(); err != nil {
		t.Errorf("the rebase must finish: %v", err)
	}
	if got := readFile(t, clone, "notes.md"); got != "notes\nwip\n" {
		t.Errorf("notes.md = %q; want the rebase to have put its autostash back", got)
	}
	if got := readFile(t, clone, "pulled.txt"); got != "upstream\n" {
		t.Errorf("pulled.txt = %q; want the rebase's result", got)
	}
}

// A rebase that has written its state is midway, however long nobody has touched
// it, and is its owner's: sync answers sync-busy and changes nothing. The two are
// real, one waiting in its editor and one stopped on a conflict as sync's own
// stops, and both can still be aborted.
func TestSyncLeavesARebaseThatIsMidwayAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the editor is a POSIX shell script")
	}
	t.Parallel()
	for _, tc := range []struct {
		name  string
		begin func(t *testing.T, git, clone string)
	}{
		{name: "in its editor", begin: func(t *testing.T, git, clone string) {
			dir := t.TempDir()
			editor := "#!/bin/sh\n: > '" + dir + "/running'\n" +
				"i=0; while [ ! -f '" + dir + "/go' ] && [ $i -lt 600 ]; do sleep 0.1; i=$((i+1)); done\n"
			if err := os.WriteFile(filepath.Join(dir, "editor"), []byte(editor), 0o755); err != nil { //nolint:gosec // an editor must be executable
				t.Fatal(err)
			}
			rebase := exec.Command(git, "-c", "sequence.editor='"+dir+"/editor'", "rebase", "-i", "--autostash", "origin/main")
			rebase.Dir = clone
			if err := rebase.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				writeFiles(t, dir, map[string]string{"go": ""})
				_ = rebase.Wait()
			})
			for i := 0; ; i++ {
				if _, err := os.Stat(filepath.Join(dir, "running")); err == nil {
					return
				}
				if i == 600 {
					t.Fatal("the rebase never reached its editor")
				}
				time.Sleep(50 * time.Millisecond)
			}
		}},
		{name: "on a conflict", begin: func(t *testing.T, git, clone string) {
			rebase := exec.Command(git, "rebase", "--autostash", "--strategy-option=no-renames", "-q", "origin/main")
			rebase.Dir = clone
			if out, err := rebase.CombinedOutput(); err == nil || !strings.Contains(string(out), "could not apply") {
				t.Fatalf("the rebase must stop on its conflict: %v\n%s", err, out)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, other, clone := setupClones(t)
			writeFiles(t, clone, map[string]string{"notes.md": "notes\n", "plan.md": "plan\n"})
			gittest.RunGit(t, git, clone, "add", "-A")
			gittest.RunGit(t, git, clone, "commit", "-qm", "prose")
			gittest.RunGit(t, git, clone, "push", "-q")
			gittest.RunGit(t, git, other, "pull", "-q", "--rebase")
			for dir, text := range map[string]string{other: "upstream\n", clone: "local\n"} {
				writeFiles(t, dir, map[string]string{"notes.md": text})
				gittest.RunGit(t, git, dir, "commit", "-qam", text)
			}
			gittest.RunGit(t, git, other, "push", "-q")
			gittest.RunGit(t, git, clone, "fetch", "-q")
			writeFiles(t, clone, map[string]string{"plan.md": "plan\nwip\n"})
			tc.begin(t, git, clone)
			state := func() string {
				var b strings.Builder
				dir := filepath.Join(clone, ".git", "rebase-merge")
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					b.WriteString(e.Name() + ": " + readFile(t, dir, e.Name()) + "\n")
				}
				return b.String() + gittest.RunGit(t, git, clone, "status", "--porcelain") + gittest.RunGit(t, git, clone, "rev-parse", "HEAD")
			}
			before := state()

			a := openBoard(t, clone)
			a.sleep = func(time.Duration) {}
			p, err := a.Sync(context.Background(), SyncOpts{})
			assertRebaseBusy(t, p, err)
			if p.ClearedRebase != nil {
				t.Errorf("cleared_rebase = %+v; want nothing cleared", p.ClearedRebase)
			}
			if after := state(); after != before {
				t.Errorf("sync touched the rebase:\n%s\nwant\n%s", after, before)
			}
			if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
				t.Errorf("stash = %q; want it untouched", out)
			}
		})
	}
}

// A merge somebody stopped in can hide behind the dead rebase, which the probe
// finds first. Clearing the rebase must not walk sync into it.
func TestSyncStillRefusesTheOperationBehindADeadRebase(t *testing.T) {
	t.Parallel()
	git, clone, _ := deadRebaseClone(t)
	head := gittest.RunGit(t, git, clone, "rev-parse", "HEAD")
	writeFiles(t, clone, map[string]string{".git/MERGE_HEAD": head})

	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncOpInProgress || !strings.Contains(fe.Msg, "git merge") {
		t.Errorf("want sync-op-in-progress for the merge, got %v", err)
	}
	if p.ClearedRebase == nil || p.Committed {
		t.Errorf("progress = %+v; want the rebase cleared and nothing committed", p)
	}
}

// doctor's "finish or abort it" is no way out of a rebase that can be neither
// finished nor aborted.
func TestDoctorSendsADeadRebaseToSync(t *testing.T) {
	t.Parallel()
	_, clone, _ := deadRebaseClone(t)
	db := &DoctorBoard{BoardEntry: BoardEntry{Store: filepath.Join(clone, DirName)}}
	var got string
	for _, p := range doctorGitProblems(context.Background(), db) {
		if p.Code == "board-mid-operation" {
			got = p.Msg
		}
	}
	if !strings.Contains(got, "run `furrow sync`") || strings.Contains(got, "finish or abort") {
		t.Errorf("board-mid-operation = %q; want it to name `furrow sync` as the way out", got)
	}
}

// A file removed from the index and still in the working tree (`git rm
// --cached`) is one no rebase begins over: the reset behind --autostash
// refuses to overwrite it, and git ends with the autostash taken. Sync clears
// that, and it used to call the autostash unheld, since the index it compared
// the file through no longer had it: every sync added one more entry of the
// same changes to the stash (t-b8c8, measured: 3 syncs, 3 entries). The file
// holds every stashed byte, so nothing is added, and the error names the
// state and the way out of it.
func TestSyncStashesNothingForAFileTheIndexNoLongerHas(t *testing.T) {
	t.Parallel()
	git, clone, _ := setupClones(t)
	writeFiles(t, clone, map[string]string{"notes.md": "notes\n"})
	gittest.RunGit(t, git, clone, "add", "-A")
	gittest.RunGit(t, git, clone, "commit", "-qm", "prose")
	gittest.RunGit(t, git, clone, "push", "-q")
	gittest.RunGit(t, git, clone, "rm", "-q", "--cached", "notes.md")
	writeFiles(t, clone, map[string]string{"notes.md": "notes\nwip\n"})

	for range 3 {
		a := openBoard(t, clone)
		a.sleep = func(time.Duration) {}
		p, err := a.Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindGitFailed {
			t.Fatalf("Sync = %+v, %v; want git-failed", p, err)
		}
		for _, want := range []string{"the index has no notes.md", "`git rm --cached`", "add -- notes.md`"} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("the message must carry %q: %s", want, fe.Msg)
			}
		}
		if c := p.ClearedRebase; c == nil || c.Stashed || len(p.PendingStash) != 0 {
			t.Errorf("cleared_rebase = %+v, pending_stash = %+v; want the rebase cleared and nothing stashed", c, p.PendingStash)
		}
		if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
			t.Errorf("stash = %q; want no entry for what the working tree still has", out)
		}
		if got := readFile(t, clone, "notes.md"); got != "notes\nwip\n" {
			t.Errorf("notes.md = %q; want it as it was", got)
		}
		if _, err := os.Stat(filepath.Join(clone, ".git", "rebase-merge")); err == nil {
			t.Error("rebase-merge is still there: every later sync would meet it")
		}
	}

	// The way out the message names.
	gittest.RunGit(t, git, clone, "add", "--", "notes.md")
	a := openBoard(t, clone)
	if p, err := a.Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("Sync after the file was tracked again = %+v, %v; want it pulled", p, err)
	}
}
