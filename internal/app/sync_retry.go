// The bounded retries a sync runs its git steps under: the pre-flight wait
// for a foreign rebase, the transient lock/ref race on the auto-commit and
// the pull, and a push refused because of a co-writer. Policy and sleep are
// injected; nothing here touches the store.

package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
)

// retryPolicy bounds how long Sync waits out a transient concurrent-writer
// condition before giving up: a foreign rebase caught by the pre-flight, or a
// lock/ref race during the auto-commit or the pull (see retryTransient).
type retryPolicy struct {
	base   time.Duration // first backoff
	factor int           // per-attempt multiplier
	cap    time.Duration // per-sleep ceiling
	max    int           // maximum number of sleeps
}

func (pol retryPolicy) next(backoff time.Duration) time.Duration {
	if backoff *= time.Duration(pol.factor); backoff > pol.cap {
		return pol.cap
	}
	return backoff
}

// defaultConcurrentWait retries for ~4.7s (100+200+400+800+1600+1600ms) — long
// enough to ride out a concurrent writer's sub-second window (a foreign rebase,
// or a fetch racing ours), short enough that a genuinely stuck state surfaces
// promptly.
var defaultConcurrentWait = retryPolicy{
	base:   100 * time.Millisecond,
	factor: 2,
	cap:    1600 * time.Millisecond,
	max:    6,
}

// waitForRebaseToClear polls check (a mid-operation probe returning op+busy),
// sleeping with bounded exponential backoff between polls, until the repo is no
// longer mid-rebase or the policy budget is exhausted. It only waits out a
// "rebase" — the concurrent-writer signature; any other in-progress op (a
// user's own "merge") is never transient, so it returns immediately. Returns
// the last observed op and whether the repo is now clear (no op in progress).
func waitForRebaseToClear(check func() (string, bool), sleep func(time.Duration) error, pol retryPolicy) (string, bool) {
	op, busy := check()
	if !busy {
		return op, true
	}
	if op != "rebase" {
		return op, false
	}
	backoff := pol.base
	for i := 0; i < pol.max; i++ {
		if sleep(backoff) != nil {
			return op, false // cancelled while waiting out a foreign rebase — still in progress
		}
		op, busy = check()
		if !busy {
			return op, true
		}
		if op != "rebase" {
			return op, false
		}
		backoff = pol.next(backoff)
	}
	return op, false
}

// retryTransient runs once and, while it fails with a transient
// concurrent-access race (a co-writer's fetch clobbering FETCH_HEAD, or a
// ref/index lock contended in a shared checkout — gitrepo.ErrTransientRace),
// retries with bounded backoff. Both git stages of a sync go through it: the
// auto-commit (`git add`/`commit` take the index lock) and the pull. A LIVE
// race self-resolves in well under a second, so this rides it out silently in
// the common case. If it outlives the whole budget the lock is almost certainly
// STALE (a crashed git left a .git/*.lock) or the ref conflict permanent, so
// the residual is returned as a TERMINAL error naming the recovery —
// deliberately NOT the retryable "sync-busy", which would loop an agent forever
// on a stale lock (git can't tell a stale lock from a live one, but "outlived
// the retry budget" can). Any other outcome — success, a sync-conflict, a real
// error — is returned immediately and unchanged. top is the work-tree root,
// named in the recovery guidance. The commit stage used to run bare, so the
// index.lock the guidance itself names came back as a raw non-retryable
// git-failed from that half (t-cdx9).
func retryTransient(once func() error, sleep func(time.Duration) error, pol retryPolicy, top string) error {
	err := once()
	backoff := pol.base
	for i := 0; err != nil && errors.Is(err, gitrepo.ErrTransientRace) && i < pol.max; i++ {
		if serr := sleep(backoff); serr != nil {
			return serr // cancelled mid-backoff — stop retrying and propagate
		}
		err = once()
		backoff = pol.next(backoff)
	}
	if err != nil && errors.Is(err, gitrepo.ErrTransientRace) {
		return &core.Error{
			Code: core.CodeInternal,
			Kind: core.KindSyncLockStale,
			Msg: fmt.Sprintf("furrow sync kept losing a git lock/fetch race in %s across "+
				"several seconds of retries; if no other operator is syncing, a crashed git likely left a "+
				"stale lock — remove a stray .git/*.lock (e.g. .git/index.lock) in that repo, then re-run "+
				"(last error: %v)", top, err),
		}
	}
	return err
}

// defaultPushRetry bounds how often a refused push is tried again: 10 more
// pushes after the first. The first goes out at once, since what refused the
// push is usually over by the time git has said so; each later one waits first
// (100+200+400+800ms, then 800ms each: 5.5s in all).
//
// Measured 2026-12-23 on throwaway boards. Five writers in one checkout, under
// a hook that refuses a dirty board, needed at most 3 pushes. The count is for
// separate clones, where another clone's push never carries this one's commit
// and a clone that syncs without a pause can win many times in a row: with 5
// retries, 1 sync in 30 still lost to one such clone; with 10, none of 90 did,
// and 1 of 90 against four.
var defaultPushRetry = retryPolicy{
	base:   100 * time.Millisecond,
	factor: 2,
	cap:    800 * time.Millisecond,
	max:    10,
}

// maxUnexplained is how many race refusals in a row pushWithRetry takes from a
// remote nobody else pushed to. A lost race has a winner, so such a refusal is
// something else that reads like one: a rule of the remote's in words furrow does
// not know (gitrepo.ErrRemoteRefused has those it does), or a push to another
// place than the pull reads. It is not believed at once, because a server can
// also fail for a moment.
const maxUnexplained = 3

// PushRetryBounds is defaultPushRetry as `furrow sync --help` states it: how
// many times a refused push is tried again, and how long the waits between
// those tries add up to.
func PushRetryBounds() (retries int, wait time.Duration) {
	backoff := defaultPushRetry.base
	for i := 1; i < defaultPushRetry.max; i++ {
		wait += backoff
		backoff = defaultPushRetry.next(backoff)
	}
	return defaultPushRetry.max, wait
}

// pushSteps is what pushWithRetry needs from a sync, injected (like
// retryTransient's once) so that every outcome is reachable in a test: as real
// git, each needs a co-writer to act between two specific instants.
type pushSteps struct {
	push func() error
	// landed reports whether the remote has this sync's commits, as far as
	// this checkout knows.
	landed func() (bool, error)
	// moved reports whether the board in this checkout changed since the push
	// was prepared.
	moved func() bool
	// again prepares another push (commit, fetch, rebase) and reports landed
	// anew.
	again func() (landed bool, err error)
	// raced reports whether the remote's tip moved between the last two turns.
	raced func() bool
	// behind reports, by a fetch of its own, whether the remote has a commit
	// the push was not prepared on. A fetch that fails is a no.
	behind func() bool
	// elsewhere says where git push goes and how to change that, when it is
	// known to be another place than the branch pulls from ("" otherwise; nil
	// is never asked).
	elsewhere func() string
}

// pushWithRetry pushes until the remote has this sync's commits, or until pol
// runs out. Three refusals come from co-writers, and are not yet a failed sync:
//
//   - the push race (gitrepo.ErrNonFastForward): the remote moved, and git or
//     the remote said so;
//   - any other failure while the board in this checkout moved. A pre-push hook
//     judges the working tree, so a shard a co-writer wrote during the push gets
//     the push refused, and committing that shard is the way through;
//   - any other failure while the remote moved (behind). git hands the pre-push
//     hook a push it is about to reject as "fetch first", and a hook that asks
//     whether the remote's commit is an ancestor of the pushed one fails on a
//     commit this clone does not have. git then prints no status line, so the
//     race does not show in what the push said, and one fetch tells. The board
//     of record's own hook asks that, and each race a clone lost under it was
//     a git-failed that a re-run settled (t-hqp5).
//
// The hook's words are never read: they are the board owner's to choose.
//
// Any other failure, on a board and a remote that did not move, is about what
// was pushed or where to (a lint error, a key that may not push), and is
// returned unchanged at once. So is, whatever moved, a push the remote refuses
// by a rule of its own (gitrepo.ErrRemoteRefused) or cannot store
// (gitrepo.ErrRemoteUnpack): it judged the commits it was sent, not this
// working tree. And so is one git gave up before it asked the remote
// (gitrepo.ErrPushUnresolved), which no co-writer has a part in.
//
// A race is given up early when nobody else is in it (maxUnexplained). A push
// stopped at PushLimit (gitrepo.ErrStopped) is not tried again at all: what
// stopped answering would most likely keep the next one waiting as long.
//
// What the remote has is asked before anything is tried again: the writers of
// one checkout push the same branch, so the push that won the race usually
// carried this sync's commits too.
//
// A push still refused when pol runs out is RETRYABLE, unlike the other exit-3
// outcomes of a sync (sync-conflict, sync-stash-stranded, a stale ref lock),
// which want a human: the local commits are intact and running again is the
// whole fix. The race has a kind of its own, sync-push-rejected; the other
// refusals stay git-failed with all that the push said in its details, since
// the hook's words are what the reader needs. The flag is what tells a caller
// "run me again" from "stop and fix me", which it must never read off the
// message.
func pushWithRetry(st pushSteps, sleep func(time.Duration) error, pol retryPolicy) error {
	backoff := pol.base
	unexplained := 0
	for retries := 0; ; retries++ {
		err := st.push()
		if err == nil {
			return nil
		}
		if errors.Is(err, gitrepo.ErrStopped) {
			return afterStop(err, "This sync's commit is intact here, and the remote may have taken it before it stopped answering: "+
				"re-run `furrow sync`, which pushes it unless its fetch finds it there")
		}
		if errors.Is(err, gitrepo.ErrPushUnresolved) {
			return pushFinal(err, "git gave up this push before it asked the remote")
		}
		refused := errors.Is(err, gitrepo.ErrRemoteRefused) || errors.Is(err, gitrepo.ErrRemoteUnpack)
		race := errors.Is(err, gitrepo.ErrNonFastForward)
		// The cheaper question first: the board is on this disk, and the remote
		// is a fetch away.
		behind := false
		if !refused && !race && !st.moved() {
			if behind = st.behind(); !behind {
				return err
			}
		}
		if landed, lerr := st.landed(); lerr == nil && landed {
			return nil
		}
		if refused {
			return pushRefused(err)
		}
		last := retries == pol.max
		if retries > 0 && !last {
			if serr := sleep(backoff); serr != nil {
				return serr // cancelled mid-backoff — stop retrying and propagate
			}
			backoff = pol.next(backoff)
		}
		// The last turn has no push after it. It is taken for its fetch, so
		// that no commit the remote has is reported as a failure.
		if landed, aerr := st.again(); aerr != nil || landed {
			return aerr
		}
		if race && !st.raced() {
			unexplained++
		} else {
			unexplained = 0
		}
		if last || unexplained == maxUnexplained {
			split := ""
			if unexplained == maxUnexplained && st.elsewhere != nil {
				split = st.elsewhere()
			}
			return pushExhausted(err, retries+1, unexplained == maxUnexplained, split, behind)
		}
	}
}

// pushRefused is the error for a push the remote gave its own, final answer
// to: git-failed with the remote's words in the message, and not retryable. A
// rule of the remote's and a push it could not store are told apart, as they
// send the reader to different places.
func pushRefused(err error) error {
	why := "the remote refused the push by a rule of its own (a server hook, branch protection)"
	if errors.Is(err, gitrepo.ErrRemoteUnpack) {
		// Both checks, as git's "unpacker error" is one word for the two.
		why = "the remote could not store what was pushed (check there that its repository can be written and its disk has room)"
	}
	return pushFinal(err, why)
}

// pushFinal is the error for a push that fails the same way however often it
// is run: err's, not retryable, behind why and what the sync leaves.
func pushFinal(err error, why string) error {
	fe := core.AsError(err)
	if fe == nil {
		return err
	}
	return fe.WithPrefixf("%s", why+", so a re-run alone fails the same way; this sync's commit is not on the remote, and is intact here — ")
}

// pushExhausted is the error for the last of pushes refused pushes;
// unexplained says that nobody else pushed meanwhile (maxUnexplained), and
// split, when it does, where git push goes instead of where the branch pulls
// from (pushSteps.elsewhere). behind says that the last of them was tried
// again because the remote had moved (pushSteps.behind), and not because the
// board here had.
//
// It is retryable, with one exception. `retryable` promises that the same
// command run again is the fix, and with a split it is not: sync fetches only
// what the branch pulls from, so the commits the other place holds never
// arrive, and every re-run is refused for them again (t-gf4y). A race that a
// co-writer wins is never that case — the remote's tip moved — and stays
// retryable: sync-task-lane.yml drops a write on a kind that is not.
func pushExhausted(err error, pushes int, unexplained bool, split string, behind bool) error {
	const wayOut = "so this sync's commit is not on the remote yet; it is intact here — re-run `furrow sync`"
	if errors.Is(err, gitrepo.ErrNonFastForward) && unexplained && split != "" {
		return &core.Error{
			Code: core.CodeInternal,
			Kind: core.KindSyncPushRejected,
			Msg: fmt.Sprintf("the remote refused %d pushes while nobody else is pushing to it, and a re-run alone is refused the "+
				"same way: %s. This sync's commit is intact here (last error: %v)", pushes, split, err),
		}
	}
	if errors.Is(err, gitrepo.ErrNonFastForward) {
		why := "co-writers kept winning the push race"
		if unexplained {
			why = "the remote refuses the push although nobody else is pushing to it, so its own rules may be the reason (branch protection, a server hook), or git push goes to another place than the branch pulls from"
		}
		return &core.Error{
			Code:      core.CodeInternal,
			Kind:      core.KindSyncPushRejected,
			Retryable: true,
			Msg:       fmt.Sprintf("%s (%d pushes refused), %s (last error: %v)", why, pushes, wayOut, err),
		}
	}
	why := "the board kept changing while it was pushed"
	if behind {
		why = "the push kept failing while the remote moved ahead"
	}
	e := &core.Error{
		Code:      core.CodeInternal,
		Kind:      core.KindGitFailed,
		Retryable: true,
		Msg:       fmt.Sprintf("%s (%d pushes refused), %s (last error: %v)", why, pushes, wayOut, err),
	}
	if fe := core.AsError(err); fe != nil {
		e.Details = fe.Details
	}
	return e
}

// pushesElsewhere words a gitrepo.PushSplit for the reader of a refused push:
// the two places, why the push cannot land, and the two ways on. The command
// is printed where one command is the whole change: a push URL of the remote's
// own. A pushRemote, a remote.pushDefault or a push refspec is somebody's
// set-up for more than this branch, and is named, not unset.
func pushesElsewhere(top string, split gitrepo.PushSplit) string {
	s := fmt.Sprintf("git push goes to %s, and this branch pulls from %s", split.To, split.From)
	otherBranch := split.PushRef != "" && split.PushRef != split.Ref
	if otherBranch {
		s = fmt.Sprintf("git push writes %s at %s, and this branch pulls %s from %s", split.PushRef, split.To, split.Ref, split.From)
	}
	s += " — the only place sync fetches from — which lacks commits the other has. "
	const orBring = ", or bring those commits to it first, then re-run `furrow sync`"
	switch {
	case split.PushRemote != split.Remote:
		return s + fmt.Sprintf("Push where the branch pulls from (git config names the remote %s for the push: "+
			"branch.<name>.pushRemote or remote.pushDefault)", split.PushRemote) + orBring
	case split.To != split.From:
		return s + fmt.Sprintf("Push where the branch pulls from with `git -C %s remote set-url --push %s %s`",
			core.ShellQuote(top), core.ShellQuote(split.Remote), core.ShellQuote(split.From)) + orBring
	}
	return s + "Push where the branch pulls from (git config sends the push to another branch: push.default, or a push " +
		"refspec of the remote's)" + orBring
}
