// The line that was typed, put right: a refusal that knows the whole answer
// prints the command to paste, with what the first run was given.

package cli

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// furrowLine is args as one shell line.
func furrowLine(args []string) string {
	words := []string{"furrow"}
	for _, arg := range args {
		words = append(words, core.ShellQuote(arg))
	}
	return strings.Join(words, " ")
}

// lineWithout is commandLine less the flag --name (typed so, as -name or as
// -short), and the value it was given. A switch takes none.
func lineWithout(name, short string, isSwitch bool) (rest []string, value string) {
	for i := 0; i < len(commandLine); i++ {
		arg := commandLine[i]
		if arg == "--" {
			return append(rest, commandLine[i:]...), value
		}
		word, v, joined := strings.Cut(arg, "=")
		if word != "--"+name && word != "-"+name && (short == "" || word != "-"+short) {
			rest = append(rest, arg)
			continue
		}
		if joined {
			value = v
		} else if !isSwitch && i+1 < len(commandLine) {
			i++
			value = commandLine[i]
		}
	}
	return rest, value
}

// typedArg is one positional argument in a line: its index there, and the
// switch it stands right behind, nil when there is none.
type typedArg struct {
	at     int
	behind *pflag.Flag
}

// typedArgs finds the positionals of c in line, those before a `--`, after the
// words of c itself.
func typedArgs(c *cobra.Command, line []string) []typedArg {
	var args []typedArg
	for i, behind := range ownWords(c, line) {
		if len(line[i]) < 2 || line[i][0] != '-' {
			args = append(args, typedArg{i, behind})
		}
	}
	return args[min(len(strings.Fields(c.CommandPath()))-1, len(args)):]
}

// ownWords yields the index of each word of line before a `--` that is not the
// value of the flag in front of it, with the switch it stands right behind, nil
// when there is none. A flag c does not have counts as one without a value.
func ownWords(c *cobra.Command, line []string) iter.Seq2[int, *pflag.Flag] {
	return func(yield func(int, *pflag.Flag) bool) {
		var behind *pflag.Flag
		for i := 0; i < len(line) && line[i] != "--"; i++ {
			if !yield(i, behind) {
				return
			}
			arg, f := line[i], (*pflag.Flag)(nil)
			if name, long := strings.CutPrefix(arg, "--"); long {
				if !strings.Contains(name, "=") {
					f = c.Flags().Lookup(name)
				}
			} else if strings.HasPrefix(arg, "-") {
				// A group: the first one that takes a value takes the rest of it.
				for j := 1; j < len(arg); j++ {
					if f = c.Flags().ShorthandLookup(arg[j : j+1]); f == nil || f.NoOptDefVal == "" {
						if j < len(arg)-1 {
							f = nil
						}
						break
					}
				}
			}
			behind = nil
			if f != nil && f.NoOptDefVal != "" {
				behind = f
			} else if f != nil {
				i++
			}
		}
	}
}

// oneDashErr answers a flag of c typed with one dash, nil when there is none.
// pflag reads `-lane ready` as -l with the value "ane" and `ready` as an
// argument, so `add "x" -lane ready` made a task with the title "x ready" and
// the label "ane". A word that is no flag's name (`-lbug`) is a group as ever.
func oneDashErr(c *cobra.Command) error {
	for i := range ownWords(c, commandLine) {
		word, _, _ := strings.Cut(commandLine[i], "=")
		name, _ := strings.CutPrefix(word, "-")
		if f := c.Flags().Lookup(name); word == name || f == nil || f.Hidden {
			continue
		}
		said := core.Validationf("", "unknown flag: %s — did you mean -%s? A single dash starts one-letter flags", word, word)
		said.Candidates = []string{"-" + word}
		return said
	}
	return nil
}

// moveLine is a `move … --lane <lane>` with the lane where move takes it, last,
// or "" when the line has no lane or names no task.
func moveLine(c *cobra.Command) string {
	rest, lane := lineWithout("lane", "", false)
	if lane == "" || len(typedArgs(c, rest)) == 0 && !c.Flags().Changed("query") {
		return ""
	}
	return furrowLine(append(rest, lane))
}

// laneFirst adds the line to type to the miss of `move <lane> <id>`: the lane
// it calls unknown is the task.
func laneFirst(fe *core.Error) *core.Error {
	if fe.Kind != core.KindUnknownLane || runningCmd == nil || runningCmd.Name() != "move" ||
		len(runningArgs) < 2 || !slices.Contains(fe.Candidates, runningArgs[0]) {
		return fe
	}
	args := typedArgs(runningCmd, commandLine)
	if len(args) != len(runningArgs) {
		return fe
	}
	at := args[0].at
	line := slices.Concat(commandLine[:at], commandLine[at+1:], commandLine[at:at+1])
	said := *fe
	said.Msg += fmt.Sprintf(" — the lane goes last: `%s`", furrowLine(line))
	return &said
}

// freeText are the arguments of a usage line that hold any text, so a `false`
// there can be what was meant.
var freeText = map[string]bool{"title": true, "text": true, "term": true, "value": true}

// refuseMisread refuses, on every command, the two spellings that pflag parses
// as something else than was typed: oneDashErr's and spacedSwitchErr's. The
// first goes before the command's own check, which counts the `ready` of
// `-lane ready` as one argument too many.
func refuseMisread(cmd *cobra.Command) {
	if !cmd.HasSubCommands() {
		validate := cmd.Args
		if validate == nil {
			validate = cobra.ArbitraryArgs // cobra's own reading of a nil Args on a leaf
		}
		cmd.Args = func(c *cobra.Command, args []string) error {
			if err := oneDashErr(c); err != nil {
				return err
			}
			return spacedSwitchErr(c, args, validate(c, args))
		}
	}
	for _, sub := range cmd.Commands() {
		refuseMisread(sub)
	}
}

// spacedSwitchErr answers `--all false`, and returns err, the command's own
// check of args, for any other line. A switch reads its value after a `=`
// alone, so the word is an argument: `ls` took it for an epic, `move` for the
// lane, and `add "x" --draft false` made a draft with the title "x false". It
// is refused wherever it can only be the switch's: the command does not take
// the argument, or takes an id, a lane or a path there, or has a text beside it.
func spacedSwitchErr(c *cobra.Command, args []string, err error) error {
	names := argNames(c.Use, len(args))
	for i, a := range typedArgs(c, commandLine) {
		if a.behind == nil || i >= len(args) {
			continue
		}
		if v := strings.ToLower(args[i]); v != "true" && v != "false" {
			continue
		}
		if err == nil && freeText[names[i]] && !slices.Contains(slices.Concat(names[:i], names[i+1:]), names[i]) {
			continue
		}
		joined := commandLine[a.at-1] + "=" + commandLine[a.at]
		line := furrowLine(slices.Concat(commandLine[:a.at-1], []string{joined}, commandLine[a.at+1:]))
		said := core.Validationf("", "--%s reads a value only after `=`, so %q was an argument of its own: `%s`", a.behind.Name, args[i], line)
		said.Candidates = []string{line}
		return said
	}
	return err
}
