package cli

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// stashBoard is a board in a git clone with notes.md committed, and the things
// a test of the stash warning does to it.
type stashBoard struct {
	t          *testing.T
	git, clone string
}

func newStashBoard(t *testing.T) stashBoard {
	t.Helper()
	b := stashBoard{t: t, clone: initGitBoard(t), git: gittest.GitOrSkip(t)}
	b.write("one\ntwo\nthree\nfour\nfive\n")
	b.gitAt("add", "notes.md")
	b.gitAt("commit", "-q", "-m", "seed notes")
	b.gitAt("push", "-q")
	return b
}

func (b stashBoard) gitAt(args ...string) string {
	b.t.Helper()
	return gittest.RunGit(b.t, b.git, b.clone, args...)
}

func (b stashBoard) write(content string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.clone, "notes.md"), []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b stashBoard) read() string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.clone, "notes.md"))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

// setAside makes content, as uncommitted text of notes.md, an autostash entry,
// and leaves notes.md as committed: what a rebase that could not put its
// autostash back leaves.
func (b stashBoard) setAside(content string) (commit string) {
	b.t.Helper()
	b.write(content)
	commit = strings.TrimSpace(b.gitAt("stash", "create"))
	b.gitAt("stash", "store", "-m", "autostash", commit)
	b.gitAt("checkout", "HEAD", "--", "notes.md")
	return commit
}

func (b stashBoard) entries() []string {
	b.t.Helper()
	return strings.Fields(b.gitAt("stash", "list", "--format=%H"))
}

// warning is the stderr of a sync that succeeds.
func (b stashBoard) warning() string {
	b.t.Helper()
	_, stderr := mustSplit(b.t, "sync")
	return stderr
}

var backticked = regexp.MustCompile("`[^`]+`")

// printed runs the command of msg that holds part, as a reader pastes it, and
// returns what it printed and how it ended.
func (b stashBoard) printed(msg, part string) (string, error) {
	b.t.Helper()
	for _, span := range backticked.FindAllString(msg, -1) {
		if !strings.Contains(span, part) {
			continue
		}
		cmd := exec.Command("sh", "-c", strings.Trim(span, "`"))
		cmd.Dir = b.t.TempDir() // the command names its repository
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(b.git)+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	b.t.Fatalf("no command of the warning holds %q:\n%s", part, msg)
	return "", nil
}

// The stash warning says what each of its commands does, and a reader with an
// entry of changes nobody else has acts on that. It said `git stash pop` puts
// them back, with nothing of the pop git refuses, and that `git stash drop` is
// for changes the working tree already has, with nothing that shows which the
// entry is (t-p5z0). Each command is run here as printed.
func TestTheStashWarningsCommandsDoWhatItSaysOfThem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are run by sh")
	}
	const base, mine = "one\ntwo\nthree\nfour\nfive\n", "one\ntwo\nthree\nfour\nfive\nmine\n"

	t.Run("show -p prints them, and pop merges in what only the stash has", func(t *testing.T) {
		b := newStashBoard(t)
		b.setAside(mine)
		warning := b.warning()
		if out, err := b.printed(warning, "stash show -p"); err != nil || !strings.Contains(out, "\n+mine\n") {
			t.Fatalf("show -p = %v:\n%s\nwant the line the entry adds", err, out)
		}
		if out, err := b.printed(warning, "stash pop"); err != nil || b.read() != mine || len(b.entries()) != 0 {
			t.Fatalf("pop = %v:\n%s\nnotes.md = %q, entries %v; want the line back and no entry", err, out, b.read(), b.entries())
		}
		if stderr := b.warning(); stderr != "" {
			t.Errorf("the next sync said:\n%s", stderr)
		}
	})

	t.Run("pop is refused over uncommitted changes of a file it names, and merges after their commit", func(t *testing.T) {
		b := newStashBoard(t)
		b.setAside(mine)
		const edited = "ONE\ntwo\nthree\nfour\nfive\n"
		b.write(edited)
		warning := b.warning()
		if out, err := b.printed(warning, "stash pop"); err == nil || b.read() != edited || len(b.entries()) != 1 {
			t.Fatalf("pop = %v:\n%s\nnotes.md = %q, entries %v; want git to refuse, and to change nothing", err, out, b.read(), b.entries())
		}
		b.gitAt("commit", "-q", "-am", "the first line")
		const both = "ONE\ntwo\nthree\nfour\nfive\nmine\n"
		if out, err := b.printed(warning, "stash pop"); err != nil || b.read() != both || len(b.entries()) != 0 {
			t.Fatalf("pop after the commit = %v:\n%s\nnotes.md = %q, entries %v; want both changes and no entry", err, out, b.read(), b.entries())
		}
	})

	t.Run("pop keeps the entry when it stops on a conflict", func(t *testing.T) {
		b := newStashBoard(t)
		entry := b.setAside("uno\ntwo\nthree\nfour\nfive\n")
		warning := b.warning()
		b.write("eins\ntwo\nthree\nfour\nfive\n")
		b.gitAt("commit", "-q", "-am", "the first line, otherwise")
		out, err := b.printed(warning, "stash pop")
		if err == nil || !strings.Contains(b.read(), "<<<<<<<") || !slices.Equal(b.entries(), []string{entry}) {
			t.Fatalf("pop = %v:\n%s\nnotes.md = %q, entries %v; want a conflict in the file and the entry kept", err, out, b.read(), b.entries())
		}
	})

	t.Run("drop removes an entry whose changes are all here", func(t *testing.T) {
		b := newStashBoard(t)
		b.setAside(mine)
		b.write(mine)
		warning := b.warning()
		if out, err := b.printed(warning, "stash show -p"); err != nil || !strings.Contains(out, "\n+mine\n") {
			t.Fatalf("show -p = %v:\n%s\nwant the line the entry adds", err, out)
		}
		if out, err := b.printed(warning, "stash drop"); err != nil || b.read() != mine || len(b.entries()) != 0 {
			t.Fatalf("drop = %v:\n%s\nnotes.md = %q, entries %v; want the file as it was and no entry", err, out, b.read(), b.entries())
		}
		if stderr := b.warning(); stderr != "" {
			t.Errorf("the next sync said:\n%s", stderr)
		}
	})

	t.Run("of two entries, the one below has a new number after a drop", func(t *testing.T) {
		b := newStashBoard(t)
		older := b.setAside(mine)
		b.setAside("one\ntwo\nthree\nfour\nfive\nyours\n")
		warning := b.warning()
		if !strings.Contains(warning, "stash drop <entry>` removes the entry; after a pop or a drop, the entries below it have new numbers\n") {
			t.Fatalf("the warning of two entries:\n%s", warning)
		}
		b.gitAt("stash", "drop", "-q", "stash@{0}")
		stdout, _ := mustSplit(t, "--json", "sync")
		var got struct {
			Pending []map[string]any `json:"pending_stash"`
		}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Pending) != 1 || got.Pending[0]["ref"] != "stash@{0}" || got.Pending[0]["commit"] != older {
			t.Errorf("pending_stash = %v; want the older entry, %s, as stash@{0}", got.Pending, older)
		}
		// An entry says which it is and which files it names, and nothing of
		// where its changes are: of an entry sync did not put back itself, it
		// does not know.
		item, _ := schemaFor(t, "sync")["properties"].(map[string]any)["pending_stash"].(map[string]any)["items"].(map[string]any)
		props, _ := item["properties"].(map[string]any)
		keys := slices.Sorted(maps.Keys(props))
		if want := []string{"commit", "paths", "ref"}; !slices.Equal(keys, want) || item["additionalProperties"] != false || len(got.Pending[0]) != len(want) {
			t.Errorf("an entry of pending_stash is %v, and its schema has %v (additionalProperties %v); want %v and no other key",
				got.Pending[0], keys, item["additionalProperties"], want)
		}
	})
}

// One sync, three sentences of one stash entry: a sync that found the dead
// rebase of a killed pull said its changes were "not all in the working tree,
// so they are now in the stash", named the entry as one to pop, and then said
// they were in the working tree again and the entry a copy to drop; every sync
// after it named the pop alone, which git refused or merged old text with
// (t-p5z0). With the files back, sync drops the entry, and each line says that.
func TestSyncAfterAKilledPullSaysOneThingOfItsStash(t *testing.T) {
	b := newStashBoard(t)
	id := addTask(t, "noted in two clones")
	mustRun(t, "sync")

	// Upstream moves on.
	other := filepath.Join(t.TempDir(), "other")
	gittest.RunGit(t, b.git, filepath.Dir(other), "clone", "-q", strings.TrimSpace(b.gitAt("remote", "get-url", "origin")), other)
	if err := os.WriteFile(filepath.Join(other, "upstream.md"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, b.git, other, "add", "-A")
	gittest.RunGit(t, b.git, other, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "-m", "upstream")
	gittest.RunGit(t, b.git, other, "push", "-q")

	// This checkout's uncommitted writes, and the pull killed right after git
	// stashed them: the record, the dead rebase, the files without the changes.
	const edited = "one\ntwo\nthree\nfour\nfive\nmine\n"
	mustRun(t, "note", id, "written here")
	b.write(edited)
	b.gitAt("fetch", "-q")
	rev := func(name string) string { return strings.TrimSpace(b.gitAt("rev-parse", name)) }
	record := "furrow unfinished pull v2\nat " + time.Now().UTC().Format(time.RFC3339) + "\nbranch main\nhead " + rev("HEAD") +
		"\nonto " + rev("origin/main") + "\nsnapshot " + strings.TrimSpace(b.gitAt("stash", "create")) + "\n"
	autostash := strings.TrimSpace(b.gitAt("stash", "create", "autostash"))
	for name, content := range map[string]string{
		filepath.Join(app.DirName, ".local", "unfinished-pull"): record,
		filepath.Join(".git", "rebase-merge", "autostash"):      autostash,
	} {
		path := filepath.Join(b.clone, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b.gitAt("reset", "-q", "--hard")

	stdout, stderr := mustSplit(t, "sync")
	for _, want := range []string{
		"every change it had stashed is in the working tree, so the stash has no entry for them (commit " + autostash + ")",
		"; the stash entry that held the same changes is dropped (commit " + autostash + ")",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must carry %q:\n%s", want, stderr)
		}
	}
	for _, not := range []string{"stash pop", "stash drop", "stash@{", "not all in the working tree", "warning:"} {
		if strings.Contains(stderr, not) {
			t.Errorf("stderr says %q of an entry that is gone:\n%s", not, stderr)
		}
	}
	if strings.Contains(stdout, "pending_stash") || len(b.entries()) != 0 {
		t.Errorf("stdout %q, entries %v; want nothing left in the stash", stdout, b.entries())
	}
	if b.read() != edited || !strings.Contains(mustRun(t, "show", id), "written here") {
		t.Errorf("notes.md = %q; want it and the note as this checkout wrote them", b.read())
	}
	if stdout, stderr := mustSplit(t, "sync"); stderr != "" {
		t.Errorf("the next sync: stdout %q, stderr:\n%s\nwant it to say nothing", stdout, stderr)
	}
}
