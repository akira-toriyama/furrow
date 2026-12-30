package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/dirlock"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// A sync that waits says what for, once the wait has lasted, and its fetch and
// push end at a limit (t-es53). A sync once waited minutes and printed nothing.

// heard collects what a sync told App.Waiting.
type heard struct {
	mu    sync.Mutex
	notes []string
}

func (h *heard) say(note string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notes = append(h.notes, note)
}

func (h *heard) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.notes...)
}

// shortSyncWait makes the wait of a sync for git short, limit, and the note of
// any wait come after 30ms: git runs in real time, so inFakeTime cannot test it.
// The other limit keeps its length: with both short, a loaded machine cut the
// fetch of the test about the push (t-2dv4). Not for a parallel test: the wait
// and the limits are package vars.
func shortSyncWait(t *testing.T, limit *time.Duration, short time.Duration) {
	t.Helper()
	savedNote, saved := WaitNoteAfter, *limit
	WaitNoteAfter, *limit = 30*time.Millisecond, short
	t.Cleanup(func() { WaitNoteAfter, *limit = savedNote, saved })
}

// waitingBoard is a synced clone with one task written since, whose sync
// tells h what it waits for.
func waitingBoard(t *testing.T) (git, clone string, a *App, h *heard) {
	t.Helper()
	git, clone, _ = setupClones(t)
	a = openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	if _, err := a.Add("a task", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	h = &heard{}
	a.Waiting = h.say
	return git, clone, a, h
}

// assertHeard checks that the sync said, once, that it has waited for what.
// It may have said so of another wait too: on a loaded machine a local fetch
// can last the test's 30ms.
func assertHeard(t *testing.T, h *heard, what string) {
	t.Helper()
	notes, n := h.all(), 0
	for _, note := range notes {
		if !strings.HasPrefix(note, "sync has waited ") {
			t.Errorf("the sync said %q, want every note to begin \"sync has waited \"", note)
		}
		if strings.HasSuffix(note, " for "+what) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the sync said %q, want one note that it has waited for %s", notes, what)
	}
}

// assertHeardOnly checks that note is all the sync said.
func assertHeardOnly(t *testing.T, h *heard, note string) {
	t.Helper()
	if notes := h.all(); !slices.Equal(notes, []string{note}) {
		t.Errorf("the sync said %q, want %q alone", notes, note)
	}
}

func TestSyncSaysWhatItWaitsFor(t *testing.T) {
	t.Run("the board lock", func(t *testing.T) {
		_, _, a, h := waitingBoard(t)
		holdBoard(t, a)
		var err error
		inFakeTime(t, func() { _, err = a.Sync(context.Background(), SyncOpts{}) })
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBoardBusy {
			t.Fatalf("Sync behind a held board lock = %v, want board-busy", err)
		}
		assertHeardOnly(t, h, "sync has waited 10s for the board's write lock, which another furrow process holds; the wait ends at 30s")
	})

	t.Run("the fetch lock", func(t *testing.T) {
		_, _, a, h := waitingBoard(t)
		local := filepath.Join(a.Dir, localDir)
		if err := ensureLocalDir(a.Dir); err != nil {
			t.Fatal(err)
		}
		l, err := dirlock.Acquire(context.Background(), local, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(l.Release)
		if waited := inFakeTime(t, func() { _, err = a.Sync(context.Background(), SyncOpts{}) }); waited != boardLockWait {
			t.Errorf("Sync behind a held fetch lock came back after %v, want %v", waited, boardLockWait)
		}
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBoardBusy {
			t.Fatalf("Sync behind a held fetch lock = %v, want board-busy", err)
		}
		assertHeardOnly(t, h, "sync has waited 10s for another furrow sync in this checkout to finish its fetch; the wait ends at 30s")
	})

	// The remote is a program that sleeps, as an ssh that stopped answering
	// does; it lets go of git's stderr, which gitrepo's own test holds. What
	// the sync wrote is committed all the same.
	t.Run("the fetch", func(t *testing.T) {
		shortSyncWait(t, &FetchLimit, 400*time.Millisecond)
		git, clone, a, h := waitingBoard(t)
		gittest.RunGit(t, git, clone, "config", "protocol.ext.allow", "always")
		gittest.RunGit(t, git, clone, "remote", "set-url", "origin", "ext::sh -c exec% sleep% 30% 2>/dev/null")
		if _, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{PullOnly: true}); err == nil || !strings.Contains(err.Error(), "Nothing is lost: re-run `furrow sync --pull-only`") {
			t.Errorf("Sync --pull-only with a remote that never answers = %v, want it to name itself as the sync to run again", err)
		}
		p, err := a.Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if !errors.Is(err, gitrepo.ErrStopped) || fe == nil || fe.Kind != core.KindGitFailed || !fe.Retryable ||
			!strings.HasPrefix(fe.Msg, "git fetch from origin was stopped after 400ms") || !strings.Contains(fe.Msg, "Nothing is lost: re-run `furrow sync`") || !strings.HasSuffix(fe.Msg, " fetch origin`, with no limit, first") {
			t.Fatalf("Sync with a remote that never answers = %v (%+v), want a retryable git-failed: the fetch stopped, and the way on", err, fe)
		}
		if !p.Committed || p.Pulled || p.Pushed {
			t.Errorf("progress = %+v, want committed and nothing pulled or pushed", p)
		}
		assertHeard(t, h, "git fetch from origin; it is stopped at 400ms")
	})

	// A push stopped at its limit is not pushed again in the same sync: what
	// stopped answering would keep the next one as long. The limit is what git
	// has to start the hook in: at 400ms the hook had not always run when the
	// push was stopped (t-6grc).
	t.Run("the push", func(t *testing.T) {
		shortSyncWait(t, &PushLimit, 5*time.Second)
		_, clone, a, h := waitingBoard(t)
		pushes := writePrePush(t, clone, "exec sleep 30 </dev/null >/dev/null 2>&1\n")
		p, err := a.Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if !errors.Is(err, gitrepo.ErrStopped) || fe == nil || fe.Kind != core.KindGitFailed || !fe.Retryable ||
			!strings.HasPrefix(fe.Msg, "git push to origin was stopped after 5s") || !strings.Contains(fe.Msg, "This sync's commit is intact here") {
			t.Fatalf("Sync whose pre-push hook never ends = %v (%+v), want a retryable git-failed: the push stopped, and the way on", err, fe)
		}
		if !p.Committed || !p.Pulled || p.Pushed {
			t.Errorf("progress = %+v, want committed and pulled, not pushed", p)
		}
		if n := pushes(); n != 1 {
			t.Errorf("the hook ran for %d pushes, want 1", n)
		}
		assertHeard(t, h, "git push, its pre-push hook included; it is stopped at 5s")
	})
}

// A sync that waits for nothing long says nothing.
func TestAFastSyncSaysNothingOfWaiting(t *testing.T) {
	_, _, a, h := waitingBoard(t)
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if notes := h.all(); len(notes) != 0 {
		t.Errorf("a fast sync said %q, want nothing", notes)
	}
}

// A wait is said once, however long it goes on, and nothing is said once it is
// over: the next line on stderr is the caller's.
func TestAWaitNoteIsNeverSaidAfterItsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &heard{}
		a := &App{Waiting: h.say}
		// wait is one wait of length d: the notes it brought, and those that came
		// after it had ended.
		wait := func(d time.Duration) (during, after int) {
			before := len(h.all())
			stop := a.waitNote("x")
			time.Sleep(d)
			stop()
			ended := len(h.all())
			time.Sleep(2 * WaitNoteAfter)
			return ended - before, len(h.all()) - ended
		}
		for _, c := range []struct {
			length time.Duration
			notes  int
		}{
			{0, 0},
			{WaitNoteAfter - time.Nanosecond, 0},
			{WaitNoteAfter + time.Nanosecond, 1},
			{10 * WaitNoteAfter, 1},
		} {
			if during, after := wait(c.length); during != c.notes || after != 0 {
				t.Errorf("a wait of %v brought %d notes, and %d after it had ended; want %d and 0", c.length, during, after, c.notes)
			}
		}
		// A wait that ends at the instant its note is due: either may come first.
		for range 200 {
			if _, after := wait(WaitNoteAfter); after != 0 {
				t.Fatalf("a note came %d after its wait had ended", after)
			}
		}
	})
}
