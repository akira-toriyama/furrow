package core

import (
	"slices"
	"testing"
)

// An epic's two repo sets come from its members: Slot from those whose lane
// takes a slot, Member from all of them. The board here passes over done and
// icebox, so a waiting member still counts.
func TestDeriveEpicReposSplitsSlotFromMember(t *testing.T) {
	noSlot := map[string]bool{"done": true, "icebox": true}
	tasks := []Task{
		{ID: "t-1", Epic: "e-a", Lane: "ready", Repos: []string{"o/work"}},
		{ID: "t-2", Epic: "e-a", Lane: "waiting", Repos: []string{"o/wait"}},
		{ID: "t-3", Epic: "e-a", Lane: "done", Repos: []string{"o/done"}},
		{ID: "t-4", Epic: "e-a", Lane: "icebox", Repos: []string{"o/shelved"}},
		{ID: "t-5", Epic: "e-a", Lane: "done", Repos: []string{"o/work"}},
		{ID: "t-6", Epic: "e-b", Lane: "done", Repos: []string{"o/done"}},
		{ID: "t-7", Epic: "e-c", Lane: "ready"},
		{ID: "t-8", Lane: "ready", Repos: []string{"o/unfiled"}},
		{ID: "t-9", Epic: "e-a", Lane: "ready", Repos: []string{"o/one", "o/two"}, AssigneeRepo: "o/assignee"},
	}
	got := DeriveEpicRepos(tasks, noSlot)

	a := got["e-a"]
	if want := []string{"o/one", "o/two", "o/wait", "o/work"}; !slices.Equal(a.Slot, want) {
		t.Errorf("e-a Slot = %v, want %v", a.Slot, want)
	}
	if want := []string{"o/done", "o/one", "o/shelved", "o/two", "o/wait", "o/work"}; !slices.Equal(a.Member, want) {
		t.Errorf("e-a Member = %v, want %v", a.Member, want)
	}

	// Every member done: the epic uses no repo, and still belongs to one.
	b := got["e-b"]
	if len(b.Slot) != 0 || !slices.Equal(b.Member, []string{"o/done"}) {
		t.Errorf("e-b = %+v, want no Slot and Member [o/done]", b)
	}

	// Members that name no repo give the epic none, and a task in no epic
	// gives none to anybody.
	if _, ok := got["e-c"]; ok {
		t.Errorf("e-c has only a repo-less member and should be absent, got %+v", got["e-c"])
	}
	if _, ok := got[""]; ok {
		t.Errorf("an unfiled task must not be collected under the empty id, got %+v", got[""])
	}
	if len(got) != 2 {
		t.Errorf("want exactly e-a and e-b, got %v", got)
	}
}

// Repos compare case-folded everywhere, so two spellings among an epic's
// members are one repo, named in the smallest spelling — in both sets, also
// when only the other spelling's member takes a slot.
func TestDeriveEpicReposNamesARepoOnce(t *testing.T) {
	tasks := []Task{
		{ID: "t-1", Epic: "e-a", Lane: "ready", Repos: []string{"o/r"}},
		{ID: "t-2", Epic: "e-a", Lane: "done", Repos: []string{"O/R"}},
	}
	got := DeriveEpicRepos(tasks, map[string]bool{"done": true})["e-a"]
	if !slices.Equal(got.Slot, []string{"O/R"}) || !slices.Equal(got.Member, []string{"O/R"}) {
		t.Errorf("got %+v, want O/R once in each set", got)
	}
}

// With no lane passed over, every member takes a slot and the two sets are
// equal.
func TestDeriveEpicReposWithNoLanePassedOver(t *testing.T) {
	tasks := []Task{{ID: "t-1", Epic: "e-a", Lane: "done", Repos: []string{"o/r"}}}
	got := DeriveEpicRepos(tasks, nil)["e-a"]
	if !slices.Equal(got.Slot, []string{"o/r"}) || !slices.Equal(got.Member, got.Slot) {
		t.Errorf("got %+v, want o/r in both sets", got)
	}
}
