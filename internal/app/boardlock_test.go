package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/dirlock"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// inFakeTime runs f in a synctest bubble and returns how long f took by the
// bubble's clock. That clock jumps ahead once every goroutine of f waits for a
// timer, so a wait for a held lock has its full length and takes no time. It
// stands still while f runs git, however slow the machine is, so the limit on a
// git that hangs never comes here (shortSyncWait).
//
// f runs on a goroutine of its own: it hands its results out in variables and
// leaves t.Fatal to the caller.
func inFakeTime(t *testing.T, f func()) (took time.Duration) {
	t.Helper()
	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		f()
		took = time.Since(start)
	})
	return took
}

// holdBoard takes the board lock the way another furrow process would: through
// a second open of the store directory.
func holdBoard(t *testing.T, a *App) *dirlock.Lock {
	t.Helper()
	l, err := dirlock.Acquire(context.Background(), a.Dir, 0)
	if err != nil {
		t.Fatalf("hold the board lock: %v", err)
	}
	t.Cleanup(l.Release)
	return l
}

// What a refused command read on stdin is kept once per text, out of git's
// sight, whether the wait ran out or was interrupted. Where it cannot be kept
// the message says so and names no file.
func TestLockBoardAfterStdinKeepsStdin(t *testing.T) {
	a := newFSApp(t)
	holdBoard(t, a)
	local := filepath.Join(a.Dir, localDir)
	interrupted, cancel := context.WithCancel(context.Background())
	cancel()
	refuse := func(ctx context.Context, stdin string) *core.Error {
		t.Helper()
		var err error
		inFakeTime(t, func() {
			_, err = a.LockBoardAfterStdin(ctx, []byte(stdin), func(path string) string { return "rerun < " + path })
		})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable || fe.Code != core.CodeInternal {
			t.Fatalf("LockBoardAfterStdin behind a holder = %+v, want retryable board-busy (exit 3)", err)
		}
		return fe
	}

	if fe := refuse(context.Background(), ""); len(fe.Candidates) != 0 || !strings.Contains(fe.Msg, "read and wrote nothing") {
		t.Errorf("with no stdin there is nothing to keep: %+v", fe)
	}
	for _, c := range []struct {
		ctx   context.Context
		stdin string
		files int
	}{
		{context.Background(), "one", 1},
		{context.Background(), "one", 1},
		{interrupted, "two", 2},
	} {
		fe := refuse(c.ctx, c.stdin)
		if len(fe.Candidates) != 1 || !strings.Contains(fe.Msg, "`"+fe.Candidates[0]+"`") {
			t.Fatalf("the re-run must be in the message and in candidates: %+v", fe)
		}
		path := strings.TrimPrefix(fe.Candidates[0], "rerun < ")
		if got, err := os.ReadFile(path); err != nil || string(got) != c.stdin {
			t.Errorf("%s holds %q (%v), want %q", path, got, err, c.stdin)
		}
		if kept, _ := filepath.Glob(filepath.Join(local, "stdin-*")); len(kept) != c.files {
			t.Errorf("after %q: %v, want %d file(s)", c.stdin, kept, c.files)
		}
	}
	if ignore, err := os.ReadFile(filepath.Join(local, ".gitignore")); err != nil || string(ignore) != localIgnore {
		t.Errorf("git must not see the kept files: .gitignore = %q, %v", ignore, err)
	}

	if err := os.RemoveAll(local); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, nil, 0o600); err != nil { // no directory can be made here
		t.Fatal(err)
	}
	if fe := refuse(context.Background(), "three"); len(fe.Candidates) != 0 || !strings.Contains(fe.Msg, "could not be kept") {
		t.Errorf("the message must say that stdin is lost: %+v", fe)
	}
}

func TestLockBoardIsBoardBusyBehindAnotherHolder(t *testing.T) {
	a := newFSApp(t)
	held := holdBoard(t, a)

	var err error
	if waited := inFakeTime(t, func() { _, err = a.LockBoard(context.Background()) }); waited != boardLockWait {
		t.Errorf("LockBoard behind a holder came back after %v, want %v", waited, boardLockWait)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable || fe.Code != core.CodeInternal {
		t.Fatalf("LockBoard behind a holder = %+v, want retryable board-busy (exit 3)", err)
	}
	if !strings.Contains(fe.Msg, a.Dir) || !strings.Contains(fe.Msg, "re-run") {
		t.Errorf("the message must name the board and the recovery: %q", fe.Msg)
	}

	held.Release()
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatalf("LockBoard once the holder let go: %v", err)
	}
	// It nests: the holder asking again gets a no-op release, and the lock
	// stays until the outer release.
	inner, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatalf("nested LockBoard: %v", err)
	}
	inner()
	if _, err := dirlock.Acquire(context.Background(), a.Dir, 0); err == nil {
		t.Fatal("the inner release dropped the lock the outer caller still holds")
	}
	unlock()
	l, err := dirlock.Acquire(context.Background(), a.Dir, 0)
	if err != nil {
		t.Fatalf("the outer release must drop the lock: %v", err)
	}
	l.Release()
}

// A store that is not a directory on disk has nothing to lock.
func TestLockBoardIsANoOpWithoutADirectory(t *testing.T) {
	a := newApp()
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

// The loss the lock exists for (t-fvk0): writers that each load, change and
// save the same task. Unlocked, the later Save undid the earlier one at exit
// 0; under the lock every paragraph, every replacement and every label lands.
func TestBoardLockSerializesWritersOfOneTask(t *testing.T) {
	a := newFSApp(t)
	const writers = 24
	rows := ""
	for i := range writers {
		rows += fmt.Sprintf("| row %02d | open |\n", i)
	}
	x, err := a.Add("x", AddOpts{Body: rows})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, writers)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			// One App per writer, as one process per command has.
			w, err := Open(a.Dir)
			if err != nil {
				errs <- err
				return
			}
			unlock, err := w.LockBoard(context.Background())
			if err != nil {
				errs <- err
				return
			}
			defer unlock()
			switch i % 3 {
			case 0:
				_, err = w.AddNote(x.ID, fmt.Sprintf("NOTE-%02d", i))
			case 1:
				_, err = edit(w, x.ID, SetOpts{AddLabels: []string{fmt.Sprintf("l%02d", i)}})
			case 2:
				_, _, err = w.ReplaceInBody(x.ID, []core.Replacement{{Old: fmt.Sprintf("row %02d | open", i), New: fmt.Sprintf("row %02d | shut", i)}}, nil)
			}
			if err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	got, body, err := openBoard(t, a.Dir).Get(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Labels) != writers/3 {
		t.Errorf("%d of %d labels survived: %v", len(got.Labels), writers/3, got.Labels)
	}
	for i := 0; i < writers; i += 3 {
		if !strings.Contains(body, fmt.Sprintf("NOTE-%02d", i)) {
			t.Errorf("NOTE-%02d is gone from the body", i)
		}
		if !strings.Contains(body, fmt.Sprintf("| row %02d | shut |\n", i+2)) {
			t.Errorf("the replacement in row %02d is gone from the body", i+2)
		}
	}
}

// Sync's local stages run under the lock: behind another holder it commits
// nothing and says board-busy, and the write it would have published is
// still on disk for the re-run.
func TestSyncIsBoardBusyBehindAnotherHolderAndCommitsNothing(t *testing.T) {
	_, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("unpublished", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	held := holdBoard(t, a)

	var p *SyncProgress
	var err error
	b := openBoard(t, cloneA)
	inFakeTime(t, func() { p, err = b.Sync(context.Background(), SyncOpts{}) })
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable {
		t.Fatalf("sync behind a holder = %v, want retryable board-busy", err)
	}
	if p.Committed || p.Pushed {
		t.Errorf("a refused sync must have committed and pushed nothing: %+v", p)
	}

	held.Release()
	p, err = openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Committed || !p.Pushed {
		t.Fatalf("the re-run must publish the write: %+v %v", p, err)
	}
}

// The push is outside the lock, so a sync can lose its turn after it committed:
// the push is refused, and another writer holds the board past the wait. The
// failure is the same board-busy, and must not say that nothing was written: the
// commit is in this checkout, and the re-run sends it.
func TestSyncIsBoardBusyAfterARefusedPushAndNamesItsCommit(t *testing.T) {
	for name, refuse := range map[string]string{
		"the push race":       "unset $(git rev-parse --local-env-vars); git -C '%s' push -q >&2",
		"a hook on the board": "exit 1 # %s",
	} {
		t.Run(name, func(t *testing.T) {
			git, clone, a, ids := openPushBoard(t, 1)
			other := filepath.ToSlash(filepath.Join(t.TempDir(), "other"))
			gittest.RunGit(t, git, clone, "clone", "-q", originOf(t, git, clone), other)
			gittest.RunGit(t, git, other, "-c", "user.name=o", "-c", "user.email=o@e", "commit", "-q", "--allow-empty", "-m", "from another clone")
			signals := filepath.ToSlash(t.TempDir())
			pushes := writePrePush(t, clone, "if [ $n = 1 ]; then : >'"+signals+"/pushing'; i=0; while [ ! -e '"+signals+"/held' ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done; "+
				fmt.Sprintf(refuse, other)+"\nfi\n")

			type hold struct {
				lock *dirlock.Lock
				err  error
			}
			holding := make(chan hold, 1)
			go func() {
				for range 600 {
					if _, err := os.Stat(signals + "/pushing"); err == nil {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				l, err := dirlock.Acquire(context.Background(), a.Dir, 0)
				if err == nil {
					err = os.WriteFile(signals+"/held", nil, 0o644)
				}
				holding <- hold{l, err}
			}()

			if err := label(a, ids[0], "the-callers-own"); err != nil {
				t.Fatal(err)
			}
			var p *SyncProgress
			var err error
			inFakeTime(t, func() { p, err = a.Sync(context.Background(), SyncOpts{}) })
			held := <-holding
			if held.err != nil {
				t.Fatal(held.err)
			}
			t.Cleanup(held.lock.Release)
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable || fe.Code != core.CodeInternal || !p.Committed || p.Pushed || pushes() != 1 {
				t.Fatalf("sync = %+v after %d pushes (progress %+v); want retryable board-busy (exit 3) after one, with a commit", err, pushes(), p)
			}
			if strings.Contains(fe.Msg, "nothing") {
				t.Errorf("the message denies the commit this sync made: %s", fe.Msg)
			}
			for _, want := range []string{a.Dir, "refused", "intact in this checkout", "re-run 'furrow sync' to send them"} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the message does not say %q: %s", want, fe.Msg)
				}
			}
			if ahead := gittest.RunGit(t, git, clone, "show", "@{u}..HEAD", "--", DirName+"/"+core.TaskPath(ids[0])); !strings.Contains(ahead, "the-callers-own") {
				t.Errorf("the write is not in an unpushed commit of this checkout:\n%s", ahead)
			}

			held.lock.Release()
			p, err = a.Sync(context.Background(), SyncOpts{})
			if err != nil || p.Committed || !p.Pushed {
				t.Fatalf("the re-run = %v (progress %+v); want it to send the commit already made", err, p)
			}
			if shard := onRemote(t, git, clone, core.TaskPath(ids[0])); !strings.Contains(shard, "the-callers-own") {
				t.Errorf("not on the remote:\n%s", shard)
			}
		})
	}
}
