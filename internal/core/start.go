package core

import (
	"fmt"
	"strings"
	"time"
)

// The start stamp — "not to be begun before then" — and the finding it raises
// once its day has come. Until then it is `next` that reads it (app.heldByStart).

// StartLanes is the board's lane vocabulary as the start finding reads it.
type StartLanes struct {
	Skip    map[string]bool // lanes where a start date says nothing: the done lane and [start].ignore_lanes
	DueSkip map[string]bool // DueProblems' skipLanes, which decide whether the deadline warns instead
	// The rest only shape the remedy: Terminal and Next as the config has them,
	// and Begun, the lane a task goes to when work on it begins — one `next` reads
	// where a start says nothing — or "" on a board that has none.
	Terminal map[string]bool
	Next     map[string]bool
	Begun    string
}

// StartPassed reports whether t is to be warned about for its start: the day has
// come, and t still sits in a lane where a start is read. A task whose deadline
// warns too (DueRaised) is not: the two are answered by the same look at the
// task, and the deadline is the one that costs something. It is the deadline's
// warning that counts, not its date, so an arrived due in a lane [due] ignores
// leaves the start to speak.
func StartPassed(t *Task, now time.Time, loc *time.Location, lanes StartLanes) bool {
	return t.Start != nil && !t.StartAhead(now) && !lanes.Skip[t.Lane] &&
		DueRaised(t, now, loc, lanes.DueSkip) == DueNone
}

// StartProblems reports the tasks whose start has passed with nobody having begun
// them (`start-passed`, warn), as board-wide as DueProblems and for its reason: a
// task put off to a day is usually parked outside the focus, and that day is the
// only thing that brings it back.
//
// There is no finding for "today", as there is for a due: a bare start binds the
// first instant of its day, so the day itself is already past it.
//
// The finding stays until somebody answers it, so the message carries the
// answers, each a command that runs as printed. Which ones are true depends on
// why the task still sits there:
//
//   - a dep is not done: beginning it is not on offer, so the deps are named;
//   - it is parked in a terminal lane: the day was one to look at it;
//   - otherwise it can begin. In a lane `next` reads, the date has done its work,
//     and the message says that dropping it costs nothing.
//
// A series that runs on start dates alone cannot drop its start and keep its rule
// (`--clear-start` is exit 2), so it is offered the close, and the clear that ends
// the series. doneIDs is the tasks in the done lane.
func StartProblems(idx *Index, now time.Time, loc *time.Location, lanes StartLanes, doneIDs map[string]bool) []Problem {
	var out []Problem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !StartPassed(t, now, loc, lanes) {
			continue
		}
		out = append(out, Problem{SevWarn, "start-passed", t.ID,
			fmt.Sprintf("start %s has passed", formatDate(t.Start, loc)) + startRemedy(t, now, loc, lanes, doneIDs)})
	}
	sortProblems(out)
	return out
}

func startRemedy(t *Task, now time.Time, loc *time.Location, lanes StartLanes, doneIDs map[string]bool) string {
	set := "`furrow set " + t.ID
	push := "push the date (" + set + " --start +1d`)"
	// What `--start +1d` would write. A start after its due is refused, so where
	// the deadline comes first the push has to carry both.
	if t.Due != nil && t.Due.Before(now.Add(24*time.Hour)) {
		push = fmt.Sprintf("push both dates, since its due is %s (%s --start +1d --due +1d`)", formatDue(t, loc), set)
	}
	var open []string
	for _, dep := range t.Deps {
		if !doneIDs[dep] {
			open = append(open, dep)
		}
	}
	if len(open) > 0 {
		return fmt.Sprintf(" while the task still waits on %s — %s, or drop the dep (%s --rm-dep %s`)",
			strings.Join(open, ", "), push, set, strings.Join(open, ","))
	}
	closing := "close it (`furrow done " + t.ID + "`)"
	drop := "drop it (" + set + " --clear-start`)"
	series := t.Repeat != "" && t.Due == nil
	if series {
		drop = "end the series (" + set + " --clear-repeat --clear-start`)"
	}
	switch {
	case lanes.Terminal[t.Lane]:
		return fmt.Sprintf(" with the task still parked in %q — see how it stands, then %s, %s, or %s", t.Lane, closing, push, drop)
	case series:
		return fmt.Sprintf(" — do it and %s, %s, or %s", closing, push, drop)
	}
	begin := "begin it"
	if lanes.Begun != "" {
		begin += " (`furrow move " + t.ID + " " + ShellQuote(lanes.Begun) + "`)"
	}
	remedy := fmt.Sprintf(" — %s, %s, or %s", begin, push, drop)
	if lanes.Next[t.Lane] {
		remedy += fmt.Sprintf(": a start that has passed holds nothing back, so a task queued in %q no longer needs it", t.Lane)
	}
	return remedy
}
