package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// scriptedErr yields one error per call, repeating the final element once the
// script is exhausted — so "always fails" is a one-element script and
// "fails twice then succeeds" is {race, race, nil}.
func scriptedErr(errs []error) func() error {
	i := 0
	return func() error {
		e := errs[i]
		if i < len(errs)-1 {
			i++
		}
		return e
	}
}

func TestRetryTransient(t *testing.T) {
	race := func() error {
		return errors.Join(gitrepo.ErrTransientRace, errors.New("cannot lock ref"))
	}
	conflict := &core.Error{Code: core.CodeInternal, Kind: core.KindSyncConflict, Msg: "conflict"}

	// the exact bounded-exponential sequence for defaultConcurrentWait — retryTransient
	// must advance its OWN backoff via pol.next each iteration, not sit at base.
	fullBackoff := []time.Duration{100, 200, 400, 800, 1600, 1600}
	for i := range fullBackoff {
		fullBackoff[i] *= time.Millisecond
	}

	tests := []struct {
		name         string
		script       []error
		wantSleeps   int
		wantSleepSeq []time.Duration // when set, the exact backoff durations
		wantErrKind  string          // "" = nil error; else the *core.Error Kind we expect
		wantSame     error           // when set, the exact error value that must pass through
		wantMsgHas   string          // when set, a substring the message must contain
	}{
		{
			name:       "succeeds on the first attempt, no sleep",
			script:     []error{nil},
			wantSleeps: 0, wantErrKind: "",
		},
		{
			name:       "a transient race clears after two retries",
			script:     []error{race(), race(), nil},
			wantSleeps: 2, wantErrKind: "",
		},
		{
			// A race outliving the whole budget is a stale lock / permanent
			// conflict, NOT a retryable sync-busy: it fails terminally (id "sync")
			// naming the lock to remove, so an agent stops instead of looping.
			name:       "a race that never clears fails terminally, naming the stale lock",
			script:     []error{race()},
			wantSleeps: defaultConcurrentWait.max, wantSleepSeq: fullBackoff,
			wantErrKind: core.KindSyncLockStale, wantMsgHas: "stale lock",
		},
		{
			name:       "a conflict on the FIRST attempt is not transient: returned immediately",
			script:     []error{conflict},
			wantSleeps: 0, wantErrKind: core.KindSyncConflict, wantSame: conflict,
		},
		{
			// A race on attempt 1 that becomes a genuine conflict on retry (a
			// co-writer pushed a conflicting shard between attempts) must return
			// sync-conflict, never be swallowed into the retry/terminal path.
			name:       "a conflict surfacing on a retry is returned, not retried",
			script:     []error{race(), conflict},
			wantSleeps: 1, wantErrKind: core.KindSyncConflict, wantSame: conflict,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var sleeps []time.Duration
			sleep := func(d time.Duration) error { sleeps = append(sleeps, d); return nil }
			err := retryTransient(scriptedErr(tc.script), sleep, defaultConcurrentWait, "/board")

			if len(sleeps) != tc.wantSleeps {
				t.Errorf("sleeps = %d %v, want %d", len(sleeps), sleeps, tc.wantSleeps)
			}
			if tc.wantSleepSeq != nil && !slices.Equal(sleeps, tc.wantSleepSeq) {
				t.Errorf("backoff = %v, want %v", sleeps, tc.wantSleepSeq)
			}
			if tc.wantErrKind == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if tc.wantSame != nil && err != tc.wantSame {
				t.Errorf("err = %v, want the same value passed through", err)
			}
			fe := core.AsError(err)
			if fe == nil || fe.Kind != tc.wantErrKind {
				t.Fatalf("err = %v, want *core.Error kind %q", err, tc.wantErrKind)
			}
			if fe.Code != core.CodeInternal {
				t.Errorf("code = %d, want %d (internal, not validation)", fe.Code, core.CodeInternal)
			}
			if tc.wantMsgHas != "" && !strings.Contains(fe.Msg, tc.wantMsgHas) {
				t.Errorf("message %q must contain %q", fe.Msg, tc.wantMsgHas)
			}
			// The terminal exhaustion error must be a fresh error, no longer
			// matching the transient sentinel — and never the retryable sync-busy,
			// which would loop an agent forever on a stale lock.
			if errors.Is(err, gitrepo.ErrTransientRace) {
				t.Errorf("returned error must not still satisfy errors.Is(ErrTransientRace)")
			}
			if fe.Kind == core.KindSyncBusy || fe.Retryable {
				t.Errorf("a persistent pull race must not classify as retryable sync-busy: %v", err)
			}
		})
	}
}

// retryPolicy.next doubles the backoff by factor and clamps it at cap.
func TestRetryPolicyNext(t *testing.T) {
	got := []time.Duration{}
	backoff := defaultConcurrentWait.base
	for i := 0; i < defaultConcurrentWait.max; i++ {
		got = append(got, backoff)
		backoff = defaultConcurrentWait.next(backoff)
	}
	want := []time.Duration{100, 200, 400, 800, 1600, 1600}
	for i := range want {
		if got[i] != want[i]*time.Millisecond {
			t.Errorf("backoff[%d] = %v, want %v", i, got[i], want[i]*time.Millisecond)
		}
	}
}

// scriptedCheck yields one (op,busy) step per call, repeating the final step
// once the script is exhausted — so "never clears" is a one-element script.
func scriptedCheck(script [][2]any) func() (string, bool) {
	i := 0
	return func() (string, bool) {
		op, _ := script[i][0].(string)
		busy, _ := script[i][1].(bool)
		if i < len(script)-1 {
			i++
		}
		return op, busy
	}
}

// waitForRebase is waitForRebaseToClear as a sync calls it, with its real sleeps
// and policy, in fake time. The sync is interrupted after interrupt, if that is
// not 0.
func waitForRebase(t *testing.T, check func() (string, bool), interrupt time.Duration) (op string, cleared bool, waited time.Duration) {
	t.Helper()
	a := &App{}
	waited = inFakeTime(t, func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if interrupt != 0 {
			time.AfterFunc(interrupt, cancel)
		}
		op, cleared = waitForRebaseToClear(check, func(d time.Duration) error { return a.ctxSleep(ctx, d) }, defaultConcurrentWait)
	})
	return op, cleared, waited
}

func TestWaitForRebaseToClear(t *testing.T) {
	tests := []struct {
		name        string
		script      [][2]any
		wantOp      string
		wantCleared bool
		wantWait    time.Duration
	}{
		{
			name:   "clear on first check needs no sleep",
			script: [][2]any{{"", false}},
			wantOp: "", wantCleared: true, wantWait: 0,
		},
		{
			name:   "transient rebase clears after two polls",
			script: [][2]any{{"rebase", true}, {"rebase", true}, {"", false}},
			wantOp: "", wantCleared: true, wantWait: 300 * time.Millisecond,
		},
		{
			name:   "rebase that never clears exhausts the budget",
			script: [][2]any{{"rebase", true}},
			wantOp: "rebase", wantCleared: false, wantWait: 4700 * time.Millisecond,
		},
		{
			name:   "a merge is not retried",
			script: [][2]any{{"merge", true}},
			wantOp: "merge", wantCleared: false, wantWait: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			op, cleared, waited := waitForRebase(t, scriptedCheck(tc.script), 0)
			if op != tc.wantOp || cleared != tc.wantCleared {
				t.Errorf("got (op=%q cleared=%v), want (op=%q cleared=%v)", op, cleared, tc.wantOp, tc.wantCleared)
			}
			if waited != tc.wantWait {
				t.Errorf("waited %v, want %v", waited, tc.wantWait)
			}
		})
	}
}

// The backoff is exponential from base, doubling, clamped at cap, for max sleeps.
func TestWaitForRebaseBackoffSequence(t *testing.T) {
	var polls []time.Time
	neverClears := func() (string, bool) { polls = append(polls, time.Now()); return "rebase", true }
	waitForRebase(t, neverClears, 0)

	want := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1600 * time.Millisecond,
		1600 * time.Millisecond, // clamped at cap
	}
	var sleeps []time.Duration
	for i := 1; i < len(polls); i++ {
		sleeps = append(sleeps, polls[i].Sub(polls[i-1]))
	}
	if !slices.Equal(sleeps, want) {
		t.Errorf("sleeps = %v, want %v", sleeps, want)
	}
}

// A backoff cancelled mid-wait (a Ctrl-C during the transient-race retry) must
// stop the loop and propagate the cancellation, NOT ride out the remaining budget
// and then mislabel it a stale-lock failure.
func TestRetryTransientBailsWhenSleepCancelled(t *testing.T) {
	race := func() error { return errors.Join(gitrepo.ErrTransientRace, errors.New("cannot lock ref")) }
	var sleeps int
	sleep := func(time.Duration) error { // cancelled on the 2nd backoff
		sleeps++
		if sleeps >= 2 {
			return context.Canceled
		}
		return nil
	}
	err := retryTransient(race, sleep, defaultConcurrentWait, "/board")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled (bail on the cancelled backoff)", err)
	}
	if sleeps != 2 {
		t.Errorf("sleeps = %d, want 2 (must bail on the cancelled backoff, not exhaust the budget)", sleeps)
	}
}

// waitForRebaseToClear likewise stops waiting out a foreign rebase the moment the
// backoff is cancelled, reporting the rebase still in progress (not cleared).
func TestWaitForRebaseBailsWhenSleepCancelled(t *testing.T) {
	const interrupt = 50 * time.Millisecond // in the first backoff
	polls := 0
	neverClears := func() (string, bool) { polls++; return "rebase", true }
	op, cleared, waited := waitForRebase(t, neverClears, interrupt)
	if cleared {
		t.Error("cleared = true; a cancelled wait must not report the rebase cleared")
	}
	if op != "rebase" {
		t.Errorf("op = %q, want rebase", op)
	}
	if polls != 1 || waited != interrupt {
		t.Errorf("came back after %v and %d polls, want %v and 1 (must bail on the cancelled backoff, not exhaust the budget)", waited, polls, interrupt)
	}
}

// interruptError collapses cancellation ARTIFACTS (a killed subprocess, a
// cancelled rev-parse mis-said as "not a git repository") into sync-interrupted,
// but must NOT mask a genuine sync-conflict: that error is a definitive outcome
// (rebase aborted, board restored via the detached AbortRebase) carrying the
// contract-promised Details.paths, so a signal racing the conflict handling must
// leave it intact.
func TestInterruptError(t *testing.T) {
	cancelled := context.Canceled
	conflict := &core.Error{Code: core.CodeInternal, Kind: core.KindSyncConflict, Msg: "conflict",
		Details: map[string]any{"paths": []string{".furrow/tasks/t-1.json"}}}
	killed := &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed, Msg: "git fetch: signal: killed"}
	notARepo := &core.Error{Code: core.CodeValidation, Kind: core.KindNoGitRepo, Msg: "x is not inside a git repository"}

	tests := []struct {
		name     string
		err      error
		ctxErr   error
		wantKind string // expected *core.Error Kind of the result ("" skips the kind check)
		want     error  // when non-nil, the exact value that must pass through unchanged
	}{
		{"nil error is never reclassified", nil, cancelled, "", nil},
		{"no cancellation passes the error through", killed, nil, "", killed},
		{"a killed subprocess becomes sync-interrupted", killed, cancelled, core.KindSyncInterrupted, nil},
		{"a cancelled Open (mis-said 'not a git repo') becomes sync-interrupted", notARepo, cancelled, core.KindSyncInterrupted, nil},
		{"a real sync-conflict is preserved with its paths", conflict, cancelled, core.KindSyncConflict, conflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := interruptError(tc.err, tc.ctxErr, syncAgain(false))
			if tc.want != nil && got != tc.want {
				t.Fatalf("got %v, want the exact error value passed through unchanged", got)
			}
			if tc.err == nil {
				if got != nil {
					t.Fatalf("got %v, want nil", got)
				}
				return
			}
			if tc.wantKind != "" {
				fe := core.AsError(got)
				if fe == nil || fe.Kind != tc.wantKind {
					t.Fatalf("got %v, want *core.Error kind %q", got, tc.wantKind)
				}
			}
		})
	}
}

// pushWithRetry decides three things: when a refused push is a finished sync
// all the same (the remote has the commits, by someone else's push), which
// refusals are a co-writer's doing and are tried again, and what a caller is
// told when the tries run out. sync-task-lane.yml's publish step branches on
// the retryable kind.
func TestPushWithRetry(t *testing.T) {
	race := fmt.Errorf("rejected: %w", gitrepo.ErrNonFastForward)
	hook := &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed, Msg: "git push: refused", Details: map[string]any{"stderr": "the hook's words"}}
	rule := fmt.Errorf("%w: %w", gitrepo.ErrRemoteRefused, &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed, Msg: "git push: declined", Details: map[string]any{"stderr": "the remote's words"}})
	stored := fmt.Errorf("%w: %w", gitrepo.ErrRemoteUnpack, &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed, Msg: "git push: unpacker error", Details: map[string]any{"stderr": "the remote's words"}})
	unresolved := fmt.Errorf("%w: %w", gitrepo.ErrPushUnresolved, &core.Error{Code: core.CodeInternal, Kind: core.KindGitFailed, Msg: "git push: nothing is pushed", Details: map[string]any{"stderr": "git's words"}})
	other := errors.New("disk on fire")
	repeat := func(err error) []error { return slices.Repeat([]error{err}, 4) }
	pol := defaultConcurrentWait
	pol.max = maxUnexplained

	tests := []struct {
		name       string
		pushErrs   []error // one per push attempt, nil = success
		landed     bool    // the remote has our commits when a push is refused
		moved      bool    // the board in this checkout changed during every push
		behind     bool    // a fetch finds the remote ahead of what was pushed
		alone      bool    // nobody else pushed to the remote
		elsewhere  string  // git push goes to another place than the branch pulls from
		lands      int     // the turn whose fetch finds our commits on the remote
		againErr   error
		wantKind   string
		final      bool   // the error of wantKind is not retryable
		wantErr    error  // non-nil: must be returned as it is
		wantSays   string // the error of wantKind says this
		wantPushes int
		wantTurns  int
		wantSleeps int
		wantAsked  int // fetches made to ask whether the remote is ahead
	}{
		{name: "a clean push takes no other turn", pushErrs: []error{nil}, wantPushes: 1},
		{name: "a race whose winner carried our commits is a finished sync", pushErrs: []error{race}, landed: true, wantPushes: 1},
		{name: "the same, seen only by the next turn's fetch", pushErrs: []error{race}, lands: 1, wantPushes: 1, wantTurns: 1},
		{name: "a lost race is pushed again at once", pushErrs: []error{race, nil}, wantPushes: 2, wantTurns: 1},
		{name: "a race lost twice waits before the next turn", pushErrs: []error{race, race, nil}, wantPushes: 3, wantTurns: 2, wantSleeps: 1},
		{name: "a race lost to the end is the retryable kind", pushErrs: repeat(race), wantKind: core.KindSyncPushRejected, wantPushes: 4, wantTurns: 4, wantSleeps: 2},
		{name: "a race lost to the end, but carried by the last winner, is a finished sync", pushErrs: repeat(race), lands: 4, wantPushes: 4, wantTurns: 4, wantSleeps: 2},
		{name: "a race with nobody else in it is given up sooner", pushErrs: repeat(race), alone: true, wantKind: core.KindSyncPushRejected, wantPushes: maxUnexplained, wantTurns: maxUnexplained, wantSleeps: maxUnexplained - 1},
		{name: "the same race is final when git push goes elsewhere: no re-run brings that place's commits in", pushErrs: repeat(race), alone: true, elsewhere: "git push goes to X", wantKind: core.KindSyncPushRejected, final: true, wantPushes: maxUnexplained, wantTurns: maxUnexplained, wantSleeps: maxUnexplained - 1},
		{name: "a race co-writers keep winning stays retryable, wherever git push goes", pushErrs: repeat(race), elsewhere: "git push goes to X", wantKind: core.KindSyncPushRejected, wantPushes: 4, wantTurns: 4, wantSleeps: 2},
		{name: "a hook that refused a board that moved is pushed again", pushErrs: []error{hook, nil}, moved: true, wantPushes: 2, wantTurns: 1},
		{name: "a hook that refused a moving board to the end is retryable, and says so", pushErrs: repeat(hook), moved: true, wantKind: core.KindGitFailed, wantSays: "the board kept changing", wantPushes: 4, wantTurns: 4, wantSleeps: 2},
		{name: "a hook that refused a moving board, with our commits on the remote, is a finished sync", pushErrs: []error{hook}, moved: true, landed: true, wantPushes: 1},
		{name: "a hook that refused a board and a remote nobody touched stands, after one fetch", pushErrs: []error{hook}, wantErr: hook, wantPushes: 1, wantAsked: 1},
		{name: "it stands with nothing left to publish, too", pushErrs: []error{hook}, landed: true, wantErr: hook, wantPushes: 1, wantAsked: 1},
		// git gives the hook a push it is about to reject as "fetch first", and
		// prints no status line when the hook refuses first (t-hqp5).
		{name: "a hook that refused while the remote moved is pushed again", pushErrs: []error{hook, nil}, behind: true, wantPushes: 2, wantTurns: 1, wantAsked: 1},
		{name: "a hook that refused while the remote moved, with our commits there, is a finished sync", pushErrs: []error{hook}, behind: true, landed: true, wantPushes: 1, wantAsked: 1},
		{name: "a hook that refused while the remote kept moving is retryable, and says so", pushErrs: repeat(hook), behind: true, wantKind: core.KindGitFailed, wantSays: "while the remote moved ahead", wantPushes: 4, wantTurns: 4, wantSleeps: 2, wantAsked: 4},
		{name: "a board that moved is not asked about the remote", pushErrs: []error{hook, nil}, moved: true, behind: true, wantPushes: 2, wantTurns: 1},
		{name: "a rule of the remote's stands, though the board moved", pushErrs: []error{rule}, moved: true, wantKind: core.KindGitFailed, final: true, wantSays: "by a rule of its own", wantPushes: 1},
		{name: "it stands after a lost race, too", pushErrs: []error{race, rule}, wantKind: core.KindGitFailed, final: true, wantPushes: 2, wantTurns: 1},
		{name: "a rule of the remote's, with our commits there by someone else's push, is a finished sync", pushErrs: []error{rule}, landed: true, wantPushes: 1},
		{name: "a remote that could not store the push stands, and is no rule of its own", pushErrs: []error{stored}, moved: true, behind: true, wantKind: core.KindGitFailed, final: true, wantSays: "could not store what was pushed", wantPushes: 1},
		{name: "a push git gave up before the remote stands, whatever moved or landed", pushErrs: []error{unresolved}, moved: true, behind: true, landed: true, wantKind: core.KindGitFailed, final: true, wantSays: "before it asked the remote", wantPushes: 1},
		{name: "a race, then a failure that is no co-writer's, is that failure", pushErrs: []error{race, other}, wantErr: other, wantPushes: 2, wantTurns: 1, wantAsked: 1},
		{name: "a turn that fails is the real problem", pushErrs: []error{race}, againErr: other, wantErr: other, wantPushes: 1, wantTurns: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pushes, turns, sleeps, asked := 0, 0, 0, 0
			err := pushWithRetry(pushSteps{
				push: func() error {
					pushes++
					if pushes > len(tc.pushErrs) {
						t.Fatalf("push called %d times, more than the %d planned", pushes, len(tc.pushErrs))
					}
					return tc.pushErrs[pushes-1]
				},
				landed:    func() (bool, error) { return tc.landed, nil },
				moved:     func() bool { return tc.moved },
				again:     func() (bool, error) { turns++; return turns == tc.lands, tc.againErr },
				raced:     func() bool { return !tc.alone },
				behind:    func() bool { asked++; return tc.behind },
				elsewhere: func() string { return tc.elsewhere },
			}, func(time.Duration) error { sleeps++; return nil }, pol)

			if pushes != tc.wantPushes || turns != tc.wantTurns || sleeps != tc.wantSleeps || asked != tc.wantAsked {
				t.Errorf("pushes, turns, sleeps, fetches to ask = %d, %d, %d, %d; want %d, %d, %d, %d",
					pushes, turns, sleeps, asked, tc.wantPushes, tc.wantTurns, tc.wantSleeps, tc.wantAsked)
			}
			switch {
			case tc.wantErr != nil:
				if err != tc.wantErr { //nolint:errorlint // the very value must pass through
					t.Fatalf("err = %v, want %v as it is", err, tc.wantErr)
				}
			case tc.wantKind != "":
				fe := core.AsError(err)
				if fe == nil || fe.Kind != tc.wantKind || fe.Retryable == tc.final || fe.Code != core.CodeInternal {
					t.Fatalf("err = %+v, want kind %q, retryable %v, exit 3", err, tc.wantKind, !tc.final)
				}
				if !strings.Contains(fe.Msg, "re-run") || !strings.Contains(fe.Msg, "intact here") || !strings.Contains(fe.Msg, tc.wantSays) {
					t.Errorf("the error must say what a re-run does, where the commits are and %q, got: %s", tc.wantSays, fe.Msg)
				}
				if tc.wantKind == core.KindGitFailed && fe.Details == nil {
					t.Error("the hook's words were dropped from the details")
				}
			case err != nil:
				t.Fatalf("err = %v, want nil", err)
			}
		})
	}
}

// The bounds the help states are the ones a push refused to the end runs into.
func TestPushRetryBoundsAreWhatARefusedPushWaits(t *testing.T) {
	pushes, waited := 0, time.Duration(0)
	err := pushWithRetry(pushSteps{
		push:   func() error { pushes++; return gitrepo.ErrNonFastForward },
		landed: func() (bool, error) { return false, nil },
		again:  func() (bool, error) { return false, nil },
		raced:  func() bool { return true },
	}, func(d time.Duration) error { waited += d; return nil }, defaultPushRetry)
	if err == nil {
		t.Fatal("a push that never got through reported success")
	}
	if retries, wait := PushRetryBounds(); pushes != retries+1 || waited != wait {
		t.Errorf("%d pushes waiting %v; PushRetryBounds says %d retries waiting %v", pushes, waited, retries, wait)
	}
}

// The auto-commit stage retries a held .git/index.lock like the pull does and,
// past the budget, reports the same sync-lock-stale — not a raw git-failed with
// retryable:false (t-cdx9: the pull half of the same sync classified it, the
// commit half did not, and the stale-lock guidance itself names index.lock).
func TestSyncCommitStageReportsAStaleIndexLock(t *testing.T) {
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("lockme", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(cloneA, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	saved := defaultConcurrentWait
	defaultConcurrentWait = retryPolicy{base: time.Millisecond, factor: 2, cap: 4 * time.Millisecond, max: 3}
	t.Cleanup(func() { defaultConcurrentWait = saved })

	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncLockStale {
		t.Fatalf("sync under a held index.lock = %v (progress %+v), want kind sync-lock-stale", err, p)
	}
	if !strings.Contains(fe.Msg, "index.lock") {
		t.Errorf("the message must name the lock to remove: %q", fe.Msg)
	}
	if p == nil || p.Committed {
		t.Errorf("nothing may be committed under the lock: %+v", p)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	p, err = a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Committed || !p.Pushed {
		t.Fatalf("sync after the lock cleared: err=%v progress=%+v", err, p)
	}
	gittest.RunGit(t, git, cloneA, "log", "--oneline", "-1")
}

// A lock git cannot create is not one that another git holds: sync said that a
// crashed git had left a stale lock, after five seconds of retries, where .git
// was not writable or the disk was full (t-pfkj). It gives git's reason at once.
func TestSyncNamesWhyTheIndexLockCannotBeMade(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this user cannot write to")
	}
	t.Parallel()
	_, clone, _ := setupClones(t)
	a := openBoard(t, clone)
	if _, err := a.Add("unsent", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	sleeps := 0
	a.sleep = func(time.Duration) { sleeps++ }
	gitDir := filepath.Join(clone, ".git")
	if err := os.Chmod(gitDir, 0o500); err != nil { //nolint:gosec // the test's own directory
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if cerr := os.Chmod(gitDir, 0o700); cerr != nil { //nolint:gosec // as above
		t.Fatal(cerr)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, "index.lock': Permission denied") {
		t.Errorf("Sync = %+v, %v; want git-failed with git's reason", p, err)
	}
	if sleeps != 0 {
		t.Errorf("sync waited %d times for a lock nobody holds", sleeps)
	}
	if p, err := a.Sync(context.Background(), SyncOpts{}); err != nil || !p.Pushed {
		t.Errorf("Sync once .git is writable = %+v, %v; want the task sent", p, err)
	}
}
