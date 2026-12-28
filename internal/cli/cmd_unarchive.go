package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

func newUnarchiveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unarchive <id>...",
		Short: "Bring archived tasks back to the board",
		Long: "Bring archived tasks back to the board: the inverse of `furrow archive <id>`.\n\n" +
			"  furrow unarchive t-k3m9p\n" +
			"  furrow unarchive t-k3m9p t-x7q2m          # several, all-or-nothing\n" +
			"  furrow unarchive t-k3m9p && furrow move t-k3m9p backlog   # and reopen it\n\n" +
			"A task comes back as it was archived: in the done lane, with its `closed`, its\n" +
			"body and its attached files. An id that is not in the archive is exit 1\n" +
			"(details.missing), or exit 2 when it is on the board. A task that depends on\n" +
			"one still archived is exit 2 (kind `referenced`): restore the two together.\n\n" +
			"A task in both stores is a move that stopped half-way. This finishes it, and\n" +
			"the board's copy stays. It is exit 2, with the repair in the message, when:\n" +
			"- the two copies are different tasks,\n" +
			"- the board's body lacks a line of the archived one, or\n" +
			"- an attached file is not the same in both.\n\n" +
			"--json is an array of {before, after, changed, unarchived: true}, one per id.\n" +
			"`before` is null, except for a move it finished.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			var kept []app.KeptAsset
			err = emitMutationManyWith(a, "unarchived", args,
				func() ([]*core.Task, error) {
					rep, err := a.Unarchive(args)
					if err != nil {
						return nil, err
					}
					kept = rep.Assets.Kept
					out := make([]*core.Task, len(rep.Tasks))
					for i := range rep.Tasks {
						out[i] = &rep.Tasks[i]
					}
					return out, nil
				},
				func(*core.Task) map[string]any { return map[string]any{"unarchived": true} })
			if err != nil {
				return err
			}
			// The envelope array is per task; the asset half is per batch, so the
			// one outcome worth a word — a copy archive/ kept for a body still
			// there — goes to stderr as a note.
			for _, k := range kept {
				fmt.Fprintf(errOut, "note: archive/ kept %s — still held by %s\n", core.AssetPath(k.Name), strings.Join(k.HeldBy, ", "))
			}
			return nil
		},
	}
}
