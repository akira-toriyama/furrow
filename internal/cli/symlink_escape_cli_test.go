package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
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

// The board's config.toml is in the board's repo, so a pull brings in a link
// there as well. One out of the board had `config set` edit the file it led
// to, and every command took its settings from there (t-nn87). Now every
// command that opens the board is refused, `config set` writes nothing, and
// `doctor` says why the board does not open.
func TestABoardConfigThatLinksOutOfTheBoardIsRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "victim", "--lane", "ready")
	board := os.Getenv(app.EnvDir)
	outside := filepath.Join(filepath.Dir(board), "outside.toml")
	cfg, err := os.ReadFile(filepath.Join(board, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	plantLink(t, "config.toml", "../outside.toml")

	refusedEscape(t, "", "config.toml", "config", "set", "priority.step", "20")
	refusedEscape(t, "", "config.toml", "ls")
	refusedEscape(t, "", "config.toml", "show", id)
	refusedEscape(t, "", "config.toml", "note", id, "hi")
	mustHold(t, outside, string(cfg))
	if out, _ := run(t, "doctor"); !strings.Contains(out, "board-unreadable") || !strings.Contains(out, "config.toml leads out of") {
		t.Errorf("doctor must say the board does not open, and why:\n%s", out)
	}
}

// The user-level config is no board's, and dotfiles keep it as a link: `config
// set --user` writes through that link as before (t-9e0x), with the link left
// in place.
func TestConfigSetUserStillWritesThroughALinkedUserConfig(t *testing.T) {
	initStore(t)
	userCfg := testutil.UserConfig(t, "[[board]]\npath = \"~/proj/.furrow\"\nscopes = [\"~/proj\"]\n")
	managed := filepath.Join(t.TempDir(), "dotfiles", "config.toml")
	if err := os.MkdirAll(filepath.Dir(managed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(userCfg, managed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(managed, userCfg); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	mustRun(t, "config", "set", "--user", "autocommit", "true")
	if fi, err := os.Lstat(userCfg); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the user config is no longer the link it was (%v)", err)
	}
	if got, _ := os.ReadFile(managed); !strings.Contains(string(got), "autocommit = true") {
		t.Errorf("the file the link leads to did not take the key:\n%s", got)
	}
}

// .local/ holds this checkout's records, which git ignores; but `git add -f`
// commits a link there, at .local/ or at a record, and a pull brings it in.
// Followed, one out of the board had the records and their .gitignore written
// there, and the record of an unfinished write — which says what to put back
// in the board — read from there (t-nn87). A write is refused at the board
// lock, before it reads or writes anything. A read, which needs no record,
// still answers.
func TestALocalDirectoryThatLinksOutOfTheBoardIsRefused(t *testing.T) {
	for _, name := range []string{".local", ".local/unfinished-write", ".local/unfinished-pull", ".local/stranded-stash"} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			id := addTask(t, "victim", "--lane", "ready")
			secret, outdir := outsideOfBoard(t)
			target := "../outdir"
			if name != ".local" {
				target = "../../outside.txt"
			}
			plantLink(t, name, target)

			refusedEscape(t, "hi\n", name, "note", id, "-")
			refusedEscape(t, "", name, "done", id)
			refusedEscape(t, "", name, "add", "another", "--lane", "ready")
			mustHold(t, secret, outsideSecret+"\n")
			mustBeEmptyDir(t, outdir)
			if out, code := run(t, "show", id); code != 0 || !strings.Contains(out, "lane:     ready") {
				t.Errorf("show must still answer, and the refused writes must have changed nothing (exit %d):\n%s", code, out)
			}
		})
	}
	// .local/.gitignore is written when a record is first made, as a write of
	// several files makes one; a write that makes none does not reach it.
	t.Run(".local/.gitignore", func(t *testing.T) {
		initStore(t)
		id := addTask(t, "victim", "--lane", "ready")
		secret, _ := outsideOfBoard(t)
		plantLink(t, ".local/.gitignore", "../../outside.txt")

		refusedEscape(t, "hi\n", ".local/.gitignore", "note", id, "-")
		mustHold(t, secret, outsideSecret+"\n")
	})
	// The journal of the bodies furrow wrote is kept after the write has
	// landed, so a link there does not refuse the write: it is not written
	// through, and the write says the record could not be kept.
	t.Run(".local/touched-bodies", func(t *testing.T) {
		initGitBoard(t)
		id := addTask(t, "victim", "--lane", "ready")
		secret, _ := outsideOfBoard(t)
		plantLink(t, ".local/touched-bodies", "../../outside.txt")

		fe, _, stderr := execCLI(t, "", "note", id, "hi")
		if fe != nil {
			t.Fatalf("note: %+v\n%s", fe, stderr)
		}
		if !strings.Contains(stderr, "could not record") || !strings.Contains(stderr, "leads out of") {
			t.Errorf("note must say the record of its body write was not kept, and why:\n%s", stderr)
		}
		mustHold(t, secret, outsideSecret+"\n")
	})
}

// sync takes the fetch lock in .local/ before anything else, and a .local/
// that leads out of the board refuses it there.
func TestSyncRefusesALocalDirectoryThatLinksOutOfTheBoard(t *testing.T) {
	initGitBoard(t)
	_, outdir := outsideOfBoard(t)
	plantLink(t, ".local", "../outdir")
	refusedEscape(t, "", ".local", "sync")
	mustBeEmptyDir(t, outdir)
}

// init merges its rules into a .gitattributes the directory already holds. One
// that linked out of the directory had the file it led to read into the
// board's own, which is committed, and its rules appended there (t-nn87).
func TestInitRefusesAGitattributesThatLinksOut(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo", app.DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(app.EnvDir, dir)
	secret, _ := outsideOfBoard(t)
	plantLink(t, ".gitattributes", "../outside.txt")

	refusedEscape(t, "", ".gitattributes", "init")
	mustHold(t, secret, outsideSecret+"\n")
	if _, err := os.Lstat(filepath.Join(dir, "config.toml")); !os.IsNotExist(err) {
		t.Errorf("the refused init wrote config.toml (%v)", err)
	}
}

// doctor names each link out of the board before a command meets one. Where the
// link halts more than what is behind it, `writable` is false, in `board` too: a
// caller asks them whether it may write, and both said yes on a board that
// refused every write (t-ayjw). Where it does not — one body, one file, one epic
// shard, or anything in archive/ — `writable` stays true, and the lane move that
// sync-task-lane.yml makes after asking lands.
func TestDoctorAndBoardReportALinkOutOfTheBoard(t *testing.T) {
	type report struct {
		Healthy bool `json:"healthy"`
		Boards  []struct {
			Writable bool `json:"writable"`
		} `json:"boards"`
		Problems []struct {
			Severity string `json:"severity"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		} `json:"problems"`
	}
	const id, epic, old = "t-0001", "e-0001", "t-0002"
	for _, c := range []struct {
		link, target string
		code         string
		writable     bool
	}{
		{".local", "../outdir", "symlink-escape", false},
		{".local/unfinished-write", "../../outside.txt", "symlink-escape", false},
		{".local/unfinished-pull", "../../outside.txt", "symlink-escape", false},
		{".local/stranded-stash", "../../outside.txt", "symlink-escape", false},
		{".local/touched-bodies", "../../outside.txt", "symlink-escape", true},
		{"tasks", "../outdir", "symlink-escape", false},
		{"tasks/" + id + ".json", "../../outside.txt", "symlink-escape", false},
		{"epics", "../outdir", "symlink-escape", false},
		{"epics/" + epic + ".json", "../../outside.txt", "symlink-escape", true},
		{"bodies", "../outdir", "symlink-escape", false},
		{"bodies/" + id + ".md", "../../outside.txt", "symlink-escape", true},
		{"bodies/assets", "../../outdir", "symlink-escape", true},
		{"bodies/assets/" + id + "-a.png", "../../../outside.txt", "symlink-escape", true},
		{"config.toml", "../outside.txt", "board-unreadable", false},
		{"meta.json", "../outside.txt", "board-unreadable", false},
		{"archive", "../outdir", "board-unreadable", true},
		{"archive/tasks/" + old + ".json", "../../../outside.txt", "symlink-escape", true},
		{"archive/bodies/" + old + ".md", "../../../outside.txt", "symlink-escape", true},
	} {
		t.Run(strings.ReplaceAll(c.link, "/", " "), func(t *testing.T) {
			initStore(t)
			testutil.ConfigHome(t)
			retired := addTask(t, "retired", "--lane", "ready")
			mustRun(t, "done", retired)
			mustRun(t, "archive", retired, "--yes")
			live := addTask(t, "one", "--lane", "ready")
			secret, _ := outsideOfBoard(t)
			plantLink(t, c.link, c.target)

			_, stdout, stderr := execCLI(t, "", "doctor", "--json")
			var r report
			if err := json.Unmarshal([]byte(stdout), &r); err != nil {
				t.Fatalf("doctor --json: %v\n%s%s", err, stdout, stderr)
			}
			at := filepath.Join(os.Getenv(app.EnvDir), filepath.FromSlash(c.link))
			named := 0
			for _, p := range r.Problems {
				if p.Severity != app.SevInfo && strings.Contains(p.Message, at+" leads out of ") {
					named++
					if p.Severity != core.SevError || p.Code != c.code {
						t.Errorf("the link is %s %s, want error %s", p.Severity, p.Code, c.code)
					}
				}
			}
			if named != 1 || r.Healthy {
				t.Errorf("doctor names the link %d times (healthy=%v), want once:\n%s", named, r.Healthy, stdout)
			}
			if len(r.Boards) != 1 || r.Boards[0].Writable != c.writable {
				t.Errorf("doctor's writable: %+v, want %v", r.Boards, c.writable)
			}
			mustHold(t, secret, outsideSecret+"\n")

			if c.link == "config.toml" {
				return // no command opens this board, `board` included
			}
			var b struct {
				Writable bool `json:"writable"`
			}
			if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &b); err != nil || b.Writable != c.writable {
				t.Errorf("board's writable = %v (%v), want %v", b.Writable, err, c.writable)
			}
			if human := mustRun(t, "board"); c.code == "symlink-escape" && !c.writable && !strings.Contains(human, "not writable: "+at+" leads out of ") {
				t.Errorf("board must say why it is not writable:\n%s", human)
			}
			if c.writable {
				mustRun(t, "move", live, "in-progress")
			}
		})
	}
}

// A link that stays inside the board is one furrow follows, and a file furrow
// does not open is none of its business: neither is a finding.
func TestDoctorPassesALinkFurrowNeverMeetsOrFollows(t *testing.T) {
	initStore(t)
	testutil.ConfigHome(t)
	id := addTask(t, "one", "--lane", "ready")
	outsideOfBoard(t)
	body := filepath.Join(os.Getenv(app.EnvDir), "bodies", id+".md")
	if err := os.Rename(body, filepath.Join(filepath.Dir(body), "real.txt")); err != nil {
		t.Fatal(err)
	}
	plantLink(t, "bodies/"+id+".md", "real.txt")
	plantLink(t, "bodies/README.txt", "../../outside.txt")
	plantLink(t, "tasks/README.md", "../../outside.txt")
	if got, code := run(t, "doctor"); code != 0 || strings.Contains(got, "symlink-escape") || !strings.Contains(got, "writable: true") {
		t.Errorf("want a healthy, writable board (exit %d):\n%s", code, got)
	}
}
