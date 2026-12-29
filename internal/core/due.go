package core

import (
	"fmt"
	"strings"
	"time"
)

// The due stamp — "this is to be finished by then" — and the findings it raises.
//
// Two things follow from what a deadline is, and they shape everything here:
//
//   - It passes whether or not anybody is working the task. So the signal has to
//     fire where a session already looks (brief) and be checked board-wide (lint),
//     never only inside the active epic's focus — the operational tasks that carry
//     dates are exactly the ones parked outside it. The day to look at a task
//     again, or to begin it, is another date: its start (start.go).
//   - It is an INSTANT, not a day. "after 10:30" was the case that asked for the
//     field. A date-only input is bound to the END of its day by the write path
//     (app.parseDueAt), so a task promised for the 4th is not overdue at 00:01 on
//     the 4th.

// TimeLayout is how furrow renders a stored (UTC) timestamp for a human: local
// wall clock plus the offset that disambiguates it. One layout, shared by the
// CLI's detail views and by the due findings below, so the date in a lint
// message reads exactly like the date in `furrow show`.
const TimeLayout = "2006-01-02 15:04 -07:00"

// The states a due stamp can be in relative to a given instant. Strings, not an
// enum, because they are also the two lint codes' suffixes and read as
// themselves in prose.
const (
	DueNone    = ""        // no due stamp
	DueLater   = "later"   // promised for a future day
	DueToday   = "today"   // falls on now's calendar day, still ahead
	DueOverdue = "overdue" // the instant has passed
)

// DueStateOf classifies a task's due stamp against now. "Today" is the calendar
// day BOTH instants fall on when read in loc — the OPERATOR's zone, passed in
// rather than taken from now, because furrow's production clock is UTC (see
// core.SystemClock): reading the day off the clock would tell a JST operator on
// the morning of the 4th that a task due that evening is not due today, which is
// the exact miss the field exists to prevent. A nil loc means UTC (time's own
// default), never a silent time.Local — core is pure and must not read process
// state. Overdue wins over today: a stamp that has passed is overdue even though
// it is still the same day.
func DueStateOf(t *Task, now time.Time, loc *time.Location) string {
	if t.Due == nil {
		return DueNone
	}
	if t.Due.Before(now) {
		return DueOverdue
	}
	if loc == nil {
		loc = time.UTC
	}
	ny, nm, nd := now.In(loc).Date()
	dy, dm, dd := t.Due.In(loc).Date()
	if ny == dy && nm == dm && nd == dd {
		return DueToday
	}
	return DueLater
}

// DueRaised is the due warning t gets at now: DueOverdue, DueToday, or DueNone
// for a date still to come, no date, and a lane in skipLanes (DueProblems' set).
// The ONE answer to "does its deadline warn?": lint and brief's band report by
// it, and a start that has passed is reported only where it says no
// (StartPassed).
func DueRaised(t *Task, now time.Time, loc *time.Location, skipLanes map[string]bool) string {
	if skipLanes[t.Lane] {
		return DueNone
	}
	if state := DueStateOf(t, now, loc); state == DueOverdue || state == DueToday {
		return state
	}
	return DueNone
}

// formatDue renders a due stamp in loc, the same way `furrow show` prints a
// timestamp. Empty for a task with no date, so a caller can append it
// unconditionally.
func formatDue(t *Task, loc *time.Location) string {
	return formatDate(t.Due, loc)
}

// formatDate is one date as every finding here prints it, "" for none.
func formatDate(d *time.Time, loc *time.Location) string {
	if d == nil {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	return d.In(loc).Format(TimeLayout)
}

// DueProblems reports the tasks whose promised day has arrived (`due-today`)
// or passed (`due-overdue`), both warns. It is deliberately board-wide — no
// epic scope, no `next` lane filter — because the work that carries a date is
// usually parked outside the focus: the case this exists for was a task in
// `waiting`, in an epic nobody had activated, where `next` never looks.
//
// Overdue ships as a warn: it is the one finding that turns up with no write —
// a promised instant passes — so as an error (its level until v11) it made
// "exit 2" stop meaning "someone broke the board", and every gate excluded it
// by hand. A board that wants the red back says so in one line
// ([lint.severity] due-overdue = "error"). The way out of the finding is the
// date itself — push it (`furrow set <id> --due +1d`) or clear it
// (`--clear-due`), both of which say something true about the promise. A repeating task cannot drop its date and keep its rule
// (`--clear-due` alone is exit 2: e-j658 decision F), so its remedy names the
// clear that works, ending the series in the same write.
//
// skipLanes are the lanes where a date raises nothing: the done lane (the promise
// is settled) plus the configured parked lanes ([due].ignore_lanes, by
// default "icebox" and "bin"). Terminal lanes as a class are deliberately NOT skipped — a board may
// mark `waiting` terminal, and a waiting task's deadline still runs.
//
// terminal is the caller's lane vocabulary (as in ReadyBlockedProblems) and only
// shapes the REMEDY: a task parked in a terminal lane is not being worked, so what
// is late there is whatever it waits for, and "do it" is the one remedy that is
// wrong. The same overdue state in an open lane offers the work itself. Closing is
// named in both — a finished wait is closed from where it sits.
func DueProblems(idx *Index, now time.Time, loc *time.Location, skipLanes, terminal map[string]bool) []Problem {
	var out []Problem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		switch DueRaised(t, now, loc, skipLanes) {
		case DueOverdue:
			drop := "drop it (`--clear-due`)"
			if t.Repeat != "" {
				drop = "end the series (`--clear-repeat --clear-due`)"
			}
			msg := fmt.Sprintf(
				"due %s has passed — do it, close it (`furrow done %s`), or push the date (`furrow set %s --due +1d`) / %s",
				formatDue(t, loc), t.ID, t.ID, drop)
			if terminal[t.Lane] {
				msg = fmt.Sprintf(
					"due %s has passed with the task still parked in %q, so what it waits for is late — chase or escalate, close it (`furrow done %s`), or push the date (`furrow set %s --due +1d`) / %s",
					formatDue(t, loc), t.Lane, t.ID, t.ID, drop)
			}
			out = append(out, Problem{SevWarn, "due-overdue", t.ID, msg})
		case DueToday:
			out = append(out, Problem{SevWarn, "due-today", t.ID, fmt.Sprintf(
				"due today, %s", formatDue(t, loc))})
		}
	}
	sortProblems(out)
	return out
}

// DueInversionProblems reports each dated task that waits on a dependency
// promised for a LATER instant than its own due (`due-inversion`, warn): the
// task cannot close before the dep it waits on, so its date is broken on paper
// before any work is late. One finding per task, naming every inverted dep with
// its date — the remedy is per task (re-date one side, or drop the edge).
// skipLanes is the set DueProblems takes, applied to BOTH ends of the edge: a
// date in the done lane or a parked lane is not a live promise, and a parked dep
// is already the finding of ready-blocked or dep-parked. A dep with no date is
// silent here — nothing says when it lands, so nothing contradicts. The seed of
// the board at akira-toriyama/furrow-usage-example carried one such edge
// (t-fejrz → t-ehf4f) until a rebuild found it by hand; this is the check that
// would have said so.
func DueInversionProblems(idx *Index, loc *time.Location, skipLanes map[string]bool) []Problem {
	byID := idx.TasksByID()
	var out []Problem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Due == nil || skipLanes[t.Lane] {
			continue
		}
		var later, laterIDs []string
		for _, dep := range t.Deps {
			d, ok := byID[dep]
			if !ok || d.Due == nil || skipLanes[d.Lane] || !d.Due.After(*t.Due) {
				continue
			}
			later = append(later, fmt.Sprintf("%s (due %s)", d.ID, formatDue(d, loc)))
			laterIDs = append(laterIDs, d.ID)
		}
		if len(later) == 0 {
			continue
		}
		// The remedy names the dep (the ids are known); `<dep>` was a literal
		// the reader had to fill from the sentence before it.
		out = append(out, Problem{SevWarn, "due-inversion", t.ID, fmt.Sprintf(
			"due %s, but it waits on %s, promised later — a task cannot close before the dep it waits on: re-date one side (`furrow set %s --due <date>`) or drop the edge (`furrow set %s --rm-dep %s`)",
			formatDue(t, loc), strings.Join(later, ", "), t.ID, t.ID, strings.Join(laterIDs, ","))})
	}
	sortProblems(out)
	return out
}
