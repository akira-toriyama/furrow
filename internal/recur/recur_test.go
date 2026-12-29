package recur

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var jst = time.FixedZone("JST", 9*3600)

// A fixed resolver, so the grammar tests never depend on furrow's date parser
// (that seam is the caller's — see Compile's doc).
func fixedDate(t time.Time) func(string) (time.Time, error) {
	return func(string) (time.Time, error) { return t, nil }
}

func TestCompileSpellings(t *testing.T) {
	cases := []struct {
		spec string
		want string
	}{
		{"daily", "FREQ=DAILY"},
		{"every 3 days", "FREQ=DAILY;INTERVAL=3"},
		{"weekly", "FREQ=WEEKLY"},
		{"weekly on mon,thu", "FREQ=WEEKLY;BYDAY=MO,TH"},
		{"every 2 weeks on mon,thu", "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,TH"},
		{"monthly", "FREQ=MONTHLY"},
		{"monthly on 15", "FREQ=MONTHLY;BYMONTHDAY=15"},
		{"monthly on 31", "FREQ=MONTHLY;BYMONTHDAY=31"},
		{"monthly on last", "FREQ=MONTHLY;BYMONTHDAY=-1"},
		{"monthly on 2nd tue", "FREQ=MONTHLY;BYDAY=+2TU"},
		{"monthly on last fri", "FREQ=MONTHLY;BYDAY=-1FR"},
		{"every 3 months on 15", "FREQ=MONTHLY;INTERVAL=3;BYMONTHDAY=15"},
		{"yearly", "FREQ=YEARLY"},
		{"every 2 years", "FREQ=YEARLY;INTERVAL=2"},
		{"daily for 3 times", "FREQ=DAILY;COUNT=3"},
		// Case and surrounding space are the operator's, not the format's.
		{"  MONTHLY on Last Fri  ", "FREQ=MONTHLY;BYDAY=-1FR"},
		// A weekday list is a SET, in first-seen order: the library joins BYDAY
		// in the order given and never dedupes, so these used to store
		// BYDAY=MO,MO — a rule that behaves the same and is not canonical.
		{"weekly on mon,mon", "FREQ=WEEKLY;BYDAY=MO"},
		{"weekly on MON,mon", "FREQ=WEEKLY;BYDAY=MO"},
		{"every 2 weeks on fri,fri,mon", "FREQ=WEEKLY;INTERVAL=2;BYDAY=FR,MO"},
		// The second accepted form: a raw RRULE line for what the short
		// grammar cannot say.
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29", "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29"},
	}
	for _, c := range cases {
		t.Run(c.spec, func(t *testing.T) {
			got, err := Compile(c.spec, nil)
			if err != nil {
				t.Fatalf("Compile(%q): %v", c.spec, err)
			}
			if got != c.want {
				t.Errorf("Compile(%q) = %q, want %q", c.spec, got, c.want)
			}
		})
	}
}

func TestCompileUntil(t *testing.T) {
	until := time.Date(2026, 12, 31, 23, 59, 59, 0, jst)
	got, err := Compile("monthly until 2026-12-31", fixedDate(until))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !strings.HasPrefix(got, "FREQ=MONTHLY;") || !strings.Contains(got, "UNTIL=20261231T145959Z") {
		t.Errorf("Compile = %q, want a monthly rule ending at the resolved instant in UTC", got)
	}
}

// A raw UNTIL that is a bare DATE goes through the caller's resolver, as the
// short spelling's does, so the two compile to one line. An UNTIL with a clock
// is an instant and never reaches it.
func TestCompileReadsARawDateUntilAsTheShortSpelling(t *testing.T) {
	for _, zone := range []string{"America/New_York", "Asia/Tokyo", "UTC"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skipf("no tzdata for %s: %v", zone, err)
		}
		endOfDay := func(day string) (time.Time, error) {
			d, err := time.Parse("2006-01-02", day)
			if err != nil {
				return time.Time{}, err
			}
			return Wall(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, loc), nil
		}
		short, err := Compile("daily until 2027-01-08", endOfDay)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range []string{"FREQ=DAILY;UNTIL=20270108", "RRULE:UNTIL=20270108;FREQ=DAILY", "rrule:freq=daily;until=20270108"} {
			if got, err := Compile(spec, endOfDay); err != nil || got != short {
				t.Errorf("%s: Compile(%q) = %q, %v; want %q, as the short spelling", zone, spec, got, err, short)
			}
		}
		for _, spec := range []string{"FREQ=DAILY;UNTIL=20270108T000000Z", "FREQ=DAILY;UNTIL=20270108T000000"} {
			if got, err := Compile(spec, nil); err != nil || got != "FREQ=DAILY;UNTIL=20270108T000000Z" {
				t.Errorf("Compile(%q) = %q, %v; want the instant it names", spec, got, err)
			}
		}
	}
	if got, err := Compile("FREQ=DAILY;UNTIL=20270108", nil); err == nil {
		t.Errorf("Compile with no resolver = %q, want a refusal: nothing says whose day it is", got)
	}
}

func TestCompileRefusals(t *testing.T) {
	cases := []struct {
		name string
		spec string
		has  string
	}{
		{"until and for together", "monthly until 2026-12-31 for 3 times", "never both"},
		{"empty", "   ", "empty"},
		{"unknown spelling", "fortnightly", "unknown recurrence spelling"},
		{"bad weekday", "weekly on funday", "not a weekday"},
		{"bad ordinal", "monthly on 9th tue", "not an ordinal"},
		{"day out of range", "monthly on 32", "not a day of the month"},
		{"zero interval", "every 0 days", "positive whole number"},
		{"interval past the ceiling", "every 2147483647 days", "at most 10000"},
		{"count not a number", "daily for many times", "positive whole number"},
		{"count spelled wrong", "daily for 3", "`for <n> times`"},
		{"on with a daily rule", "daily on mon", "only meaningful with a weekly or monthly"},
		{"a raw zero interval", "FREQ=DAILY;INTERVAL=0", "positive whole number"},
		{"a raw negative interval", "FREQ=DAILY;INTERVAL=-1", "positive whole number"},
		{"a raw interval past the ceiling", "FREQ=DAILY;INTERVAL=10001", `the interval in "FREQ=DAILY;INTERVAL=10001" must be at most 10000`},
		{"a part written twice", "FREQ=DAILY;COUNT=2;COUNT=0", "COUNT is written twice"},
		{"a part written twice alike", "FREQ=DAILY;FREQ=DAILY", "FREQ is written twice"},
		{"raw rule that does not parse", "FREQ=DAILY;", "not a usable RRULE line"},
		{"a 6th weekday of the month", "FREQ=MONTHLY;BYDAY=+6FR", "BYDAY=+6FR counts within a month"},
		{"a sixth-to-last weekday of the month", "FREQ=MONTHLY;BYDAY=-6FR", "BYDAY=-6FR counts within a month"},
		{"a 6th weekday beside one the month has", "FREQ=MONTHLY;BYDAY=+1FR,+6FR", "BYDAY=+6FR counts within a month"},
		{"a number past the year's own 53, in a month", "FREQ=MONTHLY;BYDAY=+54FR", "BYDAY=+54FR counts within a month"},
		{"a 20th weekday of a yearly rule's month", "FREQ=YEARLY;BYMONTH=12;BYDAY=+20FR", "BYDAY=+20FR counts within a month"},
		{"a 54th weekday of the year", "FREQ=YEARLY;BYDAY=+54FR", "BYDAY=+54FR counts within a year"},
		{"a 54th-to-last weekday of the year", "FREQ=YEARLY;BYDAY=-54FR", "use +1 to +53, or -1 to -53"},
		{"a numbered weekday of a week", "FREQ=WEEKLY;BYDAY=+20FR", "BYDAY=+20FR numbers a weekday, which has no effect under FREQ=WEEKLY"},
		{"the way out of a numbered weekday", "FREQ=WEEKLY;BYDAY=+20FR", "drop the number (BYDAY=FR), or use FREQ=MONTHLY"},
		{"a numbered weekday of a day", "FREQ=DAILY;BYDAY=+2FR", "no effect under FREQ=DAILY"},
		{"a last weekday of a week", "FREQ=WEEKLY;BYDAY=-1FR", "BYDAY=-1FR numbers a weekday"},
		{"a numbered weekday beside a plain one", "FREQ=WEEKLY;BYDAY=FR,+2MO", "BYDAY=+2MO numbers a weekday"},
		{"a number past the year's own 53, in a week", "FREQ=WEEKLY;BYDAY=+54FR", "no effect under FREQ=WEEKLY"},
		{"a numbered weekday of a week of the year", "FREQ=YEARLY;BYWEEKNO=20;BYDAY=+20FR", "beside a BYWEEKNO"},
		{"a numbered weekday of a month and a week", "FREQ=YEARLY;BYMONTH=5;BYWEEKNO=20;BYDAY=+2FR", "beside a BYWEEKNO"},
		{"a numbered weekday of a monthly rule's week", "FREQ=MONTHLY;BYWEEKNO=20;BYDAY=+2FR", "beside a BYWEEKNO"},
		{"a weekday numbered 0", "FREQ=WEEKLY;BYDAY=0FR", "BYDAY=0FR has the number 0"},
		{"a weekday numbered 0 beside one the month has", "FREQ=MONTHLY;BYDAY=+1MO,-0fr", "drop the number (BYDAY=FR)"},
		{"a day before Easter's year", "FREQ=YEARLY;BYEASTER=-81", "use -80 to 250"},
		{"a day after Easter's year", "FREQ=DAILY;BYEASTER=251", "use -80 to 250"},
		{"DTSTART as a term of the rule", "FREQ=DAILY;DTSTART=20200101T000000Z", "DTSTART"},
		{"DTSTART on its own line", "DTSTART:20200101T000000Z\nRRULE:FREQ=DAILY", "DTSTART"},
		{"DTSTART with a zone", "DTSTART;TZID=America/New_York:20200101T083000\nRRULE:FREQ=WEEKLY;BYDAY=MO", "DTSTART"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Compile(c.spec, fixedDate(time.Now()))
			if err == nil {
				t.Fatalf("Compile(%q) = %q, want an error", c.spec, got)
			}
			if !strings.Contains(err.Error(), c.has) {
				t.Errorf("Compile(%q) error = %q, want it to mention %q", c.spec, err, c.has)
			}
		})
	}
}

// RFC 5545 §3.3.10: a BYMONTHDAY the month does not have is SKIPPED, not
// clamped. That is the decision furrow adopted, so it is pinned here — a
// library that started rounding 31 down to 28 would change what a board means.
func TestMonthlyOn31SkipsShortMonths(t *testing.T) {
	anchor := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)
	line, err := Compile("monthly on 31", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"2026-03-31T23:59:59+09:00", // February skipped
		"2026-05-31T23:59:59+09:00", // April skipped
		"2026-07-31T23:59:59+09:00", // June skipped
		"2026-08-31T23:59:59+09:00",
	}
	cur := anchor
	for _, w := range want {
		next, ok, err := Next(line, anchor, DayEnds, cur, jst)
		if err != nil || !ok {
			t.Fatalf("Next after %s: ok=%v err=%v", cur, ok, err)
		}
		if got := next.Format(time.RFC3339); got != w {
			t.Fatalf("next = %s, want %s", got, w)
		}
		cur = next
	}

	if skip, ok := Skips(line, anchor, jst); !ok || skip.Day != 31 || skip.Period != Months {
		t.Errorf("Skips = (%+v, %v), want ({31 Months}, true) so the CLI can say so at bind time", skip, ok)
	}
	lastLine, _ := Compile("monthly on last", nil)
	if _, ok := Skips(lastLine, anchor, jst); ok {
		t.Error("`monthly on last` always lands; it must not be reported as skipping")
	}
}

// The library reports an exhausted series with a ZERO time and no error, which
// is the trap every caller has to know about: ok, not err, is the stop signal.
func TestSeriesEnds(t *testing.T) {
	anchor := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)

	t.Run("count is spent (the anchor is occurrence 1)", func(t *testing.T) {
		line, err := Compile("daily for 3 times", nil)
		if err != nil {
			t.Fatal(err)
		}
		cur := anchor
		for i := 0; i < 2; i++ {
			next, ok, err := Next(line, anchor, DayEnds, cur, jst)
			if err != nil || !ok {
				t.Fatalf("occurrence %d: ok=%v err=%v", i+2, ok, err)
			}
			cur = next
		}
		next, ok, err := Next(line, anchor, DayEnds, cur, jst)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ok {
			t.Errorf("a COUNT=3 series handed out a 4th occurrence (%s)", next)
		}
	})

	t.Run("until has passed", func(t *testing.T) {
		until := anchor.AddDate(0, 0, 3)
		line, err := Compile("daily until whenever", fixedDate(until))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := Next(line, anchor, DayEnds, until.AddDate(0, 0, 1), jst); ok || err != nil {
			t.Errorf("past UNTIL: ok=%v err=%v, want (false, nil)", ok, err)
		}
	})

	t.Run("a rule that can never match again", func(t *testing.T) {
		// 30 February: legal to write, impossible to reach.
		line, err := Compile("FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := Next(line, anchor, DayEnds, anchor, jst); ok || err != nil {
			t.Errorf("impossible rule: ok=%v err=%v, want (false, nil) — never an error", ok, err)
		}
	})
}

// Occurrences keep the ANCHOR's wall clock. Expanding in UTC instead would slide
// a US-zoned board's tasks by an hour every March.
func TestOccurrencesKeepTheAnchorsWallClock(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no tzdata for America/New_York: %v", err)
	}
	anchor := time.Date(2026, 2, 15, 23, 59, 59, 0, ny) // -05:00
	line, err := Compile("monthly", nil)
	if err != nil {
		t.Fatal(err)
	}
	next, ok, err := Next(line, anchor, DayEnds, anchor.AddDate(0, 0, 20), ny)
	if err != nil || !ok {
		t.Fatalf("Next: ok=%v err=%v", ok, err)
	}
	if got := next.Format(time.RFC3339); got != "2026-03-15T23:59:59-04:00" {
		t.Errorf("next = %s, want 2026-03-15T23:59:59-04:00 (same wall clock, DST offset moved)", got)
	}
}

// The zones whose local MIDNIGHT does not exist — they spring forward AT 00:00 —
// are the ones the library's day grid gets wrong: it is built from January 1 at
// local midnight in the anchor's zone, so from the transition on, every
// occurrence lands a day early (see naked). A daily rule emitted the day before
// TWICE and never the gap day; a BYDAY or BYMONTHDAY rule simply landed on the
// wrong day, with no duplicate to notice it by.
func TestOccurrencesLandOnADayWithNoLocalMidnight(t *testing.T) {
	for _, c := range []struct{ zone, gap string }{
		{"America/Santiago", "2026-09-06"},
		{"America/Havana", "2026-03-08"},
		{"Atlantic/Azores", "2026-03-29"},
	} {
		t.Run(c.zone, func(t *testing.T) {
			loc, err := time.LoadLocation(c.zone)
			if err != nil {
				t.Skipf("no tzdata for %s: %v", c.zone, err)
			}
			// Parsed in UTC, so the fields are the LITERAL day: the one instant
			// this zone does not have is that day's own local midnight.
			day, err := time.Parse("2006-01-02", c.gap)
			if err != nil {
				t.Fatal(err)
			}
			y, mo, d := day.Date()
			endOfDay := func(offset int) time.Time {
				return time.Date(y, mo, d+offset, 23, 59, 59, 0, loc)
			}

			t.Run("daily crosses it exactly once", func(t *testing.T) {
				line, err := Compile("daily", nil)
				if err != nil {
					t.Fatal(err)
				}
				anchor := endOfDay(-2)
				cur := anchor
				for _, want := range []time.Time{endOfDay(-1), endOfDay(0), endOfDay(1)} {
					next, ok, err := Next(line, anchor, DayEnds, cur, loc)
					if err != nil || !ok {
						t.Fatalf("Next after %s: ok=%v err=%v", cur, ok, err)
					}
					if !next.Equal(want) {
						t.Fatalf("occurrence after %s = %s, want %s", cur.Format(time.RFC3339), next.Format(time.RFC3339), want.Format(time.RFC3339))
					}
					cur = next
				}
			})

			t.Run("a weekday rule keeps its weekday", func(t *testing.T) {
				line, err := Compile("weekly on "+strings.ToLower(day.Weekday().String()[:3]), nil)
				if err != nil {
					t.Fatal(err)
				}
				anchor := endOfDay(-7)
				next, ok, err := Next(line, anchor, DayEnds, anchor, loc)
				if err != nil || !ok {
					t.Fatalf("Next: ok=%v err=%v", ok, err)
				}
				if !next.Equal(endOfDay(0)) {
					t.Errorf("next = %s (%s), want %s (%s) — a weekly rule promised for the wrong weekday says nothing about it",
						next.Format(time.RFC3339), next.Weekday(), endOfDay(0).Format(time.RFC3339), day.Weekday())
				}
			})

			t.Run("a day-of-month rule keeps its day", func(t *testing.T) {
				line, err := Compile(fmt.Sprintf("monthly on %d", d), nil)
				if err != nil {
					t.Fatal(err)
				}
				anchor := endOfDay(-40) // the month before, whatever its length
				next, ok, err := Next(line, anchor, DayEnds, endOfDay(-1), loc)
				if err != nil || !ok {
					t.Fatalf("Next: ok=%v err=%v", ok, err)
				}
				if !next.Equal(endOfDay(0)) {
					t.Errorf("next = %s, want %s", next.Format(time.RFC3339), endOfDay(0).Format(time.RFC3339))
				}
			})
		})
	}
}

// The lapse count a late close reports reads the same grid, so the day with no
// local midnight went missing from it too — the series below lapsed seven days
// and six were reported.
func TestCountBetweenCountsADayWithNoLocalMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	line, err := Compile("daily", nil)
	if err != nil {
		t.Fatal(err)
	}
	anchor := time.Date(2026, 9, 5, 23, 59, 59, 0, loc) // promised for the 5th
	closedOn := time.Date(2026, 9, 13, 0, 0, 0, 0, loc) // cleared on the 13th
	n, err := CountBetween(line, anchor, DayEnds, anchor, closedOn, loc)
	if err != nil {
		t.Fatal(err)
	}
	if n != 7 {
		t.Errorf("skipped = %d, want 7 (6..12 September — the 6th is the day this zone has no midnight)", n)
	}
}

// An occurrence whose wall clock is one the zone SKIPS has no instant of its
// own, and time.Date resolves Santiago's BACKWARD, onto the previous day — the
// same defect one layer down. It is read the gap's width later instead (Wall),
// which here is the day the rule promised.
func TestAnOccurrenceInsideTheSkippedHourKeepsItsDay(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	line, err := Compile("monthly on 6", nil)
	if err != nil {
		t.Fatal(err)
	}
	anchor := time.Date(2026, 8, 6, 0, 30, 0, 0, loc) // 00:30 does not exist on 6 September
	next, ok, err := Next(line, anchor, DayEnds, anchor, loc)
	if err != nil || !ok {
		t.Fatalf("Next: ok=%v err=%v", ok, err)
	}
	if got := next.Format(time.RFC3339); got != "2026-09-06T01:30:00-03:00" {
		t.Errorf("next = %s, want 2026-09-06T01:30:00-03:00 — the promised day, past the hour the zone skips", got)
	}
}

// A late close is honest about the cycles it lapsed.
func TestCountBetweenReportsSkippedCycles(t *testing.T) {
	anchor := time.Date(2026, 3, 1, 23, 59, 59, 0, jst)
	line, err := Compile("monthly", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Promised for 1 March, closed on 15 May: 1 April and 1 May went by.
	closedAt := time.Date(2026, 5, 15, 12, 0, 0, 0, jst)
	next, ok, err := Next(line, anchor, DayEnds, closedAt, jst)
	if err != nil || !ok {
		t.Fatalf("Next: ok=%v err=%v", ok, err)
	}
	if got := next.Format(time.RFC3339); got != "2026-06-01T23:59:59+09:00" {
		t.Fatalf("next = %s, want 2026-06-01T23:59:59+09:00", got)
	}
	n, err := CountBetween(line, anchor, DayEnds, anchor, next, jst)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("skipped = %d, want 2 (1 April and 1 May)", n)
	}
}

func TestValidRejectsAStoredRuleThatStoppedParsing(t *testing.T) {
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := Valid("FREQ=MONTHLY;BYMONTHDAY=15", anchor, DayEnds, time.UTC); err != nil {
		t.Errorf("a good rule reported invalid: %v", err)
	}
	if err := Valid("FREQ=SOMETIMES", anchor, DayEnds, time.UTC); err == nil {
		t.Error("a rule that does not parse must be reported, or the series ends in silence")
	}
}

// Compile refuses a sub-daily rule at the door, but a shard furrow did not
// write can carry one — and it makes every close of that task expand a
// pathological number of occurrences. Valid reports it too, so `furrow lint`
// can see it.
func TestValidReportsWhatCompileRefuses(t *testing.T) {
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := Compile("FREQ=MINUTELY", nil); err == nil {
		t.Error("a sub-daily rule compiled")
	}
	if err := Valid("FREQ=MINUTELY;INTERVAL=1", anchor, DayEnds, time.UTC); err == nil {
		t.Error("a stored sub-daily rule was reported valid — lint would never see it")
	}
	if err := Valid("FREQ=DAILY", anchor, DayEnds, time.UTC); err != nil {
		t.Errorf("a daily rule was reported invalid: %v", err)
	}
}

// FREQ is only half the sub-daily story: BYHOUR/BYMINUTE/BYSECOND multiply a
// DAILY rule into the same thing, and furrow promises a date, not a time of day.
func TestSubDailyIsRefusedWhicheverSpellingAsksForIt(t *testing.T) {
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, spec := range []string{
		"FREQ=MINUTELY",
		"FREQ=DAILY;BYHOUR=0,1,2,3,4,5,6,7,8,9,10,11",
		"FREQ=DAILY;BYMINUTE=0,30",
		"FREQ=DAILY;BYSECOND=0,1",
	} {
		if line, err := Compile(spec, nil); err == nil {
			t.Errorf("Compile(%q) = %q, want a refusal", spec, line)
		}
		if err := Valid(spec, anchor, DayEnds, time.UTC); err == nil {
			t.Errorf("Valid(%q) accepted a stored sub-daily rule — lint would never see it", spec)
		}
	}
}

// A DTSTART furrow accepted would be dropped by the renderer and overwritten by
// the expander, so the rule on disk would disagree with what was typed. Both
// doors refuse it — and Valid is the one that can see a hand-edited shard, which
// is the case the expander ignores in silence forever.
func TestDtstartIsRefusedAtBothDoors(t *testing.T) {
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, spec := range []string{
		"FREQ=DAILY;DTSTART=20200101T000000Z",
		"DTSTART:20200101T000000Z\nRRULE:FREQ=DAILY",
		"dtstart;tzid=America/New_York:20200101T083000\nrrule:freq=daily",
		"FREQ=MONTHLY;DTSTART=20200101T000000Z;BYMONTHDAY=15",
		// No value of it is taken, so none is read: the library said `parsing
		// time "TWO" as "20060102T150405Z"` (t-9frn).
		"freq=daily;dtstart=two",
		"FREQ=DAILY;DTSTART",
		"DTSTART:two\nFREQ=DAILY",
	} {
		const why = "is not accepted — the series counts from the task's own date (its due, or its start when it has no due), which furrow stores as its repeat_anchor; drop the DTSTART"
		want := fmt.Sprintf("the DTSTART in %q %s", spec, why)
		if line, err := Compile(spec, nil); err == nil || err.Error() != want {
			t.Errorf("Compile(%q) = %q, %v; want %q", spec, line, err, want)
		}
		want = fmt.Sprintf("stored recurrence rule %q: the DTSTART %s", spec, why)
		if err := Valid(spec, anchor, DayEnds, time.UTC); err == nil || err.Error() != want {
			t.Errorf("Valid(%q) = %v; want %q", spec, err, want)
		}
	}
	// build assigns the anchor to the option's Dtstart, so a refusal that read
	// it there refused every rule.
	if err := Valid("FREQ=DAILY", anchor, DayEnds, time.UTC); err != nil {
		t.Errorf("a plain stored rule was reported invalid: %v", err)
	}
}

// A count must be a count.
func TestOutOfRangeCountIsRefused(t *testing.T) {
	for _, spec := range []string{"FREQ=DAILY;COUNT=-5", "daily for 0 times"} {
		if line, err := Compile(spec, nil); err == nil {
			t.Errorf("Compile(%q) = %q, want a refusal", spec, line)
		}
	}
}

// Bindable is the door a rule that can never fire again must not get through.
func TestBindableRejectsARuleWithNothingLeft(t *testing.T) {
	anchor := time.Date(2026, 3, 1, 23, 59, 59, 0, jst)
	if err := Bindable("FREQ=DAILY;COUNT=1", anchor, DayEnds, jst); err == nil {
		t.Error("a rule whose only occurrence is the anchor was called bindable")
	}
	if err := Bindable("FREQ=DAILY;COUNT=2", anchor, DayEnds, jst); err != nil {
		t.Errorf("a rule with one more occurrence was refused: %v", err)
	}
}

// Until hands app the terminator a refusal is worded from, as Count does for
// a COUNT: an UNTIL before the due is a different cause than a series of one,
// and only the line can tell the two apart (t-ny6w).
func TestUntilReadsTheStoredTerminator(t *testing.T) {
	want := time.Date(2026, 1, 1, 14, 59, 59, 0, time.UTC)
	compiled, err := Compile("daily until 2026-01-01", func(string) (time.Time, error) { return want, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		line string
		ok   bool
	}{
		{compiled, true},
		{"FREQ=WEEKLY;UNTIL=20260101T145959Z", true},
		{"FREQ=WEEKLY;UNTIL=20260101", true}, // a hand-edited bare DATE
		{"FREQ=DAILY", false},
		{"FREQ=DAILY;COUNT=3", false},
		{"FREQ=BOGUS", false},
	} {
		got, ok := Until(c.line, jst)
		if ok != c.ok || (ok && !got.Equal(want)) {
			t.Errorf("Until(%q) = (%s, %v), want (%s, %v)", c.line, got, ok, want, c.ok)
		}
	}
	// The refusal it words names no cause of its own.
	if err := Bindable("FREQ=DAILY;UNTIL=20260101T145959Z", time.Date(2027, 1, 4, 23, 59, 59, 0, jst), DayEnds, jst); !errors.Is(err, ErrNothingLeft) {
		t.Errorf("Bindable(an UNTIL before the anchor) = %v, want ErrNothingLeft", err)
	}
}

// A bare `monthly` takes its day from the ANCHOR, so anchoring one on the 31st
// skips exactly the months `monthly on 31` does — while naming no day at all.
// That is the spelling an operator reaches for first.
func TestSkipsSeesTheAnchorsDay(t *testing.T) {
	line, err := Compile("monthly", nil)
	if err != nil {
		t.Fatal(err)
	}
	onThe31st := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)
	if skip, ok := Skips(line, onThe31st, jst); !ok || skip.Day != 31 || skip.Period != Months {
		t.Errorf("Skips(bare monthly, anchored on the 31st) = (%+v, %v), want ({31 Months}, true)", skip, ok)
	}
	onThe15th := time.Date(2026, 1, 15, 23, 59, 59, 0, jst)
	if _, ok := Skips(line, onThe15th, jst); ok {
		t.Error("a rule anchored on the 15th lands every month; it must not be warned about")
	}
}

// The anchor arrives in whatever zone the caller holds it in — UTC, as the
// shard stores it — and the day it names is a fact of the BOARD's calendar.
// A local January 31 at 23:59:59 in a zone west of Greenwich is February 1 in
// UTC; a rule that names its day (`monthly on 31`) never looked at the anchor,
// but the BARE `monthly` reads the anchor's day and went silent on that UTC
// instant (measured on the pre-change tree, t-ax4c). The sibling functions
// already took loc, and now so does this one.
func TestSkipsReadsTheAnchorInTheBoardsCalendar(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	line, _ := Compile("monthly on 31", nil)
	local := time.Date(2026, 1, 31, 23, 59, 59, 0, ny)
	utc := local.UTC() // 2026-02-01T04:59:59Z
	if skip, ok := Skips(line, utc, ny); !ok || skip.Day != 31 || skip.Period != Months {
		t.Errorf("Skips(UTC anchor, board zone New York) = (%+v, %v), want ({31 Months}, true)", skip, ok)
	}
	bare, _ := Compile("monthly", nil)
	if skip, ok := Skips(bare, utc, ny); !ok || skip.Day != 31 {
		t.Errorf("a bare monthly anchored on the local 31st must be read as the 31st, got (%+v, %v)", skip, ok)
	}
}

// Lowercasing can change a string's LENGTH (İ becomes two runes), so an index
// taken from a lowercased copy and used to slice the original lands mid-rune
// and panics the process. The match is made on the original now.
func TestAMultibyteSpellingDoesNotPanic(t *testing.T) {
	until := time.Date(2026, 12, 31, 23, 59, 59, 0, jst)
	for _, spec := range []string{
		"monthly UNTİL 2026-12-31",
		"İmonthly for 3 times",
		"monthly Until 2026-12-31",
		"DAILY FOR 3 TIMES",
	} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("Compile(%q) panicked: %v", spec, r)
				}
			}()
			if _, err := Compile(spec, fixedDate(until)); err != nil {
				t.Logf("Compile(%q) refused: %v", spec, err) // a refusal is fine; a panic is not
			}
		}()
	}
}

// The terminator is recognised whatever case it is typed in, and the rest of
// the spelling survives intact.
func TestTerminatorsAreCaseInsensitive(t *testing.T) {
	until := time.Date(2026, 12, 31, 23, 59, 59, 0, jst)
	got, err := Compile("MONTHLY UNTIL 2026-12-31", fixedDate(until))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !strings.HasPrefix(got, "FREQ=MONTHLY") || !strings.Contains(got, "UNTIL=") {
		t.Errorf("Compile = %q, want a monthly rule with an UNTIL", got)
	}
	if got, err := Compile("DAILY FOR 3 TIMES", nil); err != nil || got != "FREQ=DAILY;COUNT=3" {
		t.Errorf("Compile = %q, %v; want FREQ=DAILY;COUNT=3", got, err)
	}
}

// A YEARLY rule names its month, so most days past 28 cannot skip anything:
// `yearly` anchored on January 31 lands every January. February 29 is the one
// exception — it exists only in leap years, so the rule jumps three years in
// four (measured: anchored 2028-02-29, the next occurrence is 2032-02-29) and
// must never be handed the monthly `on last` remedy.
func TestYearlySkipsOnlyOnFebruary29(t *testing.T) {
	feb29 := time.Date(2028, 2, 29, 23, 59, 59, 0, jst)
	jan31 := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)
	jun15 := time.Date(2026, 6, 15, 23, 59, 59, 0, jst)

	cases := []struct {
		name   string
		spec   string
		anchor time.Time
		want   Skip // the zero Skip means: say nothing
	}{
		{"bare yearly on the leap day", "yearly", feb29, Skip{Day: 29, Period: Years}},
		{"every 2 years on the leap day", "every 2 years", feb29, Skip{Day: 29, Period: Years}},
		{"every 3 years on the leap day", "every 3 years", feb29, Skip{Day: 29, Period: Years}},
		{"a raw leap-day line", "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29", feb29, Skip{Day: 29, Period: Years}},
		// The rule names the day outright, so the anchor's own day says nothing.
		{"a raw leap-day line anchored elsewhere", "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29", jun15, Skip{Day: 29, Period: Years}},
		// Only February fires, whatever FREQ asks for it.
		{"a monthly rule confined to February", "FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=29", feb29, Skip{Day: 29, Period: Years}},
		// Measured: a YEARLY rule WITH a BYMONTHDAY expands over all twelve
		// months, so it skips the Februarys — the months remedy is the right one.
		{"a raw yearly line naming no month", "FREQ=YEARLY;BYMONTHDAY=29", feb29, Skip{Day: 29, Period: Months}},
		{"yearly on January 31", "yearly", jan31, Skip{}},
		{"February's last day", "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1", feb29, Skip{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line, err := Compile(c.spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			skip, ok := Skips(line, c.anchor, c.anchor.Location())
			if !ok {
				skip = Skip{}
			}
			if skip != c.want {
				t.Errorf("Skips(%q, %s) = (%+v, %v), want %+v", line, c.anchor.Format("2006-01-02"), skip, ok, c.want)
			}
		})
	}
}

// The remedy the leap-day note prescribes has to be one that actually lands
// every year — the whole complaint about `on last` was that it was measured
// against the wrong frequency.
func TestTheLeapDayRemediesLandEveryYear(t *testing.T) {
	anchor := time.Date(2028, 2, 29, 23, 59, 59, 0, jst)
	for _, c := range []struct {
		spec   string
		anchor time.Time
		want   string
	}{
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1", anchor, "2029-02-28"},
		{"yearly", time.Date(2028, 2, 28, 23, 59, 59, 0, jst), "2029-02-28"},
	} {
		line, err := Compile(c.spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := Skips(line, c.anchor, c.anchor.Location()); ok {
			t.Errorf("%q was reported as skipping; it is the rule the note recommends", line)
		}
		next, ok, err := Next(line, c.anchor, DayEnds, c.anchor, jst)
		if err != nil || !ok {
			t.Fatalf("Next(%q): ok=%v err=%v", line, ok, err)
		}
		if got := next.Format("2006-01-02"); got != c.want {
			t.Errorf("Next(%q) = %s, want %s — the remedy must land the very next year", line, got, c.want)
		}
	}
}

// A rule whose period is a day or a week lands on whatever day comes next, so
// the anchor's day of the month says nothing about it.
func TestASubMonthlyRuleIsNeverReportedAsSkipping(t *testing.T) {
	onThe31st := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)
	for _, spec := range []string{"daily", "every 3 days", "weekly"} {
		line, err := Compile(spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if skip, ok := Skips(line, onThe31st, onThe31st.Location()); ok {
			t.Errorf("%q anchored on the 31st was reported as skipping (%+v)", spec, skip)
		}
	}
}

// The anchor is not required to lie on the rule's lattice, and the library does
// not fold an unsynchronized one in — the case RFC 5545 §3.8.5.3 leaves
// undefined. OffLattice is how the caller can say so at bind time, rather than
// letting a `for n times` rule hand out one occurrence more than it reads like.
func TestOffLatticeReportsTheRulesOwnFirstDate(t *testing.T) {
	friday := time.Date(2026, 9, 18, 23, 59, 59, 0, jst)
	monday := time.Date(2026, 9, 21, 23, 59, 59, 0, jst)
	cases := []struct {
		name   string
		spec   string
		anchor time.Time
		want   time.Time // zero when the anchor is ON the lattice
	}{
		{"weekly on mon anchored on a Friday", "weekly on mon for 3 times", friday, monday},
		{"weekly on mon anchored on a Monday", "weekly on mon for 3 times", monday, time.Time{}},
		{"a COUNT of 1 hides the same asymmetry", "weekly on mon for 1 times", friday, monday},
		{"daily lands on every anchor", "daily", friday, time.Time{}},
		{"a bare monthly takes the anchor's own day", "monthly", friday, time.Time{}},
		{"a day-of-month rule anchored elsewhere", "monthly on 31", time.Date(2026, 3, 15, 23, 59, 59, 0, jst), time.Date(2026, 3, 31, 23, 59, 59, 0, jst)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line, err := Compile(c.spec, nil)
			if err != nil {
				t.Fatalf("Compile(%q): %v", c.spec, err)
			}
			first, off := OffLattice(line, c.anchor, DayEnds, jst)
			if off != !c.want.IsZero() {
				t.Fatalf("OffLattice(%q) = (%s, %v), want off=%v", line, first.Format(time.RFC3339), off, !c.want.IsZero())
			}
			if off && !first.Equal(c.want) {
				t.Errorf("first date = %s, want %s", first.Format(time.RFC3339), c.want.Format(time.RFC3339))
			}
		})
	}

	// A raw RRULE line — the escape hatch for what the short grammar cannot say —
	// is read exactly the same way.
	if first, off := OffLattice("FREQ=WEEKLY;BYDAY=MO", friday, DayEnds, jst); !off || !first.Equal(monday) {
		t.Errorf("OffLattice(raw RRULE) = (%s, %v), want (%s, true)", first.Format(time.RFC3339), off, monday.Format(time.RFC3339))
	}
	// A stored rule that no longer parses is `lint`'s finding (repeat-invalid),
	// not this one's: a note naming no date would say less than silence.
	if _, off := OffLattice("FREQ=NONSENSE", friday, DayEnds, jst); off {
		t.Error("an unparseable rule was reported as off-lattice")
	}
}

// A MONTHLY rule's INTERVAL decides which months it visits, so a day only the
// months it never visits lack is not a day it skips. `every 6 months on 31`
// reaches January and July, both of which have a 31st — the note that said
// otherwise also prescribed `on last`, a remedy for a rule that was already
// landing every time.
func TestSkipsNarrowsToTheMonthsAnIntervalReaches(t *testing.T) {
	jan31 := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)
	jan30 := time.Date(2026, 1, 30, 23, 59, 59, 0, jst)
	apr30 := time.Date(2026, 4, 30, 23, 59, 59, 0, jst)
	mar31 := time.Date(2026, 3, 31, 23, 59, 59, 0, jst)
	for _, c := range []struct {
		name   string
		spec   string
		anchor time.Time
		want   Skip
	}{
		{"every 6 months on 31 from January", "every 6 months on 31", jan31, Skip{}},
		{"every 12 months on 30 from April", "every 12 months on 30", apr30, Skip{}},
		// January, May, September — every one of them has a 30th.
		{"a bare every-4-months anchored on the 30th", "every 4 months", jan30, Skip{}},
		// March and September: September has no 31st, so this one really skips.
		{"every 6 months on 31 from March", "every 6 months on 31", mar31, Skip{Day: 31, Period: Months}},
		// January, May, September again — September has no 31st.
		{"every 4 months on 31 from January", "every 4 months on 31", jan31, Skip{Day: 31, Period: Months}},
		// Coprime with 12, so the lattice reaches every month after all.
		{"every 5 months on 31 from January", "every 5 months on 31", jan31, Skip{Day: 31, Period: Months}},
		{"plain monthly on 31 still skips", "monthly on 31", jan31, Skip{Day: 31, Period: Months}},
	} {
		t.Run(c.name, func(t *testing.T) {
			line, err := Compile(c.spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			skip, ok := Skips(line, c.anchor, jst)
			if !ok {
				skip = Skip{}
			}
			if skip != c.want {
				t.Errorf("Skips(%q anchored %s) = (%+v, %v), want %+v",
					line, c.anchor.Format("2006-01-02"), skip, ok, c.want)
			}
			if c.want == (Skip{}) {
				assertEveryOccurrenceLands(t, line, c.anchor)
			}
		})
	}
}

// assertEveryOccurrenceLands walks the series and fails if any period is
// skipped — the fact a silent Skips is claiming.
func assertEveryOccurrenceLands(t *testing.T, line string, anchor time.Time) {
	t.Helper()
	want := anchor.Day()
	cur := anchor
	for i := 0; i < 8; i++ {
		next, ok, err := Next(line, anchor, DayEnds, cur, jst)
		if err != nil || !ok {
			t.Fatalf("Next(%q) after %s: ok=%v err=%v", line, cur.Format("2006-01-02"), ok, err)
		}
		if next.Day() != want {
			t.Fatalf("occurrence %d of %q is %s — the rule does skip, so the note was right",
				i, line, next.Format("2006-01-02"))
		}
		// The day alone cannot tell a series that advances from one that
		// stands still (#392: a weekly series handed back the day it closed on
		// and the shape-only assertion stayed green).
		if !next.After(cur) {
			t.Fatalf("occurrence %d of %q is %s, not after %s — the series stands still",
				i, line, next.Format(time.RFC3339), cur.Format(time.RFC3339))
		}
		cur = next
	}
}

// A rule that fires in February alone misses a whole YEAR when it names the
// 29th, whatever spelling gets it there — the leap-day note and its remedy,
// not the monthly `on last` one.
func TestAnIntervalConfinedToFebruarySkipsYears(t *testing.T) {
	feb29 := time.Date(2028, 2, 29, 23, 59, 59, 0, jst)
	line, err := Compile("every 12 months on 29", nil)
	if err != nil {
		t.Fatal(err)
	}
	skip, ok := Skips(line, feb29, jst)
	if !ok || skip != (Skip{Day: 29, Period: Years}) {
		t.Errorf("Skips(%q anchored on a February 29) = (%+v, %v), want ({29 Years}, true): the rule visits February and nothing else", line, skip, ok)
	}
}

// BYMONTH filters the months the frequency reaches; it does not add any. A
// February named by a rule whose lattice never reaches February is not a month
// the rule skips.
func TestByMonthCannotNameAMonthTheLatticeMisses(t *testing.T) {
	jan31 := time.Date(2026, 1, 31, 23, 59, 59, 0, jst)
	if skip, ok := Skips("FREQ=MONTHLY;INTERVAL=2;BYMONTH=1,2;BYMONTHDAY=31", jan31, jst); ok {
		t.Errorf("Skips = (%+v, true); the odd-month lattice never reaches February, so nothing is skipped", skip)
	}
}

// A ±5th weekday is the same RFC 5545 skip as day 31: `monthly on 5th fri`
// lands 4 or 5 times a year (measured: anchored 2027-01-29, the next is
// 2027-04-30), and it bound with no note while `monthly on 31` said so. Only
// the shapes that mean "the month's 5th" are reported — a mixed list, a 5th of
// the YEAR and a 5th of a set that every month fills all land every period.
func TestAFifthWeekdaySkips(t *testing.T) {
	jan29 := time.Date(2027, 1, 29, 23, 59, 59, 0, jst) // the 5th Friday of January
	mar15 := time.Date(2027, 3, 15, 23, 59, 59, 0, jst)
	for _, c := range []struct {
		name   string
		spec   string
		anchor time.Time
		want   Skip // the zero Skip means: say nothing
		years  bool // for a silent case: the period every occurrence lands in
	}{
		{"monthly on 5th fri", "monthly on 5th fri", jan29, Skip{Period: Months, Nth: 5, Weekday: time.Friday}, false},
		{"a raw fifth-to-last Friday", "FREQ=MONTHLY;BYDAY=-5FR", jan29, Skip{Period: Months, Nth: -5, Weekday: time.Friday}, false},
		{"the 5th of the month's Fridays", "FREQ=MONTHLY;BYDAY=FR;BYSETPOS=5", jan29, Skip{Period: Months, Nth: 5, Weekday: time.Friday}, false},
		{"every 2 months on 5th fri", "every 2 months on 5th fri", jan29, Skip{Period: Months, Nth: 5, Weekday: time.Friday}, false},
		{"the fifth-to-last by position", "FREQ=MONTHLY;BYDAY=FR;BYSETPOS=-5", jan29, Skip{Period: Months, Nth: -5, Weekday: time.Friday}, false},
		{"a yearly rule confined to January", "FREQ=YEARLY;BYMONTH=1;BYDAY=+5FR", jan29, Skip{Period: Years, Nth: 5, Weekday: time.Friday, Month: time.January}, false},
		// A MONTHLY rule that fires in one month of the year skips years too: the
		// one Years shape the short grammar reaches, and a raw BYMONTH.
		{"every 12 months on 5th fri", "every 12 months on 5th fri", jan29, Skip{Period: Years, Nth: 5, Weekday: time.Friday, Month: time.January}, false},
		{"a monthly rule confined to June", "FREQ=MONTHLY;BYMONTH=6;BYDAY=+5SA", jan29, Skip{Period: Years, Nth: 5, Weekday: time.Saturday, Month: time.June}, false},
		// The month is the rule's, not the anchor's: anchored off the lattice in
		// March, the rule still fires in January alone.
		{"the same rule anchored in March", "FREQ=YEARLY;BYMONTH=1;BYDAY=+5FR", mar15, Skip{Period: Years, Nth: 5, Weekday: time.Friday, Month: time.January}, false},
		{"monthly on 4th fri", "monthly on 4th fri", jan29, Skip{}, false},
		{"monthly on last fri", "monthly on last fri", jan29, Skip{}, false},
		{"the 5th Friday of the year", "FREQ=YEARLY;BYDAY=+5FR", jan29, Skip{}, true},
		{"the 5th weekday of the month", "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=5", jan29, Skip{}, false},
		// Where a 5th Friday exists it is the last, so every month has one of the two.
		{"a 5th or last Friday", "FREQ=MONTHLY;BYDAY=+5FR,-1FR", jan29, Skip{}, false},
		// A YEARLY BYSETPOS counts across every month BYMONTH names, so with two
		// of them a 5th Friday always exists.
		{"the 5th Friday of January and April together", "FREQ=YEARLY;BYMONTH=1,4;BYDAY=FR;BYSETPOS=5", jan29, Skip{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			line, err := Compile(c.spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			skip, ok := Skips(line, c.anchor, jst)
			if !ok {
				skip = Skip{}
			}
			if skip != c.want {
				t.Errorf("Skips(%q anchored %s) = (%+v, %v), want %+v",
					line, c.anchor.Format("2006-01-02"), skip, ok, c.want)
			}
			if c.want == (Skip{}) {
				assertLandsEveryPeriod(t, line, c.anchor, c.years)
			}
		})
	}
}

// assertLandsEveryPeriod walks the series and fails unless each occurrence
// falls in the month (or year) after the one before it — the fact a silent
// Skips is claiming about a weekday rule, whose day of the month moves.
func assertLandsEveryPeriod(t *testing.T, line string, anchor time.Time, years bool) {
	t.Helper()
	period := func(d time.Time) int {
		d = d.In(jst)
		if years {
			return d.Year()
		}
		return d.Year()*12 + int(d.Month()) - 1
	}
	cur := anchor
	for i := 0; i < 12; i++ {
		next, ok, err := Next(line, anchor, DayEnds, cur, jst)
		if err != nil || !ok {
			t.Fatalf("Next(%q) after %s: ok=%v err=%v", line, cur.Format("2006-01-02"), ok, err)
		}
		if gap := period(next) - period(cur); gap != 1 {
			t.Fatalf("occurrence %d of %q is %s, %d periods after %s — it does not land every period, so silence is wrong",
				i, line, next.Format("2006-01-02"), gap, cur.Format("2006-01-02"))
		}
		cur = next
	}
}

// A day counted from the end of its period is missing from the same periods as
// the day counted from the start, and a year has three days of its own that not
// every year has: the 366th, a day of week 53, and the 53rd of a weekday. Each
// answer is held to the series itself: a rule Skips reports leaves a period
// empty, and one it is silent about never does.
func TestSkipsFromEitherEndOfThePeriod(t *testing.T) {
	at := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 23, 59, 59, 0, jst) }
	jan1, leap := at(2027, 1, 1), at(2028, 1, 1)
	for _, c := range []struct {
		line   string
		anchor time.Time
		want   Skip // the zero Skip means: say nothing
		years  bool // the period that must, or must not, stand empty
	}{
		{"FREQ=MONTHLY;BYMONTHDAY=-31", jan1, Skip{Day: -31, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=-30", jan1, Skip{Day: -30, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=-29", jan1, Skip{Day: -29, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=-28", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=1", jan1, Skip{}, false},
		// January and July, where a 31st-to-last day exists; and February alone.
		{"FREQ=YEARLY;BYMONTH=1,7;BYMONTHDAY=-31", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-29", leap, Skip{Day: -29, Period: Years}, true},
		{"FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=-29", leap, Skip{Day: -29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=1", leap, Skip{}, true},

		// A list lands wherever any of its days does, so it answers for the
		// entry nearest an end, whichever comes first in the line.
		{"FREQ=MONTHLY;BYMONTHDAY=28,29,30,31;BYSETPOS=-1", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=30,-1", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=15,31", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=1,-31", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=30,31", jan1, Skip{Day: 30, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=31,30", jan1, Skip{Day: 30, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=-31,-30", jan1, Skip{Day: -30, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=31,-29", jan1, Skip{Day: -29, Period: Months}, false},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=28,29", leap, Skip{}, true},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30,29", leap, Skip{Day: 29, Period: Years}, true},

		// A BYSETPOS lands only where the list has that many days. MONTHLY
		// counts them in the month, from either end.
		{"FREQ=MONTHLY;BYMONTHDAY=1,31;BYSETPOS=1", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=1,31;BYSETPOS=2", jan1, Skip{Day: 31, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=1,31;BYSETPOS=-2", jan1, Skip{Day: 31, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=1,31;BYSETPOS=2,1", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=-1,-30;BYSETPOS=2", jan1, Skip{Day: -30, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=28,29,30,31;BYSETPOS=2", jan1, Skip{Day: 29, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=28,29,30,31;BYSETPOS=-3", jan1, Skip{Day: 30, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=31;BYSETPOS=-1", jan1, Skip{Day: 31, Period: Months}, false},
		{"FREQ=MONTHLY;BYMONTHDAY=15;BYSETPOS=1", jan1, Skip{}, false},
		{"FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=1,29;BYSETPOS=2", leap, Skip{Day: 29, Period: Years}, true},
		{"FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=1,29;BYSETPOS=1", leap, Skip{}, true},
		// The 30th IS the last day of a 30-day month, so only 31 days hold two.
		{"FREQ=MONTHLY;BYMONTHDAY=30,-1;BYSETPOS=2", jan1, Skip{Day: 31, Period: Months}, false},
		// YEARLY counts them across the year: seven 31sts in every year, and a
		// twelfth 29th only where February has one.
		{"FREQ=YEARLY;BYMONTHDAY=31;BYSETPOS=-1", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYMONTHDAY=31;BYSETPOS=7", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYMONTHDAY=29;BYSETPOS=11", leap, Skip{}, true},
		{"FREQ=YEARLY;BYMONTHDAY=29;BYSETPOS=12", leap, Skip{Day: 29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTHDAY=-29;BYSETPOS=-12", leap, Skip{Day: -29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29;BYSETPOS=1", leap, Skip{Day: 29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=28,29;BYSETPOS=-1", leap, Skip{}, true},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=28,29;BYSETPOS=2", leap, Skip{Day: 29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTH=2,3;BYMONTHDAY=29;BYSETPOS=1", leap, Skip{}, true},
		{"FREQ=YEARLY;BYMONTH=2,3;BYMONTHDAY=29;BYSETPOS=-2", leap, Skip{Day: 29, Period: Years}, true},
		{"FREQ=YEARLY;BYYEARDAY=1,366;BYSETPOS=-1", leap, Skip{}, true},
		{"FREQ=YEARLY;BYYEARDAY=1,366;BYSETPOS=2", leap, Skip{YearDay: 366, Period: Years}, true},
		{"FREQ=YEARLY;BYYEARDAY=366;BYSETPOS=1", leap, Skip{YearDay: 366, Period: Years}, true},
		// DAILY counts them in the day, which says nothing about the month.
		{"FREQ=DAILY;BYMONTHDAY=31;BYSETPOS=1", jan1, Skip{Day: 31, Period: Months}, false},

		// A rule that names no day takes the anchor's in every month its BYMONTH
		// names, or in the anchor's own month when it names none.
		{"FREQ=YEARLY;BYSETPOS=1", at(2028, 2, 29), Skip{Day: 29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTH=1,2,3;BYSETPOS=2", at(2027, 1, 31), Skip{}, true},
		{"FREQ=YEARLY;BYMONTH=1,2,3;BYSETPOS=3", at(2028, 1, 29), Skip{Day: 29, Period: Years}, true},
		{"FREQ=YEARLY;BYMONTH=1,2,3", at(2027, 1, 31), Skip{Day: 31, Period: Months}, false},
		{"FREQ=YEARLY;BYMONTH=2", at(2028, 1, 29), Skip{Day: 29, Period: Years}, true},
		// Ascension Day, 39 days after Easter: the rule names it, not the anchor.
		{"FREQ=MONTHLY;BYEASTER=39;BYSETPOS=1", at(2025, 5, 29), Skip{}, true},

		{"FREQ=MONTHLY;BYDAY=FR;BYSETPOS=5,-5", jan1, Skip{Nth: 5, Weekday: time.Friday, Period: Months}, false},
		{"FREQ=MONTHLY;BYDAY=FR;BYSETPOS=4,5", jan1, Skip{}, false},
		// A number beside its own plain weekday adds no day.
		{"FREQ=MONTHLY;BYDAY=FR,+1FR;BYSETPOS=5", jan1, Skip{Nth: 5, Weekday: time.Friday, Period: Months}, false},
		{"FREQ=MONTHLY;BYDAY=+5FR,FR", jan1, Skip{}, false},
		// One 5th Friday a year, out of the four or five that every year has.
		{"FREQ=YEARLY;BYMONTH=1,2,3,4,5,6,7,8,9,10,11,12;BYDAY=+5FR;BYSETPOS=1", jan1, Skip{}, true},

		{"FREQ=YEARLY;BYYEARDAY=366", leap, Skip{YearDay: 366, Period: Years}, true},
		{"FREQ=YEARLY;BYYEARDAY=-366", leap, Skip{YearDay: -366, Period: Years}, true},
		{"FREQ=DAILY;BYYEARDAY=366", leap, Skip{YearDay: 366, Period: Years}, true},
		{"FREQ=YEARLY;BYYEARDAY=366,-366", leap, Skip{YearDay: 366, Period: Years}, true},
		{"FREQ=YEARLY;BYYEARDAY=1,366", leap, Skip{}, true},
		{"FREQ=YEARLY;BYYEARDAY=365", leap, Skip{}, true},
		{"FREQ=YEARLY;BYYEARDAY=-1", leap, Skip{}, true},
		{"FREQ=YEARLY;BYYEARDAY=1", leap, Skip{}, true},

		// A week belongs to the year its Thursday is in.
		{"FREQ=YEARLY;BYWEEKNO=53;BYDAY=TH", jan1, Skip{Week: 53, Period: Years}, true},
		{"FREQ=YEARLY;BYWEEKNO=-53;BYDAY=TH", jan1, Skip{Week: -53, Period: Years}, true},
		{"FREQ=YEARLY;BYWEEKNO=52,53;BYDAY=TH", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYWEEKNO=52;BYDAY=TH", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYWEEKNO=-1;BYDAY=TH", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYWEEKNO=1;BYDAY=TH", jan1, Skip{}, true},

		{"FREQ=YEARLY;BYDAY=53MO", jan1, Skip{Nth: 53, Weekday: time.Monday, Period: Years}, true},
		{"FREQ=YEARLY;BYDAY=-53SU", jan1, Skip{Nth: -53, Weekday: time.Sunday, Period: Years}, true},
		{"FREQ=YEARLY;BYDAY=MO;BYSETPOS=53", jan1, Skip{Nth: 53, Weekday: time.Monday, Period: Years}, true},
		{"FREQ=YEARLY;BYDAY=52MO", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYDAY=-1MO", jan1, Skip{}, true},
		{"FREQ=YEARLY;BYDAY=+1MO", jan1, Skip{}, true},
	} {
		skip, ok := Skips(c.line, c.anchor, jst)
		if ok != (c.want != Skip{}) || skip != c.want {
			t.Errorf("Skips(%q) = (%+v, %v), want %+v", c.line, skip, ok, c.want)
		}
		if got := leavesAPeriodEmpty(t, c.line, c.anchor, c.years); got != ok {
			t.Errorf("%q leaves a period empty = %v, and Skips said %v", c.line, got, ok)
		}
	}
}

// Two shapes skip in silence, by choice: no one day names the periods they skip.
// `2,-30` is two days in a month of 30 and one in a month of 31, and the first
// 5th Friday out of January and April is missing in the years neither has one.
func TestSkipsIsSilentWhereNoOneDayIsMissing(t *testing.T) {
	jan1 := time.Date(2027, 1, 1, 23, 59, 59, 0, jst)
	for _, c := range []struct {
		line  string
		years bool
	}{
		{"FREQ=MONTHLY;BYMONTHDAY=2,-30;BYSETPOS=2", false},
		{"FREQ=YEARLY;BYMONTH=1,4;BYDAY=+5FR;BYSETPOS=1", true},
	} {
		if skip, ok := Skips(c.line, jan1, jst); ok {
			t.Errorf("Skips(%q) = %+v, want silence", c.line, skip)
		}
		if !leavesAPeriodEmpty(t, c.line, jan1, c.years) {
			t.Errorf("%q leaves no period empty, so it belongs in the table above", c.line)
		}
	}
}

// leavesAPeriodEmpty walks 60 occurrences and reports whether two in a row are
// more than one month, or one year, apart.
func leavesAPeriodEmpty(t *testing.T, line string, anchor time.Time, years bool) bool {
	t.Helper()
	period := func(d time.Time) int {
		if years {
			return d.Year()
		}
		return d.Year()*12 + int(d.Month())
	}
	cur, ok, err := Next(line, anchor, DayEnds, anchor.Add(-time.Second), jst)
	for i := 0; i < 60; i++ {
		if err != nil || !ok {
			t.Fatalf("Next(%q), occurrence %d: ok=%v err=%v", line, i, ok, err)
		}
		var next time.Time
		if next, ok, err = Next(line, anchor, DayEnds, cur, jst); ok && period(next)-period(cur) > 1 {
			return true
		}
		cur = next
	}
	return false
}

// COUNT=0 is the one count the parsed option cannot hold: it is spelled with
// the same zero as "no terminator", so it passed every check and the term was
// dropped on the way to disk — a bounded rule stored as an endless one, at exit
// 0. It is refused like every other spelling of the same mistake.
func TestZeroCountIsRefusedRatherThanDropped(t *testing.T) {
	for _, spec := range []string{
		"FREQ=DAILY;COUNT=0",
		"RRULE:FREQ=WEEKLY;COUNT=0",
		"FREQ=MONTHLY;COUNT=00;BYMONTHDAY=15",
		"rrule:COUNT=0;FREQ=DAILY",
	} {
		line, err := Compile(spec, nil)
		if err == nil {
			t.Errorf("Compile(%q) = %q, want a refusal — the COUNT term is gone from what would be stored", spec, line)
		}
	}
	// A count that is a count still compiles, and keeps its term.
	if got, err := Compile("FREQ=DAILY;COUNT=3", nil); err != nil || got != "FREQ=DAILY;COUNT=3" {
		t.Errorf("Compile = %q, %v; want FREQ=DAILY;COUNT=3", got, err)
	}
}

// A rule promises a DAY. The Greenland zones spring forward AT 23:00, so a
// lattice point at 23:59:59 has no instant of its own once a year — and pushing
// it forward to the first instant that does exist crossed midnight, handing a
// Saturday chore out on a Sunday. The backward reading is 22:59:59 that same
// evening, which is the day the rule named.
func TestAnOccurrenceKeepsItsDayWhenTheEveningHasAGap(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	// 2027-03-20 is a Saturday; the zone's gap falls on 2027-03-27, the next one.
	anchor := time.Date(2027, 3, 20, 23, 59, 59, 0, nuuk)
	cur := anchor
	for i := 0; i < 4; i++ {
		next, ok, err := Next("FREQ=WEEKLY", anchor, DayEnds, cur, nuuk)
		if err != nil || !ok {
			t.Fatalf("Next after %s: ok=%v err=%v", cur.Format(time.RFC3339), ok, err)
		}
		if next.Weekday() != time.Saturday {
			t.Errorf("occurrence %d = %s (%s), want a Saturday — a weekly rule recurs on its anchor's weekday",
				i, next.Format(time.RFC3339), next.Weekday())
		}
		// Strictly after, every step. An occurrence clamped onto the gap day
		// reads back as an earlier wall clock than the lattice point it came
		// from, so a search that compared in the expander's frame handed the
		// same day back and the series stood still — on a date that is a
		// Saturday, which is why a weekday assertion alone cannot see it.
		if !next.After(cur) {
			t.Fatalf("occurrence %d = %s did not advance past %s — the series stands still",
				i, next.Format(time.RFC3339), cur.Format(time.RFC3339))
		}
		cur = next
	}
	// The occurrence on the gap day itself is the last instant of that day the
	// zone has, which is where the same board's `--due 2027-03-27` also lands.
	got, _, err := Next("FREQ=WEEKLY", anchor, DayEnds, time.Date(2027, 3, 26, 0, 0, 0, 0, nuuk), nuuk)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2027, 3, 27, 23, 59, 59, 0, nuuk); !got.Equal(want) {
		t.Errorf("the gap day's occurrence = %s, want %s (what a bare --due for that day binds)",
			got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// A zone that skips local MIDNIGHT is the other half of the same rule, and it
// still resolves forward: the backward answer there falls off the promised day
// altogether.
func TestAnOccurrenceMovesForwardWhenMidnightItselfIsMissing(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	// Santiago springs forward at 00:00 on 2026-09-06; a rule landing at 00:30
	// that day has no instant of its own.
	anchor := time.Date(2026, 8, 30, 0, 30, 0, 0, scl)
	got, ok, err := Next("FREQ=WEEKLY", anchor, DayEnds, time.Date(2026, 9, 5, 0, 0, 0, 0, scl), scl)
	if err != nil || !ok {
		t.Fatalf("Next: ok=%v err=%v", ok, err)
	}
	if y, mo, d := got.Date(); y != 2026 || mo != time.September || d != 6 {
		t.Errorf("occurrence = %s, want it on 2026-09-06 — the day the rule named", got.Format(time.RFC3339))
	}
}

// A stored line with COUNT=0 is what Compile refuses in the other spelling;
// Valid read the parsed option, on which a zero count is "no count", and let
// it through (an endless series where a bounded one was written).
func TestValidRefusesAZeroCount(t *testing.T) {
	anchor := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	if err := Valid("FREQ=DAILY;COUNT=0", anchor, DayEnds, nil); err == nil || !strings.Contains(err.Error(), "count") {
		t.Errorf("Valid(COUNT=0) = %v; want a count refusal", err)
	}
	if err := Valid("FREQ=DAILY;COUNT=3", anchor, DayEnds, nil); err != nil {
		t.Errorf("Valid(COUNT=3) = %v; want ok", err)
	}
}

// A stored line's COUNT or INTERVAL is refused in furrow's words, the number
// past an int included: the library said `strconv.Atoi: … value out of range`
// (t-ha50).
func TestAStoredRulesNumberIsRefusedInFurrowsWords(t *testing.T) {
	anchor := time.Date(2026, 12, 1, 23, 59, 59, 0, jst)
	for line, want := range map[string]string{
		"FREQ=DAILY;COUNT=99999999999999999999":    "the count must be at most 9223372036854775807",
		"FREQ=DAILY;INTERVAL=99999999999999999999": "the interval must be at most 10000",
		"FREQ=DAILY;INTERVAL=10001":                "the interval must be at most 10000",
		"FREQ=DAILY;INTERVAL=-1":                   "the interval must be a positive whole number",
		"FREQ=DAILY;COUNT=two":                     "the count must be a positive whole number",
	} {
		err := Valid(line, anchor, DayEnds, jst)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "strconv") {
			t.Errorf("Valid(%q) = %v, want it to say %q", line, err, want)
		}
	}
}

// A BY… part whose value cannot be read is refused in furrow's words, typed or
// stored, as a COUNT and an INTERVAL are: which part, and what it must be. The
// library said `strconv.Atoi: parsing "TWO": invalid syntax`, naming no part
// and in capitals nobody typed (t-s000). A number out of the part's bounds is
// the same mistake, and reads as the same sentence.
func TestAByPartsValueIsRefusedInFurrowsWords(t *testing.T) {
	const big = "99999999999999999999"
	const several = ", or several with commas between them"
	list := func(bounds string) string { return "must be a whole number " + bounds + several }
	const weekday = "must be a weekday (MO, TU, WE, TH, FR, SA, SU), alone or after a whole number from 1 to 53 or from -1 to -53 (2TU, -1FR)" + several
	anchor := time.Date(2026, 12, 1, 23, 59, 59, 0, jst)
	for _, c := range []struct {
		part   string
		values []string
		why    string
	}{
		{"BYMONTH", []string{"jan", "", big, "0", "13", "-1", "1,x"}, list("from 1 to 12")},
		{"BYMONTHDAY", []string{"two", "", big, "-" + big, "0", "32", "-32", "1,,2", "1, 2", "1.5"}, list("from 1 to 31 or from -1 to -31")},
		{"BYYEARDAY", []string{"x", "", big, "0", "367", "-367"}, list("from 1 to 366 or from -1 to -366")},
		{"BYWEEKNO", []string{"x", "", big, "0", "54", "-54"}, list("from 1 to 53 or from -1 to -53")},
		{"BYSETPOS", []string{"x", "", big, "0", "367", "-367"}, list("from 1 to 366 or from -1 to -366")},
		{"BYEASTER", []string{"x", "", big, "1,x"}, list("from -80 to 250")},
		{"BYDAY", []string{"xx", "", "f", "2", "friday", "+afr", big + "fr", "mo,,fr", "mo, fr", "2.5fr"}, weekday},
	} {
		for _, v := range c.values {
			line := "freq=yearly;" + strings.ToLower(c.part) + "=" + v
			want := fmt.Sprintf("the %s in %q %s", c.part, line, c.why)
			if got, err := Compile(line, nil); err == nil || err.Error() != want {
				t.Errorf("Compile(%q) = %q, %v; want %q", line, got, err, want)
			}
			want = fmt.Sprintf("stored recurrence rule %q: the %s %s", line, c.part, c.why)
			if err := Valid(line, anchor, DayEnds, jst); err == nil || err.Error() != want {
				t.Errorf("Valid(%q) = %v; want %q", line, err, want)
			}
		}
	}
	// No value of these is taken, so the refusal does not ask for another one.
	for _, part := range []string{"BYHOUR", "BYMINUTE", "BYSECOND"} {
		for _, v := range []string{"x", "", big, "9", "99"} {
			line, want := "FREQ=DAILY;"+part+"="+v, part+" makes a rule fire more than once a day"
			if got, err := Compile(line, nil); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Compile(%q) = %q, %v; want %q", line, got, err, want)
			}
			if err := Valid(line, anchor, DayEnds, jst); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Valid(%q) = %v; want %q", line, err, want)
			}
		}
	}
	// Each bound, and each spelling the library takes, is still taken.
	for _, line := range []string{
		"FREQ=YEARLY;BYMONTH=1,12", "FREQ=MONTHLY;BYMONTHDAY=1,+31,-1,-31", "FREQ=YEARLY;BYYEARDAY=1,366,-1,-366",
		"FREQ=YEARLY;BYWEEKNO=1,53,-1,-53", "FREQ=YEARLY;BYDAY=MO;BYSETPOS=1,366,-1,-366", "FREQ=YEARLY;BYEASTER=-80,0,250",
		"FREQ=YEARLY;BYDAY=MO,TU,WE,TH,FR,SA,SU,53MO,+1TU,-53SU",
	} {
		if _, err := Compile(line, nil); err != nil {
			t.Errorf("Compile(%q) = %v, want it taken", line, err)
		}
	}
}

// An UNTIL and a WKST that cannot be read are refused as a BY… part is
// (t-s000), and so are a FREQ and a part no rule has (t-9frn). The library said
// `parsing time "TWO" as "20060102T150405Z": cannot parse "TWO" as "2006"`,
// `undefined weekday: XX`, `undefined frequency: TWO` and `unknown RRULE
// property: FOO`. An UNTIL at Go's zero time it read as no UNTIL, so the rule
// was stored with no end.
func TestAPartThatCannotBeReadIsRefusedInFurrowsWords(t *testing.T) {
	const until = "must be a date that exists, as YYYYMMDD (the whole day), or an instant in UTC, as YYYYMMDDTHHMMSSZ"
	const zero = "is before every date a series can have, so it ends nothing — write the last date, as YYYYMMDD (the whole day), or an instant in UTC, as YYYYMMDDTHHMMSSZ"
	const wkst = "must be a weekday (MO, TU, WE, TH, FR, SA, SU)"
	const freq = "must be one of DAILY, WEEKLY, MONTHLY, YEARLY"
	const none = "names no part of a rule; write one of FREQ, INTERVAL, COUNT, UNTIL, WKST, BYDAY, BYMONTH, BYMONTHDAY, BYYEARDAY, BYWEEKNO, BYSETPOS, BYEASTER, or drop it"
	anchor := time.Date(2026, 12, 1, 23, 59, 59, 0, jst)
	midnight := func(day string) (time.Time, error) { return time.Parse(time.DateOnly, day) }
	for _, c := range []struct {
		part   string
		values []string
		why    string
	}{
		{"UNTIL", []string{"two", "", "2027-01-08", "20270230", "20271301", "20270108t250000z", "20270108t0000z", "20270108t000000+0900", "20270108,20270109"}, until},
		{"UNTIL", []string{"00010101t000000z", "00010101t000000", "00010101t000000.5z"}, zero},
		{"WKST", []string{"xx", "", "m", "2", "monday", "xmo", "mo,tu", " mo"}, wkst},
		{"FREQ", []string{"two", "", "day", "daily,weekly", " daily"}, freq},
		{`"FOO"`, []string{"1", ""}, none},
		{`"BYWEEKDAY"`, []string{"mo"}, none},
		{`" COUNT"`, []string{"3"}, none}, // as in `FREQ=DAILY; COUNT=3`
	} {
		for _, v := range c.values {
			line := "freq=weekly;" + strings.ToLower(strings.Trim(c.part, `"`)) + "=" + v
			if c.part == "FREQ" { // a rule has one
				line = "interval=2;freq=" + v
			}
			want := fmt.Sprintf("the %s in %q %s", c.part, line, c.why)
			if got, err := Compile(line, midnight); err == nil || err.Error() != want {
				t.Errorf("Compile(%q) = %q, %v; want %q", line, got, err, want)
			}
			want = fmt.Sprintf("stored recurrence rule %q: the %s %s", line, c.part, c.why)
			if err := Valid(line, anchor, DayEnds, jst); err == nil || err.Error() != want {
				t.Errorf("Valid(%q) = %v; want %q", line, err, want)
			}
		}
	}
	// Each spelling the library takes is still taken, a WKST with a number
	// before it among them: a shard may hold one.
	for _, v := range []string{
		"UNTIL=00010101T000001Z",
		"UNTIL=20280229", "UNTIL=20270108T235959", "UNTIL=20270108T235959Z", "UNTIL=20270108T235959.5Z",
		"WKST=MO", "WKST=TU", "WKST=WE", "WKST=TH", "WKST=FR", "WKST=SA", "WKST=SU", "WKST=+2TU",
	} {
		line := "FREQ=WEEKLY;" + v
		if _, err := Compile(line, midnight); err != nil {
			t.Errorf("Compile(%q) = %v, want it taken", line, err)
		}
		if err := Valid(line, anchor, DayEnds, jst); err != nil {
			t.Errorf("Valid(%q) = %v, want it taken", line, err)
		}
	}
}

// Valid's refusals used to live in Valid alone, so lint called these stored
// rules errors while Next and CountBetween expanded them for the close — which
// handed the rule on to a new occurrence (t-4qy8). Every expansion refuses the
// shapes the bind door turns away now (sub-daily, DTSTART, a number with no day
// to count to, a part written twice, an INTERVAL below one or past the cap, a
// COUNT below one, a weekday numbered 0), whitespace around the line included:
// the library trims it, and a COUNT=0 behind it was read as no COUNT at all.
func TestEveryExpansionRefusesTheBindDoorsShapes(t *testing.T) {
	anchor := time.Date(2026, 12, 1, 23, 59, 59, 0, jst)
	after := anchor.Add(time.Hour)
	for _, line := range []string{
		"FREQ=HOURLY",
		"FREQ=DAILY;BYHOUR=1,2,3",
		"FREQ=DAILY;DTSTART=20200101T000000Z",
		"FREQ=DAILY;COUNT=0",
		"FREQ=DAILY;COUNT=0 ",
		"FREQ=DAILY;COUNT=0\n",
		" RRULE:COUNT=0;FREQ=DAILY",
		"FREQ=DAILY;COUNT=2;COUNT=0",
		"RRULE:FREQ=DAILY;FREQ=WEEKLY",
		"FREQ=DAILY;INTERVAL=0",
		"FREQ=DAILY;INTERVAL=20000",
		"FREQ=MONTHLY;BYDAY=+20FR",
		"FREQ=MONTHLY;BYDAY=-53FR",
		"FREQ=YEARLY;BYMONTH=12;BYDAY=+20FR",
		"FREQ=YEARLY;BYEASTER=300",
		"FREQ=WEEKLY;BYDAY=+20FR",
		"FREQ=DAILY;BYDAY=+2FR",
		"FREQ=YEARLY;BYWEEKNO=20;BYDAY=+20FR",
		"FREQ=MONTHLY;BYWEEKNO=20;BYDAY=+2FR",
		"FREQ=WEEKLY;BYDAY=0FR",
	} {
		if _, _, err := Next(line, anchor, DayEnds, after, jst); err == nil {
			t.Errorf("Next(%q) expanded one of the bind door's shapes", line)
		}
		if _, err := CountBetween(line, anchor, DayEnds, anchor, after.AddDate(0, 1, 0), jst); err == nil {
			t.Errorf("CountBetween(%q) expanded one of the bind door's shapes", line)
		}
		if _, err := Lands(line, anchor, DayEnds, after, jst); err == nil {
			t.Errorf("Lands(%q) expanded one of the bind door's shapes", line)
		}
		if err := Valid(line, anchor, DayEnds, jst); err == nil {
			t.Errorf("Valid(%q) = nil, want the refusal lint reports", line)
		}
	}
}

// rrule-go checks most numbers against the RFC's bounds, but not a BYDAY number
// against the month it counts in, nor a BYEASTER against anything, and indexes
// its day tables with both: a rule Compile accepted panicked in the expansion
// (t-rg2k). So every number a part can carry goes through the door here, a
// little past its bounds on both sides, and each one that gets through is
// expanded over every year it could trip on: the library stops at the year
// 9999, and the 28 years before it hold every shape a year has. Only YEARLY and
// MONTHLY count a BYDAY number.
func TestNoAcceptedNumberPanics(t *testing.T) {
	anchor := time.Date(9971, 1, 1, 23, 59, 59, 0, time.UTC)
	expand := func(line string) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s: accepted, then its expansion panicked: %v", line, r)
			}
		}()
		stored, err := Compile(line, nil)
		if err != nil {
			return
		}
		if _, err := CountBetween(stored, anchor, DayEnds, anchor, anchor.AddDate(29, 0, 0), time.UTC); err != nil {
			t.Errorf("%s: accepted, then refused by its expansion: %v", line, err)
		}
	}
	for _, freq := range []string{"YEARLY", "MONTHLY"} {
		for _, part := range []struct {
			format string
			most   int
		}{
			{"BYDAY=%+dFR", 55},
			{"BYDAY=%+dFR;BYMONTH=1", 55},
			{"BYDAY=%+dFR;BYMONTH=12", 55},
			{"BYDAY=MO,%+dFR", 55},
			{"BYDAY=MO,%+dFR;BYMONTH=2", 55},
			{"BYMONTH=%d", 14},
			{"BYMONTHDAY=%d", 33},
			{"BYYEARDAY=%d", 368},
			{"BYWEEKNO=%d", 55},
			{"BYDAY=MO;BYSETPOS=%d", 368},
			{"BYEASTER=%d", 400},
		} {
			for n := -part.most; n <= part.most; n++ {
				expand("FREQ=" + freq + ";" + fmt.Sprintf(part.format, n))
			}
		}
	}
}

// BYSETPOS picks from the whole set a period of the rule holds, and a WEEKLY
// rule's period is a week from its WKST (RFC 5545 §3.3.10) — its first week
// too. The library built the first week from the anchor on, so
// `BYDAY=MO,WE,FR;BYSETPOS=1,-1` anchored on Tuesday 2028-02-29 handed out
// 03-01, 03-03, 03-06 where the week's first is Monday 02-28, before the
// anchor: 03-03, 03-06, 03-10 (t-ha50). The model builds every week whole and
// keeps the picks after the anchor; a COUNT counts the picks from the anchor
// on, the anchor's own day included.
func TestWeeklyBysetposPicksFromTheWholeWeek(t *testing.T) {
	type rule struct {
		line     string
		days     []time.Weekday
		pos      []int
		wkst     time.Weekday
		interval int
		count    int
	}
	mwf := []time.Weekday{time.Monday, time.Wednesday, time.Friday}
	rules := []rule{
		{"FREQ=WEEKLY;BYDAY=MO,WE,FR;BYSETPOS=1,-1", mwf, []int{1, -1}, time.Monday, 1, 0},
		{"FREQ=WEEKLY;BYDAY=MO,WE,FR;BYSETPOS=2", mwf, []int{2}, time.Monday, 1, 0},
		{"FREQ=WEEKLY;BYDAY=MO,WE,FR;BYSETPOS=1,-1;COUNT=3", mwf, []int{1, -1}, time.Monday, 1, 3},
		{"FREQ=WEEKLY;BYDAY=TU,TH,SA,SU;BYSETPOS=-1;WKST=SU", []time.Weekday{time.Tuesday, time.Thursday, time.Saturday, time.Sunday}, []int{-1}, time.Sunday, 1, 0},
		{"FREQ=WEEKLY;BYDAY=SA,SU;BYSETPOS=1;WKST=SU", []time.Weekday{time.Saturday, time.Sunday}, []int{1}, time.Sunday, 1, 0},
		{"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=1,3", []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}, []int{1, 3}, time.Monday, 2, 0},
		{"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE,FR;BYSETPOS=-1;COUNT=2;WKST=TH", mwf, []int{-1}, time.Thursday, 2, 2},
		// No BYDAY: the anchor's weekday (nil days), as RFC 5545 §3.3.10 takes it
		// from DTSTART. Starting the rule on the week's first day must not turn it
		// into that day's rule.
		{"FREQ=WEEKLY;BYSETPOS=1", nil, []int{1}, time.Monday, 1, 0},
		{"FREQ=WEEKLY;INTERVAL=2;BYSETPOS=-1;COUNT=3;WKST=SU", nil, []int{-1}, time.Sunday, 2, 3},
	}
	const n = 8
	// The model: the picks of each whole week from the one the anchor is in,
	// from the anchor's day on.
	model := func(r rule, anchor time.Time) []string {
		if r.days == nil {
			r.days = []time.Weekday{anchor.Weekday()}
		}
		ws := anchor.AddDate(0, 0, -((int(anchor.Weekday()) - int(r.wkst) + 7) % 7))
		var picks []string
		for w := 0; len(picks) < n+3; w++ {
			start := ws.AddDate(0, 0, 7*r.interval*w)
			var set []time.Time
			for d := 0; d < 7; d++ {
				if day := start.AddDate(0, 0, d); slices.Contains(r.days, day.Weekday()) {
					set = append(set, day)
				}
			}
			var week []time.Time
			for _, p := range r.pos {
				i := p - 1
				if p < 0 {
					i = len(set) + p
				}
				if i >= 0 && i < len(set) && !slices.Contains(week, set[i]) {
					week = append(week, set[i])
				}
			}
			slices.SortFunc(week, func(a, b time.Time) int { return a.Compare(b) })
			for _, d := range week {
				if !d.Before(anchor) {
					picks = append(picks, d.Format(time.DateOnly))
				}
			}
		}
		if r.count > 0 {
			picks = picks[:r.count]
		}
		var out []string
		for _, d := range picks {
			if d != anchor.Format(time.DateOnly) {
				out = append(out, d)
			}
		}
		return out[:min(n, len(out))]
	}
	for _, r := range rules {
		stored, err := Compile(r.line, nil)
		if err != nil {
			t.Fatalf("Compile(%q): %v", r.line, err)
		}
		// An anchor on each day of a week, across a month's end and a leap day.
		for d := 0; d < 7; d++ {
			day := time.Date(2028, 2, 27+d, 0, 0, 0, 0, time.UTC)
			anchor := Wall(day.Year(), day.Month(), day.Day(), 23, 59, 59, 0, time.UTC)
			var got []string
			for cur := anchor; len(got) < n; {
				next, ok, err := Next(stored, anchor, DayEnds, cur, time.UTC)
				if err != nil {
					t.Fatalf("%s: Next: %v", stored, err)
				}
				if !ok {
					break
				}
				got = append(got, next.Format(time.DateOnly))
				cur = next
			}
			if want := model(r, day); !slices.Equal(got, want) {
				t.Errorf("%s anchored on %s %s: the series runs %v, want %v",
					stored, day.Weekday(), day.Format(time.DateOnly), got, want)
			}
			if r.count == 0 {
				continue
			}
			// The same count, as CountBetween sees the series.
			if c, err := CountBetween(stored, anchor, DayEnds, anchor.AddDate(0, 0, -7), anchor.AddDate(1, 0, 0), time.UTC); err != nil || c > r.count {
				t.Errorf("%s anchored on %s: CountBetween = %d (err=%v), more than its COUNT %d", stored, day.Format(time.DateOnly), c, err, r.count)
			}
		}
	}
}

// A stored line is read in any case, as a typed one is: `add` stored
// `freq=daily;count=2` in capitals, and the same line written into a shard by
// hand was refused by lint (Valid) and by every close (Next) (t-ha50). Each is
// the series of the same line in capitals.
func TestAStoredLineIsReadInAnyCase(t *testing.T) {
	anchor := time.Date(2027, 1, 1, 23, 59, 59, 0, time.UTC)
	for _, line := range []string{
		"FREQ=MONTHLY;BYDAY=fr",
		"freq=daily;count=2",
		"rrule:freq=daily",
		"FREQ=DAILY;UNTIL=20270108t000000z",
		"FREQ=DAILY;UNTIL=20270108",
		"Freq=Weekly;Byday=Mo,We;Bysetpos=-1;Wkst=su",
	} {
		upper := strings.ToUpper(line)
		if err := Valid(line, anchor, DayEnds, time.UTC); err != nil {
			t.Errorf("Valid(%q) = %v, want the rule %q is", line, err, upper)
			continue
		}
		series := func(l string) []string {
			var out []string
			for cur, i := anchor, 0; i < 6; i++ {
				next, ok, err := Next(l, anchor, DayEnds, cur, time.UTC)
				if err != nil || !ok {
					out = append(out, fmt.Sprintf("ok=%v err=%v", ok, err))
					break
				}
				out = append(out, next.Format(time.DateOnly))
				cur = next
			}
			return out
		}
		if got, want := series(line), series(upper); !slices.Equal(got, want) {
			t.Errorf("%q runs %v, want %v as %q does", line, got, want, upper)
		}
		gu, gok := Until(line, time.UTC)
		wu, wok := Until(upper, time.UTC)
		if gok != wok || !gu.Equal(wu) {
			t.Errorf("Until(%q) = %s %v, want %s %v", line, gu, gok, wu, wok)
		}
	}
	// A skip is read off the line too.
	jan31 := time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC)
	if _, ok := Skips("freq=monthly;bymonthday=31", jan31, time.UTC); !ok {
		t.Error("Skips(freq=monthly;bymonthday=31) = false, want the months without a 31st")
	}
}

// RFC 5545 §3.3.10 reads a BYDAY list as a union, whichever entries carry a
// number. The library lands a list that mixes the two kinds only on a day that
// passes both, so `MO,+1FR` had no occurrence and `FR,+1FR` lost every Friday
// after the first. The want is the dates of the two halves, each a rule
// the library reads as written; the 28 years hold every shape a year has.
func TestABydayListOfBothKindsLandsOnEither(t *testing.T) {
	eve := time.Date(2026, 12, 31, 23, 59, 59, 0, jst)
	end := eve.AddDate(28, 0, 0)
	dates := func(t *testing.T, line string) []string {
		t.Helper()
		stored, err := Compile(line, nil)
		if err != nil {
			t.Fatalf("Compile(%q): %v", line, err)
		}
		r, err := build(stored, eve, DayEnds, jst)
		if err != nil {
			t.Fatalf("build(%q): %v", stored, err)
		}
		var out []string
		lo, hi := naked(eve, jst), naked(end, jst)
		next := r.Iterator()
		for d, ok := next(); ok && d.Before(hi); d, ok = next() {
			if d.After(lo) {
				out = append(out, d.Format(time.DateOnly))
			}
		}
		return out
	}
	for _, c := range []struct{ rule, plain, numbered string }{
		{"FREQ=MONTHLY;BYDAY=%s", "FR", "+1FR"},
		{"FREQ=MONTHLY;BYDAY=%s", "MO", "+1FR"},
		{"FREQ=MONTHLY;BYDAY=%s", "MO,WE", "-1FR,+5TU"},
		{"FREQ=MONTHLY;INTERVAL=5;BYDAY=%s", "MO", "+1FR"},
		{"FREQ=MONTHLY;BYMONTHDAY=1,13,31;BYDAY=%s", "FR", "+1MO"},
		{"FREQ=YEARLY;BYDAY=%s", "MO", "+20FR"},
		{"FREQ=YEARLY;BYDAY=%s", "FR", "-53MO"},
		{"FREQ=YEARLY;BYMONTH=2,12;BYDAY=%s", "MO", "+1FR"},
	} {
		either := append(dates(t, fmt.Sprintf(c.rule, c.plain)), dates(t, fmt.Sprintf(c.rule, c.numbered))...)
		slices.Sort(either)
		either = slices.Compact(either)
		for _, list := range []string{c.plain + "," + c.numbered, c.numbered + "," + c.plain} {
			line := fmt.Sprintf(c.rule, list)
			if got := dates(t, line); !slices.Equal(got, either) {
				t.Errorf("%s lands on %d days, want the %d either half lands on (%s ...)", line, len(got), len(either), strings.Join(either[:3], ", "))
			}
		}
	}
}

// The same through the doors a task passes: the line is stored as typed, never
// as the numbers build writes out, and a BYSETPOS picks from the union.
func TestABydayListOfBothKindsBindsAsTyped(t *testing.T) {
	jan1 := time.Date(2027, 1, 1, 23, 59, 59, 0, jst)
	for _, c := range []struct{ line, next string }{
		{"FREQ=MONTHLY;BYDAY=FR,+1FR", "2027-01-08"},
		{"FREQ=MONTHLY;BYDAY=MO,+1FR", "2027-01-04"},
		{"FREQ=MONTHLY;BYSETPOS=-1;BYDAY=MO,+1FR", "2027-01-25"},
		{"FREQ=MONTHLY;BYSETPOS=2;BYDAY=FR,+1FR", "2027-01-08"}, // the 1st counts once
	} {
		if got, err := Compile(c.line, nil); err != nil || got != c.line {
			t.Errorf("Compile(%q) = %q, %v; want it as typed", c.line, got, err)
		}
		if err := Bindable(c.line, jan1, DayEnds, jst); err != nil {
			t.Errorf("Bindable(%q): %v", c.line, err)
		}
		next, ok, err := Next(c.line, jan1, DayEnds, jan1, jst)
		if err != nil || !ok || next.Format(time.DateOnly) != c.next {
			t.Errorf("Next(%q) = %s, %v, %v; want %s", c.line, next.Format(time.DateOnly), ok, err, c.next)
		}
	}
}

// A weekday with no number is not refuseOutOfReach's business, under any FREQ
// and beside a BYWEEKNO: these are the rules its messages send an operator to.
func TestAPlainWeekdayIsStillARule(t *testing.T) {
	for _, line := range []string{
		"FREQ=WEEKLY;BYDAY=FR",
		"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,FR",
		"FREQ=DAILY;BYDAY=FR",
		"FREQ=YEARLY;BYWEEKNO=20;BYDAY=FR",
		"FREQ=MONTHLY;BYDAY=FR",
	} {
		if got, err := Compile(line, nil); err != nil || got != line {
			t.Errorf("Compile(%q) = %q, %v; want it accepted as written", line, got, err)
		}
	}
}

// The numbers refuseOutOfReach lets through land where they say, on the days
// its bounds come from: under YEARLY alone a BYDAY number counts within the
// year, and -80 and 250 are the first and the last day of the year in the years
// whose Easter is the earliest and the latest there is.
func TestANumberInReachLandsOnItsDay(t *testing.T) {
	for _, c := range []struct {
		line string
		year int
		want string
	}{
		{"FREQ=YEARLY;BYDAY=+20FR", 2027, "2027-05-14"},
		{"FREQ=YEARLY;BYDAY=-20FR", 2027, "2027-08-20"},
		{"FREQ=YEARLY;BYDAY=+53FR", 2027, "2027-12-31"},
		{"FREQ=MONTHLY;BYDAY=+5FR", 2027, "2027-01-29"},
		{"FREQ=MONTHLY;BYDAY=+1FR", 2027, "2027-01-01"},
		{"FREQ=MONTHLY;BYDAY=+1FR,-1MO", 2027, "2027-01-01"},
		{"FREQ=YEARLY;BYMONTH=12;BYDAY=-5FR", 2027, "2027-12-03"},
		{"FREQ=YEARLY;BYEASTER=-80", 2285, "2285-01-01"}, // Easter is March 22
		{"FREQ=YEARLY;BYEASTER=250", 2038, "2038-12-31"}, // Easter is April 25
	} {
		line, err := Compile(c.line, nil)
		if err != nil {
			t.Errorf("Compile(%q): %v", c.line, err)
			continue
		}
		eve := time.Date(c.year-1, 12, 31, 23, 59, 59, 0, time.UTC)
		got, ok, err := Next(line, eve, DayEnds, eve, time.UTC)
		if err != nil || !ok || got.Format(time.DateOnly) != c.want {
			t.Errorf("Next(%q) in %d = %s, %v, %v; want %s", c.line, c.year, got.Format(time.DateOnly), ok, err, c.want)
		}
	}
}

// Lands is "is this one of the dates the series hands out", asked by a write
// that re-dated an occurrence to tell a move ALONG the series from a move off
// it. The clock is half of a date here: a whole-day series does not land on
// 11:00 of a day it lands on, which is the case the question exists for.
func TestLandsTellsASeriesDateFromOneBesideIt(t *testing.T) {
	const weekdays = "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR"
	wed := time.Date(2026, 11, 18, 23, 59, 59, 0, jst) // a Wednesday
	dec15 := time.Date(2026, 12, 15, 23, 59, 59, 0, jst)
	cases := []struct {
		name   string
		line   string
		anchor time.Time
		at     time.Time
		want   bool
	}{
		{"the next slot of the rule", weekdays, wed, time.Date(2026, 11, 19, 23, 59, 59, 0, jst), true},
		{"the same day at another clock", weekdays, wed, time.Date(2026, 11, 18, 11, 0, 0, 0, jst), false},
		{"a day the rule does not name", weekdays, wed, time.Date(2026, 11, 21, 23, 59, 59, 0, jst), false},
		{"a bare monthly keeps the anchor's day", "FREQ=MONTHLY", dec15, time.Date(2027, 1, 15, 23, 59, 59, 0, jst), true},
		{"and no other day of the month", "FREQ=MONTHLY", dec15, time.Date(2027, 1, 20, 23, 59, 59, 0, jst), false},
		{"an anchor on the lattice is the first of them", "FREQ=DAILY", wed, wed, true},
		{"an anchor off it is not one at all", "FREQ=WEEKLY;BYDAY=MO", wed, wed, false},
		{"nothing lands before the anchor", "FREQ=DAILY", wed, wed.AddDate(0, 0, -1), false},
		{"the last date of a COUNT", "FREQ=DAILY;COUNT=3", wed, wed.AddDate(0, 0, 2), true},
		{"the date after a COUNT is spent", "FREQ=DAILY;COUNT=3", wed, wed.AddDate(0, 0, 3), false},
		// The shard stores UTC; the calendar is the parameter, not the zone the
		// instants happen to carry.
		{"stored instants are read in the calendar", weekdays, wed.UTC(), time.Date(2026, 11, 19, 23, 59, 59, 0, jst).UTC(), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Lands(c.line, c.anchor, DayEnds, c.at, jst)
			if err != nil {
				t.Fatalf("Lands(%q): %v", c.line, err)
			}
			if got != c.want {
				t.Errorf("Lands(%q from %s, %s) = %v, want %v", c.line, c.anchor.Format(time.RFC3339), c.at.Format(time.RFC3339), got, c.want)
			}
		})
	}

	// An unreadable rule is an error, never "does not land": the caller's note
	// would otherwise speak for a series the expander cannot read.
	if _, err := Lands("FREQ=NONSENSE", wed, DayEnds, wed, jst); err == nil {
		t.Error("Lands on an unparseable rule returned no error")
	}
}

// Whatever a close hands out lands — including the dates a zone's gap
// displaced, which sit at a wall clock the rule never named. Looked up in the
// library's own lattice, the occurrence a close minted on a spring-forward day
// would read as moved off the series by hand; the walk caught the direction a
// lookup through Next misses too (Santiago's gap swallows midnight, and a
// 00:30 occurrence lands at 01:30, LATER than its lattice point).
func TestEveryDateNextHandsOutLands(t *testing.T) {
	for _, zone := range []string{"America/New_York", "America/Santiago", "America/Nuuk", "Europe/London"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Logf("no tzdata for %s: %v", zone, err)
			continue
		}
		for _, clock := range [][3]int{{0, 30, 0}, {2, 30, 0}, {23, 30, 0}, {23, 59, 59}} {
			anchor := time.Date(2026, 1, 1, clock[0], clock[1], clock[2], 0, loc)
			cur := anchor
			for i := 0; i < 500; i++ {
				next, ok, err := Next("FREQ=DAILY", anchor, DayEnds, cur, loc)
				if err != nil || !ok {
					t.Fatalf("%s %v step %d: Next ok=%v err=%v", zone, clock, i, ok, err)
				}
				if lands, err := Lands("FREQ=DAILY", anchor, DayEnds, next, loc); err != nil || !lands {
					t.Fatalf("%s: the occurrence %s (a daily series at %02d:%02d:%02d) does not land on its own series (err=%v)",
						zone, next.Format(time.RFC3339), clock[0], clock[1], clock[2], err)
				}
				cur = next
			}
		}
	}
}

// zonedAfter is the answer Next owes: the first lattice point whose reading in
// the calendar is later than `after` as an instant and as a wall clock, found
// by walking the whole series from its anchor rather than from `after`.
func zonedAfter(t *testing.T, line string, anchor, after time.Time, loc *time.Location) (time.Time, bool) {
	t.Helper()
	r, err := build(line, anchor, DayEnds, loc)
	if err != nil {
		t.Fatal(err)
	}
	next := r.Iterator()
	for {
		p, ok := next()
		if !ok {
			return time.Time{}, false
		}
		if z := zoned(p, loc); z.After(after) && naked(z, loc).After(naked(after, loc)) {
			return z, true
		}
	}
}

// On the day a zone skips the rule's clock, a gap can move the lattice point
// LATER than a close whose frame clock is already past it — London's 01:30 to
// 02:30 BST, Santiago's 00:30 to 01:30 — and a walk that started at
// naked(after) stepped over it: the close lost that occurrence, a week of a
// weekly rule and a month of a monthly one, and no `skipped` counted it
// (t-5w8g). Every minute across each such day gets the oracle's answer. New
// York's 02:30 and Nuuk's 23:30 read back later too (Wall, t-qfbx), so their
// rows lose the occurrence to a walk from naked(after) exactly as London's did.
// Nuuk's 23:59:59 is a bare date's end of day and reads back EARLIER, which
// never lost one, and the fall-back nights hold the early walk to the repeated
// hour's one occurrence; those rows agree with the old walk.
func TestNextAgreesWithTheCalendarAcrossEveryOffsetChange(t *testing.T) {
	cases := []struct {
		zone  string
		day   [3]int // the day the offset changes, local
		clock [3]int // a clock the change skips or repeats
		rules []string
	}{
		{"America/Santiago", [3]int{2026, 9, 6}, [3]int{0, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY", "FREQ=MONTHLY;BYMONTHDAY=6"}},
		{"America/Havana", [3]int{2026, 3, 8}, [3]int{0, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"Atlantic/Azores", [3]int{2027, 3, 28}, [3]int{0, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"Europe/London", [3]int{2027, 3, 28}, [3]int{1, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"Europe/Berlin", [3]int{2027, 3, 28}, [3]int{2, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY;BYDAY=SU"}},
		{"Australia/Lord_Howe", [3]int{2027, 10, 3}, [3]int{2, 15, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"America/New_York", [3]int{2027, 3, 14}, [3]int{2, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"America/Nuuk", [3]int{2027, 3, 27}, [3]int{23, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"America/Nuuk", [3]int{2027, 3, 27}, [3]int{23, 59, 59}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		// Fall-back nights: the clock happens twice.
		{"Europe/London", [3]int{2027, 10, 31}, [3]int{1, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"Europe/Berlin", [3]int{2027, 10, 31}, [3]int{2, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"Australia/Lord_Howe", [3]int{2027, 4, 4}, [3]int{1, 45, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"America/New_York", [3]int{2027, 11, 7}, [3]int{1, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"America/Santiago", [3]int{2027, 4, 3}, [3]int{23, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
		{"America/Nuuk", [3]int{2027, 10, 30}, [3]int{23, 30, 0}, []string{"FREQ=DAILY", "FREQ=WEEKLY"}},
	}
	for _, c := range cases {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Logf("no tzdata for %s: %v", c.zone, err)
			continue
		}
		for _, line := range c.rules {
			// A month before for the monthly rule, a week before otherwise: either
			// way the gap day is on the lattice.
			anchor := time.Date(c.day[0], time.Month(c.day[1]), c.day[2]-7, c.clock[0], c.clock[1], c.clock[2], 0, loc)
			if strings.HasPrefix(line, "FREQ=MONTHLY") {
				anchor = time.Date(c.day[0], time.Month(c.day[1])-1, c.day[2], c.clock[0], c.clock[1], c.clock[2], 0, loc)
			}
			noon := time.Date(c.day[0], time.Month(c.day[1]), c.day[2], 12, 0, 0, 0, loc)
			wrong, first := 0, ""
			for after := noon.Add(-24 * time.Hour); after.Before(noon.Add(24 * time.Hour)); after = after.Add(time.Minute) {
				got, ok, err := Next(line, anchor, DayEnds, after, loc)
				if err != nil {
					t.Fatalf("%s %s: Next: %v", c.zone, line, err)
				}
				want, wok := zonedAfter(t, line, anchor, after, loc)
				if ok != wok || !got.Equal(want) {
					if wrong == 0 {
						first = fmt.Sprintf("after %s: Next = %s, want %s", after.Format(time.RFC3339), got.Format(time.RFC3339), want.Format(time.RFC3339))
					}
					wrong++
				}
			}
			if wrong > 0 {
				t.Errorf("%s %s at %02d:%02d:%02d: %d minute(s) across the day get the wrong occurrence; first: %s",
					c.zone, line, c.clock[0], c.clock[1], c.clock[2], wrong, first)
			}
		}
	}
}

// The early walk must not hand back the occurrence a close settles in the hour
// a zone repeats. London reads its fall-back night's 01:30 at the GMT pass, so
// a due at the BST pass is that one occurrence, settled; with the instant
// alone, the close minted it again as 01:30 GMT — a duplicate, a COUNT=1 rule
// bindable, a COUNT of n handing out n+1 (t-5w8g review).
//
// bite-exempt: pins the old walk's behaviour, which the early start broke
func TestNextNeverHandsBackTheRepeatedHourItSettled(t *testing.T) {
	lon, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Skipf("no tzdata for Europe/London: %v", err)
	}
	due := time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC) // 01:30 BST, the first pass
	if got := due.In(lon).Format("15:04 MST"); got != "01:30 BST" {
		t.Fatalf("the fixture reads %s in London, want 01:30 BST", got)
	}
	for line, want := range map[string]string{
		"FREQ=DAILY":  "2027-11-01T01:30:00Z",
		"FREQ=WEEKLY": "2027-11-07T01:30:00Z",
	} {
		for _, late := range []time.Duration{0, 10 * time.Minute} {
			got, ok, err := Next(line, due, DayEnds, due.Add(late), lon)
			if err != nil || !ok || got.Format(time.RFC3339) != want {
				t.Errorf("%s closed %s after its 01:30 BST due: Next = %s (ok=%v, err=%v), want %s", line, late, got.Format(time.RFC3339), ok, err, want)
			}
		}
	}
	if err := Bindable("FREQ=DAILY;COUNT=1", due, DayEnds, lon); err == nil {
		t.Error("a COUNT=1 rule anchored at the first pass was bindable: its one occurrence was counted twice")
	}
}

// The case the finding was filed on: a Santiago daily 00:30 series, whose
// 2026-09-06 occurrence exists only at 01:30, closed at 01:10 that morning.
func TestNextHandsOutTheOccurrenceAMidnightGapMoved(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	anchor := time.Date(2026, 8, 30, 0, 30, 0, 0, scl)
	after := time.Date(2026, 9, 6, 1, 10, 0, 0, scl)
	for _, line := range []string{"FREQ=DAILY", "FREQ=WEEKLY"} {
		got, ok, err := Next(line, anchor, DayEnds, after, scl)
		if err != nil || !ok {
			t.Fatalf("%s: Next ok=%v err=%v", line, ok, err)
		}
		if want := "2026-09-06T01:30:00-03:00"; got.Format(time.RFC3339) != want {
			t.Errorf("%s: Next = %s, want %s — the occurrence the gap moved past the close", line, got.Format(time.RFC3339), want)
		}
	}
}

// A timed clock the zone skips is read the gap's width LATER, in every zone. New
// York's daily 02:30 came back an hour EARLIER on its spring-forward day (01:30
// EST) where London's daily 01:30 came back an hour later (02:30 BST):
// time.Date's side follows the zone's offset, and zoned kept an earlier reading
// whenever it stayed on its day (t-qfbx). The day after, each series is back on
// the clock it named.
func TestASkippedClockIsReadLaterInEveryZone(t *testing.T) {
	for _, c := range []struct {
		zone     string
		anchor   string // the day before the zone springs forward, at a clock it skips
		gapDay   string
		dayAfter string
	}{
		{"America/New_York", "2027-03-13T02:30:00", "2027-03-14T03:30:00-04:00", "2027-03-15T02:30:00-04:00"},
		{"Europe/London", "2027-03-27T01:30:00", "2027-03-28T02:30:00+01:00", "2027-03-29T01:30:00+01:00"},
		// Where the gap swallows midnight, and where it runs up to it — there the
		// gap day's occurrence and the next share a calendar day.
		{"America/Santiago", "2026-09-05T00:30:00", "2026-09-06T01:30:00-03:00", "2026-09-07T00:30:00-03:00"},
		{"America/Nuuk", "2027-03-26T23:30:00", "2027-03-28T00:30:00-01:00", "2027-03-28T23:30:00-01:00"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Logf("no tzdata for %s: %v", c.zone, err)
			continue
		}
		anchor, err := time.ParseInLocation("2006-01-02T15:04:05", c.anchor, loc)
		if err != nil {
			t.Fatal(err)
		}
		cur := anchor
		for _, want := range []string{c.gapDay, c.dayAfter} {
			next, ok, err := Next("FREQ=DAILY", anchor, DayEnds, cur, loc)
			if err != nil || !ok {
				t.Fatalf("%s: Next after %s: ok=%v err=%v", c.zone, cur.Format(time.RFC3339), ok, err)
			}
			if got := next.Format(time.RFC3339); got != want {
				t.Errorf("%s: a daily %s closed at %s hands out %s, want %s", c.zone, c.anchor[11:16], cur.Format(time.RFC3339), got, want)
			}
			cur = next
		}
	}
}

// A bare date is the END of its day, and on the day a zone skips its last
// second that is not the clock 23:59:59: Nuuk's 2027-03-27 ends at 22:59:59.
// A series bound there is still a bare-date series, on the 23:59:59 lattice
// one bound the day before sits on — read off its clock, it ran at 22:59:59
// every day after (t-qfbx).
func TestABareDateBoundOnASkippedEveningIsStillABareDate(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	sat := Wall(2027, 3, 27, 23, 59, 59, 0, nuuk)
	if got := sat.Format(time.RFC3339); got != "2027-03-27T22:59:59-02:00" {
		t.Fatalf("the end of 2027-03-27 in Nuuk = %s, want 22:59:59 -02:00 — the fixture is wrong", got)
	}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{sat, true},
		{sat.UTC(), true},
		{time.Date(2027, 3, 26, 23, 59, 59, 0, nuuk), true},
		{time.Date(2027, 3, 26, 22, 59, 59, 0, nuuk), false}, // 22:59:59 on a day that has a 23:59:59
		{time.Date(2027, 3, 27, 22, 30, 0, 0, nuuk), false},
		{time.Date(2027, 3, 28, 0, 59, 59, 0, nuuk), false},
	} {
		if got := DayEnds.Bare(c.at, nuuk); got != c.want {
			t.Errorf("DayEnds.Bare(%s) = %v, want %v", c.at.In(nuuk).Format(time.RFC3339), got, c.want)
		}
	}
	if first, off := OffLattice("FREQ=DAILY", sat, DayEnds, nuuk); off {
		t.Errorf("a daily rule bound on that Saturday is called off its own dates (first %s)", first.Format(time.RFC3339))
	}
	cur := sat
	for _, want := range []string{"2027-03-28T23:59:59-01:00", "2027-03-29T23:59:59-01:00"} {
		next, ok, err := Next("FREQ=DAILY", sat, DayEnds, cur, nuuk)
		if err != nil || !ok {
			t.Fatalf("Next after %s: ok=%v err=%v", cur.Format(time.RFC3339), ok, err)
		}
		if got := next.Format(time.RFC3339); got != want {
			t.Errorf("after %s the series hands out %s, want %s", cur.Format(time.RFC3339), got, want)
		}
		cur = next
	}
}

// On the day a zone REPEATS its last hour two instants show 23:59:59, and Wall
// names the second. Both end the day: America/Santiago falls back at midnight
// on 2026-04-05, so Saturday's 23:00 hour runs twice, and held to Wall's
// instant a due written at the other pass was a timed one (t-qfbx).
func TestBothPassesOfARepeatedLastSecondEndTheDay(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	for _, c := range []struct {
		name string
		at   time.Time
		want string
	}{
		{"the first pass", time.Date(2026, 4, 5, 2, 59, 59, 0, time.UTC), "2026-04-04T23:59:59-03:00"},
		{"the second pass", time.Date(2026, 4, 5, 3, 59, 59, 0, time.UTC), "2026-04-04T23:59:59-04:00"},
	} {
		if got := c.at.In(scl).Format(time.RFC3339); got != c.want {
			t.Fatalf("%s reads %s in Santiago, want %s — the fixture is wrong", c.name, got, c.want)
		}
		if !DayEnds.Bare(c.at, scl) {
			t.Errorf("DayEnds.Bare(%s) = false — %s of 23:59:59 is the end of 2026-04-04 too", c.want, c.name)
		}
	}
}

// A bare `until <day>` is that day's end, and on the day a zone skips its last
// second that sits below the frame's 23:59:59, where the day's own occurrence
// is built: read by its clock, `daily until 2027-03-27` in Nuuk ended on the
// 26th, and bound on the 26th it had nothing after its first date (t-qfbx).
func TestAnUntilOnASkippedEveningKeepsThatDaysOccurrence(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	fri := time.Date(2027, 3, 26, 23, 59, 59, 0, nuuk)
	sat := Wall(2027, 3, 27, 23, 59, 59, 0, nuuk)
	line := "FREQ=DAILY;UNTIL=" + sat.UTC().Format("20060102T150405Z")
	if got := line; got != "FREQ=DAILY;UNTIL=20270328T005959Z" {
		t.Fatalf("the rule is %s, want its UNTIL at 22:59:59 -02:00 — the fixture is wrong", got)
	}
	if err := Bindable(line, fri, DayEnds, nuuk); err != nil {
		t.Errorf("bound on 2027-03-26, a daily rule until 2027-03-27 is refused: %v", err)
	}
	if next, ok, err := Next(line, fri, DayEnds, fri, nuuk); err != nil || !ok || !next.Equal(sat) {
		t.Errorf("after 2027-03-26 the series hands out %s (ok=%v err=%v), want %s — the day it runs until",
			next.Format(time.RFC3339), ok, err, sat.Format(time.RFC3339))
	}
	if next, ok, err := Next(line, fri, DayEnds, sat, nuuk); err != nil || ok {
		t.Errorf("after 2027-03-27 the series hands out %s (ok=%v err=%v), want it complete", next.Format(time.RFC3339), ok, err)
	}
}

// A shard hand-edited to hold a bare-DATE UNTIL runs as the same line does when
// it is typed: through that day, in the board's calendar. A rebind command
// prints the line as it stands, so another reading here would let the rebind
// move the end of the series.
func TestAStoredDateUntilEndsWithItsDay(t *testing.T) {
	for _, zone := range []string{"America/New_York", "Asia/Tokyo", "UTC", "America/Nuuk"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skipf("no tzdata for %s: %v", zone, err)
		}
		anchor := Wall(2027, 3, 25, 23, 59, 59, 0, loc)
		var got []string
		for cur, ok := anchor, true; ok; {
			got = append(got, cur.Format("01-02"))
			if cur, ok, err = Next("FREQ=DAILY;UNTIL=20270327", anchor, DayEnds, cur, loc); err != nil {
				t.Fatal(err)
			}
		}
		if s := strings.Join(got, " "); s != "03-25 03-26 03-27" {
			t.Errorf("%s: the series runs %s, want it through 03-27", zone, s)
		}
	}
}

// zoneNames is every zone name this machine's tzdata carries — read off the
// zoneinfo tree, since package time lists none — behind the zones this file's
// tests name, so a host with only GOROOT's database still sweeps those. An
// entry of the tree that is no zone is the caller's LoadLocation error.
func zoneNames() []string {
	names := []string{
		"America/New_York", "America/Santiago", "America/Havana", "America/Nuuk",
		"Atlantic/Azores", "Europe/London", "Europe/Berlin", "Asia/Beirut",
		"Australia/Lord_Howe", "Pacific/Apia",
	}
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	// The directories package time itself searches.
	for _, dir := range []string{"/usr/share/zoneinfo", "/usr/share/lib/zoneinfo", "/usr/lib/locale/TZ", "/etc/zoneinfo"} {
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			if d.IsDir() {
				// posix/ and right/ are the same tree over again.
				if rel == "posix" || rel == "right" {
					return fs.SkipDir
				}
				return nil
			}
			if name := filepath.ToSlash(rel); !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
			return nil
		})
		break
	}
	return names
}

// Wall's two rules, over every offset change in this machine's tzdata from 1970
// through 2037.
//
// A timed clock a zone skips is read under the offset in force before the gap
// (RFC 5545 §3.3.5): the instant shows the gap's width LATER than the clock
// asked for, never earlier, whichever side time.Date takes there — it takes
// both, by the sign of the zone's offset, and both inside one gap where a zone
// skipped a whole day across the date line.
//
// A skipped 23:59:59, a bare date's end of day, keeps its calendar day: it is
// the last second before the change, and it is never lost — the days either
// side of it end strictly before and after it. Only a day the zone skipped
// whole has no second to keep, and reads later. A 23:59:59 the zone shows twice
// is the second one, in every zone: time.Date alone ends the day an hour early
// west of UTC (t-bc99).
//
// A timed clock the zone shows twice is the first pass, in every zone (RFC 5545
// §3.3.5): time.Date alone took the second one east of UTC, so the same typed
// 01:30 was the first pass in New York and the second in London.
//
// Each minute of each gap, its last second and every 23:59:59 in it are
// walked, with the clocks either side of the gap — those exist, and stay
// time.Date's own answer — and each minute of each repeated hour. zoned is held
// to the same readings, so a series cannot drift from them.
func TestWallReadsEverySkippedClockTheGapsWidthLater(t *testing.T) {
	from := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2038, 1, 1, 0, 0, 0, 0, time.UTC)
	const clock = "2006-01-02T15:04:05"
	zones, gaps, clocks, wrong := 0, 0, 0, 0
	// The skipped ends of day: kept on their day, and of those the ones
	// time.Date alone would have left on it.
	daysKept, daysKeptByDate, daysGone := 0, 0, 0
	// The passes of a repeated 23:59:59, each of them an end of day (Edge.Bare),
	// and the days whose first pass time.Date alone names.
	endPasses, firstByDate := 0, 0
	// The minutes of a repeated hour, and those whose second pass time.Date
	// alone names.
	repeatedClocks, secondByDate := 0, 0
	fail := func(format string, args ...any) {
		if wrong++; wrong <= 10 {
			t.Errorf(format, args...)
		}
	}
	for _, name := range zoneNames() {
		loc, err := time.LoadLocation(name)
		if err != nil {
			continue
		}
		zones++
		wall := func(w time.Time) time.Time {
			return Wall(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, loc)
		}
		// A clock the zone has: time.Date's answer, showing that very clock.
		kept := func(w time.Time) {
			clocks++
			got := wall(w)
			if raw := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, loc); !got.Equal(raw) || !naked(got, loc).Equal(w) {
				fail("%s: Wall(%s) = %s, want time.Date's %s untouched — the zone has that clock",
					name, w.Format(clock), got.Format(time.RFC3339), raw.Format(time.RFC3339))
			}
		}
		for at := from; at.Before(to); {
			_, change := at.In(loc).ZoneBounds()
			if change.IsZero() || !change.Before(to) {
				break
			}
			// ZoneBounds can return an end that is not after `at`. Past its
			// table — in the TZ-string rules a slim database, GOROOT's
			// zoneinfo.zip, leans on — it ends a year 365 days after the year's
			// start, so the last day of a leap year lies beyond its own
			// period's end. Step over that day; walking on from `change` stood
			// still there.
			if !change.After(at) {
				at = at.Add(time.Hour)
				continue
			}
			at = change
			_, before := change.Add(-time.Second).Zone()
			_, after := change.Zone()
			// The frame clocks between the two readings of the change: skipped
			// when the offset grew, repeated when it shrank.
			lo := time.Unix(change.Unix()+int64(min(before, after)), 0).UTC()
			hi := time.Unix(change.Unix()+int64(max(before, after)), 0).UTC()
			if after < before {
				for w := lo; w.Before(hi); w = w.Add(time.Minute) {
					clocks++
					repeatedClocks++
					// The earlier of the two passes that show w. Not both where a
					// second change sits inside the span.
					var first time.Time
					for _, off := range []int{before, after} {
						if pass := time.Unix(w.Unix()-int64(off), 0); naked(pass, loc).Equal(w) && (first.IsZero() || pass.Before(first)) {
							first = pass
						}
					}
					if raw := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, loc); !raw.Equal(first) {
						secondByDate++
					}
					if got, z := wall(w), zoned(w, loc); !got.Equal(first) || !z.Equal(got) {
						fail("%s: Wall(%s) = %s, zoned %s, want both %s — a repeated clock is its first pass",
							name, w.Format(clock), got.Format(time.RFC3339), z.Format(time.RFC3339), first.In(loc).Format(time.RFC3339))
					}
				}
				// A 23:59:59 the zone shows twice ends its day at both passes.
				for end := time.Date(lo.Year(), lo.Month(), lo.Day(), 23, 59, 59, 0, time.UTC); end.Before(hi); end = end.AddDate(0, 0, 1) {
					if end.Before(lo) {
						continue
					}
					for _, off := range []int{before, after} {
						pass := time.Unix(end.Unix()-int64(off), 0)
						// Not that clock where a second change sits inside the span.
						if !naked(pass, loc).Equal(end) {
							continue
						}
						endPasses++
						if !DayEnds.Bare(pass, loc) {
							fail("%s: DayEnds.Bare(%s) = false — a 23:59:59 the zone repeats ends its day at both passes",
								name, pass.In(loc).Format(time.RFC3339))
						}
						if off != after {
							continue
						}
						if !time.Date(end.Year(), end.Month(), end.Day(), 23, 59, 59, 0, loc).Equal(pass) {
							firstByDate++
						}
						got := wall(end)
						if z := zoned(end, loc); !got.Equal(pass) || !z.Equal(got) {
							fail("%s: Wall(%s) = %s, zoned %s, want both %s — the day ends at the second pass",
								name, end.Format(clock), got.Format(time.RFC3339), z.Format(time.RFC3339), pass.In(loc).Format(time.RFC3339))
						}
						if prev, next := wall(end.AddDate(0, 0, -1)), wall(end.AddDate(0, 0, 1)); !prev.Before(got) || !got.Before(next) {
							fail("%s: the end of %s is %s, not strictly between the ends of the days either side (%s, %s)",
								name, end.Format("2006-01-02"), got.Format(time.RFC3339), prev.Format(time.RFC3339), next.Format(time.RFC3339))
						}
					}
				}
				continue
			}
			if after == before {
				continue
			}
			gaps++
			width := hi.Sub(lo)
			sameDay := func(a, b time.Time) bool {
				ay, amo, ad := a.Date()
				by, bmo, bd := b.Date()
				return ay == by && amo == bmo && ad == bd
			}
			// The second before the gap: the last one of its day the zone has.
			last := lo.Add(-time.Second)
			skipped := func(w time.Time) {
				clocks++
				got := wall(w)
				if z := zoned(w, loc); !z.Equal(got) {
					fail("%s: zoned(%s) = %s, but Wall reads that clock %s", name, w.Format(clock), z.Format(time.RFC3339), got.Format(time.RFC3339))
				}
				if h, m, s := w.Clock(); h == 23 && m == 59 && s == 59 && sameDay(last, w) {
					daysKept++
					if raw := time.Date(w.Year(), w.Month(), w.Day(), 23, 59, 59, 0, loc); sameDay(naked(raw, loc), w) {
						daysKeptByDate++
					}
					if !got.Equal(change.Add(-time.Second)) || !naked(got, loc).Equal(last) {
						fail("%s: Wall(%s) = %s, want %s — a bare date's end of day keeps its day, on the last second before the gap",
							name, w.Format(clock), got.Format(time.RFC3339), change.Add(-time.Second).Format(time.RFC3339))
					}
					if prev, next := wall(w.AddDate(0, 0, -1)), wall(w.AddDate(0, 0, 1)); !prev.Before(got) || !got.Before(next) {
						fail("%s: the end of %s is %s, not strictly between the ends of the days either side (%s, %s) — a day is lost",
							name, w.Format("2006-01-02"), got.Format(time.RFC3339), prev.Format(time.RFC3339), next.Format(time.RFC3339))
					}
					return
				}
				if h, m, s := w.Clock(); h == 23 && m == 59 && s == 59 {
					daysGone++
				}
				if want := time.Unix(w.Unix()-int64(before), 0); !got.Equal(want) || !naked(got, loc).Equal(w.Add(width)) {
					fail("%s: Wall(%s) = %s, want %s — the skipped clock under the offset before the gap, %s later and never earlier",
						name, w.Format(clock), got.Format(time.RFC3339), want.In(loc).Format(time.RFC3339), width)
				}
			}
			for w := lo; w.Before(hi); w = w.Add(time.Minute) {
				skipped(w)
			}
			if end := hi.Add(-time.Second); end.Hour() != 23 || end.Minute() != 59 {
				skipped(end)
			}
			for end := time.Date(lo.Year(), lo.Month(), lo.Day(), 23, 59, 59, 0, time.UTC); end.Before(hi); end = end.AddDate(0, 0, 1) {
				if !end.Before(lo) {
					skipped(end)
				}
			}
			kept(lo.Add(-time.Second))
			kept(hi)
		}
	}
	if gaps == 0 {
		t.Skip("no tzdata with a spring-forward in it: nothing was swept")
	}
	if wrong > 10 {
		t.Errorf("and %d more", wrong-10)
	}
	t.Logf("%d zones, %d gaps, %d clocks; %d skipped ends of day kept on their day (time.Date alone keeps %d), %d on a day skipped whole; %d passes of a repeated end of day (time.Date alone takes the first on %d days); %d repeated clocks read at the first pass (time.Date alone takes the second for %d)",
		zones, gaps, clocks, daysKept, daysKeptByDate, daysGone, endPasses, firstByDate, repeatedClocks, secondByDate)
}

// Wall of a day's 00:00:00 is that day's first instant, in every zone, on the
// days around each offset change from 1970 through 2037: the second before it
// is on the day before. Where a zone skips its midnight that is the
// transition; where it shows its midnight twice, the first pass — time.Date
// alone names the second east of UTC (Asia/Amman's 2021-10-29), an hour into
// the day. A bare start binds it (app's dayStart).
func TestWallOfMidnightIsTheFirstInstantOfItsDay(t *testing.T) {
	from := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2038, 1, 1, 0, 0, 0, 0, time.UTC)
	days, wrong := 0, 0
	for _, name := range zoneNames() {
		loc, err := time.LoadLocation(name)
		if err != nil {
			continue
		}
		for at := from; at.Before(to); {
			_, change := at.In(loc).ZoneBounds()
			if change.IsZero() || !change.Before(to) {
				break
			}
			if !change.After(at) {
				at = at.Add(time.Hour)
				continue
			}
			at = change
			y, mo, d := change.In(loc).Date()
			for off := -1; off <= 1; off++ {
				day := time.Date(y, mo, d+off, 0, 0, 0, 0, time.UTC)
				start := Wall(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
				sameDay := func(x time.Time) bool {
					xy, xmo, xd := x.In(loc).Date()
					return xy == day.Year() && xmo == day.Month() && xd == day.Day()
				}
				if !sameDay(start) && !sameDay(start.Add(-time.Second)) && naked(start, loc).After(day) {
					continue // a day the zone skips whole has no instant to start at
				}
				days++
				if !sameDay(start) || sameDay(start.Add(-time.Second)) {
					if wrong++; wrong <= 10 {
						t.Errorf("%s: Wall(%s 00:00:00) = %s, want the first instant of that day", name, day.Format(time.DateOnly), start.In(loc).Format(time.RFC3339))
					}
				}
			}
		}
	}
	if days == 0 {
		t.Skip("no tzdata with an offset change in it: nothing was swept")
	}
	if wrong > 10 {
		t.Errorf("and %d more", wrong-10)
	}
	t.Logf("%d days", days)
}

// In the hour a zone repeats, both passes of 01:30 are the series' 01:30 — the
// frame's own ordering, in which the repeated hour compares equal. An instant
// comparison called the second pass "off the series", and the note built on it
// told an operator to re-bind a rule at the clock it already names.
func TestBothPassesOfARepeatedHourLand(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no tzdata for America/New_York: %v", err)
	}
	// New York falls back at 02:00 on 2026-11-01, so 01:30 happens twice.
	anchor := time.Date(2026, 10, 30, 1, 30, 0, 0, ny)
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)  // 01:30 EDT
	second := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC) // 01:30 EST
	for name, at := range map[string]time.Time{"the first pass": first, "the second pass": second} {
		if got := at.In(ny).Format("15:04"); got != "01:30" {
			t.Fatalf("%s reads %s in New York, want 01:30 — the fixture is wrong", name, got)
		}
		if lands, err := Lands("FREQ=DAILY", anchor, DayEnds, at, ny); err != nil || !lands {
			t.Errorf("%s of 01:30 does not land on a daily 01:30 series (err=%v)", name, err)
		}
	}
	// An hour that is not the series' clock still does not, on that day or any.
	if lands, _ := Lands("FREQ=DAILY", anchor, DayEnds, time.Date(2026, 11, 1, 7, 30, 0, 0, time.UTC), ny); lands {
		t.Error("02:30 landed on a daily 01:30 series")
	}
}

// A COUNT is measured from the anchor, an UNTIL is a date: only the first
// starts over when a rule is bound again, so only it earns the sentence. The n
// is read as build reads it, so a padded, RRULE:-prefixed line the library
// expands with its COUNT is not called uncounted.
func TestCountNamesOnlyTheTerminatorARebindRestarts(t *testing.T) {
	for _, c := range []struct {
		line string
		n    int
		ok   bool
	}{
		{"FREQ=DAILY;COUNT=3", 3, true},
		{"FREQ=WEEKLY;COUNT=10;BYDAY=MO", 10, true},
		{" RRULE:COUNT=4;FREQ=DAILY ", 4, true},
		{"FREQ=DAILY;UNTIL=20261202T145959Z", 0, false},
		{"FREQ=DAILY", 0, false},
	} {
		if n, ok := Count(c.line); n != c.n || ok != c.ok {
			t.Errorf("Count(%q) = (%d, %v), want (%d, %v)", c.line, n, ok, c.n, c.ok)
		}
	}
	line, err := Compile("daily for 3 times", nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := Count(line); n != 3 || !ok {
		t.Errorf("Count(%q) = (%d, %v) for a compiled `for 3 times`, want (3, true)", line, n, ok)
	}
}

// noMidnightDays are days a zone begins at 01:00: its clocks go forward at
// 00:00, so the day's own midnight is an instant the zone never shows.
var noMidnightDays = []struct{ zone, day string }{
	{"America/Santiago", "2026-09-06"},
	{"America/Havana", "2026-03-08"},
	{"Atlantic/Azores", "2026-03-29"},
	{"Asia/Beirut", "2026-03-29"},
	{"Africa/Cairo", "2026-04-24"},
}

// firstInstants loads the zone and returns the first instant of the days
// around one of noMidnightDays, by offset from it, checking the fixture: that
// day begins at 01:00, its neighbours at 00:00.
func firstInstants(t *testing.T, zone, day string) (*time.Location, func(offset int) time.Time) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Skipf("no tzdata for %s: %v", zone, err)
	}
	at, err := time.Parse("2006-01-02", day)
	if err != nil {
		t.Fatal(err)
	}
	y, mo, d := at.Date()
	first := func(offset int) time.Time { return Wall(y, mo, d+offset, 0, 0, 0, 0, loc) }
	for offset, clock := range map[int]string{-1: "00:00:00", 0: "01:00:00", 1: "00:00:00"} {
		want := time.Date(y, mo, d+offset, 0, 0, 0, 0, time.UTC).Format("2006-01-02") + "T" + clock
		if got := first(offset).In(loc).Format("2006-01-02T15:04:05"); got != want {
			t.Fatalf("%s: the day at offset %d begins at %s, want %s — the fixture is wrong", zone, offset, got, want)
		}
	}
	return loc, first
}

// DayStarts.Bare is the test a bare start date is told by, as DayEnds.Bare is a
// bare due's: the first instant of its day, which on a day with no midnight is
// 01:00, and no other instant of the day.
func TestDayStartIsTheFirstInstantOfItsDay(t *testing.T) {
	for _, c := range noMidnightDays {
		t.Run(c.zone, func(t *testing.T) {
			loc, first := firstInstants(t, c.zone, c.day)
			for offset := -1; offset <= 1; offset++ {
				start := first(offset)
				if !DayStarts.Bare(start, loc) {
					t.Errorf("%s is not read as the start of its day", start.Format(time.RFC3339))
				}
				// A shard holds whole seconds; what a clock adds below one is not
				// another instant of the series.
				if !DayStarts.Bare(start.Add(500*time.Millisecond), loc) {
					t.Errorf("%s and half a second is not read as the start of its day", start.Format(time.RFC3339))
				}
				for _, off := range []time.Duration{time.Second, time.Hour, -time.Second} {
					if x := start.Add(off); DayStarts.Bare(x, loc) {
						t.Errorf("%s is read as the start of a day", x.In(loc).Format(time.RFC3339))
					}
				}
				if DayEnds.Bare(start, loc) {
					t.Errorf("%s is read as the END of a day", start.Format(time.RFC3339))
				}
			}
			// The second before a day begins ends the day before, and is no start.
			if end := first(1).Add(-time.Second); !DayEnds.Bare(end, loc) || DayStarts.Bare(end, loc) {
				t.Errorf("%s: want the end of a day and not the start of one", end.In(loc).Format(time.RFC3339))
			}
		})
	}
	// A nil calendar is UTC, never the machine's zone.
	if utc := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC); !DayStarts.Bare(utc, nil) || !DayStarts.Bare(utc.In(jst), nil) || DayStarts.Bare(utc, jst) {
		t.Error("DayStarts.Bare did not read a nil calendar as UTC")
	}
}

// A series counted from bare start dates hands out the first instant of each
// day: 01:00 on the day with no midnight, 00:00 again the day after. Its
// anchor's clock is not the series' clock — bound ON that day it is still a
// series of days, where the same instant counted as a due is a daily 01:00.
func TestBareStartDatesLandOnTheFirstInstantOfEachDay(t *testing.T) {
	const daily = "FREQ=DAILY"
	for _, c := range noMidnightDays {
		t.Run(c.zone, func(t *testing.T) {
			loc, first := firstInstants(t, c.zone, c.day)
			walk := func(anchor time.Time, edge Edge, want ...time.Time) {
				t.Helper()
				cur := anchor
				for _, w := range want {
					next, ok, err := Next(daily, anchor, edge, cur, loc)
					if err != nil || !ok || !next.Equal(w) {
						t.Fatalf("after %s: %s (ok=%v err=%v), want %s", cur.In(loc).Format(time.RFC3339), next.In(loc).Format(time.RFC3339), ok, err, w.In(loc).Format(time.RFC3339))
					}
					cur = next
				}
			}
			t.Run("passing the day", func(t *testing.T) {
				walk(first(-2), DayStarts, first(-1), first(0), first(1), first(2))
			})
			t.Run("bound on the day", func(t *testing.T) {
				walk(first(0), DayStarts, first(1), first(2))
			})
			t.Run("the same anchor counted as a due is a timed 01:00", func(t *testing.T) {
				walk(first(0), DayEnds, first(1).Add(time.Hour), first(2).Add(time.Hour))
			})
			t.Run("a late close counts the day once", func(t *testing.T) {
				// From the start of two days before, through the end of the day
				// after: the three days between lapsed.
				n, err := CountBetween(daily, first(-2), DayStarts, first(-2).Add(24*time.Hour-time.Second), first(2), loc)
				if err != nil || n != 3 {
					t.Errorf("lapsed = %d (err=%v), want 3", n, err)
				}
			})
			t.Run("every date handed out lands", func(t *testing.T) {
				for offset := -1; offset <= 2; offset++ {
					if ok, err := Lands(daily, first(-2), DayStarts, first(offset), loc); err != nil || !ok {
						t.Errorf("the start of the day at offset %d does not land (err=%v)", offset, err)
					}
				}
				if ok, _ := Lands(daily, first(-2), DayStarts, first(1).Add(time.Hour), loc); ok {
					t.Error("01:00 of an ordinary day lands on a series of days")
				}
			})
		})
	}
}

// The lattice questions a bind asks read a start the same way: a weekday rule
// lands on the first instant of its weekday, and an anchor off it is told so
// with the rule's own first date, at 00:00.
func TestALatticeOfStartDates(t *testing.T) {
	const mondays = "FREQ=WEEKLY;BYDAY=MO"
	day := func(d int) time.Time { return time.Date(2027, 1, d, 0, 0, 0, 0, jst) } // 2027-01-04 is a Monday
	if first, off := OffLattice(mondays, day(4), DayStarts, jst); off {
		t.Errorf("a Monday start is off a Monday rule; its first date would be %s", first)
	}
	first, off := OffLattice(mondays, day(8), DayStarts, jst)
	if !off || !first.Equal(day(11)) {
		t.Errorf("a Friday start: off=%v first=%s, want the rule's first date, the start of Monday the 11th", off, first.Format(time.RFC3339))
	}
	for d, want := range map[int]bool{4: false, 11: true, 12: false, 18: true} {
		// The anchor itself is not one of the series' dates when the rule does not
		// land on it; from a Friday, the 4th is before the series.
		if ok, err := Lands(mondays, day(8), DayStarts, day(d), jst); err != nil || ok != want {
			t.Errorf("Lands(2027-01-%02d) = %v (err=%v), want %v", d, ok, err, want)
		}
	}
	// The end of a Monday is not a date of a series of Monday starts.
	if ok, _ := Lands(mondays, day(8), DayStarts, day(12).Add(-time.Second), jst); ok {
		t.Error("23:59:59 of a Monday lands on a series of Monday starts")
	}
	if err := Valid(mondays, day(4), DayStarts, jst); err != nil {
		t.Errorf("Valid: %v", err)
	}
}

// A bare `until <day>` is the END of that day whichever date the series counts
// from, so a series of start dates keeps the occurrence that starts on it.
func TestAnUntilKeepsTheStartOnItsDay(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2027, 1, d, 0, 0, 0, 0, jst) }
	line, err := Compile("daily until 2027-01-22", fixedDate(day(23).Add(-time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	if err := Bindable(line, day(20), DayStarts, jst); err != nil {
		t.Fatalf("Bindable: %v", err)
	}
	cur := day(20)
	for _, want := range []time.Time{day(21), day(22)} {
		next, ok, err := Next(line, day(20), DayStarts, cur, jst)
		if err != nil || !ok || !next.Equal(want) {
			t.Fatalf("after %s: %s (ok=%v err=%v), want %s", cur.Format(time.RFC3339), next.Format(time.RFC3339), ok, err, want.Format(time.RFC3339))
		}
		cur = next
	}
	if next, ok, err := Next(line, day(20), DayStarts, cur, jst); err != nil || ok {
		t.Errorf("after the until's day: %s (ok=%v err=%v), want the series complete", next.Format(time.RFC3339), ok, err)
	}
	// Bound on the until's own day there is nothing after the first.
	if err := Bindable(line, day(22), DayStarts, jst); err == nil {
		t.Error("a rule bound on its until's day is bindable")
	}
}
