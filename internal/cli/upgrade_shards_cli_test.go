package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic shard with the keys a pre-v7 furrow wrote: no `standing`, and no
// `deps`, which `furrow schema epic` has since made required (the central
// board's e-0007, but for the title and the `body` path v13 dropped).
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
		// than this. The old epic has no `pinned`, declares a repo its store's task
		// does not name, and closed with no done task, so it lands in the other
		// closed lane.
		for i, path := range []string{root, filepath.Join(root, "archive")} {
			want := map[string]any{
				"path": path, "from_schema": float64(core.UpgradeFloor), "to_schema": float64(core.SchemaVersion),
				"tasks_rewritten": 1.0, "epics_rewritten": 1.0, "dropped": map[string]any{"pinned": 0.0, "claims": 0.0, "repos_declared": 1.0, "repos_lost": []any{
					map[string]any{"id": "e-0007", "title": "an old epic", "lane": "dropped", "repos": []any{"akira-toriyama/vista"}}}},
				"epics_by_lane": []any{map[string]any{"lane": "dropped", "count": 1.0}},
			}
			if !reflect.DeepEqual(rep.Stores[i], want) {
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
	for _, want := range []string{"in a shard: an epic's `pinned` goes", "FLAG DAY", "on every other clone that holds unpushed board work", "`furrow upgrade --yes` before its next `furrow sync`"} {
		if !strings.Contains(preview, want) {
			t.Errorf("the preview lacks %q:\n%s", want, preview)
		}
	}
	help := mustRun(t, "upgrade", "--help")
	for _, want := range []string{"What the v13 -> v14 conversion changes in a shard: an epic's `pinned`\ngoes.", "`dropped`: {pinned}",
		"A task's `claim` goes", "`dropped`: {claims}",
		"{repos_declared, repos_lost: [{id, title, lane, repos}]}", "`active_over_limit`: [{repo, limit, epics}]",
		"An epic's `active` and `standing` go too, and the epic gets a `lane`", "`epics_by_lane`: [{lane, count}]",
		"It starts from schema v13, the layout every furrow v11 release writes",
		"`furrow lint` still calls shard-outdated: this furrow converts only v13\nshards",
		"a clone that still holds unpushed board\nwork runs `furrow upgrade --yes` itself before its next `furrow sync`",
		"still checked for shards left\nin the older shape", "An upgrade stopped part-way has not\nraised the version yet (it is written last)",
		"shard-outdated", "preview and --yes alike (worktree-copy, exit 2)"} {
		if !strings.Contains(help, want) {
			t.Errorf("upgrade --help lacks %q:\n%s", want, help)
		}
	}
}

// plantV13 rewrites the shard of an open epic in no role but the default as a
// v13 furrow wrote it, the way git brings one in: by its bytes. `lane` goes, and
// `active`, `standing`, `pinned` and a `repos` of o/gone and o/r are back. It
// returns the bytes.
func plantV13(t *testing.T, path string, standing, pinned bool) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	shard := strings.Replace(string(b), "\"lane\": \"someday\"\n",
		"\"standing\": "+strconv.FormatBool(standing)+",\n  \"pinned\": "+strconv.FormatBool(pinned)+"\n", 1)
	shard = strings.Replace(shard, "\"goal\": \"\",\n", "\"goal\": \"\",\n  \"active\": false,\n  \"repos\": [\"o/gone\", \"o/r\"],\n", 1)
	if strings.Contains(shard, "\"lane\"") || !strings.Contains(shard, "\"active\"") {
		t.Fatalf("the shard is not the one this helper rewrites:\n%s", b)
	}
	if err := os.WriteFile(path, []byte(shard), 0o644); err != nil {
		t.Fatal(err)
	}
	return shard
}

// plantV13Claim puts the `claim` a v13 furrow wrote into a task shard, the way
// git brings one in: by its bytes. It returns the shard before and after.
func plantV13Claim(t *testing.T, path string) (before, after string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before = string(b)
	after = strings.TrimSuffix(before, "\n}\n") + ",\n  \"claim\": {\n    \"by\": \"thread-7\",\n    \"until\": \"2026-12-16T09:00:00Z\"\n  }\n}\n"
	if err := os.WriteFile(path, []byte(after), 0o644); err != nil {
		t.Fatal(err)
	}
	return before, after
}

// The whole round of a v13-shaped shard on a board that declares v14, from the
// CLI: no read follows its flags, `lint` and `tidy` send the operator to the
// upgrade, the preview writes nothing and says what goes and where the epic
// lands, and --yes finishes the shard.
func TestUpgradeFinishesAShardLeftInTheOlderShape(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	addTask(t, "made after the upgrade")
	late := addEpic(t, "pinned on a clone before it pulled the upgrade")
	work := addTask(t, "its work", "--lane", "ready", "-e", late, "-r", "o/r")
	shard := filepath.Join(root, "epics", late+".json")
	planted := plantV13(t, shard, true, true)
	taskShard := filepath.Join(root, "tasks", work+".json")
	unclaimed, claimed := plantV13Claim(t, taskShard)

	if out := mustRun(t, "next"); strings.Contains(out, work) {
		t.Errorf("next follows a parked `pinned`:\n%s", out)
	}
	brief := keysOf(t, mustRun(t, "--json", "brief"))
	for _, gone := range []string{"pinned_epics", "pinned_quiet"} {
		if v, there := brief[gone]; there {
			t.Errorf("brief --json carries %s = %s", gone, v)
		}
	}
	if string(brief["active_epics"]) != "[]" || string(brief["next_total"]) != "0" {
		t.Errorf("brief: active_epics = %s, next_total = %s; want neither the epic nor its task", brief["active_epics"], brief["next_total"])
	}
	for _, args := range [][]string{{"--json", "epic", "show", late}, {"--json", "epic", "ls"}, {"epic", "show", late}, {"epic", "ls"}} {
		if out := strings.ReplaceAll(mustRun(t, args...), "pinned on a clone", ""); strings.Contains(out, "pinned") || strings.Contains(out, "standing") {
			t.Errorf("%v still shows a v13 declaration:\n%s", args, out)
		}
	}

	for _, args := range [][]string{{"show", work}, {"--json", "show", work}, {"ls"}, {"--json", "ls"}} {
		if out := mustRun(t, args...); strings.Contains(out, "claim") || strings.Contains(out, "thread-7") {
			t.Errorf("%v shows a claim, which this furrow has no reading of:\n%s", args, out)
		}
	}

	keys := func(v any) string {
		m, _ := v.(map[string]any)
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
		if got := keys(rep); got != "active_over_limit,applied,dry_run,from_schema,pending,stores,to_schema,undefined_meta" {
			t.Errorf("%s: report keys = %s", label, got)
		}
		return rep
	}
	preview := report("preview", "--json", "upgrade")
	stores, _ := preview["stores"].([]any)
	if preview["pending"] != true || preview["applied"] != false || len(stores) != 1 {
		t.Fatalf("preview = %v, want the one store pending", preview)
	}
	at := float64(core.SchemaVersion)
	want := map[string]any{"path": root, "from_schema": at, "to_schema": at,
		"tasks_rewritten": 1.0, "epics_rewritten": 1.0, "dropped": map[string]any{"pinned": 1.0, "claims": 1.0, "repos_declared": 2.0, "repos_lost": []any{
			map[string]any{"id": late, "title": "pinned on a clone before it pulled the upgrade", "lane": "standing", "repos": []any{"o/gone"}}}},
		"epics_by_lane": []any{map[string]any{"lane": "standing", "count": 1.0}}}
	if !reflect.DeepEqual(stores[0], want) {
		t.Errorf("store = %v, want %v", stores[0], want)
	}
	if b, _ := os.ReadFile(shard); string(b) != planted {
		t.Errorf("the preview rewrote the shard:\n%s", b)
	}
	if b, _ := os.ReadFile(taskShard); string(b) != claimed {
		t.Errorf("the preview rewrote the task's shard:\n%s", b)
	}

	human := mustRun(t, "upgrade")
	for _, want := range []string{"schema: v14 already, with shards left in the older shape", "1 epic shard(s) rewritten in today's shape",
		"dropped: `pinned` — 1 epic(s) held true", "dropped: `claim` — 1 task(s) held one", "A task's `claim` goes",
		"  dropped: `repos` — 2 declared, 1 named by a task of its epic, 1 lost on 1 epic(s):\n    " + late + "  [standing]  pinned on a clone before it pulled the upgrade — o/gone\n",
		"An epic's `repos` goes, and its repos are those of its tasks", "epic lanes: standing 1\n", "in a shard: an epic's `pinned` goes",
		"An epic's `active` and `standing` go, and it gets a `lane`",
		"this is no flag day", "`furrow lint --code shard-outdated`", "re-run with --yes"} {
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
		t.Errorf("lint sends the v13 key to the prune:\n%s", out)
	}
	for _, args := range [][]string{{"tidy"}, {"tidy", "--unknown-keys", "--yes"}} {
		if fe, _ := runErr(t, args...); fe == nil || fe.Kind != core.KindSchemaUpgradeRequired || !strings.Contains(fe.Msg, "`furrow upgrade --yes`") {
			t.Errorf("%v = %+v, want schema-upgrade-required naming `furrow upgrade --yes`", args, fe)
		}
	}
	if b, _ := os.ReadFile(shard); string(b) != planted {
		t.Errorf("a refused tidy rewrote the shard:\n%s", b)
	}

	if applied := report("apply", "--json", "upgrade", "--yes"); applied["pending"] != false || applied["applied"] != true {
		t.Errorf("apply = %v", applied)
	}
	if b, _ := os.ReadFile(shard); strings.Contains(string(b), `"pinned"`) || strings.Contains(string(b), `"active"`) || strings.Contains(string(b), `"repos"`) ||
		strings.Contains(string(b), `"standing":`) || !strings.Contains(string(b), `"lane": "standing"`) {
		t.Errorf("the shard after --yes:\n%s", b)
	}
	if b, _ := os.ReadFile(taskShard); string(b) != unclaimed {
		t.Errorf("the task's shard after --yes is not the one it was before the claim:\n got %s\nwant %s", b, unclaimed)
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

// The declaration has no spelling left to write it: `epic set --pinned` is an
// unknown flag (exit 2), with a value or without, and writes nothing.
func TestEpicSetHasNoPinnedFlag(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic")
	shard := filepath.Join(os.Getenv(app.EnvDir), "epics", epic+".json")
	before, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--pinned"}, {"--pinned=false"}, {"--title", "x", "--pinned"}} {
		fe, _ := runErr(t, append([]string{"epic", "set", epic}, args...)...)
		if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "unknown flag: --pinned") {
			t.Errorf("epic set %v = %+v, want exit 2 for the unknown flag --pinned", args, fe)
		}
	}
	if after, _ := os.ReadFile(shard); string(after) != string(before) {
		t.Errorf("a refused flag wrote the shard:\n%s", after)
	}
}

// The preview names, under each meta key config.toml does not define, the
// commands that define it and that remove it from the epics holding it, the
// key one shell word: it said `meta.<key>` and `--rm-meta <key>`, and a key
// with a space or a quote, put there by hand, came out of the reader's
// replacement split by the shell (t-2jx4).
func TestUpgradePreviewNamesTheCommandsForAnUndefinedMetaKey(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	const key = "it's my key"
	epics := []string{addEpic(t, "first"), addEpic(t, "second")}
	mustRun(t, "config", "set", "meta."+key+".type", "string")
	for _, e := range epics {
		mustRun(t, "epic", "set", e, "--meta", key+"=w")
	}
	config := filepath.Join(root, "config.toml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	table := "[meta.\"it's my key\"]\ntype = \"string\"\n"
	if !strings.Contains(string(b), table) {
		t.Fatalf("config.toml lacks %q:\n%s", table, b)
	}
	if err := os.WriteFile(config, []byte(strings.Replace(string(b), table, "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	behind := "{\n  \"schema_version\": " + strconv.Itoa(core.SchemaVersion-1) + "\n}\n"
	if err := os.WriteFile(filepath.Join(root, "meta.json"), []byte(behind), 0o644); err != nil {
		t.Fatal(err)
	}

	preview := mustRun(t, "upgrade")
	quoted := `'it'\''s my key'`
	slices.Sort(epics) // the preview lists them by id
	for _, want := range []string{
		"    define it: furrow config set 'meta.it'\\''s my key.type' string\n",
		"    or remove it: for e in " + strings.Join(epics, " ") + `; do furrow epic set "$e" --rm-meta ` + quoted + "; done\n",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("the preview lacks %q:\n%s", want, preview)
		}
	}
	mustRun(t, "upgrade", "--yes")
	remove := strings.TrimSpace(strings.SplitAfter(preview, "or remove it: ")[1])
	runInAShell(t, strings.SplitN(remove, "\n", 2)[0])
	if ps, _ := lintProblems(t, "--code", "unknown-meta-key"); len(ps) != 0 {
		t.Errorf("the key removed as the preview says, unknown-meta-key stays: %+v", ps)
	}
}
