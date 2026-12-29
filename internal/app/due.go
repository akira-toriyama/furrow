package app

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/recur"
)

// dueLayouts are the absolute spellings `--due` and `--start` accept, tried in order after
// the relative offset. RFC3339 first (an exact instant, offset included — the
// form `--json` carries; `show`'s human stamp, core.TimeLayout, is NOT accepted),
// then the zoneless wall-clock forms, which are read
// in the OPERATOR's zone: a date typed by a human means their wall clock, and
// the stored stamp is UTC either way.
var dueLayouts = []struct {
	layout string
	zoned  bool
}{
	{time.RFC3339, true},
	{"2006-01-02T15:04:05", false},
	{"2006-01-02T15:04", false},
	{"2006-01-02 15:04:05", false},
	{"2006-01-02 15:04", false},
}

// dueDateLayout is the date-only spelling, handled apart from the list above
// because it means a whole day, bound by the field's own rule — see
// dateField.day.
const dueDateLayout = "2006-01-02"

// loc is the zone furrow reads a wall-clock date in and draws the "today"
// boundary at: App.Loc, or time.Local when unset. Deliberately NOT the Clock's
// zone — the production Clock is UTC by contract (core.SystemClock), so a day
// boundary taken from it would tell a JST operator on the morning of the 4th
// that a task due that evening is not due today.
func (a *App) loc() *time.Location {
	if a.Loc == nil {
		return time.Local
	}
	return a.Loc
}

// localtimePath is the link that names this machine's zone. A var for the
// tests: no test may move the real one.
var localtimePath = "/etc/localtime"

// zoneName is the name loc goes by. Go calls the zone it loaded from
// /etc/localtime "Local", which names nothing; the link's target under
// zoneinfo/ is its IANA name, and where there is no such link (Windows, a
// copied file) it has none: "". A zone taken from TZ already carries its name.
func zoneName(loc *time.Location) string {
	if name := loc.String(); name != "Local" {
		return name
	}
	if target, err := os.Readlink(localtimePath); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok {
			return name
		}
	}
	return ""
}

// machineZoneName names the zone an undeclared board is read in on this
// machine, for a message another machine's operator may read: a zone with no
// name goes by the offset in force at now.
func machineZoneName(loc *time.Location, now time.Time) string {
	if name := zoneName(loc); name != "" {
		return name
	}
	return now.In(loc).Format("UTC-07:00")
}

// MachineZone is this machine's zone as a board can declare it in
// [due].timezone, or "" where it has no name config.LoadBytes would keep (a TZ
// that is a file's path is one). It never falls back to UTC or to an offset: a
// calendar nobody chose would also silence repeat-no-timezone, the lint that
// asks for one.
func MachineZone() string {
	name := zoneName(time.Local)
	// Go reads a TZ it cannot load (JST-9) as UTC and names it so. An empty TZ
	// does mean UTC.
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); name == "UTC" && tz != "" && tz != "UTC" {
		return ""
	}
	if loc, err := time.LoadLocation(name); err != nil || loc == time.Local {
		return ""
	}
	return name
}

// dayStart is the first instant of a calendar day in loc — the lower bound of
// "that whole day", what a bare `--start` binds, and the twin of dayEnd.
//
// It is NOT time.Date(y, mo, d, 0, 0, 0, 0, loc), which takes a side by the
// zone's offset (recur.Wall's doc). Where a zone SKIPS its own midnight —
// America/Santiago, America/Havana, Atlantic/Azores, Asia/Beirut and
// Africa/Cairo each do, once a year, through 2036 — it resolves BACKWARD west
// of UTC onto 23:00 the day BEFORE, so a window built from it started an hour
// early and admitted the previous day's 23:59:59, which is exactly where a bare
// `--due` lands. Where a zone shows its midnight TWICE (Asia/Amman's
// 2021-10-29), east of UTC it names the second pass, an hour into the day.
// recur.Wall reads both as the day's first instant: the transition itself, and
// the first pass.
func dayStart(y int, mo time.Month, d int, loc *time.Location) time.Time {
	return recur.Wall(y, mo, d, 0, 0, 0, 0, loc)
}

// Calendar is loc() for the presentation layer: the zone a CALENDAR-BOUND value
// has to be rendered in.
//
// A due and a repeat anchor are not instants an operator happens to read from
// somewhere — they are a promise the board made in ITS calendar ("the end of the
// 20th"), and lint, brief and recur all classify them there. Rendered in the
// viewer's zone instead, the same stamp prints a different DATE: `show` put
// "(today)" beside tomorrow, and `ls` disagreed with the `lint` line about the
// same task. Event instants (created/updated/closed, a commit time) are
// NOT calendar-bound and stay in the viewer's zone, where they line up with git
// log.
func (a *App) Calendar() *time.Location { return a.loc() }

// dateField is one of the two calendar-bound dates a task carries: the flag that
// writes it, and what a bare day and a zero offset mean for it. Everything else
// about the spelling is shared, so `--start` and `--due` cannot drift apart.
type dateField struct {
	name string // the field's word; --<name> writes it, --clear-<name> removes it
	// day binds a bare YYYY-MM-DD: the end of the day for a deadline, its first
	// instant for a start.
	day func(y int, mo time.Month, d int, loc *time.Location) time.Time
	// edge is that same end of the day as recur names it: how a stored value is
	// read back as a bare date, and what a series counted from this field
	// expands on.
	edge recur.Edge
	// zero is what `+0d` would say, for the refusal of it.
	zero string
}

var (
	dueField   = dateField{"due", dayEnd, recur.DayEnds, "promises this very second"}
	startField = dateField{"start", dayStart, recur.DayStarts, "holds nothing back"}
	// untilField reads the date of a rule's `until`: a day is its end, as a
	// due's is. No task holds one. It carries the name of the field the rule was
	// given in, which is what a refusal has to send the operator back to.
	untilField = dateField{"repeat", dayEnd, recur.DayEnds, "ends the series at this very second"}
)

// naming is how a refusal spells the field a value was given in: by its flag, or
// by its key on a line of `add --batch`, where no flag was typed. The key is the
// flag's own name, so it also fits a value a flag beside --batch gave.
type naming string

const (
	byFlag naming = "--"
	byKey  naming = ""
)

func (n naming) of(field string) string { return string(n) + field }

func (f dateField) flag() string { return "--" + f.name }

// arg spells this field's flag with a value, as a printed command carries it.
// A zoneless datetime may be spelled with a space; nothing else an absolute
// date can carry needs quoting.
func (f dateField) arg(spelling string) string {
	if strings.ContainsAny(spelling, " \t") {
		spelling = "'" + spelling + "'"
	}
	return f.flag() + " " + spelling
}

// of is the task's value of this field, nil when it carries none.
func (f dateField) of(t *core.Task) *time.Time {
	if f.edge == recur.DayStarts {
		return t.Start
	}
	return t.Due
}

// put sets the task's value of this field.
func (f dateField) put(t *core.Task, x *time.Time) {
	if f.edge == recur.DayStarts {
		t.Start = x
		return
	}
	t.Due = x
}

// written is the spelling a set gives this field, nil when the write leaves it
// alone or clears it.
func (f dateField) written(o SetOpts) *string {
	if f.edge == recur.DayStarts {
		if o.ClearStart {
			return nil
		}
		return o.Start
	}
	if o.ClearDue {
		return nil
	}
	return o.Due
}

// shiftDays moves x, a value of this field, by whole calendar days in loc and
// keeps its wall clock: a 21:30 stays 21:30 across a DST boundary, and a bare
// date stays one.
//
// A wall clock the target day SKIPS (02:30 on a spring-forward day; 00:30 where
// a zone springs forward at midnight — Santiago, Havana, the Azores) is the
// dayStart hazard again: time.Date's choice of side is not guaranteed, and west
// of UTC it resolves BACKWARD, so "+1d" landed an hour early, or on the same
// calendar day, and a "-1d" did not bring it back. A timed value lands the
// gap's width AFTER the requested clock — 03:30 for a requested 02:30 — never
// before it; a bare due keeps its day, on the last second that day has, where
// later would be the day after (America/Nuuk springs forward at 23:00). Both
// readings are recur.Wall, the ones a series' occurrences get, so a shifted
// date and an occurrence cannot disagree about one skipped clock.
func (f dateField) shiftDays(x time.Time, days int, loc *time.Location) time.Time {
	local := x.In(loc)
	h, m, s := local.Clock()
	if f.edge.Bare(x, loc) {
		// A bare date is asked for by its own clock, not the one this day shows.
		// On the day a zone skips its last second a due sits at 22:59:59, and
		// shifting THAT clock on left every later day an hour short: +1d twice
		// was not +2d. A start on a day with no midnight sits at 01:00 likewise.
		h, m, s = f.edge.Clock()
	}
	return recur.Wall(local.Year(), local.Month(), local.Day()+days, h, m, s, local.Nanosecond(), loc)
}

// seriesDate is the date a repeating task's series counts from, and the field
// that holds it: its due, or its start when it carries no due. The rule is
// anchored on it (bindRepeat), a close advances it, and the other date, when
// there is one, moves along (occurrenceDates).
//
// nil for a task that carries neither, which only a shard furrow did not write
// can be with a rule; the field is then the due's, the one such a shard was
// bound under before a start could carry a series.
func seriesDate(t *core.Task) (*time.Time, dateField) {
	if t.Due == nil && t.Start != nil {
		return t.Start, startField
	}
	return t.Due, dueField
}

// calendarDays is how many calendar days in loc lie from from's day to to's.
func calendarDays(from, to time.Time, loc *time.Location) int {
	fy, fm, fd := from.In(loc).Date()
	ty, tm, td := to.In(loc).Date()
	return int(time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC).Sub(time.Date(fy, fm, fd, 0, 0, 0, 0, time.UTC)) / (24 * time.Hour))
}

// dayEnd is the last whole second of a calendar day in loc, the instant a bare
// `--due` binds — the same convention `stats --until` and the `-q` date bounds
// use for a bare day.
//
// A WALL-CLOCK 23:59:59, not midnight + 24h - 1s: a DST day is 23 or 25 hours
// long, so the arithmetic form lands at 00:59:59 the next day (spring forward)
// or 22:59:59 the same day (fall back). And through recur.Wall, not time.Date:
// where the zone skips 23:59:59, or shows it twice, the end of the day is the
// last second that day has, the reading a bare-date series' occurrences get.
// time.Date picks a side by the zone's offset: of a skipped one, from UTC east,
// the NEXT day (Asia/Pyongyang's 2018-05-04 bound 00:29:59 on the 5th), and of a
// repeated one, west of UTC, the first pass, an hour before the day is over.
func dayEnd(y int, mo time.Month, d int, loc *time.Location) time.Time {
	return recur.Wall(y, mo, d, 23, 59, 59, 0, loc)
}

// parse binds a `--due` or `--start` spelling to an instant. now anchors the
// relative offsets; loc is the zone a zoneless spelling is read in. Four shapes:
//
//	2026-08-04                — that whole day, in loc: a due is its END
//	                            (23:59:59), a start its first instant
//	2026-08-04T10:30          — that wall-clock minute in loc ("2026-08-04 10:30" too)
//	2026-08-04T10:30:00+09:00 — an exact instant (RFC3339)
//	+1d / +2h / -30m          — a signed offset from now, the snooze spelling
//
// The date-only rule is the load-bearing one: read as midnight, a task due on
// the 4th would be overdue from 00:01 ON the 4th — the check would fire a day
// early, every time, and the operator would learn to ignore it. A start read as
// the day's END would hold the task back for the whole day it was to begin on.
//
// A wall clock the zone SKIPS or repeats is read by recur.Wall, as the bare day
// and an occurrence are: a skipped one lands the gap's width later, never before
// the clock that was typed — except 23:59:59, which Wall reads as the end of
// its day for a start too: 22:59:59 where America/Nuuk skips it.
//
// The offset spelling is deliberately the same ±N{m,h,d,w} the `-q` date
// qualifiers take (parseOffset), so `--due +1d` and `-q due:<=+1d` cannot
// drift apart. It is measured from NOW, not from the date the task has:
// snoozing an already-overdue task by +1d must land in the future, which a
// due-relative offset would not.
//
// The instant comes back in whatever zone the spelling implies; putting it into
// the on-disk shape (UTC, whole seconds) is Store.Save's job, exactly as it is
// for created/updated — which no write path pre-normalizes either.
//
// It refuses an instant the shard cannot hold (storable).
func (f dateField) parse(s string, now time.Time, loc *time.Location) (time.Time, error) {
	return f.parseAs(byFlag, s, now, loc)
}

// parseAs is parse with its refusals naming the field as say does.
func (f dateField) parseAs(say naming, s string, now time.Time, loc *time.Location) (time.Time, error) {
	t, err := f.parseInstant(say, s, now, loc)
	if err != nil {
		return t, err
	}
	if err := f.storable(t, "", say.of(f.name)+" "+strconv.Quote(s)); err != nil {
		return time.Time{}, err
	}
	return t, nil
}

// storable refuses an instant the shard cannot hold: the RFC3339 stamp holds
// years 1..9999 IN UTC, and a board-zone day near the edge (America/New_York's
// 9999-12-31 ends in UTC's year 10000) used to surface from the marshaller as an
// internal error (t-jty7). The caller's input is validation, exit 2: id is the
// task it is about ("" when no task is named yet) and what the write that asked
// for the date, as the message opens.
func (f dateField) storable(t time.Time, id, what string) error {
	if y := t.UTC().Year(); y < 1 || y > 9999 {
		return core.Validationf(id, "%s lands in year %d (UTC), outside the 1..9999 a %s can hold", what, y, f.name)
	}
	return nil
}

// farErr is storable's refusal of an offset that reaches no year to name
// (relOffset.tooFar).
func (f dateField) farErr(what string) error {
	return core.Validationf("", "%s lands in a year far outside the 1..9999 a %s can hold", what, f.name)
}

func (f dateField) parseInstant(say naming, s string, now time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, core.Validationf("", "%s needs a date (2026-08-04, 2026-08-04T10:30, an RFC3339 instant, or an offset like +1d); to remove one use --clear-%s", say.of(f.name), f.name)
	}
	if off, ok := parseOffset(s); ok {
		if off.secs == 0 {
			// `+0d` is "now" — a deadline already overdue as it is written, a
			// start already past: the degenerate case of "an offset always lands
			// ahead" (t-qps2).
			return time.Time{}, core.Validationf("", "%s %s is a zero offset, which %s; spell today as its date (%s) or push it ahead (+1d)", say.of(f.name), strconv.Quote(s), f.zero, now.In(loc).Format(dueDateLayout))
		}
		if off.tooFar() {
			return time.Time{}, f.farErr(say.of(f.name) + " " + strconv.Quote(s))
		}
		return off.from(now), nil
	}
	if t, err := time.Parse(dueDateLayout, s); err == nil {
		// The y/m/d come from parsing in UTC — the LITERAL the operator typed —
		// never from a ParseInLocation of the same string: where local midnight does
		// not exist (Santiago springs forward AT 00:00 on 2026-09-06, as does Havana
		// each March), ParseInLocation normalizes BACKWARD to 23:00 the previous day,
		// so reading Date() off it silently binds the day before.
		y, mo, d := t.Date()
		return f.day(y, mo, d, loc), nil
	}
	for _, l := range dueLayouts {
		t, err := time.Parse(l.layout, s)
		if err != nil {
			continue
		}
		if l.zoned {
			return t, nil
		}
		// The literal again, for the same reason: ParseInLocation reads a clock
		// the zone skips an hour EARLY west of UTC (New York's 02:30 as 01:30).
		y, mo, d := t.Date()
		h, m, sec := t.Clock()
		return recur.Wall(y, mo, d, h, m, sec, t.Nanosecond(), loc), nil
	}
	if why := calendarComplaint(s); why != "" {
		return time.Time{}, core.Validationf("", "%s %s: %s", say.of(f.name), strconv.Quote(s), why)
	}
	return time.Time{}, core.Validationf("", "%s %s is not a date: use YYYY-MM-DD (the whole day), YYYY-MM-DDTHH:MM, an RFC3339 instant, or a signed offset like +1d/+2h", say.of(f.name), strconv.Quote(s))
}

var dueDayPrefix = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})(?:[T ].*)?$`)

// calendarComplaint explains a spelling whose SHAPE is a date but whose day
// does not exist — 2026-02-29, 2026-04-31 — instead of "is not a date: use
// YYYY-MM-DD", which was the format the operator had just typed (t-qps2).
// "" when the shape is not a date at all.
func calendarComplaint(s string) string {
	m := dueDayPrefix.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	if mo < 1 || mo > 12 {
		return fmt.Sprintf("there is no month %02d", mo)
	}
	last := time.Date(y, time.Month(mo)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if d < 1 || d > last {
		if mo == 2 && d == 29 {
			return fmt.Sprintf("%d has no February 29 (not a leap year)", y)
		}
		return fmt.Sprintf("%s %d has %d days", time.Month(mo), y, last)
	}
	return ""
}

// parseDueAt is dueField.parse, for the path that binds a due given by its flag.
func parseDueAt(s string, now time.Time, loc *time.Location) (time.Time, error) {
	return dueField.parse(s, now, loc)
}

// dueShift is a parsed `--due-shift`: a calendar day count (the d/w units,
// applied in the board's calendar) or an exact offset (m/h). Exactly one is
// non-zero — the unit decides which, and the two are not interchangeable: a day
// is 23 or 25 hours long twice a year, and a due shifted "+1d" across that has
// to keep its wall clock, not its hour count (the same reason dayEnd is a
// wall-clock 23:59:59 rather than midnight + 24h - 1s).
type dueShift struct {
	days  int
	exact relOffset
}

// parseDueShift reads a `--due-shift` spelling: the signed ±N{m,h,d,w} the
// snooze and the `-q` date bounds already take (parseOffset), so the
// three cannot drift apart — only the BASE differs, and that difference is the
// flag. A zero shift is refused like `--due +0d`: it moves nothing and would
// only stamp `updated`.
func parseDueShift(s string) (dueShift, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return dueShift{}, core.Validationf("", "--due-shift needs a signed offset like +7d, -1w or +2h (units m/h/d/w)")
	}
	off, ok := parseOffset(s)
	if !ok {
		return dueShift{}, core.Validationf("", "--due-shift %s is not an offset: use a signed ±N with a unit m/h/d/w (+7d, -1w, +2h) — an absolute date is --due's job", strconv.Quote(s))
	}
	if off.secs == 0 {
		return dueShift{}, core.Validationf("", "--due-shift %s is a zero offset, which moves nothing", strconv.Quote(s))
	}
	if off.tooFar() {
		return dueShift{}, dueField.farErr("--due-shift " + strconv.Quote(s))
	}
	if off.calendar {
		return dueShift{days: off.days()}, nil
	}
	return dueShift{exact: off}, nil
}

// apply moves due by the shift: calendar days keep the wall clock in loc (a
// 23:59:59 stays 23:59:59, a 21:30 stays 21:30, across a DST boundary too —
// dateField.shiftDays); a duration is exact arithmetic.
func (sh dueShift) apply(due time.Time, loc *time.Location) time.Time {
	if sh.days == 0 {
		return sh.exact.from(due)
	}
	return dueField.shiftDays(due, sh.days, loc)
}

// checkDueShift vets a `--due-shift` spelling without a due to apply it to —
// what a selection preview needs, so it never shows a write the apply would
// refuse for its spelling.
func checkDueShift(s string) error {
	_, err := parseDueShift(s)
	return err
}

// ShiftDue moves a due by a `--due-shift` spelling, measured from the due the
// task ALREADY carries. That base is the one thing that separates it from
// `--due +7d`, and it is the whole reason the two are different flags rather
// than one spelling with a rule about which base applies: the snooze answers
// "push this out of my way" (from now, so an already-overdue task always lands
// ahead — the case the `due-overdue` remedy is written for), while a shift
// answers "the date these were derived from moved" (from each stamp, so a set
// of promises keeps its shape — the 21:30 stays 21:30 and the day-before stays
// the day before, where a shared `--due` would flatten them all onto one
// instant). One flag choosing its base per task would answer a different
// question for the overdue rows of the same selection, silently. loc is the
// board's calendar, the zone a calendar day is counted in.
func ShiftDue(due time.Time, s string, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	sh, err := parseDueShift(s)
	if err != nil {
		return time.Time{}, err
	}
	shifted := sh.apply(due, loc)
	if err := dueField.storable(shifted, "", "--due-shift "+strconv.Quote(s)); err != nil {
		return time.Time{}, err
	}
	return shifted, nil
}

// HeldByStart is heldByStart at the app's own clock, for a renderer: the start
// date is still ahead in a lane where it counts.
func (a *App) HeldByStart(t *core.Task) bool { return a.heldByStart(t, a.Clock.Now()) }

// setDates is the instants a set's `--start` and `--due` spell, nil where the
// call sets none (including the --clear-… case, which applySet handles first).
type setDates struct {
	start, due *time.Time
}

// resolveDates binds a set's date spellings to ONE instant each for the whole
// call, so `set <a> <b> <c> --due +1d` promises all three for the same moment
// instead of drifting a second apart across the loop — and against one reading of
// the clock, so `--start +1d --due +1d` is one instant and never an inverted pair.
func (a *App) resolveDates(o SetOpts) (setDates, error) {
	var d setDates
	now := a.Clock.Now()
	if !o.ClearStart && o.Start != nil {
		t, err := startField.parse(*o.Start, now, a.loc())
		if err != nil {
			return d, err
		}
		d.start = &t
	}
	if !o.ClearDue && o.Due != nil {
		t, err := parseDueAt(*o.Due, now, a.loc())
		if err != nil {
			return d, err
		}
		d.due = &t
	}
	return d, nil
}

// startAfterDueErr refuses a write that would leave t to begin only after its
// deadline. A task no id names yet is an add's, which carries both dates itself,
// under the names say gives them; a set may have met one it did not write, so its
// remedy is the write of both.
//
// The two dates are printed to the minute, as everywhere, unless either has
// seconds: then both are printed to the second, or a start a second after its
// due read as the same minute twice (t-ha50).
func (a *App) startAfterDueErr(say naming, t *core.Task) *core.Error {
	remedy := fmt.Sprintf("`%s` has to be the earlier of the two, or the same instant", say.of(startField.name))
	if t.ID != "" {
		remedy = fmt.Sprintf("write the two dates at once: `furrow set %s --start <date> --due <date>`", t.ID)
	}
	start, due := t.Start.In(a.loc()), t.Due.In(a.loc())
	layout := core.TimeLayout
	if start.Second() != 0 || due.Second() != 0 {
		layout = strings.Replace(layout, "15:04", "15:04:05", 1)
	}
	return core.Validationf(t.ID, "start %s is after due %s, so the task could only begin once its deadline has passed — %s",
		start.Format(layout), due.Format(layout), remedy)
}

// startAfterDueBatchErr is startAfterDueErr for a write of several tasks: every
// one it would leave so, named up front (undatedShiftErr's rule).
func startAfterDueBatchErr(ids []string, total int) *core.Error {
	return refusedBatchErr(ids, total, "start_after_due", "would start after they are due — nothing was set; write the two dates at once (`--start <date> --due <date>`), or narrow the selection")
}

// heldByStart reports whether t's start date keeps it out of `next` at now: the
// date is still ahead, and t sits in a lane where a start date is read.
func (a *App) heldByStart(t *core.Task, now time.Time) bool {
	return t.StartAhead(now) && !a.startSkipLanes()[t.Lane]
}

// heldByStartOnceQueued is heldByStart for t moved into QueueLane, or where it
// sits: whether a note may promise that the move makes it actionable. The two
// lanes can differ in whether they read a start. On a board that ignores one in
// `backlog`, a task there is held by nothing until the printed `furrow move
// <id> ready` puts it where its start counts.
func (a *App) heldByStartOnceQueued(t *core.Task, now time.Time) bool {
	return a.heldByStart(t, now) || t.StartAhead(now) && !a.startSkipLanes()[a.QueueLane()]
}

// startSkipLanes is the lane set where a start date says nothing: the done lane
// plus [start].ignore_lanes. dueSkipLanes' twin.
func (a *App) startSkipLanes() map[string]bool {
	return withLane(a.Cfg.StartIgnoreLanes, a.Cfg.DoneLane)
}

// withLane is a copy of set with lane in it.
func withLane(set map[string]bool, lane string) map[string]bool {
	out := make(map[string]bool, len(set)+1)
	maps.Copy(out, set)
	out[lane] = true
	return out
}

// startLanes is the lane vocabulary core.StartProblems and the brief band read a
// passed start by.
func (a *App) startLanes() core.StartLanes {
	lanes := core.StartLanes{
		Skip:     a.startSkipLanes(),
		DueSkip:  a.dueSkipLanes(),
		Terminal: a.Cfg.Terminal,
		Next:     make(map[string]bool, len(a.Cfg.NextLanes)),
	}
	for _, l := range a.Cfg.NextLanes {
		lanes.Next[l] = true
	}
	for _, l := range a.Cfg.Lanes {
		if lanes.Next[l] && lanes.Skip[l] {
			lanes.Begun = l
			break
		}
	}
	return lanes
}

// dueSkipLanes is the lane set where a due date raises nothing: the done lane
// (structural — the promise is settled the moment the task closes) plus the
// configured parked lanes ([due].ignore_lanes, by default icebox and bin). Terminal
// lanes as a CLASS are deliberately not skipped: `waiting` is terminal on the
// shipped config, and a waiting task's deadline still runs.
func (a *App) dueSkipLanes() map[string]bool {
	return withLane(a.Cfg.DueIgnoreLanes, a.Cfg.DoneLane)
}

// DueDisplayState is the classification a RENDERER may show: core.DueStateOf,
// except that a task in a lane where due dates raise nothing (the done lane, the
// configured parked lanes) never reads as overdue or due-today — it still shows
// its date, just without an alarm. Otherwise one binary would make two
// statements about the same task: `ls` calling a task finished a week EARLY
// "overdue" (its lane is done, so lint and brief are silent), and every archived
// task — all of them done-lane — mislabelled the same way.
func (a *App) DueDisplayState(t *core.Task) string {
	if t.Due == nil {
		return core.DueNone
	}
	if a.dueSkipLanes()[t.Lane] {
		return core.DueLater
	}
	return core.DueStateOf(t, a.Clock.Now(), a.loc())
}

// DueSummary is what `furrow brief` leads with: the tasks whose promised instant
// has PASSED and the ones whose day is TODAY, most-overdue first, then the tasks
// whose start has passed with nobody having begun them. NO AUTOMATIC SCOPE
// NARROWS IT — not the active epic, not the board's repo scope — because
// every one of those is applied without the reader asking for it, and a date is
// the one thing on the board that expires whether or not you are sitting in its
// repo today. An explicitly TYPED filter (-r, -l) still applies: that one the
// reader chose, and can drop.
type DueSummary struct {
	Overdue []ListItem `json:"overdue"`
	Today   []ListItem `json:"today"`
	// StartPassed is a band of its own, longest-passed first: the tasks
	// core.StartPassed names, none of which is in the two above. NoDue and
	// Total are about those two alone.
	StartPassed []ListItem `json:"start_passed"`
}

// NoDue reports whether no due date has arrived (no due section to print).
func (d DueSummary) NoDue() bool { return len(d.Overdue) == 0 && len(d.Today) == 0 }

// Total is the size of the due band, the number a due surface quotes.
func (d DueSummary) Total() int { return len(d.Overdue) + len(d.Today) }

// Due returns the arrived dates under o's scope — the read behind brief's
// leading sections and `next`'s one-line hint. The "what has arrived" rules are
// written once, in core.DueRaised and core.StartPassed, which `lint` consumes
// through core.DueProblems and core.StartProblems, so the session-start read and
// the checker can disagree about neither the day boundary, nor the skipped lanes,
// nor which of its two dates a task is reported for.
//
// Scoping matches `revisit`, not `ls`: a repo filter applies to tasks that HAVE
// repos, and an open DRAFT passes it (matchRevisit). Without that carve-out a
// dated draft — "note it on the board, attach it later", the very shape this
// field was asked for — would be invisible in brief on every repo-scoped board
// while lint (which is board-wide) errored on it, i.e. one `furrow brief` would
// print a due section of 1 above a lint ride-along counting 2.
//
// It DROPS o.ScopeRepo outright, for the same reason one dimension out: the
// drafts carve-out fixed the case where a dated task has NO repo, and the board
// scope kept hiding every dated task whose repo is simply a DIFFERENT one. Both
// produce the identical symptom — brief silent, lint red — and it is not
// hypothetical: on 2026-08-12 a task promised for 15:00 was visible at session
// start only because it happened to name the repo the session was scoped to.
// The rule this settles on is about WHO CHOSE the filter, not which field it is:
// an AUTOMATIC narrowing (the epic focus, the cwd-derived board scope) may never
// hide a date, while an explicitly typed one (o.Repo from -r, o.Label from -l)
// still applies — the reader asked for that, and can drop it.
//
// The drop lives HERE rather than in each caller, which would leave every new
// one free to forget it; a read whose whole point is "nothing you did not ask
// for may hide this" must not depend on its callers opting in.
//
// Ordering is by the band's own instant ascending, so the longest-overdue task
// leads; a same-instant tie (every bare-day due lands on 23:59:59) breaks by the
// index's canonical lane -> priority -> id order. See sortByDate.
func (r *ReadRun) Due(o QueryOpts) (DueSummary, error) {
	idx, err := r.board()
	if err != nil {
		return DueSummary{}, err
	}
	return r.a.dueIn(idx, o), nil
}

// dueIn is Due over a snapshot the caller already holds.
func (a *App) dueIn(idx *core.Index, o QueryOpts) DueSummary {
	o.ScopeRepo = ""
	doneIDs := a.doneSet(idx)
	now, loc := a.Clock.Now(), a.loc()
	lanes := a.startLanes()
	var sum DueSummary
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Undated() || !o.matchRevisit(t) {
			continue
		}
		var band *[]ListItem
		switch core.DueRaised(t, now, loc, lanes.DueSkip) {
		case core.DueOverdue:
			band = &sum.Overdue
		case core.DueToday:
			band = &sum.Today
		default:
			if !core.StartPassed(t, now, loc, lanes) {
				continue
			}
			band = &sum.StartPassed
		}
		actionable, blockedBy := a.factsFor(idx, t, doneIDs, now)
		*band = append(*band, ListItem{Task: *t, Actionable: actionable, BlockedBy: blockedBy})
	}
	canon := core.TaskOrder(a.Cfg.Lanes)
	sortByDate(sum.Overdue, dueField, canon)
	sortByDate(sum.Today, dueField, canon)
	sortByDate(sum.StartPassed, startField, canon)
	return sum
}

// sortByDate orders one band by the date it is about: earliest instant first, so
// the longest-overdue task leads. canon is what makes the comparator a TOTAL
// order, and it is the whole reason this is a named function rather than a
// closure: parseDueAt pins a bare-day due to that day's 23:59:59, so every task
// promised for the same day carries a byte-identical instant and compares EQUAL
// on the primary key. Their order used to be decided by nothing but sort.SliceStable's stability re-
// emitting core.Canonicalize's index order — an invisible dependency that a
// literal reading of Go's "prefer slices.SortFunc over sort.Slice" advice
// silently breaks: swapping the call scrambled brief's overdue band from its
// first row with the test suite still green. Tiebreaking on the same order the
// index already carries reproduces that band from ANY algorithm, so it is the
// tiebreak, not the stability, that holds it.
func sortByDate(items []ListItem, field dateField, canon func(a, b *core.Task) int) {
	sort.SliceStable(items, func(i, j int) bool {
		if c := field.of(&items[i].Task).Compare(*field.of(&items[j].Task)); c != 0 {
			return c < 0
		}
		return canon(&items[i].Task, &items[j].Task) < 0
	})
}
