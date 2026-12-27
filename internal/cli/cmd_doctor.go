package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// newDoctorCmd is the machine-wide board-setup health check: it lists what is
// configured and says what is WRONG with it and how to fix it, which is the
// diagnosis a machine with furrow installed but no [[board]] scope could never
// produce on its own (every use was a bare exit 2 naming nothing — the
// 2026-07-16 hole).
func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor [dir...]",
		Short: "Diagnose this machine's board setup: config, boards, scopes, git freshness",
		Long: "Check the machine's board setup end to end, read-only and network-free (it\n" +
			"never fetches), independent of cwd:\n\n" +
			"  - the user-level config parses, and at least one usable [[board]] exists\n" +
			"    (none = the classic half-set-up machine: furrow and even the board are\n" +
			"    installed, but every checkout resolves to nothing — exit 2 at the moment\n" +
			"    of use, naming nothing; doctor names it and hands over the fix; where\n" +
			"    cwd resolves by its own .furrow or pointer, or FURROW_DIR names a\n" +
			"    board, it needs none — info)\n" +
			"  - every board is on disk and on this binary's schema\n" +
			"    (schema-outdated -> `furrow upgrade`; schema-too-new -> update furrow),\n" +
			"    and its config.toml, task shards and epic shards load, those of archive/\n" +
			"    too (board-unreadable names the file that does not)\n" +
			"  - no shard, body, attached file or .local/ of a board is a symbolic link\n" +
			"    that leads out of it (symlink-escape names each: the kind of the\n" +
			"    refusal a command meets there). One at tasks/, epics/, bodies/, .local/\n" +
			"    or a task shard halts writes across the board, and `writable` is false\n" +
			"  - every scope directory exists\n" +
			"  - a git-backed board's freshness vs its upstream, from LOCAL knowledge\n" +
			"    only (as of the last fetch): behind warns \"sync before reading\", ahead\n" +
			"    warns \"unpushed writes\", an in-progress rebase/merge warns too\n" +
			"  - where discovery would NOT pick the board inside its own scopes (a local\n" +
			"    .furrow or pointer wins — info, never unhealthy: opting out is legitimate)\n" +
			"  - discovery is simulated at cwd (informational, except that a pointer\n" +
			"    leading to no board is an error) and at every dir given as an argument\n" +
			"    (an assertion: a dir that resolves to no board is an error naming the\n" +
			"    cause and its fix — add it to a board's scopes when nothing answers it,\n" +
			"    else what the override, pointer or [[board]] that did answer needs)\n\n" +
			"Every finding carries a stable kebab-case `code` (no-boards, board-behind,\n" +
			"board-ahead, scope-shadowed, dir-unresolved, …) — branch on it, never on the\n" +
			"message (the `id` field is contextual: a store path, a scope path, a dir, an\n" +
			"env var name, or `config`). Severity `info` is a fact worth seeing, not a\n" +
			"problem to fix.\n\n" +
			"A board's `repo` is the one its [[board]] entry declares (\"auto\" stays as\n" +
			"written), or, for a board no entry names, the `default_repo` in the board's\n" +
			"own config.toml. The scope in effect at a directory is its line under\n" +
			"`resolution` (`scope_repo` in --json).\n\n" +
			"Exit: 0 = healthy (info-only findings included) / 1 = problems found (any\n" +
			"error or warn; kind `doctor-unhealthy`) — so it can sit in shell init or CI.\n" +
			"--json emits one report object {config, env_furrow_dir, env_furrow_board,\n" +
			"boards, resolutions, problems, healthy}; --ndjson emits it as one compact line.",
		Example: "  furrow doctor                       # check the machine, simulate at cwd\n" +
			"  furrow doctor ~/ws/github.com/me    # assert: this dir must resolve to a board\n" +
			"  furrow doctor --json | jq -e '.healthy'   # shell-init / CI pre-flight",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// An asserted dir must exist — a typo'd path is bad usage (exit 2,
			// symmetric with an unknown lane), not a board-setup finding.
			dirs := make([]string, 0, len(args))
			for _, a := range args {
				abs, err := filepath.Abs(a)
				if err != nil {
					return core.Validationf("", "resolve %q: %v", a, err)
				}
				if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
					return core.Validationf("", "%q is not an existing directory (doctor asserts board resolution AT a dir; fix the path)", a)
				}
				dirs = append(dirs, abs)
			}
			cwd, err := os.Getwd()
			if err != nil {
				return core.Internalf("", "getwd: %v", err)
			}
			r, err := app.Doctor(cmd.Context(), cwd, dirs)
			if err != nil {
				return err
			}
			if jsonMode() {
				emitObject(r)
			} else {
				printDoctorHuman(r)
			}
			if !r.Healthy {
				n := 0
				for _, p := range r.Problems {
					if p.Severity != app.SevInfo {
						n++
					}
				}
				// The findings are already printed; this quiet error only sets
				// the health-check exit code (1) and the stderr envelope.
				return &core.Error{Code: core.CodeUnhealthy, Kind: core.KindDoctorUnhealthy,
					Msg: fmt.Sprintf("doctor found %d problem(s)", n)}
			}
			return nil
		},
	}
}

// boardStateLine is the one-line state a board gets in `doctor`: the schema
// state, or what stands in for it when the store is not there at all.
func boardStateLine(b app.BoardEntry) string {
	state := b.SchemaState
	switch {
	case b.ArchiveOnly:
		state += " (archive/ alone)"
	case !b.Exists && b.OnDisk:
		state = "not a furrow store"
	case !b.Exists:
		state = "missing (not on disk)"
	}
	repo := b.Repo
	if repo == "" {
		repo = "(none)"
	}
	return fmt.Sprintf("  repo: %s  state: %s  writable: %t", repo, state, b.Writable)
}

// printDoctorHuman renders the report: one block per board (its state line,
// scopes and git column), then the resolutions and the findings.
func printDoctorHuman(r *app.DoctorReport) {
	fmt.Fprintf(out, "config: %s\n", r.Config)
	if r.EnvDir != "" {
		fmt.Fprintf(out, "FURROW_DIR: %s\n", r.EnvDir)
	}
	if r.EnvBoard != "" {
		fmt.Fprintf(out, "FURROW_BOARD: %s\n", r.EnvBoard)
	}
	for _, b := range r.Boards {
		fmt.Fprintf(out, "\n%s\n", b.Store)
		fmt.Fprintln(out, boardStateLine(b.BoardEntry))
		fmt.Fprintf(out, "  scopes: %s\n", strings.Join(b.Scopes, ", "))
		fmt.Fprintf(out, "  git: %s\n", gitLine(b.Git))
	}
	fmt.Fprintln(out, "\nresolution:")
	for _, res := range r.Resolutions {
		label := "cwd"
		if res.Asserted {
			label = "dir"
		}
		if !res.Resolved {
			fmt.Fprintf(out, "  %s %s -> (no board)\n", label, res.Dir)
			continue
		}
		scope := res.ScopeRepo
		if scope == "" {
			scope = "no repo scope"
		}
		fmt.Fprintf(out, "  %s %s -> %s (%s, %s)\n", label, res.Dir, res.Store, res.Source, scope)
	}
	fmt.Fprintln(out)
	if len(r.Problems) == 0 {
		fmt.Fprintln(out, "ok — no problems")
		return
	}
	// The id column names WHAT the finding is about — for a board-level code
	// the store path — so two boards' rows are never read as one board's
	// (lint's row shape, t-b3dq).
	wCode := maxWidth(column(r.Problems, func(p core.Problem) string { return p.Code }))
	for _, p := range r.Problems {
		fmt.Fprintf(out, "%-5s  %s  %s  %s\n", p.Severity, pad(p.Code, wCode), p.ID, p.Msg)
	}
	if r.Healthy {
		fmt.Fprintln(out, "ok — notes only, no problems")
	}
}

// gitLine renders a board's git column: the state, with the counts when an
// upstream was actually compared.
func gitLine(g app.DoctorGit) string {
	if g.State != app.GitOK {
		return g.State
	}
	return fmt.Sprintf("ok (ahead %d, behind %d — as of the last fetch)", g.Ahead, g.Behind)
}
