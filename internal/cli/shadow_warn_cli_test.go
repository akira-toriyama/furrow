package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// shadowedBoardLayout builds a central board configured with a [[board]] scope
// and chdirs INTO the board's own tree — the scope-shadowed layout, where
// discovery runs source=local and the [[board]]'s repo scope is lost.
func shadowedBoardLayout(t *testing.T) {
	t.Helper()
	t.Setenv(app.EnvBoard, "")
	t.Setenv(app.EnvDir, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	central := filepath.Join(scope, "projects")
	if _, err := initBoard(central); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(filepath.Join(central, app.DirName), "me/projects", scope))
	t.Chdir(central) // inside the board's own tree
}

// A bare add inside the board's own tree drafts — and now says so on stderr at
// the moment it happens (doctor's scope-shadowed finding, raised at the bite).
func TestAdd_ShadowedScopeWarnsOnDraft(t *testing.T) {
	shadowedBoardLayout(t)

	so, se := mustSplit(t, "add", "bare add here")
	if !strings.Contains(se, "drafted") || !strings.Contains(se, "scope-shadowed") {
		t.Errorf("stderr should carry the shadowed-draft warning, got:\n%s", se)
	}
	if strings.Contains(so, "drafted —") {
		t.Errorf("the warning must not leak into stdout:\n%s", so)
	}

	// An explicit --draft is a DELIBERATE draft: no warning.
	if _, se := mustSplit(t, "add", "--draft", "meant to be a draft"); strings.Contains(se, "drafted —") {
		t.Errorf("--draft must not warn, stderr:\n%s", se)
	}

	// An explicit -r attaches a repo — nothing drafted, nothing to warn about.
	if _, se := mustSplit(t, "add", "-r", "me/projects", "scoped by hand"); strings.Contains(se, "drafted —") {
		t.Errorf("-r must not warn, stderr:\n%s", se)
	}
}

// Outside any configured scope, a plain local board drafting is not the
// scope-shadowed layout: it gets the unscoped-board note, never this warning.
func TestAdd_PlainLocalBoardDoesNotWarn(t *testing.T) {
	t.Setenv(app.EnvBoard, "")
	t.Setenv(app.EnvDir, "")
	testutil.ConfigHome(t) // no [[board]] configured
	dir := t.TempDir()
	if _, err := initBoard(dir); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	_, se := mustSplit(t, "add", "classic repo-local task")
	if strings.Contains(se, "drafted —") {
		t.Errorf("classic local board must not warn, stderr:\n%s", se)
	}
}

// t-368k (A5): on a board no scope declaration reaches — a repo-local board
// with no default_repo — an add that drafts without --draft says so on
// stderr, with the config write that ends it and the per-task flag. It used to
// print `added <id>` alone; the first sign was `drafts: N` in `brief`.
func TestAdd_UnscopedBoardSaysItDrafted(t *testing.T) {
	t.Setenv(app.EnvBoard, "")
	t.Setenv(app.EnvDir, "")
	testutil.ConfigHome(t) // no [[board]] configured
	dir := t.TempDir()
	if _, err := initBoard(dir); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	const one = "note: added as a draft (no repo attached)"
	// The config key carries its condition: a clone of a board that backs
	// many repos opens as a repo-local board too.
	remedies := []string{"pass -r <owner/repo>", "where every task on this board belongs to one repo, `furrow config set default_repo <owner/repo>`"}

	so, se := mustSplit(t, "add", "bare")
	if !strings.Contains(se, one) || strings.Contains(so, "draft") {
		t.Errorf("a bare add must say on stderr alone that it drafted:\nstdout: %s\nstderr: %s", so, se)
	}
	for _, r := range remedies {
		if !strings.Contains(se, r) {
			t.Errorf("the note must name %q: %s", r, se)
		}
	}
	if _, se := mustSplit(t, "--json", "add", "bare, json"); !strings.Contains(se, one) {
		t.Errorf("--json keeps the note on stderr: %s", se)
	}
	if _, se, _ := runSplitIn(t, titleLines(t, "a", "b"), "add", "--batch", "-"); !strings.Contains(se, "note: 2 tasks added as drafts (no repo attached)") {
		t.Errorf("--batch counts its drafts once: %s", se)
	}
	batch := `{"title":"unasked"}` + "\n" + `{"title":"asked","draft":true}` + "\n" + `{"title":"scoped","repos":["me/x"]}` + "\n"
	if _, se, code := runSplitIn(t, batch, "add", "--batch", "-"); code != 0 || !strings.Contains(se, one) || strings.Contains(se, "tasks added as drafts") {
		t.Errorf("--batch counts only the lines that did not ask for a draft (exit %d): %s", code, se)
	}

	// Asked for, or not a draft: nothing to say.
	for _, args := range [][]string{{"add", "--draft", "meant"}, {"add", "-r", "me/x", "scoped"}} {
		if _, se := mustSplit(t, args...); strings.Contains(se, "draft") {
			t.Errorf("%v must not carry the note: %s", args, se)
		}
	}

	// Followed, the config remedy ends it — and the drafts made before it are
	// the ones the hidden-drafts note then says how to bring back.
	mustRun(t, "config", "set", "default_repo", "me/x")
	if _, se := mustSplit(t, "add", "now scoped"); strings.Contains(se, "draft") {
		t.Errorf("with a default_repo the add is scoped and silent: %s", se)
	}
	if _, se := mustSplit(t, "ls"); !strings.Contains(se, "draft(s) hidden — "+lsDraftsRemedy) || !strings.Contains(se, "furrow set <id> --add-repo <owner/repo>") {
		t.Errorf("the hidden-drafts note must name the write that gives a draft a repo: %s", se)
	}
}

// A declared scope's draft is said once: by the add's note where "auto" found
// no git repo (the config write it names works as printed), by the warning at
// open where the checkout has no usable origin, and not at all for `repo = ""`,
// the operator's own --draft.
func TestAdd_DeclaredScopeDraftIsSaidOnce(t *testing.T) {
	t.Setenv(app.EnvBoard, "")
	t.Setenv(app.EnvDir, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	if _, err := initBoard(filepath.Join(scope, "projects")); err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(scope, "projects", app.DirName)
	nogit := filepath.Join(scope, "nogit")
	if err := os.MkdirAll(nogit, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nogit)

	testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))
	note := "note: added as a draft (no repo attached): no git repo encloses " + nogit + " — pass -r <owner/repo> or "
	remedy := "`furrow config set --user --board " + board + " repo <owner/repo>`"
	so, se := mustSplit(t, "add", "auto found no git repo")
	if !strings.HasPrefix(se, note) || !strings.Contains(se, remedy) || strings.Count(se, "\n") != 1 || strings.Contains(so, "draft") {
		t.Errorf("one line on stderr says it drafted and how not to:\nstdout: %s\nstderr: %s", so, se)
	}
	if _, se, _ := runSplitIn(t, titleLines(t, "a", "b"), "add", "--batch", "-"); !strings.HasPrefix(se, "note: 2 tasks added as drafts (no repo attached): no git repo encloses") {
		t.Errorf("--batch counts its drafts once: %s", se)
	}
	for _, args := range [][]string{{"add", "--draft", "meant"}, {"add", "-r", "me/x", "scoped"}} {
		if _, se := mustSplit(t, args...); strings.Contains(se, "draft") {
			t.Errorf("%v drafts nothing unasked: %s", args, se)
		}
	}

	noOrigin := filepath.Join(scope, "fresh")
	if err := os.MkdirAll(filepath.Join(noOrigin, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(noOrigin)
	if _, se := mustSplit(t, "add", "auto failed in a checkout"); strings.Count(se, "draft") != 1 || !strings.Contains(se, "new tasks are drafts") {
		t.Errorf("a checkout with no origin says it once, at open: %s", se)
	}
	t.Chdir(nogit)

	mustRun(t, strings.Fields(strings.ReplaceAll(strings.Trim(remedy, "`"), "<owner/repo>", "me/x"))[1:]...)
	if _, se := mustSplit(t, "add", "now scoped"); strings.Contains(se, "draft") {
		t.Errorf("the printed config write ends it: %s", se)
	}

	testutil.UserConfig(t, testutil.BoardEntry(board, "", scope))
	if _, se := mustSplit(t, "add", "declared none"); strings.Contains(se, "draft") {
		t.Errorf("repo = \"\" is a declared no-scope: %s", se)
	}

	// A pointer's "auto" reads the repo around the POINTER, so the note names
	// that directory: the cwd here is inside a checkout.
	pointer := filepath.Join(scope, app.PointerName)
	if err := os.WriteFile(pointer, []byte("board = \"projects/.furrow\"\ndefault_repo = \"auto\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(noOrigin)
	want := "note: added as a draft (no repo attached): no git repo encloses " + scope + " — pass -r <owner/repo> or set default_repo to owner/repo in " + pointer + "\n"
	if _, se := mustSplit(t, "add", "under a pointer above the checkout"); se != want {
		t.Errorf("stderr = %q, want %q", se, want)
	}
}
