package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

func newClaimCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "claim <id>",
		Short: "Say you are working a task: hold it under your name for 24 hours",
		Long: "Record on the task that the writer named in " + app.EnvAs + " is working it, until\n" +
			"24 hours from now. A claim is the one exclusive write: while another name's\n" +
			"claim holds, `claim` is refused (exit 2, kind claim-held, details.claim\n" +
			"{by, until}) and nothing is written. Every other command still writes a\n" +
			"claimed task, whoever runs it, and says who holds it: one stderr line,\n" +
			"`note: <id> is claimed by <name> until <instant> — the write went through`,\n" +
			"and with --json the task's `claim` {by, until} in `before`.\n\n" +
			"The name is the environment variable " + app.EnvAs + ": one word with no whitespace,\n" +
			"chosen by whoever starts the session (a person, a thread, a session id).\n" +
			"furrow reads nothing into it, and there is no flag for it. Without it,\n" +
			"`claim` and `release` are exit 2 (kind claim-unnamed); every other command\n" +
			"runs without a name.\n\n" +
			"A claim ends in one of four ways, and only the first two write the shard:\n" +
			"  - `furrow release <id>` removes it;\n" +
			"  - a new `claim` replaces it — yours moves the deadline 24 hours ahead of\n" +
			"    now, which is how a longer task keeps its claim;\n" +
			"  - its `until` passes;\n" +
			"  - the task enters a terminal lane (done, or a parked one).\n" +
			"After the last two the task reads as held by nobody. Once `until` has\n" +
			"passed, the next `claim` by any name goes through. A closed task takes no\n" +
			"claim (exit 2); one that reopens before its claim's `until` is held again,\n" +
			"and the write that reopened it is told so on stderr.\n\n" +
			"Reads show a claim while it holds: `show` prints `claim: <name>, <time>\n" +
			"left (until <instant>)`; a row that prints the task — in `ls`, `next`,\n" +
			"`revisit`, `brief`, `epic show` and the preview of a `-q` write — carries\n" +
			"`claimed by <name>`; --json carries the task's `claim` {by, until}; and\n" +
			"`-q has:claim` / `-q claim:<name>` select by it (`no:claim`: the tasks\n" +
			"nobody holds; a name is compared as written, quoted like any -q value).\n" +
			"`next` picks and orders as before — a claimed task stays in the list,\n" +
			"tagged. A `… <lane>: <ids>` line of `brief` lists ids alone: `furrow show\n" +
			"<id>` and `furrow ls -q has:claim` name who holds them.\n\n" +
			"A claim does not move the task: its lane is still `furrow move`'s to set.\n" +
			"It is not a lock on the board either — writes to one board already take\n" +
			"turns (board-busy in `furrow --help`). On two machines the claim travels\n" +
			"with `furrow sync` like any field; `furrow sync --help` says what happens\n" +
			"when two claims meet there.\n\n" +
			"--json is the mutation envelope {before, after, changed}: `changed` is\n" +
			"[\"claim\"], or [] when the claim you hold already ends at the same second.",
		Example: "  " + app.EnvAs + "=thread-7 furrow claim t-k3m9p\n" +
			"  export " + app.EnvAs + "=tommy; furrow claim t-k3m9p   # name the whole shell",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			before := claimBefore(a, args[0])
			after, err := a.Claim(args[0])
			if err != nil {
				return err
			}
			tag := ""
			if after.Claim != nil {
				tag = "until " + calendarTime(a, after.Claim.Until)
			}
			printClaim(a, "claimed", tag, before, after)
			return nil
		},
	}
}

func newReleaseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "release <id>",
		Short: "End the claim on a task, whoever holds it",
		Long: "Remove the claim that holds on the task. Any named writer may release any\n" +
			"claim — there is no force flag, and a session whose name changed can still\n" +
			"end the claim it took under the old one. The result names the holder it\n" +
			"ended: `released <id>  <title>  was claimed by <name>`, and with --json the\n" +
			"envelope's `before.claim` {by, until}.\n\n" +
			app.EnvAs + " must be set, as for `claim` (exit 2, kind claim-unnamed, without it):\n" +
			"the sync commit that carries the release is signed with it.\n\n" +
			"A task nobody holds — never claimed, or its claim ran out, or the task is\n" +
			"closed — is left as it is: the line reads `unchanged <id>  <title>  not\n" +
			"claimed`, `changed` is [] and nothing is written. Finishing a task needs\n" +
			"no release: a task in a terminal lane is held by nobody.",
		Example: "  " + app.EnvAs + "=thread-7 furrow release t-k3m9p",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			before := claimBefore(a, args[0])
			after, was, err := a.Release(args[0])
			if err != nil {
				return err
			}
			if was == nil {
				printClaim(a, "unchanged", "not claimed", before, after)
				return nil
			}
			printClaim(a, "released", "was claimed by "+was.By, before, after)
			return nil
		},
	}
}

// claimBefore is the task as it stands before a claim write, for the JSON
// envelope's `before`; nil in human mode, and when the read fails — the write
// that follows reports the failure in its own words.
func claimBefore(a *app.App, id string) *core.Task {
	if !jsonMode() {
		return nil
	}
	b, _, err := a.Get(id)
	if err != nil {
		return nil
	}
	return b
}

// printClaim reports a claim write: the mutation envelope in machine mode,
// else the verb line with what the write made of the claim as its tag.
func printClaim(a *app.App, verb, tag string, before, after *core.Task) {
	printNotes(a)
	if jsonMode() {
		emitObject(mutationEnvelope(before, after, nil))
		return
	}
	fmt.Fprintln(out, withTags(fmt.Sprintf("%s %s  %s", verb, after.ID, after.Title), tag))
}
