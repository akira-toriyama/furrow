// The one read app.Sync makes of a pull that has gone through, to find the
// files git merged by itself: a body both sides wrote never stops the rebase
// (bodies are `merge=union`), so nothing else names it.

package gitrepo

import (
	"context"
	"path/filepath"
	"strings"
)

// BothChanged is one file two commits each hold differently from the commit
// they share, with the blob each of the three holds there: Fork is the shared
// commit's, Ours upstream's, and Theirs the one of the commit that is replayed
// onto upstream's — the sides as a rebase names them (IndexStages).
type BothChanged struct {
	Path               string
	Fork, Ours, Theirs string
}

// ChangedOnBoth lists the files under pathspecs that fork, ours and theirs
// all hold, and that ours and theirs each hold differently from fork and from
// each other: what a rebase of theirs onto ours had to merge by content. Two
// sides that made the same change are not listed, as that is nothing to merge.
//
// It is ONE git process whatever the two sides changed: `git diff <fork> <ours>
// <theirs>` is git's combined diff, which shows only the paths that differ from
// every one of the commits after the first, and its --raw form names the three
// blobs. Two two-commit diffs and their intersection say the same and cost a
// second process on every sync that pulls with commits of its own, which is
// nearly always for nothing.
func (r *Repo) ChangedOnBoth(ctx context.Context, fork, ours, theirs string, pathspecs ...string) ([]BothChanged, error) {
	args := append([]string{"diff", "--raw", "--no-abbrev", "--no-renames", fork, ours, theirs, "--"}, pathspecs...)
	out, stderr, err := runGit(ctx, r.git, r.top, args...)
	if err != nil {
		return nil, gitFailed("git diff %s %s %s: %s", fork, ours, theirs, whyFailed(stderr, err))
	}
	var both []BothChanged
	for _, l := range strings.Split(out, "\n") {
		c, ok := parseBothChanged(l)
		if !ok || zeroID(c.Fork) || zeroID(c.Ours) || zeroID(c.Theirs) || c.Ours == c.Theirs {
			continue
		}
		both = append(both, c)
	}
	return both, nil
}

// parseBothChanged reads one line of a combined raw diff of three commits:
// "::<mode> <mode> <mode> <oid> <oid> <oid> <status>", a tab, the path. The
// blobs are in the order ours, theirs, fork: git writes the commit named first
// last, as the "result" it compares the others with. A commit that has no file
// at the path has the zero id there.
func parseBothChanged(line string) (BothChanged, bool) {
	meta, path, found := strings.Cut(line, "\t")
	fields := strings.Fields(strings.TrimLeft(meta, ":"))
	if !found || !strings.HasPrefix(meta, "::") || len(fields) != 7 {
		return BothChanged{}, false
	}
	return BothChanged{Path: filepath.ToSlash(path), Ours: fields[3], Theirs: fields[4], Fork: fields[5]}, true
}

// zeroID reports whether id is the all-zero object id git writes for "no
// file", whatever the repository's hash is.
func zeroID(id string) bool { return strings.Trim(id, "0") == "" }
