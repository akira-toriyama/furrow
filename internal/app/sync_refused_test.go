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
// by a race lost inside the server, or at a place the tracking ref does not
// stand for.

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

// Nothing is ahead of upstream, and the place the push goes to refuses it. What
// upstream has says nothing about that place, so this is no finished sync.
func TestSyncFailsWhenAnotherPlaceRefusesThePush(t *testing.T) {
	t.Parallel()
	for name, configure := range map[string]func(git, clone, elsewhere string){
		"a pushRemote": func(git, clone, elsewhere string) {
			gittest.RunGit(t, git, clone, "remote", "add", "elsewhere", elsewhere)
			gittest.RunGit(t, git, clone, "config", "branch.main.pushRemote", "elsewhere")
			gittest.RunGit(t, git, clone, "config", "push.default", "current")
		},
		"a push URL": func(git, clone, elsewhere string) {
			gittest.RunGit(t, git, clone, "remote", "set-url", "--push", "origin", elsewhere)
		},
		"a push refspec": func(git, clone, elsewhere string) {
			gittest.RunGit(t, git, clone, "fetch", "-q", elsewhere, "main")
			gittest.RunGit(t, git, clone, "push", "-q", "origin", "FETCH_HEAD:refs/heads/other")
			gittest.RunGit(t, git, clone, "config", "remote.origin.push", "refs/heads/main:refs/heads/other")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, a, _ := openPushBoard(t, 1)
			elsewhere := t.TempDir()
			gittest.RunGit(t, git, elsewhere, "init", "-q", "--bare", "-b", "main")
			gittest.RunGit(t, git, clone, "push", "-q", elsewhere, "main")
			// It has moved on, with a commit this clone never sees.
			gittest.RunGit(t, git, elsewhere, "-c", "user.name=o", "-c", "user.email=o@e", "update-ref", "refs/heads/main",
				strings.TrimSpace(gittest.RunGit(t, git, elsewhere, "-c", "user.name=o", "-c", "user.email=o@e", "commit-tree", "-p", "main", "-m", "elsewhere", "main^{tree}")))
			configure(git, clone, elsewhere)

			p, err := a.Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindSyncPushRejected || p.Pushed || p.Complete {
				t.Fatalf("sync = %+v (progress %+v); want sync-push-rejected", err, p)
			}
			// Running it again fetches the same upstream and is refused for the
			// same commits: `retryable` would send a caller round for good (t-gf4y).
			if fe.Retryable {
				t.Errorf("the refusal is retryable, and no re-run gets past it: %s", fe.Msg)
			}
			to := "git push goes to " + elsewhere + ", and this branch pulls from " + originOf(t, git, clone)
			if name == "a push refspec" {
				to = "git push writes other at " + originOf(t, git, clone) + ", and this branch pulls main from " + originOf(t, git, clone)
			}
			if !strings.Contains(fe.Msg, to) || !strings.Contains(fe.Msg, "intact here") {
				t.Errorf("the message does not name the place the push goes to (%s), or where the commit is: %s", to, fe.Msg)
			}
			if name == "a push URL" {
				cmd := "`git -C " + toplevel(t, clone) + " remote set-url --push origin " + originOf(t, git, clone) + "`"
				if !strings.Contains(fe.Msg, cmd) {
					t.Errorf("the message lacks the command %s: %s", cmd, fe.Msg)
				}
			}
		})
	}
}

// The branch is gone from the remote, and the tracking ref the fetch left behind
// still has every commit of this checkout. A push the board's own hook refuses
// while a co-writer writes is then no finished sync either: the remote has none
// of it.
func TestSyncFailsWhenTheRemoteLostTheBranchAndTheHookRefuses(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	origin := originOf(t, git, clone)
	gittest.RunGit(t, git, origin, "branch", "-m", "main", "trunk")
	gittest.RunGit(t, git, clone, "config", "fetch.prune", "false")
	replay := coWrite(t, git, clone, func(b *App) error { return label(b, ids[0], "written-during-the-push") })
	writePrePush(t, clone, "if [ $n = 1 ]; then "+replay+"fi\nexit 1\n")

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err == nil || p.Pushed || p.Complete {
		t.Fatalf("sync = %v (progress %+v); want it to fail", err, p)
	}
	if tip := remoteTip(t, git, origin, "main"); tip != "" {
		t.Errorf("the remote's main is %s; it was to stay gone, or this test proves nothing", tip)
	}
}
