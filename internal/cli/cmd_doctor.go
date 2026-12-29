package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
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
		Short: "Check this machine's setup: config, boards, scopes, git freshness",
		Long: "Check this machine's furrow setup: the user config, its boards and their scopes.\n\n" +
			"  furrow doctor                       # this machine, and the board of cwd\n" +
			"  furrow doctor ~/ws/github.com/me    # also fail if no board answers there\n" +
			"  furrow doctor --json | jq -e .healthy\n\n" +
			"doctor reads and never fetches, so a board is ahead or behind as of the last\n" +
			"fetch. It finds a config, board or shard that does not load, a schema that is\n" +
			"not this binary's, a missing scope, and a link that leads out of a board.\n" +
			"It also says which board answers at cwd and at each directory you name.\n\n" +
			"A finding has a severity (error, warn or info), a `code` to branch on, an `id`,\n" +
			"and a message with the fix. `furrow vocab doctor-codes` prints the codes. The\n" +
			"code decides what `id` holds: a path, the name of an environment variable, or\n" +
			"`config`.\n\n" +
			"Exit 1, kind `doctor-unhealthy`, means an error or a warn. An info is a fact to\n" +
			"know, not a problem, and is exit 0.\n\n" +
			"--json is one object: {config, env_furrow_dir, env_furrow_board, boards,\n" +
			"resolutions, problems, healthy}. In `resolutions`, `scope_repo` is the repo that\n" +
			"commands are scoped to in that directory. A board's `repo` is only what its\n" +
			"[[board]] entry declares, or its own config.toml if it has no entry.\n" +
			"`git.uncommitted_bodies` counts the bodies written, edited or removed since the\n" +
			"last commit. For the keys that `furrow board --json` has too, read\n" +
			"`furrow board --help`. `mode` is \"\" when the config.toml was not read.",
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

// boardModeLine is the two facts that say who commits a board's writes: its mode,
// and whether this machine's autocommit is on for it.
func boardModeLine(b app.BoardEntry) string {
	mode, auto := b.Mode, "off"
	if mode == "" {
		mode = "(unknown)" // the board's config.toml was not read
	}
	if b.AutoCommit {
		auto = "on"
	}
	return fmt.Sprintf("  mode: %s  autocommit: %s", mode, auto)
}

// printDoctorHuman renders the report: one block per board (its state and mode
// lines, scopes and git column), then the resolutions and the findings.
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
		fmt.Fprintln(out, boardModeLine(b.BoardEntry))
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
// upstream was actually compared, and the uncommitted bodies when there are any.
func gitLine(g app.DoctorGit) string {
	line := g.State
	if g.State == app.GitOK {
		line = fmt.Sprintf("ok (ahead %d, behind %d — as of the last fetch)", g.Ahead, g.Behind)
	}
	if g.UncommittedBodies > 0 {
		line += fmt.Sprintf("; uncommitted bodies: %d", g.UncommittedBodies)
	}
	return line
}
