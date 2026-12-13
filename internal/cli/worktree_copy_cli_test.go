package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
	"github.com/akira-toriyama/furrow/v10/internal/testutil"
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
	if _, err := app.Init(main); err != nil {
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
		{"set", id, "-s", "done"},
		{"check", id, "--add", "item"},
		{"add", "new here", "--draft"},
		{"note", id, "prose"},
		{"sync"},
		{"config", "set", "lanes.default", "backlog"},
	} {
		fe, _ := runErr(t, argv...)
		if fe == nil || fe.Kind != core.KindWorktreeCopy || exitOf(fe) != 2 {
			t.Errorf("%v: err = %+v, want kind %s at exit 2", argv, fe, core.KindWorktreeCopy)
			continue
		}
		if len(fe.Candidates) != 1 || !strings.HasSuffix(fe.Candidates[0], filepath.Join("projects", app.DirName)) {
			t.Errorf("%v: candidates = %v, want the board", argv, fe.Candidates)
		}
	}
	if out := gittest.RunGit(t, git, wt, "status", "--porcelain"); out != "" {
		t.Errorf("the refused writes left the copy dirty:\n%s", out)
	}

	t.Setenv(app.EnvDir, board)
	if _, se := mustSplit(t, "set", id, "-s", "done"); strings.Contains(se, "worktree") {
		t.Errorf("FURROW_DIR at the board must write it without the warning, stderr:\n%s", se)
	}
	if out := gittest.RunGit(t, git, filepath.Dir(board), "status", "--porcelain"); !strings.Contains(out, id) {
		t.Errorf("the write must land on the board, git status there:\n%s", out)
	}
}
