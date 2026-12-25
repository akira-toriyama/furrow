package app

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// heldFetch makes the fetches of clone wait, from the moment the gate file
// exists, until the release file does: remote.origin.uploadpack touches
// fetched-<n> for its n-th call, and holds a call that finds the gate. The
// returned functions close the gate and release what it holds.
func heldFetch(t *testing.T, git, clone string) (gate, release func(), fetched func(n int) string) {
	t.Helper()
	dir := t.TempDir()
	gateFile, releaseFile := filepath.Join(dir, "gate"), filepath.Join(dir, "release")
	fetched = func(n int) string { return filepath.Join(dir, "fetched-"+strconv.Itoa(n)) }
	script := filepath.Join(dir, "upload-pack")
	body := "#!/bin/sh\n" +
		"n=1\nwhile [ -f " + strconv.Quote(dir) + "/fetched-$n ]; do n=$((n+1)); done\n" +
		": > " + strconv.Quote(dir) + "/fetched-$n\n" +
		"if [ -f " + strconv.Quote(gateFile) + " ]; then\n" +
		"  i=0\n  while [ ! -f " + strconv.Quote(releaseFile) + " ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done\nfi\n" +
		"exec " + strconv.Quote(git) + " upload-pack \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil { //nolint:gosec // the transport script must be executable
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "config", "remote.origin.uploadpack", script)
	touch := func(path string) func() {
		return func() {
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	release = touch(releaseFile)
	t.Cleanup(release)
	return touch(gateFile), release, fetched
}

// waitUntil polls cond for up to half a minute.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited 30s for %s", what)
		}
	}
}

type syncResult struct {
	p   *SyncProgress
	err error
}

func syncInBackground(t *testing.T, dir string) <-chan syncResult {
	t.Helper()
	a := openBoard(t, dir)
	done := make(chan syncResult, 1)
	go func() {
		p, err := a.Sync(context.Background(), SyncOpts{})
		done <- syncResult{p, err}
	}()
	return done
}

// A write in the checkout of a sync whose fetch is slow takes its turn at the
// board at once, and the turn after the fetch commits it, so the sync
// publishes it (t-a1v9). The fetch used to run under the board lock, so the
// write waited for the network: 30 seconds of it was board-busy.
func TestAWriteDoesNotWaitForASyncsFetch(t *testing.T) {
	t.Parallel()
	git, clone, _ := setupClones(t)
	gate, release, fetched := heldFetch(t, git, clone)
	gate()
	done := syncInBackground(t, clone)
	waitUntil(t, "the sync's fetch to begin", func() bool { return exists(fetched(1)) })

	w := openBoard(t, clone)
	type added struct {
		id  string
		err error
	}
	wrote := make(chan added, 1)
	go func() {
		unlock, err := w.LockBoard(context.Background())
		if err != nil {
			wrote <- added{err: err}
			return
		}
		defer unlock()
		task, err := w.Add("written during the fetch", AddOpts{})
		wrote <- added{task.ID, err}
	}()
	var got added
	select {
	case got = <-wrote:
	case <-time.After(10 * time.Second):
		t.Error("the write is still waiting for the board lock after 10s of the sync's fetch")
		release()
		got = <-wrote
	}
	if got.err != nil {
		t.Fatalf("the write during the fetch: %v", got.err)
	}
	release()
	res := <-done
	if res.err != nil || !res.p.Committed || !res.p.Pushed {
		t.Fatalf("sync = %+v, %v; want it to commit and push the write made during its fetch", res.p, res.err)
	}
	origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
	if tree := gittest.RunGit(t, git, origin, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(tree, got.id+".json") {
		t.Errorf("origin's main = %q; want the shard of %s, written during the fetch", tree, got.id)
	}
}

// A sync whose turn comes while another sync in its checkout fetches still
// knows that it has nothing to send. A running fetch empties FETCH_HEAD, which
// is how a sync tells that the remote has the branch it pushes to; read in the
// turn, it was empty, and the sync pushed to find out. It is read right after
// the sync's own fetch, under the fetch lock.
func TestASyncWithNothingToSendDoesNotPushWhileAnotherFetches(t *testing.T) {
	t.Parallel()
	git, clone, _ := setupClones(t)
	pushed := filepath.Join(t.TempDir(), "pushed")
	hook := "#!/bin/sh\n: > " + strconv.Quote(pushed) + "\n"
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", "pre-push"), []byte(hook), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	gate, release, fetched := heldFetch(t, git, clone)
	board := openBoard(t, clone)
	local := filepath.Join(board.Dir, localDir)

	// The first sync fetches, and waits for the board.
	held := holdBoard(t, board)
	first := syncInBackground(t, clone)
	waitUntil(t, "the first sync to fetch", func() bool {
		if !exists(fetched(1)) {
			return false
		}
		busy, err := dirlock.Held(local)
		return err == nil && !busy
	})
	// The second one's fetch is held, with FETCH_HEAD empty, as the first
	// takes its turn.
	gate()
	second := syncInBackground(t, clone)
	waitUntil(t, "the second sync to fetch", func() bool { return exists(fetched(2)) })
	held.Release()

	res := <-first
	if res.err != nil || !res.p.Pushed {
		t.Fatalf("first sync = %+v, %v; want it done", res.p, res.err)
	}
	release()
	if res := <-second; res.err != nil || !res.p.Pushed {
		t.Fatalf("second sync = %+v, %v; want it done", res.p, res.err)
	}
	if exists(pushed) {
		t.Error("a sync with nothing to send ran git push")
	}
}
