package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/dirlock"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// execBehindLock is execCLI for a command that meets a held lock. It runs in a
// synctest bubble, whose clock jumps ahead once every goroutine of the command
// waits for a timer, so the wait has its whole length and takes no time. That
// clock starts in the year 2000: the command must be one that is refused, since
// a write would stamp that date.
func execBehindLock(t *testing.T, stdin string, args ...string) (fe *core.Error, stdout, stderr string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { fe, stdout, stderr = execCLI(t, stdin, args...) })
	return fe, stdout, stderr
}

// holdBoard takes the board lock the way another furrow process would: through
// a second open of the store directory.
func holdBoard(t *testing.T) *dirlock.Lock {
	t.Helper()
	l, err := dirlock.Acquire(context.Background(), os.Getenv(app.EnvDir), 0)
	if err != nil {
		t.Fatalf("hold the board lock: %v", err)
	}
	t.Cleanup(l.Release)
	return l
}

// Every top-level command is a board-lock writer or is named here as one that
// must not take the lock. A new command fails this until it chooses: a writer
// left unlocked loses a concurrent write at exit 0 (t-fvk0), and a read that
// locks waits behind writers for nothing.
func TestEveryCommandIsClassifiedForTheBoardLock(t *testing.T) {
	lockFree := map[string]string{
		"ls": "read", "show": "read", "next": "read", "brief": "read", "revisit": "read",
		"search": "read", "stats": "read", "board": "read", "doctor": "read",
		"lint": "read", "schema": "read", "version": "read", "vocab": "read",
		"commands": "read (the README generator)",
		"help":     "prints a command's --help; there is no board to open",
		"init":     "creates the store; there is no board to lock yet",
		"sync":     "takes the lock itself and lets go before its push (app.Sync)",
	}
	root := newRootCmd()
	for _, c := range root.Commands() {
		name := c.Name()
		_, free := lockFree[name]
		locks := lockingCommand(c)
		switch {
		case locks && free:
			t.Errorf("%s takes the board lock and is listed lock-free", name)
		case !locks && !free:
			t.Errorf("%s is not classified for the board lock: add it to mutatingCommands (a writer) or to this test's lock-free list (a read)", name)
		}
	}
	for path := range lockFreeReads {
		c, _, err := root.Find(strings.Fields(path))
		if err != nil || strings.TrimPrefix(c.CommandPath(), root.Name()+" ") != path {
			t.Errorf("lockFreeReads names %q, which is not a command", path)
		}
	}
}

// Behind another holder every writing arm stops at board-busy with nothing
// written, and every read answers as if the lock were not there. The arms
// that read stdin take the lock late (openAppLockLater); they are here to
// prove they take it at all.
func TestWritersWaitForTheBoardLockAndReadersDoNot(t *testing.T) {
	initStore(t)
	dir := os.Getenv(app.EnvDir)
	id := addTask(t, "target", "--lane", "ready")
	other := addTask(t, "other", "--lane", "ready")
	aged := addTask(t, "to archive", "--lane", "done")
	mustRun(t, "archive", aged, "--yes")
	epic := addEpic(t, "epic")
	file := filepath.Join(t.TempDir(), "file.md")
	if err := os.WriteFile(file, []byte("## Backlog\n### imported\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var b strings.Builder
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if d != nil && d.Name() == ".local" {
				return filepath.SkipDir // the checkout's own: a refused writer keeps its stdin there
			}
			if err == nil && !d.IsDir() {
				data, _ := os.ReadFile(p)
				b.WriteString(p + "\n" + string(data) + "\n")
			}
			return nil
		})
		return b.String()
	}
	before := snapshot()

	holdBoard(t)

	writers := []struct {
		stdin string
		args  []string
	}{
		{"", []string{"add", "x"}},
		{`{"title":"a"}` + "\n", []string{"add", "--batch", "-"}},
		{"body\n", []string{"add", "x", "--body", "-"}},
		{"", []string{"note", id, "text"}},
		{"text\n", []string{"note", id, "-"}},
		{"", []string{"done", id}},
		{"closing\n", []string{"done", id, "--note", "-"}},
		{"", []string{"move", id, "backlog"}},
		{"", []string{"set", id, "--value", "3"}},
		{"", []string{"check", id, "--add", "item"}},
		{"", []string{"set", id, "--add-dep", other}},
		{"", []string{"attach", id, file}},
		{"", []string{"edit", id}},
		{"", []string{"edit", id, "--body", "replaced"}},
		{"replaced\n", []string{"edit", id, "--body", "-"}},
		{`{"old":"replaced","new":"replaced again"}` + "\n", []string{"edit", id, "--replace", "-"}},
		{"", []string{"epic", "add", "another epic"}},
		{"body\n", []string{"epic", "add", "another epic", "--body", "-"}},
		{"", []string{"epic", "set", epic, "--goal", "g"}},
		{"", []string{"epic", "done", epic}},
		{"", []string{"epic", "rm", epic, "--yes"}},
		{"", []string{"rm", id, "--yes"}},
		{"", []string{"archive", "--yes"}},
		{"", []string{"unarchive", aged}},
		{"", []string{"tidy", "--yes"}},
		{"", []string{"upgrade", "--yes"}},
		{"SetLane-task: " + id + " done\n", []string{"apply", "--on", "merge"}},
		{"", []string{"config", "set", "ids.width", "6"}},
	}
	for _, w := range writers {
		fe, stdout, _ := execBehindLock(t, w.stdin, w.args...)
		if fe == nil || fe.Kind != core.KindBoardBusy || !fe.Retryable || fe.Code != core.CodeInternal {
			t.Errorf("%v behind a held lock = %+v (stdout %q), want retryable board-busy (exit 3)", w.args, fe, stdout)
		}
	}
	if after := snapshot(); after != before {
		t.Errorf("a refused writer changed the board")
	}

	readers := [][]string{
		{"ls"}, {"show", id}, {"next"}, {"brief"}, {"revisit"}, {"search", "target"}, {"stats"},
		{"board"}, {"lint"}, {"epic", "ls"}, {"epic", "show", epic}, {"epic", "search", "epic"},
		{"vocab", "error-kinds"}, {"schema", "task"}, {"version"},
	}
	for _, args := range readers {
		// Only the lock is under test: `lint` is free to find this fixture's
		// own errors.
		if fe, _, stderr := execCLI(t, "", args...); fe != nil && (fe.Kind == core.KindBoardBusy || args[0] != "lint") {
			t.Errorf("%v behind a held lock = %+v (%s); a read takes no lock", args, fe, stderr)
		}
	}
}

// lockProbeReader is a stdin whose reads check that the board lock is FREE:
// a writer must not hold it while it waits on its input.
type lockProbeReader struct {
	t    *testing.T
	dir  string
	src  io.Reader
	read int
}

func (r *lockProbeReader) Read(p []byte) (int, error) {
	r.read++
	l, err := dirlock.Acquire(context.Background(), r.dir, 0)
	if err != nil {
		r.t.Errorf("the board lock is held while the command reads stdin: %v", err)
	} else {
		l.Release()
	}
	return r.src.Read(p)
}

// A slow stdin (`make test | furrow note <id> -`, NDJSON typed into `add
// --batch -`) must not make every other writer wait: each stdin arm reads its
// input to the end BEFORE it takes the lock — and still writes.
func TestStdinIsReadBeforeTheBoardLockIsTaken(t *testing.T) {
	initStore(t)
	dir := os.Getenv(app.EnvDir)
	id := addTask(t, "target", "--lane", "ready")
	cases := []struct {
		stdin string
		args  []string
	}{
		{"NOTE-STDIN\n", []string{"note", id, "-"}},
		{`{"title":"batched"}` + "\n", []string{"add", "--batch", "-"}},
		{"a body\n", []string{"add", "with body", "--body", "-"}},
		{"an epic body\n", []string{"epic", "add", "epic", "--body", "-"}},
		{"replaced\n", []string{"edit", id, "--body", "-"}},
		{`{"old":"replaced","new":"replaced again"}` + "\n", []string{"edit", id, "--replace", "-"}},
		{"SetLane-task: " + id + " done\n", []string{"apply", "--on", "open"}},
		{"closing word\n", []string{"done", id, "--note", "-"}},
	}
	for _, c := range cases {
		probe := &lockProbeReader{t: t, dir: dir, src: strings.NewReader(c.stdin)}
		var outBuf, errBuf bytes.Buffer
		prevOut, prevErr := out, errOut
		out, errOut = &outBuf, &errBuf
		root := newRootCmd()
		root.SetArgs(c.args)
		root.SetOut(&outBuf)
		root.SetErr(&errBuf)
		root.SetIn(probe)
		err := root.Execute()
		releaseBoardLock()
		out, errOut = prevOut, prevErr
		if err != nil {
			t.Errorf("%v: %v\n%s", c.args, err, errBuf.String())
		}
		if probe.read == 0 {
			t.Errorf("%v never read stdin: the case proves nothing", c.args)
		}
	}
	// The lock was released with each command: the next process gets it.
	l, err := dirlock.Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatalf("a finished command left the board locked: %v", err)
	}
	l.Release()
}

// `edit` hands the body's path to an editor (or prints it): furrow's part is
// over once the path is resolved, so the lock is gone before the command
// returns — an editor session must never hold every other writer up.
func TestEditReleasesTheBoardLockBeforeTheEditor(t *testing.T) {
	initStore(t)
	dir := os.Getenv(app.EnvDir)
	id := addTask(t, "target")
	var outBuf, errBuf bytes.Buffer
	prevOut, prevErr := out, errOut
	out, errOut = &outBuf, &errBuf
	defer func() { out, errOut = prevOut, prevErr }()
	root := newRootCmd()
	root.SetArgs([]string{"edit", id}) // no TTY under test: prints the path
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	// No releaseBoardLock here: the command itself must have let go.
	l, err := dirlock.Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatalf("edit still holds the board lock after resolving the path: %v", err)
	}
	l.Release()
	releaseBoardLock()
}

// A command refused at the lock has already read its stdin, which "re-run it"
// cannot bring back. The line in candidates is all a caller needs: a shell runs
// it as it stands, and the same arguments get the same bytes, on every arm that
// reads stdin.
func TestARefusedWriterKeepsItsStdin(t *testing.T) {
	initStore(t)
	dir := os.Getenv(app.EnvDir)
	t.Setenv(app.EnvAs, "me")
	id := addTask(t, "target", "--lane", "ready")
	ref := addTask(t, "referenced", "--lane", "ready")
	epic := addEpic(t, "epic")

	const text = "it's `$HOME`\n\n  \"two\" lines, no newline at the end"
	cases := []struct {
		stdin string
		args  []string
	}{
		{text, []string{"note", id, "-"}},
		{text, []string{"note", id, "--file", "-"}},
		{text, []string{"add", "it's a $title", "--body", "-"}},
		{text, []string{"add", "x", "--body-file", "-"}},
		{`{"title":"a","body":"b"}`, []string{"add", "--batch", "-"}},
		{text, []string{"edit", id, "--body", "-"}},
		{text, []string{"edit", id, "--body-file", "-"}},
		{text, []string{"set", id, "--lane", "backlog", "--note", "-"}},
		{text, []string{"move", id, "ready", "--note", "-"}},
		{text, []string{"done", id, "--note", "-"}},
		{"SetLane-task: " + ref + " done", []string{"apply", "--on", "merge"}},
		{text, []string{"epic", "add", "another", "--body", "-"}},
		{text, []string{"epic", "done", epic, "--note", "-"}},
	}
	for _, c := range cases {
		held := holdBoard(t)
		fe, _, _ := execBehindLock(t, c.stdin, c.args...)
		held.Release()
		if fe == nil || fe.Kind != core.KindBoardBusy || len(fe.Candidates) != 1 || !strings.Contains(fe.Msg, fe.Candidates[0]) {
			t.Errorf("%v behind a held lock = %+v, want board-busy with the re-run in the message and in candidates", c.args, fe)
			continue
		}
		// The shell reads the line; the function shows what furrow would get.
		show := `unset FURROW_DIR FURROW_AS; furrow() { printf '%s\0' "$FURROW_DIR" "$FURROW_AS" "$@"; cat; }` + "\n" + fe.Candidates[0]
		got, err := exec.Command("sh", "-c", show).Output()
		if err != nil {
			t.Errorf("%v: sh cannot run %q: %v", c.args, fe.Candidates[0], err)
			continue
		}
		want := strings.Join(append([]string{dir, "me"}, c.args...), "\x00") + "\x00" + c.stdin
		if string(got) != want {
			t.Errorf("%v: the re-run gets\n%q, want\n%q", c.args, got, want)
			continue
		}
		if fe, _, _ := execCLI(t, c.stdin, c.args...); fe != nil {
			t.Errorf("%v on the free board = %+v; the case proves nothing", c.args, fe)
		}
	}
}

// The re-run line runs the same from any directory (t-q5jt): a relative
// FURROW_DIR stayed relative, and a board the cwd found put no board in the
// line, so pasted elsewhere it named no board, or another one. It changes to
// the directory the run started in, where the cwd finds the same board with
// the same scope, and carries FURROW_DIR absolute.
func TestARefusedWritersReRunRunsFromAnyDirectory(t *testing.T) {
	t.Setenv(app.EnvBoard, "")
	testutil.ConfigHome(t)
	repo := t.TempDir()
	if _, err := initBoard(repo); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(repo, app.DirName)
	t.Setenv(app.EnvDir, store)
	id := addTask(t, "target", "--lane", "ready")
	t.Chdir(repo)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ env, wantDir string }{
		{app.DirName, filepath.Join(cwd, app.DirName)}, // relative: made absolute
		{"", ""}, // found from the cwd: found there again
	} {
		t.Setenv(app.EnvDir, store) // holdBoard reads it
		held := holdBoard(t)
		t.Setenv(app.EnvDir, c.env)
		fe, _, _ := execBehindLock(t, "text", "note", id, "-")
		held.Release()
		if fe == nil || fe.Kind != core.KindBoardBusy || len(fe.Candidates) != 1 {
			t.Errorf("FURROW_DIR=%q: behind a held lock = %+v, want board-busy with the re-run", c.env, fe)
			continue
		}
		// Pasted from another directory, the line reaches furrow from the
		// directory the run started in, with the board's place in FURROW_DIR.
		show := `cd / && unset FURROW_DIR; furrow() { printf '%s\0' "$PWD" "$FURROW_DIR" "$@"; cat; }` + "\n" + fe.Candidates[0]
		got, err := exec.Command("sh", "-c", show).Output()
		if err != nil {
			t.Errorf("FURROW_DIR=%q: sh cannot run %q: %v", c.env, fe.Candidates[0], err)
			continue
		}
		if want := strings.Join([]string{cwd, c.wantDir, "note", id, "-"}, "\x00") + "\x00text"; string(got) != want {
			t.Errorf("FURROW_DIR=%q: the re-run %q gets\n%q, want\n%q", c.env, fe.Candidates[0], got, want)
		}
	}
}

// The envelope an agent branches on: kind board-busy, retryable, exit 3.
func TestBoardBusyEnvelope(t *testing.T) {
	initStore(t)
	id := addTask(t, "target")
	holdBoard(t)
	fe, _, _ := execBehindLock(t, "", "note", id, "text")
	if fe == nil {
		t.Fatal("want board-busy")
	}
	var buf bytes.Buffer
	prev := errOut
	errOut = &buf
	renderError(fe)
	errOut = prev
	var env struct {
		Error struct {
			Kind      string `json:"kind"`
			Retryable bool   `json:"retryable"`
			Exit      int    `json:"exit"`
		} `json:"error"`
	}
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("envelope: %v\n%s", err, buf.String())
	}
	if env.Error.Kind != "board-busy" || !env.Error.Retryable || env.Error.Exit != 3 {
		t.Errorf("envelope = %s, want kind board-busy, retryable true, exit 3", buf.String())
	}
}

// A command that read stdin and is refused at the lock for another reason than
// the wait (here: the stash holds what a sync could not put back) names the
// file that keeps its stdin once, in the re-run that reads it. The refusal used
// to name it a second time, telling the caller to pass it to "the corrected
// command" as well (t-7hj5).
func TestARefusalAtTheLockNamesTheKeptStdinOnce(t *testing.T) {
	clone := initGitBoard(t)
	git := gittest.GitOrSkip(t)
	id := addTask(t, "target", "--lane", "ready")
	if err := os.WriteFile(filepath.Join(clone, "notes.md"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "add", "notes.md")
	entry := strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create"))
	gittest.RunGit(t, git, clone, "stash", "store", "-m", "autostash", entry)
	local := filepath.Join(os.Getenv(app.EnvDir), ".local")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "stranded-stash"), []byte("furrow stranded stash v1\n"+entry+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fe, _, _ := execCLI(t, "a note\n", "note", id, "-")
	if fe == nil || fe.Kind != core.KindSyncStashStranded || len(fe.Candidates) != 1 {
		t.Fatalf("note = %+v; want sync-stash-stranded with the re-run in candidates", fe)
	}
	kept := keptStdin(t)
	if len(kept) != 1 {
		t.Fatalf("kept %v; want one file", kept)
	}
	if n := strings.Count(fe.Msg, filepath.Base(kept[0])); n != 1 || strings.Contains(fe.Msg, "corrected command") {
		t.Errorf("the message names the kept file %d times:\n%s", n, fe.Msg)
	}
}
