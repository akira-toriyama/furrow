package app

import (
	"maps"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// noSlotLanes is the task lanes whose members take no repo slot for their
// epic: the done lane (structural — finished work uses no repo) plus the
// board's [epic].ignore_task_lanes, the shelved, and [epic].dropped_task_lanes,
// the dropped. Terminal lanes as a CLASS are not passed over: `waiting` is
// terminal on the shipped config, and a waiting task is work still in progress.
func (a *App) noSlotLanes() map[string]bool {
	skip := map[string]bool{a.Cfg.DoneLane: true}
	maps.Copy(skip, a.Cfg.EpicIgnoreTaskLanes)
	maps.Copy(skip, a.Cfg.EpicDroppedTaskLanes)
	return skip
}

// epicRepos derives every epic's two repo sets from the task index
// (core.EpicRepos says which question each answers). Nothing keeps the
// result: every read computes it from the snapshot its other answers come
// from, so an epic's repos cannot disagree with the tasks beside them.
//
// It is for the questions about Slot, which an archived task never takes. Member
// has archived tasks to count, and is membersIn's to answer.
func (a *App) epicRepos(idx *core.Index) map[string]core.EpicRepos {
	return core.DeriveEpicRepos(idx.Tasks, a.noSlotLanes())
}

// epicsAndMembers reads the epics and what their members add up to: the pair
// every answer about which epic can open needs.
func (a *App) epicsAndMembers() ([]core.Epic, epicMembers, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, epicMembers{}, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, epicMembers{}, err
	}
	return epics, a.membersIn(idx, epics, a.Clock.Now()), nil
}

// EpicsRead is the board's epics and their members as ONE read found them, for
// the questions a move's output asks one after another: the declared
// successor, the previous epic, what a plan leaves uncovered. They are
// questions about one state, and an epic's repos take the whole index to
// answer — asked of the App one by one, each read the board again, and `epic
// done` took 0.7 s longer on a board of 1.5k tasks.
//
// Best-effort throughout: a read that failed answers every question with
// "nothing to suggest", because a suggestion must not fail the move it rides
// on.
type EpicsRead struct {
	lanes   core.EpicLanes
	epics   []core.Epic
	members epicMembers
	moved   map[string]bool // the epics the command named, no answer to where it leaves to
	limit   int             // [epic].max_active_per_repo
	ok      bool
}

// ReadEpics reads the board for the suggestion queries. Take it AFTER the
// write the suggestions are about, and hand it the epics that write moved. The
// repos an epic belonged to as it left are EpicMoved.MemberRepos: a read of the
// board it closed on no longer counts its archived tasks. And none of them is
// another's previous epic.
func (a *App) ReadEpics(moved ...EpicMoved) *EpicsRead {
	epics, members, err := a.epicsAndMembers()
	together := make(map[string]bool, len(moved))
	for _, m := range moved {
		together[m.After.ID] = true
		if err == nil && len(m.MemberRepos) > 0 {
			members.repos[m.After.ID] = core.EpicRepos{Slot: members.repos[m.After.ID].Slot, Member: m.MemberRepos}
		}
	}
	return &EpicsRead{lanes: a.EpicLanes(), epics: epics, members: members, moved: together, limit: a.Cfg.EpicMaxActivePerRepo, ok: err == nil}
}
