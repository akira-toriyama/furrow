package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// newConfigCmd is the `config` namespace over furrow's config files — the
// resolved board's .furrow/config.toml and the user-level one that declares
// central boards.
func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and write furrow's config files (board rules and central boards)",
		Long: "Manage furrow's two config files: the resolved board's .furrow/config.toml\n" +
			"(lanes, next, lint — the rules every command reads) and\n" +
			"~/.config/furrow/config.toml (the per-machine file: the [[board]] entries\n" +
			"that say which central board backs the repos under your tree).\n" +
			"`config set` writes one key of either\n" +
			"surgically; `config init` writes the user-level template; `config path`\n" +
			"prints where the user-level file lives.",
		// `furrow config` alone prints help (exit 0); an unknown subcommand
		// (`config show`) is exit 2 with the known names in candidates, matching
		// the root's unknown-command contract instead of swallowing it as exit-0
		// help prose.
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return unknownSubcommandErr(cmd, args[0])
		},
	}
	cmd.AddCommand(newConfigInitCmd(), newConfigPathCmd(), newConfigSetCmd())
	return cmd
}

// newConfigSetCmd is the config WRITER — the one command allowed to touch a
// config.toml (both files stay read-only to every other command). The edit is
// git-config-style surgical: only the key's value span changes, comments and
// ordering survive byte-for-byte.
func newConfigSetCmd() *cobra.Command {
	var user bool
	var board string
	cmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set one config key — the board's config.toml, or --user for the user-level file",
		Long: "Write one key surgically (comments, ordering, and every other byte survive).\n" +
			"The default target is the RESOLVED BOARD's .furrow/config.toml — the same\n" +
			"board every other command operates on; --user targets\n" +
			"~/.config/furrow/config.toml instead: a key of one [[board]] entry\n" +
			"(--board <ref> picks the entry by path or scope — exact, else unique\n" +
			"substring, candidates on a miss; omit it when one entry exists).\n\n" +
			"<key> is dotted (lanes.default, epic.lanes.order, lint.severity.<code>; bare\n" +
			"for a top-level key like mode). A list value is comma-split\n" +
			"(next.lanes ready,in-progress). The writer is STRICT where the reader is\n" +
			"lenient. Each of these is exit 2 and writes nothing:\n" +
			"  - an unknown key, or a lint code that names no check (the vocabulary is in\n" +
			"    candidates)\n" +
			"  - a value a read would clamp away with a warning\n" +
			"  - a value that makes a read clamp ANOTHER key away: dropping a lane from\n" +
			"    lanes.order or epic.lanes.order while a key still names it. The message\n" +
			"    names that key. To rename a lane, add the new name to the order first\n" +
			"    and drop the old one last. The steps between are in the comments on\n" +
			"    [lanes] and [epic.lanes] in the config.toml `furrow init` writes\n" +
			"A file that already has mistakes can be repaired one key at a time: only a\n" +
			"warning the write ADDS refuses it.\n\n" +
			"Where autocommit is on for the board (this machine's [[board]] entry), a\n" +
			"board write is committed right after the command. Elsewhere it stays\n" +
			"uncommitted, like every machine-written file, until `furrow sync` or a\n" +
			"commit by hand.\n\n" +
			"A write changes the config and never a task. Declaring or changing\n" +
			"due.timezone therefore reads every stored start, due and repeat anchor in the\n" +
			"new calendar from the next command on, and the write lists the live series\n" +
			"whose bare dates that moves: an anchor, or the date the series counts from\n" +
			"(its due, or its start when it has no due), that was a day's end — a day's\n" +
			"first instant, for a start — and is now a clock, or falls on another day. A\n" +
			"moved anchor makes the series a timed one (a close settles an instant, not a\n" +
			"day) or counts it from another day; a moved date makes a close settle the day\n" +
			"it reads now. One stderr note per series, and the same messages in --json's\n" +
			"`repeat_warnings` (absent when there are none). Where one write puts the date\n" +
			"back the note prints it: `furrow set <id> --due <day>` (`--start <day>` on a\n" +
			"series of start dates) when only the date moved, and with `--repeat '<rule>'`\n" +
			"when the anchor did (a COUNT starts over). A task with a start beside its due\n" +
			"gets both dates in the command, the start at the clock it showed. A rule that\n" +
			"names its own days and does not land on that day gets the command with a\n" +
			"`--repeat <rule>` placeholder to fill. It prints none, and says why, where the\n" +
			"rule cannot be bound from that day or the board's layout needs `furrow\n" +
			"upgrade` before this furrow may write a task.\n" +
			"The list is read from the calendar the change replaces. On a board that\n" +
			"declared none that is this machine's zone, which the notes name: a series\n" +
			"bound from a machine in another zone cannot be told from here, and a\n" +
			"declaration that lists nothing says so. Dropping the declaration says the\n" +
			"series are read per machine again.\n\n" +
			"Changing epic.max_active_per_repo says on stderr what the new limit lets\n" +
			"happen, and names each repo already past it with its active epics. They\n" +
			"stay active: a lowered limit moves no epic, and refuses only the next one\n" +
			"(`furrow epic move --help`).",
		Example: "  furrow config set lanes.default ready\n" +
			"  furrow config set next.lanes ready,in-progress\n" +
			"  furrow config set --user --board projects autocommit true",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if board != "" && !user {
				return core.Validationf("config", "--board picks a [[board]] entry of the USER config; add --user (the default target, the board's own config.toml, has no entries)")
			}
			var edit *app.ConfigEdit
			var err error
			if user {
				edit, err = app.ConfigSetUser(board, args[0], args[1])
			} else {
				var a *app.App
				if a, err = openApp(); err != nil {
					return err
				}
				edit, err = a.ConfigSetBoard(args[0], args[1])
			}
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
	cmd.Flags().BoolVar(&user, "user", false, "target the user-level config (a [[board]] entry; --board picks it) instead of the board's config.toml")
	cmd.Flags().StringVar(&board, "board", "", "which [[board]] entry to edit (path or scope; exact, else unique substring) — requires --user")
	hintDashText(cmd, 1, "a value starting with '-' needs a `--` separator: furrow config set -- <key> <value>")
	return cmd
}

// newConfigPathCmd prints the resolved path to the user-level config and, when
// that file is half-written, surfaces its clamp warnings on stderr (stdout stays
// the bare path so it still pipes cleanly).
func newConfigPathCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the resolved path to the user-level furrow config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := app.GlobalConfigPath()
			if err != nil {
				return err
			}
			for _, w := range app.GlobalConfigWarnings() {
				stderrWarn(w)
			}
			if jsonMode() {
				emitObject(map[string]string{"path": p})
				return nil
			}
			fmt.Fprintln(out, p)
			return nil
		},
	}
}

// newConfigInitCmd writes the user-level config template, deriving the central
// board's path/scopes from the nearest .furrow when run inside a board.
func newConfigInitCmd() *cobra.Command {
	var pathFlag string
	var scopeFlags []string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write the user-level furrow config (central-board template)",
		Long: "Create ~/.config/furrow/config.toml. Run inside a board it fills the board\n" +
			"path (nearest .furrow) and scope (that board repo's parent) in for you;\n" +
			"--path/--scope override, and elsewhere it writes a placeholder to edit. It\n" +
			"never overwrites an existing config.\n\n" +
			"The output names the path and scopes it wrote (`store` and `scopes` in\n" +
			"--json). They make that board the central board of every directory under\n" +
			"the scopes that has no .furrow or pointer of its own — inside a repo-local\n" +
			"board, its sibling checkouts — and a stderr note says so. A repo-local\n" +
			"board needs no user config at all.",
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
			// command was not run in.
			if len(w.Scopes) > 0 {
				stderrNote(fmt.Sprintf("every directory under %s with no .furrow or pointer of its own now resolves to the board at %s", strings.Join(w.Scopes, ", "), w.Store))
			}
			if jsonMode() {
				emitObject(w)
				return nil
			}
			if !w.Derived {
				fmt.Fprintf(out, "wrote %s (placeholder — set the board path and scopes)\n", w.Path)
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
