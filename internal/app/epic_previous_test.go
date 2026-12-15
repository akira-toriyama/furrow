package app

import (
	"testing"
	"time"
)

// activateAndLeave activates id at the clock's current instant and deactivates
// it again, so the epic has its `activated` but holds no slot.
func activateAndLeave(t *testing.T, a *App, id string) {
	t.Helper()
	if _, _, _, err := a.EpicActivate(id, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.EpicDeactivate(id, ""); err != nil {
		t.Fatal(err)
	}
}

// The suggestion is the open epic sharing a free repo with the epic being left
// that was activated last — computed from each epic's `activated`, with no
// "previous" pointer stored.
func TestPreviousActiveSuggest(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ea, err := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	if err != nil {
		t.Fatal(err)
	}
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})

	activateAndLeave(t, a, ea.ID)
	clk.t = clk.t.Add(5 * time.Minute)
	if _, _, _, err := a.EpicActivate(eb.ID, "switching"); err != nil {
		t.Fatal(err)
	}

	// Closing b: the only candidate with a record is a.
	prev, held := a.PreviousActiveSuggest(eb.ID)
	if prev == nil || prev.ID != ea.ID || held != nil {
		t.Fatalf("previous = %+v, held = %v; want %s and nothing held", prev, held, ea.ID)
	}
	if want := time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC); prev.Title != "epic a" || !prev.At.Equal(want) {
		t.Errorf("previous = %+v, want title 'epic a' at %s", prev, want)
	}
}

// The record is the shard's, and no body is read. Replacing an epic's whole
// body leaves it the previous epic (until v13 that erased the record, and the
// answer became unknown), and a line typed into a body in the shape furrow
// writes decides nothing (it used to be read as an activation at its stamp).
// The measure the task names: activate a, activate b, replace b's body — a
// is still what `epic done b` returns to.
func TestPreviousActiveSuggestReadsNoBody(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ea, _ := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})
	ec, _ := a.EpicAdd("epic c", EpicAddOpts{Repos: []string{"me/r1"}})

	activateAndLeave(t, a, ea.ID)
	clk.t = clk.t.Add(5 * time.Minute)
	if _, _, _, err := a.EpicActivate(eb.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ea.ID, eb.ID} {
		if _, _, _, err := a.EpicSetBody(id, "# rewritten\n\nnothing furrow wrote is left here\n", nil); err != nil {
			t.Fatal(err)
		}
	}
	// c was never activated; its body claims a newer activation than a's.
	if _, _, _, err := a.EpicSetBody(ec.ID, "# epic c\n\n2030-01-01 00:00 activated — typed by hand\n", nil); err != nil {
		t.Fatal(err)
	}

	prev, _ := a.PreviousActiveSuggest(eb.ID)
	if prev == nil || prev.ID != ea.ID {
		t.Fatalf("previous = %+v, want %s: its body was replaced, and %s only has a line typed by hand", prev, ea.ID, ec.ID)
	}
	if want := time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC); !prev.At.Equal(want) {
		t.Errorf("previous.At = %s, want a's activated %s", prev.At, want)
	}
	if e := mustLoadEpic(t, a, ec.ID); e.Activated != nil {
		t.Errorf("epic c was never activated, but carries activated %s", e.Activated)
	}
}

// Two epics activated in the same instant: the smaller id is the answer, so
// the suggestion is the same on every read. Stamps `furrow upgrade` carried
// over from v12 bodies are whole minutes, so such ties are real.
func TestPreviousActiveSuggestBreaksATieByID(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	p, _ := a.EpicAdd("epic p", EpicAddOpts{Repos: []string{"me/r1"}})
	q, _ := a.EpicAdd("epic q", EpicAddOpts{Repos: []string{"me/r1"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})
	activateAndLeave(t, a, p.ID)
	activateAndLeave(t, a, q.ID)
	want := min(p.ID, q.ID)
	if prev, _ := a.PreviousActiveSuggest(eb.ID); prev == nil || prev.ID != want {
		t.Fatalf("previous = %+v, want %s, the smaller id of the tie", prev, want)
	}
}

// `activated` says when the epic was last opened, so it stays through a
// deactivate, a close and a reopen, and a later activation moves it. An
// activation of an epic already active is no write and leaves it.
func TestActivatedIsTheLastActivation(t *testing.T) {
	t0 := time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)
	a, clk := newAppWith(at(t0))
	e, _ := a.EpicAdd("epic", EpicAddOpts{Repos: []string{"me/r1"}})
	if got := mustLoadEpic(t, a, e.ID).Activated; got != nil {
		t.Fatalf("an epic never activated carries activated %s", got)
	}
	want := func(when time.Time, after string) {
		t.Helper()
		if got := mustLoadEpic(t, a, e.ID).Activated; got == nil || !got.Equal(when) {
			t.Fatalf("after %s: activated = %v, want %s", after, got, when)
		}
	}
	if _, after, _, err := a.EpicActivate(e.ID, ""); err != nil || after.Activated == nil || !after.Activated.Equal(t0) {
		t.Fatalf("activate: %v, returned activated %v, want %s", err, after.Activated, t0)
	}
	want(t0, "activate")

	clk.t = t0.Add(time.Hour)
	if _, _, _, err := a.EpicActivate(e.ID, "again"); err != nil {
		t.Fatal(err)
	}
	want(t0, "activating an epic already active")
	if _, _, err := a.EpicDeactivate(e.ID, ""); err != nil {
		t.Fatal(err)
	}
	want(t0, "deactivate")
	if _, _, err := a.EpicDone(e.ID, ""); err != nil {
		t.Fatal(err)
	}
	want(t0, "done")
	if _, _, err := a.EpicReopen(e.ID); err != nil {
		t.Fatal(err)
	}
	want(t0, "reopen")

	clk.t = t0.Add(2*time.Hour + 30*time.Second)
	if _, _, _, err := a.EpicActivate(e.ID, ""); err != nil {
		t.Fatal(err)
	}
	want(clk.t, "the second activation")
}

// Within the repo the newest record wins, and a newer record in another repo
// does not count: board-wide recency is another repo's focus, not where this
// repo's session came from (t-b5q5). The newer same-repo record sits on the
// larger id, so a first-match scan in id order fails too.
func TestPreviousActiveSuggestNewestInRepoWins(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	p, _ := a.EpicAdd("epic p", EpicAddOpts{Repos: []string{"me/r1"}})
	q, _ := a.EpicAdd("epic q", EpicAddOpts{Repos: []string{"me/r1"}})
	older, newer := p, q
	if older.ID > newer.ID {
		older, newer = newer, older
	}
	ex, _ := a.EpicAdd("epic x", EpicAddOpts{Repos: []string{"me/r2"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})

	for _, id := range []string{older.ID, newer.ID, ex.ID} { // x holds the newest record
		activateAndLeave(t, a, id)
		clk.t = clk.t.Add(5 * time.Minute)
	}
	if _, _, _, err := a.EpicActivate(eb.ID, ""); err != nil {
		t.Fatal(err)
	}

	if prev, _ := a.PreviousActiveSuggest(eb.ID); prev == nil || prev.ID != newer.ID {
		t.Fatalf("previous = %+v, want %s (newest in me/r1: not the older %s, not me/r2's %s)", prev, newer.ID, older.ID, ex.ID)
	}
}

// Sharing one repo is enough, on either side: the left epic's shared repo sorts
// second (repos are stored sorted, so checking only the first one fails), and
// the candidate carries a repo the left epic lacks.
func TestPreviousActiveSuggestOneSharedRepoIsEnough(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ey, _ := a.EpicAdd("epic y", EpicAddOpts{Repos: []string{"me/z9", "me/r2"}})
	em, _ := a.EpicAdd("epic m", EpicAddOpts{Repos: []string{"me/r2", "me/a0"}})
	if len(em.Repos) != 2 || em.Repos[1] != "me/r2" {
		t.Fatalf("fixture: epic m repos = %v, want me/r2 second", em.Repos)
	}
	activateAndLeave(t, a, ey.ID)

	if prev, _ := a.PreviousActiveSuggest(em.ID); prev == nil || prev.ID != ey.ID {
		t.Fatalf("previous = %+v, want %s (one shared repo is enough)", prev, ey.ID)
	}
}

// Repos match folded, as the slot map compares them: an epic spelled Me/R1 is in
// me/r1 both when matching a candidate and when its slot is held.
func TestPreviousActiveSuggestFoldsRepoCase(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ea, _ := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"Me/R1"}})
	if len(eb.Repos) != 1 || eb.Repos[0] != "Me/R1" {
		t.Fatalf("fixture: epic b repos = %v, want [Me/R1] as typed", eb.Repos)
	}
	activateAndLeave(t, a, ea.ID)

	if prev, _ := a.PreviousActiveSuggest(eb.ID); prev == nil || prev.ID != ea.ID {
		t.Fatalf("previous = %+v, want %s (Me/R1 is me/r1)", prev, ea.ID)
	}
	if _, _, _, err := a.EpicActivate(ea.ID, ""); err != nil {
		t.Fatal(err)
	}
	if prev, held := a.PreviousActiveSuggest(eb.ID); prev != nil || held["Me/R1"] != ea.ID {
		t.Fatalf("previous = %+v, held = %v; want none, Me/R1 held by %s", prev, held, ea.ID)
	}
}

// Neither a closed epic (it cannot be activated) nor the epic being left (its own
// record is the newest) is a candidate.
func TestPreviousActiveSuggestSkipsClosedAndSelf(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ea, _ := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	ed, _ := a.EpicAdd("epic d", EpicAddOpts{Repos: []string{"me/r1"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})

	activateAndLeave(t, a, ea.ID) // oldest record
	clk.t = clk.t.Add(5 * time.Minute)
	if _, _, _, err := a.EpicActivate(ed.ID, ""); err != nil { // newer, then CLOSED
		t.Fatal(err)
	}
	if _, _, err := a.EpicDone(ed.ID, ""); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(5 * time.Minute)
	if _, _, _, err := a.EpicActivate(eb.ID, ""); err != nil { // newest, the epic being left
		t.Fatal(err)
	}

	if prev, _ := a.PreviousActiveSuggest(eb.ID); prev == nil || prev.ID != ea.ID {
		t.Fatalf("previous = %+v, want %s (neither closed d nor b itself)", prev, ea.ID)
	}
}

// Closing a parked epic while another epic holds its repo leaves that repo's
// focus in place: nothing to return to, and the holder is named. An epic
// suggested there would be one `epic activate` refuses. A repo of the left epic
// that is still free is answered as usual.
func TestPreviousActiveSuggestHeldRepo(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ex, _ := a.EpicAdd("epic x", EpicAddOpts{Repos: []string{"me/r2"}})
	ea, _ := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	ec, _ := a.EpicAdd("epic c", EpicAddOpts{Repos: []string{"me/r1"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})
	ew, _ := a.EpicAdd("epic w", EpicAddOpts{Repos: []string{"me/r1", "me/r2"}})

	activateAndLeave(t, a, ex.ID) // older record, me/r2
	clk.t = clk.t.Add(5 * time.Minute)
	activateAndLeave(t, a, ea.ID) // newer record, me/r1
	clk.t = clk.t.Add(5 * time.Minute)
	if _, _, _, err := a.EpicActivate(ec.ID, ""); err != nil { // c holds me/r1
		t.Fatal(err)
	}

	prev, held := a.PreviousActiveSuggest(eb.ID)
	if prev != nil || len(held) != 1 || held["me/r1"] != ec.ID {
		t.Fatalf("leaving parked b: previous = %+v, held = %v; want none, me/r1 held by %s", prev, held, ec.ID)
	}
	prev, held = a.PreviousActiveSuggest(ew.ID)
	if prev == nil || prev.ID != ex.ID || held != nil {
		t.Fatalf("leaving parked w: previous = %+v, held = %v; want %s from the free me/r2", prev, held, ex.ID)
	}
}

// An epic with no repo shares none, so leaving it answers unknown even though
// another epic was activated before.
func TestPreviousActiveSuggestNoRepoIsUnknown(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ea, _ := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	en, err := a.EpicAdd("epic n", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(en.Repos) != 0 {
		t.Fatalf("fixture: epic n repos = %v, want none", en.Repos)
	}
	activateAndLeave(t, a, ea.ID)

	if prev, held := a.PreviousActiveSuggest(en.ID); prev != nil || held != nil {
		t.Fatalf("previous = %+v, held = %v; want unknown (a repo-less epic shares no repo)", prev, held)
	}
}

// No epic was ever activated -> nil (unknown): the caller must say "unknown",
// not guess.
func TestPreviousActiveSuggestUnknown(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	ea, _ := a.EpicAdd("epic a", EpicAddOpts{Repos: []string{"me/r1"}})
	eb, _ := a.EpicAdd("epic b", EpicAddOpts{Repos: []string{"me/r1"}})
	_ = ea
	if prev, held := a.PreviousActiveSuggest(eb.ID); prev != nil || held != nil {
		t.Fatalf("previous = %+v, held = %v; want unknown (nothing was ever activated)", prev, held)
	}
}

// An epic activated before may span a second repo another active epic holds. `epic
// activate` refuses it, so it is passed over for the next-newest epic that
// can open, and named as waiting only when nothing can. Before t-aerf it was
// the answer, and the caller printed a command that was refused
// (epic-active-clash).
func TestPreviousActiveSuggestPassesOverAHeldSlot(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 6, 25, 10, 0, 0, 0, time.UTC)))
	// q spells its repos in another case than the epics that hold them:
	// slots compare folded, from the candidate's side too.
	eq, _ := a.EpicAdd("epic q", EpicAddOpts{Repos: []string{"ME/R1", "me/r2", "me/r3"}})
	eold, _ := a.EpicAdd("epic old", EpicAddOpts{Repos: []string{"me/r2"}})
	ec, _ := a.EpicAdd("epic c", EpicAddOpts{Repos: []string{"me/r2"}})
	et, _ := a.EpicAdd("epic t", EpicAddOpts{Repos: []string{"me/r1"}})
	eu, _ := a.EpicAdd("epic u", EpicAddOpts{Repos: []string{"Me/R3"}})
	waitingFor := func() *PreviousWaiting { return a.PreviousWaitingAmong(ec.ID, nil) }

	activateAndLeave(t, a, eold.ID)
	clk.t = clk.t.Add(5 * time.Minute)
	activateAndLeave(t, a, eq.ID)
	clk.t = clk.t.Add(5 * time.Minute)
	if _, _, _, err := a.EpicActivate(ec.ID, ""); err != nil {
		t.Fatal(err)
	}

	// Nothing holds q's other repos yet: q is the newest and can open.
	if prev, _ := a.PreviousActiveSuggest(ec.ID); prev == nil || prev.ID != eq.ID || waitingFor() != nil {
		t.Fatalf("previous = %+v, waiting = %+v; want %s and nothing waiting", prev, waitingFor(), eq.ID)
	}

	// t and u take two of q's slots: the older epic that can open is the
	// answer, and an epic that can open leaves nothing to explain.
	for _, id := range []string{et.ID, eu.ID} {
		if _, _, _, err := a.EpicActivate(id, ""); err != nil {
			t.Fatal(err)
		}
	}
	prev, held := a.PreviousActiveSuggest(ec.ID)
	if prev == nil || prev.ID != eold.ID || held != nil || waitingFor() != nil {
		t.Fatalf("previous = %+v, held = %v, waiting = %+v; want %s, the newest that can open", prev, held, waitingFor(), eold.ID)
	}
	// What is named is what `epic activate` accepts, and q is what it refuses.
	if _, _, _, err := a.EpicActivate(eq.ID, ""); err == nil {
		t.Errorf("fixture: activating %s should be refused while its slots are held", eq.ID)
	}

	// The only epic that could open closes: no previous, and q is why.
	if _, _, err := a.EpicDone(eold.ID, ""); err != nil {
		t.Fatal(err)
	}
	prev, held = a.PreviousActiveSuggest(ec.ID)
	w := waitingFor()
	if prev != nil || held != nil || w == nil || w.ID != eq.ID {
		t.Fatalf("previous = %+v, held = %v, waiting = %+v; want none, with %s waiting", prev, held, w, eq.ID)
	}
	if len(w.Held) != 2 || w.Held["ME/R1"] != et.ID || w.Held["me/r3"] != eu.ID {
		t.Errorf("waiting.Held = %v, want ME/R1 by %s and me/r3 by %s (q's own spelling)", w.Held, et.ID, eu.ID)
	}

	// One holder lets go: q still waits, on the other alone.
	if _, _, err := a.EpicDeactivate(et.ID, ""); err != nil {
		t.Fatal(err)
	}
	if w = waitingFor(); w == nil || len(w.Held) != 1 || w.Held["me/r3"] != eu.ID {
		t.Errorf("waiting = %+v, want %s waiting on me/r3 alone", w, eq.ID)
	}
	// Both let go: q is the answer again.
	if _, _, err := a.EpicDeactivate(eu.ID, ""); err != nil {
		t.Fatal(err)
	}
	if prev, _ = a.PreviousActiveSuggest(ec.ID); prev == nil || prev.ID != eq.ID || waitingFor() != nil {
		t.Errorf("previous = %+v, waiting = %+v; want %s once its slots are free", prev, waitingFor(), eq.ID)
	}
}
