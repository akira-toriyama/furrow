package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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

// Raising [ids].width leaves a board with ids of two lengths, and a fixed-width
// id column put the next one a cell off on the longer rows (t-8k4s's review).
func TestTidyPadsTheIDsToTheLongest(t *testing.T) {
	initStore(t)
	dep := addTask(t, "dep")
	short := addTask(t, "short", "--dep", dep)
	mustRun(t, "config", "set", "ids.width", "7")
	long := addTask(t, "long", "--dep", dep)
	mustRun(t, "done", dep)
	for _, id := range []string{short, long} {
		addUnknownKey(t, id)
	}
	rows := 0
	for line := range strings.Lines(mustRun(t, "tidy")) {
		for _, id := range []string{short, long} {
			if at := strings.Index(line, id+" "); at == len("done-dep      ") {
				rows++
				if rest := line[at+len(long):]; !strings.HasPrefix(rest, "  "+dep) && !strings.HasPrefix(rest, "  sprint") {
					t.Errorf("the column after the id is out of line:\n%s", line)
				}
			}
		}
	}
	if rows != 4 {
		t.Errorf("found %d rows, want a done-dep and an unknown-keys row for each of the two tasks", rows)
	}
}

// addUnknownKey hand-writes a key furrow does not know into id's shard.
func addUnknownKey(t *testing.T, id string) {
	t.Helper()
	path := filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bytes.TrimSuffix(bytes.TrimRight(raw, "\n"), []byte("\n}")), []byte(",\n  \"sprint\": 1\n}\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
}
