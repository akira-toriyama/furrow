package cli

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// syncOutput is the agent-facing sync object: the SyncProgress fields, plus a
// revisit summary (omitted entirely when empty). The embedded pointer promotes
// {committed,pulled,pushed,conflict} flat, so the JSON shape is a superset of
// the historical one.
type syncOutput struct {
	*app.SyncProgress
	Revisit *app.RevisitSummary   `json:"revisit,omitempty"`
	Lint    *app.LintErrorSummary `json:"lint,omitempty"`
}

// boardScopeRepo is the board's auto scope repo (owner/repo) when auto-filtering
// is on, else "" (whole board): the scope of the JSON's revisit summary.
func boardScopeRepo(a *app.App) string {
	if a.DefaultRepo != "" && a.AutoFilter {
		return a.DefaultRepo
	}
	return ""
}

// pendingBodiesNote is the stderr nudge when a sync deliberately left modified
// bodies uncommitted. It leads with the SAFE option (--include-body <id>, commits only what
// you name) and attaches --all-bodies' "yours-alone" precondition inline (t-nk62)
// — furrow must not offer --all-bodies as an equal one-word shortcut an agent
// reaches for on a shared checkout, sweeping a co-operator's WIP under it.
func pendingBodiesNote(ids []string) string {
	return fmt.Sprintf("note: %d body edit(s) left uncommitted — commit yours with `furrow sync --include-body <id>` (%s); --all-bodies commits ALL dirty bodies and is safe only on a checkout that is yours alone",
		len(ids), strings.Join(ids, ", "))
}

// unpublishedNotes are the remedy lines for what a --pull-only sync left in the
// checkout (progress key `unpublished`), one for each command that publishes a
// part of it: the plain sync for the commits and the files furrow wrote, and
// the line a plain sync prints itself for the hand-edited bodies it leaves
// (pendingBodiesNote). A part that is empty has no line. On a board with no
// remote (local_only) there are only files, and the plain sync commits them.
func unpublishedNotes(u app.Unpublished, local bool) []string {
	var parts, notes []string
	if u.Commits > 0 {
		parts = append(parts, fmt.Sprintf("%d commit(s)", u.Commits))
	}
	if files := u.Files - len(u.PendingBodies); files > 0 {
		parts = append(parts, fmt.Sprintf("%d changed board file(s)", files))
	}
	if held := strings.Join(parts, " and "); held != "" {
		if local {
			notes = append(notes, fmt.Sprintf("--pull-only committed nothing, and this checkout holds %s — a plain `furrow sync` commits them", held))
		} else {
			notes = append(notes, fmt.Sprintf("--pull-only published nothing, and this checkout holds %s the remote lacks — a plain `furrow sync` publishes them", held))
		}
	}
	if len(u.PendingBodies) > 0 {
		notes = append(notes, pendingBodiesNote(u.PendingBodies))
	}
	return notes
}

// syncScope builds the strict repo scope for the JSON's revisit summary: the
// board's auto repo when auto-filtering, else the whole board.
func syncScope(a *app.App) app.QueryOpts {
	return app.QueryOpts{ScopeRepo: boardScopeRepo(a)}
}

// pushRetryBounds is the help's clause for how long a refused push is retried,
// read from the policy itself so that the two cannot drift.
func pushRetryBounds() string {
	retries, wait := app.PushRetryBounds()
	return fmt.Sprintf("up to %d more times, with waits of %s in all", retries, wait)
}

// syncWaits is the help's paragraph on what a sync says while it waits and
// where it stops waiting, read from the values themselves so that the two
// cannot drift.
func syncWaits() string {
	return fmt.Sprintf("A wait that lasts %s says so on stderr, in one line:\n"+
		"`sync has waited %s for …`. The fetch is stopped after %s and the push after\n"+
		"%s, its pre-push hook included: git-failed with `retryable` true, and what\n"+
		"sync committed intact.",
		core.SpokenDuration(app.WaitNoteAfter), core.SpokenDuration(app.WaitNoteAfter),
		core.SpokenDuration(app.FetchLimit), core.SpokenDuration(app.PushLimit))
}

// newSyncCmd wires `furrow sync` — the multi-machine ritual (commit the board,
// pull --rebase, push) as one non-interactive command. The progress object is
// printed to stdout on success AND failure (the error envelope still goes to
// stderr), so an agent always learns how far the sync got.
func newSyncCmd() *cobra.Command {
	var message string
	var bodies []string
	var allBodies bool
	var pullOnly bool
	c := &cobra.Command{
		Use:   "sync",
		Short: "Commit the board, pull --rebase, push",
		Long: "sync runs the shared-board ritual as one command, in the git repository that\n" +
			"holds the board: commit .furrow/, fetch and rebase, push.\n" +
			"\n" +
			"  furrow sync                          # commit the board, pull --rebase, push\n" +
			"  furrow sync -m \"triage inbox\"        # with this commit message\n" +
			"  furrow sync --include-body t-k3m9p   # also commit that hand-edited body\n" +
			"  furrow sync --all-bodies             # every dirty body: your own checkout\n" +
			"  furrow sync --pull-only              # fetch and rebase only: publish nothing\n" +
			"  furrow sync --json                   # one JSON object\n" +
			"\n" +
			"Run it before you read a shared board and after you write to it: furrow has no\n" +
			"daemon.\n" +
			"\n" +
			"The commit takes .furrow/ alone, never another dirty file of the repository.\n" +
			"There, the shards, meta.json, config.toml, attached files and the archive are\n" +
			"always committed. A bodies/<id>.md is committed when it is new, when furrow\n" +
			"wrote it since its last commit (note, edit, --note, apply), or when\n" +
			"--include-body names it. Any other edited body is left for its author:\n" +
			"`pending_bodies` and a stderr note list it. furrow knows what it wrote by a\n" +
			"record in .furrow/.local/, which git ignores. A file furrow does not own is\n" +
			"never committed: `foreign_files` and a stderr note name it.\n" +
			"\n" +
			"Each commit carries a `Furrow-sync:` trailer that says which run wrote it\n" +
			"(host, pid, via, as, dir): as = the environment variable FURROW_AS, a name of\n" +
			"your choice for the session, left out unless it is one word.\n" +
			"\n" +
			"--json prints one object on stdout, on failure too: {committed, pulled,\n" +
			"pushed, conflict, complete, local_only, committed_bodies, pending_bodies,\n" +
			"pending_stash, cleared_rebase, foreign_files, switches, incoming,\n" +
			"merged_shards, unpublished}, with `revisit` and `lint` when they hold\n" +
			"something. `furrow schema sync` says when each key is there. An entry of\n" +
			"`pending_stash` with `copy` true is one to drop, not to pop.\n" +
			"\n" +
			"Exit 0 is not yet \"published\". `complete` is true only for a sync that\n" +
			"succeeded and left no body or stash pending and nothing unpublished. `pushed`\n" +
			"says only that the remote has the branch's commits, also when no push had to\n" +
			"run.\n" +
			"\n" +
			"Without --json, stdout starts with one line:\n" +
			"`sync: committed=… pulled=… pushed=… conflict=…`. It names what the sync left\n" +
			"as `pending_bodies=N`, `pending_stash=N`, `unpublished_commits=N` and\n" +
			"`unpublished_files=N`: after exit 0, a line with none of them is the complete\n" +
			"one. `local_only=true` and `foreign_files=N` do not make a sync incomplete. A\n" +
			"failed sync ends the line with `failed=<kind>`.\n" +
			"\n" +
			"The lines that can follow it, each with its key in JSON:\n" +
			"\n" +
			"  merged:            shards the pull merged             merged_shards\n" +
			"  incoming:          task changes the pull brought in   incoming\n" +
			"  lint:              the board's lint errors, by code   lint\n" +
			"  epic: activated …  an activation this sync publishes  switches\n" +
			"\n" +
			"`incoming` holds other writers' changes alone: `furrow vocab incoming-kinds`\n" +
			"lists its kinds. lint never changes the exit code or the kind, and its line\n" +
			"follows a refused push too. `revisit`, the stale tasks and the epics with a\n" +
			"signal, is in the JSON alone.\n" +
			"\n" +
			"--pull-only runs the fetch and the rebase alone: nothing is committed, and\n" +
			"nothing is pushed. It reads a shared board from a checkout whose own writes\n" +
			"are not to go out yet. What the checkout then holds that the remote lacks is\n" +
			"in `unpublished` {commits, files, pending_bodies}, which keeps `complete`\n" +
			"false. pending_bodies names the bodies among them that a plain sync leaves.\n" +
			"--message, --include-body and --all-bodies are exit 2 beside it.\n" +
			"\n" +
			"The push sends every commit of the branch that the remote lacks, whoever made\n" +
			"it. With nothing to send (and no separate push target), no push is run: a\n" +
			"clone that only reads needs no key that may push, and no pre-push hook runs.\n" +
			"\n" +
			"On a standalone board (`mode = \"standalone\"`) whose branch tracks no upstream,\n" +
			"sync is the commit alone: `local_only` is true, `pulled` and `pushed` false.\n" +
			"\n" +
			"Two writers. Shards that both sides wrote in different fields are merged field\n" +
			"by field, and bodies line by line. A field both sides set differently is\n" +
			"sync-conflict, and so is a task that one side removed or archived and the\n" +
			"other wrote to. Sync stops before the rebase or aborts it: the board never\n" +
			"holds conflict markers, and your commit is intact here. details.paths names\n" +
			"the files, and details.fields the disputed fields of each shard (`meta.<key>`\n" +
			"for a key of `meta`). For a repeating task, details.occurrences lists what\n" +
			"each side minted from it. The message prints both values and the commands that\n" +
			"settle it: run them, then sync again.\n" +
			"\n" +
			"A push that a co-writer got refused is tried again after a pull,\n" +
			pushRetryBounds() + ".\n" +
			syncWaits() + "\n" +
			"\n" +
			"Failures. Branch on the envelope's `kind` and `retryable`. Most messages name\n" +
			"the way out, with the commands to type. Before anything is committed, exit 2\n" +
			"unless the row says:\n" +
			"\n" +
			"  git-missing (exit 3)  git is not on PATH\n" +
			"  no-git-repo           the board is not inside a git repository\n" +
			"  sync-op-in-progress   a merge, cherry-pick, revert or bisect is in progress,\n" +
			"                        or the rebase of a furrow sync that was killed\n" +
			"  sync-unmerged         unmerged paths with no operation in progress\n" +
			"  sync-detached-head    HEAD is on no branch\n" +
			"  sync-no-upstream      the branch of a shared board tracks no upstream\n" +
			"  meta-missing          meta.json is deleted in this checkout\n" +
			"  body-conflict-marker  a body to commit still carries conflict markers\n" +
			"  validation            --include-body names no task or epic of the board;\n" +
			"                        candidates lists the modified bodies\n" +
			"  a read's kind, exit   the board does not read here, and the sync has\n" +
			"                        something to send. With nothing to send, or with\n" +
			"                        --pull-only, it goes on: a repair arrives that way\n" +
			"\n" +
			"Retryable, exit 3 but for the last: run the same sync again.\n" +
			"\n" +
			"  board-busy            no turn at the board within 30s. What sync committed\n" +
			"                        before a refused push is intact, and the re-run sends it\n" +
			"  sync-busy             a rebase or git am that sync did not start is running,\n" +
			"                        or the branch was switched while sync fetched\n" +
			"  sync-push-rejected    co-writers won every push. Not retryable when git push\n" +
			"                        goes to another place than the branch pulls from\n" +
			"  sync-interrupted      Ctrl-C or SIGTERM (exit 130 / 143)\n" +
			"\n" +
			"Exit 3, and no re-run alone settles it:\n" +
			"\n" +
			"  sync-conflict         above\n" +
			"  sync-stash-stranded   git could not put your uncommitted files back after\n" +
			"                        the rebase: they are in the stash (`pending_stash`),\n" +
			"                        and nothing was pushed. Writes and syncs here are\n" +
			"                        refused while the stash alone holds them\n" +
			"  sync-lock-stale       a stale .git/*.lock outlived the retries\n" +
			"  schema-too-new        upstream is on a newer schema than this furrow knows.\n" +
			"                        The board here still reads: update furrow, sync again\n" +
			"  git-failed            git's own failure, or a refusal by a hook or the remote:\n" +
			"                        put right what it says, then sync again. What sync\n" +
			"                        committed is intact here. details.command is the command\n" +
			"                        and details.stderr holds all that it printed.\n" +
			"                        `retryable` is true for a push that kept failing\n" +
			"                        while the board or the remote moved, and for a fetch\n" +
			"                        or a push that was stopped",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// Said while the sync waits, where every other note is printed
			// after it: a wait of minutes once printed nothing at all.
			a.Waiting = stderrNote
			prog, syncErr := a.Sync(cmd.Context(), app.SyncOpts{Message: message, Bodies: bodies, AllBodies: allBodies, PullOnly: pullOnly})
			a.MarkStashCopies(cmd.Context(), prog)

			// The revisit summary rides on a fully-successful sync (a fresh,
			// consistent, freshly-pulled board), and in the JSON alone: as two
			// more human lines it came with nearly every sync of a central board,
			// so callers cut the output and a `| tail -1` cut the result line
			// away. `furrow revisit`, `revisit --epics` and `brief` print the
			// counts (t-nn7f).
			var sum app.RevisitSummary
			var lint app.LintErrorSummary
			if syncErr == nil && jsonMode() {
				if s, err := a.RevisitSummary(syncScope(a), a.Cfg.RevisitStaleDays); err == nil {
					sum = s
				} else {
					stderrNote(fmt.Sprintf("revisit summary skipped: %v", err))
				}
			}
			// The lint ride-along: sync is the one loop that always runs, so an
			// ERROR count surfaces here (codes only; the detail is `furrow lint`).
			// It never changes sync's exit code — sync's job is publishing the
			// board, and "lint is red so the board cannot sync" is the worst
			// possible coupling. A push the remote or a pre-push hook refused
			// counts too: the hook furrow ships refuses a push over a lint error,
			// so that is the likeliest reason, and it was otherwise only in the
			// words of details.stderr.
			if command, _ := gitSaid(syncErr); syncErr == nil || command == pushCommand {
				if ls, err := a.LintErrorCounts(); err == nil {
					lint = ls
				}
			}

			if jsonMode() {
				emitObject(syncOutput{prog, summaryPtr(sum), lintPtr(lint)})
			} else {
				line := prog.SyncSummary()
				// On stdout's first line too: `| head -1` and `| grep '^sync'`
				// throw away the exit code and the envelope, and the line alone
				// then read as a sync that had nothing to push (t-pm4v).
				if syncErr != nil {
					line += " failed=" + asFailure(syncErr).Kind
				}
				fmt.Fprintln(out, line)
				// The shards the pull merged field-wise: a write nobody typed, so
				// it is said before what the pull brought in.
				if line := mergedLine(prog.MergedShards); line != "" {
					fmt.Fprintln(out, line)
				}
				// What the pull brought in, before the board-state ride-along:
				// lint describes where the board IS, incoming says what just
				// MOVED it — the order a reader reconstructs events in.
				if line := incomingLine(prog.Incoming); line != "" {
					fmt.Fprintln(out, line)
				}
				if lint.Errors > 0 {
					fmt.Fprintln(out, lintLine(lint))
				}
				// The switch records this sync published (the activate log's exit
				// point) — one line per switch, only when a switch happened.
				for _, sw := range prog.Switches {
					fmt.Fprintln(out, epicSwitchLine(sw))
				}
			}
			// The leftover notes print in BOTH modes (t-mygx): the machine-readable
			// facts are in the JSON (pending_bodies/pending_stash/foreign_files,
			// complete:false), but the REMEDY lines lived only in the human branch —
			// while every other command pairs --json stdout with its stderr notes
			// (the -n cap note, the respace note, the hidden-drafts hint). stderr
			// only, so `sync --json`'s stdout stays pure JSON.
			if c := prog.ClearedRebase; c != nil {
				stderrNote(clearedRebaseNote(*c, prog.PendingStash))
			}
			if len(prog.PendingBodies) > 0 {
				stderrNote(pendingBodiesNote(prog.PendingBodies))
			}
			if prog.Unpublished != nil {
				for _, note := range unpublishedNotes(*prog.Unpublished, prog.LocalOnly) {
					stderrNote(note)
				}
			}
			if len(prog.ForeignFiles) > 0 {
				fmt.Fprintf(errOut, "note: %d foreign file(s) in .furrow/ left uncommitted (%s) — not furrow's to publish; delete them or move them out\n",
					len(prog.ForeignFiles), strings.Join(prog.ForeignFiles, ", "))
			}
			// A stranded autostash is reported on EVERY sync, not just the one that
			// stranded it: the entry sits there silently until someone pops it, and
			// the whole defect this guards against is a leftover nobody was told about.
			// The sync whose error names the entries is the exception. That error
			// says where the changes are and the way out for that place, and this
			// line said `git stash pop` beside it for every one of them, which git
			// refuses over the conflict a failed re-apply leaves.
			// An entry this checkout has every change of is a note: there is
			// nothing to bring back, and only the entry to drop.
			if !namesStash(syncErr) {
				lost, copies := stashWarnings(a.Dir, prog.PendingStash)
				if lost != "" {
					stderrWarn(lost)
				}
				if copies != "" {
					stderrNote(copies)
				}
			}
			// What the git command of a failed sync printed, verbatim and BEFORE the
			// envelope: where a hook refused, these lines are the block reason
			// (which lint code fired, the --no-verify escape), and the one-line
			// message carries their end alone (t-7kvj). stderr in both modes, so
			// --json stdout stays pure while the operator still sees WHY before
			// the error lands.
			if command, said := gitSaid(syncErr); said != "" {
				stderrNote(command + " said:")
				fmt.Fprintln(errOut, said) // stderr-raw: git's own lines, relayed verbatim under the note above
			}
			return syncErr
		},
	}
	c.Flags().StringVarP(&message, "message", "m", "", "auto-commit message (default \""+app.DefaultSyncMessage+"\"; a Furrow-sync attribution trailer is always appended)")
	// Not --body: on add / edit / epic add that flag IS the markdown (t-dv7h).
	c.Flags().StringSliceVar(&bodies, "include-body", nil, "also commit the hand-edited bodies/<id>.md of these task or epic ids (repeatable; comma-separated)")
	c.Flags().BoolVar(&allBodies, "all-bodies", false, "commit every dirty body (only on a checkout that is yours alone)")
	c.Flags().BoolVar(&pullOnly, "pull-only", false, "fetch and rebase only: commit nothing and never push, whatever this checkout holds")
	// Each of the three shapes the commit a pull-only sync does not make.
	for _, f := range []string{"message", "include-body", "all-bodies"} {
		c.MarkFlagsMutuallyExclusive("pull-only", f)
	}
	return c
}

// pushCommand is gitSaid's command for a push (gitrepo.CommandPush).
const pushCommand = "git push"

// gitSaid extracts what git printed as a command of a failed sync failed, and
// which command it was, from the error's details (gitrepo's said: "command" and
// "stderr"); both "" when the failure was not git's or printed nothing.
func gitSaid(err error) (command, said string) {
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindGitFailed {
		return "", ""
	}
	m, ok := fe.Details.(map[string]any)
	if !ok {
		return "", ""
	}
	command, _ = m["command"].(string)
	said, _ = m["stderr"].(string)
	if command == "" || said == "" {
		return "", ""
	}
	return command, said
}

// namesStash reports whether a failed sync's error tells of the stash itself:
// its message names an entry, beside details.pending_stash (sync-stash-stranded,
// sync-unmerged, a sync-conflict whose abort left some).
func namesStash(err error) bool {
	var fe *core.Error
	if !errors.As(err, &fe) {
		return false
	}
	m, ok := fe.Details.(map[string]any)
	return ok && m["pending_stash"] != nil && strings.Contains(fe.Msg, "stash@{")
}

// stashWarnings words the autostash entries a sync found in the stash and whose
// own result does not tell of them: left by an earlier sync or another tool's
// rebase, or by this sync as it failed over something else. lost is for the
// ones with a change this checkout does not have, and copies for the rest
// (app.StashEntry's Copy), each "" for none.
//
// Where the changes of a lost one are now is not known, so it has both ways on.
// Each command names the entry and the repository (dir is the board's directory
// in it): without them git takes the newest entry, which can be the operator's
// own, of whatever repository the reader is in (t-hqp5).
func stashWarnings(dir string, entries []app.StashEntry) (lost, copies string) {
	git := "git -C " + core.ShellQuote(dir) + " stash"
	const renumbered = "the entries below it have new numbers"
	var away, here []app.StashEntry
	for _, e := range entries {
		if e.Copy {
			here = append(here, e)
		} else {
			away = append(away, e)
		}
	}
	one := len(entries) == 1
	if len(away) > 0 {
		holds, ways := "1 autostash entry holds", ""
		if len(away) > 1 {
			holds = fmt.Sprintf("%d autostash entries hold", len(away))
		}
		if one {
			entry := core.ShellQuote(away[0].Ref)
			ways = fmt.Sprintf("`%s pop %s` puts them back; `%s drop %s` is for changes the working tree already has", git, entry, git, entry)
		} else {
			ways = fmt.Sprintf("`%s pop <entry>` puts an entry's changes back; `%s drop <entry>` is for one whose changes the working tree "+
				"already has; after either, %s", git, git, renumbered)
		}
		lost = fmt.Sprintf("%s uncommitted changes that git stashed for a rebase and did not put back — %s\n  %s", holds, stashNote(away), ways)
	}
	if len(here) > 0 {
		are, ways := "1 autostash entry is a copy", ""
		if len(here) > 1 {
			are = fmt.Sprintf("%d autostash entries are copies", len(here))
		}
		if one {
			ways = fmt.Sprintf("`%s drop %s` removes it", git, core.ShellQuote(here[0].Ref))
		} else {
			ways = fmt.Sprintf("`%s drop <entry>` removes one; after it, %s", git, renumbered)
		}
		copies = fmt.Sprintf("%s of changes this checkout has already — %s\n  %s", are, stashNote(here), ways)
	}
	return lost, copies
}

// incomingLine renders what the pull brought in as one line, grouped by kind:
// "incoming: 2 created (t-a, t-b), 1 moved (t-c ready→in-progress)". At most
// three ids are named per kind (+N more, app.CapNames) so a
// CI-heavy pull stays one legible line; the counts are exact and the full list
// is the JSON `incoming` key. The group order is app.IncomingKindList(), the
// classifier's own vocabulary, so a kind it learns cannot go unrendered here.
// Nothing to say -> "" (quiet), including the case where no change fell into a
// renderable group: the bare "incoming: " that printed instead was t-31r8.
func incomingLine(changes []app.IncomingChange) string {
	if len(changes) == 0 {
		return ""
	}
	byKind := map[string][]app.IncomingChange{}
	for _, c := range changes {
		byKind[c.Kind] = append(byKind[c.Kind], c)
	}
	var parts []string
	for _, kind := range app.IncomingKindList() {
		group := byKind[kind]
		if len(group) == 0 {
			continue
		}
		n, more := app.CapNames(len(group))
		ids := make([]string, n)
		for i, c := range group[:n] {
			ids[i] = c.ID
			if c.From != "" || c.To != "" {
				from, to := c.From, c.To
				if kind == "refiled" { // "" is a real epic value: unfiled
					if from == "" {
						from = "unfiled"
					}
					if to == "" {
						to = "unfiled"
					}
				}
				ids[i] += " " + from + "→" + to
			}
		}
		parts = append(parts, fmt.Sprintf("%d %s (%s%s)", len(group), kind, strings.Join(ids, ", "), more))
	}
	if len(parts) == 0 {
		return ""
	}
	return "incoming: " + strings.Join(parts, ", ")
}

// mergedLine renders the shards the pull merged field-wise as one line:
// "merged: 1 shard(s) both sides had written (.furrow/tasks/t-x.json)".
// At most three paths are named (app.CapNames), the count is exact and the full
// list is the JSON `merged_shards` key. Nothing merged -> "" (quiet).
func mergedLine(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	n, more := app.CapNames(len(paths))
	return fmt.Sprintf("merged: %d shard(s) both sides had written (%s%s)",
		len(paths), strings.Join(paths[:n], ", "), more)
}

// clearedRebaseNote says what sync cleared out of its way, and where the dead
// rebase's stashed changes are now, which the entries of the stash tell: the
// sync that cleared it may have put them back since.
func clearedRebaseNote(c app.ClearedRebase, entries []app.StashEntry) string {
	where := "it had stashed nothing"
	switch {
	case c.Stashed && slices.ContainsFunc(entries, func(e app.StashEntry) bool { return e.Commit == c.Autostash && e.Copy }):
		where = "the changes it had stashed are in this checkout again, and the stash has a copy of them (the entry is named below)"
	case c.Stashed:
		where = "the changes it had stashed are not all in the working tree, so they are now in the stash (the entry is named below)"
	case c.Autostash != "":
		where = "the working tree still has every change it had stashed, so nothing was added to the stash (commit " + c.Autostash + ")"
	}
	return "cleared a git rebase that had died before it began, and that would have stopped every sync here — " + where
}

// stashNote renders the stranded autostash entries for the human warning:
// "stash@{0}: .furrow/bodies/t-k3m9p.md, notes.md". The paths are the point — they
// answer "is my body in there?" without a second command.
func stashNote(entries []app.StashEntry) string {
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = e.Ref
		if len(e.Paths) > 0 {
			parts[i] += ": " + strings.Join(e.Paths, ", ")
		}
	}
	return strings.Join(parts, "; ")
}

// summaryPtr returns nil for an empty summary so the revisit JSON key is omitted.
func summaryPtr(sum app.RevisitSummary) *app.RevisitSummary {
	if sum.Empty() {
		return nil
	}
	return &sum
}

// lintPtr returns nil for a clean board so the lint JSON key is omitted — the
// same "quiet when clean" contract as the revisit key.
func lintPtr(sum app.LintErrorSummary) *app.LintErrorSummary {
	if sum.Errors == 0 {
		return nil
	}
	return &sum
}

// lintLine renders the error counts as one terse line: "lint: 2 error(s)
// (epic-required 2) — furrow lint". Codes are sorted so two runs print alike.
func lintLine(sum app.LintErrorSummary) string {
	codes := make([]string, 0, len(sum.Codes))
	for c := range sum.Codes {
		codes = append(codes, c)
	}
	sort.Strings(codes)
	parts := make([]string, len(codes))
	for i, c := range codes {
		parts[i] = fmt.Sprintf("%s %d", c, sum.Codes[c])
	}
	return fmt.Sprintf("lint: %d error(s) (%s) — furrow lint", sum.Errors, strings.Join(parts, ", "))
}

// epicSwitchLine renders one published activation: "epic: activated e-k3m9p
// \"title\" 2026-07-29 23:32 +09:00".
func epicSwitchLine(sw app.EpicSwitch) string {
	return fmt.Sprintf("epic: activated %s %q %s", sw.Epic, sw.Title, humanTime(sw.At))
}
