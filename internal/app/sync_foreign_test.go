package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// Another writer's rebase can begin while sync's own is failing: git takes
// .git/index.lock as a rebase begins, sync's rebase loses that lock and ends,
// and the other one goes on and stops on a conflict. Sync then found a rebase
// midway after its own call had failed, took it for its own, and aborted it as
// a sync-conflict, with the other writer's half-resolved conflict in it
// (t-b8c8, measured with the two gits below). The rebase midway replays onto
// another commit than sync asked for, so it is not sync's: the answer is the
// retryable sync-busy, and the rebase stays as it stopped.
//
// The order is made by a git on PATH that wraps sync's rebase: it runs the real
// one under a planted index.lock, which stands for the lock the other git
// holds, then the other writer's rebase, and hands back the first one's
// failure. Serial: t.Setenv.
func TestSyncLeavesARebaseThatBeganAsItsOwnFailed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git that orders the two rebases is a POSIX shell script")
	}
	git, cloneA, cloneB := setupClones(t)
	writeFiles(t, cloneA, map[string]string{"c.txt": "base\n"})
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "base")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	gittest.RunGit(t, git, cloneA, "checkout", "-q", "-b", "side")
	writeFiles(t, cloneA, map[string]string{"c.txt": "side\n"})
	gittest.RunGit(t, git, cloneA, "commit", "-qam", "side change")
	gittest.RunGit(t, git, cloneA, "checkout", "-q", "main")
	writeFiles(t, cloneA, map[string]string{"c.txt": "main\n"})
	gittest.RunGit(t, git, cloneA, "commit", "-qam", "main change")
	// Upstream has a commit of its own, so sync's rebase has something to do.
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	if _, err := openBoard(t, cloneB).Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	called, stderr := filepath.Join(bin, "called"), filepath.Join(bin, "stderr")
	lock := filepath.Join(cloneA, ".git", "index.lock")
	script := "#!/bin/sh\n" +
		"case \"$*\" in *'rebase --autostash'*)\n" +
		"  if [ ! -f " + strconv.Quote(called) + " ]; then\n" +
		"    : > " + strconv.Quote(lock) + "\n" +
		"    " + strconv.Quote(git) + " \"$@\" 2>" + strconv.Quote(stderr) + "\n" +
		"    code=$?\n" +
		"    rm -f " + strconv.Quote(lock) + "\n" +
		"    " + strconv.Quote(git) + " -C " + strconv.Quote(cloneA) + " rebase side >/dev/null 2>&1\n" +
		"    echo $code > " + strconv.Quote(called) + "\n" +
		"    cat " + strconv.Quote(stderr) + " >&2\n" +
		"    exit $code\n" +
		"  fi;;\n" +
		"esac\n" +
		"exec " + strconv.Quote(git) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { // #nosec G306 -- a test's executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if code := strings.TrimSpace(readFile(t, bin, "called")); code == "0" || code == "" {
		t.Fatalf("sync's own rebase ended with %q under the lock; the test needs it to fail", code)
	}
	if !strings.Contains(readFile(t, bin, "stderr"), "index.lock") {
		t.Fatalf("sync's own rebase failed over something other than the lock:\n%s", readFile(t, bin, "stderr"))
	}
	assertRebaseBusy(t, p, err)
	if fe := core.AsError(err); fe != nil && fe.Kind == core.KindSyncConflict {
		t.Error("sync settled the other writer's rebase as a conflict of its own")
	}
	if got := strings.TrimSpace(readFile(t, cloneA, ".git/rebase-merge/onto")); got != strings.TrimSpace(gittest.RunGit(t, git, cloneA, "rev-parse", "side")) {
		t.Errorf("the rebase midway is onto %q; want the other writer's, onto side", got)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "diff", "--name-only", "--diff-filter=U")); got != "c.txt" {
		t.Errorf("unmerged paths = %q; want the other rebase's c.txt, as it stopped", got)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "stash", "list")); got != "" {
		t.Errorf("stash = %q; want none taken", got)
	}
}
