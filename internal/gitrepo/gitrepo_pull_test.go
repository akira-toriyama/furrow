package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// behindClone is a clone with one commit of its own whose origin has moved one
// commit ahead since: the state a pull starts from.
func behindClone(t *testing.T, git string) (clone string) {
	t.Helper()
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	seed := initRepo(t, git)
	gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")

	clone = filepath.Join(t.TempDir(), "b")
	gittest.RunGit(t, git, filepath.Dir(clone), "clone", "-q", origin, clone)
	gittest.RunGit(t, git, clone, "config", "user.name", "t")
	gittest.RunGit(t, git, clone, "config", "user.email", "t@e")

	for dir, file := range map[string]string{seed: "upstream.txt", clone: "local.txt"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", file)
	}
	gittest.RunGit(t, git, seed, "push", "-q")
	return clone
}

// The pull is two calls so the caller can read both sides in between. That
// only works if Fetch moves the tracking ref and NOTHING else — HEAD, the
// index and a dirty file are as they were — and RebaseUpstream then replays
// onto exactly the ref Fetch moved.
func TestFetchMovesOnlyTheTrackingRef(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	clone := behindClone(t, git)
	if err := os.WriteFile(filepath.Join(clone, "README"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		return gittest.RunGit(t, git, clone, "rev-parse", "HEAD") + gittest.RunGit(t, git, clone, "write-tree") +
			gittest.RunGit(t, git, clone, "status", "--porcelain") + gittest.RunGit(t, git, clone, "stash", "list")
	}
	before, upstream := state(), gittest.RunGit(t, git, clone, "rev-parse", "@{u}")

	r, err := Open(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != before {
		t.Errorf("Fetch changed the checkout:\n got %s\nwant %s", got, before)
	}
	if gittest.RunGit(t, git, clone, "rev-parse", "@{u}") == upstream {
		t.Error("Fetch left the tracking ref where it was; there is nothing to read between the halves")
	}
	if ahead, behind, _, err := r.AheadBehind(ctx); err != nil || ahead != 1 || behind != 1 {
		t.Errorf("after Fetch: ahead %d behind %d (%v), want 1 and 1", ahead, behind, err)
	}

	if err := r.RebaseUpstream(ctx); err != nil {
		t.Fatal(err)
	}
	if ahead, behind, _, err := r.AheadBehind(ctx); err != nil || ahead != 1 || behind != 0 {
		t.Errorf("after RebaseUpstream: ahead %d behind %d (%v), want 1 and 0", ahead, behind, err)
	}
	if data, err := os.ReadFile(filepath.Join(clone, "README")); err != nil || string(data) != "dirty\n" {
		t.Errorf("the dirty file did not come back from the autostash: %q (%v)", data, err)
	}
}

// A fetch that loses the tracking ref's lock is the co-writer race sync
// retries; one that cannot reach the remote is a plain git-failed naming the
// fetch. Both classifications lived in the one-call pull and must survive the
// split.
func TestFetchClassifiesItsFailures(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()

	t.Run("a locked tracking ref is transient", func(t *testing.T) {
		clone := behindClone(t, git)
		lock := filepath.Join(clone, ".git", "refs", "remotes", "origin", "main.lock")
		if err := os.WriteFile(lock, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := Open(ctx, clone)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Fetch(ctx); !errors.Is(err, ErrTransientRace) {
			t.Errorf("Fetch against a locked ref = %v, want ErrTransientRace", err)
		}
	})

	t.Run("an unreachable remote is git-failed", func(t *testing.T) {
		clone := behindClone(t, git)
		gittest.RunGit(t, git, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
		r, err := Open(ctx, clone)
		if err != nil {
			t.Fatal(err)
		}
		err = r.Fetch(ctx)
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindGitFailed || !strings.HasPrefix(fe.Msg, "git fetch: ") || errors.Is(err, ErrTransientRace) {
			t.Errorf("Fetch from a remote that is gone = %v, want a terminal git-failed naming the fetch", err)
		}
	})
}
