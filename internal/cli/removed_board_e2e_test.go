package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// The move from a repo-local board to a central one, with git doing the
// removing (t-29dn): `git rm -r .furrow` leaves the ignored .local/ in the
// clone that ran it, and so does the pull of that commit in every clone whose
// furrow wrote a body. Both used to go on as an empty board: `ls` printed no
// task at exit 0, with nothing on stderr, and the central board was hidden.
func TestRemovedBoardLeavesTheCentralOne(t *testing.T) {
	git := gittest.GitOrSkip(t)
	t.Setenv(app.EnvDir, "")
	t.Setenv(app.EnvBoard, "")
	gitAt := func(dir string, args ...string) string { return gittest.RunGit(t, git, dir, args...) }
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origin, scope := filepath.Join(root, "origin.git"), filepath.Join(root, "org")
	if err := os.Mkdir(scope, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(root, "init", "-q", "--bare", "-b", "main", origin)
	clone := func(name string) string {
		dir := filepath.Join(scope, name)
		gitAt(root, "clone", "-q", origin, dir)
		gitAt(dir, "config", "user.name", "t")
		gitAt(dir, "config", "user.email", "t@e")
		return dir
	}
	testutil.UserConfig(t, "")

	here := clone("here")
	if _, err := initBoard(here); err != nil {
		t.Fatal(err)
	}
	gitAt(here, "add", "-A")
	gitAt(here, "commit", "-q", "-m", "board")
	gitAt(here, "push", "-q", "-u", "origin", "main")
	other := clone("other")
	for _, dir := range []string{here, other} {
		t.Chdir(dir)
		addTask(t, "local task of "+filepath.Base(dir))
		mustRun(t, "sync")
	}

	if _, err := initBoard(filepath.Join(scope, "projects")); err != nil {
		t.Fatal(err)
	}
	central := filepath.Join(scope, "projects", app.DirName)
	testutil.UserConfig(t, testutil.BoardEntry(central, "me/moved", scope))
	gitAt(here, "pull", "-q", "--rebase")
	gitAt(here, "rm", "-r", "-q", app.DirName)
	gitAt(here, "commit", "-q", "-m", "move the tasks to the central board")
	gitAt(here, "push", "-q")
	gitAt(other, "pull", "-q", "--rebase")

	t.Chdir(filepath.Dir(central))
	id := addTask(t, "central task", "-r", "me/moved")
	for _, dir := range []string{here, other} {
		t.Chdir(dir)
		left, err := os.ReadDir(filepath.Join(dir, app.DirName))
		if err != nil || !slices.ContainsFunc(left, func(e os.DirEntry) bool { return e.Name() == ".local" }) || len(left) != 1 {
			t.Fatalf("%s: git must leave .local/ and nothing else, or this test proves nothing: %v, %v", dir, left, err)
		}
		var board struct{ Store, Source string }
		if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &board); err != nil {
			t.Fatal(err)
		}
		if board.Store != central || board.Source != app.SourceUserConfig {
			t.Errorf("%s: `board` must name the central board, got %+v", dir, board)
		}
		if got := mustRun(t, "ls"); !strings.Contains(got, id) {
			t.Errorf("%s: `ls` must print the central board's task %s, got:\n%s", dir, id, got)
		}
	}
}
