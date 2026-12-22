package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic shard with the keys a pre-v7 furrow wrote — no `deps`, `standing` or
// `pinned`, the three keys `furrow schema epic` has since made required (the
// central board's e-0007, but for the title and the `body` path v13 dropped).
// Fixed bytes: the code under test did not write them.
const preV7EpicShard = `{
  "id": "e-0007",
  "title": "an old epic",
  "goal": "",
  "active": false,
  "labels": [
    "web"
  ],
  "repos": [
    "akira-toriyama/vista"
  ],
  "meta": {},
  "created": "2026-06-25T02:57:43Z",
  "updated": "2026-07-16T08:36:29Z",
  "closed": "2026-07-16T08:36:29Z"
}
`

// requiredKeys is `furrow schema <kind>`'s top-level `required` list.
func requiredKeys(t *testing.T, kind string) []string {
	t.Helper()
	out, code := run(t, "schema", kind)
	if code != 0 {
		t.Fatalf("schema %s: exit %d:\n%s", kind, code, out)
	}
	var s struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil || len(s.Required) == 0 {
		t.Fatalf("schema %s: no required list (%v):\n%s", kind, err, out)
	}
	return s.Required
}

func missingKeys(t *testing.T, path string, required []string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var missing []string
	for _, k := range required {
		if _, ok := obj[k]; !ok {
			missing = append(missing, k)
		}
	}
	return missing
}

// `upgrade` re-serializes BOTH shard kinds, in both stores: an epic shard made
// before a key became required gains it, the preview counts what the apply
// rewrites, and a shard already in today's shape is left alone.
func TestUpgradeRewritesOldEpicShards(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	fresh := addEpic(t, "an epic written today")
	addTask(t, "a task")
	done := addTask(t, "to be archived", "--lane", "done")
	if out, code := run(t, "archive", done, "--yes"); code != 0 {
		t.Fatalf("archive: exit %d:\n%s", code, out)
	}

	hotEpic := filepath.Join(root, "epics", "e-0007.json")
	arcEpic := filepath.Join(root, "archive", "epics", "e-0007.json")
	freshEpic := filepath.Join(root, "epics", fresh+".json")
	for _, path := range []string{hotEpic, arcEpic} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(preV7EpicShard), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	freshBefore, err := os.ReadFile(freshEpic)
	if err != nil {
		t.Fatal(err)
	}

	epicRequired := requiredKeys(t, "epic")
	if len(missingKeys(t, hotEpic, epicRequired)) == 0 {
		t.Fatal("precondition: the fixture must lack a key the schema requires")
	}

	// One layout behind, in both stores: the smallest hop upgrade acts on.
	behind := []byte("{\n  \"schema_version\": " + strconv.Itoa(core.SchemaVersion-1) + "\n}\n")
	for _, meta := range []string{filepath.Join(root, "meta.json"), filepath.Join(root, "archive", "meta.json")} {
		if err := os.WriteFile(meta, behind, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	type report struct {
		Applied bool             `json:"applied"`
		Stores  []map[string]any `json:"stores"`
	}
	wantStores := func(label string, rep report) {
		t.Helper()
		if len(rep.Stores) != 2 {
			t.Fatalf("%s: want the hot store and archive/, got %+v", label, rep.Stores)
		}
		// Each holds the one old epic and one task, and a store says no more
		// than this: nothing is dropped by a v13 -> v14 upgrade.
		for i, path := range []string{root, filepath.Join(root, "archive")} {
			want := map[string]any{
				"path": path, "from_schema": float64(core.UpgradeFloor), "to_schema": float64(core.SchemaVersion),
				"tasks_rewritten": 1.0, "epics_rewritten": 1.0,
			}
			if !maps.Equal(rep.Stores[i], want) {
				t.Errorf("%s: store = %v, want %v", label, rep.Stores[i], want)
			}
		}
	}

	// The preview counts what the apply will rewrite, and writes nothing.
	var preview report
	out, code := run(t, "--json", "upgrade")
	if code != 0 {
		t.Fatalf("upgrade preview: exit %d:\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &preview); err != nil {
		t.Fatal(err)
	}
	wantStores("preview", preview)
	if b, _ := os.ReadFile(hotEpic); string(b) != preV7EpicShard {
		t.Errorf("the preview rewrote the epic shard:\n%s", b)
	}

	var applied report
	out, code = run(t, "--json", "upgrade", "--yes")
	if code != 0 {
		t.Fatalf("upgrade --yes: exit %d:\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &applied); err != nil {
		t.Fatal(err)
	}
	if !applied.Applied {
		t.Fatalf("upgrade --yes did not apply:\n%s", out)
	}
	wantStores("apply", applied)

	for _, path := range []string{hotEpic, arcEpic, freshEpic} {
		if m := missingKeys(t, path, epicRequired); len(m) != 0 {
			t.Errorf("%s still lacks required %v after the upgrade", path, m)
		}
	}
	// Nothing is left for lint to call an unknown key, in either store.
	if out, _ := run(t, "lint", "--json"); strings.Contains(out, "unknown-shard-key") {
		t.Errorf("lint reports a parked key after the upgrade:\n%s", out)
	}
	if b, _ := os.ReadFile(freshEpic); string(b) != string(freshBefore) {
		t.Errorf("a shard already in today's shape was rewritten:\n%s", b)
	}

	// What a reader gets: an array, where the old shard answered null.
	var shown struct {
		Deps json.RawMessage `json:"deps"`
	}
	out, code = run(t, "--json", "epic", "show", "e-0007", "--no-body")
	if code != 0 {
		t.Fatalf("epic show: exit %d:\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatal(err)
	}
	if string(shown.Deps) != "[]" {
		t.Errorf("epic show: deps = %s, want []", shown.Deps)
	}
}

// A shard that does not parse stops the flag day before the first write, in
// whichever store it sits, and the refusal names the file from the board root.
func TestUpgradeRefusesATornShardAndNamesIt(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{filepath.Join("epics", "e-torn.json"), "epics/e-torn.json: "},
		{filepath.Join("archive", "epics", "e-torn.json"), "archive/epics/e-torn.json: "},
	} {
		initStore(t)
		root := os.Getenv(app.EnvDir)
		done := addTask(t, "to be archived", "--lane", "done")
		mustRun(t, "archive", done, "--yes")
		torn := filepath.Join(root, tc.file)
		if err := os.MkdirAll(filepath.Dir(torn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(torn, []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
		behind := []byte("{\n  \"schema_version\": " + strconv.Itoa(core.SchemaVersion-1) + "\n}\n")
		metas := []string{filepath.Join(root, "meta.json"), filepath.Join(root, "archive", "meta.json")}
		for _, meta := range metas {
			if err := os.WriteFile(meta, behind, 0o644); err != nil {
				t.Fatal(err)
			}
		}

		fe, _ := runErr(t, "upgrade", "--yes")
		if fe == nil || fe.Kind != core.KindValidation {
			t.Fatalf("%s: err = %+v, want a validation refusal", tc.file, fe)
		}
		if !strings.HasPrefix(fe.Msg, tc.want) {
			t.Errorf("%s: message must lead with %q: %s", tc.file, tc.want, fe.Msg)
		}
		for _, meta := range metas {
			if b, _ := os.ReadFile(meta); string(b) != string(behind) {
				t.Errorf("%s: the refusal still raised %s:\n%s", tc.file, meta, b)
			}
		}
	}
}

// What a clone holding unpushed work has to do after the flag day was in
// neither the help nor the preview, and the help's advice (sync, the upgrade
// arrives) was the order that published v12 shards onto a v13 board. Nor did
// the help say what becomes of a shard older than the floor on a board that
// declares it: this furrow has no conversion for one.
func TestUpgradeSaysWhatAFlagDayTakes(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	addTask(t, "a task")
	behind := []byte("{\n  \"schema_version\": " + strconv.Itoa(core.UpgradeFloor) + "\n}\n")
	if err := os.WriteFile(filepath.Join(root, "meta.json"), behind, 0o644); err != nil {
		t.Fatal(err)
	}
	preview := mustRun(t, "upgrade")
	for _, want := range []string{"FLAG DAY", "on every other clone that holds unpushed board work", "`furrow upgrade --yes` before its next `furrow sync`"} {
		if !strings.Contains(preview, want) {
			t.Errorf("the preview lacks %q:\n%s", want, preview)
		}
	}
	help := mustRun(t, "upgrade", "--help")
	for _, want := range []string{"It starts from schema v13, the layout every furrow v11 release writes",
		"`furrow lint` still calls shard-outdated: this furrow converts only v13\nshards",
		"a clone that still holds unpushed board\nwork runs `furrow upgrade --yes` itself before its next `furrow sync`",
		"still checked for shards left\nin the older shape", "an upgrade killed part-way\n(run `furrow upgrade --yes` again to finish it)",
		"shard-outdated", "preview and --yes alike (worktree-copy, exit 2)"} {
		if !strings.Contains(help, want) {
			t.Errorf("upgrade --help lacks %q:\n%s", want, help)
		}
	}
}
