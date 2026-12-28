// What a mistyped command or flag is answered with, and the help that lists
// what there is to type.

package cli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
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
		return exclusiveFlagsErr(err)
	}
	if helpRefusal != nil {
		return helpRefusal
	}
	return nil
}

// exclusiveFlags is the one error cobra has for flags marked as mutually
// exclusive, with the ones that were given.
var exclusiveFlags = regexp.MustCompile(`^if any flags in the group \[.*\] are set none of the others can be; \[(.*)\] were all set$`)

// exclusiveFlagsErr puts that error in furrow's words: cobra's names the flags
// without their dashes. Any other error is returned as it is.
func exclusiveFlagsErr(err error) error {
	m := exclusiveFlags.FindStringSubmatch(err.Error())
	if core.AsError(err) != nil || m == nil {
		return err
	}
	flags := strings.Fields(m[1])
	for i, name := range flags {
		flags[i] = "--" + name
	}
	last := len(flags) - 1
	return core.Validationf("", "%s and %s cannot be used together; pass one of them", strings.Join(flags[:last], ", "), flags[last])
}

// guideMistypes installs the answers over the whole tree, so a command added
// later has them without asking. It goes last in newRootCmd: it wraps the
// flag-error functions the commands have set by then.
func guideMistypes(root *cobra.Command) {
	guideFlagErrors(root)
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if sub := unknownSubcommand(cmd, cmd.Flags().Args()); sub != nil {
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
			if sub := unknownSubcommand(cmd, rest); sub != nil {
				return unknownSubcommandErr(cmd, sub)
			}
			return nil
		}
	}
}

// unknownSubcommand is args, cmd's positionals, when the first is a name that
// cobra found no subcommand of cmd for, and nil when cmd is the command that
// was meant.
func unknownSubcommand(cmd *cobra.Command, args []string) []string {
	if !cmd.HasSubCommands() || len(args) == 0 {
		return nil
	}
	return args
}

// unknownSubcommandErr is the error a parent command returns for args, whose
// first is no subcommand of it: exit 2, never the help cobra prints at exit 0.
// The names there are stand in the message. candidates holds the lines to type
// for what the word can have meant (meantCommands), as an unknown flag's holds
// the near flags; every name in it, near or not, did not say which to type.
func unknownSubcommandErr(cmd *cobra.Command, args []string) *core.Error {
	var names []string
	for _, c := range listedCommands(cmd) {
		names = append(names, c.Name())
	}
	slices.Sort(names)
	msg := fmt.Sprintf("unknown subcommand %q for %q", args[0], cmd.CommandPath())
	meant := meantCommands(cmd, args)
	if len(meant) > 0 {
		msg += " — did you mean " + orLines(meant) + "?"
	}
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindUnknownSubcommand,
		Msg:        fmt.Sprintf("%s (known: %s)", msg, strings.Join(names, ", ")),
		Candidates: meant,
	}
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
		if sub := unknownSubcommand(c, c.Flags().Args()); sub != nil {
			return unknownSubcommandErr(c, sub)
		}
		if oneDash := oneDashErr(c); oneDash != nil {
			return oneDash // `-json`, and `-priority 5`, read as a -p of "riority"
		}
		return unknownFlagErr(c, own(c, err))
	})
}

// unknownFlagErr adds the command's flags to an unknown-flag error, with what
// the caller can have meant in candidates: flags of the command, or the line of
// another one. A *core.Error is a command's own answer to that flag, and any
// other error is about a flag there is: both are returned as they are.
func unknownFlagErr(c *cobra.Command, err error) error {
	var unknown *pflag.NotExistError
	if core.AsError(err) != nil || !errors.As(err, &unknown) {
		return err
	}
	typed := unknown.GetSpecifiedName()
	if group := unknown.GetSpecifiedShortnames(); group != "" {
		typed, _, _ = strings.Cut(group, "=") // `-repo=o/r` is read as shorthands
	}
	if scoped := repoOnIDErr(c, err, typed); scoped != nil {
		return scoped
	}
	var flags []string
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if !f.Hidden && f.Name != "help" {
			flags = append(flags, flagSpelling(f))
		}
	})
	near, lines := meantFlags(c, typed)
	if len(near) == 0 && len(lines) == 0 {
		near = nearFlags(c, typed)
	}
	msg := err.Error() + " — "
	switch {
	case len(near) > 0:
		msg += "did you mean " + strings.Join(near, " or ") + "? "
	case len(lines) > 0:
		msg += "did you mean " + orLines(lines) + "? "
	}
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation,
		Msg:        msg + fmt.Sprintf("`%s` takes %s", c.CommandPath(), strings.Join(flags, ", ")),
		Candidates: append(near, lines...),
	}
}

// repoOnIDErr answers -r, --repo or --all-repos on a command that takes an id
// and has no such flag, nil for any other. The reads that list have all three,
// and `show <id> -r <repo>` is the wrong flag typed most (16 times in six weeks
// on one machine, t-mmsg), while an id needs none of them. `epic set` is left
// out: there a -r asks to write the epic's repos. So are done, move and set,
// where it can also ask for a selection (hintSelectorFlags).
func repoOnIDErr(c *cobra.Command, err error, typed string) error {
	_, path := topLevel(c)
	// Two, as the one argument of `move <epic>... <lane>` is its lane.
	first := argNames(c.Use, 2)[0]
	joined := strings.HasPrefix(typed, "r") && strings.Contains(typed, "/") // -ro/r
	if typed != "r" && typed != "repo" && typed != allReposFlag && !joined || first != "id" && first != "epic" || path == "epic set" {
		return nil
	}
	rest := lineWithoutRepo(c)
	if typed == allReposFlag {
		rest, _ = lineWithout(allReposFlag, "", true)
	}
	said := core.Validationf("", "%s — `%s` reads no repo scope: %s", err.Error(), c.CommandPath(), dropRepoFlag)
	// `rm -r <id>`: what stood behind the flag was the id, not a repo.
	if len(typedArgs(c, rest)) > 0 {
		said.Candidates = []string{furrowLine(rest)}
		said.Msg += ": `" + said.Candidates[0] + "`"
	}
	return said
}

// dropRepoFlag is the answer to a repo named beside an id.
const dropRepoFlag = "an id is found wherever it lives, so drop the flag"

// lineWithoutRepo is commandLine less the -r or --repo that c does not have, its
// value joined on (-ro/r) or not.
func lineWithoutRepo(c *cobra.Command) []string {
	rest, _ := lineWithout("repo", "r", false)
	for i := range ownWords(c, rest) {
		if len(rest[i]) > 2 && strings.HasPrefix(rest[i], "-r") {
			return slices.Delete(slices.Clone(rest), i, i+1)
		}
	}
	return rest
}

// nearFlags are the flags of c one letter from typed, else the ones that say
// the same in a word more or less.
func nearFlags(c *cobra.Command, typed string) []string {
	var misspelled, longer []string
	c.Flags().VisitAll(func(f *pflag.Flag) {
		switch {
		case f.Hidden || f.Name == "help":
		case len(typed) > 2 && core.OneEditApart(typed, f.Name):
			misspelled = append(misspelled, "--"+f.Name)
		case narrows(typed, f.Name) || narrows(f.Name, typed):
			longer = append(longer, "--"+f.Name)
		}
	})
	if len(misspelled) > 0 {
		return misspelled
	}
	return longer
}

// narrows reports whether long is short with a word in front that keeps its
// meaning: --body-file is a --file, --add-dep a --dep. --no-body is not a
// --body, and `--dep` on `set` did not ask to remove one.
func narrows(long, short string) bool {
	word, ok := strings.CutSuffix(long, "-"+short)
	return ok && !slices.Contains([]string{"no", "clear", "rm", "remove"}, strings.Split(word, "-")[0])
}
