package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// A command can fail AFTER one of its writes landed. `apply` does it by
// contract: a bad directive beside a good one exits non-zero while the good
// one still applies. cobra skips the post-run hook on a failed RunE, so the
// write the failed command made was neither autocommitted nor journaled
// (t-xcty): on an autocommit board the annotated body stayed modified with no
// warning, and the next command's commit took the shard without it.
//
// footers builds the apply text: one directive that resolves, one that names
// no task.
func footers(id string) string {
	link := "https://example.com/board/blob/main/.furrow/bodies/"
	return "SetStatus-task: " + link + id + ".md done\nSetStatus-task: " + link + "t-zzzzz.md done\n"
}

func TestFailedCommandThatWroteIsAutoCommitted(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	id := addTask(t, "a task", "-r", "o/r")

	before := commitCount()
	fe, out := runErrIn(t, footers(id), "apply", "--on", "merge", "--ref", "o/r#1")
	if fe == nil {
		t.Fatalf("fixture: an apply with an unknown id beside a good one should exit non-zero:\n%s", out)
	}
	if got := commitCount(); got != before+1 {
		t.Errorf("the failed apply's own write should be one autocommit, commit count %d -> %d", before, got)
	}
	if s := strings.TrimSpace(gitAt("status", "--porcelain")); s != "" {
		t.Errorf("board must be clean after the apply (its annotation was left behind):\n%s", s)
	}
	if body := gitAt("show", "HEAD:"+app.DirName+"/bodies/"+id+".md"); !strings.Contains(body, "`o/r#1` merged") {
		t.Errorf("the commit should carry the annotation the apply wrote:\n%s", body)
	}
	if subj := strings.TrimSpace(gitAt("log", "-1", "--format=%s")); !strings.Contains(subj, "furrow apply") {
		t.Errorf("commit subject = %q, want it to name `furrow apply`", subj)
	}
}

// A failure that wrote nothing is a refusal, and a refusal settles nothing: it
// must not sweep whatever else is dirty in the board into a commit named
// after a command that changed nothing.
func TestRefusedCommandCommitsNothing(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	id := addTask(t, "a task", "-r", "o/r")

	// A shard someone else left modified (a co-located writer mid-way, a
	// restore): machine-written, so any flush would commit it.
	shard := filepath.Join(gitAt("rev-parse", "--show-toplevel"), app.DirName, "tasks", id+".json")
	shard = strings.ReplaceAll(shard, "\n", "")
	raw, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shard, []byte(strings.Replace(string(raw), `"a task"`, `"a task, edited"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	before := commitCount()
	if fe, out := runErr(t, "done", "t-zzzzz"); fe == nil {
		t.Fatalf("fixture: done on an unknown id should be refused:\n%s", out)
	}
	if got := commitCount(); got != before {
		t.Errorf("a refused command must not autocommit; commit count %d -> %d", before, got)
	}
	if s := gitAt("status", "--porcelain"); !strings.Contains(s, id+".json") {
		t.Errorf("the shard the refused command did not write should still be modified:\n%s", s)
	}
}

// Without autocommit the same write is journaled, so a plain `furrow sync`
// publishes the body the failed command wrote. Before, sync committed the
// shard and reported the body as pending.
func TestFailedCommandThatWroteIsJournaledForSync(t *testing.T) {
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

	id := addTask(t, "a task", "-r", "o/r")
	if _, code := run(t, "sync"); code != 0 {
		t.Fatalf("first sync exit %d", code)
	}

	if fe, out := runErrIn(t, footers(id), "apply", "--on", "merge", "--ref", "o/r#1"); fe == nil {
		t.Fatalf("fixture: the apply should exit non-zero:\n%s", out)
	}
	sout, code := run(t, "sync")
	if code != 0 {
		t.Fatalf("plain sync exit %d\n%s", code, sout)
	}
	if strings.Contains(sout, "pending_bodies") {
		t.Errorf("the body the failed apply wrote must not pend: %s", sout)
	}
	if body := gitAt(boardRoot, "show", "origin/main:"+app.DirName+"/bodies/"+id+".md"); !strings.Contains(body, "`o/r#1` merged") {
		t.Errorf("the remote body should carry the annotation:\n%s", body)
	}
}
