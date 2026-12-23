package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The tests here are the pushes that a remote turns down: by a rule of its own,
// or by a race lost inside the server.

func originOf(t *testing.T, git, clone string) string {
	t.Helper()
	return strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
}

func writeServerHook(t *testing.T, origin, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(origin, "hooks", name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A server's hook means what it says, whoever writes in this checkout meanwhile:
// one push, no invitation to repeat it, and the server's words in the message.
func TestSyncStopsAtARuleOfTheRemote(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 2)
	replay := coWrite(t, git, clone, func(b *App) error { return label(b, ids[1], "written-during-the-push") })
	pushes := writePrePush(t, clone, replay+"\n")
	writeServerHook(t, originOf(t, git, clone), "pre-receive", "cat >/dev/null\necho 'lint: epic-required' >&2\nexit 1\n")

	if err := label(a, ids[0], "the-callers-own"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || !p.Committed || p.Pushed || p.Complete || pushes() != 1 {
		t.Fatalf("sync = %+v after %d pushes (progress %+v); want git-failed, not retryable, after one", err, pushes(), p)
	}
	for _, want := range []string{"pre-receive hook declined", "lint: epic-required", "intact here"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message does not say %q: %s", want, fe.Msg)
		}
	}
	if shard := gittest.RunGit(t, git, clone, "show", "HEAD:"+DirName+"/"+core.TaskPath(ids[0])); !strings.Contains(shard, "the-callers-own") {
		t.Errorf("the local commit is gone:\n%s", shard)
	}
}

// Two pushes that meet inside the server: git has compared the tips and found
// nothing wrong, and then the server cannot move the ref. That is a lost race
// like any other, though the server reports it as a refusal. An update hook, which
// runs between the two, plays the other push.
func TestSyncPushesAgainAfterARaceLostInTheServer(t *testing.T) {
	t.Parallel()
	for name, hook := range map[string]struct{ first, then string }{
		"the other push moved the branch": {first: "git update-ref refs/heads/main refs/heads/aside"},
		"the other push holds the lock":   {first: ": >refs/heads/main.lock", then: "rm -f refs/heads/main.lock"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, a, ids := openPushBoard(t, 1)
			origin := originOf(t, git, clone)
			other := filepath.Join(t.TempDir(), "other")
			gittest.RunGit(t, git, clone, "clone", "-q", origin, other)
			gittest.RunGit(t, git, other, "-c", "user.name=o", "-c", "user.email=o@e", "commit", "-q", "--allow-empty", "-m", "from another clone")
			gittest.RunGit(t, git, other, "push", "-q", "origin", "HEAD:refs/heads/aside")
			met := filepath.ToSlash(filepath.Join(t.TempDir(), "met"))
			writeServerHook(t, origin, "update", "if [ ! -f '"+met+"' ]; then : >'"+met+"'; "+hook.first+"; exit 0; fi\n"+hook.then+"\n")
			pushes := writePrePush(t, clone, "")

			if err := label(a, ids[0], "the-callers-own"); err != nil {
				t.Fatal(err)
			}
			p, err := a.Sync(context.Background(), SyncOpts{})
			if err != nil || !p.Pushed || !p.Complete || pushes() != 2 {
				t.Fatalf("sync = %v after %d pushes (progress %+v); want the second push through", err, pushes(), p)
			}
			if got, want := remoteTip(t, git, origin, "main"), headOf(t, git, clone); got != want {
				t.Errorf("the remote's main is %q; want HEAD, %s", got, want)
			}
		})
	}
}
