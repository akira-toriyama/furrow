package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The help of a command there is none of was its parent's help at exit 0, and
// a flag beside one was answered with the parent's flags: neither said that the
// command does not exist (t-7ahy).
func TestAnUnknownCommandIsRefusedWhateverStandsBesideIt(t *testing.T) {
	for _, c := range []struct {
		args        []string
		parent, sub string
		known       string
	}{
		{[]string{"dep", "--help"}, "furrow", "dep", "set"},
		{[]string{"--help", "dep"}, "furrow", "dep", "set"},
		{[]string{"help", "dep"}, "furrow", "dep", "set"},
		{[]string{"dep", "t-x", "--add", "t-y"}, "furrow", "dep", "set"},
		{[]string{"epic", "list", "--help"}, "furrow epic", "list", "ls"},
		{[]string{"help", "epic", "list"}, "furrow epic", "list", "ls"},
		{[]string{"epic", "edit", "e-x", "--body-file", "p.md"}, "furrow epic", "edit", "ls"},
		{[]string{"config", "show", "-h"}, "furrow config", "show", "set"},
	} {
		fe, stdout := runErr(t, c.args...)
		if fe == nil || fe.Kind != core.KindUnknownSubcommand || exitOf(fe) != 2 || stdout != "" {
			t.Errorf("%v: want unknown-subcommand, exit 2 and no help, got %+v and %d bytes on stdout", c.args, fe, len(stdout))
			continue
		}
		if want := `unknown subcommand "` + c.sub + `" for "` + c.parent + `"`; !strings.Contains(fe.Msg, want) || !slices.Contains(fe.Candidates, c.known) {
			t.Errorf("%v: want %s and candidate %q, got %q, %v", c.args, want, c.known, fe.Msg, fe.Candidates)
		}
	}
	// The help of what there is stays help, also right after a refused one.
	for _, args := range [][]string{{}, {"--help"}, {"help"}, {"help", "epic", "ls"}, {"epic"}, {"epic", "--help"}, {"show", "t-x", "--help"}, {"completion", "--help"}} {
		if out := mustRun(t, args...); !strings.Contains(out, "Usage:") {
			t.Errorf("%v printed no help:\n%s", args, out)
		}
	}
}

// "unknown flag: --body-file" named neither the flags there are nor the one
// that was meant (t-7ahy).
func TestAnUnknownFlagNamesTheCommandsFlags(t *testing.T) {
	for _, c := range []struct {
		args       []string
		takes      string
		candidates []string
	}{
		// The same flag with a word more, or less.
		{[]string{"note", "t-x", "--body-file", "p.md"}, "`furrow note` takes --file, ", []string{"--file"}},
		{[]string{"edit", "t-x", "--file", "p.md"}, "`furrow edit` takes --body, --body-file, ", []string{"--body-file"}},
		{[]string{"add", "x", "--add-dep", "t-y"}, "`furrow add` takes ", []string{"--dep"}},
		{[]string{"set", "t-x", "--dep", "t-y"}, "`furrow set` takes ", []string{"--add-dep"}}, // not --rm-dep
		// A slip of the hand.
		{[]string{"next", "--lane", "ready"}, "`furrow next` takes ", []string{"--lanes"}},
		{[]string{"add", "x", "--lable=y"}, "-l/--label", []string{"--label"}},
		{[]string{"ls", "-json"}, "`furrow ls` takes ", []string{"--json"}},
		// Nothing near: the list alone, and no wrong guess. --no-body is the
		// opposite of --body, and --all-repos does not do what --all does.
		{[]string{"show", "t-x", "--body"}, "`furrow show` takes ", nil},
		{[]string{"search", "x", "--all"}, "`furrow search` takes ", nil},
		{[]string{"add", "x", "--clear-assignee-repo"}, "`furrow add` takes ", nil}, // not --repo
		{[]string{"ls", "-Z"}, "`furrow ls` takes --all, ", nil},
		// Under a parent and at the root.
		{[]string{"epic", "ls", "--lable", "x"}, "`furrow epic ls` takes ", []string{"--label"}},
		{[]string{"--jsno"}, "`furrow` takes --json, --ndjson, ", []string{"--json"}},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Kind != core.KindValidation || exitOf(fe) != 2 {
			t.Errorf("%v: want validation, exit 2, got %+v", c.args, fe)
			continue
		}
		if !strings.HasPrefix(fe.Msg, "unknown ") || !strings.Contains(fe.Msg, c.takes) || strings.Contains(fe.Msg, "--help") {
			t.Errorf("%v: want the flags (%q) in the message, got %q", c.args, c.takes, fe.Msg)
		}
		if !slices.Equal(fe.Candidates, c.candidates) {
			t.Errorf("%v: candidates = %v, want %v", c.args, fe.Candidates, c.candidates)
		}
	}
	// A command's own answer to a flag stays its own.
	if fe, _ := runErr(t, "done", "-l", "x"); fe == nil || !strings.Contains(fe.Msg, "select tasks by label") || strings.Contains(fe.Msg, "takes --") {
		t.Errorf("done -l: want the advice of done alone, got %+v", fe)
	}
}

// Two flags of furrow that are two letters apart are two flags, not a slip.
func TestOneEditIsNotTwo(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"lane", "lanes", true}, {"lable", "label", true}, {"allrepos", "all-repos", true}, {"nots", "note", true},
		{"due", "dep", false}, {"start", "sort", false}, {"add-ref", "add-dep", false}, {"stat", "tats", false},
	} {
		if oneEditApart(c.a, c.b) != c.want || oneEditApart(c.b, c.a) != c.want {
			t.Errorf("oneEditApart(%q, %q) != %v", c.a, c.b, c.want)
		}
	}
}

// Most readers cut a help with `head`: in five days `furrow --help` was read
// 199 times and the command list, below everything else, came out in 8 of the
// 96 `head` reads (t-x193). So the list ends in the first 60 lines, and `add
// --help` reaches --batch in the first 80.
func TestTheHelpPutsWhatIsLookedForFirst(t *testing.T) {
	head := func(n int, args ...string) string {
		lines := strings.Split(mustRun(t, append(args, "--help")...), "\n")
		return strings.Join(lines[:min(n, len(lines))], "\n")
	}
	root, top := newRootCmd(), head(60)
	for _, c := range listedCommands(root) {
		if !strings.Contains(top, "\n  "+c.Name()+" ") || !strings.Contains(top, c.Short+"\n") {
			t.Errorf("the first 60 lines of furrow --help do not list %s", c.Name())
		}
	}
	whole := mustRun(t, "--help")
	for _, gone := range []string{"\n  help ", "\n  completion ", commandListSlot, "Available Commands"} {
		if strings.Contains(whole, gone) {
			t.Errorf("furrow --help has %q", gone)
		}
	}
	if !strings.Contains(whole, "--ndjson") {
		t.Error("furrow --help no longer lists the global flags")
	}
	if add := head(80, "add"); !strings.Contains(add, "With --batch <file|->") || !strings.Contains(add, "inside the batch is exit 2 and writes nothing.") {
		t.Error("the first 80 lines of furrow add --help do not hold the --batch paragraphs")
	}
}
