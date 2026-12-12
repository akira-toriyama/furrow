package app

import (
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/config"
)

// `epic done` alone records its reason as the closed line, stamped with the
// close's instant on a clock where any second read would land on another
// minute; a blank reason writes no line.
func TestEpicDoneRecordsItsReasonAtTheCloseInstant(t *testing.T) {
	cfg := config.Default()
	a := NewWithStore(newStore(cfg), cfg, &minuteClock{next: defaultNow})
	box := mustEpic(t, a, "box", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)

	if _, _, err := a.EpicDone(box, "user: box is finished"); err != nil {
		t.Fatal(err)
	}
	closed := mustLoadEpic(t, a, box).Closed
	if closed == nil {
		t.Fatal("the box has no Closed stamp")
	}
	at := closed.UTC().Format(switchStampLayout)
	if l := lastLine(mustBody(t, a, box)); l != at+" closed — user: box is finished" {
		t.Errorf("closed line %q, want it stamped %s, the Closed instant", l, at)
	}

	quiet := mustEpic(t, a, "quiet", EpicAddOpts{Repos: []string{"o/r"}})
	before := mustBody(t, a, quiet)
	if _, _, err := a.EpicDone(quiet, "  "); err != nil {
		t.Fatal(err)
	}
	if got := mustBody(t, a, quiet); got != before {
		t.Errorf("a blank reason wrote the body:\n%q\nwant\n%q", got, before)
	}
}

// The reason is recorded after the already-closed refusal is judged, so a
// refused close leaves every shard and body as it was.
func TestEpicDoneRefusedWritesNoReason(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "box", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, err := a.EpicDone(box, ""); err != nil {
		t.Fatal(err)
	}
	before := epicBoardBytes(t, a)
	if _, _, err := a.EpicDone(box, "why"); err == nil {
		t.Fatal("closing a closed box must be refused")
	}
	if after := epicBoardBytes(t, a); after != before {
		t.Errorf("a refused close wrote the board:\n%s\nwant\n%s", after, before)
	}
}

// countingClock answers one instant and counts the reads.
type countingClock struct {
	at    time.Time
	reads int
}

func (c *countingClock) Now() time.Time { c.reads++; return c.at }

// Without a reason, deactivate reads the clock once, for the shard's stamp,
// as it did before it took a reason: on a clock that moves per read, a second
// read would change the stored `updated`.
func TestEpicDeactivateWithoutReasonReadsTheClockOnce(t *testing.T) {
	cfg := config.Default()
	c := &countingClock{at: defaultNow}
	a := NewWithStore(newStore(cfg), cfg, c)
	box := mustEpic(t, a, "box", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)

	before := c.reads
	if _, _, err := a.EpicDeactivate(box, " "); err != nil {
		t.Fatal(err)
	}
	if got := c.reads - before; got != 1 {
		t.Errorf("a deactivation without a reason read the clock %d times, want 1", got)
	}
}

// `epic deactivate` records its reason as the deactivated line, which the
// activation log does not read. A box that was not active is left as it was,
// with no line, and a blank reason writes none.
func TestEpicDeactivateRecordsItsReasonOnlyForASwitch(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "box", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)

	_, after, err := a.EpicDeactivate(box, "user: box waits for the release")
	if err != nil {
		t.Fatal(err)
	}
	if after.Active {
		t.Error("the box is still active")
	}
	body := mustBody(t, a, box)
	if !strings.HasSuffix(body, "\n"+stamp+" deactivated — user: box waits for the release\n") {
		t.Errorf("the body must end with the deactivated line:\n%s", body)
	}
	if switchLineRe.MatchString(lastLine(body)) {
		t.Errorf("the deactivated line must not read as an activation: %q", lastLine(body))
	}

	before := epicBoardBytes(t, a)
	if _, _, err := a.EpicDeactivate(box, "again"); err != nil {
		t.Fatal(err)
	}
	if got := epicBoardBytes(t, a); got != before {
		t.Errorf("deactivating an inactive box wrote the board:\n%s\nwant\n%s", got, before)
	}

	mustActivate(t, a, box)
	prior := mustBody(t, a, box)
	if _, _, err := a.EpicDeactivate(box, ""); err != nil {
		t.Fatal(err)
	}
	if got := mustBody(t, a, box); got != prior {
		t.Errorf("a blank reason wrote the body:\n%q\nwant\n%q", got, prior)
	}
}
