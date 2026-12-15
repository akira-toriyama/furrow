package app

import (
	"bytes"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

var updateFrozenBoard = flag.Bool("update-frozen-board", false,
	"rewrite fsstore's frozen board from the upgrade of testdata/board-v12 (only alongside a change to the v13 shard shape)")

const (
	// boardV12Dir is a board at the upgrade floor: fsstore's frozen board as it
	// stood at layout v12, bytes a v12 furrow round-tripped. What it holds
	// never moves — what a v12 furrow wrote is history. It only grows, by
	// bytes a v12 furrow also wrote that a new conversion step reads (the
	// `activated` lines in bodies/e-frzn1.md, which `epic activate` appended).
	boardV12Dir = "testdata/board-v12"
	// frozenBoardDir is fsstore's frozen board, the board at THIS binary's
	// layout (frozen_board_test.go there round-trips it).
	frozenBoardDir = "../store/fsstore/testdata/frozen-board"
)

// The v12 -> v13 flag day against bytes this binary did not write: upgrading
// the v12 board must give the frozen v13 board, file for file and byte for
// byte. This is what holds convertV13 and the frozen board together — the
// frozen board alone would pass a round-trip with a v12 key parked at the end
// of every shard, and a conversion alone has no committed bytes to answer to.
//
// The comparison covers every file the v12 board holds and every file the
// upgrade leaves: a file the upgrade removes must be gone from the frozen
// board too. A frozen-board file with no v12 namesake is outside it, which is
// where a field v13 ADDS is shown (it has no v12 form to convert from).
//
// Moving the v13 shape. Until furrow v11's flag day v13 is unreleased, so a
// v11 change to a shard joins it with no second bump, by this recipe (after
// the flag day a shape change is a new layout, with a floor board of its own):
//
//  1. change the struct, its schema const and docs/schema/, and add the step to
//     convertV13;
//  2. go test ./internal/app -run TestUpgradeTurnsTheV12BoardIntoTheFrozenBoard -update-frozen-board
//  3. go test ./internal/core -run TestShardFieldsGolden -update-fields
//  4. read the frozen board's git diff: it is what every v12 board will see.
func TestUpgradeTurnsTheV12BoardIntoTheFrozenBoard(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, DirName)
	v12 := boardFiles(t, boardV12Dir)
	for name, data := range v12 {
		p := filepath.Join(store, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a, err := openAt(store)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := a.Store.BoardVersion(); err != nil || v != core.UpgradeFloor {
		t.Fatalf("%s declares v%d (%v), want the upgrade floor v%d", boardV12Dir, v, err, core.UpgradeFloor)
	}

	rep, err := a.Upgrade(true)
	if err != nil {
		t.Fatalf("upgrade the v12 board: %v", err)
	}
	if !rep.Applied || rep.From != core.UpgradeFloor || rep.To != core.SchemaVersion {
		t.Fatalf("report = %+v, want an applied v%d -> v%d", rep, core.UpgradeFloor, core.SchemaVersion)
	}
	if again, err := a.Upgrade(true); err != nil || again.Pending || again.Applied || len(again.Stores) != 0 {
		t.Errorf("a second upgrade = %+v (%v), want a clean no-op", again, err)
	}
	got := boardFiles(t, store)

	// Every convertV13 step must leave a v13 shard alone, and a no-op second
	// run does not show that: it stops at the version. So the converted board
	// is declared v12 again and upgraded once more; nothing but meta.json may
	// have moved in between, and it must end where it was.
	if err := os.WriteFile(filepath.Join(store, "meta.json"), v12["meta.json"], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Upgrade(true); err != nil {
		t.Fatalf("upgrade the converted board again: %v", err)
	}
	for name, data := range boardFiles(t, store) {
		if !bytes.Equal(data, got[name]) {
			t.Errorf("%s: converting an already-converted shard changed it — a convertV13 step is not idempotent:\n--- first\n%s--- second\n%s",
				name, got[name], data)
		}
	}
	names := map[string]bool{}
	for n := range v12 {
		names[n] = true
	}
	for n := range got {
		names[n] = true
	}
	frozen := boardFiles(t, frozenBoardDir)
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for n := range names {
			if !yield(n) {
				return
			}
		}
	}) {
		g, gok := got[name]
		if *updateFrozenBoard {
			p := filepath.Join(frozenBoardDir, name)
			if !gok {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, g, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		f, fok := frozen[name]
		switch {
		case !gok && fok:
			t.Errorf("%s: the upgrade removes it, the frozen board still has it", name)
		case gok && !fok:
			t.Errorf("%s: the upgrade leaves it, the frozen board has no such file", name)
		case !bytes.Equal(g, f):
			t.Errorf("%s: the upgraded v12 shard is not the frozen board's:\n--- upgraded\n%s--- frozen\n%s"+
				"A v13 shape change needs its step in convertV13 and the frozen board moved with it "+
				"(the recipe is this test's doc comment).", name, g, f)
		}
	}
	if *updateFrozenBoard {
		t.Log("frozen board rewritten from the upgraded v12 board — review the git diff")
	}
}

// boardFiles reads a store's own files — meta.json and everything under the
// shard and body directories — keyed by slash-separated relative path. A
// store's config.toml and its git plumbing are not the layout's. The archive
// store is not read: the v12 board has none, and Upgrade runs an archive
// through the same convertV13 (upgrade_test.go covers raising both stores).
func boardFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		top, _, nested := strings.Cut(rel, "/")
		if rel != "meta.json" && (!nested || !slices.Contains([]string{"tasks", "epics", "repos", "bodies"}, top)) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// failingEpicStore fails SaveEpic while failures is above zero.
type failingEpicStore struct {
	Store
	failures int
}

func (s *failingEpicStore) SaveEpic(e *core.Epic) error {
	if s.failures > 0 {
		s.failures--
		return core.Internalf(e.ID, "write epic: disk full")
	}
	return s.Store.SaveEpic(e)
}

// An upgrade whose write fails part-way must not leave the store declaring
// v13: the next run skips a store that does, and the boxes it had not reached
// would stay without their `activated` with nothing to say so — no code reads
// the body it comes from once the board is v13. The store is declared v12
// again, the error says to run the upgrade again, and that run ends on the
// same bytes as an upgrade that never failed.
func TestUpgradeThatStopsPartWayCanBeRunAgain(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, DirName)
	for name, data := range boardFiles(t, boardV12Dir) {
		p := filepath.Join(store, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a, err := openAt(store)
	if err != nil {
		t.Fatal(err)
	}
	failing := &failingEpicStore{Store: a.Store, failures: 1}
	a.Store = failing

	_, err = a.Upgrade(true)
	if err == nil {
		t.Fatal("the failed epic write must fail the upgrade")
	}
	if !strings.Contains(err.Error(), "furrow upgrade --yes") || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("the error must name the way on and keep the cause: %v", err)
	}
	if v, verr := a.Store.BoardVersion(); verr != nil || v != core.UpgradeFloor {
		t.Fatalf("after the failed run the store declares v%d (%v), want v%d again", v, verr, core.UpgradeFloor)
	}
	if _, err := a.Store.LoadEpics(); err == nil {
		t.Error("the half-converted store must be refused until it is upgraded")
	}

	rep, err := a.Upgrade(true)
	if err != nil || !rep.Applied {
		t.Fatalf("the second run: %+v (%v)", rep, err)
	}
	frozen := boardFiles(t, frozenBoardDir)
	for name, data := range boardFiles(t, store) {
		if want, ok := frozen[name]; ok && !bytes.Equal(data, want) {
			t.Errorf("%s after the second run differs from the frozen board:\n%s", name, data)
		}
	}
	if e, ok, err := a.Store.LoadEpic("e-frzn1"); err != nil || !ok || e.Activated == nil {
		t.Errorf("e-frzn1 lost its activated across the failed run: %+v (%v)", e, err)
	}
}
