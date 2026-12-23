package app

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// anchorFixture is the reschedule drill in miniature on a JST board: an epic
// with a day, a follower in it and one in another epic, a fixed date with no
// pointer, and a done follower. now is a weekday well before every due.
func anchorFixture(t *testing.T) (a *App, clk *fixedClock, epic string, follower, cross, fixed, done *core.Task) {
	t.Helper()
	a, clk = newAppWith(at(time.Date(2026, 9, 27, 3, 0, 0, 0, time.UTC)), zone(jst))
	epic = mustEpic(t, a, "会場", EpicAddOpts{Anchor: "2026-11-21"})
	other := mustEpic(t, a, "献立", EpicAddOpts{})
	follower = mustAdd(t, a, "申込書を出す", AddOpts{Epic: epic, Due: "2026-11-07T13:20", Follows: epic})
	cross = mustAdd(t, a, "試食会", AddOpts{Epic: other, Due: "2026-11-14", Follows: epic})
	fixed = mustAdd(t, a, "入金期限", AddOpts{Epic: epic, Due: "2026-10-12"})
	done = mustAdd(t, a, "済", AddOpts{Epic: epic, Due: "2026-10-01", Follows: epic})
	if _, _, err := a.moveMany([]string{done.ID}, a.Cfg.DoneLane, ""); err != nil {
		t.Fatal(err)
	}
	return
}

func dueOf(t *testing.T, a *App, id string) time.Time {
	t.Helper()
	tk, _, err := a.Get(id)
	if err != nil || tk.Due == nil {
		t.Fatalf("task %s has no due (%v)", id, err)
	}
	return *tk.Due
}

// A first set moves nothing; a move shifts every open follower by the day
// delta with its wall clock kept, across epics, and stamps only them; the
// fixed date and the done follower stay; the same day again is a no-op that
// leaves `updated` alone; the plan the preview computes is the plan the write
// applies.
func TestEpicSetAnchorMove(t *testing.T) {
	a, clk, epic, follower, cross, fixed, done := anchorFixture(t)
	before := map[string]time.Time{}
	for _, tk := range []*core.Task{follower, cross, fixed, done} {
		before[tk.ID] = dueOf(t, a, tk.ID)
	}
	clk.t = clk.t.Add(time.Hour)

	planned, err := a.PlanAnchor(epic, "2026-11-28")
	if err != nil {
		t.Fatal(err)
	}
	_, after, plan, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-11-28")})
	if err != nil {
		t.Fatal(err)
	}
	if after.Anchor != "2026-11-28" {
		t.Errorf("epic anchor = %q", after.Anchor)
	}
	if !reflect.DeepEqual(planned, plan) {
		t.Errorf("preview plan %+v != applied plan %+v", planned, plan)
	}
	if plan.From != "2026-11-21" || plan.To != "2026-11-28" || plan.Days != 7 || len(plan.Moves) != 2 || !reflect.DeepEqual(plan.Kept, []string{done.ID}) {
		t.Fatalf("plan = %+v", plan)
	}
	for _, m := range plan.Moves {
		if m.StartMove != nil || m.DueMove == nil {
			t.Fatalf("a follower with a due alone moves its due alone: %+v", m)
		}
		if m.DueMove.From.Location() != time.UTC || m.DueMove.To.Location() != time.UTC {
			t.Errorf("plan stamps must be UTC: %+v", m.DueMove)
		}
	}
	if got, want := dueOf(t, a, follower.ID), time.Date(2026, 11, 14, 13, 20, 0, 0, jst); !got.Equal(want) {
		t.Errorf("follower due = %s, want %s (wall clock kept)", got.In(jst), want)
	}
	if got, want := dueOf(t, a, cross.ID), time.Date(2026, 11, 21, 23, 59, 59, 0, jst); !got.Equal(want) {
		t.Errorf("cross-epic follower due = %s, want %s", got.In(jst), want)
	}
	for _, tk := range []*core.Task{fixed, done} {
		if got := dueOf(t, a, tk.ID); !got.Equal(before[tk.ID]) {
			t.Errorf("%s moved: %s -> %s", tk.Title, before[tk.ID], got)
		}
	}
	moved, _, _ := a.Get(follower.ID)
	kept, _, _ := a.Get(fixed.ID)
	if !moved.Updated.Equal(clk.t) || kept.Updated.Equal(clk.t) {
		t.Errorf("updated: moved %s (want %s), fixed %s (want untouched)", moved.Updated, clk.t, kept.Updated)
	}

	clk.t = clk.t.Add(time.Hour)
	b2, a2, plan2, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-11-28")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.Moves) != 0 || !b2.Updated.Equal(a2.Updated) || !dueOf(t, a, follower.ID).Equal(moved.Due.UTC()) {
		t.Errorf("a same-day set must be a no-op: plan %+v, updated %s -> %s", plan2, b2.Updated, a2.Updated)
	}

	// Backwards, and the preview's arithmetic with it.
	_, _, plan3, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-11-20")})
	if err != nil || plan3.Days != -8 {
		t.Fatalf("a move back: %+v, %v", plan3, err)
	}
	if got, want := dueOf(t, a, follower.ID), time.Date(2026, 11, 6, 13, 20, 0, 0, jst); !got.Equal(want) {
		t.Errorf("follower due after -8d = %s, want %s", got.In(jst), want)
	}
}

// A first set on an epic with followers already pointing at it (a cleared and
// re-set day) declares the dues as they are; a clear discloses the followers
// and lint names them; a hand-edited follower the move cannot shift refuses
// the whole move up front with every id in details.
func TestEpicSetAnchorClearAndRefusals(t *testing.T) {
	a, _, epic, follower, cross, _, done := anchorFixture(t)
	dueBefore := dueOf(t, a, follower.ID)
	_, after, plan, err := a.EpicSet(epic, EpicSetOpts{ClearAnchor: true})
	if err != nil {
		t.Fatal(err)
	}
	if after.Anchor != "" || plan.To != "" || plan.From != "2026-11-21" || !reflect.DeepEqual(plan.Followers, []string{follower.ID, cross.ID}) {
		t.Errorf("clear plan = %+v, epic anchor %q", plan, after.Anchor)
	}
	ps, _ := a.Lint()
	if got := problemsWithCode(ps, "anchor-unset"); len(got) != 2 {
		t.Errorf("anchor-unset findings = %+v (the done follower is exempt)", got)
	}
	if _, _, _, err := a.Set(cross.ID, SetOpts{Follows: ptr(epic)}); err == nil {
		t.Error("a task cannot follow an epic that has no day")
	}
	_, _, plan, err = a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-12-05")})
	if err != nil || plan.From != "" || len(plan.Moves) != 0 {
		t.Fatalf("re-setting the day is a first set: %+v, %v", plan, err)
	}
	if !dueOf(t, a, follower.ID).Equal(dueBefore) {
		t.Error("a first set moved a follower")
	}
	if ps, _ = a.Lint(); len(problemsWithCode(ps, "anchor-unset")) != 0 {
		t.Error("anchor-unset should clear once the epic has a day again")
	}

	// A hand-edited follower: a rule planted beside the pointer.
	handEditRepeat(t, a, cross.ID, "FREQ=WEEKLY", ptr(dueOf(t, a, cross.ID)))
	ps, _ = a.Lint()
	if got := problemsWithCode(ps, "anchor-on-repeat"); len(got) != 1 || got[0].ID != cross.ID {
		t.Errorf("anchor-on-repeat = %+v", got)
	}
	_, _, _, err = a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-12-12")})
	ce, ok := err.(*core.Error)
	if !ok || ce.Code != core.CodeValidation || ce.Subject != epic {
		t.Fatalf("a move over a repeating follower must refuse: %v", err)
	}
	if d, _ := ce.Details.(map[string]any); !reflect.DeepEqual(d["repeating"], []string{cross.ID}) {
		t.Errorf("details.repeating = %v", ce.Details)
	}
	e, _, _ := a.Store.LoadEpic(epic)
	if e.Anchor != "2026-12-05" || !dueOf(t, a, follower.ID).Equal(dueBefore) {
		t.Errorf("a refused move wrote something: anchor %q, follower due %s", e.Anchor, dueOf(t, a, follower.ID))
	}
	_ = done
	for _, bad := range []string{"", "2026-13-45", "next week"} {
		if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr(bad)}); err == nil {
			t.Errorf("EpicSet --anchor %q must be refused", bad)
		}
	}
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-12-12"), ClearAnchor: true}); err == nil {
		t.Error("--follows beside --clear-follows must be refused")
	}
	if _, err := a.EpicAdd("bad", EpicAddOpts{Anchor: "2026-02-30"}); err == nil {
		t.Error("epic add with a bad day must be refused")
	}
}

// The task side: the pointer needs a date (this write's counts; a start alone
// is anchor_start_test.go's), refuses a rule, resolves the epic strictly with
// the day-shaped hint, goes with a task's only date on --clear-due, and the
// batch names every offender before writing anything.
func TestSetAnchorInvariants(t *testing.T) {
	a, _, epic, follower, _, fixed, _ := anchorFixture(t)
	undated := mustAdd(t, a, "undated", AddOpts{Epic: epic})
	weekly := mustAddRepeating(t, a, "weekly", "2026-10-05", "weekly", AddOpts{Epic: epic})

	_, _, _, err := a.Set(undated.ID, SetOpts{Follows: ptr(epic)})
	ce, ok := err.(*core.Error)
	if !ok || ce.Code != core.CodeValidation || ce.Subject != undated.ID {
		t.Fatalf("undated: %v", err)
	}
	if d, _ := ce.Details.(map[string]any); !reflect.DeepEqual(d["undated"], []string{undated.ID}) {
		t.Errorf("details.undated = %v", ce.Details)
	}
	if got, _, _, err := a.Set(undated.ID, SetOpts{Follows: ptr(epic), Due: ptr("2026-11-20")}); err != nil || got.Follows != epic {
		t.Errorf("--due and --anchor in one write: %v, %+v", err, got)
	}
	_, _, _, err = a.Set(weekly.ID, SetOpts{Follows: ptr(epic)})
	if ce, ok = err.(*core.Error); !ok || ce.Code != core.CodeValidation {
		t.Fatalf("repeating: %v", err)
	}
	if d, _ := ce.Details.(map[string]any); !reflect.DeepEqual(d["repeating"], []string{weekly.ID}) {
		t.Errorf("details.repeating = %v", ce.Details)
	}
	if got, _, _, err := a.Set(weekly.ID, SetOpts{Follows: ptr(epic), ClearRepeat: true}); err != nil || got.Follows != epic || got.Repeat != "" {
		t.Errorf("--clear-repeat and --anchor in one write: %v, %+v", err, got)
	}
	if _, _, _, err := a.Set(fixed.ID, SetOpts{Follows: ptr(epic), Repeat: ptr("weekly")}); err == nil {
		t.Error("--anchor beside --repeat must be refused")
	}
	if _, _, _, err := a.Set(fixed.ID, SetOpts{Follows: ptr(epic), ClearDue: true}); err == nil {
		t.Error("--follows on a task whose only date --clear-due removes must be refused")
	}
	if _, _, _, err := a.Set(fixed.ID, SetOpts{Follows: ptr(epic), ClearDue: true, ClearStart: true}); err == nil || !strings.Contains(err.Error(), "which leave none") {
		t.Errorf("--follows beside both clears must be refused for the flags alone: %v", err)
	}
	if _, _, _, err := a.Set(fixed.ID, SetOpts{Repeat: ptr("weekly")}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.Set(fixed.ID, SetOpts{Follows: ptr(epic)}); err == nil {
		t.Error("a task that already repeats cannot take a pointer")
	}
	_, _, _, err = a.Set(fixed.ID, SetOpts{Follows: ptr("2026-11-28"), ClearRepeat: true})
	if err == nil || !strings.Contains(err.Error(), "furrow epic set <epic> --anchor 2026-11-28") {
		t.Errorf("a day where the epic goes: %v", err)
	}
	if _, _, _, err := a.Set(fixed.ID, SetOpts{Follows: ptr("no-such-epic"), ClearRepeat: true}); err == nil {
		t.Error("an unknown epic must be refused")
	}

	cleared, _, _, err := a.Set(follower.ID, SetOpts{ClearDue: true})
	if err != nil || cleared.Follows != "" || cleared.Due != nil {
		t.Errorf("--clear-due must take the pointer with it: %v, %+v", err, cleared)
	}
	if got, _, _, err := a.Set(undated.ID, SetOpts{ClearFollows: true}); err != nil || got.Follows != "" || got.Due == nil {
		t.Errorf("--clear-follows keeps the due: %v, %+v", err, got)
	}

	// All-or-nothing across the batch.
	bare := mustAdd(t, a, "bare", AddOpts{Epic: epic})
	_, _, err = a.SetMany([]string{undated.ID, bare.ID}, SetOpts{Follows: ptr(epic)})
	if ce, ok = err.(*core.Error); !ok || ce.Subject != "" {
		t.Fatalf("batch with an undated id: %v", err)
	}
	if again, _, _ := a.Get(undated.ID); again.Follows != "" {
		t.Error("the batch wrote the dated task despite the refusal")
	}

	// Add: the same two invariants, before anything is written.
	if _, err := a.Add("no due", AddOpts{Epic: epic, Follows: epic}); err == nil {
		t.Error("add --follows without a date must be refused")
	}
	if _, err := a.Add("rule", AddOpts{Epic: epic, Follows: epic, Due: "2026-11-01", Repeat: "weekly"}); err == nil {
		t.Error("add --follows beside --repeat must be refused")
	}
	if n := len(idsOf(mustList(t, a, QueryOpts{Query: "follows:" + epic}))); n != 3 {
		t.Errorf("follows: selects the three pointers (cross, done, undated-now-dated), got %d", n)
	}
	if got := idsOf(mustList(t, a, QueryOpts{Query: "has:due no:follows"})); !slices.Contains(got, fixed.ID) {
		t.Errorf("has:due no:follows should list the fixed date, got %v", got)
	}
}

// A follower with no date can only come from a hand-edit (every write path
// refuses it); the move still has to see it, and refuses the whole move with
// details.undated — the preview the same way, before anything is written.
func TestEpicSetAnchorRefusesAHandEditedUndatedFollower(t *testing.T) {
	a, _, epic, follower, _, _, _ := anchorFixture(t)
	bare := mustAdd(t, a, "bare", AddOpts{Epic: epic})
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for i := range idx.Tasks {
		if idx.Tasks[i].ID == bare.ID {
			idx.Tasks[i].Follows = epic
		}
	}
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	dueBefore := dueOf(t, a, follower.ID)

	for name, try := range map[string]func() error{
		"preview": func() error { _, err := a.PlanAnchor(epic, "2026-11-28"); return err },
		"apply":   func() error { _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("2026-11-28")}); return err },
	} {
		ce, ok := try().(*core.Error)
		if !ok || ce.Code != core.CodeValidation || ce.Subject != epic {
			t.Fatalf("%s over an undated follower must refuse on the epic: %v", name, ce)
		}
		d, _ := ce.Details.(map[string]any)
		if !reflect.DeepEqual(d["undated"], []string{bare.ID}) {
			t.Errorf("%s: details.undated = %v, want [%s]", name, d["undated"], bare.ID)
		}
		if _, has := d["repeating"]; has {
			t.Errorf("%s: details.repeating must be absent when no follower repeats: %v", name, d["repeating"])
		}
		if !strings.Contains(ce.Msg, "1 with no start and no due ("+bare.ID+")") {
			t.Errorf("%s: the message must count and name the undated follower: %s", name, ce.Msg)
		}
	}
	e, _, _ := a.Store.LoadEpic(epic)
	if e.Anchor != "2026-11-21" || !dueOf(t, a, follower.ID).Equal(dueBefore) {
		t.Errorf("a refused move wrote something: anchor %q, follower due %s", e.Anchor, dueOf(t, a, follower.ID))
	}
}

// A follower whose shifted due would leave the years a shard can hold: the
// move refuses on that task (dateField.storable, with the task as subject) and
// writes nothing — the last refusal in the plan walk.
func TestEpicSetAnchorRefusesAFollowerShiftedPastYear9999(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 9, 27, 3, 0, 0, 0, time.UTC)), zone(jst))
	epic := mustEpic(t, a, "far", EpicAddOpts{Anchor: "9999-12-20"})
	edge := mustAdd(t, a, "edge", AddOpts{Epic: epic, Due: "9999-12-31", Follows: epic})
	dueBefore := dueOf(t, a, edge.ID)
	_, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: ptr("9999-12-31")})
	ce, ok := err.(*core.Error)
	if !ok || ce.Code != core.CodeValidation || ce.Subject != edge.ID || !strings.Contains(ce.Msg, "moving "+edge.ID+"'s due by +11d lands in year 10000") {
		t.Fatalf("a follower shifted past year 9999 must refuse on the task: %v", err)
	}
	e, _, _ := a.Store.LoadEpic(epic)
	if e.Anchor != "9999-12-20" || !dueOf(t, a, edge.ID).Equal(dueBefore) {
		t.Errorf("a refused move wrote something: anchor %q, due %s", e.Anchor, dueOf(t, a, edge.ID))
	}
}

func mustList(t *testing.T, a *App, o QueryOpts) []core.Task {
	t.Helper()
	o.Repo = ""
	tasks, err := a.List(o)
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

// epic rm counts followers as references and --force unpoints them, dues kept.
func TestRemoveEpicSeversFollowers(t *testing.T) {
	a, _, epic, follower, cross, fixed, _ := anchorFixture(t)
	_, err := a.RemoveEpic(epic, RemoveOpts{Apply: true})
	ce, ok := err.(*core.Error)
	if !ok || ce.Kind != core.KindReferenced {
		t.Fatalf("rm with followers: %v", err)
	}
	rep, err := a.RemoveEpic(epic, RemoveOpts{Apply: true, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.References.Followers) != 3 {
		t.Errorf("followers = %+v", rep.References.Followers)
	}
	for _, tk := range []*core.Task{follower, cross, fixed} {
		got, _, _ := a.Get(tk.ID)
		if got.Follows != "" || got.Due == nil {
			t.Errorf("%s after --force: anchor %q, due %v", tk.Title, got.Follows, got.Due)
		}
	}
}

// show resolves the pointer to the epic, its title and its day.
func TestShowResolvesAnchor(t *testing.T) {
	a, _, epic, follower, _, _, _ := anchorFixture(t)
	entries, _, err := a.ShowBatch([]string{follower.ID}, false)
	if err != nil || len(entries) != 1 || entries[0].Task == nil {
		t.Fatalf("show: %v", err)
	}
	ref := entries[0].Task.AnchorRef
	if ref == nil || ref.ID != epic || ref.Title != "会場" || ref.Date != "2026-11-21" {
		t.Errorf("AnchorRef = %+v", ref)
	}
}
