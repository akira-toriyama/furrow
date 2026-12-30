package app

import (
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// Every write reads the board once. saveIndex used to read it a SECOND time
// for the write-lint snapshot; load() keeps that copy now.
func TestWritesLoadTheBoardOnce(t *testing.T) {
	cases := []struct {
		name  string
		write func(a *App, id string) error
	}{
		{"add", func(a *App, _ string) error { _, err := a.Add("new", AddOpts{}); return err }},
		{"set --lane", func(a *App, id string) error {
			s := "ready"
			_, _, _, err := a.Set(id, SetOpts{Lane: &s})
			return err
		}},
		{"set many --clear-epic", func(a *App, id string) error {
			_, _, err := a.SetMany([]string{id}, SetOpts{ClearEpic: true})
			return err
		}},
		{"done", func(a *App, id string) error { _, err := a.Done(id); return err }},
		{"label", func(a *App, id string) error { _, err := edit(a, id, SetOpts{AddLabels: []string{"x"}}); return err }},
		{"note", func(a *App, id string) error { _, err := a.AddNote(id, "hi"); return err }},
		{"check --add", func(a *App, id string) error { _, err := a.AddChecks(id, []string{"one"}); return err }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, spy := spyApp(t)
			id := seedForEdit(t, a)
			// A FRESH App over the seeded store: the write-lint snapshot is
			// taken on an App's first write, which is where the second read
			// lived; a second write on the same App never showed it.
			fresh := NewWithStore(spy, a.Cfg, a.Clock)
			spy.loads = 0
			if err := c.write(fresh, id); err != nil {
				t.Fatal(err)
			}
			if spy.loads != 1 {
				t.Errorf("%s read the board %d times; want 1", c.name, spy.loads)
			}
		})
	}
}

// commandOn is the App of one command on a's board: its own first read of the
// board, counted. The App that seeded the board read it empty, so it has no
// `before` to report for what the seed added.
func commandOn(a *App) (*App, *loadSpy) {
	spy := &loadSpy{Store: a.Store}
	return NewWithStore(spy, a.Cfg, a.Clock), spy
}

// A write reports the task as it stood before it, and the CLI used to read
// that first: `set --due` loaded the board for the `before` and again for the
// write, `note` loaded it to tell a task from an epic and again to write. On
// a board of 2,300 tasks the two were most of what either command cost. The
// `before` is now the task as the write's own load found it (Before), and a
// note starts from the load that routed its ref (Route).
func TestAReportedWriteLoadsTheBoardOnce(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		a := newApp()
		tk := mustAdd(t, a, "seed", AddOpts{Labels: []string{"keep"}})
		cmd, spy := commandOn(a)

		res, err := cmd.Do(SetWrite(SetOpts{AddLabels: []string{"bug"}}), []string{tk.ID})
		if err != nil {
			t.Fatal(err)
		}
		before := cmd.Before(res.Tasks[0].ID)
		if spy.loads != 1 {
			t.Errorf("the board was loaded %d times, want 1", spy.loads)
		}
		if before == nil || strings.Join(before.Labels, ",") != "keep" {
			t.Fatalf("Before = %+v; want the task with the labels it had", before)
		}
		if got := strings.Join(res.Tasks[0].Labels, ","); got != "bug,keep" {
			t.Errorf("after the write the labels are %q", got)
		}
		// Each answer is the caller's own.
		before.Labels[0] = "scribbled"
		if again := cmd.Before(tk.ID); again.Labels[0] != "keep" {
			t.Errorf("a caller's edit of one answer reached the next: %v", again.Labels)
		}
	})

	t.Run("note", func(t *testing.T) {
		a := newApp()
		tk := mustAdd(t, a, "seed", AddOpts{Body: "first\n"})
		cmd, spy := commandOn(a)

		route, err := cmd.Route(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		if route.Epic {
			t.Fatal("a task id was routed to the epic store")
		}
		after, err := route.AddNote("second")
		if err != nil {
			t.Fatal(err)
		}
		if spy.loads != 1 {
			t.Errorf("the board was loaded %d times, want 1", spy.loads)
		}
		if before := cmd.Before(after.Task.ID); before == nil || !before.Updated.Equal(tk.Updated) {
			t.Errorf("Before = %+v; want the task as it stood, updated %s", before, tk.Updated)
		}
		if body, _ := a.Store.LoadBody(tk.ID); body != "first\n\nsecond\n" {
			t.Errorf("body = %q", body)
		}
	})

	// A note to an epic read the index to route the ref and again for what
	// the write did to the board, and the epics to route it, to resolve it
	// and for that same comparison, and each epic's shard on its own to ask
	// whether a write would be refused: on a board of 386 epics, most of what
	// the command cost (t-7fdv).
	t.Run("note to an epic", func(t *testing.T) {
		a := newApp()
		mustEpic(t, a, "another", EpicAddOpts{})
		id := mustEpic(t, a, "noted", EpicAddOpts{})
		was := mustLoadEpic(t, a, id)
		cmd, spy := commandOn(a)

		route, err := cmd.Route(id)
		if err != nil {
			t.Fatal(err)
		}
		if !route.Epic {
			t.Fatal("an epic id was routed to the task index")
		}
		w, err := route.AddNote("second")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cmd.WriteFindings(); err != nil {
			t.Fatal(err)
		}
		if spy.loads != 1 || spy.epicLoads != 1 || spy.shardLoads != 0 {
			t.Errorf("the index was loaded %d times, the epics %d times and one epic's shard %d times; want 1, 1 and 0",
				spy.loads, spy.epicLoads, spy.shardLoads)
		}
		if w.EpicBefore == nil || !w.EpicBefore.Updated.Equal(was.Updated) || w.Epic == nil || w.Epic.ID != id {
			t.Errorf("the write reports %+v → %+v; want the epic as it stood, updated %s, and as written", w.EpicBefore, w.Epic, was.Updated)
		}
		if body, _ := a.Store.LoadBody(id); body != "# noted\n\nsecond\n" {
			t.Errorf("body = %q", body)
		}
	})
}

// A `-q … --yes` read the board to find its tasks and again to write them, and
// under a board scope once more for each of the two notes on what the scope
// left out. The write starts from the read that found the tasks (Selection),
// which the notes share, and `set` vets its repo flags on.
func TestASelectionIsWrittenFromTheReadThatFoundIt(t *testing.T) {
	repo := "o/r"
	for _, c := range []struct {
		name string
		opts SetOpts // what `set` vets before it selects
		w    Write
	}{
		{"set", SetOpts{AddRepos: []string{repo}, Value: ptr(3)}, SetWrite(SetOpts{AddRepos: []string{repo}, Value: ptr(3)})},
		{"move", SetOpts{Value: ptr(3)}, MoveWrite("ready", nil)},
		{"done", SetOpts{Value: ptr(3)}, DoneWrite(ptr("why"))},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newApp()
			x := mustAdd(t, a, "one", AddOpts{Labels: []string{"pick"}, Repos: []string{repo}})
			y := mustAdd(t, a, "two", AddOpts{Labels: []string{"pick"}, Repos: []string{repo}})
			mustAdd(t, a, "left alone", AddOpts{Repos: []string{repo}})
			cmd, spy := commandOn(a)

			run := cmd.NewReadRun()
			if err := run.VetSet(c.opts); err != nil {
				t.Fatal(err)
			}
			o := QueryOpts{Query: "label:pick id:" + x.ID + "," + y.ID}
			chosen, err := run.Select(o)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := run.UnmatchedIDs(o); err != nil {
				t.Fatal(err)
			}
			if _, err := run.List(QueryOpts{}); err != nil {
				t.Fatal(err)
			}
			res, err := chosen.Do(c.w)
			if err != nil {
				t.Fatal(err)
			}
			if spy.loads != 1 {
				t.Errorf("the board was loaded %d times, want 1", spy.loads)
			}
			if len(res.Tasks) != 2 || len(chosen.Tasks) != 2 {
				t.Fatalf("%d tasks written of %d selected, want 2 of 2", len(res.Tasks), len(chosen.Tasks))
			}
			for _, after := range res.Tasks {
				if before := cmd.Before(after.ID); before == nil || before.Value != nil || before.Lane != "inbox" {
					t.Errorf("Before(%s) = %+v; want the task as it stood", after.ID, before)
				}
			}
		})
	}
}

// A write that is refused may leave part of its edit in the index it was given,
// so the next write of the same selection reads the board again.
func TestASelectionAfterARefusedWriteReadsTheBoardAgain(t *testing.T) {
	a := newApp()
	tk := mustAdd(t, a, "one", AddOpts{Labels: []string{"pick"}})
	cmd, spy := commandOn(a)
	chosen, err := cmd.NewReadRun().Select(QueryOpts{Query: "label:pick"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chosen.Do(SetWrite(SetOpts{AddRefs: []string{"a.go:1"}, AddDeps: []string{"t-none"}})); err == nil {
		t.Fatal("a dep on no task was taken")
	}
	res, err := chosen.Do(SetWrite(SetOpts{Value: ptr(2)}))
	if err != nil {
		t.Fatal(err)
	}
	if after := res.Tasks[0]; after.ID != tk.ID || len(after.Refs) != 0 {
		t.Errorf("the refused write's ref is on the task: %+v", after)
	}
	if spy.loads != 2 {
		t.Errorf("the board was loaded %d times, want 2", spy.loads)
	}
}

// The ids of the epics are judged on the epics the verb reads anyway. Each of
// these read every epic's shard on its own besides, 387 on the board that found
// it.
func TestAnEpicVerbReadsNoEpicOnItsOwn(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(a *App, id string) error
	}{
		{"add", func(a *App, _ string) error { _, err := a.EpicAdd("new", EpicAddOpts{}); return err }},
		{"move", func(a *App, id string) error {
			_, err := a.EpicMove([]string{id}, "shortlist", EpicMoveOpts{})
			return err
		}},
		{"rm", func(a *App, id string) error {
			_, err := a.RemoveEpic(id, RemoveOpts{Apply: true, Force: true})
			return err
		}},
		{"the preview of set --anchor", func(a *App, id string) error { _, err := a.PlanAnchor(id, "2026-08-08"); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newApp()
			mustEpic(t, a, "another", EpicAddOpts{})
			id := mustEpic(t, a, "the one", EpicAddOpts{Anchor: "2026-08-01"})
			mustAdd(t, a, "follower", AddOpts{Due: "2026-07-30", Follows: id})
			cmd, spy := commandOn(a)
			if err := c.do(cmd, id); err != nil {
				t.Fatal(err)
			}
			if spy.shardLoads != 0 {
				t.Errorf("read one epic's shard %d times, want 0", spy.shardLoads)
			}
		})
	}
}

// Before has an answer only for a task the board held when this process first
// read it.
func TestBeforeIsNilForWhatTheBoardDidNotHold(t *testing.T) {
	a := newApp()
	if got := a.Before("t-nope1"); got != nil {
		t.Errorf("an App that has read no board answered %+v", got)
	}
	tk := mustAdd(t, a, "made by this process", AddOpts{})
	if got := a.Before(tk.ID); got != nil {
		t.Errorf("a task this process made has a before: %+v", got)
	}
	cmd, _ := commandOn(a)
	if _, err := cmd.Do(SetWrite(SetOpts{Value: ptr(3)}), []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if got := cmd.Before("t-nope1"); got != nil {
		t.Errorf("an id the board does not hold answered %+v", got)
	}
}

// A Route hands the index it read to ONE write. A write that is refused may
// have edited the index it was given, so the next write of the same Route
// starts from the board, not from what the refused one left behind.
func TestARouteHandsItsLoadToOneWrite(t *testing.T) {
	a := newApp()
	tk := mustAdd(t, a, "seed", AddOpts{Body: "## Log\n\nfirst\n"})
	cmd, spy := commandOn(a)

	route, err := cmd.Route(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := route.AddNoteToSection("No such heading", "lost"); err == nil {
		t.Fatal("a note to a section the body does not have was written")
	}
	if spy.loads != 1 {
		t.Fatalf("the refused write loaded the board %d times, want 1", spy.loads)
	}
	if _, err := route.AddNote("kept"); err != nil {
		t.Fatal(err)
	}
	if spy.loads != 2 {
		t.Errorf("the write after a refused one made %d loads in all, want 2: it must not reuse the refused write's index", spy.loads)
	}
	if body, _ := a.Store.LoadBody(tk.ID); body != "## Log\n\nfirst\n\nkept\n" {
		t.Errorf("body = %q", body)
	}
}

// `set --due nonsense` names no date, which the flag alone says: the refusal
// costs no read of the board. The CLI's read for the `before` used to come
// first, so the typo waited for a load of every shard.
func TestSetRefusesAMisspelledDateBeforeReadingTheBoard(t *testing.T) {
	a := newApp()
	tk := mustAdd(t, a, "seed", AddOpts{})
	cmd, spy := commandOn(a)

	_, err := cmd.Do(SetWrite(SetOpts{Due: ptr("nonsense")}), []string{tk.ID})
	if ce := core.AsError(err); ce == nil || ce.Code != core.CodeValidation {
		t.Fatalf("err = %v; want a validation refusal", err)
	}
	if spy.loads != 0 || spy.epicLoads != 0 {
		t.Errorf("the refusal read the board: %d loads, %d epic loads", spy.loads, spy.epicLoads)
	}
}

// A batch `set -e` resolved the epic once per task; it resolves once per
// write, and EpicActivate judges and writes on one read of the epics (three
// reads used to put the slot check and the write on different snapshots).
func TestBoxWritesReadTheBoxesOnce(t *testing.T) {
	a, spy := spyApp(t)
	box, err := a.EpicAdd("epic", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		tk, err := a.Add("m", AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}
	spy.epicLoads = 0
	ref := box.ID
	if _, _, err := a.SetMany(ids, SetOpts{Epic: &ref}); err != nil {
		t.Fatal(err)
	}
	if spy.epicLoads > 2 { // validateSetOpts resolves once, resolveEpicOpt once
		t.Errorf("set -e over 3 ids read the epics %d times; want at most 2, never per task", spy.epicLoads)
	}
	spy.epicLoads = 0
	if _, _, _, err := epicActivate(a, box.ID, ""); err != nil {
		t.Fatal(err)
	}
	if spy.epicLoads != 1 {
		t.Errorf("epic move read the epics %d times; want 1", spy.epicLoads)
	}
}

// tickingClock advances a second on every read, so two reads in one write
// are tellable apart.
type tickingClock struct{ t time.Time }

func (c *tickingClock) Now() time.Time { c.t = c.t.Add(time.Second); return c.t }

// A close carries ONE instant: closed and updated used to come from two
// clock reads (closed 12:00:03, updated 12:00:06 under a ticking clock).
func TestACloseStampsOneInstant(t *testing.T) {
	for _, way := range []string{"set --lane done", "done"} {
		t.Run(way, func(t *testing.T) {
			a := newApp()
			a.Clock = &tickingClock{t: time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)}
			tk, err := a.Add("x", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			var after *core.Task
			if way == "done" {
				after, err = a.Done(tk.ID)
			} else {
				s := a.Cfg.DoneLane
				after, _, _, err = a.Set(tk.ID, SetOpts{Lane: &s})
			}
			if err != nil {
				t.Fatal(err)
			}
			if after.Closed == nil || !after.Closed.Equal(after.Updated) {
				t.Errorf("closed %v updated %v; want one instant", after.Closed, after.Updated)
			}
		})
	}
}

// tidy reports rows in canonical order (lane → priority → id), as ls does —
// it read the raw index, the one non-lint reader that did.
func TestTidyReportsInCanonicalOrder(t *testing.T) {
	a := newApp()
	done := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	idx := &core.Index{Tasks: []core.Task{
		{ID: "t-00001", Title: "ready", Lane: "ready", Priority: 10, Created: done, Updated: done, Deps: []string{"t-00003"}},
		{ID: "t-00002", Title: "backlog", Lane: "backlog", Priority: 10, Created: done, Updated: done, Deps: []string{"t-00003"}},
		{ID: "t-00003", Title: "gate", Lane: a.Cfg.DoneLane, Priority: 10, Created: done, Updated: done, Closed: &done},
	}}
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	rep, err := a.Tidy(TidyOpts{DoneDeps: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.DoneDeps) != 2 || rep.DoneDeps[0].ID != "t-00002" || rep.DoneDeps[1].ID != "t-00001" {
		t.Errorf("done_deps order = %+v; want backlog (t-00002) before ready (t-00001), as ls lists them", rep.DoneDeps)
	}
}
