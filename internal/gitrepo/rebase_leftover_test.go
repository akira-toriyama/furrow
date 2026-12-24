package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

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
