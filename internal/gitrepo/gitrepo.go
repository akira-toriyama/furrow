// Package gitrepo is the git subprocess adapter behind furrow's git-touching
// flows: command assembly and error classification for the handful of git
// operations they need, and nothing else.
// It is deliberately a THIN wrapper — no daemon, no state, and no decisions:
// the porcelain it does parse (status -z, diff hunks, stash list, log) comes
// back as plain values for app to judge (see docs/non-goals.md).
//
// Layering: this package shells out to git (its own kind of side effect), so it
// lives beside the store adapters and is driven only through internal/app —
// core never sees it. fsstore remains the only package that touches the store's
// files; gitrepo only ever asks git to move whole commits around.
package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// ErrNonFastForward marks a push rejected because the remote moved ahead, or
// for a reason furrow does not know (classifyPush): `furrow sync` pulls and
// pushes again.
var ErrNonFastForward = errors.New("push rejected")

// ErrRemoteRefused marks a push the remote refused by a rule of its own, such as
// a server hook or branch protection. Pushing the same again gets the same
// answer. The *core.Error in its chain holds the remote's words.
var ErrRemoteRefused = errors.New("push refused by a rule of the remote")

// ErrRemoteUnpack marks a push the remote could not store: its "unpacker
// error", which a repository it may not write gives, and a disk with no room
// left. Pushing the same again gets the same answer until that is put right
// there. The *core.Error in its chain holds what git and the remote said.
var ErrRemoteUnpack = errors.New("push not stored by the remote")

// ErrPushUnresolved marks a push git gave up before it asked the remote,
// because its configuration names no branch to send to (simpleMismatch). The
// *core.Error in its chain names the setting that changes that.
var ErrPushUnresolved = errors.New("push names no branch to send to")

// ErrTransientRace marks a git step that lost a concurrent writer's lock or
// ref race in a shared checkout — a fetch or rebase clobbered by a co-writer's
// fetch, or an add/commit refused while another process holds .git/index.lock.
// The condition self-resolves within a second, so app.Sync retries whatever
// carries it; only a race that outlives the whole budget is reported, as a
// likely-stale lock. It was once fetch-only (ErrTransientFetchRace), which
// left the auto-commit stage returning a raw, non-retryable git-failed for
// the very index.lock the stale-lock guidance names (t-cdx9).
var ErrTransientRace = errors.New("git: transient concurrent-writer lock/ref race")

// ErrRebaseAlreadyInProgress marks a RebaseUpstream that git refused to START
// because another rebase or `git am` was already midway: nothing was rebased,
// stashed or written, and the operation in progress belongs to whoever
// started it. A caller must not settle or abort it (t-z704).
var ErrRebaseAlreadyInProgress = errors.New("git: another rebase or am is already in progress")

// ErrNothingToCommit is Commit's answer when the pathspecs hold no change
// against HEAD by the time `git commit` runs: a co-writer in the same checkout
// committed them first (two syncs racing, autocommits in parallel). The
// change IS published — just not by this call — so the caller reports
// committed=false and carries on; git's own exit 1 for it carries no stderr,
// which the transient-race classifier could never match (t-4jcj).
var ErrNothingToCommit = errors.New("git: nothing to commit for these paths")

// ErrStopped marks a fetch or a push that ran past the limit its caller gave
// and was stopped (runGitLimited). What a stopped push sent is unknown: the
// remote may have taken it before it stopped answering.
var ErrStopped = errors.New("git: stopped at its time limit")

// gitFailed classifies a failed git invocation (KindGitFailed, exit 3). The
// message names the command and relays git's own words; there is no finer
// class because the remedy is always "read what git said" — the failures a
// caller can act on mechanically (conflict, push race, stale lock) are
// re-classified by app.Sync into their own kinds before they reach a consumer.
func gitFailed(format string, a ...any) *core.Error {
	return &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed, Msg: fmt.Sprintf(format, a...)}
}

// Repo drives git inside one working tree (the repo enclosing a .furrow board).
type Repo struct {
	git  string // resolved git binary
	top  string // absolute path of the work-tree toplevel
	spec string // the directory Open was given, relative to top (DirSpec)

	// Again is the sync that a message with a way on names as the command to run
	// again, in backticks: the plain one, unless the sync that opened this Repo
	// is another (app's syncRun.again).
	Again string
}

// Open locates the git repository enclosing dir (typically the .furrow
// directory itself). A dir outside any git work tree is a validation error
// (exit 2): sync is meaningless there and the fix — `git init` or moving the
// board — is the caller's.
func Open(ctx context.Context, dir string) (*Repo, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, &core.Error{
			Code: core.CodeInternal,
			Kind: core.KindGitMissing,
			Msg:  fmt.Sprintf("git not found on PATH: %v", err),
		}
	}
	out, stderr, err := runGit(ctx, git, dir, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return nil, &core.Error{
			Code: core.CodeValidation,
			Kind: core.KindNoGitRepo,
			Msg:  fmt.Sprintf("%s is not inside a git repository (sync is a git wrapper): %s", dir, whyFailed(stderr, err)),
		}
	}
	// One line each: the toplevel, then the prefix ("" at the toplevel).
	top, prefix, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	spec := strings.TrimSuffix(strings.TrimSuffix(prefix, "\r"), "/")
	if spec == "" {
		spec = "."
	}
	return &Repo{git: git, top: strings.TrimSpace(top), spec: spec, Again: "`furrow sync`"}, nil
}

// Toplevel returns the work-tree root the repo was resolved to.
func (r *Repo) Toplevel() string { return r.top }

// DirSpec returns the directory Open was given, relative to the toplevel
// ("." for the toplevel itself) — the pathspec the sync flow scopes
// `git status/add/commit` to, and the prefix of every path git prints for
// it. It is git's own answer (rev-parse --show-prefix), not a string sum of
// the two paths: a name the disk keeps decomposed (NFD, as Finder writes
// "プロジェクト") is printed precomposed (NFC) by a git with
// core.precomposeUnicode, the macOS default, so a prefix spelled as the
// caller spelled the directory matched none of git's paths, and sync
// committed nothing while saying pushed (t-re4r). git also resolves the
// symlinks itself (/var → /private/var on macOS).
func (r *Repo) DirSpec() string { return r.spec }

// MidOperation reports a git operation already in progress — a rebase, merge,
// cherry-pick, revert, or bisect. sync must refuse to start on top of one
// (pre-flight), never try to be clever: its auto-commit would `git add` the
// board into the operator's half-finished operation, and the eventual
// `--continue` would absorb the shards into the foreign commit (measured with a
// conflicted cherry-pick before cherry-pick/revert were probed here).
func (r *Repo) MidOperation(ctx context.Context) (string, bool) {
	// One call of git for all of them: a sync asks this before it fetches and
	// again at every turn, and waits on it while another writer rebases.
	ops := []string{"rebase", "rebase", "merge", "cherry-pick", "revert", "bisect"}
	for i, path := range r.gitPaths(ctx, "rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG") {
		if _, err := os.Stat(path); err == nil {
			return ops[i], true
		}
	}
	return "", false
}

// RebaseInProgress reports whether a rebase (merge- or apply-backed) is midway.
func (r *Repo) RebaseInProgress(ctx context.Context) bool {
	for _, path := range r.gitPaths(ctx, "rebase-merge", "rebase-apply") {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// RebasingBranch is the branch a rebase in progress took HEAD off and puts it
// back on when it ends (the head-name in its state): the branch the checkout
// is on, for whoever looks while HEAD is detached. "" when no rebase is midway,
// when it has not written its state yet, and when it rebases a detached HEAD.
func (r *Repo) RebasingBranch(ctx context.Context) string {
	for _, path := range r.gitPaths(ctx, "rebase-merge/head-name", "rebase-apply/head-name") {
		name, err := os.ReadFile(path) // #nosec G304 -- a fixed name in the directory git names
		if err != nil {
			continue
		}
		branch, ok := strings.CutPrefix(strings.TrimSpace(string(name)), "refs/heads/")
		if !ok {
			return ""
		}
		return branch
	}
	return ""
}

// HasUnmerged reports whether the index holds unmerged entries, from the
// index alone: ConflictedPaths names them, and compares the working tree to
// do it.
func (r *Repo) HasUnmerged(ctx context.Context) bool {
	out, _, err := runGit(ctx, r.git, r.top, "ls-files", "--unmerged")
	return err == nil && strings.TrimSpace(out) != ""
}

// Change is one dirty path under a pathspec (from git status --porcelain): its
// slash-form path relative to the work-tree toplevel, and whether git sees it as
// untracked (a brand-new file, "??"). It is what lets app.Sync tell a
// machine-written shard from a hand-edited body and scope the auto-commit.
type Change struct {
	Path      string
	Untracked bool
	Deleted   bool // gone from the working tree (staged or not): a removal to publish
}

// DirtyChanges enumerates the working-tree changes under pathspec — the guard
// that keeps a no-op sync from creating an empty commit, and the listing that
// tells app WHAT changed. Each entry is tagged untracked-or-not and the slice is
// sorted by path for deterministic output. Porcelain parsing stays here, in the
// adapter, so app never sees git's wire format (layer rule).
func (r *Repo) DirtyChanges(ctx context.Context, pathspec string) ([]Change, error) {
	// -uall is load-bearing, not tidiness: git's DEFAULT collapses a wholly-untracked
	// directory to one "?? .furrow/bodies/" entry, so on a board whose bodies/ has no
	// tracked file yet (a fresh one — git cannot track an empty dir), every body is
	// hidden behind the directory. The caller classifies paths (body vs machine-written
	// shard) to decide what to commit and what to check, and a directory is neither: the
	// bodies would be committed while being counted as no body at all — invisible to
	// committed_bodies AND to the conflict-marker guard. Enumerate files, always.
	//
	// -z makes every path literal: the line format C-quotes a path with a
	// space, a quote or a non-ASCII byte (core.quotepath only covers the last),
	// and the quoted spelling then matched no classifier and surfaced verbatim
	// in foreign_files. --no-renames keeps one record per path — a rename's
	// "new\0orig" pair under -z would otherwise read as a stray second entry —
	// and the callers want exactly that: a moved body is a deletion to publish
	// and an addition to classify.
	out, stderr, err := runGit(ctx, r.git, r.top, literalPathspecs, "status", "--porcelain", "-z", "--no-renames", "-uall", "--", pathspec)
	if err != nil {
		return nil, gitFailed("git status: %s", whyFailed(stderr, err))
	}
	changes := []Change{} // [] not null, matching the store's slice style
	for l := range strings.SplitSeq(out, "\x00") {
		if len(l) < 4 { // each record is "XY path"
			continue
		}
		path := l[3:]
		changes = append(changes, Change{Path: filepath.ToSlash(path), Untracked: l[0] == '?' && l[1] == '?', Deleted: l[0] == 'D' || l[1] == 'D'})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, nil
}

// Ignored enumerates the files under pathspec that an ignore rule keeps out of
// git, which DirtyChanges leaves out: nothing commits them, and git status does
// not say so. A file git tracks is not among them, whatever the rules say.
func (r *Repo) Ignored(ctx context.Context, pathspec string) ([]Change, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, literalPathspecs, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--", pathspec)
	if err != nil {
		return nil, gitFailed("git ls-files: %s", whyFailed(stderr, err))
	}
	ignored := []Change{}
	for path := range strings.SplitSeq(out, "\x00") {
		if path != "" {
			ignored = append(ignored, Change{Path: path, Untracked: true})
		}
	}
	return ignored, nil
}

// Head returns HEAD's full sha, or "" when it cannot be resolved (no commits
// yet, or a cancelled ctx). Best-effort by the same contract as ChangedFiles: its
// only callers are display reads that must never fail a sync.
func (r *Repo) Head(ctx context.Context) string {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// FileChange is one path a commit range touched: git's one-letter status
// ('A'dded, 'M'odified, 'D'eleted) and the slash-form path relative to the
// work-tree toplevel. The parse stays here, in the adapter, so app never sees
// diff wire format.
type FileChange struct {
	Status byte
	Path   string
}

// ChangedFiles returns the paths whose content differs between the two
// commits, restricted to pathspec — a TREE diff (two-dot), so it answers "what
// is different" even when from is no longer an ancestor of to (a rebase moved
// it aside). --no-renames keeps every change a plain A/M/D: furrow's shards
// are keyed by frozen ids, so a "rename" here could only be git's similarity
// heuristic pairing two unrelated shards. Best-effort display read: any
// failure returns nil.
func (r *Repo) ChangedFiles(ctx context.Context, from, to, pathspec string) []FileChange {
	out, _, err := runGit(ctx, r.git, r.top, literalPathspecs, "diff", "--name-status", "-z", "--no-renames", from+".."+to, "--", pathspec)
	if err != nil {
		return nil
	}
	var changes []FileChange
	for status, path := range diffEntries(out) {
		if status != "" {
			changes = append(changes, FileChange{Status: status[0], Path: path})
		}
	}
	return changes
}

// diffEntries reads a `git diff -z` listing that says something of each path
// (--name-status, --raw): what it says, NUL, the slash-form path, NUL. In the
// line format git quotes a path that holds a quote, a backslash or a control
// character, and under a board directory of such a name no path read from it
// was one of the board: what a pull brought in went unsaid, and so did the
// occurrence a close had minted (t-rxzd).
func diffEntries(out string) iter.Seq2[string, string] {
	return func(yield func(said, path string) bool) {
		fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
		for i := 0; i+1 < len(fields); i += 2 {
			if !yield(fields[i], filepath.ToSlash(fields[i+1])) {
				return
			}
		}
	}
}

// FileAt returns the file's bytes as of rev (`git show rev:path`; path is
// relative to the work-tree toplevel), or nil when the rev or path does not
// resolve. Same best-effort contract as ChangedFiles.
func (r *Repo) FileAt(ctx context.Context, rev, path string) []byte {
	out, _, err := runGit(ctx, r.git, r.top, "show", rev+":"+path)
	if err != nil {
		return nil
	}
	return []byte(out)
}

// BlobChange is one path that differs between two commits, with the id of the
// blob the later one holds there ("" for a deletion).
type BlobChange struct {
	Status byte
	Path   string
	Blob   string
}

// ChangedBlobs is ChangedFiles over several pathspecs in one diff that also
// names the blob `to` holds at each path (`git diff --raw`), so a caller that
// has to READ what a side added can ask for it by object id (Blobs). Asking by
// rev:path makes git walk the directory's whole tree once per name: on a board
// of thousands of bodies that walk, not the process count, was what 300 added
// tasks still cost. Same tree-diff semantics, --no-renames and best-effort
// contract as ChangedFiles.
func (r *Repo) ChangedBlobs(ctx context.Context, from, to string, pathspecs ...string) []BlobChange {
	args := append([]string{literalPathspecs, "diff", "--raw", "-z", "--no-abbrev", "--no-renames", from + ".." + to, "--"}, pathspecs...)
	out, _, err := runGit(ctx, r.git, r.top, args...)
	if err != nil {
		return nil
	}
	var changes []BlobChange
	for meta, path := range diffEntries(out) {
		// ":<mode> <mode> <oid> <oid> <status>"
		fields := strings.Fields(meta)
		if len(fields) != 5 {
			continue
		}
		c := BlobChange{Status: fields[4][0], Path: path}
		if c.Status != 'D' {
			c.Blob = fields[3]
		}
		changes = append(changes, c)
	}
	return changes
}

// Blobs returns the bytes behind each name from ONE git process (`git
// cat-file --batch`), keyed by the name as given: an object id (ChangedBlobs),
// or anything git resolves to a blob, such as rev:path. For a read whose
// count grows with what a side added — a FileAt per path is a process per
// path (measured: 300 added tasks put 2 s on a sync). A name git cannot
// resolve, or one that is no blob, is absent from the map. Same best-effort
// contract as FileAt: a git failure returns nil, and output that does not
// parse ends the read with what came before it.
func (r *Repo) Blobs(ctx context.Context, names []string) map[string][]byte {
	if len(names) == 0 {
		return nil
	}
	out, _, err := runGitStdin(ctx, r.git, r.top, strings.Join(names, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return nil
	}
	blobs := make(map[string][]byte, len(names))
	for _, name := range names {
		header, rest, found := strings.Cut(out, "\n")
		if !found {
			break
		}
		out = rest
		// A name git cannot resolve answers "<name> missing" and no payload;
		// the name may hold spaces, so the suffix is the test.
		if strings.HasSuffix(header, " missing") {
			continue
		}
		// "<oid> <type> <size>", then the bytes and one newline.
		fields := strings.Fields(header)
		if len(fields) != 3 {
			break
		}
		size, serr := strconv.Atoi(fields[2])
		if serr != nil || size < 0 || size >= len(out) {
			break
		}
		if fields[1] == "blob" {
			blobs[name] = []byte(out[:size])
		}
		out = out[size+1:]
	}
	return blobs
}

// WorktreeBlobs returns, for each file that is there, the id of the blob a
// commit of it would hold, keyed by the path as given, relative to the
// work-tree toplevel. Hashing the bytes here would name another blob than git
// under core.autocrlf or in a sha256 repository. Same best-effort contract as
// ChangedFiles. No object is written.
//
// `git hash-object` answers when no file holds a CR: it runs the path's clean
// filter as `git add` does, and no end-of-line conversion changes such a file.
// It reads no index, though, and whether git turns a CRLF into LF can depend
// on the index: under core.autocrlf, a file whose blob there holds a CRLF is
// committed as it is. hash-object named the converted blob for it, which no
// commit of the file holds, so a body committed with CRLF read as changed in
// a core.autocrlf clone while `git status` was empty: sync never rewrote a
// body both sides wrote there, and the record of a body furrow wrote never
// ended (t-x8t5). With a CR in any file, the index is asked (indexedBlobs).
func (r *Repo) WorktreeBlobs(ctx context.Context, paths ...string) map[string]string {
	var present []string
	cr := false
	for _, p := range paths {
		full := filepath.Join(r.top, filepath.FromSlash(p))
		if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() {
			present = append(present, p)
			cr = cr || holdsCR(full)
		}
	}
	if len(present) == 0 {
		return nil
	}
	if cr {
		blobs, _ := r.indexedBlobs(ctx, present, false)
		return blobs
	}
	out, _, err := runGit(ctx, r.git, r.top, append([]string{"hash-object", "--"}, present...)...)
	ids := strings.Fields(out)
	if err != nil || len(ids) != len(present) {
		return nil
	}
	blobs := make(map[string]string, len(present))
	for i, p := range present {
		blobs[p] = ids[i]
	}
	return blobs
}

// WorktreeTexts returns, for each file that is there, the bytes a commit of it
// would hold, keyed like WorktreeBlobs: the file as git stores it, which is
// the form every blob of a commit is read in. A checkout under core.autocrlf
// holds CRLF where the blob has LF, and a line of the file is then no line of
// the blob. The objects are written, as the commit would write them.
func (r *Repo) WorktreeTexts(ctx context.Context, paths ...string) map[string][]byte {
	var present []string
	for _, p := range paths {
		if info, err := os.Stat(filepath.Join(r.top, filepath.FromSlash(p))); err == nil && info.Mode().IsRegular() {
			present = append(present, p)
		}
	}
	if len(present) == 0 {
		return nil
	}
	_, texts := r.indexedBlobs(ctx, present, true)
	return texts
}

// holdsCR reports whether the file at path holds a CR byte. A file that cannot
// be read holds none: git says what it makes of that one.
func holdsCR(path string) bool {
	f, err := os.Open(path) // #nosec G304 -- a path of the working tree, which the caller named
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 32<<10)
	for {
		n, err := f.Read(buf)
		if bytes.IndexByte(buf[:n], '\r') >= 0 {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// indexedBlobs is the blob `git add` would put into the index for each of
// paths, files that are there: its id, and with store its bytes too. The
// adding is done in a scratch copy of the index (scratchIndex), by `git
// update-index`, which converts a file as `git add` does, with the index in
// hand. Without store it writes no object (--info-only).
func (r *Repo) indexedBlobs(ctx context.Context, paths []string, store bool) (ids map[string]string, texts map[string][]byte) {
	env, done, ok := r.scratchIndex(ctx)
	if !ok {
		return nil, nil
	}
	defer done()
	args := []string{"update-index", "--add"}
	if !store {
		args = append(args, "--info-only")
	}
	if _, _, err := runGitWith(ctx, r.git, r.top, env, nulList(paths)+"\x00", append(args, "-z", "--stdin")...); err != nil {
		return nil, nil
	}
	out, _, err := runGitEnv(ctx, r.git, r.top, env, append([]string{literalPathspecs, "ls-files", "-s", "-z", "--"}, paths...)...)
	if err != nil {
		return nil, nil
	}
	ids = make(map[string]string, len(paths))
	for entry := range strings.SplitSeq(out, "\x00") {
		// "<mode> <blob> <stage>", a tab, the path.
		meta, path, found := strings.Cut(entry, "\t")
		if f := strings.Fields(meta); found && len(f) == 3 && f[2] == "0" {
			ids[filepath.ToSlash(path)] = f[1]
		}
	}
	if !store {
		return ids, nil
	}
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, id)
	}
	blobs := r.Blobs(ctx, names)
	texts = make(map[string][]byte, len(ids))
	for p, id := range ids {
		if data, read := blobs[id]; read {
			texts[p] = data
		}
	}
	return ids, texts
}

// scratchIndex copies the index to a file beside it, and returns the
// environment that has git use the copy and the func that removes it: what git
// then adds changes neither the index nor the working tree. Beside the index,
// since a split index names its shared file relative to itself. ok is false
// when there is no index to copy, or no copy can be written.
func (r *Repo) scratchIndex(ctx context.Context) (env []string, done func(), ok bool) {
	out, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--git-path", "index")
	if err != nil {
		return nil, nil, false
	}
	index := r.absGitPath(out)
	current, err := os.ReadFile(index) // #nosec G304 -- the repository's own index
	if err != nil {
		return nil, nil, false
	}
	scratch, err := os.CreateTemp(filepath.Dir(index), "furrow-index-*")
	if err != nil {
		return nil, nil, false
	}
	done = func() { _ = os.Remove(scratch.Name()) }
	_, werr := scratch.Write(current)
	if cerr := scratch.Close(); werr != nil || cerr != nil {
		done()
		return nil, nil, false
	}
	return []string{"GIT_INDEX_FILE=" + scratch.Name()}, done, true
}

// TreeBlobs returns the id of the blob rev holds at each path it has one at
// (`git ls-tree`), keyed like WorktreeBlobs. Same best-effort contract.
func (r *Repo) TreeBlobs(ctx context.Context, rev string, paths ...string) map[string]string {
	if len(paths) == 0 {
		return nil
	}
	out, _, err := runGit(ctx, r.git, r.top, append([]string{literalPathspecs, "ls-tree", "-z", rev, "--"}, paths...)...)
	if err != nil {
		return nil
	}
	blobs := map[string]string{}
	for l := range strings.SplitSeq(out, "\x00") {
		// "<mode> <type> <oid>", a tab, the path.
		meta, path, found := strings.Cut(l, "\t")
		if fields := strings.Fields(meta); found && len(fields) == 3 && fields[1] == "blob" {
			blobs[filepath.ToSlash(path)] = fields[2]
		}
	}
	return blobs
}

// HadBlob reports whether a commit HEAD reaches put blob at path (`git log
// --find-object`). A failure to tell is a no.
func (r *Repo) HadBlob(ctx context.Context, path, blob string) bool {
	out, _, err := runGit(ctx, r.git, r.top, literalPathspecs, "log", "-1", "--format=%H", "--find-object="+blob, "HEAD", "--", path)
	return err == nil && strings.TrimSpace(out) != ""
}

// WorktreeTree names, as a tree object, what the working tree holds under
// pathspec on top of the index: its changes, removals and the untracked files
// no ignore rule covers, as `git add -A -- pathspec` would stage them. The
// adding is done in a scratch copy of the index, so neither the index nor the
// working tree is touched; the objects of the changed files are written, as
// the commit of them would have.
//
// The tree reads like a rev wherever one is only read (FileAt, ChangedBlobs,
// Blobs): it is how a caller that compares "this checkout" with another side
// sees writes no commit holds. "" when git cannot build it (an index with
// unmerged entries, no index to copy), which a caller takes as "ask HEAD".
func (r *Repo) WorktreeTree(ctx context.Context, pathspec string) string {
	env, done, ok := r.scratchIndex(ctx)
	if !ok {
		return ""
	}
	defer done()
	if _, _, err := runGitEnv(ctx, r.git, r.top, env, literalPathspecs, "add", "-A", "--", pathspec); err != nil {
		return ""
	}
	tree, _, err := runGitEnv(ctx, r.git, r.top, env, "write-tree")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(tree)
}

// MergeBase returns the full sha of the two revs' best common ancestor (`git
// merge-base a b`) — the point two sides of a diverged branch last agreed on,
// and so the `from` that makes ChangedFiles answer "what did THIS side do" —
// or "" when they share no history or either does not resolve. Same
// best-effort contract as ChangedFiles.
func (r *Repo) MergeBase(ctx context.Context, a, b string) string {
	out, _, err := runGit(ctx, r.git, r.top, "merge-base", a, b)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Commit stages and commits ONLY the given pathspecs (`git add <p>...` then
// `git commit -m <msg> <p>...`), so other dirty files in the board repo —
// notes, drafts, or a co-located operator's uncommitted body — are never swept
// into a sync commit. app.Sync passes an explicit, class-filtered path set
// (machine-written shards always; hand-edited bodies only when new or opted in).
// An empty pathspec set is a no-op (no empty commit). Both read the paths on
// stdin (pathspecStdin), and both read each as the path itself
// (literalPathspecs). A step git or a hook refused carries all that was
// printed in its details (said).
func (r *Repo) Commit(ctx context.Context, message string, pathspecs ...string) error {
	if len(pathspecs) == 0 {
		return nil
	}
	// Only paths still present in the working tree are `git add`ed: a path
	// that is gone (a shard `furrow rm` deleted, a store a rebuild emptied)
	// is refused by add as "did not match any files" once its deletion is
	// staged, while `git commit <path>` records the removal either way —
	// measured 2026-09-24, when the first deleted shard killed every sync.
	var present []string
	for _, p := range pathspecs {
		if _, err := os.Stat(filepath.Join(r.top, filepath.FromSlash(p))); err == nil {
			present = append(present, p)
		}
	}
	// Both steps take the index lock, so both can lose it to a co-writer in a
	// shared checkout — classified exactly as the pull's fetch is, so the
	// caller retries instead of surfacing a terminal git-failed.
	if len(present) > 0 {
		if _, stderr, err := runGitStdin(ctx, r.git, r.top, nulList(present), append([]string{literalPathspecs, "add"}, pathspecStdin...)...); err != nil {
			if isTransientRace(stderr) {
				return fmt.Errorf("%w: git add: %s", ErrTransientRace, whyFailed(stderr, err))
			}
			return said(CommandAdd, stderr, gitFailed("git add: %s", whyFailed(stderr, err)))
		}
	}
	if _, stderr, err := runGitStdin(ctx, r.git, r.top, nulList(literalEach(pathspecs)), append([]string{"commit", "-q", "-m", message}, pathspecStdin...)...); err != nil {
		if isTransientRace(stderr) {
			return fmt.Errorf("%w: git commit: %s", ErrTransientRace, whyFailed(stderr, err))
		}
		if r.cleanAgainstHead(ctx, pathspecs) {
			return ErrNothingToCommit
		}
		return said(CommandCommit, stderr, gitFailed("git commit: %s", whyFailed(stderr, err)))
	}
	return nil
}

// The Command… constants name the git command whose output a failure carries in
// its details (said).
const (
	CommandFetch  = "git fetch"
	CommandAdd    = "git add"
	CommandCommit = "git commit"
	CommandRebase = "git rebase"
	CommandPush   = "git push"
)

// said puts all that a failed command printed into e's details, under "stderr",
// beside the command's name: a hook's reason is as long as its author made it,
// an ssh says why it was refused below what it warned of, and the message holds
// one line. For a commit the message becomes the end of it (lastWords): a hook
// of the repository refuses with words of its own, which git sends to stderr
// whichever stream the hook wrote to, and the first line of those was often
// only what the hook set out to check.
func said(command, output string, e *core.Error) *core.Error {
	all := strings.TrimSpace(output)
	if all == "" {
		return e
	}
	e.Details = map[string]any{"command": command, "stderr": all}
	if command == CommandCommit {
		e.Msg = command + ": " + lastWords(all)
	}
	return e
}

// pathspecStdin makes `git add` and `git commit` (both since git 2.25) read
// their paths on stdin, as nulList writes them. As arguments they stopped a
// board's first sync of 50,000 files: the system starts no program with more
// than about 1 MB of arguments on macOS, and 2 MB on Linux (t-pfkj).
var pathspecStdin = []string{"--pathspec-from-file=-", "--pathspec-file-nul"}

// literalPathspecs, before git's subcommand, makes git read every path it is
// given as that path and nothing else. git reads a path as a pattern: the board
// `b [1]/.furrow` takes in a board `b 1/.furrow` beside it, and a sync of the
// first committed and pushed what the second had not published (t-rxzd). It is
// given to every command that takes a path of the board, but for `git commit`:
// git passes the option on to the hooks it runs, as GIT_LITERAL_PATHSPECS=1,
// where a hook's own `git diff --cached -- '*.go'` then matches no file and
// passes what it was to judge (measured on git 2.56.1, 2026-12-30). The commit
// marks each path instead (literalEach), which no hook inherits.
const literalPathspecs = "--literal-pathspecs"

// literalEach is paths, each marked to be read as the path itself: what
// literalPathspecs does for a whole command, said path by path.
func literalEach(paths []string) []string {
	marked := make([]string, len(paths))
	for i, p := range paths {
		marked[i] = ":(literal)" + p
	}
	return marked
}

func nulList(paths []string) string { return strings.Join(paths, "\x00") }

// CommitAside commits the files at paths, relative to the toplevel, as the
// working tree has them, on top of HEAD: a commit its caller takes back
// (Uncommit, Unstage), authored at the time given. No hook of the
// repository's judges or rewords it, and it is not signed. `git commit
// --no-verify` would still run prepare-commit-msg and post-commit, and git 2.54
// runs the hooks a configuration names with core.hooksPath pointing nowhere, so
// it is made with `git commit-tree`, which runs none (measured).
//
// The commit is made from an index of its own, and only then does the
// repository's follow and the branch move: a failure leaves the files, the
// index and the branch as they were. It is ErrTransientRace for a lock another
// git holds, and ErrNothingToCommit when HEAD has the files as they are.
func (r *Repo) CommitAside(ctx context.Context, message string, at time.Time, paths []string) error {
	dir, err := os.MkdirTemp("", "furrow-aside-")
	if err != nil {
		return gitFailed("an index for a commit: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	aside := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	step := func(env []string, stdin string, args ...string) (string, error) {
		out, stderr, err := runGitWith(ctx, r.git, r.top, env, stdin, args...)
		if err == nil {
			return strings.TrimSpace(out), nil
		}
		command := "git " + args[0]
		if isTransientRace(stderr) {
			return "", fmt.Errorf("%w: %s: %s", ErrTransientRace, command, whyFailed(stderr, err))
		}
		return "", said(command, stderr, gitFailed("%s: %s", command, whyFailed(stderr, err)))
	}
	// A path that is gone is taken out of the index, which `git add` refuses for
	// one the index no longer has.
	take := func(env []string) error {
		_, err := step(env, nulList(paths)+"\x00", "update-index", "--add", "--remove", "-z", "--stdin")
		return err
	}
	head, err := step(nil, "", "rev-parse", "HEAD", "HEAD^{tree}")
	if err != nil {
		return err
	}
	head, was, _ := strings.Cut(head, "\n")
	if _, err := step(aside, "", "read-tree", head); err != nil {
		return err
	}
	if err := take(aside); err != nil {
		return err
	}
	tree, err := step(aside, "", "write-tree")
	if err != nil {
		return err
	}
	if tree == was {
		return ErrNothingToCommit
	}
	commit, err := step([]string{fmt.Sprintf("GIT_AUTHOR_DATE=@%d %s", at.Unix(), at.Format("-0700"))}, message, "commit-tree", "-p", head, tree)
	if err != nil {
		return err
	}
	if err := take(nil); err != nil {
		return err
	}
	if _, err := step(nil, "", "update-ref", "-m", "furrow sync: hold uncommitted files", "HEAD", commit, head); err != nil {
		// Best effort, the failure is what counts. A git that was stopped may
		// have moved the branch first.
		back := context.WithoutCancel(ctx)
		if r.Head(back) == commit {
			_ = r.Uncommit(back, commit)
		}
		_ = r.Unstage(back, paths)
		return err
	}
	return nil
}

// NewestAuthored is the newest author date among the commits a rebase onto
// upstream can end on: upstream itself, and HEAD's that upstream lacks.
func (r *Repo) NewestAuthored(ctx context.Context, upstream string) (time.Time, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "log", "--no-show-signature", "--format=%at", "HEAD", upstream, "--not", upstream+"^@")
	if err != nil {
		return time.Time{}, gitFailed("git log: %s", whyFailed(stderr, err))
	}
	var newest int64
	for at := range strings.FieldsSeq(out) {
		if n, err := strconv.ParseInt(at, 10, 64); err == nil {
			newest = max(newest, n)
		}
	}
	return time.Unix(newest, 0), nil
}

// HeadAuthored returns HEAD's sha and author date, which a rebase keeps where a
// hook of it rewords the message; "" when HEAD cannot be read.
func (r *Repo) HeadAuthored(ctx context.Context) (sha string, at time.Time) {
	out, _, err := runGit(ctx, r.git, r.top, "log", "-1", "--no-show-signature", "--format=%H %at")
	if err != nil {
		return "", time.Time{}
	}
	sha, date, _ := strings.Cut(strings.TrimSpace(out), " ")
	n, err := strconv.ParseInt(date, 10, 64)
	if err != nil {
		return "", time.Time{}
	}
	return sha, time.Unix(n, 0)
}

// Uncommit takes the commit head off the checked-out branch and leaves what it
// changed staged: the branch goes to head's first parent, and neither the
// index nor the working tree is written. `git reset --soft` does the same, and
// refuses while the index has an unmerged path, which is what an autostash
// that could not be put back leaves. It fails when the branch is no longer at
// head.
func (r *Repo) Uncommit(ctx context.Context, head string) error {
	if _, stderr, err := runGit(ctx, r.git, r.top, "update-ref", "-m", "furrow sync: take back a held commit", "HEAD", head+"^", head); err != nil {
		return gitFailed("git update-ref: %s", whyFailed(stderr, err))
	}
	return nil
}

// Unstage puts the index back to HEAD's for those of paths it differs on, and
// writes no file: what Uncommit left staged is then changed and not staged, as
// it was before it was committed, and a file HEAD does not have is untracked
// again. A path that is not staged is passed over, since `git restore` fails
// the whole call for one that neither side has.
func (r *Repo) Unstage(ctx context.Context, paths []string) error {
	within := make(map[string][]string, len(paths))
	for _, p := range paths {
		within[filepath.ToSlash(p)] = nil
	}
	staged, err := r.differing(ctx, within, "--cached", "HEAD")
	if err != nil || len(staged) == 0 {
		return err
	}
	return r.restore(ctx, "--staged", "HEAD", staged)
}

// cleanAgainstHead reports whether the pathspecs (files or directories) carry
// no difference from HEAD in the index or the work tree — the state a lost
// commit race leaves behind. It asks for every difference and looks for the
// pathspecs among them, because `git diff` takes no paths on stdin.
func (r *Repo) cleanAgainstHead(ctx context.Context, pathspecs []string) bool {
	out, _, err := runGit(ctx, r.git, r.top, "diff", "--name-only", "--no-renames", "-z", "HEAD")
	if err != nil {
		return false
	}
	asked := make(map[string]bool, len(pathspecs))
	for _, p := range pathspecs {
		asked[path.Clean(p)] = true
	}
	for p := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		for ; p != "" && p != "."; p = path.Dir(p) {
			if asked[p] {
				return false
			}
		}
	}
	return !asked["."] || out == ""
}

// Fetch and RebaseUpstream are the two halves of the pull, apart so the caller
// can read both sides between them (app's series-fork check): after Fetch the
// tracking ref holds upstream's tip while HEAD, the index and the working tree
// are exactly as they were.
//
// Together they bring the board up to date the concurrency-safe way: `git
// fetch` then `git rebase --autostash @{u}` — rebasing onto the UPSTREAM
// TRACKING REF, never FETCH_HEAD. `git pull --rebase` reads FETCH_HEAD, which a
// co-writer's concurrent fetch in a shared checkout can rewrite with multiple
// entries between our fetch and our rebase, yielding `fatal: Cannot rebase onto
// multiple branches`; rebasing onto @{u} sidesteps that class entirely.
//
// Fetch updates the remote-tracking refs from remote: the one the branch
// being synced pulls from (UpstreamConfig), which is what a plain `git fetch`
// on that branch reads. It is named because HEAD need not be on the branch
// when the fetch runs: another writer's rebase takes it off for a moment, and
// a plain fetch then reads git's default remote, which may be another one.
// With "" it is that plain fetch. A co-writer's concurrent fetch can
// transiently lose a ref/index-lock race here, returned wrapped in
// ErrTransientRace so app.Sync retries it; any other failure (offline, a
// remote that is gone) is git-failed, with all that git printed in its details
// (said). A fetch still running after limit is stopped (runGitLimited); 0 is no
// limit.
func (r *Repo) Fetch(ctx context.Context, remote string, limit time.Duration) error {
	args := []string{"fetch", "-q"}
	if remote != "" {
		args = append(args, "--", remote)
	}
	if _, stderr, err := runGitLimited(ctx, r.git, r.top, limit, args...); err != nil {
		if errors.Is(err, ErrStopped) {
			from := ""
			if remote != "" {
				from = " from " + remote
			}
			return stopped("git fetch"+from, limit, "the remote, or the connection to it, stopped answering")
		}
		if isTransientRace(stderr) {
			return fmt.Errorf("%w: %s", ErrTransientRace, whyFailed(stderr, err))
		}
		return said(CommandFetch, stderr, gitFailed("git fetch: %s", whyFailed(stderr, err)))
	}
	return nil
}

// RebaseUpstream replays the local commits onto upstream: the commit the
// tracking ref named when the caller's turn began (UpstreamTip), and not
// @{u} as it stands when git reads it. Another sync's fetch runs outside
// the board lock and can move that ref after the caller has judged what the
// rebase meets; the rebase then met something else (t-bwgg). An upstream given
// by name or by commit is the same rebase to git: neither takes the fork point
// from the reflog, which only a rebase with no upstream argument does.
// --autostash keeps dirty files OUTSIDE the board (already excluded from the
// sync commit) from stopping the rebase. rule, where there is one, is what the
// rebase runs under (NoLineMerge), the re-apply of the autostash included.
//
// Two failure shapes matter to the caller. A rebase CONFLICT leaves the rebase
// in progress; RebaseUpstream returns an internal error and app.Sync detects
// the in-progress rebase, collects the paths, and aborts. A transient
// concurrent-access race (a co-writer clobbering a ref/index lock, or the
// residual multiple-branches window) leaves NO rebase in progress and is
// returned wrapped in ErrTransientRace so app.Sync retries it. A rebase or
// `git am` ALREADY in progress when this call runs makes git refuse to start
// (exit 128, no autostash taken; isRebaseRefusedToStart), returned wrapped in
// ErrRebaseAlreadyInProgress: the operation in progress is then not this
// call's, so the caller settles or aborts a rebase only when this call
// started it. app.Sync probes RebaseInProgress before calling this, so the
// sentinel covers only one begun between that probe and git's own check.
// A rebase that DIED before it had written its state is returned as the failure it is,
// with what it left still there: only the caller can wait long enough to tell
// that from another git's rebase that is just starting (RebaseLeftover).
//
// A THIRD shape hides inside SUCCESS, and it is why the caller must probe the
// stash afterwards (see app.Sync / StashEntries). git re-applies the autostash at
// the very end, onto the freshly-rebased tree — which now carries upstream's
// changes, so that apply can CONFLICT even though the rebase itself did not. When
// it does, git keeps the changes in the stash (`git stash store -m autostash`),
// warns on stderr, and STILL EXITS 0: the dirty files are simply not in the
// working tree any more. No exit code, no in-progress rebase — nothing here can
// see it, which is exactly how hand-edited prose gets silently stranded.
//
// --strategy-option=no-renames: an archive is a delete under tasks/ plus an
// add under archive/tasks/ with near-identical bytes, which git's rename
// detection pairs up — and then applies the other side's edit of the hot
// shard (a reopen) onto the ARCHIVE copy, cleanly, leaving an open task in
// archive/ that no read shows (t-pmz8). Without rename detection the two
// sides meet as delete-vs-modify on tasks/<id>.json, which the resolver
// reports as the conflict it is.
func (r *Repo) RebaseUpstream(ctx context.Context, upstream string, rule *NoLineMerge) error {
	args := append(rule.config(), "rebase", "--autostash", "--strategy-option=no-renames", "-q", upstream)
	if _, stderr, err := runGit(ctx, r.git, r.top, args...); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && isRebaseRefusedToStart(exit.ExitCode(), stderr) {
			return fmt.Errorf("%w: %s", ErrRebaseAlreadyInProgress, whyFailed(stderr, err))
		}
		_, unbegun := r.RebaseLeftover(ctx)
		if (unbegun || !r.RebaseInProgress(ctx)) && isTransientRace(stderr) {
			return fmt.Errorf("%w: %s", ErrTransientRace, whyFailed(stderr, err))
		}
		if files := untrackedUnder(stderr, "reset"); len(files) > 0 {
			// Committing the removal is no way out while the file is there: the
			// rebase then refuses to check out an upstream that still has it.
			return gitFailed("git rebase: the index has no %s, and the working tree does (`git rm --cached` leaves that): "+
				"the rebase sets this checkout's uncommitted files aside first, and git refuses to reset over a file it "+
				"does not track. Track again what was removed with `git -C %s add -- %s`, or move it out of the working "+
				"tree, then re-run %s", strings.Join(files, ", "), core.ShellQuote(r.top), shellWords(files), r.Again)
		}
		files := slices.Concat(untrackedUnder(stderr, "checkout"), untrackedUnder(stderr, "merge"), untrackedDirs(stderr))
		if len(files) > 0 && !unbegun && r.RebaseInProgress(ctx) {
			// Past the checkout of upstream's tip: what git could not write is
			// a commit of this checkout's, and one after it removes the file.
			return r.stoppedOver(files, fmt.Sprintf("git rebase: a commit of this checkout that upstream lacks added %s, and "+
				"there is an untracked file there now, which git refuses to overwrite as it replays that commit",
				strings.Join(files, ", ")))
		}
		if len(files) > 0 {
			// git's first line ends at the colon, and the names are on the next.
			return r.stoppedOver(files, fmt.Sprintf("git rebase: upstream added %s, and this checkout has an untracked file "+
				"there, which git refuses to overwrite: nothing was rebased", strings.Join(files, ", ")))
		}
		if words, _, refused := strings.Cut(stderr, hookRefusedRebase); refused {
			why := "the repository's pre-rebase hook refused the rebase"
			if words = lastWords(words); words != "" {
				why += " (" + words + ")"
			}
			return said(CommandRebase, stderr, gitFailed("git rebase: %s", why))
		}
		return said(CommandRebase, stderr, gitFailed("git rebase: %s", whyFailed(stderr, err)))
	}
	return nil
}

// hookRefusedRebase is git's line for a pre-rebase hook that refused (git 2.54,
// under the LC_ALL=C that gitEnv pins). The hook's own words come before it.
const hookRefusedRebase = "error: The pre-rebase hook refused to rebase."

// untrackedStop is RebaseUpstream's failure over untracked files where
// upstream, or a commit being replayed, adds some, with the files git named.
// found is what the failure says ahead of its way on.
type untrackedStop struct {
	failure *core.Error
	files   []string
	found   string
}

func (e *untrackedStop) Error() string { return e.failure.Msg }
func (e *untrackedStop) Unwrap() error { return e.failure }

func (r *Repo) stoppedOver(files []string, found string) *untrackedStop {
	it := itOrThem(len(files))
	return &untrackedStop{files: files, found: found, failure: gitFailed("%s. Move %s out of the working tree (or delete %s), "+
		"then re-run %s", found, it, it, r.Again)}
}

// UntrackedWayOn is err with wayOn, a sentence without its full stop, in place
// of the way on it names, for a caller that knows a better one than to move the
// files. It is err itself for a failure UntrackedInTheWay lists no file for.
func UntrackedWayOn(err error, wayOn string) error {
	var stop *untrackedStop
	if !errors.As(err, &stop) {
		return err
	}
	return &untrackedStop{files: stop.files, found: stop.found, failure: gitFailed("%s. %s", stop.found, wayOn)}
}

// UntrackedInTheWay lists the untracked files over which git refused to begin,
// or to go on with, the rebase that failed with err (RebaseUpstream), relative
// to the toplevel; nil for any other failure. A directory stands for the ones
// in it. git names them before it writes a file, so each is this checkout's own
// and holds what it held before the pull.
func UntrackedInTheWay(err error) []string {
	if stop, ok := errors.AsType[*untrackedStop](err); ok {
		return stop.files
	}
	return nil
}

// untrackedUnder lists the files git named when it refused to overwrite
// untracked ones (git 2.54, under the LC_ALL=C that gitEnv pins): the lines,
// each behind a tab, that follow "error: The following untracked working tree
// files would be overwritten by <by>:". by is "reset" for the reset behind
// --autostash, "checkout" for the checkout of upstream's tip a rebase begins
// with, and "merge" for a commit it replays after that. nil for any other
// failure.
func untrackedUnder(stderr, by string) []string {
	return namedAfter(stderr, "untracked working tree files would be overwritten by "+by+":\n")
}

// untrackedDirs is untrackedUnder for the directories with untracked files in
// them where the checkout has a file to write.
func untrackedDirs(stderr string) []string {
	return namedAfter(stderr, "Updating the following directories would lose untracked files in them:\n")
}

func namedAfter(stderr, heading string) []string {
	_, list, found := strings.Cut(stderr, heading)
	if !found {
		return nil
	}
	var files []string
	for l := range strings.SplitSeq(list, "\n") {
		file, ok := strings.CutPrefix(l, "\t")
		if !ok {
			break
		}
		files = append(files, file)
	}
	return slices.Compact(files) // a link is named once for each file beyond it
}

// Pathspec is the pathspec that names the file at path and no other, for a git
// command a message prints. git reads a path as a pattern: `n [1].txt` takes in
// `n 1.txt` too, and a checkout of the one wrote over what was unpublished in
// the other (t-k04f). A path git can only read as itself is returned as it is.
func Pathspec(path string) string {
	if strings.ContainsAny(path, `*?[\`) || strings.HasPrefix(path, ":") {
		return ":(literal)" + path
	}
	return path
}

// shellWords joins file names as the pathspecs of one printed git command, each
// a word of it (core.ShellQuote).
func shellWords(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = core.ShellQuote(Pathspec(n))
	}
	return strings.Join(quoted, " ")
}

func itOrThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// isTransientRace classifies a fetch/rebase stderr as a concurrent-writer race
// in a shared checkout — a condition that self-resolves, so sync retries rather
// than fails. Two families: a fetch losing a ref/index-lock contest against a
// co-writer's fetch ("cannot lock ref", "unable to update local ref",
// "index.lock", "another git process"), and the residual FETCH_HEAD-clobbered
// "cannot rebase onto multiple branches" (rebasing onto @{u} makes this rare, but
// classify it defensively). A real conflict ("CONFLICT", "could not apply") and
// a plain failure are deliberately NOT matched — retrying those spins forever.
// Nor is a lock that is not contended but impossible (lockImpossible), or a
// disk that is full (diskFull), whatever else the stderr says.
func isTransientRace(stderr string) bool {
	s := strings.ToLower(stderr)
	if lockImpossible(s) || diskFull(s) {
		return false
	}
	return strings.Contains(s, "cannot rebase onto multiple branches") ||
		strings.Contains(s, "cannot lock ref") ||
		strings.Contains(s, "unable to update local ref") ||
		strings.Contains(s, "index.lock") ||
		strings.Contains(s, "another git process")
}

// lockImpossible reports whether git, in a lower-cased stderr, could not create
// a lock file for another reason than that it is there: "Unable to create
// '<path>.lock': No space left on device", "… Permission denied". Only "File
// exists" is another git's lock. Every reason used to be taken for one: sync
// retried for five seconds on a full disk, and then named a stale lock that was
// not there (t-pfkj).
func lockImpossible(lowered string) bool {
	const named = ".lock': "
	for line := range strings.SplitSeq(lowered, "\n") {
		// The last one: the path before it may hold anything.
		at := strings.LastIndex(line, named)
		if at >= 0 && strings.Contains(line, "unable to create '") && !strings.HasPrefix(line[at+len(named):], "file exists") {
			return true
		}
	}
	return false
}

// diskFull reports whether git, in a lower-cased stderr, ran out of disk:
// ENOSPC ("No space left on device"), a quota ("Disc quota exceeded" on macOS,
// "Disk quota exceeded" on Linux), or git's own words for a short write. On
// HFS+ git creates the lock file and fails to write it: "fatal: sha1 file
// '<path>/index.lock' write error. Out of diskspace", which names the lock
// and was retried as a race until sync named a stale lock that was not there
// (measured on an HFS+ image with 500 KB free, git 2.54).
func diskFull(lowered string) bool {
	return strings.Contains(lowered, "no space left on device") ||
		strings.Contains(lowered, "quota exceeded") ||
		strings.Contains(lowered, "out of diskspace")
}

// isRebaseRefusedToStart classifies a failed rebase as git's refusal to begin
// over an operation already midway: exit 128 AND stderr's FIRST line starts
// with "fatal: It seems that there is already a rebase-" (rebase-merge or
// rebase-apply directory) or "fatal: It looks like 'git am' is in progress"
// — git 2.54, under the LC_ALL=C gitEnv pins, where every refusal measured
// prints that line first. Each condition is load-bearing. A conflict stop of
// this call's own rebase exits 1 and prints "error: could not apply <sha>...
// <subject>", and a subject may quote either phrase. A die of this call's own
// rebase after it took the autostash (a failed reset --hard) exits 128 too,
// and prints a path raw on a later line, so a file name holding a newline can
// forge the prefix there. Taking either for a refusal walked away from sync's
// own half-done rebase.
func isRebaseRefusedToStart(exit int, stderr string) bool {
	if exit != 128 {
		return false
	}
	first, _, _ := strings.Cut(stderr, "\n")
	return strings.HasPrefix(first, "fatal: It seems that there is already a rebase-") ||
		strings.HasPrefix(first, "fatal: It looks like 'git am' is in progress")
}

// ConflictedPaths lists the paths currently in conflict (diff filter U),
// sorted — the machine-actionable payload of a sync-conflict error.
//
// -z: a line of the plain listing is the path as C quotes it where it holds a
// quote, a backslash or a control character, and a path that begins or ends
// in a space lost it to the trimming of the line. Under a board directory of
// such a name no path was a shard of the board any more, so two clones that
// wrote two fields of one task stopped as a sync-conflict (t-rxzd).
func (r *Repo) ConflictedPaths(ctx context.Context) []string {
	out, _, err := runGit(ctx, r.git, r.top, "diff", "--name-only", "-z", "--diff-filter=U")
	if err != nil {
		return nil
	}
	paths := []string{} // [] not null in the envelope, matching the store's slice style
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths
}

// AutostashSubject is the reflog subject git gives an autostash it could not put
// back: `git stash store -m autostash`. It is how an autostash entry is told apart
// from an operator's own `git stash` (whose subject is "WIP on <branch>: …"), and
// it is git's own literal, not a message we format — so matching it is stable
// across locales (git localizes prose, not this).
const AutostashSubject = "autostash"

// StashEntry is one entry of `git stash list`: its ref spelling at the time of the
// listing (stash@{N} — an index that SHIFTS as entries are pushed and dropped), the
// stash commit oid (the stable handle), and the reflog subject that says where it
// came from (AutostashSubject for one git stored on our behalf). Tree is the
// commit's tree: the tracked files as the entry holds them.
type StashEntry struct {
	Ref     string
	Commit  string
	Tree    string
	Subject string
}

// StashEntries lists the repo's stash entries, newest first (git's own order). A
// repo with no stash yields none. Errors are swallowed to an empty list on
// purpose: this is a REPORTING probe on the failure path of a sync that has
// already decided its outcome — a repo whose stash cannot be listed must not turn
// a conflict report into a different error.
func (r *Repo) StashEntries(ctx context.Context) []StashEntry {
	entries, _ := r.StashList(ctx)
	return entries
}

// StashList is StashEntries for a caller that has to tell an empty stash from
// one git could not list.
func (r *Repo) StashList(ctx context.Context) ([]StashEntry, error) {
	// %gd = the stash@{N} selector, %H = the commit, %T = its tree, %gs = the
	// reflog subject.
	out, _, err := runGit(ctx, r.git, r.top, "stash", "list", "--format=%gd%x09%H%x09%T%x09%gs")
	if err != nil {
		return nil, err
	}
	var entries []StashEntry
	for l := range strings.SplitSeq(out, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		parts := strings.SplitN(l, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		entries = append(entries, StashEntry{Ref: parts[0], Commit: parts[1], Tree: parts[2], Subject: parts[3]})
	}
	return entries, nil
}

// StashedPaths lists the files a stash commit carries, sorted — the payload that
// makes a stranded stash actionable ("which of my edits are in there?"). Same
// swallow-to-empty contract as StashEntries.
func (r *Repo) StashedPaths(ctx context.Context, commit string) []string {
	out, _, err := runGit(ctx, r.git, r.top, "stash", "show", "--name-only", commit)
	if err != nil {
		return nil
	}
	paths := []string{} // [] not null in the envelope, matching the store's slice style
	for l := range strings.SplitSeq(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			paths = append(paths, filepath.ToSlash(l))
		}
	}
	sort.Strings(paths)
	return paths
}

// Commit describes HEAD: its full sha (%H — what app/board.go publishes as
// `commit`), its committer time, and its subject (the first line of the
// message). It answers "when did this board last change,
// and to what?" — on a board with no upstream, which is every standalone one,
// that is the ONLY collision signal there is, since ahead/behind has nothing to
// compare against.
type Commit struct {
	SHA     string
	When    time.Time
	Subject string
}

// LastCommit reads HEAD. hasCommit is false (with a nil error) on a repo with
// no commits yet — a freshly `git init`ed board is a state to report, not a
// failure, exactly as AheadBehind treats a missing upstream.
func (r *Repo) LastCommit(ctx context.Context) (c Commit, hasCommit bool, err error) {
	// %H %cI %s — full sha, committer date in strict ISO 8601, subject. Split on
	// the first two spaces so a subject containing spaces survives intact.
	out, stderr, err := runGit(ctx, r.git, r.top, "log", "-1", "--format=%H %cI %s")
	if err != nil {
		if isNoCommits(stderr) {
			return Commit{}, false, nil
		}
		return Commit{}, false, gitFailed("git log -1: %s", whyFailed(stderr, err))
	}
	parts := strings.SplitN(strings.TrimRight(out, "\n"), " ", 3)
	if len(parts) < 2 {
		return Commit{}, false, gitFailed("git log -1: unexpected output %q", strings.TrimSpace(out))
	}
	when, terr := time.Parse(time.RFC3339, parts[1])
	if terr != nil {
		return Commit{}, false, gitFailed("git log -1: unparsable date %q", parts[1])
	}
	c = Commit{SHA: parts[0], When: when}
	if len(parts) == 3 {
		c.Subject = parts[2]
	}
	return c, true, nil
}

// isNoCommits recognizes git's "this repo has no commits yet" complaint, which
// several git versions word differently.
func isNoCommits(stderr string) bool {
	l := strings.ToLower(stderr)
	return strings.Contains(l, "does not have any commits yet") ||
		strings.Contains(l, "bad default revision") ||
		strings.Contains(l, "unknown revision")
}

// AheadBehind reports how the checked-out branch relates to its upstream
// tracking ref — ahead = local commits not upstream, behind = upstream commits
// not local — from LOCAL knowledge only: it never fetches (`furrow doctor` is
// read-only and network-free), so the counts are as fresh as the last fetch.
// hasUpstream is false (with zero counts and a nil error) when there is no
// tracking ref to compare against — an un-tracked branch, a detached HEAD, or
// a branch that has not been pushed yet (isNoUpstream, upstreamNotPushedYet) —
// because a board without an upstream (every standalone board — git, no
// remote — and any un-tracked branch) is a state to report, not a failure.
func (r *Repo) AheadBehind(ctx context.Context) (ahead, behind int, hasUpstream bool, err error) {
	return r.AheadBehindOf(ctx, "@{u}")
}

// AheadBehindOf is AheadBehind against upstream, a revision: a sync's pull
// counts against the commit it pinned (UpstreamTip), where the tracking ref
// may have moved since.
func (r *Repo) AheadBehindOf(ctx context.Context, upstream string) (ahead, behind int, hasUpstream bool, err error) {
	// Left-right count over the symmetric difference: the left column is
	// upstream's own commits (behind), the right is HEAD's (ahead).
	out, stderr, err := runGit(ctx, r.git, r.top, "rev-list", "--left-right", "--count", upstream+"...HEAD")
	if err != nil {
		if isNoUpstream(stderr) || r.upstreamNotPushedYet(ctx, stderr) {
			return 0, 0, false, nil
		}
		return 0, 0, false, gitFailed("git rev-list %s...HEAD: %s", upstream, whyFailed(stderr, err))
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, 0, false, gitFailed("git rev-list --left-right --count: unexpected output %q", strings.TrimSpace(out))
	}
	if behind, err = strconv.Atoi(fields[0]); err == nil {
		ahead, err = strconv.Atoi(fields[1])
	}
	if err != nil {
		return 0, 0, false, gitFailed("git rev-list --left-right --count: unexpected output %q", strings.TrimSpace(out))
	}
	return ahead, behind, true, nil
}

// CommitNames names the commits that to has and from lacks by what a rebase
// keeps of a commit (author, author date, message) and not by the sha it
// replaces: two calls name one commit alike even when a co-writer rebased it
// between them. Two limits. The date is in whole seconds, so two commits a
// script made in one second under one message share a name; sync's own carry the
// writing process in their trailer. And a rebase that stopped on a conflict
// drops the message's lines that start with "#" (ContinueRebase), so a commit
// can lose its name: a name that is missing proves nothing about its commit.
func (r *Repo) CommitNames(ctx context.Context, from, to string) ([]string, error) {
	span := from + ".." + to
	out, stderr, err := runGit(ctx, r.git, r.top, "log", "-z", "--no-show-signature", "--format=%an%n%ae%n%at%n%B", span, "--")
	if err != nil {
		return nil, gitFailed("git log %s: %s", span, whyFailed(stderr, err))
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

// isNoUpstream classifies the rev-parse/rev-list stderr for "@{u} names
// nothing here": an un-tracked branch ("no upstream configured", or "no
// tracking information" from older gits), a detached HEAD ("HEAD does not
// point to a branch"), or a branch with no commits and no upstream configured
// ("no such branch": git looks the branch up before its upstream, and an
// unborn branch has no ref). Any other failure is a real error.
func isNoUpstream(stderr string) bool {
	s := strings.ToLower(stderr)
	return strings.Contains(s, "no upstream") ||
		strings.Contains(s, "no tracking information") ||
		strings.Contains(s, "does not point to a branch") ||
		strings.Contains(s, "no such branch")
}

// upstreamNotPushedYet is the other way a branch has nothing upstream: the
// upstream IS configured, and the remote it names has no ref here at all — a
// clone of an empty remote, before and after its first commit. git's answer
// for `@{u}` is then "ambiguous argument '@{u}': unknown revision", which it
// also gives when the upstream branch was deleted or renamed on the remote,
// or when its ref file is damaged. So the wording alone decides nothing: the
// remote must list no ref, and git must list that without a complaint (a
// broken ref is a warning on stderr and an empty list). An upstream that is
// gone from a remote that has other branches stays the error it was — "push
// it" would recreate a branch someone removed.
func (r *Repo) upstreamNotPushedYet(ctx context.Context, stderr string) bool {
	s := strings.ToLower(stderr)
	if !strings.Contains(s, "'@{u}") || !strings.Contains(s, "unknown revision") {
		return false
	}
	branch, detached, err := r.Branch(ctx)
	if err != nil || detached {
		return false
	}
	remote, _, err := runGit(ctx, r.git, r.top, "config", "--get", "branch."+branch+".remote")
	if remote = strings.TrimSpace(remote); err != nil || remote == "" || remote == "." {
		return false
	}
	refs, warn, err := runGit(ctx, r.git, r.top, "for-each-ref", "--count=1", "--format=%(refname)", "refs/remotes/"+remote+"/")
	return err == nil && strings.TrimSpace(refs) == "" && strings.TrimSpace(warn) == ""
}

// Branch reports the checked-out branch's short name; detached is true (with
// branch "") when HEAD points at a commit rather than a branch. An unborn
// branch (a repo with no commits yet) is still a branch. The name is cut from the
// full ref: git's own --short says "heads/main" beside a tag called main, and
// "heads/main@{u}" names no branch.
func (r *Repo) Branch(ctx context.Context) (branch string, detached bool, err error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		// -q: a detached HEAD exits 1 and says nothing; anything with words is
		// a real failure, and so is a git that did not start.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && strings.TrimSpace(stderr) == "" {
			return "", true, nil
		}
		return "", false, gitFailed("git symbolic-ref HEAD: %s", whyFailed(stderr, err))
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "refs/heads/"), false, nil
}

// HasUpstream reports whether the checked-out branch tracks an upstream ref —
// the thing sync pulls from and pushes to. false (with a nil error) on an
// un-tracked branch, on a detached HEAD, and on a branch that has not been
// pushed yet (isNoUpstream, upstreamNotPushedYet).
func (r *Repo) HasUpstream(ctx context.Context) (bool, error) {
	_, stderr, err := runGit(ctx, r.git, r.top, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if err != nil {
		if isNoUpstream(stderr) || r.upstreamNotPushedYet(ctx, stderr) {
			return false, nil
		}
		return false, gitFailed("git rev-parse @{u}: %s", whyFailed(stderr, err))
	}
	return true, nil
}

// UpstreamConfig reports the remote branch pulls from, and whether the branch
// names an upstream at all (branch.<name>.remote and .merge). It reads the
// configuration alone, so it answers for a branch HEAD is not on, for one with
// no commit, and for one whose tracking ref no fetch has made yet — where
// HasUpstream says no, and the next fetch may change that.
func (r *Repo) UpstreamConfig(ctx context.Context, branch string) (remote string, tracks bool) {
	// The keys are matched whole in Go: a branch name is no regular expression.
	out, _, err := runGit(ctx, r.git, r.top, "config", "-z", "--get-regexp", `^branch\..*\.(remote|merge)$`)
	if err != nil {
		return "", false
	}
	var merge string
	for entry := range strings.SplitSeq(out, "\x00") {
		switch key, value, _ := strings.Cut(entry, "\n"); key {
		case "branch." + branch + ".remote":
			remote = value
		case "branch." + branch + ".merge":
			merge = value
		}
	}
	return remote, remote != "" && merge != ""
}

// UpstreamTip is the commit branch's upstream tracking ref names now. A pull
// reads it once, at the start of its turn, and judges and rebases by that one
// commit: the ref itself is moved by every fetch in the checkout, and a
// fetch waits for no turn.
func (r *Repo) UpstreamTip(ctx context.Context, branch string) (string, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "rev-parse", "--verify", branch+"@{u}^{commit}")
	if err != nil {
		return "", gitFailed("git rev-parse %s@{u}: %s", branch, whyFailed(stderr, err))
	}
	return strings.TrimSpace(out), nil
}

// Remotes lists the repository's remote names as `git remote` prints them;
// none for a repository that was never given one.
func (r *Repo) Remotes(ctx context.Context) ([]string, error) {
	out, stderr, err := runGit(ctx, r.git, r.top, "remote")
	if err != nil {
		return nil, gitFailed("git remote: %s", whyFailed(stderr, err))
	}
	return strings.Fields(out), nil
}

// AbortRebase restores the pre-rebase state (`git rebase --abort`). The local
// sync commit survives; the working tree is never left with conflict markers —
// a half-rebased board would make every later furrow command die in
// UnmarshalTask.
func (r *Repo) AbortRebase(ctx context.Context) error {
	// Abort is cleanup that MUST complete even mid-cancellation: if ctx is already
	// cancelled (a Ctrl-C landed just as a conflict surfaced), running it under ctx
	// would be killed immediately and leave the board half-rebased — the one state
	// the contract promises never to leave. Detach from cancellation (values kept)
	// so the abort always runs to completion.
	if _, stderr, err := runGit(context.WithoutCancel(ctx), r.git, r.top, "rebase", "--abort"); err != nil {
		return gitFailed("git rebase --abort: %s", whyFailed(stderr, err))
	}
	return nil
}

// Push sends head, the commit a sync's turn at the board ended on, to the ref
// a `git push` on branch writes: `git push <remote> <head>:<ref>` (pushTarget).
// It names the commit because the branch can hold another one by the time git
// reads it: a pull-only sync in the same checkout keeps this checkout's files
// in a commit for the length of its rebase and takes it back afterwards
// (app's hold), and a push that read the branch in between published that
// commit (t-bwgg). Nor does it need HEAD on the branch, which another sync's
// rebase detaches for a moment. What a co-writer committed since the turn is
// left to that writer's own sync.
//
// Where git does not resolve the push of branch to that one ref, or head is
// "", it runs a plain `git push`, as it did before.
//
// A rejection because the remote moved ahead is returned
// as ErrNonFastForward (wrapped) so the caller can pull and push again;
// everything else is an internal error whose Details carry ALL that the push
// printed, on stdout as on stderr (runAsOne, said), and whose one-line message
// carries the reason (pushWords). Three such errors are wrapped once more:
//
//   - ErrRemoteRefused, a rule of the remote's, and ErrRemoteUnpack, a remote
//     that could not store the push: the message quotes the status line and
//     the remote;
//   - ErrPushUnresolved, a plain push git gave up before it asked the remote
//     (simpleMismatch): the message names the way on.
//
// The details exist for the pre-push hook: on a board whose only gate is
// client-side, the hook's block reason (which lint code fired, the
// `--no-verify` escape) matches none of errorLine's error:/fatal:/! prefixes,
// so the scan landed on git's generic "failed to push some refs" and the WHY
// used to die in runGit's buffer — the operator saw pushed=false and nothing
// else (t-7kvj, measured). A hook that wrote its reason to stdout was heard
// nowhere at all: git hands a pre-push hook its own stdout.
//
// A push still running after limit is stopped like a fetch (runGitLimited); 0
// is no limit. The limit covers the pre-push hook, which git runs inside the
// push.
func (r *Repo) Push(ctx context.Context, branch, head string, limit time.Duration) error {
	args, to := []string{"push"}, ""
	if remote, ref, ok := r.pushTarget(ctx, branch); ok && head != "" {
		args, to = append(args, remote, head+":"+ref), " to "+remote
	}
	cmd, settle := limitedCommand(ctx, r.git, r.top, limit, args...)
	output, err := runAsOne(cmd)
	if err = settle(err); err == nil {
		return nil
	}
	if errors.Is(err, ErrStopped) {
		return stopped("git push"+to, limit, "the remote, the connection to it or a pre-push hook stopped answering")
	}
	verdict, status := classifyPush(output)
	if verdict == pushRaced {
		return fmt.Errorf("%w: %s", ErrNonFastForward, status)
	}
	e := said(CommandPush, output, gitFailed("git push: %s", pushWords(output, err)))
	switch verdict {
	case pushRefused, pushUnstored:
		e.Msg = "git push: " + status
		if why := unpackFailure(output); verdict == pushUnstored && why != "" {
			e.Msg += "; " + why
		}
		if words := remoteWords(output); words != "" {
			e.Msg += "; the remote said: " + words
		}
		if verdict == pushUnstored {
			return fmt.Errorf("%w: %w", ErrRemoteUnpack, e)
		}
		return fmt.Errorf("%w: %w", ErrRemoteRefused, e)
	}
	if to != "" {
		return e
	}
	if remote, ref, ok := r.simpleMismatch(ctx, branch); ok {
		e.Msg = fmt.Sprintf("git push: under push.default=simple, git's default, nothing is pushed from branch %s, because the "+
			"branch it pulls from, %s on %s, has another name. `git -C %s config push.default upstream` makes the push go "+
			"there, and so does renaming the branch to %s; then re-run furrow sync",
			branch, ref, remote, core.ShellQuote(r.top), ref)
		return fmt.Errorf("%w: %w", ErrPushUnresolved, e)
	}
	return e
}

// pushTarget is the one ref a `git push` on branch writes, and the remote it
// is on, when that is the branch's upstream: git resolves the push to the
// tracking ref the branch pulls from (%(push) is %(upstream)), on the same
// remote. ok is false wherever a plain `git push` does anything else, so that
// naming the ref changes what is sent and never where to:
//
//   - a pushRemote, a remote.pushDefault, or a push.default under which git
//     names no single ref (nothing; simple on a branch named unlike its
//     upstream): %(push) is then another ref, or none;
//   - push.default=matching and a remote with push refspecs of its own, which
//     push more than this branch, and a mirror, which takes no refspec.
func (r *Repo) pushTarget(ctx context.Context, branch string) (remote, ref string, ok bool) {
	out, _, err := runGit(ctx, r.git, r.top, "for-each-ref",
		"--format=%(upstream)%00%(push)%00%(upstream:remotename)%00%(push:remotename)%00%(upstream:remoteref)", "refs/heads/"+branch)
	if err != nil {
		return "", "", false
	}
	f := strings.Split(strings.TrimSuffix(out, "\n"), "\x00")
	if len(f) != 5 || f[0] == "" || f[0] != f[1] || f[2] == "" || f[2] != f[3] || !strings.HasPrefix(f[4], "refs/heads/") {
		return "", "", false
	}
	remote, ref = f[2], f[4]
	switch def, own, ok := r.pushSettings(ctx, remote); {
	case !ok || own:
		return "", "", false
	case def == "" || def == "simple" || def == "current" || def == "upstream" || def == "tracking":
		return remote, ref, true
	}
	return "", "", false
}

// pushSettings reads the configuration that decides what a plain `git push` to
// remote sends: push.default, in lower case and "" when it is unset (git then
// takes simple), and own, whether the remote has push refspecs of its own or
// is a mirror. ok is false when git config does not answer.
func (r *Repo) pushSettings(ctx context.Context, remote string) (def string, own, ok bool) {
	// One call for the three keys. It exits 1 when none is set, which is the
	// plain case; a key is printed in lower case but for the remote's name. A
	// key set more than once is printed in git's own order, the last one being
	// the one it goes by.
	set, _, err := runGit(ctx, r.git, r.top, "config", "-z", "--get-regexp", `^(push\.default|remote\..*\.(push|mirror))$`)
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return "", false, false
	}
	mirror := false
	for entry := range strings.SplitSeq(set, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		switch key {
		case "push.default":
			def = strings.ToLower(value)
		case "remote." + remote + ".push":
			own = true
		case "remote." + remote + ".mirror":
			v := strings.ToLower(value)
			mirror = v != "false" && v != "no" && v != "off" && v != "0"
		}
	}
	return def, own || mirror, true
}

// simpleMismatch reports a branch from which a plain `git push` sends nothing
// and dies: under push.default=simple, git's default, the push goes to the
// remote the branch pulls from, and the branch it pulls there has another name
// (builtin/push.c, die_push_simple). remote and ref are that remote and that
// name. A pushRemote, a push refspec of the remote's or a mirror takes the
// push another way, and is no such branch.
func (r *Repo) simpleMismatch(ctx context.Context, branch string) (remote, ref string, ok bool) {
	out, _, err := runGit(ctx, r.git, r.top, "for-each-ref",
		"--format=%(upstream)%00%(push)%00%(upstream:remotename)%00%(push:remotename)%00%(upstream:remoteref)", "refs/heads/"+branch)
	if err != nil {
		return "", "", false
	}
	f := strings.Split(strings.TrimSuffix(out, "\n"), "\x00")
	if len(f) != 5 || f[0] == "" || f[1] != "" || f[2] == "" || f[2] != f[3] {
		return "", "", false
	}
	ref, named := strings.CutPrefix(f[4], "refs/heads/")
	if !named || ref == branch {
		return "", "", false
	}
	if def, own, ok := r.pushSettings(ctx, f[2]); !ok || own || def != "" && def != "simple" {
		return "", "", false
	}
	return f[2], ref, true
}

// PushTargetFetched reports whether the last fetch read the very ref `git push`
// writes, so that a branch with nothing ahead of its upstream has nothing to
// push. The counts against the tracking ref do not say so by themselves:
//
//   - the branch may be pushed to another ref than it pulls from
//     (branch.<name>.pushRemote, remote.pushDefault, push.default);
//   - the remote may have push URLs of its own, and they may name another
//     repository, or several;
//   - the upstream branch may be gone from the remote: a fetch passes over that
//     without a word and leaves the tracking ref where it was (unless
//     fetch.prune is set). FETCH_HEAD tells, as it names every branch the
//     fetch found.
//
// The branch is looked for by its name, with or without git's "not-for-merge":
// git leaves that out for the upstream of the branch HEAD is on as the fetch
// starts, and HEAD is on none while another writer's rebase runs. It read the
// mark once, and a sync that fetched during such a rebase did not know what
// the remote had (t-bwgg).
//
// The tracking ref may be ahead of what the fetch found: a push from this
// checkout that ended since has moved it, and shows that the branch is there.
//
// One branch has no ref a push writes, and is answered for all the same: one
// that git refuses to push at all (simpleMismatch). Nothing of it reaches any
// other place, so what its upstream has is all there is to know, and a sync
// with nothing to send ran a `git push` there only to have git refuse it.
//
// It answers true only when it is sure: what cannot be read is false, and so is
// a FETCH_HEAD that a fetch since has emptied, or filled without the branch.
// One thing it takes on trust, that the lines are of the branch's remote: the
// caller's fetch named it (Fetch) and asks here before the checkout's next
// sync fetches. A fetch of ANOTHER remote that some other git ran in that
// instant, and that found a branch of this name there, behind the tracking
// ref, reads as the caller's.
func (r *Repo) PushTargetFetched(ctx context.Context, branch string) bool {
	out, _, err := runGit(ctx, r.git, r.top, "for-each-ref", "--format=%(upstream)%00%(push)%00%(upstream:remotename)%00%(upstream:remoteref)", "refs/heads/"+branch)
	if err != nil {
		return false
	}
	refs := strings.Split(strings.TrimSpace(out), "\x00")
	if len(refs) != 4 || refs[0] == "" || refs[2] == "" {
		return false
	}
	if refs[0] != refs[1] {
		if _, _, nowhere := r.simpleMismatch(ctx, branch); !nowhere {
			return false
		}
	}
	upstream, remote := refs[0], refs[2]
	named := "branch '" + strings.TrimPrefix(refs[3], "refs/heads/") + "' of "

	from, _, err := runGit(ctx, r.git, r.top, "remote", "get-url", remote)
	if err != nil {
		return false
	}
	to, _, err := runGit(ctx, r.git, r.top, "remote", "get-url", "--push", "--all", remote)
	if err != nil || to != from {
		return false
	}

	path, _, err := runGit(ctx, r.git, r.top, "rev-parse", "--git-path", "FETCH_HEAD")
	if err != nil {
		return false
	}
	fetched, err := os.ReadFile(r.absGitPath(path))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(strings.Split(string(fetched), "\n"), func(line string) bool {
		// "<sha>", tab, "not-for-merge" or nothing, tab, what it is and where from.
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 || !strings.HasPrefix(f[2], named) {
			return false
		}
		sha := f[0]
		_, _, err := runGit(ctx, r.git, r.top, "merge-base", "--is-ancestor", sha, upstream)
		return err == nil
	})
}

// PushSplit is a branch whose `git push` goes to another place than the branch
// pulls from. Remote, From and Ref are the remote it pulls from, that remote's
// fetch URL and the branch there; PushRemote, To and PushRef the remote git
// pushes to, its push URLs (joined with ", " when it has several) and the
// branch the push writes — "" when git does not resolve it, as under
// push.default=simple with a pushRemote. Any of the three may be what differs:
// the remotes are one when only a push URL or the branch does.
type PushSplit struct{ Remote, From, Ref, PushRemote, To, PushRef string }

// PushSplit reports the split when it is sure of one: a pushRemote or a
// remote.pushDefault that names another remote, a remote whose push URLs are
// not its fetch URL, or a push that writes another branch than the upstream
// one (push.default, a push refspec). ok is false for a branch that pushes
// where it pulls from, and for one git cannot answer about —
// PushTargetFetched's "no" covers both, and more (a FETCH_HEAD somebody else's
// fetch rewrote), which is why a caller that must be sure asks here.
func (r *Repo) PushSplit(ctx context.Context, branch string) (split PushSplit, ok bool) {
	out, _, err := runGit(ctx, r.git, r.top, "for-each-ref",
		"--format=%(upstream:remotename)%00%(upstream:remoteref)%00%(upstream)%00%(push:remotename)%00%(push:remoteref)%00%(push)",
		"refs/heads/"+branch)
	if err != nil {
		return PushSplit{}, false
	}
	f := strings.Split(strings.TrimSpace(out), "\x00")
	if len(f) != 6 || f[0] == "" || f[1] == "" || f[3] == "" {
		return PushSplit{}, false
	}
	split = PushSplit{Remote: f[0], Ref: strings.TrimPrefix(f[1], "refs/heads/"), PushRemote: f[3]}
	// The branch the push writes: by the push refspec that names it, else by
	// the tracking ref git resolves the push to.
	switch tracking := "refs/remotes/" + split.PushRemote + "/"; {
	case f[4] != "":
		split.PushRef = strings.TrimPrefix(f[4], "refs/heads/")
	case strings.HasPrefix(f[5], tracking):
		split.PushRef = strings.TrimPrefix(f[5], tracking)
	}
	from, _, err := runGit(ctx, r.git, r.top, "remote", "get-url", split.Remote)
	if err != nil {
		return PushSplit{}, false
	}
	to, _, err := runGit(ctx, r.git, r.top, "remote", "get-url", "--push", "--all", split.PushRemote)
	if err != nil {
		return PushSplit{}, false
	}
	split.From, split.To = strings.TrimSpace(from), strings.Join(strings.Fields(to), ", ")
	sameBranch := split.PushRef == "" || split.PushRef == split.Ref
	if split.From == "" || split.To == "" || split.To == split.From && sameBranch {
		return PushSplit{}, false
	}
	return split, true
}

// pushVerdict is what classifyPush makes of a failed push.
type pushVerdict int

const (
	pushFailed   pushVerdict = iota // no ref was rejected: it did not get that far (a pre-push hook, the network)
	pushRaced                       // the remote moved, or refused for a reason furrow does not know
	pushRefused                     // the remote refused by a rule of its own (isRemoteRule)
	pushUnstored                    // the remote could not store what was sent (unpackerError)
)

// classifyPush reads a failed push off git's status lines, such as
// "! [rejected] main -> main (fetch first)", and returns the line that decided.
// Every other line may be a hook's, here or on the remote, and says what the
// hook's author likes.
//
// "[rejected]" is git's own comparison with the remote's tip: it moved.
// "[remote rejected]" is the server's answer, and covers both the race lost
// inside the server (two clients on one old tip) and the server's rules. The
// race has too many wordings to list: git 2.54 says "incorrect old value
// provided" when the tip moved and "reference already exists" when another push
// holds the ref's lock, older ones "failed to update ref", and GitHub "cannot
// lock ref …". So the rules are what is listed, and any other reason is a race,
// which app.Sync gives up soon when nobody else is in it.
//
// One more reason is no race, and no rule either: unpackerError. No co-writer
// is behind it, and it was pushed again like a race, three times, and then
// called one a re-run settles.
func classifyPush(stderr string) (verdict pushVerdict, status string) {
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		byRemote := strings.HasPrefix(line, "! [remote rejected]")
		if !byRemote && !strings.HasPrefix(line, "! [rejected]") {
			continue
		}
		// The reason ends the line in parentheses; a ref name has no space in it.
		_, reason, _ := strings.Cut(line, " (")
		reason = strings.TrimSuffix(reason, ")")
		final := pushRefused
		switch {
		case byRemote && reason == unpackerError:
			final = pushUnstored
		case !byRemote || !isRemoteRule(reason):
			return pushRaced, line
		}
		if verdict == pushFailed {
			verdict, status = final, line
		}
	}
	return verdict, status
}

// unpackerError is the reason git gives every ref of a push whose objects the
// remote could not store (receive-pack.c): its repository is one the push may
// not write, or the disk under it is full.
const unpackerError = "unpacker error"

// unpackFailure is the line in which git says how the remote's unpacking ended
// ("error: remote unpack failed: unable to create temporary object
// directory"), "" when it printed none.
func unpackFailure(stderr string) string {
	for line := range strings.SplitSeq(stderr, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "error: remote unpack failed") {
			return line
		}
	}
	return ""
}

// isRemoteRule reports whether a "[remote rejected]" reason is a rule of the
// server's. The first two and the hooks are git's words (receive-pack.c); the
// rest is GitHub's: "protected branch hook declined", "push declined due to
// repository rule violations" (or to email privacy), "refusing to allow an OAuth
// App to create or update workflow …".
func isRemoteRule(reason string) bool {
	return reason == "branch is currently checked out" ||
		reason == "deny updating a hidden ref" ||
		strings.HasSuffix(reason, "hook declined") ||
		strings.HasPrefix(reason, "push declined") ||
		strings.HasPrefix(reason, "refusing to allow")
}

// remoteWords is what the server printed during a push (git marks each line
// "remote:"), as one line for an error message. It leaves out the unpacking
// progress and cuts a long answer short, as the details hold all of it.
func remoteWords(stderr string) string {
	const most = 3
	var said []string
	for _, line := range strings.FieldsFunc(stderr, func(r rune) bool { return r == '\n' || r == '\r' }) {
		words, ok := strings.CutPrefix(line, "remote:")
		words = strings.TrimSpace(words)
		if ok && words != "" && !strings.HasPrefix(words, "Resolving deltas:") {
			said = append(said, words)
		}
	}
	if more := len(said) - most; more > 0 {
		said = append(said[:most], fmt.Sprintf("… (%d more in details.stderr)", more))
	}
	return strings.Join(said, "; ")
}

// gitPaths resolves names inside the git directory to absolute paths, in one
// call of git; nil when git does not answer for each.
func (r *Repo) gitPaths(ctx context.Context, names ...string) []string {
	args := []string{"rev-parse"}
	for _, name := range names {
		args = append(args, "--git-path", name)
	}
	out, _, err := runGit(ctx, r.git, r.top, args...)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if err != nil || len(lines) != len(names) {
		return nil
	}
	for i, line := range lines {
		lines[i] = r.absGitPath(line)
	}
	return lines
}

// absGitPath resolves `git rev-parse --git-path` output (relative to the
// toplevel for a normal repo) to an absolute path.
func (r *Repo) absGitPath(out string) string {
	p := strings.TrimSpace(out)
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(r.top, p)
}

// runGit executes one git command with dir as cwd, returning stdout and stderr
// separately (classification reads stderr; data reads stdout). It is
// cancellable: exec.CommandContext kills the git child when ctx is done (a
// Ctrl-C/SIGTERM-cancelled sync), so a long fetch/push unwinds promptly instead
// of hanging. A failure is worded by whyFailed, from stderr and err together.
func runGit(ctx context.Context, git, dir string, args ...string) (stdout, stderr string, err error) {
	return runGitWith(ctx, git, dir, nil, "", args...)
}

// runGitEnv is runGit under extra environment entries ("KEY=value"), for the
// steps that must pin a variable the operator's shell may set (GIT_EDITOR for
// a rebase --continue). Each override's key is stripped from the inherited
// environment first, for the same reason gitEnv strips the locale keys.
func runGitEnv(ctx context.Context, git, dir string, env []string, args ...string) (stdout, stderr string, err error) {
	return runGitWith(ctx, git, dir, env, "", args...)
}

// runGitStdin is runGit fed from a string on stdin, for a list that has no
// bound: object names for cat-file --batch, paths for add and commit.
func runGitStdin(ctx context.Context, git, dir, stdin string, args ...string) (stdout, stderr string, err error) {
	return runGitWith(ctx, git, dir, nil, stdin, args...)
}

func runGitWith(ctx context.Context, git, dir string, env []string, stdin string, args ...string) (stdout, stderr string, err error) {
	return run(gitCommand(ctx, git, dir, env, stdin, args...))
}

// gitStopGrace is how long a git that runGitLimited stopped has to end after
// SIGTERM, before it is killed and its output is closed. What git started
// holds that output too, and can outlive it: a pre-push hook asleep, and the
// program an ext:: remote runs, kept the wait for a killed `git push` and
// `git fetch` going for as long as they slept (measured on git 2.54). A var
// so tests can shorten it.
var gitStopGrace = 5 * time.Second

// errLimit is why runGitLimited's context ends at the limit.
var errLimit = errors.New("git ran past its limit")

// runGitLimited is runGit for a git that waits on the network, which can stop
// answering with no end (`git fetch -q` and `git push` print nothing while
// they wait): once limit has passed, git is stopped and the error wraps
// ErrStopped. 0 is no limit. It is stopped with SIGTERM, on which git removes
// the lock files it holds (tempfile.c) — a kill leaves them, and the next git
// takes them for another git's — and killed after gitStopGrace.
//
// A git that ended well while something it started keeps its output open is a
// success after gitStopGrace, where runGit would wait for that process.
func runGitLimited(ctx context.Context, git, dir string, limit time.Duration, args ...string) (stdout, stderr string, err error) {
	cmd, settle := limitedCommand(ctx, git, dir, limit, args...)
	stdout, stderr, err = run(cmd)
	return stdout, stderr, settle(err)
}

// limitedCommand is the gitCommand runGitLimited runs, for a caller that reads
// its output another way. settle takes the error the command ended with and
// returns the one to report; it is called once, after the command has ended.
func limitedCommand(ctx context.Context, git, dir string, limit time.Duration, args ...string) (cmd *exec.Cmd, settle func(error) error) {
	if limit <= 0 {
		return gitCommand(ctx, git, dir, nil, "", args...), func(err error) error { return err }
	}
	lctx, cancel := context.WithTimeoutCause(ctx, limit, errLimit)
	cmd = gitCommand(lctx, git, dir, nil, "", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = gitStopGrace
	return cmd, func(err error) error {
		defer cancel()
		switch {
		case errors.Is(err, exec.ErrWaitDelay):
			return nil
		case err != nil && context.Cause(lctx) == errLimit:
			return fmt.Errorf("%w (%v)", ErrStopped, err)
		}
		return err
	}
}

// stopped is the error of a fetch or a push that runGitLimited stopped:
// git-failed and retryable, wrapping ErrStopped. what names the command, why
// the likely reason.
func stopped(what string, limit time.Duration, why string) error {
	e := gitFailed("%s was stopped after %s, still running: %s", what, core.SpokenDuration(limit), why)
	e.Retryable = true
	return fmt.Errorf("%w: %w", ErrStopped, e)
}

// gitCommand is the git subprocess runGitWith runs: the pinned config and
// environment (gitConfig, gitEnv) and env's overrides, in dir, fed stdin.
func gitCommand(ctx context.Context, git, dir string, env []string, stdin string, args ...string) *exec.Cmd {
	// #nosec G204 -- git is resolved from PATH; args are furrow-built git
	// subcommands and refs/paths, never an unescaped user shell string.
	cmd := exec.CommandContext(ctx, git, append(gitConfig(), args...)...)
	cmd.Dir = dir
	cmd.Env = gitEnv(env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	return cmd
}

// run runs a gitCommand and returns what it printed. A git that failed with
// nothing on stderr has its reason taken from stdout (saidOnStdout).
func run(cmd *exec.Cmd) (stdout, stderr string, err error) {
	var so, se strings.Builder
	cmd.Stdout = &so
	cmd.Stderr = &se
	if err = cmd.Run(); err != nil && firstLine(se.String()) == "" {
		if said := lastParagraph(so.String()); said != "" && cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			err = &saidOnStdout{said: said, err: err}
		}
	}
	return so.String(), se.String(), err
}

// runAsOne runs a gitCommand and returns its stdout and stderr as one text, in
// the order they were written. It is for `git push`: git writes a push's
// progress and result to stderr, and stdout is the pre-push hook's, which says
// why it refused on either. (The hooks of a commit have their stdout sent to
// stderr by git itself.)
func runAsOne(cmd *exec.Cmd) (said string, err error) {
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	return out.String(), err
}

// saidOnStdout is the failure of a git that gave its reason on stdout and left
// stderr empty: `git commit` with nothing to record ("no changes added to
// commit"), `git rebase --continue` over a file with unstaged changes.
type saidOnStdout struct {
	said string
	err  error
}

func (e *saidOnStdout) Error() string { return e.said }
func (e *saidOnStdout) Unwrap() error { return e.err }

// lastParagraph is the text after the last blank line, as one line. git ends
// on the reason: `git commit` prints a whole status before it.
func lastParagraph(s string) string {
	s = strings.TrimSpace(s)
	return strings.Join(strings.Fields(s[strings.LastIndex(s, "\n\n")+1:]), " ")
}

// gitConfig is the `-c` prelude every git call runs under: the operator's git
// config must not change what furrow parses. quotepath=false keeps a
// non-ASCII path literal in status/diff output (furrow's ids are ASCII, but a
// repo may hold other files under the pathspec, and a C-quoted path would land
// in a sync-conflict's details as `"\343\201\202.md"`). diff.noprefix,
// diff.mnemonicPrefix and color.ui are pinned off for a reader of PATCH
// output: an operator's noprefix turned every `+++ b/<path>` header into no
// path, and `color.ui = always` colours even a piped `diff`, which silenced
// the one such reader furrow had (t-3t68). None is left — sync's switches are
// read from the shards the pushed commits moved, by --name-status and `show`,
// which neither setting touches — and the pins stay so that the next one
// starts from known output. A push's status lines have colour settings of their
// own, which outrank color.ui. One place, so no reader of git output carries its
// own copy — three did, and two readers had none.
func gitConfig() []string {
	return []string{
		"-c", "core.quotepath=false",
		"-c", "diff.noprefix=false",
		"-c", "diff.mnemonicPrefix=false",
		"-c", "color.ui=false",
		"-c", "color.push=false",
		"-c", "color.transport=false",
		"-c", "color.remote=false",
	}
}

// gitEnv is the environment for a git subprocess with the locale forced to C.
// furrow classifies transient sync races by matching English substrings of
// git's stderr (see isTransientRace), so git must NOT emit localized messages
// under a non-English LANG/LC_ALL/LANGUAGE — otherwise a retryable race is
// misread as a permanent failure. Existing locale vars are STRIPPED rather than
// only appended-over, because getenv resolves a duplicate key to the first
// occurrence on some platforms, so a trailing "LC_ALL=C" would not reliably win.
// The git porcelain furrow parses (e.g. `diff --diff-filter=U`) is not
// localized, so forcing C is safe. overrides are further "KEY=value" entries
// appended last, their keys stripped from the inherited set by the same rule.
//
// Git's own repository-locating variables (gitLocalEnvVars) are stripped too.
// A git hook exports GIT_DIR, GIT_INDEX_FILE, GIT_WORK_TREE and friends to its
// children, so a furrow run from ANOTHER repo's hook (a commit-msg hook that
// notes the task, say) inherited that repo's location: Open resolved the
// board's toplevel to the hook's repo and Commit wrote the board's shards
// into the wrong history. furrow always names the directory it means (cmd.Dir
// is the board's), so git has nothing to learn from these.
//
// The settings that change how git reads every pathspec (gitPathspecEnvVars)
// are stripped for the same reason: furrow says itself how a path is read
// (literalPathspecs).
func gitEnv(overrides ...string) []string {
	drop := map[string]bool{"LC_ALL": true, "LANG": true, "LANGUAGE": true, "LC_MESSAGES": true}
	for _, k := range slices.Concat(gitLocalEnvVars, gitPathspecEnvVars) {
		drop[k] = true
	}
	for _, o := range overrides {
		k, _, _ := strings.Cut(o, "=")
		drop[k] = true
	}
	base := os.Environ()
	out := make([]string, 0, len(base)+1+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if drop[k] {
			continue
		}
		out = append(out, kv)
	}
	return append(append(out, "LC_ALL=C"), overrides...)
}

// gitLocalEnvVars is `git rev-parse --local-env-vars` (git 2.x), the variables
// that tell git WHICH repository and index to operate on — the set a hook
// exports to its children. Frozen here rather than asked of git per call: the
// list has been stable for a decade, and asking would itself run under the
// inherited environment.
var gitLocalEnvVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR",
}

// gitPathspecEnvVars are git's settings for how every pathspec is read
// (git(1)). A git that is run with --literal-pathspecs hands the first to its
// hooks, set to 1, and a furrow started there had Commit's ":(literal)" read as
// part of a file's name: the commit matched no file. Under the glob or the
// icase one git refuses --literal-pathspecs outright, in the `git status` every
// sync begins with (t-rxzd's review).
var gitPathspecEnvVars = []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"}

// whyFailed is why a git call failed, for an error message: git's own words on
// stderr, or else err, which is what it said on stdout (saidOnStdout), why it
// did not start ("argument list too long") or how it ended.
func whyFailed(stderr string, err error) string {
	if l := firstLine(stderr); l != "" {
		return l
	}
	return err.Error()
}

// firstLine trims a git stderr blob to its first non-empty line — enough for
// an error message without pasting a whole hint block. "" when it has none.
func firstLine(s string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// lastWords is the end of what a failed git printed, as one line for an error
// message: its last three lines, and how many came before them. A hook ends on
// why it refused and on the way round it, after everything it checked. The
// details hold all of it.
func lastWords(said string) string {
	const most = 3
	var lines []string
	for _, line := range strings.FieldsFunc(said, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if more := len(lines) - most; more > 0 {
		return fmt.Sprintf("… (%d more before these); %s", more, strings.Join(lines[more:], "; "))
	}
	return strings.Join(lines, "; ")
}

// pushClosing starts the line git ends a push on that it began and gave up:
// the pre-push hook refused, or the remote did.
const pushClosing = "error: failed to push some refs to "

// pushWords is why a push failed that no ref's status line explains, for an
// error message. Before pushClosing the words are the refuser's, a pre-push
// hook's most often, and the reason is where they end (lastWords). A git that
// died before it began says why in one "fatal:" line and puts its advice after
// it (errorLine): the last lines of that are the advice alone.
func pushWords(said string, err error) string {
	if i := strings.LastIndex("\n"+said, "\n"+pushClosing); i >= 0 {
		if words := lastWords(said[:i]); words != "" {
			return words
		}
	}
	return errorLine(said, err)
}

// errorLine picks the most diagnostic line of a git stderr blob: push failures
// open with a bland "To <url>" line, and the actual reason lives in the
// "error:"/"fatal:"/"! [remote rejected]" line below it. Falls back to
// whyFailed when no such line exists.
func errorLine(stderr string, err error) string {
	for l := range strings.SplitSeq(stderr, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "error:") || strings.HasPrefix(t, "fatal:") || strings.HasPrefix(t, "!") {
			return t
		}
	}
	return whyFailed(stderr, err)
}
