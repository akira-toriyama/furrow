package cli

import (
	"errors"
	"fmt"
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

// unpublishedNote is the remedy line for what a --pull-only sync left in the
// checkout (progress key `unpublished`): the JSON carries the two counts, and
// this says what they are counts of and the one command that publishes them.
// On a board with no remote (local_only) there are only files, and the plain
// sync commits them.
func unpublishedNote(u app.Unpublished, local bool) string {
	if local {
		return fmt.Sprintf("--pull-only committed nothing, and this checkout holds %d changed board file(s) — a plain `furrow sync` commits them",
			u.Files)
	}
	var parts []string
	if u.Commits > 0 {
		parts = append(parts, fmt.Sprintf("%d commit(s)", u.Commits))
	}
	if u.Files > 0 {
		parts = append(parts, fmt.Sprintf("%d changed board file(s)", u.Files))
	}
	return fmt.Sprintf("--pull-only published nothing, and this checkout holds %s the remote lacks — a plain `furrow sync` publishes them",
		strings.Join(parts, " and "))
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
	return fmt.Sprintf("A wait that lasts %s — for either turn, the fetch or the push — says so on\n"+
		"stderr while it goes on, in one note line, `sync has waited %s for …`, that\n"+
		"names what it waits for; a fast sync prints no such line. The fetch is stopped\n"+
		"after %s and the push after %s, its pre-push hook included: an ssh that stopped\n"+
		"answering once held syncs for minutes in silence. Either is git-failed with\n"+
		"`retryable` true and what sync committed intact, and a stopped push is not\n"+
		"tried again in that sync.",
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
		Short: "Commit the board, pull --rebase, push (thin git wrapper)",
		Long: "sync runs the shared-board ritual as one command, against the git repository\n" +
			"enclosing the board:\n" +
			"\n" +
			"  furrow sync                        # commit the board, pull --rebase, push\n" +
			"  furrow sync --include-body <id>    # also commit that hand-edited body\n" +
			"  furrow sync --pull-only            # step 2 alone: no commit, no push\n" +
			"\n" +
			"  1. auto-commit, scoped to the .furrow/ directory (other dirty files in the\n" +
			"     repo are never swept in)\n" +
			"  2. git fetch of the branch's remote, then git rebase --autostash onto the\n" +
			"     commit its upstream ref names as the rebase's turn begins (not\n" +
			"     FETCH_HEAD, and not the ref as a co-writer's later fetch leaves it)\n" +
			"  3. git push, when the branch has a commit the remote lacks, whoever made it\n" +
			"     (tried again when a co-writer got it refused, as below)\n" +
			"\n" +
			"On a standalone board (`mode = \"standalone\"`) whose branch tracks no\n" +
			"upstream, sync is step 1 alone, behind the same pre-flights: the same commit,\n" +
			"and no remote asked. `local_only` is then true, with `pulled` and `pushed`\n" +
			"false. --pull-only there is the pre-flights alone, and counts in\n" +
			"`unpublished` what the plain sync would commit. A standalone board whose\n" +
			"branch tracks an upstream syncs in all three steps.\n" +
			"\n" +
			"With nothing to send, step 3 is left out: no push, no pre-push hook, and no\n" +
			"need of a key that may push. One case pushes all the same: git push goes\n" +
			"somewhere else than the branch pulls from (a pushRemote, a push URL of its\n" +
			"own), as that place can be behind.\n" +
			"\n" +
			"Step 3 sends the commit step 2 ended on, as `git push <remote>\n" +
			"<commit>:<branch>`, and not the branch as it stands a moment later: a\n" +
			"--pull-only sync in the same checkout keeps a commit on it for the length of\n" +
			"its rebase that is not to go out. A pre-push hook therefore reads the\n" +
			"commit's name where a plain push gives it the local branch; the remote ref is\n" +
			"the same. Where git sends a plain push anywhere but to the branch's upstream\n" +
			"alone (a pushRemote, push.default matching or nothing, a remote with push\n" +
			"refspecs or a mirror), step 3 is that plain `git push`.\n" +
			"\n" +
			"--pull-only runs step 2 alone, behind the same pre-flights: nothing is\n" +
			"committed and git push is never run, so it reads the board from a checkout\n" +
			"whose own writes are not to go out yet. Local commits are replayed onto\n" +
			"upstream and dirty files autostashed around the rebase, as in a plain sync.\n" +
			"The uncommitted machine-written files upstream changed too are the exception:\n" +
			"they meet upstream's as a plain sync's commit would (merged field by field and\n" +
			"listed in merged_shards, or a sync-conflict that leaves them as they were),\n" +
			"and are uncommitted afterwards, staged in the index. What the checkout then\n" +
			"holds that the remote lacks is counted in `unpublished` and keeps `complete`\n" +
			"false — a plain `furrow sync` publishes it.\n" +
			"--message, --include-body and --all-bodies shape the commit, so each is exit 2\n" +
			"beside --pull-only.\n" +
			"\n" +
			"The paragraphs go in the order a session meets them: what the commit takes,\n" +
			"what sync prints, a push that is refused, the failures a re-run settles, the\n" +
			"refusals before anything is committed, your own dirty files — then what a pull\n" +
			"that meets another writer's work does: the merge, a sync-conflict and the way\n" +
			"out of it, and a repeating task closed on both sides.\n" +
			"\n" +
			"What the commit takes: within .furrow/, machine-written files (the tasks/ and\n" +
			"epics/ *.json shards, meta.json, config.toml, the board's .gitattributes /\n" +
			".gitignore, attach's bodies/assets/, and the same under archive/, archived\n" +
			"bodies included) are always committed; a hand-edited bodies/<id>.md (a task's\n" +
			"or an epic's) is committed only when it is new or named with --include-body —\n" +
			"a merely modified body is left for its author (listed in pending_bodies) so a\n" +
			"co-located checkout never commits another operator's WIP — except a body\n" +
			"furrow ITSELF wrote (note / edit --body / a --note / apply): the writing\n" +
			"command records the id for this checkout, with a hash of the text it wrote,\n" +
			"and a plain sync publishes the body as if named with --include-body, a hand\n" +
			"edit made over that write included. The record ends once a commit holds the\n" +
			"text furrow wrote, a sync's or one made by hand: an edit made after it is left\n" +
			"for its author again. The record is .furrow/.local/touched-bodies, in a\n" +
			"directory git ignores and no sync commits; a command that cannot write it says\n" +
			"so on stderr and names the --include-body that publishes the body.\n" +
			"--all-bodies restores the old sweep for a checkout you know is yours alone. A\n" +
			"file furrow does not own (an editor swap, a backup ~) is never committed and is\n" +
			"disclosed in foreign_files + a stderr note; a .tmp-<n> a killed furrow left is\n" +
			"removed. The commit carries a \"Furrow-sync: host=… pid=… via=… as=… dir=…\"\n" +
			"trailer (via = the parent-process chain; as = the environment variable\n" +
			"FURROW_AS, a name of your choice for the session, left out unless it is one\n" +
			"word), so a shared board's history says which execution wrote it.\n" +
			"\n" +
			"What sync prints: under --json, the progress object {committed, pulled,\n" +
			"pushed, conflict, complete, local_only, committed_bodies, pending_bodies,\n" +
			"pending_stash, cleared_rebase, foreign_files, switches, incoming,\n" +
			"merged_shards, unpublished} on stdout, on failure too. `pushed` is true when\n" +
			"the remote has every commit sync found on the branch, also when it had them\n" +
			"all before and no push was run. `complete` is true only for a sync that\n" +
			"succeeded with no body or stash left pending and nothing unpublished, so\n" +
			"neither a pushed-but-incomplete sync nor a failed one reads as fully\n" +
			"published. Without --json, stdout is one summary line in its place, `sync:\n" +
			"committed=… pulled=… pushed=… conflict=…`, with `local_only=true` after it\n" +
			"for a local_only sync. It has no `complete`: `pending_bodies=N`,\n" +
			"`pending_stash=N`, `unpublished_commits=N` and `unpublished_files=N` end the\n" +
			"line when the sync left any, so after exit 0 a line with none of them is the\n" +
			"complete one (`foreign_files=N` is appended the same way and does not make a\n" +
			"sync incomplete). A sync that failed ends the line with `failed=<kind>`, the\n" +
			"kind of the error on stderr.\n" +
			"`unpublished` is --pull-only's alone ({commits, files}, absent when both are\n" +
			"0): the branch's commits upstream lacks after the rebase (0 with no\n" +
			"upstream), and the changed board files a plain sync would commit or list in\n" +
			"pending_bodies.\n" +
			"`foreign_files` names the non-furrow files left uncommitted and `switches` the\n" +
			"epics this sync publishes an activation of ({epic, title, at}, at = the epic's\n" +
			"`activated` in RFC3339; the human line shows it in local time with the\n" +
			"offset). `incoming` classifies the task changes the pull brought IN — the\n" +
			"other machines' and CI's writes, from the pre-pull vs post-pull shard diff:\n" +
			"created / closed / reopened / moved / refiled / archived / unarchived /\n" +
			"removed / updated, with the old and new lane or epic on the moves — and prints\n" +
			"as one \"incoming:\" line, so the CI that closed your in-progress task surfaces\n" +
			"in the sync that pulled it, not on a later re-read. What was written in this\n" +
			"checkout is never in it, and what another sync here pulled is in that sync's.\n" +
			"\n" +
			"What rides along: after a successful sync, the JSON gains a \"revisit\" key\n" +
			"when non-empty — the repo-scoped ids of the tasks gone stale (the members of\n" +
			"an epic waiting its turn left out) and of the epics with a signal. It prints\n" +
			"no human line: `furrow revisit` and `furrow revisit --epics` list them, and\n" +
			"`furrow brief` counts them. Two more ride-alongs print in both modes: a lint\n" +
			"ERROR count by code (a \"lint\" key / one terse line, after a successful sync\n" +
			"and after a push the remote or a pre-push hook refused; detail via `furrow\n" +
			"lint` — lint never changes sync's exit code or kind), and the epic activations\n" +
			"this sync publishes — each epic whose `activated` the pushed commits moved (a\n" +
			"\"switches\" key / one \"epic: activated …\" line each; none in the sync that\n" +
			"publishes a `furrow upgrade`, whose conversion fills the field) — so a focus\n" +
			"switch surfaces in the same session that made it. A sync that takes in no\n" +
			"other writer's work, publishes no activation and meets no lint error prints\n" +
			"its result line alone on stdout.\n" +
			"\n" +
			"A push that is refused: three refusals are a co-writer's doing, and sync works\n" +
			"through them. The remote moved, and git or the remote said so (the push race).\n" +
			"A pre-push hook refused while the board in this checkout changed — such a hook\n" +
			"judges the working tree, and finds a shard another writer has not committed\n" +
			"yet. Or the push failed with no ref rejected while the remote moved: git runs\n" +
			"the pre-push hook before it says that the push is behind, and a hook that\n" +
			"compares the two ends refuses first, so sync fetches once to tell. Sync is\n" +
			"done when the remote has its commits all the same: writers in one checkout\n" +
			"push the same branch, so the push that won often carried them, and `pushed` is\n" +
			"true for that too (what a co-writer committed since is for that writer's own\n" +
			"sync).\n" +
			"Otherwise it commits what was written meanwhile, pulls and pushes again:\n" +
			pushRetryBounds() + ". `incoming`\n" +
			"counts what those rounds pulled, and `switches` also what they committed. It\n" +
			"gives up sooner on a remote that keeps refusing while nobody else pushes to\n" +
			"it. When git push then goes to another repository or branch than this one\n" +
			"pulls from (a push URL, a pushRemote, a push refspec), that refusal is\n" +
			"\"sync-push-rejected\" with `retryable` false: the other place has commits a\n" +
			"re-run never fetches, and the message names both places and the way on.\n" +
			"\n" +
			"Any other refusal is git-failed at once, not retryable, with your commits\n" +
			"intact in this checkout. The message carries the refuser's last three lines,\n" +
			"and details.stderr holds all that the push printed, a hook's stdout too;\n" +
			"details.command is \"git push\". (A commit that git or a hook refuses is\n" +
			"git-failed the same way, with \"git commit\" there, and so is a pull a\n" +
			"pre-rebase hook refuses, with \"git rebase\".) A pre-push hook that\n" +
			"refuses while neither the board nor the remote changed means what it says.\n" +
			"So does the remote when it refuses by a rule of its own (a server hook,\n" +
			"branch protection), whatever the board does meanwhile; the message quotes\n" +
			"it. A remote that could not store the push (git's \"unpacker error\": a\n" +
			"repository it may not write, a full disk) is as final. And git itself gives\n" +
			"up a push from a branch named unlike the one it pulls, under\n" +
			"push.default=simple, before it asks the remote: the message names the\n" +
			"setting that changes that. With nothing to send, such a branch syncs with no\n" +
			"push, like any other.\n" +
			"\n" +
			"Failures a re-run settles: a push still refused after those rounds is\n" +
			"retryable, with your commits intact in this checkout — \"sync-push-rejected\"\n" +
			"for the race, git-failed with `retryable` true for the hook — and a Ctrl-C /\n" +
			"SIGTERM mid-run is the retryable \"sync-interrupted\" (exit 130 / 143; the\n" +
			"pre-flight of the re-run waits out or reports what it left). A furrow write in\n" +
			"this checkout and a sync take turns: sync holds the board lock from its\n" +
			"pre-flight until its pull has rebased (not while it fetches or pushes), so a\n" +
			"write never waits for the network or lands under the rebase. The syncs of a\n" +
			"checkout fetch in turn. One that cannot get its turn at either in 30s is the\n" +
			"retryable \"board-busy\" with nothing committed in that turn. When that is the\n" +
			"turn after a refused push, what sync committed before it is intact in this\n" +
			"checkout, and the re-run sends it. A co-writer's fetch racing a ref/index lock\n" +
			"during the pull is waited out with a bounded backoff; a live race clears in\n" +
			"under a second, so a lock that persists is a likely-stale .git/*.lock and sync\n" +
			"fails terminally naming it (kind \"sync-lock-stale\"; a pre-flight foreign\n" +
			"rebase or git am that stays stuck instead exits with the retryable kind\n" +
			"\"sync-busy\", as does one that begins while sync pulls: sync settles or aborts\n" +
			"only a rebase it started, and leaves another as it stopped). The rebase of a\n" +
			"furrow sync that was killed in the middle of its pull is left too, and no\n" +
			"re-run ends it: \"sync-op-in-progress\", below. A full disk, and a lock git\n" +
			"cannot create in a .git that is not writable, are git-failed at once, in\n" +
			"git's words. A checkout whose branch was switched while sync fetched is\n" +
			"\"sync-busy\" too, before anything is committed: what was fetched is the other\n" +
			"branch's.\n" +
			"\n" +
			syncWaits() + "\n" +
			"\n" +
			"One rebase sync does clear, its own or a foreign one: one that died before it\n" +
			"had begun, so that it can be neither continued nor aborted. What it stashed of\n" +
			"the dirty files goes to `git stash list`, unless the working tree still has all\n" +
			"of it; `cleared_rebase` ({autostash, stashed}) and a stderr note say which. A\n" +
			"running rebase looks the same for a moment, so sync first waits out the\n" +
			"backoff, and answers \"sync-busy\" if .git/index.lock is there or the repository\n" +
			"has a hook git runs that can hold a rebase there (pre-rebase,\n" +
			"post-index-change, reference-transaction; a hook file that is not executable\n" +
			"is none). The message names the way out.\n" +
			"\n" +
			"A rebase that git ends half-way, on a full disk or over a directory it cannot\n" +
			"write, leaves upstream's files in the working tree and no rebase in progress.\n" +
			"Sync puts them back as this checkout had them and fails git-failed, in git's\n" +
			"words. When it cannot, the next furrow write to the board does, or refuses\n" +
			"until it can: no sync commits such a file as this checkout's change. And when\n" +
			"git could neither put back nor store what was uncommitted, sync stores it\n" +
			"(sync-stash-stranded), or names the commit that holds it.\n" +
			"\n" +
			"Pre-flights refuse BEFORE anything is committed, each with its own kind. The\n" +
			"ones from sync-op-in-progress to the lost meta.json refuse before the fetch\n" +
			"too, so a sync they stop does not wait for the network:\n" +
			"\n" +
			"  git-missing (exit 3)          git is not on PATH\n" +
			"  no-git-repo (exit 2)          the board is not inside a git repository\n" +
			"  sync-op-in-progress (exit 2)  a merge/cherry-pick/revert/bisect of yours is\n" +
			"                                in progress — finish or abort it (the message\n" +
			"                                names the exact git command). Or, this one\n" +
			"                                after the fetch, the rebase of a furrow sync\n" +
			"                                that was killed in the middle of its pull:\n" +
			"                                `git rebase --abort` puts every file back, and\n" +
			"                                the next sync pulls again. A furrow write is\n" +
			"                                refused the same way until then\n" +
			"  sync-unmerged (exit 2)        unmerged paths with no operation in progress\n" +
			"  sync-detached-head (exit 2)   HEAD is not on a branch: a sync commit would be\n" +
			"                                orphaned by the next checkout — check one out\n" +
			"  sync-no-upstream (exit 2)     the branch of a shared board tracks no\n" +
			"                                upstream: nothing to pull from or push to —\n" +
			"                                `git push -u`, after a first commit when the\n" +
			"                                branch has none, or `mode = \"standalone\"`\n" +
			"                                (the message names each command)\n" +
			"  meta-missing (exit 2)         meta.json, or the archive's, is deleted here,\n" +
			"                                and the commit would publish that — restore it\n" +
			"                                from git (the message names the command)\n" +
			"  a read's kind and exit        furrow's reads refuse the board or its archive —\n" +
			"                                a meta.json that does not parse, declares no\n" +
			"                                version or a newer one, a shard that does not\n" +
			"                                decode — and this sync has something to commit\n" +
			"                                or push. With nothing to send, with --pull-only,\n" +
			"                                and on a board behind this furrow it goes on:\n" +
			"                                another machine's repair or upgrade arrives\n" +
			"                                that way. A sync that would send shards of an\n" +
			"                                upgrade that stopped half-way here is refused:\n" +
			"                                schema-upgrade-required (exit 2), and\n" +
			"                                `furrow upgrade --yes` again is the way on\n" +
			"  body-conflict-marker (exit 2) a body to commit still carries conflict markers\n" +
			"  validation (exit 2)           --include-body names no task or epic on the\n" +
			"                                board; candidates lists the modified bodies\n" +
			"\n" +
			"An upstream on a newer layout than this furrow knows is refused after the\n" +
			"commit, between the fetch and the rebase, with --pull-only too:\n" +
			"\"schema-too-new\" (exit 3). Nothing is pushed, your commit is intact in this\n" +
			"checkout, and the board here still reads. Update furrow, and sync again.\n" +
			"\n" +
			"Your OWN dirty files are autostashed for the rebase. If git cannot put them\n" +
			"back (its re-apply conflicts with what was pulled), it keeps them in the\n" +
			"stash, warns only on stderr, and exits 0 — so sync probes the stash itself and\n" +
			"fails with kind \"sync-stash-stranded\" (nothing is pushed), reporting them in\n" +
			"pending_stash, and the message names the way out for where the changes are.\n" +
			"A sync that finds such entries and does not fail over them (an earlier\n" +
			"sync's, another tool's) lists them in pending_stash and a stderr warning.\n" +
			"Where the re-apply left its conflict in the working tree, the files hold both\n" +
			"sides and the stash a copy, which `git stash pop` refuses over: resolve the\n" +
			"markers, `git add`, and drop the copy. A binary file gets no markers and holds\n" +
			"upstream's side alone: take yours from the stash before the drop. That\n" +
			"unmerged index is explained by a pre-flight of the next sync too (kind\n" +
			"\"sync-unmerged\", exit 2), not relayed as git's opaque \"<path>: unmerged\".\n" +
			"Where it left none, the changes are in the stash alone: the board is without\n" +
			"those files until `git stash pop`, and every furrow write and sync in the\n" +
			"checkout is refused with the same kind until then: one made meanwhile is what\n" +
			"the pop conflicts with. Relatedly, a body still carrying conflict markers is\n" +
			"never auto-committed (kind \"body-conflict-marker\", exit 2): a commit cannot\n" +
			"be un-published, and `furrow lint` flags any that got in already.\n" +
			"\n" +
			"One dirty file stops sync before that: an uncommitted edit of a file upstream\n" +
			"removed (its task removed or archived there). git's re-apply would put the\n" +
			"edit into another file — a body like it that upstream added, or the task's\n" +
			"own copy under archive/ — so sync stops between the fetch and the rebase with\n" +
			"kind \"sync-conflict\" and the file in details.paths: nothing is rebased or\n" +
			"stashed, the edit is where you left it, and the message names the way on.\n" +
			"\n" +
			"The merge: a rebase stop on machine-written shards (tasks/ and epics/ *.json,\n" +
			"hot or archived) that both sides wrote in DIFFERENT fields is merged field by\n" +
			"field — the task-lane bot's close and your checklist tick both land, `updated`\n" +
			"and an epic's `activated` take the later stamp, `closed` the first close (with\n" +
			"its `priority` where both closed into one lane: no one orders a closed lane),\n" +
			"and a shard both sides created merges the same way (a field one side left null\n" +
			"is unset there) — and the rebase continues; the shards are listed in\n" +
			"merged_shards and one \"merged:\" line. Each key of `meta` is a field of its\n" +
			"own here, `meta.<key>` in details.fields.\n" +
			"\n" +
			"Two more stops go on without a merge. A board file that this checkout's\n" +
			"branch and upstream END UP holding alike — a task both removed or archived,\n" +
			"config.toml with one text — is taken as both hold it, whatever the commits in\n" +
			"between did. And a file both sides attached to one task under one name is\n" +
			"kept twice, as after two attach in one checkout: upstream's under that name,\n" +
			"this checkout's under the next free one (-2), linked from the body, with one\n" +
			"stderr note that says so.\n" +
			"\n" +
			"A body both sides wrote is merged by git, line by line (merge=union). Where\n" +
			"that leaves an old title line beside the new one, runs two notes written at\n" +
			"one place into one paragraph, or writes twice a paragraph that stands between\n" +
			"two notes of each side, sync rewrites the body after the rebase as one side's\n" +
			"body with the other's title and added text, in the archive too. It drops no\n" +
			"line either side wrote, leaves a body with an uncommitted change as git merged\n" +
			"it, commits the rewrite with a plain sync (a --pull-only sync leaves it\n" +
			"uncommitted, for the plain sync that follows) and names the body on stderr.\n" +
			"\n" +
			"A sync-conflict: any other conflict (a field both sides set differently, a\n" +
			"`closed` change on a task that repeats on either side, a file one side removed\n" +
			"and the other wrote to, config.toml set differently) aborts the rebase\n" +
			"automatically (the board is never left with conflict markers; your local sync\n" +
			"commit survives) and the error envelope carries kind \"sync-conflict\" plus the\n" +
			"paths that need a decision and, per shard refused over a field, those fields\n" +
			"(details.fields): to take the other side's value, set it on this checkout\n" +
			"with a furrow command (the message prints both values beside each field,\n" +
			"upstream's and yours; `git show @{u}:<path>` in the board shows the whole\n" +
			"shard) and re-run — the merge then keeps your other fields; to keep yours,\n" +
			"take theirs that way, then set yours again and sync once more.\n" +
			"\n" +
			"For a task or an epic one side removed or archived and the other wrote to,\n" +
			"the message prints the command that puts THIS checkout where upstream is —\n" +
			"`furrow rm`, `furrow epic rm`, `furrow archive` or `furrow unarchive`, with\n" +
			"the ids — and the sync after it goes on; what this checkout meant to do is\n" +
			"done again after that sync. One case has no furrow command: a task removed\n" +
			"here that upstream wrote to comes back by the `git restore` the message\n" +
			"prints. A conflict in a file outside the board is git's to resolve, and the\n" +
			"message names the rebase that stops on it.\n" +
			"\n" +
			"A repeating task BOTH sides closed is the one exception (a task that does not\n" +
			"repeat merges, as above): no command sets `closed`, so it is settled on\n" +
			"upstream's side, and the message prints the steps with the real path and ids,\n" +
			"runnable as they stand: `git -C <board> checkout @{u} -- <path>` — the WHOLE\n" +
			"shard, so the message names the fields you changed on the task that go back to\n" +
			"upstream's values; printed only when the two closes differ (two in one second\n" +
			"agree) — then `furrow rm <ids> --yes` for every occurrence your own close\n" +
			"minted (the whole chain; `furrow unarchive <ids>` first for any you archived),\n" +
			"then `furrow sync`, then the work redone on the task that carries the series\n" +
			"upstream. A `closed` refused with a stamp on one side only (a close against a\n" +
			"reopen, or against a newly bound rule) is not this case.\n" +
			"\n" +
			"A shard upstream holds in the layout before this one (an older furrow wrote it\n" +
			"after this checkout pulled for `furrow upgrade`) has fields no command here\n" +
			"writes: the message names the way back instead — `git reset --hard @{u}` in\n" +
			"the board's checkout, then `furrow upgrade --yes` and `furrow sync`.\n" +
			"\n" +
			"Two occurrences of one series: between the fetch and the rebase of step 2 sync\n" +
			"runs a read-only check: when this checkout and upstream each minted a\n" +
			"DIFFERENT occurrence from the same repeating task, sync stops there — the\n" +
			"rebase would publish both as open carriers of one series, and with two closes\n" +
			"in the same second nothing in it conflicts. It is the same kind\n" +
			"\"sync-conflict\" (exit 3), BEFORE the rebase — no rebase in progress, nothing\n" +
			"stashed, details.paths the forked task's shard, details.fields every field the\n" +
			"two sides dispute on it (set those first, as above, unless the message takes\n" +
			"the shard whole) — and a sync run with the steps half done stops there again\n" +
			"instead of publishing both. The steps settle the FORK: a field disputed on\n" +
			"another task is found only by the rebase, and stops the next sync with its own\n" +
			"message. The same check stops a sync whose checkout minted an occurrence from\n" +
			"a task that repeated where the two diverged and that upstream closed minting\n" +
			"none — a series upstream ended (`set --lane done --clear-repeat`): published,\n" +
			"the occurrence would carry that series on. details.occurrences then lists it\n" +
			"under \"local\" beside an empty \"upstream\", and the steps are the ones above.\n" +
			"A series THIS checkout ended while upstream closed the task the usual way is\n" +
			"not stopped here, as the occurrence is upstream's and published: once the pull\n" +
			"is through, sync says on stderr that the series goes on, and names the task\n" +
			"that carries it. It says the same of a series upstream began, by binding a\n" +
			"rule, on a task this checkout closed.\n" +
			"The check reads the `previous:` line furrow writes atop each minted\n" +
			"body, since the two sides' merge base — under --pull-only in the working tree\n" +
			"too, where a close nothing committed sits: it cannot see a chain cut by\n" +
			"`rm --force`, an occurrence with no such line, or what a third clone pushes\n" +
			"later (lint is the net behind it). With no merge base it does not run and the\n" +
			"pull goes on as before; an occurrence shard upstream that does not decode\n" +
			"still stops, the message naming that shard and no id. details.occurrences\n" +
			"lists, per such task, what each side minted since the two diverged ({\"local\":\n" +
			"[...], \"upstream\": [...]}; omitted when the histories cannot be read, and the\n" +
			"message then names no id). sync never removes an occurrence itself: it may\n" +
			"hold edits and notes no shard shows.\n" +
			"\n" +
			"It is a thin git wrapper — not a daemon or a sync server (see\n" +
			"docs/non-goals.md).",
		Example: "  furrow sync                   # commit shards + new bodies, pull --rebase, push\n" +
			"  furrow sync -m \"triage inbox\"\n" +
			"  furrow sync --include-body t-k3m9p   # also commit that task's edited body\n" +
			"  furrow sync --include-body e-x7q2p   # an epic's edited body, the same way\n" +
			"  furrow sync --all-bodies      # commit every dirty body (solo checkout)\n" +
			"  furrow sync --pull-only       # fetch + rebase only: publish nothing yet",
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
				stderrNote(clearedRebaseNote(*c))
			}
			if len(prog.PendingBodies) > 0 {
				stderrNote(pendingBodiesNote(prog.PendingBodies))
			}
			if prog.Unpublished != nil {
				stderrNote(unpublishedNote(*prog.Unpublished, prog.LocalOnly))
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
			if len(prog.PendingStash) > 0 && !namesStash(syncErr) {
				stderrWarn(stashWarning(a.Dir, prog.PendingStash))
			}
			// What a failed commit or push printed, verbatim and BEFORE the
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
	c.Flags().BoolVar(&allBodies, "all-bodies", false, "commit every dirty body (the pre-scoping sweep; only on a checkout that is yours alone)")
	c.Flags().BoolVar(&pullOnly, "pull-only", false, "fetch and rebase only: commit nothing and never push, whatever this checkout holds")
	// Each of the three shapes the commit a pull-only sync does not make.
	for _, f := range []string{"message", "include-body", "all-bodies"} {
		c.MarkFlagsMutuallyExclusive("pull-only", f)
	}
	return c
}

// pushCommand is gitSaid's command for a push (gitrepo.CommandPush).
const pushCommand = "git push"

// gitSaid extracts what git printed as the commit or the push of a failed sync
// failed, and which of the two it was, from the error's details (gitrepo's
// said: "command" and "stderr"); both "" when the failure was neither or
// printed nothing.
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

// stashWarning is the stderr warning of a sync that found autostash entries in
// the stash and whose own result does not tell of them: left by an earlier
// sync or another tool's rebase, or by this sync as it failed over something
// else. It does not know which, nor where the changes are now, so it names
// both ways on. Each names the entry and the repository (dir is the board's
// directory in it): without them git takes the newest entry, which can be the
// operator's own, of whatever repository the reader is in (t-hqp5).
func stashWarning(dir string, entries []app.StashEntry) string {
	git := "git -C " + core.ShellQuote(dir) + " stash"
	holds, ways := "1 autostash entry holds", ""
	if len(entries) == 1 {
		entry := core.ShellQuote(entries[0].Ref)
		ways = fmt.Sprintf("`%s pop %s` puts them back; `%s drop %s` is for changes the working tree already has", git, entry, git, entry)
	} else {
		holds = fmt.Sprintf("%d autostash entries hold", len(entries))
		ways = fmt.Sprintf("`%s pop <entry>` puts an entry's changes back; `%s drop <entry>` is for one whose changes the working tree "+
			"already has; after either, the entries below it have new numbers", git, git)
	}
	return fmt.Sprintf("%s uncommitted changes that git stashed for a rebase and did not put back — %s\n  %s", holds, stashNote(entries), ways)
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
// rebase's stashed changes are now.
func clearedRebaseNote(c app.ClearedRebase) string {
	where := "it had stashed nothing"
	switch {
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
