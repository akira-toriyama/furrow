package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// This file pins the one disclosure rule every listing read follows (t-sv35):
// when a read NARROWS (scope hides rows) it says so on stderr, when it
// TRUNCATES (-n bites) it names the uncapped total on stderr, and when an
// explicit filter zeroes the result while its token uniquely names a repo it
// is exit 2 + candidates — uniformly, not per-command.

// search used to be the one read that scoped silently: ls said "N draft(s)
// hidden" while search dropped a title-matching draft with no hint at all.
func TestSearch_ScopeHidesDraftsHint(t *testing.T) {
	a, _ := pointerRepoLayout(t)
	if _, err := a.Add("nix in scope", app.AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Add("nix draft ball", app.AddOpts{Draft: true}); err != nil {
		t.Fatal(err)
	}

	so, se := mustSplit(t, "search", "nix")
	if strings.Contains(so, "nix draft ball") {
		t.Errorf("the draft must be hidden from the scoped search:\n%s", so)
	}
	if !strings.Contains(se, "draft(s) hidden") || !strings.Contains(se, "--all-repos") {
		t.Errorf("stderr should disclose the hidden draft with the --all-repos remedy, got:\n%s", se)
	}

	so, se = mustSplit(t, "search", "nix", "--all-repos")
	if !strings.Contains(so, "nix draft ball") {
		t.Errorf("--all-repos should surface the draft:\n%s", so)
	}
	if strings.Contains(se, "draft(s) hidden") {
		t.Errorf("--all-repos must not re-hint, stderr:\n%s", se)
	}

	// A search whose drafts do not match the term stays quiet.
	_, se = mustSplit(t, "search", "scope")
	if strings.Contains(se, "draft(s) hidden") {
		t.Errorf("no matching draft was hidden, stderr:\n%s", se)
	}
}

// The -l did-you-mean guard (a tag filter that matched nothing while uniquely
// naming a repo with tasks) fires on search and stats exactly as on ls — the
// same typo must not be exit 2 on one read and a confident zero on another.
func TestSearchStats_LabelDidYouMeanRepo(t *testing.T) {
	initStore(t)
	addTask(t, "demo task", "-r", "me/demo")

	fe, _ := runErr(t, "search", "task", "-l", "demo")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("search -l <repo> should be exit 2, got %+v", fe)
	}
	if len(fe.Candidates) != 1 || fe.Candidates[0] != "me/demo" {
		t.Errorf("search candidates = %v, want [me/demo]", fe.Candidates)
	}
	// Under --archived the guard judges the hot board, which the search's notes
	// load on another goroutine meanwhile: under -race, a guard that loaded the
	// board itself fails here.
	fe, _ = runErr(t, "search", "task", "--archived", "-l", "demo")
	if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) != 1 || fe.Candidates[0] != "me/demo" {
		t.Errorf("search --archived -l <repo> should be exit 2 naming me/demo, got %+v", fe)
	}

	fe, _ = runErr(t, "stats", "-l", "demo")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("stats -l <repo> should be exit 2, got %+v", fe)
	}
	if len(fe.Candidates) != 1 || fe.Candidates[0] != "me/demo" {
		t.Errorf("stats candidates = %v, want [me/demo]", fe.Candidates)
	}

	addTask(t, "tagged", "-l", "demo")
	if _, code := run(t, "search", "zzz-no-hit", "-l", "demo"); code != 0 {
		t.Errorf("an existing tag with no hits is a clean empty result, got exit %d", code)
	}
}

// An unknown -r short name now carries the board's repo universe as candidates
// — the machine-readable half the unknown-lane error always had.
func TestUnknownRepoCarriesCandidates(t *testing.T) {
	initStore(t)
	addTask(t, "seed", "-r", "me/demo")

	fe, _ := runErr(t, "ls", "-r", "nope")
	if fe == nil || fe.Kind != core.KindRepoUnknown {
		t.Fatalf("ls -r nope should fail repo-unknown, got %+v", fe)
	}
	if len(fe.Candidates) == 0 || fe.Candidates[0] != "me/demo" {
		t.Errorf("candidates = %v, want the repo universe [me/demo]", fe.Candidates)
	}
}

// -n truncation is disclosed on stderr with the uncapped total, on every
// listing read; a cap that does not bite stays silent, and the JSON payload
// (a bare array) is untouched.
func TestCapDisclosure(t *testing.T) {
	initStore(t)
	addTask(t, "alpha", "--lane", "ready")
	addTask(t, "beta", "--lane", "ready")
	addTask(t, "gamma", "--lane", "ready")

	for _, args := range [][]string{
		{"ls", "-n", "1"},
		{"next", "-n", "1"},
		{"search", "a", "-n", "1"},
	} {
		_, se := mustSplit(t, args...)
		if !strings.Contains(se, "showing 1 of 3 (-n)") {
			t.Errorf("%v: stderr should disclose the cap, got:\n%s", args, se)
		}
	}

	// revisit: all three tasks carry no value/effort, so all three surface.
	_, se := mustSplit(t, "revisit", "-n", "1")
	if !strings.Contains(se, "showing 1 of 3 (-n)") {
		t.Errorf("revisit -n1: stderr should disclose the cap, got:\n%s", se)
	}

	_, se = mustSplit(t, "ls", "-n", "5")
	if strings.Contains(se, "showing") {
		t.Errorf("uncut ls must not hint, stderr:\n%s", se)
	}
	_, se = mustSplit(t, "ls", "-n", "3")
	if strings.Contains(se, "showing") {
		t.Errorf("-n == total must not hint, stderr:\n%s", se)
	}
}

// ls --tree -n caps GROUPS; the disclosure says so in the same stderr shape,
// counting the groups the tree prints: an epic with no matching task has none.
func TestCapDisclosure_TreeGroups(t *testing.T) {
	initStore(t)
	for _, title := range []string{"epic one", "epic two"} {
		addTask(t, "member", "-e", addEpic(t, title))
	}
	mustRun(t, "epic", "add", "an empty epic")
	addTask(t, "unfiled")

	_, se := mustSplit(t, "ls", "--tree", "-n", "1")
	if !strings.Contains(se, "of 3 groups (-n)") {
		t.Errorf("tree cap should disclose groups, got:\n%s", se)
	}
}

// epic ls -n discloses like every other read.
func TestCapDisclosure_EpicLs(t *testing.T) {
	initStore(t)
	mustRun(t, "epic", "add", "epic one")
	mustRun(t, "epic", "add", "epic two")

	_, se := mustSplit(t, "epic", "ls", "-n", "1")
	if !strings.Contains(se, "showing 1 of 2 (-n)") {
		t.Errorf("epic ls -n1 should disclose the cap, got:\n%s", se)
	}
}

// An epic none of whose tasks names a repo is in no repo's list, so a
// repo-scoped `epic ls` counts it in a note of its own, apart from the epics of
// other repos, and only among what the read's other filters leave. `epic add`
// says so of the epic it made where a bare `epic ls` would leave it out.
func TestEpicLsCountsTheEpicsWithNoRepoItHides(t *testing.T) {
	_, _ = pointerRepoLayout(t)
	const noRepo = "epic(s) with no repo hidden"
	so, se := mustSplit(t, "epic", "add", "no task yet", "-l", "plan")
	id := strings.Fields(so)[0]
	if !strings.Contains(se, "no list narrowed to a repo shows "+id+" until it has a task") || !strings.Contains(se, "-e "+id) {
		t.Errorf("epic add in a scoped checkout: stderr %q, want the note on %s", se, id)
	}
	addTask(t, "a thought", "-e", addEpic(t, "drafts alone"), "--draft")
	addEpicIn(t, "demo epic", "me/demo")

	for _, args := range [][]string{{"epic", "ls"}, {"epic", "ls", "-r", "me/demo"}} {
		so, se := mustSplit(t, args...)
		if strings.Contains(so, id) || !strings.Contains(se, "note: 2 "+noRepo) || strings.Contains(se, "outside") {
			t.Errorf("%v = %q, stderr %q; want the two epics with no repo hidden and counted, and none of another repo", args, so, se)
		}
	}
	// An epic belongs to the repos of its finished tasks too.
	other := addEpic(t, "other epic")
	mustRun(t, "done", addTask(t, "finished", "-e", other, "-r", "me/other"))
	if _, se := mustSplit(t, "epic", "ls"); !strings.Contains(se, "note: 1 epic(s) outside me/demo hidden") || !strings.Contains(se, "note: 2 "+noRepo) {
		t.Errorf("each kind is counted once: %q", se)
	}
	if _, se := mustSplit(t, "epic", "ls", "-l", "plan"); !strings.Contains(se, "note: 1 "+noRepo) || strings.Contains(se, "outside") {
		t.Errorf("-l plan leaves one epic, with no repo: %q", se)
	}
	if so, se := mustSplit(t, "epic", "ls", "--all-repos"); !strings.Contains(so, id) || !strings.Contains(so, other) || strings.Contains(se, "hidden") {
		t.Errorf("--all-repos hides nothing: %q, stderr %q", so, se)
	}

	// On a board with no scope a bare `epic ls` lists it, so add says nothing.
	initStore(t)
	if _, se := mustSplit(t, "epic", "add", "no task yet"); strings.Contains(se, "note:") {
		t.Errorf("epic add with no scope notes %q", se)
	}
}

// epic ls obeys the board scope like every task read (it was the one read
// whose population ignored it — same cwd, and brief's epic header disagreed),
// discloses what the scope hid, and --all-repos escapes to the whole board.
func TestEpicLs_BoardScopeAppliesAndDiscloses(t *testing.T) {
	_, _ = pointerRepoLayout(t)
	addEpicIn(t, "demo epic", "me/demo")
	addEpicIn(t, "other epic", "me/other")

	so, se := mustSplit(t, "epic", "ls")
	if !strings.Contains(so, "demo epic") {
		t.Errorf("in-scope epic missing:\n%s", so)
	}
	if strings.Contains(so, "other epic") {
		t.Errorf("the board scope must filter the other repo's epic:\n%s", so)
	}
	if !strings.Contains(se, "epic(s) outside me/demo hidden") || !strings.Contains(se, "--all-repos") {
		t.Errorf("stderr should disclose the hidden epic(s) with the --all-repos remedy, got:\n%s", se)
	}

	so, se = mustSplit(t, "epic", "ls", "--all-repos")
	if !strings.Contains(so, "demo epic") || !strings.Contains(so, "other epic") {
		t.Errorf("--all-repos should list the whole board:\n%s", so)
	}
	if strings.Contains(se, "hidden") {
		t.Errorf("--all-repos must not re-hint, stderr:\n%s", se)
	}
}

// epic ls -l follows the task reads' OR semantics (comma-separated or
// repeated); the old single-token match silently dropped the second value.
func TestEpicLs_LabelCommaOR(t *testing.T) {
	initStore(t)
	mustRun(t, "epic", "add", "epic a", "-l", "aa")
	mustRun(t, "epic", "add", "epic b", "-l", "bb")
	mustRun(t, "epic", "add", "epic c", "-l", "cc")

	so, _ := mustSplit(t, "epic", "ls", "-l", "aa,bb")
	if !strings.Contains(so, "epic a") || !strings.Contains(so, "epic b") {
		t.Errorf("-l aa,bb should OR both epics:\n%s", so)
	}
	if strings.Contains(so, "epic c") {
		t.Errorf("-l aa,bb must still filter:\n%s", so)
	}

	so, _ = mustSplit(t, "epic", "ls", "-l", "aa", "-l", "bb")
	if !strings.Contains(so, "epic a") || !strings.Contains(so, "epic b") {
		t.Errorf("repeated -l should union:\n%s", so)
	}
}

// elsewhereBoard is a scoped board (me/demo) whose term, otter, sits in every
// place a search can leave it: a task in scope, two in me/other (one labelled
// river), a draft, an archived task in each repo (the me/other one labelled
// river), and an epic in each repo (crate in me/demo; barge in me/other,
// labelled river).
func elsewhereBoard(t *testing.T) {
	t.Helper()
	a, board := pointerRepoLayout(t)
	add := func(on *app.App, title string, o app.AddOpts) string {
		t.Helper()
		tk, err := on.Add(title, o)
		if err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}
	// An epic's repos are its tasks': the first two tasks are what makes the
	// crate me/demo's and the barge me/other's.
	crate, barge := addEpic(t, "otter crate"), addEpic(t, "otter barge", "-l", "river")
	add(a, "otter demo", app.AddOpts{Epic: crate})
	add(board, "otter other one", app.AddOpts{Repos: []string{"me/other"}, Labels: []string{"river"}, Epic: barge})
	add(board, "otter other two", app.AddOpts{Repos: []string{"me/other"}})
	add(a, "otter draft", app.AddOpts{Draft: true})
	for _, o := range []app.AddOpts{{Repos: []string{"me/demo"}}, {Repos: []string{"me/other"}, Labels: []string{"river"}}} {
		id := add(board, "otter retired from "+o.Repos[0], o)
		mustRun(t, "done", id)
		mustRun(t, "archive", id, "--yes")
	}
}

// elsewhereScoped is the stderr of a scoped `search otter` on elsewhereBoard.
const elsewhereScoped = "note: 1 draft(s) hidden — furrow search -q is:draft --all-repos otter" + draftRepoRemedy + "\n" +
	"note: 2 task(s) outside me/demo hidden — furrow search --all-repos otter\n" +
	"note: 2 archived task(s) also match — furrow search --archived --all-repos otter\n" +
	"note: 2 epic(s) also match — furrow epic search --all-repos otter\n"

// A search counts on stderr the hits it left elsewhere (t-dn3g): the tasks the
// repo scope hid (drafts keep their own note), the other task store, and the
// epics, each on the whole board. The order is pinned with the notes that came
// before: drafts, scope, the -n cap, then the other stores.
func TestSearch_CountsHitsElsewhere(t *testing.T) {
	elsewhereBoard(t)
	const (
		drafts   = "note: 1 draft(s) hidden — furrow search -q is:draft --all-repos otter" + draftRepoRemedy + "\n"
		archived = "note: 2 archived task(s) also match — furrow search --archived --all-repos otter\n"
		epics    = "note: 2 epic(s) also match — furrow epic search --all-repos otter\n"
	)
	cases := []struct {
		name   string
		args   []string
		stdout []string // the titles the read lists
		stderr string
	}{
		{"scoped", []string{"search", "otter"}, []string{"otter demo"}, elsewhereScoped},
		{"the whole board", []string{"search", "otter", "--all-repos"},
			[]string{"otter demo", "otter other one", "otter other two", "otter draft"}, archived + epics},
		{"the archive, which notes the hot board", []string{"search", "otter", "--archived"}, []string{"otter retired from me/demo"},
			"note: 1 archived task(s) outside me/demo hidden — furrow search --archived --all-repos otter\n" +
				"note: 4 task(s) on the board also match — furrow search --all-repos otter\n" + epics},
		{"the scope count is uncapped", []string{"search", "otter", "-r", "me/other", "-n", "1"}, []string{"otter other one"},
			drafts + "note: 1 task(s) outside me/other hidden — furrow search --all-repos otter\n" + "note: showing 1 of 2 (-n)\n" + archived + epics},
		{"-l applies to every store", []string{"search", "otter", "-l", "river"}, nil,
			"note: 1 task(s) outside me/demo hidden — furrow search -l river --all-repos otter\n" +
				"note: 1 archived task(s) also match — furrow search -l river --archived --all-repos otter\n" +
				"note: 1 epic(s) also match — furrow epic search -l river --all-repos otter\n"},
		{"--lane narrows the archive and drops the epics", []string{"search", "otter", "--lane", "done"}, nil,
			"note: 2 archived task(s) also match — furrow search --lane done --archived --all-repos otter\n"},
		{"-q narrows the archive and drops the epics", []string{"search", "otter", "-q", "is:open"}, []string{"otter demo"},
			strings.Replace(drafts, "-q is:draft", "-q is:open -q is:draft", 1) +
				"note: 2 task(s) outside me/demo hidden — furrow search -q is:open --all-repos otter\n"},
		{"-e drops the epics", []string{"search", "otter", "-e", "crate"}, []string{"otter demo"}, ""},
		{"a term found nowhere", []string{"search", "zzqx"}, nil, ""},
	}
	for _, c := range cases {
		so, se := mustSplit(t, append([]string{"--json"}, c.args...)...)
		var rows []struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal([]byte(so), &rows); err != nil {
			t.Fatalf("%s: stdout is not a JSON array: %v\n%s", c.name, err, so)
		}
		var titles []string
		for _, r := range rows {
			titles = append(titles, r.Title)
		}
		slices.Sort(titles)
		want := slices.Clone(c.stdout)
		slices.Sort(want)
		if !slices.Equal(titles, want) {
			t.Errorf("%s: listed %q, want %q", c.name, titles, want)
		}
		if se != c.stderr {
			t.Errorf("%s: stderr\n%s\nwant\n%s", c.name, se, c.stderr)
		}
		if _, textErr := mustSplit(t, c.args...); textErr != se {
			t.Errorf("%s: the text view's stderr differs from --json's:\n%s", c.name, textErr)
		}
	}
}

// The counts read as a plain search reads and never walk a hit's matches: under
// --all-matches, a hit whose title holds the term is counted even when its body
// cannot be read, while the read that walks that body fails.
func TestSearch_CountsSkipTheMatchWalk(t *testing.T) {
	cases := []struct {
		name, title, dir string
		walk             []string // the flags of the read that walks the broken body
	}{
		{"outside the scope", "otter other one", "bodies", []string{"--all-repos"}},
		{"in the archive", "otter retired from me/other", filepath.Join("archive", "bodies"), []string{"--all-repos", "--archived"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			elsewhereBoard(t)
			so, _ := mustSplit(t, append([]string{"--json", "search", "otter"}, c.walk...)...)
			var rows []struct{ ID, Title string }
			if err := json.Unmarshal([]byte(so), &rows); err != nil {
				t.Fatal(err)
			}
			id := ""
			for _, r := range rows {
				if r.Title == c.title {
					id = r.ID
				}
			}
			bo, _ := mustSplit(t, "--json", "board")
			var b struct{ Store string }
			if err := json.Unmarshal([]byte(bo), &b); err != nil || id == "" || b.Store == "" {
				t.Fatalf("no id for %q or no store (%v):\n%s\n%s", c.title, err, so, bo)
			}
			// A directory where the body file was: reading the body fails.
			body := filepath.Join(b.Store, c.dir, id+".md")
			if err := os.Remove(body); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(body, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, _, code := runSplit(t, append([]string{"search", "otter", "--all-matches"}, c.walk...)...); code == 0 {
				t.Fatal("the read that walks the broken body succeeded, so the fault is not live")
			}
			if _, se := mustSplit(t, "search", "otter", "--all-matches"); se != elsewhereScoped {
				t.Errorf("stderr\n%s\nwant\n%s", se, elsewhereScoped)
			}
		})
	}
}

// epic search counts the tasks that also hold its term, on the whole hot board
// under -l alone, after its own scope note and the -n cap note; -e names the
// epics the reader asks about, so it drops the count.
func TestEpicSearch_CountsTaskHits(t *testing.T) {
	elsewhereBoard(t)
	cases := []struct {
		name   string
		args   []string
		stderr string
	}{
		{"scoped", []string{"epic", "search", "otter"},
			"note: 1 epic(s) outside me/demo hidden — furrow epic search --all-repos otter\n" +
				"note: 4 task(s) also match — furrow search --all-repos otter\n"},
		{"the cap note comes first", []string{"epic", "search", "otter", "--all-repos", "-n", "1"},
			"note: showing 1 of 2 (-n)\n" +
				"note: 4 task(s) also match — furrow search --all-repos otter\n"},
		{"-l applies to the tasks", []string{"epic", "search", "otter", "-l", "river"},
			"note: 1 epic(s) outside me/demo hidden — furrow epic search -l river --all-repos otter\n" +
				"note: 1 task(s) also match — furrow search -l river --all-repos otter\n"},
		{"-e drops the count", []string{"epic", "search", "otter", "-e", "crate"}, ""},
		{"a term found nowhere", []string{"epic", "search", "zzqx"}, ""},
	}
	for _, c := range cases {
		if _, se := mustSplit(t, c.args...); se != c.stderr {
			t.Errorf("%s: stderr\n%s\nwant\n%s", c.name, se, c.stderr)
		}
	}
}
