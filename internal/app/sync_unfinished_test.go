package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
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
	// At a later second than the task's last stamp: a note within that second
	// leaves the shard as it was, and upstream would have written the body alone.
	a = boardAt(t, cloneA, time.Now().Add(time.Hour))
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
	for _, want := range []string{"Permission denied", "back as this checkout had", DirName + "/tasks/" + noted + ".json", "re-run `furrow sync`"} {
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
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != " M "+DirName+"/tasks/"+noted+".json\n" {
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
	ends := r.UpstreamRebaseEnds(ctx, "@{u}")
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
		for _, want := range []string{"an earlier furrow sync stopped", "could not be put back", "nothing this checkout wrote is lost",
			"Removing " + pullRecordPath(filepath.Join(cloneB, DirName)) + " gives up"} {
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
// ends with every file back, and no write goes through meanwhile. It goes once
// the branch has moved on: the pull, or somebody, finished.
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
	// A write now would go with the `git rebase --abort` that ends it. This
	// rebase has no ends to know it by, so it is anybody's
	// (TestTheRebaseAKilledSyncLeftIsNamedWithItsWayOut has the pull's own).
	_, err := openBoard(t, cloneB).LockBoard(ctx)
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable ||
		!strings.Contains(fe.Msg, "a git rebase or git am is in progress") || !strings.Contains(fe.Msg, "run furrow sync") {
		t.Fatalf("LockBoard = %v; want the write refused while a rebase is there", err)
	}
	// Sync is not refused there: its pre-flight has its own answer.
	if _, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err == nil || strings.Contains(err.Error(), "run furrow sync") {
		t.Fatalf("Sync = %v; want its own answer to a rebase in progress", err)
	}
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("the record must wait for the rebase to end: %v", err)
	}

	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "rebase", "-q", "@{u}")
	b := openBoard(t, cloneB)
	unlock, err := b.LockBoard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	assertNoPullRecord(t, cloneB)
	if notes := b.TakeNotes(); len(notes) != 0 {
		t.Errorf("notes = %q; want none for a pull that went through", notes)
	}
}

// killedMidRebase leaves clone B as a sync leaves it when it is killed while
// git stands on a conflict of its pull's rebase: the record of the pull, and
// that rebase in progress. The two clones wrote one shard in fields that
// merge, so a sync that pulls again goes through.
func killedMidRebase(t *testing.T) (git, cloneB string) {
	t.Helper()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	ctx := context.Background()
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-qm", "what a sync commits")
	gittest.RunGit(t, git, cloneB, "fetch", "-q")
	r, err := gitrepo.Open(ctx, cloneB)
	if err != nil {
		t.Fatal(err)
	}
	ends := r.UpstreamRebaseEnds(ctx, "@{u}")
	if err := writePullRecord(filepath.Join(cloneB, DirName), gitrepo.PullStart{Branch: "main", Head: ends.Tip, Onto: ends.Onto}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The rebase as sync runs it, under its rule (keepGitOffShards).
	rule, err := r.NoLineMerge(ctx, ends.Onto, shardGlobs(DirName)...)
	if err != nil {
		t.Fatal(err)
	}
	defer rule.Close()
	if err := r.RebaseUpstream(ctx, ends.Onto, rule); err == nil || len(r.ConflictedPaths(ctx)) == 0 {
		t.Fatalf("the rebase must stop on its conflict: %v", err)
	}
	return git, cloneB
}

// A sync killed while its rebase stood on a conflict left that rebase in
// progress. Every write then said "run furrow sync — it clears a rebase that
// died", and that sync said "a rebase this sync did not start … re-running
// typically succeeds", retryable, and did nothing: two answers that sent their
// reader round for as long as it believed them (t-79qd). Both now know the
// rebase by the pull's record, say that no re-run ends it, and name the one
// command that does.
func TestTheRebaseAKilledSyncLeftIsNamedWithItsWayOut(t *testing.T) {
	t.Parallel()
	git, cloneB := killedMidRebase(t)
	ctx := context.Background()
	record := pullRecordPath(filepath.Join(cloneB, DirName))
	top := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "--show-toplevel"))
	abort := "`git -C " + core.ShellQuote(top) + " rebase --abort`"
	refused := func(t *testing.T, err error, outcome string) {
		t.Helper()
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindSyncOpInProgress || fe.Retryable || fe.Code != core.CodeValidation {
			t.Fatalf("got %+v; want sync-op-in-progress, exit 2, not retryable", err)
		}
		for _, want := range []string{"an earlier furrow sync stopped in the middle of its pull", outcome, "First run " + abort + ", which no furrow command does"} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("the message must carry %q: %s", want, fe.Msg)
			}
		}
	}

	// A read names the same command: the sync it would otherwise send its
	// reader to ends no rebase that is midway.
	reader := openBoard(t, cloneB)
	if err := reader.BeginRead(ctx); err != nil {
		t.Fatal(err)
	}
	readTop, _ := rebaseIn(filepath.Join(cloneB, DirName))
	notes := strings.Join(reader.TakeNotes(), "\n")
	for _, want := range []string{"a furrow sync stopped in the middle of its pull", "`git -C " + core.ShellQuote(readTop) + " rebase --abort` ends it", "Then run furrow sync"} {
		if !strings.Contains(notes, want) {
			t.Errorf("the read's note must carry %q: %s", want, notes)
		}
	}

	b := openBoard(t, cloneB)
	b.sleep = func(time.Duration) {}
	p, err := b.Sync(ctx, SyncOpts{})
	refused(t, err, "nothing was committed, pulled or pushed")
	if p.Committed || p.Pulled || p.Pushed || p.Conflict {
		t.Errorf("progress = %+v; want nothing done", p)
	}
	_, err = openBoard(t, cloneB).LockBoard(ctx)
	refused(t, err, "this command read and wrote nothing")
	// Neither ended it: somebody may have resolved in it since.
	if _, rebasing := rebaseIn(filepath.Join(cloneB, DirName)); !rebasing {
		t.Fatal("the rebase is gone; want it left as it stopped")
	}
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("the record must wait for the rebase to end: %v", err)
	}

	// The way out both name.
	gittest.RunGit(t, git, cloneB, "rebase", "--abort")
	p, err = openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	if err != nil || !p.Pushed || len(p.MergedShards) != 1 {
		t.Fatalf("Sync after the abort = %+v, %v; want the pull made again, merged and pushed", p, err)
	}
	assertNoPullRecord(t, cloneB)
}

// A rebase with other ends than the record's is not that pull's, whatever
// left the record: sync and a write answer it as they answer any rebase they
// did not start, which may be over within the second.
func TestARebaseThatIsNotTheRecordedPullsIsStillWaitedFor(t *testing.T) {
	t.Parallel()
	_, cloneB := killedMidRebase(t)
	ctx := context.Background()
	dir := filepath.Join(cloneB, DirName)
	start, at, found, err := readPullRecord(dir)
	if !found || err != nil {
		t.Fatalf("readPullRecord = %v, %v", found, err)
	}
	start.Head = start.Onto
	if err := writePullRecord(dir, start, at); err != nil {
		t.Fatal(err)
	}

	reader := openBoard(t, cloneB)
	if err := reader.BeginRead(ctx); err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(reader.TakeNotes(), "\n"); !strings.Contains(notes, "a git rebase or git am is in progress in ") ||
		strings.Contains(notes, "rebase --abort") {
		t.Errorf("the read's note = %q; want the one for a rebase that is anybody's", notes)
	}

	b := openBoard(t, cloneB)
	b.sleep = func(time.Duration) {}
	p, err := b.Sync(ctx, SyncOpts{})
	assertRebaseBusy(t, p, err)
	_, err = openBoard(t, cloneB).LockBoard(ctx)
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable {
		t.Fatalf("LockBoard = %v; want board-busy, retryable", err)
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
	if err := ensureLocalDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pullRecordPath(dir), []byte("furrow unfinished pull v3\nhead abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := openBoard(t, cloneB).LockBoard(context.Background())
	if fe := core.AsError(err); fe == nil || !strings.Contains(fe.Msg, "not a record this furrow can read") {
		t.Fatalf("LockBoard = %v; want the write refused over the record", err)
	}
}

// strandableNotes is TestSyncReportsStrandedAutostashOnCleanRebase's setup: B
// holds an uncommitted edit of a tracked file that upstream changed on the same
// line, so git cannot put its autostash back after the rebase. B has a board
// change to sync besides.
func strandableNotes(t *testing.T) (git, cloneB string) {
	t.Helper()
	git, cloneA, cloneB := setupClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")
	writeFiles(t, cloneA, map[string]string{"notes.md": "from A\n"})
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-am", "A edits notes")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	writeFiles(t, cloneB, map[string]string{"notes.md": "from B\n"})
	if _, err := openBoard(t, cloneB).Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	return git, cloneB
}

// git's rebase exits 0 when it could neither put its autostash back nor store
// it, and says so on stderr alone: the uncommitted edit was then in a commit
// nothing named, and the sync went on to push. Sync stores what it took down
// before the pull, and stops as it does for an autostash git stored itself.
func TestSyncStoresTheUncommittedChangesGitCouldNeitherPutBackNorStore(t *testing.T) {
	t.Parallel()
	git, cloneB := strandableNotes(t)
	// git's own `stash store` is refused, and the next one is not.
	once := filepath.Join(cloneB, ".git", "refused-once")
	hook := "#!/bin/sh\n[ \"$1\" = prepared ] || exit 0\n" +
		"if grep -q ' refs/stash$' && [ ! -f '" + filepath.ToSlash(once) + "' ]; then : > '" + filepath.ToSlash(once) + "'; exit 1; fi\n"
	if err := os.WriteFile(filepath.Join(cloneB, ".git", "hooks", "reference-transaction"), []byte(hook), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if _, serr := os.Stat(once); serr != nil {
		t.Fatalf("the hook did not refuse git's stash store, so this test tested nothing: %v", serr)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncStashStranded || !p.Pulled || p.Pushed {
		t.Fatalf("Sync = %+v, %v; want sync-stash-stranded, pulled and not pushed", p, err)
	}
	if len(p.PendingStash) != 1 || !slices.Contains(p.PendingStash[0].Paths, "notes.md") {
		t.Fatalf("pending_stash = %+v; want the one entry, holding notes.md", p.PendingStash)
	}
	if got := gittest.RunGit(t, git, cloneB, "show", "stash@{0}:notes.md"); got != "from B\n" {
		t.Errorf("the stash holds %q for notes.md; want this checkout's edit", got)
	}
	assertNoPullRecord(t, cloneB)
}

// With the stash out of reach for sync too, the answer names the commit that
// holds the changes, and nothing is pushed.
func TestSyncNamesTheCommitOfUncommittedChangesNothingCouldStore(t *testing.T) {
	t.Parallel()
	git, cloneB := strandableNotes(t)
	// refs/stash is made in .git/refs; the branch and the remote's are below it.
	unwritable(t, filepath.Join(cloneB, ".git", "refs"))

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || p.Pushed {
		t.Fatalf("Sync = %+v, %v; want git-failed, and nothing pushed", p, err)
	}
	m := regexp.MustCompile("stash apply ([0-9a-f]{40})`").FindStringSubmatch(fe.Msg)
	if m == nil {
		t.Fatalf("the message must give the command that puts the changes back: %s", fe.Msg)
	}
	if got := gittest.RunGit(t, git, cloneB, "show", m[1]+":notes.md"); got != "from B\n" {
		t.Errorf("commit %s holds %q for notes.md; want this checkout's edit", m[1], got)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" {
		t.Fatalf("stash list = %q; the stash was to be out of reach, so this test tested nothing", out)
	}
}

// A dirty file that came back is not stored a second time: the edit upstream
// left alone is in the working tree, and so is the one git merged with
// upstream's.
func TestSyncStoresNothingWhenTheUncommittedChangesCameBack(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "one\ntwo\nthree\n")
	seedTrackedFile(t, git, cloneA, cloneB, "alone.md", "base\n")
	writeFiles(t, cloneA, map[string]string{"notes.md": "one from A\ntwo\nthree\n"})
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-am", "A edits notes")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	writeFiles(t, cloneB, map[string]string{"notes.md": "one\ntwo\nthree from B\n", "alone.md": "from B\n"})
	if _, err := openBoard(t, cloneB).Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || len(p.PendingStash) != 0 {
		t.Fatalf("Sync = %+v, %v; want it complete, with nothing in the stash", p, err)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" {
		t.Errorf("stash list = %q; want nothing stored", out)
	}
	if got := readFile(t, cloneB, "notes.md"); got != "one from A\ntwo\nthree from B\n" {
		t.Errorf("notes.md = %q; want both edits", got)
	}
	if got := readFile(t, cloneB, "alone.md"); got != "from B\n" {
		t.Errorf("alone.md = %q; want this checkout's edit", got)
	}
}

// plantLocks makes hook, a hook of cloneB's git, take the locks named, once:
// the first time it runs while the pull is recorded and, with pulled given,
// while that file of the working tree holds the note upstream wrote. It
// returns the flag file that says it did.
func plantLocks(t *testing.T, cloneB, hook, pulled string, locks ...string) (taken string) {
	t.Helper()
	gitDir := filepath.ToSlash(filepath.Join(cloneB, ".git"))
	taken = gitDir + "/taken"
	script := "#!/bin/sh\n[ -f '" + filepath.ToSlash(pullRecordPath(filepath.Join(cloneB, DirName))) + "' ] || exit 0\n"
	if pulled != "" {
		script += "grep -q 'a note from A' '" + filepath.ToSlash(filepath.Join(cloneB, pulled)) + "' || exit 0\n"
	}
	script += "[ -f '" + taken + "' ] && exit 0\n: > '" + taken + "'\n"
	for _, l := range locks {
		script += ": > '" + gitDir + "/" + l + "'\n"
	}
	if err := os.WriteFile(filepath.Join(cloneB, ".git", "hooks", hook), []byte(script), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	return taken
}

// A co-writer's lock on HEAD stops the rebase's checkout after it has written
// every file and the index: git says "could not detach HEAD", and sync takes
// the lost lock for the race it is and tries again. Each try puts the files
// back, so the sync that never gets the lock leaves nothing of upstream's for
// the next one to commit.
func TestSyncWhoseRebaseLosesTheLockOnHEADPutsItsFilesBack(t *testing.T) {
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
			git, cloneA, cloneB, _, other := tornClones(t)
			ctx := context.Background()
			if _, err := openBoard(t, cloneB).Done(other); err != nil {
				t.Fatal(err)
			}
			taken := plantLocks(t, cloneB, "pre-rebase", "", "HEAD.lock")
			lock := filepath.Join(cloneB, ".git", "HEAD.lock")

			b := openBoard(t, cloneB)
			b.sleep = func(time.Duration) {
				if tc.released {
					_ = os.Remove(lock)
				}
			}
			p, err := b.Sync(ctx, SyncOpts{})
			if _, serr := os.Stat(taken); serr != nil {
				t.Fatalf("the hook never took the lock: %v", serr)
			}
			if tc.released {
				if err != nil || !p.Complete {
					t.Fatalf("Sync = %+v, %v; want a whole sync", p, err)
				}
			} else {
				if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncLockStale || p.Pulled || p.Pushed {
					t.Fatalf("Sync = %+v, %v; want sync-lock-stale", p, err)
				}
				if !strings.Contains(err.Error(), "back as this checkout had") {
					t.Errorf("the message must say that the files are back: %v", err)
				}
				if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
					t.Errorf("git status = %q; want nothing of upstream's left in the index or the working tree", out)
				}
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
				if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed || p.Committed {
					t.Fatalf("the next sync = %+v, %v; want it to push, with nothing new to commit", p, err)
				}
			}
			assertNoPullRecord(t, cloneB)
			if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
				t.Fatal(err)
			}
			if got := laneOf(t, cloneA, other); got != "done" {
				t.Errorf("lane = %q upstream; want the done to have been published", got)
			}
		})
	}
}

// The same, with the co-writer holding the index too: the try that lost the
// lock cannot put its files back either. The next try does before it reads
// anything, and when it cannot, the sync stops there and the next furrow write
// puts them back.
func TestSyncPutsBackAtItsNextTryWhatItCouldNotAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		pullOnly bool
		released bool
	}{
		{name: "the locks are let go", released: true},
		{name: "the locks stay"},
		{name: "pull-only, the locks stay", pullOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, noted, other := tornClones(t)
			ctx := context.Background()
			if tc.pullOnly {
				// The shard upstream wrote too: the pull holds it in a commit,
				// and git has nothing to stash before its checkout.
				other = noted
			}
			if _, err := openBoard(t, cloneB).Done(other); err != nil {
				t.Fatal(err)
			}
			// The rebase's checkout has written upstream's files and, just now,
			// the index; HEAD is next. (git writes the index at other moments
			// too, when it has only refreshed it.)
			taken := plantLocks(t, cloneB, "post-index-change", DirName+"/bodies/"+noted+".md", "HEAD.lock", "index.lock")
			unlock := func() {
				_ = os.Remove(filepath.Join(cloneB, ".git", "HEAD.lock"))
				_ = os.Remove(filepath.Join(cloneB, ".git", "index.lock"))
			}

			b := openBoard(t, cloneB)
			b.sleep = func(time.Duration) {
				if tc.released {
					unlock()
				}
			}
			p, err := b.Sync(ctx, SyncOpts{PullOnly: tc.pullOnly})
			if _, serr := os.Stat(taken); serr != nil {
				t.Fatalf("the hook never took the locks: %v", serr)
			}
			if tc.released {
				if err != nil || !p.Complete {
					t.Fatalf("Sync = %+v, %v; want a whole sync", p, err)
				}
				if notes := strings.Join(b.TakeNotes(), "\n"); !strings.Contains(notes, "this sync's try before stopped") {
					t.Errorf("notes = %q; want one about the files the next try put back", notes)
				}
			} else {
				fe := core.AsError(err)
				if fe == nil || p.Pulled || p.Pushed {
					t.Fatalf("Sync = %+v, %v; want it stopped", p, err)
				}
				for _, want := range []string{"could not be put back", "index.lock", "nothing this checkout wrote is lost"} {
					if !strings.Contains(fe.Msg, want) {
						t.Errorf("the message must carry %q: %s", want, fe.Msg)
					}
				}
				if _, err := os.Stat(pullRecordPath(filepath.Join(cloneB, DirName))); err != nil {
					t.Fatalf("the record must stay while the pull is not put back: %v", err)
				}
				unlock()
				if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed {
					t.Fatalf("the next sync = %+v, %v; want it to push", p, err)
				}
				if out := gittest.RunGit(t, git, cloneB, "log", "--format=%s", "-3"); strings.Contains(out, "furrow sync --pull-only") {
					t.Errorf("log = %q; want no commit that a pull-only sync only held", out)
				}
			}
			assertNoPullRecord(t, cloneB)
			if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
				t.Fatal(err)
			}
			if got := laneOf(t, cloneA, other); got != "done" {
				t.Errorf("lane = %q upstream; want the done to have been published", got)
			}
		})
	}
}

// git stores its autostash when it cannot put it back, and the uncommitted
// writes were then in the stash alone: the board every later command read had
// lost them until somebody ran `git stash pop`, and a write to one of those
// files in between met that pop as a conflict. Whoever puts the pull back
// puts them back too, from the pull's own snapshot, and drops the entry git
// stored, which is a second copy from then on: it stayed, named as a copy to
// drop by hand, and the next sync named it as changes to pop back.
func TestTheNextWriterPutsBackWhatGitHadStoredInTheStash(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, noted, other := tornClones(t)
	ctx := context.Background()
	// A --pull-only sync commits nothing of a shard upstream left alone, so
	// git stashes this one before its checkout.
	if _, err := openBoard(t, cloneB).Done(other); err != nil {
		t.Fatal(err)
	}
	taken := plantLocks(t, cloneB, "post-index-change", DirName+"/bodies/"+noted+".md", "HEAD.lock", "index.lock")
	b := openBoard(t, cloneB)
	b.sleep = func(time.Duration) {}
	p, err := b.Sync(ctx, SyncOpts{PullOnly: true})
	if _, serr := os.Stat(taken); serr != nil {
		t.Fatalf("the hook never took the locks: %v", serr)
	}
	if fe := core.AsError(err); fe == nil || p.Pulled || !strings.Contains(fe.Msg, "could not be put back") {
		t.Fatalf("Sync = %+v, %v; want it stopped with its files not put back", p, err)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); !strings.Contains(out, gitrepo.AutostashSubject) {
		t.Fatalf("git stash list = %q; want the autostash git could not put back", out)
	}
	if got := laneOf(t, cloneB, other); got == "done" {
		t.Fatal("the working tree must be without the done, which git took into its stash")
	}
	_ = os.Remove(filepath.Join(cloneB, ".git", "HEAD.lock"))
	_ = os.Remove(filepath.Join(cloneB, ".git", "index.lock"))

	// The next writer, as the CLI runs one: the board lock, then the write.
	w := openBoard(t, cloneB)
	unlock, err := w.LockBoard(ctx)
	if err != nil {
		t.Fatalf("the next writer's lock: %v", err)
	}
	two := 2
	_, _, _, err = w.Set(other, SetOpts{Effort: &two})
	unlock()
	if err != nil {
		t.Fatalf("the next write: %v", err)
	}
	notes := strings.Join(w.TakeNotes(), "\n")
	if want := "; the stash entry that held the same changes is dropped (commit "; !strings.Contains(notes, want) {
		t.Errorf("the note must carry %q: %s", want, notes)
	}
	for _, not := range []string{"stash@{", "stash drop", "stash pop"} {
		if strings.Contains(notes, not) {
			t.Errorf("the note says %q of an entry that is gone: %s", not, notes)
		}
	}
	assertNoPullRecord(t, cloneB)
	if got := laneOf(t, cloneB, other); got != "done" {
		t.Fatalf("lane = %q after the next write; want the done this checkout held uncommitted", got)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" {
		t.Errorf("git stash list = %q; want the entry git stored gone", out)
	}
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed || len(p.PendingStash) != 0 {
		t.Fatalf("the next sync = %+v, %v; want it to push, with nothing in the stash to name", p, err)
	}
	if _, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := laneOf(t, cloneA, other); got != "done" {
		t.Errorf("lane = %q upstream; want the done to have been published", got)
	}
}

// inTheWayClones is two clones where A has pushed the files notes and other,
// and a whole tree under notes.d/, none of which B has pulled, and B has what
// inTheWay names where they would go, untracked. With linked, B's notes.d is a
// link to a directory outside the clone, and the paths under notes.d/ are files
// there. It returns where B's files are, by the name inTheWay has for each.
func inTheWayClones(t *testing.T, inTheWay map[string]string, linked bool) (git, cloneB string, at map[string]string) {
	t.Helper()
	git, cloneA, cloneB := setupClones(t)
	writeFiles(t, cloneA, map[string]string{"notes": "A's\n", "other": "A's\n"})
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "read-tree", "--prefix=notes.d/", "HEAD")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "prose")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	if linked {
		if err := os.Symlink(t.TempDir(), filepath.Join(cloneB, "notes.d")); err != nil {
			t.Skipf("needs a symbolic link: %v", err)
		}
	}
	at = map[string]string{}
	for path := range inTheWay {
		at[path] = filepath.Join(cloneB, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(at[path]), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, cloneB, inTheWay)
	return git, cloneB, at
}

// whatStandsInTheWay are the files of this checkout's own that a pull's undo
// took for git's and removed, each where upstream adds a file (t-w2zk).
var whatStandsInTheWay = map[string]map[string]string{
	"an empty file":               {"notes": ""},
	"upstream's own text":         {"notes": "A's\n"},
	"the beginning of upstream's": {"notes": "A"},
	"a text of its own":           {"notes": "B's\n"},
	"a file beyond a link":        {"notes.d/.furrow/meta.json": "", "notes.d/notes": "A"},
}

// refusingHook makes clone's git refuse every rebase before it begins, and
// first copy the record of the pull, which is there while the rebase runs, to
// the file it returns.
func refusingHook(t *testing.T, clone string) (record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a hook git runs")
	}
	record = filepath.Join(t.TempDir(), "record")
	script := "#!/bin/sh\ncp '" + pullRecordPath(filepath.Join(clone, DirName)) + "' '" + record + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", "pre-rebase"), []byte(script), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	return record
}

// A rebase git refuses before it begins has written no file. Sync still undid
// "its pull", and took an untracked file where upstream adds one for a write of
// git's whenever it was empty or began as upstream's does: the file was removed,
// one beyond a link in another directory, and the message said that git had
// begun to write upstream's files and that this one was back as the checkout
// had it (t-w2zk; t-79qd had covered the one case of git naming the file).
func TestSyncLeavesWhatStandsInTheWayWhenGitRefusesToBegin(t *testing.T) {
	t.Parallel()
	for name, inTheWay := range whatStandsInTheWay {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, cloneB, at := inTheWayClones(t, inTheWay, strings.Contains(name, "link"))
			refusingHook(t, cloneB)

			p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || p.Pulled || !strings.Contains(fe.Msg, "pre-rebase hook refused") {
				t.Fatalf("Sync = %+v, %v; want git-failed over the hook", p, err)
			}
			for _, not := range []string{"git had begun to write", "back as this checkout had", "neither side", "notes"} {
				if strings.Contains(fe.Msg, not) {
					t.Errorf("the message says %q of a pull that wrote no file: %s", not, fe.Msg)
				}
			}
			for path, want := range inTheWay {
				if got, err := os.ReadFile(at[path]); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v; want it as it was, %q", path, got, err, want)
				}
			}
			assertNoPullRecord(t, cloneB)
		})
	}
}

// The same for a sync that is killed in the middle of its pull, before git has
// written a file: the next writer undoes that pull from its record, with no
// word of git's to go by, and the record is what says which files were there.
// The state is made by a sync whose rebase is refused, with its record put back
// as it was while git ran.
func TestTheNextWriterLeavesWhatStoodInTheWayOfAKilledPull(t *testing.T) {
	t.Parallel()
	for name, inTheWay := range whatStandsInTheWay {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, cloneB, at := inTheWayClones(t, inTheWay, strings.Contains(name, "link"))
			record := refusingHook(t, cloneB)
			if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err == nil {
				t.Fatal("Sync = nil; want the rebase refused")
			}
			left, err := os.ReadFile(record)
			if err != nil {
				t.Fatalf("the hook saw no record of the pull: %v", err)
			}
			if listed := strings.Contains(string(left), "\nin-the-way \"notes\"\n"); listed == strings.Contains(name, "link") {
				t.Errorf("the record lists notes: %v; want every path that held a file, and none beyond a link:\n%s", listed, left)
			}
			if err := os.WriteFile(pullRecordPath(filepath.Join(cloneB, DirName)), left, 0o600); err != nil {
				t.Fatal(err)
			}
			status := gittest.RunGit(t, git, cloneB, "status", "--porcelain")

			b := openBoard(t, cloneB)
			unlock, err := b.LockBoard(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			unlock()
			if notes := b.TakeNotes(); len(notes) != 0 {
				t.Errorf("notes = %q; want none: git wrote nothing, and nothing was put back", notes)
			}
			assertNoPullRecord(t, cloneB)
			for path, want := range inTheWay {
				if got, err := os.ReadFile(at[path]); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v; want it as it was, %q", path, got, err, want)
				}
			}
			if got := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); got != status {
				t.Errorf("git status = %q; want it as the killed sync left it, %q", got, status)
			}
		})
	}
}

// A record with no list of what stood in the way (v1, of a build of the v12
// branch before its release) cannot tell this checkout's file from one git
// wrote. Every file where upstream adds one then stays, and the note names it:
// the rest of the pull is put back as before.
func TestAPullRecordWithNoListKeepsEveryFileWhereUpstreamAddsOne(t *testing.T) {
	t.Parallel()
	git, _, cloneB, other, added := halfPulled(t)
	path := pullRecordPath(filepath.Join(cloneB, DirName))
	record, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v1 := strings.Replace(string(record), pullRecordHeader, pullRecordV1, 1)
	if v1 == string(record) || strings.Contains(v1, "in-the-way") {
		t.Fatalf("not a record of the older shape:\n%s", v1)
	}
	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}

	b := openBoard(t, cloneB)
	unlock, err := b.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	body, shard := DirName+"/bodies/"+added+".md", DirName+"/tasks/"+added+".json"
	notes := strings.Join(b.TakeNotes(), "\n")
	for _, want := range []string{"back as this checkout had", DirName + "/tasks/" + other + ".json", "are left as they are (" + body + ", " + shard + ")"} {
		if !strings.Contains(notes, want) {
			t.Errorf("the note must carry %q: %s", want, notes)
		}
	}
	assertNoPullRecord(t, cloneB)
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "?? "+body+"\n?? "+shard+"\n" {
		t.Errorf("git status = %q; want the files of upstream's new task left where they are, and the rest put back", out)
	}
	if got := laneOf(t, cloneB, other); got != "done" {
		t.Errorf("lane = %q; want the done this checkout committed", got)
	}
	// A pull with nothing new to bring takes no list either, and says so.
	writeFiles(t, cloneB, map[string]string{DirName + "/tasks/" + other + ".json": "dirty\n"})
	r, _ := gitrepo.Open(context.Background(), cloneB)
	s := &syncRun{a: b, ctx: context.Background(), r: r, branch: "main"}
	if start, err := s.beginPull(gitrepo.RebaseEnds{Tip: "HEAD", Onto: "HEAD"}); err != nil || start == nil || !start.Unlisted {
		t.Errorf("beginPull = %+v, %v; want a pull with no list", start, err)
	}
}

// The record carries its list through any path git can name, and one whose
// list cannot be read is not read at all: a line skipped is a file removed.
func TestThePullRecordKeepsItsListOfPaths(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := gitrepo.PullStart{Branch: "main", Head: "1111", Onto: "2222", Snapshot: "3333",
		InTheWay: []string{"my notes.md", "a\nb", `"quoted"`, "日本語.md", " in-the-way x"}}
	if err := writePullRecord(dir, start, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _, found, err := readPullRecord(dir)
	if err != nil || !found || !reflect.DeepEqual(got, start) {
		t.Fatalf("readPullRecord = %+v, %v, %v; want what was written, %+v", got, found, err, start)
	}
	if err := os.WriteFile(pullRecordPath(dir), []byte(pullRecordHeader+"branch main\nhead 1111\nonto 2222\nin-the-way notes.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := readPullRecord(dir); !found || err == nil || !strings.Contains(err.Error(), "not a record this furrow can read") {
		t.Errorf("readPullRecord of a list it cannot read = %v, %v; want it refused", found, err)
	}
	if err := os.WriteFile(pullRecordPath(dir), []byte(pullRecordV1+"branch main\nhead 1111\nonto 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _, _, err := readPullRecord(dir); err != nil || !got.Unlisted || got.InTheWay != nil {
		t.Errorf("readPullRecord of the older shape = %+v, %v; want it read as a pull with no list", got, err)
	}
}

// A body committed with CRLF line ends, on either side of a pull, in a clone
// under core.autocrlf, where git ends the pull half-way with upstream's text in
// the file. The file is told from an edit by its blob, and git has two answers.
// The one that asks the index leaves the CRLF alone where HEAD's blob has it
// and converts it where HEAD's does not, whatever upstream's blob has: where the
// two differ, that is not the blob git wrote the file from. The one that does
// not ask (`git hash-object`) always converts it, and where upstream's has CRLF
// names a blob no commit holds: with LF at HEAD, only the file taken as it is
// names upstream's. The body was then kept as somebody's, with upstream's
// text in it, and the note this checkout had not committed was in the stash
// alone. The next plain sync listed the body as committed, and published it
// without the note.
func TestSyncPutsBackABodyCommittedWithCRLFInACloneThatConvertsLineEnds(t *testing.T) {
	t.Parallel()
	crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	lf := func(text string) string { return text }
	const written = "# one\n\na paragraph\n"
	for _, c := range []struct {
		name           string
		head, upstream func(string) string // the line ends of each side's blob
		want           string              // the body published; "" where git's merge repeats its lines
	}{
		{"CRLF, and CRLF upstream", crlf, crlf, crlf(written + "\nfrom a\n\nfrom c\n")},
		{"CRLF, and LF upstream", crlf, lf, ""},
		{"LF, and CRLF upstream", lf, crlf, ""},
		{"LF, and LF upstream", lf, lf, written + "\nfrom a\n\nfrom c\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, _ := setupClones(t)
			ctx := context.Background()
			gittest.RunGit(t, git, cloneA, "config", "core.autocrlf", "false")
			task, err := openBoard(t, cloneA).Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			path := DirName + "/bodies/" + task.ID + ".md"
			writeFiles(t, cloneA, map[string]string{path: c.head(written)})
			syncBodies(t, cloneA, task.ID)
			cloneC := cloneOf(t, git, cloneA, "-c", "core.autocrlf=true")
			// Each at a later second than the task's last stamp, so that the shards
			// differ and git has one to write after the body.
			note := func(clone, text string, after time.Duration) {
				t.Helper()
				a := boardAt(t, clone, time.Now().Add(after))
				if _, err := a.AddNote(task.ID, text); err != nil {
					t.Fatal(err)
				}
				a.JournalTouchedBodies(ctx)
			}
			note(cloneA, "from a", time.Hour)
			writeFiles(t, cloneA, map[string]string{path: c.upstream(written + "\nfrom a\n")})
			syncBodies(t, cloneA, task.ID)
			note(cloneC, "from c", 2*time.Hour)
			held := crlf(written + "\nfrom c\n") // whichever the blob has
			if got := bodyOf(t, cloneC, task.ID); got != held {
				t.Fatalf("body before the pull = %q; want %q", got, held)
			}

			restore := unwritable(t, filepath.Join(cloneC, DirName, "tasks"))
			p, err := openBoard(t, cloneC).Sync(ctx, SyncOpts{PullOnly: true})
			restore()
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || p.Pulled {
				t.Fatalf("Sync --pull-only = %+v, %v; want git-failed", p, err)
			}
			if strings.Contains(fe.Msg, "neither side is known to have written") || !strings.Contains(fe.Msg, "back as this checkout had it") {
				t.Errorf("the message must say that the body is back, and not that somebody wrote it: %s", fe.Msg)
			}
			if got := bodyOf(t, cloneC, task.ID); got != held {
				t.Errorf("body after the pull that stopped = %q; want it as this checkout held it, %q", got, held)
			}
			assertNoPullRecord(t, cloneC)

			if p, _ := syncBodies(t, cloneC); !p.Pushed || !slices.Contains(p.CommittedBodies, task.ID) {
				t.Fatalf("plain sync = %+v; want the body published", p)
			}
			syncBodies(t, cloneA)
			got := bodyOf(t, cloneA, task.ID)
			if c.want != "" && got != c.want {
				t.Errorf("body in the other clone = %q; want both notes, %q", got, c.want)
			}
			if !strings.Contains(got, "from a") || !strings.Contains(got, "from c") {
				t.Errorf("body in the other clone = %q; want both notes", got)
			}
		})
	}
}

// This checkout has rewritten a CRLF body with LF, in a clone that converts line
// ends as it commits, and upstream has the same text with CRLF. Converted,
// upstream's file is what this checkout held, and only the index says that git
// does not convert it. Under core.autocrlf=input the body stayed as the pull had
// written it, and the message said that nothing here was changed. Under
// core.autocrlf=true git writes the body back with CRLF, the index's answer
// called it not back, and every command that writes stopped after it (t-rxzd).
func TestSyncPutsBackABodyRewrittenWithLFThatUpstreamHasWithCRLF(t *testing.T) {
	t.Parallel()
	const held = "# one\n\nnew text\n"
	for _, c := range []struct{ autocrlf, back string }{
		{"input", held},
		{"true", strings.ReplaceAll(held, "\n", "\r\n")},
	} {
		t.Run(c.autocrlf, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			gittest.RunGit(t, git, cloneA, "config", "core.autocrlf", "false")
			gittest.RunGit(t, git, cloneB, "config", "core.autocrlf", c.autocrlf)
			id := mustAdd(t, openBoard(t, cloneA), "one", AddOpts{}).ID
			other := mustAdd(t, openBoard(t, cloneA), "two", AddOpts{}).ID
			path := DirName + "/bodies/" + id + ".md"
			writeFiles(t, cloneA, map[string]string{path: "# one\r\n\r\nold text\r\n"})
			syncBodies(t, cloneA, id)
			syncBodies(t, cloneB)

			// The shard of the other task is what git cannot write after the body.
			two := 2
			if _, err := edit(openBoard(t, cloneA), other, SetOpts{Value: &two}); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, cloneA, map[string]string{path: "# one\r\n\r\nnew text\r\n"})
			syncBodies(t, cloneA, id)
			writeFiles(t, cloneB, map[string]string{path: held})

			restore := unwritable(t, filepath.Join(cloneB, DirName, "tasks"))
			p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
			restore()
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || p.Pulled {
				t.Fatalf("Sync --pull-only = %+v, %v; want git-failed", p, err)
			}
			if !strings.Contains(fe.Msg, "back as this checkout had it ("+path+")") {
				t.Errorf("the message must name the body as put back: %s", fe.Msg)
			}
			if got := bodyOf(t, cloneB, id); got != c.back {
				t.Errorf("body after the pull that stopped = %q; want %q", got, c.back)
			}
			assertNoPullRecord(t, cloneB)
			if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || !p.Pulled {
				t.Errorf("the next sync = %+v, %v; want it to pull", p, err)
			}
		})
	}
}

// Upstream adds a body with CRLF line ends, and git ends the pull half-way in a
// clone under core.autocrlf: no index entry says that its CRLF is left alone,
// so the file was nobody's, and stayed. The next plain sync then committed
// upstream's body as a new one of this checkout's own.
func TestSyncTakesAwayABodyWithCRLFUpstreamAddedInACloneThatConvertsLineEnds(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	gittest.RunGit(t, git, cloneA, "config", "core.autocrlf", "false")
	if _, err := openBoard(t, cloneA).Add("one", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	cloneC := cloneOf(t, git, cloneA, "-c", "core.autocrlf=true")
	added, err := openBoard(t, cloneA).Add("two", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	const windows = "# two\r\n\r\nwindows paragraph\r\n"
	path := DirName + "/bodies/" + added.ID + ".md"
	writeFiles(t, cloneA, map[string]string{path: windows})
	syncBodies(t, cloneA, added.ID)

	// git writes the body, and cannot create the shard after it.
	restore := unwritable(t, filepath.Join(cloneC, DirName, "tasks"))
	p, err := openBoard(t, cloneC).Sync(context.Background(), SyncOpts{})
	restore()
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || p.Pulled {
		t.Fatalf("Sync = %+v, %v; want git-failed", p, err)
	}
	if !strings.Contains(fe.Msg, "back as this checkout had it ("+path+")") {
		t.Errorf("the message must name the body as undone, and not say that somebody wrote it: %s", fe.Msg)
	}
	if out := gittest.RunGit(t, git, cloneC, "status", "--porcelain", "-uall"); out != "" {
		t.Errorf("git status = %q; want nothing of upstream's left in the working tree", out)
	}
	assertNoPullRecord(t, cloneC)

	if p, _ := syncBodies(t, cloneC); !p.Pulled || p.Committed || len(p.CommittedBodies) != 0 {
		t.Errorf("the next sync = %+v; want it to pull, with nothing of its own to commit", p)
	}
	if got := bodyOf(t, cloneC, added.ID); got != windows {
		t.Errorf("body after the next sync = %q; want upstream's, %q", got, windows)
	}
}
