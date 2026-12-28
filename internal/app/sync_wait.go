// What a sync waits for, and for how long: its waits say what they wait for
// once they have lasted, and its fetch and push are stopped at a limit. A sync
// once waited minutes in silence, and the reader could not tell a stuck sync
// from a slow one (t-es53).

package app

import (
	"fmt"
	"sync"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// WaitNoteAfter is how long a wait of a sync lasts before it says so: one
// note on stderr (App.Waiting) naming the board lock, the fetch lock, the
// fetch or the push, and the seconds it has waited. A fast sync says nothing:
// a write holds the board lock for milliseconds and a sync's turn for as long
// as its commit and rebase take, and a board's fetch or push takes a few
// seconds. A var so tests can shorten it.
var WaitNoteAfter = 10 * time.Second

// FetchLimit is how long a sync's `git fetch` may run before it is stopped
// (gitrepo.Fetch), and the sync fails git-failed, retryable. A fetch only
// talks to the remote, and a board's takes seconds (2s for projects'), so one
// still running a minute later has most likely stopped answering: an ssh that
// did held one sync for 8 minutes, and five more behind it (t-es53). A var so
// tests can shorten it.
var FetchLimit = time.Minute

// PushLimit is FetchLimit for `git push`. It is ten times as long because the
// push runs the pre-push hook, whose length is the board owner's: projects'
// lint hook takes 2s, and a slow one should still finish. A push stopped there
// leaves this sync's commits intact, and a re-run sends them. A var so tests
// can shorten it.
var PushLimit = 10 * time.Minute

// afterStop is err, a fetch or a push the limit stopped, with the way on after
// its message: what gitrepo says is why it stopped, and only the sync knows
// what it leaves behind.
func afterStop(err error, way string) error {
	fe := core.AsError(err)
	if fe == nil {
		return err
	}
	c := *fe
	c.Msg += ". " + way
	return fmt.Errorf("%w: %w", gitrepo.ErrStopped, &c)
}

// waitNote starts the clock on one wait of a sync: once it has lasted
// WaitNoteAfter, App.Waiting is told what it waits for, once. The returned
// stop ends it; nothing is told after stop returns, so the caller's next line
// on stderr cannot cross the note. With no App.Waiting it does nothing.
func (a *App) waitNote(what string) (stop func()) {
	say := a.Waiting
	if say == nil {
		return func() {}
	}
	start := time.Now()
	var mu sync.Mutex
	stopped := false
	t := time.AfterFunc(WaitNoteAfter, func() {
		mu.Lock()
		defer mu.Unlock()
		if !stopped {
			say(fmt.Sprintf("sync has waited %s for %s", core.SpokenDuration(time.Since(start).Round(time.Second)), what))
		}
	})
	return func() {
		t.Stop()
		mu.Lock()
		stopped = true
		mu.Unlock()
	}
}
