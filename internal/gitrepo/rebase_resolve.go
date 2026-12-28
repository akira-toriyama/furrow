// The git calls app.Sync uses to FINISH a rebase that stopped on conflicts
// instead of aborting it: read a conflicted path's three index stages, stage
// a resolution, and continue (or skip an emptied commit). Same contract as the
// rest of the adapter — command assembly and classification only; the merge
// itself is core's, and the resolved bytes reach the work tree through fsstore.

package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// IndexStages returns a conflicted path's three index stages during a stopped
// rebase: base (stage 1, the common ancestor), ours (stage 2 — under a rebase
// that is the UPSTREAM side) and theirs (stage 3 — the local commit being
// replayed). A stage that does not exist (no ancestor for a both-added path; a
// side that deleted it) is nil. path is relative to the work-tree toplevel.
func (r *Repo) IndexStages(ctx context.Context, path string) (base, ours, theirs []byte) {
	stage := func(n int) []byte {
		out, _, err := runGit(ctx, r.git, r.top, "show", ":"+strconv.Itoa(n)+":"+path)
		if err != nil {
			return nil
		}
		return []byte(out)
	}
	return stage(1), stage(2), stage(3)
}

// Stage marks paths resolved (`git add <paths>`): the work-tree content
// becomes the index entry and the conflict stages are cleared. Paths are
// relative to the work-tree toplevel.
func (r *Repo) Stage(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	if _, stderr, err := runGitStdin(ctx, r.git, r.top, nulList(paths), append([]string{"add"}, pathspecStdin...)...); err != nil {
		return said(CommandAdd, stderr, gitFailed("git add: %s", whyFailed(stderr, err)))
	}
	return nil
}

// IndexHasChanges reports whether the index differs from HEAD — during a
// stopped rebase, whether the commit being replayed still changes anything
// once its conflicts are resolved. false means `rebase --continue` would refuse
// ("No changes") and the commit is to be skipped instead. `diff --quiet` exits
// 1 on a difference and 0 on none; any other failure is read as "changes", so
// the continue that follows is what reports it.
func (r *Repo) IndexHasChanges(ctx context.Context) bool {
	_, _, err := runGit(ctx, r.git, r.top, "diff", "--cached", "--quiet")
	return err != nil
}

// gitEditorOff is the environment that makes a rebase step non-interactive:
// GIT_EDITOR outranks core.editor, so an operator's `code --wait` cannot be
// what a sync blocks on.
var gitEditorOff = []string{"GIT_EDITOR=true"}

// ContinueRebase resumes a stopped rebase after its conflicts were staged; the
// commit message is the replayed commit's own. commit.cleanup is pinned to
// strip for the same reason gitConfig pins diff flags: under an operator's
// `commit.cleanup=verbatim` the template git hands the (no-op) editor —
// "# Conflicts:", "# interactive rebase in progress" — would be committed as
// the message. rule is the one the rebase began under (RebaseUpstream): git
// keeps none of it between two commands, and the commits still to be replayed
// need it as the first did. A failure is returned as git-failed; the caller
// probes RebaseInProgress to tell "the next commit conflicted too" from "the
// rebase could not go on".
func (r *Repo) ContinueRebase(ctx context.Context, rule *NoLineMerge) error {
	args := append(rule.config(), "-c", "commit.cleanup=strip", "rebase", "--continue")
	if _, stderr, err := runGitEnv(ctx, r.git, r.top, gitEditorOff, args...); err != nil {
		return said(CommandRebase+" --continue", stderr, gitFailed("git rebase --continue: %s", whyFailed(stderr, err)))
	}
	return nil
}

// SkipRebase drops the commit a stopped rebase is replaying and resumes — for
// a commit whose every change the upstream already carries once its conflicts
// are resolved (`--continue` refuses to record an empty commit). rule is
// ContinueRebase's.
func (r *Repo) SkipRebase(ctx context.Context, rule *NoLineMerge) error {
	args := append(rule.config(), "-c", "commit.cleanup=strip", "rebase", "--skip")
	if _, stderr, err := runGitEnv(ctx, r.git, r.top, gitEditorOff, args...); err != nil {
		return said(CommandRebase+" --skip", stderr, gitFailed("git rebase --skip: %s", whyFailed(stderr, err)))
	}
	return nil
}

// Stages is the id of the blob a conflicted path has in each index stage
// (IndexStages names the three), "" for a stage it lacks: a both-added path
// has no Base, and a side that deleted the path has no blob of its own.
type Stages struct{ Base, Ours, Theirs string }

// Unmerged returns the stages of every conflicted path (`git ls-files -u`),
// keyed by the path relative to the work-tree toplevel. Unlike the best-effort
// reads, it reports a git failure: a caller that settles a path on "this side
// has no file here" must not take a failed read for that answer.
func (r *Repo) Unmerged(ctx context.Context) (map[string]Stages, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "ls-files", "-u", "-z")
	if err != nil {
		return nil, gitFailed("git ls-files -u: %s", whyFailed(stderr, err))
	}
	stages := map[string]Stages{}
	for _, l := range strings.Split(out, "\x00") {
		// "<mode> <oid> <stage>", a tab, the path.
		meta, path, found := strings.Cut(l, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			continue
		}
		path = filepath.ToSlash(path)
		st := stages[path]
		switch fields[2] {
		case "1":
			st.Base = fields[1]
		case "2":
			st.Ours = fields[1]
		case "3":
			st.Theirs = fields[1]
		}
		stages[path] = st
	}
	return stages, nil
}

// BlobsAt is TreeBlobs that reports a git failure instead of reading it as "rev
// has none of the paths", for the caller Unmerged's comment describes.
func (r *Repo) BlobsAt(ctx context.Context, rev string, paths ...string) (map[string]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out, stderr, err := runGit(ctx, r.git, r.top, append([]string{"--literal-pathspecs", "ls-tree", "-z", rev, "--"}, paths...)...)
	if err != nil {
		return nil, gitFailed("git ls-tree %s: %s", rev, whyFailed(stderr, err))
	}
	blobs := map[string]string{}
	for _, l := range strings.Split(out, "\x00") {
		// "<mode> <type> <oid>", a tab, the path.
		meta, path, found := strings.Cut(l, "\t")
		if fields := strings.Fields(meta); found && len(fields) == 3 && fields[1] == "blob" {
			blobs[filepath.ToSlash(path)] = fields[2]
		}
	}
	return blobs, nil
}

// ResolveAs settles a conflicted path the way rev has it, in the index and the
// working tree: rev's file when there is true (`git checkout <rev> -- <path>`,
// so the path's smudge filter and line endings apply as on any checkout), no
// file otherwise (`git rm`). rev is HEAD for the upstream side of a stopped
// rebase.
func (r *Repo) ResolveAs(ctx context.Context, rev, path string, there bool) error {
	args := []string{"--literal-pathspecs", "rm", "-q", "-f", "--", path}
	if there {
		args = []string{"--literal-pathspecs", "checkout", rev, "--", path}
	}
	if _, stderr, err := runGit(ctx, r.git, r.top, args...); err != nil {
		return gitFailed("git %s %s: %s", args[1], path, whyFailed(stderr, err))
	}
	return nil
}

// KeepBoth settles a path both sides added with different bytes by keeping
// both files: the upstream side's stays at path, and the replayed commit's
// goes to other (a path nothing is at). The files are moved by git and by a
// rename, never rewritten here, so a filtered file (git-lfs) stays what its
// checkout made it.
func (r *Repo) KeepBoth(ctx context.Context, path, other string) error {
	if _, stderr, err := runGit(ctx, r.git, r.top, "--literal-pathspecs", "checkout", "--theirs", "--", path); err != nil {
		return gitFailed("git checkout --theirs %s: %s", path, whyFailed(stderr, err))
	}
	if err := os.Rename(filepath.Join(r.top, filepath.FromSlash(path)), filepath.Join(r.top, filepath.FromSlash(other))); err != nil {
		return gitFailed("keep %s as %s: %v", path, other, err)
	}
	if err := r.ResolveAs(ctx, "HEAD", path, true); err != nil {
		return err
	}
	return r.Stage(ctx, other)
}
