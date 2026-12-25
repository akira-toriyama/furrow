package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/dirlock"
)

// markPull writes the pull mark of the board the test runs on, as a sync
// does: text is the mark's whole text. It empties the mark before it writes,
// which markPulling does not, so call it only while no read looks at the
// mark: a read that looks in between sees no pull at all.
func markPull(t *testing.T, text string) {
	t.Helper()
	local := filepath.Join(os.Getenv(app.EnvDir), ".local")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "pulling"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// t-0b42's 6: a read that a pull began under answered from the files as git
// had them half-way — "not valid JSON, repair that file" for a shard that was
// in the middle of a merge. The run is thrown away, and the command waits for
// the pull and runs again: one answer, the right one, and nothing of the
// first run on either stream.
//
// bite-exempt: pins the read run again as it shipped (furrow is unchanged).
// What changed the test later was its own race — a read could run a third
// time — and the source before that fix passes it too.
func TestAReadRunsAgainWhenAPullBeganUnderIt(t *testing.T) {
	initStore(t)
	id := addTask(t, "read across a pull")
	store := os.Getenv(app.EnvDir)
	shard := filepath.Join(store, "tasks", id+".json")
	whole, err := os.ReadFile(shard) //nolint:gosec // the test's own board
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"show", id}, {"ls"}, {"--json", "ls"}} {
		want := mustRun(t, args...)
		opened := 0
		var sync *dirlock.Lock
		testReadOpened = func() {
			opened++
			if opened > 1 {
				return
			}
			// The sync takes its turn at the board, marks its pull, and git
			// leaves a conflict in the shard until the sync has merged it.
			var err error
			if sync, err = dirlock.Acquire(context.Background(), store, 0); err != nil {
				t.Fatal(err)
			}
			markPull(t, "pulling 1 1\n")
			if err := os.WriteFile(shard, []byte("<<<<<<< Updated upstream\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			// The merge, then the mark that says the pull is over is replaced
			// whole as markPulling does (markPull empties it first, and a read
			// waits beside this). The sync's turn is kept until the read is
			// done: let go here, a read that met the running mark could find
			// the lock free a moment later, take that mark for one a dead sync
			// left, and run a third time — right, but not this test's case.
			time.AfterFunc(100*time.Millisecond, func() {
				_ = os.WriteFile(shard, whole, 0o600)
				staged := filepath.Join(store, ".local", "pulling.staged")
				if err := os.WriteFile(staged, []byte("pulled 1 1\n"), 0o600); err != nil {
					t.Error(err)
					return
				}
				if err := os.Rename(staged, filepath.Join(store, ".local", "pulling")); err != nil {
					t.Error(err)
				}
			})
		}
		stdout, stderr, code := runSplit(t, args...)
		testReadOpened = nil
		sync.Release()
		if code != 0 || stdout != want || !strings.Contains(stdout, "read across a pull") {
			t.Errorf("%v = exit %d, stdout %q; want what it prints with no pull, once: %q", args, code, stdout, want)
		}
		if stderr != "" {
			t.Errorf("%v stderr = %q; want nothing of the run that read the half-written shard", args, stderr)
		}
		if opened != 2 {
			t.Errorf("%v opened the board %d times; want the read run twice", args, opened)
		}
		_ = os.Remove(filepath.Join(store, ".local", "pulling"))
	}
}

// A checkout that is pulled into during every one of a read's tries has a sync
// in a loop: the read gives up as board-busy, and prints no answer.
func TestAReadPulledIntoEveryTimeIsBoardBusy(t *testing.T) {
	initStore(t)
	addTask(t, "never steady")
	pulls := 0
	testReadOpened = func() {
		pulls++
		markPull(t, "pulled "+strings.Repeat("1", pulls)+" 1\n")
	}
	defer func() { testReadOpened = nil }()
	fe, stdout := runErr(t, "ls")
	if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable || !strings.Contains(fe.Msg, "re-run it") {
		t.Fatalf("ls = %v; want board-busy, retryable", fe)
	}
	if stdout != "" || pulls != app.ReadTries {
		t.Errorf("stdout = %q after %d tries; want no answer, and %d tries", stdout, pulls, app.ReadTries)
	}
}

// A write and `sync` are not reads: nothing of theirs is held or run twice.
func TestOnlyAReadIsRunAgain(t *testing.T) {
	initStore(t)
	id := addTask(t, "written once")
	testReadOpened = func() { t.Error("a write must not open a read") }
	defer func() { testReadOpened = nil }()
	mustRun(t, "note", id, "one paragraph")
	if stdout := mustRun(t, "version"); stdout == "" {
		t.Error("version printed nothing")
	}
	testReadOpened = nil
	if body := mustRun(t, "show", id); strings.Count(body, "one paragraph") != 1 {
		t.Errorf("the note must be there once: %s", body)
	}
}

// t-0b42's 5, at the command line: while a rebase is in progress in the
// checkout a read says so, and a write is refused as board-busy with what it
// read on stdin kept, as for any other wait at the board.
func TestARebaseInProgressIsSaidByAReadAndRefusesAWrite(t *testing.T) {
	initStore(t)
	id := addTask(t, "written into a rebase")
	top := filepath.Dir(os.Getenv(app.EnvDir))
	if err := os.MkdirAll(filepath.Join(top, ".git", "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}

	stdout, stderr := mustSplit(t, "ls")
	if !strings.Contains(stdout, "written into a rebase") || !strings.Contains(stderr, "note: a git rebase or git am is in progress in "+top) {
		t.Errorf("ls = %q, stderr %q; want the listing, and the note", stdout, stderr)
	}

	fe, _ := runErrIn(t, "kept, not lost\n", "note", id, "-")
	if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable {
		t.Fatalf("note = %v; want board-busy, retryable", fe)
	}
	for _, want := range []string{"a git rebase or git am is in progress in " + top, "what it read on stdin is kept in a file", "run furrow sync"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q: %s", want, fe.Msg)
		}
	}
	if len(fe.Candidates) != 1 || !strings.Contains(fe.Candidates[0], "note "+id) {
		t.Errorf("candidates = %q; want the one re-run", fe.Candidates)
	}

	if err := os.RemoveAll(filepath.Join(top, ".git", "rebase-merge")); err != nil {
		t.Fatal(err)
	}
	if body := mustRun(t, "show", id); strings.Contains(body, "kept, not lost") {
		t.Errorf("the refused note must have written nothing: %s", body)
	}
	mustRun(t, "note", id, "after the rebase")
}
