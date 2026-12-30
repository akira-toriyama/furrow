package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
)

// DefaultSyncMessage is the auto-commit message `furrow sync` uses when
// --message is not given. The grammar is `<:gitmoji:>[(<scope>)]<sigil>
// <subject>`: the `=` sigil is what declares no version bump (the gitmoji
// decides nothing), and no bump is exactly right for board data.
//
// The sigil is NOT optional. A sigil-less subject lints clean only inside a
// board repo's v1-acceptance window, so emitting one holds that migration
// window open forever. Measured 2026-09-24 against a throwaway repo with
// `glyph init --gemoji` and no window: the sigil-less literal exits 3, this one
// exits 0.
const DefaultSyncMessage = ":card_file_box:(board)= sync via furrow"

// SyncOpts controls one Sync. Message overrides the auto-commit subject. Bodies
// names the task or epic ids whose hand-edited bodies/<id>.md this sync should
// commit — on a shared board a merely-modified
// body is otherwise left for its own author (reported in PendingBodies) rather
// than swept in under the wrong hands. AllBodies commits every dirty body (the
// pre-scoping sweep), for a checkout you know is yours alone. PullOnly runs the
// pull alone: no auto-commit and no push (see Sync), so the three fields above
// have nothing to shape and the CLI refuses them beside it.
type SyncOpts struct {
	Message   string
	Bodies    []string
	AllBodies bool
	PullOnly  bool
}

// SyncProgress is the machine-readable record of how far a sync got. It is
// emitted on stdout on success AND on failure, so an agent can tell "the
// auto-commit happened but the push didn't" instead of guessing from an error
// string.
type SyncProgress struct {
	Committed bool `json:"committed"` // a board auto-commit was created
	Pulled    bool `json:"pulled"`    // pull --rebase completed
	Pushed    bool `json:"pushed"`    // the remote has every commit this sync found on the branch: by its own push, by a co-writer's from the same checkout, or because it had them already (no push is run then)
	Conflict  bool `json:"conflict"`  // pull hit conflicts (rebase aborted), or a series fork stopped it before the rebase
	// Complete is true when the sync SUCCEEDED and left NOTHING behind: no
	// PendingBodies, no PendingStash and no Unpublished. (What a co-writer added
	// to this checkout during the push is that writer's to publish, and does not
	// count.) A sync can report pushed=true at exit 0
	// and still be incomplete (a modified body deliberately not committed), so
	// `pushed` alone is not "the board is fully published" — `complete` is the
	// single key an agent branches on, which is why a failed sync (a conflict, a
	// stale lock, a refused body) is never complete however empty its pending
	// lists are. Computed from the final state (see Sync's defer).
	Complete bool `json:"complete"`
	// LocalOnly is true for the sync of a standalone board whose branch tracks
	// no upstream (syncRun.local): it committed here, by the rules of any
	// sync, and fetched, pulled and pushed nothing, as there is no remote to
	// ask. pulled and pushed are false then at exit 0, and this says why.
	// Such a board used to refuse every sync as sync-no-upstream, which left
	// a hand-edited body to `git commit` by hand (t-jetx). Omitted when false.
	LocalOnly bool `json:"local_only,omitempty"`
	// CommittedBodies lists the ids whose bodies/<id>.md this sync committed
	// (new/seeded bodies, or ones named via --include-body/--all-bodies). PendingBodies lists
	// modified bodies deliberately LEFT uncommitted on a shared board — rerun with
	// --include-body <id> (or --all-bodies) to push them. Both are omitted when empty.
	CommittedBodies []string `json:"committed_bodies,omitempty"`
	PendingBodies   []string `json:"pending_bodies,omitempty"`
	// PendingStash lists the autostash entries sitting in `git stash` INSTEAD of in
	// the working tree — changes git stashed for the rebase and then could not put
	// back (see strandedStash). The stash twin of PendingBodies: a leftover is
	// always reported machine-readably, never left to be noticed. Omitted when empty.
	PendingStash []StashEntry `json:"pending_stash,omitempty"`
	// ClearedRebase is the dead rebase this sync cleared out of the way, found at
	// its pre-flight or left by its own pull (see clearDeadRebase): a repair
	// nobody asked for in a shared checkout, so it is disclosed. Omitted when
	// there was none.
	ClearedRebase *ClearedRebase `json:"cleared_rebase,omitempty"`
	// ForeignFiles lists dirty paths inside .furrow/ that furrow does not own —
	// an editor swap file, a backup ~ — deliberately NEVER committed (a commit
	// cannot be un-published; the pre-allowlist sync pushed exactly these).
	// Disclosed here and in a stderr note rather than silently skipped; delete
	// them or move them out to quiet the report. They are not board content,
	// so they do not affect Complete. Omitted when empty.
	ForeignFiles []string `json:"foreign_files,omitempty"`
	// Switches lists the epic activations this sync is publishing — each epic
	// whose `activated` the pushed commits moved (publishedSwitches) — so a
	// session that changed focus sees the switch named in its own sync summary
	// rather than weeks later in a diff. The risk this catches is not "the
	// agent switched on purpose" but "the agent read an instruction AS a
	// switch". Omitted when empty.
	Switches []EpicSwitch `json:"switches,omitempty"`
	// Incoming lists the task changes this sync PULLED in — the other machines'
	// and CI's board writes, classified from the shard tree-diff between HEAD
	// before each pull and after it (see incomingChanges). Switches is the
	// board's OUTGOING summary (what this sync publishes); this is its INBOUND
	// twin: without it a sync only ever says pulled=true, and the CI that closed
	// your in-progress task stays invisible until you happen to re-read it.
	// Omitted when empty.
	Incoming []IncomingChange `json:"incoming,omitempty"`
	// MergedShards lists the shard paths (repo-relative, like a sync-conflict's
	// details.paths) whose two sides this sync's pull merged at the field grain
	// (see resolveShardConflicts): both sides had written the shard, in
	// different fields, and the rebase would otherwise have stopped on the
	// `updated` stamp every write advances. Disclosed because a merge is a
	// write nobody typed — the reader should know the pulled shard is neither
	// side's verbatim. Omitted when empty.
	MergedShards []string `json:"merged_shards,omitempty"`
	// Unpublished is what a pull-only sync (SyncOpts.PullOnly) left in this
	// checkout that the remote does not have. Such a sync commits and pushes
	// nothing by request, so without this a checkout holding a day of writes
	// would report the same clean success as one holding none — and Complete,
	// the key an agent reads as "fully published", would say true. Nil when the
	// checkout holds nothing of the kind (always, for a clone that only reads)
	// and on every plain sync, whose own leftovers are PendingBodies and
	// PendingStash. Omitted when nil.
	Unpublished *Unpublished `json:"unpublished,omitempty"`
}

// Unpublished counts what a plain sync run now would still publish from this
// checkout: Commits, the branch's commits its upstream lacks once the pull has
// rebased them, and Files, the changed files under the board a plain sync
// would commit or list in PendingBodies (a file furrow does not own is not
// counted, as it is never published). PendingBodies names the ones of Files
// it would list there and leave: counted alone, a hand-edited body read as one
// more file that the plain sync publishes (t-96t1). Omitted when empty.
type Unpublished struct {
	Commits       int      `json:"commits"`
	Files         int      `json:"files"`
	PendingBodies []string `json:"pending_bodies,omitempty"`
}

// opRemedy names the exact way out of an in-progress git operation. The generic
// "finish or abort it" misled a conflicted cherry-pick into `git add` +
// partial-commit failures; the remedy must be the recipe git itself expects.
func opRemedy(op string) string {
	switch op {
	case "merge":
		return "finish it with `git commit` or back out with `git merge --abort`"
	case "cherry-pick", "revert":
		return fmt.Sprintf("resolve any conflicts and run `git %s --continue`, or back out with `git %s --abort`", op, op)
	case "bisect":
		return "finish it and run `git bisect reset`"
	}
	return "finish or abort it"
}

// interruptError collapses err into one honest "sync-interrupted" error when the
// sync was cancelled (ctxErr != nil): a Ctrl-C / SIGTERM kills the in-flight git
// via exec.CommandContext, and that otherwise surfaces however the step then
// running classified a failed git — a cancelled rev-parse in Open looks like "not
// a git repository", a killed fetch like "git fetch: signal: killed". With no
// cancellation (or no error), err passes through unchanged.
//
// again is the sync that was interrupted, as the command to type
// (syncRun.again).
func interruptError(err, ctxErr error, again string) error {
	if err == nil || ctxErr == nil {
		return err
	}
	// A sync-conflict is a DELIBERATE, definitive outcome, not a cancellation
	// artifact: the rebase was detected, aborted, and the board restored (the
	// abort runs detached from ctx — see Repo.AbortRebase), and it carries the
	// contract's Details.paths. A signal racing that handling must not mask it —
	// dropping the paths and claiming the board "may be left mid-operation" would
	// both be false. Everything else under a cancelled ctx is a killed-subprocess
	// artifact, so collapse it.
	if fe := core.AsError(err); fe != nil && fe.Kind == core.KindSyncConflict {
		return err
	}
	return &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindSyncInterrupted,
		Retryable: true,
		Msg: "furrow sync was interrupted; the board may be left mid-operation " +
			"(re-run " + again + " — its pre-flight waits out or reports any in-progress rebase)",
	}
}

// Sync is the multi-machine ritual as one command: commit the board (scoped to
// .furrow/ so unrelated dirty files are never swept in — and within it, to
// machine-written shards plus new/opted-in bodies so a co-located operator's
// in-progress body is never committed under the wrong author; see partitionSync),
// fetch + rebase --autostash onto the upstream (the commit its tracking ref
// names as the pull's turn begins, see syncRun.upstream; not FETCH_HEAD), push
// of the commit that turn ended on (gitrepo.Push; tried again when a co-writer
// got it refused, see pushWithRetry; left out when there is nothing to send,
// see nothingToPush). Between the fetch and the rebase
// a read-only check refuses a forked series (refuseSeriesFork): the one
// sync-conflict that aborts nothing, because nothing was started.
// It runs only when it is called: no daemon and no sync server, by design (see
// docs/non-goals.md).
//
// opts.PullOnly keeps the middle step alone: the pre-flights, the fetch and
// the rebase run as above (dirty files autostashed around it, local commits
// replayed), and the sync ends there — nothing is committed and `git push` is
// never run. The machine-written files it would have committed, where upstream
// changed them too, go through the rebase in a commit it takes back afterwards
// (hold, in sync_dirty.go). It is for a checkout that holds writes and is not
// to publish them yet; one that holds none gets the same from a plain sync,
// which has nothing to push. What the checkout then still holds is counted in
// Unpublished.
//
// A standalone board whose branch tracks no upstream keeps the first step
// alone (syncRun.local): the pre-flights and the commit, by the same rules,
// and no fetch, rebase or push — there is no remote to ask. A pull-only sync
// there is its pre-flights alone. On a shared board the same branch is
// sync-no-upstream, since a shared board without an upstream is one whose
// `git push -u` was forgotten.
//
// Failure contract: a rebase conflict is first offered to the shard resolver
// (resolveShardConflicts) — machine-written shards both sides changed in
// DIFFERENT fields are merged field by field and the rebase continues,
// reported in MergedShards. Anything else aborts the rebase automatically (the
// board is never left with conflict markers — those would make every later
// furrow command fail in UnmarshalTask; the local sync commit survives) and
// returns a CodeInternal error with ID "sync-conflict" whose Details carry the
// conflicted paths (and, per shard refused for it, the fields both sides set
// differently). The returned SyncProgress is meaningful even when err is
// non-nil.
//
// Two further ids exist because a sync can lose WORK without losing the BOARD, and
// the board is the only thing git's exit codes talk about:
//
//   - "sync-stash-stranded" (exit 3): the rebase succeeded, but re-applying the
//     autostash conflicted, so git kept those changes in the stash and exited 0.
//     The dirty files — a half-written body, most likely — are simply not in the
//     working tree any more. Details carry pending_stash; nothing is pushed.
//   - "body-conflict-marker" (exit 2): a body about to be auto-committed still
//     carries conflict markers (usually the wreckage of the case above). Refused
//     before the commit, because a published commit cannot be un-published.
//
// Both were silent before: the first is how prose gets stranded, the second is how
// the wreckage then gets published to every other machine. A third, "sync-unmerged"
// (exit 2), is the pre-flight for the state the first one leaves behind — an
// unmerged index with no operation in progress, where git's own error names neither
// the stash nor the fix.
func (a *App) Sync(ctx context.Context, opts SyncOpts) (p *SyncProgress, err error) {
	p = &SyncProgress{}
	// `complete` is derived from the FINAL state on every return path, so the
	// "fully published?" bit can never drift from the outcome and the lists it
	// summarizes: a failed sync published nothing, whatever it left pending. p
	// and err are named returns, so the defer sees both (it runs AFTER the
	// interrupt collapse below — defers are LIFO).
	defer func() {
		p.Complete = err == nil && len(p.PendingBodies) == 0 && len(p.PendingStash) == 0 && p.Unpublished == nil
	}()
	// Collapse a cancellation artifact into one honest "sync-interrupted" (see
	// interruptError). The progress object is left intact, so it still reports how
	// far the sync got before the interrupt.
	defer func() { err = interruptError(err, ctx.Err(), syncAgain(opts.PullOnly)) }()

	// A worktree copy has nothing to sync: the ritual would commit the copy to
	// the worktree's branch, rebase that branch onto its upstream and push it.
	if err := a.refuseInCopy("sync"); err != nil {
		return p, err
	}
	r, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		return p, err // non-git board = validation (exit 2), from the adapter
	}
	r.Again = syncAgain(opts.PullOnly)
	s := &syncRun{a: a, ctx: ctx, r: r, p: p, spec: r.DirSpec(), pullOnly: opts.PullOnly,
		// sleep is the cancellable backoff the retry loops share: it waits out
		// a transient concurrent-writer condition but returns early if ctx is
		// cancelled, so a Ctrl-C during a backoff doesn't have to ride out the
		// budget.
		sleep: func(d time.Duration) error { return a.ctxSleep(ctx, d) }}
	// The board lock is held from the pre-flight until the pull has rebased:
	// the pre-flight, the commit and the rebase are one turn, and a writer in
	// this checkout takes its turn before it or after it. Without that, a
	// write that landed between the commit and the rebase was stashed by the
	// rebase's autostash and re-applied over what upstream had just changed —
	// on the same task that is a conflict inside the shard, which left the
	// board unreadable (measured 2026-12-14, 10 of 10) — and a write that
	// landed while the rebase rewrote the tree was simply gone (14 of 15).
	// The fetch and the push are outside the lock: neither touches HEAD, the
	// index or the working tree, and writers should not wait for the network.
	// A write that lands during the fetch is in the turn's commit. What they
	// write or commit during the push can get it refused; the retry then
	// fetches and takes the lock again for one more such turn (pushAgain).
	a.syncing = true
	defer func() { a.syncing = false }()
	if err := s.fetch(readWroteNothing); err != nil {
		return p, err
	}
	if err := ctx.Err(); err != nil {
		return p, err // interrupted during the fetch: nothing is committed
	}
	unlock, err := a.LockBoard(ctx)
	if err != nil {
		return p, err
	}
	defer unlock()
	// The incoming report is computed over every pull that went through (a
	// push retry can pull a second batch), on success and failure alike: a
	// conflicted sync honestly reports nothing incoming, and one whose second
	// pull conflicted what the first brought.
	defer func() { p.Incoming = a.incomingChanges(ctx, r, s.spec, s.pulls) }()
	if err := s.turn(opts, readWroteNothing); err != nil {
		return p, err
	}
	s.noteIgnoredBoard()
	if s.local {
		// The commit was the whole sync. A pull-only one made none, and counts
		// what a plain sync would commit, as it counts what one would publish.
		p.LocalOnly = true
		if opts.PullOnly {
			p.Unpublished, err = s.unpublished()
		}
		return p, err
	}
	if opts.PullOnly {
		// Counted under the lock the pull ran in, so a write in this checkout
		// cannot land between the rebase and the count.
		p.Unpublished, err = s.unpublished()
		return p, err
	}
	s.own = s.head

	if s.nothingToPush() {
		p.Pushed = true
		return p, nil
	}
	unlock()
	if err := pushWithRetry(pushSteps{
		push: func() error {
			defer s.a.waitNote(fmt.Sprintf("git push, its pre-push hook included; it is stopped at %s", core.SpokenDuration(PushLimit)))()
			return r.Push(ctx, s.branch, s.head, PushLimit)
		},
		landed: s.landed,
		moved:  s.moved,
		again:  s.pushAgain,
		raced:  func() bool { return s.raced },
		behind: s.pushBehind,
		elsewhere: func() string {
			split, ok := r.PushSplit(ctx, s.branch)
			if !ok {
				return ""
			}
			return pushesElsewhere(r.Toplevel(), split)
		},
	}, s.sleep, defaultPushRetry); err != nil {
		return p, err
	}
	p.Pushed = true
	return p, nil
}

// syncRun is one Sync's state, shared by its stages (preflight, autocommit,
// pull) so each can be read on its own: the opened repo, the board's path
// spec inside it, the progress being built, and the cancellable backoff the
// retry loops share. It exists for ONE call; nothing outlives Sync's return.
type syncRun struct {
	a     *App
	ctx   context.Context
	r     *gitrepo.Repo
	spec  string
	p     *SyncProgress
	sleep func(time.Duration) error
	// pullOnly is SyncOpts.PullOnly: this sync commits nothing to keep. holding
	// says that its rebase is replaying the commit hold made, of held files.
	pullOnly  bool
	holding   bool
	held      int
	heldPaths []string
	// start is the pull whose rebase is running (beginPull), nil outside one
	// and for a rebase that writes no file. fork is the commit that pull's two
	// ends share, "" when upstream has nothing new.
	start *gitrepo.PullStart
	fork  string
	// copyNamed says that the stop of this pull named a stash entry for the
	// reader to drop (resolveRebaseStop): endPull then leaves the stash alone.
	copyNamed bool
	// shardRule is the rule the pull's rebase runs under (keepGitOffShards),
	// nil outside pullOnce.
	shardRule *gitrepo.NoLineMerge
	// stashBefore is the autostash entries the stash held when the pull
	// began (autostashCommits): none of them is this sync's (recordStranded).
	stashBefore map[string]bool
	// stranded records that THIS run's pull left the autostash in the stash
	// rather than back in the working tree (see strandedStash). It is reset per
	// pull() because sync can pull again (pushAgain). snapshot is the
	// uncommitted changes as that pull's rebase found them (beginPull), "" for
	// none or not known: the autostash git stored is the stash entry with its
	// tree (recordStranded).
	stranded bool
	snapshot string
	// branch is the checked-out branch, as preflight found it.
	branch string
	// local is what preflight found of a standalone board whose branch tracks
	// no upstream: the sync is its commit alone, with no fetch, pull or push
	// (SyncProgress.LocalOnly). A shared board's branch with no upstream is
	// sync-no-upstream, and a standalone board's that tracks one syncs as a
	// shared board's does.
	local bool
	// head is HEAD at the end of the last turn under the board lock: what the
	// push was prepared from, and what moved compares with.
	head string
	// tip is upstream's tip at the end of that turn, and raced whether it is
	// another one than the turn before left: somebody pushed in between.
	tip   string
	raced bool
	// upstream is the commit the branch's tracking ref named when the turn's
	// pull began (pull): the one upstream every check before the rebase reads,
	// the rebase replays onto, and readyToPush counts from. The ref itself is
	// no such thing: another sync's fetch, outside the board lock, moves it in
	// the middle of a turn (t-bwgg).
	upstream string
	// tracked is whether the tracking ref answers for the ref `git push` writes
	// (gitrepo.PushTargetFetched), as of the end of that turn. If not, what the
	// remote has is unknown here, and only a push that goes through settles it.
	tracked bool
	// fetchErr is how the last fetch failed, nil when it went through
	// (fetch). fetchedOn is the branch it was made for, settled before it
	// began (lookAhead), and fetched what PushTargetFetched said of that
	// branch right after it.
	fetchErr  error
	fetchedOn string
	fetched   bool
	// own is head after the FIRST turn: its unpublished commits are what this
	// sync set out to publish. Every write made before the sync began is in
	// them, whoever's commit carries it, so a commit added later is a
	// co-writer's (see landed).
	own string
	// turned is whether a turn has begun (turn).
	turned bool
	// rebased is whether this turn's pull went through (pulled), and pulls what
	// each one that did made of HEAD: what the incoming report counts.
	rebased bool
	pulls   []pullRange
}

// pulled closes a rebase that went through, the clean one's and the merged
// one's alike. before is the stash set the pull started from. git exits 0 when
// it could not re-apply the autostash and only warns on stderr, so the probe
// is not belt-and-braces: it is the only detector.
func (s *syncRun) pulled(before map[string]bool) {
	s.p.PendingStash, s.stranded = strandedStash(s.ctx, s.r, before)
	s.p.Pulled, s.rebased = true, true
}

// readyToPush closes a turn under the board lock. Between pull and push,
// @{upstream}..HEAD is exactly what the push will publish — the one moment the
// switches can be read off the commits. A retry adds to the list: the commit a
// co-writer's push carried away is out of the range by then, and what it
// switched was still published in this sync.
func (s *syncRun) readyToPush() {
	s.head = s.r.Head(s.ctx)
	// The rebase has put HEAD on upstream's tip, so that is where they part.
	tip := s.r.MergeBase(s.ctx, "HEAD", s.upstream)
	s.raced, s.tip = tip != s.tip, tip
	// What the fetch found, as it found it: another sync's fetch empties
	// FETCH_HEAD, which PushTargetFetched reads, for as long as it runs.
	s.tracked = s.fetched && s.fetchedOn == s.branch
	for _, sw := range s.a.publishedSwitches(s.ctx, s.r, s.spec, s.upstream) {
		if i := slices.IndexFunc(s.p.Switches, func(have EpicSwitch) bool { return have.Epic == sw.Epic }); i >= 0 {
			s.p.Switches[i] = sw
			continue
		}
		s.p.Switches = append(s.p.Switches, sw)
	}
}

// moved reports whether a co-writer changed the board in this checkout since
// the push was prepared: a file a plain sync commits is dirty, or HEAD is
// another commit. A body furrow wrote is such a file, and the journal is what
// tells it from a hand edit (autocommit). It can be the only one: a note in the
// second of its task's last stamp leaves the shard as it was.
//
// It takes its turn at the board first, so that a write in progress is finished
// before it is judged. A hook that ran during that write saw its temporary file,
// or its body before the journal named it, and neither is a file a plain sync
// commits: read that early, the board would seem to have stood still. A turn
// that never came is a co-writer's doing too.
//
// The files are read before HEAD: a commit made by git itself, which takes no
// turn, has then moved HEAD if it is not in the files, and in the other order
// would show in neither. A read that fails says "not moved", which leaves the
// push's own error standing.
func (s *syncRun) moved() bool {
	unlock, err := s.a.LockBoard(s.ctx)
	if err != nil {
		return true
	}
	defer unlock()
	files, err := s.uncommitted()
	if err != nil {
		return false
	}
	return len(files) > 0 || s.r.Head(s.ctx) != s.head
}

// pushBehind reports whether the remote has a commit the push was not prepared
// on, by a fetch of its own: the tracking ref is then no ancestor of the commit
// that was pushed. It is asked of a push that failed with no ref rejected, on
// a board that stood still (pushWithRetry).
//
// What it cannot ask is a no, which leaves the push's own failure standing: a
// fetch that fails (the network that failed the push, most likely), a tracking
// ref that does not stand for what the push writes (tracked, and
// gitrepo.PushTargetFetched of this fetch), two ends with no commit in common.
//
// The turn that follows a yes fetches again (pushAgain). That fetch is kept
// for what it may find by then: the backoff lies between the two.
func (s *syncRun) pushBehind() bool {
	if !s.tracked {
		return false
	}
	// A fetch that is refused its turn is a no like any other, and says nothing.
	if err := s.fetch(func() string { return "" }); err != nil || s.fetchErr != nil || !s.fetched || s.fetchedOn != s.branch {
		return false
	}
	tip, err := s.r.UpstreamTip(s.ctx, s.branch)
	if err != nil {
		return false
	}
	base := s.r.MergeBase(s.ctx, s.head, tip)
	return base != "" && base != tip
}

// uncommitted lists the board's changed files that a plain sync commits, the
// bodies furrow wrote among them.
func (s *syncRun) uncommitted() ([]string, error) {
	changes, err := s.r.DirtyChanges(s.ctx, s.spec)
	if err != nil {
		return nil, err
	}
	written := SyncOpts{Bodies: s.written(readBodyJournal(s.a.Dir), changes)}
	files, _, _, _ := partitionSync(s.spec, changes, written)
	return files, nil
}

// sendsNothing reports whether nothing of this checkout reaches another clone
// by this sync: it only pulls, or there is no file for it to commit and no
// commit that upstream lacks. A question that fails is a no.
func (s *syncRun) sendsNothing() bool {
	if s.pullOnly {
		return true
	}
	if files, err := s.uncommitted(); err != nil || len(files) > 0 {
		return false
	}
	ahead, _, tracked, err := s.r.AheadBehind(s.ctx)
	return err == nil && tracked && ahead == 0
}

// landed reports whether the remote has every commit this sync set out to
// publish, by the tracking ref as it stands: fresh after a fetch, and moved by
// every push from this checkout, the only place that has those commits. What
// co-writers committed since does not count: like a write that lands after a
// push went through, it is published by its own writer's sync.
//
// A tracking ref that does not stand for the push's target (tracked) proves
// nothing, so the answer is then no. It was once asked regardless, and a refused
// push with nothing ahead of upstream read as pushed.
//
// The commits are matched by what a rebase keeps of them, never by sha: a
// co-writer's sync may have rebased them (gitrepo.CommitNames). One that is not
// among the unpushed must also be found on the remote, because a rebase can
// change that name too: on absence alone, such a commit was reported as pushed
// while only this checkout had it. A commit found in neither is pushed again,
// which costs a push and settles it.
//
// The branch is asked for by name, since this also runs outside the board lock:
// while a co-writer's sync rebases, HEAD is upstream's tip with our commits not
// yet replayed, and would read as "all landed"; the branch moves only at the
// end. The name is the full ref, as a tag called like the branch outranks it.
func (s *syncRun) landed() (bool, error) {
	if !s.tracked {
		return false, nil
	}
	upstream := s.branch + "@{u}"
	left, err := s.r.CommitNames(s.ctx, upstream, "refs/heads/"+s.branch)
	if err != nil || len(left) == 0 {
		return err == nil, err
	}
	own, err := s.r.CommitNames(s.ctx, upstream, s.own)
	if err != nil {
		return false, err
	}
	there, err := s.r.CommitNames(s.ctx, s.own, upstream)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(own, func(c string) bool { return slices.Contains(left, c) || !slices.Contains(there, c) }), nil
}

// nothingToPush reports, once the pull has rebased, that `git push` would find
// the remote up to date. Running it all the same is not free: it enters the push
// race, it runs the pre-push hook, which can refuse a board this sync did not
// touch, and a clone that may not push (a read-only deploy key) fails on it.
//
// Commits another writer left unpushed count as something to send, as they
// always did: s.own holds them too. A question that fails is a no, and the push
// then answers for itself.
func (s *syncRun) nothingToPush() bool {
	landed, err := s.landed()
	return err == nil && landed
}

// pushAgain is one more turn at the board after a refused push: the same
// fetch, then the same pre-flight, commit and rebase under the same lock, as
// the first. It ends in the question landed answers, now with a fetch behind
// it.
//
// The commit takes what co-writers wrote during the push, by the rules of a
// plain sync, and not by this sync's options: -m describes the caller's
// change, and a body named with --include-body went with the first commit, so
// an edit to it since then is one the caller has not seen.
func (s *syncRun) pushAgain() (landed bool, err error) {
	intact := func() string {
		return "this sync could not try its refused push again; the commits it set out " +
			"to push are intact in this checkout — re-run `furrow sync` to send them"
	}
	if err := s.fetch(intact); err != nil {
		return false, err
	}
	unlock, err := s.a.lockBoard(s.ctx, intact)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := s.turn(SyncOpts{}, intact); err != nil {
		return false, err
	}
	return s.landed()
}

// fetch is the pull's first half, run before the board lock is taken: `git
// fetch` changes the tracking refs and FETCH_HEAD, and never HEAD, the index or
// the working tree (gitrepo.Fetch), so a writer in this checkout need not wait
// for the network. A write that lands meanwhile goes into the turn's commit.
//
// The branch it fetches for is settled first (lookAhead), and with it what the
// pre-flight refuses whatever a fetch brings: that sync ends here, before the
// network is asked. The remote is the branch's, by name, since HEAD need not be
// on the branch while the fetch runs.
//
// The fetches of one checkout still take turns, on a lock of their own
// (lockFetch): a fetch empties FETCH_HEAD as it starts and fills it as it ends
// (measured on git 2.54), so PushTargetFetched is asked here, before the next
// one starts. A fetch that fails is told after the pre-flight (turn), whose
// refusals say more about a checkout that cannot pull. busy is the clause of a
// board-busy for a wait that runs out.
//
// A fetch still running at FetchLimit is stopped, and a wait for it or for its
// lock that lasts is said on stderr as it goes on (waitNote).
func (s *syncRun) fetch(busy func() string) error {
	s.fetchedOn, s.fetched, s.fetchErr, s.local = "", false, nil, false
	branch, remote, err := s.lookAhead(busy)
	if err != nil {
		return err
	}
	if s.local {
		// No upstream to fetch from: the turn is the commit alone. The branch
		// is the one the turn's pre-flight is to find (branchChanged).
		s.fetchedOn = branch
		return nil
	}
	unlock, err := s.a.lockFetch(s.ctx, busy)
	if err != nil {
		return err
	}
	defer unlock()
	from := ""
	if remote != "" {
		from = " from " + remote
	}
	waited := s.a.waitNote(fmt.Sprintf("git fetch%s; it is stopped at %s", from, core.SpokenDuration(FetchLimit)))
	s.fetchErr = retryTransient(func() error { return s.r.Fetch(s.ctx, remote, FetchLimit) }, s.sleep, defaultConcurrentWait, s.r.Toplevel())
	waited()
	if errors.Is(s.fetchErr, gitrepo.ErrStopped) {
		// A slow fetch starts over on each re-run and is stopped again.
		s.fetchErr = afterStop(s.fetchErr, "Nothing is lost: re-run "+s.again()+". A fetch that is only slow is stopped "+
			"again: run `"+strings.TrimSpace("git -C "+core.ShellQuote(s.r.Toplevel())+" fetch "+remote)+"`, with no limit, first")
	}
	if s.fetchErr == nil {
		s.fetchedOn, s.fetched = branch, remote != "" && s.r.PushTargetFetched(s.ctx, branch)
	}
	return nil
}

// lookAhead settles, before the fetch, the branch the fetch is for and the
// remote that branch pulls from ("" when it names none). A sync
// the pre-flight refuses whatever a fetch brings is refused here, by that
// pre-flight: a detached HEAD, a branch that names no upstream, unmerged paths,
// a lost meta.json, an operation of the operator's. They used to cost a fetch
// first.
//
// It first reads without the board lock (glance), and what it reads there is a
// hint: HEAD is on no branch for a moment while another sync in this checkout
// rebases, and a file is gone while git rewrites it. So a hint that the
// pre-flight would refuse, or one that names no branch, is put to the
// pre-flight itself, under the lock, where no other sync is in its turn; a
// checkout that passes goes on to fetch, for the branch that found.
func (s *syncRun) lookAhead(busy func() string) (branch, remote string, err error) {
	if branch, remote, ok := s.glance(); ok {
		return branch, remote, nil
	}
	unlock, err := s.a.lockBoard(s.ctx, busy)
	if err != nil {
		return "", "", err
	}
	defer unlock()
	if err := s.preflight(true); err != nil {
		return "", "", err
	}
	remote, _ = s.r.UpstreamConfig(s.ctx, s.branch)
	return s.branch, remote, nil
}

// glance reads, without a lock, the branch this checkout is on and its
// remote. ok is false when it is on none, or when something there is for the
// pre-flight to judge (lookAhead).
//
// A rebase in progress is no such thing: most often it is another sync's,
// over within the second, and the turn waits for it while this sync fetches.
// The branch is then the one that rebase puts HEAD back on.
//
// A board refuseUnreadable refuses is not looked for: that loads every shard,
// so it is left to the turn, after the fetch.
func (s *syncRun) glance() (branch, remote string, ok bool) {
	ctx, r := s.ctx, s.r
	op, busy := r.MidOperation(ctx)
	if busy && op != "rebase" {
		return "", "", false
	}
	branch, detached, err := r.Branch(ctx)
	if err != nil {
		return "", "", false
	}
	if detached {
		if branch = r.RebasingBranch(ctx); branch == "" {
			return "", "", false
		}
	}
	remote, tracks := r.UpstreamConfig(ctx, branch)
	if busy || detached {
		return branch, remote, true
	}
	if !tracks || r.HasUnmerged(ctx) || s.metaGone() {
		return "", "", false
	}
	return branch, remote, true
}

// metaGone is glance's look for what refuseLostMeta refuses: a board, or an
// archive, with no meta.json on disk.
func (s *syncRun) metaGone() bool {
	archive := filepath.Join(s.a.Dir, "archive")
	return !exists(filepath.Join(s.a.Dir, "meta.json")) || exists(archive) && !exists(filepath.Join(archive, "meta.json"))
}

// turn is one turn at the board, taken under its lock: the pre-flight, the
// commit (none for a pull-only sync), the pull, and for a sync that pushes,
// readyToPush. Sync takes the first, and pushAgain each one after a refused
// push; both have fetched before it. busy is what their lock's board-busy
// says.
//
// What the pull made of HEAD is noted for the incoming report, from after the
// commit: what this checkout wrote is on both sides of it, whoever committed it.
//
// Nothing here asks the network: a writer in this checkout waits for as long
// as the turn takes. A turn once fetched again when it found its fetch made for
// another branch than the pre-flight's, which a fetch that ended during another
// sync's rebase always seemed to be (t-bwgg; a `note` waited 7.3 seconds). The
// fetch now knows its branch before it starts (lookAhead), so the two differ
// only when the checkout changed branch in between, and that sync stops before
// it commits (branchChanged).
func (s *syncRun) turn(opts SyncOpts, busy func() string) error {
	if err := s.preflight(false); err != nil {
		return err
	}
	if s.fetchErr == nil && s.fetchedOn != s.branch {
		return branchChanged(s.r.Toplevel(), s.fetchedOn, s.branch, busy())
	}
	s.turned = true
	if !s.pullOnly {
		if err := s.autocommit(opts); err != nil {
			return err
		}
	}
	if s.local {
		return nil // nothing to pull from (syncRun.local)
	}
	// After the commit, as when the fetch was part of the pull: a checkout
	// that cannot reach its remote has still committed what it wrote.
	if s.fetchErr != nil {
		return s.fetchErr
	}
	base := s.r.Head(s.ctx)
	err := s.pull()
	if s.rebased {
		s.pulls = append(s.pulls, pullRange{base, s.r.Head(s.ctx)})
	}
	if err != nil {
		return err
	}
	if !s.pullOnly {
		s.readyToPush()
	}
	return nil
}

// branchChanged is sync-busy for a checkout that was on one branch when the
// sync fetched and is on another at its turn: what was fetched says nothing
// of this branch, and its remote may be another one. outcome is what the sync
// leaves behind.
func branchChanged(top, fetched, now, outcome string) *core.Error {
	return &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindSyncBusy,
		Retryable: true,
		Msg: fmt.Sprintf("%s was on branch %s when this sync fetched and is on %s now: something switched the branch "+
			"while the sync ran, so %s", top, fetched, now, outcome),
	}
}

// rebaseBusy is sync-busy for a rebase or `git am` this sync did not start:
// preflight's, when one outlasts the backoff (RebaseInProgress sees both, as
// am keeps its state in rebase-apply), and pullOnce's, for one begun after the
// pre-flight (its probe before RebaseUpstream, git refusing to start, or one
// midway afterwards that is not this sync's). One
// constructor, so the two cannot drift; the wording must stay true at both —
// neither has touched it. again is syncRun.again.
func rebaseBusy(top, again string) *core.Error {
	return &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindSyncBusy,
		Retryable: true,
		Msg: fmt.Sprintf("a git rebase or git am that this sync did not start is in progress in %s, and sync left "+
			"it untouched — this is usually a concurrent writer that clears within a second, so re-running "+
			"%s typically succeeds. If it persists it may be stuck: check "+
			"`git -C %s status` and finish or abort it, then re-run", top, again, core.ShellQuote(top)),
	}
}

// preflight refuses the repository states a sync cannot or must not run in,
// BEFORE anything is committed: an operation in progress (a concurrent
// writer's rebase is waited out first), unmerged paths, a detached HEAD, a
// branch with no upstream. Each is its own kind with the way out in the
// message; a commit made first and failed in the pull used to leave
// committed=true and git's own words.
//
// The caller holds the board lock. beforeFetch is lookAhead's call, ahead of
// the fetch: a branch that names an upstream whose tracking ref is not there
// yet passes it, since the fetch may bring the ref, and is judged at the turn.
func (s *syncRun) preflight(beforeFetch bool) error {
	ctx, r := s.ctx, s.r
	// A rebase in progress is usually a concurrent writer (the board's bot / a
	// second operator) momentarily holding `pull --rebase`; wait it out with a
	// bounded backoff so agents don't fail spuriously in that sub-second window.
	op, cleared, err := s.waitOutRebase()
	if err != nil {
		return err
	}
	if !cleared {
		if op == "rebase" {
			// The rebase a sync of this checkout began, and was killed in: no
			// re-run ends that one.
			if s.a.leftByPull(ctx, r) {
				outcome := "nothing was committed, pulled or pushed"
				if s.turned {
					outcome = "this sync stopped before its push, and what it committed is intact in this checkout"
				}
				return leftRebasing(r.Toplevel(), "an earlier furrow sync", outcome+" — re-run "+s.again())
			}
			// Still rebasing after the budget: transient in the common case, so
			// classify as retryable (exit 3, not the do-not-retry exit 2) and say
			// how to recover if it's actually a stuck rebase.
			return rebaseBusy(r.Toplevel(), s.again())
		}
		// Any other in-progress op (a merge/cherry-pick/revert/bisect the
		// operator started) is theirs to resolve — name the exact way out, so
		// the error is a recipe rather than a shrug.
		return &core.Error{
			Code: core.CodeValidation,
			Kind: core.KindSyncOpInProgress,
			Msg:  fmt.Sprintf("a git %s is in progress in %s — %s, then re-run %s", op, r.Toplevel(), opRemedy(op), s.again()),
		}
	}
	// A pull this checkout began and git ended half-way is undone before the
	// commit: Sync's lock did it already unless a rebase was still there, which
	// the wait above has seen end or has cleared.
	if err := s.a.settlePull(ctx, func() string { return "nothing was committed, pulled or pushed — re-run " + s.again() }); err != nil {
		return err
	}
	s.stashAgain()
	// Unmerged paths with NO operation in progress is the aftermath of a stash git
	// could not re-apply: it merges what it can, leaves conflict markers in the
	// files and unmerged entries in the index, and walks away. Every later git that
	// touches the index then fails — but with git's own opaque wording ("notes.md:
	// unmerged (…)"), which names neither the stash nor the fix. Sync must not be
	// the tool that relays that: say what state this is, name the stash still
	// holding the other half, and refuse (exit 2 — the fix is an edit, not a re-run).
	if unmerged := r.ConflictedPaths(ctx); len(unmerged) > 0 {
		s.p.PendingStash = autostashEntries(ctx, r)
		// The stash is the repository's, so which entry the conflict came from
		// is not known here, and any other may hold what is nowhere else.
		entry, copied := "", ""
		if len(s.p.PendingStash) > 0 {
			entry = "<entry>"
			copied = fmt.Sprintf(" This is what a stash git could not re-apply leaves behind. The stash holds %s: the entry this "+
				"conflict came from is a copy, to drop once it is resolved (`git -C %s stash drop <entry>`) and not to pop, and no "+
				"other entry is.", stashSummary(s.p.PendingStash), core.ShellQuote(r.Toplevel()))
		}
		msg := fmt.Sprintf("the working tree has unmerged paths (%s) — git will not rebase over them, so sync cannot run. "+
			"%s%s Then re-run %s", strings.Join(unmerged, ", "), unmergedSteps(ctx, r, unmerged, entry), copied, s.again())
		return &core.Error{
			Code:    core.CodeValidation,
			Kind:    core.KindSyncUnmerged,
			Msg:     msg,
			Details: map[string]any{"paths": unmerged, "pending_stash": s.p.PendingStash},
		}
	}

	if err := s.refuseLostMeta(); err != nil {
		return err
	}
	if err := s.refuseUnreadable(); err != nil {
		return err
	}

	// The branch pre-flights run BEFORE the auto-commit, like the operation
	// pre-flights above: a commit made on a detached HEAD is orphaned the moment
	// a branch is checked out (the board's writes vanish with it), and a commit
	// on a branch with no upstream has nowhere to go — both used to commit
	// first and fail in the pull, with committed=true and git's own words.
	branch, detached, err := r.Branch(ctx)
	if err != nil {
		return err
	}
	if detached {
		return &core.Error{
			Code: core.CodeValidation,
			Kind: core.KindSyncDetachedHead,
			Msg: fmt.Sprintf("HEAD is detached in %s — a sync commit made here would be left behind the moment a branch "+
				"is checked out. Check out the board's branch (`git -C %s switch <branch>`), then re-run %s", r.Toplevel(), core.ShellQuote(r.Toplevel()), s.again()),
		}
	}
	s.branch = branch
	s.local = false
	tracked, err := r.HasUpstream(ctx)
	if !tracked && beforeFetch {
		// Its error too: rev-parse fails where the remote has other refs.
		_, tracked = r.UpstreamConfig(ctx, branch)
	}
	if err != nil && !tracked {
		return err
	}
	if !tracked && s.a.Cfg.Mode == config.ModeStandalone {
		// A standalone board has no remote to pull from or push to, and its
		// sync is the commit alone (syncRun.local) — on a branch with no
		// commit too, where that commit is the first.
		s.local = true
		return nil
	}
	if !tracked {
		// A branch with no commits has no upstream either, and `git push -u`
		// alone is not its way out: git refuses to push a branch that has no
		// commit. `git init`, `furrow init`, `furrow add`, `furrow sync` is the
		// README's own first minute, and it used to end in git's "no such
		// branch" as git-failed exit 3 (t-g0s9).
		_, hasCommit, err := r.LastCommit(ctx)
		if err != nil {
			return err
		}
		// The push names a remote, and a repository `git init` made has none:
		// the advice then starts one step earlier, and "origin" is the name
		// that step gives it. A listing that fails keeps the plain advice.
		remote, addRemote := "origin", ""
		if remotes, rerr := r.Remotes(ctx); rerr == nil {
			switch {
			case len(remotes) == 0:
				addRemote = fmt.Sprintf("give this repository a remote, which it does not have (`git -C %s remote add origin <url>`), then ", core.ShellQuote(r.Toplevel()))
			case !slices.Contains(remotes, remote):
				remote = remotes[0]
			}
		}
		if !hasCommit {
			return &core.Error{
				Code: core.CodeValidation,
				Kind: core.KindSyncNoUpstream,
				Msg: fmt.Sprintf("branch %s in %s has no commits yet — nothing to pull from or push to, so nothing was committed. "+
					"To share this board, %smake the first commit and track a remote branch (`git -C %s commit --allow-empty -m 'first commit'`, "+
					"then `git -C %s push -u %s %s`), then re-run %s. %s", branch, r.Toplevel(), addRemote, core.ShellQuote(r.Toplevel()),
					core.ShellQuote(r.Toplevel()), core.ShellQuote(remote), core.ShellQuote(branch), s.again(), keepStandalone),
			}
		}
		return &core.Error{
			Code: core.CodeValidation,
			Kind: core.KindSyncNoUpstream,
			Msg: fmt.Sprintf("branch %s in %s tracks no upstream — nothing to pull from or push to, so nothing was committed. "+
				"To share this board, %strack a remote branch (`git -C %s push -u %s %s`), then re-run %s. %s", branch,
				r.Toplevel(), addRemote, core.ShellQuote(r.Toplevel()), core.ShellQuote(remote), core.ShellQuote(branch), s.again(), keepStandalone),
		}
	}
	return nil
}

// keepStandalone is sync-no-upstream's other way on, for a board that is to
// stay on one machine: the mode whose sync is the commit alone.
const keepStandalone = "To keep it on this machine alone, `furrow config set mode standalone` makes sync commit it here, with no remote"

// refuseLostMeta refuses a sync while the board's meta.json, or its
// archive's, is deleted in the working tree. The commit took the removal like
// any machine-written file's and the push published it, and then no clone that
// pulled could read the board (t-mh2d). Refused before anything is committed,
// with the kind every command has for a board without it (core's
// undeclaredLayout), and the command that restores it.
func (s *syncRun) refuseLostMeta() error {
	spec := s.r.DirSpec()
	for _, rel := range []string{"meta.json", "archive/meta.json"} {
		path := pathpkg.Join(filepath.ToSlash(spec), rel)
		changes, err := s.r.DirtyChanges(s.ctx, path)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(changes, func(ch gitrepo.Change) bool { return ch.Path == path && ch.Deleted }) {
			continue
		}
		top := s.r.Toplevel()
		return &core.Error{Code: core.CodeValidation, Kind: core.KindMetaMissing, Subject: "meta",
			Msg: fmt.Sprintf("%s is missing in %s, and a sync would publish its removal, after which no clone "+
				"could read the board, so nothing was committed, pulled or pushed — restore it from git (`git -C %s restore "+
				"--source=HEAD --staged --worktree -- %s`), then re-run %s",
				path, top, core.ShellQuote(top), shellWords([]string{path}), s.again())}
	}
	return nil
}

// refuseUnreadable refuses a sync of a board that this binary's reads refuse:
// a meta.json that does not parse, declares no version or a newer one than
// this binary, or a task or epic shard that does not decode — of the board or
// of its archive. The commit took such a file like any other and the push
// published it, and then every clone that pulled was refused the same way
// (t-p6p3). config.toml was refused already: every command reads it as it
// opens the board. A refused sync has the kind and the exit of the read it
// answers for, and has committed nothing in this turn.
//
// A store behind this binary passes: sync is how another machine's upgrade
// arrives (upgradeArrived), and its shards are the upgrade's to read. The one
// exception is a store its own upgrade left half-way (refuseHalfUpgraded).
//
// A sync that sends nothing (sendsNothing) passes too: the damage came from
// upstream, and sync is how the repair another clone pushes arrives. Refused,
// that checkout was told to restore from git a file whose last commit is the
// damaged one. One that also has something to send is refused, and told of
// --pull-only.
func (s *syncRun) refuseUnreadable() error {
	for _, st := range s.a.boardStores() {
		err := st.loadRefusal()
		if err == nil {
			continue
		}
		outcome := "nothing was committed, pulled or pushed"
		if s.turned {
			outcome = "this sync stopped before its push, and what it committed is intact in this checkout"
		}
		if behind(err) {
			if err := s.refuseHalfUpgraded(st, err, outcome); err != nil {
				return err
			}
			continue
		}
		if s.sendsNothing() {
			return nil
		}
		outcome += ". If the damage came from upstream, `furrow sync --pull-only` brings the repair once another clone has pushed it"
		const why = ". Sync refuses a board that its reads refuse, so that no commit or push of it reaches another clone: "
		if ce := core.AsError(err); ce != nil {
			c := *ce
			c.Msg += why + outcome
			return &c
		}
		return core.Internalf("", "%v%s%s", err, why, outcome)
	}
	return nil
}

// refuseHalfUpgraded refuses to send what a `furrow upgrade --yes` that stopped
// part-way left: the shards it had converted, beside a meta.json that still
// declares the older layout, which upgrade raises last. The commit took them
// like any other write, and the push published a board the older furrow reads
// at its word: its `epic ls` answered that there were no epics (t-2jx4).
// behindErr is the store's own refusal of a read, whose kind and versions this
// one has.
//
// Only what this sync sends is looked at, in the working tree, which is what
// the commit is made of. So a flag day another machine finished is still
// pulled, a mix that upstream already has is no reason to refuse its repair,
// and an older-shaped commit still goes onto an upgraded upstream.
func (s *syncRun) refuseHalfUpgraded(st storeVersion, behindErr error, outcome string) error {
	ce := core.AsError(behindErr)
	if s.pullOnly || ce.Kind != core.KindSchemaUpgradeRequired {
		return nil
	}
	paths, err := s.uncommitted()
	if err != nil {
		return err
	}
	if base := s.r.MergeBase(s.ctx, "HEAD", "@{u}"); base != "" {
		for _, ch := range s.r.ChangedFiles(s.ctx, base, "HEAD", s.spec) {
			paths = append(paths, ch.Path)
		}
	}
	slices.Sort(paths)
	var converted []string
	for _, path := range slices.Compact(paths) {
		kind, ok := shardKindOf(s.spec, path)
		if rel, _ := underSpec(s.spec, path); !ok || strings.HasPrefix(rel, "archive/") != st.Archive {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.r.Toplevel(), filepath.FromSlash(path)))
		if err == nil && inV14Shape(kind, data) {
			converted = append(converted, path)
		}
	}
	if len(converted) == 0 {
		return nil
	}
	meta := "meta.json"
	if st.Archive {
		meta = "archive/meta.json"
	}
	c := *ce
	c.Msg = fmt.Sprintf("a `furrow upgrade` of this board stopped part-way: %s still declares schema v%d, and this sync would "+
		"send %s it had already converted (%s), which a furrow of the older schema misreads, so %s. Run `furrow upgrade "+
		"--yes` to convert the rest, then re-run `furrow sync`", specJoin(s.spec, meta), st.Version,
		plural(len(converted), "a shard", "%d shards"), nameSome(converted), outcome)
	return &c
}

// behind reports a refusal of a store on an older layout than this binary's:
// one `furrow upgrade` raises (schema-upgrade-required) or an older furrow
// first (schema-too-old).
func behind(err error) bool {
	ce := core.AsError(err)
	return ce != nil && (ce.Kind == core.KindSchemaUpgradeRequired || ce.Kind == core.KindSchemaTooOld)
}

// autocommit is the local half of a sync: partition the dirty paths under the
// board (partitionSync), refuse a --include-body id that names no task or epic or a body
// carrying conflict markers, commit what rides, and rewrite the
// touched-bodies journal to what is still pending. Sets Committed,
// CommittedBodies, PendingBodies and ForeignFiles; a refusal here has changed
// nothing at all. A push retry runs it again (pushAgain): what was committed
// adds up, and what was left is as the last run saw it.
func (s *syncRun) autocommit(opts SyncOpts) error {
	a, ctx, r, p := s.a, s.ctx, s.r, s.p
	changes, err := r.DirtyChanges(ctx, s.spec)
	if err != nil {
		return err
	}
	a.clearStaging(r.Toplevel(), s.spec, changes)
	// A --include-body id that names no task or epic is refused before anything is
	// committed (it was silently ignored: the operator read "pushed" and the
	// body they meant stayed pending). The candidates are the modified bodies,
	// the ones the operator could have meant.
	if len(opts.Bodies) > 0 {
		if opts.Bodies, err = a.guardBodyIDs(s.spec, changes, opts.Bodies); err != nil {
			return err
		}
	}
	// The touched-bodies journal is the cross-process half of bodiesTouched:
	// the bodies furrow ITSELF wrote (note / edit --body / done --note /
	// apply) in an earlier process of this checkout. Those whose text nothing
	// has committed yet (written) ride as if named with
	// --include-body — furrow's own writes are machine-mediated prose, not a co-located
	// operator's WIP — and the journal is rewritten below to only what is
	// still dirty and uncommitted, so a stale id never lingers.
	journal := readBodyJournal(a.Dir)
	if len(changes) == 0 {
		// A clean tree: every journaled body is already published.
		p.PendingBodies, p.ForeignFiles = nil, nil
		a.settleBodyJournal(journal, nil, nil)
		return nil
	}
	written := s.written(journal, changes)
	if len(written) > 0 {
		opts.Bodies = append(append([]string(nil), opts.Bodies...), written...)
	}
	commitPaths, committedBodies, pendingBodies, foreign := partitionSync(s.spec, changes, opts)
	p.PendingBodies = pendingBodies // reported even when there is nothing else to commit
	p.ForeignFiles = foreign
	if len(commitPaths) > 0 {
		// Never publish a half-merged body (see guardBodyMarkers). This runs
		// BEFORE the commit, so a refused sync has changed nothing at all.
		if marked, err := a.guardBodyMarkers(committedBodies); err != nil {
			// The refused bodies are left exactly where a pending body is
			// left — uncommitted — so they are reported as pending too.
			p.PendingBodies = appendUnique(p.PendingBodies, marked...)
			slices.Sort(p.PendingBodies)
			return err
		}
		message := opts.Message
		if message == "" {
			message = DefaultSyncMessage
		}
		// The attribution trailer rides EVERY sync commit, -m included:
		// self-identification is only worth anything when the writer that
		// nobody remembers launching also stamps it (see syncTrailer).
		message += "\n\n" + syncTrailer(ctx, a.As, r.Toplevel())
		commit := func() error { return r.Commit(ctx, message, commitPaths...) }
		switch err := retryTransient(commit, s.sleep, defaultConcurrentWait, r.Toplevel()); {
		case errors.Is(err, gitrepo.ErrNothingToCommit):
			// A co-writer in this checkout committed these paths between
			// the status read and the commit: published, not by us.
		case err != nil:
			return err
		default:
			p.Committed = true
			p.CommittedBodies = appendUnique(p.CommittedBodies, committedBodies...)
		}
		// Consume what this sync just committed (autocommit's twin), so a
		// later JournalTouchedBodies in the same process journals only
		// what is still unpublished.
		for _, id := range committedBodies {
			delete(a.bodiesTouched, id)
		}
	}
	// Keep only what is STILL pending (dirty and uncommitted): a journaled id
	// that was just committed — or was already clean — leaves the journal.
	a.settleBodyJournal(journal, written, pendingBodies)
	return nil
}

// noteIgnoredBoard says that the sync committed nothing because git ignores
// the board, on any board in such a place and in either mode. The README's
// standalone recipe without its `git init` is the usual one: the board is in a
// directory that the code repository around it ignores, so git status names no
// file of it, and the sync read as one that had nothing to commit, on the board
// whose commits are its only backup (t-rxzd). The result stays what it was,
// `complete` true and exit 0: it says that this sync left nothing behind, and
// there was nothing it could have taken.
//
// meta.json answers for the board: every board has one, and while git ignores
// it no commit holds a board that a furrow could open. A file or two that a
// rule names (a user's own excludes) are not told of here. A failure to tell
// says nothing.
func (s *syncRun) noteIgnoredBoard() {
	if s.p.Committed {
		return
	}
	ignored, err := s.r.Ignored(s.ctx, specJoin(s.spec, "meta.json"))
	if err != nil || len(ignored) == 0 {
		return
	}
	s.a.note("nothing of this board was committed: the git repository around it, %s, ignores it, so no commit backs it up. Run `git init` "+
		"in the board's own directory (`git -C %s init`), or take the board out of the rules that ignore it, then re-run %s",
		s.r.Toplevel(), core.ShellQuote(s.a.Dir), s.again())
}

// unpublished counts what a pull-only sync leaves in this checkout that a
// plain sync would publish (see Unpublished), nil when there is nothing. The
// files are split as the auto-commit splits them, by partitionSync with the
// bodies the journal says furrow wrote (written), so the count cannot drift
// from what a plain sync would then take or hold back.
func (s *syncRun) unpublished() (*Unpublished, error) {
	// A board with no upstream (syncRun.local) has no commit to send, and a
	// plain sync's whole work there is the commit of the files.
	ahead := 0
	if !s.local {
		var err error
		if ahead, _, _, err = s.r.AheadBehind(s.ctx); err != nil {
			return nil, err
		}
	}
	changes, err := s.r.DirtyChanges(s.ctx, s.spec)
	if err != nil {
		return nil, err
	}
	written := s.written(readBodyJournal(s.a.Dir), changes)
	commitPaths, _, pendingBodies, _ := partitionSync(s.spec, changes, SyncOpts{Bodies: written})
	files := len(commitPaths) + len(pendingBodies)
	if ahead == 0 && files == 0 {
		return nil, nil
	}
	return &Unpublished{Commits: ahead, Files: files, PendingBodies: pendingBodies}, nil
}

// pull rides out a concurrent writer's fetch/ref-lock race (transient in a
// shared checkout), reclassifying a persistent one as retryable sync-busy. A
// pull that rebased cleanly but stranded the autostash stops the sync here:
// pushing on would leave the operator's edits in a stash they were never told
// about, and the working tree may hold the failed apply's conflict markers —
// running more git in it is how the markers get committed.
func (s *syncRun) pull() error {
	s.stranded, s.snapshot, s.rebased, s.copyNamed = false, "", false, false
	// Once for the turn, tries included: see the field.
	upstream, err := s.r.UpstreamTip(s.ctx, s.branch)
	if err != nil {
		return err
	}
	s.upstream = upstream
	if err := s.refuseNewerUpstream(); err != nil {
		return err
	}
	if err := s.refuseEpicClosesAcrossUpgrade(); err != nil {
		return err
	}
	err = retryTransient(s.pullOnce, s.sleep, defaultConcurrentWait, s.r.Toplevel())
	if s.stranded {
		s.recordStranded()
	}
	if err != nil {
		return err
	}
	if s.stranded {
		msg := fmt.Sprintf("the pull rebased cleanly, but git could NOT put your stashed working-tree "+
			"changes back — they are in the stash, NOT in your working tree: %s. Recover them with "+
			"`git -C %s stash pop %s` (resolve any conflict it reports, then re-run %s)",
			stashSummary(s.p.PendingStash), core.ShellQuote(s.r.Toplevel()), s.strandedRef(), s.again())
		if inTree := s.strandedInTree(); inTree != "" {
			msg = "the pull rebased cleanly, but " + inTree + ", then re-run " + s.again()
		}
		return &core.Error{
			Code:    core.CodeInternal,
			Kind:    core.KindSyncStashStranded,
			Msg:     msg + ". The board's own commit is safe; nothing was pushed",
			Details: map[string]any{"pending_stash": s.p.PendingStash},
		}
	}
	return nil
}

// refuseNewerUpstream stops the pull before its rebase when upstream declares a
// newer layout than this binary knows: the flag day has reached the remote, and
// this machine's furrow is the old one. The pre-flight cannot see it, since the
// checkout is still on the old layout. The rebase put the new meta.json under
// this checkout's old-shaped commits and the push sent them, and every read
// here was then schema-too-new (t-p6p3's review). Stopped before the rebase,
// the checkout is as it was: its reads go on, and its commits wait for the
// newer furrow. A --pull-only sync is stopped too, as it would only bring what
// makes the board unreadable here.
//
// It reads the turn's upstream, so the turn after a refused push is asked
// again. A checkout that already declares such a layout has nothing left to
// lose, and is refuseUnreadable's: what can still arrive there is the revert.
func (s *syncRun) refuseNewerUpstream() error {
	for _, rel := range []string{"meta.json", "archive/meta.json"} {
		path := specJoin(s.spec, rel)
		ce := s.newerLayout(s.upstream, path)
		if ce == nil || s.newerLayout("HEAD", path) != nil {
			continue
		}
		c := *ce
		what, _, _ := strings.Cut(ce.Msg, " — ")
		// A pull-only sync sends nothing, so neither of its steps may say it does.
		then, convert := "sends what is here", "`furrow upgrade --yes` and one more `furrow sync` convert it"
		if s.pullOnly {
			then, convert = "brings upstream's board in", "`furrow upgrade --yes` converts it"
		}
		c.Msg = fmt.Sprintf("upstream's %s is ahead of this furrow (%s), so sync stopped before its rebase: nothing was pushed, "+
			"%s, and the board here still reads as it did. Update furrow, then re-run %s, which %s. "+
			"If `furrow lint` then calls a shard shard-outdated, %s",
			path, what, s.intactBeforeRebase(), s.again(), then, convert)
		return &c
	}
	return nil
}

// refuseEpicClosesAcrossUpgrade stops the pull before its rebase when upstream
// has been upgraded and this checkout holds an epic closed or reopened in the
// older schema, not yet pushed. There `closed` is what says it; in this one
// the epic's `lane` is, which the upgrade wrote upstream. The two are
// different lines of the shard, so git merges them with no conflict, and the
// epic came out as upstream has it: open with a `closed` stamp, or in a closed
// lane with none, which not even lint reports (t-zdqh). Upgraded first, this
// checkout has a lane of its own to set against upstream's. Every other epic
// key the upgrade takes away conflicts by itself, and that stop says the same
// (resolveRebaseStop).
func (s *syncRun) refuseEpicClosesAcrossUpgrade() error {
	if !s.upgradeArrived() {
		return nil
	}
	fork, local := s.sides()
	if fork == "" {
		return nil
	}
	closed := func(rev, path string) (is, ok bool) {
		e, err := core.UnmarshalEpic(s.r.FileAt(s.ctx, rev, path))
		return err == nil && e.Closed != nil, err == nil
	}
	var paths, ids []string
	for _, ch := range s.r.ChangedBlobs(s.ctx, fork, local, specJoin(s.spec, "epics/")) {
		if ch.Status != 'M' {
			continue
		}
		was, wasRead := closed(fork, ch.Path)
		is, isRead := closed(local, ch.Path)
		if wasRead && isRead && was != is {
			paths, ids = append(paths, ch.Path), append(ids, ownerOf(s.spec, ch.Path))
		}
	}
	if len(paths) == 0 {
		return nil
	}
	slices.Sort(paths)
	slices.Sort(ids)
	s.p.Conflict = true
	return &core.Error{Code: core.CodeInternal, Kind: core.KindSyncConflict, Details: map[string]any{"paths": paths},
		Msg: fmt.Sprintf("this checkout closed or reopened %s and has not pushed that, and the rebase would lose it, so sync "+
			"stopped before it; no rebase is in progress and nothing is stashed, and %s. %s",
			strings.Join(ids, ", "), s.intactBeforeRebase(), s.upgradeHere())}
}

// upgradeHere is the way on from a stop of a pull that another machine's
// `furrow upgrade` came with (upgradeArrived).
func (s *syncRun) upgradeHere() string {
	return "Upstream's board has been upgraded to this furrow's schema and this checkout's has not, so no furrow " +
		"command can write here yet: run `furrow upgrade --yes` on this checkout, then " + s.again() + " again. " +
		"That sync merges the shards that differ in other fields, and stops with its own steps if both sides " +
		"still set one field differently"
}

// newerLayout is the refusal of the meta.json at path in the commit rev when it
// declares a newer layout than this binary's; nil for any other, one that is
// not there or does not parse included.
func (s *syncRun) newerLayout(rev, path string) *core.Error {
	meta, err := core.UnmarshalMeta(s.r.FileAt(s.ctx, rev, path))
	if err != nil {
		return nil
	}
	return core.AsError(meta.TooNew())
}

// pullOnce is the second half of a pull --rebase, after the fetch
// (syncRun.fetch): the series-fork check (refuseSeriesFork: sync-conflict
// before anything is rebased), the rule that has the rebase stop on every
// shard both sides wrote (keepGitOffShards: made here, and closed when the
// rebase is over), the look at this checkout's uncommitted files
// (sync_dirty.go: a second such sync-conflict, and the commit a pull-only sync
// holds for the rebase), rebase. The checks and the rebase read one upstream,
// the commit pull pinned (syncRun.upstream). A stop inside the rebase is
// settled definitively by resolveRebaseStop (merged and finished, or aborted
// with sync-conflict). Sync settles or aborts only a rebase its own
// RebaseUpstream call started — settling another writer's aborts their
// half-resolved conflict (t-z704).
// So a rebase or am already midway just before
// RebaseUpstream — RebaseInProgress, probed first, since sync cannot have
// started it yet — is preflight's sync-busy without calling git. (A failed
// fetch never comes this far: turn returns it before the pull.)
// ErrRebaseAlreadyInProgress (git refusing to start) covers only one begun
// between that probe and git's own check, and answers the same. Both detectors stay: the text rule alone would fall back
// to aborting the other writer's rebase whenever git printed a warning first,
// and the probe alone leaves that window open. A third covers a rebase that
// begins in that window and is what fails sync's own (rebase).
// A transient race bubbles up as ErrTransientRace for pull to retry; success
// sets Pulled. The rebase's stop and its success both probe the stash
// afterwards — git's autostash re-apply can fail silently on BOTH paths, and
// on the success path it is the only tell there is.
//
// The caller holds the board lock (see Sync): the rebase is in one turn with
// the commit before it.
func (s *syncRun) pullOnce() error {
	ctx, r := s.ctx, s.r
	// A try before this one may have left a pull it could not undo, when the
	// co-writer whose lock stopped its rebase held on through the undo too. No
	// step below may read those files: each would take upstream's for this
	// checkout's, and the commit a pull-only sync holds would be made of them.
	if err := s.a.settlePullOf(ctx, "this sync's try before", "the pull is tried again", func() string {
		return "nothing more was pulled, and nothing was pushed"
	}); err != nil {
		return err
	}
	s.stashAgain()
	before := autostashCommits(ctx, r)
	s.stashBefore = before
	// After the fetch (syncRun.fetch), so every pull runs it — the transient
	// retry's and the push retry's too, which is the one that meets what a
	// co-writer published a moment ago.
	if ferr := s.refuseSeriesFork(); ferr != nil {
		return ferr
	}
	if r.RebaseInProgress(ctx) {
		return rebaseBusy(r.Toplevel(), s.again())
	}
	rule, err := s.keepGitOffShards()
	if err != nil {
		return err
	}
	s.shardRule = rule
	defer func() {
		rule.Close()
		s.shardRule = nil
	}()
	machine, removed, err := s.dirtyMeetsUpstream()
	if err != nil {
		return err
	}
	if err := s.refuseEditOfRemoved(removed); err != nil {
		return err
	}
	// From here git rewrites the checkout's files, and a read waits (steady.go).
	// A mark that cannot be written stops no sync: the reads are then what
	// they were before there was one, and a pull with anything of upstream's
	// to write is refused for its record all the same (beginPull).
	steady, err := s.a.markPulling()
	if err != nil {
		s.a.note("could not mark this sync's pull for the reads of this checkout (%v): one that ran meanwhile may have answered "+
			"from files git had half written", err)
		steady = func() {}
	}
	defer steady()
	mark, err := s.hold(machine)
	if err != nil {
		return err
	}
	defer s.letGo(mark)
	return s.rebase(before)
}

// rebase is pullOnce's last step, and settles whatever it stops on. before is
// the stash set the pull started from (strandedStash).
//
// A rebase that is midway after the call failed is this call's only when it
// has this call's ends. Another writer's can begin after the probe in pullOnce
// and before git's own check: git then fails over what that rebase is doing,
// with a message of any kind, and leaves no state of its own. Taken for
// sync's, that rebase was aborted under its writer (measured with two gits,
// t-b8c8). One begun in that window with the very same ends is not told
// apart: it does what this call set out to do.
//
// The rebase runs between beginPull and endPull (sync_unfinished.go): what it
// leaves of upstream's in the working tree when git ends it half-way is put
// back before the board lock is given up. After one that went through,
// mergePulledBodies looks at the bodies both sides wrote (sync_bodies.go), and
// keepUncommitted for what was uncommitted.
func (s *syncRun) rebase(before map[string]bool) error {
	mine := s.r.UpstreamRebaseEnds(s.ctx, s.upstream)
	start, err := s.beginPull(mine)
	if err != nil {
		return err
	}
	s.start = start
	if start != nil {
		s.snapshot = start.Snapshot
	}
	defer func() { s.start = nil }()
	err = s.rebaseFrom(before, mine)
	// While the pull's record stands: a sync killed from here on leaves it, and
	// the next writer looks at the bodies in its place (settlePullOf).
	var bodies error
	if err == nil && start != nil && s.fork != "" {
		bodies = s.mergePulledBodies(*start)
	}
	if bodies != nil {
		if err := s.keepUncommitted(*start, before); err != nil {
			return err
		}
		return bodies
	}
	if err := s.endPull(start, err); err != nil || start == nil {
		return err
	}
	return s.keepUncommitted(*start, before)
}

// rebaseFrom is the rebase itself, from mine: the ends it begins with.
func (s *syncRun) rebaseFrom(before map[string]bool, mine gitrepo.RebaseEnds) error {
	ctx, r := s.ctx, s.r
	if err := s.plainSyncFirst(r.RebaseUpstream(ctx, s.upstream, s.shardRule)); err != nil {
		if errors.Is(err, gitrepo.ErrRebaseAlreadyInProgress) {
			return rebaseBusy(r.Toplevel(), s.again())
		}
		if _, unbegun := r.RebaseLeftover(ctx); unbegun {
			// Sync's own rebase, dead before it began, or another git's that is
			// just starting and holds the lock this one lost. There is nothing to
			// settle or abort in either, and only the wait tells them apart.
			if _, cleared, werr := s.waitOutRebase(); werr != nil {
				return werr
			} else if !cleared {
				return rebaseBusy(r.Toplevel(), s.again())
			}
			return err
		}
		if r.RebaseInProgress(ctx) {
			if midway, ok := r.MidwayRebaseEnds(ctx); !ok || midway != mine {
				return rebaseBusy(r.Toplevel(), s.again())
			}
			return s.resolveRebaseStop(before, err)
		}
		return err
	}
	s.pulled(before)
	return nil
}

// plainSyncFirst is err, RebaseUpstream's, with the plain sync as the way on
// where a pull-only sync met untracked files of furrow's own: the ones a plain
// sync commits unnamed (partitionSync). Once committed, such a file meets
// upstream's in the rebase, which keeps both sides' or reports a conflict. The
// way on git's refusal has for any other file, move it away or delete it, put
// upstream's attachment in the place of this checkout's own (t-x8t5's review).
func (s *syncRun) plainSyncFirst(err error) error {
	files := gitrepo.UntrackedInTheWay(err)
	if !s.pullOnly || len(files) == 0 {
		return err
	}
	changes := make([]gitrepo.Change, len(files))
	for i, f := range files {
		changes[i] = gitrepo.Change{Path: f, Untracked: true}
	}
	own, _, _, _ := partitionSync(s.spec, changes, SyncOpts{})
	if len(own) == 0 {
		return err
	}
	others := slices.DeleteFunc(slices.Clone(files), func(f string) bool { return slices.Contains(own, f) })
	if len(others) > 0 {
		it := itOrThem(len(others))
		return gitrepo.UntrackedWayOn(err, fmt.Sprintf("Move %s out of the working tree (or delete %s), then re-run `furrow sync` "+
			"without --pull-only: that commits %s before the pull, which then loses neither side's",
			strings.Join(others, ", "), it, strings.Join(own, ", ")))
	}
	it := itOrThem(len(own))
	return gitrepo.UntrackedWayOn(err, fmt.Sprintf("Run `furrow sync` without --pull-only: that commits %s before the pull, which "+
		"then loses neither side's. To publish nothing yet, move %s out of the working tree and keep %s, then re-run "+
		"%s", it, it, it, s.again()))
}

// refuseSeriesFork stops the pull between its fetch and its rebase when this
// checkout and upstream each minted a different occurrence from one task, or
// this checkout minted one from a task whose series upstream ended
// (seriesForks): sync-conflict, with the remedy closeRemedy words for either
// stop and details in resolveRebaseStop's shape — paths (the forked tasks'
// shards), fields (every field the two tips dispute on one) and occurrences.
// A disputed field that does not ride with upstream's shard gets the
// field-wise sentence first (decideFirst), as in the rebase's mixed stop:
// without it the printed steps would end in a second stop, on that field.
//
// The steps settle the FORK. A field disputed on another task is found only
// by the rebase, and the message says so rather than promise the sync.
//
// The check itself writes nothing — no rebase to abort, no autostash to probe
// for — but the message claims that as a STATE, not a history: on a push
// retry an earlier pull of the same run has already rebased.
func (s *syncRun) refuseSeriesFork() error {
	ds, read, undecoded, err := seriesForks(s.ctx, s.r, s.spec, s.upstream, s.pullOnly)
	if err != nil || len(ds) == 0 {
		return err
	}
	s.p.Conflict = true
	paths := make([]string, len(ds))
	minted := make([]string, len(ds))
	var fields, settable map[string][]string
	for i, d := range ds {
		paths[i] = d.Path
		minted[i] = d.ID
		switch {
		case !read:
		case d.Ended:
			minted[i] = fmt.Sprintf("%s: %s here", d.ID, strings.Join(d.Local, ", "))
		default:
			minted[i] = fmt.Sprintf("%s: %s here, %s upstream", d.ID, strings.Join(d.Local, ", "), strings.Join(d.Upstream, ", "))
		}
		if len(d.Fields) == 0 {
			continue
		}
		if fields == nil {
			fields, settable = map[string][]string{}, map[string][]string{}
		}
		fields[d.Path] = d.Fields
		if !d.Take {
			settable[d.Path] = d.Fields
		}
	}
	slices.Sort(paths)
	details := map[string]any{"paths": paths}
	// The two findings, each in its own words: a fork of one series, and a
	// series upstream ended that this checkout's close would carry on.
	var forked, ended []string
	for i, d := range ds {
		if d.Ended {
			ended = append(ended, minted[i])
		} else {
			forked = append(forked, minted[i])
		}
	}
	var found []string
	settles := "that"
	if len(forked) > 0 {
		settles = "the fork"
		found = append(found, "this checkout and upstream each minted an occurrence from the same task ("+
			strings.Join(forked, "; ")+"), and the rebase would publish both as open carriers of one series")
	}
	if len(ended) > 0 {
		found = append(found, "upstream closed a task and holds no occurrence minted from it, which is how a series is "+
			"ended, while this checkout's close of the same task minted one ("+strings.Join(ended, "; ")+
			"), and the rebase would publish it as that series going on")
	}
	msg := strings.Join(found, "; and ") + ", so sync stopped before it"
	if fields != nil {
		details["fields"] = fields
		msg += " (the two sides also dispute " + describeConflictFields(fields) + ")"
	}
	if read {
		details["occurrences"] = occurrencesDetail(ds)
	}
	msg += "; no rebase is in progress and nothing is stashed, and " + s.intactBeforeRebase() + ". The steps settle " +
		settles + ": a field the two sides set differently on another task is found only by the rebase, and stops the " +
		"next sync with its own message. "
	if len(settable) > 0 {
		msg += decideFirst(s.r.Toplevel(), settable, s.takeUpstream(settable))
	}
	msg += closeRemedy(s.r.Toplevel(), ds, read, s.pullOnly)
	if len(undecoded) > 0 {
		msg += ": upstream's " + strings.Join(undecoded, ", ") + " does not decode as a task"
	}
	return &core.Error{Code: core.CodeInternal, Kind: core.KindSyncConflict, Msg: msg, Details: details}
}

// resolveRebaseStop settles a `pull --rebase` that stopped mid-way (stop is
// git's error). Shards both sides wrote in DIFFERENT fields are merged and
// the rebase finished — the same success path as a clean pull. Anything else
// aborts the rebase (the board is never left with conflict markers) and
// returns sync-conflict with the paths — and the fields, when a shard was
// refused for them — in Details; a stop that is not a conflict (a hook
// refused a pick, ctx cancelled mid-resolve) aborts and reports the stop
// itself. before is the stash set the pull started from (strandedStash).
func (s *syncRun) resolveRebaseStop(before map[string]bool, stop error) error {
	a, ctx, r, p := s.a, s.ctx, s.r, s.p
	// A stop on shards both sides wrote in different fields is not a
	// conflict to hand anyone: merge them and finish the rebase, which
	// lands on the same success path (autostash re-applied by git at
	// the end, so the stash probe below still holds). Only a board this
	// binary may write gets the resolver — a merge is re-encoded with
	// THIS binary's marshaller, and a stale board (schema-upgrade-required)
	// takes no write from this binary at all.
	var merged []string
	var unresolved []shardConflict
	var merr error
	if a.Writable() == nil {
		merged, unresolved, merr = a.resolveShardConflicts(ctx, r, s.spec, s.shardRule, stop)
	}
	if merr == nil && len(unresolved) == 0 && ctx.Err() == nil && !r.RebaseInProgress(ctx) {
		p.MergedShards = appendUnique(p.MergedShards, merged...)
		s.pulled(before)
		return nil
	}
	if merr != nil {
		// The rebase stopped for a reason other than a conflict (a hook
		// refused a pick, or ctx was cancelled mid-resolve): abort, and
		// report the stop itself — it is not "conflicts", so p.Conflict
		// stays false and the kind is git's own failure.
		paths := r.ConflictedPaths(ctx)
		if aerr := r.AbortRebase(ctx); aerr != nil {
			return gitAbortFailed(merr, aerr, paths, r.Toplevel(), s.again())
		}
		p.PendingStash, s.stranded = strandedStash(ctx, r, before)
		return merr
	}
	// Flag the conflict BEFORE attempting the abort: even if the
	// abort itself fails (the one state the contract promises never
	// to leave behind), the progress object and the error must both
	// say "conflict" and carry the paths.
	p.Conflict = true
	paths := conflictPaths(unresolved)
	if len(paths) == 0 {
		paths = r.ConflictedPaths(ctx)
	}
	aerr := r.AbortRebase(ctx)
	// The abort is what re-applies the autostash on this path, so probe
	// after it — and only after it (a failed abort never got that far).
	details := map[string]any{"paths": paths}
	fields := conflictFields(unresolved)
	if fields != nil {
		details["fields"] = fields
	}
	if aerr != nil {
		return &core.Error{
			Code: core.CodeInternal,
			Kind: core.KindSyncConflict,
			Msg: fmt.Sprintf("pull --rebase hit conflicts AND the automatic abort failed (%v) — "+
				"run `git -C %s rebase --abort`, then re-run %s", aerr, core.ShellQuote(r.Toplevel()), s.again()),
			Details: details,
		}
	}
	p.PendingStash, s.stranded = strandedStash(ctx, r, before)
	// Before the message and the details: what they say of the stash depends on
	// where the uncommitted changes are once sync has done what it can, and an
	// entry it drops then is in neither.
	copied, dropped := s.bringBackStranded()
	if len(p.PendingStash) > 0 {
		details["pending_stash"] = p.PendingStash
	}
	// Read only now: the lineage is HEAD against upstream, and until the abort
	// HEAD was detached mid-rebase (not the local tip).
	disputes, read := closeDisputes(ctx, r, s.spec, localSide(ctx, r, s.spec, s.pullOnly), s.upstream, unresolved)
	// A task both sides closed is settled whole, by closeRemedy (no command
	// sets `closed`); every other shard gets the field-wise sentences.
	settable := maps.Clone(fields)
	for _, d := range disputes {
		delete(settable, d.Path)
	}
	outdated, arrived := outdatedRemedy(r.Toplevel(), unresolved, s.again()), s.upgradeArrived()
	var take taking
	if len(settable) > 0 && outdated == "" && !arrived {
		take = s.takeUpstream(settable)
	}
	if minted, mintedRead := s.takeMinted(&take); len(minted) > 0 {
		read = mintedRead && (read || len(disputes) == 0)
		disputes = append(disputes, minted...)
		for _, d := range minted {
			delete(settable, d.Path)
		}
	}
	if read {
		details["occurrences"] = occurrencesDetail(disputes)
	}
	// Only claim the board was restored when it WAS. With the autostash
	// stranded, the most dangerous moment is the one where the old wording
	// was the most reassuring — the working tree is missing the very edits
	// the operator was in the middle of writing.
	// The steps for what is no dispute over a field. With nothing the resolver
	// refused, it did not run: this binary does not write the board, and the
	// way on is a furrow that does (upgradeArrived, below, is the one case in
	// which that is `furrow upgrade` here; elsewhere it would start a flag day).
	rest := s.wayOut(unresolved)
	if len(unresolved) == 0 {
		rest = "This furrow does not write the board's schema and merges nothing on it: run the sync with the furrow release that does"
	}
	msg := "pull --rebase hit conflicts; the rebase was aborted and the board restored " +
		"(" + s.intact() + "). " + rest
	if fields != nil {
		msg = "pull --rebase hit conflicts that no field-wise merge resolves (" + describeConflictValues(fields, conflictValues(unresolved)) +
			"); the rebase was aborted and the board restored (" + s.intact() + "). "
		switch {
		case outdated != "":
			// Taking upstream whole settles every other path too: no other
			// steps are named.
			msg += outdated
			rest = ""
		case len(disputes) == 0:
			msg += "Decide those fields (upstream's shard: " + showUpstream(r.Toplevel(), settable) + "). " +
				take.steps(r.Toplevel()) + "Then re-run " + s.again()
			if len(take.whole) == 0 {
				msg += ": the merge keeps your other fields"
			}
			msg += ". To keep yours, take upstream's all the same, then set yours again and sync once more. " +
				"Shards that differ in other fields merge on their own"
		case len(settable) == 0:
			msg += closeRemedy(r.Toplevel(), disputes, read, s.pullOnly)
		default:
			msg += decideFirst(r.Toplevel(), settable, take) + closeRemedy(r.Toplevel(), disputes, read, s.pullOnly)
		}
		if rest != "" {
			msg += ". The other paths: " + rest
		}
	}
	// On a board the arriving upgrade left behind, every step above is one
	// this binary refuses here (schema-upgrade-required), so the way out is
	// the upgrade itself.
	if arrived {
		msg = "pull --rebase hit conflicts"
		if fields != nil {
			msg += " (" + describeConflictFields(fields) + ")"
		}
		msg += "; the rebase was aborted and the board restored (" + s.intact() + "). " +
			s.upgradeHere()
	}
	if s.stranded {
		// The steps for the conflict come from the sync run after the pop, on a
		// working tree that has its files back.
		msg = fmt.Sprintf("pull --rebase hit conflicts; the rebase was aborted (%s), but git could NOT put "+
			"your stashed working-tree changes back — they are in the stash, "+
			"NOT in your working tree: %s. Recover them with `git -C %s stash pop %s`",
			s.intact(), stashSummary(p.PendingStash), core.ShellQuote(r.Toplevel()), s.strandedRef())
		if inTree := s.strandedInTree(); inTree != "" {
			msg = fmt.Sprintf("pull --rebase hit conflicts; the rebase was aborted (%s), but %s", s.intact(), inTree)
		}
		msg += ", then re-run " + s.again() + ": it stops on the conflicts again and names the steps for them"
	}
	const broughtBack = ". git could not put this checkout's uncommitted changes back after the abort, so sync did, from " +
		"the copy it took before the pull: they are in the working tree again, and "
	switch {
	case len(dropped) > 0:
		msg += broughtBack + droppedClause(dropped)
	case copied != "":
		s.copyNamed = true
		msg += broughtBack + fmt.Sprintf("git's own copy is still in the stash (%s) — `git -C %s stash drop %s` removes that entry, "+
			"which is not one to pop", copied, core.ShellQuote(r.Toplevel()), core.ShellQuote(copied))
	}
	return &core.Error{
		Code:    core.CodeInternal,
		Kind:    core.KindSyncConflict,
		Msg:     msg,
		Details: details,
	}
}

// upgradeArrived reports the state a sync is in when another machine's
// `furrow upgrade` is what its pull brought: this checkout's board is behind
// this binary and upstream's declares the layout this binary writes (the one
// layout Meta.Readable accepts). Both halves are asked — a board that is
// behind while upstream is too has had no flag day, and `furrow upgrade`
// there would start one.
func (s *syncRun) upgradeArrived() bool {
	ce := core.AsError(s.a.Writable())
	if ce == nil || ce.Kind != core.KindSchemaUpgradeRequired {
		return false
	}
	data := s.r.FileAt(s.ctx, s.upstream, specJoin(s.spec, "meta.json"))
	if data == nil {
		return false
	}
	meta, err := core.UnmarshalMeta(data)
	return err == nil && meta.Readable() == nil
}

// guardBodyIDs refuses a --include-body id that names neither a task on the hot board nor
// an epic, and returns the ids as their records spell them. Both keep their
// prose in bodies/<id>.md, and refusing an epic's id left --all-bodies, which
// sweeps a co-located operator's WIP, as the only way to publish a hand-edited
// epic body (t-8k4t). An id is taken in any letter case, as every other command
// takes one (core.Index.ResolveID), and never by prefix or title. The spelling
// returned is the record's: partitionSync matches --include-body against
// bodies/<id>.md by name, so the id as typed in another case committed nothing
// and left the meant body pending, the silent ignore this guard exists to stop.
// A record is accepted whatever its body's git state, so the retry of a sync
// that committed the body and then lost its push runs with the same
// --include-body.
//
// A body no record owns (lint's orphan-body) is refused even when it is dirty:
// it is to be filed or removed, not published as it stands, and the refusal
// says so (OrphanBodyWayOn). Validation (exit 2): the flag is wrong, not the
// board. Candidates are the ids --include-body would take whose tracked bodies
// are modified, the ones furrow wrote included: the ones the operator could
// have meant. A modified body with no owner is not among them. It was, and the
// note of the sync before had named it too (cli's pendingBodiesNotes), so the
// reader was sent from the note to this refusal and back.
func (a *App) guardBodyIDs(spec string, changes []gitrepo.Change, refs []string) (ids []string, err error) {
	if err := requireNonBlank("", "--include-body", refs); err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	var epics []core.Epic
	read := false
	var unknown []string
	for _, ref := range refs {
		if id := idx.ResolveID(ref); idx.Has(id) {
			ids = append(ids, id)
			continue
		}
		if !read { // only an id no task answers pays for the epic read
			if epics, err = a.Store.LoadEpics(); err != nil {
				return nil, err
			}
			read = true
		}
		if hits := epicsByWholeID(ref, epics); len(hits) == 1 {
			ids = append(ids, hits[0])
			continue
		}
		unknown = append(unknown, ref)
	}
	if len(unknown) == 0 {
		return ids, nil
	}
	have, err := a.Store.ListBodyIDs()
	if err != nil {
		return nil, err
	}
	// As written: a ref that names a body file in another letter case names
	// another file, wherever the disk tells the two apart.
	orphans := slices.DeleteFunc(slices.Clone(unknown), func(ref string) bool { return !slices.Contains(have, ref) })
	msg := fmt.Sprintf("--include-body names no task or epic on this board: %s — nothing was committed", strings.Join(unknown, ", "))
	if len(orphans) > 0 {
		msg += fmt.Sprintf(". %s: --include-body does not take one. %s", orphanBodiesNamed(a.Dir, orphans), OrphanBodyWayOn(len(orphans)))
	}
	_, _, pending, _ := partitionSync(spec, changes, SyncOpts{})
	return nil, &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindValidation,
		Subject:    unknown[0],
		Msg:        msg,
		Candidates: ownedBodies(idx, epics, pending),
	}
}

// OrphanBodyWayOn is the way on from n hand-edited bodies that no task or epic
// owns, for the refusal of --include-body and for the note of a sync that left
// them pending. Sync publishes the removal of any body (partitionSync), so both
// ends such an edit can come to pass through deleting the file.
func OrphanBodyWayOn(n int) string {
	return fmt.Sprintf("Delete the %s, after `furrow add \"<title>\" --body-file <path>` has filed %s as a task "+
		"where that text is still wanted: a plain `furrow sync` then publishes the %s",
		plural(n, "file", "files"), plural(n, "its text", "the text of each"), plural(n, "removal", "removals"))
}

// orphanBodiesNamed names the body files of ids for a message, each by a path
// that a command can be given, as one shell word.
func orphanBodiesNamed(dir string, ids []string) string {
	paths := make([]string, len(ids))
	for i, id := range ids {
		paths[i] = core.ShellQuote(filepath.Join(dir, filepath.FromSlash(core.BodyPath(id))))
	}
	if len(paths) == 1 {
		return paths[0] + " is a body that no task or epic owns (lint's orphan-body)"
	}
	return strings.Join(paths, ", ") + " are bodies that no task or epic owns (lint's orphan-body)"
}

// ownedBodies returns those of ids that a task of idx or one of epics holds as
// its id, in their order; nil for none.
func ownedBodies(idx *core.Index, epics []core.Epic, ids []string) []string {
	var owned []string
	byID := core.EpicsByID(epics)
	for _, id := range ids {
		if idx.Has(id) || byID[id] != nil {
			owned = append(owned, id)
		}
	}
	return owned
}

// OrphanBodies splits ids, the ids of body files a sync left pending, into the
// ones a task or an epic of the board owns and the ones none does (lint's
// orphan-body), each in the order given. named is the clause that names the
// files of the second list, "" when it is empty. A read that fails says that
// every body has its owner: the caller words a note, and then words the one it
// has for any pending body.
func (a *App) OrphanBodies(ids []string) (owned, orphans []string, named string) {
	if len(ids) == 0 {
		return nil, nil, ""
	}
	idx, err := a.Store.Load()
	if err != nil {
		return ids, nil, ""
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return ids, nil, ""
	}
	owned = ownedBodies(idx, epics, ids)
	for _, id := range ids {
		if !slices.Contains(owned, id) {
			orphans = append(orphans, id)
		}
	}
	if len(orphans) == 0 {
		return ids, nil, ""
	}
	return owned, orphans, orphanBodiesNamed(a.Dir, orphans)
}

// SyncSummary renders the progress as one terse human line (stdout, non-JSON
// mode); the JSON object is the agent-facing form.
func (p *SyncProgress) SyncSummary() string {
	s := fmt.Sprintf("sync: committed=%v pulled=%v pushed=%v conflict=%v",
		p.Committed, p.Pulled, p.Pushed, p.Conflict)
	// Why pulled and pushed are false at exit 0, on the line that says so.
	if p.LocalOnly {
		s += " local_only=true"
	}
	// Name incompleteness on the SAME stream/line that claims success: a sync
	// that pushed but deliberately left a modified body uncommitted is not done,
	// and that fact must not live only in a stderr nag (t-5f43).
	if n := len(p.PendingBodies); n > 0 {
		s += fmt.Sprintf(" pending_bodies=%d", n)
	}
	if n := len(p.PendingStash); n > 0 {
		s += fmt.Sprintf(" pending_stash=%d", n)
	}
	if u := p.Unpublished; u != nil {
		if u.Commits > 0 {
			s += fmt.Sprintf(" unpublished_commits=%d", u.Commits)
		}
		if u.Files > 0 {
			s += fmt.Sprintf(" unpublished_files=%d", u.Files)
		}
	}
	if n := len(p.ForeignFiles); n > 0 {
		s += fmt.Sprintf(" foreign_files=%d", n)
	}
	return s
}

// decideFirst is the field-wise instruction said in front of closeRemedy when
// a stop also disputes fields the steps do not take from upstream. One
// wording for both stops (the rebase's mixed one, the fork check's).
func decideFirst(top string, settable map[string][]string, take taking) string {
	return "Decide " + describeConflictFields(settable) + " first (upstream's shard: " + showUpstream(top, settable) + "). " +
		take.steps(top) + "To keep yours, take upstream's now and set yours again after the sync. "
}

// showUpstream is the command that prints upstream's copy of each refused
// shard, under closeRemedy's rule: a backticked span runs as it stands, so it
// carries the real toplevel and paths, never a placeholder.
func showUpstream(top string, fields map[string][]string) string {
	paths := make([]string, 0, len(fields))
	for p := range fields {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for i, p := range paths {
		paths[i] = fmt.Sprintf("`git -C %s show @{u}:%s`", core.ShellQuote(top), core.ShellQuote(p))
	}
	return strings.Join(paths, ", ")
}

// outdatedRemedy is the way on from a stop on a shard whose upstream side is
// in the shape of the layout before this one (shardConflict.Outdated): this
// checkout ran `furrow upgrade` after its pull, and an older furrow wrote to
// that shard upstream meanwhile. The field-wise steps cannot be followed —
// no command here writes `active`, and an epic moved to upstream's lane still
// differs from it in that key (t-rbvq) — so the steps take upstream and run
// the upgrade again on top of it, as the flag day's own way back does. ""
// when no conflict is such a shard. again is syncRun.again.
func outdatedRemedy(top string, cs []shardConflict, again string) string {
	var shards []string
	for _, c := range cs {
		if len(c.Outdated) > 0 {
			shards = append(shards, fmt.Sprintf("%s (%s)", c.Path, strings.Join(c.Outdated, ", ")))
		}
	}
	if len(shards) == 0 {
		return ""
	}
	slices.Sort(shards)
	q := core.ShellQuote(top)
	return fmt.Sprintf("Upstream holds %s in the shape of the schema before this one: an older furrow wrote it after "+
		"this checkout pulled for `furrow upgrade`, and no furrow command here writes those keys. Take upstream and "+
		"upgrade again: `git -C %s reset --hard @{u}` (it drops every commit of this checkout "+
		"that upstream lacks, the upgrade's among them — `git -C %s log --oneline @{u}..` lists them — and every "+
		"uncommitted change), then `furrow upgrade --yes` and %s; after that sync, make again any write of "+
		"yours other than the upgrade — no step redoes it", strings.Join(shards, ", "), q, q, again)
}

// describeConflictValues is describeConflictFields with the two values beside
// each field — ".furrow/tasks/t-x.json: lane (upstream "done", yours
// "backlog")" — for the stop that asks the reader to decide between them: the
// value upstream holds can move between two syncs, and a message that names
// the field alone reads the same both times. A shard with no values read is
// rendered as describeConflictFields renders it.
func describeConflictValues(fields map[string][]string, values map[string]map[string][2]string) string {
	paths := make([]string, 0, len(fields))
	for p := range fields {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	parts := make([]string, len(paths))
	for i, p := range paths {
		fs := make([]string, len(fields[p]))
		for j, f := range fields[p] {
			fs[j] = f
			if v, ok := values[p][f]; ok {
				fs[j] = f + " (upstream " + v[0] + ", yours " + v[1] + ")"
			}
		}
		parts[i] = p + ": " + strings.Join(fs, ", ")
	}
	return strings.Join(parts, "; ")
}

// describeConflictFields renders the refused shards for the error line:
// ".furrow/tasks/t-x.json: title; .furrow/tasks/t-y.json: lane, priority".
func describeConflictFields(fields map[string][]string) string {
	paths := make([]string, 0, len(fields))
	for p := range fields {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	parts := make([]string, len(paths))
	for i, p := range paths {
		parts[i] = p + ": " + strings.Join(fields[p], ", ")
	}
	return strings.Join(parts, "; ")
}

// gitAbortFailed is the error for a stopped rebase the resolver could not go
// on with AND the automatic abort of which failed — the one state the contract
// promises never to leave, so it is named with the way out. git-failed, not
// sync-conflict: the stop was not a conflict (that branch has its own error).
// again is syncRun.again.
func gitAbortFailed(stop, abort error, paths []string, top, again string) error {
	return &core.Error{
		Code: core.CodeInternal,
		Kind: core.KindGitFailed,
		Msg: fmt.Sprintf("pull --rebase stopped (%v) AND the automatic abort failed (%v) — "+
			"run `git -C %s rebase --abort`, then re-run %s", stop, abort, core.ShellQuote(top), again),
		Details: map[string]any{"paths": paths},
	}
}

// appendUnique appends the paths not already listed and keeps the list sorted
// — a sync can take several turns (pushAgain), and a shard merged or a body
// committed in two of them is one.
func appendUnique(list []string, paths ...string) []string {
	have := make(map[string]bool, len(list))
	for _, p := range list {
		have[p] = true
	}
	for _, p := range paths {
		if !have[p] {
			have[p] = true
			list = append(list, p)
		}
	}
	slices.Sort(list)
	return list
}
