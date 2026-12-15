package core

import (
	"testing"
	"time"
)

// Two active epics naming one repo in two spellings are one repo twice:
// the slot arithmetic folds case, as every repo match does, and the problem
// names the repo in the smallest spelling the epics carry, not the fold's.
// One epic listing the same repo in two spellings holds ONE slot.
func TestActiveEpicProblemsFoldRepoCase(t *testing.T) {
	epics := []Epic{
		{ID: "e-upper", Title: "u", Active: true, Repos: []string{"O/R"}},
		{ID: "e-lower", Title: "l", Active: true, Repos: []string{"o/r"}},
	}
	ps := activeEpicProblems(&Index{}, epics, map[string]bool{})
	found := false
	for _, p := range ps {
		if p.Code == "epic-multi-active" && p.ID == "O/R" {
			found = true
		}
	}
	if !found {
		t.Errorf("want epic-multi-active with id O/R, got %+v", ps)
	}

	one := []Epic{{ID: "e-both", Title: "b", Active: true, Repos: []string{"O/R", "o/r"}}}
	for _, p := range activeEpicProblems(&Index{}, one, map[string]bool{}) {
		if p.Code == "epic-multi-active" {
			t.Errorf("one epic naming O/R and o/r: got %+v", p)
		}
	}
}

// The idle-repo direction folds the same way: an active epic spelled
// `Foo-Bar/baz` covers open work spelled `Foo-Bar/baz` (the slot map is keyed
// folded since #489, and the lookup compared the task's raw spelling against
// it — t-5h94), and open work in two spellings of one repo with no epic is ONE
// idle repo, reported in the spelling its tasks carry.
func TestActiveEpicProblemsIdleRepoFoldsCase(t *testing.T) {
	epics := []Epic{{ID: "e-epic", Title: "epic", Active: true, Repos: []string{"Foo-Bar/baz"}}}
	idx := &Index{Tasks: []Task{{ID: "t-1", Lane: "ready", Repos: []string{"Foo-Bar/baz"}}}}
	for _, p := range activeEpicProblems(idx, epics, map[string]bool{}) {
		if p.Code == "epic-no-active" {
			t.Errorf("active epic Foo-Bar/baz, open task Foo-Bar/baz: got %+v", p)
		}
	}

	idx = &Index{Tasks: []Task{
		{ID: "t-1", Lane: "ready", Repos: []string{"foo-bar/baz"}},
		{ID: "t-2", Lane: "ready", Repos: []string{"Foo-Bar/baz"}},
	}}
	closed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	epics = []Epic{{ID: "e-closed", Title: "closed", Active: true, Closed: &closed, Repos: []string{"Foo-Bar/baz"}}}
	var got []Problem
	for _, p := range activeEpicProblems(idx, epics, map[string]bool{}) {
		if p.Code == "epic-no-active" {
			got = append(got, p)
		}
	}
	if len(got) != 1 || got[0].ID != "Foo-Bar/baz" {
		t.Errorf("two spellings of one idle repo: want one epic-no-active with id Foo-Bar/baz, got %+v", got)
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
	box := []Epic{{ID: "e-epic", Title: "b", Active: true}}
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
	if got := required(EpicProblems(idx, box, terminal, nil, false)); len(got) != 0 {
		t.Errorf("off by default: got epic-required on %v", got)
	}
	if got := required(EpicProblems(idx, nil, terminal, nil, true)); len(got) != 0 {
		t.Errorf("a board with no epic has nothing to file under: got epic-required on %v", got)
	}
	if got := required(EpicProblems(idx, box, terminal, nil, true)); len(got) != 1 || got[0] != "t-open0" {
		t.Errorf("switched on = %v, want only the open unfiled task t-open0", got)
	}
}
