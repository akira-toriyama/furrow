package core

import (
	"maps"
	"testing"
)

func stageTasks(edges map[string][]string) []Task {
	out := make([]Task, 0, len(edges))
	for id, deps := range edges {
		out = append(out, Task{ID: id, Deps: deps})
	}
	return out
}

func TestDepStages(t *testing.T) {
	cases := []struct {
		name  string
		edges map[string][]string
		done  []string
		want  map[string]int
	}{
		{
			name:  "no deps: everything is stage 0",
			edges: map[string][]string{"a": nil, "b": nil},
			want:  map[string]int{"a": 0, "b": 0},
		},
		{
			name:  "a chain counts one stage per unfinished dep in a row",
			edges: map[string][]string{"a": nil, "b": {"a"}, "c": {"b"}},
			want:  map[string]int{"a": 0, "b": 1, "c": 2},
		},
		{
			name:  "the latest dep decides, not the number of deps",
			edges: map[string][]string{"a": nil, "b": {"a"}, "c": nil, "d": {"b", "c", "a"}},
			want:  map[string]int{"a": 0, "b": 1, "c": 0, "d": 2},
		},
		{
			name:  "a done dep is history, and a done task has no stage",
			edges: map[string][]string{"a": nil, "b": {"a"}, "c": {"b"}},
			done:  []string{"a"},
			want:  map[string]int{"b": 0, "c": 1},
		},
		{
			name:  "an unfinished dep outside the group is one stage, however deep its own chain",
			edges: map[string][]string{"a": {"out2"}, "b": nil, "c": {"a", "out"}},
			want:  map[string]int{"a": 1, "b": 0, "c": 2},
		},
		{
			name:  "a done dep outside the group is history too",
			edges: map[string][]string{"a": {"out"}},
			done:  []string{"out"},
			want:  map[string]int{"a": 0},
		},
		{
			name:  "all done: no stages",
			edges: map[string][]string{"a": nil, "b": {"a"}},
			done:  []string{"a", "b"},
			want:  map[string]int{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			done := map[string]bool{}
			for _, id := range c.done {
				done[id] = true
			}
			got, ok := DepStages(stageTasks(c.edges), done)
			if !ok || !maps.Equal(got, c.want) {
				t.Errorf("DepStages = %v (ok=%v), want %v", got, ok, c.want)
			}
		})
	}
}

// A cycle has no true stage: the answer is "none" for the whole group, also
// for a task that only waits on the cycle or reaches none of it. A cycle
// OUTSIDE the group is not this group's question.
func TestDepStagesRefusesACycle(t *testing.T) {
	edges := map[string][]string{"a": {"b"}, "b": {"a"}, "c": {"a"}, "free": nil}
	if got, ok := DepStages(stageTasks(edges), nil); ok || got != nil {
		t.Errorf("DepStages = %v (ok=%v), want nil and false", got, ok)
	}
	outside := map[string][]string{"c": {"a"}, "free": nil}
	got, ok := DepStages(stageTasks(outside), nil)
	if want := map[string]int{"c": 1, "free": 0}; !ok || !maps.Equal(got, want) {
		t.Errorf("a cycle outside the group: DepStages = %v (ok=%v), want %v", got, ok, want)
	}
}
