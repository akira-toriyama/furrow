// The autostash probe: git can strand an operator's working-tree edits in
// the stash and exit 0, so every sync reads the stash back and reports what
// is held there. Reporting only, on the failure path's contract. And the one
// repair: a rebase that died holding nothing but its autostash.

package app

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// StashEntry is one autostash entry left holding working-tree changes. Commit is
// the stable handle (the stash@{N} in Ref is an INDEX that shifts as entries are
// pushed and dropped); Paths says which files are in there, so "did it eat my
// body?" is answerable without running git. Copy is MarkStashCopies's: this
// checkout has every change in the entry, so it is one to drop and not to pop.
type StashEntry struct {
	Ref    string   `json:"ref"`
	Commit string   `json:"commit"`
	Paths  []string `json:"paths"`
	Copy   bool     `json:"copy,omitempty"`
}

// MarkStashCopies sets Copy on the entries of p.PendingStash this checkout
// already has every change of, as it stands now that the sync is over. A sync
// that clears a dead rebase stores its autostash first and puts the files back
// after (settlePull), and the entry then stays until somebody drops it: named
// as changes to pop back, it had git refuse the pop or merge old text over what
// was written since. It is looked at each time, not remembered, since a change
// that was discarded meanwhile is in the entry alone.
func (a *App) MarkStashCopies(ctx context.Context, p *SyncProgress) {
	if len(p.PendingStash) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx) // a cancelled sync reports too
	r, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		return
	}
	for i := range p.PendingStash {
		p.PendingStash[i].Copy = hasStashed(ctx, r, p.PendingStash[i].Commit)
	}
}

// hasStashed reports whether this checkout has every change in the stash entry
// commit: each file as the entry has it, in the working tree or in a commit
// made since, or one that has the entry's change among others, merged with it or
// written since. An unmerged file has it only between conflict markers, and the
// way out of those takes the entry's version by its name (unmergedSteps), so it
// counts as without. Any failure to tell is a no.
func hasStashed(ctx context.Context, r *gitrepo.Repo, commit string) bool {
	left, err := r.StashUnmatched(ctx, commit)
	if err != nil {
		return false
	}
	if len(left) == 0 {
		return true
	}
	// The index's own list: a diff's (ConflictedPaths) quotes some names.
	unmerged := r.UnmergedSides(ctx)
	paths := make([]string, len(left))
	for i, f := range left {
		if _, open := unmerged[f.Path]; open || f.Stashed == nil {
			return false
		}
		paths[i] = f.Path
	}
	now := r.WorktreeTexts(ctx, paths...)
	for _, f := range left {
		have, there := now[f.Path]
		if !there {
			return false
		}
		if kind, shard := shardKindOf(r.DirSpec(), f.Path); shard {
			merged, disputed, err := core.MergeShard(kind, f.Base, have, f.Stashed)
			if err != nil || len(disputed) > 0 || !bytes.Equal(merged, have) {
				return false
			}
			continue
		}
		if !changedToo(f.Base, f.Stashed, have) {
			return false
		}
	}
	return true
}

// changedToo reports whether have holds the change from base to stashed among
// its own: every line stashed took out of base is out of it, and every line
// stashed wrote is among those it has beyond base's, in their order and between
// the same lines of base (the same words under another heading are another
// change). Blank lines do not count, since the rewrite of a merged body moves
// them, and a change of nothing else is not found.
//
// git's own merge does not answer it. A line that both sides wrote after
// different neighbours is a conflict to it, and twice in the file for a union
// merge.
func changedToo(base, stashed, have []byte) bool {
	from := textLines(base)
	out, written, ok := lineChange(from, textLines(stashed))
	if !ok || len(out)+len(written) == 0 {
		return false
	}
	outHere, writtenHere, ok := lineChange(from, textLines(have))
	return ok && hasInOrder(out, outHere, func(a, b int) bool { return a == b }) &&
		hasInOrder(written, writtenHere, writtenLine.isAt)
}

func textLines(text []byte) []string {
	var lines []string
	for line := range strings.Lines(string(text)) {
		if !blankLine(line) {
			lines = append(lines, strings.TrimSuffix(line, "\n"))
		}
	}
	return lines
}

// hasInOrder reports whether whole has the items of part, in their order.
func hasInOrder[T any](part, whole []T, same func(a, b T) bool) bool {
	for _, v := range whole {
		if len(part) > 0 && same(part[0], v) {
			part = part[1:]
		}
	}
	return len(part) == 0
}

// writtenLine is a line a change wrote, and where: from[after:before] is what
// the text it changed had between the two lines around it that the change kept.
type writtenLine struct {
	text          string
	after, before int
}

// isAt reports whether both are the same line, written where the two can be one
// place.
func (l writtenLine) isAt(o writtenLine) bool {
	return l.text == o.text && l.after <= o.before && o.after <= l.before
}

// lineChange is what takes from to to, by their longest common subsequence: the
// places in from of the lines taken out, and the lines written. ok is false for
// two texts too far apart to be compared in the memory it allows itself.
func lineChange(from, to []string) (out []int, written []writtenLine, ok bool) {
	at := 0
	for at < len(from) && at < len(to) && from[at] == to[at] {
		at++
	}
	a, b := from[at:], to[at:]
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	const most = 1 << 22
	wide := len(b) + 1
	if (len(a)+1)*wide > most {
		return nil, nil, false
	}
	// common[i*wide+j] is the length of the longest one of a[i:] and b[j:].
	common := make([]int32, (len(a)+1)*wide)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i*wide+j] = common[(i+1)*wide+j+1] + 1
			} else {
				common[i*wide+j] = max(common[(i+1)*wide+j], common[i*wide+j+1])
			}
		}
	}
	i, j := 0, 0
	kept, placed := 0, 0 // a[:kept] and written[:placed] are before the last common line
	place := func() {
		for ; placed < len(written); placed++ {
			written[placed].after, written[placed].before = at+kept, at+i
		}
	}
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			place()
			i, j = i+1, j+1
			kept = i
		case j == len(b) || i < len(a) && common[(i+1)*wide+j] >= common[i*wide+j+1]:
			out = append(out, at+i)
			i++
		default:
			written = append(written, writtenLine{text: b[j]})
			j++
		}
	}
	place()
	return out, written, true
}

// autostashCommits is the cheap BEFORE probe: the oids of the autostash entries
// already in the stash when the pull starts. Taking it first is what lets a
// leftover from an earlier sync (or an earlier machine) be told apart from one
// THIS sync just stranded — the difference between a nudge and a failure.
func autostashCommits(ctx context.Context, r *gitrepo.Repo) map[string]bool {
	set := map[string]bool{}
	for _, e := range r.StashEntries(ctx) {
		if e.Subject == gitrepo.AutostashSubject {
			set[e.Commit] = true
		}
	}
	return set
}

// autostashEntries resolves the stash entries git stored on OUR behalf — subject
// "autostash", never an operator's own `git stash` ("WIP on …") — to the reported
// form (ref + stable oid + the paths they are holding hostage).
func autostashEntries(ctx context.Context, r *gitrepo.Repo) []StashEntry {
	var out []StashEntry
	for _, e := range r.StashEntries(ctx) {
		if e.Subject != gitrepo.AutostashSubject {
			continue
		}
		out = append(out, StashEntry{Ref: e.Ref, Commit: e.Commit, Paths: r.StashedPaths(ctx, e.Commit)})
	}
	return out
}

// strandedStash is the AFTER probe: the autostash entries holding working-tree
// changes once the pull has finished (or been aborted), plus whether any of them
// is new — i.e. whether this sync is the one that stranded it.
//
// This exists because git's failure here is silent by construction. `git rebase
// --autostash` re-applies the stash at the end (or on abort); when that apply
// conflicts, git stores the entry back in the stash, prints a warning to stderr,
// and exits 0. The dirty files are simply gone from the working tree. So an exit
// code cannot see it and neither can a rebase-in-progress probe — only the stash
// itself can. We compare refs rather than grep git's warning because git localizes
// its prose but not `stash store -m autostash`'s subject.
func strandedStash(ctx context.Context, r *gitrepo.Repo, before map[string]bool) (all []StashEntry, fresh bool) {
	all = autostashEntries(ctx, r)
	for _, e := range all {
		if !before[e.Commit] {
			fresh = true
		}
	}
	return all, fresh
}

// stashSummary renders the entries for a human error line: "stash@{0} (bodies/t-x.md)".
func stashSummary(entries []StashEntry) string {
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = e.Ref
		if len(e.Paths) > 0 {
			parts[i] += " (" + strings.Join(e.Paths, ", ") + ")"
		}
	}
	return strings.Join(parts, "; ")
}

// strandedInTree words an autostash git could not put back whose re-apply
// left its conflict in the working tree, and the way out of that; "" when no
// path is unmerged. The changes are then in the stash alone, and the caller
// names the `git stash pop`.
//
// With the conflict in the tree, that pop is refused ("needs merge"), and the
// message used to name it all the same, for changes it said were not in the
// working tree (t-79qd). git has merged what it could by then, so the entry is
// a copy, except of a file it writes no markers into (a binary one): that one
// has nothing of the change, and a drop would lose it. Only this pull's entry
// is named: any other may be the only place its changes are in.
func (s *syncRun) strandedInTree() string {
	ctx, r := context.WithoutCancel(s.ctx), s.r
	unmerged := r.ConflictedPaths(ctx)
	if len(unmerged) == 0 {
		return ""
	}
	mine, entry := s.strandedEntries(ctx), s.strandedRef()
	return fmt.Sprintf("git could not put your uncommitted changes back: its re-apply stopped on a conflict, which is in the "+
		"working tree now (%s), and the stash keeps the changes as they were: %s. `git stash pop` refuses over an unmerged file. "+
		"%s After that, drop the copy with `git -C %s stash drop %s`",
		strings.Join(unmerged, ", "), stashSummary(mine), unmergedSteps(ctx, r, unmerged, entry), core.ShellQuote(r.Toplevel()), entry)
}

// strandedRef names, for a command the reader is to type, the stash entry this
// pull left its uncommitted changes in: "<entry>" when more than one may be it.
// A `git stash pop` with no entry takes the newest, which can be one an
// operator stashed since.
func (s *syncRun) strandedRef() string {
	if mine := s.strandedEntries(context.WithoutCancel(s.ctx)); len(mine) == 1 {
		return core.ShellQuote(mine[0].Ref)
	}
	return "<entry>"
}

// unmergedSteps words the way out of the unmerged paths of a stash that did not
// apply, for each path by the sides the index has of it. entry names the stash
// entry that holds the changes whole, "" when none is known of.
//
// A file one side removed has no markers, and not both versions to take one of:
// `git checkout <entry> -- <path>` finds no file that was removed here, and
// `git checkout HEAD -- <path>` none that HEAD removed, and the two messages
// that call this named both for every file (t-w2zk). Those are named apart,
// with the `git rm` and the `git add` that do go through.
func unmergedSteps(ctx context.Context, r *gitrepo.Repo, unmerged []string, entry string) string {
	git := "`git -C " + core.ShellQuote(r.Toplevel())
	// HEAD's side and the stash's, for each path: a path git does not tell of
	// is taken for one that both sides have.
	sides := r.UnmergedSides(ctx)
	var both, removedHere, removedInHead []string
	for _, p := range unmerged {
		switch side, known := sides[p]; {
		case known && !side.Theirs:
			removedHere = append(removedHere, p)
		case known && !side.Ours:
			removedInHead = append(removedInHead, p)
		default:
			both = append(both, p)
		}
	}
	var steps []string
	if len(both) > 0 {
		in := ""
		if len(both) < len(unmerged) {
			in = " in " + strings.Join(both, ", ")
		}
		step := fmt.Sprintf("Resolve the conflict markers%s and %s add` each file; %s checkout HEAD -- <path>` "+
			"discards your change to one", in, git, git)
		if entry != "" {
			step += fmt.Sprintf(", and %s checkout %s -- <path>` takes your version whole, which a file without markers "+
				"(a binary one) has nothing of", git, entry)
		}
		steps = append(steps, step+".")
	}
	if len(removedHere) > 0 {
		steps = append(steps, fmt.Sprintf("You had removed %s, which HEAD has changed since, and the working tree holds HEAD's "+
			"version, with no markers: %s rm -- %s` takes your removal, and %s add -- <path>` keeps HEAD's version of a file instead.",
			strings.Join(removedHere, ", "), git, shellWords(removedHere), git))
	}
	if len(removedInHead) > 0 {
		steps = append(steps, fmt.Sprintf("You had changed %s, which HEAD has removed since, and the working tree holds your "+
			"version, with no markers: %s add -- %s` keeps your version, and %s rm -- <path>` takes HEAD's removal of a file instead.",
			strings.Join(removedInHead, ", "), git, shellWords(removedInHead), git))
	}
	return strings.Join(steps, " ")
}

// ClearedRebase is SyncProgress.ClearedRebase: the commit the dead rebase had
// stashed the working tree into (absent when it died before that), and whether
// it is now an entry of the stash, listed in PendingStash too. Stashed is false
// when the working tree still held all of it. An entry whose files the same sync
// put back afterwards is marked there (StashEntry.Copy).
type ClearedRebase struct {
	Autostash string `json:"autostash,omitempty"`
	Stashed   bool   `json:"stashed"`
}

// rebaseStartHooks are the hooks git runs while rebase-merge holds the
// autostash alone and index.lock is free (measured on git 2.54): once the reset
// has written the index, before the rebase begins, and at the ref updates of a
// rebase that finds the branch up to date.
var rebaseStartHooks = []string{"post-index-change", "pre-rebase", "reference-transaction"}

// waitOutRebase gives a rebase that sync is not running the bounded backoff to
// end, and clears one that proves dead. It returns what the repository is then
// in the middle of, if anything; an error is the whole sync's answer.
func (s *syncRun) waitOutRebase() (op string, cleared bool, err error) {
	probe := func() (string, bool) { return s.r.MidOperation(s.ctx) }
	before, dead := s.r.RebaseLeftover(s.ctx)
	op, cleared = waitForRebaseToClear(probe, s.sleep, defaultConcurrentWait)
	if cleared || op != "rebase" || !dead {
		return op, cleared, nil
	}
	if err := s.clearDeadRebase(before); err != nil {
		return op, false, err
	}
	// The rebase was the first thing the probe found, not all it looks for.
	op, busy := probe()
	return op, !busy, nil
}

// clearDeadRebase clears what a rebase left when it ended before it had written
// the state an abort needs (gitrepo.RebaseLeftover). Until this, one such rebase
// stopped every sync in the checkout until somebody repaired .git by hand
// (t-z0q8; t-pfkj for one that had written some of it). before is the leftover
// as it was when waitOutRebase began to wait.
//
// A rebase that is still running can look the same, and two things tell it
// apart. Time: with no hook, git is past this point in the instant it takes to
// reset the tree and write three short files, and before has outlasted the whole
// backoff unchanged. And what else can hold it there longer: a reset that is
// still writing keeps index.lock, and a hook may take as long as it likes, so
// with the lock there, or one of rebaseStartHooks while no state is written, the
// answer stays sync-busy. No other furrow sync can be the one running: the
// caller holds the board lock. The processes are not asked, because a sandbox
// hides everybody else's.
//
// A nil error says only that the caller should look again, not that anything
// was cleared.
func (s *syncRun) clearDeadRebase(before gitrepo.RebaseLeftover) error {
	ctx, r := s.ctx, s.r
	if ctx.Err() != nil {
		return ctx.Err() // the wait was cut short, so it proves nothing
	}
	left, ok := r.RebaseLeftover(ctx)
	if !ok || left != before {
		return nil
	}
	if r.IndexLocked(ctx) {
		return leftoverBusy(r.Toplevel(), "its .git/index.lock says that a git is still at work there",
			"remove that lock and re-run: sync then clears the rebase itself")
	}
	for _, hook := range rebaseStartHooks {
		if !left.WroteState && r.HasHook(ctx, hook) {
			return leftoverBusy(r.Toplevel(), fmt.Sprintf("the repository has a %s hook, which may still be running", hook),
				fmt.Sprintf("clear it with `git -C %s rebase --quit`, which keeps what the rebase stashed in `git stash list`, then re-run", core.ShellQuote(r.Toplevel())))
		}
	}
	stashed, err := r.ClearRebaseLeftover(ctx, left)
	if err != nil {
		if fe := core.AsError(err); fe != nil {
			return fe.WithPrefixf("a git rebase in %s died before it began, and sync could not clear what it left — ", r.Toplevel())
		}
		return err
	}
	s.p.ClearedRebase = &ClearedRebase{Autostash: left.Autostash, Stashed: stashed}
	s.p.PendingStash = autostashEntries(ctx, r)
	return nil
}

// leftoverBusy is rebaseBusy for a rebase that looks dead and may not be: why
// is what speaks for a running one, and remedy the way out if none is.
func leftoverBusy(top, why, remedy string) *core.Error {
	return &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindSyncBusy,
		Retryable: true,
		Msg: fmt.Sprintf("a git rebase in %s got no further than its first steps, and sync left it "+
			"untouched because %s. If so, re-run 'furrow sync' once it is done. If no git is running there, %s",
			top, why, remedy),
	}
}
