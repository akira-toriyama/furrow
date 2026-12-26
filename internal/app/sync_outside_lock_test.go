package app

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
	text := "#!/bin/sh\nunset " + strings.Join(gittest.GitLocalEnvVars, " ") + "\n" +
		"G=" + strconv.Quote(git) + "\nW=" + strconv.Quote(clone) + "\n" + body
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
	hookScript(t, filepath.Join(bin, "git"), git, cloneB,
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
