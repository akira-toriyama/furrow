package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// rebaseStoppedByHand leaves clone B in the middle of a `git pull --rebase`
// that an operator began and has not settled: both clones changed one line of
// a file that is not the board's. It returns a task that B holds.
func rebaseStoppedByHand(t *testing.T) (git, cloneB, id string) {
	t.Helper()
	git, cloneA, cloneB := setupClones(t)
	ctx := context.Background()
	a := openBoard(t, cloneA)
	tk, err := a.Add("written to while a rebase waits", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, clone := range []string{cloneA, cloneB} {
		writeFiles(t, clone, map[string]string{"notes.txt": "from " + filepath.Base(clone) + "\n"})
		gittest.RunGit(t, git, clone, "add", "notes.txt")
		gittest.RunGit(t, git, clone, "commit", "-q", "-m", "notes")
	}
	gittest.RunGit(t, git, cloneA, "push", "-q")
	pull := exec.Command(git, "pull", "-q", "--rebase") //nolint:gosec // the test's own git
	pull.Dir = cloneB
	if out, err := pull.CombinedOutput(); err == nil {
		t.Fatalf("the pull must stop on the conflict: %s", out)
	}
	if _, rebasing := rebaseIn(filepath.Join(cloneB, DirName)); !rebasing {
		t.Fatal("the rebase must be in progress")
	}
	return git, cloneB, tk.ID
}

// t-0b42's 5: a write made while a rebase waits went with the `git rebase
// --abort` that sync's own message names. It is refused, as board-busy, and
// goes through once the rebase is over.
func TestAWriteIsRefusedWhileARebaseIsInProgress(t *testing.T) {
	t.Parallel()
	git, cloneB, id := rebaseStoppedByHand(t)
	ctx := context.Background()

	b := openBoard(t, cloneB)
	_, err := b.LockBoard(ctx)
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable {
		t.Fatalf("LockBoard = %v; want board-busy, retryable", err)
	}
	for _, want := range []string{"a git rebase or git am is in progress in ", "`git rebase --abort`", "read and wrote nothing", "run furrow sync"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q: %s", want, fe.Msg)
		}
	}
	// Sync keeps its own answer, which names the rebase as not its own.
	_, err = openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncBusy {
		t.Fatalf("Sync = %v; want its own sync-busy", err)
	}

	gittest.RunGit(t, git, cloneB, "rebase", "--abort")
	b = openBoard(t, cloneB)
	unlock, err := b.LockBoard(ctx)
	if err != nil {
		t.Fatalf("LockBoard after the abort = %v", err)
	}
	defer unlock()
	if _, err := b.AddNote(id, "written once the rebase was over"); err != nil {
		t.Fatal(err)
	}
}

// A board that is in no git repository, and one whose checkout has no rebase,
// cost a write two looks at the disk and no refusal.
func TestAWriteIsNotRefusedWithNoRebase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openBoard(t, dir)
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatalf("LockBoard outside a repository = %v", err)
	}
	unlock()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if unlock, err = openBoard(t, dir).LockBoard(context.Background()); err != nil {
		t.Fatalf("LockBoard in a repository at rest = %v", err)
	}
	unlock()
}

// A read says what it may be answering from, when nobody is at the board to
// put it right: a rebase that waits, a pull or a write that stopped half-way.
func TestAReadSaysWhatTheBoardWasLeftIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	notesOf := func(t *testing.T, clone string) string {
		t.Helper()
		a := openBoard(t, clone)
		if err := a.BeginRead(ctx); err != nil {
			t.Fatal(err)
		}
		if !a.ReadSteady() {
			t.Error("nothing moved: the read must be steady")
		}
		return strings.Join(a.TakeNotes(), "\n")
	}

	t.Run("a rebase that waits", func(t *testing.T) {
		t.Parallel()
		_, cloneB, _ := rebaseStoppedByHand(t)
		got := notesOf(t, cloneB)
		for _, want := range []string{"a git rebase or git am is in progress in ", "run furrow sync"} {
			if !strings.Contains(got, want) {
				t.Errorf("the note must carry %q: %s", want, got)
			}
		}
	})

	t.Run("a pull that stopped half-way", func(t *testing.T) {
		t.Parallel()
		_, _, cloneB, _, _ := halfPulled(t)
		got := notesOf(t, cloneB)
		for _, want := range []string{"a furrow sync stopped while git was writing upstream's files", "part upstream's", "The next furrow write puts the files back"} {
			if !strings.Contains(got, want) {
				t.Errorf("the note must carry %q: %s", want, got)
			}
		}
		// The writer that puts them back is at the board: the read says nothing
		// of a record that is being dealt with.
		held, err := dirlock.Acquire(ctx, filepath.Join(cloneB, DirName), 0)
		if err != nil {
			t.Fatal(err)
		}
		defer held.Release()
		if got := notesOf(t, cloneB); got != "" {
			t.Errorf("notes with a holder at the board = %q; want none", got)
		}
	})

	// The rebase went through and the sync was killed before it had looked at
	// the bodies: nothing is half written, and nothing is put back. The read
	// said "part upstream's … the next furrow write puts the files back"
	// (t-79qd). It tells the two apart by the branch, read without git: from
	// its own file, and from packed-refs.
	t.Run("a pull that rebased", func(t *testing.T) {
		t.Parallel()
		git, _, cloneB, _, _ := halfPulled(t)
		gittest.RunGit(t, git, cloneB, "reset", "-q", "--hard")
		gittest.RunGit(t, git, cloneB, "clean", "-fdq")
		gittest.RunGit(t, git, cloneB, "rebase", "-q", "@{u}")
		for _, refs := range []string{"loose", "packed"} {
			if refs == "packed" {
				gittest.RunGit(t, git, cloneB, "pack-refs", "--all")
				if _, err := os.Stat(filepath.Join(cloneB, ".git", "refs", "heads", "main")); err == nil {
					t.Fatal("refs/heads/main is still a file of its own after pack-refs")
				}
			}
			got := notesOf(t, cloneB)
			for _, want := range []string{"a furrow sync stopped after its pull had rebased", "no file is half written", "looks at those bodies first"} {
				if !strings.Contains(got, want) {
					t.Errorf("%s refs: the note must carry %q: %s", refs, want, got)
				}
			}
			for _, not := range []string{"part upstream's", "puts the files back"} {
				if strings.Contains(got, not) {
					t.Errorf("%s refs: the note says %q of a pull that rebased: %s", refs, not, got)
				}
			}
		}
		// What the note promises: the next write finds nothing to put back.
		b := openBoard(t, cloneB)
		unlock, err := b.LockBoard(ctx)
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		assertNoPullRecord(t, cloneB)
		if got := notesOf(t, cloneB); got != "" {
			t.Errorf("notes once the record is gone = %q; want none", got)
		}
	})

	t.Run("a write that stopped half-way", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
		if got := notesOf(t, dir); got != "" {
			t.Errorf("notes on a board at rest = %q; want none", got)
		}
		if err := ensureLocalDir(filepath.Join(dir, DirName)); err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, map[string]string{DirName + "/" + localDir + "/" + unfinishedWrite: "furrow unfinished write v1\n"})
		got := notesOf(t, dir)
		for _, want := range []string{"a furrow write to this board stopped before it finished", "half written", "The next furrow write puts its files back"} {
			if !strings.Contains(got, want) {
				t.Errorf("the note must carry %q: %s", want, got)
			}
		}
	})
}

// t-0b42's 6: a read waits for the pull that is rewriting the files, and
// knows afterwards that one began or ended while it read.
func TestAReadWaitsForAPullAndSeesOneThatWentBy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := filepath.Join(dir, DirName)

	// A pull is running: its sync holds the lock and has marked it.
	syncer := openBoard(t, dir)
	unlock, err := syncer.LockBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	over, err := syncer.markPulling()
	if err != nil {
		t.Fatal(err)
	}
	const pull = 150 * time.Millisecond
	began := time.Now()
	ended := make(chan struct{})
	go func(over, unlock func()) {
		time.Sleep(pull)
		over()
		unlock()
		close(ended)
	}(over, unlock)

	reader := openBoard(t, dir)
	if err := reader.BeginRead(ctx); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(began); waited < pull {
		t.Errorf("BeginRead came back after %s; want it to wait out the %s of the pull", waited, pull)
	}
	<-ended
	if !reader.ReadSteady() {
		t.Error("the pull was over before the read began: want it steady")
	}

	// A whole pull goes by under the read.
	syncer = openBoard(t, dir)
	if unlock, err = syncer.LockBoard(ctx); err != nil {
		t.Fatal(err)
	}
	if over, err = syncer.markPulling(); err != nil {
		t.Fatal(err)
	}
	if reader.ReadSteady() {
		t.Error("a pull began under the read: want it not steady")
	}
	over()
	unlock()
	if reader.ReadSteady() {
		t.Error("a pull went by under the read: want it not steady")
	}

	// A sync that died left its mark running. Nobody is at the lock, so a read
	// does not wait for it, and the next holder of the lock ends it.
	if _, err = syncer.markPulling(); err != nil {
		t.Fatal(err)
	}
	reader = openBoard(t, dir)
	began = time.Now()
	if err := reader.BeginRead(ctx); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(began); waited > time.Second {
		t.Errorf("BeginRead waited %s for a pull that nobody runs", waited)
	}
	if !reader.ReadSteady() {
		t.Error("nothing moved: want the read steady")
	}
	if unlock, err = openBoard(t, dir).LockBoard(ctx); err != nil {
		t.Fatal(err)
	}
	unlock()
	if mark := readPullMark(store); !strings.HasPrefix(mark, pullOver) {
		t.Errorf("mark = %q; want the next holder of the lock to have ended it", mark)
	}
	if reader.ReadSteady() {
		t.Error("the mark changed under the read: want it not steady")
	}
}

// A read that is interrupted while it waits says board-busy, and has read
// nothing.
func TestAReadThatCannotWaitOutAPullIsBoardBusy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	syncer := openBoard(t, dir)
	unlock, err := syncer.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := syncer.markPulling(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = openBoard(t, dir).BeginRead(ctx)
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable || !strings.Contains(fe.Msg, "read nothing") {
		t.Fatalf("BeginRead = %v; want board-busy, retryable", err)
	}
}

// A sync marks its pull while git rewrites the files, and the mark is over,
// with another stamp than before, once it is done: with or without anything
// of upstream's to pull.
func TestSyncMarksItsPullForReads(t *testing.T) {
	t.Parallel()
	_, _, cloneB, _, _ := tornClones(t)
	ctx := context.Background()
	store := filepath.Join(cloneB, DirName)
	// git runs this hook once it has begun to write: the mark must say so then.
	seen := filepath.ToSlash(filepath.Join(cloneB, ".git", "seen"))
	hook := "#!/bin/sh\ncat '" + filepath.ToSlash(filepath.Join(store, localDir, pullMark)) + "' >> '" + seen + "'\n"
	if err := os.WriteFile(filepath.Join(cloneB, ".git", "hooks", "post-checkout"), []byte(hook), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("Sync = %+v, %v", p, err)
	}
	during, err := os.ReadFile(seen) //nolint:gosec // the test's own file
	if err != nil || !strings.HasPrefix(string(during), pullRunning) {
		t.Fatalf("the mark while git wrote the files = %q, %v; want it running", during, err)
	}
	first := readPullMark(store)
	if !strings.HasPrefix(first, pullOver) {
		t.Fatalf("mark after the sync = %q; want it over", first)
	}
	// A read that began before this sync and ends after it has read across it.
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed {
		t.Fatalf("second Sync = %+v, %v", p, err)
	}
	if second := readPullMark(store); second == first || !strings.HasPrefix(second, pullOver) {
		t.Errorf("mark after a second sync = %q, after the first %q; want another stamp, over", second, first)
	}
}

// branchTip reads the branch and its commit as git has them, without git: in
// a checkout, in a linked worktree (whose branches are in the shared .git),
// and with the refs packed. A detached HEAD and a directory that is no
// checkout have no branch to read.
func TestBranchTipReadsWhatGitHas(t *testing.T) {
	t.Parallel()
	git, _, clone := setupClones(t)
	head := func(dir string) string {
		return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "HEAD"))
	}
	check := func(name, dir, wantBranch string) {
		t.Helper()
		branch, tip, ok := branchTip(dir)
		if !ok || branch != wantBranch || tip != head(dir) {
			t.Errorf("%s: branchTip = %q, %q, %v; want %q at %s", name, branch, tip, ok, wantBranch, head(dir))
		}
	}
	check("a checkout", clone, "main")

	linked := filepath.Join(t.TempDir(), "linked")
	gittest.RunGit(t, git, clone, "worktree", "add", "-q", "-b", "topic/side", linked)
	gittest.RunGit(t, git, linked, "commit", "-q", "--allow-empty", "-m", "on the side")
	check("a linked worktree", linked, "topic/side")
	check("the checkout beside it", clone, "main")

	gittest.RunGit(t, git, clone, "pack-refs", "--all")
	check("a linked worktree, refs packed", linked, "topic/side")
	check("a checkout, refs packed", clone, "main")

	gittest.RunGit(t, git, clone, "checkout", "-q", "--detach")
	if branch, tip, ok := branchTip(clone); ok {
		t.Errorf("a detached HEAD: branchTip = %q, %q, true; want no branch", branch, tip)
	}
	if branch, tip, ok := branchTip(t.TempDir()); ok {
		t.Errorf("no checkout: branchTip = %q, %q, true; want no branch", branch, tip)
	}
}
