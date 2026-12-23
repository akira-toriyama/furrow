package app

import (
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
)

// zonedClock reports its instant in its own zone, as a Clock other than
// core.SystemClock may.
type zonedClock struct{ t time.Time }

func (c zonedClock) Now() time.Time { return c.t }

// An activation is recorded in UTC whatever zone the Clock reports or the
// machine runs in: the shard's `activated` is the instant, and the body line
// — whose stamp carries no zone suffix — is its UTC wall clock, so lines
// written on different machines read alike (t-8gmb). The machine zone is
// moved off UTC because CI runners sit in UTC, where a stamp written in local
// time would pass.
func TestActivationIsRecordedInUTC(t *testing.T) {
	orig := time.Local
	time.Local = time.FixedZone("EST", -5*60*60)
	t.Cleanup(func() { time.Local = orig })
	cfg := config.Default()
	now := time.Date(2026, 6, 25, 19, 0, 0, 0, jst)
	a := NewWithStore(newStore(cfg), cfg, zonedClock{t: now})
	e, err := a.EpicAdd("epic", EpicAddOpts{Repos: []string{"me/r1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := epicActivate(a, e.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := lastLine(mustBody(t, a, e.ID)); got != "2026-06-25 10:00 someday → active" {
		t.Errorf("body line = %q, want the UTC wall clock 2026-06-25 10:00 (19:00 JST)", got)
	}
	got := mustLoadEpic(t, a, e.ID).Activated
	if got == nil || !got.Equal(now) || got.Location() != time.UTC {
		t.Errorf("activated = %v, want %s in UTC", got, now.UTC())
	}
}
