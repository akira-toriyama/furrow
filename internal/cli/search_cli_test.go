package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func searchHits(t *testing.T, s string) []struct {
	ID           string `json:"id"`
	MatchedField string `json:"matched_field"`
	Snippet      string `json:"snippet"`
} {
	t.Helper()
	var arr []struct {
		ID           string `json:"id"`
		MatchedField string `json:"matched_field"`
		Snippet      string `json:"snippet"`
	}
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		t.Fatalf("parse search array: %v\n%s", err, s)
	}
	return arr
}

func TestSearchJSONTitleAndBodyHits(t *testing.T) {
	initStore(t)
	title := addTask(t, "adopt teatest harness")
	body := addTask(t, "unrelated title", "--body", "we should use teatest here")
	addTask(t, "no relation", "--body", "plain prose")

	out, code := run(t, "--json", "search", "teatest")
	if code != 0 {
		t.Fatalf("search exit=%d:\n%s", code, out)
	}
	hits := searchHits(t, out)
	if len(hits) != 2 {
		t.Fatalf("want 2 hits, got %d:\n%s", len(hits), out)
	}
	got := map[string]string{} // id -> matched_field
	for _, h := range hits {
		got[h.ID] = h.MatchedField
		if h.Snippet == "" {
			t.Errorf("every hit should carry a snippet, got empty for %s", h.ID)
		}
	}
	if got[title] != "title" {
		t.Errorf("%s should be a title hit, got %q", title, got[title])
	}
	if got[body] != "body" {
		t.Errorf("%s should be a body hit, got %q", body, got[body])
	}
}

func TestSearchNDJSONOneLinePerHit(t *testing.T) {
	initStore(t)
	addTask(t, "sync alpha")
	addTask(t, "sync beta")

	out, code := run(t, "--ndjson", "search", "sync")
	if code != 0 {
		t.Fatalf("search --ndjson exit=%d:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 NDJSON lines, got %d:\n%s", len(lines), out)
	}
	for _, ln := range lines {
		if !strings.HasPrefix(ln, "{") || !strings.Contains(ln, `"matched_field"`) {
			t.Errorf("each line should be a compact hit object with matched_field:\n%s", ln)
		}
	}
}

func TestSearchZeroMatchIsExit0EmptyArray(t *testing.T) {
	initStore(t)
	addTask(t, "something")

	out, code := run(t, "--json", "search", "nomatchxyz")
	if code != 0 {
		t.Fatalf("a zero-match search must exit 0, got %d:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("zero-match --json should print [], got:\n%s", out)
	}
}

func TestSearchUnknownLaneExit2(t *testing.T) {
	initStore(t)
	addTask(t, "something")

	fe, _ := runErr(t, "--json", "search", "some", "--lane", "ghost")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("an unknown --lane lane should be a validation error (exit 2), got %+v", fe)
	}
	if len(fe.Candidates) == 0 {
		t.Errorf("unknown lane error should carry the configured lanes in candidates")
	}
}

func TestSearchMissingTermExit2(t *testing.T) {
	initStore(t)
	addTask(t, "something")

	// no term at all -> cobra arity error (exit 2), never a match-everything.
	_, code := run(t, "search")
	if code != int(core.CodeValidation) {
		t.Fatalf("search with no term should exit 2, got %d", code)
	}
}

func TestSearchHumanTableShowsSnippet(t *testing.T) {
	initStore(t)
	addTask(t, "boring title", "--body", "the SECRETNEEDLE is buried in the body")

	out, code := run(t, "search", "SECRETNEEDLE")
	if code != 0 {
		t.Fatalf("search human exit=%d:\n%s", code, out)
	}
	if !strings.Contains(out, "SECRETNEEDLE") || !strings.Contains(out, "body") {
		t.Errorf("human table should show the field and the snippet:\n%s", out)
	}
	// the title rides alongside a body snippet so the row is self-explanatory.
	if !strings.Contains(out, "boring title") {
		t.Errorf("a body hit's human row should still name the task title:\n%s", out)
	}
}

// `search --archived` reads the archive store instead of the hot board — the
// same meaning --archived has on ls/show, so digging up why something was done
// stops falling back to grepping .furrow/archive/bodies by hand.
func TestCLISearchArchived(t *testing.T) {
	initStore(t)
	hot := addTask(t, "stays hot with zulu in the title")
	old := addTask(t, "will be archived")
	if _, code := run(t, "note", old, "the zulu paragraph lives only in the body"); code != 0 {
		t.Fatalf("note exit = %d", code)
	}
	if _, code := run(t, "done", old); code != 0 {
		t.Fatalf("done exit = %d", code)
	}
	// By id, so the test does not depend on an age window.
	if out, code := run(t, "archive", old, "--yes"); code != 0 {
		t.Fatalf("archive exit = %d:\n%s", code, out)
	}

	out, code := run(t, "--json", "search", "zulu")
	if code != 0 || !strings.Contains(out, hot) || strings.Contains(out, old) {
		t.Errorf("the hot search must see only the hot task (code %d):\n%s", code, out)
	}

	out, code = run(t, "--json", "search", "zulu", "--archived")
	if code != 0 {
		t.Fatalf("search --archived exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, old) || strings.Contains(out, hot) {
		t.Errorf("--archived must search the archive INSTEAD of the hot board:\n%s", out)
	}
	// The load-bearing half: the hit is in the BODY, which only the archive's
	// own loader can read.
	if !strings.Contains(out, `"matched_field": "body"`) {
		t.Errorf("an archived body hit must report matched_field=body:\n%s", out)
	}
}

// A checklist row and a ref are searchable text: --json names the field, and
// the human row still leads with the title, since an item or a path alone does
// not say which task it belongs to.
func TestSearchChecklistAndRefHits(t *testing.T) {
	initStore(t)
	inList := addTask(t, "venue walkthrough", "--check", "下見枠 10/10 を確保")
	inRef := addTask(t, "print the menu", "--ref", "docs/oneday-restaurant/2026-11-21/menu.md")

	out, code := run(t, "--json", "search", "10/10")
	if code != 0 {
		t.Fatalf("search exit=%d:\n%s", code, out)
	}
	if hits := searchHits(t, out); len(hits) != 1 || hits[0].ID != inList || hits[0].MatchedField != "checklist" || hits[0].Snippet != "下見枠 10/10 を確保" {
		t.Errorf("want one checklist hit on %s with the item as snippet:\n%s", inList, out)
	}
	out, code = run(t, "search", "oneday-restaurant")
	if code != 0 || !strings.Contains(out, inRef) || !strings.Contains(out, "refs") || !strings.Contains(out, "print the menu  ·  docs/oneday-restaurant/") {
		t.Errorf("a ref hit's human row names the field, the title and the ref (exit=%d):\n%s", code, out)
	}
}

// --regex and a quoted phrase reach a checklist row and a ref exactly as a
// bare substring does, in `search` and in `-q` alike: the one walk behind
// both (core.FindText) takes the needle, not the spelling.
func TestSearchRegexAndPhraseReachChecklistAndRefs(t *testing.T) {
	initStore(t)
	inList := addTask(t, "venue walkthrough", "--check", "下見枠 10/10 を確保")
	inRef := addTask(t, "print the menu", "--ref", "docs/oneday-restaurant/2026-11-21/menu.md")
	addTask(t, "decoy 10/11 を確保")

	for _, c := range []struct {
		args  []string
		id    string
		field string
	}{
		{[]string{"--json", "search", "--regex", `枠 \d+/\d+ を`}, inList, "checklist"},
		{[]string{"--json", "search", "--regex", `^docs/[a-z-]+/\d{4}-\d{2}-\d{2}/`}, inRef, "refs"},
		{[]string{"--json", "search", "10/10 を確保"}, inList, "checklist"},
		{[]string{"--json", "search", "--regex", `^\d{4}-\d{2}-\d{2}$`}, "", ""}, // a line anchor binds to the whole item or ref
	} {
		out, code := run(t, c.args...)
		if code != 0 {
			t.Fatalf("%v exit=%d:\n%s", c.args, code, out)
		}
		hits := searchHits(t, out)
		if c.id == "" {
			if len(hits) != 0 {
				t.Errorf("%v: want no hit, got:\n%s", c.args, out)
			}
			continue
		}
		if len(hits) != 1 || hits[0].ID != c.id || hits[0].MatchedField != c.field {
			t.Errorf("%v: want one %s hit on %s, got:\n%s", c.args, c.field, c.id, out)
		}
	}

	// The same phrase as -q free text: quoted, so the whitespace is part of it.
	out, code := run(t, "--json", "ls", "-q", `"10/10 を確保"`)
	if code != 0 {
		t.Fatalf("ls -q phrase exit=%d:\n%s", code, out)
	}
	if !strings.Contains(out, inList) || strings.Contains(out, inRef) || strings.Contains(out, "decoy") {
		t.Errorf("-q \"10/10 を確保\" must reach the checklist row and nothing else:\n%s", out)
	}
}

func TestSearchRegexFlag(t *testing.T) {
	initStore(t)
	cand := addTask(t, "候補 B を取り下げる")
	addTask(t, "BGM を選ぶ")

	out, code := run(t, "--json", "search", "--regex", `\bB\b`)
	if code != 0 {
		t.Fatalf("search --regex exit=%d:\n%s", code, out)
	}
	if hits := searchHits(t, out); len(hits) != 1 || hits[0].ID != cand {
		t.Errorf(`--regex '\bB\b' should find only %s, never BGM:\n%s`, cand, out)
	}
	fe, _ := runErr(t, "--json", "search", "--regex", "(unclosed")
	if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "(unclosed") {
		t.Errorf("a bad pattern is a validation error quoting the caller's pattern, got %+v", fe)
	}
}

// sameJSON reports whether a and b encode to the same JSON.
func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// --all-matches adds one key, matches — each entry field, headings (an array,
// [] off the body) and snippet — to the row a plain search prints, which is
// otherwise unchanged; without the flag the key is absent.
func TestSearchAllMatchesJSON(t *testing.T) {
	initStore(t)
	addTask(t, "otter den", "--body", "# otter den\n\nan otter, no section yet\n## Plan\nthe otter swims\n")

	plainOut := mustRun(t, "--json", "search", "otter")
	if strings.Contains(plainOut, `"matches"`) {
		t.Errorf("without --all-matches there is no matches key:\n%s", plainOut)
	}
	var plain, rows []map[string]any
	if err := json.Unmarshal([]byte(plainOut), &plain); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "search", "otter", "--all-matches")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(plain) != 1 {
		t.Fatalf("want one hit each, got %d and %d", len(rows), len(plain))
	}
	matches := rows[0]["matches"]
	want := `[{"field":"title","headings":[],"snippet":"otter den"},{"field":"body","headings":[],"snippet":"an otter, no section yet"},{"field":"body","headings":["## Plan"],"snippet":"the otter swims"}]`
	if got, _ := json.Marshal(matches); string(got) != want {
		t.Errorf("matches = %s\nwant      %s", got, want)
	}
	delete(rows[0], "matches")
	if !sameJSON(rows[0], plain[0]) {
		t.Errorf("a hit minus matches must equal the plain hit:\n got: %v\nwant: %v", rows[0], plain[0])
	}

	nd := strings.Split(strings.TrimRight(mustRun(t, "--ndjson", "search", "otter", "--all-matches"), "\n"), "\n")
	if len(nd) != 1 || !strings.Contains(nd[0], `"matches":[{"field":"title"`) {
		t.Errorf("--ndjson carries the matches on the hit's one line, got:\n%s", strings.Join(nd, "\n"))
	}
}

// The text view: per hit its id and title, then one `field › path` line for
// each run of matches sharing a field and a heading path, every excerpt
// indented under it. A run never carries over into the next hit, even one
// that opens under the same field and path.
func TestSearchAllMatchesText(t *testing.T) {
	initStore(t)
	id := addTask(t, "otter den", "--body", "# otter den\n\nan otter, no section yet\n## Plan\nthe otter swims\nan otter dives\n## Log\n- otter seen\n")
	next := addTask(t, "river", "--body", "## Log\nan otter here\n")
	want := id + "  otter den\n" +
		"  title\n" +
		"    otter den\n" +
		"  body\n" +
		"    an otter, no section yet\n" +
		"  body › ## Plan\n" +
		"    the otter swims\n" +
		"    an otter dives\n" +
		"  body › ## Log\n" +
		"    - otter seen\n" +
		next + "  river\n" +
		"  body › ## Log\n" +
		"    an otter here\n"
	if got := mustRun(t, "search", "otter", "--all-matches"); got != want {
		t.Errorf("text view:\n%s\nwant:\n%s", got, want)
	}
	if got := strings.TrimSpace(mustRun(t, "search", "nothing like it", "--all-matches")); got != "(no matches)" {
		t.Errorf("zero matches must print (no matches), got %q", got)
	}
}

// -n counts tasks, not matches, and the cap note counts hits.
func TestSearchAllMatchesLimitCountsTasks(t *testing.T) {
	initStore(t)
	addTask(t, "otter one", "--body", "an otter\nanother otter\n")
	addTask(t, "otter two", "--body", "an otter\n")
	stdout, stderr, code := runSplit(t, "--json", "search", "otter", "--all-matches", "-n", "1")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var rows []struct {
		Matches []json.RawMessage `json:"matches"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].Matches) != 3 {
		t.Errorf("-n 1 must keep one task with its three matches, got %s", stdout)
	}
	if !strings.Contains(stderr, "showing 1 of 2 (-n)") {
		t.Errorf("the cap note counts hits, got stderr %q", stderr)
	}
}
