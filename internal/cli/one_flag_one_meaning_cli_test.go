package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// A long flag name means one thing on every command that carries it
// (t-dv7h): `sync --body` took ids where `add --body` takes the markdown,
// `apply --body-file` and `apply --ref` named the PR text and its source
// where add names the task's own body file and ref, and a transition's word
// was --note on `done` and --reason on the epic commands. The renamed
// spellings are gone, with no alias.
func TestTheRenamedFlagsAreGone(t *testing.T) {
	initStore(t)
	box := addEpic(t, "epic")
	for _, args := range [][]string{
		{"sync", "--body", "t-x"},
		{"sync", "-b", "t-x"},
		{"apply", "--on", "merge", "--body-file", "-"},
		{"apply", "--on", "merge", "--ref", "x#1"},
		{"epic", "move", box, "active", "--reason", "why"},
		{"epic", "move", box, "someday", "--reason", "why"},
		{"epic", "done", box, "--reason", "why"},
	} {
		if fe, _ := runErr(t, args...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "unknown") {
			t.Errorf("%v: want exit 2 for an unknown flag, got %+v", args, fe)
		}
	}
	if body := readBody(t, box); strings.Contains(body, "why") {
		t.Errorf("a refused flag wrote the epic's body:\n%s", body)
	}
}

// sharedFlagTypes names every long flag that does NOT have one Go type on all
// its commands: the types it has, and the reason one name holds them.
// Everything else is held to one type and one shorthand: the type is what the
// value IS (an id list is not a markdown string), so a second type under one
// name is a second meaning. The types are pinned exactly, so a third one
// under an excepted name fails as a first one under any other name does.
var sharedFlagTypes = map[string]struct{ types, why string }{
	// A write's field flag WRITES the field and a read's FILTERS by it
	// (t-d5pq) — the one split of meaning the CLI keeps, and the same four
	// fields each time. The reads register through addFilterFlags.
	"label": {"stringArray stringSlice", "add / epic add attach labels (comma list); a read filters by them (repeatable, comma = OR)"},
	"repo":  {"stringArray stringSlice", "add attaches repos and archive sweeps several (comma list); a read scopes to one"},
	"lane":  {"string stringArray", "add / epic add / set write one lane; a read filters by several"},
	"epic":  {"string stringArray", "add / set file under one epic; a read of tasks takes one epic (a list, so a repeat is refused by name) and epic search names several epics"},
	// One meaning, two value grammars: a task dep is an id (no comma inside),
	// an epic dep is a reference that may be a title substring holding one.
	"add-dep": {"stringArray stringSlice", "set takes task ids (comma-separated); epic set takes epic references (verbatim, repeated)"},
	"rm-dep":  {"stringArray stringSlice", "as add-dep"},
	// One meaning, the section of the body under a heading, named one way
	// (core.FindSection): a read prints several, a write goes to one.
	"section": {"string stringArray", "show / epic show print several sections; note and edit write to one"},
}

// sharedFlagWordings counts, for every long flag whose usage line is not the
// same on all its commands, how many distinct lines it has today. The lines
// differ where the command differs (add promises a due, set re-dates it; a
// task's title, an epic's) and the count is the tripwire: a new wording under
// a shared name fails here, naming the commands, and whoever adds it either
// reuses a line — the meaning is the same — or picks another flag name.
// It is a COUNT, not the text: rewording one of the lines passes, and whether
// two lines say the same thing is a reader's call this test cannot make.
var sharedFlagWordings = map[string]int{
	"add-dep": 2, "rm-dep": 2, // task ids / epic references
	"all":       2,                                                                                // closed tasks / closed epics
	"all-repos": 3,                                                                                // a read, a write selection, archive's sweep
	"anchor":    2,                                                                                // epic add declares the day, epic set moves it
	"body":      2,                                                                                // add / epic add seed it, edit replaces it
	"due":       2, "effort": 2, "follows": 2, "priority": 2, "repeat": 2, "start": 2, "value": 2, // add declares, set changes
	"epic":    5, // add, set, the member filter, next's one epic, epic search's epics
	"epics":   2, // revisit's epics / their schema
	"goal":    2, // epic add / epic set
	"label":   2, // attach / filter
	"lane":    5, // add, epic add, set, the filter, the filter over epic lanes
	"limit":   3, // rows; ls's top N under --sort; brief's picks
	"meta":    2, // epic add / epic set
	"note":    4, // what the note records: a close, a move, a set's lane move, an epic's move
	"query":   2, // narrows a read / names what a write writes
	"repo":    3, // add, the read scope, archive's sweep
	"section": 3, // show prints it, note appends to it, edit replaces it
	"title":   2, // a task's / an epic's
	"tree":    2, // ls's groups / their schema
	"yes":     2, // every preview; epic set's is for an --anchor move alone
}

// TestASharedFlagNameHasOneMeaning walks the command tree. It cannot read
// meaning, so it holds what a meaning shows as: one type and one shorthand
// per name (sharedFlagTypes lists the exceptions), and no usage line under a
// shared name that nobody decided on (sharedFlagWordings). `sync --body`
// failed the first and `apply --body-file` the second.
func TestASharedFlagNameHasOneMeaning(t *testing.T) {
	type use struct{ cmd, typ, short, usage string }
	by := map[string][]use{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			by[f.Name] = append(by[f.Name], use{c.CommandPath(), f.Value.Type(), f.Shorthand, f.Usage})
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRootCmd())

	distinct := func(us []use, key func(use) string) map[string][]string {
		m := map[string][]string{}
		for _, u := range us {
			m[key(u)] = append(m[key(u)], u.cmd)
		}
		return m
	}
	describe := func(m map[string][]string) string {
		var parts []string
		for k, cmds := range m {
			parts = append(parts, "  "+strings.Join(cmds, ", ")+": "+k)
		}
		sort.Strings(parts)
		return strings.Join(parts, "\n")
	}
	for name, us := range by {
		if len(us) < 2 {
			for _, table := range []string{"sharedFlagTypes", "sharedFlagWordings"} {
				_, typed := sharedFlagTypes[name]
				_, worded := sharedFlagWordings[name]
				if (table == "sharedFlagTypes" && typed) || (table == "sharedFlagWordings" && worded) {
					t.Errorf("--%s is on one command now; remove it from %s", name, table)
				}
			}
			continue
		}
		types := distinct(us, func(u use) string { return u.typ })
		var have []string
		for typ := range types {
			have = append(have, typ)
		}
		sort.Strings(have)
		switch ex, excepted := sharedFlagTypes[name]; {
		case excepted && len(types) == 1:
			t.Errorf("--%s has one type on every command now; remove it from sharedFlagTypes", name)
		case excepted && strings.Join(have, " ") != ex.types:
			t.Errorf("--%s is excepted as %q (%s) and is now %q — a further type is a further meaning; rename the new one, or update the entry with the reason:\n%s", name, ex.types, ex.why, strings.Join(have, " "), describe(types))
		case !excepted && len(types) > 1:
			t.Errorf("--%s is %d different types, so it means %d different things — rename one, or say in sharedFlagTypes why one name holds:\n%s", name, len(types), len(types), describe(types))
		}
		// A shorthand is part of the name: -l cannot be --label here and
		// absent there. (A name with two types is two registrations, each
		// with its own.)
		if shorts := distinct(us, func(u use) string { return u.short }); len(shorts) > 1 {
			t.Errorf("--%s has %d shorthands:\n%s", name, len(shorts), describe(shorts))
		}
		usages := distinct(us, func(u use) string { return u.usage })
		want, listed := sharedFlagWordings[name]
		switch {
		case len(usages) == 1 && listed:
			t.Errorf("--%s reads the same on every command now; remove it from sharedFlagWordings", name)
		case len(usages) > 1 && want != len(usages):
			t.Errorf("--%s has %d usage lines and sharedFlagWordings says %d — a new line under a shared name is a new meaning unless the command differs; reuse a line, rename the flag, or update the count with the reason:\n%s", name, len(usages), want, describe(usages))
		}
	}
	for _, name := range slices.Concat(flagNamesOf(sharedFlagTypes), flagNamesOf(sharedFlagWordings)) {
		if _, ok := by[name]; !ok {
			t.Errorf("--%s is listed and no command carries it", name)
		}
	}
}

func flagNamesOf[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// A note comes three ways, as every prose input does: the text, `-` for
// stdin, or --file for a file. --file and <text> together name it twice.
func TestNoteReadsAFile(t *testing.T) {
	initStore(t)
	id := addTask(t, "noted", "-r", "o/r")
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("from a file\n\nsecond paragraph\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.md")
	if err := os.WriteFile(empty, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var env struct {
		Appended string `json:"appended"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "note", id, "--file", path)), &env); err != nil {
		t.Fatal(err)
	}
	if env.Appended != "from a file\n\nsecond paragraph" {
		t.Errorf("appended = %q", env.Appended)
	}
	if body := readBody(t, id); !strings.HasSuffix(body, "\n\nfrom a file\n\nsecond paragraph\n") {
		t.Errorf("the body must end with the file's text:\n%s", body)
	}
	// `--file -` is stdin, as it is wherever a flag names a file.
	if out, code := runIn(t, "from a pipe\n", "--json", "note", id, "--file", "-"); code != 0 || !strings.Contains(out, `"appended": "from a pipe"`) {
		t.Errorf("note --file -: exit %d\n%s", code, out)
	}
	if body := readBody(t, id); !strings.HasSuffix(body, "\n\nfrom a pipe\n") {
		t.Errorf("note --file - must append what stdin held:\n%s", body)
	}
	was := readBody(t, id)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"both":        {[]string{"note", id, "typed", "--file", path}, "--file and <text> both name the note"},
		"neither":     {[]string{"note", id}, "--file <path>"},
		"empty file":  {[]string{"note", id, "--file", empty}, "empty"},
		"no file":     {[]string{"note", id, "--file", filepath.Join(dir, "absent.md")}, "--file: open "},
		"empty value": {[]string{"note", id, "--file", ""}, "--file was given an empty value"},
	} {
		if fe, _ := runErr(t, c.args...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("%s: want exit 2 naming %q, got %+v", name, c.want, fe)
		}
	}
	if got := readBody(t, id); got != was {
		t.Errorf("a refused note wrote the body:\n%s", got)
	}
}

// A lane move carries its reason in the same write (t-dv7h): `move --note`
// and `set --lane … --note` append it to the body, as `done --note` does for
// a close, and the envelope says so. An empty note refuses the whole write.
func TestALaneMoveCarriesANote(t *testing.T) {
	initStore(t)
	parked := addTask(t, "parked", "-r", "o/r", "--lane", "ready")
	iced := addTask(t, "iced", "-r", "o/r", "--lane", "ready")

	type envelope struct {
		After struct {
			Lane string `json:"lane"`
		} `json:"after"`
		Appended string `json:"appended"`
	}
	var moved []envelope
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "move", parked, "waiting", "--note", "waits for the vendor")), &moved); err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 || moved[0].After.Lane != "waiting" || moved[0].Appended != "waits for the vendor" {
		t.Errorf("move --note: %+v", moved)
	}
	if body := readBody(t, parked); !strings.HasSuffix(body, "\n\nwaits for the vendor\n") {
		t.Errorf("move --note must append the note:\n%s", body)
	}

	out, code := runIn(t, "may come back\nin spring\n", "--json", "set", iced, "--lane", "icebox", "--note", "-")
	var set []envelope
	if err := json.Unmarshal([]byte(out), &set); code != 0 || err != nil {
		t.Fatalf("set --lane --note -: exit %d, %v\n%s", code, err, out)
	}
	if len(set) != 1 || set[0].After.Lane != "icebox" || set[0].Appended != "may come back\nin spring" {
		t.Errorf("set --lane --note: %+v", set)
	}
	if body := readBody(t, iced); !strings.HasSuffix(body, "\n\nmay come back\nin spring\n") {
		t.Errorf("set --lane --note must append the note:\n%s", body)
	}

	// The refusals write nothing: no lane, no paragraph.
	held := addTask(t, "held", "-r", "o/r", "--lane", "ready")
	was := readBody(t, held)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"move, empty":         {[]string{"move", held, "waiting", "--note", ""}, "--note was given an empty value"},
		"move, blank":         {[]string{"move", held, "waiting", "--note", " \n"}, "--note was given an empty value"},
		"set, empty":          {[]string{"set", held, "--lane", "waiting", "--note", ""}, "--note was given an empty value"},
		"set, no lane":        {[]string{"set", held, "--value", "3", "--note", "why"}, "rides with --lane"},
		"set, the note alone": {[]string{"set", held, "--note", "why"}, "rides with --lane"},
		// A selection is refused as an id is: the note is judged before a row
		// is read, so one that matches nothing is not a way past it, and the
		// note alone names its own rule instead of "no edit flag".
		"move -q, empty, no row": {[]string{"move", "-q", "label:nobody", "waiting", "--note", ""}, "--note was given an empty value"},
		"done -q, empty, no row": {[]string{"done", "-q", "label:nobody", "--note", ""}, "--note was given an empty value"},
		"set -q, empty, no row":  {[]string{"set", "-q", "label:nobody", "--lane", "waiting", "--note", ""}, "--note was given an empty value"},
		"set -q, the note alone": {[]string{"set", "-q", "label:nobody", "--note", "why"}, "rides with --lane"},
	} {
		if fe, _ := runErr(t, c.args...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("%s: want exit 2 naming %q, got %+v", name, c.want, fe)
		}
	}
	if got := mustRun(t, "--json", "show", held, "--no-body"); !strings.Contains(got, `"lane": "ready"`) || strings.Contains(got, `"value": 3`) {
		t.Errorf("a refused note moved or edited the task:\n%s", got)
	}
	if got := readBody(t, held); got != was {
		t.Errorf("a refused note wrote the body:\n%s", got)
	}

	// Over a selection the preview runs the same write: it writes nothing,
	// and --yes appends to every row.
	a := addTask(t, "sel a", "-r", "o/r", "-l", "sweep")
	b := addTask(t, "sel b", "-r", "o/r", "-l", "sweep")
	mustRun(t, "move", "-q", "label:sweep", "icebox", "--note", "swept")
	if strings.Contains(readBody(t, a)+readBody(t, b), "swept") {
		t.Error("a preview appended the note")
	}
	mustRun(t, "move", "-q", "label:sweep", "icebox", "--note", "swept", "--yes")
	for _, id := range []string{a, b} {
		if body := readBody(t, id); !strings.HasSuffix(body, "\n\nswept\n") {
			t.Errorf("%s: move -q --note --yes must append the note:\n%s", id, body)
		}
	}
}

// A note beside a rename lands in the one body write, under the new heading;
// and a close written as `set --lane done --note` keeps the note on the
// occurrence that earned it, as `done --note` does — the next occurrence
// copies the body as it stood before.
func TestSetNoteRidesTheOtherProse(t *testing.T) {
	initStore(t)
	id := addTask(t, "old name", "-r", "o/r")
	mustRun(t, "set", id, "--title", "new name", "--lane", "waiting", "--note", "renamed and parked")
	if body := readBody(t, id); !strings.HasPrefix(body, "# new name\n") || !strings.HasSuffix(body, "\n\nrenamed and parked\n") {
		t.Errorf("the rename and the note must share the body:\n%s", body)
	}

	chore := addTask(t, "chore", "-r", "o/r", "--due", "2126-12-10", "--repeat", "weekly")
	out := mustRun(t, "--json", "set", chore, "--lane", "done", "--note", "done for this week")
	var envs []struct {
		RepeatReport struct {
			Next string `json:"occurrence"`
		} `json:"repeat_report"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 || envs[0].RepeatReport.Next == "" {
		t.Fatalf("the close must report the next occurrence: %v\n%s", err, out)
	}
	if body := readBody(t, chore); !strings.HasSuffix(body, "\n\ndone for this week\n") {
		t.Errorf("the closed occurrence must carry the note:\n%s", body)
	}
	if body := readBody(t, envs[0].RepeatReport.Next); strings.Contains(body, "done for this week") {
		t.Errorf("the next occurrence must not inherit the closing note:\n%s", body)
	}
}

// An epic's switch takes its word as --note, read as every note is: `-` is
// stdin, and an empty note is exit 2 with nothing written — it was a silent
// plain switch while the flag was --reason.
func TestEpicNoteReadsLikeEveryNote(t *testing.T) {
	initStore(t)
	box := addEpic(t, "epic")
	for verb, args := range map[string][]string{"move": {"epic", "move", box, "active"}, "done": {"epic", "done", box}} {
		for _, blank := range []string{"", "  ", "\n"} {
			if fe, _ := runErr(t, append(slices.Clone(args), "--note", blank)...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "--note was given an empty value") {
				t.Errorf("epic %s --note %q: want exit 2, got %+v", verb, blank, fe)
			}
		}
	}
	if out := mustRun(t, "--json", "epic", "show", box); !strings.Contains(out, `"lane": "someday"`) || !strings.Contains(out, `"closed": null`) {
		t.Errorf("a refused note switched the epic:\n%s", out)
	}

	if _, code := runIn(t, "user: epic is next\n", "epic", "move", box, "active", "--note", "-"); code != 0 {
		t.Fatalf("epic move --note -: exit %d", code)
	}
	if body := readBody(t, box); !strings.HasSuffix(body, " someday → active — user: epic is next\n") {
		t.Errorf("the note read from stdin must end the line of the move:\n%s", body)
	}
}
