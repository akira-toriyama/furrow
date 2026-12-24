package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// Another git that takes .git/index.lock between a rebase's autostash and its
// reset ends that rebase, and git leaves rebase-merge behind holding the
// autostash alone. A `git status` in the same checkout is enough. It was
// reported as git-failed with a rebase in progress, whose abort then failed
// too, and every later sync met it as sync-busy (t-z0q8). It is the lock race
// it looks like: retried, with nothing left behind.
func TestRebaseUpstreamThatLosesTheLockAtItsResetLeavesNothing(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()

	// git fires post-index-change after every index write. run rebases a dirty
	// clone under such a hook, which counts the writes made before the
	// autostash file is there, and takes the lock at write number lockAt.
	run := func(lockAt int) (clone string, writes int, err error) {
		clone = behindClone(t, git)
		dir := t.TempDir()
		count := filepath.ToSlash(filepath.Join(dir, "count"))
		hook := "#!/bin/sh\n[ -f .git/rebase-merge/autostash ] && exit 0\n" +
			"n=$(($(cat '" + count + "' 2>/dev/null || echo 0) + 1)); echo $n > '" + count + "'\n" +
			"[ $n -eq " + strconv.Itoa(lockAt) + " ] && : > .git/index.lock\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "post-index-change"), []byte(hook), 0o755); err != nil { //nolint:gosec // a hook must be executable
			t.Fatal(err)
		}
		r, oerr := Open(ctx, clone)
		if oerr != nil {
			t.Fatal(oerr)
		}
		if err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clone, "README"), []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, clone, "config", "core.hooksPath", dir)
		err = r.RebaseUpstream(ctx)
		data, rerr := os.ReadFile(filepath.Join(dir, "count"))
		if rerr != nil {
			t.Fatalf("the hook never ran: %v", rerr)
		}
		writes, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		return clone, writes, err
	}
	_, last, err := run(-1)
	if err != nil {
		t.Fatalf("the rebase nobody disturbs must succeed: %v", err)
	}

	clone, _, err := run(last)
	if !errors.Is(err, ErrTransientRace) || !strings.Contains(err.Error(), "index.lock") {
		t.Errorf("RebaseUpstream = %v; want ErrTransientRace naming index.lock", err)
	}
	if _, serr := os.Stat(filepath.Join(clone, ".git", "rebase-merge")); serr == nil {
		t.Error("rebase-merge is still there: every later rebase would be refused")
	}
	if b, rerr := os.ReadFile(filepath.Join(clone, "README")); rerr != nil || string(b) != "dirty\n" {
		t.Errorf("README = %q (%v); want the dirty file as it was", b, rerr)
	}
	if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
		t.Errorf("stash = %q; want no entry for what the working tree still has", out)
	}
}

// Should the rebase be alive after all, ClearRebaseLeftover may at worst move
// its autostash to the stash; and an autostash it cannot store stays where it is.
func TestClearRebaseLeftoverLosesNothingWhenItFails(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	setup := func(t *testing.T, autostash string) (*Repo, string, RebaseLeftover) {
		t.Helper()
		dir := initRepo(t, git)
		state := filepath.Join(dir, ".git", "rebase-merge")
		if autostash == "" {
			if err := os.WriteFile(filepath.Join(dir, "README"), []byte("dirty\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			autostash = strings.TrimSpace(gittest.RunGit(t, git, dir, "stash", "create"))
			gittest.RunGit(t, git, dir, "reset", "-q", "--hard")
		}
		if err := os.Mkdir(state, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "autostash"), []byte(autostash+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		left, ok := r.RebaseLeftover(ctx)
		if !ok || left.Autostash != autostash {
			t.Fatalf("RebaseLeftover = %+v, %v; want the autostash %s", left, ok, autostash)
		}
		return r, state, left
	}

	t.Run("the rebase went on", func(t *testing.T) {
		r, state, left := setup(t, "")
		todo := filepath.Join(state, "git-rebase-todo")
		if err := os.WriteFile(todo, []byte("pick 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if stashed, err := r.ClearRebaseLeftover(ctx, left); err == nil || !stashed {
			t.Errorf("ClearRebaseLeftover = %v, %v; want the autostash stored and a refusal to go on", stashed, err)
		}
		if _, err := os.Stat(todo); err != nil {
			t.Errorf("the running rebase lost its state: %v", err)
		}
		if es := r.StashEntries(ctx); len(es) != 1 || es[0].Commit != left.Autostash || es[0].Subject != AutostashSubject {
			t.Errorf("stash = %+v; want the autostash under git's own subject", es)
		}
	})
	t.Run("the stash refuses it", func(t *testing.T) {
		r, state, left := setup(t, strings.Repeat("0", 39)+"1")
		if stashed, err := r.ClearRebaseLeftover(ctx, left); core.AsError(err) == nil || stashed {
			t.Errorf("ClearRebaseLeftover = %v, %v; want git's refusal", stashed, err)
		}
		if _, err := os.Stat(filepath.Join(state, "autostash")); err != nil {
			t.Errorf("the autostash's name is lost: %v", err)
		}
	})
}
