package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The shapes behind root help's "a key is one thing wherever it appears",
// read off the commands themselves. TestJSONKeysHaveOneBaseType holds the
// types; this holds what each renamed key carries.

// keysOf decodes one JSON object and returns its top-level values.
func keysOf(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, raw)
	}
	return m
}

// brief lists epics under `active_epics`, not under the bare `active` that is a
// lane's name, and what has come due under `due_now`, where `due` is a task's
// date.
func TestBriefKeysDoNotReuseARecordsKeys(t *testing.T) {
	initStore(t)
	box := addEpic(t, "focus")
	mustRun(t, "epic", "move", box, "active")
	addTask(t, "overdue", "--lane", "ready", "-r", "me/r1", "-e", box, "--due", "2020-01-01")

	brief := keysOf(t, mustRun(t, "--json", "brief"))
	for _, gone := range []string{"active", "due", "next_up"} {
		if _, there := brief[gone]; there {
			t.Errorf("brief --json still carries %q", gone)
		}
	}
	var epics []struct {
		ID   string `json:"id"`
		Lane string `json:"lane"`
	}
	if err := json.Unmarshal(brief["active_epics"], &epics); err != nil || len(epics) != 1 || epics[0].ID != box || epics[0].Lane != "active" {
		t.Errorf("active_epics = %s (%v), want [%s] in the active lane", brief["active_epics"], err, box)
	}
	var due struct {
		Overdue []struct {
			Due string `json:"due"`
		} `json:"overdue"`
	}
	if err := json.Unmarshal(brief["due_now"], &due); err != nil || len(due.Overdue) != 1 || due.Overdue[0].Due == "" {
		t.Errorf("due_now = %s (%v), want the overdue row with its own due", brief["due_now"], err)
	}
}

// What a declaration resolves to is ONE object under one key,
// `successor_resolved`: `epic show` ahead of the close, `epic done` at it,
// `brief` after it. `successor` stays the declared id.
func TestSuccessorResolvedIsTheSameObjectInShowDoneAndBrief(t *testing.T) {
	initStore(t)
	from := addEpic(t, "from")
	to := addEpic(t, "to")
	mustRun(t, "epic", "set", from, "--successor", to)
	mustRun(t, "epic", "move", from, "active")

	show := keysOf(t, mustRun(t, "--json", "epic", "show", from))
	if got := string(show["successor"]); got != `"`+to+`"` {
		t.Errorf("epic show: successor = %s, want the declared id", got)
	}
	ahead := string(show["successor_resolved"])
	for k, v := range map[string]string{"reason": "null", "held": "null"} {
		if got := string(keysOf(t, ahead)[k]); got != v {
			t.Errorf("epic show: successor_resolved.%s = %q, want %s: the key is there whether it has a value or not", k, got, v)
		}
	}
	var s struct {
		ID, Title, State, Declared string
		DeclaredBy                 string   `json:"declared_by"`
		Reason                     *string  `json:"reason"`
		Skipped                    []string `json:"skipped"`
		OpenDeps                   []string `json:"open_deps"`
	}
	if err := json.Unmarshal(show["successor_resolved"], &s); err != nil {
		t.Fatalf("epic show: successor_resolved: %v\n%s", err, ahead)
	}
	if s.ID != to || s.Title != "to" || s.State != "open" || s.Declared != to || s.DeclaredBy != from || s.Reason != nil || s.Skipped == nil || s.OpenDeps == nil {
		t.Errorf("epic show: successor_resolved = %s, want %s open and free to activate, declared by %s, with [] for skipped and open_deps", ahead, to, from)
	}

	done := keysOf(t, mustRun(t, "--json", "epic", "done", from))
	if _, old := done["successor"]; old {
		t.Errorf("epic done still carries a top-level `successor`")
	}
	brief := keysOf(t, mustRun(t, "--json", "brief"))
	for name, got := range map[string]json.RawMessage{"epic done": done["successor_resolved"], "brief": brief["successor_resolved"]} {
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(ahead), &b) != nil || !jsonEqual(a, b) {
			t.Errorf("%s: successor_resolved = %s, want epic show's %s", name, got, ahead)
		}
	}
	if human := mustRun(t, "brief"); !strings.Contains(human, to+` "to" was declared to follow `+from) {
		t.Errorf("brief's line names the plan and its declarer:\n%s", human)
	}
	// A closed epic may carry no stamp (its lane was closed by the config
	// afterwards, or by a merge): the line then says only that it closed.
	shard := filepath.Join(os.Getenv("FURROW_DIR"), "epics", from+".json")
	raw, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shard, regexp.MustCompile(`"closed": "[^"]*"`).ReplaceAll(raw, []byte(`"closed": null`)), 0o644); err != nil {
		t.Fatal(err)
	}
	if human := mustRun(t, "brief"); !strings.Contains(human, "to follow "+from+", closed: `furrow epic move "+to+" active`") {
		t.Errorf("brief on a closed declarer with no stamp:\n%s", human)
	}

	// Taken: the plan leaves brief the moment an epic is active again.
	mustRun(t, "epic", "move", to, "active")
	if _, there := keysOf(t, mustRun(t, "--json", "brief"))["successor_resolved"]; there {
		t.Errorf("an epic is active, so brief carries no successor_resolved")
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// A report says `pending` for "a --yes run has work to do", never `changed`:
// that key is the list of fields a write changed.
func TestTidyAndUpgradeReportPendingNotChanged(t *testing.T) {
	initStore(t)
	dep := addTask(t, "dep")
	holder := addTask(t, "holder", "--dep", dep)
	mustRun(t, "done", dep)

	for _, c := range []struct {
		args    []string
		pending bool
		applied bool
	}{
		{[]string{"tidy"}, true, false},
		{[]string{"tidy", "--done-deps", "--yes"}, false, true},
		{[]string{"tidy"}, false, false},
		{[]string{"upgrade"}, false, false},
		{[]string{"tidy", "--unknown-keys", "--yes"}, false, false},
		{[]string{"upgrade", "--yes"}, false, false},
	} {
		rep := keysOf(t, mustRun(t, append([]string{"--json"}, c.args...)...))
		// The key every other preview has, so that `if .dry_run then "preview"
		// else "applied" end` reads these two as well (t-yp8r).
		if preview := !slices.Contains(c.args, "--yes"); string(rep["dry_run"]) != boolJSON(preview) {
			t.Errorf("%v: dry_run=%s, want %v", c.args, rep["dry_run"], preview)
		}
		if _, old := rep["changed"]; old {
			t.Errorf("%v still carries `changed`", c.args)
		}
		if string(rep["pending"]) != boolJSON(c.pending) || string(rep["applied"]) != boolJSON(c.applied) {
			t.Errorf("%v: pending=%s applied=%s, want %v %v", c.args, rep["pending"], rep["applied"], c.pending, c.applied)
		}
	}
	// A write's `changed` is still the field list.
	var envs []struct {
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "set", holder, "--title", "renamed")), &envs); err != nil || len(envs) != 1 || !slices.Equal(envs[0].Changed, []string{"title"}) {
		t.Errorf("set --title's changed = %+v (%v), want one envelope with [title]", envs, err)
	}
}

func boolJSON(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// `epic show --json` has every key of the epic's `epic ls` row, with its value,
// as `show` has a task's `ls` row. `open_deps` was in the row alone, so a reader
// of the detail got null for an epic that waits (t-yp8r).
func TestEpicShowHasEveryKeyOfItsRow(t *testing.T) {
	initStore(t)
	first := addEpicIn(t, "first", "o/r")
	closed := addEpicIn(t, "closed", "o/r")
	then := addEpicIn(t, "then", "o/r")
	mustRun(t, "epic", "set", then, "--add-dep", first, "--add-dep", closed)
	mustRun(t, "epic", "move", closed, "dropped")

	for _, id := range []string{first, then} {
		row := map[string]json.RawMessage{}
		for line := range strings.Lines(mustRun(t, "--ndjson", "epic", "ls", "--all", "--all-repos")) {
			if r := keysOf(t, line); string(r["id"]) == `"`+id+`"` {
				row = r
			}
		}
		if len(row) == 0 {
			t.Fatalf("epic ls does not list %s", id)
		}
		for _, args := range [][]string{{"epic", "show", id}, {"epic", "show", id, "--no-body"}, {"show", id}} {
			detail := keysOf(t, mustRun(t, append([]string{"--ndjson"}, args...)...))
			for k, want := range row {
				if got, ok := detail[k]; !ok || string(got) != string(want) {
					t.Errorf("%v: %s = %s, epic ls has %s", args, k, got, want)
				}
			}
		}
	}
	if got := keysOf(t, mustRun(t, "--ndjson", "epic", "show", then))["open_deps"]; string(got) != `["`+first+`"]` {
		t.Errorf("open_deps = %s, want the open dep alone", got)
	}
}
