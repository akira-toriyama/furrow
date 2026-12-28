package cli

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func epicSearchRows(t *testing.T, s string) []map[string]any {
	t.Helper()
	var arr []map[string]any
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		t.Fatalf("parse epic search array: %v\n%s", err, s)
	}
	return arr
}

// A hit is the `epic ls --json` row of that epic, key for key and value for
// value, plus matched_field and snippet — the shape the help promises.
func TestEpicSearchJSONIsTheEpicLsRowPlusTwoKeys(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "meta.origin.type", "string")
	id := addEpic(t, "epic a", "--goal", "land the otter", "--meta", "origin=e-zz", "-l", "river")
	addEpic(t, "epic b")

	out := mustRun(t, "--json", "epic", "search", "otter")
	hits := epicSearchRows(t, out)
	if len(hits) != 1 {
		t.Fatalf("want 1 hit, got %d:\n%s", len(hits), out)
	}
	hit := hits[0]
	if hit["matched_field"] != core.FieldGoal || hit["snippet"] != "land the otter" {
		t.Errorf("want a goal hit with the goal whole, got matched_field=%v snippet=%v", hit["matched_field"], hit["snippet"])
	}
	var row map[string]any
	for _, r := range epicSearchRows(t, mustRun(t, "--json", "epic", "ls", "--all")) {
		if r["id"] == id {
			row = r
		}
	}
	if row == nil {
		t.Fatalf("epic ls --all has no row for %s", id)
	}
	delete(hit, "matched_field")
	delete(hit, "snippet")
	if !maps.EqualFunc(hit, row, func(x, y any) bool { a, _ := json.Marshal(x); b, _ := json.Marshal(y); return string(a) == string(b) }) {
		t.Errorf("a hit minus its two keys must equal the epic ls row:\n hit: %v\n row: %v", hit, row)
	}

	out = mustRun(t, "--json", "epic", "search", "origin=e-zz")
	if hits := epicSearchRows(t, out); len(hits) != 1 || hits[0]["matched_field"] != core.FieldMeta || hits[0]["snippet"] != "origin=e-zz" {
		t.Errorf("a meta hit reports its key=value line, got:\n%s", out)
	}
}

func TestEpicSearchZeroMatchIsExit0EmptyArray(t *testing.T) {
	initStore(t)
	addEpic(t, "epic a")
	if out := strings.TrimSpace(mustRun(t, "--json", "epic", "search", "nothing like it")); out != "[]" {
		t.Errorf("zero matches must be [], got %q", out)
	}
	if out := strings.TrimSpace(mustRun(t, "epic", "search", "nothing like it")); out != "(no matches)" {
		t.Errorf("zero matches must print (no matches), got %q", out)
	}
}

// The table is `search`'s: a title hit shows the title alone, any other hit
// the title before the snippet.
func TestEpicSearchHumanTable(t *testing.T) {
	initStore(t)
	title := addEpic(t, "otter epic")
	body := addEpic(t, "epic b", "--body", "# epic b\n\nthe otter returns\n")

	out := mustRun(t, "epic", "search", "otter")
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "ID") || !strings.Contains(lines[0], "FIELD") || !strings.HasSuffix(lines[0], "MATCH") {
		t.Fatalf("want a header and two rows, got:\n%s", out)
	}
	rows := map[string]string{}
	for _, l := range lines[1:] {
		rows[strings.Fields(l)[0]] = l
	}
	if r := rows[title]; !strings.Contains(r, "title") || !strings.HasSuffix(r, "otter epic") || strings.Contains(r, "·") {
		t.Errorf("a title hit shows the title alone, got %q", r)
	}
	if r := rows[body]; !strings.Contains(r, "body") || !strings.Contains(r, "epic b  ·  # epic b the otter returns") {
		t.Errorf("a body hit shows the title, then the snippet, got %q", r)
	}
}

// The board's repo scope applies as on `epic ls`, the hits it hid are counted
// on stderr with the escape, and --all-repos reads the whole board with no note.
func TestEpicSearchScopeAppliesAndDiscloses(t *testing.T) {
	_, _ = pointerRepoLayout(t)
	addEpicIn(t, "demo otter", "me/demo")
	addEpicIn(t, "other otter", "me/other")
	addEpicIn(t, "other beaver", "me/other")

	so, se := mustSplit(t, "epic", "search", "otter")
	if !strings.Contains(so, "demo otter") || strings.Contains(so, "other otter") {
		t.Errorf("the scope must keep the in-scope hit only:\n%s", so)
	}
	if !strings.Contains(se, "1 epic(s) outside me/demo hidden") || !strings.Contains(se, "--all-repos") {
		t.Errorf("stderr should count the hidden hit (not the hidden epics) with the --all-repos escape, got:\n%s", se)
	}

	// An epic no task of which names a repo is outside no repo: it is counted
	// apart, as `epic ls` does (t-yp8r).
	mustRun(t, "epic", "add", "empty otter")
	if _, se = mustSplit(t, "epic", "search", "otter"); se !=
		"note: 1 epic(s) outside me/demo hidden — furrow epic search --all-repos otter\n"+
			"note: 1 epic(s) with no repo hidden, none of their tasks naming one — furrow epic search --all-repos otter\n" {
		t.Errorf("a repo-less hit must be counted apart, got:\n%s", se)
	}

	so, se = mustSplit(t, "epic", "search", "otter", "--all-repos")
	if !strings.Contains(so, "demo otter") || !strings.Contains(so, "other otter") {
		t.Errorf("--all-repos should search the whole board:\n%s", so)
	}
	if se != "" {
		t.Errorf("--all-repos hides nothing, so stderr stays empty, got:\n%s", se)
	}

	// Scoped, with every hit in scope: no note, not a note counting 0.
	if _, se = mustSplit(t, "epic", "search", "demo"); se != "" {
		t.Errorf("a scoped search that hides no hit must keep stderr empty, got:\n%s", se)
	}
}

// -l reaches the search: only the epics carrying the label are read.
func TestEpicSearchLabelFilter(t *testing.T) {
	initStore(t)
	tagged := addEpic(t, "otter tagged", "-l", "river")
	addEpic(t, "otter plain")
	out := mustRun(t, "--json", "epic", "search", "otter", "-l", "river")
	if hits := epicSearchRows(t, out); len(hits) != 1 || hits[0]["id"] != tagged {
		t.Errorf("-l river should keep the labelled epic alone, got:\n%s", out)
	}
}

// Several words are one literal phrase, as the help says.
func TestEpicSearchWordsAreOnePhrase(t *testing.T) {
	initStore(t)
	phrase := addEpic(t, "hand over notes")
	addEpic(t, "hand tools")
	addEpic(t, "over the hand") // both words, not as the phrase
	out := mustRun(t, "--json", "epic", "search", "hand", "over")
	if hits := epicSearchRows(t, out); len(hits) != 1 || hits[0]["id"] != phrase {
		t.Errorf("`epic search hand over` should hit %s alone, got:\n%s", phrase, out)
	}
}

func TestEpicSearchCapNote(t *testing.T) {
	initStore(t)
	addEpic(t, "otter one")
	addEpic(t, "otter two")
	so, se := mustSplit(t, "--json", "epic", "search", "otter", "-n", "1")
	if n := len(epicSearchRows(t, so)); n != 1 {
		t.Errorf("-n 1 should keep 1 hit, got %d", n)
	}
	if !strings.Contains(se, "showing 1 of 2 (-n)") {
		t.Errorf("the cap should be disclosed on stderr, got:\n%s", se)
	}
}

// -e repeats (unlike a task read's -e) and reads only the epics it names; an
// unknown name is exit 2 with the candidates.
func TestEpicSearchEpicFlagRepeats(t *testing.T) {
	initStore(t)
	one := addEpic(t, "otter one")
	two := addEpic(t, "otter two")
	addEpic(t, "otter three")

	ids := func(out string) []string {
		var got []string
		for _, h := range epicSearchRows(t, out) {
			got = append(got, h["id"].(string))
		}
		slices.Sort(got)
		return got
	}
	if got := ids(mustRun(t, "--json", "epic", "search", "otter", "-e", one)); !slices.Equal(got, []string{one}) {
		t.Errorf("-e %s = %v, want only it", one, got)
	}
	want := []string{one, two}
	slices.Sort(want)
	if got := ids(mustRun(t, "--json", "epic", "search", "otter", "-e", one, "-e", "otter two")); !slices.Equal(got, want) {
		t.Errorf("-e twice = %v, want %v", got, want)
	}
	fe, _ := runErr(t, "--json", "epic", "search", "otter", "-e", "no such epic")
	if fe == nil || fe.Kind != core.KindEpicNotFound || len(fe.Candidates) == 0 {
		t.Errorf("an unknown -e must be epic-not-found with candidates, got %+v", fe)
	}
}

func TestEpicSearchRefusalsExit2(t *testing.T) {
	initStore(t)
	addEpic(t, "epic a")
	for _, args := range [][]string{
		{"epic", "search"},
		{"epic", "search", "  "},
		{"epic", "search", "--regex", "a*"},
		{"epic", "search", "--regex", "("},
		{"epic", "search", "x", "--lane", "backlog"},
		{"epic", "search", "x", "-q", "is:open"},
		{"epic", "search", "x", "--archived"},
	} {
		if _, code := run(t, args...); code != 2 {
			t.Errorf("%v: exit = %d, want 2", args, code)
		}
	}
}

// A second -r is refused with a remedy the command can run: -q's OR where the
// command has -q, --all-repos where it has none — the -q remedy on a read without -q
// was exit 2 again.
func TestRepeatedRepoRemedyFitsTheCommand(t *testing.T) {
	initStore(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"ls", "-r", "o/a", "-r", "o/b"}, "--all-repos -q 'repo:o/a,o/b'"},
		{[]string{"brief", "-r", "o/a", "-r", "o/b"}, "--all-repos reads the whole board"},
		{[]string{"epic", "ls", "-r", "o/a", "-r", "o/b"}, "--all-repos reads the whole board"},
		{[]string{"epic", "search", "x", "-r", "o/a", "-r", "o/b"}, "--all-repos reads the whole board"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("%v: want exit 2 naming %q, got %+v", c.args, c.want, fe)
			continue
		}
		if !strings.Contains(c.want, "-q") && strings.Contains(fe.Msg, "-q") {
			t.Errorf("%v: the remedy names -q, which this command does not have: %s", c.args, fe.Msg)
		}
	}
}

// A comma list on -r or -e of a read names no one repo or epic, and the refusal
// says what to type for several, in words that fit the command. The kind and the
// candidates are the plain miss's.
func TestCommaListOnAOneValueFlagNamesTheWayToReadSeveral(t *testing.T) {
	initStore(t)
	one, two := addEpic(t, "alpha trip"), addEpic(t, "beta work")
	comma := addEpic(t, "gamma, with comma")
	addTask(t, "one", "-r", "o/a", "-e", one, "--lane", "ready")
	addTask(t, "two", "-r", "o/b", "-e", two, "--lane", "ready")
	for _, c := range []struct {
		args       []string
		kind, want string
	}{
		// -r reads instead of the board's repo scope, where -q reads inside it.
		{[]string{"ls", "-r", "o/a,o/b"}, core.KindRepoUnknown, "use --all-repos -q 'repo:o/a,o/b'"},
		{[]string{"ls", "-r", "a, b"}, core.KindRepoUnknown, "use --all-repos -q 'repo:a,b'"},
		{[]string{"next", "-r", "o/a,o/b"}, core.KindRepoUnknown, "use --all-repos -q 'repo:o/a,o/b'"},
		{[]string{"brief", "-r", "o/a,o/b"}, core.KindRepoUnknown, "--all-repos reads the whole board"},
		{[]string{"epic", "ls", "-r", "o/a,o/b"}, core.KindRepoUnknown, "--all-repos reads the whole board"},
		{[]string{"epic", "search", "x", "-r", "o/a,o/b"}, core.KindRepoUnknown, "--all-repos reads the whole board"},
		{[]string{"ls", "-e", one + "," + two}, core.KindEpicNotFound, "use -q 'epic:" + one + "," + two + "'"},
		// next's -e reads instead of the active epics, where -q reads inside them.
		{[]string{"next", "-e", "alpha,beta"}, core.KindEpicNotFound, "use --all-epics -q 'epic:alpha,beta'"},
		{[]string{"revisit", "-e", "alpha,beta"}, core.KindEpicNotFound, "-q 'epic:alpha,beta'"},
		// In -q a value with a space is quoted, and a quoted epic is a whole title.
		{[]string{"ls", "-e", "alpha trip,beta"}, core.KindEpicNotFound, "-q 'epic:<id>,<id>'"},
		{[]string{"ls", "-e", "旅　行,beta"}, core.KindEpicNotFound, "-q 'epic:<id>,<id>'"},
		{[]string{"ls", "-e", "alpha..,beta"}, core.KindEpicNotFound, "-q 'epic:<id>,<id>'"},
		{[]string{"brief", "-e", "alpha,beta"}, core.KindEpicNotFound, "a read scopes to one epic"},
		{[]string{"epic", "search", "a", "-e", comma, "-e", "alpha,beta work"}, core.KindEpicNotFound, "repeat -e to read several: -e alpha -e 'beta work'"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != c.kind || !strings.Contains(fe.Msg, c.want) || len(fe.Candidates) == 0 {
			t.Errorf("%v: want exit 2 %s naming %q with candidates, got %+v", c.args, c.kind, c.want, fe)
			continue
		}
		if !strings.Contains(c.want, "-q") && strings.Contains(fe.Msg, "-q") {
			t.Errorf("%v: the remedy names -q, which this command does not have: %s", c.args, fe.Msg)
		}
	}
	// What the refusals print runs.
	if ids := qIDs2(t, "ls", "--all-repos", "-q", "repo:o/a,o/b"); len(ids) != 2 {
		t.Errorf("--all-repos -q 'repo:o/a,o/b' = %v, want both tasks", ids)
	}
	if ids := qIDs2(t, "next", "--all-epics", "-q", "epic:alpha,beta"); len(ids) != 2 {
		t.Errorf("--all-epics -q 'epic:alpha,beta' = %v, want the tasks of both epics, neither active", ids)
	}
	mustRun(t, "ls", "-q", "epic:alpha,beta")
	mustRun(t, "epic", "search", "a", "-e", "alpha", "-e", "beta work")
	// A title that holds a comma still resolves, and one value with a stray
	// comma is a plain miss.
	mustRun(t, "ls", "-e", "gamma, with")
	mustRun(t, "epic", "search", "a", "-e", "gamma, with")
	for _, args := range [][]string{{"ls", "-r", "zzz,"}, {"epic", "search", "a", "-e", "gamma, with", "-e", "zzz"}, {"epic", "search", "a", "-e", "zzz", "-e", "alpha,beta"}} {
		if fe, _ := runErr(t, args...); fe == nil || strings.Contains(fe.Msg, "several") {
			t.Errorf("%v: want the plain miss, got %+v", args, fe)
		}
	}
}

// epic search --lane keeps the epics of the lanes it names, epic lanes as on
// `epic ls`, and leaves out the note on tasks, as -e does.
func TestEpicSearchLane(t *testing.T) {
	initStore(t)
	open, shut := addEpic(t, "otter open"), addEpic(t, "otter shut")
	mustRun(t, "epic", "move", shut, "dropped")
	addTask(t, "an otter task", "--lane", "ready")
	search := func(args ...string) (ids []string) {
		for _, r := range epicSearchRows(t, mustRun(t, append([]string{"--json", "epic", "search", "otter"}, args...)...)) {
			ids = append(ids, r["id"].(string))
		}
		return ids
	}
	if got := search("--lane", "dropped"); !slices.Equal(got, []string{shut}) {
		t.Errorf("--lane dropped = %v, want %s", got, shut)
	}
	if got := search("--lane", "someday,dropped"); !slices.Equal(got, []string{open, shut}) {
		t.Errorf("--lane someday,dropped = %v, want %s then %s", got, open, shut)
	}
	if fe, _ := runErr(t, "epic", "search", "otter", "--lane", "ready"); fe == nil || fe.Kind != core.KindUnknownLane || !slices.Contains(fe.Candidates, "someday") {
		t.Errorf("a task lane is no epic lane: want unknown-lane with the epic lanes, got %+v", fe)
	}
	if _, note := mustSplit(t, "epic", "search", "otter"); !strings.Contains(note, "furrow search") {
		t.Errorf("without a filter the note counts the tasks: %q", note)
	}
	if _, note := mustSplit(t, "epic", "search", "otter", "--lane", "someday"); note != "" {
		t.Errorf("--lane names the epics the reader asks about, so no note on tasks: %q", note)
	}
}

// epic search --all-matches: the plain hit's row plus matches, each meta line
// its own entry, and the shared text view.
func TestEpicSearchAllMatches(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "meta.origin.type", "string")
	id := addEpic(t, "otter epic", "--goal", "land the otter", "--meta", "origin=otter-triage", "--body", "# otter epic\nan otter, no section yet\n## Log\nan otter came\n")

	plain := epicSearchRows(t, mustRun(t, "--json", "epic", "search", "otter"))
	rows := epicSearchRows(t, mustRun(t, "--json", "epic", "search", "otter", "--all-matches"))
	if len(rows) != 1 || len(plain) != 1 {
		t.Fatalf("want one hit each, got %d and %d", len(rows), len(plain))
	}
	want := `[{"field":"title","headings":[],"snippet":"otter epic"},{"field":"goal","headings":[],"snippet":"land the otter"},{"field":"meta","headings":[],"snippet":"origin=otter-triage"},{"field":"body","headings":[],"snippet":"an otter, no section yet"},{"field":"body","headings":["## Log"],"snippet":"an otter came"}]`
	if got, _ := json.Marshal(rows[0]["matches"]); string(got) != want {
		t.Errorf("matches = %s\nwant      %s", got, want)
	}
	delete(rows[0], "matches")
	if !sameJSON(rows[0], plain[0]) {
		t.Errorf("a hit minus matches must equal the plain hit:\n got: %v\nwant: %v", rows[0], plain[0])
	}

	wantText := id + "  otter epic\n" +
		"  title\n" +
		"    otter epic\n" +
		"  goal\n" +
		"    land the otter\n" +
		"  meta\n" +
		"    origin=otter-triage\n" +
		"  body\n" +
		"    an otter, no section yet\n" +
		"  body › ## Log\n" +
		"    an otter came\n"
	if got := mustRun(t, "epic", "search", "otter", "--all-matches"); got != wantText {
		t.Errorf("text view:\n%s\nwant:\n%s", got, wantText)
	}
}
