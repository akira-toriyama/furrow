package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// rmLongTail is the part `rm` and `epic rm` say in the same words.
const rmLongTail = "Only the board repo's git history brings a deleted record back. While\n" +
	"something still points at it, the preview and the delete are both exit 2 (kind\n" +
	"`referenced`, every reference in details.references). --force severs them: a\n" +
	"[[link]] becomes the bare id, any other reference is dropped, and `updated`\n" +
	"stays. A dep, member or follower in archive/ counts too (`in_archive: true`), a\n" +
	"[[link]] there does not. An attached file that another body still shows is kept,\n" +
	"and the output says so."

func newRmCmd() *cobra.Command {
	var force, yes bool
	cmd := &cobra.Command{
		Use:   "rm <id>...",
		Short: "Delete tasks that should not have been filed (preview unless --yes)",
		Long: "Delete tasks that should not have been filed: shard, body and attached files.\n\n" +
			"  furrow rm t-k3m9p                 # preview: what goes, what points at it\n" +
			"  furrow rm t-k3m9p --yes\n" +
			"  furrow rm t-k3m9p --force --yes   # sever the references\n" +
			"  furrow rm t-a1b2c t-d4e5f --yes   # several, all-or-nothing\n\n" +
			"For work that is done use `furrow archive`, and for work that may come back\n" +
			"the icebox lane. A repeating task takes its series with it: no next occurrence\n" +
			"is created, and the output says so.\n\n" +
			rmLongTail + "\n\n" +
			"--json is one object: {dry_run, force, tasks, references, assets}.",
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
			printAssetTransfer(rep.Assets, rep.DryRun, "deleted", "the board's files")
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
		Short: "Delete an epic filed by mistake (preview unless --yes)",
		Long: "Delete an epic that should not have been filed: shard, body and attached files.\n\n" +
			"  furrow epic rm e-k3m9p                 # preview: what points at it\n" +
			"  furrow epic rm e-k3m9p --yes\n" +
			"  furrow epic rm e-k3m9p --force --yes   # sever the references\n\n" +
			"To close one, use `furrow epic done`. --force leaves its members with no\n" +
			"epic: refile them with `furrow set <id> -e <epic>`.\n\n" +
			"A title names the epic only when no other epic's title holds it, open or closed:\n" +
			"else it is exit 2 (epic-ambiguous), and the epic is named by its id.\n\n" +
			rmLongTail + "\n\n" +
			"--json is one object: {dry_run, force, epics, references, assets}.",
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
			printAssetTransfer(rep.Assets, rep.DryRun, "deleted", "the board's files")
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
