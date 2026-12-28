package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// A wrong number of arguments says what the command takes: cobra's count,
// then the command's usage line. The exit code and the kind stay what they
// were.
func TestCLIAWrongArgumentCountNamesTheUsage(t *testing.T) {
	initStore(t)
	for _, c := range []struct {
		args  []string
		count string
		usage string
	}{
		{[]string{"search"}, "requires at least 1 arg(s), only received 0", "furrow search <term> [flags]"},
		{[]string{"config", "set", "mode"}, "accepts 2 arg(s), received 1", "furrow config set <key> <value> [flags]"},
		{[]string{"move", "-q", "lane:ready"}, "requires at least 1 arg(s), only received 0", "furrow move [<id>...] <lane> [flags]"},
		{[]string{"edit"}, "accepts 1 arg(s), received 0", "furrow edit <id> [flags]"},
		{[]string{"epic", "done"}, "accepts 1 arg(s), received 0", "furrow epic done <epic> [flags]"},
		{[]string{"epic", "done", "e-0001", "e-0002"}, "accepts 1 arg(s), received 2", "furrow epic done <epic> [flags]"},
		{[]string{"brief", "extra"}, `unknown command "extra" for "furrow brief"`, "furrow brief [flags]"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != 2 || fe.Kind != core.KindValidation {
			t.Errorf("%v: want exit 2, kind validation, got %+v", c.args, fe)
			continue
		}
		if want := c.count + " — usage: `" + c.usage + "`"; fe.Msg != want {
			t.Errorf("%v:\n got %q\nwant %q", c.args, fe.Msg, want)
		}
	}
}

// The commands that take ids OR a -q selection print their ids as optional,
// so cobra's "requires at least N" beside that usage line would contradict
// it. A call that names no task is told the two ways to name one, and `move`
// that the lane comes last. `move <id>` and `done` are calls t-cedb measured.
func TestCLIACallThatNamesNoTaskIsToldHowToNameOne(t *testing.T) {
	initStore(t)
	id := addTask(t, "one", "--lane", "ready")
	for _, c := range []struct {
		args []string
		says string
		use  string
	}{
		{[]string{"done"}, "`done` names no task: pass ids, or select with -q '<query>'", "furrow done [<id>...] [flags]"},
		{[]string{"set", "--lane", "ready"}, "`set` names no task: pass ids, or select with -q '<query>'", "furrow set [<id>...] [flags]"},
		{[]string{"move", id}, "`move` takes the tasks and then the lane: ids before <lane>, or a -q '<query>' selection", "furrow move [<id>...] <lane> [flags]"},
		{[]string{"move"}, "`move` takes the tasks and then the lane", "furrow move [<id>...] <lane> [flags]"},
		// --yes=false is no --yes: these exited 0 with nothing said (t-yp8r).
		{[]string{"done", "--yes=false"}, "`done` names no task: pass ids, or select with -q '<query>'", "furrow done [<id>...] [flags]"},
		{[]string{"set", "--yes=false", "--value", "3"}, "`set` names no task: pass ids, or select with -q '<query>'", "furrow set [<id>...] [flags]"},
		{[]string{"move", "--yes=false", "ready"}, "`move` takes the tasks and then the lane", "furrow move [<id>...] <lane> [flags]"},
		// --yes with no ids names no task either: "explicit ids apply directly
		// … drop --yes" answered ids that were never given (t-q5jt).
		{[]string{"done", "--yes"}, "`done` names no task: pass ids, or select with -q '<query>'", "furrow done [<id>...] [flags]"},
		{[]string{"set", "--yes", "--value", "3"}, "`set` names no task: pass ids, or select with -q '<query>'", "furrow set [<id>...] [flags]"},
		{[]string{"move", "ready", "--yes"}, "`move` names no task: pass ids, or select with -q '<query>'", "furrow move [<id>...] <lane> [flags]"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != 2 || fe.Kind != core.KindValidation {
			t.Errorf("%v: want exit 2, kind validation, got %+v", c.args, fe)
			continue
		}
		if !strings.HasPrefix(fe.Msg, c.says) || !strings.HasSuffix(fe.Msg, " — usage: `"+c.use+"`") || strings.Contains(fe.Msg, "arg(s)") {
			t.Errorf("%v: got %q, want it to open %q and end with the usage line %q", c.args, fe.Msg, c.says, c.use)
		}
	}
}

// An unquoted note arrives as its words, and a second id arrives the same
// way. The refusal names what the two slots are and says to quote — neither
// of which the count or the usage line says — and writes nothing.
func TestCLIANoteWithTooManyArgumentsIsToldItsTwoSlots(t *testing.T) {
	initStore(t)
	id := addTask(t, "one", "--lane", "ready")
	other := addTask(t, "two", "--lane", "ready")
	for _, args := range [][]string{
		{"note", id, "fixed", "the", "bug"},
		{"note", id, other, "fixed the bug"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != 2 || fe.Kind != core.KindValidation {
			t.Fatalf("%v: want exit 2, kind validation, got %+v", args, fe)
		}
		for _, want := range []string{
			fmt.Sprintf("one id and the text as one argument, received %d arguments", len(args)-1),
			"quote a text that has spaces: `furrow note <id> \"<text>\"`",
		} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("%v: the refusal %q does not say %q", args, fe.Msg, want)
			}
		}
	}
	for _, task := range []string{id, other} {
		if got := mustRun(t, "show", task); strings.Contains(got, "fixed") {
			t.Errorf("a refused note was written to %s:\n%s", task, got)
		}
	}
}

// The usage line is installed over the whole tree, not per command: every
// validator's refusal, for any count from none to five, either carries its
// command's usage line or is a sentence the command wrote itself (a
// *core.Error). A command added later is held to it by being in the tree.
func TestEveryArgumentRefusalNamesTheUsage(t *testing.T) {
	initStore(t)
	checked := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		if c.Args == nil {
			return
		}
		for n := 0; n <= 5; n++ {
			args := make([]string, n)
			for i := range args {
				args[i] = "x"
			}
			err := c.Args(c, args)
			if err == nil {
				continue
			}
			if own := core.AsError(err); own != nil {
				// The command's own sentence comes back as it was written.
				if err.Error() != own.Error() {
					t.Errorf("%s with %d argument(s): its own refusal %q came back wrapped as %q", c.CommandPath(), n, own, err)
				}
				continue
			}
			checked++
			if want := " — usage: `" + c.UseLine() + "`"; !strings.HasSuffix(err.Error(), want) {
				t.Errorf("%s with %d argument(s): %q does not end %q", c.CommandPath(), n, err, want)
			}
		}
	}
	walk(newRootCmd())
	if checked < 100 {
		t.Errorf("only %d refusals were checked; the walk no longer reaches the tree", checked)
	}
}
