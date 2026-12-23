package core

import (
	"slices"
	"strings"
)

// EpicRepos is the two sets of repos an epic has. Both are COMPUTED from its
// member tasks on every read and never stored, like its progress: a list kept
// on the epic was a second copy of what the tasks already say, and on the
// board that asked for this change it disagreed with them for half the open
// epics.
//
// The two answer different questions, and a reader picks by the question:
//
//   - Slot: which repos is the epic USING? The repos of the members whose work
//     is not over — every member outside the lanes DeriveEpicRepos is told to
//     pass over. It is what the per-repo limit of the active lane counts, so a
//     repo frees up as the work in it ends. Asked by a move into the active
//     lane, `next`'s scope, the epic a plain `add` files under, and lint's
//     epic-multi-active and epic-no-active.
//   - Member: which repos does the epic BELONG to? The repos of every member,
//     whatever its lane. Asked by whatever places or describes the epic: `-r`,
//     the scope of `brief` and `revisit`, and what leaving the active lane
//     frees and proposes. An epic about to close has every member done, so
//     its Slot is empty at exactly the moment those answers are wanted.
//
// Slot is a subset of Member. Each is sorted and names a repo once, in the
// smallest spelling the epic's members carry: repos compare case-folded
// everywhere, so two spellings are one repo. A task's assignee repo is in
// neither — a slot is about where the changes land, and that is `repos`.
//
// In --json Slot is the epic's `repos` and Member its `member_repos`.
type EpicRepos struct {
	Slot   []string
	Member []string
}

// DeriveEpicRepos computes every epic's repo sets in one pass over tasks.
// noSlot is the task lanes whose members take no slot: the done lane and the
// board's [epic].ignore_task_lanes and [epic].dropped_task_lanes.
//
// An epic none of whose members names a repo is absent, and the zero
// EpicRepos reads as "no repo". That is a legal answer, not a defect: an epic
// with no task yet, or with drafts alone.
func DeriveEpicRepos(tasks []Task, noSlot map[string]bool) map[string]EpicRepos {
	type sets struct {
		spelling map[string]string // fold(repo) -> the spelling to report
		slot     map[string]bool   // fold(repo) of the members that take a slot
	}
	byEpic := map[string]*sets{}
	for i := range tasks {
		t := &tasks[i]
		if t.Epic == "" || len(t.Repos) == 0 {
			continue
		}
		s := byEpic[t.Epic]
		if s == nil {
			s = &sets{spelling: map[string]string{}, slot: map[string]bool{}}
			byEpic[t.Epic] = s
		}
		for _, r := range t.Repos {
			k := strings.ToLower(r)
			if cur, ok := s.spelling[k]; !ok || r < cur {
				s.spelling[k] = r
			}
			if !noSlot[t.Lane] {
				s.slot[k] = true
			}
		}
	}
	out := make(map[string]EpicRepos, len(byEpic))
	for id, s := range byEpic {
		var r EpicRepos
		for k, name := range s.spelling {
			r.Member = append(r.Member, name)
			if s.slot[k] {
				r.Slot = append(r.Slot, name)
			}
		}
		slices.Sort(r.Member)
		slices.Sort(r.Slot)
		out[id] = r
	}
	return out
}

// SlotTasks is the members that make an epic use a repo: the ids of its tasks
// that name repo and lie outside noSlot, sorted. They are what has to finish,
// be shelved or be dropped for the epic to leave the repo free.
func SlotTasks(tasks []Task, noSlot map[string]bool, epic, repo string) []string {
	var out []string
	for i := range tasks {
		t := &tasks[i]
		if t.Epic == epic && !noSlot[t.Lane] &&
			slices.ContainsFunc(t.Repos, func(r string) bool { return strings.EqualFold(r, repo) }) {
			out = append(out, t.ID)
		}
	}
	slices.Sort(out)
	return out
}
