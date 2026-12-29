package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// t-n2sj (A2): `furrow init .furrow` read [dir] as the store and made
// .furrow/.furrow at exit 0; the next command then opened the outer .furrow
// as a board with no config.toml. The argument is refused, the command that
// was meant is the candidate in the form that runs from the cwd, and nothing
// is created.
func TestInitRefusesTheStoreAsItsDir(t *testing.T) {
	t.Setenv(app.EnvDir, "")
	t.Setenv(app.EnvBoard, "")
	testutil.ConfigHome(t)
	repo := t.TempDir()
	t.Chdir(repo)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	fe, _ := runErr(t, "init", app.DirName)
	if fe == nil || exitOf(fe) != 2 || len(fe.Candidates) != 1 || fe.Candidates[0] != "furrow init" {
		t.Fatalf("`init .furrow` must be exit 2 with `furrow init` as the candidate: %#v", fe)
	}
	if _, serr := os.Stat(filepath.Join(repo, app.DirName)); serr == nil {
		t.Error("a refused init must create nothing")
	}

	other := filepath.Join(t.TempDir(), "other")
	fe, _ = runErr(t, "init", filepath.Join(other, app.DirName))
	if fe == nil || len(fe.Candidates) != 1 || fe.Candidates[0] != "furrow init "+other {
		t.Fatalf("an argument elsewhere names its holder: %#v", fe)
	}

	// The candidate, run, makes the board the next command opens.
	mustRun(t, "init")
	if _, serr := os.Stat(filepath.Join(cwd, app.DirName, "config.toml")); serr != nil {
		t.Errorf("`furrow init` must create ./.furrow: %v", serr)
	}
	mustRun(t, "add", "first")
}

// t-n2sj (E5): while a repo-local .furrow hides the central board configured
// for the cwd, every writing command says so on stderr — the hidden board's
// path and doctor's code — and no read does. The write itself is unchanged.
func TestWriterNotesTheHiddenBoard(t *testing.T) {
	t.Setenv(app.EnvDir, "")
	t.Setenv(app.EnvBoard, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	if _, err := initBoard(filepath.Join(scope, "projects")); err != nil {
		t.Fatal(err)
	}
	central := filepath.Join(scope, "projects", app.DirName)
	left := filepath.Join(scope, "left")
	if _, err := initBoard(left); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(central, "me/left", scope))
	t.Chdir(left)

	hidden := func(stderr string) bool {
		return strings.Contains(stderr, "hides the central board "+central) && strings.Contains(stderr, "scope-shadowed")
	}
	so, se := mustSplit(t, "add", "-r", "me/left", "lands in the local board")
	if !hidden(se) || strings.Count(se, "hides the central board") != 1 {
		t.Errorf("add must say once which board it hides, stderr:\n%s", se)
	}
	if strings.Contains(so, "hides") {
		t.Errorf("the note must not leak into stdout:\n%s", so)
	}
	id := strings.Fields(so)[1]
	for _, args := range [][]string{
		{"note", id, "a line"},
		{"move", id, "ready"},
		{"--json", "set", id, "--value", "3"},
		{"done", id},
	} {
		if _, se := mustSplit(t, args...); !hidden(se) {
			t.Errorf("%v must carry the note, stderr:\n%s", args, se)
		}
	}
	for _, args := range [][]string{{"ls", "--all"}, {"show", id}, {"next"}, {"board"}} {
		if _, se := mustSplit(t, args...); hidden(se) {
			t.Errorf("a read (%v) must not carry the note, stderr:\n%s", args, se)
		}
	}

	// The write went where discovery said, not to the hidden board.
	t.Setenv(app.EnvDir, central)
	if got := mustRun(t, "ls", "--all", "--all-repos"); strings.Contains(got, id) {
		t.Errorf("the hidden board must be untouched:\n%s", got)
	}

	// Named on purpose, the local board is not hiding anything.
	t.Setenv(app.EnvDir, filepath.Join(left, app.DirName))
	if _, se := mustSplit(t, "add", "-r", "me/left", "on purpose"); hidden(se) {
		t.Errorf("FURROW_DIR must silence the note, stderr:\n%s", se)
	}
}
