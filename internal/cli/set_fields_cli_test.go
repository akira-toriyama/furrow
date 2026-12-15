package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// setEnvelope is one element of `set --json`'s array.
type setEnvelope struct {
	Before     *core.Task            `json:"before"`
	After      *core.Task            `json:"after"`
	Changed    []string              `json:"changed"`
	Clamped    []clampedView         `json:"clamped"`
	Renumbered []core.PriorityChange `json:"renumbered"`
}

// setOne runs `set <id> <flags…> --json` and returns its one envelope; the
// write must succeed.
func setOne(t *testing.T, id string, flags ...string) setEnvelope {
	t.Helper()
	out := mustRun(t, append([]string{"--json", "set", id}, flags...)...)
	var envs []setEnvelope
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("set --json should be an array of envelopes: %v\n%s", err, out)
	}
	if len(envs) != 1 || envs[0].Before == nil || envs[0].After == nil {
		t.Fatalf("set <id> --json want one envelope with before and after:\n%s", out)
	}
	return envs[0]
}

// addBox creates an epic with one repo and returns its id.
func addBox(t *testing.T, title string, flags ...string) string {
	t.Helper()
	out := mustRun(t, append([]string{"--json", "epic", "add", title, "--repo", "o/r"}, flags...)...)
	var box struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &box); err != nil || box.ID == "" {
		t.Fatalf("parse epic add --json: %v\n%s", err, out)
	}
	return box.ID
}

// bodyOf reads a body file as the store holds it.
func bodyOf(t *testing.T, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "bodies", id+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shown is `show <id> --json --no-body` as a task.
func shown(t *testing.T, id string) core.Task {
	t.Helper()
	var task core.Task
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id, "--no-body")), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

// t-gcj5: every field edit is a flag of `set`, and several ride one write.
// The seven commands that each edited one field are gone, with no alias.
func TestSetIsTheOneFieldEditor(t *testing.T) {
	initStore(t)
	id := addTask(t, "old title", "-r", "o/r", "--effort", "3")

	env := setOne(t, id, "--title", "x", "--add-ref", "a.go:1", "--value", "4", "--clear-effort")
	after := env.After
	if after.Title != "x" || !slices.Equal(after.Refs, []string{"a.go:1"}) || after.Value == nil || *after.Value != 4 || after.Effort != nil {
		t.Errorf("after = title %q refs %v value %v effort %v, want x [a.go:1] 4 <nil>", after.Title, after.Refs, after.Value, after.Effort)
	}
	for _, field := range []string{"title", "refs", "value", "effort"} {
		if !slices.Contains(env.Changed, field) {
			t.Errorf("changed = %v, want it to name %s", env.Changed, field)
		}
	}
	if got := bodyOf(t, id); got != "# x\n" {
		t.Errorf("the body's heading did not follow the title: %q", got)
	}

	for _, gone := range []string{"value", "effort", "label", "repo", "ref", "retitle", "reorder"} {
		fe, _ := runErr(t, gone, id)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindUnknownSubcommand {
			t.Errorf("`furrow %s` want exit 2 kind unknown-subcommand, got %+v", gone, fe)
		}
	}
}

// An empty value is exit 2 on every field flag, never the spelling of "none":
// the refusal names the flag that does mean it, and nothing is written.
func TestAnEmptyValueNeverClears(t *testing.T) {
	initStore(t)
	box := addBox(t, "box", "--goal", "ship it")
	id := addTask(t, "filed", "-r", "o/r", "-e", box)

	for _, c := range []struct {
		args   []string
		remedy string
	}{
		{[]string{"set", id, "-e", ""}, "--clear-epic"},
		{[]string{"set", id, "--title", ""}, "--title"},
		{[]string{"set", id, "--add-ref", ""}, "--add-ref"},
		{[]string{"epic", "set", box, "--goal", ""}, "--clear-goal"},
		{[]string{"epic", "add", "another", "--repo", "o/r", "--goal", ""}, "--goal"},
		{[]string{"add", "t", "-r", "o/r", "-e", ""}, "--unfiled"},
		{[]string{"add", "t", "-r", ""}, "--draft"},
		{[]string{"add", "t", "-r", "o/r", "--lane", ""}, "--lane"},
		{[]string{"add", "t", "-r", "o/r", "-l", ""}, "--label"},
		{[]string{"add", "t", "-r", "o/r", "--dep", ""}, "--dep"},
	} {
		fe, stdout := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("%v: want exit 2, got %+v (stdout %q)", c.args, fe, stdout)
			continue
		}
		if !strings.Contains(fe.Msg, c.remedy) {
			t.Errorf("%v: the refusal should name %s, got %q", c.args, c.remedy, fe.Msg)
		}
	}
	if got := shown(t, id).Epic; got != box {
		t.Errorf("the refused -e '' unfiled the task: epic = %q", got)
	}
	var e core.Epic
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "show", box, "--no-body")), &e); err != nil {
		t.Fatal(err)
	}
	if e.Goal != "ship it" {
		t.Errorf("the refused --goal '' changed the goal: %q", e.Goal)
	}
	if out := mustRun(t, "--json", "ls", "--all-repos"); strings.Count(out, `"id"`) != 1 {
		t.Errorf("a refused add created a task:\n%s", out)
	}
}

// The clears are flags of their own: `set --clear-epic`, `epic set
// --clear-goal`, and `add --unfiled` for a task that starts in no epic.
func TestClearEpicClearGoalAndUnfiled(t *testing.T) {
	initStore(t)
	box := addBox(t, "focus", "--goal", "ship it")
	mustRun(t, "epic", "activate", box)
	id := addTask(t, "inherits the active epic", "-r", "o/r")
	if got := shown(t, id).Epic; got != box {
		t.Fatalf("a bare add should inherit %s, got %q", box, got)
	}

	if env := setOne(t, id, "--clear-epic"); env.After.Epic != "" || !slices.Contains(env.Changed, "epic") {
		t.Errorf("--clear-epic: epic = %q, changed = %v", env.After.Epic, env.Changed)
	}
	if fe, _ := runErr(t, "set", id, "--clear-epic", "-e", box); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("-e beside --clear-epic want exit 2, got %+v", fe)
	}

	stdout, stderr := mustSplit(t, "--json", "add", "on its own", "-r", "o/r", "--unfiled")
	var task core.Task
	if err := json.Unmarshal([]byte(stdout), &task); err != nil {
		t.Fatal(err)
	}
	if task.Epic != "" || strings.Contains(stderr, "filed under active epic") {
		t.Errorf("--unfiled: epic = %q, stderr = %q", task.Epic, stderr)
	}
	if fe, _ := runErr(t, "add", "both", "-r", "o/r", "--unfiled", "-e", box); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("-e beside --unfiled want exit 2, got %+v", fe)
	}

	var env struct {
		After   core.Epic `json:"after"`
		Changed []string  `json:"changed"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "set", box, "--clear-goal")), &env); err != nil {
		t.Fatal(err)
	}
	if env.After.Goal != "" || !slices.Equal(env.Changed, []string{"goal"}) {
		t.Errorf("--clear-goal: goal = %q, changed = %v", env.After.Goal, env.Changed)
	}
	if fe, _ := runErr(t, "epic", "set", box, "--clear-goal", "--goal", "x"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("--goal beside --clear-goal want exit 2, got %+v", fe)
	}
}

// A batch line follows the flags' grammar: `"unfiled": true` is the one
// spelling of "no epic", on a line as on the command.
func TestBatchLineUnfiled(t *testing.T) {
	initStore(t)
	box := addBox(t, "focus")
	mustRun(t, "epic", "activate", box)

	for _, line := range []string{
		`{"title":"a","epic":""}`,
		`{"title":"a","unfiled":true,"epic":"` + box + `"}`,
	} {
		fe, _ := runErrIn(t, line+"\n", "add", "--batch", "-", "-r", "o/r")
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "unfiled") {
			t.Errorf("%s: want exit 2 naming unfiled, got %+v", line, fe)
		}
	}

	epics := func(stdin string, flags ...string) map[string]string {
		t.Helper()
		out, code := runIn(t, stdin, append([]string{"--json", "add", "--batch", "-", "-r", "o/r"}, flags...)...)
		if code != 0 {
			t.Fatalf("add --batch exit %d:\n%s", code, out)
		}
		var tasks []core.Task
		if err := json.Unmarshal([]byte(out), &tasks); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, task := range tasks {
			got[task.Title] = task.Epic
		}
		return got
	}
	// No shared flag: a line inherits the active epic unless it says unfiled.
	got := epics(`{"title":"own"}` + "\n" + `{"title":"none","unfiled":true}` + "\n")
	if got["own"] != box || got["none"] != "" {
		t.Errorf("lines over no flag = %v, want own in %s and none unfiled", got, box)
	}
	// A shared --unfiled is the default a line's own epic replaces.
	got = epics(`{"title":"filed","epic":"`+box+`"}`+"\n"+`{"title":"bare"}`+"\n", "--unfiled")
	if got["filed"] != box || got["bare"] != "" {
		t.Errorf("lines over --unfiled = %v, want filed in %s and bare unfiled", got, box)
	}
	// A shared -e is the default a line's unfiled replaces.
	got = epics(`{"title":"out","unfiled":true}`+"\n"+`{"title":"in"}`+"\n", "-e", box)
	if got["out"] != "" || got["in"] != box {
		t.Errorf("lines over -e = %v, want out unfiled and in in %s", got, box)
	}
}

// A title names one task: two ids and a selection are both refused, and
// nothing is renamed.
func TestSetTitleNamesOneTask(t *testing.T) {
	initStore(t)
	a := addTask(t, "a", "-r", "o/r")
	b := addTask(t, "b", "-r", "o/r")

	for _, args := range [][]string{
		{"set", a, b, "--title", "same"},
		{"set", "-q", "id:" + a, "--all-repos", "--title", "same"},
		{"set", "-q", "id:" + a, "--all-repos", "--title", "same", "--yes"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "--title names ONE task") {
			t.Errorf("%v: want exit 2 saying a title names one task, got %+v", args, fe)
		}
	}
	if shown(t, a).Title != "a" || shown(t, b).Title != "b" || bodyOf(t, a) != "# a\n" {
		t.Errorf("a refused --title renamed something")
	}
}

// The heading is written with the shard, after every refusal: a set the write
// refuses leaves the body where the title still is.
//
// bite-exempt: the pre-change tree has no --title on `set`, so it refuses the
// command before any write and this passes there. What it pins is the order
// inside the new write: with the body saved where the title is applied
// (applySet), it fails with the heading reading `# renamed`.
func TestARefusedSetLeavesTheHeading(t *testing.T) {
	initStore(t)
	undated := addBox(t, "no day yet")
	id := addTask(t, "keeps its name", "-r", "o/r", "--due", "2027-01-01")

	// The box's missing day is the last refusal a set raises, after the row.
	fe, _ := runErr(t, "set", id, "--title", "renamed", "--follows", undated)
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("--follows a box with no day want exit 2, got %+v", fe)
	}
	if got := bodyOf(t, id); got != "# keeps its name\n" {
		t.Errorf("the refused set rewrote the heading: %q", got)
	}
	if got := shown(t, id).Title; got != "keeps its name" {
		t.Errorf("the refused set renamed the task: %q", got)
	}
}

// A close that mints the next occurrence copies the task as the write leaves
// it — the title, and so the heading that goes with it.
func TestSetTitleOnACloseHandsTheHeadingOn(t *testing.T) {
	initStore(t)
	id := addTask(t, "water the plants", "-r", "o/r", "--due", "2027-01-01", "--repeat", "daily")

	out := mustRun(t, "--json", "set", id, "--title", "water the ferns", "--lane", "done")
	next := repeatCreated(t, out)
	if got := shown(t, next).Title; got != "water the ferns" {
		t.Errorf("the occurrence's title = %q, want the one this write gave", got)
	}
	if got := bodyOf(t, next); !strings.Contains(got, "\n# water the ferns\n") || strings.Contains(got, "water the plants") {
		t.Errorf("the occurrence's body kept the old heading:\n%s", got)
	}
	if got := bodyOf(t, id); got != "# water the ferns\n" {
		t.Errorf("the closed task's heading = %q", got)
	}
}

// `set` is the only field editor, so it must edit a task that already sits in
// a state lint flags (a hand-edit, an older binary): the series invariants
// judge a write that moves the lane, the due, the rule or the pointer, and no
// other. The commands `set` replaced edited such a task; lint's own remedies
// are `set` lines.
func TestSetEditsATaskLintAlreadyFlags(t *testing.T) {
	initStore(t)
	closed := addTask(t, "closed with a rule", "-r", "o/r", "--due", "2027-01-01", "--repeat", "daily")
	editShard(t, filepath.Join("tasks", closed+".json"), func(m map[string]any) {
		m["lane"], m["closed"] = "done", "2026-12-01T00:00:00Z"
	})
	undated := addTask(t, "a rule with no due", "-r", "o/r", "--due", "2027-01-01", "--repeat", "daily")
	editShard(t, filepath.Join("tasks", undated+".json"), func(m map[string]any) {
		delete(m, "due")
	})

	for _, id := range []string{closed, undated} {
		env := setOne(t, id, "--title", "renamed "+id, "--value", "3", "--add-label", "x", "--add-ref", "a.go:1", "--add-repo", "o/other")
		if env.After.Title != "renamed "+id || env.After.Value == nil || *env.After.Value != 3 {
			t.Errorf("%s: the edit did not land: %+v", id, env.After)
		}
		if env.After.Repeat == "" || env.After.Repeat != env.Before.Repeat {
			t.Errorf("%s: an edit that names no series field moved the rule: %q", id, env.After.Repeat)
		}
	}

	// A write that does name one is still judged on the state it leaves.
	if fe, _ := runErr(t, "set", closed, "--repeat", "weekly"); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "closed") {
		t.Errorf("binding a rule onto the closed task want exit 2, got %+v", fe)
	}
	if fe, _ := runErr(t, "set", undated, "--follows", addBox(t, "dated", "--anchor", "2027-03-01")); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("a pointer onto the undated task want exit 2, got %+v", fe)
	}
	// And its remedy, one write, still lands.
	if env := setOne(t, undated, "--clear-repeat", "--clear-due"); env.After.Repeat != "" {
		t.Errorf("--clear-repeat --clear-due left the rule: %+v", env.After)
	}
}

// The save refuses a board that carries one id twice; the heading must not
// have been written ahead of that refusal.
func TestSetTitleOnADuplicateIDBoardLeavesTheHeading(t *testing.T) {
	initStore(t)
	id := addTask(t, "keeps its name", "-r", "o/r")
	other := addTask(t, "copied by hand", "-r", "o/r")
	dir := os.Getenv(app.EnvDir)
	orig, err := os.ReadFile(filepath.Join(dir, "tasks", other+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tasks", "t-zzzzz.json"), orig, 0o644); err != nil {
		t.Fatal(err)
	}

	fe, _ := runErr(t, "set", id, "--title", "renamed")
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "duplicate task id") {
		t.Fatalf("set on a duplicate-id board want exit 2, got %+v", fe)
	}
	if got := bodyOf(t, id); got != "# keeps its name\n" {
		t.Errorf("the refused set rewrote the heading: %q", got)
	}
}

// A batch line's scalar replaces the shared flag's, so an empty one would be
// a clear by another spelling.
func TestBatchLineEmptyScalarNeverClears(t *testing.T) {
	initStore(t)
	box := addBox(t, "dated", "--anchor", "2027-03-01")
	for key, shared := range map[string][]string{
		"lane":    {"--lane", "ready"},
		"due":     {"--due", "2027-01-01"},
		"repeat":  {"--due", "2027-01-01", "--repeat", "daily"},
		"follows": {"--due", "2027-01-01", "--follows", box},
	} {
		line := `{"title":"a","` + key + `":""}` + "\n"
		fe, _ := runErrIn(t, line, append([]string{"add", "--batch", "-", "-r", "o/r"}, shared...)...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, `"`+key+`" is empty`) {
			t.Errorf("%s: want exit 2 naming the key, got %+v", key, fe)
		}
	}
	if out := mustRun(t, "ls", "--all-repos", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("a refused batch wrote tasks:\n%s", out)
	}
}

// The stale-read guard given nothing is not "no guard": a script whose
// variable came up empty must hear it.
func TestAnEmptyExpectUpdatedIsRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "guarded", "-r", "o/r")
	fe, _ := runErr(t, "set", id, "--value", "3", "--expect-updated", "")
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "--expect-updated") {
		t.Fatalf("--expect-updated '' want exit 2, got %+v", fe)
	}
	if got := shown(t, id).Value; got != nil {
		t.Errorf("the refused set wrote the value: %v", *got)
	}
}
