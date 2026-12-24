package app

import (
	"slices"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epicMembers is what every epic's members add up to, from one snapshot of the
// board: each epic's roll-up and its repos. Every read of an epic's progress,
// signals or member repos takes both from here, so none of them counts other
// members than the next one does.
type epicMembers struct {
	stats map[string]epicStats
	repos map[string]core.EpicRepos
}

// boardMembers is epicMembers of the tasks on the board alone.
func (a *App) boardMembers(idx *core.Index, now time.Time) epicMembers {
	return epicMembers{stats: a.epicMemberStats(idx, a.doneSet(idx), now), repos: a.epicRepos(idx)}
}

// membersIn computes epicMembers over the caller's snapshot, the archived
// members that count included.
func (a *App) membersIn(idx *core.Index, epics []core.Epic, now time.Time) epicMembers {
	in := a.boardMembers(idx, now)
	archived := a.archivedMembers(idx, epics)
	if len(archived) == 0 {
		return in
	}
	for i := range archived {
		s := in.stats[archived[i].Epic]
		s.Total++
		s.Done++
		s.Archived++
		in.stats[archived[i].Epic] = s
	}
	in.repos = core.DeriveEpicRepos(slices.Concat(idx.Tasks, archived), a.noSlotLanes())
	return in
}

// archivedMembers is the archived tasks that count as members beside the
// board's: those of an epic that is or was active, is still to be closed, and
// has no task left on the board, the dropped ones aside. `furrow archive` takes
// done tasks by age, so an epic nobody closed loses its members one by one, and
// with the last of them went its repos and its epic-all-done: `next` and `brief`
// said that no epic was active while it held the active lane (t-s9w3).
//
// An epic never activated is a plan not begun, and is left as empty as it is:
// the archive is a second store as large as the board, and a board that plans
// ahead would have it read by every read of its epics. A standing epic is left
// out as epic-all-done leaves it out: a drained inbox is its resting state.
//
// Best effort (archiveIndex): an archive that cannot be read is lint's to
// report, and must not fail a read of the board.
func (a *App) archivedMembers(idx *core.Index, epics []core.Epic) []core.Task {
	lanes := a.EpicLanes()
	bare := map[string]bool{}
	for i := range epics {
		e := &epics[i]
		if e.IsActive(lanes) || e.Activated != nil && e.IsOpen(lanes) && !e.IsStanding(lanes) {
			bare[e.ID] = true
		}
	}
	for i := range idx.Tasks {
		if t := &idx.Tasks[i]; !a.Cfg.EpicDroppedTaskLanes[t.Lane] {
			delete(bare, t.Epic)
		}
	}
	if len(bare) == 0 {
		return nil
	}
	arc := a.archiveIndex()
	if arc == nil {
		return nil
	}
	return slices.DeleteFunc(arc.Tasks, func(t core.Task) bool { return !bare[t.Epic] || t.Lane != a.Cfg.DoneLane })
}
