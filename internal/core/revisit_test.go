package core

import (
	"slices"
	"testing"
	"time"
)

func codesOf(rs []RevisitReason) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Code
	}
	return out
}

func TestRevisitReasons(t *testing.T) {
	p := func(n int) *int { return &n }
	now := time.Date(2026, time.June, 29, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -47)
	fresh := now.AddDate(0, 0, -1)
	done := map[string]bool{"t-d1": true, "t-d2": true}
	rr := []string{"o/r"} // attached to a repo, so no-repo stays quiet in repo-agnostic cases

	cases := []struct {
		name      string
		task      Task
		staleDays int
		want      []string // expected reason codes in order
	}{
		{
			name:      "fully set, fresh, no deps -> none",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: fresh},
			staleDays: 30,
			want:      []string{},
		},
		{
			name:      "value+effort unset",
			task:      Task{Repos: rr, Updated: fresh},
			staleDays: 30,
			want:      []string{RevisitValueUnset, RevisitEffortUnset},
		},
		{
			name:      "only effort unset",
			task:      Task{Repos: rr, Value: p(4), Updated: fresh},
			staleDays: 30,
			want:      []string{RevisitEffortUnset},
		},
		{
			name:      "stale fires when older than threshold",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: old},
			staleDays: 30,
			want:      []string{RevisitStale},
		},
		{
			name:      "stale boundary: exactly threshold fires",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: now.AddDate(0, 0, -30)},
			staleDays: 30,
			want:      []string{RevisitStale},
		},
		{
			name:      "stale boundary: just under threshold stays quiet",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: now.AddDate(0, 0, -29)},
			staleDays: 30,
			want:      []string{},
		},
		{
			name:      "staleDays<=0 disables stale",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: old},
			staleDays: 0,
			want:      []string{},
		},
		{
			name:      "every dep done -> one dep-done",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: fresh, Deps: []string{"t-d2", "t-d1"}},
			staleDays: 30,
			want:      []string{RevisitDepDone},
		},
		{
			name:      "a dep still open -> no dep-done",
			task:      Task{Repos: rr, Value: p(3), Effort: p(2), Updated: fresh, Deps: []string{"t-d2", "t-open", "t-d1"}},
			staleDays: 30,
			want:      []string{},
		},
		{
			name:      "all signals combine in canonical order",
			task:      Task{Repos: rr, Updated: old, Deps: []string{"t-d1"}},
			staleDays: 30,
			want:      []string{RevisitValueUnset, RevisitEffortUnset, RevisitStale, RevisitDepDone},
		},
		{
			// A draft (repos == []) surfaces on that alone: fully estimated,
			// fresh, no deps — no-repo is still reported.
			name:      "draft -> no-repo fires alone",
			task:      Task{Value: p(3), Effort: p(2), Updated: fresh},
			staleDays: 30,
			want:      []string{RevisitNoRepo},
		},
		{
			name:      "no-repo leads the canonical order when combined",
			task:      Task{Updated: old, Deps: []string{"t-d1"}},
			staleDays: 30,
			want:      []string{RevisitNoRepo, RevisitValueUnset, RevisitEffortUnset, RevisitStale, RevisitDepDone},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RevisitReasons(c.task, now, c.staleDays, done, false)
			if !slices.Equal(codesOf(got), c.want) {
				t.Errorf("codes = %v, want %v", codesOf(got), c.want)
			}
		})
	}
}

// The detail names the deps in the task's order, and counts those past the third.
func TestRevisitDepDoneDetail(t *testing.T) {
	now := time.Date(2026, time.June, 29, 12, 0, 0, 0, time.UTC)
	done := map[string]bool{"t-d1": true, "t-d2": true, "t-d3": true, "t-d4": true, "t-d5": true}
	for _, c := range []struct {
		deps []string
		want string
	}{
		{[]string{"t-d1"}, "dep t-d1 is done"},
		{[]string{"t-d2", "t-d1"}, "all 2 deps are done (t-d2, t-d1)"},
		{[]string{"t-d3", "t-d2", "t-d1"}, "all 3 deps are done (t-d3, t-d2, t-d1)"},
		{[]string{"t-d5", "t-d4", "t-d3", "t-d2", "t-d1"}, "all 5 deps are done (t-d5, t-d4, t-d3, +2 more)"},
	} {
		task := Task{Repos: []string{"o/r"}, Value: ptr(1), Effort: ptr(1), Updated: now, Deps: c.deps}
		want := []RevisitReason{{Code: RevisitDepDone, Detail: c.want}}
		if got := RevisitReasons(task, now, 30, done, false); !slices.Equal(got, want) {
			t.Errorf("deps %v: open task's reasons = %+v, want %+v", c.deps, got, want)
		}
		if got := ParkedRevisitReasons(task, now, 30, done, nil, false, true); !slices.Equal(got, want) {
			t.Errorf("deps %v: parked task's reasons = %+v, want %+v", c.deps, got, want)
		}
	}
}

// A task in a parked lane revisit watches raises only the two signals that say
// its wait may be over, and stale is withheld while the wait has a clock of
// its own (a due still ahead in a lane that tracks dues, or a dep revisit
// still reads) — the reads that already bring such a task back. A dep nobody
// reads is no clock: it would hold the task back for good.
func TestParkedRevisitReasons(t *testing.T) {
	now := time.Date(2026, time.June, 29, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -47)
	fresh := now.AddDate(0, 0, -1)
	ahead := now.AddDate(0, 0, 10)
	arrived := now.AddDate(0, 0, -2)
	done := map[string]bool{"t-d1": true, "t-d2": true}
	read := map[string]bool{"t-open": true} // t-frozen and t-gone are in neither set

	cases := []struct {
		name      string
		task      Task
		staleDays int
		dueCounts bool
		want      []string

		startHolds bool
	}{
		{"untouched, no due, no dep -> stale", Task{Updated: old}, 30, true, []string{RevisitStale}, false},
		{"touched inside the window -> none", Task{Updated: fresh}, 30, true, []string{}, false},
		{"no repo and no estimates are an open task's signals", Task{Updated: fresh}, 30, true, []string{}, false},
		{"a due still ahead is the wait's own clock", Task{Updated: old, Due: &ahead}, 30, true, []string{}, false},
		{"a due ahead in a lane [due] ignores never speaks, so stale does", Task{Updated: old, Due: &ahead}, 30, false, []string{RevisitStale}, false},
		{"an arrived due no longer holds stale back", Task{Updated: old, Due: &arrived}, 30, true, []string{RevisitStale}, false},
		{"a dep revisit still reads is the wait's own clock", Task{Updated: old, Deps: []string{"t-open"}}, 30, true, []string{}, false},
		{"a dep frozen out of revisit's sight holds nothing back", Task{Updated: old, Deps: []string{"t-frozen"}}, 30, true, []string{RevisitStale}, false},
		{"neither does a dangling one", Task{Updated: old, Deps: []string{"t-gone"}}, 30, true, []string{RevisitStale}, false},
		{"one read dep is enough to wait on", Task{Updated: old, Deps: []string{"t-frozen", "t-open"}}, 30, true, []string{}, false},
		{"a dep that closed -> stale and dep-done", Task{Updated: old, Deps: []string{"t-d1"}}, 30, true, []string{RevisitStale, RevisitDepDone}, false},
		{"one dep closed, one read and open -> none", Task{Updated: old, Deps: []string{"t-d1", "t-open"}}, 30, true, []string{}, false},
		{"one dep closed, one frozen out of sight -> stale only", Task{Updated: old, Deps: []string{"t-d1", "t-frozen"}}, 30, true, []string{RevisitStale}, false},
		{"one dep closed, one frozen, inside the window -> none", Task{Updated: fresh, Deps: []string{"t-d1", "t-frozen"}}, 30, true, []string{}, false},
		{"dep-done does not wait for the stale window", Task{Updated: fresh, Deps: []string{"t-d1", "t-d2"}}, 30, true, []string{RevisitDepDone}, false},
		{"stale_days 0 disables stale, not dep-done", Task{Updated: old, Deps: []string{"t-d1"}}, 0, true, []string{RevisitDepDone}, false},
		{"a start that holds is the wait's own clock", Task{Updated: old, Deps: []string{"t-d1"}}, 30, true, []string{RevisitDepDone}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rs := ParkedRevisitReasons(c.task, now, c.staleDays, done, read, c.startHolds, c.dueCounts)
			if rs == nil {
				t.Fatal("reasons must be [] not nil, like RevisitReasons")
			}
			if got := codesOf(rs); !slices.Equal(got, c.want) {
				t.Errorf("codes = %v, want %v", got, c.want)
			}
		})
	}
}
