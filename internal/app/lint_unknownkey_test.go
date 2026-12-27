package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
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

// A finding about what a shard holds names the file it is in. A shard renamed
// by hand still holds its id, and the path built from the id was a file that
// was not there (t-2jx4).
func TestLintNamesTheFileOfAShardNamedForAnotherID(t *testing.T) {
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
	root := filepath.Join(dir, DirName)
	for _, f := range []struct{ from, to string }{
		{core.TaskPath(task.ID), "tasks/t-zzzzz.json"},
		{core.EpicPath(box.ID), "epics/e-zzzzz.json"},
	} {
		b, err := os.ReadFile(filepath.Join(root, f.from))
		if err != nil {
			t.Fatal(err)
		}
		b = []byte(strings.Replace(string(b), "{", "{\n  \"zzz\": 1,", 1))
		if err := os.WriteFile(filepath.Join(root, f.to), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, f.from)); err != nil {
			t.Fatal(err)
		}
	}
	got := byID(problemsWithCode(mustLint(t, a), "unknown-shard-key"))
	for id, want := range map[string]string{
		task.ID: "task shard tasks/t-zzzzz.json carries 1 key(s) this furrow does not know (zzz)",
		box.ID:  "epic shard epics/e-zzzzz.json carries 1 key(s) this furrow does not know (zzz)",
	} {
		if p, ok := got[id]; !ok || !strings.HasPrefix(p.Msg, want) {
			t.Errorf("%s: unknown-shard-key = %q, want it to open %q", id, p.Msg, want)
		}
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

// The keys a shard parks are told apart by cause. The ones the previous layout
// wrote are an ERROR of their own code that names `furrow upgrade --yes`: as
// an unknown-shard-key their advice would be `furrow tidy --unknown-keys`,
// which deletes for good what the upgrade carries over. unknown-shard-key
// keeps the keys that are unknown and never names one of those.
func TestLintTellsAnOlderLayoutsKeysFromUnknownOnes(t *testing.T) {
	const what = "epic shard archive/epics/e-0001.json"
	for _, c := range []struct {
		name      string
		keys, v13 []string
		outdated  string
		unknown   string
	}{
		{"both kinds", []string{"old_a", "old_b", "parent"}, []string{"old_a", "old_b"},
			what + " is in an older schema's shape (old_a, old_b)", what + " carries 1 key(s) this furrow does not know (parent)"},
		{"an older layout's alone", []string{"old_a"}, []string{"old_a"},
			what + " is in an older schema's shape (old_a)", ""},
		{"unknown alone", []string{"parent"}, nil,
			"", what + " carries 1 key(s) this furrow does not know (parent)"},
		{"nothing parked", nil, nil, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ps := parkedKeyProblems("e-0001", what, c.keys, c.v13)
			for code, want := range map[string]struct {
				open, fix, severity string
			}{
				"shard-outdated":    {c.outdated, "`furrow upgrade --yes`", core.SevError},
				"unknown-shard-key": {c.unknown, "`furrow tidy --unknown-keys`", core.SevWarn},
			} {
				got := problemsWithCode(ps, code)
				if want.open == "" {
					if len(got) != 0 {
						t.Errorf("%s = %v, want none", code, got)
					}
					continue
				}
				if len(got) != 1 || got[0].ID != "e-0001" || got[0].Severity != want.severity ||
					!strings.HasPrefix(got[0].Msg, want.open) || !strings.Contains(got[0].Msg, want.fix) {
					t.Errorf("%s = %+v, want one %s that opens %q and names %s", code, got, want.severity, want.open, want.fix)
				}
			}
		})
	}
}

// A v13-shaped shard on a board that declares v14 is an error in both stores,
// each blamed on its record, until the upgrade converts it. A key that is
// unknown rather than old stays unknown-shard-key's, before and after.
func TestLintReportsAV13ShapedShardAsAnError(t *testing.T) {
	a := newFSApp(t)
	archivedTask, archived := archivedBoard(t, a)
	epic := mustEpic(t, a, "made on a clone before it pulled the upgrade", EpicAddOpts{})
	task := mustAdd(t, a, "claimed on that clone", AddOpts{}).ID
	if got := problemsWithCode(mustLint(t, a), "shard-outdated"); len(got) != 0 {
		t.Fatalf("a board this furrow wrote must be clean, got %v", got)
	}
	plantV13Epic(t, a.Dir, core.EpicPath(epic), false, false, false)
	plantExtra(t, a.Dir, core.EpicPath(epic), "sprint", "s3")
	plantExtra(t, a.Dir, "archive/"+core.EpicPath(archived), "pinned", true)
	plantClaim(t, a.Dir, core.TaskPath(task))
	plantClaim(t, a.Dir, "archive/"+core.TaskPath(archivedTask))

	ps := mustLint(t, a)
	found := byID(problemsWithCode(ps, "shard-outdated"))
	if len(found) != 4 {
		t.Errorf("shard-outdated = %v, want one on each of %s, %s, %s and %s", found, epic, archived, task, archivedTask)
	}
	for id, open := range map[string]string{
		epic:         "epic shard epics/" + epic + ".json is in an older schema's shape (active, pinned, standing)",
		archived:     "epic shard archive/epics/" + archived + ".json is in an older schema's shape (pinned)",
		task:         "task shard tasks/" + task + ".json is in an older schema's shape (claim)",
		archivedTask: "task shard archive/tasks/" + archivedTask + ".json is in an older schema's shape (claim)",
	} {
		if p := found[id]; p.Severity != core.SevError || !strings.HasPrefix(p.Msg, open) || !strings.Contains(p.Msg, "`furrow upgrade --yes`") {
			t.Errorf("shard-outdated on %s = %s %q, want an error that opens %q and names `furrow upgrade --yes`", id, p.Severity, p.Msg, open)
		}
	}
	unknown := problemsWithCode(ps, "unknown-shard-key")
	if len(unknown) != 1 || unknown[0].ID != epic || !strings.Contains(unknown[0].Msg, "carries 1 key(s) this furrow does not know (sprint)") {
		t.Errorf("unknown-shard-key = %v, want the one key that is unknown, on %s", unknown, epic)
	}
	if sum, err := a.LintErrorCounts(); err != nil || sum.Codes["shard-outdated"] != 4 {
		t.Errorf("the count sync prints = %+v (%v), want shard-outdated 4", sum, err)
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
