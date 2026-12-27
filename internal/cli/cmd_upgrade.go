package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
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
			"gains the keys that have since become required; --json counts the shards it\n" +
			"rewrites per store as tasks_rewritten / epics_rewritten, beside the store's\n" +
			"from_schema and to_schema).\n\n" +
			"No other command opens the shards of a board behind this binary, so the\n" +
			"preview is also the one count of what such a board holds: in a store below\n" +
			"this layout every task shard is rewritten, and on a board a v13 furrow\n" +
			"wrote every epic shard too, so tasks_rewritten and epics_rewritten are\n" +
			"that store's tasks and epics. The board and its archive store are counted\n" +
			"apart.\n\n" +
			"What the v13 -> v14 conversion changes in a shard: an epic's `pinned`\n" +
			"goes. This layout has no such declaration: `next` and `brief` treat an\n" +
			"epic that was pinned like any other, so its tasks lead them only once it\n" +
			"is the active epic. The preview and the result count the epics that held\n" +
			"true, per store (--json `dropped`: {pinned}).\n\n" +
			"A task's `claim` goes: this furrow has no `claim` and no `release`, and\n" +
			"what says that a task is being worked is its lane. The tasks that held one,\n" +
			"run out or not, are counted per store (--json `dropped`: {claims}).\n\n" +
			"An epic's `repos` goes: every read computes an epic's repos from its tasks\n" +
			"(`furrow epic --help`). A repo the epic declared is lost when no task of\n" +
			"the epic names it, on the board or in the archive, and the preview and the\n" +
			"result list those per epic, the open epics first (--json `dropped`:\n" +
			"{repos_declared, repos_lost: [{id, title, lane, repos}]}, repos_declared\n" +
			"counting every declared repo). Read the list before --yes: several epics\n" +
			"of one title may be told apart by their repo alone. An epic keeps a repo\n" +
			"once a task that names it is filed there.\n\n" +
			"The limit of active epics per repo ([epic].max_active_per_repo) counts an\n" +
			"epic in the repos of its unfinished tasks, not in the ones it declared, so\n" +
			"a board that kept to it can exceed it after the conversion. The upgrade\n" +
			"does not stop on that. It lists each repo over the limit with its active\n" +
			"epics (--json `active_over_limit`: [{repo, limit, epics}]), and `furrow\n" +
			"lint` warns epic-multi-active until enough of them leave the active lane.\n\n" +
			"An epic's meta took any key until now; from this layout a key works once\n" +
			"config.toml defines it in a [meta.<key>] table. The upgrade lists each key\n" +
			"no table defines with the epics that hold it (--json `undefined_meta`:\n" +
			"[{key, epics}]) and does not stop: the values stay and read as they are,\n" +
			"`--meta` refuses the key, and `furrow lint` warns unknown-meta-key, until it\n" +
			"is defined or removed.\n\n" +
			"An epic's `active` and `standing` go too, and the epic gets a `lane`. It\n" +
			"is written by ROLE, from the board's [epic.lanes] — so a board that wants\n" +
			"its own lane names sets them with `furrow config set` before upgrading\n" +
			"(the upgrade never edits config.toml):\n" +
			"  closed, with a task in the done lane  the `done` lane\n" +
			"  closed, with none                     the first other lane of `order`\n" +
			"                                        that is closed (the `done` lane\n" +
			"                                        on a board with no other)\n" +
			"  open and active                       the `active` lane\n" +
			"  open and standing                     the `standing` lane (the\n" +
			"                                        `default` lane on a board with\n" +
			"                                        none)\n" +
			"  open, neither                         the `default` lane\n" +
			"A task counts where it lies, on the board or in the archive, and by the\n" +
			"board's own [lanes].done. A missing key reads as false, `closed` stays as\n" +
			"the record of when, and no epic lands in a lane without a role. The\n" +
			"preview and the result count the epics per lane, per store (--json\n" +
			"`epics_by_lane`: [{lane, count}]). On a board whose [epic.lanes] has a\n" +
			"mistake, an upgrade with an epic to place is refused, preview and --yes\n" +
			"alike (validation, exit 2, naming the keys involved): the lanes in force\n" +
			"there are furrow's defaults, not the board's. An epic shard whose filename\n" +
			"is not the id it holds (a hand copy that kept its id, a shard with no id)\n" +
			"is refused the same way: each epic is written to epics/<id>.json, over any\n" +
			"shard already there. So is a task shard whose id is missing or names a\n" +
			"path, as a task id held twice is.\n\n" +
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
				"release first, then with this one. Finish there too what that release's\n"+
				"`furrow lint` still calls shard-outdated: this furrow converts only v%d\n"+
				"shards, and would carry an older one's keys along as unknown keys.\n\n",
				core.UpgradeFloor, core.UpgradeFloorRelease, core.UpgradeFloorRelease, core.UpgradeFloor) +
			"It is a FLAG DAY with no downgrade (the way back is a git revert on the\n" +
			"board repo). Afterwards, no older furrow can use this board — including\n" +
			"any CI pinned to an older release. furrow cannot see those pins, so the order\n" +
			"is yours to keep: release the furrow that ships the schema, bump every\n" +
			"pinned sync-task-lane.yml@vX.Y.Z caller, and only THEN `furrow upgrade --yes`.\n" +
			"Once the upgrade is published, a clone that still holds unpushed board\n" +
			"work runs `furrow upgrade --yes` itself before its next `furrow sync`.\n\n" +
			"A board that already declares the layout is still checked for shards left\n" +
			"in the older shape, and those are converted the same way. They get there\n" +
			"after the flag day: an unpushed write an older furrow made, or a branch cut\n" +
			"before the upgrade and merged after it. `furrow lint` reports each one as\n" +
			"the error shard-outdated until then. An upgrade stopped part-way has not\n" +
			"raised the version yet (it is written last), so every read refuses the\n" +
			"board until `furrow upgrade --yes` is run again.\n\n" +
			"--json is one report, {from_schema, to_schema, dry_run, pending, applied,\n" +
			"stores, active_over_limit, undefined_meta}: `dry_run` says this run is a preview (no --yes),\n" +
			"`pending` that a store is behind and this run did not convert it (re-run with\n" +
			"--yes), `applied` that this run converted the stores it lists. A store\n" +
			"that declares the layout and holds leftover shards is listed with\n" +
			"from_schema equal to to_schema. A board already on the current layout is a\n" +
			"clean no-op (`pending` and `applied` both false, no stores, exit 0).\n" +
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
		if s.Dropped.Pinned > 0 {
			fmt.Fprintf(out, "  dropped: `pinned` — %d epic(s) held true\n", s.Dropped.Pinned)
		}
		if s.Dropped.Claims > 0 {
			fmt.Fprintf(out, "  dropped: `claim` — %d task(s) held one\n", s.Dropped.Claims)
		}
		printLostRepos(s.Dropped)
		if len(s.EpicsByLane) > 0 {
			placed := make([]string, 0, len(s.EpicsByLane))
			for _, l := range s.EpicsByLane {
				placed = append(placed, fmt.Sprintf("%s %d", l.Lane, l.Count))
			}
			fmt.Fprintf(out, "  epic lanes: %s\n", strings.Join(placed, ", "))
		}
	}
	if over := rep.ActiveOverLimit; len(over) > 0 {
		fmt.Fprintf(out, "\nover the limit of %d active epic(s) per repo, counted by the epics' unfinished tasks:\n", over[0].Limit)
		for _, o := range over {
			fmt.Fprintf(out, "  %s  %d: %s\n", o.Repo, len(o.Epics), strings.Join(o.Epics, ", "))
		}
		fmt.Fprint(out, "The upgrade does not stop on this. `furrow lint` warns epic-multi-active until\n")
		fmt.Fprint(out, "enough of them leave the active lane (`furrow epic move <id>... <lane>`) or the\n")
		fmt.Fprint(out, "limit is raised (`furrow config set epic.max_active_per_repo <n>`).\n")
	}
	if undefined := rep.UndefinedMeta; len(undefined) > 0 {
		fmt.Fprint(out, "\nmeta keys config.toml does not define, on the epics that hold them:\n")
		for _, u := range undefined {
			fmt.Fprintf(out, "  %s  %d: %s\n", u.Key, len(u.Epics), strings.Join(u.Epics, ", "))
			remove := app.MetaWriteCommands(app.RmMetaFlag(u.Key), nil, u.Epics)[0]
			if !config.MetaKeyDefinable(u.Key) {
				fmt.Fprintf(out, "    remove it (a key with \"=\" or \".\" cannot be defined): %s\n", remove)
				continue
			}
			fmt.Fprintf(out, "    define it: %s\n", app.MetaDefineCommand(u.Key, "string"))
			fmt.Fprintf(out, "    or remove it: %s\n", remove)
		}
		fmt.Fprint(out, "The upgrade does not stop on this, and the values stay. `--meta` refuses such\n")
		fmt.Fprint(out, "a key and `furrow lint` warns unknown-meta-key until config.toml defines it\n")
		fmt.Fprint(out, "or it is removed: the commands under each key, run after the upgrade.\n")
	}
	if !rep.Applied {
		fmt.Fprint(out, "\nin a shard: an epic's `pinned` goes, and `next` treats an epic that held it like\n")
		fmt.Fprint(out, "any other. An epic's `repos` goes, and its repos are those of its tasks: to keep\n")
		fmt.Fprint(out, "one listed as lost, file a task that names it under the epic.\n")
		fmt.Fprint(out, "An epic's `active` and `standing` go, and it gets a `lane` by the\n")
		fmt.Fprint(out, "roles in this board's [epic.lanes] (the table is in `furrow upgrade --help`).\n")
		fmt.Fprint(out, "A task's `claim` goes: its lane is what says that it is being worked.\n")
		if !flagDay {
			fmt.Fprintf(out, "\nThe board already declares schema v%d, so this is no flag day: the shards above\n", rep.To)
			fmt.Fprint(out, "reached it in the older shape afterwards (an unpushed write an older furrow made,\n")
			fmt.Fprint(out, "or a branch merged after the upgrade);\n")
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

// printLostRepos prints what a store's epics lose with their `repos`: the
// count that adds up, then one row per epic that loses some. No row is left
// out, however many there are: this list is the last place those repos are
// written.
func printLostRepos(d app.UpgradeDropped) {
	if d.ReposDeclared == 0 {
		return
	}
	lost := 0
	for _, e := range d.ReposLost {
		lost += len(e.Repos)
	}
	if lost == 0 {
		fmt.Fprintf(out, "  dropped: `repos` — %d declared, each named by a task of its epic\n", d.ReposDeclared)
		return
	}
	fmt.Fprintf(out, "  dropped: `repos` — %d declared, %d named by a task of its epic, %d lost on %d epic(s):\n",
		d.ReposDeclared, d.ReposDeclared-lost, lost, len(d.ReposLost))
	for _, e := range d.ReposLost {
		fmt.Fprintf(out, "    %s  [%s]  %s — %s\n", e.ID, e.Lane, e.Title, strings.Join(e.Repos, ", "))
	}
}
