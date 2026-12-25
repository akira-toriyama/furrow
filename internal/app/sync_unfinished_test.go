package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// tornClones is two clones of one board with two tasks: A has pushed a note on
// noted (its body and its shard), and B, which has not pulled that, holds a
// write of its own on other. B's next pull writes both of A's files.
func tornClones(t *testing.T) (git, cloneA, cloneB, noted, other string) {
	t.Helper()
	git, cloneA, cloneB = setupClones(t)
	a := openBoard(t, cloneA)
	ctx := context.Background()
	var ids []string
	for _, title := range []string{"noted upstream", "written here"} {
		tk, err := a.Add(title, AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.AddNote(tk.ID, "the first note"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}
	a.JournalTouchedBodies(ctx)
	if _, err := a.Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	a = openBoard(t, cloneA)
	if _, err := a.AddNote(ids[0], "a note from A"); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(ctx)
	if p, err := a.Sync(ctx, SyncOpts{}); err != nil || !p.Pushed {
		t.Fatalf("A's sync = %+v, %v", p, err)
	}
	return git, cloneA, cloneB, ids[0], ids[1]
}

// unwritable makes a directory one that git cannot replace a file in, until
// the test ends or the returned function is called.
func unwritable(t *testing.T, dir string) (restore func()) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that cannot be written")
	}
	if err := os.Chmod(dir, 0o555); err != nil { //nolint:gosec // a directory needs its x bit
		t.Fatal(err)
	}
	restore = func() { _ = os.Chmod(dir, 0o755) } //nolint:gosec // as git made it
	t.Cleanup(restore)
	return restore
}

func laneOf(t *testing.T, dir, id string) string {
	t.Helper()
	tk, _, err := openBoard(t, dir).Get(id)
	if err != nil {
		t.Fatalf("the board must be readable: %v", err)
	}
	return tk.Lane
}

func assertNoPullRecord(t *testing.T, clone string) {
	t.Helper()
	if _, err := os.Stat(pullRecordPath(filepath.Join(clone, DirName))); err == nil {
		t.Error("the record of the pull is still there")
	}
}

// A rebase whose first checkout fails part-way leaves upstream's files in the
// working tree, and no rebase in progress. The next sync committed them as
// this checkout's change: the `done` it had just committed was undone, and
// that was pushed, at exit 0 (t-v565, from t-wxr2). The sync that sees git
// fail puts the files back.
func TestSyncPutsBackWhatItsRebaseLeftHalfWritten(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, noted, other := tornClones(t)
	ctx := context.Background()
	if _, err := openBoard(t, cloneB).Done(other); err != nil {
		t.Fatal(err)
	}
	// git writes upstream's shard, and cannot replace the body beside it.
	restore := unwritable(t, filepath.Join(cloneB, DirName, "bodies"))

	p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !p.Committed || p.Pulled || p.Pushed {
		t.Fatalf("Sync = %+v, %v; want git-failed after the commit", p, err)
	}
	for _, want := range []string{"Permission denied", "back as this checkout had", DirName + "/tasks/" + noted + ".json", "re-run furrow sync"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q: %s", want, fe.Msg)
		}
	}
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
		t.Errorf("git status = %q; want nothing of upstream's left in the working tree", out)
	}
	assertNoPullRecord(t, cloneB)
	if got := laneOf(t, cloneB, other); got != "done" {
		t.Errorf("lane = %q after the failed sync; want the done this checkout wrote", got)
	}

	restore()
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pulled || !p.Pushed || p.Committed {
		t.Fatalf("the next sync = %+v, %v; want it to pull and push, with nothing new to commit", p, err)
	}
	assertNoPullRecord(t, cloneB)
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, clone := range []string{cloneA, cloneB} {
		if got := laneOf(t, clone, other); got != "done" {
			t.Errorf("lane = %q in %s; want the done to have been published", got, clone)
		}
		if body := readFile(t, clone, DirName+"/bodies/"+noted+".md"); !strings.Contains(body, "a note from A") {
			t.Errorf("the body in %s lacks upstream's note: %q", clone, body)
		}
	}
}

// --pull-only holds no commit of its own afterwards, so what its rebase left
// took the uncommitted write out of the working tree altogether. The write on
// a shard upstream changed too is back, uncommitted, and the next pull merges
// the two.
func TestSyncPullOnlyPutsBackWhatItsRebaseLeftHalfWritten(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, noted, _ := tornClones(t)
	ctx := context.Background()
	// The shard A's note touched, written here too, in another field.
	if _, err := openBoard(t, cloneB).Done(noted); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"))
	restore := unwritable(t, filepath.Join(cloneB, DirName, "bodies"))

	p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{PullOnly: true})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindGitFailed || p.Pulled {
		t.Fatalf("Sync = %+v, %v; want git-failed", p, err)
	}
	assertNoPullRecord(t, cloneB)
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")); got != head {
		t.Errorf("HEAD = %s, want %s: the commit that held the write is taken back", got, head)
	}
	if got := laneOf(t, cloneB, noted); got != "done" {
		t.Errorf("lane = %q after the failed sync; want the uncommitted done", got)
	}
	if out := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")); out != "M  "+DirName+"/tasks/"+noted+".json" {
		t.Errorf("git status = %q; want the one shard this checkout wrote, and nothing of upstream's", out)
	}

	restore()
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{PullOnly: true}); err != nil || !p.Pulled {
		t.Fatalf("the next pull-only sync = %+v, %v; want it to pull", p, err)
	}
	if got := laneOf(t, cloneB, noted); got != "done" {
		t.Errorf("lane = %q after the pull; want the done merged with upstream's note", got)
	}
	if _, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := laneOf(t, cloneA, noted); got != "done" {
		t.Errorf("lane = %q upstream; want the done to have been published", got)
	}
}

// halfPulled leaves cloneB as a sync does that could not put its files back, or
// was killed before it could: every file of upstream's written, a new task's
// among them, the index and HEAD as they were, and the record of the pull.
func halfPulled(t *testing.T) (git, cloneA, cloneB, other, added string) {
	t.Helper()
	git, cloneA, cloneB, _, other = tornClones(t)
	ctx := context.Background()
	a := openBoard(t, cloneA)
	tk, err := a.Add("added upstream", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Done(other); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-qm", "what a sync commits")
	gittest.RunGit(t, git, cloneB, "fetch", "-q")
	r, err := gitrepo.Open(ctx, cloneB)
	if err != nil {
		t.Fatal(err)
	}
	ends := r.UpstreamRebaseEnds(ctx)
	if err := writePullRecord(filepath.Join(cloneB, DirName), gitrepo.PullStart{Branch: "main", Head: ends.Tip, Onto: ends.Onto}, time.Now()); err != nil {
		t.Fatal(err)
	}
	index := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "write-tree"))
	gittest.RunGit(t, git, cloneB, "read-tree", "-m", "-u", ends.Tip, ends.Onto)
	gittest.RunGit(t, git, cloneB, "read-tree", index)
	if got := laneOf(t, cloneB, other); got == "done" {
		t.Fatal("the working tree must hold upstream's shard, in which the task is open")
	}
	return git, cloneA, cloneB, other, tk.ID
}

// A pull that nobody put back is put back by the next writer, the moment it
// holds the board lock: it must not compute its write from upstream's half of
// the board, and a sync must not commit that half.
func TestTheNextWriterPutsBackAPullLeftHalfWritten(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, other, added := halfPulled(t)
	ctx := context.Background()

	b := openBoard(t, cloneB)
	unlock, err := b.LockBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	notes := strings.Join(b.TakeNotes(), "\n")
	for _, want := range []string{"an earlier furrow sync stopped", "back as this checkout had them", DirName + "/tasks/" + other + ".json", DirName + "/tasks/" + added + ".json"} {
		if !strings.Contains(notes, want) {
			t.Errorf("the note must carry %q: %s", want, notes)
		}
	}
	assertNoPullRecord(t, cloneB)
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
		t.Errorf("git status = %q; want nothing of upstream's left, its new task's shard included", out)
	}
	if got := laneOf(t, cloneB, other); got != "done" {
		t.Errorf("lane = %q; want the done this checkout committed", got)
	}

	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed || p.Committed {
		t.Fatalf("Sync = %+v, %v; want it to push, with nothing new to commit", p, err)
	}
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := laneOf(t, cloneA, other); got != "done" {
		t.Errorf("lane = %q upstream; want the done to have been published", got)
	}
}

// Sync is such a writer: run on the half-pulled board, it commits nothing of
// upstream's, and publishes what this checkout wrote.
func TestSyncAfterAPullLeftHalfWrittenPublishesThisCheckoutsWrites(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, other, _ := halfPulled(t)
	ctx := context.Background()
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed || p.Committed {
		t.Fatalf("Sync = %+v, %v; want it to push, with nothing new to commit", p, err)
	}
	assertNoPullRecord(t, cloneB)
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, clone := range []string{cloneA, cloneB} {
		if got := laneOf(t, clone, other); got != "done" {
			t.Errorf("lane = %q in %s; want the done to have been published", got, clone)
		}
	}
}

// While the files cannot be put back, no write goes through: the lock is
// refused with the reason, the record stays, and the writer after the cause
// is gone puts them back.
func TestAWriterThatCannotPutAPullBackRefuses(t *testing.T) {
	t.Parallel()
	git, _, cloneB, other, _ := halfPulled(t)
	ctx := context.Background()
	restore := unwritable(t, filepath.Join(cloneB, DirName, "tasks"))

	for _, run := range []func(a *App) error{
		func(a *App) error { _, err := a.LockBoard(ctx); return err },
		func(a *App) error { _, err := a.Sync(ctx, SyncOpts{}); return err },
	} {
		err := run(openBoard(t, cloneB))
		fe := core.AsError(err)
		if fe == nil || fe.Code != core.CodeInternal {
			t.Fatalf("err = %v; want the write refused, exit 3", err)
		}
		for _, want := range []string{"an earlier furrow sync stopped", "could not be put back", "nothing this checkout wrote is lost"} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("the message must carry %q: %s", want, fe.Msg)
			}
		}
		if _, err := os.Stat(pullRecordPath(filepath.Join(cloneB, DirName))); err != nil {
			t.Fatalf("the record must stay while the pull is not put back: %v", err)
		}
	}
	if out := gittest.RunGit(t, git, cloneB, "log", "--oneline", "@{u}..HEAD"); strings.Count(out, "\n") != 1 {
		t.Errorf("unpushed commits = %q; want the one this checkout had, and none of upstream's half", out)
	}

	restore()
	unlock, err := openBoard(t, cloneB).LockBoard(ctx)
	if err != nil {
		t.Fatalf("LockBoard once the directory can be written = %v", err)
	}
	unlock()
	assertNoPullRecord(t, cloneB)
	if got := laneOf(t, cloneB, other); got != "done" {
		t.Errorf("lane = %q; want the done this checkout committed", got)
	}
}

// The record waits while a rebase is in progress, which `git rebase --abort`
// ends with every file back, and goes once the branch has moved on: the pull,
// or somebody, finished.
func TestThePullRecordWaitsForARebaseAndGoesWithAMovedBranch(t *testing.T) {
	t.Parallel()
	git, _, cloneB, _, _ := halfPulled(t)
	ctx := context.Background()
	record := pullRecordPath(filepath.Join(cloneB, DirName))
	gittest.RunGit(t, git, cloneB, "reset", "-q", "--hard")
	gittest.RunGit(t, git, cloneB, "clean", "-fdq") // upstream's new task, which the index never named

	state := filepath.Join(cloneB, ".git", "rebase-merge")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, cloneB, map[string]string{".git/rebase-merge/git-rebase-todo": "pick 1\n"})
	b := openBoard(t, cloneB)
	unlock, err := b.LockBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("the record must wait for the rebase to end: %v", err)
	}

	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "rebase", "-q", "@{u}")
	b = openBoard(t, cloneB)
	if unlock, err = b.LockBoard(ctx); err != nil {
		t.Fatal(err)
	}
	unlock()
	assertNoPullRecord(t, cloneB)
	if notes := b.TakeNotes(); len(notes) != 0 {
		t.Errorf("notes = %q; want none for a pull that went through", notes)
	}
}

// A sync that pulls leaves no record, and neither does one whose rebase it
// aborted over a conflict.
func TestSyncLeavesNoPullRecordBehind(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, noted, other := tornClones(t)
	ctx := context.Background()
	if _, err := openBoard(t, cloneB).Done(other); err != nil {
		t.Fatal(err)
	}
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("Sync = %+v, %v", p, err)
	}
	assertNoPullRecord(t, cloneB)

	// Both sides set one field differently: a conflict no field-wise merge settles.
	two, four := 2, 4
	if _, _, _, err := openBoard(t, cloneA).Set(noted, SetOpts{Effort: &two}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := openBoard(t, cloneB).Set(noted, SetOpts{Effort: &four}); err != nil {
		t.Fatal(err)
	}
	p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("Sync = %+v, %v; want sync-conflict", p, err)
	}
	assertNoPullRecord(t, cloneB)
}

// A record this furrow cannot read is not guessed at.
func TestAPullRecordOfAnotherFurrowRefusesTheWrite(t *testing.T) {
	t.Parallel()
	_, _, cloneB := setupClones(t)
	dir := filepath.Join(cloneB, DirName)
	if err := ensureLocalDir(filepath.Join(dir, localDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pullRecordPath(dir), []byte("furrow unfinished pull v2\nhead abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := openBoard(t, cloneB).LockBoard(context.Background())
	if fe := core.AsError(err); fe == nil || !strings.Contains(fe.Msg, "not a record this furrow can read") {
		t.Fatalf("LockBoard = %v; want the write refused over the record", err)
	}
}
