// The one read app.Sync makes of a pull that has gone through, to find the
// files git merged by itself: a body both sides wrote never stops the rebase
// (bodies are `merge=union`), so nothing else names it.

package gitrepo

import (
	"context"
	"path/filepath"
	"strings"
)

// MergedFile is one file a commit holds as none of the three commits behind
// it does, with the blob each holds there: Now is that commit's, Fork the one
// of the commit the two sides share, Ours upstream's, and Theirs the one of
// the commit that was replayed onto upstream's — the sides as a rebase names
// them (IndexStages). A commit that has no file there has "".
type MergedFile struct {
	Path                    string
	Now, Fork, Ours, Theirs string
}

// MergedFiles lists the files under pathspecs that now holds differently from
// every one of fork, ours and theirs: what a rebase of theirs onto ours merged
// by content, into a file no side had. A file now holds as one of the three
// does is not listed, as git chose there and merged nothing: one side alone
// changed it, or both made the same change.
//
// The two sides' tips need not differ for a file to be listed. A rebase
// replays theirs one commit at a time, so what an earlier commit of it held
// has met ours too, and can stay in the file after a later commit took it
// back.
//
// It is ONE git process whatever the two sides changed: `git diff <now> <ours>
// <theirs> <fork>` is git's combined diff, which shows only the paths that
// differ from every one of the commits after the first, and its --raw form
// names the four blobs. Two-commit diffs and their intersection say the same
// and cost more processes on every sync that pulls with commits of its own,
// which is nearly always for nothing.
func (r *Repo) MergedFiles(ctx context.Context, now, fork, ours, theirs string, pathspecs ...string) ([]MergedFile, error) {
	args := append([]string{literalPathspecs, "diff", "--raw", "--no-abbrev", "--no-renames", now, ours, theirs, fork, "--"}, pathspecs...)
	out, stderr, err := runGit(ctx, r.git, r.top, args...)
	if err != nil {
		return nil, gitFailed("git diff %s %s %s %s: %s", now, ours, theirs, fork, whyFailed(stderr, err))
	}
	var files []MergedFile
	for _, l := range strings.Split(out, "\n") {
		if f, ok := parseMergedFile(l); ok {
			files = append(files, f)
		}
	}
	return files, nil
}

// parseMergedFile reads one line of a combined raw diff of four commits:
// ":::", a mode for each commit, a blob for each, the status, a tab, the
// path. The blobs are in the order ours, theirs, fork, now: git writes the
// commit named first last, as the "result" it compares the others with. A
// commit that has no file at the path has the zero id there, read as "".
func parseMergedFile(line string) (MergedFile, bool) {
	meta, path, found := strings.Cut(line, "\t")
	fields := strings.Fields(strings.TrimLeft(meta, ":"))
	if !found || !strings.HasPrefix(meta, ":::") || len(fields) != 9 {
		return MergedFile{}, false
	}
	blob := func(id string) string {
		if strings.Trim(id, "0") == "" { // the all-zero id, whatever the repository's hash is
			return ""
		}
		return id
	}
	return MergedFile{Path: filepath.ToSlash(path), Ours: blob(fields[4]), Theirs: blob(fields[5]), Fork: blob(fields[6]), Now: blob(fields[7])}, true
}

// CommitsTouching names the commits to has and from lacks that changed a file
// at one of paths, newest first: one git process (`git rev-list`).
func (r *Repo) CommitsTouching(ctx context.Context, from, to string, paths ...string) ([]string, error) {
	span := from + ".." + to
	out, stderr, err := runGit(ctx, r.git, r.top, append([]string{literalPathspecs, "rev-list", span, "--"}, paths...)...)
	if err != nil {
		return nil, gitFailed("git rev-list %s: %s", span, whyFailed(stderr, err))
	}
	return strings.Fields(out), nil
}
