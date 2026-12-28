package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// asideRepo is a repo where changed.txt is edited, gone.txt removed and new.txt
// untracked, with other.txt staged beside them, and the status that makes.
func asideRepo(t *testing.T) (git, repo string, r *Repo, status string) {
	t.Helper()
	git = gittest.GitOrSkip(t)
	repo = initRepo(t, git)
	put(t, repo, map[string]string{"changed.txt": "base\n", "gone.txt": "base\n", "other.txt": "base\n"})
	gittest.RunGit(t, git, repo, "add", "-A")
	gittest.RunGit(t, git, repo, "commit", "-qm", "base")
	put(t, repo, map[string]string{"changed.txt": "edited\n", "new.txt": "new\n", "other.txt": "staged\n"})
	gittest.RunGit(t, git, repo, "add", "other.txt")
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	return git, repo, r, gittest.RunGit(t, git, repo, "status", "--porcelain")
}

var asidePaths = []string{"changed.txt", "gone.txt", "new.txt"}

// The commit has the paths as the working tree has them and nothing else that
// is staged, no hook has seen it, and taken back it leaves what was there.
func TestCommitAsideRunsNoHookAndIsTakenBackWhole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	git, repo, r, before := asideRepo(t)
	log := filepath.Join(t.TempDir(), "log")
	for _, hook := range []string{"pre-commit", "commit-msg", "prepare-commit-msg", "post-commit"} {
		if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", hook), []byte("#!/bin/sh\necho "+hook+" >> '"+log+"'\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A hook a configuration names, which core.hooksPath does not turn off.
	gittest.RunGit(t, git, repo, "config", "hook.named.command", "echo named >> '"+log+"'; false")
	gittest.RunGit(t, git, repo, "config", "hook.named.event", "prepare-commit-msg")
	base := strings.TrimSpace(gittest.RunGit(t, git, repo, "rev-parse", "HEAD"))
	at := time.Unix(1_800_000_000, 0)

	if err := r.CommitAside(ctx, "subject\n\ntrailer: x\n", at, asidePaths); err != nil {
		t.Fatal(err)
	}
	if ran, err := os.ReadFile(log); err == nil {
		t.Errorf("hooks ran: %q", ran)
	}
	if got := gittest.RunGit(t, git, repo, "show", "--name-status", "--no-renames", "--format=%s|%P", "HEAD"); got != "subject|"+base+"\n\nM\tchanged.txt\nD\tgone.txt\nA\tnew.txt\n" {
		t.Errorf("the commit = %q", got)
	}
	if got := gittest.RunGit(t, git, repo, "status", "--porcelain"); got != "M  other.txt\n" {
		t.Errorf("status with the commit in place = %q; want the staged file alone", got)
	}
	head, authored := r.HeadAuthored(ctx)
	if !authored.Equal(at) {
		t.Errorf("authored %v, want %v", authored, at)
	}

	if err := r.Uncommit(ctx, head); err != nil {
		t.Fatal(err)
	}
	if err := r.Unstage(ctx, asidePaths); err != nil {
		t.Fatal(err)
	}
	if got := gittest.RunGit(t, git, repo, "status", "--porcelain"); got != before {
		t.Errorf("status = %q; want it as before, %q", got, before)
	}
}

// A commit that is not made leaves the branch, the index and the files as they
// were, whatever stopped it.
func TestCommitAsideThatFailsChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		stop  func(t *testing.T, git, repo string) (undo func())
		check func(t *testing.T, err error)
	}{
		{name: "no identity", stop: func(t *testing.T, git, repo string) func() {
			gittest.RunGit(t, git, repo, "config", "user.name", "")
			return func() {}
		}, check: func(t *testing.T, err error) { assertSaid(t, err, "git commit-tree", "fatal: ") }},
		{name: "another git holds the index", stop: lockIn("index.lock"), check: assertTransient},
		{name: "another git holds the branch", stop: lockIn("HEAD.lock"), check: assertTransient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, repo, r, before := asideRepo(t)
			base := r.Head(ctx)
			undo := tc.stop(t, git, repo)
			err := r.CommitAside(ctx, "m", time.Now(), asidePaths)
			undo()
			tc.check(t, err)
			if got := r.Head(ctx); got != base {
				t.Errorf("HEAD = %s, want %s", got, base)
			}
			if got := gittest.RunGit(t, git, repo, "status", "--porcelain"); got != before {
				t.Errorf("status = %q; want it as before, %q", got, before)
			}
		})
	}
}

func lockIn(name string) func(t *testing.T, git, repo string) func() {
	return func(t *testing.T, _, repo string) func() {
		lock := filepath.Join(repo, ".git", name)
		if err := os.WriteFile(lock, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return func() { _ = os.Remove(lock) }
	}
}

func assertTransient(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrTransientRace) {
		t.Errorf("err = %v; want ErrTransientRace", err)
	}
}

// Files HEAD has as they are make no commit: a co-writer committed them.
func TestCommitAsideOfWhatHEADHasIsNothingToCommit(t *testing.T) {
	t.Parallel()
	_, _, r, _ := asideRepo(t)
	base := r.Head(context.Background())
	if err := r.CommitAside(context.Background(), "m", time.Now(), []string{"never-there.txt"}); !errors.Is(err, ErrNothingToCommit) {
		t.Errorf("err = %v; want ErrNothingToCommit", err)
	}
	if got := r.Head(context.Background()); got != base {
		t.Errorf("HEAD = %s, want %s", got, base)
	}
}

// The newest of what a rebase can end on: upstream, or a commit of HEAD's that
// it lacks, and none that both have.
func TestNewestAuthored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	git := gittest.GitOrSkip(t)
	repo := initRepo(t, git)
	r, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	commit := func(at string) {
		gittest.RunGit(t, git, repo, "commit", "-q", "--allow-empty", "-m", "at "+at, "--date", "@"+at+" +0000")
	}
	commit("1900000000")
	gittest.RunGit(t, git, repo, "branch", "up")
	commit("1800000005")
	commit("1800000001")
	gittest.RunGit(t, git, repo, "switch", "-q", "up")
	commit("1800000003")
	up := r.Head(ctx)
	gittest.RunGit(t, git, repo, "switch", "-q", "-")
	if got, err := r.NewestAuthored(ctx, up); err != nil || got.Unix() != 1800000005 {
		t.Errorf("NewestAuthored = %v (%d), %v; want 1800000005, HEAD's own", got, got.Unix(), err)
	}
	gittest.RunGit(t, git, repo, "reset", "-q", "--hard", "up~1")
	if got, err := r.NewestAuthored(ctx, up); err != nil || got.Unix() != 1800000003 {
		t.Errorf("NewestAuthored with no commit of HEAD's = %v (%d), %v; want 1800000003, upstream's", got, got.Unix(), err)
	}
}
