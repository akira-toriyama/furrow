package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epicSignals is the epic's revisit signals as `code: detail`.
func epicSignals(t *testing.T, a *App, id string) []string {
	t.Helper()
	items, err := a.RevisitEpics(QueryOpts{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		if it.Epic.ID != id {
			continue
		}
		for _, r := range it.Reasons {
			out = append(out, r.Code+": "+r.Detail)
		}
	}
	return out
}

// A task in an [epic].dropped_task_lanes lane is out of its epic's count: not in
// the progress, and no reason to call the epic unfinished. Every other parked
// lane still is one — a shelved task may come back, a waiting one is under way.
// The epics here are active, the one lane where both member signals can fire.
func TestDroppedMembersAreOutOfProgressAndSignals(t *testing.T) {
	const permanent = ", or, if it is a permanent epic, moving it back (`furrow epic move %ID standing`)"
	for _, c := range []struct {
		name    string
		members []string
		want    Progress
		stuck   bool
		signal  string // %ID is the epic's id; "" = quiet
	}{
		{"one done, one dropped", []string{"done", "bin"}, Progress{Done: 1, Total: 1}, false,
			"epic-all-done: its one member is done (1 more dropped) — consider closing it (`furrow epic done %ID`)" + permanent},
		{"only dropped", []string{"bin", "bin"}, Progress{}, false,
			"epic-all-done: no member done and none left to do (2 dropped) — consider closing it (`furrow epic done %ID` or `furrow epic move %ID dropped`)" + permanent},
		{"only shelved", []string{"icebox"}, Progress{Total: 1}, true,
			"epic-stuck: no open members, and 1 of 1 parked rather than done"},
		{"one done, one shelved", []string{"done", "icebox"}, Progress{Done: 1, Total: 2}, true,
			"epic-stuck: no open members, and 1 of 2 parked rather than done"},
		{"one done, one waiting with no due", []string{"done", "waiting"}, Progress{Done: 1, Total: 2}, true,
			"epic-stuck: no open members, and 1 of 2 parked rather than done"},
		{"one shelved, one dropped", []string{"icebox", "bin"}, Progress{Total: 1}, true,
			"epic-stuck: no open members, and 1 of 1 parked rather than done"},
		{"one ready, one dropped", []string{"ready", "bin"}, Progress{Total: 1}, false, ""},
		{"no member", nil, Progress{}, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newAppWith(withBin())
			e := mustEpic(t, a, "the epic", EpicAddOpts{})
			for _, lane := range c.members {
				mustMember(t, a, e, lane)
			}
			mustActivate(t, a, e)

			row := rowOf(t, a, e)
			if row.Progress != c.want || row.Stuck != c.stuck {
				t.Errorf("progress = %+v, stuck = %v; want %+v, %v", row.Progress, row.Stuck, c.want, c.stuck)
			}
			var want []string
			if c.signal != "" {
				want = []string{strings.ReplaceAll(c.signal, "%ID", e)}
			}
			if got := epicSignals(t, a, e); !slices.Equal(got, want) {
				t.Errorf("signals = %q, want %q", got, want)
			}
		})
	}
}

// The count is the board's to say: with no lane dropped, a `bin` is one more
// parked lane, and the epic that holds a task there is not all done.
func TestABoardThatDropsNoLaneCountsEveryMember(t *testing.T) {
	a, _ := newAppWith(withBin(), withCfg(func(c *config.Config) { c.EpicDroppedTaskLanes = map[string]bool{} }))
	e := mustEpic(t, a, "the epic", EpicAddOpts{})
	mustMember(t, a, e, "done")
	mustMember(t, a, e, "bin")
	mustActivate(t, a, e)
	if row := rowOf(t, a, e); row.Progress != (Progress{Done: 1, Total: 2}) || !row.Stuck {
		t.Errorf("progress = %+v, stuck = %v; want 1/2 and stuck", row.Progress, row.Stuck)
	}
}

// A dropped task's due is no date the epic waits for. Read as one, it kept the
// epic `waiting` until a day on which nothing would happen.
func TestADroppedMembersDueIsNotWaitedFor(t *testing.T) {
	a, _ := newAppWith(withBin())
	e := mustEpic(t, a, "the epic", EpicAddOpts{})
	mustMember(t, a, e, "done")
	dropped := mustMember(t, a, e, "waiting").ID
	park(t, a, dropped, "2026-10-01")
	mustActivate(t, a, e)
	if row := rowOf(t, a, e); row.Waiting == nil {
		t.Fatal("fixture: the epic does not wait for a parked member's due")
	}
	if _, _, _, err := a.Set(dropped, SetOpts{Lane: ptr("bin")}); err != nil {
		t.Fatal(err)
	}
	if row := rowOf(t, a, e); row.Waiting != nil {
		t.Errorf("waiting = %+v, want none: the task it names was dropped", row.Waiting)
	}
	if done, _ := boxSignals(t, a); !slices.Equal(done, []string{e}) {
		t.Errorf("epic-all-done = %v, want [%s]", done, e)
	}
}

// An epic whose members were all dropped is all done in any open lane but the
// standing one, as a finished epic is: the exemption is the lane's.
func TestAnAllDroppedEpicIsAllDoneOutsideTheStandingLane(t *testing.T) {
	for board, opts := range epicBoards() {
		t.Run(board, func(t *testing.T) {
			a, _ := newAppWith(append(opts, withBin())...)
			parked := mustEpic(t, a, "parked", EpicAddOpts{})
			mustMember(t, a, parked, "bin")
			standing := mustEpic(t, a, "standing", EpicAddOpts{})
			mustMember(t, a, standing, "bin")
			setStanding(t, a, standing)
			if done, stuck := boxSignals(t, a); !slices.Equal(done, []string{parked}) || len(stuck) != 0 {
				t.Errorf("epic-all-done = %v, epic-stuck = %v; want [%s] and none", done, stuck, parked)
			}
		})
	}
}

// The close the signal asks for names the closed lanes by the board's own
// names, and none beyond `epic done` where the board has only the done one.
func TestTheAllDroppedDetailNamesTheBoardsClosedLanes(t *testing.T) {
	lanes := core.EpicLanes{
		Order: []string{"now", "pool", "won", "lost", "moved"}, Default: "pool", Active: "now", Done: "won",
		Closed: map[string]bool{"won": true, "lost": true, "moved": true},
	}
	e := &core.Epic{ID: "e-x", Lane: "pool"}
	const head = "no member done and none left to do (1 dropped) — consider closing it (`furrow epic done e-x`"
	if got, want := allDoneDetail(e, epicStats{Dropped: 1}, lanes), head+" or `furrow epic move e-x lost` or `furrow epic move e-x moved`)"; got != want {
		t.Errorf("detail = %q\nwant     %q", got, want)
	}
	lanes.Closed = map[string]bool{"won": true}
	if got, want := allDoneDetail(e, epicStats{Dropped: 1}, lanes), head+")"; got != want {
		t.Errorf("detail = %q\nwant     %q", got, want)
	}
}
