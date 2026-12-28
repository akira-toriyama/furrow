package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// newConfigCmd is the `config` namespace over furrow's config files — the
// resolved board's .furrow/config.toml and the user-level one that declares
// central boards.
func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Create or change furrow's config files (a board's, this machine's)",
		Long: "Create or change furrow's two config files.\n\n" +
			"  furrow config set next.lanes ready,in-progress\n" +
			"  furrow config set --user --board projects autocommit true\n" +
			"  furrow config init\n\n" +
			"A board's .furrow/config.toml has the rules every command reads: lanes, `next`,\n" +
			"lint, dates. ~/.config/furrow/config.toml is this machine's: its [[board]]\n" +
			"entries say which central board answers in which directories (`furrow doctor`).",
		// `furrow config` alone prints help (exit 0); an unknown subcommand
		// (`config show`) is exit 2 naming the known ones, matching the root's
		// unknown-command contract instead of swallowing it as exit-0 help prose.
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return unknownSubcommandErr(cmd, args)
		},
	}
	cmd.AddCommand(newConfigInitCmd(), newConfigSetCmd())
	return cmd
}

// newConfigSetCmd is the config WRITER — the one command allowed to touch a
// config.toml (both files stay read-only to every other command). The edit is
// git-config-style surgical: only the key's value span changes, comments and
// ordering survive byte-for-byte.
func newConfigSetCmd() *cobra.Command {
	var user bool
	var board string
	set := func(key, value string) (*app.ConfigEdit, error) {
		if board != "" && !user {
			return nil, core.Validationf("config", "--board picks a [[board]] entry of the USER config; add --user (the default target, the board's own config.toml, has no entries)")
		}
		if user {
			return app.ConfigSetUser(board, key, value)
		}
		a, err := openApp()
		if err != nil {
			return nil, err
		}
		return a.ConfigSetBoard(key, value)
	}
	cmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set one config key of the board, or (--user) of this machine",
		Long: "Set one key of a config file. Comments, order and every other byte stay.\n\n" +
			"  furrow config set due.timezone Asia/Tokyo\n" +
			"  furrow config set next.lanes ready,in-progress      # a list\n" +
			"  furrow config set lint.severity.due-overdue error\n" +
			"  furrow config set --user --board projects autocommit true\n" +
			"  furrow vocab config-keys                            # every key of a board\n\n" +
			"The file is the .furrow/config.toml of the board that every other command uses.\n" +
			"With --user it is ~/.config/furrow/config.toml, and the key is one of a\n" +
			"[[board]] entry. --board picks the entry by its path or scope, or by a part that\n" +
			"no other entry has. With one entry it is not needed.\n\n" +
			"A key or a value that a read would ignore is exit 2, and nothing is written. So\n" +
			"is a value that makes a read ignore another key, such as a lanes.order without a\n" +
			"lane that another key names. To rename a lane, add the new name first and drop\n" +
			"the old one last. The config.toml that `furrow init` writes has the steps, in\n" +
			"the comments on [lanes] and [epic.lanes]. Mistakes the file already has do not\n" +
			"stop a write. An empty value is exit 2 for every key, and the error has the line\n" +
			"to write by hand when the key can be empty.\n\n" +
			"If this machine's [[board]] entry has autocommit on, a change to that board is\n" +
			"committed at once. Elsewhere `furrow sync` commits it.\n\n" +
			"A write changes no task. So a new due.timezone reads the stored dates in another\n" +
			"calendar, and a repeating task can move to another day or get a time of day. A\n" +
			"note on stderr names each such task, with the command that puts its day back if\n" +
			"there is one; `repeat_warnings` in --json has the same notes. After a lower\n" +
			"epic.max_active_per_repo, the active epics stay active, and a note names the\n" +
			"repos past the limit. A note counts what is still in a lane you dropped.",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(2)(cmd, args); err != nil {
				return err
			}
			if blank(args[0]) || !blank(args[1]) {
				return nil
			}
			// An empty value is refused for every key, in here because emptyArg,
			// which answers every other command, cannot say which line to write.
			_, err := set(args[0], "")
			return err
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			edit, err := set(args[0], args[1])
			if err != nil {
				return err
			}
			// Both modes, as the task writes say theirs: stderr for the operator,
			// `repeat_warnings` for a front-end that reads only stdout.
			noteOnce(edit.RepeatWarnings)
			if jsonMode() {
				emitObject(edit)
				return nil
			}
			if len(edit.Changed) == 0 {
				fmt.Fprintf(out, "unchanged %s  (%s)\n", edit.Key, edit.File)
				return nil
			}
			fmt.Fprintf(out, "set %s = %s  (%s)\n", edit.Key, args[1], edit.File)
			return nil
		},
	}
	cmd.Flags().BoolVar(&user, "user", false, "set a key of a [[board]] entry in the user-level config")
	cmd.Flags().StringVar(&board, "board", "", "the [[board]] entry to edit, by path or scope (needs --user)")
	hintDashText(cmd, 1, "a value starting with '-' needs a `--` separator: furrow config set -- <key> <value>")
	return cmd
}

// newConfigInitCmd writes the user-level config template, deriving the central
// board's path/scopes from the nearest .furrow when run inside a board.
func newConfigInitCmd() *cobra.Command {
	var pathFlag string
	var scopeFlags []string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write the user-level furrow config (central-board template)",
		Long: "Create ~/.config/furrow/config.toml, which names the central board.\n\n" +
			"  furrow config init                                 # in the board's repo\n" +
			"  furrow config init --path ~/ws/board/.furrow --scope ~/ws\n\n" +
			"Inside a board, init fills in its path and one scope, the directory that holds\n" +
			"its repo. Elsewhere, without --path, it writes a placeholder to edit. It never\n" +
			"overwrites the file.\n\n" +
			"The board then answers in every directory under the scopes that has no .furrow\n" +
			"or pointer of its own. Inside a repo-local board, that is the checkouts beside\n" +
			"it, and such a board needs no user config at all. The output, `store` and\n" +
			"`scopes` in --json, is what was written.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return core.Internalf("", "getwd: %v", err)
			}
			w, err := app.InitGlobalConfig(cwd, pathFlag, scopeFlags)
			if err != nil {
				return err
			}
			// Said in both modes: the file now answers for directories this
			// command was not run in, or will once its path names a board.
			if len(w.Scopes) > 0 {
				under := fmt.Sprintf("every directory under %s with no .furrow or pointer of its own", strings.Join(w.Scopes, ", "))
				if w.Derived {
					stderrNote(fmt.Sprintf("%s now resolves to the board at %s", under, w.Store))
				} else {
					stderrNote(fmt.Sprintf("the path in %s is a placeholder, so no board answers there yet: name yours with `furrow config set --user path <dir>/.furrow`, and %s resolves to it", w.Path, under))
				}
			}
			if jsonMode() {
				emitObject(w)
				return nil
			}
			if !w.Derived {
				unset := "the board path and scopes"
				if len(w.Scopes) > 0 {
					unset = "the board path"
				}
				fmt.Fprintf(out, "wrote %s (placeholder — set %s)\n", w.Path, unset)
				return nil
			}
			scopes := "(placeholder — set them)"
			if len(w.Scopes) > 0 {
				scopes = strings.Join(w.Scopes, ", ")
			}
			fmt.Fprintf(out, "wrote %s (board filled in from context — review it)\n  path:   %s\n  scopes: %s\n", w.Path, w.Store, scopes)
			return nil
		},
	}
	cmd.Flags().StringVar(&pathFlag, "path", "", "central .furrow path (overrides context derivation)")
	cmd.Flags().StringArrayVar(&scopeFlags, "scope", nil, "scope dir the board activates under (repeatable; overrides derivation)")
	return cmd
}
