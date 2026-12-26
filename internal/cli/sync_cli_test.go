package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// `furrow sync` outside a git repo: validation exit (2), and the progress
// object still lands on stdout — the "emitted on success AND failure" half of
// the contract that a plain error path would silently drop.
func TestSyncOutsideGitPrintsProgressAndExits2(t *testing.T) {
	initStore(t) // t.TempDir board — not a git repo

	out, code := run(t, "--json", "sync")
	if code != int(core.CodeValidation) {
		t.Errorf("exit = %d, want %d", code, core.CodeValidation)
	}
	for _, key := range []string{`"committed": false`, `"pulled": false`, `"pushed": false`, `"conflict": false`} {
		if !strings.Contains(out, key) {
			t.Errorf("progress object missing %s on failure:\n%s", key, out)
		}
	}

	hout, hcode := run(t, "sync")
	if hcode != int(core.CodeValidation) {
		t.Errorf("human exit = %d, want %d", hcode, core.CodeValidation)
	}
	if !strings.Contains(hout, "sync: committed=false") {
		t.Errorf("human summary missing:\n%s", hout)
	}
}

// brief's `epics:` line: the non-zero keys in the summary's key order, and
// nothing when no epic signal fired.
func TestEpicCountsLineRendering(t *testing.T) {
	got := epicCountsLine(app.RevisitSummary{Stale: []string{"t-1"}, EpicStuck: []string{"e-1", "e-2"}, EpicAllDone: []string{"e-3"}})
	if want := "epics: 1 epic-all-done, 2 epic-stuck"; got != want {
		t.Errorf("epicCountsLine = %q, want %q", got, want)
	}
	if got := epicCountsLine(app.RevisitSummary{EpicDepDone: []string{"e-9"}}); got != "epics: 1 epic-dep-done" {
		t.Errorf("epic-dep-done alone = %q", got)
	}
	if got := epicCountsLine(app.RevisitSummary{Stale: []string{"t-1"}, StaleWaiting: 5}); got != "" {
		t.Errorf("no epic signal = %q, want \"\"", got)
	}
}

// TestSyncScope is a direct unit test for the JSON summary's scope — a bare
// *app.App reading only DefaultRepo/AutoFilter is enough, no store needed.
func TestSyncScope(t *testing.T) {
	a := &app.App{DefaultRepo: "akira-toriyama/furrow", AutoFilter: true}
	if got := syncScope(a).ScopeRepo; got != "akira-toriyama/furrow" {
		t.Errorf("syncScope(a).ScopeRepo = %q, want %q", got, "akira-toriyama/furrow")
	}

	off := &app.App{DefaultRepo: "akira-toriyama/furrow", AutoFilter: false}
	if got := syncScope(off).ScopeRepo; got != "" {
		t.Errorf("syncScope(off).ScopeRepo = %q, want empty", got)
	}

	noRepo := &app.App{DefaultRepo: "", AutoFilter: true}
	if got := syncScope(noRepo).ScopeRepo; got != "" {
		t.Errorf("syncScope(noRepo).ScopeRepo = %q, want empty", got)
	}
}

func TestSyncOutputJSONShape(t *testing.T) {
	prog := &app.SyncProgress{Pulled: true, Pushed: true}
	// With a summary: revisit object carries the ids.
	withSum := mustJSON(syncOutput{prog, &app.RevisitSummary{Stale: []string{"t-0046"}}, nil})
	for _, want := range []string{`"pulled": true`, `"revisit"`, `"stale"`, `"t-0046"`} {
		if !strings.Contains(string(withSum), want) {
			t.Errorf("json missing %s:\n%s", want, withSum)
		}
	}
	// Only the signals that fired: brief prints every list, sync does not.
	if strings.Contains(string(withSum), "epic-") {
		t.Errorf("sync must leave out the lists that hold nothing:\n%s", withSum)
	}
	// Without a summary: no revisit key at all (omitempty via nil pointer).
	noSum := mustJSON(syncOutput{prog, nil, nil})
	if strings.Contains(string(noSum), "revisit") {
		t.Errorf("empty summary must omit revisit key:\n%s", noSum)
	}
	// A clean board omits the lint key the same way; errors surface it.
	if strings.Contains(string(noSum), "lint") {
		t.Errorf("clean board must omit lint key:\n%s", noSum)
	}
	withLint := mustJSON(syncOutput{prog, nil, &app.LintErrorSummary{Errors: 2, Codes: map[string]int{"epic-required": 2}}})
	for _, want := range []string{`"lint"`, `"errors": 2`, `"epic-required": 2`} {
		if !strings.Contains(string(withLint), want) {
			t.Errorf("json missing %s:\n%s", want, withLint)
		}
	}
}

// initGitBoard sets up a bare origin + one clone with an initialized board,
// points FURROW_DIR at the clone's .furrow, and returns the clone path. Skips
// when git is unavailable. sync can push/pull against origin for real.
func initGitBoard(t *testing.T) string {
	t.Helper()
	git := gittest.GitOrSkip(t)
	gitT := func(dir string, args ...string) { gittest.RunGit(t, git, dir, args...) }
	origin := t.TempDir()
	gitT(origin, "init", "-q", "--bare", "-b", "main")
	clone := filepath.Join(t.TempDir(), "clone")
	gitT(filepath.Dir(clone), "clone", "-q", origin, clone)
	gitT(clone, "config", "user.name", "t")
	gitT(clone, "config", "user.email", "t@e")
	if _, err := app.Init(clone); err != nil {
		t.Fatal(err)
	}
	gitT(clone, "add", "-A")
	gitT(clone, "commit", "-q", "-m", "board")
	gitT(clone, "push", "-q", "-u", "origin", "main")
	t.Setenv(app.EnvDir, filepath.Join(clone, app.DirName))
	return clone
}

// dep-done is no nudge: it holds until the task closes, so sync says nothing
// about it — not on a human line, and not in the JSON summary. `furrow
// revisit` still lists the task.
func TestSyncLeavesDepDoneToRevisit(t *testing.T) {
	initGitBoard(t)

	// A done dependency and a ready task depending on it -> one dep-done.
	dep := addTask(t, "dep")
	if _, code := run(t, "done", dep); code != 0 {
		t.Fatalf("done exit %d", code)
	}
	user := addTask(t, "needs dep", "--dep", dep)

	hout, hcode := run(t, "sync")
	if hcode != 0 {
		t.Fatalf("sync exit %d:\n%s", hcode, hout)
	}
	if strings.Contains(hout, "revisit:") || strings.Contains(hout, "dep-done") {
		t.Errorf("human sync must print no revisit line for dep-done alone:\n%s", hout)
	}

	jout, jcode := run(t, "--json", "sync")
	if jcode != 0 {
		t.Fatalf("json sync exit %d:\n%s", jcode, jout)
	}
	var got syncOutput
	if err := json.Unmarshal([]byte(jout), &got); err != nil {
		t.Fatalf("parse sync --json: %v\n%s", err, jout)
	}
	if got.Revisit != nil || strings.Contains(jout, "dep-done") {
		t.Errorf("sync --json must carry no summary for dep-done alone:\n%s", jout)
	}
	if rout, _ := run(t, "--json", "revisit"); !strings.Contains(rout, user) || !strings.Contains(rout, `"dep-done"`) {
		t.Errorf("revisit must still list %s under dep-done:\n%s", user, rout)
	}
}

// t-7kvj end to end: a board whose only gate is a client-side pre-push hook.
// When the hook blocks, sync used to say pushed=false and the envelope said
// "failed to push some refs" — the hook's own lines (which lint code fired,
// the --no-verify escape) died inside the git wrapper's buffer. They must now
// reach the operator verbatim on stderr, and machine callers via the
// envelope's details.stderr.
func TestSyncRelaysPushHookStderr(t *testing.T) {
	git := gittest.GitOrSkip(t)
	t.Setenv(app.EnvBoard, "")

	origin := t.TempDir()
	gitAt := func(dir string, args ...string) { gittest.RunGit(t, git, dir, args...) }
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

	hook := filepath.Join(boardRoot, ".git", "hooks", "pre-push")
	script := "#!/bin/sh\n" +
		"echo 'error  epic-required: the new task is filed under no epic' >&2\n" +
		"echo 'escape hatch: git push --no-verify' >&2\n" +
		"exit 1\n"
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	addTask(t, "blocked by the gate") // something to commit and push

	fe, _, relay := execCLI(t, "", "sync")
	if fe == nil || fe.Kind != core.KindGitFailed {
		t.Fatalf("sync = %+v, want kind git-failed", fe)
	}
	m, ok := fe.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %#v, want a map carrying stderr", fe.Details)
	}
	if s, _ := m["stderr"].(string); !strings.Contains(s, "epic-required") {
		t.Errorf("details.stderr %q should carry the hook's block reason", s)
	}

	if !strings.Contains(relay, "note: git push said:") {
		t.Errorf("stderr should introduce the relay, got:\n%s", relay)
	}
	for _, want := range []string{"epic-required", "--no-verify"} {
		if !strings.Contains(relay, want) {
			t.Errorf("stderr relay should carry %q, got:\n%s", want, relay)
		}
	}
}

// A plain sync prints its result line and nothing else on a board that has a
// stale task and an epic with a signal — the board nearly every sync of a
// central board meets. The counts were two more lines after the result line
// (`revisit:`, `epics:`), so callers cut the output, and a `| tail -1` cut the
// result line away (t-nn7f). `furrow revisit`, `revisit --epics` and `brief`
// read the counts; `sync --json` keeps them under `revisit`.
func TestSyncPrintsTheResultLineAloneOnABoardWithSignals(t *testing.T) {
	initGitBoard(t)
	fdir := os.Getenv(app.EnvDir)
	cfg, _, err := config.Load(filepath.Join(fdir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st := fsstore.New(fdir, cfg.Lanes, cfg.IDPrefix, cfg.EpicIDPrefix, cfg.IDWidth)
	aged := app.NewWithStore(st, cfg, pastClock{t: time.Now().AddDate(0, 0, -60)})
	v, e := 3, 2
	old, err := aged.Add("left alone", app.AddOpts{Lane: "ready", Value: &v, Effort: &e, Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	ep := addEpic(t, "Alpha")
	did := addTask(t, "x", "-e", ep, "-r", "o/r", "--lane", "ready")
	mustRun(t, "epic", "move", ep, "active")
	mustRun(t, "done", did)

	// The sync that publishes the activation says so after the result line, as
	// before; a sync with a write of its own and one with nothing to send print
	// the result line alone.
	for i, want := range []int{2, 1, 1} {
		if i == 1 {
			addTask(t, "one more write")
		}
		stdout, stderr := mustSplit(t, "sync")
		lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
		if len(lines) != want || !strings.HasPrefix(lines[0], "sync: committed=") ||
			(want == 2 && !strings.HasPrefix(lines[1], "epic: activated "+ep)) {
			t.Errorf("sync %d: want the result line (and the activation on the first), got:\n%s", i+1, stdout)
		}
		for _, gone := range []string{"revisit:", "epics:"} {
			if strings.Contains(stdout+stderr, gone) {
				t.Errorf("sync %d: %q must be printed nowhere:\n%s%s", i+1, gone, stdout, stderr)
			}
		}
	}

	// The board does carry both signals: the JSON still counts them.
	jout := mustRun(t, "--json", "sync")
	var got syncOutput
	if err := json.Unmarshal([]byte(jout), &got); err != nil {
		t.Fatalf("parse sync --json: %v\n%s", err, jout)
	}
	if got.Revisit == nil || !slices.Contains(got.Revisit.Stale, old.ID) || !slices.Contains(got.Revisit.EpicAllDone, ep) {
		t.Errorf("sync --json must keep the revisit key with %s stale and %s epic-all-done:\n%s", old.ID, ep, jout)
	}
}

// A push the pre-push hook refuses says the board's lint errors too, on the
// line a successful sync prints them on: the hook furrow ships
// (scripts/board-hooks/pre-push) refuses a push over a lint error, so they are
// the likeliest reason, and only the successful sync counted them. The exit
// and the kind stay the refusal's.
func TestSyncCountsLintErrorsWhenThePushIsRefused(t *testing.T) {
	clone := initGitBoard(t)
	hook := filepath.Join(clone, ".git", "hooks", "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'furrow lint: 1 error' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	id := addTask(t, "waits on a task nobody filed")
	addDanglingDep(t, id, "t-zzzz")

	fe, stdout, _ := execCLI(t, "", "sync")
	if fe == nil || fe.Kind != core.KindGitFailed {
		t.Fatalf("sync = %+v, want kind git-failed", fe)
	}
	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "sync: committed=true") ||
		!strings.HasPrefix(lines[1], "lint: 1 error(s) (") || !strings.HasSuffix(lines[1], " — furrow lint") {
		t.Errorf("a refused push must print the result line, then the lint line:\n%s", stdout)
	}

	jfe, jout, _ := execCLI(t, "", "--json", "sync")
	if jfe == nil || jfe.Kind != core.KindGitFailed || jfe.Code != fe.Code {
		t.Fatalf("sync --json = %+v, want the same refusal as %+v", jfe, fe)
	}
	var got syncOutput
	if err := json.Unmarshal([]byte(jout), &got); err != nil {
		t.Fatalf("parse sync --json: %v\n%s", err, jout)
	}
	if got.Lint == nil || got.Lint.Errors != 1 {
		t.Errorf("sync --json on a refused push must carry the lint key:\n%s", jout)
	}
}

// On a standalone board with no upstream `furrow sync` is the commit alone
// (t-jetx): exit 0, `local_only` in the JSON and on the human line, and a
// --pull-only remedy that names the commit instead of a push.
func TestStandaloneSyncPrintsLocalOnly(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, dir, "config", kv[0], kv[1])
	}
	if _, err := app.Init(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv(app.EnvDir, filepath.Join(dir, app.DirName))
	mustRun(t, "config", "set", "mode", "standalone")
	addTask(t, "x")

	_, stderr := mustSplit(t, "sync", "--pull-only")
	if want := "a plain `furrow sync` commits them"; !strings.Contains(stderr, want) {
		t.Errorf("--pull-only stderr lacks %q:\n%s", want, stderr)
	}
	var prog map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "sync")), &prog); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"committed": true, "pulled": false, "pushed": false, "complete": true, "local_only": true} {
		if prog[key] != want {
			t.Errorf("%s = %v, want %v (%v)", key, prog[key], want, prog)
		}
	}
	if out := mustRun(t, "sync"); strings.TrimSpace(out) != "sync: committed=false pulled=false pushed=false conflict=false local_only=true" {
		t.Errorf("human line = %q", out)
	}
}
