package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// worktreeCopyLayout builds a configured board with one committed task, adds a
// linked worktree of its repo, and chdirs into the worktree.
func worktreeCopyLayout(t *testing.T) (git, board, wt, id string) {
	t.Helper()
	t.Setenv(app.EnvBoard, "")
	t.Setenv(app.EnvDir, "")
	git = gittest.GitOrSkip(t)
	scope := filepath.Join(t.TempDir(), "org")
	main := filepath.Join(scope, "projects")
	if _, err := initBoard(main); err != nil {
		t.Fatal(err)
	}
	board = filepath.Join(main, app.DirName)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", scope))
	gittest.RunGit(t, git, main, "init", "-q", "-b", "main")
	t.Chdir(main)
	id = addTask(t, "seed", "--draft")
	gittest.RunGit(t, git, main, "add", "-A")
	gittest.RunGit(t, git, main, "commit", "-q", "-m", "board")
	wt = filepath.Join(scope, "projects-topic")
	gittest.RunGit(t, git, main, "worktree", "add", "-q", wt, "-b", "topic")
	t.Chdir(wt)
	return git, board, wt, id
}

// From the worktree every command says where it is: a read answers behind a
// warning that names the board, a write is the worktree-copy envelope and
// leaves the copy untouched, and FURROW_DIR at the board goes through.
func TestWorktreeCopy_ReadWarnsWriteRefusedEnvReaches(t *testing.T) {
	git, board, wt, id := worktreeCopyLayout(t)

	so, se := mustSplit(t, "show", id)
	if !strings.Contains(so, "seed") {
		t.Errorf("show must still answer from the copy:\n%s", so)
	}
	if !strings.Contains(se, "warning: ") || !strings.Contains(se, "FURROW_DIR=") || strings.Contains(so, "worktree") {
		t.Errorf("the warning belongs on stderr alone, stderr:\n%s\nstdout:\n%s", se, so)
	}

	for _, argv := range [][]string{
		{"set", id, "--lane", "done"},
		{"check", id, "--add", "item"},
		{"add", "new here", "--draft"},
		{"note", id, "prose"},
		{"sync"},
		{"config", "set", "lanes.default", "backlog"},
	} {
		fe, _, se := execCLI(t, "", argv...)
		if se != "" {
			t.Errorf("%v: the error says it all, and stderr said it before it too:\n%s", argv, se)
		}
		if fe == nil || fe.Kind != core.KindWorktreeCopy || exitOf(fe) != 2 {
			t.Errorf("%v: err = %+v, want kind %s at exit 2", argv, fe, core.KindWorktreeCopy)
			continue
		}
		if len(fe.Candidates) != 1 || !strings.HasSuffix(fe.Candidates[0], filepath.Join("projects", app.DirName)) {
			t.Errorf("%v: candidates = %v, want the board", argv, fe.Candidates)
		}
	}
	// A writing command that ends another way still says where it was.
	for _, argv := range [][]string{{"done", "t-nosuch"}, {"archive"}, {"edit", id}} {
		if _, _, se := execCLI(t, "", argv...); strings.Count(se, "warning: ") != 1 || !strings.Contains(se, "FURROW_DIR=") {
			t.Errorf("%v: want the copy named once on stderr, got:\n%s", argv, se)
		}
	}
	if out := gittest.RunGit(t, git, wt, "status", "--porcelain"); out != "" {
		t.Errorf("the refused writes left the copy dirty:\n%s", out)
	}

	t.Setenv(app.EnvDir, board)
	if _, se := mustSplit(t, "set", id, "--lane", "done"); strings.Contains(se, "worktree") {
		t.Errorf("FURROW_DIR at the board must write it without the warning, stderr:\n%s", se)
	}
	if out := gittest.RunGit(t, git, filepath.Dir(board), "status", "--porcelain"); !strings.Contains(out, id) {
		t.Errorf("the write must land on the board, git status there:\n%s", out)
	}
}

// `board` is the pre-flight in a copy too: --json names the board the store
// is a copy of and answers writable false on a layout that is current, and
// the human view says the same on stdout. At the board both are back.
func TestWorktreeCopy_BoardReportsTheCopy(t *testing.T) {
	_, board, _, _ := worktreeCopyLayout(t)

	type boardJSON struct {
		Store       string  `json:"store"`
		CopyOf      *string `json:"copy_of"`
		SchemaState string  `json:"schema_state"`
		Writable    bool    `json:"writable"`
	}
	read := func() boardJSON {
		t.Helper()
		var b boardJSON
		so, _ := mustSplit(t, "--json", "board")
		if err := json.Unmarshal([]byte(so), &b); err != nil {
			t.Fatalf("parse board --json: %v\n%s", err, so)
		}
		if b.CopyOf == nil {
			t.Fatalf("board --json has no copy_of key:\n%s", so)
		}
		return b
	}

	b := read()
	if !samePath(t, *b.CopyOf, board) || b.Writable || b.SchemaState != app.SchemaCurrent {
		t.Errorf("in the copy: copy_of = %q, writable = %t, schema_state = %q; want the board %q, false and %q",
			*b.CopyOf, b.Writable, b.SchemaState, board, app.SchemaCurrent)
	}
	if samePath(t, b.Store, board) {
		t.Errorf("store = %q must stay the copy that was read", b.Store)
	}
	so, _ := mustSplit(t, "board")
	if !strings.Contains(so, "copy of:  ") || !strings.Contains(so, "not writable (worktree copy)") {
		t.Errorf("the human view must name the copy on stdout:\n%s", so)
	}

	t.Setenv(app.EnvDir, board)
	if b := read(); *b.CopyOf != "" || !b.Writable {
		t.Errorf("at the board: copy_of = %q, writable = %t; want none and true", *b.CopyOf, b.Writable)
	}
	if so, _ := mustSplit(t, "board"); strings.Contains(so, "copy of:") || !strings.Contains(so, "— writable") {
		t.Errorf("the board itself is no copy:\n%s", so)
	}
}

// A refused write prints its refusal and nothing about a result: the notes a
// lane change or an explicit priority queue for a tie describe a write the
// copy never took. The same command, allowed, still prints its note.
func TestWorktreeCopy_RefusedWriteHasNoResultNote(t *testing.T) {
	_, _, wt, _ := worktreeCopyLayout(t)

	// The tie is seeded into the copy on purpose (FURROW_DIR at the copy).
	t.Setenv(app.EnvDir, filepath.Join(wt, app.DirName))
	holder := addTask(t, "holds the priority", "--lane", "backlog", "-p", "100", "--draft")
	waiter := addTask(t, "waits on it", "--lane", "backlog", "--dep", holder, "--draft")
	mover := addTask(t, "mover", "--lane", "ready", "-p", "100", "--draft")
	t.Setenv(app.EnvDir, "")

	for _, argv := range [][]string{
		{"set", mover, "--lane", "backlog"},
		{"move", mover, "backlog"},
		{"move", waiter, "ready"}, // refused as ready-blocked on the board itself
		{"add", "another", "--lane", "backlog", "-p", "100", "--draft"},
	} {
		fe, _, stderr := execCLI(t, "", argv...)
		if fe == nil || fe.Kind != core.KindWorktreeCopy {
			t.Errorf("%v: err = %+v, want kind %s", argv, fe, core.KindWorktreeCopy)
			continue
		}
		// The envelope, Execute's to print, says all there is to say.
		if stderr != "" {
			t.Errorf("%v: stderr before the error must be empty, got:\n%s", argv, stderr)
		}
	}

	t.Setenv(app.EnvDir, filepath.Join(wt, app.DirName))
	if _, stderr := mustSplit(t, "set", mover, "--lane", "backlog"); !strings.Contains(stderr, "note: priority 100 was already taken in lane \"backlog\"") {
		t.Errorf("the write that lands must still print its note, stderr:\n%s", stderr)
	}
}

// samePath compares two paths after resolving symlinks (macOS's /var).
func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		t.Fatal(err)
	}
	return ra == rb
}
