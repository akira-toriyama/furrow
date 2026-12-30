package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/recur"
)

// sod and eod are the two ends of a JST day as a bare date binds them.
func sod(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, jst) }
func eod(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 23, 59, 59, 0, jst) }

func jstAt(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, jst)
}

func mustLoadZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// closeAt closes the task at an instant and returns the series report and the
// occurrence the close minted — an empty task when the series ended, which
// rep.Created says, so a test that expected one fails on its dates rather than
// on a nil.
func closeAt(t *testing.T, a *App, id string, at time.Time) (*RepeatReport, *core.Task) {
	t.Helper()
	a.Clock = &fixedClock{t: at.UTC()}
	_, rep, err := a.moveOne(id, a.Cfg.DoneLane)
	if err != nil {
		t.Fatalf("close %s: %v", id, err)
	}
	if rep == nil {
		t.Fatalf("close %s: no series report", id)
	}
	if rep.Created == nil {
		return rep, &core.Task{}
	}
	return rep, stored(t, a, *rep.Created)
}

func isAt(got *time.Time, want time.Time) bool {
	if want.IsZero() {
		return got == nil
	}
	return got != nil && got.Equal(want)
}

func whenOf(x *time.Time) string { return whenIn(x, jst) }

func whenIn(x *time.Time, loc *time.Location) string {
	if x == nil {
		return "none"
	}
	return x.In(loc).Format(time.RFC3339)
}

// A task that repeats on its start alone: a close mints the next occurrence
// with a start and no due, counted the way a series of dues is — a bare date
// settles its whole day, a timed one the instant.
func TestASeriesOfStartDatesAdvancesItsStart(t *testing.T) {
	cases := []struct {
		name            string
		bindAt          time.Time
		start, rule     string
		snooze          string
		closeAt         time.Time
		want            time.Time // the next start; zero when the series ends
		lapsed          int
		completed       bool
		settled         time.Time // zero = null
		wantAnchorStart time.Time
	}{
		{"closed before its start: the next slot, nothing lapsed", jstAt(2027, 1, 5, 12, 0),
			"2027-01-20", "monthly", "", jstAt(2027, 1, 10, 9, 0), sod(2027, 2, 20), 0, false, time.Time{}, sod(2027, 1, 20)},
		{"closed on its day", jstAt(2027, 1, 5, 12, 0),
			"2027-01-20", "monthly", "", jstAt(2027, 1, 20, 15, 0), sod(2027, 2, 20), 0, false, time.Time{}, sod(2027, 1, 20)},
		{"closed two months late: the slots between lapsed", jstAt(2027, 1, 5, 12, 0),
			"2027-01-20", "monthly", "", jstAt(2027, 3, 25, 10, 0), sod(2027, 4, 20), 2, false, eod(2027, 3, 25), sod(2027, 1, 20)},
		{"a late close settles its own day: that day's slot is neither minted nor counted", jstAt(2026, 9, 10, 8, 0),
			"2026-09-10", "daily", "", jstAt(2026, 9, 12, 10, 0), sod(2026, 9, 13), 1, false, eod(2026, 9, 12), sod(2026, 9, 10)},
		{"a start pushed to a clock still settles its day", jstAt(2026, 9, 10, 8, 0),
			"2026-09-10", "daily", "2026-09-11T17:20", jstAt(2026, 9, 11, 9, 0), sod(2026, 9, 12), 0, false, time.Time{}, sod(2026, 9, 10)},
		{"a timed start closed early keeps tomorrow's slot", jstAt(2026, 9, 10, 7, 0),
			"2026-09-10T09:00", "daily", "", jstAt(2026, 9, 10, 8, 0), jstAt(2026, 9, 11, 9, 0), 0, false, time.Time{}, jstAt(2026, 9, 10, 9, 0)},
		{"a timed start closed late counts the slots that passed", jstAt(2026, 9, 10, 7, 0),
			"2026-09-10T09:00", "daily", "", jstAt(2026, 9, 11, 16, 0), jstAt(2026, 9, 12, 9, 0), 1, false, time.Time{}, jstAt(2026, 9, 10, 9, 0)},
		{"the last slot: the series ends and says what lapsed", jstAt(2026, 9, 11, 8, 0),
			"2026-09-11", "daily until 2026-09-13", "", jstAt(2026, 9, 15, 17, 0), time.Time{}, 2, true, eod(2026, 9, 15), sod(2026, 9, 11)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newRepeatApp(c.bindAt.UTC())
			task := mustAdd(t, a, "見直し", AddOpts{Start: c.start, Repeat: c.rule})
			if task.Due != nil || !isAt(task.RepeatAnchor, c.wantAnchorStart) {
				t.Fatalf("bound: due %s, anchor %s; want no due and the anchor on the start %s",
					whenOf(task.Due), whenOf(task.RepeatAnchor), c.wantAnchorStart.Format(time.RFC3339))
			}
			if c.snooze != "" {
				moved, _, _, err := a.Set(task.ID, SetOpts{Start: &c.snooze})
				if err != nil {
					t.Fatalf("moving the start alone: %v", err)
				}
				if !isAt(moved.RepeatAnchor, c.wantAnchorStart) {
					t.Fatalf("--start alone moved the anchor to %s", whenOf(moved.RepeatAnchor))
				}
			}
			rep, next := closeAt(t, a, task.ID, c.closeAt)
			if rep.Completed != c.completed || (rep.Created == nil) != c.completed {
				t.Fatalf("completed = %v with occurrence %v, want completed = %v", rep.Completed, rep.Created, c.completed)
			}
			if rep.Due != nil || !isAt(rep.Start, c.want) {
				t.Errorf("report: start %s, due %s; want start %s and no due", whenOf(rep.Start), whenOf(rep.Due), c.want.Format(time.RFC3339))
			}
			if rep.Skipped != c.lapsed {
				t.Errorf("lapsed = %d, want %d", rep.Skipped, c.lapsed)
			}
			if !isAt(rep.Settled, c.settled) {
				t.Errorf("settled = %s, want %v", whenOf(rep.Settled), c.settled)
			}
			if rep.Created == nil {
				return
			}
			if next.Due != nil || !isAt(next.Start, c.want) {
				t.Errorf("the next occurrence: start %s, due %s; want start %s alone", whenOf(next.Start), whenOf(next.Due), c.want.Format(time.RFC3339))
			}
			if next.Repeat == "" || !isAt(next.RepeatAnchor, c.wantAnchorStart) {
				t.Errorf("the next occurrence carries rule %q from %s; want the series' own anchor", next.Repeat, whenOf(next.RepeatAnchor))
			}
			if closed := stored(t, a, task.ID); closed.Repeat != "" || closed.Start == nil {
				t.Errorf("the closed occurrence: rule %q, start %s; want the rule handed on and its start kept", closed.Repeat, whenOf(closed.Start))
			}
		})
	}
}

// America/Santiago has no 00:00 on 2026-09-06: the day begins at 01:00. A
// series of bare start dates lands on that day's first instant and is back on
// midnight the day after, whether it passes the day or is bound on it.
func TestASeriesOfStartDatesOnADayWithNoMidnight(t *testing.T) {
	scl := mustLoadZone(t, "America/Santiago")
	day := func(d int) time.Time { return dayStart(2026, 9, d, scl) }
	if got := day(6).In(scl).Format("2006-01-02T15:04"); got != "2026-09-06T01:00" {
		t.Fatalf("the fixture's day begins at %s, want 01:00", got)
	}
	open := func(start string) (*App, string) {
		a, _ := newAppWith(at(time.Date(2026, 9, 3, 15, 0, 0, 0, time.UTC)), zone(scl))
		return a, mustAdd(t, a, "riego", AddOpts{Start: start, Repeat: "daily"}).ID
	}

	t.Run("passing the day, one close a day", func(t *testing.T) {
		a, id := open("2026-09-04")
		for d := 4; d <= 7; d++ {
			rep, next := closeAt(t, a, id, time.Date(2026, 9, d, 12, 0, 0, 0, scl))
			if !isAt(next.Start, day(d+1)) || rep.Skipped != 0 || rep.Settled != nil {
				t.Fatalf("closed on the %dth: next start %s, lapsed %d, settled %v; want %s, 0, null",
					d, whenIn(next.Start, scl), rep.Skipped, rep.Settled, day(d+1).In(scl).Format(time.RFC3339))
			}
			id = next.ID
		}
	})
	t.Run("closed late across the day", func(t *testing.T) {
		a, id := open("2026-09-04")
		rep, next := closeAt(t, a, id, time.Date(2026, 9, 8, 12, 0, 0, 0, scl))
		if !isAt(next.Start, day(9)) || rep.Skipped != 3 {
			t.Errorf("next start %s, lapsed %d; want the 9th and the 5th, 6th and 7th lapsed", whenIn(next.Start, scl), rep.Skipped)
		}
	})
	t.Run("closed late on the day", func(t *testing.T) {
		a, id := open("2026-09-04")
		rep, next := closeAt(t, a, id, time.Date(2026, 9, 6, 12, 0, 0, 0, scl))
		if !isAt(next.Start, day(7)) || rep.Skipped != 1 || !isAt(rep.Settled, dayEnd(2026, 9, 6, scl)) {
			t.Errorf("next start %s, lapsed %d, settled %v; want the 7th, the 5th lapsed, and the 6th settled", whenIn(next.Start, scl), rep.Skipped, rep.Settled)
		}
	})
	t.Run("bound on the day", func(t *testing.T) {
		a, id := open("2026-09-06")
		// Late in the day: a series read as a timed 01:00 would hand out the
		// 7th at 01:00, and one that settled an instant would count nothing.
		rep, next := closeAt(t, a, id, time.Date(2026, 9, 6, 23, 0, 0, 0, scl))
		if !isAt(next.Start, day(7)) || rep.Skipped != 0 {
			t.Errorf("next start %s, lapsed %d; want midnight of the 7th", whenIn(next.Start, scl), rep.Skipped)
		}
		if got := whenIn(next.Start, scl); got != "2026-09-07T00:00:00-03:00" {
			t.Errorf("the 7th starts at %s, want 00:00:00 — the anchor's 01:00 is not the series' clock", got)
		}
	})
}

// The bare date a start binds and the one recur reads back are one instant, on
// the days a zone skips its midnight too: a series bound there has to be told
// as a bare-date one.
func TestABareStartIsRecursDayStart(t *testing.T) {
	for _, c := range []struct {
		zone    string
		y, m, d int
		begins  string // the clock the day begins at
	}{
		{"America/Santiago", 2026, 9, 6, "01:00"}, {"America/Havana", 2026, 3, 8, "01:00"}, {"Atlantic/Azores", 2026, 3, 29, "01:00"},
		{"Asia/Beirut", 2026, 3, 29, "01:00"}, {"Africa/Cairo", 2026, 4, 24, "01:00"},
		{"Asia/Tokyo", 2027, 1, 20, "00:00"}, {"America/New_York", 2027, 3, 14, "00:00"},
		// Where the zone shows its midnight twice, the day begins at the first
		// pass: time.Date alone names the second east of UTC.
		{"Asia/Amman", 2021, 10, 29, "00:00"},
	} {
		loc := mustLoadZone(t, c.zone)
		if got := dayStart(c.y, time.Month(c.m), c.d, loc).In(loc).Format("15:04"); got != c.begins {
			t.Fatalf("%s %d-%02d-%02d begins at %s, want %s — the fixture is wrong", c.zone, c.y, c.m, c.d, got, c.begins)
		}
		for off := -1; off <= 1; off++ {
			day := time.Date(c.y, time.Month(c.m), c.d+off, 0, 0, 0, 0, time.UTC)
			start := dayStart(day.Year(), day.Month(), day.Day(), loc)
			if !recur.DayStarts.Bare(start, loc) {
				t.Errorf("%s %s: a bare start binds %s, which recur does not read as the start of a day",
					c.zone, day.Format(dueDateLayout), start.In(loc).Format(time.RFC3339))
			}
			if recur.DayStarts.Bare(start.Add(time.Second), loc) || recur.DayStarts.Bare(start.Add(-time.Second), loc) {
				t.Errorf("%s %s: a second off the start of the day reads as one", c.zone, day.Format(dueDateLayout))
			}
			if by, bmo, bd := start.Add(-time.Second).In(loc).Date(); by == day.Year() && bmo == day.Month() && bd == day.Day() {
				t.Errorf("%s %s: a bare start binds %s, and the second before it is on that day too", c.zone, day.Format(dueDateLayout), start.In(loc).Format(time.RFC3339))
			}
		}
	}
}

// A task that repeats on its due and also carries a start: the next occurrence
// starts as many calendar days before its due as this one did, at the start's
// own clock.
func TestTheNextOccurrenceKeepsTheDaysBetweenStartAndDue(t *testing.T) {
	ny := mustLoadZone(t, "America/New_York")
	cases := []struct {
		name               string
		loc                *time.Location
		start, due, rule   string
		edit               *SetOpts
		closeAt            time.Time
		wantStart, wantDue time.Time
	}{
		{"two bare dates", jst, "2026-12-25", "2026-12-27", "weekly on sun", nil,
			jstAt(2026, 12, 26, 12, 0), sod(2027, 1, 1), eod(2027, 1, 3)},
		{"a timed start keeps its clock", jst, "2026-12-26T09:00", "2026-12-27", "weekly on sun", nil,
			jstAt(2026, 12, 26, 12, 0), jstAt(2027, 1, 2, 9, 0), eod(2027, 1, 3)},
		{"closed late: the start follows the due over the lapsed slots", jst, "2026-12-25", "2026-12-27", "weekly on sun", nil,
			jstAt(2027, 1, 12, 12, 0), sod(2027, 1, 15), eod(2027, 1, 17)},
		// The due went from the 27th to the 29th, so the occurrence closes four
		// days after its start, and the next one keeps four.
		{"a due pushed on for one occurrence widens the next one too", jst, "2026-12-25", "2026-12-27", "weekly on sun",
			&SetOpts{Due: new("2026-12-29")}, jstAt(2026, 12, 28, 12, 0), sod(2026, 12, 30), eod(2027, 1, 3)},
		{"a start pulled in narrows the next one too", jst, "2026-12-25", "2026-12-27", "weekly on sun",
			&SetOpts{Start: new("2026-12-27")}, jstAt(2026, 12, 27, 12, 0), sod(2027, 1, 3), eod(2027, 1, 3)},
		// Both moved to later clocks on the due's own day; the series hands the
		// due back at 10:00, and a start at 17:00 that day would follow it.
		{"a start that would pass the due takes the due's instant", jst, "2026-12-27T09:00", "2026-12-27T10:00", "weekly",
			&SetOpts{Start: new("2026-12-27T17:00"), Due: new("2026-12-27T18:00")}, jstAt(2026, 12, 27, 19, 0),
			jstAt(2027, 1, 3, 10, 0), jstAt(2027, 1, 3, 10, 0)},
		// New York springs forward on 2027-03-14: seven calendar days on, 09:00
		// is 09:00 EDT, an hour short of seven times 24 hours.
		{"calendar days in the board's zone, across a DST change", ny, "2027-03-07T09:00", "2027-03-08", "weekly", nil,
			time.Date(2027, 3, 8, 12, 0, 0, 0, ny), time.Date(2027, 3, 14, 9, 0, 0, 0, ny), time.Date(2027, 3, 15, 23, 59, 59, 0, ny)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newAppWith(at(time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)), zone(c.loc))
			task := mustAdd(t, a, "weekly", AddOpts{Lane: "ready", Start: c.start, Due: c.due, Repeat: c.rule})
			if !sameInstant(task.RepeatAnchor, task.Due) || task.Due == nil {
				t.Fatalf("anchor %s, want the due %s: a task with both dates counts from its due", whenOf(task.RepeatAnchor), whenOf(task.Due))
			}
			anchor := *task.RepeatAnchor
			if c.edit != nil {
				// Neither date is the one the series counts from being replaced by
				// the other, so no --repeat is asked for.
				if _, _, _, err := a.Set(task.ID, *c.edit); err != nil {
					t.Fatalf("moving a date of a task that carries both: %v", err)
				}
			}
			rep, next := closeAt(t, a, task.ID, c.closeAt)
			if !isAt(next.Start, c.wantStart) || !isAt(next.Due, c.wantDue) {
				t.Errorf("the next occurrence: start %s, due %s; want %s and %s", whenIn(next.Start, c.loc), whenIn(next.Due, c.loc),
					c.wantStart.Format(time.RFC3339), c.wantDue.Format(time.RFC3339))
			}
			if !isAt(rep.Start, c.wantStart) || !isAt(rep.Due, c.wantDue) {
				t.Errorf("the report: start %s, due %s; want the occurrence's two dates", whenOf(rep.Start), whenOf(rep.Due))
			}
			if next.StartAfterDue() {
				t.Error("the next occurrence starts after it is due")
			}
			if !isAt(next.RepeatAnchor, anchor) {
				t.Errorf("the anchor moved to %s", whenOf(next.RepeatAnchor))
			}
			if stored(t, a, task.ID).Start == nil {
				t.Error("the closed occurrence lost its start")
			}
		})
	}
}

// The days between the two dates survive a chain of closes: nothing drifts.
func TestTheDaysBetweenStartAndDueSurviveAChain(t *testing.T) {
	a := newRepeatApp(time.Date(2027, 1, 10, 3, 0, 0, 0, time.UTC))
	id := mustAdd(t, a, "monthly", AddOpts{Start: "2027-01-28", Due: "2027-01-31", Repeat: "monthly on last"}).ID
	for _, want := range []struct{ start, due time.Time }{
		{sod(2027, 2, 25), eod(2027, 2, 28)}, {sod(2027, 3, 28), eod(2027, 3, 31)}, {sod(2027, 4, 27), eod(2027, 4, 30)},
	} {
		_, next := closeAt(t, a, id, a.Clock.Now())
		if !isAt(next.Start, want.start) || !isAt(next.Due, want.due) {
			t.Fatalf("next: start %s, due %s; want %s and %s", whenOf(next.Start), whenOf(next.Due), want.start.Format(time.RFC3339), want.due.Format(time.RFC3339))
		}
		id = next.ID
	}
}

// refusal runs a set that must be refused as a validation error and leave the
// task as it was, and returns the message.
func refusal(t *testing.T, a *App, id string, o SetOpts) string {
	t.Helper()
	before := *stored(t, a, id)
	_, _, _, err := a.Set(id, o)
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != core.CodeValidation {
		t.Fatalf("set %+v = %v, want a validation refusal", o, err)
	}
	if after := *stored(t, a, id); !reflect.DeepEqual(before, after) {
		t.Fatalf("the refused set wrote the task:\nbefore %+v\nafter  %+v", before, after)
	}
	return ce.Msg
}

// The date a series counts from changes hands only with the rule bound again:
// the due cleared with a start left, or a due given to a series of start dates.
func TestChangingTheDateASeriesCountsFromNeedsTheRule(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)

	t.Run("from the due to the start", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly"}).ID
		msg := refusal(t, a, id, SetOpts{ClearDue: true})
		for _, want := range []string{"counts from its due", "counting from its start (2027-01-18 00:00",
			"`furrow set " + id + " --clear-due --repeat 'FREQ=MONTHLY'`"} {
			if !strings.Contains(msg, want) {
				t.Errorf("refusal %q lacks %q", msg, want)
			}
		}
		// The write the task was planned around: a new start, the due gone.
		msg = refusal(t, a, id, SetOpts{Start: new("2027-01-20"), ClearDue: true})
		if want := "`furrow set " + id + " --start 2027-01-20 --clear-due --repeat 'FREQ=MONTHLY'`"; !strings.Contains(msg, want) {
			t.Errorf("refusal %q lacks %q", msg, want)
		}
		got, _, _, err := a.Set(id, SetOpts{Start: new("2027-01-20"), ClearDue: true, Repeat: new("FREQ=MONTHLY")})
		if err != nil {
			t.Fatalf("the printed write: %v", err)
		}
		if got.Due != nil || !isAt(got.Start, sod(2027, 1, 20)) || !isAt(got.RepeatAnchor, sod(2027, 1, 20)) {
			t.Fatalf("after the write: start %s, due %s, anchor %s; want the anchor on the new start", whenOf(got.Start), whenOf(got.Due), whenOf(got.RepeatAnchor))
		}
		if _, next := closeAt(t, a, id, now); !isAt(next.Start, sod(2027, 2, 20)) || next.Due != nil {
			t.Errorf("next: start %s, due %s; want 2027-02-20 and no due", whenOf(next.Start), whenOf(next.Due))
		}
	})

	t.Run("from the start to the due", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-20", Repeat: "monthly"}).ID
		msg := refusal(t, a, id, SetOpts{Due: new("2027-01-25")})
		for _, want := range []string{"counts from its start", "counting from its due (2027-01-25 23:59",
			"`furrow set " + id + " --due 2027-01-25 --repeat 'FREQ=MONTHLY'`"} {
			if !strings.Contains(msg, want) {
				t.Errorf("refusal %q lacks %q", msg, want)
			}
		}
		got, _, _, err := a.Set(id, SetOpts{Due: new("2027-01-25"), Repeat: new("FREQ=MONTHLY")})
		if err != nil {
			t.Fatalf("the printed write: %v", err)
		}
		if !isAt(got.RepeatAnchor, eod(2027, 1, 25)) || !isAt(got.Start, sod(2027, 1, 20)) {
			t.Fatalf("after the write: start %s, anchor %s; want the start kept and the anchor on the due", whenOf(got.Start), whenOf(got.RepeatAnchor))
		}
		if _, next := closeAt(t, a, id, now); !isAt(next.Due, eod(2027, 2, 25)) || !isAt(next.Start, sod(2027, 2, 20)) {
			t.Errorf("next: start %s, due %s; want 2027-02-20 and 2027-02-25", whenOf(next.Start), whenOf(next.Due))
		}
	})

	t.Run("the start replaced by a due in one write", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-20", Repeat: "monthly"}).ID
		msg := refusal(t, a, id, SetOpts{ClearStart: true, Due: new("2027-01-20T18:00")})
		if want := "`furrow set " + id + " --clear-start --due 2027-01-20T18:00 --repeat 'FREQ=MONTHLY'`"; !strings.Contains(msg, want) {
			t.Errorf("refusal %q lacks %q", msg, want)
		}
	})

	t.Run("a counted rule says its count starts over", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "三回", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly for 3 times"}).ID
		if msg := refusal(t, a, id, SetOpts{ClearDue: true}); !strings.Contains(msg, "--repeat 'FREQ=MONTHLY;COUNT=3'` (its COUNT starts over from that date)") {
			t.Errorf("refusal %q lacks the COUNT clause", msg)
		}
	})

	t.Run("a rule that does not land on the other date gets no ready-made rule", func(t *testing.T) {
		a := newRepeatApp(now)
		// 2027-01-23 is a Saturday, the start a Thursday.
		id := mustAdd(t, a, "土曜", AddOpts{Start: "2027-01-21", Due: "2027-01-23", Repeat: "weekly on sat"}).ID
		msg := refusal(t, a, id, SetOpts{ClearDue: true})
		if !strings.Contains(msg, "`furrow set "+id+" --clear-due --repeat <rule>`") || !strings.Contains(msg, "FREQ=WEEKLY;BYDAY=SA, does not") {
			t.Errorf("refusal %q: want the write with <rule> and the rule that does not land", msg)
		}
	})

	t.Run("a rule that cannot start from the other date gets no command", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "期限つき", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly until 2027-03-01"}).ID
		if _, _, _, err := a.Set(id, SetOpts{Start: new("2027-02-25"), Due: new("2027-02-27")}); err != nil {
			t.Fatal(err)
		}
		msg := refusal(t, a, id, SetOpts{ClearDue: true})
		if strings.Contains(msg, "`furrow set") || !strings.Contains(msg, "cannot start there") || !strings.Contains(msg, "--clear-repeat") {
			t.Errorf("refusal %q: want the reason and no set line", msg)
		}
	})
}

// Writes that leave a series counting from the same date need no --repeat, and
// the anchor stays where it was.
func TestMovingADateTheSeriesDoesNotChangeHandsOver(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name       string
		start, due string
		o          SetOpts
	}{
		{"a start added to a series of dues", "", "2027-01-20", SetOpts{Start: new("2027-01-18")}},
		{"the start of a series of dues moved", "2027-01-18", "2027-01-20", SetOpts{Start: new("2027-01-19")}},
		{"the start of a series of dues cleared", "2027-01-18", "2027-01-20", SetOpts{ClearStart: true}},
		{"the due of a task with both moved", "2027-01-18", "2027-01-20", SetOpts{Due: new("+30d")}},
		{"the due of a task with both shifted", "2027-01-18", "2027-01-20", SetOpts{DueShift: new("+1d")}},
		{"the start of a series of starts moved", "2027-01-20", "", SetOpts{Start: new("2027-01-22")}},
		{"the start of a series of starts snoozed", "2027-01-20", "", SetOpts{Start: new("+40d")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newRepeatApp(now)
			task := mustAdd(t, a, "更新", AddOpts{Start: c.start, Due: c.due, Repeat: "monthly"})
			got, _, _, err := a.Set(task.ID, c.o)
			if err != nil {
				t.Fatalf("set %+v: %v", c.o, err)
			}
			if got.Repeat != task.Repeat || task.RepeatAnchor == nil || !sameInstant(got.RepeatAnchor, task.RepeatAnchor) {
				t.Errorf("the series moved: rule %q from %s, was %q from %s", got.Repeat, whenOf(got.RepeatAnchor), task.Repeat, whenOf(task.RepeatAnchor))
			}
		})
	}
}

// A repeating task keeps the date its series counts from. Clearing it is
// refused with the write that ends the series, which then passes.
func TestARepeatingTaskKeepsADate(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name       string
		start, due string
		o, remedy  SetOpts
		command    string
	}{
		{"a series of starts", "2027-01-20", "", SetOpts{ClearStart: true},
			SetOpts{ClearRepeat: true, ClearStart: true}, "--clear-repeat --clear-start`"},
		{"a series of dues", "", "2027-01-20", SetOpts{ClearDue: true},
			SetOpts{ClearRepeat: true, ClearDue: true}, "--clear-repeat --clear-due`"},
		{"both dates at once", "2027-01-18", "2027-01-20", SetOpts{ClearStart: true, ClearDue: true},
			SetOpts{ClearRepeat: true, ClearStart: true, ClearDue: true}, "--clear-repeat --clear-start --clear-due`"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newRepeatApp(now)
			id := mustAdd(t, a, "更新", AddOpts{Start: c.start, Due: c.due, Repeat: "monthly"}).ID
			msg := refusal(t, a, id, c.o)
			if !strings.Contains(msg, "must keep the date its series counts from") || !strings.Contains(msg, "`furrow set "+id+" "+c.command) {
				t.Errorf("refusal %q: want the reason and the write ending in %q", msg, c.command)
			}
			got, _, _, err := a.Set(id, c.remedy)
			if err != nil {
				t.Fatalf("the printed write: %v", err)
			}
			if got.Repeat != "" || got.RepeatAnchor != nil || got.Start != nil || got.Due != nil {
				t.Errorf("after the write: %+v; want no rule and no date", got)
			}
		})
	}
}

// A rule needs one of the two dates to count from, and counts from the due
// when the task has both.
func TestBindingARuleNeedsADate(t *testing.T) {
	a := newRepeatApp(time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC))
	_, err := a.Add("no date", AddOpts{Repeat: "monthly"})
	var ce *core.Error
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "--repeat needs a --due or a --start") {
		t.Fatalf("add with no date = %v, want the refusal naming both flags", err)
	}
	// The until is judged against the date the series counts from.
	_, err = a.Add("ended", AddOpts{Start: "2027-01-20", Repeat: "monthly until 2027-01-10"})
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "before the series begins (its start, 2027-01-20 00:00") {
		t.Fatalf("add with an until before the start = %v, want it named as the cause", err)
	}
	// An until on the last day keeps that day's occurrence: its first instant is
	// inside the day the until ends.
	task := mustAdd(t, a, "bounded", AddOpts{Start: "2027-01-20", Repeat: "daily until 2027-01-21"})
	rep, next := closeAt(t, a, task.ID, jstAt(2027, 1, 20, 12, 0))
	if rep.Completed || !isAt(next.Start, sod(2027, 1, 21)) {
		t.Fatalf("first close: %+v; want the 21st", rep)
	}
	if rep, _ := closeAt(t, a, next.ID, jstAt(2027, 1, 21, 12, 0)); !rep.Completed {
		t.Errorf("second close: %+v; want the series complete", rep)
	}
}

// What a set says about a series whose dates it moved.
func TestSetNotesForStartDates(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	set := func(t *testing.T, a *App, id string, o SetOpts) []string {
		t.Helper()
		before := stored(t, a, id)
		after, _, _, err := a.Set(id, o)
		if err != nil {
			t.Fatalf("set %+v: %v", o, err)
		}
		return a.SetRepeatWarnings(after, o, before)
	}

	t.Run("a series of starts moved off its lattice", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-20", Repeat: "monthly"}).ID
		ws := set(t, a, id, SetOpts{Start: new("2027-03-05")})
		want := id + " repeats, and --start alone moves THIS occurrence only — the occurrence between its old date and this one is never created; " +
			"the series stands where it was: a close now mints the next one for 2027-03-20 00:00 +09:00; " +
			"to move the series here instead, bind the rule again in the same write: `furrow set " + id + " --start 2027-03-05 --repeat 'FREQ=MONTHLY'`"
		if len(ws) != 1 || ws[0] != want {
			t.Fatalf("notes = %q\nwant    %q", ws, want)
		}
		// An offset is a delta of this occurrence, and a date on the lattice with
		// nothing between leaves nothing to misread.
		if ws := set(t, a, id, SetOpts{Start: new("+3d")}); len(ws) != 0 {
			t.Errorf("an offset said %q", ws)
		}
		b := newRepeatApp(now)
		on := mustAdd(t, b, "更新", AddOpts{Start: "2027-01-20", Repeat: "monthly"}).ID
		if ws := set(t, b, on, SetOpts{Start: new("2027-02-20")}); len(ws) != 0 {
			t.Errorf("a move to the next slot said %q", ws)
		}
	})

	// The slot of the day a start is moved onto is the one the occurrence stands
	// for there, at any clock of that day, as it is for a due.
	t.Run("a clock on a slot's own day passes only the slots before that day", func(t *testing.T) {
		for _, c := range []struct{ to, want string }{
			{"2027-02-20T09:00", "THIS occurrence only — the series stands where it was: a close now mints the next one for 2027-03-20 00:00"},
			{"2027-03-20T09:00", "THIS occurrence only — the occurrence between its old date and this one is never created; the series stands where it was: a close now mints the next one for 2027-04-20 00:00"},
		} {
			a := newRepeatApp(now)
			id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-20", Repeat: "monthly"}).ID
			if ws := set(t, a, id, SetOpts{Start: new(c.to)}); len(ws) != 1 || !strings.Contains(ws[0], c.want) {
				t.Errorf("--start %s said %q, want %q", c.to, ws, c.want)
			}
		}
	})

	t.Run("either date of a task with both", func(t *testing.T) {
		for _, c := range []struct {
			name string
			o    SetOpts
			want string
		}{
			{"the due snoozed", SetOpts{Due: new("+30d")}, "with start 2027-02-15 00:00 +09:00 and due 2027-02-20 23:59 +09:00"},
			{"the due shifted", SetOpts{DueShift: new("+1d")}, "with start 2027-02-17 00:00 +09:00 and due 2027-02-20 23:59 +09:00"},
			{"the start moved", SetOpts{Start: new("2027-01-10")}, "with start 2027-02-10 00:00 +09:00 and due 2027-02-20 23:59 +09:00"},
		} {
			t.Run(c.name, func(t *testing.T) {
				a := newRepeatApp(now)
				id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly"}).ID
				ws := set(t, a, id, c.o)
				want := id + " repeats, and the days between its start and its due go on to the next occurrence as a close finds them: a close now mints the next one " + c.want
				if len(ws) != 1 || ws[0] != want {
					t.Fatalf("notes = %q\nwant    %q", ws, want)
				}
				// What the note promised is what the close does.
				_, next := closeAt(t, a, id, now)
				if next.Start == nil || next.Due == nil {
					t.Fatalf("the close minted start %s and due %s, the note said %q", whenOf(next.Start), whenOf(next.Due), c.want)
				}
				if got := "with start " + next.Start.In(jst).Format(core.TimeLayout) + " and due " + next.Due.In(jst).Format(core.TimeLayout); got != c.want {
					t.Errorf("the close minted %q, the note said %q", got, c.want)
				}
			})
		}
	})

	t.Run("an absolute due off the series names both dates in the one note", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly"}).ID
		ws := set(t, a, id, SetOpts{Due: new("2027-01-22")})
		if len(ws) != 1 || !strings.Contains(ws[0], "--due alone moves THIS occurrence only") ||
			!strings.Contains(ws[0], "a close now mints the next one with start 2027-02-16 00:00 +09:00 and due 2027-02-20 23:59 +09:00") {
			t.Fatalf("notes = %q; want the one re-date note, naming the next start and due", ws)
		}
	})

	t.Run("nothing to say", func(t *testing.T) {
		a := newRepeatApp(now)
		id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly"}).ID
		for name, o := range map[string]SetOpts{
			"a date written as it stands": {Start: new("2027-01-18")},
			"another field":               {AddLabels: []string{"x"}},
		} {
			if ws := set(t, a, id, o); len(ws) != 0 {
				t.Errorf("%s said %q", name, ws)
			}
		}
		only := mustAdd(t, a, "期日だけ", AddOpts{Due: "2027-01-20", Repeat: "monthly"}).ID
		if ws := set(t, a, only, SetOpts{Due: new("+30d")}); len(ws) != 0 {
			t.Errorf("a snooze of a task with a due alone said %q", ws)
		}
		first := mustAdd(t, a, "二回", AddOpts{Start: "2027-01-18", Due: "2027-01-20", Repeat: "monthly for 2 times"}).ID
		_, last := closeAt(t, a, first, now)
		if ws := set(t, a, last.ID, SetOpts{Due: new("+60d")}); len(ws) != 0 {
			t.Errorf("the last occurrence of a series said %q", ws)
		}
	})
}

// lint reads a series of start dates as a sound one, and names a rule with
// neither date.
func TestLintReadsASeriesByTheDateItCountsFrom(t *testing.T) {
	a := newRepeatApp(time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC))
	id := mustAdd(t, a, "更新", AddOpts{Start: "2027-01-20", Repeat: "monthly"}).ID
	invalid := func() []string {
		ps, err := a.Lint()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range ps {
			if p.Code == "repeat-invalid" {
				out = append(out, p.Msg)
			}
		}
		return out
	}
	if got := invalid(); len(got) != 0 {
		t.Fatalf("a series of start dates is repeat-invalid: %q", got)
	}
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	task, _ := idx.Find(id)
	task.Start = nil
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	got := invalid()
	if len(got) != 1 || !strings.Contains(got[0], "no due and no start") || !strings.Contains(got[0], "`--start <date>`") {
		t.Fatalf("a rule with neither date: %q; want one finding naming both ways to rebind", got)
	}
	// A close of that shard is refused with the same remedy.
	if _, _, err := a.moveOne(id, a.Cfg.DoneLane); err == nil || !strings.Contains(err.Error(), "no due and no start") {
		t.Errorf("close = %v, want the refusal", err)
	}
}
