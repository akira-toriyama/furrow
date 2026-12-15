package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// An epic shard as a pre-v7 furrow wrote it — no `deps`, `standing` or
// `pinned`, the three keys `furrow schema epic` has since made required (the
// central board's e-0007, verbatim but for the title). Fixed bytes: the code
// under test did not write them.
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
  "closed": "2026-07-16T08:36:29Z",
  "body": "bodies/e-0007.md"
}
`

// A repos/ shard as a v12 furrow wrote it: the per-repo review record, a
// shard kind v13 does not have.
const v12RepoShard = "{\n  \"repo\": \"o/old\",\n  \"last_reviewed\": \"2026-06-20T01:02:03Z\",\n  \"last_agent_reviewed\": null\n}\n"

// plantReviewed gives a task or epic shard the two keys a v12 furrow kept in
// it and v13 does not have: `reviewed`, with the given value, and `body`, the
// path bodies/<id>.md.
func plantReviewed(t *testing.T, path, value string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSuffix(filepath.Base(path), ".json")
	s, ok := strings.CutSuffix(string(b), "\n}\n")
	if !ok {
		t.Fatalf("%s does not end as a shard does:\n%s", path, b)
	}
	s += ",\n  \"reviewed\": " + value + ",\n  \"body\": \"bodies/" + id + ".md\"\n}\n"
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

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
// rewrites, and a shard already in today's shape is left alone. And it drops
// the review record v13 has no place for — every `reviewed` key, and the
// repos/ shards, one that no longer parses included — counting, in the
// preview and in the result alike, what held a stamp.
func TestUpgradeRewritesOldEpicShardsAndDropsTheReviewRecord(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	fresh := addEpic(t, "an epic written today")
	stampedBox := addEpic(t, "an epic stamped once")
	stamped := addTask(t, "reviewed once")
	never := addTask(t, "never reviewed")
	done := addTask(t, "to be archived", "--lane", "done")
	if out, code := run(t, "archive", done, "--yes"); code != 0 {
		t.Fatalf("archive: exit %d:\n%s", code, out)
	}
	plantReviewed(t, filepath.Join(root, "tasks", stamped+".json"), `"2026-07-16T03:04:05Z"`)
	plantReviewed(t, filepath.Join(root, "tasks", never+".json"), `null`)
	plantReviewed(t, filepath.Join(root, "archive", "tasks", done+".json"), `"2026-07-17T03:04:05Z"`)
	stampedEpic := filepath.Join(root, "epics", stampedBox+".json")
	plantReviewed(t, stampedEpic, `"2026-07-18T03:04:05Z"`)

	hotEpic := filepath.Join(root, "epics", "e-0007.json")
	arcEpic := filepath.Join(root, "archive", "epics", "e-0007.json")
	repo := filepath.Join(root, "repos", "o__old.json")
	tornRepo := filepath.Join(root, "repos", "o__torn.json")
	freshEpic := filepath.Join(root, "epics", fresh+".json")
	for path, content := range map[string]string{hotEpic: preV7EpicShard, arcEpic: preV7EpicShard, repo: v12RepoShard, tornRepo: "{"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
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
		Applied bool `json:"applied"`
		Stores  []struct {
			Path           string `json:"path"`
			EpicsRewritten *int   `json:"epics_rewritten"`
			Dropped        *struct {
				Reviewed *int `json:"reviewed"`
				Repos    *int `json:"repo_shards"`
			} `json:"dropped"`
		} `json:"stores"`
	}
	wantCounts := func(label string, rep report) {
		t.Helper()
		if len(rep.Stores) != 2 {
			t.Fatalf("%s: want the hot store and archive/, got %+v", label, rep.Stores)
		}
		// The hot store: one old epic and the stamped epic, a task's stamp and
		// that epic's (the null is no stamp), two repos/ files. archive/: one
		// old epic, one task stamp, no repos/.
		for i, want := range [][3]int{{2, 2, 2}, {1, 1, 0}} {
			s := rep.Stores[i]
			if s.EpicsRewritten == nil || s.Dropped == nil || s.Dropped.Reviewed == nil || s.Dropped.Repos == nil {
				t.Fatalf("%s: %s lacks epics_rewritten or dropped.{reviewed,repo_shards}", label, s.Path)
			}
			if got := [3]int{*s.EpicsRewritten, *s.Dropped.Reviewed, *s.Dropped.Repos}; got != want {
				t.Errorf("%s: %s {epics rewritten, reviewed dropped, repos dropped} = %v; want %v", label, s.Path, got, want)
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
	wantCounts("preview", preview)
	if b, _ := os.ReadFile(hotEpic); string(b) != preV7EpicShard {
		t.Errorf("the preview rewrote the epic shard:\n%s", b)
	}
	if b, _ := os.ReadFile(repo); string(b) != v12RepoShard {
		t.Errorf("the preview touched the repos/ shard:\n%s", b)
	}
	// The human preview says what will not come along, before --yes.
	human := mustRun(t, "upgrade")
	if want := "dropped: the review record — 2 `reviewed` stamp(s), 2 repos/ shard(s)"; !strings.Contains(human, want) {
		t.Errorf("the preview lacks %q:\n%s", want, human)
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
	wantCounts("apply", applied)

	for _, path := range []string{hotEpic, arcEpic, freshEpic} {
		if m := missingKeys(t, path, epicRequired); len(m) != 0 {
			t.Errorf("%s still lacks required %v after the upgrade", path, m)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "repos")); !os.IsNotExist(err) {
		t.Errorf("repos/ is still there after the upgrade (stat: %v)", err)
	}
	for _, path := range []string{
		filepath.Join(root, "tasks", stamped+".json"), filepath.Join(root, "tasks", never+".json"),
		filepath.Join(root, "archive", "tasks", done+".json"), stampedEpic,
	} {
		if b, _ := os.ReadFile(path); strings.Contains(string(b), `"reviewed":`) || strings.Contains(string(b), `"body":`) {
			t.Errorf("%s still carries `reviewed` or `body` after the upgrade:\n%s", path, b)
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
