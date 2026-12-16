package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/config"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

// newUpgradeCmd is the ONE deliberate way to raise a board's on-disk layout
// version. Every ordinary write refuses to do it (schema-upgrade-required, exit
// 2) — which is the whole point: on 2026-07-13 a routine `furrow sync` from a
// source build silently migrated the shared tracker 3->4 and every release the
// fleet's CI pinned lost the board at once.
//
// So this previews by default (the `archive` guard) and prints the flag-day
// checklist, because furrow cannot see the pins it is about to break.
func newUpgradeCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Raise the board's on-disk layout to this furrow's schema (flag day; preview unless --yes)",
		Long: "Raise .furrow/meta.json's schema_version — and the archive store's, if there\n" +
			"is one — to the layout this binary writes, re-serializing every task and\n" +
			"epic shard through the current marshaller (a shard an older layout wrote\n" +
			"gains the keys that have since become required and loses `body`, the\n" +
			"path bodies/<id>.md that the id alone decides; an epic gains\n" +
			"`activated` from the newest `… activated` line in its body, which is\n" +
			"where a v12 furrow kept that record; --json counts the shards it rewrites\n" +
			"per store as tasks_rewritten / epics_rewritten, beside the store's\n" +
			"from_schema and to_schema).\n\n" +
			"No other command opens the shards of a board behind this binary, so the\n" +
			"preview is also the one count of what such a board holds: in a store below\n" +
			"this layout every task shard is rewritten, and on a board a v12 furrow\n" +
			"wrote every epic shard too, so tasks_rewritten and epics_rewritten are\n" +
			"that store's tasks and epics. The board and its archive store are counted\n" +
			"apart.\n\n" +
			"What the v12 -> v13 conversion changes in a shard: a task's `status`\n" +
			"becomes `lane` and its `anchor` becomes `follows`; `reviewed` and the\n" +
			"shard's `body` path go; the repos/ shards are removed.\n\n" +
			"One record does not come along: the review record, which this layout\n" +
			"does not have. Every `reviewed` key goes and the repos/ shards are\n" +
			"removed; the preview and the result count what held a stamp, per store\n" +
			"(--json `dropped`: {reviewed, repo_shards}), so read the preview first if\n" +
			"you want the stamps kept somewhere — git keeps the board as it was.\n\n" +
			"This is the ONLY thing that moves a board's version: an ordinary write never\n" +
			"raises it, so a flag day can never again happen as the side effect of a\n" +
			"sync. A furrow reads and writes only a board on its own layout, and two\n" +
			"kinds say which side is stale — branch on the kind:\n" +
			"  schema-upgrade-required (exit 2) the BOARD is behind this binary. Nothing\n" +
			"                                   reads or writes it until `furrow upgrade`\n" +
			"                                   runs.\n" +
			"  schema-too-new          (exit 3) the BINARY is behind the board — update\n" +
			"                                   furrow (in CI: bump the pin). Note this is a\n" +
			"                                   deliberate refusal that nonetheless exits 3:\n" +
			"                                   the fix is the binary, not the input.\n" +
			"Both carry details {board_schema, binary_schema}. Four commands still answer\n" +
			"on a board behind the binary: `furrow board --json` reports the state\n" +
			"(schema_state / writable) without failing, `furrow doctor` lists it as the\n" +
			"problem schema-outdated, `furrow sync` still pulls and pushes (that is how\n" +
			"the upgrade another machine ran arrives), and `furrow config set` is the\n" +
			"one write that works on an older-layout board — it edits config.toml\n" +
			"surgically and never writes the store — so a flag day can be prepared from\n" +
			"any binary.\n\n" +
			fmt.Sprintf("It starts from schema v%d, the layout every furrow %s release writes. An\n"+
				"older board is refused whole (schema-too-old, exit 2, details\n"+
				"{board_schema, binary_schema, upgrade_floor}): upgrade it with a furrow %s\n"+
				"release first, then with this one.\n\n",
				core.UpgradeFloor, core.UpgradeFloorRelease, core.UpgradeFloorRelease) +
			"It is a FLAG DAY with no downgrade (the way back is a git revert on the\n" +
			"board repo). Afterwards, no older furrow can use this board — including\n" +
			"any CI pinned to an older release. furrow cannot see those pins, so the order\n" +
			"is yours to keep: release the furrow that ships the schema, bump every\n" +
			"pinned sync-task-lane.yml@vX.Y.Z caller, and only THEN `furrow upgrade --yes`.\n" +
			"Once the upgrade is published, a clone that still holds unpushed board\n" +
			"work runs `furrow upgrade --yes` itself before its next `furrow sync`.\n\n" +
			"A board that already declares the layout is still checked for shards left\n" +
			"in the older shape, and those are converted the same way. They get there\n" +
			"after the flag day: an unpushed write an older furrow made, a branch cut\n" +
			"before the upgrade and merged after it, or an upgrade killed part-way\n" +
			"(run `furrow upgrade --yes` again to finish it). `furrow lint` reports each\n" +
			"one as the error shard-outdated until then.\n\n" +
			"--json is one report, {from_schema, to_schema, pending, applied, stores}:\n" +
			"`pending` says a store is behind and this run did not convert it (re-run\n" +
			"with --yes), `applied` that this run converted the stores it lists. A store\n" +
			"that declares the layout and holds leftover shards is listed with\n" +
			"from_schema equal to to_schema. A board\n" +
			"already on the current layout is a clean no-op (both false, no stores, exit 0).\n" +
			"In a git worktree's copy of a configured board, a run with something to\n" +
			"convert is refused, preview and --yes alike (worktree-copy, exit 2): upgrade\n" +
			"the board itself.",
		Example: "  furrow upgrade          # preview: what would change\n" +
			"  furrow upgrade --yes    # apply, then `furrow sync` to publish it",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			rep, err := a.Upgrade(yes)
			if err != nil {
				return err
			}
			if jsonMode() {
				emitObject(rep)
				return nil
			}
			printUpgradeHuman(rep, a.Cfg.Mode == config.ModeStandalone)
			return nil
		},
	}
	addYesFlag(cmd, &yes)
	return cmd
}

// printUpgradeHuman renders the upgrade preview/result. On a standalone board
// (config `mode = "standalone"`) it drops the shared-board flag-day checklist and
// the `furrow sync` publish line — a single-machine board with no remote has no
// pinned CI to coordinate and nothing to publish, so that guidance only
// misdirects. Behavior is identical; only the wording differs.
func printUpgradeHuman(rep *app.UpgradeReport, standalone bool) {
	if len(rep.Stores) == 0 {
		fmt.Fprintf(out, "board is already schema v%d — nothing to do\n", rep.To)
		return
	}
	// flagDay: a store's declared version moves. A run that only finishes
	// shards left in the older shape moves none, and locks nobody out.
	flagDay := false
	for _, s := range rep.Stores {
		from := fmt.Sprintf("v%d", s.From)
		if s.From == 0 {
			from = "unstamped"
		}
		if s.From == s.To {
			fmt.Fprintf(out, "%s\n  schema: v%d already, with shards left in the older shape (%d task shard(s) re-serialized)\n", s.Path, s.To, s.Tasks)
		} else {
			flagDay = true
			fmt.Fprintf(out, "%s\n  schema: %s -> v%d (%d task shard(s) re-serialized)\n", s.Path, from, s.To, s.Tasks)
		}
		if s.EpicsRewritten > 0 {
			fmt.Fprintf(out, "  older shapes: %d epic shard(s) rewritten in today's shape\n", s.EpicsRewritten)
		}
		if s.Dropped.Reviewed > 0 || s.Dropped.Repos > 0 {
			fmt.Fprintf(out, "  dropped: the review record — %d `reviewed` stamp(s), %d repos/ shard(s)\n", s.Dropped.Reviewed, s.Dropped.Repos)
		}
	}
	if !rep.Applied {
		fmt.Fprint(out, "\nin a shard: a task's `status` becomes `lane` and its `anchor` becomes `follows`;\n")
		fmt.Fprint(out, "`reviewed` and the shard's `body` path go; the repos/ shards are removed.\n")
		if !flagDay {
			fmt.Fprintf(out, "\nThe board already declares schema v%d, so this is no flag day: the shards above\n", rep.To)
			fmt.Fprint(out, "reached it in the older shape afterwards (an unpushed write an older furrow made,\n")
			fmt.Fprint(out, "a branch merged after the upgrade, or an upgrade killed part-way);\n")
			fmt.Fprint(out, "`furrow lint --code shard-outdated` names each one.\n")
			fmt.Fprint(out, "\npreview — re-run with --yes to apply\n")
			return
		}
		if standalone {
			fmt.Fprint(out, "\nstandalone board — no CI or other machines depend on it, so there is no\n")
			fmt.Fprint(out, "flag day to coordinate. Back up the board dir if you like, then apply.\n")
			fmt.Fprint(out, "\npreview — re-run with --yes to apply\n")
			return
		}
		fmt.Fprintf(out, "\nFLAG DAY — after --yes, only furrow releases that know schema v%d can use this\n", rep.To)
		fmt.Fprint(out, "board. Anything pinned to an older release loses it (that is how the fleet's\n")
		fmt.Fprint(out, "pinned CI broke on 2026-07-13). Do this first:\n")
		fmt.Fprint(out, "  1. release a furrow that ships this schema\n")
		fmt.Fprint(out, "  2. bump every caller's sync-task-lane.yml@vX.Y.Z pin to it\n")
		fmt.Fprint(out, "  3. re-run with --yes, then `furrow sync`\n")
		fmt.Fprint(out, "  4. on every other clone that holds unpushed board work, run\n")
		fmt.Fprint(out, "     `furrow upgrade --yes` before its next `furrow sync`\n")
		fmt.Fprint(out, "\npreview — re-run with --yes to apply\n")
		return
	}
	if standalone {
		fmt.Fprint(out, "\nupgraded.\n")
		return
	}
	fmt.Fprint(out, "\nupgraded — run `furrow sync` to publish it\n")
}
