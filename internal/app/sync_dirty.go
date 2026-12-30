// What the pull does about this checkout's own uncommitted board files before
// its rebase. git's autostash puts them back as text, with its rename
// detection on, and two things that does are wrong for a board: a file upstream
// removed gets its edit put into another file, and a machine-written file
// upstream changed too is left holding conflict markers, which no command can
// read. Both are met here, between the fetch and the rebase.

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
)

// heldTrailer starts the line that tells a reader of the log what the commit is
// that a pull-only sync holds this checkout's files in (hold), should one stay.
// The sync itself knows it by its author date: a hook may reword the message.
const heldTrailer = "Furrow-held: "

// dirtyMeetsUpstream lists the uncommitted files under the board that meet a
// change of upstream's since the two sides parted. machine is the ones furrow
// writes (machineSyncPath): the tracked ones upstream changed too, and the
// archive's ones nothing tracks yet where upstream has a file. So is a body
// this checkout has no more, where its shard went with it, by an rm or an
// archive, or where upstream has it no more either. removed is every other
// tracked one that upstream deleted while this checkout still has it. Both
// sorted.
//
// That is all the autostash can get wrong, and all git refuses that a commit
// settles. The autostash re-applies each dirty file onto what the rebase made
// of it, and the rebase changes a file only where upstream did: a file
// upstream left alone gets its edit back as it was. An untracked file stays
// where it is, and git begins no rebase onto a commit that has a file there.
// That is the archive of a task both clones archived: a plain sync commits its
// files first, and a --pull-only sync stopped with git-failed and steps that
// were not needed (hold).
//
// A body gone on both sides has nothing to re-apply, and the autostash did
// apply it, to another file: upstream's copy under archive/, or the body of a
// task upstream has added since under the same title. git took the one for the
// other renamed, and the stop's first step, a `git rm` of that file, dropped
// it on every clone (t-x3tx).
//
// An untracked file outside the archive is left to git, which refuses as it
// did. A file both clones attached under one name is one: the rebase keeps
// both, this checkout's under a second name, and points the link at it in the
// body its commit holds (keepAssetTwice). The body of a task on the board is
// not held, so the link stayed as written, and the autostash merged it into
// upstream's line: the body named upstream's file alone, and this checkout's
// was attached to nothing (t-x8t5's review). In the archive the body is held
// with the file.
//
// With no merge base there is no "since", and the pull goes on as before.
func (s *syncRun) dirtyMeetsUpstream() (machine, removed []string, err error) {
	changes, err := s.r.DirtyChanges(s.ctx, s.spec)
	if err != nil {
		return nil, nil, err
	}
	dirty, gone, untracked := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, ch := range changes {
		switch {
		case !ch.Untracked:
			dirty[ch.Path], gone[ch.Path] = true, ch.Deleted
		case machineSyncPath(s.spec, ch.Path) && archivedPath(s.spec, ch.Path):
			untracked[ch.Path] = true
		}
	}
	if len(dirty)+len(untracked) == 0 {
		return nil, nil, nil
	}
	base := s.r.MergeBase(s.ctx, "HEAD", s.upstream)
	if base == "" {
		return nil, nil, nil
	}
	droppedBody := func(up gitrepo.FileChange) bool {
		id := ownerOf(s.spec, up.Path)
		return gone[up.Path] && id != "" && (up.Status == 'D' ||
			gone[specJoin(s.spec, core.TaskPath(id))] || gone[specJoin(s.spec, core.EpicPath(id))])
	}
	for _, up := range s.r.ChangedFiles(s.ctx, base, s.upstream, s.spec) {
		switch {
		case untracked[up.Path]:
			if up.Status != 'D' {
				machine = append(machine, up.Path)
			}
		case !dirty[up.Path]:
		case machineSyncPath(s.spec, up.Path) || droppedBody(up):
			machine = append(machine, up.Path)
		case up.Status == 'D' && !gone[up.Path]:
			removed = append(removed, up.Path)
		}
	}
	sort.Strings(machine)
	sort.Strings(removed)
	return machine, removed, nil
}

// archivedPath says whether path is under the archive of the board at spec.
func archivedPath(spec, path string) bool {
	rel, ok := underSpec(spec, path)
	return ok && strings.HasPrefix(rel, "archive/")
}

// refuseEditOfRemoved stops the pull before its rebase when this checkout
// holds an uncommitted edit of a file upstream removed (removed, from
// dirtyMeetsUpstream): sync-conflict, with the paths in Details.
//
// Left to the rebase, the edit ended up in another file. git's autostash
// re-applies with rename detection, whatever --strategy-option says, and a
// removed body is much like the one a task was re-added with, or like its own
// copy under archive/: the text went there, with exit 0, and the next plain
// sync published an archived one unasked (t-b8c8). `-c merge.renames=false`
// stops that pairing (measured on git 2.54), but what it leaves is worse to
// get out of than this stop: the file unmerged in the index, its text in the
// stash as well, and a `git stash pop` that fails on the unmerged index.
//
// Nothing has been written when this returns: the edit is where its author
// left it. Its body is no longer listed as pending, since the remedy of a
// pending body, --include-body, would commit the edit against the removal.
func (s *syncRun) refuseEditOfRemoved(removed []string) error {
	if len(removed) == 0 {
		return nil
	}
	s.p.Conflict = true
	top := s.r.Toplevel()
	// An archived task's body is under archive/ upstream; a removed one's is
	// nowhere. The way back to the text differs.
	archive := make([]string, 0, len(removed))
	ids := map[string]string{}
	bodies := specJoin(s.spec, "bodies/")
	for _, p := range removed {
		if name, ok := strings.CutPrefix(p, bodies); ok && strings.HasSuffix(name, ".md") && !strings.Contains(name, "/") {
			id := strings.TrimSuffix(name, ".md")
			at := specJoin(s.spec, "archive/"+core.BodyPath(id))
			archive = append(archive, at)
			ids[at] = id
			s.p.PendingBodies = slices.DeleteFunc(s.p.PendingBodies, func(pending string) bool { return pending == id })
		}
	}
	var archived []string
	for at := range s.r.TreeBlobs(s.ctx, s.upstream, archive...) {
		archived = append(archived, ids[at])
	}
	sort.Strings(archived)

	left := ", and the edit is where you left it"
	if !s.pullOnly {
		left = ", the edit is where you left it, and your local sync commit is intact"
	}
	msg := fmt.Sprintf("upstream removed %s, and this checkout holds an uncommitted edit of %s, which a rebase cannot put "+
		"back; sync stopped before the rebase: no rebase is in progress, nothing is stashed%s. Copy the file elsewhere if "+
		"the text is still wanted, drop the edit with `git -C %s checkout HEAD -- %s`, then re-run %s",
		strings.Join(removed, ", "), itOrEach(len(removed)), left, core.ShellQuote(top), shellWords(removed), s.again())
	if len(archived) > 0 {
		msg += fmt.Sprintf("; upstream archived %s, and `furrow unarchive %s` after that sync brings %s back to take the text",
			strings.Join(archived, ", "), strings.Join(archived, " "), itOrThem(len(archived)))
	}
	return &core.Error{
		Code:    core.CodeInternal,
		Kind:    core.KindSyncConflict,
		Msg:     msg,
		Details: map[string]any{"paths": removed},
	}
}

func itOrEach(n int) string {
	if n == 1 {
		return "it"
	}
	return "each"
}

func itOrThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// hold commits the machine-written files a pull-only sync would otherwise
// leave to the autostash, or have git refuse the rebase over (machine, from
// dirtyMeetsUpstream), so that the rebase replays them as it replays the
// commit of a plain sync: shards merge field by field, a file both sides added
// is merged as one both changed, and what does not merge aborts the rebase and
// is reported. letGo takes the commit back afterwards. The result is the mark
// that tells the commit from every other, "" when nothing was committed: its
// author date, later than that of any commit the rebase can end on.
//
// No hook of the repository is asked about this commit (gitrepo.CommitAside).
// It goes nowhere, and a hook that refuses commits stopped a sync that makes
// none, with the files left staged; one that cut the message to a line kept
// the commit from being known again, and it stayed. The rebase does run
// prepare-commit-msg and post-commit for each commit it replays, this one
// included (measured on git 2.54): what such a hook writes into the message is
// gone with the commit, and one that refuses stops the rebase, which is aborted.
//
// As text, such a file never comes back: every write advances `updated`, so
// the autostash conflicts on any shard both sides wrote, and git leaves the
// markers in the file. The board was then unreadable by every command, and the
// `git stash pop` the error named failed on the unmerged index (t-b8c8).
//
// A commit is where git keeps a change through a rebase, and it is the safe
// place here: a sync killed after this has left a commit of files a plain sync
// would have committed anyway, under a plain sync's message. That is why only
// machine-written files are held. A body is not: left behind, a commit of one
// would publish prose its author has not finished. A body in the archive is
// machine-written: `furrow archive` alone moves one there. And a removed body
// is no prose (partitionSync): left to the autostash where upstream had written
// to that body alone, the removal stopped as a stranded stash whose first step,
// a `git rm` of the body, dropped upstream's text.
func (s *syncRun) hold(machine []string) (mark string, err error) {
	if !s.pullOnly || len(machine) == 0 {
		return "", nil
	}
	newest, err := s.r.NewestAuthored(s.ctx, s.upstream)
	if err != nil {
		return "", err
	}
	at := time.Now()
	if at.Unix() <= newest.Unix() {
		at = newest.Add(time.Second)
	}
	message := fmt.Sprintf("%s\n\n%s\n%s%d-%d\n", DefaultSyncMessage, syncTrailer(s.ctx, s.a.As, s.r.Toplevel()),
		heldTrailer, os.Getpid(), at.UnixNano())
	switch err := s.r.CommitAside(s.ctx, message, at, machine); {
	case errors.Is(err, gitrepo.ErrNothingToCommit):
		return "", nil
	case err != nil:
		return "", err
	}
	s.held, s.holding, s.heldPaths = len(machine), true, machine
	return heldMark(at), nil
}

// heldMark is hold's mark for the commit authored at that time, in whole
// seconds as git keeps it.
func heldMark(at time.Time) string { return strconv.FormatInt(at.Unix(), 10) }

// intact is the clause a conflict's message has for what this checkout had
// written before the pull: the auto-commit, or the files a pull-only sync held
// in a commit of its own and has uncommitted again (letGo).
func (s *syncRun) intact() string {
	if s.holding {
		return "this checkout's uncommitted writes are as they were"
	}
	return "your local sync commit is intact"
}

// intactBeforeRebase is intact for a stop before hold: a --pull-only sync has
// committed nothing by then, and may have nothing but uncommitted writes.
func (s *syncRun) intactBeforeRebase() string {
	if s.pullOnly {
		return "what this checkout wrote is as it was"
	}
	return "your local sync commit is intact"
}

// letGo takes back the commit hold made, wherever the rebase left it: on top
// of what was pulled, merged or not, or where it was when the rebase was
// aborted. Its files are then uncommitted again, and not staged, as a write
// leaves them; the branch has only the commits it had. A rebase that found
// upstream holding every one of its changes has dropped the commit, and there
// is nothing to take back.
//
// Left staged, they were not "as they were", which is what a stop tells the
// operator (intact), and `git diff` showed none of them (t-h455).
//
// It runs when the sync was cancelled too: the commit is this sync's own, and
// nobody else knows to remove it.
//
// What it cannot take back stays a local commit, and says so: nothing is lost,
// and a plain sync publishes it.
func (s *syncRun) letGo(mark string) {
	if mark == "" {
		return
	}
	s.holding = false
	ctx := context.WithoutCancel(s.ctx)
	kept := func(why string) {
		s.a.note("--pull-only committed %d board file(s) to merge them with upstream's, and could not take that commit back "+
			"(%s): it stays in this checkout as a local commit, which a plain `furrow sync` publishes", s.held, why)
	}
	if s.r.RebaseInProgress(ctx) {
		kept("a git rebase is in progress")
		return
	}
	head, at := s.r.HeadAuthored(ctx)
	if head == "" || heldMark(at) != mark {
		return
	}
	if err := s.r.Uncommit(ctx, head); err != nil {
		kept(err.Error())
		return
	}
	if err := s.r.Unstage(ctx, s.heldPaths); err != nil {
		why := err.Error()
		if fe := core.AsError(err); fe != nil {
			why = fe.Msg
		}
		s.a.note("--pull-only left the %d board file(s) it had merged with upstream's staged in git's index (%s): nothing is lost, "+
			"and `git -C %s restore --staged .` unstages them", s.held, why, core.ShellQuote(s.r.Toplevel()))
	}
}
