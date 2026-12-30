package cli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// valueFlags is every flag that takes a value, by command, with a call of that
// command the flag can be added to ("T" is a task and "E" an epic of the test's
// board). An empty value means something on none of them; a flag where it does
// goes in a table of its own here, with the reason.
var valueFlags = map[string]struct{ call, flags string }{
	"add":         {"new", "assignee-repo batch body body-file check dep due effort epic follows label lane meta priority ref repeat repo start value"},
	"ls":          {"", "epic label lane limit query repo sort"},
	"show":        {"T", "section"},
	"next":        {"", "epic label lanes limit query repo"},
	"brief":       {"", "epic label limit repo stale-days"},
	"revisit":     {"", "epic label lane limit query repo stale-days"},
	"search":      {"one", "epic label lane limit query repo"},
	"stats":       {"", "epic label lane query repo since until"},
	"edit":        {"T --body x", "body body-file expect-updated replace section"},
	"note":        {"T x", "after before file section"},
	"done":        {"", "note query"},
	"move":        {"backlog", "note query"},
	"set":         {"--value 3", "add-dep add-label add-ref add-repo after assignee-repo before due due-shift effort epic follows lane meta note priority query repeat rm-dep rm-label rm-meta rm-ref rm-repo start title value"},
	"check":       {"T 0", "add reword"},
	"epic add":    {"new", "anchor body body-file goal label lane meta"},
	"epic ls":     {"", "label lane limit repo"},
	"epic show":   {"E", "section"},
	"epic search": {"one", "epic label lane limit repo"},
	"epic set":    {"E", "add-dep add-label anchor goal meta rm-dep rm-label rm-meta successor title"},
	"epic move":   {"E someday", "activate note"},
	"epic done":   {"E", "activate note"},
	"apply":       {"--on merge", "on open-lane source text-file"},
	"sync":        {"", "include-body message"},
	"archive":     {"", "older-than repo"},
	"lint":        {"", "code exclude-code severity"},
	"config init": {"", "path scope"},
	"config set":  {"--user k v", "board"},
}

// eachFlag calls f with every flag a command defines, help and completion
// aside.
func eachFlag(root *cobra.Command, f func(path string, cmd *cobra.Command, fl *pflag.Flag)) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		_, path := topLevel(c)
		c.LocalFlags().VisitAll(func(fl *pflag.Flag) { f(path, c, fl) })
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	for _, c := range root.Commands() {
		walk(c)
	}
}

// Every flag that takes a value refuses an empty one: exit 2, in one wording
// that names the flag, with nothing written. The value is most often an unset
// shell variable, and an answer to the call without the flag is an answer to
// another question (`ls -e ”` listed every epic's tasks, `done -q ” --yes`
// closed the scope).
func TestEveryFlagRefusesAnEmptyValue(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "one epic")
	task := addTask(t, "one", "-e", epic, "--check", "item")
	before := boardBytes(t, os.Getenv(app.EnvDir))

	defined := map[string][]string{}
	eachFlag(newRootCmd(), func(path string, _ *cobra.Command, f *pflag.Flag) {
		if f.NoOptDefVal == "" {
			defined[path] = append(defined[path], f.Name)
		}
	})
	for path, names := range defined {
		if want := strings.Fields(valueFlags[path].flags); !slices.Equal(names, want) {
			t.Errorf("`%s` takes a value on %v, and the table has %v: add the flag to valueFlags", path, names, want)
		}
	}
	for path, row := range valueFlags {
		for _, name := range strings.Fields(row.flags) {
			call := strings.Fields(path + " " + strings.NewReplacer("T", task, "E", epic).Replace(row.call))
			for _, empty := range []string{"", " \n"} {
				args := append(slices.Clone(call), "--"+name, empty)
				fe, _ := runErr(t, args...)
				if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "--"+name+" was given an empty value; ") {
					t.Errorf("%q: want exit 2 naming the empty --%s, got %+v", args, name, fe)
				}
			}
		}
	}
	if boardBytes(t, os.Getenv(app.EnvDir)) != before {
		t.Error("a refused call wrote the board")
	}
}

// One empty occurrence is refused wherever it stands: pflag's string slice
// drops it, so `--add-label a --add-label "$B"` added a alone and said nothing,
// and a plain flag keeps the last one given.
func TestAnEmptyValueIsRefusedBesideAnother(t *testing.T) {
	initStore(t)
	id := addTask(t, "one")
	for _, args := range [][]string{
		{"set", id, "--add-label", "a", "--add-label", ""},
		{"set", id, "--due", "", "--due", "2026-01-31"},
		{"ls", "-q", "is:open", "-q", ""},
		{"ls", "--lane", "inbox", "--lane", ""},
	} {
		if fe, _ := runErr(t, args...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "was given an empty value") {
			t.Errorf("%q: want exit 2, got %+v", args, fe)
		}
	}
	if got := mustRun(t, "--json", "show", id); !strings.Contains(got, `"labels": []`) || !strings.Contains(got, `"due": null`) {
		t.Errorf("a refused set wrote the task:\n%s", got)
	}
}

// A comma-separated value of commas alone names nothing either: `--lane
// "$A,$B"` with both unset read every lane. A trailing comma beside a value is
// still only punctuation, and a comma is text to a flag that takes text.
func TestCommasAloneAreAnEmptyList(t *testing.T) {
	initStore(t)
	id := addTask(t, "one")
	for _, args := range [][]string{
		{"ls", "--lane"}, {"ls", "-l"}, {"next", "--lanes"}, {"epic", "ls", "--lane"}, {"lint", "--code"}, {"lint", "--exclude-code"},
		{"set", id, "--add-label"}, {"set", id, "--rm-dep"}, {"archive", "-r"}, {"sync", "--include-body"},
	} {
		for _, commas := range []string{",", " , "} {
			if fe, _ := runErr(t, append(slices.Clone(args), commas)...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "was given an empty value") {
				t.Errorf("%v %q: want exit 2, got %+v", args, commas, fe)
			}
		}
	}
	mustRun(t, "ls", "--lane", "inbox,")
	mustRun(t, "set", id, "--title", ",")

	eachFlag(newRootCmd(), func(path string, _ *cobra.Command, f *pflag.Flag) {
		if strings.Contains(f.Usage, "comma-separated") && !commaSeparated(f) {
			t.Errorf("%s --%s says it is comma-separated: name it in commaSeparated", path, f.Name)
		}
	})
}

// Space around a comma is punctuation on every flag that splits on one:
// `epic set --add-dep 'alpha, beta'` was refused over an epic named " beta",
// and `set --add-label 'a, b'` stored the label " b". Space inside a member
// stays, and a blank member is still refused (requireNonBlank).
func TestSpaceAroundACommaIsDropped(t *testing.T) {
	eachFlag(newRootCmd(), func(path string, _ *cobra.Command, f *pflag.Flag) {
		if f.Value.Type() != "stringSlice" {
			return
		}
		for _, s := range []string{"a, b c ,d", " e"} {
			if err := f.Value.Set(s); err != nil {
				t.Errorf("%s --%s %q: %v", path, f.Name, s, err)
			}
		}
		if got, want := f.Value.(pflag.SliceValue).GetSlice(), []string{"a", "b c", "d", "e"}; !slices.Equal(got, want) {
			t.Errorf("%s --%s reads %q, want %q", path, f.Name, got, want)
		}
	})

	initStore(t)
	alpha, beta, gamma := addEpic(t, "alpha"), addEpic(t, "beta"), addEpic(t, "gamma")
	mustRun(t, "epic", "set", gamma, "--add-dep", "alpha, beta")
	if got := mustRun(t, "--json", "epic", "show", gamma); !strings.Contains(got, alpha) || !strings.Contains(got, beta) {
		t.Errorf("gamma waits on both epics:\n%s", got)
	}
	id := addTask(t, "one", "-l", "x, two words")
	for _, args := range [][]string{
		{"ls", "-l", "zz, two words"}, {"ls", "--lane", "ready, inbox"}, {"next", "--all-epics", "--lanes", "ready, inbox"},
	} {
		if got := mustRun(t, args...); !strings.Contains(got, id) {
			t.Errorf("%q does not list %s:\n%s", args, id, got)
		}
	}
	mustRun(t, "lint", "--code", "dep-cycle, due-overdue", "--exclude-code", "dep-cycle, due-overdue")
	if fe, _ := runErr(t, "set", id, "--add-label", "a, "); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "a blank value is not allowed") {
		t.Errorf("a blank member: want exit 2, got %+v", fe)
	}
}

// A line break in a comma-separated value is refused on every such flag, in
// quotes too: pflag's string slice reads the first line alone, so
// `--add-label "$(command)"` added the first line of the output, dropped the
// rest and exited 0. One at an end drops nothing, and is space like any other.
func TestALineBreakInAListIsRefused(t *testing.T) {
	eachFlag(newRootCmd(), func(path string, _ *cobra.Command, f *pflag.Flag) {
		if f.Value.Type() != "stringSlice" {
			return
		}
		for _, s := range []string{"a\nb", "a\r\nb", "a,\nb", "a\n\nb,c", "\"a\nb\",c"} {
			fe := core.AsError(f.Value.Set(s))
			if fe == nil || fe.Code != core.CodeValidation || fe.Msg != flagSpelling(f)+" was given more than one line; pass its values on one line, separated by commas" {
				t.Errorf("%s --%s %q: want a validation error, got %+v", path, f.Name, s, fe)
			}
		}
		if err := f.Value.Set("\na, b\r\n"); err != nil {
			t.Errorf("%s --%s: a line break at an end: %v", path, f.Name, err)
		}
		if got, want := f.Value.(pflag.SliceValue).GetSlice(), []string{"a", "b"}; !slices.Equal(got, want) {
			t.Errorf("%s --%s reads %q, want %q: a refused value left nothing", path, f.Name, got, want)
		}
	})

	initStore(t)
	id := addTask(t, "one")
	fe, _ := runErr(t, "set", id, "--add-label", "a\nb")
	if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "--add-label was given more than one line") {
		t.Errorf("want validation (exit 2), got %+v", fe)
	}
	if got := mustRun(t, "--json", "show", id); !strings.Contains(got, `"labels": []`) {
		t.Errorf("a refused set wrote the task:\n%s", got)
	}
}

// What the refusal tells the caller to do has to exist: every entry of
// emptyRemedies is about a flag some command has, and a --flag it offers is one
// of that command's.
func TestEmptyRemediesNameRealFlags(t *testing.T) {
	used := map[string]bool{}
	eachFlag(newRootCmd(), func(path string, cmd *cobra.Command, f *pflag.Flag) {
		if f.NoOptDefVal != "" {
			return
		}
		key := path + " --" + f.Name
		if _, own := emptyRemedies[key]; !own {
			key = "--" + f.Name
		}
		used[key] = true
		remedy := emptyRemedy(cmd, f)
		outside, _, _ := strings.Cut(remedy, "`") // a quoted command has flags of its own
		for _, w := range strings.FieldsFunc(outside, func(r rune) bool { return r == ' ' || r == '(' || r == ')' }) {
			if name, ok := strings.CutPrefix(w, "--"); ok && cmd.Flags().Lookup(name) == nil {
				t.Errorf("%s: the remedy %q offers --%s, which `%s` does not have", key, remedy, name, path)
			}
		}
	})
	for key := range emptyRemedies {
		if !used[key] {
			t.Errorf("emptyRemedies[%q] is about no flag", key)
		}
	}
}

// The wrapper that refuses an empty value hides a flag's own type from pflag
// and cobra: --help must not print an empty default, and a repeatable flag
// must still complete after its first use.
func TestFlagsStillReadAsTheirOwnType(t *testing.T) {
	eachFlag(newRootCmd(), func(path string, cmd *cobra.Command, f *pflag.Flag) {
		if strings.Contains(f.Value.Type(), "Slice") || strings.Contains(f.Value.Type(), "Array") {
			if _, ok := f.Value.(cobra.SliceValue); !ok {
				t.Errorf("%s --%s: a repeatable flag must be a cobra.SliceValue", path, f.Name)
			}
		}
		if usage := cmd.LocalFlags().FlagUsages(); strings.Contains(usage, "(default [])") {
			t.Errorf("%s --help prints an empty default:\n%s", path, usage)
		}
	})
}
