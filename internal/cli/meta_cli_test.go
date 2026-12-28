package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The board's own items end to end: `config set` defines a key (a name in
// Japanese too), `board` lists the definitions, `add`/`set`/a batch line write
// values, `show` alone prints them as text, and every task row carries `meta`,
// {} for none, so jq selects by it.
func TestMetaFromDefinitionToJq(t *testing.T) {
	initStore(t)
	var board struct {
		MetaKeys map[string]struct{ Type, Description string } `json:"meta_keys"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "board")), &board); err != nil || board.MetaKeys == nil || len(board.MetaKeys) != 0 {
		t.Fatalf("a board with no definitions: meta_keys = %v (%v), want {}", board.MetaKeys, err)
	}
	mustRun(t, "config", "set", "meta.paths.type", "array")
	mustRun(t, "config", "set", "meta.paths.description", "where the change lands")
	mustRun(t, "config", "set", "meta.天気.type", "string")
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "board")), &board); err != nil ||
		board.MetaKeys["paths"].Type != "array" || board.MetaKeys["paths"].Description != "where the change lands" || board.MetaKeys["天気"].Type != "string" {
		t.Fatalf("meta_keys = %+v (%v)", board.MetaKeys, err)
	}
	if out := mustRun(t, "board"); !strings.Contains(out, "meta keys: paths (array), 天気 (string)\n") {
		t.Errorf("board lacks the meta keys line:\n%s", out)
	}

	rain := addTask(t, "rainy", "--meta", "天気=rain, then sun", "--meta", `paths=["docs"]`)
	plain := addTask(t, "plain")
	if out, code := runIn(t, `{"title":"batched","meta":{"paths":["cmd"]}}`+"\n", "add", "--batch", "-", "--meta", `paths=["docs"]`, "--meta", "天気=snow"); code != 0 {
		t.Fatalf("add --batch exit %d:\n%s", code, out)
	}
	if out := mustRun(t, "show", rain, "--no-body"); !strings.Contains(out, "meta:     paths = [\"docs\"]\nmeta:     天気 = rain, then sun\n") {
		t.Errorf("show lacks the meta lines:\n%s", out)
	}
	if out := mustRun(t, "ls"); strings.Contains(out, "rain, then sun") {
		t.Errorf("ls prints meta; only show does:\n%s", out)
	}

	var rows []struct {
		ID    string                     `json:"id"`
		Title string                     `json:"title"`
		Meta  map[string]json.RawMessage `json:"meta"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "ls")), &rows); err != nil {
		t.Fatal(err)
	}
	// The output is indented; a value compared as text is compacted first.
	compact := func(v json.RawMessage) string {
		var b bytes.Buffer
		if err := json.Compact(&b, v); err != nil {
			return string(v)
		}
		return b.String()
	}
	byTitle := map[string]map[string]json.RawMessage{}
	for _, r := range rows {
		if r.Meta == nil {
			t.Errorf("%s: a row without meta, want {}", r.ID)
		}
		byTitle[r.Title] = r.Meta
	}
	if len(byTitle["plain"]) != 0 || compact(byTitle["batched"]["paths"]) != `["cmd"]` || compact(byTitle["batched"]["天気"]) != `"snow"` {
		t.Errorf("rows: %v", byTitle)
	}
	// jq '.[] | select(.meta.天気 == "rain, then sun")'
	var hits []string
	for _, r := range rows {
		if compact(r.Meta["天気"]) == `"rain, then sun"` {
			hits = append(hits, r.ID)
		}
	}
	if len(hits) != 1 || hits[0] != rain {
		t.Errorf("select by meta = %v, want %s", hits, rain)
	}

	fe, _ := runErr(t, "set", plain, "--meta", "paths=docs")
	if fe == nil || fe.Msg != `meta key "paths" is an array: write it as JSON — --meta 'paths=["docs"]'` {
		t.Errorf("a string for an array key: %+v", fe)
	}
	fe, _ = runErr(t, "set", plain, "--meta", "path=x")
	if fe == nil || len(fe.Candidates) != 2 || !strings.HasPrefix(fe.Msg, `unknown meta key "path" (this board defines: paths, 天気)`) {
		t.Errorf("an undefined key: %+v", fe)
	}
	if fe, _ = runErr(t, "set", plain, "--meta", "paths.x=1"); fe == nil || len(fe.Candidates) != 2 {
		t.Errorf("a key no table can define is refused with the keys there are: %+v", fe)
	}
}

// runInAShell runs a command furrow printed to be pasted as a POSIX shell
// reads it, every `furrow` call it makes going to this test's furrow: the
// shell calls a function that only reports its arguments, and each call is
// then run here. It is how a printed command's quoting is held to what a
// shell does, a loop's included.
func runInAShell(t *testing.T, line string) {
	t.Helper()
	script := `furrow() { for a in "$@"; do printf '%s\0' "$a"; done; printf '\n\0'; }` + "\n" + line
	got, err := exec.Command("sh", "-c", script).Output()
	if err != nil {
		t.Fatalf("sh -c %q: %v", line, err)
	}
	fields := strings.Split(string(got), "\x00")
	var args []string
	calls := 0
	for _, f := range fields[:len(fields)-1] {
		if f == "\n" {
			mustRun(t, args...)
			args, calls = nil, calls+1
			continue
		}
		args = append(args, f)
	}
	if calls == 0 {
		t.Fatalf("%q calls no furrow", line)
	}
}

// commandsIn is every backticked span of msg that starts with one of
// the prefixes.
func commandsIn(t *testing.T, msg string, prefixes ...string) []string {
	t.Helper()
	var cmds []string
	for _, m := range regexp.MustCompile("`([^`]*)`").FindAllStringSubmatch(msg, -1) {
		for _, p := range prefixes {
			if strings.HasPrefix(m[1], p) {
				cmds = append(cmds, m[1])
				break
			}
		}
	}
	if len(cmds) == 0 {
		t.Fatalf("no command starting with %q in:\n%s", prefixes, msg)
	}
	return cmds
}

// A command furrow prints with a meta key in it runs as printed for a key
// with a space and a quote, which a definition takes: the refusal of an
// undefined key, and lint's two findings, which name every record to fix in
// the commands (t-2jx4). The key went in bare, and the shell split it.
func TestMetaCommandsRunAsPrintedForAKeyWithASpaceAndAQuote(t *testing.T) {
	initStore(t)
	const key = "it's my key"
	tasks := []string{addTask(t, "one"), addTask(t, "two")}
	epics := []string{addEpic(t, "first"), addEpic(t, "second")}

	fe, _ := runErr(t, "set", tasks[0], "--meta", key+"=v")
	if fe == nil {
		t.Fatal("an undefined key must be refused")
	}
	for _, c := range commandsIn(t, fe.Msg, "furrow config set") {
		runInAShell(t, c)
	}
	mustRun(t, "set", tasks[0], tasks[1], "--meta", key+"=v")
	for _, e := range epics {
		mustRun(t, "epic", "set", e, "--meta", key+"=w")
	}

	finding := func(code string) string {
		t.Helper()
		ps, _ := lintProblems(t, "--code", code)
		if len(ps) != 1 {
			t.Fatalf("want one %s, got %+v", code, ps)
		}
		for _, id := range append(slices.Clone(tasks), epics...) {
			if !strings.Contains(ps[0].Msg, id) {
				t.Errorf("%s names no %s: %s", code, id, ps[0].Msg)
			}
		}
		return ps[0].Msg
	}

	// The key's type changes: each value is written again as the new type.
	mustRun(t, "config", "set", "meta."+key+".type", "number")
	for _, c := range commandsIn(t, finding("meta-type"), "furrow set", "for e in") {
		runInAShell(t, strings.ReplaceAll(c, "<number>", "3"))
	}
	if ps, _ := lintProblems(t, "--code", "meta-type"); len(ps) != 0 {
		t.Errorf("every value written again, meta-type stays: %+v", ps)
	}

	// The definition goes: the values are removed from each.
	config := filepath.Join(os.Getenv(app.EnvDir), "config.toml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	table := "[meta.\"it's my key\"]\ntype = \"number\"\n"
	if !bytes.Contains(b, []byte(table)) {
		t.Fatalf("config.toml lacks %q:\n%s", table, b)
	}
	if err := os.WriteFile(config, bytes.Replace(b, []byte(table), nil, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range commandsIn(t, finding("unknown-meta-key"), "furrow set", "for e in") {
		runInAShell(t, c)
	}
	if ps, _ := lintProblems(t, "--code", "unknown-meta-key"); len(ps) != 0 {
		t.Errorf("every value removed, unknown-meta-key stays: %+v", ps)
	}
}

// A key that holds "." takes no definition (`config set` refuses the edit),
// and layout v13 took it on an epic, so a board can hold one. No message
// offers to define it: the refusal of a write asks for another name, lint and
// the upgrade preview name only the command that removes it.
func TestAMetaKeyThatCannotBeDefinedIsNotOfferedADefinition(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	epic := addEpic(t, "first")
	shard := filepath.Join(root, "epics", epic+".json")
	b, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"meta": {}`)) {
		t.Fatalf("the epic's shard has no empty meta:\n%s", b)
	}
	if err := os.WriteFile(shard, bytes.Replace(b, []byte(`"meta": {}`), []byte(`"meta": {"a.b": "v"}`), 1), 0o644); err != nil {
		t.Fatal(err)
	}

	fe, _ := runErr(t, "epic", "set", epic, "--meta", "a.b=w")
	if fe == nil || !strings.Contains(fe.Msg, `meta key "a.b" cannot be defined`) || strings.Contains(fe.Msg, "config set") {
		t.Errorf("a write of the key = %+v, want a refusal that offers no definition", fe)
	}
	ps, _ := lintProblems(t, "--code", "unknown-meta-key")
	if len(ps) != 1 || strings.Contains(ps[0].Msg, "config set") {
		t.Fatalf("want one unknown-meta-key that offers no definition, got %+v", ps)
	}

	meta := filepath.Join(root, "meta.json")
	current, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	behind := "{\n  \"schema_version\": " + strconv.Itoa(core.SchemaVersion-1) + "\n}\n"
	if err := os.WriteFile(meta, []byte(behind), 0o644); err != nil {
		t.Fatal(err)
	}
	preview := mustRun(t, "upgrade")
	want := "    remove it (a key with \"=\" or \".\" cannot be defined): furrow epic set " + epic + " --rm-meta a.b\n"
	if !strings.Contains(preview, want) || strings.Contains(preview, "config set meta.a.b") {
		t.Errorf("the preview must say %q and offer no definition:\n%s", want, preview)
	}
	if err := os.WriteFile(meta, current, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, c := range commandsIn(t, ps[0].Msg, "furrow epic set") {
		runInAShell(t, c)
	}
	if ps, _ := lintProblems(t, "--code", "unknown-meta-key"); len(ps) != 0 {
		t.Errorf("the key removed, unknown-meta-key stays: %+v", ps)
	}
}
