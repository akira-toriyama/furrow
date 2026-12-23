package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An anchor move shifts whichever dates a follower carries by the same calendar
// days, each on its own wall clock across a DST change, and the row of `moves`
// has the side the task has.
func TestAnchorMoveShiftsStartAndDueAlike(t *testing.T) {
	ny := mustLoadZone(t, "America/New_York")
	a, _ := newAppWith(at(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)), zone(ny))
	epic := mustEpic(t, a, "epic", EpicAddOpts{Anchor: "2026-10-25"})
	in := func(mo time.Month, d, h, m, s int) time.Time { return time.Date(2026, mo, d, h, m, s, 0, ny) }

	// DST ends in New York on 2026-11-01, between the two days.
	cases := []struct {
		name       string
		start, due string
		wantStart  time.Time
		wantDue    time.Time
	}{
		{"a bare start alone", "2026-10-20", "", in(11, 3, 0, 0, 0), time.Time{}},
		{"a timed start alone", "2026-10-20T09:15", "", in(11, 3, 9, 15, 0), time.Time{}},
		{"a due alone", "", "2026-10-24T13:20", time.Time{}, in(11, 7, 13, 20, 0)},
		{"bare dates", "2026-10-20", "2026-10-24", in(11, 3, 0, 0, 0), in(11, 7, 23, 59, 59)},
		{"timed dates", "2026-10-20T09:15", "2026-10-24T21:30", in(11, 3, 9, 15, 0), in(11, 7, 21, 30, 0)},
		{"one instant", "2026-10-24T21:30", "2026-10-24T21:30", in(11, 7, 21, 30, 0), in(11, 7, 21, 30, 0)},
	}
	before := map[string]*core.Task{}
	ids := make([]string, len(cases))
	for i, c := range cases {
		tk := mustAdd(t, a, c.name, AddOpts{Epic: epic, Start: c.start, Due: c.due, Follows: epic})
		ids[i], before[tk.ID] = tk.ID, stored(t, a, tk.ID)
	}

	_, _, plan, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-11-08")})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Days != 14 || len(plan.Moves) != len(cases) {
		t.Fatalf("plan = %+v; want +14d and %d rows", plan, len(cases))
	}
	rows := map[string]TaskMove{}
	for _, m := range plan.Moves {
		rows[m.ID] = m
	}
	for i, c := range cases {
		was, now, row := before[ids[i]], stored(t, a, ids[i]), rows[ids[i]]
		if !isAt(now.Start, c.wantStart) || !isAt(now.Due, c.wantDue) {
			t.Errorf("%s: start %s, due %s; want %s, %s", c.name, whenIn(now.Start, ny), whenIn(now.Due, ny), whenIn(&c.wantStart, ny), whenIn(&c.wantDue, ny))
		}
		for _, side := range []struct {
			name     string
			move     *DateMove
			from, to *time.Time
		}{{"start_move", row.StartMove, was.Start, now.Start}, {"due_move", row.DueMove, was.Due, now.Due}} {
			switch {
			case side.from == nil && side.move != nil:
				t.Errorf("%s: %s = %+v for a date the task does not carry", c.name, side.name, side.move)
			case side.from != nil && (side.move == nil || !side.move.From.Equal(*side.from) || !side.move.To.Equal(*side.to)):
				t.Errorf("%s: %s = %+v; want %s → %s", c.name, side.name, side.move, whenIn(side.from, ny), whenIn(side.to, ny))
			}
		}
	}

	// And back: the same days the other way land on the dates they left.
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-10-25")}); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		was, now := before[ids[i]], stored(t, a, ids[i])
		if !sameInstant(now.Start, was.Start) || !sameInstant(now.Due, was.Due) {
			t.Errorf("%s moved back: start %s, due %s; want %s, %s", c.name, whenIn(now.Start, ny), whenIn(now.Due, ny), whenIn(was.Start, ny), whenIn(was.Due, ny))
		}
	}
}

// A follower in the done lane keeps its start as it keeps its due.
func TestAnchorMoveKeepsADoneFollowersStart(t *testing.T) {
	a, _, epic, _, _, _, _ := anchorFixture(t)
	begun := mustAdd(t, a, "begun", AddOpts{Epic: epic, Start: "2026-10-01", Follows: epic})
	if _, _, err := a.moveOne(begun.ID, a.Cfg.DoneLane); err != nil {
		t.Fatal(err)
	}
	_, _, plan, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-11-28")})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan.Kept, begun.ID) {
		t.Errorf("kept = %v; want %s in it", plan.Kept, begun.ID)
	}
	if got := stored(t, a, begun.ID); !isAt(got.Start, sod(2026, 10, 1)) {
		t.Errorf("start = %s; want 2026-10-01 kept", whenOf(got.Start))
	}
}

// A day that skips an hour can put a start after a due that stood behind it:
// 02:45 lands on 03:45 and 03:00 stays 03:00. The start then takes the due's
// instant, so a move never leaves a pair no write may leave.
func TestAnchorMoveNeverLeavesAStartAfterItsDue(t *testing.T) {
	ny := mustLoadZone(t, "America/New_York")
	a, _ := newAppWith(at(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)), zone(ny))
	epic := mustEpic(t, a, "epic", EpicAddOpts{Anchor: "2026-03-01"})
	// DST starts in New York on 2026-03-08 at 02:00.
	crossing := mustAdd(t, a, "crossing", AddOpts{Epic: epic, Start: "2026-03-01T02:45", Due: "2026-03-01T03:00", Follows: epic})
	apart := mustAdd(t, a, "apart", AddOpts{Epic: epic, Start: "2026-03-01T02:45", Due: "2026-03-01T04:00", Follows: epic})
	// A pair a merge left crossed is not this write's to mend: it keeps its
	// distance.
	crossed := mustAdd(t, a, "crossed", AddOpts{Epic: epic, Start: "2026-03-01T10:00", Due: "2026-03-01T12:00", Follows: epic})
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	merged, _ := idx.Find(crossed.ID)
	merged.Start = ptr(time.Date(2026, 3, 2, 10, 0, 0, 0, ny))
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}

	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-03-08")}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id         string
		start, due time.Time
	}{
		{crossing.ID, time.Date(2026, 3, 8, 3, 0, 0, 0, ny), time.Date(2026, 3, 8, 3, 0, 0, 0, ny)},
		{apart.ID, time.Date(2026, 3, 8, 3, 45, 0, 0, ny), time.Date(2026, 3, 8, 4, 0, 0, 0, ny)},
		{crossed.ID, time.Date(2026, 3, 9, 10, 0, 0, 0, ny), time.Date(2026, 3, 8, 12, 0, 0, 0, ny)},
	} {
		got := stored(t, a, c.id)
		if !isAt(got.Start, c.start) || !isAt(got.Due, c.due) {
			t.Errorf("%s: start %s, due %s; want %s, %s", got.Title, whenIn(got.Start, ny), whenIn(got.Due, ny), c.start, c.due)
		}
	}
}

// A start the move would carry past the years a shard can hold refuses the
// whole move, naming the start.
func TestAnchorMoveRefusesAStartPastYear9999(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 9, 27, 3, 0, 0, 0, time.UTC)), zone(time.UTC))
	epic := mustEpic(t, a, "far", EpicAddOpts{Anchor: "9999-12-20"})
	edge := mustAdd(t, a, "edge", AddOpts{Epic: epic, Start: "9999-12-25", Follows: epic})
	_, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("9999-12-30")})
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != core.CodeValidation || ce.Subject != edge.ID ||
		!strings.Contains(ce.Msg, "moving "+edge.ID+"'s start by +10d lands in year 10000 (UTC), outside the 1..9999 a start can hold") {
		t.Fatalf("got %v", err)
	}
	if got := stored(t, a, edge.ID); !sameInstant(got.Start, edge.Start) {
		t.Errorf("a refused move wrote the start: %s", got.Start)
	}
}

// The pointer needs one date, either one, as the write leaves the task; clearing
// one date keeps the pointer while the other stays, and drops it with the last.
func TestFollowsNeedsOneDateOfEither(t *testing.T) {
	a, _, epic, _, _, _, _ := anchorFixture(t)
	add := func(title, start, due, follows string) *core.Task {
		t.Helper()
		return mustAdd(t, a, title, AddOpts{Epic: epic, Start: start, Due: due, Follows: follows})
	}
	for _, c := range []struct {
		name                string
		start, due, follows string
		set                 SetOpts
		want                string // the pointer after the set; "refused" for exit 2
	}{
		{"a start alone", "2026-11-01", "", "", SetOpts{Follows: &epic}, epic},
		{"a start in the same write", "", "", "", SetOpts{Follows: &epic, Start: ptr("2026-11-01")}, epic},
		{"no date", "", "", "", SetOpts{Follows: &epic}, "refused"},
		{"the due cleared, a start left", "2026-11-01", "2026-11-07", "", SetOpts{Follows: &epic, ClearDue: true}, epic},
		{"the due cleared, a start given", "", "2026-11-07", "", SetOpts{Follows: &epic, ClearDue: true, Start: ptr("2026-11-01")}, epic},
		{"the only due cleared", "", "2026-11-07", "", SetOpts{Follows: &epic, ClearDue: true}, "refused"},
		{"the start cleared, a due left", "2026-11-01", "2026-11-07", "", SetOpts{Follows: &epic, ClearStart: true}, epic},
		{"the only start cleared", "2026-11-01", "", "", SetOpts{Follows: &epic, ClearStart: true}, "refused"},
		{"clear-due of a follower with a start", "2026-11-01", "2026-11-07", epic, SetOpts{ClearDue: true}, epic},
		{"clear-start of a follower with a due", "2026-11-01", "2026-11-07", epic, SetOpts{ClearStart: true}, epic},
		{"clear-start of a follower with a start alone", "2026-11-01", "", epic, SetOpts{ClearStart: true}, ""},
		{"clear-due of a follower with a due alone", "", "2026-11-07", epic, SetOpts{ClearDue: true}, ""},
		{"both cleared", "2026-11-01", "2026-11-07", epic, SetOpts{ClearStart: true, ClearDue: true}, ""},
		{"the due swapped for a start", "", "2026-11-07", epic, SetOpts{ClearDue: true, Start: ptr("2026-11-01")}, epic},
	} {
		// One id and several are two paths to one answer.
		for _, bulk := range []bool{false, true} {
			tk := add(c.name, c.start, c.due, c.follows)
			ids, other := []string{tk.ID}, (*core.Task)(nil)
			var err error
			if bulk {
				other = add(c.name+" (2)", "2026-11-01", "2026-11-07", c.follows)
				ids = append(ids, other.ID)
				_, _, err = a.SetMany(ids, c.set)
			} else {
				_, _, _, err = a.Set(tk.ID, c.set)
			}
			got := stored(t, a, tk.ID)
			if c.want != "refused" {
				if err != nil || got.Follows != c.want {
					t.Errorf("%s (bulk %t): follows %q, %v; want %q", c.name, bulk, got.Follows, err, c.want)
				}
				continue
			}
			var ce *core.Error
			if !errors.As(err, &ce) || ce.Code != core.CodeValidation {
				t.Errorf("%s (bulk %t): got %v; want a validation refusal", c.name, bulk, err)
				continue
			}
			if d, _ := ce.Details.(map[string]any); d == nil || !slices.Equal(d["undated"].([]string), []string{tk.ID}) {
				t.Errorf("%s (bulk %t): details = %v; want undated [%s]", c.name, bulk, ce.Details, tk.ID)
			}
			if got.Follows != "" || !sameInstant(got.Start, tk.Start) || !sameInstant(got.Due, tk.Due) {
				t.Errorf("%s (bulk %t): a refused write landed: %+v", c.name, bulk, got)
			}
			if other != nil && stored(t, a, other.ID).Follows != "" {
				t.Errorf("%s: the batch wrote the task that could follow", c.name)
			}
		}
	}

	if _, err := a.Add("no date", AddOpts{Epic: epic, Follows: epic}); err == nil || !strings.Contains(err.Error(), "--follows needs a --due or a --start") {
		t.Errorf("add --follows with no date: %v", err)
	}
}
