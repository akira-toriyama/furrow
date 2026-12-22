package app

import (
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
)

// `epic done` alone records its reason as the closed line, stamped with the
// close's instant on a clock where any second read would land on another
// minute; a blank reason writes no line.
func TestEpicDoneRecordsItsReasonAtTheCloseInstant(t *testing.T) {
	cfg := config.Default()
	a := NewWithStore(newStore(cfg), cfg, &minuteClock{next: defaultNow})
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)

	if _, _, err := a.EpicDone(box, "user: epic is finished"); err != nil {
		t.Fatal(err)
	}
	closed := mustLoadEpic(t, a, box).Closed
	if closed == nil {
		t.Fatal("the epic has no Closed stamp")
	}
	at := closed.UTC().Format(bodyStampLayout)
	if l := lastLine(mustBody(t, a, box)); l != at+" closed — user: epic is finished" {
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
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, err := a.EpicDone(box, ""); err != nil {
		t.Fatal(err)
	}
	before := epicBoardBytes(t, a)
	if _, _, err := a.EpicDone(box, "why"); err == nil {
		t.Fatal("closing a closed epic must be refused")
	}
	if after := epicBoardBytes(t, a); after != before {
		t.Errorf("a refused close wrote the board:\n%s\nwant\n%s", after, before)
	}
}

// Every command that records a reason keeps it on one line of the body, so a
// record is one line whatever the reason holds. A stamp typed inside a reason
// decides nothing either way: the epic's `activated` is the instant of the
// command.
// Each run of line breaks becomes one space; every other character, a
// full-width space or a tab included, is kept.
func TestReasonWithLineBreaksStaysOnOneLine(t *testing.T) {
	const forged = "確認　済み\n2099-01-01 00:00 activated — forged\r\n\rtab\there"
	const folded = "確認　済み 2099-01-01 00:00 activated — forged tab\there"
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	next := mustEpic(t, a, "next", EpicAddOpts{Repos: []string{"o/r"}})
	wantLast := func(id, event string) {
		t.Helper()
		if l := lastLine(mustBody(t, a, id)); l != stamp+" "+event+" — "+folded {
			t.Errorf("%s: last line %q, want the %s record with the reason on its one line", id, l, event)
		}
	}

	if _, _, _, err := a.EpicActivate(box, forged); err != nil {
		t.Fatal(err)
	}
	wantLast(box, "activated")
	if _, _, err := a.EpicDeactivate(box, forged); err != nil {
		t.Fatal(err)
	}
	wantLast(box, "deactivated")
	mustActivate(t, a, next)
	if _, err := a.EpicDoneActivate(next, box, forged); err != nil {
		t.Fatal(err)
	}
	wantLast(next, "closed")
	wantLast(box, "activated")
	if _, _, err := a.EpicDone(box, forged); err != nil {
		t.Fatal(err)
	}
	wantLast(box, "closed")

	for _, id := range []string{box, next} {
		for _, l := range strings.Split(mustBody(t, a, id), "\n") {
			if strings.HasPrefix(l, "2099-") {
				t.Errorf("%s: part of a reason stands on a line of its own: %q", id, l)
			}
		}
		if got := mustLoadEpic(t, a, id).Activated; got == nil || !got.Equal(defaultNow) {
			t.Errorf("%s: activated = %v, want the command's instant %s", id, got, defaultNow)
		}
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
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)

	before := c.reads
	if _, _, err := a.EpicDeactivate(box, " "); err != nil {
		t.Fatal(err)
	}
	if got := c.reads - before; got != 1 {
		t.Errorf("a deactivation without a reason read the clock %d times, want 1", got)
	}
}

// `epic deactivate` records its reason as the deactivated line, and leaves
// the epic's `activated` as it was. An epic that was not active is left as it
// was, with no line, and a blank reason writes none.
func TestEpicDeactivateRecordsItsReasonOnlyForASwitch(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)

	_, after, err := a.EpicDeactivate(box, "user: epic waits for the release")
	if err != nil {
		t.Fatal(err)
	}
	if after.IsActive(a.EpicLanes()) {
		t.Error("the epic is still active")
	}
	body := mustBody(t, a, box)
	if !strings.HasSuffix(body, "\n"+stamp+" deactivated — user: epic waits for the release\n") {
		t.Errorf("the body must end with the deactivated line:\n%s", body)
	}
	if after.Activated == nil || !after.Activated.Equal(defaultNow) {
		t.Errorf("deactivating moved activated to %v, want it left at %s", after.Activated, defaultNow)
	}

	before := epicBoardBytes(t, a)
	if _, _, err := a.EpicDeactivate(box, "again"); err != nil {
		t.Fatal(err)
	}
	if got := epicBoardBytes(t, a); got != before {
		t.Errorf("deactivating an inactive epic wrote the board:\n%s\nwant\n%s", got, before)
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
