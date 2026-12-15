package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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

// A v12-shaped shard on a board that declares v13, through the commands a
// session meets it with. `upgrade` used to print "already schema v13 —
// nothing to do", `lint` exited 0 and sent the reader to `tidy
// --unknown-keys`, and that deleted the task's lane. Now the preview lists
// the store in the report's one shape (no key added: the store's from_schema
// equals its to_schema), says this is no flag day, and --yes converts the
// shard; until then lint fails with shard-outdated and tidy refuses the sweep,
// each naming `furrow upgrade --yes`.
func TestUpgradeFinishesAShardLeftInTheOlderShape(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	addTask(t, "made after the upgrade")
	late := addTask(t, "made on a clone before it pulled the upgrade", "--lane", "ready")
	shard := filepath.Join(root, "tasks", late+".json")
	b, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}
	v12 := strings.Replace(string(b), `"lane": "ready"`, `"status": "ready"`, 1)
	if v12 == string(b) {
		t.Fatalf("the shard has no lane to respell:\n%s", b)
	}
	if err := os.WriteFile(shard, []byte(v12), 0o644); err != nil {
		t.Fatal(err)
	}
	plantReviewed(t, shard, `"2026-07-16T03:04:05Z"`)
	planted, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}

	keys := func(m map[string]any) string {
		ks := make([]string, 0, len(m))
		for k := range m {
			ks = append(ks, k)
		}
		slices.Sort(ks)
		return strings.Join(ks, ",")
	}
	report := func(label string, args ...string) map[string]any {
		t.Helper()
		var rep map[string]any
		if err := json.Unmarshal([]byte(mustRun(t, args...)), &rep); err != nil {
			t.Fatal(err)
		}
		if got := keys(rep); got != "applied,from_schema,pending,stores,to_schema" {
			t.Errorf("%s: report keys = %s", label, got)
		}
		return rep
	}
	preview := report("preview", "--json", "upgrade")
	stores, _ := preview["stores"].([]any)
	if preview["pending"] != true || preview["applied"] != false || len(stores) != 1 {
		t.Fatalf("preview = %v, want the one store pending", preview)
	}
	store, _ := stores[0].(map[string]any)
	dropped, _ := store["dropped"].(map[string]any)
	if keys(store) != "dropped,epics_rewritten,from_schema,path,tasks_rewritten,to_schema" || keys(dropped) != "repo_shards,reviewed" {
		t.Errorf("store keys = %s, dropped keys = %s", keys(store), keys(dropped))
	}
	at := float64(core.SchemaVersion)
	if store["from_schema"] != at || store["to_schema"] != at || store["tasks_rewritten"] != float64(1) || dropped["reviewed"] != float64(1) {
		t.Errorf("store = %v, want v%d -> v%d, one task, one stamp", store, core.SchemaVersion, core.SchemaVersion)
	}
	if b, _ := os.ReadFile(shard); string(b) != string(planted) {
		t.Errorf("the preview rewrote the shard:\n%s", b)
	}

	human := mustRun(t, "upgrade")
	for _, want := range []string{"schema: v13 already, with shards left in the older shape (1 task shard(s) re-serialized)",
		"a task's `status` becomes `lane`", "this is no flag day", "`furrow lint --code shard-outdated`", "re-run with --yes"} {
		if !strings.Contains(human, want) {
			t.Errorf("the preview lacks %q:\n%s", want, human)
		}
	}
	if strings.Contains(human, "FLAG DAY") || strings.Contains(human, "nothing to do") {
		t.Errorf("the board declares the layout already: no flag-day checklist, and not a no-op:\n%s", human)
	}

	fe, out := runErr(t, "lint")
	if fe == nil || fe.Kind != core.KindLintErrors || !strings.Contains(out, "shard-outdated") || !strings.Contains(out, "`furrow upgrade --yes`") {
		t.Errorf("lint = %+v, want lint-errors naming shard-outdated and `furrow upgrade --yes`:\n%s", fe, out)
	}
	if strings.Contains(out, "furrow tidy --unknown-keys") {
		t.Errorf("lint still sends the v12 keys to the prune:\n%s", out)
	}
	for _, args := range [][]string{{"tidy"}, {"tidy", "--unknown-keys", "--yes"}} {
		if fe, _ := runErr(t, args...); fe == nil || fe.Kind != core.KindSchemaUpgradeRequired || !strings.Contains(fe.Msg, "`furrow upgrade --yes`") {
			t.Errorf("%v = %+v, want schema-upgrade-required naming `furrow upgrade --yes`", args, fe)
		}
	}
	if b, _ := os.ReadFile(shard); string(b) != string(planted) {
		t.Errorf("a refused tidy rewrote the shard:\n%s", b)
	}

	applied := report("apply", "--json", "upgrade", "--yes")
	if applied["pending"] != false || applied["applied"] != true {
		t.Errorf("apply = %v", applied)
	}
	if b, _ := os.ReadFile(shard); !strings.Contains(string(b), `"lane": "ready"`) || strings.Contains(string(b), `"status"`) || strings.Contains(string(b), `"reviewed"`) {
		t.Errorf("the shard after --yes:\n%s", b)
	}
	if out := mustRun(t, "ls", "--lane", "ready"); !strings.Contains(out, late) {
		t.Errorf("the task is not in its lane after the upgrade:\n%s", out)
	}
	if out, code := run(t, "lint", "--code", "shard-outdated"); code != 0 {
		t.Errorf("lint after the upgrade: exit %d:\n%s", code, out)
	}
	if out := mustRun(t, "upgrade", "--yes"); !strings.Contains(out, "nothing to do") {
		t.Errorf("a second --yes must be the no-op:\n%s", out)
	}
	again := report("no-op", "--json", "upgrade")
	if s, _ := again["stores"].([]any); again["pending"] != false || again["applied"] != false || len(s) != 0 {
		t.Errorf("no-op = %v", again)
	}
}

// What the conversion does to a shard, and what a clone holding unpushed work
// has to do after the flag day, were in neither the help nor the preview: the
// two renames that rewrite every task went unnamed, and the help's advice
// (sync, the upgrade arrives) was the order that published v12 shards.
func TestUpgradeSaysWhatTheConversionChanges(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	addTask(t, "a task")
	behind := []byte("{\n  \"schema_version\": " + strconv.Itoa(core.UpgradeFloor) + "\n}\n")
	if err := os.WriteFile(filepath.Join(root, "meta.json"), behind, 0o644); err != nil {
		t.Fatal(err)
	}
	preview := mustRun(t, "upgrade")
	for _, want := range []string{"a task's `status` becomes `lane` and its `anchor` becomes `follows`",
		"`reviewed` and the shard's `body` path go; the repos/ shards are removed",
		"FLAG DAY", "on every other clone that holds unpushed board work", "`furrow upgrade --yes` before its next `furrow sync`"} {
		if !strings.Contains(preview, want) {
			t.Errorf("the preview lacks %q:\n%s", want, preview)
		}
	}
	help := mustRun(t, "upgrade", "--help")
	for _, want := range []string{"a task's `status`\nbecomes `lane` and its `anchor` becomes `follows`",
		"a clone that still holds unpushed board\nwork runs `furrow upgrade --yes` itself before its next `furrow sync`",
		"still checked for shards left\nin the older shape", "an upgrade killed part-way\n(run `furrow upgrade --yes` again to finish it)",
		"shard-outdated", "preview and --yes alike (worktree-copy, exit 2)"} {
		if !strings.Contains(help, want) {
			t.Errorf("upgrade --help lacks %q:\n%s", want, help)
		}
	}
}
