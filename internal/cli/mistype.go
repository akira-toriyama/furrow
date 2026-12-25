// What a mistyped command or flag is answered with, and the help that lists
// what there is to type.

package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// commandListSlot is where the root's Long takes the command list, which can
// only be written once every command is registered.
const commandListSlot = "{{commands}}"

// commandList is the root help's command list: one line per command, in
// registration order. It stands near the top of the help, not where cobra
// prints it, below everything else: most readers cut the help with `head`.
// cobra's own `help` and `completion` are left out.
func commandList(root *cobra.Command) string {
	cmds := listedCommands(root)
	width := 0
	for _, c := range cmds {
		width = max(width, len(c.Name()))
	}
	var b strings.Builder
	for _, c := range cmds {
		fmt.Fprintf(&b, "  %-*s  %s\n", width, c.Name(), c.Short)
	}
	return b.String()
}

// listedCommands is cmd's subcommands as furrow names them to a reader.
func listedCommands(cmd *cobra.Command) []*cobra.Command {
	return slices.DeleteFunc(slices.Clone(cmd.Commands()), func(c *cobra.Command) bool {
		return c.Hidden || c.Name() == "help" || c.Name() == "completion"
	})
}

// helpRefusal is the error of a --help on a command there is none of. cobra's
// help function returns nothing, so it is left here for runRoot. One command
// per process, as for autoCommitApp.
var helpRefusal *core.Error

// runRoot runs root, with a refused --help as the run's error.
func runRoot(ctx context.Context, root *cobra.Command) error {
	helpRefusal = nil
	if err := root.ExecuteContext(ctx); err != nil {
		return err
	}
	if helpRefusal != nil {
		return helpRefusal
	}
	return nil
}

// guideMistypes installs the answers over the whole tree, so a command added
// later has them without asking. It goes last in newRootCmd: it wraps the
// flag-error functions the commands have set by then.
func guideMistypes(root *cobra.Command) {
	guideFlagErrors(root)
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if sub := unknownSubcommand(cmd, cmd.Flags().Args()); sub != "" {
			helpRefusal = unknownSubcommandErr(cmd, sub)
			return
		}
		if cmd == root {
			// cobra's own would list the commands a second time.
			fmt.Fprintf(cmd.OutOrStdout(), "%s\n\nUsage:\n  furrow <command> [flags]\n\nFlags:\n%s", root.Long, root.LocalFlags().FlagUsages())
			return
		}
		help(cmd, args)
	})
	// `furrow help <command>` asks the same as `furrow <command> --help`.
	root.InitDefaultHelpCmd()
	for _, c := range root.Commands() {
		if c.Name() != "help" {
			continue
		}
		c.Args = func(_ *cobra.Command, args []string) error {
			cmd, rest, err := root.Find(args)
			if err != nil {
				return err
			}
			if sub := unknownSubcommand(cmd, rest); sub != "" {
				return unknownSubcommandErr(cmd, sub)
			}
			return nil
		}
	}
}

// unknownSubcommand is the name that cobra found no subcommand of cmd for, or
// "" when cmd is the command that was meant. args are cmd's positionals.
func unknownSubcommand(cmd *cobra.Command, args []string) string {
	if !cmd.HasSubCommands() || len(args) == 0 {
		return ""
	}
	return args[0]
}

// guideFlagErrors wraps the flag-error function of cmd and of every command
// under it. The subcommands go first: one with no function of its own reads
// its parent's, which must not be a wrapped one yet.
func guideFlagErrors(cmd *cobra.Command) {
	for _, sub := range cmd.Commands() {
		guideFlagErrors(sub)
	}
	own := cmd.FlagErrorFunc()
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		// `furrow dep --add x`: the flags of `furrow` are no answer to that.
		if sub := unknownSubcommand(c, c.Flags().Args()); sub != "" {
			return unknownSubcommandErr(c, sub)
		}
		return unknownFlagErr(c, own(c, err))
	})
}

// unknownFlagErr adds the command's flags to an unknown-flag error, with the
// ones the caller can have meant in candidates. A *core.Error is a command's
// own answer to that flag, and any other error is about a flag there is: both
// are returned as they are.
func unknownFlagErr(c *cobra.Command, err error) error {
	var unknown *pflag.NotExistError
	if core.AsError(err) != nil || !errors.As(err, &unknown) {
		return err
	}
	typed := unknown.GetSpecifiedName()
	if group := unknown.GetSpecifiedShortnames(); group != "" {
		typed = group // `-json` is read as shorthands
	}
	var flags, misspelled, longer []string
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		flags = append(flags, flagSpelling(f))
		switch {
		case typed == f.Name || len(typed) > 2 && oneEditApart(typed, f.Name):
			misspelled = append(misspelled, "--"+f.Name)
		case narrows(typed, f.Name) || narrows(f.Name, typed):
			longer = append(longer, "--"+f.Name)
		}
	})
	near := misspelled
	if len(near) == 0 {
		near = longer
	}
	msg := err.Error() + " — "
	if len(near) > 0 {
		msg += "did you mean " + strings.Join(near, " or ") + "? "
	}
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation,
		Msg:        msg + fmt.Sprintf("`%s` takes %s", c.CommandPath(), strings.Join(flags, ", ")),
		Candidates: near,
	}
}

// narrows reports whether long is short with a word in front that keeps its
// meaning: --body-file is a --file, --add-dep a --dep. --no-body is not a
// --body, and `--dep` on `set` did not ask to remove one.
func narrows(long, short string) bool {
	word, ok := strings.CutSuffix(long, "-"+short)
	return ok && !slices.Contains([]string{"no", "clear", "rm"}, strings.Split(word, "-")[0])
}

// oneEditApart reports whether a and b differ by one letter added, dropped or
// changed, or by two neighbors swapped. Not by two letters: furrow has flags
// that near to each other (--due and --dep, --start and --sort).
func oneEditApart(a, b string) bool {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return len(a) <= 1 && len(b) <= 1 || len(a) == 2 && len(b) == 2 && a[0] == b[1] && a[1] == b[0]
}
