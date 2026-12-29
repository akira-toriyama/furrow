package core

import (
	"strings"
	"testing"
)

func TestParkedDepProblems(t *testing.T) {
	next := map[string]bool{"ready": true, "in-progress": true}
	// "later" is a terminal lane a board added itself: the rule reads the role,
	// not the name.
	terminal := map[string]bool{"done": true, "icebox": true, "waiting": true, "bin": true, "later": true}
	dropped := map[string]bool{"bin": true}

	board := func(waiter Task) *Index {
		return &Index{Tasks: []Task{
			waiter,
			{ID: "t-done", Lane: "done"},
			{ID: "t-open", Lane: "backlog"},
			{ID: "t-bin", Lane: "bin"},
			{ID: "t-bin2", Lane: "bin"},
			{ID: "t-ice", Lane: "icebox"},
			{ID: "t-wait", Lane: "waiting"},
			{ID: "t-later", Lane: "later"},
		}}
	}
	const never = ", and a parked dep never completes on its own — "
	cases := []struct {
		name string
		lane string
		deps []string
		want string // the whole message; "" = no finding
	}{
		{name: "a dropped dep: only the edge can go", lane: "backlog", deps: []string{"t-bin"},
			want: "waits on t-bin (parked in bin)" + never +
				"drop the dep on t-bin, which will not be done (`furrow set t-a --rm-dep t-bin`)"},
		{name: "two dropped deps", lane: "backlog", deps: []string{"t-bin", "t-bin2"},
			want: "waits on t-bin (parked in bin), t-bin2 (parked in bin)" + never + "drop the deps on t-bin, t-bin2, which will not be done (`furrow set t-a --rm-dep t-bin,t-bin2`)"},
		{name: "a shelved dep: move it back, or drop the edge", lane: "backlog", deps: []string{"t-ice"},
			want: "waits on t-ice (parked in icebox)" + never +
				"move t-ice back to an open lane once it can go on (`furrow move t-ice <lane>`), or drop the dep if the work no longer needs it (`furrow set t-a --rm-dep t-ice`)"},
		{name: "a waiting dep, from the default lane", lane: "inbox", deps: []string{"t-wait"},
			want: "waits on t-wait (parked in waiting)" + never +
				"move t-wait back to an open lane once it can go on (`furrow move t-wait <lane>`), or drop the dep if the work no longer needs it (`furrow set t-a --rm-dep t-wait`)"},
		{name: "a terminal lane the board added", lane: "backlog", deps: []string{"t-later"},
			want: "waits on t-later (parked in later)" + never +
				"move t-later back to an open lane once it can go on (`furrow move t-later <lane>`), or drop the dep if the work no longer needs it (`furrow set t-a --rm-dep t-later`)"},
		{name: "one finding for every parked dep, each under its own remedy", lane: "backlog",
			deps: []string{"t-bin", "t-done", "t-ice", "t-open", "t-wait"},
			want: "waits on t-bin (parked in bin), t-ice (parked in icebox), t-wait (parked in waiting)" + never +
				"drop the dep on t-bin, which will not be done (`furrow set t-a --rm-dep t-bin`); " +
				"move t-ice, t-wait back to an open lane once they can go on (`furrow move t-ice t-wait <lane>`), or drop the deps if the work no longer needs them (`furrow set t-a --rm-dep t-ice,t-wait`)"},
		{name: "an open, a done and an unknown dep are not parked", lane: "backlog", deps: []string{"t-done", "t-nowhere", "t-open"}},
		{name: "a task next reads is ready-blocked's", lane: "ready", deps: []string{"t-bin", "t-ice"}},
		{name: "a parked task holds up nothing queued", lane: "waiting", deps: []string{"t-bin"}},
		{name: "a done task waits on nothing", lane: "done", deps: []string{"t-bin"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ps := ParkedDepProblems(board(Task{ID: "t-a", Lane: tc.lane, Deps: tc.deps}), next, terminal, dropped, map[string]bool{"t-done": true})
			if tc.want == "" {
				if len(ps) != 0 {
					t.Fatalf("got %+v, want no finding", ps)
				}
				return
			}
			if len(ps) != 1 {
				t.Fatalf("got %d finding(s), want 1: %+v", len(ps), ps)
			}
			if want := (Problem{SevWarn, "dep-parked", "t-a", tc.want}); ps[0] != want {
				t.Errorf("got  %+v\nwant %+v", ps[0], want)
			}
		})
	}
}

// ready-blocked and dep-parked split the board between them: whatever lane an
// unfinished task sits in, a parked dep is named by at most one of the two, and
// by exactly one while the task is open.
func TestParkedDepNamedOnce(t *testing.T) {
	next := map[string]bool{"ready": true}
	terminal := map[string]bool{"done": true, "icebox": true}
	for lane, want := range map[string]string{"backlog": "dep-parked", "ready": "ready-blocked", "icebox": ""} {
		idx := &Index{Tasks: []Task{{ID: "t-a", Lane: lane, Deps: []string{"t-ice"}}, {ID: "t-ice", Lane: "icebox"}}}
		var codes []string
		for _, p := range append(ReadyBlockedProblems(idx, next, terminal, nil), ParkedDepProblems(idx, next, terminal, nil, nil)...) {
			codes = append(codes, p.Code)
		}
		if got := strings.Join(codes, ","); got != want {
			t.Errorf("a task in %s: codes %q, want %q", lane, got, want)
		}
	}
}
