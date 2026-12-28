package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// What a sync does outside the board lock, its fetch and its push, runs beside
// the turns of the other syncs of its checkout. These tests open the windows
// that leaves, with real git and a hook that holds one side still (t-bwgg).

// hookScript writes an executable shell script for a git hook or transport of
// clone: $G is the git binary, $W the checkout, and the variables git exports
// to tell its children which repository they are in are unset.
func hookScript(t *testing.T, path, git, clone, body string) {
	t.Helper()
	gitScript(t, path, git, "unset "+strings.Join(gittest.GitLocalEnvVars, " ")+"\nW="+strconv.Quote(clone)+"\n"+body)
}

// gitScript is hookScript for a git of the tests' own on PATH, which passes on
// every variable: furrow names an index of its own for some commands.
func gitScript(t *testing.T, path, git, body string) {
	t.Helper()
	text := "#!/bin/sh\nG=" + strconv.Quote(git) + "\n" + body
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil { //nolint:gosec // a hook and a transport must be executable
		t.Fatal(err)
	}
}

// waitFor is the shell of a hook that waits for a file, a minute at most.
func waitFor(file string) string {
	return "i=0\nwhile [ ! -f " + strconv.Quote(file) + " ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done\n"
}

// A sync pushes the commit its turn at the board ended on, and not the branch
// as it stands when `git push` reads it. A pull-only sync in the same checkout
// keeps this checkout's machine-written files in a commit for the length of
// its rebase (hold), and takes the commit back after it; a push that read the
// branch in between published that commit, with its Furrow-held trailer.
//
// The plain sync's first `git push` is held before git starts, by a git on
// PATH that waits, until the pull-only sync is about to take its commit back
// (a reference-transaction hook). Serial: t.Setenv.
func TestSyncPushesWhatItsTurnEndedOnNotACommitAPullOnlySyncHolds(t *testing.T) {
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	origin := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "remote", "get-url", "origin"))
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }

	// git reads the branch it pushes before it connects, so no hook of the
	// push comes early enough: the wait is in front of git itself.
	bin := t.TempDir()
	gitScript(t, filepath.Join(bin, "git"), git,
		"sub=\nskip=\nfor a in \"$@\"; do\n"+
			"  if [ -n \"$skip\" ]; then skip=; continue; fi\n"+
			"  case \"$a\" in -c|-C) skip=1 ;; -*) ;; *) sub=$a; break ;; esac\n"+
			"done\n"+
			"if [ \"$sub\" = push ] && [ ! -f "+strconv.Quote(at("push"))+" ]; then\n"+
			"  : > "+strconv.Quote(at("push"))+"\n"+waitFor(at("release-push"))+
			"  \"$G\" \"$@\"\n  rc=$?\n  : > "+strconv.Quote(at("pushed"))+"\n  exit $rc\n"+
			"fi\nexec \"$G\" \"$@\"\n")
	// The window: the branch is about to go from the held commit to its
	// parent, which is what letGo's update-ref asks for.
	hookScript(t, filepath.Join(cloneB, ".git", "hooks", "reference-transaction"), git, cloneB,
		"[ \"$1\" = prepared ] || exit 0\n"+
			"[ -f "+strconv.Quote(at("window"))+" ] && exit 0\n"+
			"while read -r old new ref; do\n"+
			"  case \"$ref\" in HEAD|refs/heads/main) ;; *) continue ;; esac\n"+
			"  \"$G\" -C \"$W\" log -1 --format=%B \"$old\" 2>/dev/null | grep -q '^"+strings.TrimSpace(heldTrailer)+"' || continue\n"+
			"  [ \"$(\"$G\" -C \"$W\" rev-parse -q --verify \"$old^\")\" = \"$new\" ] || continue\n"+
			"  : > "+strconv.Quote(at("window"))+"\n"+waitFor(at("release-window"))+
			"done\nexit 0\n")
	t.Cleanup(func() { touch(t, at("release-push")); touch(t, at("release-window")) })
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// The plain sync has a commit to send, and stops as its push begins.
	if _, err := openBoard(t, cloneB).Add("from the plain sync", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	plain := syncInBackground(t, cloneB)
	waitUntil(t, "the plain sync to begin its push", func() bool { return exists(at("push")) })

	// Upstream and this checkout then write the same task, so the pull-only
	// sync holds this checkout's shard in a commit through its rebase.
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	pullOnly := make(chan syncResult, 1)
	go func() {
		p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
		pullOnly <- syncResult{p, err}
	}()
	waitUntil(t, "the pull-only sync to have rebased the commit it holds", func() bool { return exists(at("window")) })

	// The push reads what it sends now, with the held commit on the branch.
	touch(t, at("release-push"))
	waitUntil(t, "the first push to end", func() bool { return exists(at("pushed")) })
	touch(t, at("release-window"))

	if res := <-pullOnly; res.err != nil {
		t.Errorf("pull-only sync = %+v, %v; want it done", res.p, res.err)
	}
	if res := <-plain; res.err != nil || !res.p.Pushed {
		t.Errorf("plain sync = %+v, %v; want it pushed", res.p, res.err)
	}
	if log := gittest.RunGit(t, git, origin, "log", "--format=%H%n%B", "main"); strings.Contains(log, strings.TrimSpace(heldTrailer)) {
		t.Errorf("origin's main has the commit a pull-only sync held for its rebase:\n%s", log)
	}
	if tree := gittest.RunGit(t, git, origin, "ls-tree", "-r", "--name-only", "main"); strings.Count(tree, ".furrow/tasks/") != 2 {
		t.Errorf("origin's main = %q; want the shared task and the one the plain sync added", tree)
	}
}

// foreignRebase starts a rebase of main that another git runs in clone, and
// holds it midway with HEAD detached, as a sync's own rebase is for a moment:
// it stops in an exec step that changes nothing, until finish is called. The
// branch needs two commits.
func foreignRebase(t *testing.T, git, clone string) (finish func()) {
	t.Helper()
	dir := t.TempDir()
	began, release := filepath.Join(dir, "began"), filepath.Join(dir, "release")
	step := filepath.Join(dir, "step")
	hookScript(t, step, git, clone, ": > "+strconv.Quote(began)+"\n"+waitFor(release))
	cmd := exec.Command(git, "rebase", "-q", "-x", step, "HEAD~1")
	cmd.Dir = clone
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	finished := false
	finish = func() {
		if finished {
			return
		}
		finished = true
		touch(t, release)
		if err := <-ended; err != nil {
			t.Errorf("the foreign rebase: %v", err)
		}
	}
	t.Cleanup(finish)
	waitUntil(t, "the foreign rebase to be midway", func() bool { return exists(began) })
	return finish
}

// A sync whose fetch ran while another git's rebase had HEAD detached, which is
// what the rebase of another sync in its checkout does, fetches once. It used
// to find, at its turn, that its fetch had run on no branch, and fetch again
// with the board lock held: every write in the checkout then waited for the
// network again (t-a1v9's review measured 7.3 seconds). The fetch names the
// remote of the branch that is being rebased, and what it found for that
// branch is read by its name, so the second one is not needed: the sync still
// knows that it has nothing to send.
func TestSyncDoesNotFetchAgainUnderTheBoardLock(t *testing.T) {
	t.Parallel()
	git, clone, _, _, _, _ := mergeClones(t)
	pushed := filepath.Join(t.TempDir(), "pushed")
	hookScript(t, filepath.Join(clone, ".git", "hooks", "pre-push"), git, clone, ": > "+strconv.Quote(pushed)+"\n")
	gate, release, fetched := heldFetch(t, git, clone)
	board := openBoard(t, clone)
	local := filepath.Join(board.Dir, localDir)

	finish := foreignRebase(t, git, clone)
	done := syncInBackground(t, clone)
	waitUntil(t, "the sync to fetch", func() bool {
		if !exists(fetched(1)) {
			return false
		}
		busy, err := dirlock.Held(local)
		return err == nil && !busy
	})
	// Any fetch from here on waits, and the pre-flight sees the rebase end.
	gate()
	finish()

	var res syncResult
	waitUntil(t, "the sync to end, or to fetch again", func() bool {
		select {
		case res = <-done:
			return true
		default:
			return exists(fetched(2))
		}
	})
	if exists(fetched(2)) {
		// What that costs: the board lock is held for as long as it takes.
		if busy, err := dirlock.Held(board.Dir); err == nil && busy {
			t.Error("the sync fetches a second time, and holds the board lock while it does")
		} else {
			t.Error("the sync fetches a second time")
		}
		release()
		res = <-done
	}
	if res.err != nil || !res.p.Pulled || !res.p.Pushed {
		t.Fatalf("sync = %+v, %v; want it done", res.p, res.err)
	}
	if exists(pushed) {
		t.Error("a sync with nothing to send ran git push: its fetch, made while HEAD was detached, did not tell it that the remote has the branch")
	}
}

// A pull judges and rebases onto one upstream: the commit the tracking ref
// names when its turn at the board comes. Another sync's fetch runs outside
// the board lock and can move that ref in the middle of the turn; the checks
// before the rebase had then read one upstream, and the rebase replayed onto
// another. Here the checks find that upstream changed one of the two shards
// this checkout has uncommitted, so a pull-only sync holds that one in a
// commit; the fetch that lands after it brings a change of the other, which
// went through git's autostash as text and came back as conflict markers: no
// command could read the board.
//
// The fetch of the other sync is a post-commit hook's, run by the commit that
// holds the first shard.
func TestSyncRebasesOntoTheUpstreamItsChecksRead(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	a := openBoard(t, cloneA)
	other, err := a.Add("other", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddCheck(other.ID, "step"); err != nil {
		t.Fatal(err)
	}
	for _, clone := range []string{cloneA, cloneB} {
		if _, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	// Upstream closes the first task, and has the close of the second ready
	// to push.
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneA, t1).Done(other.ID); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "close the other task")
	// This checkout ticks a step of each, and commits neither.
	for _, task := range []string{id, other.ID} {
		if _, err := boardAt(t, cloneB, t2).Check(task, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	moved := filepath.Join(t.TempDir(), "moved")
	hookScript(t, filepath.Join(cloneB, ".git", "hooks", "post-commit"), git, cloneB,
		"[ -f "+strconv.Quote(moved)+" ] && exit 0\n: > "+strconv.Quote(moved)+"\n"+
			"{ \"$G\" -C "+strconv.Quote(cloneA)+" push -q origin main && \"$G\" -C \"$W\" fetch -q origin; } >/dev/null 2>&1\n")

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	if !exists(moved) {
		t.Fatal("the hook did not run: the sync held no commit, and the window was not opened")
	}
	if err != nil {
		t.Errorf("pull-only sync = %+v, %v; want it done", p, err)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" {
		t.Errorf("stash = %q; want nothing stashed", out)
	}
	for _, task := range []string{id, other.ID} {
		if data := string(shardBytes(t, cloneB, task)); strings.Contains(data, "<<<<<<<") {
			t.Errorf("the shard of %s holds conflict markers:\n%s", task, data)
		}
	}
	// The next pull meets what that fetch brought, and merges it.
	p, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil {
		t.Fatalf("second pull-only sync = %+v, %v; want it done", p, err)
	}
	b := openBoard(t, cloneB)
	for _, task := range []string{id, other.ID} {
		tk, _, err := b.Get(task)
		if err != nil {
			t.Fatalf("the board must read %s after the pulls: %v", task, err)
		}
		if tk.Lane != "done" || len(tk.Checklist) != 1 || !tk.Checklist[0].Done {
			t.Errorf("%s = lane %q, checklist %+v; want upstream's close and this checkout's tick", task, tk.Lane, tk.Checklist)
		}
	}
}

// A checkout that changed branch while a sync fetched is not the one the sync
// fetched for: the sync stops before it commits, retryable, and does not fetch
// for the new branch with the board lock held.
func TestSyncStopsWhenTheBranchChangedUnderItsFetch(t *testing.T) {
	t.Parallel()
	git, clone, _, _, _, _ := mergeClones(t)
	gittest.RunGit(t, git, clone, "branch", "-q", "--track", "other", "origin/main")
	gate, release, fetched := heldFetch(t, git, clone)
	if _, err := openBoard(t, clone).Add("a write for the commit", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "main"))

	gate()
	done := syncInBackground(t, clone)
	waitUntil(t, "the sync to fetch", func() bool { return exists(fetched(1)) })
	gittest.RunGit(t, git, clone, "switch", "-q", "other")
	release()

	res := <-done
	if fe := core.AsError(res.err); fe == nil || fe.Kind != core.KindSyncBusy || !fe.Retryable {
		t.Fatalf("sync = %+v, %v; want the retryable sync-busy", res.p, res.err)
	} else if !strings.Contains(fe.Msg, "main") || !strings.Contains(fe.Msg, "other") {
		t.Errorf("message = %q; want it to name both branches", fe.Msg)
	}
	if res.p.Committed || res.p.Pulled || res.p.Pushed {
		t.Errorf("progress = %+v; want nothing committed, pulled or pushed", res.p)
	}
	if exists(fetched(2)) {
		t.Error("the sync fetched again")
	}
	for _, branch := range []string{"main", "other"} {
		if got := strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", branch)); got != head {
			t.Errorf("%s = %s, want it left at %s", branch, got, head)
		}
	}
}

// A fetch that began while another git's rebase had HEAD detached, and ended
// after it, told the sync nothing: git marks what it fetched for the branch
// HEAD is on as the fetch starts, sync looked for that mark, and with HEAD on
// no branch there is none. So a sync with nothing to send ran `git push` to
// find out. The fetch is read by the branch's name now.
func TestSyncKnowsWhatItsFetchFoundWhenARebaseEndedUnderIt(t *testing.T) {
	t.Parallel()
	git, clone, _, _, _, _ := mergeClones(t)
	pushed := filepath.Join(t.TempDir(), "pushed")
	hookScript(t, filepath.Join(clone, ".git", "hooks", "pre-push"), git, clone, ": > "+strconv.Quote(pushed)+"\n")
	gate, release, fetched := heldFetch(t, git, clone)

	finish := foreignRebase(t, git, clone)
	gate()
	done := syncInBackground(t, clone)
	waitUntil(t, "the sync to fetch", func() bool { return exists(fetched(1)) })
	finish()
	release()

	if res := <-done; res.err != nil || !res.p.Pulled || !res.p.Pushed {
		t.Fatalf("sync = %+v, %v; want it done", res.p, res.err)
	}
	if exists(fetched(2)) {
		t.Error("the sync fetched a second time")
	}
	if exists(pushed) {
		t.Error("a sync with nothing to send ran git push: its fetch, begun while HEAD was detached, did not tell it that the remote has the branch")
	}
}

// What the pre-flight refuses whatever a fetch brings is refused before the
// fetch: the network is not asked, and a remote that does not answer costs
// that sync nothing.
func TestSyncRefusesBeforeItFetchesWhatNoFetchChanges(t *testing.T) {
	t.Parallel()
	kind := func(want string) func(*core.Error) bool {
		return func(fe *core.Error) bool { return fe.Kind == want && fe.Code == core.CodeValidation }
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, git, clone string, a *App)
		want  func(*core.Error) bool
	}{
		{"a detached HEAD", func(t *testing.T, git, clone string, _ *App) {
			gittest.RunGit(t, git, clone, "checkout", "-q", "--detach")
		}, kind(core.KindSyncDetachedHead)},
		{"a branch that names no upstream", func(t *testing.T, git, clone string, _ *App) {
			gittest.RunGit(t, git, clone, "branch", "-q", "--unset-upstream")
		}, kind(core.KindSyncNoUpstream)},
		{"an operation of the operator's", func(t *testing.T, git, clone string, _ *App) {
			startConflictedCherryPick(t, git, clone)
		}, kind(core.KindSyncOpInProgress)},
		{"unmerged paths", func(t *testing.T, git, clone string, _ *App) {
			// A stash that does not apply leaves them, with no operation to
			// finish.
			notes := filepath.Join(clone, "notes.md")
			for i, text := range []string{"base\n", "stashed\n", "committed\n"} {
				if err := os.WriteFile(notes, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
				if i == 1 {
					gittest.RunGit(t, git, clone, "stash", "push", "-q")
					continue
				}
				gittest.RunGit(t, git, clone, "add", "notes.md")
				gittest.RunGit(t, git, clone, "commit", "-qm", "notes")
			}
			pop := exec.Command(git, "stash", "pop", "-q")
			pop.Dir = clone
			if err := pop.Run(); err == nil {
				t.Fatal("the stash applied: no unmerged path to refuse")
			}
		}, kind(core.KindSyncUnmerged)},
		{"a lost meta.json", func(t *testing.T, _, _ string, a *App) {
			if err := os.Remove(filepath.Join(a.Dir, "meta.json")); err != nil {
				t.Fatal(err)
			}
		}, func(fe *core.Error) bool { return fe.Subject == "meta" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, clone, _ := setupClones(t)
			a := openBoard(t, clone)
			_, _, fetched := heldFetch(t, git, clone)
			tc.setup(t, git, clone, a)
			p, err := a.Sync(context.Background(), SyncOpts{})
			if fe := core.AsError(err); fe == nil || !tc.want(fe) {
				t.Fatalf("sync = %+v, %v; want the pre-flight's refusal", p, err)
			}
			if p.Committed || p.Pulled || p.Pushed {
				t.Errorf("progress = %+v; want nothing committed, pulled or pushed", p)
			}
			if exists(fetched(1)) {
				t.Error("the sync fetched before it refused")
			}
		})
	}
}

// What the look before the fetch reads is a hint, and a wrong one costs
// nothing: the pre-flight it is put to lets through a branch whose tracking
// ref is not there yet, since the fetch brings it. Here the hint is a
// directory named like the archive, with no meta.json; the refusal would have
// been sync-no-upstream, for a branch that only had to be fetched.
//
// bite-exempt: pins what a sync did before the look existed, and must still do
func TestSyncFetchesForABranchWhoseTrackingRefIsNotThereYet(t *testing.T) {
	t.Parallel()
	git, clone, _ := setupClones(t)
	a := openBoard(t, clone)
	if err := os.Mkdir(filepath.Join(a.Dir, "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	// With another ref of the remote's, git says the tracking ref is unknown.
	gittest.RunGit(t, git, clone, "update-ref", "refs/remotes/origin/other", "HEAD")
	gittest.RunGit(t, git, clone, "update-ref", "-d", "refs/remotes/origin/main")
	_, _, fetched := heldFetch(t, git, clone)

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pulled || !p.Pushed {
		t.Fatalf("sync = %+v, %v; want it done", p, err)
	}
	if !exists(fetched(1)) || exists(fetched(2)) {
		t.Errorf("fetched once = %v, twice = %v; want the one fetch", exists(fetched(1)), exists(fetched(2)))
	}
}
