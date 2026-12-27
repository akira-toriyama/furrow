package core

import (
	"slices"
	"strings"
)

// IdleRepo is a repo no epic in the active lane is using (EpicRepos.Slot), and
// what stands there instead. It is what lint's epic-no-active and `next`'s note
// on an empty scope are both worded from: judged apart, the first asked for an
// epic to open where the second said that the active one was finished (t-s9w3).
type IdleRepo struct {
	// Repo is as the caller asked for it, and from IdleRepos in the smallest
	// spelling the tasks with work to do carry. "" is the whole board: every
	// task and every epic stands in it, one that uses no repo too.
	Repo string
	// Active is the epics in the active lane that BELONG to the repo
	// (EpicRepos.Member): their work there is over, shelved or dropped.
	Active []string
	// Bare is the epics in the active lane that belong to no repo at all, holding
	// no task or drafts alone: the next one may be meant for this repo. Empty for
	// the whole board, where every active epic takes the repo.
	Bare []string
	// Openable is the open epics outside the active lane that would use the
	// repo from there: a move of one takes the repo up.
	Openable []string
	// Unfiled is the tasks of the repo with work to do that no open epic
	// holds: in none, in a closed one, or in one that does not exist. No move
	// of an epic takes these up; filing them under one does.
	Unfiled []string
	// NoneOpen is that the board has no open epic, in this repo or another: one
	// has to be added before a task can be filed.
	NoneOpen bool
}

// IdleRepoOf is what stands in repo, and false when an epic in the active lane
// is using it. repos is every epic's repos; terminal and noSlot are the task
// lanes EpicProblems describes.
func IdleRepoOf(repo string, tasks []Task, epics []Epic, repos map[string]EpicRepos, terminal, noSlot map[string]bool, lanes EpicLanes) (IdleRepo, bool) {
	out := IdleRepo{Repo: repo, NoneOpen: true}
	in := func(repos []string) bool { return repo == "" || HasRepo(repos, repo) }
	open := map[string]bool{}
	for i := range epics {
		e := &epics[i]
		if open[e.ID] = e.IsOpen(lanes); open[e.ID] {
			out.NoneOpen = false
		}
		r := repos[e.ID]
		switch uses := in(r.Slot); {
		case !open[e.ID]:
		case e.IsActive(lanes) && uses:
			return IdleRepo{}, false
		case e.IsActive(lanes) && in(r.Member):
			out.Active = append(out.Active, e.ID)
		case e.IsActive(lanes) && len(r.Member) == 0:
			out.Bare = append(out.Bare, e.ID)
		case uses:
			out.Openable = append(out.Openable, e.ID)
		}
	}
	for i := range tasks {
		t := &tasks[i]
		if hasWork(t, terminal, noSlot) && in(t.Repos) && !open[t.Epic] {
			out.Unfiled = append(out.Unfiled, t.ID)
		}
	}
	return out, true
}

// IdleRepos is every idle repo with work to do, sorted by name.
//
// A task has work to do outside the terminal lanes AND the lanes that take no
// slot. An open lane can be one of the latter ([epic].ignore_task_lanes): its
// tasks are shelved, an epic holding nothing else uses no repo however active it
// is, and a repo counted as waiting for an epic on their account would wait for
// ever.
//
// A repo name compares case-insensitively, as every match of one does
// (EpicRepos), so two spellings are one repo.
func IdleRepos(tasks []Task, epics []Epic, repos map[string]EpicRepos, terminal, noSlot map[string]bool, lanes EpicLanes) []IdleRepo {
	taken := map[string]bool{}
	for _, u := range ActiveEpicsByRepo(epics, repos, lanes) {
		taken[strings.ToLower(u.Repo)] = true
	}
	spelling := map[string]string{} // fold(repo) -> the spelling to report
	for i := range tasks {
		t := &tasks[i]
		if !hasWork(t, terminal, noSlot) {
			continue
		}
		for _, r := range t.Repos {
			k := strings.ToLower(r)
			if cur, ok := spelling[k]; !taken[k] && (!ok || r < cur) {
				spelling[k] = r
			}
		}
	}
	out := make([]IdleRepo, 0, len(spelling))
	for _, r := range spelling {
		if idle, ok := IdleRepoOf(r, tasks, epics, repos, terminal, noSlot, lanes); ok {
			out = append(out, idle)
		}
	}
	slices.SortFunc(out, func(a, b IdleRepo) int { return strings.Compare(a.Repo, b.Repo) })
	return out
}

func hasWork(t *Task, terminal, noSlot map[string]bool) bool {
	return !terminal[t.Lane] && !noSlot[t.Lane]
}
