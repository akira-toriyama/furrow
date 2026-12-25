package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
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
		Long: "Parse `SetLane-task: <body-link> [<lane>]` directives from a blob of text\n" +
			"(a PR body or commit message, via --text-file or stdin) and apply them to the\n" +
			"store. CI/VCS-agnostic: any GitHub specifics stay in the calling workflow.\n\n" +
			"<body-link> names the task: its bare id (`t-k3m9p`), or a path or URL that\n" +
			"contains `/bodies/<id>.md` (`.furrow/bodies/t-k3m9p.md`, or that file's URL\n" +
			"on the forge).\n\n" +
			"A directive's lane is the MERGE TARGET: where the task should be once the PR\n" +
			"lands. Omit it to only annotate the body.\n\n" +
			"  --on merge  moves the task to the target, except that a task in a terminal\n" +
			"              lane is not reopened: a non-terminal target leaves it where it\n" +
			"              is. A terminal target still applies, so a `done` footer closes\n" +
			"              a task parked (waiting, icebox) while the PR was open.\n" +
			"  --on open   nudges the task to --open-lane (default in-progress) only when\n" +
			"              the target says the PR is the task's work: the done lane, or a\n" +
			"              non-terminal lane at or after --open-lane in [lanes].order. Any\n" +
			"              other target (a lane before --open-lane, or a parked lane) is a\n" +
			"              PR that is not the task's work, and the task stays. A terminal\n" +
			"              task is never nudged, and the target itself never applies at\n" +
			"              open, so `done` closes a task only at merge.\n\n" +
			"A task that stays is annotated like any other (given --source), and its outcome\n" +
			"names why in `kept_reason` (task-terminal | target-before-open-lane |\n" +
			"target-parked),\n" +
			"with a `note:` line on stderr outside --json. A kept directive is an expected\n" +
			"state, not a failure: exit 0.\n\n" +
			"A line is a directive attempt when its first word starts with `Set`,\n" +
			"contains `-task` and is followed by a colon (`-`, `*` and `>` markers\n" +
			"before it, and letter case, are ignored). Only `SetLane-task:` naming a\n" +
			"task is a directive. Any other such line — `SetLanes-task:`, a blank\n" +
			"before the colon, no task named — is a failed directive: kind validation,\n" +
			"no `id`, the line quoted in `message`. Every other line is prose and is\n" +
			"never read, so a keyword misspelt out of that shape (no colon, no\n" +
			"`-task`) is still silent: --dry-run shows what was read.\n\n" +
			"An attempt inside a fenced code block (``` or ~~~) or an HTML comment is an\n" +
			"example, not a directive: it moves nothing, fails nothing, and is listed in\n" +
			"`unread` (`line_number`, `text`, `inside`: code-block | html-comment), or as\n" +
			"a `line <n>  not read` row outside --json. When the block or the comment\n" +
			"never ends, the attempt may be the real footer below a lost closing line, so\n" +
			"it is a failed directive (kind validation), and `message` names the line to\n" +
			"close.\n\n" +
			"Validation is non-blocking: a failed directive (an unknown id or lane, a\n" +
			"line that is not a directive, a move to a lane `furrow next` reads of a task\n" +
			"whose dep is not done — kind ready-blocked, `furrow move --help`) is reported\n" +
			"in its own outcome while the valid directives still apply. A run with a\n" +
			"failed directive exits 1 with kind apply-failed, whatever the reasons were;\n" +
			"each outcome keeps its own reason, spelled as a failed command spells it:\n" +
			"`kind` to branch on, `message`, and `exit`, the code that error is on its\n" +
			"own. --json prints the full per-directive report to stdout. Any other\n" +
			"non-zero exit is an apply that did not get to report.\n\n" +
			"--dry-run runs the apply itself with its writes absorbed and reports what\n" +
			"each directive WOULD do (`would move → <lane>`, `would be kept in <lane>`,\n" +
			"`would annotate`, `no change`, `error`) — the local gate before\n" +
			"`gh pr create`, where the CI apply is non-blocking and a bad footer would\n" +
			"otherwise surface only after the merge left the lane untouched. A refusal\n" +
			"of a directive's move (a refused close, a board that needs\n" +
			"`furrow upgrade`) is `action: \"error\"` with `kind`, `message` and `exit`, and the\n" +
			"exit code is the real apply's; a refusal of the annotation aborts the run\n" +
			"with that error, in the dry run as in the apply. The JSON report is the\n" +
			"same shape plus `dry_run: true`, except that a close reports\n" +
			"`will_repeat` / `will_complete` in place of `repeat_report` (the occurrence id a\n" +
			"dry run draws is not the one the apply will draw). The verdict is as of\n" +
			"the dry run: whether a bounded rule repeats or completes can change\n" +
			"before the apply.",
		Example: "  furrow apply --on merge --dry-run --text-file pr.md   # what the footer in pr.md would do; writes nothing",
		Args:    cobra.NoArgs,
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
			if openLane == "" {
				openLane = app.DefaultOpenLane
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
// flag is empty or "-" (the `-`=stdin convention every file flag shares).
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
