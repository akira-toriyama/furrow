package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// printAssetTransfer renders the asset half of a move or removal report on
// stdout, under the task lines: each asset that left the source store (gone
// under `gone`, e.g. "moved to archive/" / "deleted"), and each one the source
// KEPT — with who still holds it — so a file staying behind is a stated
// outcome, never a surprise found by `ls`. Silent when nothing was in play.
func printAssetTransfer(tr app.AssetTransfer, dry bool, gone, source string) {
	if len(tr.Deleted) == 0 && len(tr.Kept) == 0 {
		return
	}
	keep := "kept"
	if dry {
		gone, keep = "would be "+gone, "would be kept"
	}
	for _, name := range tr.Deleted {
		fmt.Fprintf(out, "asset %s: %s\n", gone, core.AssetPath(name))
	}
	for _, k := range tr.Kept {
		fmt.Fprintf(out, "asset %s in %s: %s — still held by %s\n", keep, source, core.AssetPath(k.Name), strings.Join(k.HeldBy, ", "))
	}
}

func newArchiveCmd() *cobra.Command {
	var (
		olderThan int
		yes       bool
		repoArgs  []string
	)
	cmd := &cobra.Command{
		Use:   "archive [<id>...]",
		Short: "Retire done tasks to .furrow/archive/ — by id, or the aged sweep (preview unless --yes)",
		Long: "Move done-lane tasks into .furrow/archive/, keeping the hot index light.\n" +
			"With one or more <id>s it retires exactly those tasks (each must be in the\n" +
			"done lane); with no id it sweeps every done task closed more than --older-than\n" +
			"days ago. Without --yes it only previews what would move (the destructive-op\n" +
			"guard from the CLI contract). A task's attached assets go with it; one that\n" +
			"another hot body still shows (a repeat occurrence's, an epic's) also STAYS in\n" +
			"the hot store, and the output says so (`assets {copied, deleted, kept}` in\n" +
			"--json).\n\n" +
			"A done task that a task STAYING in the hot store still depends on is not\n" +
			"archived: the edge would dangle (lint dep-missing) and the dependent would\n" +
			"drop out of `next`. The sweep leaves it and says so (`held_tasks` in --json, with\n" +
			"the dependents in held_by) — it goes on a later sweep, once they have gone\n" +
			"or go with it. Naming such a task by id is refused (exit 2, kind\n" +
			"`referenced`, the edges in details.references.deps) and nothing moves:\n" +
			"name the dependents in the same call once they are done, or drop the edge\n" +
			"with `furrow set <dependent> --rm-dep <id>`. Either store refusing its write —\n" +
			"an older layout (kind schema-upgrade-required) or a duplicate id\n" +
			"(validation) — refuses the whole call before anything moves, and so does\n" +
			"an id archive/ already holds as a DIFFERENT task (validation: give one of\n" +
			"them its own id by hand, carrying everything that names it, which the\n" +
			"error lists). The same task there is a move an interruption\n" +
			"left half done, and the call finishes it with the hot copy: archive/ keeps\n" +
			"its own body when the hot one is blank, and the call is refused\n" +
			"(validation) when the hot body drops a line archive/'s has (its title\n" +
			"heading aside), until merged by hand. While an id sits in both stores,\n" +
			"any call carrying an asset it owns is refused (validation) where the two\n" +
			"copies differ. Two differences git makes are no clash: line endings, in\n" +
			"a file with no NUL byte and never more than one CR before an LF; and the\n" +
			"git-lfs pointer a checkout leaves, against the file it names or a copy\n" +
			"of it whose line endings git converted, when that file is such a file\n" +
			"and does not mix line endings. The error says how to keep both. The\n" +
			"preview reads the hot store alone, so these refusals come with --yes.\n\n" +
			"The age sweep INHERITS THE BOARD SCOPE, like every read: with no -r it folds\n" +
			"only the aged done of the repo your ls/next/search are already scoped to. An\n" +
			"explicit -r (repeatable) swaps that scope; --all-repos sweeps the whole\n" +
			"board, and has to be typed. Both AND with the age guard. -r, --all-repos and\n" +
			"--older-than apply to the sweep only, not to an explicit id list.",
		Args: cobra.ArbitraryArgs,
		Example: "  furrow archive t-k3m9p --yes               # retire one finished task\n" +
			"  furrow archive t-k3m9p t-a1b2c --yes       # retire several by id\n" +
			"  furrow archive --yes                       # fold the board scope's aged done\n" +
			"  furrow archive --all-repos --yes           # fold EVERY repo's aged done\n" +
			"  furrow archive -r owner/app --older-than 7 --yes",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			dry := !yes
			// By-id retire: an explicit list ignores the age/scope knobs, so reject
			// them together rather than silently drop them.
			if len(args) > 0 {
				if cmd.Flags().Changed("older-than") || repoFlagGiven(cmd) {
					return core.Validationf("", "archive <id>... cannot be combined with --older-than, -r/--repo or --all-repos (those scope the age sweep)")
				}
				rep, err := a.ArchiveIDs(args, dry)
				if err != nil {
					return err
				}
				emitArchive(rep, dry, true, 0, nil)
				return nil
			}
			days := a.Cfg.ArchiveOlderThanDays
			if olderThan < 0 {
				return core.Validationf("", "--older-than %d: an age in days cannot be negative", olderThan)
			}
			if cmd.Flags().Changed("older-than") {
				days = olderThan
			}
			if err := repoFlagsErr(cmd); err != nil {
				return err
			}
			repos, err := sweepRepos(cmd, a, repoArgs)
			if err != nil {
				return err
			}
			rep, err := a.Archive(days, dry, repos...)
			if err != nil {
				return err
			}
			emitArchive(rep, dry, false, days, repos)
			return nil
		},
	}
	cmd.Flags().IntVar(&olderThan, "older-than", 0, "age in days (default: config archive.older_than_days) — sweep only")
	addYesFlag(cmd, &yes)
	cmd.Flags().StringSliceVarP(&repoArgs, "repo", "r", nil, "scope the sweep to these repos (owner/repo or a unique short name; repeatable) instead of the board's repo scope — sweep only")
	cmd.Flags().Bool(allReposFlag, false, "sweep the whole board instead of the board's repo scope — sweep only")
	return cmd
}

// emitArchive renders an archive result — a by-id retire (byID) or the age sweep.
// For the sweep, days/repos describe the selection and ride along in JSON; a
// by-id retire omits them (the id list was explicit). Human output previews with
// "would archive …" on a dry run. Honors --json (indented) and --ndjson (compact).
// The asset half rides along (`assets` in JSON, lines after the tasks): what
// went into archive/ with them, and what the hot store KEPT because another
// body still shows it — the one outcome an operator would not expect from
// "move", so it is never silent.
func emitArchive(rep *app.ArchiveReport, dry, byID bool, days int, repos []string) {
	moved := rep.Tasks
	if jsonMode() {
		payload := map[string]any{"dry_run": dry, "tasks": taskRows(moved), "assets": rep.Assets, "held_tasks": rep.Held}
		if !byID {
			if repos == nil {
				repos = []string{}
			}
			payload["older_than_days"] = days
			payload["repos"] = repos
		}
		emitObject(payload)
		return
	}
	verb := "archived"
	if dry {
		verb = "would archive"
	}
	if byID {
		fmt.Fprintf(out, "%s %d task(s) by id\n", verb, len(moved))
	} else {
		// Name the scope in BOTH directions. The wide variant is now the one that had
		// to be asked for (--all-repos), which is exactly why it must still say so: it is
		// the only shape whose blast radius exceeds what the reads in this cwd show.
		// "whole board" is the word `board` already prints for an empty scope.
		scope := " across the whole board"
		if len(repos) > 0 {
			scope = " in " + strings.Join(repos, ", ")
		}
		fmt.Fprintf(out, "%s %d task(s) closed >%dd ago%s\n", verb, len(moved), days, scope)
	}
	for _, t := range moved {
		fmt.Fprintf(out, "  %s  %s\n", t.ID, t.Title)
	}
	printAssetTransfer(rep.Assets, dry, "moved to archive/", "the hot store")
	hold := "held"
	if dry {
		hold = "would be held"
	}
	for _, h := range rep.Held {
		fmt.Fprintf(out, "%s in the hot store: %s  %s — still a dep of %s\n", hold, h.ID, h.Title, strings.Join(h.HeldBy, ", "))
	}
	if dry && len(moved) > 0 {
		fmt.Fprintln(out, "re-run with --yes to apply")
	}
}

// sweepRepos resolves the age sweep's repo selection — the write-side twin of
// scopedQuery, and deliberately the same rule: -r is the scope control, and it
// narrows FROM the board scope. With no -r the sweep inherits the board's
// DefaultRepo (when AutoFilter is on), so it retires exactly the tasks the reads
// in this cwd have been showing; an explicit -r replaces that scope, and
// --all-repos lifts it to the whole board.
//
// The sweep used to ignore the board scope entirely, which made -r mean "narrow
// from ALL repos" here and "narrow from my board scope" in every read — one word,
// two meanings, on the one command that moves files. Inheriting costs the widest
// blast radius the most keystrokes instead of the fewest.
func sweepRepos(cmd *cobra.Command, a *app.App, repoArgs []string) ([]string, error) {
	if allRepos(cmd) {
		return nil, nil
	}
	if cmd.Flags().Changed("repo") {
		return a.ResolveRepos(repoArgs)
	}
	if a.DefaultRepo != "" && a.AutoFilter {
		return []string{a.DefaultRepo}, nil
	}
	return nil, nil
}
