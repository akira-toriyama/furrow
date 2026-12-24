package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The tests here are the co-writers of one checkout meeting a push. A pre-push
// hook plays the co-writer: it runs at the one instant that matters, after git
// has read what to push and before the remote answers.

// dirtyBoardGate is the check a board's own pre-push hook makes (the projects
// board's, first stage): the lint reads the working tree, so a tree that is
// not what the push carries is refused. A modified body passes.
const dirtyBoardGate = `if git status --porcelain -- .furrow | grep -Ev '^[ M][ M] "?\.furrow/(archive/)?bodies/[^/]+\.md"?$' >&2; then echo "the board is dirty" >&2; exit 1; fi
`

// writePrePush installs a pre-push hook in the clone. $n is the number of the
// push it runs for, from 1; the returned func reads how many there were.
func writePrePush(t *testing.T, clone, body string) (pushes func() int) {
	t.Helper()
	count := filepath.ToSlash(filepath.Join(t.TempDir(), "pushes"))
	script := "#!/bin/sh\ncat >/dev/null\necho x >>'" + count + "'\nn=$(($(wc -l <'" + count + "')))\n" + body
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", "pre-push"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() int {
		data, _ := os.ReadFile(count)
		return strings.Count(string(data), "x")
	}
}

// openPushBoard is a synced clone with n tasks, whose retries wait for nothing.
func openPushBoard(t *testing.T, n int) (git, clone string, a *App, ids []string) {
	t.Helper()
	git, clone, _ = setupClones(t)
	a = openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	for i := range n {
		x, err := a.Add(fmt.Sprintf("task %d", i), AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x.ID)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	return git, clone, a, ids
}

// label writes the task's shard and nothing else (a title is in the body too).
func label(a *App, id, name string) error {
	_, _, _, err := a.Set(id, SetOpts{AddLabels: []string{name}})
	return err
}

// coWrite makes the write now, keeps the shards it changed aside, and takes it
// back, so that a hook can replay it in the middle of a push: the returned
// line of shell copies them into place.
func coWrite(t *testing.T, git, clone string, write func(a *App) error) (replay string) {
	t.Helper()
	if err := write(openBoard(t, clone)); err != nil {
		t.Fatal(err)
	}
	aside := t.TempDir()
	changed := strings.Fields(gittest.RunGit(t, git, clone, "diff", "--name-only", "--", "*.json"))
	if len(changed) == 0 {
		t.Fatal("the co-writer's write changed no shard")
	}
	for i, p := range changed {
		data, err := os.ReadFile(filepath.Join(clone, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(aside, fmt.Sprint(i))
		if err := os.WriteFile(kept, data, 0o644); err != nil {
			t.Fatal(err)
		}
		replay += "cp '" + filepath.ToSlash(kept) + "' '" + p + "'; "
	}
	gittest.RunGit(t, git, clone, "checkout", "-q", "--", ".")
	return replay
}

func onRemote(t *testing.T, git, clone, path string) string {
	t.Helper()
	gittest.RunGit(t, git, clone, "fetch", "-q")
	return gittest.RunGit(t, git, clone, "show", "origin/main:"+DirName+"/"+path)
}

// A shard another writer of this checkout wrote during the push gets the push
// refused by a hook that judges the working tree. Sync commits it and pushes
// again, and reports what that round took in.
func TestSyncCommitsWhatACoWriterWroteDuringThePush(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 2)
	e, err := a.EpicAdd("the next epic", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	replay := coWrite(t, git, clone, func(b *App) error {
		if err := label(b, ids[1], "written-during-the-push"); err != nil {
			return err
		}
		_, _, _, err := b.EpicActivate(e.ID, "")
		return err
	})
	pushes := writePrePush(t, clone, "if [ $n = 1 ]; then "+replay+"fi\n"+dirtyBoardGate)

	if err := label(a, ids[0], "the-callers-own"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{Message: "the caller's message"})
	if err != nil || !p.Pushed || !p.Complete || pushes() != 2 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want the second push through", err, pushes(), p)
	}
	for i, title := range []string{"the-callers-own", "written-during-the-push"} {
		if shard := onRemote(t, git, clone, core.TaskPath(ids[i])); !strings.Contains(shard, title) {
			t.Errorf("%q is not on the remote:\n%s", title, shard)
		}
	}
	if !slices.ContainsFunc(p.Incoming, func(c IncomingChange) bool { return c.ID == ids[1] }) {
		t.Errorf("incoming = %+v; want the co-writer's %s", p.Incoming, ids[1])
	}
	if len(p.Switches) != 1 || p.Switches[0].Epic != e.ID {
		t.Errorf("switches = %+v; want the co-writer's activation of %s", p.Switches, e.ID)
	}
	if subjects := gittest.RunGit(t, git, clone, "log", "-2", "--format=%s"); subjects != DefaultSyncMessage+"\nthe caller's message\n" {
		t.Errorf("subjects = %q; -m is the caller's change alone", subjects)
	}
}

// The hook runs while a co-writer is in the middle of a write: a temporary file
// is there, and what it becomes is not. A plain sync commits no temporary file,
// so the board counts as changed only once that write is finished.
func TestSyncWaitsOutAWriteTheHookSawHalfDone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		write func(b *App, id string) error
		// changed is the one file the finished write leaves changed.
		changed func(id string) string
	}{
		"of a shard": {
			write:   func(b *App, id string) error { return label(b, id, "half-done") },
			changed: core.TaskPath,
		},
		// Stamps are in whole seconds, so a note in the second of the task's
		// last one leaves the shard as it was.
		"of a body alone": {
			write: func(b *App, id string) error {
				x, _, err := b.Get(id)
				if err != nil {
					return err
				}
				b.Clock = &fixedClock{t: x.Updated}
				if _, err := b.AddNote(id, "half-done"); err != nil {
					return err
				}
				b.JournalTouchedBodies(context.Background())
				return nil
			},
			changed: core.BodyPath,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, a, ids := openPushBoard(t, 2)
			signals := t.TempDir()
			pushing, writing := filepath.Join(signals, "pushing"), filepath.Join(signals, "writing")
			pushes := writePrePush(t, clone, "if [ $n = 1 ]; then : >'"+filepath.ToSlash(pushing)+"'; i=0; while [ ! -e '"+filepath.ToSlash(writing)+"' ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done; fi\n"+dirtyBoardGate)

			done := make(chan error, 1)
			go func() {
				done <- func() error {
					for range 600 {
						if _, err := os.Stat(pushing); err == nil {
							break
						}
						time.Sleep(50 * time.Millisecond)
					}
					b, err := Open(clone)
					if err != nil {
						return err
					}
					unlock, err := b.LockBoard(context.Background())
					if err != nil {
						return err
					}
					defer unlock()
					tmp := filepath.Join(clone, DirName, "bodies", ".tmp-1")
					if err := os.WriteFile(tmp, nil, 0o644); err != nil {
						return err
					}
					if err := os.WriteFile(writing, nil, 0o644); err != nil {
						return err
					}
					// Long enough for the hook to refuse and for sync to ask. A machine
					// too slow for that makes this test pass without proving anything.
					time.Sleep(time.Second)
					if err := os.Remove(tmp); err != nil {
						return err
					}
					if err := tc.write(b, ids[1]); err != nil {
						return err
					}
					status := exec.Command(git, "status", "--porcelain", "--", DirName) //nolint:gosec // test helper: git is GitOrSkip's LookPath result
					status.Dir = clone
					left, err := status.Output()
					if want := " M " + DirName + "/" + tc.changed(ids[1]) + "\n"; err != nil || string(left) != want {
						return fmt.Errorf("the write left %q (%v); want %q, or this test proves nothing", left, err, want)
					}
					return nil
				}()
			}()

			if err := label(a, ids[0], "the-callers-own"); err != nil {
				t.Fatal(err)
			}
			p, err := a.Sync(context.Background(), SyncOpts{})
			if werr := <-done; werr != nil {
				t.Fatal(werr)
			}
			if err != nil || !p.Pushed || pushes() != 2 {
				t.Fatalf("sync = %v after %d pushes (progress %+v); want the second push through", err, pushes(), p)
			}
			if shard := onRemote(t, git, clone, core.TaskPath(ids[0])); !strings.Contains(shard, "the-callers-own") {
				t.Errorf("the caller's own write is not on the remote:\n%s", shard)
			}
			if file := onRemote(t, git, clone, tc.changed(ids[1])); !strings.Contains(file, "half-done") {
				t.Errorf("the co-writer's write is not on the remote:\n%s", file)
			}
		})
	}
}

// A hook that refuses a board nobody is changing (a lint error) is not a race:
// one push, and git's failure as it is.
func TestSyncDoesNotRetryAHookThatRefusedAStillBoard(t *testing.T) {
	t.Parallel()
	_, clone, a, ids := openPushBoard(t, 1)
	pushes := writePrePush(t, clone, "echo 'lint: epic-required' >&2\nexit 1\n")
	if err := label(a, ids[0], "x"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || p.Pushed || pushes() != 1 {
		t.Fatalf("sync = %+v after %d pushes (progress %+v); want git-failed, not retryable, after one", err, pushes(), p)
	}
}

// A board that changes during every push runs the retries out. The failure is
// still the kind of re-run, and still holds the hook's words.
func TestSyncStopsRetryingABoardThatKeepsChanging(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 2)
	pushes := writePrePush(t, clone, "sed \"s/\\\"title\\\": .*/\\\"title\\\": \\\"push $n\\\",/\" '"+DirName+"/"+core.TaskPath(ids[1])+"' >\"$0.tmp\" && cp \"$0.tmp\" '"+DirName+"/"+core.TaskPath(ids[1])+"'\n"+dirtyBoardGate)
	if err := label(a, ids[0], "the-callers-own"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !fe.Retryable || p.Pushed || p.Complete {
		t.Fatalf("sync = %+v (progress %+v); want a retryable git-failed", err, p)
	}
	if details, _ := fe.Details.(map[string]any); !strings.Contains(fmt.Sprint(details["stderr"]), "the board is dirty") {
		t.Errorf("details = %v; want the hook's words", fe.Details)
	}
	if retries, _ := PushRetryBounds(); pushes() != retries+1 {
		t.Errorf("%d pushes; want %d", pushes(), retries+1)
	}
	if shard := gittest.RunGit(t, git, clone, "show", "HEAD:"+DirName+"/"+core.TaskPath(ids[0])); !strings.Contains(shard, "the-callers-own") {
		t.Errorf("the local commit is gone:\n%s", shard)
	}
}

// The push that won the race came from this checkout and carried this sync's
// commit. There is nothing left to push, so there is nothing to push again.
func TestSyncIsDoneWhenACoWritersPushCarriedItsCommit(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	pushes := writePrePush(t, clone, "git push -q --no-verify >&2\n")
	if err := label(a, ids[0], "carried"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete || pushes() != 1 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want it done after the one", err, pushes(), p)
	}
	if shard := onRemote(t, git, clone, core.TaskPath(ids[0])); !strings.Contains(shard, "carried") {
		t.Errorf("not on the remote:\n%s", shard)
	}
}

// The co-writer whose push carried this sync's commit has committed again
// since. That commit is the co-writer's to publish, and this sync is done —
// also when its own commit went out under the sha a rebase onto another
// clone's commit had given it.
func TestSyncIsDoneWhenOnlyACoWritersCommitIsLeft(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 1)
	other := filepath.ToSlash(filepath.Join(t.TempDir(), "other"))
	origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
	gittest.RunGit(t, git, clone, "clone", "-q", origin, other)
	gittest.RunGit(t, git, other, "-c", "user.name=o", "-c", "user.email=o@e", "commit", "-q", "--allow-empty", "-m", "from another clone")
	pushes := writePrePush(t, clone, "if [ $n = 1 ]; then unset $(git rev-parse --local-env-vars); git -C '"+other+"' push -q >&2; exit 0; fi\n"+
		"git push -q --no-verify >&2\ngit commit -q --allow-empty -m 'the co-writer again'\nexit 1\n")
	if err := label(a, ids[0], "landed-on-the-way"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete || pushes() != 2 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want it done after two", err, pushes(), p)
	}
	if shard := onRemote(t, git, clone, core.TaskPath(ids[0])); !strings.Contains(shard, "landed-on-the-way") {
		t.Errorf("not on the remote:\n%s", shard)
	}
	if left := gittest.RunGit(t, git, clone, "log", "--format=%s", "@{u}.."); left != "the co-writer again\n" {
		t.Errorf("unpushed = %q; the co-writer's commit was to be left, or this test proves nothing", left)
	}
}

// The race was lost to another clone, so this sync's commit is nowhere but in
// this checkout, and two things can hide it there: a message that the rebase
// changed (the merge of a shard drops its lines that start with "#"), and a tag
// called like the branch. Neither may read as "the remote has it".
func TestSyncNeverTakesAnUnpushedCommitForALandedOne(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ message, tag string }{
		"the rebase changed its message":   {message: "#123 the caller's message"},
		"a tag has the name of the branch": {tag: "main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, other, id, t1, t2 := mergeClones(t)
			if tc.tag != "" {
				gittest.RunGit(t, git, clone, "tag", tc.tag)
			}
			if _, err := boardAt(t, other, t1).Check(id, 0, true); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, git, other, "commit", "-q", "-am", "from another clone")
			pushes := writePrePush(t, clone, "if [ $n = 1 ]; then unset $(git rev-parse --local-env-vars); git -C '"+filepath.ToSlash(other)+"' push -q >&2; fi\n")
			if err := label(boardAt(t, clone, t2), id, "the-callers-own"); err != nil {
				t.Fatal(err)
			}
			p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{Message: tc.message})
			if err != nil || !p.Pushed || len(p.MergedShards) != 1 || pushes() != 2 {
				t.Fatalf("sync = %v after %d pushes (progress %+v); want the shard merged and the second push through", err, pushes(), p)
			}
			if shard := onRemote(t, git, clone, core.TaskPath(id)); !strings.Contains(shard, "the-callers-own") {
				t.Errorf("sync succeeded, and the remote lacks its commit:\n%s", shard)
			}
		})
	}
}

// The two tests of writers at once are serial, and wait for the board lock as
// long as it takes: on a loaded machine beside the parallel tests, a writer
// waited past the 30 seconds and got board-busy, which is not what they ask.
func lockWaitForALoadedMachine(t *testing.T) {
	t.Helper()
	saved := BoardLockWait
	BoardLockWait = 5 * time.Minute
	t.Cleanup(func() { BoardLockWait = saved })
}

// Five writers in one checkout, under the gate the projects board has.
func TestSyncByFiveWritersInOneCheckout(t *testing.T) {
	lockWaitForALoadedMachine(t)
	git, clone, _, ids := openPushBoard(t, 5)
	writePrePush(t, clone, dirtyBoardGate+"sleep 0.1\n"+dirtyBoardGate)
	syncAtOnce(t, git, slices.Repeat([]string{clone}, 5), ids, 2)
}

// Two clones, each pushing what the other has not. A clone here pushes 4 times
// in all and a push can lose only to a push, so no sync can lose the race more
// often than it is retried: every one must succeed.
func TestSyncByTwoClones(t *testing.T) {
	lockWaitForALoadedMachine(t)
	git, cloneA, _, ids := openPushBoard(t, 2)
	cloneB := filepath.Join(t.TempDir(), "b")
	origin := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "remote", "get-url", "origin"))
	gittest.RunGit(t, git, cloneA, "clone", "-q", origin, cloneB)
	for _, c := range []string{cloneA, cloneB} {
		for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
			gittest.RunGit(t, git, c, "config", kv[0], kv[1])
		}
		writePrePush(t, c, "sleep 0.1\n")
	}
	const rounds = 4
	if retries, _ := PushRetryBounds(); retries < rounds {
		t.Fatalf("%d retries no longer cover %d rounds", retries, rounds)
	}
	if failed := syncAtOnce(t, git, []string{cloneA, cloneB}, ids, rounds); len(failed) > 0 {
		t.Errorf("%d syncs failed: %v", len(failed), failed)
	}
}

// noteAsTheCLI is `furrow note` as its own process does it: the write and the
// body journal under one hold of the board lock, on an App of its own.
func noteAsTheCLI(dir, id, text string) error {
	a, err := Open(dir)
	if err != nil {
		return err
	}
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := a.AddNote(id, text); err != nil {
		return err
	}
	a.JournalTouchedBodies(context.Background())
	return nil
}

// Writers at once, each noting on its own task and syncing, round after round:
// a write that reached the remote is never reported as a failure, a failure is
// always one that a re-run settles, and nothing is lost.
func syncAtOnce(t *testing.T, git string, clones, ids []string, rounds int) (failed []error) {
	t.Helper()
	var mu sync.Mutex
	var wg sync.WaitGroup
	text := func(w, r int) string { return fmt.Sprintf("writer %d round %d.", w, r) }
	origin := strings.TrimSpace(gittest.RunGit(t, git, clones[0], "remote", "get-url", "origin"))
	landed := func(w, r int) bool {
		cmd := exec.Command(git, "show", "main:"+DirName+"/"+core.BodyPath(ids[w])) //nolint:gosec // test helper: git is GitOrSkip's LookPath result
		cmd.Dir = origin
		body, err := cmd.Output()
		if err != nil {
			t.Errorf("reading %s on the remote: %v", ids[w], err)
		}
		return strings.Contains(string(body), text(w, r))
	}
	for w := range clones {
		wg.Go(func() {
			for r := range rounds {
				if err := noteAsTheCLI(clones[w], ids[w], text(w, r)); err != nil {
					t.Error(err)
					return
				}
				a, err := Open(clones[w])
				if err != nil {
					t.Error(err)
					return
				}
				_, err = a.Sync(context.Background(), SyncOpts{})
				switch {
				case err == nil && !landed(w, r):
					t.Errorf("%q: sync succeeded, and the remote lacks it", text(w, r))
				case err != nil && landed(w, r):
					t.Errorf("%q is on the remote, and sync failed: %v\n%v", text(w, r), err, core.AsError(err).Details)
				case err != nil && !core.AsError(err).Retryable:
					t.Errorf("%q: %v; want a failure a re-run settles\n%v", text(w, r), err, core.AsError(err).Details)
				}
				if err != nil {
					mu.Lock()
					failed = append(failed, err)
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	for w := range clones {
		if _, err := openBoard(t, clones[w]).Sync(context.Background(), SyncOpts{}); err != nil {
			t.Fatalf("the sync after everyone finished: %v", err)
		}
	}
	for w := range clones {
		for r := range rounds {
			if !landed(w, r) {
				t.Errorf("%q is lost", text(w, r))
			}
		}
	}
	return failed
}
