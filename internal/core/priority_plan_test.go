package core

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
)

// planIndex builds an index of (id, lane, priority) triples for plan tests.
func planIndex(rows ...[3]any) *Index {
	idx := &Index{}
	for _, r := range rows {
		idx.Add(Task{ID: r[0].(string), Lane: r[1].(string), Priority: r[2].(int)})
	}
	return idx
}

func TestPlanRelativePriorityMidpoint(t *testing.T) {
	idx := planIndex(
		[3]any{"t-a", "ready", 10},
		[3]any{"t-b", "ready", 20},
		[3]any{"t-c", "ready", 30},
	)
	// c before b: midpoint of (10, 20).
	got, changes, err := idx.PlanRelativePriority("t-c", "t-b", true, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got != 15 || len(changes) != 0 {
		t.Errorf("before: got %d changes %v, want 15 with no respace", got, changes)
	}
	// a after b: midpoint of (20, 30).
	got, changes, err = idx.PlanRelativePriority("t-a", "t-b", false, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got != 25 || len(changes) != 0 {
		t.Errorf("after: got %d changes %v, want 25 with no respace", got, changes)
	}
}

func TestPlanRelativePriorityLaneEdges(t *testing.T) {
	idx := planIndex(
		[3]any{"t-a", "ready", 10},
		[3]any{"t-b", "ready", 20},
		[3]any{"t-z", "ready", 900},
	)
	// Before the lane's first task: first - step (may go negative — priority is
	// any integer, only order matters).
	got, _, err := idx.PlanRelativePriority("t-z", "t-a", true, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got != 0 {
		t.Errorf("before-first = %d, want 0", got)
	}
	// After the lane's last task: last + step (same rule as add's NextPriority).
	got, _, err = idx.PlanRelativePriority("t-a", "t-z", false, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got != 910 {
		t.Errorf("after-last = %d, want 910", got)
	}
}

func TestPlanRelativePriorityRespacesExhaustedGap(t *testing.T) {
	idx := planIndex(
		[3]any{"t-a", "ready", 10},
		[3]any{"t-b", "ready", 11},
		[3]any{"t-c", "ready", 12},
	)
	target, changes, err := idx.PlanRelativePriority("t-c", "t-b", true, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if target != 110 {
		t.Errorf("target = %d, want 110", target)
	}
	want := []PriorityChange{
		{ID: "t-a", From: 10, To: 100},
		{ID: "t-b", From: 11, To: 120},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %v, want %v", changes, want)
	}
}

func TestPlanRelativePriorityRespacesDuplicates(t *testing.T) {
	// Duplicate priorities (possible via absolute reorder) order by id; the
	// respace resolves them instead of wedging.
	idx := planIndex(
		[3]any{"t-a", "ready", 20},
		[3]any{"t-b", "ready", 20},
		[3]any{"t-c", "ready", 20},
	)
	target, changes, err := idx.PlanRelativePriority("t-c", "t-b", true, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if target != 110 {
		t.Errorf("target = %d, want 110 (between a and b after respace)", target)
	}
	want := []PriorityChange{
		{ID: "t-a", From: 20, To: 100},
		{ID: "t-b", From: 20, To: 120},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %v, want %v", changes, want)
	}
}

func TestPlanRelativePriorityRespaceSkipsUnmovedNeighbors(t *testing.T) {
	// A neighbor whose respaced value equals its current one is not reported —
	// the changes list is exactly what moved.
	idx := planIndex(
		[3]any{"t-a", "ready", 100},
		[3]any{"t-b", "ready", 101},
		[3]any{"t-c", "ready", 102},
	)
	target, changes, err := idx.PlanRelativePriority("t-c", "t-b", true, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if target != 110 {
		t.Errorf("target = %d, want 110", target)
	}
	// t-a is already at its respaced slot (100); only t-b moves.
	want := []PriorityChange{{ID: "t-b", From: 101, To: 120}}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %v, want %v", changes, want)
	}
}

func TestPlanRelativePriorityIgnoresOtherLanes(t *testing.T) {
	idx := planIndex(
		[3]any{"t-a", "ready", 10},
		[3]any{"t-b", "ready", 20},
		[3]any{"t-x", "inbox", 15}, // sits "between" a and b numerically, but in another lane
	)
	got, changes, err := idx.PlanRelativePriority("t-b", "t-a", true, 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	// b before a with nothing else in the lane: a is first, so first - step.
	if got != 0 || len(changes) != 0 {
		t.Errorf("got %d changes %v, want 0 with no respace (inbox task must not count)", got, changes)
	}
}

func TestPlanRelativePriorityValidation(t *testing.T) {
	idx := planIndex(
		[3]any{"t-a", "ready", 10},
		[3]any{"t-b", "inbox", 20},
	)
	cases := []struct {
		name     string
		id, ref  string
		wantCode Code
	}{
		{"self", "t-a", "t-a", CodeValidation},
		{"cross-lane", "t-a", "t-b", CodeValidation},
		{"id missing", "t-zz", "t-a", CodeNotFound},
		{"ref missing", "t-a", "t-zz", CodeNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := idx.PlanRelativePriority(c.id, c.ref, true, 100, 10)
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != c.wantCode {
				t.Errorf("err = %v, want code %d", err, c.wantCode)
			}
		})
	}
}

// A placement counts from its neighbors' numbers, and a shard may hold any
// integer. The sums used to wrap, so a task meant for the end of a lane went to
// its start at exit 0. Every lane of up to three tasks over the numbers where
// the arithmetic turns is tried, at every place, with the smallest, the default
// and the largest step.
func TestPlacementsKeepTheOrderAtTheEndsOfTheRange(t *testing.T) {
	numbers := []int{math.MinInt, PriorityMin - 1, PriorityMin, PriorityMin + 5, 0, 100, 101, PriorityMax - 5, PriorityMax, PriorityMax + 1, math.MaxInt}
	var lanes [][]int
	for i, a := range numbers {
		lanes = append(lanes, []int{a})
		for j, b := range numbers[i:] {
			lanes = append(lanes, []int{a, b})
			for _, c := range numbers[i+j:] {
				lanes = append(lanes, []int{a, b, c})
			}
		}
	}
	ids := []string{"t-a", "t-b", "t-c"}
	// check applies a plan and compares the lane's order with want.
	check := func(t *testing.T, what string, lane []int, step, target int, moves []PriorityChange, want []string) {
		t.Helper()
		pri := map[string]int{"t-new": target}
		for i, p := range lane {
			pri[ids[i]] = p
		}
		written := []int{target}
		for _, m := range moves {
			if pri[m.ID] != m.From || m.From == m.To {
				t.Errorf("%s, lane %v, step %d: move %+v is not one of %d", what, lane, step, m, pri[m.ID])
			}
			pri[m.ID] = m.To
			written = append(written, m.To)
		}
		if lo, hi := slices.Min(written), slices.Max(written); lo < PriorityMin || hi > PriorityMax {
			t.Errorf("%s, lane %v, step %d: wrote %v, outside the range", what, lane, step, written)
		}
		// Two tasks the plan left alone may share a number, in id order; the
		// placed one shares its number with none.
		for i := 1; i < len(want); i++ {
			a, b := want[i-1], want[i]
			if pri[a] > pri[b] || (pri[a] == pri[b] && (a == "t-new" || b == "t-new")) {
				t.Errorf("%s, lane %v, step %d: order %v has priorities %v", what, lane, step, want, pri)
				return
			}
		}
	}
	for _, lane := range lanes {
		idx := &Index{}
		var members []string
		for i, p := range lane {
			idx.Add(Task{ID: ids[i], Lane: "ready", Priority: p})
			members = append(members, ids[i])
		}
		for _, step := range []int{1, 10, PriorityMax} {
			for _, base := range []int{1, 100, PriorityMax} {
				target, moves := idx.NextPriority("ready", "", base, step)
				check(t, "tail", lane, step, target, moves, append(slices.Clone(members), "t-new"))
			}
		}
		idx.Add(Task{ID: "t-new", Lane: "ready", Priority: 100})
		for i, ref := range members {
			for _, step := range []int{1, 10, PriorityMax} {
				for _, base := range []int{1, 100, PriorityMax} {
					for _, before := range []bool{true, false} {
						target, moves, err := idx.PlanRelativePriority("t-new", ref, before, base, step)
						if err != nil {
							t.Fatal(err)
						}
						at, what := i+1, "after "+ref
						if before {
							at, what = i, "before "+ref
						}
						check(t, what, lane, step, target, moves, slices.Insert(slices.Clone(members), at, "t-new"))
					}
				}
			}
		}
	}
}

// A respace is the last resort: a neighbor outside the range moves nobody while
// a number inside it still fits.
func TestPlacementBesideAnOutOfRangeNeighborMovesNobodyWhileANumberFits(t *testing.T) {
	idx := planIndex(
		[3]any{"t-low", "ready", math.MinInt},
		[3]any{"t-mid", "ready", 100},
		[3]any{"t-top", "ready", math.MaxInt},
		[3]any{"t-new", "ready", 5},
	)
	for _, c := range []struct {
		ref    string
		before bool
	}{{"t-mid", true}, {"t-mid", false}, {"t-top", true}, {"t-low", false}} {
		if _, moves, err := idx.PlanRelativePriority("t-new", c.ref, c.before, 100, 10); err != nil || len(moves) != 0 {
			t.Errorf("before=%v %s: moves = %v, err = %v; want none", c.before, c.ref, moves, err)
		}
	}
}
