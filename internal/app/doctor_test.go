package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

func findProblems(r *DoctorReport, code string) []int {
	var idx []int
	for i, p := range r.Problems {
		if p.Code == code {
			idx = append(idx, i)
		}
	}
	return idx
}

// mustDoctor runs Doctor with the given cwd/dirs, failing the test on the
// reserved environment error (never an unhealthy machine).
func mustDoctor(t *testing.T, cwd string, dirs ...string) *DoctorReport {
	t.Helper()
	r, err := Doctor(context.Background(), cwd, dirs)
	if err != nil {
		t.Fatalf("Doctor must report, not fail: %v", err)
	}
	return r
}

func TestDoctorHealthyMachine(t *testing.T) {
	// House layout: scope = the org dir, the board in a child checkout, other
	// checkouts as siblings.
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	checkout := filepath.Join(scope, "repo1")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))

	r := mustDoctor(t, checkout)
	if !r.Healthy {
		t.Fatalf("a healthy machine must report Healthy; problems: %+v", r.Problems)
	}
	if len(r.Boards) != 1 || !r.Boards[0].Exists || !r.Boards[0].Writable {
		t.Fatalf("boards = %+v, want one existing writable entry", r.Boards)
	}
	if r.Boards[0].Git.State != GitNotARepo {
		t.Errorf("a board outside git must probe %q, got %q", GitNotARepo, r.Boards[0].Git.State)
	}
	if len(r.Resolutions) != 1 {
		t.Fatalf("resolutions = %+v, want the cwd probe alone", r.Resolutions)
	}
	cw := r.Resolutions[0]
	if cw.Asserted || !cw.Resolved || cw.Source != "user-config" || cw.Store != board {
		t.Errorf("cwd probe = %+v, want unasserted user-config resolution to %s", cw, board)
	}
	// The board's own checkout is visible as INFO — seen, but never unhealthy.
	shadows := findProblems(r, "scope-shadowed")
	if len(shadows) != 1 {
		t.Fatalf("want exactly one scope-shadowed info (the board's own checkout), got %+v", r.Problems)
	}
	p := r.Problems[shadows[0]]
	if p.Severity != SevInfo || !strings.Contains(p.Msg, "board's own") {
		t.Errorf("own-checkout shadow must be info with the scope-less-reads phrasing: %+v", p)
	}
}

// The 2026-07-16 company-PC hole: furrow installed, the board even on disk,
// but no [[board]] in the user config — every use is a bare exit 2 that names
// nothing. Doctor must name it and hand over the concrete fix.
func TestDoctorNoBoardsIsTheDiagnosis(t *testing.T) {
	testutil.UserConfig(t, "# no boards\n")

	r := mustDoctor(t, t.TempDir())
	if r.Healthy {
		t.Fatal("a machine with no usable [[board]] must be unhealthy")
	}
	hits := findProblems(r, "no-boards")
	if len(hits) != 1 {
		t.Fatalf("want a no-boards finding, got %+v", r.Problems)
	}
	p := r.Problems[hits[0]]
	if p.Severity != "warn" || !strings.Contains(p.Msg, "furrow config init") || !strings.Contains(p.Msg, "scopes") {
		t.Errorf("the finding must carry the concrete fix (config init + a [[board]] with scopes): %+v", p)
	}

	// Entirely-missing config file: same finding, and the message says so.
	testutil.ConfigHome(t)
	r = mustDoctor(t, t.TempDir())
	hits = findProblems(r, "no-boards")
	if len(hits) != 1 || !strings.Contains(r.Problems[hits[0]].Msg, "does not exist") {
		t.Errorf("a missing config file must be named in the finding: %+v", r.Problems)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorBoardAndScopeExistence(t *testing.T) {
	root := t.TempDir()
	missingBoard := filepath.Join(root, "nowhere", DirName)
	liveScope := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(liveScope, "projects"))
	deadScope := filepath.Join(root, "gone")
	testutil.UserConfig(t,
		testutil.BoardEntry(board, "auto", liveScope, deadScope)+
			testutil.BoardEntry(missingBoard, "auto", liveScope))

	r := mustDoctor(t, "")
	if r.Healthy {
		t.Fatal("missing board/scope must be unhealthy")
	}
	if n := findProblems(r, "board-missing"); len(n) != 1 || r.Problems[n[0]].ID != missingBoard {
		t.Errorf("want board-missing on %s, got %+v", missingBoard, r.Problems)
	}
	if n := findProblems(r, "scope-missing"); len(n) != 1 || r.Problems[n[0]].ID != deadScope {
		t.Errorf("want scope-missing on %s, got %+v", deadScope, r.Problems)
	}
	// The dead board keeps its git column honest: nothing was probed.
	if r.Boards[1].Git.State != GitUnprobed {
		t.Errorf("a board not on disk must stay %q, got %q", GitUnprobed, r.Boards[1].Git.State)
	}
	// Errors sort before warns before infos.
	if r.Problems[0].Code != "board-missing" {
		t.Errorf("errors must sort first, got %+v", r.Problems)
	}
}

// Each configured board reports what was read and never a guess: the repo as
// declared, the scopes resolved, the vocabulary and schema triple of a board
// that opened, and an EMPTY vocabulary beside an unreadable triple for one that
// is not there. An entry with no scopes clamps away as a finding.
func TestDoctorBoardEntriesReportWhatTheyRead(t *testing.T) {
	boardParent := t.TempDir()
	real := mustInitBoard(t, boardParent)
	missing := filepath.Join(t.TempDir(), "nowhere", DirName)
	testutil.UserConfig(t,
		testutil.BoardEntry(real, "auto", boardParent)+
			"\n"+testutil.BoardEntry(missing, "owner/repo", "/somewhere")+
			"\n[[board]]\npath = \"/dropped/no/scopes\"\n")

	r := mustDoctor(t, t.TempDir())
	if len(r.Boards) != 2 {
		t.Fatalf("boards = %d entries, want 2 (the scope-less one clamps away): %+v", len(r.Boards), r.Boards)
	}
	live, dead := r.Boards[0], r.Boards[1]
	if live.Store != real || !live.Exists {
		t.Errorf("live entry: store=%q exists=%t, want %q/true", live.Store, live.Exists, real)
	}
	if live.Repo != "auto" {
		t.Errorf("repo must stay DECLARED (%q), never resolved", live.Repo)
	}
	if len(live.Scopes) != 1 || live.Scopes[0] != boardParent {
		t.Errorf("scopes = %v, want [%s]", live.Scopes, boardParent)
	}
	if len(live.Lanes) == 0 || live.SchemaState != SchemaCurrent || !live.Writable {
		t.Errorf("live entry must carry the board's vocabulary and a current schema triple: %+v", live.BoardEntry)
	}

	if dead.Store != missing || dead.Exists {
		t.Errorf("missing entry: store=%q exists=%t, want %q/false", dead.Store, dead.Exists, missing)
	}
	if dead.Repo != "owner/repo" {
		t.Errorf("the declared repo must survive on a missing board: %+v", dead.BoardEntry)
	}
	if dead.Lanes == nil || len(dead.Lanes) != 0 {
		t.Errorf("a board that was never opened reports an EMPTY (not nil, not default) vocabulary: %#v", dead.Lanes)
	}
	if dead.SchemaState != SchemaUnreadable || dead.Writable || dead.SchemaVersion != 0 {
		t.Errorf("missing board triple = %+v, want {0, unreadable, false}", dead.SchemaTriple)
	}

	clamped := false
	for _, n := range findProblems(r, "global-config-clamp") {
		clamped = clamped || strings.Contains(r.Problems[n].Msg, "/dropped/no/scopes")
	}
	if !clamped {
		t.Errorf("the clamped entry must surface as a global-config-clamp finding, got %+v", r.Problems)
	}
}

// A board that cannot be read says which file stopped it. Whichever of the two
// it was, doctor blamed "config.toml or meta.json" and sent the operator to the
// git history, over a line that every other command names (t-v66x).
func TestDoctorUnreadableBoardNamesTheCause(t *testing.T) {
	for name, c := range map[string]struct{ file, text, want, not string }{
		"config.toml":          {"config.toml", "[lanes]\n\n[[epic]]\n", "config.toml:3: [[epic]] is an array of tables, but epic is one table; write [epic]", "meta.json"},
		"meta.json":            {"meta.json", "{", "— meta.json is unreadable: ", "config.toml"},
		"meta.json, archive's": {"archive/meta.json", "{", "archive store: meta.json is unreadable: ", "config.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			scope := t.TempDir()
			board := mustInitBoard(t, filepath.Join(scope, "projects"))
			path := filepath.Join(board, c.file)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(c.text), 0o644); err != nil {
				t.Fatal(err)
			}
			testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))

			r := mustDoctor(t, "")
			n := findProblems(r, "board-unreadable")
			if len(n) != 1 || r.Problems[n[0]].Severity != "error" || r.Problems[n[0]].ID != board {
				t.Fatalf("want one board-unreadable error on %s, got %+v", board, r.Problems)
			}
			if msg := r.Problems[n[0]].Msg; !strings.Contains(msg, c.want) || strings.Contains(msg, c.not) {
				t.Errorf("message = %q\nwant it to say %q and nothing of %s", msg, c.want, c.not)
			}
		})
	}
}

// The finding is the probe's own answer, not a second look at the board: a file
// mended between the two left a row that said unreadable with no problem beside
// it (t-mh2d).
func TestDoctorKeepsTheCauseTheProbeSaw(t *testing.T) {
	board := mustInitBoard(t, t.TempDir())
	meta := filepath.Join(board, "meta.json")
	good, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, meta, "{")
	db := DoctorBoard{BoardEntry: probeBoardEntry(board, []string{}, config.GlobalBoard{}, isDir)}
	writeFile(t, meta, string(good))

	ps := doctorBoardProblems(context.Background(), &db, "config.toml")
	if n := findProblems(&DoctorReport{Problems: ps}, "board-unreadable"); len(n) != 1 || !strings.Contains(ps[n[0]].Msg, "meta.json is unreadable") {
		t.Errorf("state %q with problems %+v, want one board-unreadable with the cause", db.SchemaState, ps)
	}
}

// One shard that does not parse fails every read that loads it, and doctor
// looked at meta.json alone and called the board healthy (t-mh2d). The finding
// carries the read's own error, so it names the file.
func TestDoctorReportsAShardThatDoesNotLoad(t *testing.T) {
	scope := t.TempDir()
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	a, err := openAt(board)
	if err != nil {
		t.Fatal(err)
	}
	epic, err := a.EpicAdd("epic", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	live, err := a.Add("live", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	aged, err := a.Add("aged", AddOpts{Lane: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ArchiveIDs([]string{aged.ID}, false); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(board, "", scope))
	if r := mustDoctor(t, ""); !r.Healthy {
		t.Fatalf("precondition: a board whose shards load is healthy: %+v", r.Problems)
	}

	for _, file := range []string{"tasks/" + live.ID + ".json", "epics/" + epic.ID + ".json", "archive/tasks/" + aged.ID + ".json"} {
		path := filepath.Join(board, file)
		good, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "<<<<<<< HEAD\n"+string(good))
		r := mustDoctor(t, "")
		n := findProblems(r, "board-unreadable")
		if r.Healthy || len(n) != 1 || r.Problems[n[0]].Severity != "error" || r.Problems[n[0]].ID != board || !strings.Contains(r.Problems[n[0]].Msg, "— "+file+": ") {
			t.Errorf("%s broken: healthy = %t, problems = %+v; want one board-unreadable error naming the file", file, r.Healthy, r.Problems)
		}
		writeFile(t, path, string(good))
	}
}

// A [[board]] repo that every command ignores with a warning is a problem here
// too. doctor called the machine healthy (t-v66x).
func TestDoctorFlagsABoardRepoThatIsIgnored(t *testing.T) {
	scope := t.TempDir()
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	for repo, bad := range map[string]bool{"nope": true, "a/b/c": true, "AUTO": true, "auto": false, "": false, "o/r": false} {
		testutil.UserConfig(t, testutil.BoardEntry(board, repo, scope))
		r := mustDoctor(t, "")
		n := findProblems(r, "global-config-clamp")
		if (len(n) == 1) != bad || r.Healthy == bad {
			t.Errorf("repo %q: healthy = %t, problems = %+v; want a finding: %t", repo, r.Healthy, r.Problems, bad)
			continue
		}
		if bad && !strings.Contains(r.Problems[n[0]].Msg, "repo \""+repo+"\"") {
			t.Errorf("the finding must quote the repo %q: %q", repo, r.Problems[n[0]].Msg)
		}
		// The file and the line of the key, as a warning about a type has them.
		if bad && !strings.Contains(r.Problems[n[0]].Msg, "config.toml:4: repo") {
			t.Errorf("the finding must name the line of repo: %q", r.Problems[n[0]].Msg)
		}
	}
}

func TestDoctorSchemaOutdatedWarns(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	// An older layout: the version gate makes it read-only for this binary.
	if err := os.WriteFile(filepath.Join(board, "meta.json"), []byte("{\n  \"schema_version\": 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))

	r := mustDoctor(t, "")
	if n := findProblems(r, "schema-outdated"); len(n) != 1 || !strings.Contains(r.Problems[n[0]].Msg, "furrow upgrade") {
		t.Errorf("an outdated board must warn toward `furrow upgrade`: %+v", r.Problems)
	}
	if r.Healthy {
		t.Error("schema-outdated is a warn, so the machine is not healthy")
	}
}

func TestDoctorAssertedDirMustResolve(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	inside := filepath.Join(scope, "repo1")
	outside := filepath.Join(root, "elsewhere")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))

	// cwd OUTSIDE every scope is informational — never a problem on its own.
	r := mustDoctor(t, outside)
	if len(findProblems(r, "dir-unresolved")) != 0 {
		t.Errorf("an unresolved cwd must not be a problem: %+v", r.Problems)
	}
	if r.Resolutions[0].Resolved {
		t.Errorf("cwd probe must still report unresolved: %+v", r.Resolutions[0])
	}

	// The same dir ASSERTED is the problem, with the fix in hand.
	r = mustDoctor(t, inside, inside, outside)
	n := findProblems(r, "dir-unresolved")
	if len(n) != 1 || r.Problems[n[0]].ID != outside {
		t.Fatalf("want dir-unresolved on %s, got %+v", outside, r.Problems)
	}
	if !strings.Contains(r.Problems[n[0]].Msg, "scopes") {
		t.Errorf("the finding must point at adding a scope: %+v", r.Problems[n[0]])
	}
	if len(r.Resolutions) != 3 { // cwd + 2 asserted
		t.Fatalf("resolutions = %+v, want cwd + both asserted dirs", r.Resolutions)
	}
	if !r.Resolutions[1].Asserted || !r.Resolutions[1].Resolved {
		t.Errorf("the in-scope asserted dir must resolve: %+v", r.Resolutions[1])
	}
}

// A pointer that leads to no board fails every command below it, so it is a
// problem at cwd too, where "no board" is otherwise a fact: doctor printed `ok`
// there, and called the pointer one "redirecting elsewhere" (t-mh2d). It is one
// finding where the cwd probe and the scope scan meet the same directory, and
// none while FURROW_DIR answers for every directory.
func TestDoctorReportsAPointerThatLeadsNowhere(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	broken := filepath.Join(scope, "repo1")
	sub := filepath.Join(broken, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(broken, PointerName)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", scope))

	for text, want := range map[string]string{
		"board = \"../projects/.furrow\"\nboard = 1\n": PointerName + ":2: ",
		"board = \"../gone/.furrow\"\n":                filepath.Join(scope, "gone", DirName),
	} {
		writeFile(t, pointer, text)
		for cwd, ids := range map[string][]string{broken: {broken}, sub: {broken, sub}, root: {broken}} {
			r := mustDoctor(t, cwd)
			n := findProblems(r, "dir-unresolved")
			var got []string
			for _, i := range n {
				got = append(got, r.Problems[i].ID)
				if r.Problems[i].Severity != "error" || !strings.Contains(r.Problems[i].Msg, want) {
					t.Errorf("cwd %s, pointer %q: %+v, want an error saying %q", cwd, text, r.Problems[i], want)
				}
			}
			if r.Healthy || !slices.Equal(got, ids) {
				t.Errorf("cwd %s, pointer %q: healthy = %t, dir-unresolved on %v, want it on %v", cwd, text, r.Healthy, got, ids)
			}
			for _, i := range findProblems(r, "scope-shadowed") {
				if r.Problems[i].ID == broken {
					t.Errorf("a pointer that leads nowhere redirects nowhere: %+v", r.Problems[i])
				}
			}
		}
	}
	t.Setenv(EnvDir, board)
	if r := mustDoctor(t, broken); !r.Healthy {
		t.Errorf("FURROW_DIR answers there, so nothing is broken: %+v", r.Problems)
	}
}

// Every message that calls an entry `[[board]] #N` counts the entries of the
// file, not the ones that are left after a mistake drops one (t-mh2d).
func TestDoctorNumbersBoardEntriesAsTheFileDoes(t *testing.T) {
	scope := t.TempDir()
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	entry := testutil.BoardEntry(board, "", scope)
	testutil.UserConfig(t, "[[board]]\nscopes = [\"/x\"]\n\n"+entry+entry)

	r := mustDoctor(t, "")
	if n := findProblems(r, "board-duplicate-path"); len(n) != 1 || !strings.Contains(r.Problems[n[0]].Msg, "entries #2, #3 all") {
		t.Errorf("want board-duplicate-path naming #2 and #3, got %+v", r.Problems)
	}
}

func TestDoctorShadowOptOutCheckout(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	// A sibling checkout with its OWN repo-local board: nearest wins there.
	mustInitBoard(t, filepath.Join(scope, "loner"))
	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))

	r := mustDoctor(t, "")
	var optOut bool
	for _, i := range findProblems(r, "scope-shadowed") {
		p := r.Problems[i]
		if p.ID == filepath.Join(scope, "loner") {
			optOut = true
			if p.Severity != SevInfo || !strings.Contains(p.Msg, "nearest wins") {
				t.Errorf("opt-out shadow must be info with the nearest-wins phrasing: %+v", p)
			}
		}
	}
	if !optOut {
		t.Fatalf("the loner checkout's local .furrow must surface: %+v", r.Problems)
	}
	if !r.Healthy {
		t.Errorf("shadows are info — they must not redden the machine: %+v", r.Problems)
	}
}

func TestDoctorEnvOverrides(t *testing.T) {
	testutil.UserConfig(t, "")

	// A broken override is the loudest possible misconfiguration: every furrow
	// command on the machine fails.
	t.Setenv(EnvDir, filepath.Join(t.TempDir(), "nope"))
	r := mustDoctor(t, "")
	if n := findProblems(r, "env-override-broken"); len(n) != 1 || r.Problems[n[0]].ID != EnvDir {
		t.Fatalf("want env-override-broken on %s, got %+v", EnvDir, r.Problems)
	}
	if r.Healthy {
		t.Error("a broken env override must be unhealthy")
	}
	// It answers nothing, and an empty config is what unsetting it leads to.
	if n := findProblems(r, "no-boards"); len(n) != 1 || r.Problems[n[0]].Severity != core.SevWarn {
		t.Errorf("a broken FURROW_DIR keeps the no-boards warn: %+v", r.Problems)
	}

	// A working override is deliberate setup: INFO, so it never reddens, but it
	// must be said — it shadows every configured board.
	board := mustInitBoard(t, t.TempDir())
	t.Setenv(EnvDir, board)
	r = mustDoctor(t, "")
	if n := findProblems(r, "env-override"); len(n) != 1 || r.Problems[n[0]].Severity != SevInfo {
		t.Fatalf("want one env-override info, got %+v", r.Problems)
	}
	// Every invocation resolves to it, so no [[board]] is missing: a note, and a
	// CI job whose whole setup is FURROW_DIR passes (t-ayjw).
	if n := findProblems(r, "no-boards"); len(n) != 1 || r.Problems[n[0]].Severity != SevInfo || !r.Healthy {
		t.Errorf("no-boards must be info under a working FURROW_DIR, and the report healthy: %+v", r.Problems)
	}
}

// FURROW_BOARD substitutes for a configured [[board]] (it IS a board), so
// no-boards must NOT fire — unlike FURROW_DIR, which bypasses boards entirely
// and leaves it a note.
func TestDoctorEnvBoardSuppressesNoBoards(t *testing.T) {
	testutil.UserConfig(t, "")
	board := mustInitBoard(t, filepath.Join(t.TempDir(), "projects"))
	t.Setenv(EnvBoard, board)

	r := mustDoctor(t, "")
	if len(findProblems(r, "no-boards")) != 0 {
		t.Errorf("FURROW_BOARD supplies the board — no-boards must not fire: %+v", r.Problems)
	}
	if n := findProblems(r, "env-override"); len(n) != 1 {
		t.Errorf("the override itself must still be visible: %+v", r.Problems)
	}
}

// Outside FURROW_BOARD's derived scope doctor said "every invocation resolves
// there" beside its own `cwd -> (no board)`, and an asserted dir's remedy was a
// config-file scope that is never read while the override is set — with that
// scope already declared (t-xr78).
func TestDoctorEnvBoardOutsideItsScope(t *testing.T) {
	t.Setenv(EnvDir, "")
	root := t.TempDir()
	org := filepath.Join(root, "org")
	board := mustInitBoard(t, filepath.Join(org, "projects"))
	other := filepath.Join(root, "other")
	outside := filepath.Join(other, "repoX")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", other))
	t.Setenv(EnvBoard, board)

	r := mustDoctor(t, outside, outside)
	n := findProblems(r, "env-override")
	if len(n) != 1 {
		t.Fatalf("want one env-override, got %+v", r.Problems)
	}
	if msg := r.Problems[n[0]].Msg; strings.Contains(msg, "every invocation") || !strings.Contains(msg, `"`+org+`"`) {
		t.Errorf("env-override must name FURROW_BOARD's one scope, not claim every invocation: %s", msg)
	}
	n = findProblems(r, "dir-unresolved")
	if len(n) != 1 {
		t.Fatalf("want dir-unresolved on the asserted dir, got %+v", r.Problems)
	}
	msg := r.Problems[n[0]].Msg
	for _, want := range []string{`"` + org + `"`, `FURROW_DIR="` + board + `"`, "unset FURROW_BOARD"} {
		if !strings.Contains(msg, want) {
			t.Errorf("dir-unresolved must name %s, got: %s", want, msg)
		}
	}
	if strings.Contains(msg, "board's scopes in") {
		t.Errorf("dir-unresolved must not send the operator to a config file that is not read: %s", msg)
	}
	if strings.Contains(msg, "cd into") {
		t.Errorf("a cd cannot make an asserted dir resolve — no cd exit: %s", msg)
	}
}

// Each doctor line about FURROW_BOARD must match what discovery does in that
// state (t-xr78 review): an asserted dir INSIDE the scope that fails for another
// reason names that reason, not the scope; FURROW_DIR outranks the override; a
// "~/…" value is judged by the gate's resolver, not a raw stat; and a broken
// override fails only what falls through to it.
func TestDoctorEnvBoardLinesMatchDiscovery(t *testing.T) {
	testutil.UserConfig(t, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	org := filepath.Join(home, "hb", "org")
	board := mustInitBoard(t, filepath.Join(org, "projects"))
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, board)

	repoP := filepath.Join(org, "repoP")
	if err := os.MkdirAll(repoP, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoP, PointerName), []byte("board = \"../gone/.furrow\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := mustDoctor(t, "", repoP)
	if n := findProblems(r, "dir-unresolved"); len(n) != 1 || strings.Contains(r.Problems[n[0]].Msg, "outside") || !strings.Contains(r.Problems[n[0]].Msg, PointerName) {
		t.Errorf("a broken pointer inside the scope must be named as the cause: %+v", r.Problems)
	}

	envLine := func(r *DoctorReport) core.Problem {
		t.Helper()
		for _, p := range r.Problems {
			if p.ID == EnvBoard {
				return p
			}
		}
		t.Fatalf("no FURROW_BOARD line: %+v", r.Problems)
		return core.Problem{}
	}

	t.Setenv(EnvBoard, "~/hb/org/projects/.furrow")
	if p := envLine(mustDoctor(t, "")); p.Code != "env-override" {
		t.Errorf("a ~/ value discovery resolves must not read as broken: %+v", p)
	}

	t.Setenv(EnvDir, board)
	r = mustDoctor(t, "")
	if p := envLine(r); p.Code != "env-override" || !strings.Contains(p.Msg, "has no effect") {
		t.Errorf("with FURROW_DIR set the override has no effect and must say so: %+v", p)
	}
	// An override with no effect substitutes for no [[board]] either.
	if len(findProblems(r, "no-boards")) != 1 {
		t.Errorf("FURROW_BOARD outranked by FURROW_DIR must not suppress no-boards: %+v", r.Problems)
	}

	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, filepath.Join(org, "gone", DirName))
	if p := envLine(mustDoctor(t, "")); p.Code != "env-override-broken" || strings.Contains(p.Msg, "every furrow command") || !strings.Contains(p.Msg, "falls through to it") {
		t.Errorf("a broken override fails what falls through to it, not every command: %+v", p)
	}
}

func TestDoctorGlobalConfigUnreadable(t *testing.T) {
	testutil.UserConfig(t, "not [ toml")

	r := mustDoctor(t, "")
	if n := findProblems(r, "global-config-unreadable"); len(n) != 1 || r.Problems[n[0]].Severity != "error" {
		t.Fatalf("want a global-config-unreadable error, got %+v", r.Problems)
	}
	if r.Healthy {
		t.Error("an unparseable config must be unhealthy")
	}
}

// The git column: a board clone that is behind its upstream (as of its last
// fetch) warns toward `furrow sync`; unpushed local commits warn the same way.
func TestDoctorGitAheadBehind(t *testing.T) {
	git, cloneA, cloneB := setupClones(t)

	// cloneA moves the board and pushes; cloneB fetches WITHOUT rebasing, then
	// commits its own change without pushing — ahead 1, behind 1.
	a := openBoard(t, cloneA)
	if _, err := a.Add("from A", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "a")
	gittest.RunGit(t, git, cloneA, "push", "-q")

	b := openBoard(t, cloneB)
	if _, err := b.Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "b")
	gittest.RunGit(t, git, cloneB, "fetch", "-q")

	boardB := filepath.Join(cloneB, DirName)
	testutil.UserConfig(t, testutil.BoardEntry(boardB, "auto", filepath.Dir(cloneB)))

	r := mustDoctor(t, "")
	if len(r.Boards) != 1 {
		t.Fatalf("boards = %+v", r.Boards)
	}
	g := r.Boards[0].Git
	if g.State != GitOK || g.Ahead != 1 || g.Behind != 1 {
		t.Fatalf("git = %+v, want {ok 1 1}", g)
	}
	if len(findProblems(r, "board-behind")) != 1 || len(findProblems(r, "board-ahead")) != 1 {
		t.Errorf("want board-behind and board-ahead warns, got %+v", r.Problems)
	}
	for _, i := range findProblems(r, "board-behind") {
		if !strings.Contains(r.Problems[i].Msg, "furrow sync") {
			t.Errorf("the fix is `furrow sync`: %+v", r.Problems[i])
		}
	}
}

// A board whose repo has not been pushed yet — no commits, or a clone of an
// empty remote — has no upstream. Doctor compared against `@{u}` without
// asking whether there was a commit, git answered in a wording that was not
// classified, and the column said `unavailable`: "git could not be probed",
// for a board that is merely new (t-g0s9).
func TestDoctorGitNotPushedYetIsNoUpstreamNotUnavailable(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	for _, c := range []struct {
		name  string
		setup func(dir string)
	}{
		{"git init, no commit", func(dir string) { gittest.RunGit(t, git, dir, "init", "-q", "-b", "main") }},
		{"a clone of an empty remote", func(dir string) { gittest.RunGit(t, git, filepath.Dir(dir), "clone", "-q", origin, dir) }},
		{"a clone of an empty remote with a commit", func(dir string) {
			gittest.RunGit(t, git, filepath.Dir(dir), "clone", "-q", origin, dir)
			gittest.RunGit(t, git, dir, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "-m", "first")
		}},
	} {
		dir := filepath.Join(t.TempDir(), "board")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		c.setup(dir)
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
		testutil.UserConfig(t, testutil.BoardEntry(filepath.Join(dir, DirName), "auto", filepath.Dir(dir)))
		r := mustDoctor(t, "")
		if len(r.Boards) != 1 || r.Boards[0].Git.State != GitNoUpstream {
			t.Errorf("%s: git = %+v, want state %q", c.name, r.Boards, GitNoUpstream)
		}
	}
}

// The board the invocation actually resolves to — FURROW_DIR, or a repo-local
// .furrow at cwd — is probed FIRST, whether or not a [[board]] names it, and
// its findings carry ITS path. Doctor used to enumerate the user config's
// entries only, so a FURROW_DIR board was never diagnosed and another board's
// unnamed "schema v9" row read as the operator's own (t-b3dq).
func TestDoctorProbesTheResolvedBoardFirst(t *testing.T) {
	testutil.UserConfig(t, "")

	envBoard := mustInitBoard(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(envBoard, "meta.json"), []byte("{\n  \"schema_version\": 9\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvDir, envBoard)
	r := mustDoctor(t, "")
	if len(r.Boards) == 0 || r.Boards[0].Store != envBoard {
		t.Fatalf("the FURROW_DIR board must be boards[0], got %+v", r.Boards)
	}
	if r.Boards[0].SchemaState != SchemaOutdated {
		t.Errorf("boards[0] schema state = %q, want outdated", r.Boards[0].SchemaState)
	}
	n := findProblems(r, "schema-outdated")
	if len(n) != 1 || r.Problems[n[0]].ID != envBoard {
		t.Errorf("schema-outdated must be about the resolved board: %+v", r.Problems)
	}

	// A repo-local board at cwd, with FURROW_DIR unset: same rule.
	t.Setenv(EnvDir, "")
	dir := t.TempDir()
	local := mustInitBoard(t, dir)
	r = mustDoctor(t, dir)
	if len(r.Boards) == 0 || r.Boards[0].Store != local {
		t.Fatalf("the repo-local board at cwd must be boards[0], got %+v", r.Boards)
	}
	if len(findProblems(r, "schema-outdated")) != 0 {
		t.Errorf("a current board must not warn schema-outdated: %+v", r.Problems)
	}
}

// t-nkeh (A8): a machine with no [[board]] is a problem only for a directory
// the walk does not answer. Where the cwd resolves by its own .furrow or by a
// pointer — the README's Quickstart board — the same fact is info and the
// machine is healthy; the finding keeps its code and no longer hands out the
// central-board fix as if something were broken.
func TestDoctorNoBoardsIsInfoWhereTheWalkAnswers(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	testutil.ConfigHome(t)
	repo := filepath.Join(t.TempDir(), "app")
	store := mustInitBoard(t, repo)

	check := func(t *testing.T, r *DoctorReport, source string) {
		t.Helper()
		hits := findProblems(r, "no-boards")
		if len(hits) != 1 {
			t.Fatalf("want one no-boards finding, got %+v", r.Problems)
		}
		p := r.Problems[hits[0]]
		if p.Severity != SevInfo || !r.Healthy {
			t.Errorf("no-boards must be info and the report healthy: healthy=%v %+v", r.Healthy, p)
		}
		if !strings.Contains(p.Msg, store) || !strings.Contains(p.Msg, "("+source+")") || strings.Contains(p.Msg, "run `furrow config init`") {
			t.Errorf("the note must name what resolved here and prescribe nothing: %s", p.Msg)
		}
	}
	t.Run("local", func(t *testing.T) { check(t, mustDoctor(t, repo), SourceLocal) })
	t.Run("a subdirectory", func(t *testing.T) {
		sub := filepath.Join(repo, "pkg")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, mustDoctor(t, sub), SourceLocal)
	})
	t.Run("pointer", func(t *testing.T) {
		sib := filepath.Join(filepath.Dir(repo), "sib")
		if err := os.MkdirAll(sib, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sib, PointerName), []byte("board = \""+store+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		check(t, mustDoctor(t, sib), SourcePointer)
	})
	t.Run("an asserted dir that resolves nowhere: the missing [[board]] is its cause, a warn", func(t *testing.T) {
		r := mustDoctor(t, repo, t.TempDir())
		hits := findProblems(r, "no-boards")
		if r.Healthy || len(findProblems(r, "dir-unresolved")) != 1 || len(hits) != 1 || r.Problems[hits[0]].Severity != core.SevWarn {
			t.Errorf("want dir-unresolved beside a warn no-boards: %+v", r.Problems)
		}
	})
	t.Run("an asserted dir that resolves by its pointer: still info", func(t *testing.T) {
		check(t, mustDoctor(t, repo, filepath.Join(filepath.Dir(repo), "sib")), SourceLocal)
	})
	t.Run("nothing resolves the cwd: still a warn", func(t *testing.T) {
		r := mustDoctor(t, t.TempDir())
		hits := findProblems(r, "no-boards")
		if len(hits) != 1 || r.Problems[hits[0]].Severity != core.SevWarn || r.Healthy {
			t.Errorf("a cwd with no board keeps the warn: %+v", r.Problems)
		}
	})
	t.Run("FURROW_DIR answers everywhere: info", func(t *testing.T) {
		t.Setenv(EnvDir, store)
		r := mustDoctor(t, t.TempDir())
		hits := findProblems(r, "no-boards")
		if len(hits) != 1 || r.Problems[hits[0]].Severity != SevInfo || !r.Healthy || !strings.Contains(r.Problems[hits[0]].Msg, EnvDir) {
			t.Errorf("want an info that names FURROW_DIR, in a healthy report: %+v", r.Problems)
		}
	})
}

// Which boards of a machine are standalone and which commit after each write:
// `furrow board` answers it for the cwd's board alone, so a [[board]] whose
// autocommit had landed under the entry before it was found only by a cd into
// each board (t-hbke). Every row answers what `board` answers there.
func TestDoctorSaysModeAndAutocommitOfEveryBoard(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	_, standalone := standaloneRepo(t, true)
	_, shared, _ := setupClones(t)
	unlisted := t.TempDir()
	mustInitBoard(t, unlisted)
	missing := filepath.Join(t.TempDir(), "gone")
	testutil.UserConfig(t, storeEntry(filepath.Join(standalone, DirName), standalone, true)+
		storeEntry(filepath.Join(shared, DirName), shared, false)+
		storeEntry(filepath.Join(missing, DirName), t.TempDir(), true))

	r := mustDoctor(t, unlisted)
	got := map[string]DoctorBoard{}
	for _, b := range r.Boards {
		got[filepath.Dir(b.Store)] = b
	}
	for _, c := range []struct {
		name, dir, mode string
		autocommit      bool
	}{
		{"standalone", standalone, config.ModeStandalone, true},
		{"shared", shared, config.ModeShared, false},
		{"no entry names it", unlisted, config.ModeShared, false},
		{"not on disk: the mode was not read, the user config was", missing, "", true},
	} {
		b, ok := got[c.dir]
		if !ok {
			t.Errorf("%s: no row for %s in %+v", c.name, c.dir, r.Boards)
			continue
		}
		if b.Mode != c.mode || b.AutoCommit != c.autocommit {
			t.Errorf("%s: mode %q, autocommit %t; want %q, %t", c.name, b.Mode, b.AutoCommit, c.mode, c.autocommit)
		}
		if !b.Exists {
			continue
		}
		if info := openBoard(t, c.dir).Board(); info.Mode != b.Mode || info.AutoCommit != b.AutoCommit {
			t.Errorf("%s: `board` there answers mode %q, autocommit %t; doctor %q, %t", c.name, info.Mode, info.AutoCommit, b.Mode, b.AutoCommit)
		}
	}
}

// The bodies no commit holds as they are now. On a standalone board the commits
// are the only backup, and doctor said nothing of a body edited by hand there
// (t-hbke). It is a count and never a finding: the machine stays healthy.
func TestDoctorCountsTheUncommittedBodies(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	git, dir := standaloneRepo(t, false)
	testutil.UserConfig(t, storeEntry(filepath.Join(dir, DirName), dir, true))
	add := func(title string) string {
		t.Helper()
		task, err := openBoard(t, dir).Add(title, AddOpts{Body: title + "\n"})
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	commit := func() {
		t.Helper()
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", "board")
	}
	want := func(when string, n int) {
		t.Helper()
		r := mustDoctor(t, dir)
		if len(r.Boards) != 1 || r.Boards[0].Git != (DoctorGit{State: GitNoUpstream, UncommittedBodies: n}) {
			t.Errorf("%s: boards = %+v, want one, %s with %d uncommitted bodies", when, r.Boards, GitNoUpstream, n)
		}
		if !r.Healthy {
			t.Errorf("%s: an uncommitted body is no problem: %+v", when, r.Problems)
		}
	}

	edited, removed := add("edited"), add("removed")
	want("before the first commit", 2)
	commit()
	want("all committed", 0)
	handEdit(t, dir, edited, "by hand\n")
	want("one edited by hand", 1)
	add("new")
	want("and one new", 2)
	if err := os.Remove(filepath.Join(dir, DirName, filepath.FromSlash(core.BodyPath(removed)))); err != nil {
		t.Fatal(err)
	}
	want("and one removed", 3)
	commit()
	writeFile(t, filepath.Join(dir, DirName, "bodies", "note.txt"), "no body\n")
	cfg := filepath.Join(dir, DirName, "config.toml")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, cfg, string(b)+"\n# edited\n")
	want("only files that are no body", 0)
	gittest.RunGit(t, git, dir, "rm", "-q", "--cached", DirName+"/"+core.BodyPath(edited))
	want("one taken out of the index and left on disk", 1)
}

// The standalone recipe without its `git init`: the code repo around the board
// ignores it, so git status has nothing to say of bodies that are in no commit.
func TestDoctorCountsTheBodiesOfABoardThatGitIgnores(t *testing.T) {
	git := gittest.GitOrSkip(t)
	code := t.TempDir()
	gittest.RunGit(t, git, code, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(code, ".git", "info", "exclude"), "board/\n")
	board := filepath.Join(code, "board")
	store := mustInitBoard(t, board)
	for _, title := range []string{"one", "two"} {
		if _, err := openBoard(t, board).Add(title, AddOpts{Body: title + "\n"}); err != nil {
			t.Fatal(err)
		}
	}
	testutil.UserConfig(t, storeEntry(store, code, true))

	r := mustDoctor(t, code)
	if len(r.Boards) != 1 || r.Boards[0].Git != (DoctorGit{State: GitNoUpstream, UncommittedBodies: 2}) {
		t.Errorf("boards = %+v, want one with 2 uncommitted bodies", r.Boards)
	}
}

// Where git cannot say what is uncommitted, the column says so instead of 0,
// and the finding about unpushed commits, which git could answer, stays.
func TestDoctorSaysWhenTheUncommittedBodiesCannotBeCounted(t *testing.T) {
	git, clone, _ := setupClones(t)
	if _, err := openBoard(t, clone).Add("unpushed", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "add", "-A")
	gittest.RunGit(t, git, clone, "commit", "-q", "-m", "unpushed")
	writeFile(t, filepath.Join(clone, ".git", "index"), "no index\n")
	testutil.UserConfig(t, testutil.BoardEntry(filepath.Join(clone, DirName), "", clone))

	r := mustDoctor(t, "")
	if len(r.Boards) != 1 || r.Boards[0].Git != (DoctorGit{State: GitUnavailable}) {
		t.Errorf("boards = %+v, want one whose git state is %q", r.Boards, GitUnavailable)
	}
	if len(findProblems(r, "board-ahead")) != 1 {
		t.Errorf("want the board-ahead finding still: %+v", r.Problems)
	}
}
