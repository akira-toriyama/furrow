package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An empty argument gets the empty flag value's answer on every command
// (t-q5jt): exit 2, kind validation, naming the argument, with nothing
// written. `show ""` was exit 1 "names no task and no epic" behind a leading
// space, `note "" x` and `set "" …` "task not found: ", and `epic show ""`
// exit 2 in words of its own.
func TestCLIAnEmptyArgumentIsExitTwoNamingIt(t *testing.T) {
	initStore(t)
	id := addTask(t, "one", "--lane", "ready")
	epic := addEpic(t, "box")
	before := mustRun(t, "show", id)
	for _, c := range []struct {
		args  []string
		which string
	}{
		{[]string{"show", ""}, "<id> (argument 1)"},
		{[]string{"show", "  "}, "<id> (argument 1)"},
		{[]string{"note", "", "x"}, "<id> (argument 1)"},
		{[]string{"note", id, ""}, "<text> (argument 2)"},
		{[]string{"set", "", "--title", "x"}, "<id> (argument 1)"},
		{[]string{"set", id, "", "--title", "x"}, "<id> (argument 2)"},
		{[]string{"done", ""}, "<id> (argument 1)"},
		{[]string{"move", "", "ready"}, "<id> (argument 1)"},
		{[]string{"move", id, ""}, "<lane> (argument 2)"},
		{[]string{"move", "-q", "id:" + id, "", "--yes"}, "<lane> (argument 1)"},
		{[]string{"check", id, ""}, "<item-index> (argument 2)"},
		{[]string{"add", ""}, "<title> (argument 1)"},
		{[]string{"search", ""}, "<term> (argument 1)"},
		{[]string{"init", ""}, "<dir> (argument 1)"},
		{[]string{"schema", ""}, "argument 1"},
		{[]string{"epic", "show", ""}, "<epic> (argument 1)"},
		{[]string{"epic", "set", "", "--goal", "x"}, "<epic> (argument 1)"},
		{[]string{"epic", "move", epic, ""}, "<lane> (argument 2)"},
		{[]string{"config", "set", "", "x"}, "<key> (argument 1)"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.HasPrefix(fe.Msg, c.which+" is empty; pass a value — usage: `furrow ") {
			t.Errorf("%q = %+v; want exit 2, kind validation, saying %q is empty", c.args, fe, c.which)
		}
	}
	if after := mustRun(t, "show", id); after != before {
		t.Errorf("a refused call wrote:\n%s\nwant\n%s", after, before)
	}

	// The empty string is a value where a key takes one, and a command that
	// takes no argument says that first.
	mustRun(t, "config", "set", "default_repo", "")
	if fe, _ := runErr(t, "brief", ""); fe == nil || fe.Code != core.CodeValidation || strings.Contains(fe.Msg, "is empty") {
		t.Errorf(`brief "" = %+v; want brief's own refusal of an argument`, fe)
	}
}

func TestArgNames(t *testing.T) {
	for _, c := range []struct {
		use  string
		n    int
		want []string
	}{
		{"note <id> [<text>]", 2, []string{"id", "text"}},
		{"move [<id>...] <lane>", 3, []string{"id", "id", "lane"}},
		{"move [<id>...] <lane>", 1, []string{"lane"}},
		{"move <epic>... <lane>", 2, []string{"epic", "lane"}},
		{"check <id> [item-index]", 2, []string{"id", "item-index"}},
		{"show <id>", 2, []string{"id", ""}},
		{"schema [task|meta|epic|<command>|envelope|epic envelope]", 1, []string{""}},
		{"brief", 1, []string{""}},
	} {
		if got := argNames(c.use, c.n); !slices.Equal(got, c.want) {
			t.Errorf("argNames(%q, %d) = %q, want %q", c.use, c.n, got, c.want)
		}
	}
}

// An int flag reads base 10, as --batch reads the same fields (t-q5jt): pflag
// read Go's literals, so `-p 010` set 8 and `--value 010` was "value 8 is
// outside 1..5".
func TestCLIAnIntegerFlagReadsBaseTen(t *testing.T) {
	initStore(t)
	id := addTask(t, "one", "--lane", "ready")
	mustRun(t, "set", id, "-p", "010")
	if out := mustRun(t, "ls", "--json"); !strings.Contains(out, `"priority": 10,`) {
		t.Errorf("-p 010 did not set 10:\n%s", out)
	}
	mustRun(t, "set", id, "-p", "+7")
	if out := mustRun(t, "ls", "--json"); !strings.Contains(out, `"priority": 7,`) {
		t.Errorf("-p +7 did not set 7:\n%s", out)
	}
	for _, args := range [][]string{
		{"set", id, "-p", "0x10"},
		{"set", id, "-p", "0b11"},
		{"set", id, "-p", "1_000"},
		{"set", id, "-p", "0o7"},
		{"add", "x", "--value", "0x3"},
		{"ls", "-n", "0x2"},
		{"revisit", "--stale-days", "0b1"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.HasSuffix(fe.Msg, "flag: must be an integer") {
			t.Errorf("%q = %+v; want exit 2 saying it must be an integer", args, fe)
		}
	}
	if fe, _ := runErr(t, "set", id, "--value", "010"); fe == nil || !strings.Contains(fe.Msg, "value 10 is outside 1..5") {
		t.Errorf("--value 010 = %+v; want it read as 10", fe)
	}
	if fe, _ := runErr(t, "set", id, "-p", ""); fe == nil || !strings.Contains(fe.Msg, "was given an empty value") {
		t.Errorf("-p \"\" = %+v; want the empty value's own refusal", fe)
	}
}
