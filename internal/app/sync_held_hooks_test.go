package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// plantHook makes script a hook of clone, under the name git runs it by.
func plantHook(t *testing.T, clone, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// The commit a --pull-only sync holds this checkout's files in goes nowhere, so
// the repository's hooks have no say in it. A pre-commit hook that refuses
// every commit stopped a sync that makes none, and left the files staged; a
// commit-msg or prepare-commit-msg hook that rewrites the message hid the
// commit from the sync that was to take it back, and it stayed. The rebase runs
// prepare-commit-msg and post-commit for the commits it replays, whatever sync
// asks for, so the message is rewritten there all the same.
func TestSyncPullOnlyHoldsItsFilesWhateverTheHooksDo(t *testing.T) {
	t.Parallel()
	const refuse, reword = "echo refused; exit 1", `echo reworded > "$1"`
	for _, tc := range []struct {
		name    string
		hooks   map[string]string
		refused bool // a plain sync, whose commit the hooks do judge, is refused
	}{
		{name: "pre-commit refuses", hooks: map[string]string{"pre-commit": refuse}, refused: true},
		{name: "commit-msg refuses", hooks: map[string]string{"commit-msg": refuse}, refused: true},
		{name: "commit-msg rewords", hooks: map[string]string{"commit-msg": reword}},
		{name: "prepare-commit-msg rewords", hooks: map[string]string{"prepare-commit-msg": reword}},
		{name: "all four", hooks: map[string]string{
			"pre-commit": refuse, "commit-msg": refuse, "prepare-commit-msg": reword, "post-commit": "exit 1",
		}, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
				t.Fatal(err)
			}
			upstream := gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD")
			before := gittest.RunGit(t, git, cloneB, "status", "--porcelain")
			for name, script := range tc.hooks {
				plantHook(t, cloneB, name, script)
			}

			b := openBoard(t, cloneB)
			p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true})
			if err != nil || !p.Pulled || p.Committed || len(p.MergedShards) != 1 {
				t.Fatalf("Sync --pull-only = %+v, %v; want the two writes merged and nothing committed", p, err)
			}
			if notes := b.TakeNotes(); len(notes) != 0 {
				t.Errorf("notes = %q; want none", notes)
			}
			if got := gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"); got != upstream {
				t.Errorf("HEAD = %s, want upstream's %s and no commit of this sync:\n%s", got, upstream, gittest.RunGit(t, git, cloneB, "log", "-2"))
			}
			if got := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); got != before || !strings.HasPrefix(got, " M ") {
				t.Errorf("status = %q; want it as before the pull, %q", got, before)
			}

			p, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
			if fe := core.AsError(err); tc.refused != (fe != nil && fe.Kind == core.KindGitFailed) {
				t.Errorf("a plain sync = %+v, %v; refused by the hooks: want %v", p, err, tc.refused)
			}
		})
	}
}

// A held commit that is not made, or not replayed, leaves the files as they
// were: changed, and not staged.
func TestSyncPullOnlyThatCannotHoldLeavesNothingStaged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, says string
		stop       func(t *testing.T, git, clone string)
	}{
		{name: "no identity to commit as", says: "git commit-tree", stop: func(t *testing.T, git, clone string) {
			gittest.RunGit(t, git, clone, "config", "user.name", "")
		}},
		{name: "a hook that stops the rebase", says: "refused here", stop: func(t *testing.T, _, clone string) {
			plantHook(t, clone, "prepare-commit-msg", "echo refused here; exit 1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
				t.Fatal(err)
			}
			head := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"))
			before := gittest.RunGit(t, git, cloneB, "status", "--porcelain")
			written := shardBytes(t, cloneB, id)
			tc.stop(t, git, cloneB)

			p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, tc.says) || p.Pulled {
				t.Fatalf("Sync --pull-only = %+v, %v; want git-failed that says %q", p, err, tc.says)
			}
			if d, _ := fe.Details.(map[string]any); d["command"] == nil || d["stderr"] == nil {
				t.Errorf("details = %v; want the command and what it printed", fe.Details)
			}
			assertNothingBegun(t, git, cloneB, head)
			if got := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); got != before || !strings.HasPrefix(got, " M ") {
				t.Errorf("status = %q; want it as before the pull, %q", got, before)
			}
			if got := shardBytes(t, cloneB, id); string(got) != string(written) {
				t.Errorf("the shard = %s, want it as it was written, %s", got, written)
			}
		})
	}
}
