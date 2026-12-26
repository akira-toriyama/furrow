package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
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
}
