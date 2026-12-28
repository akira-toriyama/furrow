package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

func newApplyCmd() *cobra.Command {
	var (
		textFile string
		source   string
		on       string
		openLane string
		dryRun   bool
	)
	cmd := &cobra.Command{
		Use:   "apply --on <open|merge> [--source <src>] [--text-file <path>] [--dry-run]",
		Short: "Apply SetLane-task directives parsed from PR/commit text",
		Long: "Apply the SetLane-task directives in the text of a pull request or a commit.\n\n" +
			"  furrow apply --on merge --dry-run --text-file pr.md   # what pr.md would do\n" +
			"  furrow apply --on open --source furrow#42 < pr.md\n" +
			"  furrow apply --on merge --source furrow#42 --text-file pr.md --json\n\n" +
			"A directive is a line `SetLane-task: <task> [<lane>]`. <task> is a task's id, or\n" +
			"a path or URL that holds `/bodies/<id>.md`. <lane> is where the task goes at the\n" +
			"merge; without it, the task stays.\n\n" +
			"  --on merge  moves the task to <lane>. A task in a terminal lane is not\n" +
			"              reopened: only another terminal lane moves it.\n" +
			"  --on open   moves the task to --open-lane if <lane> says that the pull\n" +
			"              request is the task's work: the done lane, or a non-terminal\n" +
			"              lane at or after --open-lane in [lanes].order. A task in a\n" +
			"              terminal lane stays.\n\n" +
			"--source also records the event in the task's body. A task that stays is no\n" +
			"failure: `kept_reason` is task-terminal, target-before-open-lane or\n" +
			"target-parked.\n\n" +
			"A line whose first word starts with `Set` and holds `-task`, with a colon after\n" +
			"it, fails when it is not spelled as above, or goes on after <lane>. Any other\n" +
			"line is prose, so a worse misspelling goes unreported: --dry-run shows what was\n" +
			"read. A directive in a code block or an HTML comment is an example, listed in\n" +
			"`unread`. It fails if the block or the comment never ends.\n\n" +
			"One failed directive does not stop the others. In --json each is in `outcomes`:\n" +
			"`action` is moved, annotated, skipped or error, and an error has the `kind`,\n" +
			"`message` and `exit` of a failed command. The run is then exit 1, kind\n" +
			"`apply-failed`. Any other non-zero exit is an apply with no report.\n\n" +
			"--dry-run writes nothing and exits as the apply would. Its report has\n" +
			"`dry_run: true`, and a close has `will_repeat` or `will_complete` in place of\n" +
			"`repeat_report` (`furrow done --help`).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := app.ApplyMode(on)
			if mode != app.OnOpen && mode != app.OnMerge {
				return core.Validationf("", "--on must be open|merge, got %q", on)
			}
			text, err := readBodyText(cmd, textFile)
			if err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			var res app.ApplyResult
			if dryRun {
				res, err = a.PreviewDirectives(text, source, mode, openLane)
			} else {
				res, err = a.ApplyDirectives(text, source, mode, openLane)
			}
			if err != nil {
				return err
			}
			printApplyResult(a, res, openLane)
			if res.WorstCode() != int(core.CodeOK) {
				// Non-blocking by contract: stdout already carries the full report.
				// sync-task-lane.yml tells this exit from a report-less failure
				// by that report, and comments and warns on a job it keeps green.
				// One exit and one kind whatever the reasons were: a missing id
				// was exit 1 and an unknown lane exit 2, so a mixed footer took
				// the worse number and read as bad usage of apply itself.
				return &core.Error{Code: core.CodeUnhealthy, Kind: core.KindApplyFailed, Msg: applyErrorSummary(res)}
			}
			return nil
		},
	}
	// Not --body-file and --ref: those name a task's body file and a task's
	// ref on add / edit (t-dv7h). Here the file is the text read for
	// directives, and the label says where that text came from.
	cmd.Flags().StringVar(&textFile, "text-file", "", "file holding the PR/commit text (default, or '-': read stdin)")
	cmd.Flags().StringVar(&source, "source", "", "where the text came from, recorded in the task body, e.g. furrow#42")
	cmd.Flags().StringVar(&on, "on", "", "event being applied: open|merge (required)")
	cmd.Flags().StringVar(&openLane, "open-lane", app.DefaultOpenLane, "lane a task is nudged to on --on open")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "validate and report what each directive would do; write nothing")
	_ = cmd.MarkFlagRequired("on")
	return cmd
}

// readBodyText returns the directive text from --text-file, or stdin when the
// flag is not given or "-" (the `-`=stdin convention every file flag shares).
func readBodyText(cmd *cobra.Command, path string) (string, error) {
	if path != "" && path != "-" {
		// Not readBodyFile: that one refuses a file with no text, because add
		// and edit were promised a body. This text is a PR description, and an
		// empty one names no directive — the empty report stdin already gets.
		// From v10.0.0 the shared reader brought that refusal here, where
		// sync-task-lane.yml turns it into a red job for a PR that has no
		// description (t-264j).
		return readFileArg("--text-file", path)
	}
	return readTextArg(cmd, "-")
}

// printApplyResult renders the apply report: the whole ApplyResult object in
// machine mode (indented under --json, one compact line under --ndjson), else
// one human line per directive, plus a stderr note for each kept one, then one
// line per directive that was not read.
func printApplyResult(a *app.App, res app.ApplyResult, openLane string) {
	if jsonMode() {
		emitObject(res)
		return
	}
	if len(res.Outcomes) == 0 {
		fmt.Fprintln(out, "no SetLane-task directives found")
	}
	moved, annotated, kept := "moved", "annotated", "kept in"
	if res.DryRun {
		moved, annotated, kept = "would move", "would annotate", "would be kept in"
	}
	for _, o := range res.Outcomes {
		// Before the action switch: a kept directive's action is "annotated" or
		// "skipped", and rendering it as such read exactly like a lane-less
		// footer — the author never learned their lane was not applied.
		if o.Kept != "" {
			line := kept + " " + o.To
			if o.Action == "annotated" {
				line += ", " + annotated
			}
			fmt.Fprintf(out, "%s  %s\n", o.ID, line)
			stderrNote(keptNote(app.ApplyMode(res.On), o, openLane))
			continue
		}
		switch o.Action {
		case "moved":
			fmt.Fprintf(out, "%s  %s → %s\n", o.ID, moved, o.To)
			// A close can CREATE the next occurrence. Saying so only in --json
			// left the human arm reporting a lane move while a task appeared out
			// of nowhere in someone's next sync.
			if o.WillRepeat {
				fmt.Fprintf(out, "%s  would also create the next occurrence\n", o.ID)
			}
			// The other outcome of the same close, said for the reason the real
			// path says it: an operator who reads only "would move → done" cannot
			// tell a chore that carries on from one that stops here.
			if o.WillComplete {
				fmt.Fprintf(out, "%s  would complete the series — no further occurrences\n", o.ID)
			}
			if r := o.Repeat; r != nil && (r.Completed || r.Created != nil) {
				fmt.Fprintf(out, "%s  %s\n", o.ID, seriesLine(a, r))
			}
		case "annotated":
			fmt.Fprintf(out, "%s  %s\n", o.ID, annotated)
		case "error":
			// A line that is not a directive names no task: its message
			// quotes the line, and there is no id to lead with.
			if o.ID == "" {
				fmt.Fprintf(out, "error: %s\n", o.Error)
				continue
			}
			fmt.Fprintf(out, "%s  error: %s\n", o.ID, o.Error)
		default: // skipped
			fmt.Fprintf(out, "%s  no change\n", o.ID)
		}
	}
	for _, u := range res.Unread {
		where := "a code block"
		if u.Inside == core.RegionComment {
			where = "an HTML comment"
		}
		fmt.Fprintf(out, "line %d  not read, inside %s: %s\n", u.Line, where, u.Text)
	}
}

// keptNote says on stderr why a kept directive's task stayed where it is.
func keptNote(mode app.ApplyMode, o app.ApplyOutcome, openLane string) string {
	switch o.Kept {
	case app.KeptTaskTerminal:
		if mode == app.OnOpen {
			return fmt.Sprintf("%s stays in %s: opening a PR does not reopen a task in a terminal lane", o.ID, o.To)
		}
		return fmt.Sprintf("%s stays in %s: a merge does not reopen a task in a terminal lane, so the footer's %s is not applied (`furrow move %s %s` if the work really reopens)", o.ID, o.To, o.Lane, o.ID, core.ShellQuote(o.Lane))
	case app.KeptTargetBeforeOpenLane:
		return fmt.Sprintf("%s stays in %s: the footer's %s comes before --open-lane %s in [lanes].order, so this PR is not the task's work; the lane applies at merge", o.ID, o.To, o.Lane, openLane)
	case app.KeptTargetParked:
		return fmt.Sprintf("%s stays in %s: the footer's %s is a parked lane, so this PR is not the task's work; the lane applies at merge", o.ID, o.To, o.Lane)
	}
	return fmt.Sprintf("%s stays in %s (%s)", o.ID, o.To, o.Kept)
}

// applyErrorSummary is the stderr message when one or more directives failed.
func applyErrorSummary(res app.ApplyResult) string {
	var n int
	for _, o := range res.Outcomes {
		if o.Action == "error" {
			n++
		}
	}
	// "footer line", not "directive": a row can be a line that is not one.
	return fmt.Sprintf("%d of %d footer line(s) failed", n, len(res.Outcomes))
}
