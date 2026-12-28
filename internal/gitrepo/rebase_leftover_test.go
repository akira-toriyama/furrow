package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// Should the rebase be alive after all, ClearRebaseLeftover may at worst move
// its autostash to the stash; and an autostash it cannot store stays where it is.
func TestClearRebaseLeftoverLosesNothingWhenItFails(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	setupIn := func(t *testing.T, dir, autostash string) (*Repo, string, RebaseLeftover) {
		t.Helper()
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
	setup := func(t *testing.T, autostash string) (*Repo, string, RebaseLeftover) {
		t.Helper()
		return setupIn(t, initRepo(t, git), autostash)
	}

	t.Run("the rebase went on", func(t *testing.T) {
		r, state, left := setup(t, "")
		// The first file it writes, which is removed when the rebase is dead.
		head := filepath.Join(state, "head-name")
		if err := os.WriteFile(head, []byte("refs/heads/main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if stashed, err := r.ClearRebaseLeftover(ctx, left); err == nil || !stashed {
			t.Errorf("ClearRebaseLeftover = %v, %v; want the autostash stored and a refusal to go on", stashed, err)
		}
		if _, err := os.Stat(head); err != nil {
			t.Errorf("the running rebase lost its state: %v", err)
		}
		if es := r.StashEntries(ctx); len(es) != 1 || es[0].Commit != left.Autostash || es[0].Subject != AutostashSubject {
			t.Errorf("stash = %+v; want the autostash under git's own subject", es)
		}
	})
	// An autostash that names no stash: an object that is not there, and a
	// commit that is one, but no stash (t-79qd). git's reason was all the
	// error said, and the way out is one command.
	for name, autostash := range map[string]func(t *testing.T, dir string) string{
		"the stash refuses it": func(*testing.T, string) string { return strings.Repeat("0", 39) + "1" },
		"the stash refuses a commit that is no stash": func(t *testing.T, dir string) string {
			return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "HEAD"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := initRepo(t, git)
			r, state, left := setupIn(t, dir, autostash(t, dir))
			stashed, err := r.ClearRebaseLeftover(ctx, left)
			fe := core.AsError(err)
			if fe == nil || stashed {
				t.Fatalf("ClearRebaseLeftover = %v, %v; want git's refusal", stashed, err)
			}
			if _, err := os.Stat(filepath.Join(state, "autostash")); err != nil {
				t.Errorf("the autostash's name is lost: %v", err)
			}
			quit := "`git -C " + core.ShellQuote(r.Toplevel()) + " rebase --quit`"
			if !strings.Contains(fe.Msg, quit) || !strings.Contains(fe.Msg, left.Autostash) {
				t.Errorf("the message must name %s and the commit: %s", quit, fe.Msg)
			}
			// The way out it names: git says that it cannot store the commit, and
			// exits 0 with the directory gone.
			gittest.RunGit(t, git, dir, "rebase", "--quit")
			if _, ok := r.RebaseLeftover(ctx); ok {
				t.Error("the leftover is still there after the command the message names")
			}
		})
	}
}

// git runs a hook file only when it is executable, so one that is not holds no
// rebase (t-79qd): counted, it kept sync from clearing a rebase that had died.
func TestHasHookIsWhatGitRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit: git runs any file of the name")
	}
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := initRepo(t, git)
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(dir, ".git", "hooks", "pre-rebase")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if r.HasHook(ctx, "pre-rebase") {
		t.Fatal("HasHook with no hook file = true")
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r.HasHook(ctx, "pre-rebase") {
		t.Error("HasHook for a file that is not executable = true; git passes over it")
	}
	if err := os.Chmod(hook, 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	if !r.HasHook(ctx, "pre-rebase") {
		t.Error("HasHook for an executable hook file = false")
	}
}

// A leftover is what `git rebase --abort` refuses, and nothing else is: git's own
// answer decides each state a rebase passes through as it writes its files. A
// disk that is full leaves the next one there and empty.
func TestRebaseLeftoverIsWhatGitCannotAbort(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	const empty = "(empty)"
	for _, tc := range []struct {
		state      []string
		wroteState bool
	}{
		{state: nil},
		{state: []string{"autostash"}},
		{state: []string{"autostash" + empty}},
		{state: []string{"interactive"}, wroteState: true},
		{state: []string{"autostash", "interactive", "head-name" + empty}, wroteState: true},
		{state: []string{"interactive", "head-name"}, wroteState: true},
		{state: []string{"interactive", "head-name", "onto" + empty}, wroteState: true},
		{state: []string{"autostash", "interactive", "head-name", "onto"}, wroteState: true},
		{state: []string{"interactive", "head-name", "onto", "orig-head" + empty}, wroteState: true},
		{state: []string{"interactive", "head-name", "onto", "orig-head"}},
		{state: []string{"autostash", "interactive", "head-name", "onto", "orig-head", "quiet"}},
	} {
		t.Run(strings.Join(tc.state, " "), func(t *testing.T) {
			dir := initRepo(t, git)
			if err := os.WriteFile(filepath.Join(dir, "README"), []byte("dirty\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			head := gittest.RunGit(t, git, dir, "rev-parse", "HEAD")
			content := map[string]string{
				"autostash": gittest.RunGit(t, git, dir, "stash", "create"),
				"head-name": gittest.RunGit(t, git, dir, "symbolic-ref", "HEAD"),
				"onto":      head,
				"orig-head": head,
			}
			gittest.RunGit(t, git, dir, "reset", "-q", "--hard")
			merge := filepath.Join(dir, ".git", "rebase-merge")
			plant := func() {
				t.Helper()
				if err := os.Mkdir(merge, 0o755); err != nil {
					t.Fatal(err)
				}
				for _, f := range tc.state {
					name, blank := strings.CutSuffix(f, empty)
					text := content[name]
					if blank {
						text = ""
					}
					if err := os.WriteFile(filepath.Join(merge, name), []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			plant()
			stashed := slices.Contains(tc.state, "autostash")
			r, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}

			left, isLeft := r.RebaseLeftover(ctx)
			if isLeft && left.WroteState != tc.wroteState {
				t.Errorf("WroteState = %v, want %v", left.WroteState, tc.wroteState)
			}
			if isLeft {
				if got, err := r.ClearRebaseLeftover(ctx, left); err != nil || got != stashed {
					t.Errorf("ClearRebaseLeftover = %v, %v; want it cleared, and stashed %v", got, err, stashed)
				}
				if _, err := os.Stat(merge); err == nil {
					t.Error("rebase-merge is still there")
				}
				if n := len(r.StashEntries(ctx)); stashed && n != 1 || !stashed && n != 0 {
					t.Errorf("%d stash entries; want the autostash there, if it had one", n)
				}
				plant() // once more, for git to be asked
			}
			if err := r.AbortRebase(ctx); (err != nil) != isLeft {
				t.Errorf("RebaseLeftover = %v, and `git rebase --abort` says %v; want a leftover exactly when git refuses", isLeft, err)
			}
		})
	}
}
