package core

import (
	"fmt"
	"strings"
)

// ParkedDepProblems reports each open task that waits on a PARKED dep
// (`dep-parked`, warn): a dep in a terminal lane that is not the done lane, as
// OpenDep.Parked reads it. `furrow next` hands out nothing from such a lane, so
// the dep stays unfinished until somebody moves or closes it. Nothing else says
// so: a lane outside `next` is the right place for a task with an unfinished
// dep, and only a refused move out of it (ready-blocked) would name the dep.
//
// A warn, because the wait can be on purpose: a dep in `waiting` may still close
// from where it sits. One finding per task, naming every parked dep and no
// other. Two kinds of task are left out: one in an actionable lane, whose
// ready-blocked error names its parked deps already, and one in a terminal lane,
// which is parked itself.
//
// dropped is the lanes for what will not be done ([epic].dropped_task_lanes). It
// shapes the remedy alone: only a dep in another parked lane is offered the way
// back to an open one.
func ParkedDepProblems(idx *Index, nextLanes, terminal, dropped, doneIDs map[string]bool) []Problem {
	laneOf := idx.laneByID()
	var out []Problem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if nextLanes[t.Lane] || terminal[t.Lane] {
			continue
		}
		var named, gone, shelved []string
		for _, d := range openDeps(t, laneOf, terminal, doneIDs) {
			if !d.Parked {
				continue
			}
			named = append(named, fmt.Sprintf("%s (parked in %s)", d.ID, d.Lane))
			if dropped[d.Lane] {
				gone = append(gone, d.ID)
			} else {
				shelved = append(shelved, d.ID)
			}
		}
		if len(named) == 0 {
			continue
		}
		rmDep := func(ids []string) string {
			return fmt.Sprintf("`furrow set %s --rm-dep %s`", t.ID, strings.Join(ids, ","))
		}
		var ways []string
		if len(gone) > 0 {
			dep := "dep"
			if len(gone) > 1 {
				dep = "deps"
			}
			ways = append(ways, fmt.Sprintf("drop the %s on %s, which will not be done (%s)", dep,
				strings.Join(gone, ", "), rmDep(gone)))
		}
		if len(shelved) > 0 {
			it, dep, needs := "it", "dep", "needs it"
			if len(shelved) > 1 {
				it, dep, needs = "they", "deps", "needs them"
			}
			ways = append(ways, fmt.Sprintf("move %s back to an open lane once %s can go on (`furrow move %s <lane>`), or drop the %s if the work no longer %s (%s)",
				strings.Join(shelved, ", "), it, strings.Join(shelved, " "), dep, needs, rmDep(shelved)))
		}
		out = append(out, Problem{SevWarn, "dep-parked", t.ID, fmt.Sprintf(
			"waits on %s, and a parked dep never completes on its own — %s",
			strings.Join(named, ", "), strings.Join(ways, "; "))})
	}
	sortProblems(out)
	return out
}
