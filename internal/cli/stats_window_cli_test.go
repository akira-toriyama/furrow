package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `stats --since/--until` adds the window flow section — counts AND ids for
// created/closed inside the bounds — while a windowless stats keeps the classic
// object with no `window` key at all (absent, not null-ish).
func TestCLIStatsWindow(t *testing.T) {
	initStore(t)
	id := addTask(t, "one", "--lane", "ready")
	done := addTask(t, "two", "--lane", "ready")
	if _, code := run(t, "done", done); code != 0 {
		t.Fatalf("done exit = %d", code)
	}

	out, code := run(t, "--json", "stats", "--since", "2000-01-01")
	if code != 0 {
		t.Fatalf("stats --since exit = %d:\n%s", code, out)
	}
	var v struct {
		Window *struct {
			Since      string   `json:"since"`
			CreatedIDs []string `json:"created_ids"`
			ClosedIDs  []string `json:"closed_ids"`
		} `json:"window"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	if v.Window == nil {
		t.Fatal("a --since stats must carry the window section")
	}
	if len(v.Window.CreatedIDs) != 2 {
		t.Errorf("created_ids = %v, want both tasks", v.Window.CreatedIDs)
	}
	if len(v.Window.ClosedIDs) != 1 || v.Window.ClosedIDs[0] != done {
		t.Errorf("closed_ids = %v, want [%s]", v.Window.ClosedIDs, done)
	}
	// The count is the array's length: `created` and `closed` are a record's
	// timestamps, and the window does not reuse them for a number.
	var keys struct {
		Window map[string]json.RawMessage `json:"window"`
	}
	if err := json.Unmarshal([]byte(out), &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"created", "closed"} {
		if _, there := keys.Window[k]; there {
			t.Errorf("window carries %q beside its id list:\n%s", k, out)
		}
	}
	_ = id

	out, code = run(t, "--json", "stats", "--since", "2000-01-01", "--until", "2000-01-02")
	if code != 0 {
		t.Fatalf("empty-window exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, `"created_ids": []`) || !strings.Contains(out, `"closed_ids": []`) {
		t.Errorf("empty flow must be [] not null:\n%s", out)
	}

	out, _ = run(t, "--json", "stats")
	if strings.Contains(out, `"window"`) {
		t.Errorf("windowless stats must not carry a window key:\n%s", out)
	}

	// A malformed date is exit 2 (validation), same contract as `ls`.
	fe, _ := runErr(t, "stats", "--since", "notadate")
	if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation {
		t.Fatalf("bad --since want kind validation exit 2, got %+v", fe)
	}
}
