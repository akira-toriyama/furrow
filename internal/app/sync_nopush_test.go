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

// The tests here are the syncs that have nothing to send: which of them leave
// the push out, and which only look as if they could. A pre-push hook counts the
// pushes (writePrePush).

func remoteTip(t *testing.T, git, repo, branch string) string {
	t.Helper()
	return strings.TrimSpace(gittest.RunGit(t, git, repo, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch))
}

func headOf(t *testing.T, git, clone string) string {
	t.Helper()
	return strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "HEAD"))
}

// A sync that only reads: it pulls what another clone published, runs no push,
// and says `pushed` all the same, as the remote has every commit of the branch.
// A body left for its author is named as ever.
func TestSyncWithNothingToSendRunsNoPush(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	pushes := writePrePush(t, clone, "exit 1\n")

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || p.Committed || !p.Pulled || !p.Pushed || !p.Complete || pushes() != 0 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want it pulled, pushed and complete after none", err, pushes(), p)
	}

	other := filepath.Join(t.TempDir(), "other")
	gittest.RunGit(t, git, clone, "clone", "-q", strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin")), other)
	for _, kv := range [][2]string{{"user.name", "o"}, {"user.email", "o@e"}} {
		gittest.RunGit(t, git, other, "config", kv[0], kv[1])
	}
	b := openBoard(t, other)
	if err := label(b, ids[0], "from-another-clone"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, DirName, "bodies", ids[0]+".md"), []byte("# task 0\n\nsomebody's draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err = openBoard(t, clone).Sync(context.Background(), SyncOpts{})
	if err != nil || p.Committed || !p.Pushed || p.Complete || len(p.PendingBodies) != 1 || pushes() != 0 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want it pushed after none, and the body pending", err, pushes(), p)
	}
	if len(p.Incoming) != 1 || p.Incoming[0].ID != ids[0] {
		t.Errorf("incoming = %+v; want the other clone's %s", p.Incoming, ids[0])
	}
}

// A clone whose remote refuses the connection of a push, which is what a
// read-only deploy key does, can run a plain sync until it has something to send.
func TestSyncReadsWithoutTheRightToPush(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	gittest.RunGit(t, git, clone, "config", "remote.origin.receivepack", "false")

	if p, err := a.Sync(context.Background(), SyncOpts{}); err != nil || !p.Pushed || !p.Complete {
		t.Fatalf("sync = %v (progress %+v); want it done, there is nothing to send", err, p)
	}

	if err := label(a, ids[0], "a-write"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindGitFailed || !p.Committed || p.Pushed || p.Complete {
		t.Fatalf("sync = %v (progress %+v); want the push of the write to fail", err, p)
	}
	// The commit is still here, so the next sync has something to send too.
	if p, err := a.Sync(context.Background(), SyncOpts{}); err == nil || p.Pushed || p.Complete {
		t.Fatalf("sync = %v (progress %+v); want the unpushed commit to fail again", err, p)
	}
}

// A commit this sync did not make is still something to send: another writer
// of the checkout committed it and never pushed.
func TestSyncSendsACommitItFound(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	if err := label(a, ids[0], "left-behind"); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "commit", "-q", "-am", "another writer's")
	pushes := writePrePush(t, clone, "")

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || p.Committed || !p.Pushed || !p.Complete || pushes() != 1 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want nothing committed and one push", err, pushes(), p)
	}
	if shard := onRemote(t, git, clone, core.TaskPath(ids[0])); !strings.Contains(shard, "left-behind") {
		t.Errorf("the commit is not on the remote:\n%s", shard)
	}
}

// Nothing is ahead of upstream here, and the push goes somewhere else, which
// lacks the board: the tracking ref cannot answer for that place.
func TestSyncPushesToAPlaceItDidNotFetchFrom(t *testing.T) {
	t.Parallel()
	for name, configure := range map[string]func(git, clone, origin, elsewhere string){
		"a pushRemote": func(git, clone, _, elsewhere string) {
			gittest.RunGit(t, git, clone, "remote", "add", "elsewhere", elsewhere)
			gittest.RunGit(t, git, clone, "config", "branch.main.pushRemote", "elsewhere")
			gittest.RunGit(t, git, clone, "config", "push.default", "current")
		},
		"a push URL": func(git, clone, _, elsewhere string) {
			gittest.RunGit(t, git, clone, "remote", "set-url", "--push", "origin", elsewhere)
		},
		"a second push URL": func(git, clone, origin, elsewhere string) {
			gittest.RunGit(t, git, clone, "remote", "set-url", "--add", "--push", "origin", origin)
			gittest.RunGit(t, git, clone, "remote", "set-url", "--add", "--push", "origin", elsewhere)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, a, _ := openPushBoard(t, 1)
			origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
			elsewhere := t.TempDir()
			gittest.RunGit(t, git, elsewhere, "init", "-q", "--bare", "-b", "main")
			configure(git, clone, origin, elsewhere)

			p, err := a.Sync(context.Background(), SyncOpts{})
			if err != nil || p.Committed || !p.Pushed {
				t.Fatalf("sync = %v (progress %+v)", err, p)
			}
			if got, want := remoteTip(t, git, elsewhere, "main"), headOf(t, git, clone); got != want {
				t.Errorf("the place the push goes to is at %q; want HEAD, %s", got, want)
			}
		})
	}
}

// The branch is gone from the remote. A fetch says nothing about it and leaves
// the tracking ref, so nothing reads as ahead while the remote has none of it.
func TestSyncPushesABranchTheRemoteLost(t *testing.T) {
	t.Parallel()
	git, clone, a, _ := openPushBoard(t, 1)
	origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
	// Renamed, so another branch still stands at the same commit.
	gittest.RunGit(t, git, origin, "branch", "-m", "main", "trunk")
	gittest.RunGit(t, git, clone, "config", "fetch.prune", "false")

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed {
		t.Fatalf("sync = %v (progress %+v)", err, p)
	}
	if got, want := remoteTip(t, git, origin, "main"), headOf(t, git, clone); got != want {
		t.Errorf("sync said pushed, and the remote's main is %q; want HEAD, %s", got, want)
	}
}
