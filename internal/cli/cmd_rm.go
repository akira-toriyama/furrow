package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

const rmLongTail = "It is NOT `archive`: archive RETIRES done work into .furrow/archive/ and is a\n" +
	"round trip (`unarchive`); rm WITHDRAWS a record that should not have been\n" +
	"filed — shard, body, and attached assets are deleted, and nothing brings them\n" +
	"back but the board repo's git history. An asset another body still shows (an\n" +
	"occurrence's, an epic's) is KEPT, and the report says so — deleting it would\n" +
	"blank that body's picture for good. Everyday parking is still the icebox\n" +
	"lane; rm is the exception for a filing made before the decision was.\n\n" +
	"Preview unless --yes (the destructive-op guard archive and tidy share). A\n" +
	"target something still points at is refused — exit 2, kind `referenced`,\n" +
	"every reference in details.references — unless --force, which SEVERS them:\n" +
	"a dep edge is dropped, a live [[id]] link is de-linked to the bare id (the\n" +
	"prose keeps its words), a member is unfiled, an epic dep is dropped, a\n" +
	"successor declaration naming the epic is dropped, and a follower's `follows`\n" +
	"is dropped (its start and due stay the instants they were).\n" +
	"Severing never advances `updated` (bookkeeping, not progress). The id is\n" +
	"never reused.\n" +
	"The deletion is one furrow-owned change, so a plain `furrow sync` (or\n" +
	"autocommit) publishes it."

func newRmCmd() *cobra.Command {
	var force, yes bool
	cmd := &cobra.Command{
		Use:   "rm <id>...",
		Short: "Delete tasks outright — withdraw a filing, never retire done work (preview unless --yes)",
		Long: "Delete tasks — the record itself, not a lane change. All-or-nothing: a miss\n" +
			"removes nothing (exit 1, details.missing; an archived id says so — unarchive\n" +
			"it first). References among the targets themselves never count, so a chain\n" +
			"removes in one call. The deps of archived tasks count as the board's do:\n" +
			"`references` marks them `in_archive: true`, and --force severs them in\n" +
			"archive/, so an `unarchive` never brings back a task waiting on a deleted one.\n\n" +
			"A target carrying a recurrence rule is the series' ONLY live occurrence (a\n" +
			"close hands the rule to the next occurrence; a removal hands it to nobody),\n" +
			"so removing it ENDS the series — no next occurrence is minted, and nothing\n" +
			"afterwards records that the series existed. Preview and apply both say so. It is a\n" +
			"disclosure, not a refusal: refusing is for a target something still points\n" +
			"at.\n\n" + rmLongTail + "\n\n" +
			"--json prints one report: {dry_run, force, tasks, references, assets} —\n" +
			"`tasks` as they were (a live `repeat` among them is the series this ends),\n" +
			"`references` what stands (and, with --force, was severed), `assets` what\n" +
			"goes ({deleted}) and what stays ({kept: [{name, held_by}]}).",
		Example: "  furrow rm t-k3m9p                 # preview: what would go, what points at it (exit 2 while referenced)\n" +
			"  furrow rm t-k3m9p --yes           # delete (refused while referenced)\n" +
			"  furrow rm t-k3m9p --force --yes   # sever the references, then delete\n" +
			"  furrow rm t-a1b2c t-d4e5f --yes   # several, one all-or-nothing write",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			rep, err := a.RemoveTasks(args, app.RemoveOpts{Force: force, Apply: yes})
			if err != nil {
				return err
			}
			printNotes(a)
			if jsonMode() {
				emitObject(map[string]any{"dry_run": rep.DryRun, "force": rep.Force, "tasks": taskRows(rep.Tasks), "references": rep.References, "assets": rep.Assets})
				return nil
			}
			fmt.Fprintf(out, "%s %d task(s)\n", rmVerb(rep.DryRun), len(rep.Tasks))
			for _, t := range rep.Tasks {
				fmt.Fprintf(out, "  %s  %s\n", t.ID, t.Title)
			}
			printSeriesEnd(a, rep.Tasks, rep.DryRun)
			printReferences(rep.References, rep.DryRun)
			printAssetTransfer(rep.Assets, rep.DryRun, "deleted", "the store")
			if rep.DryRun {
				fmt.Fprintln(out, "re-run with --yes to apply")
			}
			return nil
		},
	}
	addRmFlags(cmd, &force, &yes)
	return cmd
}

func newEpicRmCmd() *cobra.Command {
	var force, yes bool
	cmd := &cobra.Command{
		Use:   "rm <epic>",
		Short: "Delete an epic outright — withdraw an epic, never close one (preview unless --yes)",
		Long: "Delete an epic — the record itself, not `epic done`. Its references are its\n" +
			"members (each task's `epic` field), the followers of its day (each task's\n" +
			"`follows` field), the epics whose deps name it, and the live [[e-…]] links in\n" +
			"the board's other bodies. Archived members and followers count as the board's do:\n" +
			"`references` marks them `in_archive: true`, and --force severs them in\n" +
			"archive/, so an `unarchive` never brings back a task naming a deleted epic.\n\n" + rmLongTail + "\n\n" +
			"--json prints one report: {dry_run, force, epics, references, assets} —\n" +
			"`epics` holds the one epic, as `rm` lists its `tasks`. On a\n" +
			"board that sets [lint].epic_required, an unfiled member is what `lint`'s\n" +
			"epic-required then names — refile it with `set -e`.",
		Example: "  furrow epic rm e-k3m9p                 # preview (exit 2 while members or deps reference it)\n" +
			"  furrow epic rm e-k3m9p --yes           # delete (refused while referenced)\n" +
			"  furrow epic rm e-k3m9p --force --yes   # unfile the members, sever, delete",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			rep, err := a.RemoveEpic(args[0], app.RemoveOpts{Force: force, Apply: yes})
			if err != nil {
				return err
			}
			printNotes(a)
			if jsonMode() {
				emitObject(map[string]any{"dry_run": rep.DryRun, "force": rep.Force, "epics": []epicRow{newEpicRow(*rep.Epic)}, "references": rep.References, "assets": rep.Assets})
				return nil
			}
			fmt.Fprintf(out, "%s epic\n  %s  %s\n", rmVerb(rep.DryRun), rep.Epic.ID, rep.Epic.Title)
			printReferences(rep.References, rep.DryRun)
			printAssetTransfer(rep.Assets, rep.DryRun, "deleted", "the store")
			if rep.DryRun {
				fmt.Fprintln(out, "re-run with --yes to apply")
			}
			return nil
		},
	}
	addRmFlags(cmd, &force, &yes)
	return cmd
}

func addRmFlags(cmd *cobra.Command, force, yes *bool) {
	cmd.Flags().BoolVar(force, "force", false, "sever what still references the target (dep edges, [[links]], members, epic deps, follows) instead of refusing")
	addYesFlag(cmd, yes)
}

// archivedMark tells a reference in archive/ from one on the board.
func archivedMark(m app.MemberRef) string {
	if m.InArchive {
		return ", archived"
	}
	return ""
}

func rmVerb(dry bool) string {
	if dry {
		return "would remove"
	}
	return "removed"
}

// printSeriesEnd names the recurrence a removal destroys, on the preview and on
// the apply alike (the apply is where an operator who skipped the preview with
// --yes finds out at all).
//
// A live rule is held by exactly ONE task — a close consumes it and hands it to
// the occurrence — so rm is the only path outside a spent rule that ends a
// series, and it leaves nothing behind to say so: the board lints clean and the
// board repo's git history is the only way back. A WARNING, never a refusal:
// refusing is reserved for a target another entity still points at (`referenced`),
// while the preview exists precisely to disclose what the deletion destroys.
//
// `epic rm` has no twin: an epic holds no rule.
func printSeriesEnd(a *app.App, tasks []core.Task, dry bool) {
	for i := range tasks {
		t := &tasks[i]
		if t.Repeat == "" {
			continue
		}
		when := ""
		// The date the series counts from: its due, or its start when it has no
		// due. A rule with neither is only reachable from a shard furrow did not
		// write (`lint` names it repeat-invalid); the disclosure still stands
		// without it.
		switch {
		case t.Due != nil:
			when = ", due " + calendarTime(a, *t.Due)
		case t.Start != nil:
			when = ", start " + calendarTime(a, *t.Start)
		}
		if dry {
			fmt.Fprintf(out, "repeat: %s carries a series (%s%s) — removing it ends the series; no next occurrence is minted\n", t.ID, t.Repeat, when)
			continue
		}
		fmt.Fprintf(out, "repeat: %s carried a series (%s%s) — the series ended; no next occurrence was minted\n", t.ID, t.Repeat, when)
	}
}

// printReferences renders the reference list under the target lines — what
// --force would sever on a preview, what it did sever on an apply. Silent
// when nothing referenced the targets (a report that passed on its own).
func printReferences(r app.References, dry bool) {
	if r.Empty() {
		return
	}
	if dry {
		fmt.Fprintln(out, "references (severed by --force):")
	} else {
		fmt.Fprintln(out, "references severed:")
	}
	for _, d := range r.Deps {
		at := ""
		if d.InArchive {
			at = "  (archived)"
		}
		fmt.Fprintf(out, "  dep      %s -> %s%s\n", d.From, d.To, at)
	}
	if hot, archived := app.SplitArchived(r.Members); len(archived) > 0 {
		fmt.Fprintf(out, "  members: %d on the board, %d in archive/\n", len(hot), len(archived))
	}
	for _, m := range r.Members {
		fmt.Fprintf(out, "  member   %s in %s (unfiled%s)\n", m.Task, m.Epic, archivedMark(m))
	}
	for _, d := range r.EpicDeps {
		fmt.Fprintf(out, "  epic dep %s -> %s\n", d.From, d.To)
	}
	for _, f := range r.Followers {
		fmt.Fprintf(out, "  follower %s of %s (follows dropped%s)\n", f.Task, f.Epic, archivedMark(f))
	}
	for _, d := range r.Successors {
		fmt.Fprintf(out, "  successor %s -> %s (declaration dropped)\n", d.From, d.To)
	}
	for _, l := range r.Links {
		fmt.Fprintf(out, "  link     %s [[%s]]\n", core.BodyPath(l.From), l.To)
	}
}
