package fsstore

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The frozen board: a REAL board's bytes, committed under testdata/, that a
// Load → Save round-trip must reproduce exactly.
//
// Every other determinism test in this repo builds its fixture with the code under
// test, so both sides of the comparison move together: change the marshaller and
// the shard shape at once, and they all stay green. The bytes here were written by
// an earlier furrow and are checked in, so they cannot move with the code — which
// is what makes this the guard for the case t-ye3c is about: **a shard field added
// without bumping `core.SchemaVersion`.**
//
// What it catches that nothing else does:
//
//   - A new NON-omitempty field: every shard on every board grows `"newfield": null`
//     on the next ordinary write. TestShardFieldsGolden sees the struct change and
//     can be waved through with -update-fields; only a frozen board shows the actual
//     damage — fleet-wide churn, and a silent drop by every older binary.
//   - A REMOVED or renamed field: the on-disk key becomes unknown, so the
//     passthrough parks it and re-emits it AFTER the known keys. The data survives,
//     but the key ORDER changes — invisible to any in-memory test.
//   - The byte recipe drifting through the STORE: 2-space indent, no HTML escaping,
//     the trailing newline, and where extras are spliced — asserted here on files,
//     not on a Go value.
//   - `meta.json`'s bytes, which no other committed golden covers at all.
//   - Save writing a shard it did not need to (git churn): the mtimes must not move.
//
// Regenerating is deliberate and visible: `go test ./internal/store/fsstore
// -run TestFrozenBoard -update-board` rewrites the fixture, and git then shows a
// rewritten board in the diff. If you are doing that because the shard's shape
// changed, `core.SchemaVersion` must go up in the same change (see CLAUDE.md's
// flag-day rule) — preserving a field an old binary does not know is not the same
// as it HONOURING one. A change that CONVERTS a shard (a key renamed or dropped)
// does not regenerate the board here: a Load → Save of the old bytes only parks
// the retired key at the end of the shard. internal/app's
// TestUpgradeTurnsTheV13BoardIntoTheFrozenBoard writes it instead, from the
// upgrade of the previous layout's board — its doc comment has the recipe.
var updateBoard = flag.Bool("update-board", false, "rewrite testdata/frozen-board from this binary's output (only alongside a deliberate schema bump)")

const frozenBoardDir = "testdata/frozen-board"

func TestFrozenBoardRoundTripsByteIdentical(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".furrow")
	copyTree(t, frozenBoardDir, root)
	// Every file's mtime is stamped into the past first: a rewrite then moves
	// it by decades instead of by the few milliseconds a copy-then-save might
	// share within one filesystem timestamp tick.
	stampPast(t, root)
	before := snapshotTree(t, root)

	s := New(root, lanes, "t-", "e-", 5)

	// Every machine-written file kind, each through its own writer — a Save alone
	// would only ever rewrite tasks/.
	idx, err := s.Load()
	if err != nil {
		t.Fatalf("Load the frozen board: %v", err)
	}
	if err := s.Save(idx); err != nil {
		t.Fatalf("Save the frozen board: %v (a board at the binary's own layout must be writable)", err)
	}
	// The epic shard's own writer. Without this pass an epic shard's bytes
	// would be frozen only by the golden the code under test wrote itself, which is
	// exactly the coverage this fixture exists to NOT rely on.
	epics, err := s.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	for i := range epics {
		if err := s.SaveEpic(&epics[i]); err != nil {
			t.Fatal(err)
		}
	}
	// The idempotent raise: a board already at this layout must come out unchanged,
	// extras and all (this is the path `furrow upgrade` runs).
	if err := s.SetBoardVersion(core.SchemaVersion); err != nil {
		t.Fatal(err)
	}

	after := snapshotTree(t, root)

	if *updateBoard {
		copyTree(t, root, frozenBoardDir)
		t.Log("frozen board rewritten — review the git diff, and make sure core.SchemaVersion went up if the shard's shape did")
		return
	}

	// The file SET first: a Save that invents or deletes a file is as much a
	// regression as one that garbles a byte.
	if !sameKeys(before, after) {
		t.Fatalf("Load→Save changed the board's file set:\n before %v\n after  %v", keysOf(before), keysOf(after))
	}
	for _, name := range keysOf(before) {
		b, a := before[name], after[name]
		if !bytes.Equal(b.data, a.data) {
			t.Errorf("%s is not byte-identical after Load→Save:\n%s\n"+
				"Every board in the fleet would be rewritten this way on its next ordinary write. If you changed a "+
				"persisted field, `core.SchemaVersion` must go up in the SAME change — an old binary PRESERVES a key it "+
				"does not know, but it does not HONOUR it (CLAUDE.md, the flag-day rule). Once the bump is in, "+
				"regenerate this fixture with -update-board.", name, firstDiff(b.data, a.data))
			continue
		}
		// A no-op Save must not touch a single file: writeIfChanged is what keeps a
		// routine `furrow sync` from churning every shard in git.
		if !b.mtime.Equal(a.mtime) {
			t.Errorf("%s was rewritten with identical bytes (mtime moved %v → %v) — a no-op save must write nothing, or every sync churns the whole board",
				name, b.mtime, a.mtime)
		}
	}
}

// firstDiff renders the first line where the frozen bytes and the rewritten bytes
// part company, with a little context — the whole file would bury the one line
// that matters.
func firstDiff(frozen, rewritten []byte) string {
	fl := strings.Split(string(frozen), "\n")
	rl := strings.Split(string(rewritten), "\n")
	for i := 0; i < len(fl) || i < len(rl); i++ {
		f, r := lineAt(fl, i), lineAt(rl, i)
		if f == r {
			continue
		}
		var b strings.Builder
		for j := max(0, i-2); j < i; j++ {
			fmt.Fprintf(&b, "  %s\n", lineAt(fl, j))
		}
		fmt.Fprintf(&b, "- %s   (line %d, frozen)\n", f, i+1)
		fmt.Fprintf(&b, "+ %s   (line %d, this binary)\n", r, i+1)
		return b.String()
	}
	return "(files differ only in trailing bytes)"
}

func lineAt(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return "(end of file)"
}

// The half the round-trip cannot see on its own: the unknown keys must actually
// have been PARKED (not merely coincidentally re-emitted), and they must be
// reported, because a carried-but-ignored field is a semantic trap, not a feature.
func TestFrozenBoardParksUnknownKeys(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".furrow")
	copyTree(t, frozenBoardDir, root)
	s := New(root, lanes, "t-", "e-", 5)

	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	task, i := idx.Find("t-frzn1")
	if i < 0 {
		t.Fatal("the frozen board must still carry t-frzn1")
	}
	if got := task.ExtraKeys(); !slices.Equal(got, []string{"blocked", "blocked_by"}) {
		t.Errorf("t-frzn1's unknown keys must be parked for lint to report: got %v", got)
	}
	if plain, j := idx.Find("t-frzn2"); j < 0 || len(plain.ExtraKeys()) != 0 {
		t.Errorf("t-frzn2 has no unknown keys and must park none: got %v", plain.ExtraKeys())
	}
	// The epic shard parks its unknown key too — the newest persisted kind is the
	// easiest one to forget to wire into the passthrough.
	epics, err := s.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	if len(epics) != 5 {
		t.Fatalf("the frozen board must carry five epics (one per recommended role, the first with an unknown key and the second with the v11 anchor), got %d", len(epics))
	}
	var frzn1, frzn2 *core.Epic
	for i := range epics {
		switch epics[i].ID {
		case "e-frzn1":
			frzn1 = &epics[i]
		case "e-frzn2":
			frzn2 = &epics[i]
		}
	}
	if frzn1 == nil || frzn2 == nil {
		t.Fatalf("the frozen board must carry e-frzn1 and e-frzn2, got %+v", epics)
	}
	if got := frzn1.ExtraKeys(); !slices.Equal(got, []string{"budget"}) {
		t.Errorf("e-frzn1's unknown key must be parked: got %v", got)
	}
	// The v10/v11 fields are HONOURED, not parked: a hand-written shard
	// carrying them reads back as the fields, so a renamed key would show as
	// a parked unknown here and as a byte change in the round-trip above.
	if frzn2.Anchor != "2026-08-10" || len(frzn2.ExtraKeys()) != 0 {
		t.Errorf("e-frzn2's anchor must read as the field: anchor=%q extras=%v", frzn2.Anchor, frzn2.ExtraKeys())
	}
	if series, j := idx.Find("t-frzn4"); j < 0 || series.Repeat != "FREQ=WEEKLY;BYDAY=MO" || series.RepeatAnchor == nil || series.Follows != "e-frzn2" || len(series.ExtraKeys()) != 0 {
		t.Errorf("t-frzn4's repeat, repeat_anchor and anchor must read as fields: %+v", series)
	}
	// The field v13 added and v14 kept.
	delegated, j := idx.Find("t-frzn5")
	if j < 0 || delegated.AssigneeRepo != "akira-toriyama/furrow" || !delegated.Delegated() || len(delegated.ExtraKeys()) != 0 {
		t.Fatalf("t-frzn5's assignee_repo must read as the field: %+v", delegated)
	}
	// The two v14 added to a task: a start, and a meta with a value of every
	// type, whose numbers keep their spelling.
	if dated, j := idx.Find("t-frzn7"); j < 0 || dated.Start == nil || !dated.Start.Equal(time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)) || len(dated.ExtraKeys()) != 0 {
		t.Errorf("t-frzn7's start must read as the field: %+v", dated)
	} else if len(dated.Meta) != 6 || string(dated.Meta["estimate"]) != "1.10" || string(dated.Meta["id"]) != "1234567890123456789" {
		t.Errorf("t-frzn7's meta must read as the field, as written: %v", dated.Meta)
	}
	meta, err := s.LoadMeta()
	if err != nil {
		t.Fatal(err)
	}
	if got := meta.ExtraKeys(); !slices.Equal(got, []string{"written_by"}) {
		t.Errorf("meta.json's unknown key must be parked too: got %v", got)
	}
}

// stampPast sets every file under root to one mtime far in the past, so an
// unchanged-bytes rewrite is unmistakable in the snapshot comparison.
func stampPast(t *testing.T, root string) {
	t.Helper()
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return os.Chtimes(p, past, past)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type snapshot struct {
	data  []byte
	mtime time.Time
}

// snapshotTree reads every file under root, keyed by its slash-form relative path.
func snapshotTree(t *testing.T, root string) map[string]snapshot {
	t.Helper()
	out := map[string]snapshot{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = snapshot{data: data, mtime: info.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// copyTree copies src over dst (creating it), file by file. The fixture must stay
// read-only, so every test works on a copy.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func keysOf(m map[string]snapshot) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sameKeys(a, b map[string]snapshot) bool { return slices.Equal(keysOf(a), keysOf(b)) }
