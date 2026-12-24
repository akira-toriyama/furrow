// What a rebase leaves when it ends before it wrote any state of its own. git
// writes rebase-merge/autostash first; it then resets the working tree, runs
// the pre-rebase hook, and only after that writes head-name, onto and the todo
// list. A git that ends in between leaves a directory holding the autostash
// and nothing else. Two ways, on git 2.54: it is killed there, or another git
// takes .git/index.lock between the stash and the reset ("could not reset
// --hard", exit 128). Nothing is midway, so `git rebase --abort`,
// `--continue` and `--skip` all fail, the last after it has reset the working
// tree, and yet every later rebase is refused for the directory.
//
// Only rebase-merge is looked at. The apply backend has the same window under
// rebase-apply, but the --strategy-option RebaseUpstream passes rules that
// backend out, whatever rebase.backend says.

package gitrepo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const autostashFile = "autostash"

// RebaseLeftover is one such directory, as seen at one moment. Two equal values
// are the same directory, not one that a newer rebase wrote in between.
//
// A rebase that is still running looks exactly like this until it writes its
// state, so a caller must first rule that out. That its own rebase has just
// failed does not: another git's may have begun meanwhile, and be what failed it.
type RebaseLeftover struct {
	Autostash string // the stash commit it took; "" when it ended before writing one
	dir       string
	changed   int64 // the directory's mtime, which moves with every file added or removed
}

// RebaseLeftover reports the leftover in this repository, if there is one.
func (r *Repo) RebaseLeftover(ctx context.Context) (RebaseLeftover, bool) {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--git-path", "rebase-merge")
	if err != nil {
		return RebaseLeftover{}, false
	}
	left := RebaseLeftover{dir: r.absGitPath(out)}
	info, err := os.Stat(left.dir)
	if err != nil {
		return RebaseLeftover{}, false
	}
	left.changed = info.ModTime().UnixNano()
	entries, err := os.ReadDir(left.dir)
	if err != nil || len(entries) > 1 {
		return RebaseLeftover{}, false
	}
	if len(entries) == 1 {
		if entries[0].Name() != autostashFile {
			return RebaseLeftover{}, false
		}
		data, err := os.ReadFile(filepath.Join(left.dir, autostashFile))
		if err != nil {
			return RebaseLeftover{}, false
		}
		left.Autostash = strings.TrimSpace(string(data))
	}
	return left, true
}

// ClearRebaseLeftover removes the leftover without losing what it stashed:
// stashed is true when the autostash became an entry of `git stash list`, and
// false when the working tree and the index already hold all of it. That is the
// common case, because the reset is what usually failed, and an entry for it
// would be a trap: popped later, it merges old text over what was written since.
//
// `git rebase --quit` clears it too, but it deletes the directory whatever is
// in it by then, and ignores a stash it could not store. Here the store comes
// first, and os.Remove refuses a directory that is not empty: should the rebase
// be alive after all, its state stays.
func (r *Repo) ClearRebaseLeftover(ctx context.Context, left RebaseLeftover) (stashed bool, err error) {
	if left.Autostash != "" && !r.holdsStash(ctx, left.Autostash) {
		if _, stderr, err := runGit(ctx, r.git, r.top, "stash", "store", "-q", "-m", AutostashSubject, left.Autostash); err != nil {
			return false, gitFailed("git stash store: %s", firstLine(stderr))
		}
		stashed = true
	}
	for _, p := range []string{filepath.Join(left.dir, autostashFile), left.dir} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return stashed, gitFailed("%v", err)
		}
	}
	return stashed, nil
}

// holdsStash reports whether dropping stash would lose nothing: the index is
// the one it recorded, and each file it changed has the stashed content in the
// working tree. Any failure to tell is a no.
//
// The files are compared through an index of their own, read from the stash.
// Through the repository's, a file the index no longer has (`git rm --cached`)
// reads as deleted while it is there with every stashed byte, and a rebase
// cannot begin over such a file: each sync met the same dead rebase, called
// its autostash unheld, and added one more entry to the stash (t-b8c8).
func (r *Repo) holdsStash(ctx context.Context, stash string) bool {
	if _, _, err := runGit(ctx, r.git, r.top, "diff", "--cached", "--quiet", "--no-ext-diff", stash+"^2"); err != nil {
		return false
	}
	out, _, err := runGit(ctx, r.git, r.top, "diff", "--name-status", "--no-renames", "-z", stash+"^1", stash)
	if err != nil {
		return false
	}
	if out == "" {
		return true // only the index differed from HEAD, and that is still there
	}
	// "<status>", NUL, "<path>", NUL, for each file.
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return false
	}
	var there []string
	for i := 0; i < len(fields); i += 2 {
		if fields[i] != "D" {
			there = append(there, fields[i+1])
			continue
		}
		// A file the stash deleted is not in its index, so the comparison below
		// passes over one that is back.
		if _, err := os.Lstat(filepath.Join(r.top, filepath.FromSlash(fields[i+1]))); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	if len(there) == 0 {
		return true
	}
	dir, err := os.MkdirTemp("", "furrow-stash-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	if _, _, err := runGitEnv(ctx, r.git, r.top, index, "read-tree", stash); err != nil {
		return false
	}
	// `git diff` and not `diff-files`: read-tree leaves no stat data, and only
	// the former then reads the files.
	_, _, err = runGitEnv(ctx, r.git, r.top, index,
		append([]string{"--literal-pathspecs", "diff", "--quiet", "--no-ext-diff", "--"}, there...)...)
	return err == nil
}

// RebaseEnds is what a rebase is begun with: Tip, the commit whose history it
// replays, and Onto, the commit it replays that onto. Two rebases with the same
// ends do the same work.
type RebaseEnds struct{ Tip, Onto string }

// UpstreamRebaseEnds is what a RebaseUpstream called now would begin with:
// HEAD and @{u}. The zero value when either does not resolve.
func (r *Repo) UpstreamRebaseEnds(ctx context.Context) RebaseEnds {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "HEAD", "@{u}")
	revs := strings.Fields(out)
	if err != nil || len(revs) != 2 {
		return RebaseEnds{}
	}
	return RebaseEnds{Tip: revs[0], Onto: revs[1]}
}

// MidwayRebaseEnds reads the ends of the rebase that is midway from its state
// (rebase-merge/orig-head and onto). ok is false when there is none, or it has
// not written both.
func (r *Repo) MidwayRebaseEnds(ctx context.Context) (ends RebaseEnds, ok bool) {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--git-path", "rebase-merge")
	if err != nil {
		return RebaseEnds{}, false
	}
	dir := r.absGitPath(out)
	tip, terr := os.ReadFile(filepath.Join(dir, "orig-head")) // #nosec G304 -- a fixed name in the directory git names
	onto, oerr := os.ReadFile(filepath.Join(dir, "onto"))     // #nosec G304 -- as above
	if terr != nil || oerr != nil {
		return RebaseEnds{}, false
	}
	ends = RebaseEnds{Tip: strings.TrimSpace(string(tip)), Onto: strings.TrimSpace(string(onto))}
	return ends, ends.Tip != "" && ends.Onto != ""
}

// IndexLocked reports whether .git/index.lock is there: a git is writing the
// index or the working tree, or one that was killed left it.
func (r *Repo) IndexLocked(ctx context.Context) bool {
	return r.gitPathExists(ctx, "index.lock")
}

// HasHook reports whether the repository has a hook of that name, as a file or
// from the configuration (`git hook list`, whose failure on a git that does not
// know it reads as "none configured").
func (r *Repo) HasHook(ctx context.Context, name string) bool {
	if r.gitPathExists(ctx, "hooks/"+name) {
		return true
	}
	_, _, err := runGit(ctx, r.git, r.top, "hook", "list", name)
	return err == nil
}

func (r *Repo) gitPathExists(ctx context.Context, name string) bool {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--git-path", name)
	if err != nil {
		return false
	}
	_, err = os.Stat(r.absGitPath(out))
	return err == nil
}
