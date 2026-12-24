package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/store/memstore"
)

// proseFailStore is a store whose body writes fail on demand — the IO failure
// a per-id loop turned into a half-annotated batch (t-5n2x).
type proseFailStore struct {
	*memstore.Store
	failBodies bool // every SaveBodies fails
	failBody   bool // every SaveBody fails
	// bodyBudget > 0 lets that many SaveBody calls succeed before the rest
	// fail — the third-of-three failure a per-id loop cannot survive.
	bodyBudget int
	bodyCalls  int
	batchCalls int // SaveBodies calls
}

func (s *proseFailStore) SaveBodies(bodies map[string]string) error {
	s.batchCalls++
	if s.failBodies {
		return errors.New("disk full")
	}
	return s.Store.SaveBodies(bodies)
}

func (s *proseFailStore) SaveBody(id, content string) error {
	s.bodyCalls++
	if s.failBody || (s.bodyBudget > 0 && s.bodyCalls > s.bodyBudget) {
		return errors.New("disk full")
	}
	return s.Store.SaveBody(id, content)
}

func newProseFailApp() (*App, *proseFailStore) {
	cfg := config.Default()
	st := &proseFailStore{Store: newStore(cfg)}
	return NewWithStore(st, cfg, &fixedClock{t: defaultNow}), st
}

// A `done <id>... --note` whose prose write fails closes nothing AND annotates
// nothing: the notes are composed first and land in one store write, so the
// retry does not duplicate a note that half-landed.
func TestDoneManyNoteFailedProseLeavesEveryBodyAndLaneAlone(t *testing.T) {
	a, st := newProseFailApp()
	var ids []string
	for _, title := range []string{"one", "two", "three"} {
		tk, err := a.Add(title, AddOpts{Repos: []string{"o/r"}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}
	st.failBodies, st.bodyBudget, st.bodyCalls = true, 1, 0 // one body's write succeeds, the next fails
	if _, err := a.DoneManyNote(ids, "superseded"); err == nil {
		t.Fatal("a failed prose write must fail the close")
	}
	st.failBodies, st.bodyBudget = false, 0
	for _, id := range ids {
		tk, body, err := a.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if tk.Lane == a.Cfg.DoneLane {
			t.Errorf("%s closed although the batch failed", id)
		}
		if strings.Contains(body, "superseded") {
			t.Errorf("%s carries the note of a batch that failed: %q", id, body)
		}
	}
	// The retry lands exactly one note per task.
	if _, err := a.DoneManyNote(ids, "superseded"); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		_, body, _ := a.Get(id)
		if n := strings.Count(body, "superseded"); n != 1 {
			t.Errorf("%s carries the note %d times after one successful close", id, n)
		}
	}
}

// An activation whose record cannot be written does not activate: the record
// is the only place PreviousActiveSuggest and sync's publishedSwitches read,
// so an epic open without one has lost its "previous" for good.
func TestEpicActivateFailedRecordLeavesTheBoxInactive(t *testing.T) {
	a, st := newProseFailApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	st.failBody = true
	if _, _, _, err := epicActivate(a, box, "go"); err == nil {
		t.Fatal("a failed activation record must fail the activation")
	}
	st.failBody = false
	e, ok, err := a.Store.LoadEpic(box)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if e.IsActive(a.EpicLanes()) {
		t.Error("the epic is active although its activation record was never written")
	}
	body, _ := a.Store.LoadBody(box)
	if strings.Contains(body, "→ active") {
		t.Errorf("a record landed for a failed activation: %q", body)
	}
	if _, _, _, err := epicActivate(a, box, "go"); err != nil {
		t.Fatal(err)
	}
	e, _, _ = a.Store.LoadEpic(box)
	body, _ = a.Store.LoadBody(box)
	if !e.IsActive(a.EpicLanes()) || strings.Count(body, "→ active") != 1 {
		t.Errorf("retry: active=%v records=%d", e.IsActive(a.EpicLanes()), strings.Count(body, "→ active"))
	}
}
