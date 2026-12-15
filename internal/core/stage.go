package core

// DepStages answers "in which round can each of these tasks start?" from the
// dep edges among them. A task with no unfinished dep is in stage 0; any other
// is one stage after the latest of its unfinished deps. A lane is not read: a
// task in a lane `next` never hands out still has stage 0 when nothing it
// waits on is unfinished, since "may it start" and "is it being handed out"
// are different questions (the second is the app's `actionable`).
//
// tasks is the group being staged — an epic's members that are neither done nor
// parked. An unfinished dep OUTSIDE the group counts as one stage, however
// long its own chain is: it keeps a task that cannot start out of stage 0,
// and the numbers stay the group's own order, so a write to another epic, or
// to a parked member, never renumbers this one. A dep the board does not hold
// counts the same way, which is how `blocked_by` reads it. So the stages in
// use are consecutive: a stage above 1 always has the one before it.
//
// The map holds every task that is not in done. ok is false, and the map nil,
// when the group's own edges hold a dep cycle: no stage is a true answer
// there, and `furrow lint` reports the cycle (dep-cycle). A cycle that runs
// through a task outside the group is not seen here; lint reports that too.
func DepStages(tasks []Task, done map[string]bool) (stages map[string]int, ok bool) {
	byID := make(map[string]*Task, len(tasks))
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	const visiting = -1
	memo := make(map[string]int, len(tasks))
	var stageOf func(t *Task) (int, bool)
	stageOf = func(t *Task) (int, bool) {
		if s, seen := memo[t.ID]; seen {
			return s, s != visiting
		}
		memo[t.ID] = visiting
		stage := 0
		for _, d := range t.Deps {
			if done[d] {
				continue
			}
			s := 0 // outside the group, or not on the board
			if dep := byID[d]; dep != nil {
				var acyclic bool
				if s, acyclic = stageOf(dep); !acyclic {
					return 0, false
				}
			}
			stage = max(stage, s+1)
		}
		memo[t.ID] = stage
		return stage, true
	}
	stages = make(map[string]int, len(tasks))
	for i := range tasks {
		if done[tasks[i].ID] {
			continue
		}
		s, acyclic := stageOf(&tasks[i])
		if !acyclic {
			return nil, false
		}
		stages[tasks[i].ID] = s
	}
	return stages, true
}
