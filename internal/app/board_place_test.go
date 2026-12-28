package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// assertWorkTreeRootRefused checks the refusal a configured path owes a git work tree's
// root: a validation error naming the .furrow to point at (the candidate) and
// the init that creates it, with nothing stamped into the root.
func assertWorkTreeRootRefused(t *testing.T, err error, subject, root string) {
	t.Helper()
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Kind != core.KindValidation {
		t.Fatalf("%s: want a validation error, got %#v", subject, err)
	}
	inner := filepath.Join(root, DirName)
	for _, want := range []string{subject, "root of a git work tree", "furrow init " + root} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message must contain %q: %s", want, fe.Msg)
		}
	}
	if len(fe.Candidates) != 1 || fe.Candidates[0] != inner {
		t.Errorf("want the .furrow to name as the candidate %q, got %v", inner, fe.Candidates)
	}
	for _, name := range []string{"tasks", "bodies", "meta.json", DirName} {
		if exists(filepath.Join(root, name)) {
			t.Errorf("%s was created in the work tree's root", name)
		}
	}
}

// t-n2sj (E1): a configured path naming a git work tree's root with no store
// in it was a store-to-be — the first write stamped tasks/, bodies/ and
// meta.json into the repo root (no config.toml, no .gitattributes), `sync`
// pushed them, and a later `furrow init` there was refused. init already
// refuses that root; every discovery arm now follows the same rule, whatever
// else the root holds, and the remedy it names works when followed.
func TestConfiguredPathAtAWorkTreeRootIsRefused(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	tracker := mkGitRepo(t, filepath.Join(scope, "tracker"))
	repoX := mkGitRepo(t, filepath.Join(scope, "repoX"))

	t.Run("[[board]]", func(t *testing.T) {
		t.Setenv(EnvDir, "")
		t.Setenv(EnvBoard, "")
		testutil.UserConfig(t, testutil.BoardEntry(tracker, "auto", scope))
		_, err := Open(repoX)
		assertWorkTreeRootRefused(t, err, `[[board]] path "`+tracker+`"`, tracker)
	})
	t.Run("FURROW_BOARD", func(t *testing.T) {
		t.Setenv(EnvDir, "")
		testutil.UserConfig(t, "")
		t.Setenv(EnvBoard, tracker)
		_, err := Open(repoX)
		assertWorkTreeRootRefused(t, err, `FURROW_BOARD="`+tracker+`"`, tracker)
	})
	t.Run("pointer", func(t *testing.T) {
		t.Setenv(EnvDir, "")
		t.Setenv(EnvBoard, "")
		testutil.UserConfig(t, "")
		ptr := filepath.Join(repoX, PointerName)
		if err := os.WriteFile(ptr, []byte("board = \""+tracker+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(ptr) })
		_, err := Open(repoX)
		assertWorkTreeRootRefused(t, err, `board "`+tracker+`"`, tracker)
	})
	t.Run("FURROW_DIR", func(t *testing.T) {
		t.Setenv(EnvBoard, "")
		testutil.UserConfig(t, "")
		t.Setenv(EnvDir, tracker)
		_, err := Open(repoX)
		assertWorkTreeRootRefused(t, err, `FURROW_DIR="`+tracker+`"`, tracker)
	})
	t.Run("a root that holds files too", func(t *testing.T) {
		t.Setenv(EnvDir, "")
		t.Setenv(EnvBoard, "")
		readme := mkGitRepo(t, filepath.Join(scope, "readme"))
		if err := os.WriteFile(filepath.Join(readme, "README.md"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.UserConfig(t, testutil.BoardEntry(readme, "auto", scope))
		_, err := Open(repoX)
		assertWorkTreeRootRefused(t, err, `[[board]] path "`+readme+`"`, readme)
	})
	t.Run("the remedy, followed", func(t *testing.T) {
		t.Setenv(EnvDir, "")
		t.Setenv(EnvBoard, "")
		inner := filepath.Join(tracker, DirName)
		testutil.UserConfig(t, testutil.BoardEntry(inner, "auto", scope)) // "name that path instead"
		if _, err := Init(tracker); err != nil {                          // "furrow init <root>"
			t.Fatalf("init at the root the message named: %v", err)
		}
		a, err := Open(repoX)
		if err != nil || a.Dir != inner {
			t.Fatalf("the board the remedy made must resolve: dir=%v err=%v", a, err)
		}
		if !exists(filepath.Join(inner, "config.toml")) || !exists(filepath.Join(inner, ".gitattributes")) {
			t.Error("a board made by init carries config.toml and .gitattributes")
		}
	})
}

// What the rule leaves alone: a board repo cloned AS a repo's .furrow (a git
// root named .furrow, where the walk looks) is still a store-to-be, and so is
// an empty directory with no .git; a repo root an older binary already wrote
// through holds furrow's own data and keeps opening (rule 1 — furrow does not
// guess which of two places holds the tasks).
func TestWorkTreeRootRuleKeepsWhatIsNotARoot(t *testing.T) {
	testutil.UserConfig(t, "")
	t.Setenv(EnvBoard, "")

	named := filepath.Join(t.TempDir(), "host", DirName)
	if err := os.MkdirAll(filepath.Join(named, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !isStoreDir(named) {
		t.Error("a board repo cloned as .furrow is a store-to-be")
	}
	if !isStoreDir(t.TempDir()) {
		t.Error("an empty directory outside git is a store-to-be")
	}

	old := mkGitRepo(t, filepath.Join(t.TempDir(), "old"))
	meta, err := os.ReadFile(filepath.Join(mustInitBoard(t, t.TempDir()), "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvDir, old)
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("a root holding furrow's own meta.json keeps opening: %v", err)
	}
	if _, err := a.Add("still here", AddOpts{}); err != nil {
		t.Fatal(err)
	}
}

// init agrees with discovery about a work tree's root whatever the root
// holds: it used to send a root with a README to "init creates one only in a
// new, empty or dot-only directory", naming no place for the store.
func TestInitRefusesAWorkTreeRootThatHoldsFiles(t *testing.T) {
	clone := mkGitRepo(t, filepath.Join(t.TempDir(), "clone"))
	if err := os.WriteFile(filepath.Join(clone, "README.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InitAt(clone, ""); err == nil || !strings.Contains(err.Error(), "root of a git work tree") || !strings.Contains(err.Error(), filepath.Join(clone, DirName)) {
		t.Errorf("init at a work tree's root must point at its .furrow: %v", err)
	}
}

// t-n2sj (E3): a configured path that names no directory says how a board is
// made in the one case with a single reading — the .furrow of a git work
// tree's root — on every arm with that sentence, and in doctor's
// board-missing. A path under no work tree (a typo, a repo not cloned yet)
// gets no such advice.
func TestMissingBoardNamesInitOnlyUnderAWorkTree(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	tracker := mkGitRepo(t, filepath.Join(scope, "tracker"))
	repoX := mkGitRepo(t, filepath.Join(scope, "repoX"))
	missing := filepath.Join(tracker, DirName)
	want := "furrow init " + tracker

	check := func(t *testing.T, err error, subject string) {
		t.Helper()
		var fe *core.Error
		if !errors.As(err, &fe) || fe.Kind != core.KindValidation {
			t.Fatalf("want a validation error, got %#v", err)
		}
		if !strings.Contains(fe.Msg, subject) || !strings.Contains(fe.Msg, "is not an existing directory") || !strings.Contains(fe.Msg, "`"+want+"`") {
			t.Errorf("message must name %s and the init that makes the board: %s", subject, fe.Msg)
		}
		if len(fe.Candidates) != 1 || fe.Candidates[0] != want {
			t.Errorf("want candidate %q, got %v", want, fe.Candidates)
		}
	}

	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	testutil.UserConfig(t, testutil.BoardEntry(missing, "auto", scope))
	_, err := Open(repoX)
	check(t, err, `central board "`+missing+`"`)

	r := mustDoctor(t, repoX)
	n := findProblems(r, "board-missing")
	if len(n) != 1 || !strings.Contains(r.Problems[n[0]].Msg, "`"+want+"`") || strings.Contains(r.Problems[n[0]].Msg, "clone the board repo") {
		t.Errorf("doctor's board-missing must name the same init, not a clone: %+v", r.Problems)
	}

	testutil.UserConfig(t, "")
	ptr := filepath.Join(repoX, PointerName)
	if err := os.WriteFile(ptr, []byte("board = \""+missing+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Open(repoX)
	check(t, err, `board "`+missing+`"`)
	if err := os.Remove(ptr); err != nil {
		t.Fatal(err)
	}

	t.Setenv(EnvDir, missing)
	_, err = Open(repoX)
	check(t, err, `FURROW_DIR="`+missing+`"`)
	t.Setenv(EnvDir, "")

	// No work tree above the path: nothing says what the path was meant to be.
	nowhere := filepath.Join(scope, "nowhere", DirName)
	testutil.UserConfig(t, testutil.BoardEntry(nowhere, "auto", scope))
	_, err = Open(repoX)
	var fe *core.Error
	if !errors.As(err, &fe) || strings.Contains(fe.Msg, "furrow init") || len(fe.Candidates) != 0 {
		t.Errorf("a path under no work tree gets no init advice: %#v", err)
	}
	r = mustDoctor(t, repoX)
	if n := findProblems(r, "board-missing"); len(n) != 1 || !strings.Contains(r.Problems[n[0]].Msg, "clone the board repo") {
		t.Errorf("doctor keeps the clone remedy there: %+v", r.Problems)
	}

	// Followed, the remedy makes the board the entry names.
	testutil.UserConfig(t, testutil.BoardEntry(missing, "auto", scope))
	if _, err := Init(tracker); err != nil {
		t.Fatal(err)
	}
	if a, err := Open(repoX); err != nil || a.Dir != missing {
		t.Errorf("the board the remedy made must resolve: %v %v", a, err)
	}
}

// t-n2sj (E5): HiddenBoard names the configured central board a repo-local
// .furrow hides from the cwd, and only that — not the board's own checkout
// (the same store), not a board reached by FURROW_DIR or by the user config
// itself, and nothing when no scope encloses the cwd.
func TestHiddenBoard(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	central := mustInitBoard(t, filepath.Join(scope, "projects"))
	left := filepath.Join(scope, "left")
	local := mustInitBoard(t, left)
	plain := mkGitRepo(t, filepath.Join(scope, "plain"))
	testutil.UserConfig(t, testutil.BoardEntry(central, "auto", scope))

	open := func(dir string) *App {
		t.Helper()
		a, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if got := open(left).HiddenBoard(left); got != central {
		t.Errorf("a leftover local board hides the central one: got %q, want %q", got, central)
	}
	sub := filepath.Join(left, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := open(sub).HiddenBoard(sub); got != central {
		t.Errorf("…from a subdirectory too: got %q", got)
	}
	if got := open(plain).HiddenBoard(plain); got != "" {
		t.Errorf("the central board reached by its scope hides nothing: %q", got)
	}
	own := filepath.Dir(central)
	if got := open(own).HiddenBoard(own); got != "" {
		t.Errorf("the board's own checkout is the same store: %q", got)
	}

	t.Setenv(EnvDir, local)
	if got := open(left).HiddenBoard(left); got != "" {
		t.Errorf("FURROW_DIR names the store on purpose: %q", got)
	}
	t.Setenv(EnvDir, "")

	t.Setenv(EnvBoard, central) // the override's scope (two levels up) encloses left too
	if got := open(left).HiddenBoard(left); got != central {
		t.Errorf("a local board hides FURROW_BOARD's board as well: %q", got)
	}
	t.Setenv(EnvBoard, "")

	testutil.UserConfig(t, "")
	if got := open(left).HiddenBoard(left); got != "" {
		t.Errorf("no configured board, nothing hidden: %q", got)
	}
	elsewhere := mustInitBoard(t, filepath.Join(root, "elsewhere"))
	testutil.UserConfig(t, testutil.BoardEntry(central, "auto", scope))
	out := filepath.Dir(elsewhere)
	if got := open(out).HiddenBoard(out); got != "" {
		t.Errorf("a local board outside every scope hides nothing: %q", got)
	}
}
