package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// All THREE machine-written file kinds park unknown top-level keys now — and all
// three had to flip their published schema to additionalProperties:true to stay
// honest about that. That flip removed the ONLY thing that ever rejected a typo in
// an epic shard or in meta.json. So lint has to cover all three, or the
// data-preservation fix ships a detection regression: nothing ever deletes an
// extra, so a key no tool reports is a key wrong forever.
func TestLintWarnsUnknownKeysInEveryShardKind(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.Add("a task", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	box, err := a.EpicAdd("an epic", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got := problemsWithCode(mustLint(t, a), "unknown-shard-key"); len(got) != 0 {
		t.Fatalf("a board furrow wrote itself must be clean, got %v", got)
	}

	// Plant one unknown key in each file kind, exactly as a hand-edit typo or a
	// newer furrow's unbumped field would leave it.
	plant := func(path, key, val string) {
		t.Helper()
		b, err := os.ReadFile(path) // #nosec G304 -- test-owned temp path
		if err != nil {
			t.Fatal(err)
		}
		s := strings.TrimRight(string(b), "\n")
		s = strings.TrimSuffix(s, "}") + ",\n  " + key + ": " + val + "\n}\n"
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(dir, DirName)
	plant(filepath.Join(root, core.TaskPath(task.ID)), `"lables"`, `["typo"]`)
	plant(filepath.Join(root, core.EpicPath(box.ID)), `"cadence_days"`, `14`)
	plant(filepath.Join(root, "meta.json"), `"min_reader"`, `3`)

	found := problemsWithCode(mustLint(t, a), "unknown-shard-key")
	for _, p := range found {
		if p.Severity != core.SevWarn {
			t.Errorf("unknown-shard-key must be a WARNING, not %q: a preserved key breaks nothing and must not red a CI", p.Severity)
		}
	}
	got := byID(found)
	for id, wantKey := range map[string]string{
		task.ID: "lables",       // a task shard: a hand-edit typo, blamed on the task id
		box.ID:  "cadence_days", // an epic shard: a newer furrow's unbumped field
		"meta":  "min_reader",   // meta.json, which belongs to no task
	} {
		p, ok := got[id]
		if !ok {
			t.Errorf("no unknown-shard-key warning for %q — its typo is preserved forever and reported by nothing", id)
			continue
		}
		if !strings.Contains(p.Msg, wantKey) {
			t.Errorf("the %q warning must name the offending key %q, got: %s", id, wantKey, p.Msg)
		}
	}
	if len(got) != 3 {
		t.Errorf("want exactly 3 unknown-shard-key findings (one per file kind), got %d: %v", len(got), got)
	}
}

// archive/ parks unknown keys like the hot store, and upgrade reports what it
// kept there — so lint names them too, each file under archive/ and the
// archive's meta.json blamed on `archive`. A lint blind to archive/ kept the key out of sight between flag
// days, with nothing pointing at the prune that removes it (t-c6nn).
func TestLintWarnsUnknownKeysInArchiveStore(t *testing.T) {
	a := newFSApp(t)
	taskID, epicID := archiveWithParkedKeys(t, a)

	got := byID(problemsWithCode(mustLint(t, a), "unknown-shard-key"))
	for id, want := range map[string]string{
		taskID:    "task shard archive/tasks/" + taskID + ".json carries 1 key(s) this furrow does not know (parent)",
		epicID:    "epic shard archive/epics/" + epicID + ".json carries 1 key(s) this furrow does not know (sprint)",
		"archive": "archive/meta.json carries 1 key(s) this furrow does not know (min_reader)",
	} {
		p, ok := got[id]
		if !ok {
			t.Errorf("no unknown-shard-key for %q — an archived record's parked key is reported by nothing", id)
			continue
		}
		if !strings.HasPrefix(p.Msg, want) || !strings.Contains(p.Msg, "furrow tidy --unknown-keys") {
			t.Errorf("the %q warning = %q, want it to open %q and point at `furrow tidy --unknown-keys`", id, p.Msg, want)
		}
	}
	if len(got) != 3 {
		t.Errorf("want exactly 3 unknown-shard-key findings (one per record kind in archive/), got %d: %v", len(got), got)
	}
}

// A shard in the v12 shape on a board that declares v13 was two warnings and
// exit 0 — unknown-lane, and an unknown-shard-key whose advice, `furrow tidy
// --unknown-keys`, deletes the task's lane for good. It is an ERROR of its own
// code now, in every place such a shard can sit (a task and an epic, in the
// hot store and in archive/, and a repos/ file the upgrade removes), each
// naming `furrow upgrade --yes`; unknown-shard-key keeps the keys that are
// unknown and never names a v12 one.
func TestLintReportsAV12ShapedShardAsAnError(t *testing.T) {
	a := newFSApp(t)
	archived, archivedEpic := archivedBoard(t, a)
	task, err := a.Add("made on a clone before it pulled the upgrade", AddOpts{Lane: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	epic, err := a.EpicAdd("made there too", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got := problemsWithCode(mustLint(t, a), "shard-outdated"); len(got) != 0 {
		t.Fatalf("a board this furrow wrote must be clean, got %v", got)
	}
	v12Task(t, a.Dir, "", task.ID)
	plantExtra(t, a.Dir, core.TaskPath(task.ID), "parent", "t-gone")
	asV12(t, a.Dir, core.EpicPath(epic.ID), nil, map[string]any{"body": "bodies/" + epic.ID + ".md", "reviewed": nil})
	v12Task(t, a.Dir, "archive/", archived)
	asV12(t, a.Dir, "archive/"+core.EpicPath(archivedEpic), nil, map[string]any{"body": "bodies/" + archivedEpic + ".md"})
	for _, dir := range []string{"repos", "archive/repos"} {
		if err := os.MkdirAll(filepath.Join(a.Dir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(a.Dir, dir, "acme__app.json"), []byte("{\"repo\": \"acme/app\"}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ps := mustLint(t, a)
	found := problemsWithCode(ps, "shard-outdated")
	want := map[string]string{
		task.ID:      "task shard tasks/" + task.ID + ".json is in an older layout's shape (body, reviewed, status)",
		epic.ID:      "epic shard epics/" + epic.ID + ".json is in an older layout's shape (body, reviewed)",
		archived:     "task shard archive/tasks/" + archived + ".json is in an older layout's shape (body, reviewed, status)",
		archivedEpic: "epic shard archive/epics/" + archivedEpic + ".json is in an older layout's shape (body)",
	}
	seen := map[string]int{}
	for _, p := range found {
		seen[p.ID]++
		if p.Severity != core.SevError || !strings.Contains(p.Msg, "`furrow upgrade --yes`") {
			t.Errorf("shard-outdated on %s = %s %q, want an error that names `furrow upgrade --yes`", p.ID, p.Severity, p.Msg)
		}
		if open, ok := want[p.ID]; ok && !strings.HasPrefix(p.Msg, open) {
			t.Errorf("shard-outdated on %s = %q, want it to open %q", p.ID, p.Msg, open)
		}
	}
	for id := range want {
		if seen[id] != 1 {
			t.Errorf("want one shard-outdated on %s, got %d: %v", id, seen[id], found)
		}
	}
	if seen["acme__app"] != 2 || len(found) != 6 {
		t.Errorf("want the two repos/ files named and six findings in all, got %v", found)
	}
	unknown := problemsWithCode(ps, "unknown-shard-key")
	if len(unknown) != 1 || unknown[0].ID != task.ID || !strings.Contains(unknown[0].Msg, "carries 1 key(s) this furrow does not know (parent)") {
		t.Errorf("unknown-shard-key = %v, want the one key that is unknown, on %s", unknown, task.ID)
	}
	if !core.HasErrors(ps) {
		t.Error("lint must exit non-zero on a v12-shaped shard")
	}
	if sum, err := a.LintErrorCounts(); err != nil || sum.Codes["shard-outdated"] != 6 {
		t.Errorf("the count sync prints = %+v (%v), want shard-outdated 6", sum, err)
	}

	if _, err := a.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	ps = mustLint(t, a)
	if got := problemsWithCode(ps, "shard-outdated"); len(got) != 0 {
		t.Errorf("after `furrow upgrade --yes` the finding must be gone, got %v", got)
	}
	if got := problemsWithCode(ps, "unknown-shard-key"); len(got) != 1 {
		t.Errorf("the upgrade must carry the unknown key through, got %v", got)
	}
}
