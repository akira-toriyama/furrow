package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// t-wrcg: a dependency graph is written in one NDJSON file with batch-local
// keys, in any order, and --json hands back each task with its key — the only
// way to learn the ids, since shards never carry keys.
func TestCLIAddBatchKeysDepsAndLinks(t *testing.T) {
	initStore(t)
	in := strings.Join([]string{
		`{"key":"serve","title":"serve dinner","deps":["cook"],"body":"needs [[cook]] first","checklist":["clear [[cook]] station"],"value":4,"labels":["day-of"]}`,
		``,
		`{"key":"cook","title":"cook the mains","lane":"ready","effort":2}`,
		`{"title":"no key, plain line"}`,
	}, "\n") + "\n"
	stdout, stderr, code := runSplitIn(t, in, "--json", "add", "--batch", "-", "-l", "batch", "-r", "o/r")
	if code != 0 {
		t.Fatalf("add --batch exit %d:\n%s\n%s", code, stdout, stderr)
	}
	var rows []struct {
		ID     string   `json:"id"`
		Key    string   `json:"key"`
		Title  string   `json:"title"`
		Status string   `json:"lane"`
		Deps   []string `json:"deps"`
		Labels []string `json:"labels"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("parse: %v\n%s", err, stdout)
	}
	if len(rows) != 3 || rows[0].Key != "serve" || rows[1].Key != "cook" || rows[2].Key != "" {
		t.Fatalf("rows = %+v, want spec order with keys echoed (blank key omitted)", rows)
	}
	serve, cook := rows[0], rows[1]
	if len(serve.Deps) != 1 || serve.Deps[0] != cook.ID {
		t.Errorf("serve.deps = %v, want [%s] (the key resolved to the minted id)", serve.Deps, cook.ID)
	}
	if cook.Status != "ready" {
		t.Errorf("a per-line lane must win over the default lane: %q", cook.Status)
	}
	// The shared -l unions with the line's own labels.
	if strings.Join(serve.Labels, ",") != "batch,day-of" {
		t.Errorf("labels = %v, want the flag's tag unioned with the line's", serve.Labels)
	}
	show, _ := run(t, "--json", "show", serve.ID)
	if !strings.Contains(show, "[["+cook.ID+"]]") || strings.Contains(show, "[[cook]]") {
		t.Errorf("body and checklist must carry [[id]], never [[key]]:\n%s", show)
	}
	// The pair is a real dep: cook is actionable, serve is blocked on it.
	next, _ := run(t, "next", "--all-epics")
	if !strings.Contains(next, cook.ID) || strings.Contains(next, serve.ID) {
		t.Errorf("next must list cook and not serve:\n%s", next)
	}
}

// Refusals: an unknown field, a bad reference, a stdin clash — each exit 2,
// nothing written.
func TestCLIAddBatchRefusals(t *testing.T) {
	initStore(t)
	cases := []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{"unknown field", `{"title":"x","labl":["a"]}`, nil, "unknown field(s) labl"},
		{"missing title", `{"key":"a"}`, nil, "title is required"},
		{"not an object", `[1,2]`, nil, "not a JSON object"},
		{"unknown dep", `{"title":"x","deps":["ghost"]}`, nil, "neither an existing task id nor a key"},
		{"cycle", "{\"key\":\"a\",\"title\":\"a\",\"deps\":[\"b\"]}\n{\"key\":\"b\",\"title\":\"b\",\"deps\":[\"a\"]}", nil, "cycle inside the batch"},
		{"with --stdin", `{"title":"x"}`, []string{"--stdin"}, "cannot combine --batch with --stdin"},
		{"with a title arg", `{"title":"x"}`, []string{"extra"}, "cannot combine --batch with title arguments"},
		{"with --body -", `{"title":"x"}`, []string{"--body", "-"}, "single stream"},
		{"empty input", "\n\n", nil, "no task objects"},
		{"checklist object with a foreign key", `{"title":"x","checklist":[{"text":"a","dne":true}]}`, nil, "checklist entry"},
		{"checklist object without text", `{"title":"x","checklist":[{"done":true}]}`, nil, `needs "text"`},
		{"checklist entry of the wrong type", `{"title":"x","checklist":[1]}`, nil, "checklist entry"},
		{"checklist object with a blank text", `{"title":"x","checklist":[{"text":" ","done":true}]}`, nil, "--check"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args := append([]string{"add", "--batch", "-"}, c.args...)
			fe, _ := runErrIn(t, c.stdin, args...)
			if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, c.want) {
				t.Fatalf("want exit 2 naming %q, got %+v", c.want, fe)
			}
			if c.name == "unknown field" && len(fe.Candidates) == 0 {
				t.Errorf("an unknown field must carry the vocabulary in candidates: %+v", fe)
			}
		})
	}
	if out, _ := run(t, "--json", "ls", "-r", "''"); strings.Contains(out, "\"id\"") {
		t.Errorf("a refused batch must write nothing:\n%s", out)
	}
}

// --batch reads a file too, and the plain (human) output is the ordinary task
// table — keys are --json's payload.
func TestCLIAddBatchFromFileHumanTable(t *testing.T) {
	initStore(t)
	path := filepath.Join(t.TempDir(), "plan.ndjson")
	if err := os.WriteFile(path, []byte("{\"key\":\"k\",\"title\":\"from a file\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := run(t, "add", "--batch", path)
	if code != 0 || !strings.Contains(out, "from a file") || strings.Contains(out, "\"key\"") {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

// A batch line that names its own epic is the `-e` case: nothing was
// inherited, so the note must name only the lines that carried no epic — and
// stay silent when every line filed itself. Caught rebuilding
// furrow-usage-example: 100 lines, each with an epic, printed "filed under
// active epic <last line's epic> (inherited)".
func TestCLIAddBatchInheritedEpicNoteCountsOnlyBareLines(t *testing.T) {
	initStore(t)
	var box struct {
		ID string `json:"id"`
	}
	out, code := run(t, "--json", "epic", "add", "focus epic", "--repo", "o/r")
	if code != 0 {
		t.Fatalf("epic add exit %d:\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &box); err != nil {
		t.Fatal(err)
	}
	out, code = run(t, "--json", "epic", "add", "other epic", "--repo", "o/r")
	if code != 0 {
		t.Fatalf("epic add exit %d:\n%s", code, out)
	}
	var other struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &other); err != nil {
		t.Fatal(err)
	}
	if _, code := run(t, "epic", "move", box.ID, "active"); code != 0 {
		t.Fatalf("epic move exit %d", code)
	}

	// Every line filed: no inheritance, no note.
	in := "{\"title\":\"a\",\"epic\":\"other epic\"}\n{\"title\":\"b\",\"epic\":\"other epic\"}\n"
	so, se, code := runSplitIn(t, in, "--json", "add", "--batch", "-", "-r", "o/r")
	if code != 0 {
		t.Fatalf("add --batch exit %d:\n%s\n%s", code, so, se)
	}
	if strings.Contains(se, "filed under") {
		t.Errorf("every line named its epic; nothing was inherited: %q", se)
	}

	// One bare line among filed ones: one note, naming the ACTIVE epic.
	in = "{\"title\":\"c\",\"epic\":\"other epic\"}\n{\"title\":\"d\"}\n"
	so, se, code = runSplitIn(t, in, "--json", "add", "--batch", "-", "-r", "o/r")
	if code != 0 {
		t.Fatalf("add --batch exit %d:\n%s\n%s", code, so, se)
	}
	if strings.Count(se, "filed under active epic "+box.ID) != 1 || strings.Contains(se, other.ID) {
		t.Errorf("want one note naming %s and never %s, got: %q", box.ID, other.ID, se)
	}
}

// A line's checklist entry may be the shard's own item object, ticked or not,
// beside plain strings — the round trip a board exported with its progress
// needs — and --json hands the ticks back.
func TestCLIAddBatchChecklistObjectItems(t *testing.T) {
	initStore(t)
	in := `{"key":"k","title":"ticked seed","checklist":["plain","plain",{"text":"done already","done":true},{"text":"object, unticked"},{"text":"[[k]] self link","done":true}]}` + "\n"
	stdout, stderr, code := runSplitIn(t, in, "--json", "add", "--batch", "-", "-r", "o/r", "--check", "from the flag")
	if code != 0 {
		t.Fatalf("add --batch exit %d:\n%s\n%s", code, stdout, stderr)
	}
	var rows []struct {
		ID        string `json:"id"`
		Checklist []struct {
			Text string `json:"text"`
			Done bool   `json:"done"`
		} `json:"checklist"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("parse: %v\n%s", err, stdout)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	got := rows[0].Checklist
	want := []struct {
		text string
		done bool
	}{
		{"from the flag", false}, // the shared flag's item comes first
		{"plain", false},
		{"plain", false}, // the line's own rows survive as written, repeats included (t-xm83: the round trip keeps every row)
		{"done already", true},
		{"object, unticked", false},
		{"[[" + rows[0].ID + "]] self link", true},
	}
	if len(got) != len(want) {
		t.Fatalf("checklist = %+v, want %d items", got, len(want))
	}
	for i := range want {
		if got[i].Text != want[i].text || got[i].Done != want[i].done {
			t.Errorf("item %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	show, _ := run(t, "show", rows[0].ID)
	if !strings.Contains(show, "checklist: 2/6") || !strings.Contains(show, "[x] done already") {
		t.Errorf("show must tally the seeded ticks:\n%s", show)
	}
}

// An out-of-range value or effort on a --batch line was clamped in silence,
// where the flag form prints a stderr note (`add --help`: "clamps to 1..5 with
// a stderr note"). Each line's own estimate is noted under its line number —
// the coordinate --batch's own errors print, blank lines counted — and the
// flags', which every line that names none shares, once, as the flag form's
// is. --stdin, which takes only the flags', likewise. stdout stays the tasks.
func TestCLIAddBatchNotesAClampedEstimateByItsLine(t *testing.T) {
	initStore(t)
	in := strings.Join([]string{
		`{"title":"own both","value":9,"effort":-2}`,
		``,
		`{"title":"own effort","effort":0}`,
		`{"title":"neither"}`,
		`{"title":"in range","value":3,"effort":3}`,
	}, "\n") + "\n"
	// --draft: the store sets no default_repo, and an add that drafts unasked
	// says so on stderr — a line this test is not about.
	stdout, stderr, code := runSplitIn(t, in, "--json", "add", "--batch", "-", "--value", "7", "--draft")
	if code != 0 {
		t.Fatalf("add --batch exit %d:\n%s\n%s", code, stdout, stderr)
	}
	want := strings.Join([]string{
		"note: --batch line 1: value 9 clamped to 5 (valid range 1..5)",
		"note: --batch line 1: effort -2 clamped to 1 (valid range 1..5)",
		"note: value 7 clamped to 5 (valid range 1..5)",
		"note: --batch line 3: effort 0 clamped to 1 (valid range 1..5)",
	}, "\n") + "\n"
	if stderr != want {
		t.Errorf("stderr =\n%swant\n%s", stderr, want)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("stdout is not the four tasks: %v\n%s", err, stdout)
	}
	for _, r := range rows {
		if _, ok := r["clamped"]; ok {
			t.Errorf("a created task carries a clamped key: %v", r)
		}
	}

	stdout, stderr, code = runSplitIn(t, "one\ntwo\n", "add", "--stdin", "--effort", "8", "--draft")
	if code != 0 {
		t.Fatalf("add --stdin exit %d:\n%s\n%s", code, stdout, stderr)
	}
	if want := "note: effort 8 clamped to 5 (valid range 1..5)\n"; stderr != want {
		t.Errorf("add --stdin --effort 8: stderr = %q, want %q", stderr, want)
	}
}
