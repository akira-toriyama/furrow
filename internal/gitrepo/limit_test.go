package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// shortStopGrace shortens how long a stopped git has to end. Not for a
// parallel test: the grace is a package var.
func shortStopGrace(t *testing.T) {
	t.Helper()
	saved := gitStopGrace
	gitStopGrace = 200 * time.Millisecond
	t.Cleanup(func() { gitStopGrace = saved })
}

// assertStopped checks the error of a fetch or a push the limit stopped: it
// wraps ErrStopped, and is a retryable git-failed that names the command.
func assertStopped(t *testing.T, err error, what string) {
	t.Helper()
	fe := core.AsError(err)
	if !errors.Is(err, ErrStopped) || fe == nil || fe.Kind != core.KindGitFailed || !fe.Retryable || !strings.HasPrefix(fe.Msg, what+" was stopped after 300ms") {
		t.Fatalf("err = %v (%+v), want a retryable git-failed wrapping ErrStopped that begins %q", err, fe, what+" was stopped after 300ms")
	}
}

// A fetch whose remote never answers is stopped at its limit. The remote here
// is a program that sleeps, as an ssh that stopped answering does; it holds
// git's stderr after git has gone, and the fetch ends all the same. Serial:
// shortStopGrace.
func TestFetchIsStoppedAtItsLimit(t *testing.T) {
	shortStopGrace(t)
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	gittest.RunGit(t, git, dir, "config", "protocol.ext.allow", "always")
	gittest.RunGit(t, git, dir, "remote", "add", "origin", "ext::sleep 30")
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = r.Fetch(context.Background(), "origin", 300*time.Millisecond)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the fetch took %v, want it ended near its limit (300ms) and grace (200ms)", took)
	}
	assertStopped(t, err, "git fetch from origin")
}

// A push is stopped at its limit, its pre-push hook included, however long
// what the hook started holds git's stderr: the wait for git's output once
// lasted as long as that. A push that ends well while something it started
// keeps its stderr open is a success. Serial: shortStopGrace.
func TestPushIsStoppedAtItsLimit(t *testing.T) {
	shortStopGrace(t)
	git := gittest.GitOrSkip(t)
	dir, origin := pushClone(t, git)
	hooks := t.TempDir()
	gittest.RunGit(t, git, dir, "config", "core.hooksPath", hooks)
	hook := filepath.Join(hooks, "pre-push")
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	head := r.Head(ctx)

	writeHook := func(body string) {
		t.Helper()
		if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+body), 0o755); err != nil { //nolint:gosec // a hook must be executable
			t.Fatal(err)
		}
	}
	writeHook("exec sleep 30\n")
	start := time.Now()
	err = r.Push(ctx, "main", head, 300*time.Millisecond)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the push took %v, want it ended near its limit (300ms) and grace (200ms)", took)
	}
	assertStopped(t, err, "git push to origin")
	if got := strings.TrimSpace(gittest.RunGit(t, git, origin, "rev-parse", "main")); got == head {
		t.Fatal("origin has the commit: the hook was to hold the push until the limit")
	}

	writeHook("sleep 30 &\nexit 0\n")
	start = time.Now()
	if err := r.Push(ctx, "main", head, 20*time.Second); err != nil {
		t.Fatalf("a push whose hook left a process behind on its stderr: %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the push took %v, want it to end once git had (and the grace of 200ms)", took)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, origin, "rev-parse", "main")); got != head {
		t.Errorf("origin's main = %s, want %s", got, head)
	}
}

// A disk that is full is not a race, whatever lock git names: waiting does
// not free the disk, and the retries ended in a stale lock that was not there.
// The first two are git 2.54's on an HFS+ image that was nearly full.
func TestAFullDiskIsNoRace(t *testing.T) {
	for _, stderr := range []string{
		"fatal: sha1 file '/b/.git/index.lock' write error. Out of diskspace\n",
		"error: cannot update the ref 'refs/remotes/origin/main': unable to append to '.git/logs/refs/remotes/origin/main': No space left on device\n",
		"error: cannot lock ref 'HEAD': unable to append to '/b/.git/logs/HEAD': Disc quota exceeded\n",
		"error: cannot lock ref 'refs/heads/main': unable to append to '/b/.git/logs/refs/heads/main': Disk quota exceeded\n",
	} {
		if isTransientRace(stderr) {
			t.Errorf("isTransientRace(%q) = true, want false", stderr)
		}
	}
}
