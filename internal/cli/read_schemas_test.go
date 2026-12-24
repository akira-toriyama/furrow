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
				} else {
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
	r.held[name] = true
	c, doc := &schemaChecker{seen: r.seen}, schemaFor(r.t, name)
	var whole any
	if err := json.Unmarshal([]byte(mustRun(r.t, append([]string{"--json"}, args...)...)), &whole); err != nil {
		r.t.Fatalf("%v: %v", args, err)
	}
	c.check("", doc, whole)
	// --ndjson prints one element per line, or the one object.
	row := doc
	if items, list := doc["items"].(map[string]any); list {
		row = items
	}
	for line := range strings.Lines(mustRun(r.t, append([]string{"--ndjson"}, args...)...)) {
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

	for _, s := range readSchemas {
		if !r.held[s.name] {
			t.Errorf("no read was held to `furrow schema %s`", s.name)
			continue
		}
		if missing := (&schemaChecker{seen: r.seen}).unseen("", schemaFor(t, s.name)); len(missing) > 0 {
			t.Errorf("`furrow schema %s` allows what no read printed:\n  %s", s.name, strings.Join(missing, "\n  "))
		}
	}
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
	if _, stderr, code := runSplit(t, "schema", "task"); code != 0 || stderr != "" {
		t.Errorf("schema task needs no board: exit %d, stderr %q", code, stderr)
	}

	t.Setenv("FURROW_DIR", filepath.Join(t.TempDir(), "gone"))
	if _, _, code := runSplit(t, "schema", "ls"); code != 2 {
		t.Errorf("schema ls on a FURROW_DIR that is not there: exit %d, want 2", code)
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
	for _, name := range schemaNames()[3:] {
		if title := schemaFor(t, name)["title"]; title != "furrow "+name+" --json" {
			t.Errorf("schema %s: title = %v", name, title)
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
