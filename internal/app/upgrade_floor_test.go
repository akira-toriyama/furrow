package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// belowFloor is the layout just under the one `furrow upgrade` starts from.
const belowFloor = core.UpgradeFloor - 1

// wantTooOld asserts err is the floor's refusal and returns it.
func wantTooOld(t *testing.T, err error) *core.Error {
	t.Helper()
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindSchemaTooOld {
		t.Fatalf("upgrade error = %v, want kind %s", err, core.KindSchemaTooOld)
	}
	if fe.Code != core.CodeValidation {
		t.Errorf("exit code = %d, want %d: the board is what has to change, not the binary", fe.Code, core.CodeValidation)
	}
	d, _ := fe.Details.(map[string]any)
	if d["upgrade_floor"] != core.UpgradeFloor || d["binary_schema"] != core.SchemaVersion {
		t.Errorf("details = %v, want upgrade_floor %d and binary_schema %d", fe.Details, core.UpgradeFloor, core.SchemaVersion)
	}
	return fe
}

// `furrow upgrade` starts from core.UpgradeFloor. A board below it is refused,
// in the preview as much as in the apply (a preview that passed would promise
// an apply that cannot run), with the remedy in the message — the older furrow
// that still carries the conversions — and not one byte written.
func TestUpgradeRefusesABoardBelowTheFloor(t *testing.T) {
	a, meta := outdatedBoard(t)
	old := metaAt(belowFloor)
	if err := os.WriteFile(meta, old, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, apply := range []bool{false, true} {
		_, err := a.Upgrade(apply)
		fe := wantTooOld(t, err)
		if d, _ := fe.Details.(map[string]any); d["board_schema"] != belowFloor {
			t.Errorf("details.board_schema = %v, want %d", d["board_schema"], belowFloor)
		}
		if !strings.Contains(fe.Msg, "furrow "+core.UpgradeFloorRelease+" release") {
			t.Errorf("the refusal must name the furrow that reaches the floor (%s): %q", core.UpgradeFloorRelease, fe.Msg)
		}
		if got, _ := os.ReadFile(meta); !bytes.Equal(got, old) {
			t.Errorf("apply=%t wrote meta.json: %q", apply, got)
		}
	}
}

// A refusal is total. With the hot store at the floor and the archive below
// it, raising the hot one alone would leave a v14 board over an archive no
// furrow can write or upgrade — so pass 1 gates every store before pass 2
// writes any, and the message says which store holds the board back.
func TestUpgradeBelowTheFloorRefusesTheWholeBoard(t *testing.T) {
	dir, a := boardWithOutdatedArchive(t)
	hotMeta := filepath.Join(dir, DirName, "meta.json")
	arcDir := filepath.Join(dir, DirName, "archive")
	if err := os.WriteFile(hotMeta, floorMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(arcDir, "meta.json"), metaAt(belowFloor), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := a.Upgrade(true)
	fe := wantTooOld(t, err)
	if !strings.HasPrefix(fe.Msg, "archive store: ") {
		t.Errorf("the refusal must name the store below the floor: %q", fe.Msg)
	}
	if got, _ := os.ReadFile(hotMeta); !bytes.Equal(got, floorMeta) {
		t.Errorf("the hot store was raised although the archive refused: %q", got)
	}
}

// A store with shards and no meta.json declares no layout at all, so there is
// nothing to say it is at the floor: refused, in words that neither call it
// "schema v0" nor send its owner to an older furrow, which would refuse it the
// same way.
func TestUpgradeRefusesShardsWithoutMeta(t *testing.T) {
	a, meta := outdatedBoard(t)
	if err := os.Remove(meta); err != nil {
		t.Fatal(err)
	}
	_, err := a.Upgrade(true)
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindInternal || !strings.Contains(fe.Msg, "restore it from git") {
		t.Fatalf("upgrade error = %v, want the answer of a meta.json that does not parse", err)
	}
	if strings.Contains(fe.Msg, "v0") || strings.Contains(fe.Msg, "release") {
		t.Errorf("message = %q, want no v0 and no older furrow in it", fe.Msg)
	}
	if _, err := os.Stat(meta); !os.IsNotExist(err) {
		t.Error("a refused upgrade stamped meta.json")
	}
}

// The floor is about boards something OLD wrote. A fresh, empty store declares
// no version because nothing has been written to it — the store calls it
// writable, and upgrade stamps it as the first ordinary write would.
func TestUpgradeStampsAFreshUnstampedStore(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, DirName, "meta.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Upgrade(true); err != nil {
		t.Fatalf("upgrade of a fresh, unstamped store: %v", err)
	}
	if v, _ := a.Store.BoardVersion(); v != core.SchemaVersion {
		t.Errorf("board version = %d, want %d", v, core.SchemaVersion)
	}
}

// A conversion goes when the floor rises past it, so the keys it consumed —
// `type` and `parent`, retired in v6, and `status`, `reviewed` and `body`,
// retired in v13 — are ordinary unknown keys now: upgrade carries them through
// untouched, lint names them, and `furrow tidy --unknown-keys` is how a board
// drops them. The one thing upgrade must not do is act on them (move the task
// to the old lane, file it under an epic, turn it into one).
func TestUpgradeLeavesTheKeysOfARetiredConversionParked(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	fdir := filepath.Join(dir, DirName)
	shard := filepath.Join(fdir, "tasks", "t-old01.json")
	raw := `{
  "id": "t-old01",
  "title": "filed under an epic, the v5 way",
  "lane": "backlog",
  "priority": 100,
  "labels": [],
  "repos": [],
  "deps": [],
  "refs": [],
  "checklist": [],
  "created": "2026-06-01T10:00:00Z",
  "updated": "2026-07-01T10:00:00Z",
  "closed": null,
  "body": "bodies/t-old01.md",
  "parent": "t-box01",
  "reviewed": "2026-06-20T01:02:03Z",
  "status": "ready",
  "type": "epic"
}
`
	if err := os.WriteFile(shard, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "bodies", "t-old01.md"), []byte("# old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "meta.json"), floorMeta, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := a.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	// The one change is v14's own: the shard gains an empty meta, before the
	// keys it parks.
	if got, want := readFile(t, fdir, "tasks/t-old01.json"), strings.Replace(raw, `"closed": null,`, `"closed": null,`+"\n  \"meta\": {},", 1); got != want {
		t.Errorf("upgrade changed a shard carrying retired keys:\n%s", got)
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	if len(epics) != 0 {
		t.Errorf("upgrade made %d epic(s) out of a retired `type` key", len(epics))
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	named := false
	for _, p := range ps {
		if p.Code == "unknown-shard-key" && p.ID == "t-old01" {
			named = true
		}
	}
	if !named {
		t.Errorf("lint = %+v, want unknown-shard-key on t-old01", ps)
	}
	rep, err := a.Tidy(TidyOpts{UnknownKeys: true, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Applied || len(rep.UnknownKeys) == 0 {
		t.Errorf("tidy --unknown-keys = %+v, want it to drop the retired keys", rep)
	}
	got, _ := os.ReadFile(shard)
	for _, key := range []string{"body", "parent", "reviewed", "status", "type"} {
		if strings.Contains(string(got), `"`+key+`":`) {
			t.Errorf("tidy --unknown-keys left the retired key %s:\n%s", key, got)
		}
	}
}

// Save refuses an index holding one id twice (core.CheckUniqueIDs), and it
// runs AFTER the store's version is raised. Left to Save, that refusal would
// leave a board stamped at this layout whose shards were never converted — and
// a re-run skips a store already at this layout. So upgrade asks before it
// writes: the preview refuses as the apply does, and meta.json stays.
func TestUpgradeRefusesADuplicateIDBeforeRaisingTheVersion(t *testing.T) {
	a, meta := outdatedBoard(t)
	tasks := filepath.Join(filepath.Dir(meta), "tasks")
	shards, err := os.ReadDir(tasks)
	if err != nil || len(shards) != 1 {
		t.Fatalf("precondition: one task shard, got %v (%v)", shards, err)
	}
	raw, err := os.ReadFile(filepath.Join(tasks, shards[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasks, "t-copy1.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, apply := range []bool{false, true} {
		if _, err := a.Upgrade(apply); err == nil || !strings.Contains(err.Error(), "duplicate task id") {
			t.Fatalf("apply=%t: upgrade = %v, want the duplicate-id refusal", apply, err)
		}
		if got, _ := os.ReadFile(meta); !bytes.Equal(got, floorMeta) {
			t.Errorf("apply=%t: a refused upgrade raised the board: %q", apply, got)
		}
	}
}
