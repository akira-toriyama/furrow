package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func newReconcileCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reconcile <id>...",
		Short: "Record that a task was re-read after a dep closed and is unchanged",
		Long: "Answer `furrow lint`'s reconcile-gap when the re-read changed nothing. A\n" +
			"dep closing is the event a task waited for, so lint warns until someone\n" +
			"writes to the task. Read the task against what the dep delivered; if it\n" +
			"stands as written, this records that in one command:\n" +
			"\n" +
			"  furrow reconcile <id>\n" +
			"  furrow reconcile <id> <id>     # one write, all-or-nothing\n" +
			"\n" +
			"It appends one paragraph to the body and advances `updated`, which clears\n" +
			"the warning:\n" +
			"\n" +
			"  2026-12-18 reconcile: [[t-k3m9p]] closed 2026-12-15 — this task is unchanged.\n" +
			"\n" +
			"with one `[[id]] closed <day>` per dep that closed since the task's last\n" +
			"write, comma-separated, the days in the board's calendar. It is `furrow\n" +
			"note` with the sentence written for you: no field records the re-read, and\n" +
			"the body is the one record of it.\n" +
			"\n" +
			"When the dep DID change the task — it is unblocked, narrower, or no longer\n" +
			"needed — say so in your own words with `furrow note <id> <text>`, or close\n" +
			"it with `furrow done <id>`; either clears the warning too.\n" +
			"\n" +
			"It writes only against a gap, the one lint reports: a task with no dep\n" +
			"closed after its last update is refused (exit 2, the ids in details.no_gap)\n" +
			"and an unknown id is exit 1 (details.missing) — either way nothing is\n" +
			"written, on any task. So a second run on the same task is the refusal, never\n" +
			"a second paragraph. Tasks only: an epic's deps closing is revisit's\n" +
			"epic-dep-done, answered by `furrow epic activate`. revisit's dep-done on the\n" +
			"task is not cleared — it stays until the task leaves the lane or the edge is\n" +
			"pruned (`furrow tidy --done-deps`).\n" +
			"\n" +
			"JSON: --json is ALWAYS an array of {before,after,changed} envelopes, one per\n" +
			"id, each with `appended` (the paragraph) and `reconciled` [{id, closed}] (the\n" +
			"deps it names, `closed` in RFC 3339 UTC); --ndjson streams one per line.",
		Example: "  furrow lint --code reconcile-gap     # the tasks a closed dep left unread\n" +
			"  furrow reconcile t-k3m9p\n" +
			"  furrow reconcile t-k3m9p t-x7q2m",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			var recs map[string]app.Reconciliation
			return emitMutationManyTagged(a, "reconciled", args, nil,
				func() ([]*core.Task, error) {
					after, r, err := a.Reconcile(args)
					recs = r
					return after, err
				},
				func(t *core.Task) map[string]any {
					return map[string]any{"appended": recs[t.ID].Appended, "reconciled": recs[t.ID].Deps}
				},
				func(t *core.Task) string {
					// The deps as the body got them — the paragraph minus the
					// date and the label the row's verb already says, and minus
					// the link brackets, which are the body's notation.
					_, deps, _ := strings.Cut(recs[t.ID].Appended, " reconcile: ")
					deps, _, _ = strings.Cut(deps, " — ")
					return "(" + strings.NewReplacer("[[", "", "]]", "").Replace(deps) + ")"
				})
		},
	}
}
