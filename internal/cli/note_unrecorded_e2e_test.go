package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The whole-stack view of a body write whose record cannot be kept: `furrow
// note` succeeds — the note is in the body — and says on stderr that a plain
// sync will not publish it, with the command that does. The record used to
// fail in silence, so the first sign was a `pending_bodies=1` on a later
// sync, with nothing saying why a body furrow itself wrote was left behind.
func TestNoteSaysWhenItsBodyWriteCannotBeRecorded_EndToEndViaCLI(t *testing.T) {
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
	if _, err := app.Init(boardRoot); err != nil {
		t.Fatal(err)
	}
	gitAt(boardRoot, "add", "-A")
	gitAt(boardRoot, "commit", "-q", "-m", "board")
	gitAt(boardRoot, "push", "-q", "-u", "origin", "main")

	t.Setenv(app.EnvDir, filepath.Join(boardRoot, app.DirName))
	t.Chdir(boardRoot)

	id := addTask(t, "long-running task")
	mustRun(t, "sync")
	// A file where the directory of the record belongs: nothing can be
	// created under it, whoever runs the test. `add` left the directory
	// there, so it goes first.
	local := filepath.Join(boardRoot, app.DirName, ".local")
	if err := os.RemoveAll(local); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runSplit(t, "note", id, "progress: resume at the parser")
	if code != 0 {
		t.Fatalf("the note is written, so the command succeeds: exit %d\n%s%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"note: could not record 1 body write(s) (" + id + ")",
		"`furrow sync --include-body " + id + "`",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must carry %q, got:\n%s", want, stderr)
		}
	}
	if n := strings.Count(stderr, "could not record"); n != 1 {
		t.Errorf("the failed record is said once, got %d times:\n%s", n, stderr)
	}

	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	sout := mustRun(t, "sync")
	if !strings.Contains(sout, "pending_bodies=1") {
		t.Errorf("the unrecorded body stays pending on a plain sync: %s", sout)
	}
	if sout := mustRun(t, "sync", "--include-body", id); strings.Contains(sout, "pending_bodies") {
		t.Errorf("the command the note names must publish the body: %s", sout)
	}
}
