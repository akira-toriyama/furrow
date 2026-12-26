package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A shared board is what `git pull` wrote, and git writes a symbolic link
// where a commit holds one. These tests plant such a link in a board and run
// the commands that would read or write through it (t-mdv7): each is refused
// with the kind symlink-escape, and what the link points at, outside the
// board, is neither shown nor changed.

const outsideSecret = "SECRET-OUTSIDE-THE-BOARD"

// outsideOfBoard makes a file and an empty directory beside the board's
// directory and returns their paths: what a link out of the board points at.
func outsideOfBoard(t *testing.T) (secret, emptyDir string) {
	t.Helper()
	parent := filepath.Dir(os.Getenv(app.EnvDir))
	secret, emptyDir = filepath.Join(parent, "outside.txt"), filepath.Join(parent, "outdir")
	if err := os.WriteFile(secret, []byte(outsideSecret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return secret, emptyDir
}

// plantLink puts a symbolic link at name, a slash-separated path under the
// board's directory, in place of whatever is there.
func plantLink(t *testing.T, name, target string) {
	t.Helper()
	at := filepath.Join(os.Getenv(app.EnvDir), filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(at); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// refusedEscape runs args and fails the test unless the command is refused
// as a link out of the board, about the link at subject, with the file
// outside quoted nowhere in what it printed.
func refusedEscape(t *testing.T, stdin, subject string, args ...string) {
	t.Helper()
	fe, stdout, stderr := execCLI(t, stdin, args...)
	if fe == nil || fe.Kind != core.KindSymlinkEscape || fe.Code != core.CodeValidation {
		t.Errorf("%v: got %+v, want kind %s (exit 2)\n%s%s", args, fe, core.KindSymlinkEscape, stdout, stderr)
		return
	}
	if fe.Subject != subject {
		t.Errorf("%v: the refusal is about %q, want the link %q", args, fe.Subject, subject)
	}
	if strings.Contains(stdout+stderr+fe.Msg, outsideSecret) {
		t.Errorf("%v printed the file outside the board:\n%s%s", args, stdout, stderr)
	}
}

func mustHold(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s holds %q (%v), want %q", path, got, err, want)
	}
}

func mustBeEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("%s holds %s, want nothing: a command wrote outside the board", dir, e.Name())
	}
}

// The three commands the report ran. `show` printed the file outside,
// `note` copied it into the board and made the body a plain file, and
// `attach` wrote into the directory outside; lint said nothing.
func TestALinkOutOfTheBoardIsRefusedByShowNoteAndAttach(t *testing.T) {
	initStore(t)
	id := addTask(t, "victim", "--lane", "ready")
	secret, outdir := outsideOfBoard(t)
	body := "bodies/" + id + ".md"

	plantLink(t, body, "../../outside.txt")
	refusedEscape(t, "", body, "show", id)
	refusedEscape(t, "", body, "show", id, "--json")
	refusedEscape(t, "hi\n", body, "note", id, "-")
	refusedEscape(t, "", body, "edit", id, "--body", "mine")
	refusedEscape(t, "", body, "lint")
	mustHold(t, secret, outsideSecret+"\n")
	link := filepath.Join(os.Getenv(app.EnvDir), filepath.FromSlash(body))
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the body is no longer the link it was (%v): a refused command changed it", err)
	}

	// With the link gone the task reads and writes as before.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "note", id, "back to a body of its own")

	plantLink(t, "bodies/assets", "../../outdir")
	src := filepath.Join(t.TempDir(), "p.png")
	if err := os.WriteFile(src, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	refusedEscape(t, "", "bodies/assets", "attach", id, src)
	refusedEscape(t, "", "bodies/assets", "lint")
	mustBeEmptyDir(t, outdir)
}

// A shard that is a link out of the board fails every command that loads the
// board, where it was read as a task: its text came back in the parse error.
func TestAShardThatLinksOutOfTheBoardIsRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "victim", "--lane", "ready")
	secret, _ := outsideOfBoard(t)
	shard := "tasks/" + id + ".json"
	plantLink(t, shard, "../../outside.txt")

	refusedEscape(t, "", shard, "ls")
	refusedEscape(t, "", shard, "show", id)
	refusedEscape(t, "", shard, "add", "another", "--lane", "ready")
	refusedEscape(t, "", shard, "lint")
	mustHold(t, secret, outsideSecret+"\n")
}

// An archive moves a task's attached files into archive/ under their own
// names. A file that is a link out of the board is not read into the
// archive, and an archive/ — or a directory of it — that links out of the
// board takes no shard, body or file.
func TestArchiveRefusesALinkOutOfTheBoard(t *testing.T) {
	attached := func(t *testing.T) (id, name string) {
		t.Helper()
		initStore(t)
		id = addTask(t, "has media", "--lane", "ready")
		src := filepath.Join(t.TempDir(), "shot.png")
		if err := os.WriteFile(src, []byte("png"), 0o644); err != nil {
			t.Fatal(err)
		}
		mustRun(t, "attach", id, src)
		mustRun(t, "done", id)
		return id, id + "-shot.png"
	}

	t.Run("the attached file", func(t *testing.T) {
		id, name := attached(t)
		secret, _ := outsideOfBoard(t)
		plantLink(t, "bodies/assets/"+name, "../../../outside.txt")
		refusedEscape(t, "", "bodies/assets/"+name, "archive", id, "--yes")
		refusedEscape(t, "", "bodies/assets/"+name, "lint")
		mustHold(t, secret, outsideSecret+"\n")
		if _, err := os.Lstat(filepath.Join(os.Getenv(app.EnvDir), "archive", "bodies", "assets", name)); !os.IsNotExist(err) {
			t.Errorf("the archive holds a copy under the file's name (%v): the file outside was read into it", err)
		}
	})
	t.Run("the archive's own file of that name", func(t *testing.T) {
		id, name := attached(t)
		secret, _ := outsideOfBoard(t)
		plantLink(t, "archive/bodies/assets/"+name, "../../../../outside.txt")
		refusedEscape(t, "", "archive/bodies/assets/"+name, "archive", id, "--yes")
		mustHold(t, secret, outsideSecret+"\n")
	})
	t.Run("archive/bodies/assets", func(t *testing.T) {
		id, _ := attached(t)
		_, outdir := outsideOfBoard(t)
		plantLink(t, "archive/bodies/assets", "../../../outdir")
		refusedEscape(t, "", "archive/bodies/assets", "archive", id, "--yes")
		mustBeEmptyDir(t, outdir)
	})
	t.Run("archive/", func(t *testing.T) {
		id, _ := attached(t)
		_, outdir := outsideOfBoard(t)
		plantLink(t, "archive", "../outdir")
		refusedEscape(t, "", "archive", "archive", id, "--yes")
		refusedEscape(t, "", "archive", "ls", "--archived")
		refusedEscape(t, "", "archive", "add", "another", "--lane", "ready")
		mustBeEmptyDir(t, outdir)
	})
}
