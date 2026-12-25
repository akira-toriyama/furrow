// What the pull does about two attached files whose names differ only in upper
// and lower case (core.FoldAssetName). git holds them as two paths, and a disk
// that folds case (macOS, Windows) as one file, whose bytes are those written
// last: git then sees a change nobody made, refuses every later rebase over
// it, and the next auto-commit would publish the wrong bytes (t-57yh). The names
// are compared in git's trees and never on the disk, so a clone on Linux
// settles them for the ones that could not.
//
// The names this checkout has not published are changed BEFORE the rebase, in
// commits made again (ownAssetNames): a rebase that replays the old name
// writes it over upstream's file at some stop, whatever a later commit does.
// Names upstream holds already are met by every checkout of its tip, and are
// settled as soon as the rebase hands over (splitAssetTwins).

package app

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// assetsAt returns the attached files rev holds, on the board and under its
// archive/, as path to blob.
func (s *syncRun) assetsAt(rev string) (map[string]string, error) {
	return s.r.BlobsAt(s.ctx, rev, specJoin(s.spec, "bodies/assets/"), specJoin(s.spec, "archive/bodies/assets/"))
}

// assetTwins groups the paths of trees that a disk which folds case holds as
// one file, each group sorted, and the groups by their first path.
func assetTwins(trees ...map[string]string) [][]string {
	folded := map[string][]string{}
	for _, tree := range trees {
		for p := range tree {
			if key := core.FoldAssetName(p); !slices.Contains(folded[key], p) {
				folded[key] = append(folded[key], p)
			}
		}
	}
	var twins [][]string
	for _, group := range folded {
		if len(group) > 1 {
			sort.Strings(group)
			twins = append(twins, group)
		}
	}
	sort.Slice(twins, func(i, j int) bool { return twins[i][0] < twins[j][0] })
	return twins
}

// foldsCase reports whether the board's disk takes META.JSON for meta.json.
func (s *syncRun) foldsCase() bool {
	lower, err := os.Stat(filepath.Join(s.a.Dir, "meta.json"))
	if err != nil {
		return false
	}
	upper, err := os.Stat(filepath.Join(s.a.Dir, "META.JSON"))
	return err == nil && os.SameFile(lower, upper)
}

func (s *syncRun) abs(p string) string {
	return filepath.Join(s.r.Toplevel(), filepath.FromSlash(p))
}

// ownAssetNames gives each file this checkout attached, and upstream has not
// seen, a name of its own when another file's differs from it only in case: the
// next free name, as a second `attach` in one checkout gets, with its links in
// the bodies.
//
// The commits from the one that added such a file on are taken off the branch
// and made again as one. That is done only to commits of nothing but board
// files, all of them committed; for any other the pull stops here, before the
// rebase, and says how to go on.
func (s *syncRun) ownAssetNames() error {
	up, err := s.assetsAt("@{upstream}")
	if err != nil {
		return err
	}
	s.twins = assetTwins(up)
	here, err := s.assetsAt("HEAD")
	if err != nil {
		return err
	}
	if err := s.refuseHeldTwins(assetTwins(here)); err != nil {
		return err
	}
	keeps := map[string]string{} // the file to rename → the one that keeps the name
	for _, group := range assetTwins(up, here) {
		keep := group[0]
		if i := slices.IndexFunc(group, func(p string) bool { return up[p] != "" }); i >= 0 {
			keep = group[i]
		}
		for _, p := range group {
			if p != keep && up[p] == "" {
				keeps[p] = keep
			}
		}
	}
	if len(keeps) == 0 {
		return nil
	}
	// A name the two sides parted with is no news of this checkout's: upstream
	// has renamed or removed the file since, and the rebase brings that.
	base := s.r.MergeBase(s.ctx, "HEAD", "@{upstream}")
	if base == "" {
		return nil
	}
	parted, err := s.r.BlobsAt(s.ctx, base, slices.Sorted(maps.Keys(keeps))...)
	if err != nil {
		return err
	}
	for p := range parted {
		delete(keeps, p)
	}
	if len(keeps) == 0 {
		return nil
	}
	moves := slices.Sorted(maps.Keys(keeps))

	// How many commits hold one of the files, and whether they can be remade.
	depth, rev := 0, "HEAD"
	var outside []string // what else they hold
	for {
		held, err := s.r.BlobsAt(s.ctx, rev, moves...)
		if err != nil {
			return err
		}
		if len(held) == 0 {
			break
		}
		if _, err := s.r.BlobsAt(s.ctx, rev+"^2", moves...); err == nil {
			outside, rev = append(outside, "a merge"), base
			break
		}
		depth++
		parent := fmt.Sprintf("HEAD~%d", depth)
		for _, ch := range s.r.ChangedFiles(s.ctx, parent, rev, ".") {
			if _, board := underSpec(s.spec, ch.Path); !board {
				outside = appendUnique(outside, ch.Path)
			}
		}
		rev = parent
	}
	paths := map[string]bool{}
	for _, ch := range s.r.ChangedFiles(s.ctx, rev, "HEAD", ".") {
		paths[ch.Path] = true
	}
	changes, err := s.r.DirtyChanges(s.ctx, s.spec)
	if err != nil {
		return err
	}
	dirty := map[string]bool{}
	var edited []string
	for _, ch := range changes {
		dirty[ch.Path] = true
		if paths[ch.Path] {
			edited = append(edited, ch.Path)
		}
	}
	if len(outside) > 0 || len(edited) > 0 {
		return s.refuseAssetRename(twinsClause([]string{keeps[moves[0]], moves[0]}), moves, rev, outside, edited)
	}

	var messages []string
	for range depth {
		sha, message := s.r.HeadMessage(s.ctx)
		if err := s.r.Uncommit(s.ctx, sha); err != nil {
			return err
		}
		if message = strings.TrimSpace(message); !slices.Contains(messages, message) {
			messages = append(messages, message)
		}
	}
	slices.Reverse(messages)
	var renamed []assetRename
	for _, p := range moves {
		n, err := s.renameAsset(p, keeps[p], here, up)
		if err != nil {
			return err
		}
		renamed = append(renamed, n)
		delete(paths, p)
		n.commitPaths(paths, dirty)
	}
	return s.commitRenames(strings.Join(messages, "\n\n"), paths, renamed)
}

// splitAssetTwins gives every file of upstream's that differs only in case
// from another one a name of its own, on top of what the rebase has made: the
// first by name keeps it, so that two clones that do this at once do the same.
// It commits the change, which the push then publishes. staged leaves it in the
// index instead, for the commit that a stopped rebase is replaying to take
// along. split says that it changed something.
//
// On a disk that folds case, one file of the working tree stood for both, and
// git may have removed it with the other's path: each is checked out again,
// and an edit that is neither's text goes back to the one that keeps the name.
// A pull-only sync commits nothing, so there the two stay, with a note.
func (s *syncRun) splitAssetTwins(staged bool) (split bool, err error) {
	if len(s.twins) == 0 {
		return false, nil
	}
	head, err := s.assetsAt("HEAD")
	if err != nil {
		return false, err
	}
	folds := s.foldsCase()
	dirty := map[string]bool{}
	if !staged {
		changes, err := s.r.DirtyChanges(s.ctx, s.spec)
		if err != nil {
			return false, err
		}
		for _, ch := range changes {
			dirty[ch.Path] = true
		}
	}
	paths := map[string]bool{}
	var renamed []assetRename
	var keeps []string
	edits := map[string][]byte{}
	for _, group := range s.twins {
		held := slices.DeleteFunc(slices.Clone(group), func(p string) bool { return head[p] == "" })
		if len(held) == 0 {
			continue
		}
		keep := held[0]
		if s.pullOnly && len(held) > 1 {
			s.a.note("%s", twinsClause(held)+": a plain `furrow sync` gives the second a name of its own")
			continue
		}
		keeps = append(keeps, keep)
		if folds && len(held) > 1 {
			now := s.r.WorktreeBlobs(s.ctx, keep)[keep]
			if now != "" && !slices.ContainsFunc(held, func(p string) bool { return head[p] == now }) {
				if edits[keep], err = os.ReadFile(s.abs(keep)); err != nil { // #nosec G304 -- an attached file of the board this sync is on
					return false, core.Internalf(keep, "read asset: %v", err)
				}
			}
		}
		for _, p := range held[1:] {
			if folds {
				if err := s.r.ResolveAs(s.ctx, "HEAD", p, true); err != nil {
					return false, err
				}
			}
			n, err := s.renameAsset(p, keep, head)
			if err != nil {
				return false, err
			}
			renamed = append(renamed, n)
			paths[p] = true
			n.commitPaths(paths, dirty)
		}
	}
	// The commit comes before the files that keep their names are back: it is
	// given the old name's path, and would find such a file there and add it.
	switch {
	case len(renamed) == 0:
	case staged:
		for _, n := range renamed {
			if err = s.r.Stage(s.ctx, n.Bodies...); err != nil {
				break
			}
			s.a.note("%s", n.disclosure())
		}
	default:
		err = s.commitRenames(DefaultSyncMessage+"\n\n"+syncTrailer(s.ctx, s.a.As, s.r.Toplevel()), paths, renamed)
	}
	for _, keep := range keeps {
		if !folds || s.isThere(keep) {
			continue
		}
		if kerr := s.r.ResolveAs(s.ctx, "HEAD", keep, true); err == nil {
			err = kerr
		}
		if edit, edited := edits[keep]; edited {
			if werr := fsstore.WriteFileAtomic(s.abs(keep), edit); err == nil {
				err = werr
			}
		}
	}
	return len(renamed) > 0, err
}

// splitAtStop is splitAssetTwins at a stopped rebase, whose working tree git
// goes on from only when no tracked file is changed. With nothing in conflict
// the change is a commit of its own, under the ones still to be replayed: a
// disk that folds case stops a rebase there before the first of them, when
// upstream added the second name to one this checkout had.
func (s *syncRun) splitAtStop(conflict bool) (split bool, err error) {
	if s.pullOnly && len(s.twins) > 0 {
		head, err := s.assetsAt("HEAD")
		if err != nil {
			return false, err
		}
		return false, s.refuseHeldTwins(assetTwins(head))
	}
	return s.splitAssetTwins(conflict)
}

// foldedNames returns the names of dir's files by their core.FoldAssetName.
func foldedNames(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, core.Internalf(dir, "read the attached files: %v", err)
	}
	names := make(map[string]string, len(entries))
	for _, e := range entries {
		names[core.FoldAssetName(e.Name())] = e.Name()
	}
	return names, nil
}

func (s *syncRun) isThere(p string) bool {
	_, err := os.Lstat(s.abs(p))
	return err == nil
}

// assetRename is one attached file given another name: Old, which differed
// from Keep only in case, is As now, and its links in Bodies say so.
type assetRename struct {
	Keep, Old, As string
	Bodies        []string
}

func (n assetRename) disclosure() string {
	line := fmt.Sprintf("%s: %s is now %s", twinsClause([]string{n.Keep, n.Old}), n.Old, n.As)
	if len(n.Bodies) > 0 {
		line += ", linked from " + strings.Join(n.Bodies, ", ")
	}
	return line
}

func twinsClause(twins []string) string {
	return strings.Join(twins, " and ") + " differ only in upper and lower case, which many disks hold as one file"
}

// commitPaths adds what the rename wrote to paths, but for a body that had an
// uncommitted edit: it keeps the new link, and stays its author's to publish.
func (n assetRename) commitPaths(paths, dirty map[string]bool) {
	paths[n.As] = true
	for _, b := range n.Bodies {
		if !dirty[b] {
			paths[b] = true
		}
	}
}

// renameAsset moves the attached file p to the next name that no file of trees
// nor of the disk has, in the index and the working tree, and points the links
// the bodies beside it have to p at the new name. The file is moved, never
// rewritten, so a filtered one (git-lfs) stays what its checkout made it. The
// new name goes into the first of trees, for the next call to pass over. That
// tree also says what p's bytes are: a file under a next name that has them is
// the rename a sync did not live to commit, and p goes for that one.
func (s *syncRun) renameAsset(p, keep string, trees ...map[string]string) (assetRename, error) {
	dir, name := path.Split(p)
	there, err := foldedNames(s.abs(dir))
	if err != nil {
		return assetRename{}, err
	}
	taken := map[string]bool{}
	for _, tree := range trees {
		for held := range tree {
			taken[core.FoldAssetName(held)] = true
		}
	}
	as := core.NextAssetName(name, func(cand string) bool {
		if cand == name {
			return true
		}
		have, onDisk := there[core.FoldAssetName(cand)]
		if have == cand && s.r.WorktreeBlobs(s.ctx, dir+cand)[dir+cand] == trees[0][p] {
			return false
		}
		return onDisk || taken[core.FoldAssetName(dir+cand)]
	})
	n := assetRename{Keep: keep, Old: p, As: dir + as}
	trees[0][n.As] = trees[0][p]
	if err := os.Rename(s.abs(p), s.abs(n.As)); err != nil {
		return n, core.Internalf(p, "rename to %s: %v", n.As, err)
	}
	if err := s.r.ResolveAs(s.ctx, "HEAD", p, false); err != nil {
		return n, err
	}
	if err := s.r.Stage(s.ctx, n.As); err != nil {
		return n, err
	}
	bodies := strings.TrimSuffix(dir, "assets/")
	files, err := os.ReadDir(s.abs(bodies))
	if err != nil {
		return n, core.Internalf(p, "read %s: %v", bodies, err)
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".md") {
			continue
		}
		text, err := os.ReadFile(s.abs(bodies + f.Name())) // #nosec G304 -- a body of the board this sync is on
		if err != nil {
			return n, core.Internalf(f.Name(), "read body: %v", err)
		}
		relinked := core.RenameAssetRefs(string(text), name, as)
		if relinked == string(text) {
			continue
		}
		if err := fsstore.WriteFileAtomic(s.abs(bodies+f.Name()), []byte(relinked)); err != nil {
			return n, err
		}
		n.Bodies = append(n.Bodies, bodies+f.Name())
	}
	return n, nil
}

// commitRenames commits the renames and discloses them.
func (s *syncRun) commitRenames(message string, paths map[string]bool, renamed []assetRename) error {
	commit := func() error { return s.r.Commit(s.ctx, message, slices.Sorted(maps.Keys(paths))...) }
	if err := retryTransient(commit, s.sleep, defaultConcurrentWait, s.r.Toplevel()); err != nil {
		return err
	}
	for _, n := range renamed {
		s.a.note("%s", n.disclosure())
	}
	return nil
}

// refuseAssetRename stops the pull before its rebase over commits
// ownAssetNames does not make again: commits that hold more than the board
// (outside), or whose files have changed since (dirty). parent is the commit
// below them.
func (s *syncRun) refuseAssetRename(clash string, moves []string, parent string, outside, dirty []string) error {
	s.p.Conflict = true
	top := core.ShellQuote(s.r.Toplevel())
	msg := clash + ". Sync renames the second, which upstream has not seen, by making the commits that hold it again before " +
		"the rebase, and "
	switch {
	case len(outside) > 0:
		msg += fmt.Sprintf("they hold more than the board (%s): run `git -C %s reset --soft %s`, which leaves what they "+
			"changed staged, then re-run furrow sync. It commits the board's files itself, and the rest is yours to commit again",
			strings.Join(outside, ", "), top, parent)
	case s.pullOnly:
		msg += fmt.Sprintf("this checkout has changed %s since, which --pull-only does not commit: run `furrow sync` instead",
			strings.Join(dirty, ", "))
	default:
		msg += fmt.Sprintf("this checkout has uncommitted edits of %s: run `furrow sync --all-bodies` to publish them too, "+
			"or put them aside and re-run furrow sync", strings.Join(dirty, ", "))
	}
	return &core.Error{
		Code: core.CodeInternal, Kind: core.KindSyncConflict,
		Msg:     msg + ". No rebase is in progress and nothing is stashed, and " + s.intactBeforeRebase(),
		Details: map[string]any{"paths": moves},
	}
}

// refuseHeldTwins stops a pull-only sync on a checkout that holds two files as
// one: git sees an uncommitted change in it that no autostash takes away, and
// would refuse the rebase without a word of why.
func (s *syncRun) refuseHeldTwins(held [][]string) error {
	if !s.pullOnly || len(held) == 0 || !s.foldsCase() {
		return nil
	}
	changes, err := s.r.DirtyChanges(s.ctx, s.spec)
	if err != nil {
		return err
	}
	for _, twins := range held {
		if !slices.ContainsFunc(changes, func(ch gitrepo.Change) bool { return slices.Contains(twins, ch.Path) }) {
			continue
		}
		s.p.Conflict = true
		return &core.Error{
			Code: core.CodeInternal, Kind: core.KindSyncConflict,
			Msg: twinsClause(twins) + ", as this one does. git takes that for an uncommitted change it cannot rebase over, " +
				"and the way out is a commit, which --pull-only does not make: run `furrow sync`, which gives the second a " +
				"name of its own. No rebase is in progress and nothing is stashed, and " + s.intactBeforeRebase(),
			Details: map[string]any{"paths": twins},
		}
	}
	return nil
}

// splitDirtyTwins is splitAssetTwins before the auto-commit, for a checkout
// that holds twins as one file already: that file is dirty with the other
// one's bytes, or gone, and the auto-commit would publish it so. It returns
// changes as they are afterwards.
func (s *syncRun) splitDirtyTwins(changes []gitrepo.Change) ([]gitrepo.Change, error) {
	if !slices.ContainsFunc(changes, func(ch gitrepo.Change) bool {
		return !ch.Untracked && strings.Contains(ch.Path, "bodies/assets/")
	}) || !s.foldsCase() {
		return changes, nil
	}
	here, err := s.assetsAt("HEAD")
	if err != nil {
		return nil, err
	}
	up, err := s.assetsAt("@{upstream}")
	if err != nil {
		return nil, err
	}
	if s.twins = assetTwins(here, up); len(s.twins) == 0 {
		return changes, nil
	}
	if _, err := s.splitAssetTwins(false); err != nil {
		return nil, err
	}
	return s.r.DirtyChanges(s.ctx, s.spec)
}
