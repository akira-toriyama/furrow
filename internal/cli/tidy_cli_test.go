package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// tidy through the CLI: a bare run previews both classes and writes nothing,
// --yes without a selector is the guarded exit 2 (naming what to apply is the
// deliberate act), and --yes with a selector prunes exactly that class.
func TestCLITidy(t *testing.T) {
	initStore(t)
	out, _ := run(t, "--json", "add", "shipped")
	var dep struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &dep); err != nil {
		t.Fatal(err)
	}
	out, _ = run(t, "--json", "add", "anchor")
	var holder struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &holder); err != nil {
		t.Fatal(err)
	}
	run(t, "set", holder.ID, "--add-dep", dep.ID)
	run(t, "done", dep.ID)

	out, code := run(t, "--json", "tidy")
	if code != 0 {
		t.Fatalf("tidy preview exit %d\n%s", code, out)
	}
	var rep app.TidyReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse tidy --json: %v\n%s", err, out)
	}
	if rep.Applied || !rep.Pending || len(rep.DoneDeps) != 1 || rep.DoneDeps[0].ID != holder.ID {
		t.Fatalf("preview = %+v, want the %s edge unapplied", rep, holder.ID)
	}

	if fe, _ := runErr(t, "tidy", "--yes"); fe == nil || !strings.Contains(fe.Msg, "selector") {
		t.Fatalf("tidy --yes without a selector = %+v, want the exit-2 refusal", fe)
	}

	out, code = run(t, "--json", "tidy", "--done-deps", "--yes")
	if code != 0 {
		t.Fatalf("tidy --done-deps --yes exit %d\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Applied || rep.Pending || len(rep.DoneDeps) != 1 {
		t.Fatalf("apply = %+v, want applied with the one edge and nothing pending", rep)
	}

	out, _ = run(t, "--json", "show", holder.ID)
	if strings.Contains(out, dep.ID) {
		t.Errorf("satisfied edge survived the prune:\n%s", out)
	}
}

// The report's two lists are there when they are empty, as --help says: with
// nothing to tidy they were left out, and `.done_deps[]` failed (t-yp8r).
func TestTidyReportsBothListsWhenEmpty(t *testing.T) {
	initStore(t)
	for _, args := range [][]string{{"tidy"}, {"tidy", "--done-deps"}, {"tidy", "--unknown-keys", "--yes"}} {
		rep := keysOf(t, mustRun(t, append([]string{"--json"}, args...)...))
		if string(rep["done_deps"]) != "[]" || string(rep["unknown_keys"]) != "[]" {
			t.Errorf("%v: done_deps=%s unknown_keys=%s, want [] and []", args, rep["done_deps"], rep["unknown_keys"])
		}
	}
}
