package app

import (
	"testing"
	"time"
)

// The pointer's cost claim: one body read per CANDIDATE — a task created at
// the instant the predecessor closed — and never a scan of the board's bodies.
// The clock is stopped while the bystanders are added and moved on before the
// close, so the occurrence is the only candidate there is.
func TestHandedOnToReadsOneBodyPerCandidate(t *testing.T) {
	a, clk := newAppWith(zone(jst))
	pred := mustAddRepeating(t, a, "水やり", "2026-07-01", "monthly", AddOpts{})
	plain := mustAdd(t, a, "never repeated", AddOpts{})
	for i := 0; i < 5; i++ {
		mustAdd(t, a, "bystander", AddOpts{})
	}
	clk.t = clk.t.Add(time.Hour)
	_, reps, err := a.DoneMany([]string{pred.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := *reps[0].Created
	clk.t = clk.t.Add(time.Hour)
	if _, err := a.Done(plain.ID); err != nil {
		t.Fatal(err)
	}

	cs := &countingStore{Store: a.Store}
	a.Store = cs
	show := func(id string, withBody bool) (*TaskRef, int) {
		t.Helper()
		cs.loads = 0
		entries, missing, err := a.ShowBatch([]string{id}, withBody)
		if err != nil || len(missing) != 0 || len(entries) != 1 || entries[0].Task == nil {
			t.Fatalf("ShowBatch(%s) = %+v, missing %v, err %v", id, entries, missing, err)
		}
		return entries[0].Task.HandedOnTo, cs.loads
	}

	ref, loads := show(pred.ID, true)
	if ref == nil || ref.ID != next || ref.Status != a.Cfg.DefaultLane || ref.BlockedBy == nil {
		t.Fatalf("HandedOnTo = %+v, want %s in %q with a non-nil BlockedBy", ref, next, a.Cfg.DefaultLane)
	}
	if loads != 2 {
		t.Errorf("show of the predecessor read %d bodies; want 2 — its own and the one candidate's", loads)
	}
	if ref, loads := show(plain.ID, true); ref != nil || loads != 1 {
		t.Errorf("a closed task with no candidate: HandedOnTo %+v after %d body reads; want nil after its own alone", ref, loads)
	}
	if ref, loads := show(pred.ID, false); ref != nil || loads != 0 {
		t.Errorf("the body-less read: HandedOnTo %+v after %d body reads; want nil and none", ref, loads)
	}
}

// One batch reads a candidate body at most once. Series closed in one write
// are each other's candidates — every occurrence is created at the instant
// every predecessor closed — and a show of all N predecessors re-read, for
// each item, every candidate ahead of its own: N(N+1)/2 candidate reads.
func TestHandedOnToReadsEachCandidateOncePerBatch(t *testing.T) {
	const n = 20
	a, clk := newAppWith(zone(jst))
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ids = append(ids, mustAddRepeating(t, a, "水やり", "2026-07-01", "monthly", AddOpts{}).ID)
	}
	// Past the instant the predecessors were created at, so the occurrences
	// are the only candidates.
	clk.t = clk.t.Add(time.Hour)
	_, reps, err := a.DoneMany(ids, nil)
	if err != nil {
		t.Fatal(err)
	}

	cs := &countingStore{Store: a.Store}
	a.Store = cs
	entries, missing, err := a.ShowBatch(ids, true)
	if err != nil || len(missing) != 0 || len(entries) != n {
		t.Fatalf("ShowBatch of %d = %d entries, missing %v, err %v", n, len(entries), missing, err)
	}
	for i, e := range entries {
		if e.Task == nil || e.Task.HandedOnTo == nil {
			t.Fatalf("entry %d (%s) names no successor", i, ids[i])
		}
		if got, want := e.Task.HandedOnTo.ID, *reps[i].Created; got != want {
			t.Errorf("%s handed on to %s, want %s", ids[i], got, want)
		}
	}
	if cs.loads > 2*n {
		t.Errorf("one show of %d predecessors closed in one write read %d bodies; want at most %d — each item's own, and each candidate once",
			n, cs.loads, 2*n)
	}
}
