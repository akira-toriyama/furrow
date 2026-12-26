package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// tornClone is a clone about to pull, and the PullStart of that pull.
//
//	file        HEAD       upstream   working tree
//	mod.txt     base       upstream   = HEAD
//	gone.txt    base       (removed)  = HEAD
//	new.txt     (none)     upstream   (none)
//	mine.txt    local      base       = HEAD       (this checkout's commit)
//	dirty.txt   base       base       edited
//	both.txt    base       upstream   edited
//	staged.txt  base       base       edited, and added to the index
func tornClone(t *testing.T) (git, clone string, r *Repo, start PullStart) {
	t.Helper()
	git = gittest.GitOrSkip(t)
	ctx := context.Background()
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	seed := initRepo(t, git)
	base := map[string]string{}
	for _, f := range []string{"mod.txt", "gone.txt", "mine.txt", "dirty.txt", "both.txt", "staged.txt"} {
		base[f] = "base of " + f + "\nline 2\nline 3\n"
	}
	put(t, seed, base)
	gittest.RunGit(t, git, seed, "add", "-A")
	gittest.RunGit(t, git, seed, "commit", "-qm", "base")
	gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")

	clone = filepath.Join(t.TempDir(), "b")
	gittest.RunGit(t, git, filepath.Dir(clone), "clone", "-q", origin, clone)
	gittest.RunGit(t, git, clone, "config", "user.name", "t")
	gittest.RunGit(t, git, clone, "config", "user.email", "t@e")
	put(t, clone, map[string]string{"mine.txt": "local\n"})
	gittest.RunGit(t, git, clone, "commit", "-qam", "local")

	put(t, seed, map[string]string{"mod.txt": upstreamMod, "new.txt": "upstream's new file\n", "both.txt": "upstream of both.txt\nline 2\nline 3\n"})
	gittest.RunGit(t, git, seed, "rm", "-q", "gone.txt")
	gittest.RunGit(t, git, seed, "add", "-A")
	gittest.RunGit(t, git, seed, "commit", "-qm", "upstream")
	gittest.RunGit(t, git, seed, "push", "-q")

	put(t, clone, map[string]string{"dirty.txt": dirtyText, "both.txt": bothText, "staged.txt": stagedText})
	gittest.RunGit(t, git, clone, "add", "staged.txt")

	r, err := Open(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Fetch(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	ends := r.UpstreamRebaseEnds(ctx, "@{u}")
	snapshot, err := r.Snapshot(ctx)
	if err != nil || snapshot == "" {
		t.Fatalf("Snapshot = %q, %v: want a commit, the clone is dirty", snapshot, err)
	}
	return git, clone, r, PullStart{Branch: "main", Head: ends.Tip, Onto: ends.Onto, Snapshot: snapshot}
}

const (
	upstreamMod = "upstream of mod.txt\nline 2\nline 3\nline 4\n"
	dirtyText   = "base of dirty.txt\nline 2\nline 3\nedited here\n"
	bothText    = "both.txt, edited here\nline 2\nline 3\n" // the line upstream changed
	stagedText  = "staged here\n"
)

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// before is the working tree and `git status` of the clone tornClone made.
var before = map[string]string{
	"mod.txt": "base of mod.txt\nline 2\nline 3\n", "gone.txt": "base of gone.txt\nline 2\nline 3\n", "new.txt": "",
	"mine.txt": "local\n", "dirty.txt": dirtyText, "both.txt": bothText, "staged.txt": stagedText,
}

const statusBefore = " M both.txt\n M dirty.txt\nM  staged.txt\n"

func assertTree(t *testing.T, git, clone string, want map[string]string, status string) {
	t.Helper()
	for name, content := range want {
		got, err := os.ReadFile(filepath.Join(clone, name))
		if content == "" {
			if err == nil {
				t.Errorf("%s is there (%q), want no such file", name, got)
			}
			continue
		}
		if err != nil || string(got) != content {
			t.Errorf("%s = %q (%v), want %q", name, got, err, content)
		}
	}
	if got := gittest.RunGit(t, git, clone, "status", "--porcelain"); got != status {
		t.Errorf("git status =\n%swant\n%s", got, status)
	}
}

// What a pull's rebase leaves when its first checkout fails part-way is put
// back: upstream's files, a file that ran out of disk half-way, the index, and
// what the autostash did with the uncommitted files. Before, nothing looked,
// and the next sync committed upstream's half as this checkout's own change
// (t-v565). Each case is a state git 2.54 was seen to leave, made by hand.
func TestRestorePullPutsBackWhatAFailedCheckoutLeft(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		tear     func(t *testing.T, git, clone string, start PullStart)
		restored []string
	}{
		{name: "nothing was written", tear: func(*testing.T, string, string, PullStart) {}},
		{name: "some files, and not the index", tear: func(t *testing.T, _, clone string, _ PullStart) {
			put(t, clone, map[string]string{"mod.txt": upstreamMod, "new.txt": "upstream's new file\n", "mine.txt": "base of mine.txt\nline 2\nline 3\n"})
			if err := os.Remove(filepath.Join(clone, "gone.txt")); err != nil {
				t.Fatal(err)
			}
		}, restored: []string{"gone.txt", "mine.txt", "mod.txt", "new.txt"}},
		{name: "a file that ran out of disk", tear: func(t *testing.T, _, clone string, _ PullStart) {
			put(t, clone, map[string]string{"mod.txt": upstreamMod[:23], "new.txt": ""})
		}, restored: []string{"mod.txt", "new.txt"}},
		{name: "every file, and not the index", tear: func(t *testing.T, git, clone string, start PullStart) {
			// The autostash's reset, the checkout, and the autostash put back,
			// with an index nothing could write.
			index := gittest.RunGit(t, git, clone, "write-tree")
			gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
			gittest.RunGit(t, git, clone, "read-tree", "-m", "-u", start.Head, start.Onto)
			gittest.RunGit(t, git, clone, "read-tree", strings.TrimSpace(index))
			put(t, clone, map[string]string{"dirty.txt": dirtyText, "staged.txt": stagedText})
		}, restored: []string{"both.txt", "gone.txt", "mine.txt", "mod.txt", "new.txt"}},
		{name: "every file and the index, and not HEAD", tear: func(t *testing.T, git, clone string, start PullStart) {
			gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
			gittest.RunGit(t, git, clone, "read-tree", "-m", "-u", start.Head, start.Onto)
		}, restored: []string{"both.txt", "dirty.txt", "gone.txt", "mine.txt", "mod.txt", "new.txt", "staged.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git, clone, r, start := tornClone(t)
			assertTree(t, git, clone, before, statusBefore)
			tc.tear(t, git, clone, start)
			for range 2 { // the second run finds nothing left to do
				put, err := r.RestorePull(ctx, start)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(put.Restored, tc.restored) || len(put.Kept) != 0 {
					t.Errorf("RestorePull = %+v, want Restored %v and nothing kept", put, tc.restored)
				}
				assertTree(t, git, clone, before, statusBefore)
				tc.restored = nil
			}
			if got := strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "HEAD")); got != start.Head {
				t.Errorf("HEAD = %s, want it where it was, %s", got, start.Head)
			}
		})
	}
}

// When git could not put its autostash back, it stores it. The uncommitted
// changes go back into the working tree all the same, with the markers git
// left gone: a board that waited for a `git stash pop` was one without this
// checkout's own writes. The entry stays, a second copy that is nobody's to
// drop but the operator's.
func TestRestorePullPutsBackWhatGitStoredInTheStashToo(t *testing.T) {
	ctx := context.Background()
	git, clone, r, start := tornClone(t)
	// git's own steps: the stash, the reset, the checkout, the stash put back
	// over upstream's both.txt, which conflicts, and so the store.
	autostash := strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create", "autostash"))
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
	gittest.RunGit(t, git, clone, "read-tree", "-m", "-u", start.Head, start.Onto)
	if out, err := runStash(git, clone, "apply", autostash); err == nil {
		t.Fatalf("git stash apply went through, want a conflict in both.txt: %s", out)
	}
	gittest.RunGit(t, git, clone, "stash", "store", "-m", AutostashSubject, "-q", autostash)
	if got := r.StashHolding(ctx, start.Snapshot); got != "stash@{0}" {
		t.Fatalf("StashHolding = %q, want stash@{0}: that entry has the snapshot's files", got)
	}

	put, err := r.RestorePull(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	if len(put.Kept) != 0 {
		t.Errorf("Kept = %v, want none", put.Kept)
	}
	assertTree(t, git, clone, before, statusBefore)
	if got := strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "list", "--format=%H")); got != autostash {
		t.Errorf("git stash list = %q, want the entry git stored (%s) left alone", got, autostash)
	}
}

func runStash(git, dir string, args ...string) (string, error) {
	out, stderr, err := runGit(context.Background(), git, dir, append([]string{"stash"}, args...)...)
	return out + stderr, err
}

// A file that holds what neither upstream nor this checkout had there was
// written by somebody since the pull stopped: it is left as it is and named,
// and the rest is put back.
func TestRestorePullKeepsWhatSomebodyWroteSince(t *testing.T) {
	ctx := context.Background()
	git, clone, r, start := tornClone(t)
	put(t, clone, map[string]string{
		"mod.txt":   "rewritten by hand since\n",
		"new.txt":   "a file of this checkout's own, where upstream adds one\n",
		"dirty.txt": dirtyText + "and edited again\n",
		"mine.txt":  "base of mine.txt\nline 2\nline 3\n",
	})

	done, err := r.RestorePull(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dirty.txt", "mod.txt", "new.txt"}; !reflect.DeepEqual(done.Kept, want) {
		t.Errorf("Kept = %v, want %v", done.Kept, want)
	}
	if want := []string{"mine.txt"}; !reflect.DeepEqual(done.Restored, want) {
		t.Errorf("Restored = %v, want %v", done.Restored, want)
	}
	want := map[string]string{
		"mod.txt": "rewritten by hand since\n", "new.txt": "a file of this checkout's own, where upstream adds one\n",
		"dirty.txt": dirtyText + "and edited again\n", "mine.txt": "local\n", "both.txt": bothText, "staged.txt": stagedText,
	}
	assertTree(t, git, clone, want, " M both.txt\n M dirty.txt\n M mod.txt\nM  staged.txt\n?? new.txt\n")
}

// A clean checkout needs no snapshot, and its files go back to HEAD's.
func TestRestorePullOfACleanCheckout(t *testing.T) {
	ctx := context.Background()
	git, clone, r, start := tornClone(t)
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
	snapshot, err := r.Snapshot(ctx)
	if err != nil || snapshot != "" {
		t.Fatalf("Snapshot = %q, %v: want none, the clone is clean", snapshot, err)
	}
	start.Snapshot = ""
	gittest.RunGit(t, git, clone, "read-tree", "-m", "-u", start.Head, start.Onto)

	done, err := r.RestorePull(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"both.txt", "gone.txt", "mine.txt", "mod.txt", "new.txt"}; !reflect.DeepEqual(done.Restored, want) {
		t.Errorf("Restored = %v, want %v", done.Restored, want)
	}
	clean := map[string]string{"new.txt": "", "mine.txt": "local\n"}
	for _, f := range []string{"mod.txt", "gone.txt", "dirty.txt", "both.txt", "staged.txt"} {
		clean[f] = "base of " + f + "\nline 2\nline 3\n"
	}
	assertTree(t, git, clone, clean, "")
}

// After a pull that went through, SnapshotMissing names the uncommitted
// changes that are not in the working tree: git exits 0 from a rebase that
// could neither put its autostash back nor store it.
func TestSnapshotMissingAfterAPullThatWentThrough(t *testing.T) {
	t.Parallel()
	git, clone, r, start := tornClone(t)
	ctx := context.Background()
	check := func(why string, want ...string) {
		t.Helper()
		got, err := r.SnapshotMissing(ctx, start)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: SnapshotMissing = %v, %v; want %v", why, got, err, want)
		}
	}
	check("every change is where the snapshot found it")

	// What the rebase does, without the autostash coming back.
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
	gittest.RunGit(t, git, clone, "rebase", "-q", "@{u}")
	check("nothing came back", "both.txt", "dirty.txt", "staged.txt")

	put(t, clone, map[string]string{"dirty.txt": dirtyText, "staged.txt": stagedText})
	check("the file upstream changed too holds upstream's alone", "both.txt")

	put(t, clone, map[string]string{"both.txt": "upstream of both.txt\nline 2\nline 3, edited here\n"})
	check("a file that holds neither side's alone is taken for the merge of the two")

	// git's own attempt: the two sides changed one line of both.txt.
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
	cmd := exec.Command(git, "stash", "apply", start.Snapshot) //nolint:gosec // the test's own git
	cmd.Dir = clone
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("git stash apply went through, and was to conflict: %s", out)
	}
	check("a conflict is not a change that came back", "both.txt")

	if got, err := r.SnapshotMissing(ctx, PullStart{Head: start.Head, Onto: start.Onto}); err != nil || got != nil {
		t.Errorf("SnapshotMissing with no snapshot = %v, %v; want nothing", got, err)
	}
}
