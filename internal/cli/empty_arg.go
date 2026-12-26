package cli

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// refuseEmptyArgs gives an empty argument the answer an empty flag value gets
// (refuseEmptyFlags): exit 2, kind validation, on every command, before
// anything is read or written, naming which argument it was. Each command used
// to answer on its own: `show ""` was a not-found exit 1 whose message started
// with a space, `note "" x` "task not found: ", and `epic show ""` exit 2.
// The usual cause is one mistake whatever the command — a variable that was
// unset (`furrow show "$ID"`) — so it gets one answer.
//
// The command's own validator runs first: a command that takes no argument
// says so, and a wrong count keeps its usage line. A command with
// subcommands is left alone; its arguments are the name of one.
func refuseEmptyArgs(cmd *cobra.Command) {
	if !cmd.HasSubCommands() {
		validate := cmd.Args
		if validate == nil {
			validate = cobra.ArbitraryArgs // cobra's own reading of a nil Args on a leaf
		}
		cmd.Args = func(c *cobra.Command, args []string) error {
			if err := validate(c, args); err != nil {
				return err
			}
			return emptyArg(c, args)
		}
	}
	for _, sub := range cmd.Commands() {
		refuseEmptyArgs(sub)
	}
}

// emptyArgValues are the arguments, by command path and name, where an empty
// string is a value: `config set <key> ""` writes it (a string key left
// empty).
var emptyArgValues = map[string]string{"config set": "value"}

// emptyArg refuses the first argument that is empty or white space alone, as
// givenValue does a flag's.
func emptyArg(c *cobra.Command, args []string) error {
	names := argNames(c.Use, len(args))
	_, path := topLevel(c)
	for i, arg := range args {
		if strings.TrimFunc(arg, unicode.IsSpace) != "" || names[i] != "" && emptyArgValues[path] == names[i] {
			continue
		}
		which := "argument " + strconv.Itoa(i+1)
		if names[i] != "" {
			which = "<" + names[i] + "> (" + which + ")"
		}
		return core.Validationf("", "%s is empty; pass a value — usage: `%s`", which, c.UseLine())
	}
	return nil
}

// argToken is one argument of a usage line: <id>, [text], [<id>...], <lane>.
var argToken = regexp.MustCompile(`^\[?<?([a-z][a-z-]*)>?(\.\.\.)?\]?$`)

// argNames names each of n arguments after the usage line use ("note <id>
// [<text>]"); a name is "" where the line does not say. A variadic token takes
// the arguments the tokens around it leave. A line with a token that is not one
// plain name (schema's alternatives) names none.
func argNames(use string, n int) []string {
	names := make([]string, n)
	fields := strings.Fields(use)
	if len(fields) == 0 {
		return names
	}
	var toks []string
	variadic := -1
	for _, f := range fields[1:] {
		if f == "[flags]" {
			continue
		}
		m := argToken.FindStringSubmatch(f)
		if m == nil {
			return names
		}
		if m[2] != "" {
			if variadic >= 0 {
				return names
			}
			variadic = len(toks)
		}
		toks = append(toks, m[1])
	}
	for i := range names {
		switch {
		case variadic < 0:
			if i < len(toks) {
				names[i] = toks[i]
			}
		case i < variadic:
			names[i] = toks[i]
		case i >= n-(len(toks)-variadic-1):
			names[i] = toks[len(toks)-(n-i)]
		default:
			names[i] = toks[variadic]
		}
	}
	return names
}
