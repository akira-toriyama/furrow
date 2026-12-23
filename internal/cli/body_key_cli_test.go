package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `body` is one thing in every JSON furrow emits: the prose. Until v13 a
// shard also stored the PATH bodies/<id>.md under that key, so every row
// carried a `body` that was not the body, and the prose rode as `body_text`.
// A `select(.body | test(...))` over `ls --json` matched a path, never
// failed, and never found anything.
//
// So: the reads that load a body (`show`, `epic show`, `brief`'s picks) give
// it as `body`; every other shape — an `ls` or `epic ls` row, `next`, a
// write's envelope, `show --no-body` — has no `body` key at all; and no shard
// stores one.
func TestBodyIsTheProseAndNothingElse(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	box := addEpic(t, "an epic", "-r", "o/r", "--body", "epic prose\n")
	id := addTask(t, "a task", "--lane", "ready", "-r", "o/r", "-e", box, "--body", "task prose\n")
	mustRun(t, "epic", "move", box, "active") // brief hands out the active epic's tasks

	object := func(args ...string) map[string]any {
		t.Helper()
		var v map[string]any
		if err := json.Unmarshal([]byte(mustRun(t, args...)), &v); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return v
	}
	rows := func(args ...string) []map[string]any {
		t.Helper()
		var v []map[string]any
		if err := json.Unmarshal([]byte(mustRun(t, args...)), &v); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if len(v) == 0 {
			t.Fatalf("%v: no rows to check", args)
		}
		return v
	}

	// The reads that load the body carry it, as the prose.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--json", "show", id}, "task prose"},
		{[]string{"--json", "show", id, "--backlinks"}, "task prose"},
		{[]string{"--json", "show", box}, "epic prose"},
		{[]string{"--json", "epic", "show", box}, "epic prose"},
	} {
		got, ok := object(c.args...)["body"].(string)
		if !ok || !strings.Contains(got, c.want) || strings.Contains(got, "bodies/") {
			t.Errorf("%v: body = %q; want the prose (%q)", c.args, got, c.want)
		}
	}
	brief := object("--json", "brief", "-r", "o/r")
	picks, _ := brief["next"].([]any)
	if len(picks) != 1 {
		t.Fatalf("brief picked %d task(s), want the one ready task:\n%v", len(picks), brief)
	}
	if got, _ := picks[0].(map[string]any)["body"].(string); !strings.Contains(got, "task prose") {
		t.Errorf("brief's pick: body = %q; want the prose", got)
	}

	// Every shape that loads no body has no such key.
	for _, args := range [][]string{
		{"--json", "show", id, "--no-body"},
		{"--json", "show", id, "--no-body", "--backlinks"},
		{"--json", "show", box, "--no-body"},
		{"--json", "epic", "show", box, "--no-body"},
	} {
		if v := object(args...); hasKeyAnywhere(v, "body") {
			t.Errorf("%v carries a `body` key:\n%v", args, v)
		}
	}
	for _, args := range [][]string{
		{"--json", "ls", "-r", "o/r"},
		{"--json", "next", "-r", "o/r"},
		{"--json", "epic", "ls", "-r", "o/r"},
		{"--json", "set", id, "--title", "a task, renamed"},
	} {
		for _, row := range rows(args...) {
			if hasKeyAnywhere(row, "body") {
				t.Errorf("%v: a row carries a `body` key:\n%v", args, row)
			}
		}
	}
	// `epic show` lists its members as ls rows: the epic's prose, no member's.
	members, _ := object("--json", "epic", "show", box)["tasks"].([]any)
	if len(members) != 1 || hasKeyAnywhere(members[0], "body") {
		t.Errorf("epic show's member rows = %v; want one row with no `body` key", members)
	}

	// And no shard stores the path.
	for _, rel := range []string{filepath.Join("tasks", id+".json"), filepath.Join("epics", box+".json")} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"body"`) {
			t.Errorf("%s stores a `body` key:\n%s", rel, b)
		}
	}
	// The prose is where the id says it is.
	if b, err := os.ReadFile(filepath.Join(root, "bodies", id+".md")); err != nil || !strings.Contains(string(b), "task prose") {
		t.Errorf("bodies/%s.md = %q (%v)", id, b, err)
	}
}

// hasKeyAnywhere reports whether a decoded JSON value holds key at any depth.
func hasKeyAnywhere(v any, key string) bool {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x[key]; ok {
			return true
		}
		for _, child := range x {
			if hasKeyAnywhere(child, key) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if hasKeyAnywhere(child, key) {
				return true
			}
		}
	}
	return false
}

// rm's report names the body that holds a live link by its id, under `from` —
// the key a dep edge uses for the same thing. It was `body`, a third meaning
// for the word (a path in the shard, an id here, the prose in --body).
func TestRmNamesALinkingBodyAsFrom(t *testing.T) {
	initStore(t)
	target := addTask(t, "the target")
	holder := addTask(t, "the holder", "--body", "see [["+target+"]]\n")

	fe, _ := runErr(t, "--json", "rm", target, "--yes")
	if fe == nil || fe.Kind != core.KindReferenced {
		t.Fatalf("rm of a linked task must be refused without --force, got %v", fe)
	}
	// The envelope prints details as JSON: read the keys as a caller would.
	raw, err := json.Marshal(fe.Details)
	if err != nil {
		t.Fatal(err)
	}
	var details struct {
		References struct {
			Links []map[string]string `json:"links"`
		} `json:"references"`
	}
	if err := json.Unmarshal(raw, &details); err != nil {
		t.Fatalf("parse details: %v\n%s", err, raw)
	}
	links := details.References.Links
	if len(links) != 1 || links[0]["from"] != holder || links[0]["to"] != target || len(links[0]) != 2 {
		t.Errorf("links = %v; want [{from: %s, to: %s}]", links, holder, target)
	}
}
