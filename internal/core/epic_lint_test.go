package core

import (
	"testing"
	"time"
)

// activeProblems runs the two active-lane rules over a board whose every lane
// but done takes a slot.
func activeProblems(tasks []Task, epics []Epic) []Problem {
	noSlot := map[string]bool{"done": true}
	return activeEpicProblems(&Index{Tasks: tasks}, epics, DeriveEpicRepos(tasks, noSlot), map[string]bool{"done": true}, recLanes)
}

func problemsOf(ps []Problem, code string) []Problem {
	var out []Problem
	for _, p := range ps {
		if p.Code == code {
			out = append(out, p)
		}
	}
	return out
}

// Two active epics whose members name one repo in two spellings are using one
// repo twice: the slot arithmetic folds case, as every repo match does, and
// the problem names the repo in the smallest spelling the members carry, not
// the fold's. One epic whose members name the repo in two spellings holds ONE
// slot.
func TestActiveEpicProblemsFoldRepoCase(t *testing.T) {
	epics := []Epic{
		{ID: "e-upper", Title: "u", Lane: "active"},
		{ID: "e-lower", Title: "l", Lane: "active"},
	}
	tasks := []Task{
		{ID: "t-u", Lane: "ready", Epic: "e-upper", Repos: []string{"O/R"}},
		{ID: "t-l", Lane: "ready", Epic: "e-lower", Repos: []string{"o/r"}},
	}
	got := problemsOf(activeProblems(tasks, epics), "epic-multi-active")
	if len(got) != 1 || got[0].ID != "O/R" {
		t.Errorf("want one epic-multi-active with id O/R, got %+v", got)
	}

	one := []Epic{{ID: "e-both", Title: "b", Lane: "active"}}
	tasks = []Task{
		{ID: "t-u", Lane: "ready", Epic: "e-both", Repos: []string{"O/R"}},
		{ID: "t-l", Lane: "ready", Epic: "e-both", Repos: []string{"o/r"}},
	}
	if got := problemsOf(activeProblems(tasks, one), "epic-multi-active"); len(got) != 0 {
		t.Errorf("one epic whose members name O/R and o/r: got %+v", got)
	}
}

// The idle-repo direction folds the same way: an active epic whose member is
// spelled `foo-bar/BAZ` covers open work spelled `Foo-Bar/baz` (the slot map
// is keyed folded since #489, and the lookup compared the task's raw spelling
// against it — t-5h94), and open work in two spellings of one repo with no
// epic is ONE idle repo, reported in the spelling its tasks carry.
func TestActiveEpicProblemsIdleRepoFoldsCase(t *testing.T) {
	epics := []Epic{{ID: "e-epic", Title: "epic", Lane: "active"}}
	tasks := []Task{
		{ID: "t-0", Lane: "ready", Epic: "e-epic", Repos: []string{"foo-bar/BAZ"}},
		{ID: "t-1", Lane: "ready", Repos: []string{"Foo-Bar/baz"}},
	}
	if got := problemsOf(activeProblems(tasks, epics), "epic-no-active"); len(got) != 0 {
		t.Errorf("active epic with a member in foo-bar/BAZ, open task Foo-Bar/baz: got %+v", got)
	}

	tasks = []Task{
		{ID: "t-1", Lane: "ready", Repos: []string{"foo-bar/baz"}},
		{ID: "t-2", Lane: "ready", Repos: []string{"Foo-Bar/baz"}},
	}
	closed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	epics = []Epic{{ID: "e-closed", Title: "closed", Lane: "achieved", Closed: &closed}}
	got := problemsOf(activeProblems(tasks, epics), "epic-no-active")
	if len(got) != 1 || got[0].ID != "Foo-Bar/baz" {
		t.Errorf("two spellings of one idle repo: want one epic-no-active with id Foo-Bar/baz, got %+v", got)
	}
}

// Both active-lane rules ask which epic is USING a repo (EpicRepos.Slot), not
// which one belongs to it (Member). Read by Member, the first case below would
// report a clash between an epic at work in o/r and one whose work there is
// done, and the second would call o/r covered by an epic that is finished
// with it.
func TestActiveEpicRulesCountTheSlotNotTheMembers(t *testing.T) {
	epics := []Epic{
		{ID: "e-work", Title: "at work", Lane: "active"},
		{ID: "e-over", Title: "over in o/r", Lane: "active"},
	}
	tasks := []Task{
		{ID: "t-1", Lane: "ready", Epic: "e-work", Repos: []string{"o/r"}},
		{ID: "t-2", Lane: "done", Epic: "e-over", Repos: []string{"o/r"}},
		{ID: "t-3", Lane: "ready", Epic: "e-over", Repos: []string{"o/other"}},
	}
	if got := problemsOf(activeProblems(tasks, epics), "epic-multi-active"); len(got) != 0 {
		t.Errorf("an epic whose work in o/r is done holds no slot there: got %+v", got)
	}

	// e-work's task moves to done too: nobody is using o/r, and the unfiled
	// open task there has no active epic.
	tasks[0].Lane = "done"
	tasks = append(tasks, Task{ID: "t-4", Lane: "ready", Repos: []string{"o/r"}})
	got := problemsOf(activeProblems(tasks, epics), "epic-no-active")
	if len(got) != 1 || got[0].ID != "o/r" {
		t.Errorf("open work in o/r, and every active epic finished with it: want one epic-no-active for o/r, got %+v", got)
	}
}

// epic-required is the board's to switch on: an open unfiled task on a board
// with an epic is no finding until requireEpic, and even then the rule waits for
// the first epic and exempts a terminal-lane task.
func TestEpicRequiredIsOffUntilTheBoardAsks(t *testing.T) {
	idx := &Index{Tasks: []Task{
		{ID: "t-open0", Lane: "ready"},
		{ID: "t-done0", Lane: "done"},
		{ID: "t-filed", Lane: "ready", Epic: "e-epic"},
	}}
	terminal := map[string]bool{"done": true}
	box := []Epic{{ID: "e-epic", Title: "b", Lane: "active"}}
	required := func(ps []Problem) []string {
		var ids []string
		for _, p := range ps {
			if p.Code == "epic-required" {
				if p.Severity != SevError {
					t.Errorf("epic-required = %+v, want an error", p)
				}
				ids = append(ids, p.ID)
			}
		}
		return ids
	}
	if got := required(EpicProblems(idx, box, terminal, nil, recLanes, nil, false)); len(got) != 0 {
		t.Errorf("off by default: got epic-required on %v", got)
	}
	if got := required(EpicProblems(idx, nil, terminal, nil, recLanes, nil, true)); len(got) != 0 {
		t.Errorf("a board with no epic has nothing to file under: got epic-required on %v", got)
	}
	if got := required(EpicProblems(idx, box, terminal, nil, recLanes, nil, true)); len(got) != 1 || got[0] != "t-open0" {
		t.Errorf("switched on = %v, want only the open unfiled task t-open0", got)
	}
}

// epic-other-repo: an open task under an open epic that shares no repo with
// it. One repo in common is enough, the assignee repo counts on the task's
// side, and a side that names no repo has nothing to disagree with.
func TestEpicOtherRepo(t *testing.T) {
	closed := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	epics := []Epic{
		{ID: "e-glyph", Title: "g", Repos: []string{"o/glyph"}},
		{ID: "e-two", Title: "t", Repos: []string{"o/glyph", "o/prq"}},
		{ID: "e-none", Title: "n"},
		{ID: "e-shut", Title: "s", Repos: []string{"o/glyph"}, Lane: "achieved", Closed: &closed},
	}
	terminal := map[string]bool{"done": true, "icebox": true}
	cases := []struct {
		name string
		task Task
		want bool
	}{
		{"another repo's task", Task{ID: "t-1", Lane: "backlog", Epic: "e-glyph", Repos: []string{"o/zmk"}}, true},
		{"none of the epic's two repos", Task{ID: "t-1", Lane: "backlog", Epic: "e-two", Repos: []string{"o/zmk", "o/kiln"}}, true},
		{"delegated to a third repo", Task{ID: "t-1", Lane: "backlog", Epic: "e-glyph", Repos: []string{"o/zmk"}, AssigneeRepo: "o/kiln"}, true},
		{"the epic's repo", Task{ID: "t-1", Lane: "backlog", Epic: "e-glyph", Repos: []string{"o/glyph"}}, false},
		{"one repo in common", Task{ID: "t-1", Lane: "backlog", Epic: "e-two", Repos: []string{"o/zmk", "o/prq"}}, false},
		{"in common but for the case", Task{ID: "t-1", Lane: "backlog", Epic: "e-glyph", Repos: []string{"O/Glyph"}}, false},
		{"delegated to the epic's repo", Task{ID: "t-1", Lane: "backlog", Epic: "e-glyph", Repos: []string{"o/zmk"}, AssigneeRepo: "o/glyph"}, false},
		{"a draft", Task{ID: "t-1", Lane: "backlog", Epic: "e-glyph"}, false},
		{"an epic of no repo", Task{ID: "t-1", Lane: "backlog", Epic: "e-none", Repos: []string{"o/zmk"}}, false},
		{"a parked task", Task{ID: "t-1", Lane: "icebox", Epic: "e-glyph", Repos: []string{"o/zmk"}}, false},
		{"unfiled", Task{ID: "t-1", Lane: "backlog", Repos: []string{"o/zmk"}}, false},
		{"under a closed epic", Task{ID: "t-1", Lane: "backlog", Epic: "e-shut", Repos: []string{"o/zmk"}}, false},
		{"under a missing epic", Task{ID: "t-1", Lane: "backlog", Epic: "e-gone", Repos: []string{"o/zmk"}}, false},
	}
	for _, c := range cases {
		// The lint run and the write's note read one rule: both must agree.
		var lint []Problem
		for _, p := range EpicProblems(&Index{Tasks: []Task{c.task}}, epics, terminal, nil, recLanes, nil, false) {
			if p.Code == "epic-other-repo" {
				lint = append(lint, p)
			}
		}
		note := EpicOtherRepoProblems([]*Task{&c.task}, epics, terminal, recLanes)
		if got := len(lint) == 1; got != c.want {
			t.Errorf("%s: lint reports %+v, want a finding = %v", c.name, lint, c.want)
		}
		if got := len(note) == 1; got != c.want {
			t.Errorf("%s: the write's rule reports %+v, want a finding = %v", c.name, note, c.want)
		}
		if c.want && len(lint) == 1 && len(note) == 1 && (lint[0] != note[0] || lint[0].Severity != SevWarn || lint[0].ID != "t-1") {
			t.Errorf("%s: lint says %+v and the write's rule %+v; want one warn on t-1", c.name, lint[0], note[0])
		}
	}

	// The message names both sides and both ways out, with the real ids.
	task := Task{ID: "t-9", Lane: "backlog", Epic: "e-two", Repos: []string{"o/zmk"}, AssigneeRepo: "o/kiln"}
	ps := EpicOtherRepoProblems([]*Task{&task}, epics, terminal, recLanes)
	want := "epic e-two is of o/glyph, o/prq and this task of o/zmk, o/kiln — no repo in common: re-file the task (`furrow set t-9 -e <epic>`), or add its repo to the epic (`furrow epic set e-two --add-repo <repo>`)"
	if len(ps) != 1 || ps[0].Msg != want {
		t.Errorf("message = %+v\nwant %q", ps, want)
	}

	// Lint folds an epic's several strangers into ONE finding on the epic,
	// every id in it; a lone stranger under another epic keeps its own line, and
	// a member that shares a repo is in neither. The write's rule never folds.
	board := []Task{
		{ID: "t-a", Lane: "backlog", Epic: "e-glyph", Repos: []string{"o/zmk"}},
		{ID: "t-b", Lane: "ready", Epic: "e-glyph", Repos: []string{"o/kiln"}},
		{ID: "t-c", Lane: "backlog", Epic: "e-glyph", Repos: []string{"o/glyph"}},
		{ID: "t-d", Lane: "backlog", Epic: "e-two", Repos: []string{"o/zmk"}},
		{ID: "t-e", Lane: "done", Epic: "e-glyph", Repos: []string{"o/zmk"}},
	}
	var got []Problem
	for _, p := range EpicProblems(&Index{Tasks: board}, epics, terminal, nil, recLanes, nil, false) {
		if p.Code == "epic-other-repo" {
			got = append(got, p)
		}
	}
	folded := "2 open member tasks share no repo with this epic (o/glyph): t-a, t-b — re-file them (`furrow set <id> -e <epic>`), or add their repos to the epic (`furrow epic set e-glyph --add-repo <repo>`)"
	if len(got) != 2 || got[0].ID != "e-glyph" || got[0].Msg != folded || got[0].Severity != SevWarn || got[1].ID != "t-d" {
		t.Errorf("lint over a board = %+v\nwant one folded warn on e-glyph (%q) and t-d's own", got, folded)
	}
	ptrs := []*Task{&board[0], &board[1], &board[2], &board[3], &board[4]}
	if each := EpicOtherRepoProblems(ptrs, epics, terminal, recLanes); len(each) != 3 || each[0].ID != "t-a" || each[1].ID != "t-b" || each[2].ID != "t-d" {
		t.Errorf("the write's rule over the same tasks = %+v, want t-a, t-b and t-d, one each", each)
	}
}
