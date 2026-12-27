package cli

import (
	"strings"
	"unicode"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// refuseEmptyFlags makes an empty value exit 2 on every flag that takes one,
// over the whole tree, so a flag added later has the rule without asking. The
// value is most often a shell variable that was never set, and each command
// used to answer for itself: `ls -e "$EPIC"` listed every epic's tasks, `next
// --lanes "$LANES"` read the lanes of the config, and `done -q "$Q" --yes`
// closed the whole scope, all exit 0 (t-8xf3).
//
// The refusal is in the flag's own Set, not in a look at the parsed flags: a
// string slice drops an empty occurrence, so `--add-label a --add-label "$B"`
// leaves nothing to find.
func refuseEmptyFlags(cmd *cobra.Command) {
	guard := func(f *pflag.Flag) {
		if f.NoOptDefVal != "" {
			return // a switch: it is given without a value
		}
		v := givenValue{Value: f.Value, cmd: cmd, flag: f, list: commaSeparated(f)}
		list, ok := f.Value.(pflag.SliceValue)
		if !ok {
			f.Value = v
			return
		}
		// cobra completes a flag again after its first use only when the value
		// is a SliceValue, and pflag knows "[]" as an empty default only on its
		// own types: left in, --help prints "(default [])".
		f.Value = givenList{v, list}
		if f.DefValue == "[]" {
			f.DefValue = ""
		}
	}
	cmd.Flags().VisitAll(guard)
	cmd.PersistentFlags().VisitAll(guard)
	for _, sub := range cmd.Commands() {
		refuseEmptyFlags(sub)
	}
}

// givenValue is a flag's value that cannot be set to nothing.
type givenValue struct {
	pflag.Value
	cmd  *cobra.Command
	flag *pflag.Flag
	list bool // a comma separates members, so commas alone are nothing too
}

// givenList is givenValue on a repeatable flag.
type givenList struct {
	givenValue
	pflag.SliceValue
}

func (v givenValue) Set(s string) error {
	if strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || v.list && r == ',' }) == "" {
		return core.Validationf("", "%s was given an empty value; %s", flagSpelling(v.flag), emptyRemedy(v.cmd, v.flag))
	}
	return v.Value.Set(s)
}

// Set takes the space around a comma as punctuation, as the OR filters do
// (splitCSV): a string slice in pflag keeps it, so `--add-dep 'alpha, beta'`
// asked for an epic named " beta", and `--add-label 'a, b'` stored the label
// " b", which no -l finds. Space inside a member stays, but a line break is
// refused: pflag reads the first line alone, so `--add-label "$(command)"`
// dropped the rest of the output and exited 0.
func (v givenList) Set(s string) error {
	if v.Type() != "stringSlice" {
		return v.givenValue.Set(s)
	}
	s = strings.TrimSpace(s)
	if strings.Contains(s, "\n") {
		return core.Validationf("", "%s was given more than one line; pass its values on one line, separated by commas", flagSpelling(v.flag))
	}
	if err := v.givenValue.Set(s); err != nil {
		return err
	}
	members := v.GetSlice()
	for i, m := range members {
		members[i] = strings.TrimSpace(m)
	}
	return v.Replace(members)
}

// commaSeparated reports whether f splits its value on commas: a string slice
// does in pflag, and the OR filters do in furrow (joinOrFilter, splitCSV).
func commaSeparated(f *pflag.Flag) bool {
	switch f.Value.Type() {
	case "stringSlice":
		return true
	case "stringArray":
		switch f.Name {
		case "lane", "lanes", "label", "code", "exclude-code":
			return true
		}
	}
	return false
}

// flagSpelling is a flag as the command table spells it, both ways: a refusal
// cannot tell which one was typed.
func flagSpelling(f *pflag.Flag) string {
	if f.Shorthand != "" {
		return "-" + f.Shorthand + "/--" + f.Name
	}
	return "--" + f.Name
}

// everyTaskQuery is the -q that leaves no task out, for the one who meant that
// by an empty one. Not `id:<prefix>`: the prefix is the board's to choose.
const everyTaskQuery = "created:>=1970-01-01"

const selectionRemedy = "pass a query, or drop the flag and name the tasks by id (every task of the scope is -q '" + everyTaskQuery + "')"

// emptyRemedies says what to pass where "a value, or no flag" is not the whole
// answer, by "<command> --<flag>" or, for the same flag on every command, by
// "--<flag>". A flag with a --clear-<flag> beside it needs no entry
// (emptyRemedy).
var emptyRemedies = map[string]string{
	"--repo":                "name a repo (owner/repo or a unique short name), or pass --all-repos for the whole board",
	"add --repo":            "name a repo (owner/repo or a unique short name), or pass --draft to create the task with none",
	"add --epic":            "name the epic to file the task under, or pass --unfiled to create it in none",
	"done --query":          selectionRemedy,
	"move --query":          selectionRemedy,
	"set --query":           selectionRemedy,
	"--section":             "pass a heading (`furrow show <id> --outline` lists them), or drop the flag",
	"check --add":           "pass the text of the new item", // without --add, `check <id> <index>` marks an item done
	"check --reword":        "pass the new text of the item (--rm deletes the item)",
	"edit --expect-updated": "pass the `updated` of the read the body was written from (`furrow show <id> --json`)", // never "drop the flag": it asked for the guard
	"apply --on":            "pass open or merge",
	"apply --text-file":     "pass a path, or drop the flag to read stdin",
}

// emptyRemedy is what the refusal of an empty f tells the caller to do.
func emptyRemedy(cmd *cobra.Command, f *pflag.Flag) string {
	_, path := topLevel(cmd)
	for _, key := range []string{path + " --" + f.Name, "--" + f.Name} {
		if r, ok := emptyRemedies[key]; ok {
			return r
		}
	}
	if clear := "clear-" + f.Name; cmd.Flags().Lookup(clear) != nil {
		return "pass a value, or use --" + clear + " to remove the one that is set"
	}
	return "pass a value, or drop the flag"
}
