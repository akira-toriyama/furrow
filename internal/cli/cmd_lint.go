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
		Long: "Check the board: its ids, lanes, dates, deps, epics, bodies, assets and config.\n\n" +
			"  furrow lint\n" +
			"  furrow lint --severity error              # errors only (a CI gate)\n" +
			"  furrow lint --code dangling-link --json\n" +
			"  furrow lint --exclude-code reconcile-gap,epic-no-active\n" +
			"  furrow vocab lint-codes                   # every code\n\n" +
			"A finding has a severity (error or warn), a `code` to branch on, and a message\n" +
			"that says what is wrong and how to fix it.\n" +
			"--json prints ONE top-level array of {severity, code, id, message}, empty for a\n" +
			"clean board. What `id` holds depends on the code: a task or an epic id, the\n" +
			"name of a shard or an asset, an `owner/repo`, `meta`, `archive`, `config` or\n" +
			"`global-config`. It is `board` for one finding about several tasks or epics.\n\n" +
			"Exit 1, kind `lint-errors`, means that lint found an error, and the findings are\n" +
			"on stdout all the same. Warnings alone are exit 0. Any other exit means that\n" +
			"lint did not run.\n\n" +
			"A finding that a filter leaves out does not count for the exit code, so\n" +
			"`--severity warn` is always exit 0. In the board's config.toml,\n" +
			"[lint].ignore_codes leaves codes out of every run, and [lint.severity] sets the\n" +
			"severity of a code, such as due-overdue = \"error\". Three checks are off until\n" +
			"[lint] has their key: archive-backlog (archive_done), stale-inbox\n" +
			"(stale_inbox_days) and epic-required (epic_required).\n\n" +
			"A write that brings a new lint error to the board still lands, and says on\n" +
			"stderr `note: this write raised lint error <code> on <id>: <message>`. Only\n" +
			"ready-blocked is refused instead, by `move`, `set` and `apply` (`furrow move\n" +
			"--help`).",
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
	cmd.Flags().StringArrayVar(&codes, "code", nil, "show only these codes (repeatable; comma-separated)")
	cmd.Flags().StringArrayVar(&exclude, "exclude-code", nil, "leave out these codes (repeatable; comma-separated; wins over --code)")
	cmd.Flags().StringVar(&severity, "severity", "", "show only this severity: error | warn")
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
