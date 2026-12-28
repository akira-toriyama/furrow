package cli

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Every row of the word tables is typed, and what it answers is checked
// against the command tree: a command or a flag renamed under a row would
// leave it naming nothing. None of the words is a name v11 had: a removed
// spelling is an ordinary unknown one (TestRemovedEpicSpellingsAreUnknown).
func TestEveryOtherWordNamesWhatThereIs(t *testing.T) {
	root := newRootCmd()
	exists := func(line string) {
		t.Helper()
		words := strings.Fields(line)
		c, rest, err := root.Find(words[1:])
		if words[0] != "furrow" || err != nil || !c.Runnable() || c.HasSubCommands() {
			t.Errorf("%q names no command", line)
			return
		}
		c.InitDefaultHelpFlag()
		for _, w := range rest {
			if name, ok := strings.CutPrefix(w, "--"); ok && c.Flags().Lookup(name) == nil {
				t.Errorf("%q: `%s` has no --%s", line, c.CommandPath(), name)
			}
		}
	}
	refused := func(args []string, kind string, want []string) {
		t.Helper()
		fe, stdout := runErr(t, args...)
		if fe == nil || fe.Kind != kind || exitOf(fe) != 2 || stdout != "" || !slices.Equal(fe.Candidates, want) {
			t.Errorf("%q = %+v, want kind %s with candidates %q", args, fe, kind, want)
			return
		}
		for _, w := range want {
			if !strings.Contains(fe.Msg, "did you mean ") || !strings.Contains(fe.Msg, w) {
				t.Errorf("%q does not name %q: %s", args, w, fe.Msg)
			}
		}
	}
	for _, word := range slices.Sorted(maps.Keys(commandWords)) {
		line := "furrow " + commandWords[word]
		exists(line)
		refused([]string{word, "t-x", "--json"}, core.KindUnknownSubcommand, []string{line})
		refused([]string{"task", word, "t-x"}, core.KindUnknownSubcommand, []string{line})
	}
	for _, path := range slices.Sorted(maps.Keys(commandLines)) {
		lines := furrowLines(commandLines[path])
		for _, l := range lines {
			exists(l)
		}
		refused(append(strings.Fields(path), "t-x"), core.KindUnknownSubcommand, lines)
	}
	for _, key := range slices.Sorted(maps.Keys(flagLines)) {
		lines := furrowLines(flagLines[key])
		for _, l := range lines {
			exists(l)
		}
		refused(strings.Fields(key), core.KindValidation, lines)
	}
	for _, c := range []struct {
		args string
		want string
	}{
		{"set t-x --status done", "--lane"}, {"add x --status ready", "--lane"},
		{"set t-x --depends-on t-y", "--add-dep"}, {"add x --depends-on t-y", "--dep"},
		{"set t-x --blocked-by t-y", "--add-dep"}, {"add x --blocked-by t-y", "--dep"},
		{"add x --description y", "--body"}, {"add x --message y", "--body"}, {"add x -m y", "--body"},
		{"done t-x -m y", "--note"}, {"epic done e-x --message y", "--note"},
		{"rm t-x -f", "--force"}, {"rm t-x -y", "--yes"}, {"epic rm e-x -f", "--force"},
		{"set t-x --remove-label y", "--rm-label"}, {"set t-x --remove-dep t-y", "--rm-dep"}, {"epic set e-x --remove-label y", "--rm-label"},
	} {
		refused(strings.Fields(c.args), core.KindValidation, []string{c.want})
	}
	// Another command's line through a flag's other word, and none for what the
	// command does not have.
	refused([]string{"set", "t-x", "--description", "y"}, core.KindValidation, furrowLines(flagLines["set --body"]))
	refused([]string{"epic", "set", "e-x", "--status", "active"}, core.KindValidation, furrowLines(flagLines["epic set --lane"]))
	refused([]string{"epic", "set", "e-x", "--remove-repo", "o/r"}, core.KindValidation, nil)
	refused([]string{"add", "x", "--remove-label", "y"}, core.KindValidation, nil) // not --label

	// A slip of one letter, and what is no slip.
	for typed, want := range map[string][]string{
		"addd": {"furrow add"}, "nte": {"furrow note"}, "Lint": {"furrow lint"}, "serach": {"furrow search"},
		"epic serach": {"furrow epic search"}, "ad": nil, "bogus": nil, "epic next": nil, "config list": nil,
	} {
		refused(strings.Fields(typed), core.KindUnknownSubcommand, want)
	}
	for _, gone := range []string{"claim", "release", "boards", "epic activate", "epic deactivate", "epic reopen", "config path"} {
		word := gone[strings.LastIndex(gone, " ")+1:]
		if commandWords[word] != "" || commandLines[gone] != nil {
			t.Errorf("the tables have %q, a command of v11", gone)
		}
	}
}

// cobra's own sentence names the flags without their dashes ("if any flags in
// the group [epic unfiled] are set …"). Every group there is gets furrow's.
func TestFlagsThatExcludeEachOtherAreNamedAsTyped(t *testing.T) {
	groups := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		seen := map[string]bool{}
		c.Flags().VisitAll(func(f *pflag.Flag) {
			for _, group := range f.Annotations["cobra_annotation_mutually_exclusive"] {
				if seen[group] {
					continue
				}
				seen[group] = true
				groups++
				names := strings.Fields(group)
				slices.Sort(names)
				_, path := topLevel(c)
				args := strings.Fields(path)
				for range strings.Count(c.Use, "<") {
					args = append(args, "x")
				}
				for i, name := range names {
					if c.Flags().Lookup(name).NoOptDefVal != "" {
						args = append(args, "--"+name)
					} else {
						args = append(args, "--"+name, "1")
					}
					names[i] = "--" + name
				}
				last := len(names) - 1
				want := strings.Join(names[:last], ", ") + " and " + names[last] + " cannot be used together; pass one of them"
				if fe, _ := runErr(t, args...); fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindValidation || fe.Msg != want {
					t.Errorf("%q = %+v, want %q", args, fe, want)
				}
			}
		})
	}
	walk(newRootCmd())
	if groups < 20 {
		t.Errorf("found %d groups: is cobra's annotation renamed?", groups)
	}
}

// The refusals that know the whole line print it, with what was typed beside
// the mistake.
func TestARefusalPrintsTheLineToPaste(t *testing.T) {
	initStore(t)
	id := addTask(t, "one", "--lane", "ready")
	epic := addEpicIn(t, "an epic", "me/r1")
	before := boardFiles(t)
	for _, c := range []struct {
		args []string
		line string
	}{
		// An id needs no repo scope; the wrong flag typed most.
		{[]string{"show", id, "-r", "furrow", "--no-body"}, "furrow show " + id + " --no-body"},
		{[]string{"--json", "show", "--repo=o/r", id}, "furrow --json show " + id},
		{[]string{"note", id, "-r", "o/r", "two words"}, "furrow note " + id + " 'two words'"},
		{[]string{"show", id, "-repo", "o/r"}, "furrow show " + id},
		{[]string{"show", "-repo=o/r", id}, "furrow show " + id},
		{[]string{"show", id, "-all-repos"}, "furrow show " + id},
		{[]string{"epic", "show", epic, "--all-repos"}, "furrow epic show " + epic},
		// move takes the lane last, and by no flag.
		{[]string{"move", id, "--lane", "done", "--note", "it's"}, `furrow move ` + id + ` --note 'it'\''s' done`},
		{[]string{"move", id, "-lane", "done"}, "furrow move " + id + " done"},
		{[]string{"move", "--lane=done", id}, "furrow move " + id + " done"},
		{[]string{"move", "-q", "lane:ready", "--lane", "done", "--yes"}, "furrow move -q lane:ready --yes done"},
		{[]string{"epic", "move", epic, "--lane", "achieved"}, "furrow epic move " + epic + " achieved"},
		{[]string{"move", "--lane", "done"}, "furrow move <id> <lane>"},
		// check's modes are flags.
		{[]string{"check", id, "write tests"}, "furrow check " + id + " --add 'write tests'"},
		{[]string{"check", id, "write", "tests"}, "furrow check " + id + " --add 'write tests'"},
		{[]string{"check", id, "add", "write tests"}, "furrow check " + id + " --add 'write tests'"},
		{[]string{"--json", "check", id, "write tests"}, "furrow check " + id + " --add 'write tests' --json"},
		{[]string{"check", id, "rm", "2"}, "furrow check " + id + " 2 --rm"},
		{[]string{"check", id, "2", "off"}, "furrow check " + id + " 2 --off"},
		{[]string{"check", id, "reword", "1", "new", "text"}, "furrow check " + id + " 1 --reword 'new text'"},
		// A switch takes its value after `=` alone.
		{[]string{"ls", "--all", "false"}, "furrow ls --all=false"},
		{[]string{"show", id, "--no-body", "False", "--json"}, "furrow show " + id + " --no-body=False --json"},
		{[]string{"move", id, "done", "--yes", "false"}, "furrow move " + id + " done --yes=false"},
		{[]string{"add", "a b", "--draft", "false"}, "furrow add 'a b' --draft=false"},
		{[]string{"add", "--draft", "true", "a b"}, "furrow add --draft=true 'a b'"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindValidation || !slices.Equal(fe.Candidates, []string{c.line}) || !strings.Contains(fe.Msg, "`"+c.line+"`") {
			t.Errorf("%q = %+v, want the line %s", c.args, fe, c.line)
		}
	}
	// The lane first: the candidates of that kind stay the lanes.
	for _, c := range []struct {
		args []string
		line string
	}{
		{[]string{"move", "done", id}, "furrow move " + id + " done"},
		{[]string{"move", "done", "--note", "x y", id}, "furrow move --note 'x y' " + id + " done"},
		{[]string{"epic", "move", "achieved", epic}, "furrow epic move " + epic + " achieved"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindUnknownLane || !strings.HasSuffix(fe.Msg, "the lane goes last: `"+c.line+"`") || slices.Contains(fe.Candidates, c.line) {
			t.Errorf("%q = %+v, want the line %s", c.args, fe, c.line)
		}
	}
	if fe, _ := runErr(t, "move", id, id); fe == nil || strings.Contains(fe.Msg, "goes last") {
		t.Errorf("a move with no lane in it has no line to print, got %+v", fe)
	}
	// No line: two ticks, an index beside a mode, `epic set`, where -r asks for
	// a write, `set`'s own answer, and an -r that stands before the id alone.
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"check", id, "0", "1"}, "received 3"},
		{[]string{"check", id, "--rm", "x"}, `item-index must be an integer, got "x"`},
		{[]string{"epic", "set", epic, "-r", "o/r"}, "`furrow epic set` takes "},
		{[]string{"set", id, "-r", "o/r"}, "attach a repo with --add-repo"},
		{[]string{"rm", "-r", id}, "so drop the flag"},
	} {
		if fe, _ := runErr(t, c.args...); fe == nil || !strings.Contains(fe.Msg, c.says) || len(fe.Candidates) != 0 {
			t.Errorf("%q = %+v, want %q and no candidates", c.args, fe, c.says)
		}
	}
	if !sameFiles(before, boardFiles(t)) {
		t.Error("a refused line wrote the board")
	}
	// A lone `false` is a text like any other, and so is a flag's value.
	mustRun(t, "search", "--regex", "false")
	mustRun(t, "add", "--draft", "false")
	mustRun(t, "done", id, "--note", "false")
}

// `add -json` was told to add a `--`, which files a task with the title
// "-json". A word that is no flag of the command keeps that advice.
func TestADashShortOfAFlagIsNoTitle(t *testing.T) {
	initStore(t)
	id := addTask(t, "one")
	for _, args := range [][]string{{"add", "-json"}, {"note", id, "-json"}, {"epic", "add", "-ndjson"}, {"search", "-json"}} {
		want := "-" + args[len(args)-1]
		if fe, _ := runErr(t, args...); fe == nil || !slices.Equal(fe.Candidates, []string{want}) || strings.Contains(fe.Msg, "separator") {
			t.Errorf("%q = %+v, want %s named and no `--`", args, fe, want)
		}
	}
	for _, args := range [][]string{{"add", "-webkit"}, {"add", "-stdin"}} {
		if fe, _ := runErr(t, args...); fe == nil || !strings.Contains(fe.Msg, "needs a `--` separator") {
			t.Errorf("%q = %+v, want the `--` separator named", args, fe)
		}
	}
}

// pflag reads `-lane ready` as -l "ane" and an argument `ready`: `add` made a
// task with a wrong title and label at exit 0, and other commands answered for
// something that was not typed.
func TestALongFlagWithOneDashIsRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "one")
	epic := addEpicIn(t, "an epic", "me/r1")
	before := boardFiles(t)
	for _, c := range []struct {
		args []string
		flag string
	}{
		{[]string{"add", "x y", "-lane", "ready"}, "--lane"},
		{[]string{"add", "x y", "-lane=ready"}, "--lane"},
		{[]string{"add", "-label", "bug", "x y"}, "--label"},
		{[]string{"add", "x y", "-epic", epic}, "--epic"},
		{[]string{"add", "x y", "--body", "-", "-repo", "o/r"}, "--repo"},
		{[]string{"add", "x y", "-priority", "5"}, "--priority"}, // fails in the parse: "riority" is no integer
		{[]string{"set", id, "-epic", epic}, "--epic"},
		{[]string{"ls", "-lane", "ready"}, "--lane"},
		{[]string{"epic", "ls", "-limit", "3"}, "--limit"},
		{[]string{"sync", "-message", "hi"}, "--message"},
		{[]string{"done", id, "-q", "lane:ready", "-yes"}, "--yes"},
		{[]string{"show", id, "-help"}, "--help"},
	} {
		fe, stdout := runErr(t, c.args...)
		if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindValidation || stdout != "" || !slices.Equal(fe.Candidates, []string{c.flag}) || !strings.Contains(fe.Msg, "did you mean "+c.flag+"?") {
			t.Errorf("%q = %+v, want %s named", c.args, fe, c.flag)
		}
	}
	if !sameFiles(before, boardFiles(t)) {
		t.Error("a refused line wrote the board")
	}
	// Not a flag's name behind a short flag, a flag's value, a text after `--`.
	bug := addTask(t, "x y", "-lbug", "-l", "wip")
	if got := mustRun(t, "ls", "-lbug", "--json"); !strings.Contains(got, bug) {
		t.Errorf("-lbug is -l bug, and ls -lbug has no %s:\n%s", bug, got)
	}
	mustRun(t, "set", bug, "--title", "-lane")
	mustRun(t, "add", "--", "-lane")
}

func TestAPriorityInWordsIsToldWhichWayItCounts(t *testing.T) {
	initStore(t)
	id := addTask(t, "one")
	fe, _ := runErr(t, "set", id, "--priority", "high")
	if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "the lower it is, the higher up") || !strings.Contains(fe.Msg, "--before <id>") {
		t.Errorf("set --priority high = %+v", fe)
	}
	if fe, _ := runErr(t, "add", "x", "-p", "high"); fe == nil || !strings.Contains(fe.Msg, "the lower it is") || strings.Contains(fe.Msg, "--before") {
		t.Errorf("add -p high = %+v, want no flag that add does not have", fe)
	}
	if fe, _ := runErr(t, "set", id, "--value", "high"); fe == nil || !strings.HasSuffix(fe.Msg, "must be an integer") {
		t.Errorf("set --value high = %+v", fe)
	}
}
