package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

func newTidyCmd() *cobra.Command {
	var (
		doneDeps    bool
		unknownKeys bool
		yes         bool
	)
	cmd := &cobra.Command{
		Use:   "tidy",
		Short: "Prune deps on done tasks and unknown shard keys (preview unless --yes)",
		Long: "Prune two kinds of dead bookkeeping.\n\n" +
			"  furrow tidy                        # preview both\n" +
			"  furrow tidy --done-deps --yes\n" +
			"  furrow tidy --unknown-keys --yes\n\n" +
			"--done-deps drops the deps of open tasks on done ones. They block nothing, but\n" +
			"a board may keep them as history.\n\n" +
			"--unknown-keys drops the keys that this furrow does not know from the shards\n" +
			"and meta.json, archive/ included. A newer furrow may have written one, so read\n" +
			"the preview: it names every key.\n\n" +
			"A prune does not advance `updated`.\n\n" +
			"--json is {dry_run, applied, pending, done_deps, unknown_keys}. `pending`: the\n" +
			"preview found something to prune. `applied`: this run pruned it. Both false:\n" +
			"there is nothing to tidy.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			sel := doneDeps || unknownKeys
			if yes && !sel {
				return core.Validationf("", "tidy --yes needs an explicit selector — name what to apply: --done-deps and/or --unknown-keys")
			}
			o := app.TidyOpts{DoneDeps: doneDeps, UnknownKeys: unknownKeys, Apply: yes}
			if !sel {
				o.DoneDeps, o.UnknownKeys = true, true
			}
			rep, err := a.Tidy(o)
			if err != nil {
				return err
			}
			if jsonMode() {
				emitObject(rep)
				return nil
			}
			// The ids are padded to the longest: a board whose [ids].width was
			// raised holds ids of two lengths.
			wID := maxWidth(slices.Concat(column(rep.DoneDeps, func(d app.TidyDoneDep) string { return d.ID }),
				column(rep.UnknownKeys, func(u app.TidyUnknownKeys) string { return u.ID })))
			for _, d := range rep.DoneDeps {
				fmt.Fprintf(out, "done-dep      %s  %s\n", pad(d.ID, wID), strings.Join(d.Deps, ", "))
			}
			for _, u := range rep.UnknownKeys {
				fmt.Fprintf(out, "unknown-keys  %s  %s (%s)\n", pad(u.ID, wID), strings.Join(u.Keys, ", "), u.File)
			}
			switch {
			case !rep.Pending && !rep.Applied:
				fmt.Fprintln(out, "ok — nothing to tidy")
			case rep.Applied:
				fmt.Fprintf(out, "pruned: %d task(s) with satisfied dep edges, %d record(s) with unknown keys\n",
					len(rep.DoneDeps), len(rep.UnknownKeys))
			default:
				fmt.Fprintf(out, "preview: %d task(s) with satisfied dep edges, %d record(s) with unknown keys — apply with --yes and a selector (--done-deps / --unknown-keys)\n",
					len(rep.DoneDeps), len(rep.UnknownKeys))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&doneDeps, "done-deps", false, "select the satisfied done-lane dep edges (required beside --yes to prune them)")
	cmd.Flags().BoolVar(&unknownKeys, "unknown-keys", false, "select the parked unknown shard keys (required beside --yes to drop them)")
	addYesFlag(cmd, &yes)
	return cmd
}
