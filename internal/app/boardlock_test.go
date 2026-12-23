package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// shortBoardLockWait makes a held lock fail fast. Not for a parallel test: the
// wait is a package var (serial tests finish before the parallel ones resume).
func shortBoardLockWait(t *testing.T) {
	t.Helper()
	saved := BoardLockWait
	BoardLockWait = 30 * time.Millisecond
	t.Cleanup(func() { BoardLockWait = saved })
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

func TestLockBoardIsBoardBusyBehindAnotherHolder(t *testing.T) {
	shortBoardLockWait(t)
	a := newFSApp(t)
	held := holdBoard(t, a)

	_, err := a.LockBoard(context.Background())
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
// 0; under the lock every paragraph and every label lands.
func TestBoardLockSerializesWritersOfOneTask(t *testing.T) {
	a := newFSApp(t)
	x, err := a.Add("x", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	const writers = 24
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
			if i%2 == 0 {
				_, err = w.AddNote(x.ID, fmt.Sprintf("NOTE-%02d", i))
			} else {
				_, err = edit(w, x.ID, SetOpts{AddLabels: []string{fmt.Sprintf("l%02d", i)}})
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
	if len(got.Labels) != writers/2 {
		t.Errorf("%d of %d labels survived: %v", len(got.Labels), writers/2, got.Labels)
	}
	for i := 0; i < writers; i += 2 {
		if !strings.Contains(body, fmt.Sprintf("NOTE-%02d", i)) {
			t.Errorf("NOTE-%02d is gone from the body", i)
		}
	}
}

// Sync's local stages run under the lock: behind another holder it commits
// nothing and says board-busy, and the write it would have published is
// still on disk for the re-run.
func TestSyncIsBoardBusyBehindAnotherHolderAndCommitsNothing(t *testing.T) {
	shortBoardLockWait(t)
	_, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("unpublished", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	held := holdBoard(t, a)

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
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
	shortBoardLockWait(t)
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
			p, err := a.Sync(context.Background(), SyncOpts{})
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
