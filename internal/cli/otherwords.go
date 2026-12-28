// The words other tools have for what furrow does. None of them runs: a
// command has one spelling, so that a grep finds every use of it, and a word
// from here is still exit 2, with the spelling there is in the message and in
// candidates. Keep the tables to words core.OneEditApart does not reach.
// TestEveryOtherWordNamesWhatThereIs types each row, and checks that the
// command and the flags it names exist.

package cli

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// commandWords is the name of a command by another word for it, under every
// parent that has the command: `epic list` is `epic ls`.
var commandWords = map[string]string{
	"list":   "ls",
	"create": "add", "new": "add",
	"view": "show", "get": "show",
	"delete": "rm", "remove": "rm",
	"close": "done", "complete": "done", "finish": "done", "resolve": "done",
	"update":  "set",
	"comment": "note",
	"push":    "sync", "pull": "sync",
}

// commandLines is what to type, less `furrow `, for a word that means more
// than one command's name, by the path it is typed as.
var commandLines = map[string][]string{
	"start":       {"move <id> in-progress"},
	"begin":       {"move <id> in-progress"},
	"reopen":      {"move <id> <lane>"},
	"status":      {"brief", "move <id> <lane>"}, // git's, and `status <id> in-progress`
	"rename":      {"set <id> --title <title>"},
	"dep":         {"set <id> --add-dep <id>"},
	"link":        {"set <id> --add-dep <id>"},
	"config get":  {"board"}, // the values in force; one letter off is `config set`, a write
	"epic open":   {"epic move <epic> active"},
	"epic start":  {"epic move <epic> active"},
	"epic rename": {"epic set <epic> --title <title>"},
	"epic edit":   {"edit <epic>"},
	"epic note":   {"note <epic> <text>"},
}

// flagWords is the names of a flag by another word for it: the command is
// answered with the first one it has.
var flagWords = map[string][]string{
	"status":      {"lane"},
	"depends-on":  {"dep", "add-dep"},
	"blocked-by":  {"dep", "add-dep"},
	"description": {"body"},
	"message":     {"body", "note"},
	"m":           {"body", "note"},
	"f":           {"force"},
	"y":           {"yes"},
}

// flagLines is what to type, less `furrow `, for a flag another command has,
// by "<command> --<flag>".
var flagLines = map[string][]string{
	"set --body":        {"edit <id> --body <text>", "note <id> <text>"},
	"set --add-check":   {"check <id> --add <text>"},
	"note --body":       {"note <id> <text>"},
	"move --lane":       {"move <id> <lane>"},
	"epic move --lane":  {"epic move <epic> <lane>"},
	"epic set --lane":   {"epic move <epic> <lane>"},
	"epic set --body":   {"edit <epic> --body <text>", "note <epic> <text>"},
	"epic add --active": {"epic move <epic> active"}, // `epic add` refuses the active lane
}

// meantCommands are the commands that args, no subcommand of parent, can have
// meant: a word of the tables, else a name one letter away. The rule for that
// one is the flags' (nearFlags).
func meantCommands(parent *cobra.Command, args []string) []string {
	word := strings.ToLower(args[0])
	var names []string
	for _, c := range listedCommands(parent) {
		names = append(names, c.Name())
	}
	if !parent.HasParent() && word == "task" && len(args) > 1 {
		// `task add`: only an epic's verbs stand behind a noun.
		if slices.Contains(names, args[1]) {
			return []string{"furrow " + args[1]}
		}
		return meantCommands(parent, args[1:])
	}
	path := parent.CommandPath()
	if lines := commandLines[strings.TrimPrefix(path+" "+word, "furrow ")]; lines != nil {
		return furrowLines(lines)
	}
	if name := commandWords[word]; slices.Contains(names, name) {
		return []string{path + " " + name}
	}
	var near []string
	for _, name := range names {
		if len(word) > 2 && core.OneEditApart(word, name) {
			near = append(near, path+" "+name)
		}
	}
	return near
}

// meantFlags are the flags of c that typed is another word for, and where it
// has none the lines of the command that does.
func meantFlags(c *cobra.Command, typed string) (flags, lines []string) {
	words := append([]string{typed}, flagWords[typed]...)
	if rest, ok := strings.CutPrefix(typed, "remove"); ok {
		words = append(words, "rm"+rest) // --remove-label, as gh has it
	}
	for _, w := range words {
		if f := c.Flags().Lookup(w); f != nil && !f.Hidden {
			return []string{"--" + w}, nil
		}
	}
	_, path := topLevel(c)
	for _, w := range words {
		if lines := flagLines[path+" --"+w]; lines != nil {
			if w == "lane" && c.Name() == "move" {
				if line := moveLine(c); line != "" {
					return nil, []string{line}
				}
			}
			return nil, furrowLines(lines)
		}
	}
	return nil, nil
}

func furrowLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = "furrow " + l
	}
	return out
}

// orLines joins command lines as a message shows them.
func orLines(lines []string) string { return "`" + strings.Join(lines, "` or `") + "`" }
