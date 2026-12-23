package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// App.Loc had no production assignment at all: it was declared as "the
// OPERATOR's zone" and only ever set by tests, so every real invocation read
// dates in the zone of whatever process ran the command. On a shared board that
// CI also writes to, the same `--due 2026-08-04` therefore bound 23:59:59+09:00
// from the operator's machine and 23:59:59Z from the runner.
func TestBoardTimezoneBindsDueOnDisk(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	// Declare the zone the way an operator would: by uncommenting the line
	// `furrow init` already wrote. Asserting the substitution landed pins that
	// the shipped template still carries the key.
	cfgPath := filepath.Join(dir, ".furrow", "config.toml")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	declared := strings.Replace(string(data), `# timezone = "Asia/Tokyo"`, `timezone = "Asia/Tokyo"`, 1)
	if declared == string(data) {
		t.Fatal("the init template no longer carries a commented [due].timezone line")
	}
	if err := os.WriteFile(cfgPath, []byte(declared), 0o600); err != nil {
		t.Fatal(err)
	}

	a := openBoard(t, dir)
	if a.Loc == nil {
		t.Fatal("Open left Loc nil — the board's declared zone never reached the App")
	}
	if a.Cfg.DueTimezoneName != "Asia/Tokyo" {
		t.Fatalf("config zone name = %q, want Asia/Tokyo", a.Cfg.DueTimezoneName)
	}

	// A bare date binds the END of that day, and "that day" is the board's.
	day := "2026-08-04"
	dates, err := a.resolveDates(SetOpts{Due: &day})
	if err != nil {
		t.Fatalf("resolveDates: %v", err)
	}
	got := *dates.due
	want := time.Date(2026, 8, 4, 14, 59, 59, 0, time.UTC) // 23:59:59 +09:00
	if !got.Equal(want) {
		t.Errorf("resolveDates = %s, want %s — the process zone won over the board's",
			got.UTC().Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// An undeclared zone must keep the old behaviour exactly, so adding the key
// rewrites nothing on the boards that never set it.
func TestUndeclaredTimezoneKeepsTheProcessZone(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openBoard(t, dir)
	if a.Loc != nil {
		t.Errorf("Loc = %v, want nil so loc() falls through to time.Local", a.Loc)
	}
	if a.loc() != time.Local {
		t.Errorf("loc() = %v, want time.Local", a.loc())
	}
}

// NewWithStore takes a Config too, so a dry-run or an in-memory App must read
// the same calendar as the on-disk one it stands in for.
func TestNewWithStoreHonorsTheConfiguredZone(t *testing.T) {
	a := newRepeatApp(time.Date(2026, 8, 3, 3, 0, 0, 0, time.UTC))
	if a.loc() != jst {
		t.Errorf("loc() = %v, want the configured zone %v", a.loc(), jst)
	}
}

// `"Local"` is the one value that LOADS and declares nothing: Go resolves it to
// the running machine's zone. It therefore set DueTimezone non-nil — the exact
// test lint reads to decide whether a shared board declared a calendar — so the
// key silenced repeat-no-timezone while leaving every date bound to whichever
// machine ran the command, which is the failure the key exists to close.
func TestALocalTimezoneDeclaresNoCalendar(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, ".furrow", "config.toml")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	declared := strings.Replace(string(data), `# timezone = "Asia/Tokyo"`, `timezone = "Local"`, 1)
	if declared == string(data) {
		t.Fatal("the init template no longer carries a commented [due].timezone line")
	}
	if err := os.WriteFile(cfgPath, []byte(declared), 0o600); err != nil {
		t.Fatal(err)
	}

	a := openBoard(t, dir)
	if a.Loc != nil {
		t.Errorf("Loc = %v — a machine's own zone was accepted as the board's calendar", a.Loc)
	}
	if a.Cfg.DueTimezoneName != "" {
		t.Errorf("config zone name = %q, want empty: the board declared none", a.Cfg.DueTimezoneName)
	}

	// The clamp is loud, and the lint the key silenced is loud again.
	if _, err := a.Add("weekly chore", AddOpts{Due: "2027-05-05", Repeat: "weekly"}); err != nil {
		t.Fatal(err)
	}
	problems, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	var clamp, noTZ bool
	for _, p := range problems {
		switch p.Code {
		case "config-clamp":
			clamp = clamp || strings.Contains(p.Msg, "due.timezone")
		case "repeat-no-timezone":
			noTZ = true
		}
	}
	if !clamp {
		t.Errorf("no config-clamp problem named due.timezone: %+v", problems)
	}
	if !noTZ {
		t.Error("repeat-no-timezone stayed silent on a shared board whose only declaration was the machine's own zone")
	}
}

// A zone that IS a calendar still lands, including UTC — the declaration a CI
// board makes on purpose.
func TestARealZoneIsStillDeclarable(t *testing.T) {
	for _, name := range []string{"Asia/Tokyo", "UTC"} {
		dir := t.TempDir()
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(dir, ".furrow", "config.toml")
		data, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		declared := strings.Replace(string(data), `# timezone = "Asia/Tokyo"`, `timezone = "`+name+`"`, 1)
		if err := os.WriteFile(cfgPath, []byte(declared), 0o600); err != nil {
			t.Fatal(err)
		}
		a := openBoard(t, dir)
		if a.Loc == nil || a.Cfg.DueTimezoneName != name {
			t.Errorf("%s: Loc=%v name=%q — a declarable calendar was clamped away", name, a.Loc, a.Cfg.DueTimezoneName)
		}
	}
}

// A bare day on `due` is the board's calendar day, and its lower bound has to
// be an instant the calendar actually has. Where a zone skips its own midnight,
// time.Date resolves that construction onto 23:00 the day BEFORE — an hour of
// the previous day inside the window, which is exactly where a bare `--due`
// binds. The selector then returned the previous day's task for `due:<gap-day>`
// and, comparing `<` against the same bound, hid it from `due:<gap-day` too.
func TestABareDueDayStartsWhereTheCalendarStartsIt(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	// Santiago springs forward at 00:00 on 2026-09-06: local midnight is missing.
	a, _ := newAppWith(at(time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)), zone(scl))
	fifth, err := a.Add("fifth", AddOpts{Due: "2026-09-05"})
	if err != nil {
		t.Fatal(err)
	}
	sixth, err := a.Add("sixth", AddOpts{Due: "2026-09-06"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"due:2026-09-06", []string{sixth.ID}},
		{"due:<2026-09-06", []string{fifth.ID}},
		{"due:2026-09-05", []string{fifth.ID}},
		{"due:>=2026-09-06", []string{sixth.ID}},
	} {
		got, err := a.List(QueryOpts{Query: c.q})
		if err != nil {
			t.Fatalf("List(%q): %v", c.q, err)
		}
		if ids := idsOf(got); !slices.Equal(ids, c.want) {
			t.Errorf("-q %q = %v, want %v", c.q, ids, c.want)
		}
	}
}

// The lapse window a close reports reads the same boundary: with `hi` built
// from a midnight the zone skips, CountBetween stopped an hour early and lost
// the occurrence that fell at 23:59:59 the evening before.
func TestALateCloseOnAGapDayCountsEveryLapsedOccurrence(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	// 12:00 local on 2026-09-06, the day whose midnight does not exist.
	a, _ := newAppWith(at(time.Date(2026, 9, 6, 15, 0, 0, 0, time.UTC)), zone(scl))
	pred := mustAddRepeating(t, a, "chore", "2026-09-03", "daily", AddOpts{})
	_, rep, err := a.moveOne(pred.ID, a.Cfg.DoneLane)
	if err != nil {
		t.Fatal(err)
	}
	if rep == nil {
		t.Fatal("no series report")
	}
	if rep.Skipped != 2 {
		t.Errorf("skipped = %d, want 2 (2026-09-04 and 2026-09-05)", rep.Skipped)
	}
}

// A series must move every time it is closed. An occurrence that lands on a day
// whose promised wall clock the zone skips is clamped onto that day's last
// instant, and a search comparing in the expander's gap-free frame read that
// back as still ahead of the close that had just settled it — so the close
// minted an occurrence due the same evening, forever.
func TestASeriesAdvancesAcrossADayWithASkippedEvening(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	a, _ := newAppWith(at(time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)), zone(nuuk))
	task := mustAddRepeating(t, a, "sat", "2027-03-20", "weekly", AddOpts{})

	id, seen := task.ID, map[string]bool{}
	for i := 0; i < 5; i++ {
		_, rep, err := a.moveOne(id, a.Cfg.DoneLane)
		if err != nil {
			t.Fatal(err)
		}
		if rep == nil || rep.Created == nil || rep.Due == nil {
			t.Fatalf("close %d minted nothing: %+v", i, rep)
		}
		day := rep.Due.In(nuuk).Format("2006-01-02")
		if seen[day] {
			t.Fatalf("close %d produced %s again — the series is standing still", i, day)
		}
		seen[day] = true
		if wd := rep.Due.In(nuuk).Weekday(); wd != time.Saturday {
			t.Errorf("close %d produced a %s (%s), want a Saturday", i, wd, day)
		}
		id = *rep.Created
	}
}

// A bare-date daily series has one occurrence on every day, the day whose
// evening the zone skips included. Read the gap's width later, Saturday's
// 23:59:59 was due 00:59:59 on the Sunday, beside the Sunday's own point: the
// close that settled that day took both, and a chore closed every afternoon
// went Friday, Sunday 00:59, Monday with nothing skipped (t-qfbx). A bare
// `--due` and a `--due-shift` onto that Saturday name the same instant.
func TestABareDateDailySeriesLosesNoDayToASkippedEvening(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	a, clk := newAppWith(at(time.Date(2027, 3, 25, 15, 0, 0, 0, nuuk)), zone(nuuk))
	task := mustAddRepeating(t, a, "chore", "2027-03-25", "daily", AddOpts{})
	id := task.ID
	for i, want := range []string{
		"2027-03-26 23:59:59 Fri",
		"2027-03-27 22:59:59 Sat",
		"2027-03-28 23:59:59 Sun",
		"2027-03-29 23:59:59 Mon",
	} {
		// 15:00 on each day in turn, from Thursday the 25th.
		clk.t = time.Date(2027, 3, 25+i, 15, 0, 0, 0, nuuk)
		_, rep, err := a.moveOne(id, a.Cfg.DoneLane)
		if err != nil {
			t.Fatal(err)
		}
		if rep == nil || rep.Created == nil || rep.Due == nil {
			t.Fatalf("close %d minted nothing: %+v", i, rep)
		}
		if got := rep.Due.In(nuuk).Format("2006-01-02 15:04:05 Mon"); got != want || rep.Skipped != 0 {
			t.Errorf("close %d at %s handed out %s (skipped %d), want %s (skipped 0)",
				i, clk.t.Format("01-02 15:04"), got, rep.Skipped, want)
		}
		id = *rep.Created
	}

	sat := time.Date(2027, 3, 27, 22, 59, 59, 0, nuuk)
	bare, err := a.Add("bare", AddOpts{Due: "2027-03-27"})
	if err != nil {
		t.Fatal(err)
	}
	if !bare.Due.Equal(sat) {
		t.Errorf("--due 2027-03-27 binds %s, want %s", bare.Due.In(nuuk).Format(time.RFC3339), sat.Format(time.RFC3339))
	}
	shifted, err := ShiftDue(time.Date(2027, 3, 26, 23, 59, 59, 0, nuuk), "+1d", nuuk)
	if err != nil {
		t.Fatal(err)
	}
	if !shifted.Equal(sat) {
		t.Errorf("a bare 2027-03-26 shifted +1d = %s, want %s — the day after it, not the one after that", shifted.In(nuuk).Format(time.RFC3339), sat.Format(time.RFC3339))
	}
}

// A bare date on the day a zone skips its last second sits at an earlier clock
// (Nuuk's 2027-03-27 ends 22:59:59) and is a bare date all the same. Told by
// the clock 23:59:59 alone it was not: shifted on by a day it kept 22:59:59, so
// +1d twice was not +2d, and a series bound on it ran timed — settling no day,
// its occurrences at 22:59:59, a late close counting the settled day's own
// occurrence as skipped (t-qfbx).
func TestABareDateOnASkippedEveningIsStillABareDate(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	fri := time.Date(2027, 3, 26, 23, 59, 59, 0, nuuk)
	once, err := ShiftDue(fri, "+1d", nuuk)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := ShiftDue(once, "+1d", nuuk)
	if err != nil {
		t.Fatal(err)
	}
	both, err := ShiftDue(fri, "+2d", nuuk)
	if err != nil {
		t.Fatal(err)
	}
	if want := "2027-03-28T23:59:59-01:00"; twice.In(nuuk).Format(time.RFC3339) != want || !twice.Equal(both) {
		t.Errorf("2027-03-26 shifted +1d twice = %s, +2d = %s; want both %s",
			twice.In(nuuk).Format(time.RFC3339), both.In(nuuk).Format(time.RFC3339), want)
	}
	if back, err := ShiftDue(once, "-1d", nuuk); err != nil || !back.Equal(fri) {
		t.Errorf("+1d then -1d = %s (err=%v), want the Friday it started from", back.In(nuuk).Format(time.RFC3339), err)
	}

	// The same closes of a daily series bound the day before the gap day and
	// on it: Saturday's and Sunday's each afternoon, Monday's late, at 23:30 on
	// the Tuesday.
	fri15 := time.Date(2027, 3, 26, 15, 0, 0, 0, nuuk)
	sat15 := time.Date(2027, 3, 27, 15, 0, 0, 0, nuuk)
	sun15 := time.Date(2027, 3, 28, 15, 0, 0, 0, nuuk)
	tueLate := time.Date(2027, 3, 30, 23, 30, 0, 0, nuuk)
	closes := func(first string, when ...time.Time) []string {
		a, clk := newAppWith(at(time.Date(2027, 3, 20, 15, 0, 0, 0, nuuk)), zone(nuuk))
		task := mustAddRepeating(t, a, "chore", first, "daily", AddOpts{})
		id := task.ID
		var out []string
		for _, now := range when {
			cur, _, err := a.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			clk.t = now
			_, rep, err := a.moveOne(id, a.Cfg.DoneLane)
			if err != nil {
				t.Fatal(err)
			}
			if rep == nil || rep.Created == nil || rep.Due == nil {
				t.Fatalf("the close at %s minted nothing: %+v", now.Format(time.RFC3339), rep)
			}
			settled := "nil"
			if rep.Settled != nil {
				settled = rep.Settled.In(nuuk).Format("2006-01-02")
			}
			out = append(out, fmt.Sprintf("%s closed %s: next %s, skipped %d, settled %s",
				cur.Due.In(nuuk).Format("01-02 15:04:05"), now.Format("01-02 15:04"), rep.Due.In(nuuk).Format("01-02 15:04:05"), rep.Skipped, settled))
			id = *rep.Created
		}
		return out
	}
	want := []string{
		"03-27 22:59:59 closed 03-27 15:00: next 03-28 23:59:59, skipped 0, settled nil",
		"03-28 23:59:59 closed 03-28 15:00: next 03-29 23:59:59, skipped 0, settled nil",
		"03-29 23:59:59 closed 03-30 23:30: next 03-31 23:59:59, skipped 0, settled 2027-03-30",
	}
	onGapDay := closes("2027-03-27", sat15, sun15, tueLate)
	if !slices.Equal(onGapDay, want) {
		t.Errorf("a daily series bound on the gap day:\n got %q\nwant %q", onGapDay, want)
	}
	if dayBefore := closes("2027-03-26", fri15, sat15, sun15, tueLate); len(dayBefore) != 4 || !slices.Equal(dayBefore[1:], want) {
		t.Errorf("a daily series bound the day before:\n got %q\nwant its last three closes to be %q", dayBefore, want)
	}
}

// On the day a zone repeats its last hour two instants show 23:59:59 —
// America/Santiago falls back at midnight on 2026-04-05, so Saturday's 23:00
// hour runs twice — and a due written at either is that day's end. Told from
// the one instant recur.Wall names, a series bound at the other ran timed: a
// late close settled no day and handed the close's own day out (t-qfbx).
func TestABareDateOnARepeatedEveningIsABareDateAtBothPasses(t *testing.T) {
	scl, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skipf("no tzdata for America/Santiago: %v", err)
	}
	for _, due := range []string{"2026-04-04T23:59:59-03:00", "2026-04-04T23:59:59-04:00"} {
		a, clk := newAppWith(at(time.Date(2026, 4, 1, 12, 0, 0, 0, scl)), zone(scl))
		task := mustAddRepeating(t, a, "p", due, "daily", AddOpts{})
		if got := task.Due.In(scl).Format(time.RFC3339); got != due {
			t.Fatalf("--due %s binds %s — the fixture is wrong", due, got)
		}
		clk.t = time.Date(2026, 4, 7, 15, 0, 0, 0, scl)
		_, rep, err := a.moveOne(task.ID, a.Cfg.DoneLane)
		if err != nil {
			t.Fatal(err)
		}
		if rep == nil || rep.Due == nil {
			t.Fatalf("--due %s: the close minted nothing: %+v", due, rep)
		}
		settled := "nil"
		if rep.Settled != nil {
			settled = rep.Settled.In(scl).Format("2006-01-02")
		}
		if got, want := rep.Due.In(scl).Format(time.RFC3339), "2026-04-08T23:59:59-04:00"; got != want || settled != "2026-04-07" || rep.Skipped != 2 {
			t.Errorf("--due %s closed 04-07 15:00: next %s, settled %s, skipped %d; want next %s, settled 2026-04-07, skipped 2",
				due, got, settled, rep.Skipped, want)
		}
	}
}

// A bare `until <day>` runs through that day, the day a zone skips its last
// second included: Nuuk's 2027-03-27 ends 22:59:59, and read by that clock the
// until sat below the day's own occurrence — a daily series until that
// Saturday completed on the Friday, and bound on the Friday it was refused as
// having no occurrence after the first (t-qfbx).
func TestAnUntilOnASkippedEveningRunsThroughThatDay(t *testing.T) {
	nuuk, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Skipf("no tzdata for America/Nuuk: %v", err)
	}
	for _, c := range []struct {
		first string
		want  []string
	}{
		{"2027-03-25", []string{"03-25 23:59:59", "03-26 23:59:59", "03-27 22:59:59", "complete"}},
		{"2027-03-26", []string{"03-26 23:59:59", "03-27 22:59:59", "complete"}},
	} {
		a, _ := newAppWith(at(time.Date(2027, 3, 20, 15, 0, 0, 0, nuuk)), zone(nuuk))
		task, err := a.Add("u", AddOpts{Due: c.first, Repeat: "daily until 2027-03-27"})
		if err != nil {
			t.Errorf("--due %s --repeat 'daily until 2027-03-27' is refused: %v", c.first, err)
			continue
		}
		got := []string{task.Due.In(nuuk).Format("01-02 15:04:05")}
		for id := task.ID; len(got) < 6; {
			_, rep, err := a.moveOne(id, a.Cfg.DoneLane)
			if err != nil {
				t.Fatal(err)
			}
			if rep == nil || (!rep.Completed && (rep.Created == nil || rep.Due == nil)) {
				t.Fatalf("--due %s: closing %s neither advanced nor completed the series: %+v", c.first, id, rep)
			}
			if rep.Completed {
				got = append(got, "complete")
				break
			}
			got = append(got, rep.Due.In(nuuk).Format("01-02 15:04:05"))
			id = *rep.Created
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("--due %s --repeat 'daily until 2027-03-27':\n got %q\nwant %q", c.first, got, c.want)
		}
	}
}

// The day a late close settles is named by its end, and from UTC east
// time.Date reads a skipped end of day on the NEXT day: closed on 2018-05-04,
// the day North Korea's clocks went from 23:30 to midnight, a bare-date series
// said "settled through 2018-05-05".
func TestALateCloseNamesTheDayItSettledWhereThatDaysEndIsSkipped(t *testing.T) {
	pyo, err := time.LoadLocation("Asia/Pyongyang")
	if err != nil {
		t.Skipf("no tzdata for Asia/Pyongyang: %v", err)
	}
	a, clk := newAppWith(at(time.Date(2018, 5, 1, 12, 0, 0, 0, pyo)), zone(pyo))
	task := mustAddRepeating(t, a, "chore", "2018-05-02", "daily", AddOpts{})
	clk.t = time.Date(2018, 5, 4, 15, 0, 0, 0, pyo)
	_, rep, err := a.moveOne(task.ID, a.Cfg.DoneLane)
	if err != nil {
		t.Fatal(err)
	}
	if rep == nil || rep.Settled == nil || rep.Due == nil {
		t.Fatalf("a close two days late settled nothing: %+v", rep)
	}
	if got := rep.Settled.In(pyo).Format("2006-01-02"); got != "2018-05-04" {
		t.Errorf("settled through %s, want 2018-05-04 — the day of the close", got)
	}
	if got, want := rep.Due.In(pyo).Format(time.RFC3339), "2018-05-05T23:59:59+09:00"; got != want || rep.Skipped != 1 {
		t.Errorf("next %s, skipped %d; want %s and 1 (2018-05-03)", got, rep.Skipped, want)
	}
}

// From UTC east time.Date reads a skipped 23:59:59 on the NEXT day, so a bare
// date bound through it left its day: North Korea moved its clocks from 23:30
// to midnight on 2018-05-04, and `--due 2018-05-04` bound 00:29:59 on the 5th —
// where `-q due:2018-05-04` then also reached. The day ends on its last second.
func TestABareDueKeepsItsDayWhereTheZoneSkipsItsLastSecond(t *testing.T) {
	pyo, err := time.LoadLocation("Asia/Pyongyang")
	if err != nil {
		t.Skipf("no tzdata for Asia/Pyongyang: %v", err)
	}
	a, _ := newAppWith(at(time.Date(2018, 5, 1, 12, 0, 0, 0, time.UTC)), zone(pyo))
	bare, err := a.Add("bare", AddOpts{Due: "2018-05-04"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bare.Due.In(pyo).Format(time.RFC3339), "2018-05-04T23:29:59+08:30"; got != want {
		t.Errorf("--due 2018-05-04 binds %s, want %s", got, want)
	}
	early, err := a.Add("early", AddOpts{Due: "2018-05-05T00:10"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.List(QueryOpts{Query: "due:2018-05-04"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := idsOf(got); !slices.Equal(ids, []string{bare.ID}) {
		t.Errorf("-q due:2018-05-04 = %v, want [%s] — not %s, due ten past midnight on the 5th", ids, bare.ID, early.ID)
	}
}

// With no TZ, the machine's zone is what /etc/localtime links to. Where that
// names no zone, init must be told so, and not be handed the offset the
// messages fall back to. (What a TZ gives is the CLI's
// TestInitWritesTheZoneOfThisMachine: Go reads it once per process.)
func TestMachineZoneIsTheNameLocaltimeLinksTo(t *testing.T) {
	origLocal, origPath := time.Local, localtimePath
	t.Cleanup(func() { time.Local, localtimePath = origLocal, origPath })
	time.Local = time.FixedZone("Local", 9*60*60) // the name Go gives a zone it read from there

	for _, c := range []struct{ name, target, want, message string }{
		{"macOS", "/var/db/timezone/zoneinfo/Asia/Tokyo", "Asia/Tokyo", "Asia/Tokyo"},
		{"a relative link", "../usr/share/zoneinfo/Etc/UTC", "Etc/UTC", "Etc/UTC"},
		{"a zone the config cannot load", "/usr/share/zoneinfo/No/Such", "", "No/Such"},
		{"the one name that declares nothing", "/usr/share/zoneinfo/Local", "", "Local"},
		{"a link outside zoneinfo", "/etc/tz/home", "", "UTC+09:00"},
		{"a copied file", "", "", "UTC+09:00"},
	} {
		t.Run(c.name, func(t *testing.T) {
			localtimePath = filepath.Join(t.TempDir(), "localtime")
			if c.target == "" {
				touch(t, localtimePath)
			} else if err := os.Symlink(c.target, localtimePath); err != nil {
				t.Fatal(err)
			}
			if got := MachineZone(); got != c.want {
				t.Errorf("MachineZone() = %q, want %q", got, c.want)
			}
			if got := machineZoneName(time.Local, time.Now()); got != c.message {
				t.Errorf("machineZoneName() = %q, want %q", got, c.message)
			}
		})
	}
	localtimePath = filepath.Join(t.TempDir(), "absent") // Windows
	if got := MachineZone(); got != "" {
		t.Errorf("MachineZone() with no localtime = %q, want none", got)
	}
}
