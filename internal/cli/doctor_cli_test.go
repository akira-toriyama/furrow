package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// initHealthyMachine writes a user config with ONE live board (house layout:
// the board in a child checkout of the scope) and returns (scope, store).
func initHealthyMachine(t *testing.T) (scope, store string) {
	t.Helper()
	root := t.TempDir()
	scope = filepath.Join(root, "org")
	if _, err := initBoard(filepath.Join(scope, "projects")); err != nil {
		t.Fatal(err)
	}
	store = filepath.Join(scope, "projects", app.DirName)

	testutil.UserConfig(t, testutil.BoardEntry(store, "auto", scope))
	return scope, store
}

func TestDoctorCLIHealthyMachineExitsZero(t *testing.T) {
	scope, store := initHealthyMachine(t)
	checkout := filepath.Join(scope, "repo1")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(checkout)

	got, code := run(t, "--json", "doctor")
	if code != 0 {
		t.Fatalf("a healthy machine must exit 0, got %d: %s", code, got)
	}
	var rep struct {
		Config      string           `json:"config"`
		EnvDir      *string          `json:"env_furrow_dir"`
		EnvBoard    *string          `json:"env_furrow_board"`
		Boards      []map[string]any `json:"boards"`
		Resolutions []map[string]any `json:"resolutions"`
		Problems    []map[string]any `json:"problems"`
		Healthy     *bool            `json:"healthy"`
	}
	if err := json.Unmarshal([]byte(got), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Config == "" || rep.EnvDir == nil || rep.EnvBoard == nil || rep.Healthy == nil || !*rep.Healthy {
		t.Fatalf("report must carry every key and healthy=true: %s", got)
	}
	if len(rep.Boards) != 1 || rep.Boards[0]["store"] != store {
		t.Fatalf("boards = %v, want the one live board", rep.Boards)
	}
	if _, ok := rep.Boards[0]["git"]; !ok {
		t.Errorf("each board must carry the git column: %v", rep.Boards[0])
	}
	if len(rep.Resolutions) != 1 || rep.Resolutions[0]["resolved"] != true || rep.Resolutions[0]["source"] != "user-config" {
		t.Errorf("the cwd probe must resolve through user-config: %v", rep.Resolutions)
	}

	// Human mode names the store and says ok (info-only findings included).
	human, code := run(t, "doctor")
	if code != 0 || !strings.Contains(human, store) || !strings.Contains(human, "ok — ") {
		t.Errorf("human output incomplete (exit %d):\n%s", code, human)
	}

	// --ndjson: a report is one object, so one compact line.
	nd, code := run(t, "--ndjson", "doctor")
	if code != 0 || strings.Count(strings.TrimRight(nd, "\n"), "\n") != 0 {
		t.Errorf("--ndjson must be one compact line (exit %d): %q", code, nd)
	}
}

func TestDoctorCLIUnhealthyExitsOne(t *testing.T) {
	testutil.ConfigHome(t) // no config at all -> no-boards warn

	got, code := run(t, "doctor")
	if code != 1 {
		t.Fatalf("problems found must exit 1 (the health-check contract), got %d: %s", code, got)
	}
	if !strings.Contains(got, "no-boards") || !strings.Contains(got, "furrow config init") {
		t.Errorf("the finding and its fix must be printed before the exit: %s", got)
	}
}

func TestDoctorCLIAssertedDir(t *testing.T) {
	scope, _ := initHealthyMachine(t)
	outside := t.TempDir()

	inside := filepath.Join(scope, "repo1")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, code := run(t, "doctor", inside); code != 0 {
		t.Fatalf("an in-scope dir must pass, got %d: %s", code, got)
	}

	got, code := run(t, "--json", "doctor", outside)
	if code != 1 || !strings.Contains(got, "dir-unresolved") {
		t.Fatalf("an unresolvable asserted dir must exit 1 with dir-unresolved, got %d: %s", code, got)
	}

	// A nonexistent dir argument is bad USAGE (exit 2), not a finding.
	if got, code := run(t, "doctor", filepath.Join(outside, "nope")); code != 2 {
		t.Fatalf("a typo'd dir is exit 2, got %d: %s", code, got)
	}
}

// t-nkeh (A8): the README's Quickstart — a repo-local board on a machine
// with no user config — is healthy: exit 0, `healthy` true, and no-boards an
// info line. It was exit 1 (doctor-unhealthy), which the README's own
// pre-flight (`furrow doctor --json | jq -e '.healthy'`) read as broken.
func TestDoctorCLIRepoLocalBoardIsHealthy(t *testing.T) {
	t.Setenv(app.EnvDir, "")
	t.Setenv(app.EnvBoard, "")
	testutil.ConfigHome(t)
	dir := t.TempDir()
	if _, err := initBoard(dir); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	got, code := run(t, "doctor")
	if code != 0 || !strings.Contains(got, "info   no-boards") || !strings.Contains(got, "ok — notes only") {
		t.Errorf("a repo-local board must pass doctor with no-boards as a note (exit %d):\n%s", code, got)
	}
	js, code := run(t, "--json", "doctor")
	var r struct {
		Healthy  bool `json:"healthy"`
		Problems []struct {
			Severity string `json:"severity"`
			Code     string `json:"code"`
		} `json:"problems"`
	}
	if err := json.Unmarshal([]byte(js), &r); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, js)
	}
	if code != 0 || !r.Healthy || len(r.Problems) != 1 || r.Problems[0].Code != "no-boards" || r.Problems[0].Severity != "info" {
		t.Errorf("--json must say healthy with the one info finding (exit %d): %s", code, js)
	}
}

// t-nkeh (E6): `config init` says what it wrote. Run inside a repo-local
// board it fills in that board's path and its repo's PARENT as the scope —
// which makes the board the central board of every sibling checkout — and the
// output used to be `wrote <file> (board filled in from context — review it)`
// alone. stdout carries the two values, --json carries them as `store` and
// `scopes` (the names doctor's boards use), and a stderr note says what they do.
func TestConfigInitSaysWhatItWrote(t *testing.T) {
	t.Setenv(app.EnvDir, "")
	t.Setenv(app.EnvBoard, "")
	home := testutil.ConfigHome(t)
	cfg := filepath.Join(home, "furrow", "config.toml")
	org := filepath.Join(t.TempDir(), "org")
	repo := filepath.Join(org, "app")
	if _, err := initBoard(repo); err != nil {
		t.Fatal(err)
	}
	sib := filepath.Join(org, "sib")
	if err := os.MkdirAll(sib, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	// The paths as the command sees them (macOS's TempDir is a symlink).
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(cwd, app.DirName)
	org = filepath.Dir(cwd)

	so, se := mustSplit(t, "config", "init")
	for _, want := range []string{"wrote " + cfg, "  path:   " + store + "\n", "  scopes: " + org + "\n"} {
		if !strings.Contains(so, want) {
			t.Errorf("stdout must contain %q:\n%s", want, so)
		}
	}
	if !strings.Contains(se, "note: every directory under "+org) || !strings.Contains(se, "now resolves to the board at "+store) {
		t.Errorf("stderr must say what the entry does to the directories around it:\n%s", se)
	}
	// And it does: the sibling now opens the app's board as its central board.
	t.Chdir(sib)
	if got := mustRun(t, "board"); !strings.Contains(got, "source:   user-config") || !strings.Contains(got, store) {
		t.Errorf("the sibling resolves to the board config init named:\n%s", got)
	}

	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	js, se := mustSplit(t, "--json", "config", "init")
	var w struct {
		Path    string   `json:"path"`
		Derived bool     `json:"derived"`
		Store   string   `json:"store"`
		Scopes  []string `json:"scopes"`
	}
	if err := json.Unmarshal([]byte(js), &w); err != nil {
		t.Fatalf("config init --json: %v\n%s", err, js)
	}
	if w.Path != cfg || !w.Derived || w.Store != store || len(w.Scopes) != 1 || w.Scopes[0] != org {
		t.Errorf("--json must carry the file and the values written: %s", js)
	}
	if !strings.Contains(se, "now resolves to the board at") {
		t.Errorf("--json keeps the note on stderr:\n%s", se)
	}

	// Outside any board there is nothing to report: the placeholder, no note,
	// and the two keys present and empty.
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	js, se = mustSplit(t, "--json", "config", "init")
	if !strings.Contains(js, `"store": ""`) || !strings.Contains(js, `"scopes": []`) || strings.Contains(se, "resolves") {
		t.Errorf("a placeholder reports no value and no note:\n%s\n%s", js, se)
	}

	// A --scope beside the placeholder path: the note said that the scope
	// "now resolves to the board at ", with no board after it.
	for _, args := range [][]string{{"config", "init", "--scope", org}, {"--json", "config", "init", "--scope", org}} {
		if err := os.Remove(cfg); err != nil {
			t.Fatal(err)
		}
		so, se := mustSplit(t, args...)
		if strings.Contains(se, "now resolves") || !strings.Contains(se, "note: the path in "+cfg+" is a placeholder") ||
			!strings.Contains(se, "`furrow config set --user path <dir>/.furrow`") || !strings.Contains(se, "every directory under "+org) {
			t.Errorf("%v: stderr must say that the path is still to be set:\n%s", args, se)
		}
		if args[0] == "config" && so != "wrote "+cfg+" (placeholder — set the board path)\n" {
			t.Errorf("%v: stdout must ask for the path alone:\n%s", args, so)
		}
	}
	// The command the note names is enough.
	t.Chdir(sib)
	mustRun(t, "config", "set", "--user", "path", store)
	if got := mustRun(t, "board"); !strings.Contains(got, "source:   user-config") || !strings.Contains(got, store) {
		t.Errorf("the scope resolves to the board once the path is set:\n%s", got)
	}
}

// A FURROW_DIR alone — CI, a throwaway board — is a whole setup: doctor passes.
// It warned that no [[board]] is configured, and exited 1 (t-ayjw).
func TestDoctorCLIFurrowDirAloneIsHealthy(t *testing.T) {
	initStore(t)
	t.Setenv(app.EnvBoard, "")
	testutil.ConfigHome(t)
	t.Chdir(t.TempDir())
	got, code := run(t, "doctor")
	if code != 0 || !strings.Contains(got, "info   no-boards") || !strings.Contains(got, "none is needed while FURROW_DIR is set") {
		t.Errorf("want exit 0 and no-boards as a note (exit %d):\n%s", code, got)
	}
}
