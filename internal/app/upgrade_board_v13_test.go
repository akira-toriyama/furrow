package app

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

var updateFrozenBoard = flag.Bool("update-frozen-board", false,
	"rewrite fsstore's frozen board from the upgrade of testdata/board-v13 (only alongside a change to the v14 shard shape)")

const (
	// boardV13Dir is a board at the upgrade floor: fsstore's frozen board as it
	// stood at layout v13, bytes a v13 furrow round-tripped. What it holds
	// never moves — what a v13 furrow wrote is history. It only grows, by
	// bytes a v13 furrow also wrote that a new conversion step reads.
	boardV13Dir = "testdata/board-v13"
	// frozenBoardDir is fsstore's frozen board, the board at THIS binary's
	// layout (frozen_board_test.go there round-trips it).
	frozenBoardDir = "../store/fsstore/testdata/frozen-board"
)

// The v13 -> v14 flag day against bytes this binary did not write: upgrading
// the v13 board must give the frozen v14 board, file for file and byte for
// byte. This is what holds convertV14 and the frozen board together — the
// frozen board alone would pass a round-trip with a v13 key parked at the end
// of every shard, and a conversion alone has no committed bytes to answer to.
//
// The comparison covers every file the v13 board holds and every file the
// upgrade leaves: a file the upgrade removes must be gone from the frozen
// board too. A frozen-board file with no v13 namesake is outside it, which is
// where a field v14 ADDS is shown (it has no v13 form to convert from).
//
// Moving the v14 shape. Until furrow v12's flag day v14 is unreleased, so a
// v12 change to a shard joins it with no second bump, by this recipe (after
// the flag day a shape change is a new layout, with a floor board of its own):
//
//  1. change the struct, its schema const and docs/schema/, and add the step to
//     convertV14;
//  2. go test ./internal/app -run TestUpgradeTurnsTheV13BoardIntoTheFrozenBoard -update-frozen-board
//  3. go test ./internal/core -run TestShardFieldsGolden -update-fields
//  4. read the frozen board's git diff: it is what every v13 board will see.
//
// A v13-shaped shard on a board that declares v14 has tests of its own, through
// `furrow upgrade` (upgrade_leftover_test.go), `furrow lint` (shard-outdated:
// TestLintReportsAV13ShapedShardAsAnError), `furrow tidy` (the refusal:
// TestTidyUnknownKeysRefusesABoardWithV13ShapedShards) and all three from the
// CLI (TestUpgradeFinishesAShardLeftInTheOlderShape in internal/cli). They
// plant an epic and a task in v13's shape (plantV13Epic, plantClaim).
func TestUpgradeTurnsTheV13BoardIntoTheFrozenBoard(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, DirName)
	v13 := boardFiles(t, boardV13Dir)
	for name, data := range v13 {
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
		t.Fatalf("%s declares v%d (%v), want the upgrade floor v%d", boardV13Dir, v, err, core.UpgradeFloor)
	}

	rep, err := a.Upgrade(true)
	if err != nil {
		t.Fatalf("upgrade the v13 board: %v", err)
	}
	if !rep.Applied || rep.From != core.UpgradeFloor || rep.To != core.SchemaVersion {
		t.Fatalf("report = %+v, want an applied v%d -> v%d", rep, core.UpgradeFloor, core.SchemaVersion)
	}
	// e-frzn2 alone held `pinned: true`: every epic is rewritten, and only it is
	// counted as a loss. So is t-frzn5, the one task with a `claim`. The board
	// holds one epic for each row of the table in core's v14LaneFor, so each of
	// the recommended roles takes one.
	if st := rep.Stores[0]; st.EpicsRewritten != 5 || st.Dropped.Pinned != 1 || st.Dropped.Claims != 1 {
		t.Errorf("store = %+v, want the five epics rewritten, one counted as pinned and one task as claimed", st)
	}
	if got, want := rep.Stores[0].EpicsByLane, []UpgradeLaneCount{{"active", 1}, {"someday", 1}, {"standing", 1}, {"achieved", 1}, {"dropped", 1}}; !slices.Equal(got, want) {
		t.Errorf("epic lanes = %v, want %v", got, want)
	}
	// Until v14 an epic's meta took any key. e-frzn1's two are defined by no
	// [meta.<key>] table of this board: the upgrade names them and goes on,
	// and the values stay.
	if got, want := fmt.Sprint(rep.UndefinedMeta), "[{place [e-frzn1]} {span [e-frzn1]}]"; got != want {
		t.Errorf("undefined meta = %s, want %s", got, want)
	}
	if again, err := a.Upgrade(true); err != nil || again.Pending || again.Applied || len(again.Stores) != 0 || again.UndefinedMeta == nil || len(again.UndefinedMeta) != 0 {
		t.Errorf("a second upgrade = %+v (%v), want a clean no-op", again, err)
	}
	got := boardFiles(t, store)

	// Every convertV14 step must leave a v14 shard alone, and a no-op second
	// run does not show that: it stops at the version. So the converted board
	// is declared v13 again and upgraded once more; nothing but meta.json may
	// have moved in between, and it must end where it was.
	if err := os.WriteFile(filepath.Join(store, "meta.json"), v13["meta.json"], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Upgrade(true); err != nil {
		t.Fatalf("upgrade the converted board again: %v", err)
	}
	for name, data := range boardFiles(t, store) {
		if !bytes.Equal(data, got[name]) {
			t.Errorf("%s: converting an already-converted shard changed it — a convertV14 step is not idempotent:\n--- first\n%s--- second\n%s",
				name, got[name], data)
		}
	}
	names := map[string]bool{}
	for n := range v13 {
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
			t.Errorf("%s: the upgraded v13 shard is not the frozen board's:\n--- upgraded\n%s--- frozen\n%s"+
				"A v14 shape change needs its step in convertV14 and the frozen board moved with it "+
				"(the recipe is this test's doc comment).", name, g, f)
		}
	}
	if *updateFrozenBoard {
		t.Log("frozen board rewritten from the upgraded v13 board — review the git diff")
	}
}

// boardFiles reads a store's own files — meta.json and everything under the
// shard and body directories — keyed by slash-separated relative path. A
// store's config.toml and its git plumbing are not the layout's. The archive
// store is not read: the v13 board has none, and Upgrade runs an archive
// through the same convertV14 (upgrade_test.go covers raising both stores).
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
		if rel != "meta.json" && (!nested || !slices.Contains([]string{"tasks", "epics", "bodies"}, top)) {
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

// failingEpicStore fails SaveEpic while failures is above zero, on the store
// and on its ForUpgrade view, which is what the upgrade writes through.
type failingEpicStore struct {
	Store
	failures int
}

func (s *failingEpicStore) SaveEpic(e *core.Epic) error { return s.save(s.Store, e) }

func (s *failingEpicStore) ForUpgrade() core.Store {
	return failingUpgradeView{Store: s.Store.ForUpgrade(), of: s}
}

func (s *failingEpicStore) save(to core.Store, e *core.Epic) error {
	if s.failures > 0 {
		s.failures--
		return core.Internalf(e.ID, "write epic: disk full")
	}
	return to.SaveEpic(e)
}

type failingUpgradeView struct {
	core.Store
	of *failingEpicStore
}

func (v failingUpgradeView) SaveEpic(e *core.Epic) error { return v.of.save(v.Store, e) }

// An upgrade whose write fails part-way must not leave the store declaring
// v14: the next run re-spells no epic shard of a store that does, and the one
// this run had not reached — here an epic without `deps`, a key the schema
// requires — would stay as it was with nothing to say so. The store still
// declares v13, the error says to run the upgrade again, and that run ends on
// the same bytes as an upgrade that never failed.
func TestUpgradeThatStopsPartWayCanBeRunAgain(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, DirName)
	files := boardFiles(t, boardV13Dir)
	stale := core.EpicPath("e-frzn1")
	files[stale] = bytes.Replace(files[stale], []byte("  \"deps\": [],\n"), nil, 1)
	for name, data := range files {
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
}
