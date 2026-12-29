package core

import (
	"fmt"
	"strings"
)

// ReadyBlockedProblems reports each task parked in an actionable (next) lane
// while a dependency is still unsatisfied. Such a task is a contradiction the
// board cannot see from either side alone: its lane says "startable now", but
// `furrow next` will never hand it out (Actionable refuses a task with an
// unsatisfied dep), so it sits invisible in exactly the place the operator
// expects everything to be workable. `brief` shows the same set as `blocked` —
// a read-side view for the session that runs `brief`; this is the always-on
// (hook/CI) twin that makes the state a finding, not a glance.
//
// An ERROR, not a warn: one of the two fields is simply wrong — either the
// lane (the work is not startable; move it back) or the dep edge (the work IS
// startable; drop the dep). Unsatisfied means exactly what Actionable means:
// the dep id is not in doneIDs, so an unknown dep counts too (Validate's
// dep-missing reports the missing id itself; this rule reports the lane
// contradiction it causes). One finding per task, naming every unsatisfied dep
// — the remedy is per-task, not per-edge. Which lanes are "actionable" is the
// caller's vocabulary ([next].lanes), never core's — as is which lanes are
// terminal, which the message uses to split the deps by KIND of blockage: a
// dep that is merely open resolves by waiting (someone is doing it), but a dep
// PARKED in a terminal non-done lane (icebox, waiting) will never complete on
// its own, so "wait" is not among its remedies — unpark it, drop the edge, or
// park this task too. One code for both: the lane contradiction is the same
// defect; only the way out differs, and the message is where remedies live.
func ReadyBlockedProblems(idx *Index, nextLanes, terminal, doneIDs map[string]bool) []Problem {
	var out []Problem
	for _, b := range FindReadyBlocked(idx, nextLanes, terminal, doneIDs) {
		var open, parked []string
		for _, d := range b.Deps {
			if d.Parked {
				parked = append(parked, fmt.Sprintf("%s (parked in %s)", d.ID, d.Lane))
				continue
			}
			open = append(open, d.ID)
		}
		msg := fmt.Sprintf(
			"task is in actionable lane %q but dep(s) %s are not done — `furrow next` will never hand it out; move it back or drop the dep",
			b.Lane, strings.Join(open, ", "))
		if len(parked) > 0 {
			msg = fmt.Sprintf(
				"task is in actionable lane %q but dep(s) %s are not done — and a PARKED dep never completes on its own: unpark it, drop the edge (`furrow set %s --rm-dep <dep>`), or park this task too",
				b.Lane, strings.Join(append(open, parked...), ", "), b.ID)
		}
		out = append(out, Problem{SevError, "ready-blocked", b.ID, msg})
	}
	sortProblems(out)
	return out
}

// ReadyBlocked is a task in an actionable lane and its deps that are not done,
// in the order the task lists them.
type ReadyBlocked struct {
	ID, Lane string
	Deps     []OpenDep
}

// OpenDep is a dep that is not done. Lane is "" for an id that names no task on
// the board, and Parked says that Lane is terminal.
type OpenDep struct {
	ID, Lane string
	Parked   bool
}

// FindReadyBlocked is the state ReadyBlockedProblems reports, in the index's
// order.
func FindReadyBlocked(idx *Index, nextLanes, terminal, doneIDs map[string]bool) []ReadyBlocked {
	laneOf := idx.laneByID()
	var out []ReadyBlocked
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !nextLanes[t.Lane] {
			continue
		}
		if deps := openDeps(t, laneOf, terminal, doneIDs); len(deps) > 0 {
			out = append(out, ReadyBlocked{ID: t.ID, Lane: t.Lane, Deps: deps})
		}
	}
	return out
}

// openDeps is t's deps that are not done, in the order t lists them.
func openDeps(t *Task, laneOf map[string]string, terminal, doneIDs map[string]bool) []OpenDep {
	var out []OpenDep
	for _, dep := range t.Deps {
		if !doneIDs[dep] {
			lane := laneOf[dep]
			out = append(out, OpenDep{ID: dep, Lane: lane, Parked: terminal[lane]})
		}
	}
	return out
}

// laneByID is the lane of every task on the board.
func (idx *Index) laneByID() map[string]string {
	laneOf := make(map[string]string, len(idx.Tasks))
	for i := range idx.Tasks {
		laneOf[idx.Tasks[i].ID] = idx.Tasks[i].Lane
	}
	return laneOf
}
