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

// initGlobalConfig points the user config at a fresh home, creates one real
// board, and writes a user-level config naming it plus one missing board.
// Returns the real store path.
func initGlobalConfig(t *testing.T) string {
	t.Helper()
	boardParent := t.TempDir()
	if _, err := initBoard(boardParent); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(boardParent, app.DirName)

	testutil.UserConfig(t, testutil.BoardEntry(real, "auto", boardParent)+testutil.BoardEntry(filepath.Join(boardParent, "gone", ".furrow"), "", "/somewhere"))
	return real
}

// doctor --json's boards carry `furrow board --json`'s vocabulary and schema
// keys — flat, same names — so one parser reads both views, and a board that
// is not there keeps an empty vocabulary beside an unreadable state.
func TestDoctorCLIBoardsShareBoardKeys(t *testing.T) {
	real := initGlobalConfig(t)

	got, code := run(t, "--json", "doctor")
	if code != 1 {
		t.Fatalf("a missing board is a problem: want exit 1, got %d: %s", code, got)
	}
	var rep struct {
		Boards []map[string]any `json:"boards"`
	}
	if err := json.Unmarshal([]byte(got), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Boards) != 2 {
		t.Fatalf("want 2 boards, got: %s", got)
	}
	live := rep.Boards[0]
	if live["store"] != real || live["exists"] != true {
		t.Errorf("live entry store/exists wrong: %v", live)
	}
	for _, k := range []string{"lanes", "next_lanes", "default_lane", "done_lane", "terminal", "start_ignore_lanes", "due_ignore_lanes", "mode", "autocommit", "id_prefix", "id_width", "epic_id_prefix",
		"epic_lanes", "epic_default_lane", "epic_active_lane", "epic_standing_lane", "epic_done_lane", "epic_closed_lanes", "epic_max_active_per_repo", "schema_version", "binary_schema_version", "schema_state", "writable"} {
		if _, ok := live[k]; !ok {
			t.Errorf("doctor board missing shared board key %q", k)
		}
	}
	dead := rep.Boards[1]
	if dead["exists"] != false || dead["schema_state"] != app.SchemaUnreadable {
		t.Errorf("missing board must read exists=false + unreadable: %v", dead)
	}
	for _, k := range []string{"start_ignore_lanes", "due_ignore_lanes", "epic_lanes", "epic_closed_lanes"} {
		if l, ok := dead[k].([]any); !ok || len(l) != 0 {
			t.Errorf("a missing board's %s must be [], got %v", k, dead[k])
		}
	}

	// Human mode names each store and says what stands in for a missing one.
	human, _ := run(t, "doctor")
	if !strings.Contains(human, real) || !strings.Contains(human, "missing (not on disk)") ||
		!strings.Contains(human, "  mode: shared  autocommit: off\n") || !strings.Contains(human, "  mode: (unknown)  autocommit: off\n") {
		t.Errorf("human output incomplete:\n%s", human)
	}
}

// The README's standalone recipe as doctor shows it, in both forms: the mode,
// the autocommit, and a body edited by hand that no commit holds. None of them
// is a finding, so the exit stays 0.
func TestDoctorCLIStandaloneBoard(t *testing.T) {
	fx := autoCommitLayout(t, "claude_workspace", true)
	t.Chdir(fx.work)
	mustRun(t, "config", "set", "mode", "standalone")
	id := addTask(t, "a task", "--draft", "--unfiled", "--body", "by furrow")

	if human := mustRun(t, "doctor"); !strings.Contains(human, "  mode: standalone  autocommit: on\n") || !strings.Contains(human, "  git: no-upstream\n") {
		t.Errorf("doctor on a standalone board with all committed:\n%s", human)
	}
	if err := os.WriteFile(filepath.Join(fx.board, "bodies", id+".md"), []byte("by hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if human := mustRun(t, "doctor"); !strings.Contains(human, "  git: no-upstream; uncommitted bodies: 1\n") {
		t.Errorf("doctor must count the body edited by hand:\n%s", human)
	}
	var rep struct {
		Healthy bool
		Boards  []struct {
			Mode       string
			Autocommit bool
			Git        struct {
				State  string
				Bodies int `json:"uncommitted_bodies"`
			}
		}
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "doctor")), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Boards) != 1 || !rep.Healthy {
		t.Fatalf("want one board and a healthy machine: %+v", rep)
	}
	if b := rep.Boards[0]; b.Mode != "standalone" || !b.Autocommit || b.Git.State != app.GitNoUpstream || b.Git.Bodies != 1 {
		t.Errorf("doctor --json: %+v", b)
	}
}

// The shape of an id is the board's own, and board and doctor both answer it: a
// reader that looks for the ids of a board in a text had to write the width down
// for itself (t-hbke).
func TestBoardAndDoctorSayTheShapeOfAnID(t *testing.T) {
	initStore(t)
	testutil.ConfigHome(t)
	type shape struct {
		Prefix     string `json:"id_prefix"`
		Width      int    `json:"id_width"`
		EpicPrefix string `json:"epic_id_prefix"`
	}
	check := func(want shape) {
		t.Helper()
		var board shape
		if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &board); err != nil {
			t.Fatal(err)
		}
		var rep struct{ Boards []shape }
		if err := json.Unmarshal([]byte(mustRun(t, "doctor", "--json")), &rep); err != nil {
			t.Fatal(err)
		}
		if board != want || len(rep.Boards) != 1 || rep.Boards[0] != want {
			t.Errorf("board %+v, doctor %+v; want %+v from both", board, rep.Boards, want)
		}
		for id, prefix := range map[string]string{addTask(t, "a task", "--draft", "--unfiled"): want.Prefix, addEpic(t, "an epic"): want.EpicPrefix} {
			if rest, ok := strings.CutPrefix(id, prefix); !ok || len(rest) != want.Width {
				t.Errorf("a new id is %q, want %q and %d characters", id, prefix, want.Width)
			}
		}
	}
	check(shape{"t-", 5, "e-"})
	writeBoardConfig(t, "[ids]\nprefix = \"job-\"\nwidth = 7\nepic_prefix = \"plan-\"\n")
	check(shape{"job-", 7, "plan-"})
	if human := mustRun(t, "board"); !strings.Contains(human, "task id:  job-\nepic id:  plan-\nid width: 7\n") {
		t.Errorf("board must print the shape:\n%s", human)
	}
}
