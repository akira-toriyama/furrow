// The checkout while git rewrites it: what a read and a write do about a
// rebase that is not over.
//
// git checks files out by removing and writing them, one after the other, and
// a rebase that stops on a conflict leaves its markers in a shard until it is
// settled. A read takes no lock, so one that ran while a sync pulled met a
// task that was not there, a shard that was "not valid JSON — repair that
// file", or a listing some rows short at exit 0 (48 of 800 `show`, 40 of 800
// `ls`, t-0b42). And a write made while a rebase waited (one resolved by hand,
// or left by a sync that was killed) went with the `git rebase --abort` that
// ended it (t-7hj5).
//
// Three things here:
//   - the pull mark, which a sync keeps while git may be rewriting the files,
//     and changes when it is done;
//   - a read (BeginRead, ReadSteady): it waits for a pull that is running,
//     and tells afterwards whether one began or ended while it read. The CLI
//     then runs the command again. A record that a dead process left, or a
//     rebase that waits, is one line on stderr: nothing puts those right
//     before the next write;
//   - a write (refuseMidRebase): none is made into a rebase.
//
// The mark is furrow's own, and not git's state directory, because a sync
// rewrites files outside its rebase too (the files it puts back after one
// that git ended half-way), and because nothing of git's changes once per
// pull, which is what tells a read that a whole pull went by.

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// pullMark is the mark's name under localDir. Its text is pullRunning and a
// stamp while git may be rewriting the checkout's files, and pullOver and the
// same stamp from then on: a read that finds other text at its end than at
// its start has read across a pull.
const (
	pullMark    = "pulling"
	pullRunning = "pulling "
	pullOver    = "pulled "
)

func pullMarkPath(dir string) string { return filepath.Join(dir, localDir, pullMark) }

// readPullMark is the mark's text, "" for none. A mark that cannot be read is
// none: a read then goes on as every read did before there was one.
func readPullMark(dir string) string {
	data, err := os.ReadFile(pullMarkPath(dir)) // #nosec G304 -- a fixed name inside the store directory
	if err != nil {
		return ""
	}
	return string(data)
}

// markPulling says, to the reads of this checkout, that git may be rewriting
// its files from now until over is called. The caller holds the board lock,
// which is how a read tells a pull that is running from one that died.
func (a *App) markPulling() (over func(), err error) {
	stamp := fmt.Sprintf("%d %d\n", time.Now().UnixNano(), os.Getpid())
	write := func(state string) error {
		if err := ensureLocalDir(filepath.Join(a.Dir, localDir)); err != nil {
			return err
		}
		return fsstore.WriteFileAtomic(pullMarkPath(a.Dir), []byte(state+stamp))
	}
	if err := write(pullRunning); err != nil {
		return nil, err
	}
	return func() {
		if err := write(pullOver); err != nil {
			a.note("could not mark this checkout's pull as over (%v): the next furrow write does, and a read meanwhile is not held up", err)
		}
	}, nil
}

// settlePullMark ends a mark that a process left running when it died. The
// caller holds the board lock, so no pull is.
func (a *App) settlePullMark() {
	if a.Dir == "" || !strings.HasPrefix(readPullMark(a.Dir), pullRunning) {
		return
	}
	if over, err := a.markPulling(); err == nil {
		over()
	}
}

// boardLockHeld reports whether a furrow process holds the board lock now. A
// lock that cannot be asked about is not held: the caller then reads on.
func boardLockHeld(dir string) bool {
	held, err := dirlock.Held(dir)
	return err == nil && held
}

// rebaseIn reports, without running git, whether a rebase or a `git am` is in
// progress in the checkout that holds dir, and that checkout's top. git keeps
// either's state in a directory from before it touches a file until after its
// last one (gitrepo's rebase_leftover.go). A repository it cannot find its way
// in (GIT_DIR, a .git it cannot read) has none: the callers then do what they
// did before they asked.
func rebaseIn(dir string) (top string, rebasing bool) {
	top, found := nearestGitDir(dir)
	if !found {
		return "", false
	}
	gitdir, _, found := gitDirs(top)
	if !found {
		return top, false
	}
	for _, state := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(gitdir, state)); err == nil {
			return top, true
		}
	}
	return top, false
}

// midRebase is the answer to a write while a rebase is in progress in top. It
// is board-busy and retryable, like a write that waited for the lock in vain:
// nothing was written, and the same command goes through once the rebase is
// over. whose opens the message for a rebase furrow knows more about; outcome
// is lockBoard's.
func midRebase(top, whose, outcome string) *core.Error {
	if whose == "" {
		whose = "a git rebase or git am is in progress"
	}
	return &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindBoardBusy,
		Retryable: true,
		Msg: fmt.Sprintf("%s in %s: `git rebase --abort`, which ends one, resets every file and would take what is written "+
			"now with it, so %s. Another writer's rebase is over within a second. If this one stays, run furrow sync — it clears "+
			"a rebase that died, and says how to end any other", whose, top, outcome),
	}
}

// refuseMidRebase refuses a write while a rebase is in progress in the board's
// checkout. Sync is not refused: its pre-flight waits for one, clears one that
// died, and has its own answer for the rest. outcome is lockBoard's.
func (a *App) refuseMidRebase(outcome func() string) error {
	if a.Dir == "" || a.syncing {
		return nil
	}
	if _, ok := a.Store.(*fsstore.Store); !ok {
		return nil
	}
	if top, rebasing := rebaseIn(a.Dir); rebasing {
		return midRebase(top, "", outcome())
	}
	return nil
}

// ReadTries is how many times the CLI runs one read before it gives up on a
// checkout that a sync pulls into every time.
const ReadTries = 5

// BeginRead opens a read of the board that takes no lock. It waits while a
// sync in this checkout has git rewriting the files, for as long as a write
// waits for the lock, and takes down the pull mark for ReadSteady. Then it
// says, in notes, what the board is left in that only a write puts right.
//
// Nothing here costs an ordinary read more than four looks at files that are
// not there.
func (a *App) BeginRead(ctx context.Context) error {
	if a.Dir == "" {
		return nil
	}
	if _, ok := a.Store.(*fsstore.Store); !ok {
		return nil
	}
	deadline := time.Now().Add(BoardLockWait)
	for delay := time.Millisecond; ; delay = min(delay*2, 20*time.Millisecond) {
		mark := readPullMark(a.Dir)
		// A mark left running with nobody at the lock is a sync that died.
		if !strings.HasPrefix(mark, pullRunning) || !boardLockHeld(a.Dir) {
			a.readMark, a.reading = mark, true
			break
		}
		if !time.Now().Before(deadline) {
			return pullOutlastsRead(a.Dir, fmt.Sprintf("has had git rewriting the board's files for more than %s", BoardLockWait))
		}
		if err := a.ctxSleep(ctx, delay); err != nil {
			return pullOutlastsRead(a.Dir, "was still rewriting the board's files when this command was interrupted")
		}
	}
	a.noteUnsettled()
	return nil
}

// ReadSteady reports whether the files stood still for the read BeginRead
// opened: no pull began or ended since. A read that did not begin was steady.
func (a *App) ReadSteady() bool {
	return !a.reading || readPullMark(a.Dir) == a.readMark
}

// pullOutlastsRead is the answer of a read that could not have the board
// standing still: board-busy, as for a write that could not have its turn.
func pullOutlastsRead(dir, what string) *core.Error {
	return &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindBoardBusy,
		Retryable: true,
		Msg: fmt.Sprintf("a furrow sync in this checkout %s (%s), and a read of files that git has half written answers "+
			"wrongly, so this command read nothing — re-run it. If this persists that sync is stuck (`pgrep -fl furrow`)", what, dir),
	}
}

// ReadNeverSteady is the answer of a read that the CLI ran ReadTries times,
// each across a pull.
func (a *App) ReadNeverSteady() *core.Error {
	return pullOutlastsRead(a.Dir, fmt.Sprintf("pulled into the board's files during each of this command's %d tries", ReadTries))
}

// noteUnsettled says what a read may be answering from, when nobody is at the
// board to put it right: a write or a pull that stopped half-way, which the
// next holder of the lock undoes, and a rebase that waits. With a holder there
// it says nothing — a record is then a write in progress, and a pull that
// began since BeginRead looked is ReadSteady's to see.
func (a *App) noteUnsettled() {
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	write := exists(filepath.Join(a.Dir, localDir, unfinishedWrite))
	pull := exists(pullRecordPath(a.Dir))
	top, rebasing := rebaseIn(a.Dir)
	if !write && !pull && !rebasing || boardLockHeld(a.Dir) {
		return
	}
	const answer = "this answer is of the board as that left it"
	if write {
		a.note("a furrow write to this board stopped before it finished, and %s: half written. The next furrow write puts its files back first, `furrow sync` included", answer)
	}
	switch {
	case rebasing:
		a.note("a git rebase or git am is in progress in %s, and this answer is of the files as it has them now. furrow writes nothing "+
			"until it is over: run furrow sync, which clears a rebase that died and says how to end any other", top)
	case pull:
		a.note("a furrow sync stopped while git was writing upstream's files into this checkout, and %s: part upstream's. "+
			"The next furrow write puts the files back first, `furrow sync` included", answer)
	}
}
