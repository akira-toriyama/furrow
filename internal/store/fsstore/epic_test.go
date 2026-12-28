package fsstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func epicStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".furrow")
	return New(root, gateLanes, "t-", "e-", 5), root
}

func epicNamed(id, title string) *core.Epic {
	now := time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC)
	return &core.Epic{
		ID:      id,
		Title:   title,
		Goal:    "done when the pamphlet is printed",
		Labels:  []string{"travel"},
		Meta:    core.MetaValues{"place": json.RawMessage(`"Hokkaido"`)},
		Created: now,
		Updated: now,
	}
}

// A saved epic round-trips by id, and its shard lands at epics/<id>.json — the
// path the store owns and callers never assemble.
func TestSaveAndLoadEpic(t *testing.T) {
	s, root := epicStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{}}); err != nil {
		t.Fatal(err) // stamp meta.json so the write gate is satisfied
	}
	want := epicNamed("e-k3m9", "旅行の準備")
	if err := s.SaveEpic(want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "epics", "e-k3m9.json")); err != nil {
		t.Fatalf("epic shard not at epics/<id>.json: %v", err)
	}
	got, ok, err := s.LoadEpic("e-k3m9")
	if err != nil || !ok {
		t.Fatalf("LoadEpic ok=%v err=%v", ok, err)
	}
	if got.Title != "旅行の準備" || got.Goal != want.Goal || string(got.Meta["place"]) != `"Hokkaido"` {
		t.Errorf("round-trip lost data: %+v", got)
	}
}

// An absent epic is ok=false, not an error, so
// "never declared" is a state the caller branches on rather than an exception.
func TestLoadEpicAbsentIsNotAnError(t *testing.T) {
	s, _ := epicStore(t)
	e, ok, err := s.LoadEpic("e-nope")
	if err != nil {
		t.Fatalf("absent epic must not error: %v", err)
	}
	if ok || e != nil {
		t.Errorf("absent epic must be ok=false, got %v %+v", ok, e)
	}
}

// A board with no epics/ dir yields nil, not an error: a board that has never
// declared an epic is legitimate, and LoadEpics runs on every read.
func TestLoadEpicsOnBoardWithoutEpicsDir(t *testing.T) {
	s, _ := epicStore(t)
	epics, err := s.LoadEpics()
	if err != nil {
		t.Fatalf("missing epics/ must not error: %v", err)
	}
	if epics != nil {
		t.Errorf("want nil, got %+v", epics)
	}
	ids, err := s.ListEpicIDs()
	if err != nil || ids != nil {
		t.Errorf("ListEpicIDs on a boxless board = %v, %v; want nil, nil", ids, err)
	}
}

// LoadEpics and ListEpicIDs are both sorted by id, so every read that folds them
// (epic ls, next's active lookup, lint) is deterministic regardless of the
// filesystem's directory order.
func TestLoadEpicsSortedByID(t *testing.T) {
	s, _ := epicStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"e-zzz9", "e-aaa1", "e-mmm5"} {
		if err := s.SaveEpic(epicNamed(id, id)); err != nil {
			t.Fatal(err)
		}
	}
	epics, err := s.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(epics))
	for i, e := range epics {
		got[i] = e.ID
	}
	if strings.Join(got, ",") != "e-aaa1,e-mmm5,e-zzz9" {
		t.Errorf("LoadEpics not sorted by id: %v", got)
	}
	ids, err := s.ListEpicIDs()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "e-aaa1,e-mmm5,e-zzz9" {
		t.Errorf("ListEpicIDs not sorted: %v", ids)
	}
}

// Re-saving an untouched epic must not rewrite the file: fsstore's zero-churn
// byte comparison has to cover the newest shard kind too, or every `furrow sync`
// would churn every epic shard in git.
func TestSaveEpicIsZeroChurn(t *testing.T) {
	s, root := epicStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{}}); err != nil {
		t.Fatal(err)
	}
	e := epicNamed("e-k3m9", "epic")
	if err := s.SaveEpic(e); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "epics", "e-k3m9.json")
	// A past mtime is what gives the comparison teeth: a rewrite then moves it
	// by decades, where a sleep only hopes the next write lands in a later tick.
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEpic(epicNamed("e-k3m9", "epic")); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(past) {
		t.Errorf("unchanged epic was rewritten (mtime moved %v -> %v)", past, after.ModTime())
	}
}

// The gate covers epics, both ways. A board declaring an older layout is
// refused, and that has to include every shard kind — a gate with a hole in it
// would let a stale board be mutated, or misread, through epics/ instead of
// tasks/.
func TestSaveEpicRefusedOnOutdatedBoard(t *testing.T) {
	s, root := epicStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "meta.json"), []byte("{\n  \"schema_version\": 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := s.SaveEpic(epicNamed("e-k3m9", "epic"))
	if err == nil {
		t.Fatal("SaveEpic on an outdated board must be refused")
	}
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Errorf("SaveEpic error = %v, want id schema-upgrade-required", err)
	}
	// And so is reading: this board is below the layout `furrow upgrade`
	// starts from, and the refusal says so.
	if _, err := s.LoadEpics(); !errors.As(err, &fe) || fe.Kind != core.KindSchemaTooOld {
		t.Errorf("LoadEpics on a v1 board = %v, want schema-too-old", err)
	}
}

// NextEpicID uses the epic prefix, not the task one. That is the property the
// shared bodies/ directory rests on: an id names its entity kind on sight.
func TestNextEpicIDUsesTheEpicPrefix(t *testing.T) {
	s, _ := epicStore(t)
	id, err := s.NextEpicID()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "e-") {
		t.Errorf("NextEpicID = %q, want an e- prefix", id)
	}
	if len(id) != len("e-")+5 {
		t.Errorf("NextEpicID = %q, want %d chars of suffix", id, 5)
	}
	other, err := s.NextEpicID()
	if err != nil {
		t.Fatal(err)
	}
	if id == other {
		t.Errorf("two NextEpicID calls returned the same id %q", id)
	}
}

// DeleteEpic removes exactly epics/<id>.json; an absent shard is a no-op, so a
// re-run after a partial `epic rm` is idempotent.
func TestDeleteEpic(t *testing.T) {
	s, root := epicStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEpic(epicNamed("e-gone", "gone")); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEpic(epicNamed("e-stay", "stays")); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEpic("e-gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "epics", "e-gone.json")); !os.IsNotExist(err) {
		t.Errorf("shard survived: %v", err)
	}
	if _, ok, _ := s.LoadEpic("e-stay"); !ok {
		t.Error("the other shard went too")
	}
	if err := s.DeleteEpic("e-gone"); err != nil {
		t.Errorf("absent is not an error: %v", err)
	}
}

// An epic with no id is refused: SaveEpic files an epic under its id, so this
// one went to epics/.json, a hidden shard under no id (t-ayx8).
func TestSaveEpicRefusesAnEpicWithNoID(t *testing.T) {
	s := newStore(t)
	err := s.SaveEpic(&core.Epic{Title: "no id"})
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindValidation || fe.Code != core.CodeValidation {
		t.Fatalf("SaveEpic = %v, want a validation refusal", err)
	}
	if !strings.Contains(fe.Msg, "nothing was written") {
		t.Errorf("the refusal does not say that nothing was written: %s", fe.Msg)
	}
	if _, err := os.Stat(s.epicPath("")); !os.IsNotExist(err) {
		t.Errorf("the refused write left %s behind", s.epicPath(""))
	}
}
