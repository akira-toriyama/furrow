package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// initGlobalConfig points the user config at a fresh home, creates one real
// board, and writes a user-level config naming it plus one missing board.
// Returns the real store path.
func initGlobalConfig(t *testing.T) string {
	t.Helper()
	boardParent := t.TempDir()
	if _, err := app.Init(boardParent); err != nil {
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
	for _, k := range []string{"lanes", "next_lanes", "default_lane", "done_lane", "terminal", "start_ignore_lanes", "due_ignore_lanes", "epic_id_prefix",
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
	if !strings.Contains(human, real) || !strings.Contains(human, "missing (not on disk)") {
		t.Errorf("human output incomplete:\n%s", human)
	}
}
