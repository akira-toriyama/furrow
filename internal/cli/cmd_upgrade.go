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
		Short: "Raise the board to this furrow's schema (preview unless --yes)",
		Long: "Raise a board to this furrow's schema. It is a flag day.\n" +
			"\n" +
			"  furrow upgrade          # preview: what changes, and what is lost\n" +
			"  furrow upgrade --json   # the preview as one report\n" +
			"  furrow upgrade --yes    # write it\n" +
			"  furrow sync             # then publish it\n" +
			"\n" +
			"A FLAG DAY has no downgrade (the way back is a git revert on the board repo).\n" +
			"Afterwards no older furrow can use the board, and that includes any CI pinned to\n" +
			"an older release. furrow cannot see those pins, so the order is yours to keep:\n" +
			"\n" +
			"  1. Release the furrow that ships the schema.\n" +
			"  2. Bump every pinned sync-task-lane.yml@vX.Y.Z caller.\n" +
			"  3. Only THEN `furrow upgrade --yes`, and `furrow sync`.\n" +
			"  4. In every other clone, run `furrow sync`. If it stops and asks for `furrow\n" +
			"     upgrade --yes` there, run that, then `furrow sync` again.\n" +
			"\n" +
			"On a standalone board only the third step applies, and its `sync` only commits.\n" +
			"\n" +
			"No other command raises a board. Every command that reads its shards refuses it\n" +
			"until then (schema-upgrade-required, exit 2). `furrow board` and `furrow doctor`\n" +
			"report it, `furrow sync` still pulls and pushes, so the upgrade another machine\n" +
			"ran arrives, and `furrow config set` still edits its config.toml.\n" +
			"\n" +
			fmt.Sprintf("The start is schema v%d, which every furrow %s release writes. An older board\n", core.UpgradeFloor, core.UpgradeFloorRelease) +
			fmt.Sprintf("is refused (schema-too-old, exit 2). Upgrade it with a %s release first, and\n", core.UpgradeFloorRelease) +
			"convert there what that release's `furrow lint` calls shard-outdated.\n" +
			"\n" +
			"What v13 -> v14 changes, with the key that counts it per store in --json:\n" +
			"\n" +
			"  claim              A task's claim goes: its lane says that it is being worked.\n" +
			"                     `dropped.claims`\n" +
			"  pinned             An epic's pinned goes: `next` treats it like any other.\n" +
			"                     `dropped.pinned`\n" +
			"  repos              An epic's repos are now those of its tasks, so one that no\n" +
			"                     task names is lost. Read the list before --yes, and file a\n" +
			"                     task that names the repo under the epic afterwards.\n" +
			"                     `dropped.repos_lost`: [{id, title, lane, repos}], out of\n" +
			"                     the number in `dropped.repos_declared`\n" +
			"  active, standing   An epic gets a `lane` instead, by its role in the board's\n" +
			"                     [epic.lanes]. To name those lanes yourself, set them with\n" +
			"                     `furrow config set` before the upgrade.\n" +
			"                     `epics_by_lane`: [{lane, count}]\n" +
			"\n" +
			"  the epic was                    its lane is the board's\n" +
			"  closed, with a done task        `done`\n" +
			"  closed, with none               first other closed lane, or else `done`\n" +
			"  open and active                 `active`\n" +
			"  open and standing               `standing`, or else `default`\n" +
			"  open, neither                   `default`\n" +
			"\n" +
			"Two things do not stop the upgrade, and it lists them:\n" +
			"\n" +
			"  active_over_limit   [{repo, limit, epics}]: more active epics in a repo than\n" +
			"                      [epic].max_active_per_repo, since an epic now counts in\n" +
			"                      the repos of its unfinished tasks.\n" +
			"  undefined_meta      [{key, epics}]: a key of an epic's meta that config.toml\n" +
			"                      does not define in [meta.<key>]. Its value stays, and\n" +
			"                      `--meta` refuses the key until it is defined.\n" +
			"\n" +
			"--json is {from_schema, to_schema, dry_run, pending, applied, stores,\n" +
			"active_over_limit, undefined_meta}. `stores` lists the board and its archive\n" +
			"apart, and tasks_rewritten and epics_rewritten count every task and epic of a\n" +
			"store on the older schema. `pending`: there is something to convert, and this\n" +
			"run did not. `applied`: this run did. Both false: nothing to do.\n" +
			"\n" +
			"Run it again after one that stopped part-way, and when `furrow lint` reports\n" +
			"shard-outdated. Such a shard came with an older furrow's unpushed write or an\n" +
			"old branch, on a board already raised, and only those are converted.",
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
			n, more := app.CapNames(len(s.Leftover))
			fmt.Fprintf(out, "  shards: %s%s\n", strings.Join(s.Leftover[:n], ", "), more)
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
			fmt.Fprint(out, "or a branch merged after the upgrade).\n")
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
		fmt.Fprint(out, "  4. in every other clone, run `furrow sync`; if it stops and asks for\n")
		fmt.Fprint(out, "     `furrow upgrade --yes` there, run that, then `furrow sync` again\n")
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
