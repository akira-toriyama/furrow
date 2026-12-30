package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// killCloseBeforeItsLastFile closes the repeating task id as a furrow process
// that is killed after the next occurrence's body and shard landed and before
// the task's own shard did: the board lock held as a command holds it, and a
// panic where the kill falls.
func killCloseBeforeItsLastFile(t *testing.T, id string) {
	t.Helper()
	a, err := app.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock() // a dead process's lock goes with it
	files := 0
	a.Store.(*fsstore.Store).CutWrites(func(string) error {
		if files++; files == 3 {
			panic("killed")
		}
		return nil
	})
	defer func() {
		if r := recover(); r != "killed" {
			t.Fatalf("the close was not stopped before its third file (recovered %v)", r)
		}
	}()
	_, _ = a.Do(app.DoneWrite(nil), []string{id})
}

// The whole-stack view of a write that stopped part-way (t-0b42, item 8): a
// close of a repeating task is killed after the next occurrence landed and
// before the task closed. A read still shows the half-written board; the next
// writing command puts it back, says so on stderr, and does its own work on
// the board the stopped write found — so the close, run again, leaves one
// occurrence and no second.
func TestWriteStoppedPartWayIsUndoneByTheNextWrite_EndToEndViaCLI(t *testing.T) {
	initStore(t)
	id := addTask(t, "water the plants", "-r", "o/r", "--due", "2027-01-01", "--repeat", "daily")

	killCloseBeforeItsLastFile(t, id)

	if got := lsIDs(t, "--all-repos", "--all"); len(got) != 2 {
		t.Fatalf("a read takes no lock and undoes nothing: it shows the task and the occurrence the stopped close minted, got %v", got)
	}

	stdout, stderr, code := runSplit(t, "--json", "done", id)
	if code != 0 {
		t.Fatalf("done exit = %d\n%s%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"an earlier furrow write to this board stopped before it finished",
		"the 2 files it had changed are back as they were (bodies/",
		"that write did not happen, so run its command again",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must carry %q, got:\n%s", want, stderr)
		}
	}
	if strings.Contains(stdout, "stopped before it finished") {
		t.Errorf("the note belongs on stderr alone, stdout:\n%s", stdout)
	}
	if got := lsIDs(t, "--all-repos", "--all"); len(got) != 2 {
		t.Errorf("the close run again leaves the closed task and ONE next occurrence, got %v", got)
	}
	if got := lsIDs(t, "--all-repos", "-q", "lane:done"); len(got) != 1 || got[0] != id {
		t.Errorf("the task is closed, got done = %v", got)
	}
	mustRun(t, "config", "set", "due.timezone", "UTC")
	if out, code := run(t, "lint"); code != 0 {
		t.Errorf("lint after the re-run: exit %d\n%s", code, out)
	}
	if _, stderr, _ := runSplit(t, "note", id, "checked"); strings.Contains(stderr, "stopped before it finished") {
		t.Errorf("an undone write is said once, by the write that undid it:\n%s", stderr)
	}
	if _, err := os.Stat(os.Getenv(app.EnvDir) + "/.local/unfinished-write"); !os.IsNotExist(err) {
		t.Errorf("no record is left behind (stat err = %v)", err)
	}
}

// A write that stopped part-way does not leave the checkout through furrow.
// `sync` takes the board lock as every writer does, so it puts the files back
// first and publishes the board the stopped write found: here that is the
// board the last sync published, so it commits nothing. Another clone, and
// whoever runs the stopped command after this sync, start from that board —
// which is why the record of the stopped write can stay in this checkout.
func TestSyncAfterAWriteStoppedPartWayPublishesTheBoardItFound_EndToEndViaCLI(t *testing.T) {
	git := gittest.GitOrSkip(t)
	t.Setenv(app.EnvBoard, "")

	origin := t.TempDir()
	gitAt := func(dir string, args ...string) string { return gittest.RunGit(t, git, dir, args...) }
	gitAt(origin, "init", "-q", "--bare", "-b", "main")

	boardRoot := filepath.Join(t.TempDir(), "central")
	gitAt(filepath.Dir(boardRoot), "clone", "-q", origin, boardRoot)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gitAt(boardRoot, "config", kv[0], kv[1])
	}
	if _, err := initBoard(boardRoot); err != nil {
		t.Fatal(err)
	}
	gitAt(boardRoot, "add", "-A")
	gitAt(boardRoot, "commit", "-q", "-m", "board")
	gitAt(boardRoot, "push", "-q", "-u", "origin", "main")

	t.Setenv(app.EnvDir, filepath.Join(boardRoot, app.DirName))
	t.Chdir(boardRoot)

	id := addTask(t, "water the plants", "-r", "o/r", "--due", "2027-01-01", "--repeat", "daily")
	mustRun(t, "sync")
	published := gitAt(boardRoot, "rev-parse", "HEAD")

	killCloseBeforeItsLastFile(t, id)
	if dirty := gitAt(boardRoot, "status", "--porcelain"); !strings.Contains(dirty, "tasks/") {
		t.Fatalf("the stopped close left a shard for git to see, got status:\n%s", dirty)
	}

	stdout, stderr, code := runSplit(t, "sync")
	if code != 0 {
		t.Fatalf("sync exit = %d\n%s%s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "an earlier furrow write to this board stopped before it finished") {
		t.Errorf("sync must say it undid the stopped write, stderr:\n%s", stderr)
	}
	if head := gitAt(boardRoot, "rev-parse", "HEAD"); head != published {
		t.Errorf("sync committed something (%s), want the board as published (%s):\n%s", head, published, gitAt(boardRoot, "show", "--stat", "HEAD"))
	}
	if dirty := gitAt(boardRoot, "status", "--porcelain"); dirty != "" {
		t.Errorf("the checkout must be what was published, got status:\n%s", dirty)
	}
	if remote := gitAt(boardRoot, "rev-parse", "origin/main"); remote != published {
		t.Errorf("origin moved to %s, want %s", remote, published)
	}

	mustRun(t, "done", id)
	if got := lsIDs(t, "--all-repos", "--all"); len(got) != 2 {
		t.Errorf("the close run after the sync leaves the closed task and one next occurrence, got %v", got)
	}
}
