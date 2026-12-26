package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

func newLintCmd() *cobra.Command {
	var (
		codes    []string
		exclude  []string
		severity string
	)
	cmd := &cobra.Command{
		Use:   "lint",
		Short: "Check index<->body consistency, lanes, deps, links, assets, and config",
		Long: "Validate the store: id shape, id uniqueness within each store and across\n" +
			"the hot board and archive/, a shard not named for the id it holds —\n" +
			"shard-misnamed (error; the next write of its kind files it under its id), a\n" +
			"shard still in an older layout's shape on a board that declares this one —\n" +
			"shard-outdated (error: its older keys are not read until\n" +
			"`furrow upgrade --yes` converts it), lanes, the index<->body\n" +
			"1:1 mapping, dep references and dependency cycles — dep-cycle (error), a date\n" +
			"that has come: a deadline (due-today, due-overdue, warn) or a start date on a\n" +
			"task nobody has begun (start-passed, warn; not beside a due warning on the\n" +
			"same task), each quiet in the lanes [due].ignore_lanes or [start].ignore_lanes\n" +
			"names, a dated task waiting on a dependency promised later than its own due\n" +
			"(due-inversion, warn), the epic linkage — an open task filed under a missing\n" +
			"epic (epic-missing, error) or under a closed one (epic-closed, warn: the epic\n" +
			"closed with work left under it), an open epic with no task on the board or in\n" +
			"the archive (epic-empty, warn; the standing lane is exempt), and cycles in the\n" +
			"epic dep graph (epic-dep-cycle, error), an epic in a lane [epic.lanes] does\n" +
			"not name (epic-unknown-lane, warn: it reads as open, in no role) or in an open\n" +
			"lane with a closed timestamp (epic-open-closed, warn: a merge lost its close,\n" +
			"or its lane left epic.lanes.closed) — each\n" +
			"ONE finding per lane; a mistake in [epic.lanes] itself is a config-clamp\n" +
			"warning, and until it is fixed these two and epic-no-active stay quiet,\n" +
			"git conflict markers left in a body — conflict-marker, a half-merged progress\n" +
			"record (error; `furrow sync` refuses to commit one, this catches the ones\n" +
			"already on the board), dangling [[id]] body links (warn), reconcile gaps — an open task whose done\n" +
			"dependency closed after its last update, or one parked in a\n" +
			"[revisit].watch_lanes lane (warn), asset hygiene — a body's\n" +
			"asset reference whose file is missing (asset-missing), two files whose names\n" +
			"differ only in case (asset-case-clash), orphan and\n" +
			"oversized assets (warn; a task's `refs` entries are verbatim pointers —\n" +
			"file:line or URL — and are NEVER checked for existence), a meta key\n" +
			"config.toml does not define (unknown-meta-key, warn) or a meta value not of\n" +
			"its key's type (meta-type, warn) — each ONE finding per key, on the board's\n" +
			"tasks and epics but not archive/'s — and config clamp warnings (config-clamp;\n" +
			"an error for a lanes.done the order lacks or a lane name with a comma).\n" +
			"Exits 1 (kind lint-errors) if any errors are found; warnings alone exit 0.\n" +
			"Exit 2 is a lint that did not run: an unknown --code, a board that needs\n" +
			"`furrow upgrade`. --json prints the\n" +
			"findings as ONE top-level array of {severity, code, id, message} on stdout\n" +
			"(empty when the board is clean); with an error among them the lint-errors\n" +
			"envelope goes to stderr beside it — read stdout for the findings and the\n" +
			"kind for the verdict.\n\n" +
			"Every problem carries a stable kebab-case `code` — branch on that, never on the\n" +
			"message (the `id` field is contextual: a task id, an epic id, a shard\n" +
			"filename stem (shard-misnamed), an asset name, an `owner/repo`, `meta`,\n" +
			"`archive`, `config`, `global-config`, or `board` — the id of a folded\n" +
			"row: epic-no-active naming several idle repos, archived-not-done several\n" +
			"finished tasks, epic-unknown-lane or epic-open-closed several epics,\n" +
			"unknown-meta-key or meta-type several tasks and epics).\n\n" +
			"Narrow the output with --code (allow-list), --exclude-code (deny-list; wins\n" +
			"over --code), and --severity error|warn (exact level). An unknown --code /\n" +
			"--exclude-code token is exit 2 with the known codes as candidates (a closed\n" +
			"vocabulary, like a lane). Config's [lint].ignore_codes suppresses codes on\n" +
			"every run (an unknown entry there only warns — clamp-don't-reject), and the\n" +
			"[lint.severity] table re-levels one per board (`due-overdue = \"error\"` where\n" +
			"a scheduled CI run should go red on a passed date; demoting an error to\n" +
			"warn also works) — every consumer, this exit code included, sees the\n" +
			"effective level. Two checks are off until the board's config switches\n" +
			"them on: [lint].stale_inbox_days (stale-inbox, warn) and\n" +
			"[lint].epic_required (epic-required, error: an open task filed under no\n" +
			"epic, once the board has one). THE FILTER\n" +
			"DRIVES THE EXIT CODE: a problem filtered out is treated as if lint never found\n" +
			"it, so excluding or ignoring the last error exits 0 (the point — silence a\n" +
			"permanently-dead check so it stops reddening CI), and --severity warn always\n" +
			"exits 0 (errors, if any, are hidden by the filter).\n\n" +
			"A command that writes runs lint's error rules over the board as it stood\n" +
			"before its first write and after its last: an ERROR it did not have is\n" +
			"named in the same command, on stderr\n" +
			"(`note: this write raised lint error <code> on <id>: <message>`), under the\n" +
			"board's policy. A note refuses nothing (the write landed), and a write to a\n" +
			"task already in that error stays quiet. One error is refused instead, before\n" +
			"the write, by `move`, `set` and `apply`: ready-blocked (`furrow move\n" +
			"--help`). A write to a task that brings one more active epic to a repo, past\n" +
			"[epic].max_active_per_repo, gets a note as well (`note: this write goes over\n" +
			"the limit of <n> …`), also on a board that ignores epic-multi-active.",
		Example: "  furrow lint\n" +
			"  furrow lint --severity error         # errors only (the CI gate)\n" +
			"  furrow lint --exclude-code reconcile-gap,epic-no-active\n" +
			"  furrow lint --code dangling-link --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// Validate the flag vocabulary up front: an explicit CLI arg is
			// exit-2-with-candidates on a typo (symmetric with an unknown lane),
			// never a silent empty result. [lint].ignore_codes stays lenient (config
			// policy) — app.Lint warns about an unknown entry there instead.
			codes = splitCSV(codes)
			exclude = splitCSV(exclude)
			if err := core.CheckLintCodes(codes); err != nil {
				return err
			}
			if err := core.CheckLintCodes(exclude); err != nil {
				return err
			}
			if severity != "" && severity != core.SevError && severity != core.SevWarn {
				return &core.Error{
					Code:       core.CodeValidation,
					Kind:       core.KindValidation,
					Msg:        fmt.Sprintf("unknown severity %q (valid: %s, %s)", severity, core.SevError, core.SevWarn),
					Candidates: []string{core.SevError, core.SevWarn},
				}
			}

			// The filter drives BOTH the printout AND the exit code — a problem
			// removed by it is as if lint never found it (see the Long help).
			ps, hasErrors, err := a.LintFiltered(app.LintFilter{Codes: codes, ExcludeCodes: exclude, Severity: severity})
			if err != nil {
				return err
			}

			// A problem stream is list-shaped: emitList's contract (one per
			// line, [] never null, the human table otherwise).
			emitList(ps, func() {
				if len(ps) == 0 {
					fmt.Fprintln(out, "ok — no problems")
				}
				wCode := maxWidth(column(ps, func(p core.Problem) string { return p.Code }))
				wID := maxWidth(column(ps, func(p core.Problem) string { return p.ID }))
				for _, p := range ps {
					fmt.Fprintf(out, "%-5s  %s  %s  %s\n", p.Severity, pad(p.Code, wCode), pad(p.ID, wID), p.Msg)
				}
			})
			if hasErrors {
				// The lint RAN and its verdict is negative: exit 1 under a kind
				// of its own, as doctor's is. Exit 2 stays "the lint did not
				// run" (an unknown --code, an outdated board), so a gate can
				// tell a board with errors from a call it has to fix. The
				// findings are already on stdout; this only carries the verdict.
				return &core.Error{Code: core.CodeUnhealthy, Kind: core.KindLintErrors, Msg: "lint found errors"}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&codes, "code", nil, "show only these lint codes (OR; comma-separated or repeated); unknown = exit 2 + candidates")
	cmd.Flags().StringArrayVar(&exclude, "exclude-code", nil, "hide these lint codes (OR; comma-separated or repeated; wins over --code); unknown = exit 2 + candidates")
	cmd.Flags().StringVar(&severity, "severity", "", "show only this severity (error|warn); note --severity warn hides errors and so exits 0")
	return cmd
}

// splitCSV flattens a repeatable comma-OR flag (--code, --exclude-code) into a
// trimmed, empty-dropped slice — the same "--lane a,b == --lane a --lane b" union the lane
// filter uses, kept here rather than in the app so the code vocabulary check
// (core.CheckLintCodes) can run on a clean token list before the store is even read.
func splitCSV(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, tok := range strings.Split(v, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				out = append(out, tok)
			}
		}
	}
	return out
}
