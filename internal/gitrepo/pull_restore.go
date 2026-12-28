// What a pull's rebase leaves when git ends it with the working tree half
// written, and how the checkout gets back to where the pull found it.
//
// A rebase begins by checking out upstream's tip. When that checkout fails
// part-way (a full disk, a directory it may not write), git gives up, puts its
// autostash back and removes its state: "could not detach HEAD". No rebase is
// in progress then, and HEAD and the branch are where they were, but the files
// git had already written hold upstream's content. Three shapes, on git 2.54:
// some files written and the index not ("unable to unlink old", "unable to
// write file"); every file written and the index not ("could not write
// index"); both written and HEAD not ("update_ref failed for ref 'HEAD'").
// Nothing in the repository tells any of them from this checkout's own
// uncommitted changes, and the next sync committed them as that: each local
// commit they covered was undone and pushed, at exit 0 (t-v565).
//
// So the pull is taken down before it starts (PullStart), and whoever finds
// it unfinished puts the checkout back (RestorePull). What a file held before
// the pull is known for every tracked file: HEAD's, or for a file that was
// dirty, the Snapshot's. What the pull can have written is known too: the
// files the two tips differ in, and the dirty ones, which the autostash takes
// away and brings back.
//
// What is not known is a file this checkout does not track, where upstream adds
// one: no commit holds it, and an empty one reads as the beginning of
// upstream's. So the pull takes down which of those paths hold something before
// git is started (InTheWay), and what was there then is never touched: git
// refuses to begin over such a file, or, for one it is told to ignore,
// overwrites it itself. A killed sync has that list in its record (t-w2zk).

package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// PullStart is the checkout as a pull's rebase found it.
type PullStart struct {
	Branch string // the checked-out branch
	Head   string // its tip
	// Released is the tip the branch goes back to without the pull: Head's
	// parent when Head is a commit the pull only holds, "" otherwise.
	Released string
	Onto     string // upstream's tip, which the rebase replays onto
	// Snapshot is the commit `git stash create` made of the index and the
	// tracked files; "" when both were HEAD's.
	Snapshot string
	// InTheWay are the paths upstream adds where this checkout held something
	// when the pull began (Repo.InTheWay): its own files, which no commit has.
	InTheWay []string
	// Unlisted is a pull whose InTheWay nobody took: the record of a furrow that
	// had no list, or nothing new upstream. A file where upstream adds one then stays.
	Unlisted bool
}

// InTheWay lists the paths onto has and head has not, upstream's new files,
// where the working tree holds something already, sorted. A pull takes it
// before its rebase: RestorePull then knows which of the files it finds at
// those paths git cannot have put there. A path that cannot be looked at is
// listed, since what is unknown is left alone.
func (r *Repo) InTheWay(ctx context.Context, head, onto string) ([]string, error) {
	pulled, err := r.treeChanges(ctx, head, onto)
	if err != nil {
		return nil, err
	}
	var there []string
	for p, ch := range pulled {
		if ch.Status != 'A' {
			continue
		}
		if _, err := r.lstat(p); err == nil || !errors.Is(err, fs.ErrNotExist) {
			there = append(there, p)
		}
	}
	sort.Strings(there)
	return there, nil
}

// lstat is os.Lstat of a path under the toplevel, as git sees the working
// tree: fs.ErrNotExist when a link or a file stands where one of the path's
// directories would be. git writes nothing beyond a link, which it removes
// first, so a file found through one is another directory's: RestorePull took
// one for upstream's and removed it there (t-79qd).
func (r *Repo) lstat(p string) (fs.FileInfo, error) {
	dir := r.top
	parts := strings.Split(p, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, &fs.PathError{Op: "lstat", Path: dir, Err: fs.ErrNotExist}
		}
	}
	return os.Lstat(filepath.Join(dir, parts[len(parts)-1]))
}

// snapshotSubject is the message of a Snapshot, for whoever meets one in
// `git stash list` (StoreSnapshot) or in the object store.
const snapshotSubject = "furrow sync: this checkout's uncommitted changes, as its pull found them"

// Snapshot records the index and every tracked file's content in a commit
// that no ref names, and returns it: "" when neither differs from HEAD.
// Nothing in the working tree, the index or the stash changes.
//
// git's autostash makes the same commit a moment later, and is no use here:
// its name is known only while the rebase's state is there, and a rebase that
// could neither put it back nor store it says so and exits as if it had.
func (r *Repo) Snapshot(ctx context.Context) (string, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "stash", "create", snapshotSubject)
	if err != nil {
		// It writes the index it has refreshed, and so can lose the lock to a
		// co-writer, as the rebase's own stash can.
		if isTransientRace(stderr) {
			return "", fmt.Errorf("%w: git stash create: %s", ErrTransientRace, whyFailed(stderr, err))
		}
		return "", gitFailed("git stash create: %s", whyFailed(stderr, err))
	}
	return strings.TrimSpace(out), nil
}

// StashHolding names the entry of the stash (stash@{N}) that holds the tracked
// files exactly as snapshot does, "" when none does: git stored its autostash,
// which is that content under another commit. A failure to tell is a no.
func (r *Repo) StashHolding(ctx context.Context, snapshot string) string {
	ref, _ := r.stashHolding(ctx, snapshot)
	return ref
}

// StashCommitHolding is StashHolding's entry by its commit, the name that
// stays when a `git stash` in another worktree renumbers the stash.
func (r *Repo) StashCommitHolding(ctx context.Context, snapshot string) string {
	_, commit := r.stashHolding(ctx, snapshot)
	return commit
}

func (r *Repo) stashHolding(ctx context.Context, snapshot string) (ref, commit string) {
	if snapshot == "" {
		return "", ""
	}
	tree, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--verify", "-q", snapshot+"^{tree}")
	if err != nil {
		return "", ""
	}
	out, _, err := runGit(ctx, r.git, r.top, "stash", "list", "--format=%gd %H %T")
	if err != nil {
		return "", ""
	}
	want := strings.TrimSpace(tree)
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[2] == want {
			return f[0], f[1]
		}
	}
	return "", ""
}

// SnapshotMissing lists the files whose uncommitted change, which start's
// Snapshot holds, is not in the working tree after a pull that went through:
// the branch has moved on from start.Head to HEAD, and git's autostash was to
// come back onto it. Sorted; empty when all of it is there.
//
// git can fail to put the autostash back and to store it too (a full disk
// does both), and says so on stderr alone, at exit 0. So the files are asked. A
// file upstream left alone must hold the snapshot's content. One upstream
// changed as well holds a merge of the two that is not computed here: it counts
// as missing when it holds upstream's content alone, or is unmerged.
func (r *Repo) SnapshotMissing(ctx context.Context, start PullStart) ([]string, error) {
	if start.Snapshot == "" {
		return nil, nil
	}
	// Every file the working tree does not hold as the snapshot has it: none
	// after a pull that had nothing new, the usual one, which then costs this
	// one question.
	off, err := r.differing(ctx, nil, start.Snapshot)
	if err != nil || len(off) == 0 {
		return nil, err
	}
	dirty, err := r.treeChanges(ctx, start.Head, start.Snapshot)
	if err != nil {
		return nil, err
	}
	within := make(map[string][]string, len(dirty))
	var differ []string
	for _, p := range off {
		if _, ok := dirty[p]; ok {
			within[p] = nil
			differ = append(differ, p)
		}
	}
	if len(differ) == 0 {
		return nil, nil
	}
	pulled, err := r.treeChanges(ctx, start.Head, "HEAD")
	if err != nil {
		return nil, err
	}
	changed, err := r.differing(ctx, within, "HEAD")
	if err != nil {
		return nil, err
	}
	unmerged := r.ConflictedPaths(ctx)
	var missing []string
	for _, p := range differ {
		if _, both := pulled[p]; !both || !slices.Contains(changed, p) || slices.Contains(unmerged, p) {
			missing = append(missing, p)
		}
	}
	return missing, nil
}

// StashedFile is a file of a stash entry: its content in the commit it was
// stashed on (Base) and in the entry (Stashed), nil where there is no file.
type StashedFile struct {
	Path          string
	Base, Stashed []byte
}

// StashUnmatched lists the files of the stash entry commit whose content there
// this checkout has nowhere as it is: not in the working tree, nor from a
// commit HEAD has got since that made the entry's change to the file
// (madeChange). A version that was staged alone is asked of the index and
// those commits. Such a change may be here all the same, merged with another,
// which the caller can tell from Base and Stashed; a removal that is not here,
// or a changed mode, comes with Stashed nil. Sorted by path.
func (r *Repo) StashUnmatched(ctx context.Context, commit string) ([]StashedFile, error) {
	base := commit + "^1"
	files, err := r.treeChanges(ctx, base, commit)
	if err != nil {
		return nil, err
	}
	staged, err := r.treeChanges(ctx, base, commit+"^2")
	if err != nil {
		return nil, err
	}
	for p, ch := range staged {
		if file, ok := files[p]; ok && file.New == ch.New {
			delete(staged, p) // the file is asked, which has that content too
		}
	}
	type side struct{ old, new string }
	var left []StashedFile
	var blobs []side
	for _, look := range []struct {
		changes map[string]treeChange
		diff    []string
	}{{files, []string{commit}}, {staged, []string{"--cached", commit + "^2"}}} {
		if len(look.changes) == 0 {
			continue
		}
		within := make(map[string][]string, len(look.changes))
		for p := range look.changes {
			within[p] = nil
		}
		differ, err := r.differing(ctx, within, look.diff...)
		if err != nil {
			return nil, err
		}
		for _, p := range differ {
			ch := look.changes[p]
			if ch.Mode {
				ch.New = ""
			} else if ch.New != "" && r.madeChange(ctx, base+"..HEAD", p, ch) && !r.madeChange(ctx, "HEAD.."+base, p, ch) {
				// Unless a commit the entry was stashed on, one HEAD lacks, made
				// it too: a rebase has made that commit again, and the entry
				// does over what a later commit of the branch took back.
				continue
			}
			left, blobs = append(left, StashedFile{Path: p}), append(blobs, side{ch.Old, ch.New})
		}
	}
	var names []string
	for _, b := range blobs {
		names = append(names, b.old, b.new)
	}
	texts := r.Blobs(ctx, slices.DeleteFunc(names, func(id string) bool { return id == "" }))
	for i, b := range blobs {
		left[i].Base, left[i].Stashed = texts[b.old], texts[b.new]
	}
	sort.SliceStable(left, func(i, j int) bool { return left[i].Path < left[j].Path })
	return left, nil
}

// madeChange reports whether one of the commits revs names made the change ch
// to the file at path: took it from the blob ch.Old to the blob ch.New. A
// failure to tell is a no.
//
// --find-object alone also names a commit that took the blob away, and one
// that put it there in place of another. Where a stash entry takes back a
// local commit that was rebased since, upstream's edit of the file is the
// first. The second is an older commit that had written the same text: one of
// the branch's, rebased with it, or one of upstream's that put the text back.
// The entry's change is in none of them.
func (r *Repo) madeChange(ctx context.Context, revs, path string, ch treeChange) bool {
	out, _, err := runGit(ctx, r.git, r.top, "--literal-pathspecs", "log", "--format=", "--raw", "--no-abbrev", "--no-renames",
		"--find-object="+ch.New, revs, "--", path)
	if err != nil {
		return false
	}
	// ":<mode> <mode> <blob before> <blob after> <status>", TAB, "<path>", and
	// zeros for the blob of no file.
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) > 4 && f[3] == ch.New && (f[2] == ch.Old || ch.Old == "" && strings.Trim(f[2], "0") == "") {
			return true
		}
	}
	return false
}

// Sides says which sides of a merge have a file at a path it left unmerged:
// Ours is the commit that was merged onto (stage 2 of the index), and Theirs
// what was merged in (stage 3), which is the stash when one did not apply.
type Sides struct{ Ours, Theirs bool }

// UnmergedSides is Sides for each unmerged path of the index, relative to the
// toplevel; empty when none is, or git could not say. A path with one side
// alone is a file the other side removed: git writes no conflict markers
// there, and leaves in the working tree the file of the side that has one.
func (r *Repo) UnmergedSides(ctx context.Context) map[string]Sides {
	out, _, err := runGit(ctx, r.git, r.top, "ls-files", "-u", "-z")
	if err != nil {
		return nil
	}
	sides := map[string]Sides{}
	// "<mode> <blob> <stage>", TAB, "<path>", NUL, for each stage a path has.
	for _, entry := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 {
			path = filepath.ToSlash(path)
			side := sides[path]
			side.Ours = side.Ours || f[2] == "2"
			side.Theirs = side.Theirs || f[2] == "3"
			sides[path] = side
		}
	}
	return sides
}

// StoreSnapshot makes snapshot an entry of `git stash list`, under the subject
// git gives an autostash it could not put back.
func (r *Repo) StoreSnapshot(ctx context.Context, snapshot string) error {
	if _, stderr, err := runGit(ctx, r.git, r.top, "stash", "store", "-q", "-m", AutostashSubject, snapshot); err != nil {
		return gitFailed("git stash store: %s", whyFailed(stderr, err))
	}
	return nil
}

// Parent returns the first parent of rev, "" when it has none or does not
// resolve.
func (r *Repo) Parent(ctx context.Context, rev string) string {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--verify", "-q", rev+"^")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// PutBack is what RestorePull did. The paths are relative to the toplevel,
// sorted.
type PutBack struct {
	// Restored are the files put back as the pull found them, and the files of
	// upstream's that it had added and are gone again.
	Restored []string
	// Kept are the files that hold what neither the pull nor this checkout is
	// known to have written, left as they are: somebody wrote them since.
	Kept []string
}

// RestorePull puts the index and the tracked files back as start has them,
// wherever the pull can have changed them. The caller has made sure that no
// rebase is in progress and that the branch is at start.Head or
// start.Released: the pull did not happen, and its files are what is left of
// it.
//
// The uncommitted changes go back from the Snapshot even when git has stored
// its autostash (StashHolding), whose entry then is a second copy of them. Left
// to a `git stash pop`, they would be missing from the board for every command
// until somebody ran it, and a write to one of those files in between would
// meet the pop as a conflict.
//
// A file is put back only when what it holds is the pull's doing: it is gone,
// it is upstream's or HEAD's, it is a beginning of one of those (a write that
// ran out of disk), or git left it unmerged. Anything else was written by
// somebody since, a hand edit in the same moment included, and is Kept.
//
// A file upstream added, which this checkout's index does not name, is removed
// by the same rule, and only when the pull can have written it. It cannot when
// upstream had nothing this checkout lacks (git checks nothing out), when the
// path held something before the pull (start.InTheWay), or when git named the
// file as one in its way: own, which is UntrackedInTheWay's and covers a file
// that appeared after the list was taken. Those are left alone and not named.
// The rule alone took this checkout's empty file for the beginning of
// upstream's and removed it, as it did a file that held upstream's text
// (t-w2zk). With no list (start.Unlisted), every such file is Kept.
//
// What stays out of reach: a file somebody creates where upstream adds one
// while the pull runs, after the list is taken and with git not naming it, that
// is empty, or holds upstream's text or the beginning of it. Nothing tells it
// from a write of git's that ran out of disk, and it goes.
//
// It is safe to run again: it compares before it writes, and a second run
// after a first that failed half-way finishes the rest. An error leaves
// everything it did not get to as it was.
func (r *Repo) RestorePull(ctx context.Context, start PullStart, own ...string) (PutBack, error) {
	var done PutBack
	files, index := start.Head, start.Head
	if start.Snapshot != "" {
		files, index = start.Snapshot, start.Snapshot+"^2"
	}
	// Everything the pull can have written, with the blobs it can have put
	// there: what the two tips differ in, and what was dirty. want is the blob
	// each file goes back to, "" for no file. An upstream that is behind this
	// checkout has nothing git checks out: the tips then differ in this
	// checkout's own commits, and a file one of them removed would read as one
	// upstream added.
	var pulled map[string]treeChange
	if r.MergeBase(ctx, start.Head, start.Onto) != start.Onto {
		var err error
		if pulled, err = r.treeChanges(ctx, start.Head, start.Onto); err != nil {
			return done, err
		}
	}
	within, want := map[string][]string{}, map[string]string{}
	for p, ch := range pulled {
		within[p], want[p] = []string{ch.New, ch.Old}, ch.Old
	}
	// What this checkout had where upstream adds a file: what stood in the way,
	// and the files its own uncommitted changes name.
	ours := map[string]bool{}
	for _, p := range append(slices.Clone(own), start.InTheWay...) {
		ours[p] = true
	}
	if start.Snapshot != "" {
		for _, rev := range []string{start.Snapshot, start.Snapshot + "^2"} {
			dirty, err := r.treeChanges(ctx, start.Head, rev)
			if err != nil {
				return done, err
			}
			for p, ch := range dirty {
				within[p] = append(within[p], ch.Old, ch.New)
				ours[p] = true
				if _, ok := want[p]; !ok {
					want[p] = ch.Old // HEAD's
				}
				if rev == files {
					want[p] = ch.New
				}
			}
		}
	}
	if len(within) == 0 {
		return done, nil
	}
	unmerged := map[string]bool{}
	for _, p := range r.ConflictedPaths(ctx) {
		unmerged[p] = true
	}
	restored := map[string]bool{}

	stale, err := r.differing(ctx, within, "--cached", index)
	if err != nil {
		return done, err
	}
	if len(stale) > 0 {
		if err := r.restore(ctx, "--staged", index, stale); err != nil {
			return done, err
		}
	}
	torn, holds, err := r.tornFiles(ctx, within, want, files)
	if err != nil {
		return done, err
	}
	var back []string
	for _, p := range torn {
		if unmerged[p] || r.pullWrote(ctx, p, holds[p], within[p]) {
			back = append(back, p)
		} else {
			done.Kept = append(done.Kept, p)
		}
	}
	if len(back) > 0 {
		if err := r.restore(ctx, "--worktree", files, back); err != nil {
			return done, err
		}
	}
	// A file upstream added is not in the index any more, or never got there:
	// no diff sees it, and a sync would commit it as this checkout's new file.
	var added []string
	for p, ch := range pulled {
		if ch.Status != 'A' || ours[p] {
			continue
		}
		if _, err := r.lstat(p); err == nil {
			added = append(added, p)
		}
	}
	if len(added) > 0 {
		named, err := r.indexNames(ctx)
		if err != nil {
			return done, err
		}
		added = slices.DeleteFunc(added, func(p string) bool { return named[p] })
		sort.Strings(added)
		holds = r.fileBlobs(ctx, added)
	}
	for _, p := range added {
		if start.Unlisted || !r.pullWrote(ctx, p, holds[p], within[p]) {
			done.Kept = append(done.Kept, p)
			continue
		}
		if err := os.Remove(r.abs(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return done, gitFailed("%v", err)
		}
		restored[p] = true
	}

	// Believe the files, not the exit codes.
	if still, err := r.differing(ctx, within, "--cached", index); err != nil {
		return done, err
	} else if len(still) > 0 {
		return done, gitFailed("the index entry of %s is not back as it was", still[0])
	}
	still, _, err := r.tornFiles(ctx, within, want, files)
	if err != nil {
		return done, err
	}
	for _, p := range still {
		if !slices.Contains(done.Kept, p) {
			return done, gitFailed("%s is not back as it was", p)
		}
	}
	// An index entry alone is not named: git brings an autostash back with
	// nothing staged, and putting that right is no news.
	for _, p := range back {
		restored[p] = true
	}
	for p := range restored {
		done.Restored = append(done.Restored, p)
	}
	sort.Strings(done.Restored)
	sort.Strings(done.Kept)
	return done, nil
}

// tornFiles lists the files of within that do not hold the blob want has for
// them (""  for no file), sorted, and what each holds instead (fileBlobs).
// `git diff <rev>` names the candidates and the files themselves decide: that
// diff reads the working tree through the index, and takes a file the index
// does not name for one that is not there (`git rm --cached`).
func (r *Repo) tornFiles(ctx context.Context, within map[string][]string, want map[string]string, rev string) ([]string, map[string]string, error) {
	differ, err := r.differing(ctx, within, rev)
	if err != nil {
		return nil, nil, err
	}
	holds := r.fileBlobs(ctx, differ)
	var torn []string
	for _, p := range differ {
		_, err := os.Lstat(r.abs(p))
		if gone := errors.Is(err, fs.ErrNotExist); (want[p] == "" && gone) || (want[p] != "" && holds[p] == want[p]) {
			continue
		}
		torn = append(torn, p)
	}
	return torn, holds, nil
}

func (r *Repo) abs(p string) string { return filepath.Join(r.top, filepath.FromSlash(p)) }

// treeChange is one path two trees differ in: the blob on each side ("" where
// a side has no file), git's one-letter status, and whether a file both sides
// have changed its mode.
type treeChange struct {
	Old, New string
	Status   byte
	Mode     bool
}

// treeChanges lists what differs between two commits' trees, by path, with
// rename detection off.
func (r *Repo) treeChanges(ctx context.Context, from, to string) (map[string]treeChange, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "diff", "--raw", "-z", "--no-renames", "--no-abbrev", from, to, "--")
	if err != nil {
		return nil, gitFailed("git diff: %s", whyFailed(stderr, err))
	}
	changes := map[string]treeChange{}
	// ":<mode> <mode> <blob> <blob> <status>", NUL, "<path>", NUL, for each.
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(meta) != 5 || meta[4] == "" {
			return nil, gitFailed("git diff: cannot read %q", fields[i])
		}
		ch := treeChange{Old: meta[2], New: meta[3], Status: meta[4][0]}
		if strings.Trim(ch.Old, "0") == "" {
			ch.Old = ""
		}
		if strings.Trim(ch.New, "0") == "" {
			ch.New = ""
		}
		ch.Mode = ch.Old != "" && ch.New != "" && meta[0] != meta[1]
		changes[filepath.ToSlash(fields[i+1])] = ch
	}
	return changes, nil
}

// differing lists the paths of within that `git diff <args>` names: with
// "--cached", where the index is not rev's tree, and without, where the
// working tree is not. A nil within is every path. Sorted.
func (r *Repo) differing(ctx context.Context, within map[string][]string, args ...string) ([]string, error) {
	out, stderr, err := runGit(ctx, r.git, r.top,
		append(append([]string{"diff", "--name-only", "-z", "--no-renames", "--no-ext-diff"}, args...), "--")...)
	if err != nil {
		return nil, gitFailed("git diff: %s", whyFailed(stderr, err))
	}
	var paths []string
	for _, p := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		p = filepath.ToSlash(p)
		if _, ok := within[p]; ok || (within == nil && p != "") {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths, nil
}

// restore runs `git restore` on paths, from rev: where is "--staged" for the
// index and "--worktree" for the files. A path rev does not have is removed
// there, as restore's default (no overlay) has it.
func (r *Repo) restore(ctx context.Context, where, rev string, paths []string) error {
	args := append([]string{"--literal-pathspecs", "restore", where, "--source=" + rev}, pathspecStdin...)
	if _, stderr, err := runGitStdin(ctx, r.git, r.top, nulList(paths), args...); err != nil {
		return gitFailed("git restore: %s", whyFailed(stderr, err))
	}
	return nil
}

// indexNames is the set of paths the index names.
func (r *Repo) indexNames(ctx context.Context) (map[string]bool, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "ls-files", "-z")
	if err != nil {
		return nil, gitFailed("git ls-files: %s", whyFailed(stderr, err))
	}
	names := map[string]bool{}
	for _, p := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		names[filepath.ToSlash(p)] = true
	}
	return names, nil
}

// fileBlobs returns, for each regular file among paths, the id of the blob a
// commit of it would hold: one `git hash-object`, or the index's answer when a
// file holds a CR (see WorktreeBlobs). A path that is missing from the result
// could not be read.
//
// hash-object alone named a blob no commit holds for a file committed with
// CRLF in a clone under core.autocrlf. RestorePull then took upstream's text
// in such a body for somebody's edit and kept it, and a note this checkout
// had not committed stayed in the stash alone (t-x8t5's review). The index is
// back as the pull found it by the time the files are asked.
func (r *Repo) fileBlobs(ctx context.Context, paths []string) map[string]string {
	var regular []string
	cr := false
	for _, p := range paths {
		// --stdin-paths takes one path a line.
		if info, err := os.Lstat(r.abs(p)); err == nil && info.Mode().IsRegular() && !strings.Contains(p, "\n") {
			regular = append(regular, p)
			cr = cr || holdsCR(r.abs(p))
		}
	}
	if len(regular) == 0 {
		return nil
	}
	if cr {
		blobs, _ := r.indexedBlobs(ctx, regular, false)
		return blobs
	}
	out, _, err := runGitStdin(ctx, r.git, r.top, strings.Join(regular, "\n")+"\n", "hash-object", "--stdin-paths")
	ids := strings.Fields(out)
	if err != nil || len(ids) != len(regular) {
		return nil
	}
	blobs := make(map[string]string, len(regular))
	for i, p := range regular {
		blobs[p] = ids[i]
	}
	return blobs
}

// pullWrote reports whether the file at path holds what a pull leaves there:
// nothing, one of blobs (upstream's, HEAD's, or what this checkout had
// uncommitted, which the autostash takes away and brings back), or the
// beginning of one, which is a write that ran out of disk. holds is the
// file's own blob (fileBlobs). Any failure to tell is a no: the file is then
// kept.
func (r *Repo) pullWrote(ctx context.Context, path, holds string, blobs []string) bool {
	if _, err := os.Lstat(r.abs(path)); errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if holds == "" {
		return false
	}
	if slices.Contains(blobs, holds) {
		return true
	}
	// The blob a commit would hold need not be the one git wrote the file from:
	// under core.autocrlf the index says whether a CRLF is converted (fileBlobs).
	// The file is git's when it is one of blobs as it is, or with its line ends
	// converted and no index asked (t-x8t5's second review).
	for _, args := range [][]string{{"hash-object", "--", path}, {"hash-object", "--no-filters", "--", path}} {
		if out, _, err := runGit(ctx, r.git, r.top, args...); err == nil && slices.Contains(blobs, strings.TrimSpace(out)) {
			return true
		}
	}
	data, err := os.ReadFile(r.abs(path)) // #nosec G304 -- a path git named, under the toplevel
	if err != nil {
		return false
	}
	for _, blob := range blobs {
		if blob == "" {
			continue
		}
		whole, _, err := runGit(ctx, r.git, r.top, "cat-file", "blob", blob)
		if err == nil && len(data) < len(whole) && strings.HasPrefix(whole, string(data)) {
			return true
		}
	}
	return false
}
