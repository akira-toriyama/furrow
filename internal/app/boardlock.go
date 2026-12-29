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
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/dirlock"
)

// boardLockWait is how long a writer waits for the board lock before giving
// up with the retryable board-busy. A write holds the lock for milliseconds
// (measured with the board's autocommit on: 20 writers queued behind each
// other all finish within three seconds) and a sync for as long as its commit
// and rebase take, so half a minute is reached only behind a process that is
// stuck. The fetch lock (lockFetch) has the same wait, and is held for as long
// as a fetch takes. A var, so that a test whose holders run real git on a loaded
// machine can lengthen it.
var boardLockWait = 30 * time.Second

// LockBoard takes the board lock, waiting up to boardLockWait for another
// furrow process to finish, and returns the function that gives it up. The
// lock is dirlock's: advisory, on the store directory itself, and dropped by
// the operating system when this process exits, so a killed writer leaves
// nothing to clean up.
//
// The CLI takes it once, when a writing command opens the board, and holds it
// until the process ends; Sync takes it from its pre-flight until its pull
// has rebased, after its fetch, and lets go for the push. It nests: a holder that asks again
// gets a no-op release, so the outermost caller decides how long it is held.
//
// Holding it is also what makes a write of several files whole: the write an
// earlier holder left unfinished is undone before this one reads anything, and
// this holder's own are recorded (guardWrites). A pull that git ended half-way
// is undone likewise, and a holder other than Sync is refused while a rebase
// is in progress in the checkout (board-busy too: refuseMidRebase; the one a
// killed sync's pull left is sync-op-in-progress, which no wait ends:
// leftRebasing).
//
// Failure is board-busy (exit 3, retryable) and says that nothing was read or
// written, so a caller that can already have written uses lockBoard, and one
// that has read its stdin uses LockBoardAfterStdin. A store that is not a
// directory on disk (tests' memstore) takes no lock; a filesystem that cannot
// lock is a stderr note and an unserialized write, which is what every write
// was before the lock existed.
func (a *App) LockBoard(ctx context.Context) (unlock func(), err error) {
	return a.lockBoard(ctx, readWroteNothing)
}

// readWroteNothing is LockBoard's clause for a wait that runs out.
func readWroteNothing() string { return "this command read and wrote nothing — re-run it" }

// LockBoardAfterStdin is LockBoard for a command that has already read stdin,
// which "re-run it" cannot bring back: a heredoc or a pipe is gone once read
// (t-p7hk). A failed wait keeps stdin in a file (KeepStdin) and names the
// command that takes it from there, in the message and in candidates; rerun
// spells that command for a path. Waiting longer instead was rejected: any
// wait runs out behind a stuck process.
func (a *App) LockBoardAfterStdin(ctx context.Context, stdin []byte, rerun func(path string) string) (unlock func(), err error) {
	if len(stdin) == 0 {
		return a.LockBoard(ctx)
	}
	var candidates []string
	unlock, err = a.lockBoard(ctx, func() string {
		a.stdinKept = true
		path, kerr := a.KeepStdin(stdin)
		if kerr != nil {
			return fmt.Sprintf("this command wrote nothing, and what it read on stdin could not be kept (%v) — re-run it with the same stdin", kerr)
		}
		candidates = []string{rerun(path)}
		return fmt.Sprintf("this command wrote nothing, and what it read on stdin is kept in a file — re-run it as `%s`", candidates[0])
	})
	if fe := core.AsError(err); fe != nil {
		fe.Candidates = candidates
	}
	return unlock, err
}

// StdinKept reports whether a refusal at the board lock has already dealt with
// the stdin LockBoardAfterStdin was given: kept it and named the re-run that
// reads it, or said it could not. Its message has said so, whatever its kind.
func (a *App) StdinKept() bool { return a.stdinKept }

// KeepStdin writes data to a file in the store's local directory and returns
// its path. That directory is one the command can write whenever it could have
// written the board, a sandbox included, and git ignores it; $TMPDIR is shared
// by every session on the machine. The name is the content's hash, so two
// commands never write over each other's text and a retry that fails again
// adds no second copy. Nothing removes the file: furrow does not know
// when its text has landed.
//
// A store-to-be keeps nothing: a .local/ alone is what a removed board leaves
// (boardRemoved), so making it there would have every later command refuse the
// directory, or pass it over for the central board.
func (a *App) KeepStdin(data []byte) (string, error) {
	if storeToBe(a.Dir) {
		return "", fmt.Errorf("%s holds no board yet", a.Dir)
	}
	name := fmt.Sprintf("stdin-%.6x", sha256.Sum256(data))
	if err := writeLocal(a.Dir, name, data); err != nil {
		// Said in a clause of another refusal: the whole symlink-escape would
		// repeat the one it is part of.
		if fe := core.AsError(err); fe != nil && fe.Kind == core.KindSymlinkEscape {
			return "", fmt.Errorf("%s leads out of the board", fe.Subject)
		}
		return "", err
	}
	return filepath.Join(a.Dir, localDir, name), nil
}

// lockBoard is LockBoard for a caller that says itself what a failed wait
// leaves behind and what to run next: outcome returns that clause of the
// message, and is called only when the wait failed.
func (a *App) lockBoard(ctx context.Context, outcome func() string) (unlock func(), err error) {
	if a.Dir == "" {
		return func() {}, nil
	}
	if a.boardLock != nil {
		return func() {}, nil
	}
	waited := a.waitNote(fmt.Sprintf("the board's write lock, which another furrow process holds; the wait ends at %s", core.SpokenDuration(boardLockWait)))
	l, err := dirlock.Acquire(ctx, a.Dir, boardLockWait)
	waited()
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
				a.Dir, boardLockWait, outcome()),
		}
	case ctx.Err() != nil:
		return nil, &core.Error{
			Code:      core.CodeInternal,
			Kind:      core.KindBoardBusy,
			Retryable: true,
			Msg:       fmt.Sprintf("interrupted while waiting for the write lock on %s, so %s", a.Dir, outcome()),
		}
	default:
		a.note("the board's write lock is unavailable (%v) — this write is not serialized against other furrow processes on this machine", err)
		return func() {}, nil
	}
	a.boardLock = l
	unlock = func() {
		if a.boardLock == l {
			a.boardLock = nil
			a.unguardWrites()
		}
		l.Release()
	}
	// Before the first read: a write an earlier process left unfinished is
	// undone here, and this process's own are recorded from here on.
	if err := a.guardWrites(outcome); err != nil {
		unlock()
		return nil, err
	}
	// And a pull that git ended half-way, likewise (sync_unfinished.go).
	if err := a.settlePull(ctx, outcome); err != nil {
		unlock()
		return nil, err
	}
	// Nothing is written into a rebase that is not over (steady.go).
	if err := a.refuseMidRebase(outcome); err != nil {
		unlock()
		return nil, err
	}
	// Nor onto a board whose uncommitted changes are in the stash
	// (stranded.go).
	if err := a.refuseStranded(ctx, outcome); err != nil {
		unlock()
		return nil, err
	}
	a.settlePullMark()
	return unlock, nil
}

// lockFetch takes the fetch lock: the turn the syncs of one checkout take at
// `git fetch`, apart from the board lock, so a writer never waits for the
// network (syncRun.fetch). It is dirlock's too, on the store's local
// directory. busy is the clause of a board-busy for a wait that runs out.
//
// Where it cannot be had, the fetch goes on without it: two fetches at once
// cost a lock race that sync retries, and at most a push that had nothing to
// send. A local directory that leads out of the board is refused instead
// (symlink-escape), as every write of the sync after the fetch would be.
func (a *App) lockFetch(ctx context.Context, busy func() string) (unlock func(), err error) {
	if a.Dir == "" {
		return func() {}, nil
	}
	if err := ensureLocalDir(a.Dir); err != nil {
		if refusal := escapedLocal(err, busy); refusal != nil {
			return nil, refusal
		}
		return func() {}, nil
	}
	dir := filepath.Join(a.Dir, localDir)
	waited := a.waitNote(fmt.Sprintf("another furrow sync in this checkout to finish its fetch; the wait ends at %s", core.SpokenDuration(boardLockWait)))
	l, err := dirlock.Acquire(ctx, dir, boardLockWait)
	waited()
	switch {
	case err == nil:
		return l.Release, nil
	case errors.Is(err, dirlock.ErrTimeout):
		return nil, &core.Error{
			Code:      core.CodeInternal,
			Kind:      core.KindBoardBusy,
			Retryable: true,
			Msg: fmt.Sprintf("another furrow sync in this checkout has been fetching for more than %s, so %s. "+
				"If this persists that sync is stuck in its fetch (`pgrep -fl furrow`)", boardLockWait, busy()),
		}
	case ctx.Err() != nil:
		return nil, &core.Error{
			Code:      core.CodeInternal,
			Kind:      core.KindBoardBusy,
			Retryable: true,
			Msg:       fmt.Sprintf("interrupted while waiting for another furrow sync in this checkout to fetch, so %s", busy()),
		}
	default:
		return func() {}, nil
	}
}
