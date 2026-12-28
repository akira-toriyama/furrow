package core

import (
	"testing"
	"time"
)

// recLanes is the recommended [epic.lanes] as core's type. The defaults are
// config's, which core cannot import, so the tests here spell them out.
var recLanes = EpicLanes{
	Order:   []string{"active", "shortlist", "someday", "standing", "achieved", "dropped"},
	Default: "someday", Active: "active", Standing: "standing", Done: "achieved",
	Closed: map[string]bool{"achieved": true, "dropped": true},
}

// renamedLanes is a board that kept the six roles and changed every name. A
// rule that passes on recLanes and fails here compares a lane with a name.
var renamedLanes = EpicLanes{
	Order:   []string{"now", "queue", "pool", "keep", "won", "lost"},
	Default: "pool", Active: "now", Standing: "keep", Done: "won",
	Closed: map[string]bool{"won": true, "lost": true},
}

// An epic's state is read off its lane by role, on a board with the
// recommended names and on one that changed them all. A lane the board does
// not name, the empty one included, is open and has no role.
func TestEpicStateIsItsLanesRole(t *testing.T) {
	for _, l := range []EpicLanes{recLanes, renamedLanes} {
		noRole := l.Order[1]
		otherClosed := l.Order[5]
		for _, c := range []struct {
			lane                   string
			open, active, standing bool
		}{
			{l.Default, true, false, false},
			{noRole, true, false, false},
			{l.Active, true, true, false},
			{l.Standing, true, false, true},
			{l.Done, false, false, false},
			{otherClosed, false, false, false},
			{"not-a-lane", true, false, false},
			{"", true, false, false},
		} {
			e := &Epic{Lane: c.lane}
			if e.IsOpen(l) != c.open || e.IsActive(l) != c.active || e.IsStanding(l) != c.standing {
				t.Errorf("%v: lane %q reads open %v, active %v, standing %v; want %v, %v, %v",
					l.Order, c.lane, e.IsOpen(l), e.IsActive(l), e.IsStanding(l), c.open, c.active, c.standing)
			}
		}
	}

	// A board that leaves the standing role out has no standing epic, also
	// among the epics with no lane.
	none := recLanes
	none.Standing = ""
	for _, lane := range []string{"", "standing"} {
		if e := (&Epic{Lane: lane}); e.IsStanding(none) {
			t.Errorf("lane %q is standing on a board with no standing lane", lane)
		}
	}
	// The stamp is not the state: an epic in an open lane is open whatever
	// Closed holds, and one in a closed lane is closed without it.
	at := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	if e := (&Epic{Lane: "someday", Closed: &at}); !e.IsOpen(recLanes) {
		t.Error("an epic in an open lane reads closed because of its Closed stamp")
	}
	if e := (&Epic{Lane: "dropped"}); e.IsOpen(recLanes) {
		t.Error("an epic in a closed lane reads open because it has no Closed stamp")
	}
}

// EnterLane keeps the two records beside the lane: Closed is stamped on the
// way into a closed lane, kept between two closed lanes and cleared on the way
// out; Activated is stamped each time the epic enters the active lane and
// kept everywhere else. A move to the lane the epic is in changes nothing.
func TestEnterLaneKeepsClosedAndActivated(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	at := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	for _, l := range []EpicLanes{recLanes, renamedLanes} {
		otherClosed := l.Order[5]
		e := &Epic{Lane: l.Default}
		is := func(step string, closed, activated *time.Time) {
			t.Helper()
			same := func(a, b *time.Time) bool { return (a == nil) == (b == nil) && (a == nil || a.Equal(*b)) }
			if !same(e.Closed, closed) || !same(e.Activated, activated) {
				t.Errorf("%v: %s: closed %v, activated %v; want %v, %v", l.Order, step, e.Closed, e.Activated, closed, activated)
			}
		}
		t1, t2, t5 := at(1), at(2), at(5)

		e.EnterLane(l, l.Active, t1)
		is("into the active lane", nil, &t1)
		e.EnterLane(l, l.Active, at(9))
		is("into the lane it is in", nil, &t1)
		e.EnterLane(l, l.Done, t2)
		is("into the done lane", &t2, &t1)
		e.EnterLane(l, otherClosed, at(3))
		is("between two closed lanes", &t2, &t1)
		e.EnterLane(l, l.Default, at(4))
		is("back into an open lane", nil, &t1)
		e.EnterLane(l, l.Active, t5)
		is("into the active lane again", nil, &t5)
		e.EnterLane(l, l.Standing, at(6))
		is("into the standing lane", nil, &t5)
		if e.Lane != l.Standing {
			t.Errorf("%v: lane = %q, want %q", l.Order, e.Lane, l.Standing)
		}
	}

	// "Stamped when it carries none" is the whole rule for a closed lane: an
	// epic that reached one with no stamp (a hand edit, a merge) is stamped by
	// its next move into a closed lane, from another closed lane too.
	e := &Epic{Lane: "dropped"}
	e.EnterLane(recLanes, "achieved", t0)
	if e.Closed == nil || !e.Closed.Equal(t0) {
		t.Errorf("a closed epic with no stamp, moved to another closed lane: closed = %v, want this move's instant", e.Closed)
	}
}
