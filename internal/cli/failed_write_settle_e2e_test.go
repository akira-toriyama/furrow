package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// A refusal that wrote a body and put it back changed nothing either. `epic
// set --title … --successor … --splice` syncs the heading into the box's
// body, and a session-busy refusal of the splice undoes it. The body then
// holds what it held before the command — here an operator's uncommitted
// edit — and that edit is not the command's to commit or to journal.
//
// spliceFixture builds the boxes, runs settle (what clears the fixture's own
// writes off the books, so the test reads the refusal alone), then makes the
// operator's edit; refuseSplice runs the command and checks it was refused
// with the body put back.
func spliceFixture(t *testing.T, boardRoot string, settle func()) (box, guarded, body string) {
	t.Helper()
	box = addEpic(t, "box a", "-r", "o/r")
	next := addEpic(t, "box s", "-r", "o/r")
	guarded = addEpic(t, "box b", "-r", "o/glyph")
	mustRun(t, "epic", "set", box, "--successor", next)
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
	return box, guarded, body
}

func refuseSplice(t *testing.T, box, guarded, body string) {
	t.Helper()
	armGuard(t, 10*time.Second)
	fe, out := runErr(t, "epic", "set", box, "--title", "box a renamed", "--successor", guarded, "--splice")
	if fe == nil || fe.Kind != core.KindSessionBusy {
		t.Fatalf("fixture: the splice into a guarded repo should be session-busy, got %+v\n%s", fe, out)
	}
	if now, _ := os.ReadFile(body); !strings.Contains(string(now), "# box a\n") || !strings.Contains(string(now), "operator WIP") {
		t.Fatalf("fixture: the refusal should leave the body as the operator had it:\n%s", now)
	}
}

func TestRefusalThatPutItsBodyBackCommitsNothing(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	root := strings.TrimSpace(gitAt("rev-parse", "--show-toplevel"))
	box, guarded, body := spliceFixture(t, root, nil)

	before := commitCount()
	refuseSplice(t, box, guarded, body)
	if got := commitCount(); got != before {
		t.Errorf("a refusal must not autocommit; commit count %d -> %d:\n%s", before, got, gitAt("show", "--stat", "--format=%s", "HEAD"))
	}
	if show := gitAt("show", "HEAD:"+app.DirName+"/bodies/"+box+".md"); strings.Contains(show, "operator WIP") {
		t.Errorf("the operator's edit was committed by a refused command:\n%s", show)
	}
	if s := gitAt("status", "--porcelain"); !strings.Contains(s, " M "+app.DirName+"/bodies/"+box+".md") {
		t.Errorf("the operator's edit should still be uncommitted:\n%s", s)
	}
}

func TestRefusalThatPutItsBodyBackJournalsNothing(t *testing.T) {
	boardRoot, gitAt := sharedBoard(t)
	box, guarded, body := spliceFixture(t, boardRoot, func() {
		// The fixture's own `epic add` journaled the box's body; publish it,
		// so the journal is empty when the operator starts typing.
		if out, code := run(t, "sync"); code != 0 {
			t.Fatalf("fixture sync exit %d\n%s", code, out)
		}
	})
	refuseSplice(t, box, guarded, body)

	sout, code := run(t, "sync")
	if code != 0 {
		t.Fatalf("plain sync exit %d\n%s", code, sout)
	}
	if !strings.Contains(sout, "pending_bodies=1") {
		t.Errorf("the operator's edit should pend, not ride a refused command's journal entry: %s", sout)
	}
	if remote := gitAt("show", "origin/main:"+app.DirName+"/bodies/"+box+".md"); strings.Contains(remote, "operator WIP") {
		t.Errorf("the operator's edit was published by a refused command:\n%s", remote)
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
	if body := gitAt("show", "origin/main:"+app.DirName+"/bodies/"+id+".md"); !strings.Contains(body, "`o/r#1` merged") {
		t.Errorf("the remote body should carry the annotation:\n%s", body)
	}
}
