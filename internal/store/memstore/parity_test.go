package memstore

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// The two behaviors pinned here are the ones the double actually got wrong: a
// Save that did not canonicalize, and a list read that handed out the store's own
// *time.Time. Both made memstore promise LESS than fsstore, and since every
// app-layer test is memstore-backed while production is entirely fsstore, the
// difference showed up as app code growing point-fixes for shapes the real store
// never produces — plus one lint test that was green only because a value of 9
// survived a write it cannot survive on disk.
//
// The third is Save's ownership rule (t-msqv): a Save touches only what its own
// index changed. fsstore's sweep used to delete every shard the index did not
// name, so ten concurrent `furrow add` on one board left zero shards, and its
// compare-against-disk rewrite put a stale copy over a co-writer's edit; the
// double replaced its whole map, the same failure in one line. Both stores now
// answer to the same two questions per shard — did THIS index meet it, and did
// THIS index move it — so an app test on memstore sees exactly the survival a
// second process gets on disk.
//
// This is deliberately NOT a port-wide contract suite over every method of
// core.Store: that was weighed and rejected as premature mechanization (furrow
// task t-0mmj). Three behaviors, three demonstrated failures.

type storeCase struct {
	name string
	make func(t *testing.T) core.Store
}

func storeCases() []storeCase {
	lanes := []string{"inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox"}
	return []storeCase{
		{"memstore", func(t *testing.T) core.Store { return New("t-", "e-", 5) }},
		{"fsstore", func(t *testing.T) core.Store {
			// A fresh dir: fsstore's gateWrite stamps meta.json on the first write,
			// so no init dance is needed.
			return fsstore.New(filepath.Join(t.TempDir(), ".furrow"), lanes, "t-", "e-", 5)
		}},
	}
}

// Save canonicalizes in BOTH directions, identically for both stores: the stored
// task takes the on-disk shape, and the caller's index is normalized in place
// (fsstore gets that from marshalling &idx.Tasks[i] on the way to a shard).
func TestSaveCanonicalizesLikeFsstore(t *testing.T) {
	for _, sc := range storeCases() {
		t.Run(sc.name, func(t *testing.T) {
			st := sc.make(t)
			nine := 9
			// Deliberately messy on every axis canonicalizeTask touches: unsorted +
			// duplicated sets, nil collections, an out-of-range estimate, and a
			// zoned sub-second stamp.
			zoned := time.Date(2026, 6, 25, 12, 0, 0, 500_000_000, time.FixedZone("JST", 9*60*60))
			idx := &core.Index{Tasks: []core.Task{{
				ID: "t-00001", Title: "messy", Lane: "inbox",
				Labels:  []string{"zeta", "alpha", "zeta"},
				Deps:    []string{"t-9", "t-1x"},
				Value:   &nine,
				Created: zoned, Updated: zoned, Due: &zoned,
			}}}
			if err := st.Save(idx); err != nil {
				t.Fatal(err)
			}

			wantCreated := zoned.UTC().Truncate(time.Second)
			check := func(where string, tk core.Task) {
				t.Helper()
				if !reflect.DeepEqual(tk.Labels, []string{"alpha", "zeta"}) {
					t.Errorf("%s: labels not sorted+deduped: %v", where, tk.Labels)
				}
				if !reflect.DeepEqual(tk.Deps, []string{"t-1x", "t-9"}) {
					t.Errorf("%s: deps not sorted: %v", where, tk.Deps)
				}
				if tk.Repos == nil || tk.Refs == nil || tk.Checklist == nil {
					t.Errorf("%s: nil collection survived (must be []): %+v", where, tk)
				}
				if tk.Value == nil || *tk.Value != core.EstimateMax {
					t.Errorf("%s: value 9 was not clamped to %d: %v", where, core.EstimateMax, tk.Value)
				}
				if !tk.Created.Equal(wantCreated) || tk.Created.Location() != time.UTC {
					t.Errorf("%s: created not UTC whole-second: %s", where, tk.Created)
				}
				// due matters twice over: it is the one stamp an operator authors in
				// wall clock, and app.parseDueAt relies on this instead of normalizing
				// at the parse boundary a second time.
				if tk.Due == nil || !tk.Due.Equal(wantCreated) || tk.Due.Location() != time.UTC {
					t.Errorf("%s: due not UTC whole-second: %v", where, tk.Due)
				}
			}
			got, err := st.Load()
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Tasks) != 1 {
				t.Fatalf("%s: expected 1 task, got %d", sc.name, len(got.Tasks))
			}
			check("after Save+Load", got.Tasks[0])
			// app code returns the in-memory task from a mutation without
			// re-reading, so a store that skips canonicalizing the CALLER's index
			// leaks the pre-Save shape into the --json envelope.
			check("caller's index after Save", idx.Tasks[0])
		})
	}
}

// Ten indexes loaded from the same empty board, each adding one task and saved
// in turn, must leave ten tasks: a shard an index never met is not its to
// delete. Sequential on purpose — it is the exact interleaving ten processes
// produce (every Load before any Save), reproduced deterministically, and the
// old sweep failed it at N=2.
func TestSaveNeverDeletesAShardItNeverMet(t *testing.T) {
	for _, sc := range storeCases() {
		t.Run(sc.name, func(t *testing.T) {
			st := sc.make(t)
			if err := st.Save(&core.Index{Tasks: []core.Task{parityTask("t-pre01", "already there")}}); err != nil {
				t.Fatal(err)
			}
			const n = 10
			idxs := make([]*core.Index, n)
			for i := range idxs {
				idx, err := st.Load()
				if err != nil {
					t.Fatal(err)
				}
				idxs[i] = idx
			}
			for i, idx := range idxs {
				idx.Add(parityTask(fmt.Sprintf("t-add%02d", i), fmt.Sprintf("z%d", i)))
				if err := st.Save(idx); err != nil {
					t.Fatalf("save %d: %v", i, err)
				}
			}
			got, err := st.Load()
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Tasks) != n+1 {
				ids := make([]string, 0, len(got.Tasks))
				for _, tk := range got.Tasks {
					ids = append(ids, tk.ID)
				}
				t.Fatalf("after %d adds from separate loads: %d tasks survive, want %d: %v", n, len(got.Tasks), n+1, ids)
			}
		})
	}
}

// Two indexes loaded at the same moment edit DIFFERENT tasks: each Save lands
// its own edit and leaves the other's alone, because an index rewrites only a
// task whose bytes it moved. A deletion by a co-writer stands the same way: an
// index that did not touch the task does not put it back.
func TestSaveRewritesOnlyWhatThisIndexMoved(t *testing.T) {
	for _, sc := range storeCases() {
		t.Run(sc.name, func(t *testing.T) {
			st := sc.make(t)
			if err := st.Save(&core.Index{Tasks: []core.Task{
				parityTask("t-xxxxx", "x"), parityTask("t-yyyyy", "y"),
			}}); err != nil {
				t.Fatal(err)
			}
			a, err := st.Load()
			if err != nil {
				t.Fatal(err)
			}
			b, err := st.Load()
			if err != nil {
				t.Fatal(err)
			}
			ty, _ := b.Find("t-yyyyy")
			ty.Title = "y by b"
			if err := st.Save(b); err != nil {
				t.Fatal(err)
			}
			tx, _ := a.Find("t-xxxxx")
			tx.Title = "x by a"
			if err := st.Save(a); err != nil { // a still holds the ORIGINAL y
				t.Fatal(err)
			}
			got, err := st.Load()
			if err != nil {
				t.Fatal(err)
			}
			if gx, _ := got.Find("t-xxxxx"); gx == nil || gx.Title != "x by a" {
				t.Errorf("a's own edit did not land: %+v", gx)
			}
			if gy, _ := got.Find("t-yyyyy"); gy == nil || gy.Title != "y by b" {
				t.Errorf("b's edit of the task a never touched was overwritten by a's stale copy: %+v", gy)
			}

			// c removes y; a (holding y untouched since its last Save) saves again.
			c, err := st.Load()
			if err != nil {
				t.Fatal(err)
			}
			c.Remove("t-yyyyy")
			if err := st.Save(c); err != nil {
				t.Fatal(err)
			}
			if err := st.Save(a); err != nil {
				t.Fatal(err)
			}
			got, err = st.Load()
			if err != nil {
				t.Fatal(err)
			}
			if got.Has("t-yyyyy") {
				t.Error("c's removal was undone by an index that never touched the task")
			}
			if !got.Has("t-xxxxx") {
				t.Error("x vanished")
			}
		})
	}
}

func parityTask(id, title string) core.Task {
	now := time.Date(2026, 6, 25, 0, 0, 0, 0, time.UTC)
	return core.Task{ID: id, Title: title, Lane: "inbox", Priority: 100,
		Created: now, Updated: now}
}

// Four more places the double promised less (or more) than fsstore (t-hw7m):
// SaveAssetRaw bypassed the write gate; an epic's stamp (`reviewed` then,
// `activated` now) and a task's RepeatAnchor were handed out by pointer, so a caller could rewrite the
// store without saving; and the id listings answered [] where fsstore answers
// nil for an empty store.
func TestFourDriftsCloseLikeFsstore(t *testing.T) {
	for _, sc := range storeCases() {
		t.Run(sc.name, func(t *testing.T) {
			s := sc.make(t)
			// Empty listings are nil on both.
			ids, err := s.ListTaskIDs()
			if err != nil || ids != nil {
				t.Errorf("ListTaskIDs on an empty store = %#v (%v); want nil", ids, err)
			}
			bodies, err := s.ListBodyIDs()
			if err != nil || bodies != nil {
				t.Errorf("ListBodyIDs on an empty store = %#v (%v); want nil", bodies, err)
			}
			// A read never aliases the store: a task's repeat anchor and an epic's
			// activation stamp survive a caller scribbling on what it was handed.
			anchor := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
			idx := &core.Index{Tasks: []core.Task{{ID: "t-00001", Title: "x", Lane: "inbox", Priority: 10, Created: anchor, Updated: anchor, Due: &anchor, Repeat: "FREQ=DAILY", RepeatAnchor: &anchor}}}
			if err := s.Save(idx); err != nil {
				t.Fatal(err)
			}
			got, err := s.Load()
			if err != nil || len(got.Tasks) != 1 || got.Tasks[0].RepeatAnchor == nil {
				t.Fatalf("Load = %+v (%v); want the repeat anchor back", got, err)
			}
			*got.Tasks[0].RepeatAnchor = anchor.Add(24 * time.Hour)
			again, _ := s.Load()
			if !again.Tasks[0].RepeatAnchor.Equal(anchor) {
				t.Errorf("a Load result aliased the store's repeat anchor")
			}
			activated := anchor.Add(time.Hour)
			if err := s.SaveEpic(&core.Epic{ID: "e-00001", Title: "epic", Created: anchor, Updated: anchor, Activated: &activated}); err != nil {
				t.Fatal(err)
			}
			e, ok, err := s.LoadEpic("e-00001")
			if err != nil || !ok || e.Activated == nil {
				t.Fatalf("LoadEpic = %+v (%v %v); want the activation stamp back", e, ok, err)
			}
			*e.Activated = anchor.Add(48 * time.Hour)
			e2, _, _ := s.LoadEpic("e-00001")
			if !e2.Activated.Equal(activated) {
				t.Errorf("a LoadEpic result aliased the store's activation stamp")
			}
			// SaveAssetRaw respects the write gate like SaveAsset.
			if err := s.SetBoardVersion(1); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveAssetRaw("t-00001-x.png", []byte("x")); err == nil {
				t.Errorf("SaveAssetRaw on a stale board must be refused")
			}
		})
	}
}

// A record with no id is refused by both stores, and nothing is stored:
// fsstore would file it as tasks/.json or epics/.json, the double under the
// key "" (t-ayx8).
func TestARecordWithNoIDIsRefusedLikeFsstore(t *testing.T) {
	for _, sc := range storeCases() {
		t.Run(sc.name, func(t *testing.T) {
			s := sc.make(t)
			refused := func(what string, err error) {
				t.Helper()
				if fe := core.AsError(err); fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "nothing was written") {
					t.Errorf("%s = %v, want a validation refusal that says nothing was written", what, err)
				}
			}
			refused("Save", s.Save(&core.Index{Tasks: []core.Task{parityTask("t-0001", "has one"), parityTask("", "has none")}}))
			refused("SaveEpic", s.SaveEpic(&core.Epic{Title: "has none"}))
			idx, err := s.Load()
			if err != nil {
				t.Fatal(err)
			}
			epics, err := s.LoadEpics()
			if err != nil {
				t.Fatal(err)
			}
			if len(idx.Tasks) != 0 || len(epics) != 0 {
				t.Errorf("the refused writes stored %d task(s) and %d epic(s)", len(idx.Tasks), len(epics))
			}
		})
	}
}

// A board can hold a name in upper case from before `attach` wrote lower case.
// A name that differs from it only in case is taken, on the double and on a
// disk of either kind (t-57yh).
func TestSaveAssetTakesNamesThatDifferInCaseForOne(t *testing.T) {
	for _, sc := range storeCases() {
		t.Run(sc.name, func(t *testing.T) {
			s := sc.make(t)
			if err := s.SaveAssetRaw("t-1-Shot.png", []byte("before")); err != nil {
				t.Fatal(err)
			}
			for _, c := range []struct{ src, want string }{{"shot.png", "t-1-shot-2.png"}, {"SHOT.PNG", "t-1-shot-3.png"}} {
				if got, err := s.SaveAsset("t-1", c.src, []byte(c.src)); err != nil || got != c.want {
					t.Errorf("SaveAsset(%s) = %q, %v; want %q", c.src, got, err, c.want)
				}
			}
			for name, want := range map[string]string{"t-1-Shot.png": "before", "t-1-shot-2.png": "shot.png", "t-1-shot-3.png": "SHOT.PNG"} {
				if got, err := s.LoadAsset(name); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v; want %q", name, got, err, want)
				}
			}
		})
	}
}
