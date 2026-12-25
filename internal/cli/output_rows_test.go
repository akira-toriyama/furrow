package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// filled is a stored record with every persisted field set.
func filled[S any](t *testing.T) S {
	t.Helper()
	var s S
	v := reflect.ValueOf(&s).Elem()
	for i := 0; i < v.NumField(); i++ {
		if f := v.Type().Field(i); f.IsExported() {
			setField(t, v.Type().String()+"."+f.Name, v.Field(i))
		}
	}
	return s
}

// rowKeys is what one value encodes to, key by key.
func rowKeys(t *testing.T, v any) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(mustJSON(v), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A row carries what the shard holds, and null for each key a shard leaves out.
// A field added to core.Task or core.Epic with `omitempty` fails here until
// taskRow or epicRow declares it too.
func TestRowsCarryEveryShardKey(t *testing.T) {
	for _, c := range []struct {
		name                        string
		full, fullRow, empty, bared any
	}{
		{"task", filled[core.Task](t), newTaskRow(filled[core.Task](t)), core.Task{}, newTaskRow(core.Task{})},
		{"epic", filled[core.Epic](t), newEpicRow(filled[core.Epic](t)), core.Epic{}, newEpicRow(core.Epic{})},
	} {
		full, row := rowKeys(t, c.full), rowKeys(t, c.fullRow)
		if !reflect.DeepEqual(full, row) {
			t.Errorf("%s: the row of a full record differs from the record:\n%v\n%v", c.name, row, full)
		}
		kept, bare := rowKeys(t, c.empty), rowKeys(t, c.bared)
		omitted := 0
		for k := range full {
			if _, has := kept[k]; has {
				continue
			}
			omitted++
			if v, has := bare[k]; !has || v != nil {
				t.Errorf("%s: the shard omits an empty %q; the row has %v (there: %v), want null", c.name, k, v, has)
			}
		}
		if omitted == 0 {
			t.Errorf("%s: no omitted key found, so this compared nothing", c.name)
		}
	}
}

// seenRows collects every task row and epic row a run of commands printed.
type seenRows struct {
	keys  map[string]map[string]string // a row's place → its key set → the command that printed it
	null  map[string]bool              // "task due": some row had it null
	value map[string]bool              // "task due": some row had a value
}

// collect walks one command's JSON. A row is an object with `created`, a task's
// when it has a `priority`; the unfiled group of `ls --tree` is an epic's row
// too, with a null in both.
func (s *seenRows) collect(t *testing.T, command, place string, v any) int {
	t.Helper()
	n := 0
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			n += s.collect(t, command, place+"[]", e)
		}
	case map[string]any:
		for k, e := range v {
			n += s.collect(t, command, place+"."+k, e)
		}
		if _, row := v["created"]; !row {
			return n
		}
		n++
		kind, base := "epic", rowKeys(t, newEpicRow(core.Epic{}))
		if _, task := v["priority"]; task {
			kind, base = "task", rowKeys(t, newTaskRow(core.Task{}))
		}
		for k := range base {
			val, has := v[k]
			if !has {
				t.Errorf("%s: a %s row at %q has no %q", command, kind, place, k)
			}
			if val == nil {
				s.null[kind+" "+k] = true
			} else {
				s.value[kind+" "+k] = true
			}
		}
		for _, k := range []string{"labels", "repos", "deps", "refs", "checklist", "blocked_by", "member_repos", "open_deps", "repeat_warnings"} {
			if val, has := v[k]; has && val == nil {
				t.Errorf("%s: a %s row at %q has a null %q, want []", command, kind, place, k)
			}
		}
		if s.keys[place] == nil {
			s.keys[place] = map[string]string{}
		}
		s.keys[place][strings.Join(slices.Sorted(maps.Keys(v)), " ")] = command
	}
	return n
}

// rowsBoard is a board with a task and an epic that hold everything they can
// beside ones that hold nothing.
type rowsBoard struct {
	bare, full                       string // tasks
	bareEpic, fullEpic, dep, itsTurn string // epics; dep is what fullEpic waits on
}

func newRowsBoard(t *testing.T) rowsBoard {
	t.Helper()
	freezeClock(t)
	initStore(t)
	t.Setenv(app.EnvAs, "rows")
	bareEpic := addEpic(t, "row: a bare epic")
	dep := addEpic(t, "row: an epic to wait on")
	fullEpic := addEpic(t, "row: a full epic", "--goal", "g", "--anchor", dayOffset(t, 30), "-l", "x", "--meta", "k=v")
	mustRun(t, "epic", "set", fullEpic, "--successor", bareEpic, "--add-dep", dep)
	mustRun(t, "epic", "move", fullEpic, "active")
	closed, itsTurn := addEpic(t, "row: a closed epic"), addEpic(t, "row: its turn to open")
	mustRun(t, "epic", "set", itsTurn, "--add-dep", closed)
	mustRun(t, "epic", "done", closed)
	bare := addTask(t, "row: a bare task", "--unfiled", "--draft", "--lane", "ready")
	blocker := addTask(t, "row: a blocker", "-e", bareEpic, "-r", "me/r1", "--lane", "ready", "--start", dayOffset(t, 20))
	full := addTask(t, "row: a full task", "-e", fullEpic, "-r", "me/r1", "--assignee-repo", "me/r2", "--lane", "ready",
		"--value", "3", "--effort", "2", "-l", "x", "--ref", "a.go:1", "--check", "c", "--start", dayOffset(t, -3), "--due", dayOffset(t, -1), "--repeat", "weekly")
	mustRun(t, "claim", full)
	mustRun(t, "add", "row: a follower", "-e", fullEpic, "-r", "me/r1", "--lane", "ready", "--due", dayOffset(t, 20), "--follows", fullEpic)
	mustRun(t, "add", "row: a blocked task", "-e", fullEpic, "-r", "me/r1", "--lane", "ready", "--dep", blocker)
	return rowsBoard{bare: bare, full: full, bareEpic: bareEpic, fullEpic: fullEpic, dep: dep, itsTurn: itsTurn}
}

// Every row one command prints has the same keys, whatever the record holds:
// each command that prints a row reads or writes a rowsBoard.
func TestEveryRowOfACommandHasTheSameKeys(t *testing.T) {
	b := newRowsBoard(t)
	bare, full, bareEpic, fullEpic, dep, itsTurn := b.bare, b.full, b.bareEpic, b.fullEpic, b.dep, b.itsTurn
	file := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(file, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}

	seen := map[string]*seenRows{}
	all := &seenRows{null: map[string]bool{}, value: map[string]bool{}}
	see := func(command, stdin string, args ...string) {
		t.Helper()
		out, code := runIn(t, stdin, append([]string{"--json"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
		var v any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if seen[command] == nil {
			seen[command] = &seenRows{keys: map[string]map[string]string{}, null: all.null, value: all.value}
		}
		if seen[command].collect(t, strings.Join(args, " "), "", v) == 0 {
			t.Errorf("%v printed no row, so it checked nothing:\n%s", args, out)
		}
	}

	see("ls", "", "ls", "--all", "--all-repos")
	see("ls --tree", "", "ls", "--tree", "--all", "--all-repos")
	see("next", "", "next", "--all-repos", "--all-epics")
	see("search", "", "search", "row", "--all-repos")
	see("search --all-matches", "", "search", "row", "--all-repos", "--all-matches")
	see("revisit", "", "revisit", "--all-repos")
	see("revisit --epics", "", "revisit", "--epics", "--all-repos")
	see("brief", "", "brief", "--all-repos")
	see("brief", "", "brief", "-r", "me/r2")
	for _, id := range []string{bare, full} {
		see("show", "", "show", id)
		see("show --backlinks", "", "show", id, "--backlinks")
		see("show --no-body", "", "show", id, "--no-body")
		see("show --no-body --backlinks", "", "show", id, "--no-body", "--backlinks")
		see("show --outline", "", "show", id, "--outline")
		see("show --outline --backlinks", "", "show", id, "--outline", "--backlinks")
	}
	see("epic ls", "", "epic", "ls", "--all", "--all-repos")
	see("epic search", "", "epic", "search", "row")
	see("epic search --all-matches", "", "epic", "search", "row", "--all-matches")
	for _, e := range []string{bareEpic, fullEpic} {
		see("epic show", "", "epic", "show", e)
		see("epic show", "", "show", e)
		see("epic show --no-body", "", "epic", "show", e, "--no-body")
		see("epic show --outline", "", "epic", "show", e, "--outline")
	}

	see("add", "", "add", "row: one", "--draft", "--unfiled")
	see("add", "", "add", "row: two", "-r", "me/r1", "--due", "2026-01-31", "--repeat", "monthly")
	see("add --stdin", "row: three\nrow: four\n", "add", "--stdin", "-r", "me/r1")
	see("add --batch", `{"key":"a","title":"row: five","value":1}`+"\n"+`{"title":"row: six"}`+"\n", "add", "--batch", "-", "-r", "me/r1")
	see("set", "", "set", bare, full, "--add-label", "y")
	see("set -q, a preview", "", "set", "-q", "title:row", "--all-repos", "--add-label", "z")
	see("move", "", "move", bare, full, "in-progress")
	see("note", "", "note", bare, "n")
	see("note", "", "note", full, "n")
	see("note, an epic", "", "note", bareEpic, "n")
	see("note, an epic", "", "note", fullEpic, "n")
	see("edit", "", "edit", bare, "--body", "b")
	see("edit", "", "edit", full, "--body", "b")
	see("check", "", "check", bare, "--add", "c")
	see("check", "", "check", full, "--add", "c")
	see("attach", "", "attach", bare, file)
	see("attach", "", "attach", full, file)
	see("claim", "", "claim", bare)
	see("claim", "", "claim", full)
	see("release", "", "release", bare)
	see("release", "", "release", full)
	see("done", "", "done", bare, full)
	see("archive, a preview", "", "archive", bare)
	see("archive", "", "archive", bare, "--yes")
	see("ls --archived", "", "ls", "--archived", "--all-repos")
	see("show --archived", "", "show", bare, "--archived")
	see("unarchive", "", "unarchive", bare)
	see("rm, a preview", "", "rm", bare)
	see("epic add", "", "epic", "add", "row: one more")
	see("epic add", "", "epic", "add", "row: and one", "--anchor", dayOffset(t, 30))
	see("epic set", "", "epic", "set", bareEpic, "--goal", "g")
	see("epic set", "", "epic", "set", fullEpic, "--goal", "h")
	see("epic move", "", "epic", "move", bareEpic, dep, "someday")
	see("epic done", "", "epic", "done", fullEpic, "--activate", bareEpic)
	see("epic rm, a preview", "", "epic", "rm", itsTurn)

	for command, s := range seen {
		for place, sets := range s.keys {
			if len(sets) < 2 {
				continue
			}
			var b strings.Builder
			for keys, args := range sets {
				b.WriteString("\n  " + args + ": " + keys)
			}
			t.Errorf("%s: the rows at %q differ in their keys:%s", command, place, b.String())
		}
	}
	// Both answers of every key a shard omits, or the rows above agreed for want
	// of a record that holds it.
	for kind, omits := range map[string]map[string]any{
		"task": {"kept": rowKeys(t, core.Task{}), "row": rowKeys(t, newTaskRow(core.Task{}))},
		"epic": {"kept": rowKeys(t, core.Epic{}), "row": rowKeys(t, newEpicRow(core.Epic{}))},
	} {
		for k := range omits["row"].(map[string]any) {
			if _, kept := omits["kept"].(map[string]any)[k]; kept {
				continue
			}
			if !all.null[kind+" "+k] || !all.value[kind+" "+k] {
				t.Errorf("no %s row was seen with %q both null (%v) and set (%v)", kind, k, all.null[kind+" "+k], all.value[kind+" "+k])
			}
		}
	}
}
