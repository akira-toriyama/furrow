package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/recur"
)

// A board whose calendar observes DST: a --due-shift that crosses the change
// keeps the wall clock, and so does an anchor move. Both read a.loc(); under
// time.UTC (the fault this guards) the UTC instant is kept instead and the
// due reads an hour off on the board's own calendar — a JST board, with no
// DST, cannot tell the two apart.
func TestDueShiftAndAnchorMoveKeepTheWallClockAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newAppWith(at(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)), zone(ny))

	// DST ends in New York on 2026-11-01: 13:20 EDT is 17:20Z, 13:20 EST is 18:20Z.
	tk := mustAdd(t, a, "shifted", AddOpts{Due: "2026-10-25T13:20"})
	if got, want := dueOf(t, a, tk.ID), time.Date(2026, 10, 25, 17, 20, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("premise: the due parses on the board's calendar, got %s want %s", got, want)
	}
	shift := "+14d"
	moved, _, _, err := a.Set(tk.ID, SetOpts{DueShift: &shift})
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 8, 13, 20, 0, 0, ny); !moved.Due.Equal(want) {
		t.Errorf("--due-shift +14d across the DST change: due = %s, want %s (the wall clock, not the UTC instant, is kept)", moved.Due.In(ny), want)
	}

	epic := mustEpic(t, a, "epic", EpicAddOpts{Anchor: "2026-10-25"})
	follower := mustAdd(t, a, "follower", AddOpts{Epic: epic, Due: "2026-10-25T13:20", Follows: epic})
	_, _, plan, err := a.EpicSet(epic, EpicSetOpts{Anchor: new("2026-11-08")})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Days != 14 || len(plan.Moves) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	if got, want := dueOf(t, a, follower.ID), time.Date(2026, 11, 8, 13, 20, 0, 0, ny); !got.Equal(want) {
		t.Errorf("anchor move across the DST change: follower due = %s, want %s", got.In(ny), want)
	}
}

// A clock the zone SKIPS, typed at `--due` or `--start`, lands the gap's width
// later, where a series' occurrence at that clock does. Read by ParseInLocation
// it was an hour EARLY west of UTC, before the clock that was typed, and in
// Santiago on the day before (t-bc99).
func TestATypedClockTheZoneSkipsLandsLater(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ zone, typed, want string }{
		{"America/New_York", "2027-03-14T02:30", "2027-03-14T03:30:00-04:00"},
		{"America/New_York", "2027-03-14 02:30:15", "2027-03-14T03:30:15-04:00"},
		{"America/Santiago", "2027-09-05T00:30", "2027-09-05T01:30:00-03:00"},
		{"America/Santiago", "2027-09-05T00:00", "2027-09-05T01:00:00-03:00"},
		{"Europe/London", "2027-03-28T01:30", "2027-03-28T02:30:00+01:00"},
		{"America/Nuuk", "2027-03-27T23:59:59", "2027-03-27T22:59:59-02:00"}, // the end of a day keeps its day
		// The clocks either side of the gap are the zone's own, and an hour shown
		// twice is its first pass (TestATypedClockTheZoneRepeatsIsTheFirstPass).
		{"America/New_York", "2027-03-14T01:59", "2027-03-14T01:59:00-05:00"},
		{"America/New_York", "2027-03-14T03:00", "2027-03-14T03:00:00-04:00"},
		{"America/New_York", "2027-11-07T01:30", "2027-11-07T01:30:00-04:00"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skipf("no tzdata for %s: %v", c.zone, err)
		}
		a, _ := newAppWith(at(now), zone(loc))
		due := mustAdd(t, a, "due", AddOpts{Due: c.typed})
		start := mustAdd(t, a, "start", AddOpts{Start: c.typed})
		if got := due.Due.In(loc).Format(time.RFC3339); got != c.want {
			t.Errorf("%s: --due %s binds %s, want %s", c.zone, c.typed, got, c.want)
		}
		if got := start.Start.In(loc).Format(time.RFC3339); got != c.want {
			t.Errorf("%s: --start %s binds %s, want %s", c.zone, c.typed, got, c.want)
		}
	}
}

// A clock the zone shows twice, typed at `--due` or `--start`, is its FIRST
// pass in every zone (RFC 5545 §3.3.5). time.Date took the first west of UTC and
// the second east of it, so the same typed 01:30 was 01:30 EDT on a New York
// board and 01:30 GMT on a London one (t-ha50). A `--due-shift` onto such a
// clock lands at the first pass too.
func TestATypedClockTheZoneRepeatsIsTheFirstPass(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ zone, typed, want string }{
		{"America/New_York", "2027-11-07T01:30", "2027-11-07T01:30:00-04:00"},
		{"America/Santiago", "2027-04-03T23:30", "2027-04-03T23:30:00-03:00"},
		{"Europe/London", "2027-10-31T01:30", "2027-10-31T01:30:00+01:00"},
		{"Europe/Berlin", "2027-10-31 02:30:15", "2027-10-31T02:30:15+02:00"},
		{"Australia/Sydney", "2027-04-04T02:30", "2027-04-04T02:30:00+11:00"},
		{"Australia/Lord_Howe", "2027-04-04T01:45", "2027-04-04T01:45:00+11:00"},
		{"Pacific/Auckland", "2027-04-04T02:30", "2027-04-04T02:30:00+13:00"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skipf("no tzdata for %s: %v", c.zone, err)
		}
		a, _ := newAppWith(at(now), zone(loc))
		due := mustAdd(t, a, "due", AddOpts{Due: c.typed})
		start := mustAdd(t, a, "start", AddOpts{Start: c.typed})
		if got := due.Due.In(loc).Format(time.RFC3339); got != c.want {
			t.Errorf("%s: --due %s binds %s, want %s", c.zone, c.typed, got, c.want)
		}
		if got := start.Start.In(loc).Format(time.RFC3339); got != c.want {
			t.Errorf("%s: --start %s binds %s, want %s", c.zone, c.typed, got, c.want)
		}
		// The day before at the same clock, shifted onto it.
		day, err := time.Parse(time.RFC3339, c.want)
		if err != nil {
			t.Fatal(err)
		}
		before := day.AddDate(0, 0, -1).Format("2006-01-02T15:04:05")
		shifted := mustAdd(t, a, "shifted", AddOpts{Due: before})
		shift := "+1d"
		moved, _, _, err := a.Set(shifted.ID, SetOpts{DueShift: &shift})
		if err != nil {
			t.Fatal(err)
		}
		if got := moved.Due.In(loc).Format(time.RFC3339); got != c.want {
			t.Errorf("%s: --due %s shifted +1d binds %s, want %s", c.zone, before, got, c.want)
		}
	}
}

// Where the clocks fall back from midnight to 23:00 the day shows 23:59:59
// twice, and a bare `--due` is the SECOND: at the first, west of UTC, the task
// was overdue for the last hour of the day it was promised for. The day has one
// end, whoever asks: a shift onto it, an occurrence, an `until`, the window of a
// late close and the `-q` bounds (t-bc99).
func TestABareDueOnARepeatedEveningIsTheEndOfThatDay(t *testing.T) {
	for _, c := range []struct{ zone, before, day, want string }{
		{"America/Santiago", "2027-04-02", "2027-04-03", "2027-04-03T23:59:59-04:00"},
		{"America/Nuuk", "2027-10-29", "2027-10-30", "2027-10-30T23:59:59-02:00"},
		{"America/Scoresbysund", "2027-10-29", "2027-10-30", "2027-10-30T23:59:59-02:00"},
		{"Africa/Cairo", "2027-10-27", "2027-10-28", "2027-10-28T23:59:59+02:00"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skipf("no tzdata for %s: %v", c.zone, err)
		}
		end, err := time.Parse(time.RFC3339, c.want)
		if err != nil {
			t.Fatal(err)
		}
		if first := end.Add(-time.Hour); first.In(loc).Format("2006-01-02T15:04:05") != c.day+"T23:59:59" {
			t.Fatalf("%s shows 23:59:59 once on %s — the fixture is wrong", c.zone, c.day)
		}
		a, clk := newAppWith(at(end.AddDate(0, -1, 0)), zone(loc))
		check := func(what string, got *time.Time) {
			t.Helper()
			if got == nil || !got.Equal(end) {
				t.Errorf("%s: %s = %v, want %s", c.zone, what, got, c.want)
			}
		}
		bare := mustAdd(t, a, "bare", AddOpts{Due: c.day})
		check("--due "+c.day, bare.Due)

		shift := "+1d"
		shifted, _, _, err := a.Set(mustAdd(t, a, "shifted", AddOpts{Due: c.before}).ID, SetOpts{DueShift: &shift})
		if err != nil {
			t.Fatal(err)
		}
		check(c.before+" shifted +1d", shifted.Due)

		// Closed inside the day's second 23:00 hour, a task due that day is not
		// late, and its `until` still holds that day's occurrence.
		series := mustAddRepeating(t, a, "series", c.before, "daily until "+c.day, AddOpts{})
		_, rep, err := a.moveOne(series.ID, a.Cfg.DoneLane)
		if err != nil {
			t.Fatal(err)
		}
		if rep == nil || rep.Created == nil {
			t.Fatalf("%s: the close on %s minted nothing: %+v", c.zone, c.before, rep)
		}
		check("the occurrence of a daily series", rep.Due)
		clk.t = end.Add(-30 * time.Minute)
		_, rep, err = a.moveOne(*rep.Created, a.Cfg.DoneLane)
		if err != nil {
			t.Fatal(err)
		}
		if rep == nil || !rep.Completed || rep.Settled != nil {
			t.Errorf("%s: a close in the second 23:00 hour of the last day = %+v, want the series complete and no later day settled", c.zone, rep)
		}

		if got := qTitles(t, a, "due:"+c.day); !slices.Contains(got, "bare") || !slices.Contains(got, "shifted") {
			t.Errorf("%s: -q due:%s = %v, want the tasks due that day", c.zone, c.day, got)
		}
		if got := qTitles(t, a, "due:>"+c.day); len(got) != 0 {
			t.Errorf("%s: -q 'due:>%s' = %v, want none — both are due ON that day", c.zone, c.day, got)
		}
		if got := qTitles(t, a, "is:open is:overdue"); len(got) != 0 {
			t.Errorf("%s: half an hour before %s ends, overdue = %v, want none", c.zone, c.day, got)
		}
	}
}

// A due furrow stored at the FIRST pass, before a bare date bound the second, is
// still that day's end: found by it, and the anchor of a whole-day series.
func TestADueStoredAtTheFirstPassKeepsItsDay(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	first := time.Date(2027, 4, 4, 2, 59, 59, 0, time.UTC)
	for _, c := range []struct {
		day  string
		want bool
	}{{"2027-04-03", true}, {"2027-04-04", false}} {
		a, _ := newAppWith(at(time.Date(2027, 4, 1, 12, 0, 0, 0, scl)), zone(scl))
		mustAdd(t, a, "old", AddOpts{Due: first.Format(time.RFC3339)})
		if got := qTitles(t, a, "due:"+c.day); slices.Contains(got, "old") != c.want {
			t.Errorf("-q due:%s = %v, want the due stored at the first pass in it: %v", c.day, got, c.want)
		}
	}
	next, ok, err := recur.Next("FREQ=DAILY", first, recur.DayEnds, first, scl)
	if want := "2027-04-04T23:59:59-04:00"; err != nil || !ok || next.In(scl).Format(time.RFC3339) != want {
		t.Errorf("after the first pass a daily series hands out %s (ok=%v err=%v), want %s", next.In(scl).Format(time.RFC3339), ok, err, want)
	}
}

// An offset is counted in seconds, not in a Duration's nanoseconds, which end at
// ~292 years: a longer one whose date the shard can hold is bound, and one past
// the year 9999 is refused for its year, never as a spelling furrow cannot read
// (t-bc99).
func TestAnOffsetPastADurationIsReadAndRefusedForItsYear(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	a, _ := newAppWith(at(now), zone(time.UTC))
	tk := mustAdd(t, a, "t", AddOpts{Due: "2026-12-31"})

	type flag struct {
		name string
		opts func(s string) SetOpts
		date func(t *core.Task) *time.Time
		base time.Time
	}
	due := func(t *core.Task) *time.Time { return t.Due }
	flags := []flag{
		{"--due", func(s string) SetOpts { return SetOpts{Due: &s} }, due, now},
		{"--start", func(s string) SetOpts { return SetOpts{Start: &s, ClearDue: true} }, func(t *core.Task) *time.Time { return t.Start }, now},
		{"--due-shift", func(s string) SetOpts { return SetOpts{DueShift: &s} }, due, *tk.Due},
	}
	for _, f := range flags {
		field := "due"
		if f.name == "--start" {
			field = "start"
		}
		for in, want := range map[string]string{
			"+3000000d":              "lands in year 10240 (UTC), outside the 1..9999 a " + field + " can hold",
			"-3000000d":              "lands in year -6187 (UTC), outside the 1..9999 a " + field + " can hold",
			"+80000000h":             "lands in year 11153 (UTC), outside the 1..9999 a " + field + " can hold",
			"+99999999999999999999d": "lands in a year far outside the 1..9999 a " + field + " can hold",
			"-99999999999999999w":    "lands in a year far outside the 1..9999 a " + field + " can hold",
		} {
			fresh := mustAdd(t, a, "t", AddOpts{Due: "2026-12-31"})
			_, _, _, err := a.Set(fresh.ID, f.opts(in))
			ce := core.AsError(err)
			if ce == nil || ce.Code != core.CodeValidation || !strings.Contains(ce.Msg, f.name+` "`+in+`" `+want) {
				t.Errorf("%s %s: got %v, want a validation refusal that says it %s", f.name, in, err, want)
			}
		}
		for in, days := range map[string]int{"+200000d": 200000, "+30000w": 210000, "+4800000h": 200000} {
			fresh := mustAdd(t, a, "t", AddOpts{Due: "2026-12-31"})
			got, _, _, err := a.Set(fresh.ID, f.opts(in))
			if err != nil {
				t.Errorf("%s %s: %v", f.name, in, err)
				continue
			}
			if want := f.base.AddDate(0, 0, days); f.date(got) == nil || !f.date(got).Equal(want) {
				t.Errorf("%s %s = %v, want %s", f.name, in, f.date(got), want)
			}
		}
	}
}
