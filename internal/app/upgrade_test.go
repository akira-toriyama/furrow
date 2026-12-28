package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// metaAt is a meta.json declaring layout v, in the marshaller's own bytes.
func metaAt(v int) []byte {
	return fmt.Appendf(nil, "{\n  \"schema_version\": %d\n}\n", v)
}

// floorMeta is the meta.json of an outdated board `furrow upgrade` still
// reaches: core.UpgradeFloor, the layout the previous major wrote.
var floorMeta = metaAt(core.UpgradeFloor)

// outdatedBoard inits a real board on disk, then walks its meta.json back to
// the upgrade floor — the state the operator's board is in whenever furrow's
// HEAD has moved ahead of the release that last wrote it.
func outdatedBoard(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Add("a task", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(dir, DirName, "meta.json")
	if err := os.WriteFile(meta, floorMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	return a, meta
}

// The default is a preview: it reports the flag day it WOULD perform and writes
// nothing. (`archive`'s guard — a destructive op never fires without --yes.)
func TestUpgradeDryRunWritesNothing(t *testing.T) {
	a, meta := outdatedBoard(t)
	before, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := a.Upgrade(false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pending || rep.Applied {
		t.Errorf("dry run = %+v, want changed:true applied:false", rep)
	}
	if rep.From != core.UpgradeFloor || rep.To != core.SchemaVersion {
		t.Errorf("report says %d -> %d, want %d -> %d", rep.From, rep.To, core.UpgradeFloor, core.SchemaVersion)
	}
	if len(rep.Stores) != 1 || rep.Stores[0].Tasks != 1 {
		t.Errorf("stores = %+v, want the one hot store with 1 shard", rep.Stores)
	}

	after, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("meta.json = %q, want it untouched (%q)", after, before)
	}
}

// --yes performs the flag day: meta.json carries the new layout (through the
// single marshaller path) and ordinary writes are unblocked again.
func TestUpgradeApplies(t *testing.T) {
	a, meta := outdatedBoard(t)

	if _, err := a.Add("blocked", AddOpts{}); err == nil {
		t.Fatal("precondition: an outdated board must refuse writes")
	}

	rep, err := a.Upgrade(true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending || !rep.Applied || len(rep.Stores) == 0 {
		t.Errorf("apply = %+v, want changed:true applied:true", rep)
	}

	want, err := core.MarshalMeta(&core.Meta{SchemaVersion: core.SchemaVersion})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("meta.json = %q, want the single-marshaller bytes %q", got, want)
	}
	if _, err := a.Add("now allowed", AddOpts{}); err != nil {
		t.Errorf("after the upgrade, writes must work: %v", err)
	}
}

// A board is often TWO stores on disk. Raising only the hot one would leave
// .furrow/archive/ behind, and the next `furrow archive` would die on its write
// gate — a store nobody remembers exists.
func TestUpgradeAlsoRaisesArchiveStore(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := a.Add("done thing", AddOpts{Lane: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ArchiveIDs([]string{tk.ID}, false); err != nil {
		t.Fatal(err)
	}
	arcMeta := filepath.Join(dir, DirName, "archive", "meta.json")
	if _, err := os.Stat(arcMeta); err != nil {
		t.Fatalf("precondition: archive store must exist: %v", err)
	}

	old := floorMeta
	for _, p := range []string{filepath.Join(dir, DirName, "meta.json"), arcMeta} {
		if err := os.WriteFile(p, old, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := a.Upgrade(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Stores) != 2 {
		t.Fatalf("stores = %+v, want both the hot store and archive/", rep.Stores)
	}
	got, err := os.ReadFile(arcMeta)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) == string(old) {
		t.Error("archive/meta.json was left on the old layout — the next archive would refuse to write it")
	}
}

// `archive` writes TWO stores, and it commits the destination before
// destroying the source. On a read-only board that ordering leaked: the
// sibling .furrow/archive/ is born fresh, so it passed the store's fresh-stamp
// exemption and got written (stamped with the BINARY's layout, one ahead of
// the board that owns it) — and only THEN did the hot store's gate refuse. The task ended up in both stores, and a v4 archive sat under a v3
// board. A refusal has to be total, so the whole operation is gated up front.
func TestArchiveOnAnOutdatedBoardWritesNothing(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := a.Add("done thing", AddOpts{Lane: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirName, "meta.json"),
		floorMeta, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = a.ArchiveIDs([]string{tk.ID}, false)
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Fatalf("archive onto an outdated board = %v, want schema-upgrade-required", err)
	}

	if _, err := os.Stat(filepath.Join(dir, DirName, "archive")); !os.IsNotExist(err) {
		t.Error("a refused archive must not create the sibling archive store")
	}
	idx, err := a.Store.ForUpgrade().Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, i := idx.Find(tk.ID); i < 0 {
		t.Error("the task left the hot store on a refused archive")
	}
}

// Safe to run at any time: a current board is a clean no-op, exit 0.
func TestUpgradeIdempotent(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := a.Upgrade(true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending || rep.Applied || len(rep.Stores) != 0 {
		t.Errorf("upgrade of a current board = %+v, want a no-op", rep)
	}
}

// A board NEWER than this binary is not something to "upgrade" — it means the
// BINARY is stale. Refuse (exit 3); there is no downgrade path.
func TestUpgradeRefusesNewerBoard(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirName, "meta.json"),
		[]byte("{\n  \"schema_version\": 99\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = a.Upgrade(true)
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindSchemaTooNew {
		t.Fatalf("Upgrade error = %v, want id schema-too-new", err)
	}
	if fe.Code != core.CodeInternal {
		t.Errorf("exit code = %d, want %d", fe.Code, core.CodeInternal)
	}
}

// `board` is the last thing that still answers when the board and the binary
// disagree — that is what makes it usable as CI's pre-flight. It must never fail.
func TestBoardReportsSchemaAndNeverFails(t *testing.T) {
	a, meta := outdatedBoard(t)
	b := a.Board()
	if b.SchemaVersion != core.UpgradeFloor || b.BinarySchemaVersion != core.SchemaVersion {
		t.Errorf("board = v%d/v%d, want v%d/v%d", b.SchemaVersion, b.BinarySchemaVersion, core.UpgradeFloor, core.SchemaVersion)
	}
	if b.SchemaState != SchemaOutdated || b.Writable {
		t.Errorf("state = %q writable=%t, want %q/false", b.SchemaState, b.Writable, SchemaOutdated)
	}

	if err := os.WriteFile(meta, []byte("{\n  \"schema_version\": 99\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := a.Board(); b.SchemaState != SchemaTooNew || b.Writable {
		t.Errorf("too-new board state = %q writable=%t, want %q/false", b.SchemaState, b.Writable, SchemaTooNew)
	}

	if err := os.WriteFile(meta, []byte("{ not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := a.Board(); b.SchemaState != SchemaUnreadable || b.Writable {
		t.Errorf("garbled board state = %q writable=%t, want %q/false", b.SchemaState, b.Writable, SchemaUnreadable)
	}
}

// An unstamped but EMPTY board (a bare `.furrow/`, or an `init` interrupted
// after config.toml but before the first Save) is version 0 — yet it is
// perfectly writable: the first write stamps it. Deriving `writable` from the two
// version integers called that board outdated and unwritable, which would have
// failed the CI pre-flight on a board that would have taken the write. Both
// `board` and `lint` must ask the store, which owns the rule.
func TestFreshUnstampedBoardIsWritable(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, DirName, "meta.json")); err != nil {
		t.Fatal(err)
	}

	b := a.Board()
	if !b.Writable || b.SchemaState != SchemaCurrent {
		t.Errorf("fresh unstamped board = {state:%q writable:%t}, want {%q true} — the first write stamps it",
			b.SchemaState, b.Writable, SchemaCurrent)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Code == "schema-outdated" {
			t.Errorf("a writable board must not warn schema-outdated: %+v", p)
		}
	}

	if _, err := a.Add("first", AddOpts{}); err != nil {
		t.Fatalf("a fresh board must accept its first write: %v", err)
	}
	if v, _ := a.Store.BoardVersion(); v != core.SchemaVersion {
		t.Errorf("board version after the first write = %d, want %d", v, core.SchemaVersion)
	}
}

// lint is a read, and an outdated board refuses it like every read: there is
// no reader here for the layout it is in, so there is nothing lint could say
// about its shards that would be true. `furrow upgrade` is the way out, and
// lint answers again the moment it has run.
func TestLintRefusesAnOutdatedBoard(t *testing.T) {
	a, _ := outdatedBoard(t)
	var fe *core.Error
	if _, err := a.Lint(); !errors.As(err, &fe) || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Fatalf("lint on an outdated board = %v, want schema-upgrade-required", err)
	}
	if !strings.Contains(fe.Msg, "furrow upgrade") {
		t.Errorf("the refusal must name the command that fixes it: %q", fe.Msg)
	}

	if _, err := a.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Lint(); err != nil {
		t.Errorf("lint after the upgrade: %v", err)
	}
}

// A board is TWO stores on disk once anything has been archived, and both carry a
// meta.json. `board` reports the worse of the two, and `writable` is the hot
// store's own answer: the CI pre-flight branches on it, and its writes land
// while archive/ alone is behind. `writable` was false there, over an `add` that
// passed (t-mh2d).
//
// The hot store of such a board reads and writes (it is on this layout); what
// opens the archive store is refused, and the refusal names that store.
func TestBoardAndLintSeeAnOutdatedArchive(t *testing.T) {
	dir, a := boardWithOutdatedArchive(t)
	_ = dir

	b := a.Board()
	if !b.Writable || b.SchemaState != SchemaOutdated || !b.ArchiveOnly {
		t.Errorf("board = {state:%q writable:%t archive only:%t}, want {%q true true} — the archive store alone is behind",
			b.SchemaState, b.Writable, b.ArchiveOnly, SchemaOutdated)
	}
	if _, err := a.Add("written beside it", AddOpts{}); err != nil {
		t.Errorf("writable is true, so a write must land: %v", err)
	}

	if _, err := a.List(QueryOpts{}); err != nil {
		t.Errorf("the hot store is current and must read: %v", err)
	}
	var fe *core.Error
	if _, err := a.Lint(); !errors.As(err, &fe) || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Fatalf("lint with an outdated archive = %v, want schema-upgrade-required", err)
	}
	if !strings.HasPrefix(fe.Msg, "archive store: ") {
		t.Errorf("the refusal must name the store that fell behind: %q", fe.Msg)
	}
	if _, err := a.List(QueryOpts{Archived: true}); !errors.As(err, &fe) || !strings.HasPrefix(fe.Msg, "archive store: ") {
		t.Errorf("ls --archived with an outdated archive = %v, want the archive store's refusal", err)
	}

	if _, err := a.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Lint(); err != nil {
		t.Errorf("lint after the upgrade: %v", err)
	}
}

// The report's top-level from/to must not contradict `changed`. It used to take
// `from` from the hot store alone, so a board whose ONLY outdated store was the
// archive emitted {"from":4,"to":4,"changed":true} — a machine branching on
// from != to reads "nothing to do" while pending says otherwise.
func TestUpgradeReportFromIsTheOldestStore(t *testing.T) {
	_, a := boardWithOutdatedArchive(t)

	rep, err := a.Upgrade(false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pending {
		t.Fatal("precondition: the archive store is behind, so an upgrade is pending")
	}
	if rep.From != core.UpgradeFloor {
		t.Errorf("report.from = %d, want %d (the OLDEST store, not the hot one) — from == to would contradict pending:true", rep.From, core.UpgradeFloor)
	}
	if rep.From == rep.To {
		t.Error("from == to while changed is true — the two keys contradict each other")
	}

	if _, err := a.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	if b := a.Board(); !b.Writable || b.SchemaState != SchemaCurrent {
		t.Errorf("after upgrade: board = {state:%q writable:%t}, want current/true", b.SchemaState, b.Writable)
	}
}

// boardWithOutdatedArchive builds the divergent state: a CURRENT hot store with an
// archive store one layout behind.
func boardWithOutdatedArchive(t *testing.T) (string, *App) {
	t.Helper()
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := a.Add("done thing", AddOpts{Lane: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ArchiveIDs([]string{tk.ID}, false); err != nil {
		t.Fatal(err)
	}
	arcMeta := filepath.Join(dir, DirName, "archive", "meta.json")
	if _, err := os.Stat(arcMeta); err != nil {
		t.Fatalf("precondition: the archive store must exist: %v", err)
	}
	if err := os.WriteFile(arcMeta, floorMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, a
}
