package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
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
	return "SetLane-task: " + link + id + ".md done\nSetLane-task: " + link + "t-zzzzz.md done\n"
}

func TestFailedCommandThatWroteIsAutoCommitted(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	id := addTask(t, "a task", "-r", "o/r")

	before := commitCount()
	fe, out := runErrIn(t, footers(id), "apply", "--on", "merge", "--source", "o/r#1")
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

// A failure that changed no body settles nothing: it must not sweep whatever
// else is dirty in the board into a commit named after a command that
// changed nothing.
//
// bite-exempt: pins unchanged behaviour beside the fix. A refusal never
// reached the flush before the failure path could.
func TestRefusedCommandCommitsNothing(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	id := addTask(t, "a task", "-r", "o/r")

	// A shard someone else left modified (a co-located writer mid-way, a
	// restore): machine-written, so any flush would commit it.
	root := strings.TrimSpace(gitAt("rev-parse", "--show-toplevel"))
	shard := filepath.Join(root, app.DirName, "tasks", id+".json")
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

// A failure that wrote a body and put it back changed nothing either. `epic
// set --title …` syncs the heading into the epic's body and then saves the
// epic; when that save fails, the old body is put back. The body then holds
// what it held before the command — here an operator's uncommitted edit —
// and that edit is not the command's to commit or to journal.
//
// renameFixture builds the epic, runs settle (what clears the fixture's own
// writes off the books, so the test reads the failure alone), then makes the
// operator's edit; failRename makes epics/ read-only for the one command,
// runs it and checks it failed with the body put back.
func renameFixture(t *testing.T, boardRoot string, settle func()) (box, body string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory, so the epic save cannot be made to fail")
	}
	box = addEpic(t, "epic a", "-r", "o/r")
	if settle != nil {
		settle()
	}

	body = filepath.Join(boardRoot, app.DirName, "bodies", box+".md")
	raw, err := os.ReadFile(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(body, append(raw, []byte("\noperator WIP, not ready to publish\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	return box, body
}

func failRename(t *testing.T, boardRoot, box, body string) {
	t.Helper()
	epics := filepath.Join(boardRoot, app.DirName, "epics")
	if err := os.Chmod(epics, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(epics, 0o755) })
	fe, out := runErr(t, "epic", "set", box, "--title", "epic a renamed")
	if err := os.Chmod(epics, 0o755); err != nil {
		t.Fatal(err)
	}
	if fe == nil || fe.Code != core.CodeInternal {
		t.Fatalf("fixture: the epic save into a read-only epics/ should fail (exit 3), got %+v\n%s", fe, out)
	}
	if now, _ := os.ReadFile(body); !strings.Contains(string(now), "# epic a\n") || !strings.Contains(string(now), "operator WIP") {
		t.Fatalf("fixture: the failure should leave the body as the operator had it:\n%s", now)
	}
}

func TestFailureThatPutItsBodyBackCommitsNothing(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	root := strings.TrimSpace(gitAt("rev-parse", "--show-toplevel"))
	box, body := renameFixture(t, root, nil)

	before := commitCount()
	failRename(t, root, box, body)
	if got := commitCount(); got != before {
		t.Errorf("a failure that changed nothing must not autocommit; commit count %d -> %d:\n%s", before, got, gitAt("show", "--stat", "--format=%s", "HEAD"))
	}
	if show := gitAt("show", "HEAD:"+app.DirName+"/bodies/"+box+".md"); strings.Contains(show, "operator WIP") {
		t.Errorf("the operator's edit was committed by a failed command:\n%s", show)
	}
	if s := gitAt("status", "--porcelain"); !strings.Contains(s, " M "+app.DirName+"/bodies/"+box+".md") {
		t.Errorf("the operator's edit should still be uncommitted:\n%s", s)
	}
}

func TestFailureThatPutItsBodyBackJournalsNothing(t *testing.T) {
	boardRoot, gitAt := sharedBoard(t)
	box, body := renameFixture(t, boardRoot, func() {
		// The fixture's own `epic add` journaled the epic's body; publish it,
		// so the journal is empty when the operator starts typing.
		if out, code := run(t, "sync"); code != 0 {
			t.Fatalf("fixture sync exit %d\n%s", code, out)
		}
	})
	failRename(t, boardRoot, box, body)

	sout, code := run(t, "sync")
	if code != 0 {
		t.Fatalf("plain sync exit %d\n%s", code, sout)
	}
	if !strings.Contains(sout, "pending_bodies=1") {
		t.Errorf("the operator's edit should pend, not ride a failed command's journal entry: %s", sout)
	}
	if remote := gitAt("show", "origin/main:"+app.DirName+"/bodies/"+box+".md"); strings.Contains(remote, "operator WIP") {
		t.Errorf("the operator's edit was published by a failed command:\n%s", remote)
	}
}

// sharedBoard is a board cloned from a bare origin with autocommit off, cwd
// and FURROW_DIR on it: the layout where the journal, not a commit, is what a
// command owes the bodies it wrote.
func sharedBoard(t *testing.T) (boardRoot string, gitAt func(args ...string) string) {
	t.Helper()
	git := gittest.GitOrSkip(t)
	t.Setenv(app.EnvBoard, "")

	origin := t.TempDir()
	at := func(dir string, args ...string) string { return gittest.RunGit(t, git, dir, args...) }
	at(origin, "init", "-q", "--bare", "-b", "main")

	boardRoot = filepath.Join(t.TempDir(), "central")
	at(filepath.Dir(boardRoot), "clone", "-q", origin, boardRoot)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		at(boardRoot, "config", kv[0], kv[1])
	}
	if _, err := app.Init(boardRoot); err != nil {
		t.Fatal(err)
	}
	at(boardRoot, "add", "-A")
	at(boardRoot, "commit", "-q", "-m", "board")
	at(boardRoot, "push", "-q", "-u", "origin", "main")

	t.Setenv(app.EnvDir, filepath.Join(boardRoot, app.DirName))
	t.Chdir(boardRoot)
	return boardRoot, func(args ...string) string { return at(boardRoot, args...) }
}

// Without autocommit the same write is journaled, so a plain `furrow sync`
// publishes the body the failed command wrote. Before, sync committed the
// shard and reported the body as pending.
func TestFailedCommandThatWroteIsJournaledForSync(t *testing.T) {
	_, gitAt := sharedBoard(t)

	id := addTask(t, "a task", "-r", "o/r")
	if _, code := run(t, "sync"); code != 0 {
		t.Fatalf("first sync exit %d", code)
	}

	if fe, out := runErrIn(t, footers(id), "apply", "--on", "merge", "--source", "o/r#1"); fe == nil {
		t.Fatalf("fixture: the apply should exit non-zero:\n%s", out)
	}
	sout, code := run(t, "sync")
	if code != 0 {
		t.Fatalf("plain sync exit %d\n%s", code, sout)
	}
	if strings.Contains(sout, "pending_bodies") {
		t.Errorf("the body the failed apply wrote must not pend: %s", sout)
	}
	if body := gitAt("show", "origin/main:"+app.DirName+"/bodies/"+id+".md"); !strings.Contains(body, "`o/r#1` merged") {
		t.Errorf("the remote body should carry the annotation:\n%s", body)
	}
}
