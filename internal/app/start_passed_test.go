package app

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// ignoreLanes replaces [start].ignore_lanes and [due].ignore_lanes.
func ignoreLanes(start, due []string) appOpt {
	set := func(lanes []string) map[string]bool {
		m := map[string]bool{}
		for _, l := range lanes {
			m[l] = true
		}
		return m
	}
	return withCfg(func(c *config.Config) { c.StartIgnoreLanes, c.DueIgnoreLanes = set(start), set(due) })
}

// dateWarnings is the date finding of each task, read twice: from lint and from
// the bands brief prints. The two must agree, so a difference fails here.
func dateWarnings(t *testing.T, a *App) map[string]string {
	t.Helper()
	lint := map[string]string{}
	for _, p := range problemsWithCode(mustLint(t, a), "due-overdue", "due-today", "start-passed") {
		if was, twice := lint[p.ID]; twice {
			t.Errorf("%s is warned about twice: %s and %s", p.ID, was, p.Code)
		}
		if p.Severity != core.SevWarn {
			t.Errorf("%s on %s ships as %s, want a warning", p.Code, p.ID, p.Severity)
		}
		lint[p.ID] = p.Code
	}
	b, err := a.Brief(QueryOpts{}, 3, 30)
	if err != nil {
		t.Fatal(err)
	}
	brief := map[string]string{}
	for code, band := range map[string][]ListItem{"due-overdue": b.Due.Overdue, "due-today": b.Due.Today, "start-passed": b.Due.StartPassed} {
		for _, id := range idsOf(band) {
			brief[id] = code
		}
	}
	if !maps.Equal(lint, brief) {
		t.Errorf("lint warns %v, brief lists %v; want the same", lint, brief)
	}
	return lint
}

// Which lanes a passed date is warned about in is each date's own setting, the
// done lane always quiet. A task whose deadline warns gets that warning alone;
// where the deadline's lane is quiet, the start speaks.
func TestStartPassedAndDueWarnInTheirOwnLanes(t *testing.T) {
	const past, today, ahead = "2026-12-20", "2026-12-24", "2026-12-30"
	for _, c := range []struct {
		name       string
		opts       []appOpt
		start, due string
		want       map[string]string // lane -> code; a lane not named warns nothing
	}{
		{name: "a start that has passed", start: past,
			want: map[string]string{"inbox": "start-passed", "backlog": "start-passed", "ready": "start-passed", "waiting": "start-passed"}},
		{name: "today's start has passed at its first instant", start: today,
			want: map[string]string{"inbox": "start-passed", "backlog": "start-passed", "ready": "start-passed", "waiting": "start-passed"}},
		{name: "a start still ahead", start: ahead, want: map[string]string{}},
		{name: "the start's own lanes", opts: []appOpt{ignoreLanes([]string{"backlog"}, []string{"waiting"})}, start: past,
			want: map[string]string{"inbox": "start-passed", "ready": "start-passed", "in-progress": "start-passed", "waiting": "start-passed", "icebox": "start-passed", "bin": "start-passed"}},
		{name: "the due's own lanes", opts: []appOpt{ignoreLanes([]string{"backlog"}, []string{"waiting"})}, due: past,
			want: map[string]string{"inbox": "due-overdue", "backlog": "due-overdue", "ready": "due-overdue", "in-progress": "due-overdue", "icebox": "due-overdue", "bin": "due-overdue"}},
		{name: "both passed: the due alone", start: past, due: past,
			want: map[string]string{"inbox": "due-overdue", "backlog": "due-overdue", "ready": "due-overdue", "in-progress": "due-overdue", "waiting": "due-overdue"}},
		{name: "due today: the due alone", start: past, due: today,
			want: map[string]string{"inbox": "due-today", "backlog": "due-today", "ready": "due-today", "in-progress": "due-today", "waiting": "due-today"}},
		{name: "a due still ahead leaves the start to speak", start: past, due: ahead,
			want: map[string]string{"inbox": "start-passed", "backlog": "start-passed", "ready": "start-passed", "waiting": "start-passed"}},
		{name: "both passed, the due quiet in waiting and the start in backlog", opts: []appOpt{ignoreLanes([]string{"backlog"}, []string{"waiting"})}, start: past, due: past,
			want: map[string]string{"inbox": "due-overdue", "backlog": "due-overdue", "ready": "due-overdue", "in-progress": "due-overdue", "waiting": "start-passed", "icebox": "due-overdue", "bin": "due-overdue"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newAppWith(append([]appOpt{at(startNow), zone(jst)}, c.opts...)...)
			laneOf := map[string]string{}
			for _, l := range a.Cfg.Lanes {
				laneOf[mustAdd(t, a, l, AddOpts{Lane: l, Start: c.start, Due: c.due}).ID] = l
			}
			got := map[string]string{}
			for id, code := range dateWarnings(t, a) {
				got[laneOf[id]] = code
			}
			if !maps.Equal(got, c.want) {
				t.Errorf("warned lanes = %v\nwant           %v", got, c.want)
			}
		})
	}
}

// Longest past its day first, then board order; no epic focus and no automatic
// repo scope narrows the band, and a row next cannot reach says why.
func TestBriefListsPassedStartsLongestFirst(t *testing.T) {
	a := newRepeatApp(startNow)
	e := mustEpic(t, a, "not active", EpicAddOpts{})
	late := mustAdd(t, a, "late", AddOpts{Lane: "ready", Start: "2026-12-20", Repos: []string{"o/other"}})
	tie2 := mustAdd(t, a, "tie 2", AddOpts{Lane: "ready", Start: "2026-12-22", Epic: e, Repos: []string{"o/r"}})
	tie1 := mustAdd(t, a, "tie 1", AddOpts{Lane: "backlog", Start: "2026-12-22", Repos: []string{"o/r"}})
	b, err := a.Brief(QueryOpts{ScopeRepo: "o/r"}, 3, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := idsOf(b.Due.StartPassed), []string{late.ID, tie1.ID, tie2.ID}; !slices.Equal(got, want) {
		t.Errorf("start passed = %v, want %v", got, want)
	}
	if got := b.OutsideNext[late.ID]; got != "repo o/other" {
		t.Errorf("outside next of %s = %q, want its repo", late.ID, got)
	}
	if got := b.OutsideNext[tie2.ID]; got != "epic "+e {
		t.Errorf("outside next of %s = %q, want its epic", tie2.ID, got)
	}
}

// A task that is meant to sit until a day is not stale before it. Where the
// lane reads no start, the date is no reason, and neither is one that has come.
func TestStaleWaitsForAStartStillAhead(t *testing.T) {
	a, clk := newAppWith(at(startNow), zone(jst), withCfg(func(c *config.Config) {
		c.RevisitWatchLanes = map[string]bool{"waiting": true}
	}))
	est := func(o AddOpts) AddOpts {
		o.Repos, o.Value, o.Effort = []string{"o/r"}, ptr(1), ptr(1)
		return o
	}
	add := func(title, lane, start string) string {
		return mustAdd(t, a, title, est(AddOpts{Lane: lane, Start: start})).ID
	}
	queued := add("queued", "ready", "2027-06-01")
	parked := add("parked", "waiting", "2027-06-01")
	begun := add("begun early", "in-progress", "2027-06-01")
	come := add("its day has come", "ready", "2027-01-05")
	plain := add("no date", "waiting", "")

	stale := func() []string {
		t.Helper()
		sum, err := a.RevisitSummary(QueryOpts{}, 30)
		if err != nil {
			t.Fatal(err)
		}
		items, err := a.Revisit(QueryOpts{}, 30)
		if err != nil {
			t.Fatal(err)
		}
		var listed []string
		for _, it := range items {
			if slices.Contains(codesOfReasons(it.Reasons), core.RevisitStale) {
				listed = append(listed, it.Task.ID)
			}
		}
		if !slices.Equal(listed, sum.Stale) {
			t.Errorf("revisit lists %v as stale, its summary %v", listed, sum.Stale)
		}
		return slices.Sorted(slices.Values(sum.Stale))
	}
	want := func(ids ...string) []string { return slices.Sorted(slices.Values(ids)) }

	clk.t = startNow.AddDate(0, 0, 60)
	if got := stale(); !slices.Equal(got, want(begun, come, plain)) {
		t.Errorf("stale = %v, want %v and not %s or %s, whose start is ahead", got, want(begun, come, plain), queued, parked)
	}
	clk.t = startNow.AddDate(1, 0, 0)
	if got := stale(); len(got) != 5 {
		t.Errorf("stale once every start has come = %v, want all five", got)
	}
}

func codesOfReasons(rs []core.RevisitReason) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Code
	}
	return out
}

// An epic waits when nothing left in it can start before a date still ahead:
// each unfinished member is parked, held by its own start, or waiting through
// its deps on a task that is. Anything else an active epic hands nothing out
// over is stuck.
func TestAnEpicWaitsForTheDatesItsMembersWaitFor(t *testing.T) {
	type member struct {
		name, lane, start, due string
		deps                   []string
		outside                bool // a task of another epic
	}
	const jan5, jan9 = "2027-01-05", "2027-01-09"
	for _, c := range []struct {
		name    string
		opts    []appOpt
		members []member
		until   string // the day waited for, "" = stuck
		carrier string
	}{
		{name: "one start", members: []member{{name: "a", lane: "ready", start: jan5}}, until: jan5, carrier: "a"},
		{name: "the earliest of two", members: []member{{name: "a", lane: "ready", start: jan9}, {name: "b", lane: "backlog", start: jan5}}, until: jan5, carrier: "b"},
		{name: "the rest wait on the first", members: []member{
			{name: "a", lane: "ready", start: jan5}, {name: "b", lane: "backlog", deps: []string{"a"}}, {name: "c", lane: "backlog", deps: []string{"b"}}}, until: jan5, carrier: "a"},
		{name: "a parked start", members: []member{{name: "a", lane: "waiting", start: jan5}}, until: jan5, carrier: "a"},
		{name: "a parked task's earlier date", members: []member{{name: "a", lane: "waiting", start: jan5, due: jan9}}, until: jan5, carrier: "a"},
		{name: "a parked due beside a start", members: []member{{name: "a", lane: "waiting", due: jan5}, {name: "b", lane: "ready", start: jan9}}, until: jan5, carrier: "a"},
		{name: "an open task's due is not waited for", members: []member{{name: "a", lane: "ready", start: jan9, due: jan9}, {name: "b", lane: "backlog", deps: []string{"a"}, due: jan5}}, until: jan9, carrier: "a"},
		{name: "a dep on a parked task", members: []member{{name: "a", lane: "waiting", due: jan5}, {name: "b", lane: "backlog", deps: []string{"a"}}}, until: jan5, carrier: "a"},
		{name: "a dep in another epic", members: []member{{name: "x", lane: "ready", start: jan5, outside: true}, {name: "b", lane: "ready", deps: []string{"x"}}}, until: jan5, carrier: "x"},
		{name: "one held dep of two is enough", members: []member{
			{name: "x", lane: "ready", start: jan5, outside: true}, {name: "y", lane: "ready", outside: true}, {name: "b", lane: "ready", deps: []string{"y", "x"}}}, until: jan5, carrier: "x"},
		{name: "a finished dep is passed over", members: []member{{name: "d", lane: "done", start: jan5}, {name: "a", lane: "ready", deps: []string{"d"}, start: jan9}}, until: jan9, carrier: "a"},

		{name: "a member no date holds", members: []member{{name: "a", lane: "ready", start: jan5}, {name: "b", lane: "backlog"}}},
		{name: "a member whose dep is done", members: []member{{name: "d", lane: "done"}, {name: "a", lane: "ready", start: jan5}, {name: "b", lane: "backlog", deps: []string{"d"}}}},
		{name: "a dep no date holds", members: []member{{name: "a", lane: "ready", start: jan5}, {name: "y", lane: "ready", outside: true}, {name: "b", lane: "ready", deps: []string{"y"}}}},
		{name: "parked with no date", members: []member{{name: "a", lane: "waiting"}, {name: "b", lane: "backlog", deps: []string{"a"}}}},
		{name: "a dep that was dropped", opts: []appOpt{withBin()}, members: []member{{name: "a", lane: "ready", start: jan5}, {name: "z", lane: "bin", start: jan5}, {name: "b", lane: "ready", deps: []string{"z"}}}},
		{name: "a start in a lane that reads none", opts: []appOpt{ignoreLanes([]string{"backlog"}, nil)}, members: []member{{name: "a", lane: "backlog", start: jan5}}},
		{name: "a parked start in a lane that reads none", opts: []appOpt{ignoreLanes([]string{"waiting"}, nil)}, members: []member{{name: "a", lane: "waiting", start: jan5}}},
		{name: "a parked due in a lane that reads none", opts: []appOpt{ignoreLanes(nil, []string{"waiting"})}, members: []member{{name: "a", lane: "waiting", due: jan5}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, clk := newAppWith(append([]appOpt{at(startNow), zone(jst)}, c.opts...)...)
			e, other := mustEpic(t, a, "the epic", EpicAddOpts{}), mustEpic(t, a, "another", EpicAddOpts{})
			ids := map[string]string{}
			for _, m := range c.members {
				o := AddOpts{Epic: e, Lane: m.lane, Start: m.start, Due: m.due}
				if m.outside {
					o.Epic = other
				}
				for _, d := range m.deps {
					o.Deps = append(o.Deps, ids[d])
				}
				ids[m.name] = mustAdd(t, a, m.name, o).ID
			}
			mustActivate(t, a, e)
			row := rowOf(t, a, e)
			_, stuck := boxSignals(t, a)
			if signaled := slices.Contains(stuck, e); signaled != row.Stuck {
				t.Errorf("epic-stuck = %v beside the row's stuck %v", signaled, row.Stuck)
			}
			if c.until == "" {
				if row.Waiting != nil || !row.Stuck {
					t.Errorf("waiting = %+v, stuck = %v; want stuck", row.Waiting, row.Stuck)
				}
				return
			}
			if row.Waiting == nil || row.Stuck {
				t.Fatalf("waiting = %+v, stuck = %v; want it to wait until %s", row.Waiting, row.Stuck, c.until)
			}
			if day := row.Waiting.Until.In(jst).Format("2006-01-02"); day != c.until || row.Waiting.Task != ids[c.carrier] {
				t.Errorf("waits until %s for %s, want %s for %s (%s)", day, row.Waiting.Task, c.until, c.carrier, ids[c.carrier])
			}
			if warned := dateWarnings(t, a); len(warned) != 0 {
				t.Errorf("warned before the day: %v", warned)
			}
			// The day itself: the carrier's date speaks from its first instant.
			clk.t = row.Waiting.Until.Add(time.Second)
			if code := dateWarnings(t, a)[ids[c.carrier]]; code == "" {
				t.Errorf("the day it waited for came and nothing warns about %s", c.carrier)
			}
		})
	}
}

// A dep cycle (lint's dep-cycle) is walked once.
func TestAnEpicInADepCycleIsNotWaitedOnForever(t *testing.T) {
	a := newRepeatApp(startNow)
	e := mustEpic(t, a, "the epic", EpicAddOpts{})
	x, y := mustAdd(t, a, "x", AddOpts{Epic: e, Lane: "ready"}), mustAdd(t, a, "y", AddOpts{Epic: e, Lane: "ready"})
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{x.ID, y.ID}, {y.ID, x.ID}} {
		tk, _ := idx.Find(pair[0])
		tk.Deps = []string{pair[1]}
	}
	st := a.epicMemberStats(idx, a.doneSet(idx), startNow)[e]
	if st.Open != 2 || st.dateHeld != 0 || st.waiting() != nil {
		t.Errorf("stats = %+v, want two open members and no wait", st)
	}
}

// The notes that promise `furrow move <id> ready` makes a task actionable read
// the start where the move puts it: a board can ignore starts in backlog and
// read them in ready, and there the move only trades one hold for another.
func TestNoLaneMoveIsPromisedToATaskItsStartWouldHold(t *testing.T) {
	a, _ := newAppWith(at(startNow), zone(jst), ignoreLanes([]string{"backlog"}, nil))
	e := mustEpic(t, a, "cards", EpicAddOpts{})
	later := mustAdd(t, a, "later", AddOpts{Epic: e, Lane: "backlog", Start: "2027-01-05"})
	free := mustAdd(t, a, "any day", AddOpts{Epic: e, Lane: "backlog"})
	mustActivate(t, a, e)

	items, err := a.RevisitEpics(QueryOpts{}, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("revisit --epics = %+v (%v), want the one epic", items, err)
	}
	if d := items[0].Reasons[0].Detail; !strings.HasSuffix(d, "only the lane holds "+free.ID) {
		t.Errorf("detail = %q, want %s alone named and never %s", d, free.ID, later.ID)
	}
	lanes, startAhead, err := a.NextOutsideLanes(QueryOpts{})
	if err != nil || !slices.Equal(lanes, []LaneCount{{"backlog", 1}}) || startAhead != 1 {
		t.Errorf("outside next's lanes = %v and %d held by a start (%v), want backlog 1 and 1", lanes, startAhead, err)
	}
	// The promise is kept for the one named.
	for _, id := range []string{free.ID, later.ID} {
		if _, _, _, err := a.Set(id, SetOpts{Lane: ptr(a.QueueLane())}); err != nil {
			t.Fatal(err)
		}
	}
	if next, err := a.Next(QueryOpts{}); err != nil || !slices.Equal(idsOf(next), []string{free.ID}) {
		t.Errorf("next after the moves = %v (%v), want %s", idsOf(next), err, free.ID)
	}
}
