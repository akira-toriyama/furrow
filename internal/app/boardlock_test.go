package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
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
