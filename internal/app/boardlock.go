// The board lock: one exclusive, per-board lock that serializes this
// machine's furrow writers. Every write is "read the shards and bodies,
// change them, write them back"; two processes doing that at once each wrote
// from its own stale read, and the later Save silently undid the earlier one
// at exit 0 (measured 2026-12-14: 20 concurrent `note`s on one task kept 2-8
// paragraphs). Holding the lock from before the first read until after the
// last write — the autocommit and the body journal included — makes those
// writes take turns instead.

package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
)

// BoardLockWait is how long a writer waits for the board lock before giving
// up with the retryable board-busy. A write holds the lock for milliseconds
// (measured with the board's autocommit on: 20 writers queued behind each
// other all finish within three seconds) and a sync for as long as its fetch
// takes, so half a minute is reached only behind a process that is stuck or
// a network that is. A var so tests can shorten it.
var BoardLockWait = 30 * time.Second

// LockBoard takes the board lock, waiting up to BoardLockWait for another
// furrow process to finish, and returns the function that gives it up. The
// lock is dirlock's: advisory, on the store directory itself, and dropped by
// the operating system when this process exits, so a killed writer leaves
// nothing to clean up.
//
// The CLI takes it once, when a writing command opens the board, and holds it
// until the process ends; Sync takes it from its pre-flight until its pull
// has rebased, and lets go for the push. It nests: a holder that asks again
// gets a no-op release, so the outermost caller decides how long it is held.
//
// Failure is board-busy (exit 3, retryable) and says that nothing was read or
// written, so a caller that can already have written uses lockBoard. A store
// that is not a directory on disk (tests' memstore) takes no lock; a filesystem
// that cannot lock is a stderr note and an unserialized write, which is what
// every write was before the lock existed.
func (a *App) LockBoard(ctx context.Context) (unlock func(), err error) {
	return a.lockBoard(ctx, "this command read and wrote nothing — re-run it")
}

// lockBoard is LockBoard for a caller that says itself what a failed wait
// leaves behind and what to run next: outcome is that clause of the message.
func (a *App) lockBoard(ctx context.Context, outcome string) (unlock func(), err error) {
	if a.Dir == "" {
		return func() {}, nil
	}
	if a.boardLock != nil {
		return func() {}, nil
	}
	l, err := dirlock.Acquire(ctx, a.Dir, BoardLockWait)
	switch {
	case err == nil:
	case errors.Is(err, dirlock.ErrTimeout):
		return nil, &core.Error{
			Code:      core.CodeInternal,
			Kind:      core.KindBoardBusy,
			Retryable: true,
			Msg: fmt.Sprintf("another furrow process held the write lock on %s for more than %s, so %s. "+
				"Writes to one board take turns and each takes milliseconds; "+
				"if this persists a furrow process is stuck (`pgrep -fl furrow`), and the lock goes with that process",
				a.Dir, BoardLockWait, outcome),
		}
	case ctx.Err() != nil:
		return nil, &core.Error{
			Code:      core.CodeInternal,
			Kind:      core.KindBoardBusy,
			Retryable: true,
			Msg:       fmt.Sprintf("interrupted while waiting for the write lock on %s, so %s", a.Dir, outcome),
		}
	default:
		a.note("the board's write lock is unavailable (%v) — this write is not serialized against other furrow processes on this machine", err)
		return func() {}, nil
	}
	a.boardLock = l
	return func() {
		if a.boardLock == l {
			a.boardLock = nil
		}
		l.Release()
	}, nil
}
