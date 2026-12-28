package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The branch's remote and whether it names an upstream are read from the
// configuration, so they are known for a branch HEAD is not on, for one with
// no commit and for one whose tracking ref is not there, and a name is taken
// as it is spelled.
func TestUpstreamConfig(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir, _ := pushClone(t, git)
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	expect := func(branch, remote string, tracks bool) {
		t.Helper()
		if got, ok := r.UpstreamConfig(ctx, branch); got != remote || ok != tracks {
			t.Errorf("UpstreamConfig(%q) = %q, %v; want %q, %v", branch, got, ok, remote, tracks)
		}
	}
	expect("main", "origin", true)
	gittest.RunGit(t, git, dir, "update-ref", "-d", "refs/remotes/origin/main")
	expect("main", "origin", true)
	gittest.RunGit(t, git, dir, "checkout", "-q", "--detach")
	expect("main", "origin", true)

	gittest.RunGit(t, git, dir, "branch", "-q", "ma.n")
	expect("ma.n", "", false)
	gittest.RunGit(t, git, dir, "config", "branch.ma.n.remote", "other")
	expect("ma.n", "other", false)
	gittest.RunGit(t, git, dir, "config", "branch.ma.n.merge", "refs/heads/main")
	expect("ma.n", "other", true)
	expect("maxn", "", false)

	// A clone of an empty repository: the branch has no commit, and names
	// its upstream all the same.
	empty := t.TempDir()
	gittest.RunGit(t, git, empty, "init", "-q", "--bare", "-b", "main")
	unborn := filepath.Join(t.TempDir(), "c")
	gittest.RunGit(t, git, filepath.Dir(unborn), "clone", "-q", empty, unborn)
	u, err := Open(ctx, unborn)
	if err != nil {
		t.Fatal(err)
	}
	if remote, tracks := u.UpstreamConfig(ctx, "main"); remote != "origin" || !tracks {
		t.Errorf("a branch with no commit: UpstreamConfig = %q, %v; want origin, true", remote, tracks)
	}
}

// While a rebase has HEAD detached, the branch the checkout is on is the one
// the rebase puts HEAD back on.
func TestRebasingBranch(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir, _ := pushClone(t, git)
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got := r.RebasingBranch(ctx); got != "" {
		t.Errorf("with no rebase: RebasingBranch = %q, want none", got)
	}
	stop := func() {
		t.Helper()
		// A step that fails stops the rebase midway, with HEAD detached.
		cmd := exec.Command(git, "rebase", "-q", "-x", "false", "HEAD~1")
		cmd.Dir = dir
		if err := cmd.Run(); err == nil {
			t.Fatal("the rebase did not stop")
		}
		if _, detached, err := r.Branch(ctx); err != nil || !detached {
			t.Fatalf("Branch = detached %v, %v; want HEAD detached by the rebase", detached, err)
		}
	}
	stop()
	if got := r.RebasingBranch(ctx); got != "main" {
		t.Errorf("midway: RebasingBranch = %q, want main", got)
	}
	if op, busy := r.MidOperation(ctx); !busy || op != "rebase" {
		t.Errorf("midway: MidOperation = %q, %v; want the rebase", op, busy)
	}
	gittest.RunGit(t, git, dir, "rebase", "--abort")
	if op, busy := r.MidOperation(ctx); busy {
		t.Errorf("after the abort: MidOperation = %q; want none", op)
	}

	gittest.RunGit(t, git, dir, "checkout", "-q", "--detach")
	stop()
	if got := r.RebasingBranch(ctx); got != "" {
		t.Errorf("a rebase of a detached HEAD: RebasingBranch = %q, want none", got)
	}
}

// Fetch reads the remote it is given, which a plain fetch does not when HEAD
// is on no branch, and PushTargetFetched finds the branch in what such a
// fetch wrote: git marks it "not-for-merge" there.
func TestFetchNamesTheRemoteOfABranchHEADIsNotOn(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir, origin := pushClone(t, git)
	gittest.RunGit(t, git, dir, "push", "-q")
	// The branch pulls from a second remote, and git's default is the first.
	second := t.TempDir()
	gittest.RunGit(t, git, second, "init", "-q", "--bare", "-b", "main")
	gittest.RunGit(t, git, dir, "remote", "add", "second", second)
	gittest.RunGit(t, git, dir, "push", "-q", "-u", "second", "main")
	// Somebody else pushes there.
	other := filepath.Join(t.TempDir(), "other")
	gittest.RunGit(t, git, filepath.Dir(other), "clone", "-q", second, other)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, other, "config", kv[0], kv[1])
	}
	gittest.RunGit(t, git, other, "commit", "-q", "--allow-empty", "-m", "theirs")
	gittest.RunGit(t, git, other, "push", "-q")
	theirs := strings.TrimSpace(gittest.RunGit(t, git, other, "rev-parse", "HEAD"))

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tracking := func() string {
		return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "refs/remotes/second/main"))
	}
	gittest.RunGit(t, git, dir, "checkout", "-q", "--detach")
	if err := r.Fetch(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if tracking() == theirs {
		t.Fatalf("a plain fetch on a detached HEAD read the branch's remote, not git's default (%s): nothing to tell apart", origin)
	}
	remote, _ := r.UpstreamConfig(ctx, "main")
	if err := r.Fetch(ctx, remote, 0); err != nil {
		t.Fatal(err)
	}
	if got := tracking(); got != theirs {
		t.Errorf("the tracking ref = %s after Fetch(%q), want what the remote has (%s)", got, remote, theirs)
	}
	fetchHead, err := os.ReadFile(filepath.Join(dir, ".git", "FETCH_HEAD"))
	if err != nil || !strings.Contains(string(fetchHead), "\tnot-for-merge\tbranch 'main' of ") {
		t.Fatalf("FETCH_HEAD = %q, %v; want git's not-for-merge mark on the branch, which is the case this is about", fetchHead, err)
	}
	if !r.PushTargetFetched(ctx, "main") {
		t.Error("PushTargetFetched = false after a fetch of the branch's remote made while HEAD was on no branch")
	}
}

// HasUnmerged answers from the index: the entries a stash that did not apply
// leaves.
func TestHasUnmerged(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if r.HasUnmerged(ctx) {
		t.Error("a clean index: HasUnmerged = true")
	}
	readme := filepath.Join(dir, "README")
	if err := os.WriteFile(readme, []byte("stashed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "stash", "push", "-q")
	if err := os.WriteFile(readme, []byte("committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "commit", "-qam", "theirs")
	pop := exec.Command(git, "stash", "pop", "-q")
	pop.Dir = dir
	if err := pop.Run(); err == nil {
		t.Fatal("the stash applied: nothing is unmerged")
	}
	if !r.HasUnmerged(ctx) || len(r.ConflictedPaths(ctx)) != 1 {
		t.Errorf("HasUnmerged = %v, ConflictedPaths = %v; want the one unmerged path", r.HasUnmerged(ctx), r.ConflictedPaths(ctx))
	}
}
