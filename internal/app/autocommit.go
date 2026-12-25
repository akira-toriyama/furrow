package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// AutoCommitResult reports what a post-mutation autocommit did, for the CLI to
// surface. Warnings are the best-effort skips/failures bound for stderr; the
// command still exits 0 whatever happened here (see AutoCommitFlush). On a
// silent success only Committed is set; when the board did not opt in, Attempted
// is false and everything else is empty.
type AutoCommitResult struct {
	Attempted       bool     // the board opted into autocommit and the flush ran
	Committed       bool     // a commit was created
	CommittedBodies []string // ids whose bodies/<id>.md rode in the commit
	PendingBodies   []string // tracked-dirty bodies deliberately left (another operator's WIP)
	Warnings        []string // best-effort skips/failures, one line each, for stderr
}

// FlagOperand is a set flag whose value is an operand of its command, as a
// positional arg is (`epic done --activate <next>` names the epic it opens).
// It travels apart from the positional args: folded into them as
// `--<flag>=<value>`, free text of that shape after `--` (`note <id> --
// --see=<id>`) would read as an operand.
type FlagOperand struct {
	Flag  string // the flag's name, without its dashes
	Value string
}

// AutoCommitFlush git-commits the board's .furrow/ after a mutating command
// that succeeded, or that failed after changing a body, when this board opted
// into autocommit (the user-config [[board]]
// `autocommit = true` key; a per-machine choice, never the board's committed
// config). It turns the standalone-board convention "touch furrow → always
// commit" into a tool guarantee, so the backup/undo record no longer depends on
// a human or agent remembering to run `furrow sync`.
//
// BEST-EFFORT by contract. The mutation has already hit disk, so a commit
// failure must NEVER turn a successful command into a non-zero exit — that would
// make an agent retry and double-apply. Every failure mode becomes a one-line
// warning bound for stderr while the command still exits 0: a board outside git,
// an ownership-guard skip, a rebase/merge in progress, an index.lock race, a
// `commit.gpgsign` prompt, a conflict-marker body. A CLEAN tree is not in that
// list — it is a silent no-op, because "nothing to commit" is the normal result
// of a command that changed nothing, not a degraded outcome worth a warning
// (TestAutoCommitCleanTreeSilent pins the silence).
//
// Scope reuses partitionSync — the EXACT rule `furrow sync` uses — so
// machine-written shards always commit and a co-located operator's untouched
// tracked-dirty body is never swept in under the wrong author. The one addition
// over a plain sync commit is SyncOpts.Bodies = the ids THIS command wrote
// (App.bodiesTouched): autocommit commits the command's OWN prose (e.g. `furrow
// note`) even though the file is already tracked — which is the whole point on a
// standalone board — while everyone else's WIP stays put.
//
// It NEVER fetches or pushes; multi-machine convergence stays `furrow sync`'s
// job. autocommit is a LOCAL backup/undo guarantee.
func (a *App) AutoCommitFlush(ctx context.Context, cmd string, args []string, operands []FlagOperand) *AutoCommitResult {
	res := &AutoCommitResult{}
	if !a.AutoCommit {
		return res
	}
	res.Attempted = true
	warn := func(format string, v ...any) {
		res.Warnings = append(res.Warnings, "autocommit: "+fmt.Sprintf(format, v...))
	}

	r, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		warn("board %s is not inside a git repository — nothing committed. Run `git init` in the board's directory to enable autocommit", a.Dir)
		return res
	}
	spec, err := r.RelPath(a.Dir)
	if err != nil {
		warn("could not locate the board under its git repo (%v) — nothing committed", err)
		return res
	}
	// Ownership guard. Only commit when the board sits at the git repo's own top
	// level — the board dir IS the toplevel, or its immediate child like
	// `.furrow` (RelPath has no slash). A deeper path means gitrepo.Open walked
	// UP past the board's own (missing) repo into an ENCLOSING one — a code repo,
	// a dotfiles home — where committing .furrow/ would drop board commits into
	// an unrelated history on whatever branch is checked out. Skip loudly rather
	// than pollute someone else's repo (the standalone recipe's classic slip is
	// forgetting `git init` in the board's directory).
	if strings.Contains(spec, "/") {
		warn("the board's enclosing git repository is %s, which looks like an unrelated repo rather than the board's own "+
			"(the board is nested at %q) — nothing committed. Run `git init` in the board's own directory to enable autocommit",
			r.Toplevel(), spec)
		return res
	}

	// The unattended twin of sync's pre-flight: committing on top of an
	// in-progress operation would stage the board into the operator's
	// half-finished rebase/merge/cherry-pick — and autocommit's best-effort
	// contract makes the damage silent. The mutation is safely on disk; the
	// next mutation or `furrow sync` picks it up once the operation is done.
	if op, busy := r.MidOperation(ctx); busy {
		remedy := opRemedy(op)
		// What doctor says of the same directory: neither `--continue` nor
		// `--abort` ends a rebase that died before it began (t-pfkj).
		if _, dead := r.RebaseLeftover(ctx); dead {
			remedy = "it is just starting, or died before it began and can be neither finished nor aborted: run `furrow sync`, " +
				"which clears a dead one or says why it cannot tell"
		}
		warn("a git %s is in progress in %s — nothing committed; %s", op, r.Toplevel(), remedy)
		return res
	}

	changes, err := r.DirtyChanges(ctx, spec)
	if err != nil {
		warn("could not read the board's git status (%v) — nothing committed", err)
		return res
	}
	if len(changes) == 0 {
		return res // a mutation that changed no bytes (e.g. `set` to the same value) — silent
	}

	commitPaths, committedBodies, pendingBodies, foreign := partitionSync(spec, changes, SyncOpts{Bodies: a.touchedBodyIDs()})
	res.PendingBodies = pendingBodies
	if len(foreign) > 0 {
		warn("%d foreign file(s) in .furrow/ left uncommitted (%s) — not furrow's to publish; delete them or move them out",
			len(foreign), strings.Join(foreign, ", "))
	}
	// Never publish a body still carrying conflict markers — a commit cannot be
	// un-published, and autocommit runs unattended. Unlike sync's guard (exit 2,
	// PRE-write), this is best-effort: warn, drop that one body from the commit,
	// and commit the rest. The mutation already succeeded.
	commitPaths, committedBodies = a.dropMarkedBodies(spec, commitPaths, committedBodies, warn)
	if len(commitPaths) == 0 {
		return res
	}

	// Parallel mutations in one checkout race on the index lock exactly as two
	// syncs do: the same bounded backoff, and a race lost outright (the other
	// writer's commit already carries these paths) is silent — the change is
	// published either way.
	commit := func() error {
		return r.Commit(ctx, autoCommitMessage(cmd, a.targetedID, args, operands), commitPaths...)
	}
	switch err := retryTransient(commit, func(d time.Duration) error { return a.ctxSleep(ctx, d) }, defaultConcurrentWait, r.Toplevel()); {
	case errors.Is(err, gitrepo.ErrNothingToCommit):
		return res
	case err != nil:
		warn("git commit failed (%v) — the change is on disk but uncommitted; commit it by hand or run `furrow sync`", err)
		return res
	}
	res.Committed = true
	res.CommittedBodies = committedBodies
	// Consume what this flush just committed, so the subsequent
	// JournalTouchedBodies (the CLI calls it after the flush) journals only
	// what is still unpublished — normally nothing. The snapshot goes with
	// it: what a later write is measured against is now the committed body.
	for _, id := range committedBodies {
		delete(a.bodiesTouched, id)
		delete(a.bodyBefore, id)
	}
	return res
}

// touchedBodyIDs is the sorted set of ids (tasks' and epics') whose bodies THIS
// process wrote or deleted (see saveBody/deleteBody) — passed as
// SyncOpts.Bodies so partitionSync commits the command's own body edits even
// when the file is already tracked.
func (a *App) touchedBodyIDs() []string {
	if len(a.bodiesTouched) == 0 {
		return nil
	}
	ids := make([]string, 0, len(a.bodiesTouched))
	for id := range a.bodiesTouched {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// dropMarkedBodies removes from the commit set any body still carrying git
// conflict markers, warning once per body. A body that no longer loads (an
// archive's hot-side deletion, say) is left in — there is nothing to un-publish
// and the deletion must still be committed.
func (a *App) dropMarkedBodies(spec string, commitPaths, committedBodies []string, warn func(string, ...any)) (paths, bodies []string) {
	marked := map[string]bool{}
	for _, id := range committedBodies {
		body, err := a.Store.LoadBody(id)
		if err != nil {
			continue // gone (e.g. an archive deletion) — nothing to check or un-publish
		}
		if lines := core.ConflictMarkerLines(body); len(lines) > 0 {
			marked[id] = true
			warn("skipping %s: it still carries git conflict markers (line %s) — resolve them, then commit by hand or run `furrow sync`",
				core.BodyPath(id), joinInts(lines))
		}
	}
	if len(marked) == 0 {
		return commitPaths, committedBodies
	}
	markedPath := make(map[string]bool, len(marked))
	for id := range marked {
		markedPath[specJoin(spec, "bodies/"+id+".md")] = true
	}
	for _, p := range commitPaths {
		if !markedPath[p] {
			paths = append(paths, p)
		}
	}
	for _, id := range committedBodies {
		if !marked[id] {
			bodies = append(bodies, id)
		}
	}
	return paths, bodies
}

// targetedID reports whether arg names a task or an epic this process's writes
// touched — shaped like one of the board's ids AND present in the index or
// epic set as it stood before or after the write (so a removed id still
// counts). A title word shaped like an id ("t-shirt" under the default
// prefix and width) is not one.
func (a *App) targetedID(arg string) bool {
	if !a.Cfg.IDPattern().MatchString(arg) && !a.Cfg.EpicIDPattern().MatchString(arg) {
		return false
	}
	for _, idx := range []*core.Index{a.preWrite, a.postWrite} {
		if idx != nil && idx.Has(arg) {
			return true
		}
	}
	for _, epics := range [][]core.Epic{a.preEpics, a.postEpics} {
		for i := range epics {
			if epics[i].ID == arg {
				return true
			}
		}
	}
	return false
}

// autoCommitMessage builds autocommit's commit subject: the prefix
// `:card_file_box:(board)=`, whose `=` sigil carries the no-bump (see
// DefaultSyncMessage for why the sigil is not optional), naming the
// command and any task ids it targeted so `git log` reads as a furrow audit
// trail. It is DISTINCT from DefaultSyncMessage ("sync via furrow") so a manual
// sync and an autocommit are tellable apart in history. Only ids are echoed
// (never a note's or title's free text) — judged by isID, the board's own id
// patterns for tasks AND epics, since a `t-` prefix test read the title word
// "t-shirt" as an id and no epic id at all — capped so a bulk `done t-a t-b …`
// never bloats the subject line. A flag operand follows the positional ids as
// `--<flag> <id>`, never bare: bare, the epic `epic done --activate` opens
// would read as a second epic closed. One whose value is no id (an epic named by
// its title) is echoed as the flag alone, so the subject never reads as the
// command without it.
func autoCommitMessage(cmd string, isID func(string) bool, args []string, operands []FlagOperand) string {
	subject := "furrow " + cmd
	var ids []string
	for _, arg := range args {
		if isID(arg) {
			ids = append(ids, arg)
		}
	}
	for _, op := range operands {
		if isID(op.Value) {
			ids = append(ids, "--"+op.Flag+" "+op.Value)
		} else {
			ids = append(ids, "--"+op.Flag)
		}
	}
	const maxIDs = 5
	if n := len(ids); n > 0 {
		if n > maxIDs {
			subject += " " + strings.Join(ids[:maxIDs], " ") + fmt.Sprintf(" (+%d more)", n-maxIDs)
		} else {
			subject += " " + strings.Join(ids, " ")
		}
	}
	return ":card_file_box:(board)= " + subject
}
