package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// TestGlobalBoardOutsideGitDoesNotWarn drives real commands from a directory
// that is under a central board's scope but is not inside any git repo. The
// board activates, and a command that makes no task says nothing of the missing
// repo scope: an agent-team lead works there, and it was said on every read.
func TestGlobalBoardOutsideGitDoesNotWarn(t *testing.T) {
	t.Setenv(app.EnvBoard, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	central := filepath.Join(scope, "projects")
	if _, err := initBoard(central); err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(central, app.DirName)

	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))

	// Seed one task on the board (FURROW_DIR opens it directly), then clear it.
	t.Setenv(app.EnvDir, board)
	a, err := app.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := a.Add("seed task", app.AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(app.EnvDir, "")

	plain := filepath.Join(scope, "plain") // under scope, but not a git repo
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(plain)

	so, se := mustSplit(t, "ls")
	if !strings.Contains(so, "seed task") {
		t.Errorf("board task missing from stdout:\n%s", so)
	}
	if se != "" {
		t.Errorf("ls outside every git repo has nothing to say on stderr:\n%s", se)
	}
	for _, args := range [][]string{{"show", seed.ID}, {"board"}, {"note", seed.ID, "a line"}, {"move", seed.ID, "ready"}, {"done", seed.ID}} {
		if _, se := mustSplit(t, args...); strings.Contains(se, "warning") || strings.Contains(se, "draft") {
			t.Errorf("%v makes no task, so it must not speak of drafts:\n%s", args, se)
		}
	}
}
