package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

var updateSchemas = flag.Bool("update-schemas", false, "rewrite docs/schema/read/")

// schemaFor parses the document `furrow schema <name>` prints on this board.
func schemaFor(t *testing.T, name string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, append([]string{"schema"}, strings.Fields(name)...)...)), &doc); err != nil {
		t.Fatalf("schema %s is not one JSON object: %v", name, err)
	}
	return doc
}

// schemaChecker holds JSON to a schema. It knows the keywords the read schemas
// use and fails on any other, so a keyword nobody checks cannot be added.
type schemaChecker struct {
	bad []string
	// seen records which answers a key gave: "closed value", "closed null", and
	// "due_now left out" for one that is not required. It goes by the key alone,
	// since a key means one thing in every row that has it.
	seen map[string]bool
}

func (c *schemaChecker) failf(at, format string, args ...any) {
	c.bad = append(c.bad, at+": "+fmt.Sprintf(format, args...))
}

func jsonTypeOf(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if v == float64(int64(v)) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	default:
		return "object"
	}
}

// oneOrMany is a `type`: one name, or an array of them.
func oneOrMany(v any) (names []string) {
	if s, one := v.(string); one {
		return []string{s}
	}
	for _, n := range v.([]any) {
		names = append(names, n.(string))
	}
	return names
}

// answer names what the key at a place gave, for seen.
func answer(at, gave string) string { return at[strings.LastIndex(at, ".")+1:] + " " + gave }

func (c *schemaChecker) check(at string, schema map[string]any, v any) {
	got := jsonTypeOf(v)
	if types := oneOrMany(schema["type"]); !slices.Contains(types, got) {
		c.failf(at, "is %s, want %v", got, types)
		return
	}
	if enum, closed := schema["enum"].([]any); closed && !slices.Contains(enum, v) {
		c.failf(at, "%v is none of %v", v, enum)
	}
	if v == nil {
		c.seen[answer(at, "null")] = true
		return
	}
	c.seen[answer(at, "value")] = true
	object, _ := v.(map[string]any)
	properties, _ := schema["properties"].(map[string]any)
	for keyword, arg := range schema {
		switch keyword {
		case "$schema", "title", "description", "type", "enum":
		case "format":
			layout := map[string]string{"date-time": time.RFC3339, "date": time.DateOnly}[arg.(string)]
			if _, err := time.Parse(layout, v.(string)); err != nil {
				c.failf(at, "%v is no %v: %v", v, arg, err)
			}
		case "items":
			for _, e := range v.([]any) {
				c.check(at+"[]", arg.(map[string]any), e)
			}
		case "required":
			for _, k := range arg.([]any) {
				if _, has := object[k.(string)]; !has {
					c.failf(at, "has no %q", k)
				}
			}
		case "properties":
			for k, p := range properties {
				if e, has := object[k]; has {
					c.check(at+"."+k, p.(map[string]any), e)
				} else {
					c.seen[answer(k, "left out")] = true
				}
			}
		case "additionalProperties":
			for _, k := range slices.Sorted(maps.Keys(object)) {
				if _, named := properties[k]; named {
					continue
				}
				if values, ok := arg.(map[string]any); ok {
					c.check(at+".*", values, object[k])
				} else if arg != true {
					c.failf(at, "has the key %q, which the schema does not know", k)
				}
			}
		default:
			c.failf(at, "the schema uses %q, which this test cannot check", keyword)
		}
	}
}

// unseen lists the answers that the schema allows and no value gave.
func (c *schemaChecker) unseen(at string, schema map[string]any) (missing []string) {
	want := func(at, gave string) {
		if a := answer(at, gave); !c.seen[a] {
			missing = append(missing, a)
		}
	}
	want(at, "value")
	if slices.Contains(oneOrMany(schema["type"]), "null") {
		want(at, "null")
	}
	if items, ok := schema["items"].(map[string]any); ok {
		missing = append(missing, c.unseen(at+"[]", items)...)
	}
	if values, ok := schema["additionalProperties"].(map[string]any); ok {
		missing = append(missing, c.unseen(at+".*", values)...)
	}
	properties, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	for _, k := range slices.Sorted(maps.Keys(properties)) {
		if !slices.Contains(required, any(k)) {
			want(k, "left out")
		}
		missing = append(missing, c.unseen(at+"."+k, properties[k].(map[string]any))...)
	}
	return missing
}

// schemaReads runs reads and holds what each prints to its schema.
type schemaReads struct {
	t    *testing.T
	held map[string]bool // the schemas a read was held to
	seen map[string]bool // schemaChecker.seen, over all of them
}

func (r schemaReads) see(name string, args ...string) {
	r.t.Helper()
	r.hold(name, mustRun(r.t, append([]string{"--json"}, args...)...), mustRun(r.t, append([]string{"--ndjson"}, args...)...), args)
}

// hold holds what args printed with --json, and with --ndjson, to the schema
// of name; "" is a mode the caller did not run. A write prints one envelope or
// an array of them.
func (r schemaReads) hold(name, indented, ndjson string, args []string) {
	r.t.Helper()
	r.held[name] = true
	c, doc := &schemaChecker{seen: r.seen}, schemaFor(r.t, name)
	// --ndjson prints one element per line, or the one object.
	row := doc
	if items, list := doc["items"].(map[string]any); list {
		row = items
	}
	if indented != "" {
		var whole any
		if err := json.Unmarshal([]byte(indented), &whole); err != nil {
			r.t.Fatalf("%v: %v\n%s", args, err, indented)
		}
		if envelopes, many := whole.([]any); many && doc["type"] == "object" {
			for _, e := range envelopes {
				c.check("", doc, e)
			}
		} else {
			c.check("", doc, whole)
		}
	}
	for line := range strings.Lines(ndjson) {
		var v any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			r.t.Fatalf("%v --ndjson: %v", args, err)
		}
		c.check("", row, v)
	}
	for _, bad := range c.bad {
		r.t.Errorf("%v does not fit `furrow schema %s`: %s", args, name, bad)
	}
}

// heldElsewhere is the schemas of the commands that are not reads, which
// TestEveryReportFitsItsSchema and TestEveryWriteFitsItsEnvelope hold.
var heldElsewhere = []string{"board", "sync", "doctor", "lint", "envelope", "epic envelope"}

// allHeld fails while a schema of names allows what no command printed.
func (r schemaReads) allHeld(names []string) {
	r.t.Helper()
	for _, name := range names {
		if !r.held[name] {
			r.t.Errorf("no command was held to `furrow schema %s`", name)
			continue
		}
		if missing := (&schemaChecker{seen: r.seen}).unseen("", schemaFor(r.t, name)); len(missing) > 0 {
			r.t.Errorf("`furrow schema %s` allows what no command printed:\n  %s", name, strings.Join(missing, "\n  "))
		}
	}
}

// What a read prints fits the schema furrow prints for it. The board holds a
// record of every kind, and the test fails while a schema has a key, a null or
// a missing key that no read here printed: a promise nothing was held to.
func TestEveryReadFitsItsSchema(t *testing.T) {
	r := schemaReads{t, map[string]bool{}, map[string]bool{}}
	b := newRowsBoard(t)
	// What the rowsBoard has no record of: a due today and a start that passed, a
	// series handed on, a link, a heading, and a chain of successors past a closed
	// epic to one whose repo has no slot free.
	mustRun(t, "config", "set", "epic.max_active_per_repo", "1")
	mustRun(t, "add", "row: due today", "--draft", "--unfiled", "--lane", "ready", "--due", dayOffset(t, 0))
	mustRun(t, "add", "row: a passed start", "-r", "me/r1", "--unfiled", "--lane", "ready", "--start", dayOffset(t, -2))
	mustRun(t, "add", "row: delegated", "-r", "me/r1", "--unfiled", "--assignee-repo", "me/r2", "--lane", "ready")
	series := addTask(t, "row: a series", "-e", b.fullEpic, "-r", "me/r1", "--due", dayOffset(t, 1), "--repeat", "daily")
	mustRun(t, "done", series)
	mustRun(t, "add", "row: after the series", "-r", "me/r1", "--unfiled", "--lane", "ready", "--dep", series)
	mustRun(t, "note", b.bare, "## Row\n\na row under a heading, on [["+series+"]]\n")
	mustRun(t, "note", b.bareEpic, "## Row\n\na row under a heading\n")
	skipped, held := addEpic(t, "row: closed on the way"), addEpicIn(t, "row: held", "me/r1")
	plan := addEpic(t, "row: a plan")
	mustRun(t, "epic", "set", plan, "--successor", skipped)
	mustRun(t, "epic", "set", skipped, "--successor", held)
	mustRun(t, "epic", "done", skipped)

	r.see("ls", "ls", "--all", "--all-repos")
	r.see("ls --tree", "ls", "--tree", "--all", "--all-repos")
	r.see("next", "next", "--all-repos", "--all-epics")
	r.see("search", "search", "row", "--all-repos")
	r.see("search", "search", "row", "--all-repos", "--all-matches")
	r.see("revisit", "revisit", "--all-repos")
	r.see("revisit --epics", "revisit", "--epics", "--all-repos")
	r.see("brief", "brief", "--all-repos")
	r.see("brief", "brief", "-r", "me/r2")
	r.see("stats", "stats", "--all-repos")
	r.see("stats", "stats", "--since", "2020-01-01")
	r.see("stats", "stats", "--until", "2099-01-01")
	for _, id := range []string{b.bare, b.full, series} {
		r.see("show", "show", id)
		r.see("show", "show", id, "--backlinks")
		r.see("show", "show", id, "--no-body")
		r.see("show", "show", id, "--no-body", "--backlinks")
		r.see("show", "show", id, "--outline")
		r.see("show", "show", id, "--outline", "--backlinks")
	}
	r.see("epic ls", "epic", "ls", "--all", "--all-repos")
	r.see("epic search", "epic", "search", "row")
	r.see("epic search", "epic", "search", "row", "--all-matches")
	for _, e := range []string{b.bareEpic, b.fullEpic, b.dep, plan} {
		r.see("epic show", "epic", "show", e)
		r.see("epic show", "show", e, "--no-body")
		r.see("epic show", "show", e, "--outline")
	}
	r.see("brief", "brief", "--all-repos", "-n", "1")
	// Months later, with nothing touched and an epic whose tasks are all done.
	mustRun(t, "done", addTask(t, "row: its one task", "-e", b.dep, "-r", "me/r1"))
	testClock = instantClock{testClock.Now().AddDate(0, 6, 0)}
	r.see("brief", "brief", "--all-repos")

	// A board with nothing on it, whose plan waits to be opened.
	initStore(t)
	r.see("brief", "brief")
	from, to := addEpic(t, "from"), addEpic(t, "to")
	mustRun(t, "epic", "set", from, "--successor", to)
	mustRun(t, "epic", "done", from)
	r.see("brief", "brief")
	// Opened, with no task that can start.
	mustRun(t, "epic", "move", to, "active")
	mustRun(t, "add", "not yet", "-e", to, "-r", "me/r1", "--lane", "backlog")
	r.see("brief", "brief")

	var reads []string
	for _, s := range readSchemas {
		if !slices.Contains(heldElsewhere, s.name) {
			reads = append(reads, s.name)
		}
	}
	r.allHeld(reads)
}

// A lane the board does not have fits no schema: that is what tells a mistyped
// lane from an empty result. The lanes are the board's own, in its order.
func TestReadSchemasRefuseALaneTheBoardDoesNotHave(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "epic")
	addTask(t, "task", "-e", epic, "-r", "me/r1", "--lane", "ready")
	mustRun(t, "epic", "move", epic, "active")

	reads := map[string]struct{ lane, wrong string }{ // the row's lane, and one that no lane here is called
		"ls": {"ready", "redy"}, "next": {"ready", "redy"}, "epic ls": {"active", "actve"}, "epic show": {"active", "ready"},
	}
	check := func(name, out string) []string {
		var v any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatal(err)
		}
		c := &schemaChecker{seen: map[string]bool{}}
		c.check("", schemaFor(t, name), v)
		return c.bad
	}
	for name, lane := range reads {
		args := append([]string{"--json"}, strings.Fields(name)...)
		if name == "epic show" {
			args = append(args, epic)
		}
		out := mustRun(t, args...)
		if bad := check(name, out); len(bad) > 0 {
			t.Errorf("%s: %v", name, bad)
		}
		wrong := strings.Replace(out, `"lane": "`+lane.lane+`"`, `"lane": "`+lane.wrong+`"`, 1)
		if bad := check(name, wrong); len(bad) != 1 || !strings.Contains(bad[0], lane.wrong+" is none of") {
			t.Errorf("%s with the lane %s: %v, want it refused", name, lane.wrong, bad)
		}
	}

	mustRun(t, "config", "set", "lanes.order", "inbox,backlog,ready,in-progress,確認,waiting,done,icebox,bin")
	mustRun(t, "config", "set", "epic.lanes.order", "active,later,someday,standing,achieved,dropped")
	lanes := func(name string) any {
		return schemaFor(t, name)["items"].(map[string]any)["properties"].(map[string]any)["lane"].(map[string]any)["enum"]
	}
	if got := fmt.Sprint(lanes("ls"), lanes("epic ls")); got != "[inbox backlog ready in-progress 確認 waiting done icebox bin] [active later someday standing achieved dropped]" {
		t.Errorf("the lanes of the schemas = %s, want the ones in config.toml", got)
	}
	if out := mustRun(t, "schema", "ls"); !strings.Contains(out, `"確認"`) {
		t.Errorf("a lane name is printed as it is written:\n%s", out)
	}
}

// A task or an epic in a lane that its board's config.toml does not name
// (lint's unknown-lane and epic-unknown-lane) is printed as it is, so the
// schema lets that lane through, after the configured ones, and says why. Those
// of archive/ count, as `ls --archived` prints them.
func TestReadSchemasHoldTheLanesTheBoardIsIn(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "epic")
	mustRun(t, "epic", "move", epic, "shortlist")
	addTask(t, "waiting", "-e", epic, "-r", "me/r1", "--lane", "waiting")
	archived := addTask(t, "archived", "-e", epic, "-r", "me/r1")
	mustRun(t, "done", archived)
	mustRun(t, "archive", archived, "--yes")
	writeConfig(t, strings.NewReplacer(`"waiting", `, "", `, "waiting"`, "", `["waiting"]`, "[]", `"done"`, `"finished"`, `"shortlist", `, "").Replace(readConfig(t)))

	for name, args := range map[string][]string{"ls": {"ls", "--all"}, "ls --archived": {"ls", "--archived"}, "epic ls": {"epic", "ls", "--all"}} {
		schema := strings.Fields(name)[0]
		if name == "epic ls" {
			schema = name
		}
		var v any
		if err := json.Unmarshal([]byte(mustRun(t, append([]string{"--json"}, args...)...)), &v); err != nil {
			t.Fatal(err)
		}
		if len(v.([]any)) != 1 {
			t.Fatalf("%v printed %d rows, want the one in a lane the config does not name", args, len(v.([]any)))
		}
		c := &schemaChecker{seen: map[string]bool{}}
		c.check("", schemaFor(t, schema), v)
		if len(c.bad) > 0 {
			t.Errorf("%v does not fit `furrow schema %s`: %v", args, schema, c.bad)
		}
	}

	lane := func(name string) map[string]any {
		return schemaFor(t, name)["items"].(map[string]any)["properties"].(map[string]any)["lane"].(map[string]any)
	}
	for name, want := range map[string]string{
		"ls":      "[inbox backlog ready in-progress finished icebox bin done waiting] a task here is in a lane that config.toml does not name (done, waiting): furrow lint reports it as unknown-lane",
		"epic ls": "[active someday standing achieved dropped shortlist] an epic here is in a lane that config.toml does not name (shortlist): furrow lint reports it as epic-unknown-lane",
	} {
		if got := fmt.Sprint(lane(name)["enum"], " ", lane(name)["description"]); got != want {
			t.Errorf("the lane of `furrow schema %s` = %s\nwant %s", name, got, want)
		}
	}
	codes := map[string]bool{}
	for _, p := range lintOf(t) {
		codes[p.Code] = true
	}
	if !codes["unknown-lane"] || !codes["epic-unknown-lane"] {
		t.Errorf("lint reports %v, want the unknown-lane and epic-unknown-lane the schemas name", codes)
	}
}

// While [epic.lanes] has a mistake the epic lanes are furrow's defaults, and
// lint reports the table (config-clamp), not an epic in a lane they leave out:
// the lane of an epic still lets that lane through, and says so.
func TestReadSchemasHoldAnEpicLaneThatAMistakenTableLeavesOut(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "epic")
	writeConfig(t, strings.Replace(readConfig(t), `"shortlist", `, `"shortlist", "parked", `, 1))
	mustRun(t, "epic", "move", epic, "parked")
	writeConfig(t, strings.Replace(readConfig(t), `active = "active"`, `active = "gone"`, 1))

	var rows any
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "ls", "--all")), &rows); err != nil {
		t.Fatal(err)
	}
	c := &schemaChecker{seen: map[string]bool{}}
	c.check("", schemaFor(t, "epic ls"), rows)
	if len(c.bad) > 0 {
		t.Errorf("epic ls --all does not fit `furrow schema epic ls`: %v", c.bad)
	}
	lane := schemaFor(t, "epic ls")["items"].(map[string]any)["properties"].(map[string]any)["lane"].(map[string]any)
	want := "[active shortlist someday standing achieved dropped parked] an epic here is in a lane that furrow's default epic lanes leave out (parked): [epic.lanes] in config.toml has a mistake, which furrow lint reports as config-clamp, and until it is fixed the defaults are in force"
	if got := fmt.Sprint(lane["enum"], " ", lane["description"]); got != want {
		t.Errorf("the lane of `furrow schema epic ls` = %s\nwant %s", got, want)
	}
	codes := map[string]bool{}
	for _, p := range lintOf(t) {
		codes[p.Code] = true
	}
	if !codes["config-clamp"] || codes["epic-unknown-lane"] {
		t.Errorf("lint reports %v, want the config-clamp the schema names and no epic-unknown-lane", codes)
	}
}

// lintOf is what `lint --json` finds, whatever its exit code.
func lintOf(t *testing.T) []core.Problem {
	t.Helper()
	out, _ := run(t, "--json", "lint")
	var ps []core.Problem
	if err := json.Unmarshal([]byte(out), &ps); err != nil {
		t.Fatalf("lint --json: %v\n%s", err, out)
	}
	return ps
}

// Where no board is found the lanes are furrow's own, and stderr says so: a
// schema with another board's lanes would refuse good rows. A board that is
// named and broken is an error, as in every read.
func TestReadSchemaWithNoBoard(t *testing.T) {
	t.Setenv("FURROW_DIR", "")
	t.Chdir(t.TempDir())
	stdout, stderr, code := runSplit(t, "schema", "ls")
	if code != 0 || !strings.Contains(stdout, `"in-progress"`) || !strings.HasPrefix(stderr, "note: no board here") {
		t.Errorf("schema ls with no board: exit %d, stderr %q:\n%s", code, stderr, stdout)
	}
	// A stored file and a schema with no lane are the same on every board: they
	// need none, and say nothing of one.
	noLane := []string{"task", "board", "sync", "doctor", "lint"}
	for _, name := range noLane {
		if _, stderr, code := runSplit(t, "schema", name); code != 0 || stderr != "" {
			t.Errorf("schema %s needs no board: exit %d, stderr %q", name, code, stderr)
		}
	}

	t.Setenv("FURROW_DIR", filepath.Join(t.TempDir(), "gone"))
	if _, _, code := runSplit(t, "schema", "ls"); code != 2 {
		t.Errorf("schema ls on a FURROW_DIR that is not there: exit %d, want 2", code)
	}
	// doctor --json is read where the board is broken: its schema is printed there.
	for _, name := range noLane {
		if _, stderr, code := runSplit(t, "schema", name); code != 0 || stderr != "" {
			t.Errorf("schema %s on a FURROW_DIR that is not there: exit %d, stderr %q", name, code, stderr)
		}
	}

	initStore(t)
	writeConfig(t, "[epic.lanes]\nactive = \"gone\"\n")
	if _, stderr, code := runSplit(t, "schema", "epic", "ls"); code != 0 || !strings.Contains(stderr, "furrow's default lanes and not this board's") {
		t.Errorf("schema epic ls on a broken [epic.lanes]: exit %d, stderr %q", code, stderr)
	}
}

func TestSchemaTakesAReadAsItIsTyped(t *testing.T) {
	initStore(t)
	if got, want := mustRun(t, "vocab", "schemas"), strings.Join(schemaNames(), "\n")+"\n"; got != want {
		t.Errorf("vocab schemas = %q, want %q", got, want)
	}
	for _, r := range readSchemas {
		want := "furrow " + r.name + " --json"
		if r.envelope {
			want = map[string]string{"envelope": "the envelope that a write to a task prints with --json", "epic envelope": "the envelope that a write to an epic prints with --json"}[r.name]
		}
		if title := schemaFor(t, r.name)["title"]; title != want {
			t.Errorf("schema %s: title = %v, want %q", r.name, title, want)
		}
	}
	for _, args := range [][]string{{"bogus"}, {"epic", "bogus"}, {"ls", "ls"}, {"next", "--tree"}, {"--tree"}, {"ls", "--epics"}} {
		fe, _ := runErr(t, append([]string{"schema"}, args...)...)
		if fe == nil || exitOf(fe) != 2 || !slices.Contains(fe.Candidates, "epic show") {
			t.Errorf("schema %v: %+v, want exit 2 with the names", args, fe)
		}
	}
	if line := mustRun(t, "--ndjson", "schema", "brief"); strings.Count(line, "\n") != 1 {
		t.Errorf("schema --ndjson is one line:\n%s", line)
	}
}

// docs/schema/read/ holds what a new board prints, so that a change to what a
// read prints is in the diff of the change that makes it.
func TestReadSchemasMatchTheCommittedCopies(t *testing.T) {
	initStore(t)
	dir := filepath.Join("..", "..", "docs", "schema", "read")
	want := map[string]string{}
	for _, r := range readSchemas {
		file := strings.NewReplacer(" --", "-", " ", "-").Replace(r.name) + ".json"
		want[file] = mustRun(t, append([]string{"schema"}, strings.Fields(r.name)...)...)
	}
	if *updateSchemas {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for file, doc := range want {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	const how = "run `go test ./internal/cli -run TestReadSchemasMatchTheCommittedCopies -update-schemas` and commit docs/schema/read/"
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("%v — %s", err, how)
	}
	for _, f := range files {
		if _, known := want[f.Name()]; !known {
			t.Errorf("%s is the schema of no read — %s", f.Name(), how)
		}
	}
	for file, doc := range want {
		if got, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(got) != doc {
			t.Errorf("%s is not what furrow prints (%v) — %s", file, err, how)
		}
	}
}
