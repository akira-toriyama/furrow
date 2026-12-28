package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// StrayLanes lists, sorted, the lanes that the board's tasks and its epics are
// in and its config.toml does not name: what lint reports as unknown-lane and
// epic-unknown-lane. A read prints such a lane as it is, so `furrow schema` adds
// it to the values a lane can be, where a schema of the configured lanes alone
// would refuse a row the read printed. archive/ counts where it loads, as
// `ls --archived` prints its tasks; an epic is never archived. The error is the
// hot store's, which the reads cannot load either.
func (a *App) StrayLanes() (tasks, epics []string, err error) {
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	all := idx.Tasks
	if arc := a.archiveIndex(); arc != nil {
		all = append(slices.Clip(all), arc.Tasks...)
	}
	for _, t := range all {
		if !slices.Contains(a.Cfg.Lanes, t.Lane) && !slices.Contains(tasks, t.Lane) {
			tasks = append(tasks, t.Lane)
		}
	}
	es, err := a.Store.LoadEpics()
	if err != nil {
		return nil, nil, err
	}
	lanes := a.EpicLanes().Order
	for _, e := range es {
		if !slices.Contains(lanes, e.Lane) && !slices.Contains(epics, e.Lane) {
			epics = append(epics, e.Lane)
		}
	}
	slices.Sort(tasks)
	slices.Sort(epics)
	return tasks, epics, nil
}

// droppedLaneNotes is what a config write that takes a lane out of
// [lanes].order or [epic.lanes].order says about the tasks and the epics still
// in it: they stay there, and `next` lists none of them. Only the lanes this
// write drops count, so what was in no lane before is lint's to report, as ever.
// The write is not refused: the lane can go first and its tasks after it.
//
// A board that cannot be read still takes the write, as in limitChangeNotes.
func (a *App) droppedLaneNotes(next *config.Config) []string {
	gone := func(was, is []string) []string {
		return slices.DeleteFunc(slices.Clone(was), func(l string) bool { return slices.Contains(is, l) })
	}
	lanes, epicLanes := gone(a.Cfg.Lanes, next.Lanes), gone(a.EpicLanes().Order, next.EpicLanes.Order)
	if len(lanes)+len(epicLanes) == 0 {
		return nil
	}
	idx, err := a.load()
	var epics []core.Epic
	if err == nil {
		epics, err = a.Store.LoadEpics()
	}
	if err != nil {
		return []string{fmt.Sprintf("the board could not be read (%v), so what is still in the dropped lane is not counted", err)}
	}
	var out []string
	inLane, strays := map[string]int{}, 0
	for _, t := range idx.Tasks {
		switch {
		case slices.Contains(lanes, t.Lane):
			inLane[t.Lane]++
		case !slices.Contains(next.Lanes, t.Lane):
			strays++
		}
	}
	if n, in := stillIn(lanes, inLane); n > 0 {
		note := fmt.Sprintf("%d task(s) are still in %s, no lane of the board any more — `furrow move --all-repos -q is:unlaned <lane> --yes` moves them", n, in)
		if strays > 0 {
			note += fmt.Sprintf(", and the %d task(s) that were in no lane before", strays)
		}
		out = append(out, note)
	}
	inLane = map[string]int{}
	var ids []string
	for _, e := range epics {
		if slices.Contains(epicLanes, e.Lane) {
			inLane[e.Lane]++
			ids = append(ids, e.ID)
		}
	}
	if n, in := stillIn(epicLanes, inLane); n > 0 {
		out = append(out, fmt.Sprintf("%d epic(s) are still in %s, no epic lane of the board any more — `furrow epic move %s <lane>` moves them", n, in, strings.Join(ids, " ")))
	}
	return out
}

// stillIn counts what byLane holds, and names its lanes in the order of lanes.
func stillIn(lanes []string, byLane map[string]int) (n int, in string) {
	var names []string
	for _, l := range lanes {
		if byLane[l] > 0 {
			n += byLane[l]
			names = append(names, fmt.Sprintf("%q", l))
		}
	}
	return n, strings.Join(names, ", ")
}
