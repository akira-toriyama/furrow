package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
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

// ancestorGate is the check a board's own pre-push hook makes of each ref (the
// projects board's, second stage): fast-forward only, by asking whether the
// remote's commit is an ancestor of the pushed one.
const ancestorGate = `while read lref lsha rref rsha; do
  case $rsha in *[!0]*) git merge-base --is-ancestor $rsha $lsha ||
    { echo "non-fast-forward push of $rref: pull first" >&2; exit 1; };; esac
done
`

// writeHook installs a hook in the clone that counts its runs in the returned
// func, as writePrePush does, and leaves stdin to body.
func writeHook(t *testing.T, clone, name, body string) (runs func() int) {
	t.Helper()
	count := filepath.ToSlash(filepath.Join(t.TempDir(), "runs"))
	script := "#!/bin/sh\necho x >>'" + count + "'\nn=$(($(wc -l <'" + count + "')))\n" + body
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() int {
		data, _ := os.ReadFile(count)
		return strings.Count(string(data), "x")
	}
}

// Another clone pushed between this sync's fetch and its push. git gives the
// pre-push hook a push it is about to reject as "fetch first", and a hook that
// asks whether the remote's commit is an ancestor fails on a commit this clone
// does not have: the push ends with no ref rejected, the hook's words and git's
// "fatal: Not a valid commit name". That is the push race, and sync pulls and
// pushes again. It was a git-failed nobody was to retry, which a re-run settled
// (t-hqp5): furrow 11 read the race off the hook's "non-fast-forward", and the
// hook's words are not read any more.
//
// The other clone's push is made by this clone's post-commit hook: after the
// fetch, which is the sync's first step, and before the push.
func TestSyncPushesAgainWhenTheHookRefusedAPushTheRemoteWasAheadOf(t *testing.T) {
	t.Parallel()
	git, clone, other := setupClones(t)
	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	b := openBoard(t, other)
	theirs, err := b.Add("from the other clone", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, other, "add", "-A")
	gittest.RunGit(t, git, other, "commit", "-q", "-m", "the other clone's")
	// A hook's git works on the repository git names in its environment.
	writeHook(t, clone, "post-commit", "[ $n = 1 ] && (unset $(git rev-parse --local-env-vars); git -C '"+filepath.ToSlash(other)+"' push -q)\nexit 0\n")
	pushes := writeHook(t, clone, "pre-push", ancestorGate)

	ours, err := a.Add("from this clone", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete || pushes() != 2 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want the second push through", err, pushes(), p)
	}
	for _, id := range []string{ours.ID, theirs.ID} {
		if shard := onRemote(t, git, clone, core.TaskPath(id)); !strings.Contains(shard, id) {
			t.Errorf("%s is not on the remote:\n%s", id, shard)
		}
	}
	if len(p.Incoming) != 1 || p.Incoming[0].ID != theirs.ID {
		t.Errorf("incoming = %+v; want the other clone's %s, which the second round pulled", p.Incoming, theirs.ID)
	}
}

// The same hook refusing a push the remote was not ahead of means what it says:
// one push, and its failure as it is. So does it when the remote cannot be
// asked, as the push's own failure is then all there is to tell.
func TestSyncLetsAHooksRefusalStandWhenTheRemoteDidNotMove(t *testing.T) {
	t.Parallel()
	for name, hook := range map[string]string{
		"a remote that stood still":   "",
		"a remote that is gone since": "git config remote.origin.url '/nowhere/at/all'\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, a, ids := openPushBoard(t, 1)
			tip := remoteTip(t, git, originOf(t, git, clone), "main")
			pushes := writePrePush(t, clone, hook+"echo 'lint: epic-required' >&2\nexit 1\n")
			if err := label(a, ids[0], "x"); err != nil {
				t.Fatal(err)
			}
			p, err := a.Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || p.Pushed || pushes() != 1 {
				t.Fatalf("sync = %+v after %d pushes (progress %+v); want git-failed, not retryable, after one", err, pushes(), p)
			}
			if fe.Msg != "git push: lint: epic-required" {
				t.Errorf("message = %q; want the push's own failure, in the hook's words", fe.Msg)
			}
			if got := strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "origin/main")); got != tip {
				t.Errorf("origin/main = %s; the remote was at %s, and nothing was pushed", got, tip)
			}
		})
	}
}

// A remote that cannot store the push answers every ref with git's "unpacker
// error". Nobody else is in that, and no re-run gets past it: one push, not the
// three of a race given up, and an error that sends its reader to the remote
// where it said `retryable` and named branch protection (t-5229).
func TestSyncStopsAtARemoteThatCannotStoreThePush(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this user may not write")
	}
	git, clone, a, ids := openPushBoard(t, 1)
	objects := filepath.Join(originOf(t, git, clone), "objects")
	if err := os.Chmod(objects, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(objects, 0o755) })
	pushes := writePrePush(t, clone, "")

	if err := label(a, ids[0], "the-callers-own"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || !p.Committed || p.Pushed || p.Complete || pushes() != 1 {
		t.Fatalf("sync = %+v after %d pushes (progress %+v); want git-failed, not retryable, after one", err, pushes(), p)
	}
	for _, want := range []string{"the remote could not store what was pushed", "can be written", "has room", "(unpacker error)", "intact here"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message does not say %q: %s", want, fe.Msg)
		}
	}
	if strings.Contains(fe.Msg, "branch protection") {
		t.Errorf("the message names a rule of the remote's, and there is none: %s", fe.Msg)
	}
}

// Under push.default=simple, git's default, git pushes nothing from a branch
// named unlike the one it pulls. A sync with nothing to send ran `git push` all
// the same and failed on it every time; one with something to send got the
// first line of git's advice for a message (t-5229).
func TestSyncOfABranchGitRefusesToPush(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	gittest.RunGit(t, git, clone, "switch", "-q", "-c", "local", "--track", "origin/main")
	pushes := writePrePush(t, clone, "")

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete || pushes() != 0 {
		t.Fatalf("sync with nothing to send = %v after %d pushes (progress %+v); want it whole, with no push", err, pushes(), p)
	}

	if err := label(a, ids[0], "the-callers-own"); err != nil {
		t.Fatal(err)
	}
	p, err = a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || !p.Committed || p.Pushed || p.Complete {
		t.Fatalf("sync with something to send = %+v (progress %+v); want git-failed, not retryable", err, p)
	}
	set := fmt.Sprintf("`git -C %s config push.default upstream`", core.ShellQuote(toplevel(t, clone)))
	for _, want := range []string{"before it asked the remote", "nothing is pushed from branch local", "main on origin", set, "intact here"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message does not say %q: %s", want, fe.Msg)
		}
	}
	// The way on it names.
	gittest.RunGit(t, git, clone, "config", "push.default", "upstream")
	p, err = a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete {
		t.Fatalf("sync after the setting the message names = %v (progress %+v); want it whole", err, p)
	}
	if shard := onRemote(t, git, clone, core.TaskPath(ids[0])); !strings.Contains(shard, "the-callers-own") {
		t.Errorf("the commit is not on the remote:\n%s", shard)
	}
}
