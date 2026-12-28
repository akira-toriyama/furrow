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
		Long: "Record that a task still stands as written after a dep closed.\n\n" +
			"  furrow lint --code reconcile-gap     # the tasks a closed dep left unread\n" +
			"  furrow reconcile t-k3m9p\n" +
			"  furrow reconcile t-k3m9p t-x7q2m     # several, all-or-nothing\n\n" +
			"This answers `furrow lint`'s reconcile-gap. Read the task against what the dep\n" +
			"delivered first. When the dep did change it, say so with `furrow note <id>\n" +
			"<text>`, or close it with `furrow done <id>`: either clears the warning too.\n\n" +
			"It appends one paragraph to the body, which advances `updated`:\n\n" +
			"  2026-12-18 reconcile: [[t-k3m9p]] closed 2026-12-15 — this task is unchanged.\n\n" +
			"It writes only against a gap: a task with no dep closed since its last update\n" +
			"is exit 2 (the ids in details.no_gap), and nothing is written on any task. It\n" +
			"takes no epic: revisit's epic-dep-done is answered by `furrow epic move`.\n" +
			"revisit's dep-done on the task stays until the task leaves the lane or\n" +
			"`furrow tidy --done-deps` prunes the edge.\n\n" +
			"--json is an array of {before, after, changed}, one per id, each with\n" +
			"`appended` (the paragraph) and `reconciled` [{id, closed}].",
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
