package app

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// startNow is a noon in JST, so neither end of a bare day is now.
var startNow = time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)

func stored(t *testing.T, a *App, id string) *core.Task {
	t.Helper()
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	tk, i := idx.Find(id)
	if i < 0 {
		t.Fatalf("task %s is gone", id)
	}
	return tk
}

// A bare `--start` day is that day's FIRST instant in the board's calendar, the
// mirror of a bare --due. Santiago has no midnight on 2026-09-06 (it springs
// forward at 00:00), where a naive midnight lands on the day before and would
// let the task out an hour early.
func TestStartBindsTheFirstInstantOfADay(t *testing.T) {
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skip("no tzdata for America/Santiago")
	}
	for _, c := range []struct {
		name, in string
		loc      *time.Location
		want     time.Time
	}{
		{"a bare day", "2026-12-30", jst, time.Date(2026, 12, 30, 0, 0, 0, 0, jst)},
		{"a day with no midnight", "2026-09-06", santiago, time.Date(2026, 9, 6, 4, 0, 0, 0, time.UTC)},
		{"a wall-clock minute", "2026-12-30T10:30", jst, time.Date(2026, 12, 30, 10, 30, 0, 0, jst)},
		{"an RFC3339 instant", "2026-12-30T10:30:00Z", jst, time.Date(2026, 12, 30, 10, 30, 0, 0, time.UTC)},
		{"an offset from now", "+1d", jst, startNow.Add(24 * time.Hour)},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newAppWith(at(startNow), zone(c.loc))
			added := mustAdd(t, a, "added", AddOpts{Start: c.in})
			set := mustAdd(t, a, "set", AddOpts{})
			if _, _, _, err := a.Set(set.ID, SetOpts{Start: &c.in}); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{added.ID, set.ID} {
				got := stored(t, a, id).Start
				if got == nil || !got.Equal(c.want) {
					t.Errorf("--start %s = %v, want %s", c.in, got, c.want.In(c.loc))
				}
			}
			if day, _, ok := strings.Cut(c.in, "T"); ok || !strings.HasPrefix(c.in, "+") {
				found, err := a.List(QueryOpts{Query: "start:" + day})
				if err != nil || len(found) != 2 {
					t.Errorf("-q start:%s finds %d task(s) (%v), want the 2 written for that day", day, len(found), err)
				}
			}
		})
	}
}

func TestStartSpellingRefusals(t *testing.T) {
	a := newDueApp(startNow)
	tk := mustAdd(t, a, "task", AddOpts{})
	for in, want := range map[string]string{
		"":           "--clear-start",
		"tomorrow":   "is not a date",
		"+0d":        "holds nothing back",
		"2026-02-29": "February 29",
	} {
		_, _, _, err := a.Set(tk.ID, SetOpts{Start: &in})
		fe := core.AsError(err)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, want) || !strings.Contains(fe.Msg, "--start") {
			t.Errorf("--start %q = %v, want exit 2 naming --start and saying %q", in, err, want)
		}
	}
}

// The three surfaces that say what can be started now — next, is:actionable and
// ★ — hold a task back until its start date, and let it out at that instant.
func TestStartHoldsATaskOutOfNextUntilItComes(t *testing.T) {
	a, clk := newAppWith(at(startNow), zone(jst))
	held := mustAdd(t, a, "New Year cards", AddOpts{Lane: "ready", Start: "2026-12-30"})
	free := mustAdd(t, a, "no date", AddOpts{Lane: "ready"})
	begun := mustAdd(t, a, "begun early", AddOpts{Lane: "in-progress", Start: "2026-12-30"})
	past := mustAdd(t, a, "its day has come", AddOpts{Lane: "ready", Start: "2026-12-01"})
	early := mustAdd(t, a, "not in a next lane", AddOpts{Lane: "backlog", Start: "2026-12-30"})

	check := func(when string, want []string, heldN int) {
		t.Helper()
		next, err := a.Next(QueryOpts{})
		if err != nil {
			t.Fatal(err)
		}
		query, err := a.List(QueryOpts{Query: "is:actionable"})
		if err != nil {
			t.Fatal(err)
		}
		items, err := a.ListItems(QueryOpts{})
		if err != nil {
			t.Fatal(err)
		}
		var stars []string
		for _, it := range items {
			if it.Actionable {
				stars = append(stars, it.Task.ID)
			}
		}
		slices.Sort(want)
		slices.Sort(stars)
		for name, got := range map[string][]string{"next": idsOf(next), "is:actionable": idsOf(query), "★": stars} {
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%s: %s = %v, want %v", when, name, got, want)
			}
		}
		top, n, err := a.NextAndHeld(QueryOpts{Limit: 1})
		if err != nil || n != heldN || len(top) != 1 {
			t.Errorf("%s: next -n1 lists %d and counts %d held (%v), want 1 and %d", when, len(top), n, err, heldN)
		}
		brief, err := a.Brief(QueryOpts{}, 1, 0)
		if err != nil || brief.NextHeldByStart != heldN || brief.NextTotal != len(want) {
			t.Errorf("%s: brief counts %d held, %d next (%v), want %d and %d", when, brief.NextHeldByStart, brief.NextTotal, err, heldN, len(want))
		}
	}
	check("six days before", []string{free.ID, begun.ID, past.ID}, 1)
	if _, n, err := a.NextAndHeld(QueryOpts{Lanes: []string{"backlog"}}); err != nil || n != 1 {
		t.Errorf("--lanes backlog holds back %d (%v), want the 1 dated task there", n, err)
	}
	if lanes, _, err := a.NextOutsideLanes(QueryOpts{}); err != nil || len(lanes) != 0 {
		t.Errorf("NextOutsideLanes = %v (%v): moving %s would not put it in next, so it must not be counted", lanes, err, early.ID)
	}
	clk.t = time.Date(2026, 12, 29, 14, 59, 59, 0, time.UTC)
	check("the second before", []string{free.ID, begun.ID, past.ID}, 1)
	clk.t = time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	check("on the instant", []string{held.ID, free.ID, begun.ID, past.ID}, 0)
}

// The count is of the tasks a start date ALONE leaves out: one that a filter, the
// epic scope or an open dep leaves out as well is not in it, and the limit does
// not cap it. So it is what the same read lists more of once the day has come.
func TestNextCountsOnlyWhatTheStartAloneLeavesOut(t *testing.T) {
	a, clk := newAppWith(at(startNow), zone(jst))
	focus, other := mustEpic(t, a, "focus", EpicAddOpts{}), mustEpic(t, a, "not active", EpicAddOpts{})
	mustActivate(t, a, focus)
	here, lib := []string{"o/here"}, []string{"o/lib"}
	open := mustAdd(t, a, "still open", AddOpts{Lane: "backlog", Epic: focus, Repos: here})
	mustAdd(t, a, "no date", AddOpts{Lane: "ready", Epic: focus, Repos: here, Labels: []string{"post"}})
	for title, o := range map[string]AddOpts{
		"in the focus":              {Epic: focus, Repos: here, Labels: []string{"post"}},
		"in no epic":                {NoEpic: true, Repos: here},
		"assigned from another":     {Epic: other, Repos: lib, AssigneeRepo: "o/here"},
		"in an epic not active":     {Epic: other, Repos: here},
		"in another repo":           {Epic: focus, Repos: lib},
		"waits on an open dep, too": {Epic: focus, Repos: here, Deps: []string{open.ID}},
	} {
		o.Lane, o.Start = "ready", "2026-12-30"
		mustAdd(t, a, title, o)
	}
	for _, c := range []struct {
		name string
		o    QueryOpts
		want int
	}{
		{"the repo's next", QueryOpts{ScopeRepo: "o/here"}, 3},
		{"-n1", QueryOpts{ScopeRepo: "o/here", Limit: 1}, 3},
		{"--all-epics", QueryOpts{ScopeRepo: "o/here", AllEpics: true}, 4},
		{"--all-epics -n1", QueryOpts{ScopeRepo: "o/here", AllEpics: true, Limit: 1}, 4},
		{"-e", QueryOpts{ScopeRepo: "o/here", Epic: focus}, 1},
		{"--label", QueryOpts{ScopeRepo: "o/here", Label: "post"}, 1},
		{"-q", QueryOpts{ScopeRepo: "o/here", Query: "label:post"}, 1},
		{"--all-repos", QueryOpts{}, 3},
	} {
		clk.t = startNow
		_, held, err := a.NextAndHeld(c.o)
		if err != nil || held != c.want {
			t.Errorf("%s: %d held back (%v), want %d", c.name, held, err, c.want)
		}
		c.o.Limit = 0
		now, err := a.Next(c.o)
		if err != nil {
			t.Fatal(err)
		}
		clk.t = time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
		then, still, err := a.NextAndHeld(c.o)
		if err != nil || still != 0 || len(then)-len(now) != held {
			t.Errorf("%s: %d listed now and %d on the day (%v, %d still held), so the count must be the difference, not %d", c.name, len(now), len(then), err, still, held)
		}
	}
}

// [start].ignore_lanes is the board's answer, an empty one included; the done
// lane is skipped whatever it says.
func TestStartIgnoreLanes(t *testing.T) {
	a, _ := newAppWith(at(startNow), zone(jst), withCfg(func(c *config.Config) { c.StartIgnoreLanes = map[string]bool{} }))
	begun := mustAdd(t, a, "begun early", AddOpts{Lane: "in-progress", Start: "2026-12-30"})
	done := mustAdd(t, a, "finished early", AddOpts{Lane: "done", Start: "2026-12-30"})
	if next, err := a.Next(QueryOpts{}); err != nil || len(next) != 0 {
		t.Errorf("next = %v (%v), want in-progress held back too", idsOf(next), err)
	}
	if !a.HeldByStart(stored(t, a, begun.ID)) || a.HeldByStart(stored(t, a, done.ID)) {
		t.Error("with no lane ignored, in-progress is held back and the done lane is still not")
	}
}

// Every write that touches either date refuses to leave the start after the due,
// and writes nothing; the same instant for both is legal.
func TestStartAfterDueIsRefused(t *testing.T) {
	a := newRepeatApp(startNow)
	tk := mustAdd(t, a, "report", AddOpts{Start: "2026-12-28", Due: "2026-12-30"})
	before := *stored(t, a, tk.ID)
	for name, o := range map[string]SetOpts{
		"--start":       {Start: strp("2026-12-31")},
		"--due":         {Due: strp("2026-12-27")},
		"--due-shift":   {DueShift: strp("-3d")},
		"both, crossed": {Start: strp("2027-01-02"), Due: strp("2027-01-01")},
		"with a title":  {Start: strp("2026-12-31"), Title: strp("renamed")},
	} {
		_, _, _, err := a.Set(tk.ID, o)
		fe := core.AsError(err)
		if fe == nil || fe.Code != core.CodeValidation || fe.Subject != tk.ID {
			t.Errorf("set %s = %v, want exit 2 about %s", name, err, tk.ID)
			continue
		}
		if want := "furrow set " + tk.ID + " --start <date> --due <date>"; !strings.Contains(fe.Msg, want) {
			t.Errorf("set %s must show the write of both dates %q: %s", name, want, fe.Msg)
		}
		if got := *stored(t, a, tk.ID); !reflect.DeepEqual(got, before) {
			t.Errorf("set %s was refused but wrote %+v", name, got)
		}
	}
	for name, f := range map[string]func() error{
		"add": func() error {
			_, err := a.Add("crossed", AddOpts{Start: "2026-12-31", Due: "2026-12-30"})
			return err
		},
		"add --batch": func() error {
			_, _, err := a.AddBatch([]BatchSpec{
				{AddSpec: AddSpec{Title: "fine"}},
				{AddSpec: AddSpec{Title: "crossed", AddOpts: AddOpts{Start: "2026-12-31", Due: "2026-12-30"}}},
			})
			return err
		},
	} {
		field := "`--start` has to be"
		if name == "add --batch" { // a line has keys, not flags
			field = "`start` has to be"
		}
		if fe := core.AsError(f()); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, field) {
			t.Errorf("%s = %v, want exit 2 saying %q", name, fe, field)
		}
	}
	if all, err := a.List(QueryOpts{}); err != nil || len(all) != 1 {
		t.Errorf("a refused add wrote: %v (%v)", idsOf(all), err)
	}

	same := "2026-12-31T09:00"
	if _, _, _, err := a.Set(tk.ID, SetOpts{Start: &same, Due: &same}); err != nil {
		t.Errorf("the same instant for both must pass: %v", err)
	}
	if _, err := a.Add("same", AddOpts{Start: "+1d", Due: "+1d"}); err != nil {
		t.Errorf("one offset for both must be one instant: %v", err)
	}
	// Moving both past each other in one write is judged on where they end.
	if _, _, _, err := a.Set(tk.ID, SetOpts{Start: strp("2027-02-01"), Due: strp("2027-02-02")}); err != nil {
		t.Errorf("moving both at once must pass: %v", err)
	}
}

// A write of several tasks names every one it would leave crossed, up front, and
// a selection's preview marks the same rows.
func TestStartAfterDueNamesEveryTask(t *testing.T) {
	a := newRepeatApp(startNow)
	one := mustAdd(t, a, "one", AddOpts{Start: "2026-12-28", Due: "2026-12-30"})
	two := mustAdd(t, a, "two", AddOpts{Start: "2026-12-29", Due: "2026-12-30"})
	open := mustAdd(t, a, "open-ended", AddOpts{Due: "2026-12-30"})
	ids, o := []string{one.ID, two.ID, open.ID}, SetOpts{DueShift: strp("-4d")}

	_, _, err := a.SetMany(ids, o)
	fe := core.AsError(err)
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("SetMany = %v, want exit 2", err)
	}
	details, _ := fe.Details.(map[string]any)
	if got, _ := details["start_after_due"].([]string); !slices.Equal(got, []string{one.ID, two.ID}) {
		t.Errorf("details.start_after_due = %v, want %v", got, []string{one.ID, two.ID})
	}
	if got := stored(t, a, open.ID).Due; !got.Equal(*open.Due) {
		t.Error("a refused batch moved a row that was fine")
	}
	pv, err := a.PreviewWrite(SetWrite(o), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Refusals) != 1 || !slices.Equal(pv.Refusals[0].IDs, []string{one.ID, two.ID}) {
		t.Errorf("preview refusals = %+v, want the two crossed rows", pv.Refusals)
	}
}

// A merge can leave a start after its due (each clone wrote one of them). Such a
// task takes every edit that has nothing to do with its dates, and the writes
// that mend it.
func TestACrossedTaskStillTakesOtherEdits(t *testing.T) {
	a := newRepeatApp(startNow)
	tk := mustAdd(t, a, "merged", AddOpts{Lane: "backlog", Due: "2026-12-30"})
	cross := func() {
		t.Helper()
		idx, err := a.load()
		if err != nil {
			t.Fatal(err)
		}
		m, _ := idx.Find(tk.ID)
		m.Start = ptr(time.Date(2027, 1, 5, 0, 0, 0, 0, jst))
		if err := a.saveIndex(idx); err != nil {
			t.Fatal(err)
		}
	}
	cross()
	for name, o := range map[string]SetOpts{
		"title": {Title: strp("renamed")},
		"lane":  {Lane: strp("ready")},
		"value": {Value: ptr(3)},
	} {
		if _, _, _, err := a.Set(tk.ID, o); err != nil {
			t.Errorf("set %s on a crossed task: %v", name, err)
		}
	}
	if _, _, _, err := a.Set(tk.ID, SetOpts{Due: strp("2026-12-31")}); err == nil {
		t.Error("a --due that leaves the pair crossed must be refused")
	}
	for name, o := range map[string]SetOpts{
		"clear the start":  {ClearStart: true},
		"clear the due":    {ClearDue: true},
		"push the due out": {Due: strp("2027-01-06")},
	} {
		if _, _, _, err := a.Set(tk.ID, SetOpts{Due: strp("2026-12-30"), ClearStart: true}); err != nil {
			t.Fatal(err)
		}
		cross()
		if _, _, _, err := a.Set(tk.ID, o); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The start goes on to the next occurrence with the due, as many days before it
// as on the closed one (repeat_start_test.go has the cases). This is the batch
// close's path to the same answer.
func TestTheNextOccurrenceStartsAsFarBeforeItsDue(t *testing.T) {
	a := newRepeatApp(startNow)
	tk := mustAdd(t, a, "weekly", AddOpts{Lane: "ready", Start: "2026-12-25", Due: "2026-12-27", Repeat: "weekly on sun"})
	if _, _, err := a.DoneMany([]string{tk.ID}, nil); err != nil {
		t.Fatal(err)
	}
	next := other(t, a, tk.ID)
	if !isAt(next.Start, sod(2027, 1, 1)) || !isAt(next.Due, eod(2027, 1, 3)) {
		t.Errorf("the next occurrence: start %v, due %v; want 2027-01-01 and 2027-01-03", next.Start, next.Due)
	}
	if stored(t, a, tk.ID).Start == nil {
		t.Error("the closed occurrence lost its start")
	}
}

func TestClearStart(t *testing.T) {
	a := newRepeatApp(startNow)
	tk := mustAdd(t, a, "task", AddOpts{Lane: "ready", Start: "2026-12-28", Due: "2026-12-30"})
	got, _, _, err := a.Set(tk.ID, SetOpts{ClearStart: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Start != nil || got.Due == nil {
		t.Errorf("after --clear-start: start %v, due %v; want only the start gone", got.Start, got.Due)
	}
	if next, err := a.Next(QueryOpts{}); err != nil || len(next) != 1 {
		t.Errorf("next = %v (%v), want the task back", idsOf(next), err)
	}
}

func TestStartInQueriesAndSort(t *testing.T) {
	a := newRepeatApp(startNow)
	late := mustAdd(t, a, "late", AddOpts{Start: "2026-12-30"})
	soon := mustAdd(t, a, "soon", AddOpts{Start: "2026-12-25"})
	past := mustAdd(t, a, "past", AddOpts{Start: "2026-12-01"})
	none := mustAdd(t, a, "none", AddOpts{Due: "2026-12-30"})
	for _, c := range []struct {
		o    QueryOpts
		want []string
	}{
		{QueryOpts{Query: "start:>+0d", Sort: "start", Reverse: true}, []string{soon.ID, late.ID}},
		{QueryOpts{Query: "has:start", Sort: "start"}, []string{late.ID, soon.ID, past.ID}},
		{QueryOpts{Query: "no:start"}, []string{none.ID}},
		{QueryOpts{Query: "start:2026-12-25..2026-12-30", Sort: "start"}, []string{late.ID, soon.ID}},
		{QueryOpts{Query: "start:<2026-12-25"}, []string{past.ID}},
		{QueryOpts{Sort: "start"}, []string{late.ID, soon.ID, past.ID, none.ID}},
		{QueryOpts{Sort: "start", Reverse: true}, []string{past.ID, soon.ID, late.ID, none.ID}},
	} {
		got, err := a.List(c.o)
		if err != nil {
			t.Errorf("%+v: %v", c.o, err)
			continue
		}
		if ids := idsOf(got); !slices.Equal(ids, c.want) {
			t.Errorf("-q %q --sort %q reverse=%v = %v, want %v", c.o.Query, c.o.Sort, c.o.Reverse, ids, c.want)
		}
	}
}

// epic-stuck names the members only their lane holds, the ones a move makes
// actionable. A member its start date holds is not one of them, in any lane.
func TestStuckEpicDoesNotNameAMemberItsStartHolds(t *testing.T) {
	a := newRepeatApp(startNow)
	e, err := a.EpicAdd("cards", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	mustAdd(t, a, "queued", AddOpts{Epic: e.ID, Lane: "ready", Start: "2026-12-30"})
	mustAdd(t, a, "planned", AddOpts{Epic: e.ID, Lane: "backlog", Start: "2026-12-30"})
	free := mustAdd(t, a, "any day", AddOpts{Epic: e.ID, Lane: "backlog"})
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	st := a.epicMemberStats(idx, a.doneSet(idx), startNow)[e.ID]
	if st.Actionable != 0 || !slices.Equal(st.laneHeld, []string{free.ID}) {
		t.Errorf("actionable %d, laneHeld %v; want none, and only %s", st.Actionable, st.laneHeld, free.ID)
	}
}
