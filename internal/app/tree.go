package app

import (
	"slices"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The board, grouped by epic. Before v6 this drew a task->task `parent` forest of
// arbitrary depth; measured on the real board, 107 of 108 parent edges pointed at
// a task typed "epic", i.e. the hierarchy WAS epic membership wearing a general
// mechanism. v6 makes that explicit: one level of grouping (epic -> its tasks),
// and a task's internal breakdown lives in its checklist, where the one genuine
// task-under-task edge on that board had no business being either.
//
// Deps are a different relation and stay separate: they form a DAG ACROSS epics —
// a task in one epic can wait on a task in another — so they can never nest, and
// appear as an annotation (BlockedBy) on the node they block.
//
// What an agent actually wants from this is not the drawing but the derived facts,
// so the node carries them: Actionable (nothing is stopping this — the exact
// predicate `furrow next` uses, before its epic scoping) and BlockedBy (what is).

// Progress is an epic's rolled-up member completion — a DERIVED value, never
// stored, so closing a task always yields a current count with no second number to
// reconcile. Done/Total count members in the done lane vs all members, those in
// an [epic].dropped_task_lanes lane left out of both.
//
// There is no recursive variant any more, and none is missing: epics do not nest,
// so "direct members" and "the whole subtree" are the same set. (v5's
// --progress-recursive existed only because containers could contain containers.)
type Progress struct {
	Done  int `json:"finished"`
	Total int `json:"total"`
}

// TreeGroup is one epic with its member tasks — the unit `ls --tree` prints.
type TreeGroup struct {
	// Epic is the epic. Nil for the synthetic trailing group that collects tasks
	// belonging to no epic, or to one that does not exist: they are a lint error,
	// not a fiction to hide, and a tree that dropped them would show fewer tasks
	// than the same flags without --tree.
	Epic *core.Epic
	// Repos is EpicItem.Repos. Zero for the unfiled group.
	Repos core.EpicRepos
	// Active is whether the epic is in the board's active lane, hoisted so a
	// renderer does not have to nil-check the pointer, or hold the board's
	// roles, to answer the question every reader asks first.
	Active bool
	// Progress is the member-completion roll-up over the FULL index, so a read
	// filter that hides some members cannot under-count the epic. Nil for the
	// unfiled group (a count of "not in an epic" is not progress toward anything).
	Progress *Progress
	// Stuck is epicStats.stuck: an epic `next` reads that holds unfinished members
	// and hands out none. It is the state `next` cannot show you (it would just
	// return empty), which is exactly why the group carries it.
	Stuck bool
	// OpenDeps and Waiting are the rest of the epic's `epic ls` row (EpicItem),
	// so the group's JSON is that row plus its tasks rather than a second
	// shape for the same epic. Empty and nil for the unfiled group.
	OpenDeps []string
	Waiting  *EpicWait
	Tasks    []TreeNode
}

// TreeNode is one task inside a group, with the derived facts about whether it
// can be picked up right now and, if not, what is in the way.
type TreeNode struct {
	Task core.Task
	// Actionable is `furrow next`'s task-level predicate: in a next lane, every
	// dep done, no start date ahead. It is deliberately NOT epic-scoped — the ★ means "ready to pick
	// up", and a glyph whose meaning changed with which epic happens to be active
	// would be unreadable. `next` narrows ★ further with its own scope filters
	// (the epic scope, and the repo that works a task), so across the board ★
	// is a superset of what it hands you.
	Actionable bool
	// BlockedBy names the deps that are NOT yet done — what is actually stopping
	// this task. A done dep is history and is left out: the question a reader has
	// in front of a tree is "what is in the way", not "what was".
	BlockedBy []string
}

// Tree groups the tasks matching o by epic. With o.Epic set (`ls --tree -e
// <epic>`), the answer is that one epic's group instead of every group; the
// reference resolves as -e does, and an unknown one is an error, never an
// empty tree.
//
// An epic none of whose tasks match has no group: the tree is the matched tasks
// regrouped, and the headings of every epic the board ever had would bury them.
// The epic o.Epic names keeps its group, empty or not — it is what the reader
// asked about, and its roll-up is an answer.
//
// Groups are ordered as `epic ls` orders its rows (compareEpics), the unfiled
// group last.
//
// o.Limit caps the number of GROUPS, never the tasks — a limit that truncated
// mid-group would silently amputate members from an epic it did show.
func (a *App) Tree(o QueryOpts) ([]TreeGroup, error) {
	limit := o.Limit
	o.Limit = 0 // the limit is on groups, applied after they are built
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	if o.Epic != "" {
		if o.Epic, err = a.resolveEpicIn(o.Epic, epics); err != nil {
			return nil, err
		}
	}
	rootID := o.Epic
	tasks, idx, err := a.listMatched(o)
	if err != nil {
		return nil, err
	}

	doneIDs, now := a.doneSet(idx), a.Clock.Now()

	// members[epicID] preserves the incoming order, so tasks inside a group keep
	// whatever order the query produced (canonical lane->priority->id, or --sort's).
	members := map[string][]core.Task{}
	var unfiled []core.Task
	known := core.EpicsByID(epics)
	for _, t := range tasks {
		// An epic that does not exist (lint's epic-missing) has no group to hold
		// the task, so it is drawn with the unfiled ones rather than dropped.
		if known[t.Epic] == nil {
			unfiled = append(unfiled, t)
			continue
		}
		members[t.Epic] = append(members[t.Epic], t)
	}

	// Roll-ups run over the FULL index, never the filtered set, so `--lane ready` can
	// not make an epic look 1/1 when it is 1/7. The filtered `members` map drives
	// only what the tree DRAWS.
	stats := a.epicMemberStats(idx, doneIDs, now)
	repos := a.epicRepos(idx)
	lanes := a.EpicLanes()

	groups := make([]TreeGroup, 0, len(members)+1)
	for i := range epics {
		e := &epics[i]
		if rootID != "" && e.ID != rootID {
			continue
		}
		if rootID == "" && len(members[e.ID]) == 0 {
			continue
		}
		st := stats[e.ID]
		p := st.progress()
		groups = append(groups, TreeGroup{
			Epic:     e,
			Repos:    repos[e.ID],
			Active:   e.IsActive(lanes),
			Progress: &p,
			Stuck:    st.stuck(e, lanes),
			OpenDeps: openEpicDeps(e, epics, lanes),
			Waiting:  st.waiting(),
			Tasks:    a.treeNodes(idx, members[e.ID], doneIDs, now),
		})
	}
	slices.SortStableFunc(groups, func(x, y TreeGroup) int { return compareEpics(x.Epic, y.Epic, lanes) })

	// The unfiled group is appended LAST and is suppressed when a single epic was
	// requested (`--tree -e <id>` asked about one epic, not about the backlog
	// of unfiled work; -e already filtered the unfiled tasks out).
	if rootID == "" && len(unfiled) > 0 {
		groups = append(groups, TreeGroup{Tasks: a.treeNodes(idx, unfiled, doneIDs, now)})
	}
	if limit > 0 && len(groups) > limit {
		groups = groups[:limit]
	}
	return groups, nil
}

func (a *App) treeNodes(idx *core.Index, tasks []core.Task, doneIDs map[string]bool, now time.Time) []TreeNode {
	out := make([]TreeNode, 0, len(tasks))
	for i := range tasks {
		t := tasks[i]
		actionable, blockedBy := a.factsFor(idx, &t, doneIDs, now)
		out = append(out, TreeNode{Task: t, Actionable: actionable, BlockedBy: blockedBy})
	}
	return out
}

// factsFor computes the per-task facts that the flat `ls` and `ls --tree` both
// surface, kept as ONE definition so the two views can never disagree about a
// task's state:
//
//   - actionable: in a next lane, every dep done and no start date ahead
//     (App.actionable). The ★.
//   - blockedBy: the deps that are NOT done — what is actually in the way (a done
//     dep is history and is left out; always [] not nil).
//
// It is deliberately cheap (no epic lookup): epic-level roll-ups need the member
// index and are computed once per read by epicMemberStats.
func (a *App) factsFor(idx *core.Index, t *core.Task, doneIDs map[string]bool, now time.Time) (actionable bool, blockedBy []string) {
	return a.actionable(idx, t, doneIDs, now), blockedDeps(t, doneIDs)
}

// blockedDeps returns t's deps that are not yet done — the "what is in the way"
// list, always non-nil ([] not nil) so a JSON view emits [] rather than null.
func blockedDeps(t *core.Task, doneIDs map[string]bool) []string {
	out := []string{}
	for _, d := range t.Deps {
		if !doneIDs[d] {
			out = append(out, d)
		}
	}
	return out
}

// epicStats is one epic's member roll-up. Every epic's stats come out of ONE
// pass over the full index (epicMemberStats); the four consumers — progress,
// stuck, waiting, and the revisit signals — used to walk the whole index once
// per epic each, O(epics × tasks), and epicWaiting allocated the due-skip lane
// set on every call.
type epicStats struct {
	Total      int // every member outside the dropped lanes
	Done       int // members in the done lane
	Open       int // members in a non-terminal lane
	Actionable int // open members `furrow next` would hand out
	// Dropped is the members in an [epic].dropped_task_lanes lane, which every
	// other field leaves out. It is what tells an epic whose members were all
	// dropped (all done) from one that never had any (nothing to say): both have
	// a Total of 0.
	Dropped int
	// laneHeld is the open members whose every dep is done, whose start date is
	// not ahead and whose lane is not a next lane: moving the lane is all it
	// takes to make one actionable.
	// Ids, in canonical order.
	laneHeld []string
	// wait is the earliest future due among members parked in a due-tracked
	// terminal lane, before the "no open work" rule is applied; waiting()
	// applies it.
	wait *EpicWait
}

// progress is the done/total roll-up `ls --tree`, `epic ls` and `epic show`
// print. With no nesting there is no subtree to walk, no `seen` set, and no
// cycle to defend against — the flattening is the point of making an epic an
// entity instead of a task.
func (s epicStats) progress() Progress { return Progress{Done: s.Done, Total: s.Total} }

// nextReads reports whether `furrow next` reads the epic: it is in the active
// lane — nextScopeIn's set, without its repo filter.
func nextReads(e *core.Epic, lanes core.EpicLanes) bool { return e.IsActive(lanes) }

// parkedBox reports an epic waiting its turn: open, not read by `next`, and not
// a standing channel. Its members are SUPPOSED to sit unstarted and untouched,
// so the signals that mean "act on this epic now" skip it and them.
func parkedBox(e *core.Epic, lanes core.EpicLanes) bool {
	return e.IsOpen(lanes) && !nextReads(e, lanes) && !e.IsStanding(lanes)
}

// stuck is the state of an epic `furrow next` reads that still holds unfinished
// members and hands out none of them. It is the state next structurally cannot
// show — next would simply return empty, and "empty" reads as "nothing to do".
// Two shapes: open members with none actionable (org-mode's "stuck project"),
// and no open member at all while some sit parked outside the done lane. A
// member in a dropped lane is no unfinished member (epicStats.Dropped).
//
// Not stuck:
//   - an epic next does not read (nextReads). Work nobody can start yet is what
//     a parked epic is for, and the reader of the flag has no move to make.
//   - an epic with NO members (declaring it before filling it is a legitimate
//     first step), or with every member in the done lane or a dropped one
//     (epic-all-done's).
//   - an epic in the STANDING lane, which is the first case again: open
//     members with none actionable (deposits awaiting triage, an `upstream`
//     epic whose members all wait) is its resting state. One moved to the
//     active lane to be worked is read like any other active epic.
//   - a WAITING epic: what remains is parked with a due still ahead, and the
//     date's own surfaces take over once it arrives.
//
// The ONE definition: revisit's epic-stuck and every `stuck` a read prints
// (epic ls / epic show / ls --tree / brief, text and JSON) come from here, so
// the signal and the flag cannot disagree about an epic.
func (s epicStats) stuck(e *core.Epic, lanes core.EpicLanes) bool {
	if !nextReads(e, lanes) || s.Total == 0 || s.Done == s.Total {
		return false
	}
	return s.Actionable == 0 && s.waiting() == nil
}

// noneActionable is open members with not one of them actionable. `next`
// explains its empty focus from this, not from stuck: its note says open tasks
// are in the way, and stuck is also true of an epic whose unfinished members
// all sit in a terminal lane.
func (s epicStats) noneActionable() bool { return s.Open > 0 && s.Actionable == 0 }

// waiting is the EpicWait for an epic; nil when the epic has open (non-terminal)
// work — then it is not merely waiting — or no future-due parked member.
func (s epicStats) waiting() *EpicWait {
	if s.Open > 0 {
		return nil
	}
	return s.wait
}

// EpicWait is the "parked until" state of an epic: every non-terminal member is
// done and at least one member sits in a due-tracked parked lane (a terminal
// lane outside the done lane, the dropped lanes and [due].ignore_lanes —
// `waiting` on the shipped config) with a due still ahead. It names the EARLIEST
// such due and the member carrying it, so a row can say what the epic waits for
// without a second read.
//
// The lane test is dueSkipLanes, not the lane's name: furrow never binds a lane
// name to a meaning, and the board's own due policy already says which parked
// lanes carry a date that counts. A parked member with NO due (or an arrived
// one) never makes an epic wait — nobody could say what it waits for, which is
// exactly the epic that is stuck when next reads it.
type EpicWait struct {
	Until time.Time `json:"until"`
	Task  string    `json:"task"`
}

// epicMemberStats tallies every epic's members in one pass over the full index.
// A same-instant tie for the waiting carrier breaks by task id so it is
// deterministic. An epic with no members is absent from the map; the zero
// epicStats reads as empty, which every consumer treats as "nothing to say".
func (a *App) epicMemberStats(idx *core.Index, doneIDs map[string]bool, now time.Time) map[string]epicStats {
	skip := a.dueSkipLanes()
	out := map[string]epicStats{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Epic == "" {
			continue
		}
		s := out[t.Epic]
		if a.Cfg.EpicDroppedTaskLanes[t.Lane] {
			s.Dropped++
			out[t.Epic] = s
			continue
		}
		s.Total++
		if t.Lane == a.Cfg.DoneLane {
			s.Done++
		}
		if !a.Cfg.IsTerminal(t.Lane) {
			s.Open++
			switch {
			case a.actionable(idx, t, doneIDs, now):
				s.Actionable++
			case idx.Actionable(t, a.Cfg.Terminal, doneIDs) && !a.heldByStart(t, now):
				s.laneHeld = append(s.laneHeld, t.ID)
			}
		} else if !skip[t.Lane] && t.Due != nil && t.Due.After(now) {
			if s.wait == nil || t.Due.Before(s.wait.Until) || (t.Due.Equal(s.wait.Until) && t.ID < s.wait.Task) {
				s.wait = &EpicWait{Until: *t.Due, Task: t.ID}
			}
		}
		out[t.Epic] = s
	}
	return out
}

// readiness is the ONE readiness test. ready: the task sits in a lane inLane
// accepts, every dep it names is done, and no start date holds it back at now.
// held: the start date alone is what makes it unready. `next`, its count of the
// tasks held, ★ and `-q is:actionable` all ask it, so none of them can hand out
// a task another says cannot be started; what they differ in is inLane, which
// `next --lanes` replaces.
func (a *App) readiness(idx *core.Index, t *core.Task, inLane func(string) bool, doneIDs map[string]bool, now time.Time) (ready, held bool) {
	if !inLane(t.Lane) || !idx.Actionable(t, a.Cfg.Terminal, doneIDs) {
		return false, false
	}
	held = a.heldByStart(t, now)
	return !held, held
}

// actionable is readiness in the board's own next lanes. It is `ls`'s ★ and
// `-q is:actionable`.
//
// It is deliberately NOT epic-aware, and that is a change from v5 worth stating:
// `furrow next` now ALSO scopes to the active epic (and reads its repo scope by
// who works a task), so across the board ★ is a superset of what next hands you. Making the glyph epic-aware was the alternative and it is
// worse — a mark whose meaning shifts with which epic happens to be open cannot be
// read at a glance, and `ls` is the board-wide view by design.
func (a *App) actionable(idx *core.Index, t *core.Task, doneIDs map[string]bool, now time.Time) bool {
	ready, _ := a.readiness(idx, t, a.Cfg.IsNextLane, doneIDs, now)
	return ready
}
