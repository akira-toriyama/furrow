package app

import "slices"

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
