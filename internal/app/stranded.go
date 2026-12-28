// A stash that holds what this checkout had uncommitted.
//
// git's rebase takes the uncommitted files into its autostash and puts them
// back when it is over. When it cannot put them back it keeps them in `git
// stash`, and sync stops as sync-stash-stranded, naming the `git stash pop`.
// Until that pop the board here is without them. Two things went through in
// silence meanwhile (t-v565):
//
//   - a furrow write, made on the board without them: on the same shard the
//     pop then refused, and a pop after the next sync left conflict markers in
//     the shard, which no furrow command could read;
//   - a plain sync, which found the body of a `furrow note` clean — the note
//     was in the stash — and so took it for published, and dropped it from the
//     record of the bodies furrow wrote. After the pop it was a hand edit.
//
// So the sync that stops writes the commit of that entry to
// .local/stranded-stash, and the next holder of the board lock, a sync
// included, is refused while the stash still has it. The entry is the one
// with the tree of the pull's snapshot (beginPull), which is what git's
// autostash took: the stash is the repository's, and an entry another
// worktree stored meanwhile, or had stored before, is not this checkout's — a
// pop on this record's word would bring its files here. Without a snapshot
// that tells, every entry new since the pull began is recorded. Nothing is
// recorded when the failed apply left its conflict in the working tree: the
// files are then there, the stash holds a copy, and the sync after it is
// sync-unmerged. A writer with no record costs one failed open.
//
// The record names commits, not stash@{N}: the stash is the repository's, and
// every worktree's `git stash` moves the numbers.

package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// strandedStashRecord is the record's name under localDir.
const strandedStashRecord = "stranded-stash"

// strandedHeader opens a record. The version is for a later furrow: one that
// writes another shape must not have this one parse it.
const strandedHeader = "furrow stranded stash v1\n"

func strandedPath(dir string) string { return filepath.Join(dir, localDir, strandedStashRecord) }

// recordStranded writes the record for the sync that is about to stop on a
// stranded autostash. A record that cannot be written stops nothing more than
// that sync already does: the next write is then as unguarded as it was.
func (s *syncRun) recordStranded() {
	ctx := context.WithoutCancel(s.ctx)
	var b strings.Builder
	for _, e := range s.strandedEntries(ctx) {
		b.WriteString(e.Commit + "\n")
	}
	if b.Len() == 0 || len(s.r.ConflictedPaths(ctx)) > 0 {
		return
	}
	if err := writeLocal(s.a.Dir, strandedStashRecord, []byte(strandedHeader+b.String())); err != nil {
		s.a.note("could not record that this checkout's uncommitted changes are in the stash (%v): until `git stash pop`, "+
			"a furrow write here is made on the board without them, and is not refused", err)
	}
}

// strandedEntries are the entries of PendingStash that this pull left there:
// the one that holds its snapshot, else every one that is new since it began.
func (s *syncRun) strandedEntries(ctx context.Context) (mine []StashEntry) {
	holding := s.r.StashCommitHolding(ctx, s.snapshot)
	for _, e := range s.p.PendingStash {
		if holding != "" && e.Commit == holding {
			return []StashEntry{e}
		}
		if !s.stashBefore[e.Commit] {
			mine = append(mine, e)
		}
	}
	return mine
}

// refuseStranded refuses the board lock while the stash still holds an entry
// a sync recorded, and forgets a record whose entries are all gone: popped, or
// dropped. A stash that cannot be listed refuses nothing and keeps the record.
func (a *App) refuseStranded(ctx context.Context, outcome func() string) error {
	if a.Dir == "" {
		return nil
	}
	path := strandedPath(a.Dir)
	data, err := readLocal(a.Dir, strandedStashRecord)
	if err != nil {
		if refusal := escapedLocal(err, outcome); refusal != nil {
			return refusal
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			a.note("could not read %s (%v), so this command did not check whether this checkout's uncommitted changes are "+
				"still in the stash", path, err)
		}
		return nil
	}
	body, ok := strings.CutPrefix(string(data), strandedHeader)
	if !ok {
		return nil // a later furrow's: that furrow reads it
	}
	recorded := strings.Fields(body)
	r, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		return nil // no repository any more, and so no stash
	}
	entries, err := r.StashList(ctx)
	if err != nil {
		return nil
	}
	var left []StashEntry
	for _, e := range entries {
		if slices.Contains(recorded, e.Commit) {
			left = append(left, StashEntry{Ref: e.Ref, Commit: e.Commit, Paths: r.StashedPaths(ctx, e.Commit)})
		}
	}
	if len(left) == 0 {
		if err := removeLocal(a.Dir, strandedStashRecord); err != nil {
			a.note("could not remove %s (%v): it names a stash entry that is gone", path, err)
		}
		return nil
	}
	top, ref := core.ShellQuote(r.Toplevel()), core.ShellQuote(left[0].Ref)
	return &core.Error{
		Code: core.CodeInternal,
		Kind: core.KindSyncStashStranded,
		Msg: fmt.Sprintf("this checkout's uncommitted changes are in the stash, where an earlier furrow sync had to leave them "+
			"(git could not put them back): %s. The board here is without them, and what is written now is what the pop then "+
			"conflicts with, so %s. First run `git -C %s stash pop %s`. A pop that reports a conflict keeps the entry: resolve "+
			"the conflict, then `git -C %s stash drop %s`",
			stashSummary(left), outcome(), top, ref, top, ref),
		Details: map[string]any{"pending_stash": left},
	}
}
