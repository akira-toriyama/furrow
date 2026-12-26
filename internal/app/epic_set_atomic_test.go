package app

import (
	"errors"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// refusingIndexSave is the followers' store refusing (a duplicate id on disk,
// a marshal failure) after the epic's edit was accepted.
type refusingIndexSave struct{ Store }

func (refusingIndexSave) Save(*core.Index) error { return errors.New("index refused") }

// A refused follower write leaves the epic's day where it was: the epic landing
// first made a re-run compute a delta of zero while the followers never caught
// up (t-r6vt).
func TestEpicSetAnchorRefusedFollowerSaveLeavesTheBoxUntouched(t *testing.T) {
	a, _, epic, follower, _, _, _ := anchorFixture(t)
	wasDue := dueOf(t, a, follower.ID)
	inner := a.Store
	a.Store = refusingIndexSave{inner}
	day := "2026-11-28"
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: &day}); err == nil {
		t.Fatal("the refused index save must surface")
	}
	a.Store = inner
	e, _, err := a.Store.LoadEpic(epic)
	if err != nil {
		t.Fatal(err)
	}
	if e.Anchor != "2026-11-21" {
		t.Fatalf("epic day landed (%s) although its followers were refused", e.Anchor)
	}
	if got := dueOf(t, a, follower.ID); !got.Equal(wasDue) {
		t.Fatalf("follower moved to %s although the write was refused", got)
	}
}

// refusingEpicSave is the epic's own store refusing after the followers landed.
type refusingEpicSave struct{ Store }

func (refusingEpicSave) SaveEpic(*core.Epic) error { return errors.New("epic refused") }

func TestEpicSetAnchorRefusedBoxSaveRevertsTheFollowers(t *testing.T) {
	a, _, epic, follower, _, _, _ := anchorFixture(t)
	wasDue := dueOf(t, a, follower.ID)
	begins := mustAdd(t, a, "begins", AddOpts{Epic: epic, Start: "2026-11-02T09:00", Follows: epic})
	both := mustAdd(t, a, "both", AddOpts{Epic: epic, Start: "2026-11-02", Due: "2026-11-09", Follows: epic})
	inner := a.Store
	a.Store = refusingEpicSave{inner}
	day := "2026-11-28"
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: &day}); err == nil {
		t.Fatal("the refused epic save must surface")
	}
	a.Store = inner
	if got := dueOf(t, a, follower.ID); !got.Equal(wasDue) {
		t.Fatalf("follower left at %s after the epic save was refused (want %s back)", got, wasDue)
	}
	for _, was := range []*core.Task{begins, both} {
		if got := stored(t, a, was.ID); !sameInstant(got.Start, was.Start) || !sameInstant(got.Due, was.Due) {
			t.Errorf("%s left at start %s, due %s after the epic save was refused (want %s, %s back)",
				was.Title, whenOf(got.Start), whenOf(got.Due), whenOf(was.Start), whenOf(was.Due))
		}
	}
}

// The envelope's `before` is a snapshot, not a view sharing the epic's maps and
// slices with the edit: --meta showed the new map on both sides and `changed`
// omitted it.
func TestEpicSetBeforeSnapshotDoesNotShareMeta(t *testing.T) {
	a, _ := newAppWith(metaKeys("place"))
	box := mustEpic(t, a, "epic", EpicAddOpts{Meta: map[string]string{"place": "here"}})
	before, after, _, err := a.EpicSet(box, EpicSetOpts{SetMeta: map[string]string{"place": "there"}, AddLabels: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(before.Meta["place"]) != `"here"` || string(after.Meta["place"]) != `"there"` {
		t.Fatalf("before.meta=%v after.meta=%v: before must keep the old map", before.Meta, after.Meta)
	}
	if len(before.Labels) != 0 || len(after.Labels) != 1 {
		t.Fatalf("before.labels=%v after.labels=%v", before.Labels, after.Labels)
	}
}
