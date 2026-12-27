package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The inputs t-sgar found answered at exit 0 though furrow had not read them
// as written.

// Two -q values were joined before they were read, so a quote left open in one
// was closed by the other and two broken queries passed as one.
func TestEachQueryFlagIsReadAlone(t *testing.T) {
	initStore(t)
	addTask(t, "task 1")
	for _, cmd := range [][]string{{"ls"}, {"next"}, {"search", "task"}, {"stats"}, {"revisit"}, {"done"}, {"set", "--value", "1"}, {"move", "backlog"}} {
		fe, _ := runErr(t, append(cmd, "-q", "title:'task", "-q", "1'")...)
		if fe == nil || fe.Kind != core.KindQueryParse || !strings.Contains(fe.Msg, "unterminated quote") {
			t.Errorf("%v: want query-parse for the open quote, got %+v", cmd, fe)
		}
	}
	// The offset counts over the queries joined by a space, as it does for a
	// term that parses and does not bind.
	for _, second := range []string{"value:", "value:x"} {
		fe, _ := runErr(t, "ls", "-q", "is:open", "-q", second)
		if fe == nil {
			t.Fatalf("-q %q must be refused", second)
		}
		if d, _ := fe.Details.(map[string]any); d["term"] != second || d["offset"] != len("is:open ") {
			t.Errorf("-q is:open -q %q: details = %+v, want offset %d", second, fe.Details, len("is:open "))
		}
	}
}

// --reverse flips a --sort order and did nothing at all without one.
func TestLsReverseNeedsASort(t *testing.T) {
	initStore(t)
	addTask(t, "a")
	// The example is the line as typed with the sort added: one that dropped
	// --tree or --archived answered another question.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"ls", "--reverse"}, "`furrow ls --sort updated --reverse`"},
		{[]string{"ls", "--tree", "--reverse"}, "`furrow ls --tree --sort updated --reverse`"},
		{[]string{"ls", "--reverse", "--archived"}, "`furrow ls --sort updated --reverse --archived`"},
		{[]string{"ls", "-q", "title:a value:>=1", "-n3", "--reverse=true"}, "`furrow ls -q 'title:a value:>=1' -n3 --sort updated --reverse=true`"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("%v: want exit 2 with %s, got %+v", c.args, c.want, fe)
		}
	}
	mustRun(t, "ls", "--tree", "--sort", "updated", "--reverse")
	mustRun(t, "ls", "--sort", "updated", "--reverse", "--archived")
	mustRun(t, "ls", "--sort", "updated", "--reverse")
	mustRun(t, "ls", "--reverse=false")
}

// next hands out nothing from a terminal lane, so --lanes with one answered
// "(nothing actionable)" about a lane that held tasks.
func TestNextLanesRefusesATerminalLane(t *testing.T) {
	initStore(t)
	addTask(t, "parked", "--lane", "waiting")
	addTask(t, "ready", "--lane", "ready")
	for _, c := range []struct{ lanes, list string }{
		{"waiting", "`furrow ls --lane waiting`"},
		{"waiting,ready", "`furrow ls --lane waiting`"},
		{"ready,waiting,done", "`furrow ls --lane waiting,done`"},
	} {
		fe, _ := runErr(t, "next", "--lanes", c.lanes)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "terminal") || !strings.Contains(fe.Msg, c.list) {
			t.Errorf("next --lanes %s: want exit 2 naming %s, got %+v", c.lanes, c.list, fe)
			continue
		}
		if slices.Contains(fe.Candidates, "waiting") || !slices.Contains(fe.Candidates, "backlog") {
			t.Errorf("next --lanes %s: candidates = %v, want the lanes next can read", c.lanes, fe.Candidates)
		}
	}
	if fe, _ := runErr(t, "next", "--lanes", "waiting,nosuch"); fe == nil || fe.Kind != core.KindUnknownLane {
		t.Errorf("an unknown lane is still named first, got %+v", fe)
	}
	mustRun(t, "next", "--lanes", "backlog,ready")
}

// An empty --body wrote the default heading at exit 0, where every other flag
// of the two adds refuses an empty value: `--body "$X"` with X unset dropped
// the body in silence.
func TestAnEmptyBodyFlagIsRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "kept")
	for _, args := range [][]string{
		{"add", "x", "--body", ""},
		{"add", "x", "--body", " \n"},
		{"epic", "add", "x", "--body", ""},
		{"edit", id, "--body", ""},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "--body was given an empty value") {
			t.Errorf("%q: want exit 2 for the empty --body, got %+v", args, fe)
		}
	}
	for _, args := range [][]string{{"add", "--batch", "-", "--body", ""}} {
		if fe, _ := runErrIn(t, `{"title":"y"}`, args...); fe == nil || !strings.Contains(fe.Msg, "--body was given an empty value") {
			t.Errorf("%q: want exit 2 for the empty --body, got %+v", args, fe)
		}
	}
	if ids := qIDs2(t, "ls", "--all"); !slices.Equal(ids, []string{id}) {
		t.Errorf("a refused add must write nothing: %v", ids)
	}
}

// A batch line that furrow would have to guess about is refused with its line
// number, before anything is written.
func TestBatchLineRefusals(t *testing.T) {
	initStore(t)
	const good = `{"title":"first"}` + "\n"
	for _, c := range []struct{ name, line, want string }{
		{"a key written twice", `{"title":"a","title":"b"}`, `--batch line 2: the key "title" is written twice; keep one`},
		{"twice with one value", `{"title":"a","deps":["x"],"lane":"ready","deps":["x"]}`, `--batch line 2: the key "deps" is written twice`},
		{"twice by an escape", `{"title":"a","\u0074itle":"b"}`, `--batch line 2: the key "title" is written twice`},
		{"twice in a checklist entry", `{"title":"a","checklist":[{"text":"x","text":"y"}]}`, `--batch line 2: checklist entry {"text":"x","text":"y"}: the key "text" is written twice; keep one`},
		{"an empty body", `{"title":"a","body":""}`, `--batch line 2: "body" is empty; give it a value or leave the key out`},
		{"a blank body", `{"title":"a","body":" \n"}`, `--batch line 2: "body" is empty`},
		{"an empty key", `{"title":"a","key":""}`, `--batch line 2: "key" is empty; give it a value or leave the key out`},
		{"a fraction", `{"title":"a","priority":1.5}`, `--batch line 2: "priority" must be an integer, got 1.5`},
		{"past an int", `{"title":"a","priority":99999999999999999999}`, `--batch line 2: "priority" must be an integer`},
		{"a list where text goes", `{"title":["a"]}`, `--batch line 2: "title" must be a string, got ["a"]`},
		{"an entry that is not text", `{"title":"a","labels":["x",1]}`, `--batch line 2: "labels" must be a list of strings, got ["x",1]`},
		{"a checklist that is not a list", `{"title":"a","checklist":"x"}`, `--batch line 2: "checklist" must be a list of strings`},
		{"a checklist entry that is neither", `{"title":"a","checklist":[1]}`, `--batch line 2: checklist entry 1: want a string or {"text": ..., "done": true|false}`},
		{"a tick that is not a bool", `{"title":"a","checklist":[{"text":"x","done":"yes"}]}`, `--batch line 2: checklist entry {"text":"x","done":"yes"}: want a string or`},
		{"an entry quoted as typed", `{"title":"a","checklist":[{"text": "<b> & c", "done": 1}]}`, `--batch line 2: checklist entry {"text": "<b> & c", "done": 1}: want a string or`},
		{"not an object", `["a"]`, `--batch line 2: not a JSON object, one task per line: got ["a"]`},
	} {
		fe, _ := runErrIn(t, good+c.line+"\n", "add", "--batch", "-")
		if fe == nil || fe.Code != core.CodeValidation || !strings.HasPrefix(fe.Msg, c.want) {
			t.Errorf("%s: want exit 2 starting %q, got %+v", c.name, c.want, fe)
		}
	}
	if ids := qIDs2(t, "ls", "--all"); len(ids) != 0 {
		t.Errorf("a refused batch must write nothing: %v", ids)
	}
	// null is no value: the key was left out, in every field.
	if out, code := runIn(t, `{"title":"a","body":null,"key":null,"priority":null,"labels":null}`, "add", "--batch", "-"); code != 0 {
		t.Errorf("a null field reads as absent, got exit %d:\n%s", code, out)
	}
}

// Every batch field answers a value of the wrong JSON type with its own name
// and what to write, never with a Go type.
func TestBatchFieldTypeErrorsNameNoGoType(t *testing.T) {
	initStore(t)
	const text, list, whole, flag = "a string", "a list of strings", "an integer", "true or false"
	want := map[string]string{
		"key": text, "title": text, "lane": text, "assignee_repo": text, "epic": text, "body": text,
		"start": text, "due": text, "repeat": text, "follows": text,
		"priority": whole, "value": whole, "effort": whole,
		"draft": flag, "unfiled": flag,
		"labels": list, "repos": list, "deps": list, "refs": list, "checklist": list,
		"meta": "an object",
	}
	for _, f := range batchFields {
		if want[f] == "" {
			t.Errorf("batch field %q has no type in this test: add it, and check what batchWants says", f)
			continue
		}
		line := `{"title":"a","` + f + `":{"x":1}}`
		switch f {
		case "title":
			line = `{"title":{"x":1}}`
		case "meta": // an object is meta's own type
			line = `{"title":"a","meta":["x"]}`
		}
		fe, _ := runErrIn(t, line, "add", "--batch", "-")
		if fe == nil || fe.Code != core.CodeValidation || !strings.HasPrefix(fe.Msg, `--batch line 1: "`+f+`" must be `+want[f]) || strings.Contains(fe.Msg, "Go ") {
			t.Errorf("%s: want %q, got %+v", f, "must be "+want[f], fe)
		}
	}
}

// The -q of a write names the targets, and no other flag of done, move or set
// narrows them: its usage must not speak of filters it ANDs with.
func TestWriteQueryUsageNamesNoOtherFilter(t *testing.T) {
	root := newRootCmd()
	for name, other := range map[string]bool{"done": false, "move": false, "set": false, "ls": true, "next": true} {
		c, _, err := root.Find([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		usage := c.Flags().Lookup("query").Usage
		if got := strings.Contains(usage, "ANDs with the other filters"); got != other {
			t.Errorf("%s -q: speaks of other filters = %v, want %v:\n%s", name, got, other, usage)
		}
		if !strings.Contains(usage, "repeated -q ANDs the queries") {
			t.Errorf("%s -q: usage no longer says what a repeated -q does:\n%s", name, usage)
		}
	}
}
