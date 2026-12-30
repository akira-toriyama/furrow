// The unfinished-pull record: how a pull that git ended half-way is undone.
//
// A pull's rebase can stop with the working tree part upstream's and part this
// checkout's, and with nothing in the repository to say so (gitrepo's
// pull_restore.go has the shapes). The next sync used to commit upstream's half
// as this checkout's own change, which undid the local commits it covered and
// pushed that (t-v565).
//
// So a pull that has anything of upstream's to write is recorded while its
// rebase runs, as a write of several files is (fsstore's unfinished.go): where
// the branch was, what upstream's tip was, a commit of what was uncommitted,
// and which of the paths upstream adds held a file of this checkout's already
// (no commit has those, and undoing the pull must not take one for upstream's:
// t-w2zk). The record is made before git is started and removed once the
// rebase has ended with every file accounted for. One that outlives its rebase
// is an unfinished pull, and it is undone by whoever holds the board lock
// next, before it reads anything: the sync that saw git fail, in the same
// turn, and if that could not (the disk is still full) or was killed, the next
// writer. Undone, not finished: the files go back to what this checkout had,
// the pull did not happen, and the next sync pulls again. A writer that cannot
// undo it refuses, so nothing is computed from, or committed out of, a board
// that is half upstream's.
//
// Like the write's, the record is one checkout's, in .local/. What it does
// not cover:
//   - a read takes no lock and undoes nothing, so it shows the half-pulled
//     board until the next write, and says so (steady.go);
//   - a rebase that is still in progress is git's to end (`git rebase
//     --abort` puts everything back by itself): the record waits for that,
//     and a write is refused meanwhile, since the abort would take it too.
//     The refusal names that command, to a sync as well, when the rebase is
//     the recorded pull's (leftRebasing); any other is midRebase's, as with
//     no record;
//   - git run by hand over the half-pulled files (a commit, a pull with
//     rebase.autoStash) takes them for the operator's own, as furrow did;
//   - a board whose lock cannot be had.

package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
)

// unfinishedPull is the record's name under localDir.
const unfinishedPull = "unfinished-pull"

// pullRecordHeader opens a record. The version is for a later furrow: one
// that writes another shape must not have this one parse it. v2 added the
// "in-the-way" lines, which a v1 reader would have skipped, and then removed
// the files they name.
const pullRecordHeader = "furrow unfinished pull v2\n"

// pullRecordV1 opens a record with no such lines: its furrow did not look, and
// the files where upstream adds one are all left alone (PullStart.Unlisted).
// Only builds of the v12 branch before its release wrote one.
const pullRecordV1 = "furrow unfinished pull v1\n"

func pullRecordPath(dir string) string { return filepath.Join(dir, localDir, unfinishedPull) }

// writePullRecord makes the record durable before the rebase it describes.
func writePullRecord(dir string, start gitrepo.PullStart, at time.Time) error {
	var b strings.Builder
	b.WriteString(pullRecordHeader)
	for _, line := range [][2]string{
		{"at", at.UTC().Format(time.RFC3339)},
		{"branch", start.Branch},
		{"head", start.Head},
		{"released", start.Released},
		{"onto", start.Onto},
		{"snapshot", start.Snapshot},
	} {
		if line[1] != "" {
			fmt.Fprintf(&b, "%s %s\n", line[0], line[1])
		}
	}
	for _, path := range start.InTheWay {
		fmt.Fprintf(&b, "in-the-way %s\n", strconv.Quote(path)) // quoted: a path may hold a newline
	}
	return writeLocal(dir, unfinishedPull, []byte(b.String()))
}

// readPullRecord reads the record. found is false when there is none; an
// error is a record that is there and cannot be read.
func readPullRecord(dir string) (start gitrepo.PullStart, at time.Time, found bool, err error) {
	path := pullRecordPath(dir)
	data, err := readLocal(dir, unfinishedPull)
	// ENOTDIR: a file stands where the record's directory would be.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return start, at, false, nil
	}
	if core.AsError(err) != nil {
		return start, at, true, err // it leads out of the board (readLocal)
	}
	if err != nil {
		return start, at, true, core.Internalf("", "read the record of an unfinished pull at %s: %v", path, err)
	}
	body, ok := strings.CutPrefix(string(data), pullRecordHeader)
	if !ok {
		body, ok = strings.CutPrefix(string(data), pullRecordV1)
		start.Unlisted = ok
	}
	for line := range strings.SplitSeq(body, "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "at":
			at, _ = time.Parse(time.RFC3339, value)
		case "branch":
			start.Branch = value
		case "head":
			start.Head = value
		case "released":
			start.Released = value
		case "onto":
			start.Onto = value
		case "snapshot":
			start.Snapshot = value
		case "in-the-way":
			// One that cannot be read is no line to skip: its file would go.
			path, err := strconv.Unquote(value)
			ok = ok && err == nil
			start.InTheWay = append(start.InTheWay, path)
		}
	}
	if !ok || start.Branch == "" || start.Head == "" || start.Onto == "" {
		return start, at, true, core.Internalf("", "%s is not a record this furrow can read, so a pull that stopped half-way on this "+
			"board cannot be undone here — a newer furrow wrote it; run that furrow, or check `git status` and remove the file to "+
			"keep the working tree as it is", path)
	}
	return start, at, true, nil
}

func removePullRecord(dir string) error {
	return removeLocal(dir, unfinishedPull)
}

// beginPull takes down the checkout as the rebase about to run finds it, and
// records the pull. It returns nil when that rebase writes no file at all. ends
// are the rebase's (UpstreamRebaseEnds).
//
// Nothing is recorded when upstream has nothing new: git then checks nothing
// out, and no file of upstream's can be left behind. It still takes away and
// brings back what was uncommitted, which endPull and keepUncommitted watch
// with what is returned here.
//
// The record names what stands where upstream adds a file (PullStart.InTheWay):
// taken here, before git is started, each of those is this checkout's own.
//
// It fails before git has changed anything, and a pull that cannot be
// recorded is not begun: on a full disk that is the stop that costs nothing.
func (s *syncRun) beginPull(ends gitrepo.RebaseEnds) (*gitrepo.PullStart, error) {
	ctx, r := s.ctx, s.r
	if ends == (gitrepo.RebaseEnds{}) {
		return nil, nil // nothing to rebase from or onto: git says so itself
	}
	snapshot, err := r.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	start := &gitrepo.PullStart{Branch: s.branch, Head: ends.Tip, Onto: ends.Onto, Snapshot: snapshot}
	if s.holding {
		start.Released = r.Parent(ctx, ends.Tip)
	}
	s.fork = ""
	fork := ends.Tip
	if ends.Tip != ends.Onto {
		fork = r.MergeBase(ctx, ends.Tip, ends.Onto)
	}
	if ends.Tip == ends.Onto || fork == ends.Onto {
		if snapshot == "" {
			return nil, nil // upstream has nothing new, and no file is dirty
		}
		start.Unlisted = true // for an undo whose MergeBase fails, and that reads the two tips backwards
		return start, nil
	}
	if start.InTheWay, err = r.InTheWay(ctx, start.Head, start.Onto); err != nil {
		return nil, err
	}
	if err := writePullRecord(s.a.Dir, *start, time.Now()); err != nil {
		why := err.Error()
		if fe := core.AsError(err); fe != nil {
			why = fe.Msg
		}
		return nil, &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed,
			Msg: fmt.Sprintf("sync could not record its pull before starting it (%s), so it pulled nothing: no rebase is in "+
				"progress, and %s. furrow keeps that record in the board directory's %s/ and has to be able to write there",
				why, s.intactBeforeRebase(), localDir)}
	}
	s.fork = fork
	return start, nil
}

// endPull closes the record beginPull made, given how the rebase ended (err).
// A rebase that went through has pulled, and one that is still in progress is
// not over: the record waits for whoever ends it. After any other end the
// files are looked at, and put back where the rebase left upstream's.
//
// One that went through may have brought a series on that this checkout ended,
// and it is said here (noteSeriesGoingOn): git merges that with no stop, so the
// conflict's resolver never sees it.
func (s *syncRun) endPull(start *gitrepo.PullStart, err error) error {
	if start == nil {
		return err
	}
	if err == nil {
		s.forgetPull()
		s.noteSeriesGoingOn(*start)
		return nil
	}
	// A cancelled sync puts its files back too: nobody else will before the
	// next write.
	ctx := context.WithoutCancel(s.ctx)
	put, over, rerr := undoPull(ctx, s.r, *start, gitrepo.UntrackedInTheWay(err)...)
	if rerr != nil {
		return pullNotUndone(err, rerr, *start, s.again())
	}
	if !over {
		return err
	}
	// In a note, since the error may be one a retry leaves behind: no entry goes
	// untold. An entry the stop has named by its number stays: that drop failed
	// a moment ago, and where this one went through, the command the reader was
	// given took the entry that had moved to the number, or found none (t-rxzd).
	if !s.copyNamed {
		if dropped := s.dropHeld(*start); len(dropped) > 0 {
			s.a.note("this sync's pull stopped, and what this checkout held uncommitted is in the working tree as it was: %s", droppedClause(dropped))
		}
	}
	s.forgetPull()
	if len(put.Restored)+len(put.Kept) == 0 {
		// git's own words say what stopped it and nothing of this checkout. An
		// error that names its way on needs no second one.
		if fe := core.AsError(err); fe != nil && fe.Kind == core.KindGitFailed && !strings.Contains(fe.Msg, "re-run `furrow sync") {
			return withSuffix(err, ". That pull brought nothing in, and changed no file here. Put right what stopped git, then re-run "+s.again())
		}
		return err
	}
	msg := fmt.Sprintf(". git had begun to write upstream's files into the working tree when it stopped: %s",
		putBackClause(put, *start, nil))
	if len(put.Kept) == 0 {
		msg += ", and nothing this checkout wrote is changed"
	}
	return withSuffix(err, msg+". Put right what stopped git, then re-run "+s.again())
}

// keepUncommitted makes sure, after a pull that went through, that what this
// checkout held uncommitted is somewhere the operator is told of: in the
// working tree, or in the stash. git's rebase exits 0 when it could neither put
// its autostash back nor store it (a full disk does both), and the changes were
// then in a commit nothing named. before is the stash set the pull began with.
func (s *syncRun) keepUncommitted(start gitrepo.PullStart, before map[string]bool) error {
	ctx, r := s.ctx, s.r
	if start.Snapshot == "" {
		return nil
	}
	// The files first, which is all a pull that went well costs. A failure to
	// tell counts as missing: an entry too many in the stash costs a `git
	// stash drop`.
	missing, err := r.SnapshotMissing(ctx, start)
	if err == nil && len(missing) == 0 {
		return nil
	}
	if r.StashHolding(ctx, start.Snapshot) != "" {
		return nil // git stored it: strandedStash has said so
	}
	if serr := r.StoreSnapshot(ctx, start.Snapshot); serr != nil {
		why := serr.Error()
		if fe := core.AsError(serr); fe != nil {
			why = fe.Msg
		}
		return &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed,
			Msg: fmt.Sprintf("the pull rebased cleanly, but git could neither put this checkout's uncommitted changes back into "+
				"the working tree nor keep them in the stash (%s). They are in commit %s, which no ref names: once git can write "+
				"here again, `git -C %s stash apply %s` puts them back (resolve any conflict it reports), then re-run %s. "+
				"The board's own commit is safe; nothing was pushed",
				why, start.Snapshot, core.ShellQuote(r.Toplevel()), start.Snapshot, s.again())}
	}
	s.p.PendingStash, s.stranded = strandedStash(ctx, r, before)
	return nil
}

// bringBackStranded puts this checkout's uncommitted changes back into the
// working tree when the abort of the pull's rebase left them in the stash,
// from what beginPull took down, and drops git's copy of them (dropHeld).
// dropped is the commits of the entries that went. copied is the entry that
// still holds git's copy, where it could not be dropped. Both are empty when
// nothing was stranded or nothing could be done: the caller's message then
// names the `git stash pop`.
//
// endPull did this a moment later, after resolveRebaseStop had worded the
// stop: one error said to pop the entry and, further on, not to (t-v565's
// review).
func (s *syncRun) bringBackStranded() (copied string, dropped []string) {
	if !s.stranded || s.start == nil || s.start.Snapshot == "" {
		return "", nil
	}
	ctx := context.WithoutCancel(s.ctx)
	if _, over, err := undoPull(ctx, s.r, *s.start); err != nil || !over {
		return "", nil
	}
	if missing, err := s.r.SnapshotMissing(ctx, *s.start); err != nil || len(missing) > 0 {
		return "", nil
	}
	dropped = s.dropHeld(*s.start)
	if copied = s.r.StashHolding(ctx, s.start.Snapshot); copied != "" || len(dropped) > 0 {
		s.stranded = false
	}
	return copied, dropped
}

// dropHeld is App.dropHeld for a pull of this sync, and reads the stash again
// after it: what the sync has told of the stash by then names entries by their
// numbers, which a drop moves.
func (s *syncRun) dropHeld(start gitrepo.PullStart) []string {
	dropped := s.a.dropHeld(context.WithoutCancel(s.ctx), s.r, start)
	if len(dropped) > 0 {
		s.stashAgain()
	}
	return dropped
}

// stashAgain reads the stash again where this sync has read it before: once a
// pull is undone, the entry that held what was put back is dropped
// (App.dropHeld), by the sync itself or by settlePull under it. A dead rebase's
// autostash that went that way is in the stash no more (ClearedRebase.Stashed),
// and a pull whose entry went has stranded nothing.
func (s *syncRun) stashAgain() {
	c := s.p.ClearedRebase
	if c == nil && len(s.p.PendingStash) == 0 {
		return
	}
	var fresh bool
	s.p.PendingStash, fresh = strandedStash(context.WithoutCancel(s.ctx), s.r, s.stashBefore)
	s.stranded = s.stranded && fresh
	if c != nil && c.Stashed {
		c.Stashed = slices.ContainsFunc(s.p.PendingStash, func(e StashEntry) bool { return e.Commit == c.Autostash })
	}
}

// dropHeld drops the stash entries that hold what start's snapshot does, once
// undoPull has put the files back from it, and returns their commits
// (gitrepo.DropHeldStash). It comes before the pull's record is removed: a
// writer that is killed in between leaves the record, and the next one looks
// again.
func (a *App) dropHeld(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart) []string {
	dropped, err := r.DropHeldStash(ctx, start.Snapshot)
	if err != nil {
		why := err.Error()
		if fe := core.AsError(err); fe != nil {
			why = fe.Msg
		}
		a.note("%s", why)
	}
	return dropped
}

// droppedClause words the stash entries dropHeld dropped. The commits stay in
// the repository until git prunes them, and are the only name they have left.
func droppedClause(dropped []string) string {
	return fmt.Sprintf("%s (%s %s)", plural(len(dropped), "the stash entry that held the same changes is dropped",
		"the %d stash entries that held the same changes are dropped"), plural(len(dropped), "commit", "commits"), strings.Join(dropped, ", "))
}

// forgetPull removes the record of a pull that is over. A record that cannot
// be removed is harmless and says so: the next writer finds every file as the
// record has it, or the branch moved on, and removes it then.
func (s *syncRun) forgetPull() {
	if err := removePullRecord(s.a.Dir); err != nil {
		s.a.note("could not remove the record of this sync's pull (%v): the next furrow write looks at it again, and changes nothing", err)
	}
}

// undoPull puts the checkout back as start has it, when the pull start
// describes is over and did not happen. over is false while that cannot be
// told: a rebase is in progress, or another branch is checked out. With over
// true and no error, the record has done its work, whether files were put back
// (put) or the branch has moved on, which is a rebase that went through after
// all or history somebody changed by hand. own is RestorePull's.
func undoPull(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart, own ...string) (put gitrepo.PutBack, over bool, err error) {
	if r.RebaseInProgress(ctx) {
		return put, false, nil
	}
	branch, detached, err := r.Branch(ctx)
	if err != nil {
		return put, false, err
	}
	if detached || branch != start.Branch {
		return put, false, nil
	}
	tip := r.Head(ctx)
	if tip == "" {
		return put, false, core.Internalf("", "cannot read HEAD in %s", r.Toplevel())
	}
	if tip != start.Head && tip != start.Released {
		return put, true, nil
	}
	put, err = r.RestorePull(ctx, start, own...)
	return put, err == nil, err
}

// settlePull is what the holder of the board lock does about an unfinished
// pull, before it reads the board: undo it, or refuse. outcome is lockBoard's.
func (a *App) settlePull(ctx context.Context, outcome func() string) error {
	return a.settlePullOf(ctx, "an earlier furrow sync", "that pull did not happen, and the next furrow sync pulls again", outcome)
}

// settlePullOf is settlePull in the words of its caller: whose pull it was,
// and, for the note about one that is undone, what happens next.
func (a *App) settlePullOf(ctx context.Context, whose, next string, outcome func() string) error {
	if a.Dir == "" {
		return nil
	}
	start, at, found, err := readPullRecord(a.Dir)
	if !found {
		return nil
	}
	if refusal := escapedLocal(err, outcome); refusal != nil {
		return refusal
	}
	refuse := func(err error) error {
		why := err.Error()
		if fe := core.AsError(err); fe != nil {
			why = fe.Msg
		}
		return core.Internalf("", "%s stopped while git was writing upstream's files into the working tree, "+
			"and they could not be put back (%s) — the board here is part upstream's until they are, so %s. Put right what "+
			"stopped git (a full disk, a directory that cannot be written) first: nothing this checkout wrote is lost%s. "+
			"Removing %s gives up on putting them back: furrow then takes every file as it is for this checkout's own, and "+
			"the next sync publishes it",
			whose, why, outcome(), snapshotClause(start), pullRecordPath(a.Dir))
	}
	if err != nil {
		return refuse(err)
	}
	r, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		return nil // no repository any more: nothing a pull could have left
	}
	// The files go back one by one, which a read must not answer from
	// (steady.go). A mark that cannot be written leaves the reads as they
	// were before there was one.
	if readable, merr := a.markPulling(); merr == nil {
		defer readable()
	}
	put, over, err := undoPull(ctx, r, start)
	if err != nil {
		return refuse(err)
	}
	if !over {
		// The pull's rebase is still there: the sync was killed, or could not
		// abort it. `git rebase --abort`, which ends it, resets every file, so
		// what is written now would go with it. A sync answers from its
		// pre-flight, after the wait that tells a rebase which is running; and a
		// rebase that is not this pull's is refuseMidRebase's.
		if !a.syncing && a.boardLock != nil && pullLeftRebasing(ctx, r, start) {
			return leftRebasing(r.Toplevel(), whose, outcome())
		}
		return nil
	}
	dropped := a.dropHeld(ctx, r, start)
	if len(put.Restored)+len(put.Kept) == 0 {
		a.mergeBodiesLeft(ctx, r, start, whose)
	}
	// Said before the record is removed, which can fail: no entry goes untold.
	switch {
	case len(put.Restored)+len(put.Kept) > 0:
		a.note("%s stopped while git was writing upstream's files into the working tree (%s): %s — %s",
			whose, at.UTC().Format(time.RFC3339), putBackClause(put, start, dropped), next)
	case len(dropped) > 0:
		a.note("%s stopped in the middle of its pull (%s), and what this checkout held uncommitted then is in the working tree: %s",
			whose, at.UTC().Format(time.RFC3339), droppedClause(dropped))
	}
	if err := removePullRecord(a.Dir); err != nil {
		return refuse(err)
	}
	return nil
}

// pullLeftRebasing reports whether the rebase in progress in r is the one the
// pull start describes began: it has that pull's ends, and its state is whole,
// so `git rebase --abort` ends it. One that died before it had written its
// state is not: sync clears that itself (clearDeadRebase).
//
// The caller holds the board lock, and a furrow sync rebases under it. So no
// sync is running this rebase: the one that began it was killed while git
// stood on a conflict, or could not abort.
func pullLeftRebasing(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart) bool {
	if _, unbegun := r.RebaseLeftover(ctx); unbegun {
		return false
	}
	ends, ok := r.MidwayRebaseEnds(ctx)
	return ok && ends == gitrepo.RebaseEnds{Tip: start.Head, Onto: start.Onto}
}

// leftByPull is pullLeftRebasing for the pull this checkout has on record,
// false when it has none, or holds no board lock to tell by.
func (a *App) leftByPull(ctx context.Context, r *gitrepo.Repo) bool {
	if a.Dir == "" || a.boardLock == nil {
		return false
	}
	start, _, found, err := readPullRecord(a.Dir)
	return found && err == nil && pullLeftRebasing(ctx, r, start)
}

// leftRebasing is the answer of a write, and of a sync, that finds the rebase
// of a furrow sync's pull still in progress (pullLeftRebasing). No wait ends
// it, so it is not retryable: a sync answered sync-busy and "re-run", and a
// write sent its reader to that sync, for as long as nobody read past the
// first sentence (t-79qd). It is one command to end, and furrow leaves it to
// its reader, as it leaves every rebase that is midway: somebody may have
// resolved in it since. whose names the sync, and outcome is lockBoard's: it
// ends in the command to run again, which the next sentence puts second.
func leftRebasing(top, whose, outcome string) *core.Error {
	return &core.Error{
		Code: core.CodeValidation,
		Kind: core.KindSyncOpInProgress,
		Msg: fmt.Sprintf("%s stopped in the middle of its pull, killed or unable to abort, and the git rebase it began is still "+
			"in progress in %s with no furrow running it, so %s. First run `git -C %s rebase --abort`, which no furrow command "+
			"does: it puts every file back as that pull found it, and keeps this checkout's commits and its uncommitted "+
			"changes. The next furrow sync pulls again",
			whose, top, outcome, core.ShellQuote(top)),
	}
}

// putBackClause words what RestorePull did, and after it the stash entries
// that held the same uncommitted changes and were dropped for it (dropHeld),
// by their commits. An entry that stays is not told of here: the files and the
// index did not hold all of it, and the sync that reads the stash says so.
func putBackClause(put gitrepo.PutBack, start gitrepo.PullStart, dropped []string) string {
	var parts []string
	if n := len(put.Restored); n > 0 {
		parts = append(parts, fmt.Sprintf("%s (%s)", plural(n, "the file it had changed is back as this checkout had it",
			"the %d files it had changed are back as this checkout had them"), nameSome(put.Restored)))
	}
	if n := len(put.Kept); n > 0 {
		kept := fmt.Sprintf("%s what neither side is known to have written, and %s (%s): read %s before the next furrow sync, which "+
			"publishes a board file as it is", plural(n, "one file holds", "%d files hold"), plural(n, "is left as it is", "are left as they are"),
			nameSome(put.Kept), plural(n, "it", "them"))
		if start.Snapshot != "" {
			kept += fmt.Sprintf(" (`git show %s:<path>` prints what a file held before the pull)", start.Snapshot)
		}
		parts = append(parts, kept)
	}
	if len(dropped) > 0 {
		parts = append(parts, droppedClause(dropped))
	}
	return strings.Join(parts, "; ")
}

// snapshotClause says where the uncommitted changes of a pull that is not
// undone are, when it had any.
func snapshotClause(start gitrepo.PullStart) string {
	if start.Snapshot == "" {
		return ""
	}
	return fmt.Sprintf(", and what it held uncommitted is in commit %s as well", start.Snapshot)
}

// pullNotUndone is the answer of a sync whose rebase failed (stop) and left
// files that could not be put back (undo). The record stays, and every later
// write meets it (settlePull). again is syncRun.again.
func pullNotUndone(stop, undo error, start gitrepo.PullStart, again string) error {
	why := undo.Error()
	if fe := core.AsError(undo); fe != nil {
		why = fe.Msg
	}
	return withSuffix(stop, fmt.Sprintf(". git had begun to write upstream's files into the working tree when it stopped, and they "+
		"could not be put back (%s): the board in this checkout is part upstream's until they are. Nothing is lost: this checkout's "+
		"commits are intact%s. Put right what stopped git (a full disk, a directory that cannot be written), then re-run %s, "+
		"which puts the files back before anything else; until then every furrow write to this board does the same, or refuses",
		why, snapshotClause(start), again))
}

// withSuffix returns err with more to say, keeping what a furrow error
// carries besides its message.
func withSuffix(err error, suffix string) error {
	if fe := core.AsError(err); fe != nil {
		c := *fe
		c.Msg += suffix
		return &c
	}
	return fmt.Errorf("%w%s", err, suffix)
}
