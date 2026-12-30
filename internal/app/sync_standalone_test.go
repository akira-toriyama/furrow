package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// The sync of a standalone board whose branch tracks no upstream is the
// commit alone (t-jetx). It was sync-no-upstream, exit 2, with nothing
// committed: on one such board a hand-edited body went to `git commit` by hand
// some 390 times in six weeks, and autocommit's warnings sent the operator to
// that same refusal.

// standaloneRepo is the README's standalone recipe in a temporary directory:
// a git repository with no remote, holding a board whose config.toml says
// mode = "standalone", committed. withCommit false leaves the branch with no
// commit at all (`git init`, `furrow init`, and nothing else).
func standaloneRepo(t *testing.T, withCommit bool) (git, dir string) {
	t.Helper()
	git = gittest.GitOrSkip(t)
	dir = t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, dir, "config", kv[0], kv[1])
	}
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	setStandalone(t, dir)
	if withCommit {
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", "board")
	}
	return git, dir
}

// setStandalone uncomments the template's mode line as `mode = "standalone"`.
func setStandalone(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, DirName, "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), `# mode = "shared"`, `mode = "standalone"`, 1)
	if text == string(b) {
		t.Fatal(`config.toml has no "# mode = \"shared\"" line to set`)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openStandalone(t *testing.T, dir string) *App {
	t.Helper()
	a := openBoard(t, dir)
	if a.Cfg.Mode != config.ModeStandalone {
		t.Fatalf("the board's mode is %q, want %q", a.Cfg.Mode, config.ModeStandalone)
	}
	return a
}

// handEdit writes a body as an editor does, past furrow: no journal entry.
func handEdit(t *testing.T, dir, id, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, DirName, filepath.FromSlash(core.BodyPath(id))), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func porcelain(t *testing.T, git, dir string) string {
	t.Helper()
	return strings.TrimSpace(gittest.RunGit(t, git, dir, "status", "--porcelain"))
}

// The done condition of t-jetx, on the board it was found on: the writes and a
// hand-edited body are committed by `furrow sync` and `furrow sync
// --include-body <id>`, by the rules a shared board's sync has, at exit 0,
// and nothing is fetched, pulled or pushed.
func TestStandaloneSyncCommitsTheBoardWithNoUpstream(t *testing.T) {
	t.Parallel()
	git, dir := standaloneRepo(t, true)
	a := openStandalone(t, dir)
	task, err := a.Add("x", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || p.Pulled || p.Pushed || p.Conflict || !p.LocalOnly || !p.Complete {
		t.Errorf("progress = %+v; want committed, local_only and complete, with nothing pulled or pushed", p)
	}
	if out := porcelain(t, git, dir); out != "" {
		t.Errorf("the sync left the board uncommitted:\n%s", out)
	}
	subject := gittest.RunGit(t, git, dir, "log", "-1", "--format=%B")
	if !strings.HasPrefix(subject, DefaultSyncMessage+"\n") || !strings.Contains(subject, "Furrow-sync: ") {
		t.Errorf("the commit is not a sync commit:\n%s", subject)
	}
	if line := p.SyncSummary(); line != "sync: committed=true pulled=false pushed=false conflict=false local_only=true" {
		t.Errorf("summary = %q", line)
	}

	// A body edited by hand is the author's, as on a shared board: a plain
	// sync leaves it and says so, and --include-body commits it.
	handEdit(t, dir, task.ID, "# x\n\nedited by hand\n")
	p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{})
	if err != nil || p.Committed || !slices.Equal(p.PendingBodies, []string{task.ID}) || p.Complete || !p.LocalOnly {
		t.Fatalf("a plain sync must leave the hand edit pending: %v (progress %+v)", err, p)
	}
	p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{Bodies: []string{task.ID}})
	if err != nil || !p.Committed || !slices.Equal(p.CommittedBodies, []string{task.ID}) || len(p.PendingBodies) != 0 || !p.Complete || !p.LocalOnly {
		t.Fatalf("--include-body must commit the hand edit: %v (progress %+v)", err, p)
	}
	if out := porcelain(t, git, dir); out != "" {
		t.Errorf("--include-body left the body uncommitted:\n%s", out)
	}
	if got := gittest.RunGit(t, git, dir, "show", "HEAD:"+DirName+"/"+core.BodyPath(task.ID)); !strings.Contains(got, "edited by hand") {
		t.Errorf("the commit does not hold the hand edit:\n%s", got)
	}

	// --all-bodies and -m, the same way; and --include-body still refuses an
	// id that names nothing, before anything is committed.
	handEdit(t, dir, task.ID, "# x\n\nedited again\n")
	if _, err := openStandalone(t, dir).Sync(context.Background(), SyncOpts{Bodies: []string{"t-nope"}}); core.AsError(err) == nil || core.AsError(err).Code != core.CodeValidation {
		t.Errorf("--include-body of no task: want a validation error, got %v", err)
	}
	p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{AllBodies: true, Message: ":memo:(board)= by hand"})
	if err != nil || !p.Committed || !p.Complete || !p.LocalOnly {
		t.Fatalf("--all-bodies: %v (progress %+v)", err, p)
	}
	if got := gittest.RunGit(t, git, dir, "log", "-1", "--format=%s"); strings.TrimSpace(got) != ":memo:(board)= by hand" {
		t.Errorf("-m was not the subject: %q", got)
	}

	// Nothing to commit is a clean success too.
	p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{})
	if err != nil || p.Committed || !p.Complete || !p.LocalOnly {
		t.Errorf("a clean board: %v (progress %+v)", err, p)
	}
}

// `git init`, `furrow init`, `furrow add`, `furrow sync`: on a standalone
// board the sync makes the branch's first commit, where a shared board's names
// the first commit and the push it lacks (TestSyncOnARepoWithNoCommitsNamesTheFirstCommit).
func TestStandaloneSyncMakesTheFirstCommit(t *testing.T) {
	t.Parallel()
	git, dir := standaloneRepo(t, false)
	a := openStandalone(t, dir)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Committed || !p.LocalOnly || !p.Complete {
		t.Fatalf("sync on a branch with no commit: %v (progress %+v)", err, p)
	}
	if n := strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-list", "--count", "HEAD")); n != "1" {
		t.Errorf("commits = %s, want the one the sync made", n)
	}
	if out := porcelain(t, git, dir); out != "" {
		t.Errorf("the first commit left the board out:\n%s", out)
	}
}

// What a shared board's refusal says now: the way to share the board, and the
// mode that keeps it on one machine. Following the second, the same sync
// commits.
func TestSyncNoUpstreamNamesTheStandaloneMode(t *testing.T) {
	t.Parallel()
	git, dir := standaloneRepo(t, true)
	// Back to shared, as `furrow init` leaves a board.
	path := filepath.Join(dir, DirName, "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), `mode = "standalone"`, `# mode = "shared"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "commit", "-qam", "shared")
	a := openBoard(t, dir)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncNoUpstream || fe.Code != core.CodeValidation || p.Committed || p.LocalOnly {
		t.Fatalf("a shared board with no upstream: want sync-no-upstream with nothing committed, got %v (progress %+v)", err, p)
	}
	if !strings.HasSuffix(fe.Msg, "then re-run `furrow sync`. "+keepStandalone) {
		t.Errorf("the message does not end on the standalone mode:\n%s", fe.Msg)
	}

	setStandalone(t, dir)
	p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Committed || !p.LocalOnly || !p.Complete {
		t.Fatalf("after the mode is set the sync commits: %v (progress %+v)", err, p)
	}
	if out := porcelain(t, git, dir); out != "" {
		t.Errorf("left uncommitted:\n%s", out)
	}
}

// A standalone board whose branch does track an upstream — a remote added for
// a backup, say — syncs as before, in all three steps: only the refusal of a
// branch with no upstream changed.
func TestStandaloneSyncWithAnUpstreamStillPushes(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	setStandalone(t, cloneA)
	a := openStandalone(t, cloneA)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Committed || !p.Pulled || !p.Pushed || p.LocalOnly || !p.Complete {
		t.Fatalf("a standalone board with an upstream: %v (progress %+v)", err, p)
	}
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	if got := readFile(t, cloneB, DirName+"/config.toml"); !strings.Contains(got, `mode = "standalone"`) {
		t.Error("the push did not reach the remote")
	}
}

// --pull-only on a board with no upstream has nothing to pull and commits
// nothing: it is the pre-flights alone, and it counts what a plain sync would
// commit, so `complete` keeps its meaning.
func TestStandalonePullOnlyCountsWhatThePlainSyncCommits(t *testing.T) {
	t.Parallel()
	git, dir := standaloneRepo(t, true)
	a := openStandalone(t, dir)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	dirty := porcelain(t, git, dir)
	p, err := a.Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil || p.Committed || p.Pulled || p.Pushed || !p.LocalOnly || p.Complete {
		t.Fatalf("--pull-only: %v (progress %+v)", err, p)
	}
	if u := p.Unpublished; u == nil || u.Commits != 0 || u.Files == 0 {
		t.Errorf("unpublished = %+v, want the files and no commit", u)
	}
	if out := porcelain(t, git, dir); out != dirty {
		t.Errorf("--pull-only changed the checkout:\n%s\nwas\n%s", out, dirty)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil || p.Unpublished != nil || !p.Complete || !p.LocalOnly {
		t.Errorf("--pull-only on a committed board: %v (progress %+v)", err, p)
	}
}

// The pre-flights are the same: what they refuse on a shared board they
// refuse here, before anything is committed — and what they clear, a rebase
// that died before it began, they clear here, as `furrow doctor`, the board
// lock and autocommit's warning tell a standalone operator to have sync do.
func TestStandaloneSyncKeepsThePreflights(t *testing.T) {
	t.Parallel()
	t.Run("a detached HEAD", func(t *testing.T) {
		t.Parallel()
		git, dir := standaloneRepo(t, true)
		gittest.RunGit(t, git, dir, "checkout", "-q", "--detach")
		a := openStandalone(t, dir)
		if _, err := a.Add("x", AddOpts{}); err != nil {
			t.Fatal(err)
		}
		p, err := a.Sync(context.Background(), SyncOpts{})
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncDetachedHead || p.Committed || p.LocalOnly {
			t.Errorf("want sync-detached-head with nothing committed, got %v (progress %+v)", err, p)
		}
	})
	t.Run("a body with conflict markers", func(t *testing.T) {
		t.Parallel()
		git, dir := standaloneRepo(t, true)
		a := openStandalone(t, dir)
		task, err := a.Add("x", AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
			t.Fatal(err)
		}
		handEdit(t, dir, task.ID, "# x\n\n<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n")
		p, err := openStandalone(t, dir).Sync(context.Background(), SyncOpts{Bodies: []string{task.ID}})
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBodyConflictMarker || p.Committed {
			t.Fatalf("want body-conflict-marker with nothing committed, got %v (progress %+v)", err, p)
		}
		// autocommit's warning: "resolve them, then commit by hand or run `furrow sync`".
		handEdit(t, dir, task.ID, "# x\n\nb\n")
		p, err = openStandalone(t, dir).Sync(context.Background(), SyncOpts{Bodies: []string{task.ID}})
		if err != nil || !p.Committed || !p.Complete {
			t.Fatalf("after the markers are resolved: %v (progress %+v)", err, p)
		}
		if out := porcelain(t, git, dir); out != "" {
			t.Errorf("left uncommitted:\n%s", out)
		}
	})
	t.Run("a rebase that died before it began", func(t *testing.T) {
		t.Parallel()
		git, dir := standaloneRepo(t, true)
		writeFiles(t, dir, map[string]string{"notes.md": "notes\n"})
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-qm", "prose")
		writeFiles(t, dir, map[string]string{"notes.md": "notes\nwip\n"})
		plantDeadRebase(t, git, dir)
		a := openStandalone(t, dir)
		p, err := a.Sync(context.Background(), SyncOpts{})
		if err != nil || p.ClearedRebase == nil || !p.LocalOnly {
			t.Fatalf("want the dead rebase cleared and the sync done: %v (progress %+v)", err, p)
		}
		if _, err := os.Stat(filepath.Join(dir, ".git", "rebase-merge")); !os.IsNotExist(err) {
			t.Errorf("the dead rebase is still there: %v", err)
		}
		if got := readFile(t, dir, "notes.md"); got != "notes\nwip\n" {
			t.Errorf("notes.md = %q, want the edit left in place", got)
		}
	})
}
