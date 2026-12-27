package core

import (
	"fmt"
	"time"
)

// StaleDepProblems reports each task nobody has written to since a dependency
// of it finished: a task X outside the skip lanes with a dep D in the done lane
// whose Closed time is strictly after X.Updated. D finishing is the event X
// waited for, and what D delivered can change X — unblock it, narrow it, or
// make it unnecessary — so until someone goes back to X, its text may describe
// a state that has since changed. That interval is the "reconcile gap" the
// code's name refers to, and the check is the backstop for the tasks nobody
// went back to. It assumes nothing about what a dep stands for on the board:
// any edge counts, and the remedy is the same for all of them.
//
// Each dep is read by itself, because what one delivered can change X while
// another is still open. revisit's `dep-done` says that X is free, so it waits
// for the last one. The check is also time-gated, so that it stays quiet: a
// task that WAS updated after its dep closed does not warn, and
// any furrow write to the task clears the warning. A warn, never an error — a
// task not yet re-read is advisory, not a broken invariant.
//
// Tasks in a `skip` lane are left out: there is nothing to re-read in
// finished or parked work, so the caller passes the terminal lanes — minus the
// parked lanes the board asked revisit to keep reading ([revisit].watch_lanes),
// where a dep closing is the very event the task was parked for. A done dep with no Closed stamp is skipped too —
// without a timestamp there is no gap to measure (a legacy/hand-edited done task
// is the only way that arises). Only edges to ids in doneIDs are considered, so
// an unknown or not-yet-done dep contributes nothing (Validate reports unknown
// deps separately). Findings are one per (task, stale dep), matching Validate's
// per-dep style, in a deterministic order (by task id, then message).
func StaleDepProblems(idx *Index, skip, doneIDs map[string]bool) []Problem {
	gaps := StaleDeps(idx, skip, doneIDs)
	var out []Problem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		for _, d := range gaps[t.ID] {
			out = append(out, Problem{SevWarn, "reconcile-gap", t.ID, fmt.Sprintf(
				"dep %s closed after this task's last update — re-read this task against it, then say what changed (`furrow note %s <text>`), record that nothing did (`furrow reconcile %s`), or close it (`furrow done %s`)",
				d.ID, t.ID, t.ID, t.ID)})
		}
	}
	sortProblems(out)
	return out
}

// StaleDep is one dependency that closed after the task waiting on it was last
// written to: its id and the time it closed.
type StaleDep struct {
	ID     string
	Closed time.Time
}

// StaleDeps is the reconcile gap of every task that has one, keyed by task id:
// the deps StaleDepProblems warns about, in the task's Deps order. It is the
// ONE reading of the rule — lint's warning and `furrow reconcile`, the write
// that answers it, both take it from here, so the command cannot record a gap
// lint would not have reported, nor refuse one it did. A task with no gap has
// no entry.
func StaleDeps(idx *Index, skip, doneIDs map[string]bool) map[string][]StaleDep {
	closedOf := make(map[string]*time.Time, len(idx.Tasks))
	for i := range idx.Tasks {
		closedOf[idx.Tasks[i].ID] = idx.Tasks[i].Closed
	}

	out := map[string][]StaleDep{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if skip[t.Lane] {
			continue
		}
		for _, dep := range t.Deps {
			if !doneIDs[dep] {
				continue
			}
			closed := closedOf[dep]
			if closed == nil {
				continue // no Closed stamp -> no gap to measure
			}
			if closed.After(t.Updated) {
				out[t.ID] = append(out[t.ID], StaleDep{ID: dep, Closed: *closed})
			}
		}
	}
	return out
}
