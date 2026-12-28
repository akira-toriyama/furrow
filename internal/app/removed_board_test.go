package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// mkRemovedBoard leaves in dir/.furrow what `git rm -r .furrow` leaves of a
// board a body was written on: furrow's own ignored .local/ (the CLI's
// TestRemovedBoardLeavesTheCentralOne makes the same state with git itself).
func mkRemovedBoard(t *testing.T, dir string) string {
	t.Helper()
	store := filepath.Join(dir, DirName)
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureLocalDir(store); err != nil {
		t.Fatal(err)
	}
	return store
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// t-29dn: the walk opened a removed board's remains as an empty local board,
// so the central board configured for the repo was hidden and every read
// answered zero tasks at exit 0. The walk goes on past them: to the central
// board, to a pointer beside them, to an outer .furrow.
func TestWalkPassesARemovedBoard(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	central := mustInitBoard(t, filepath.Join(scope, "projects"))
	repo := mkGitRepo(t, filepath.Join(scope, "repo"))
	store := mkRemovedBoard(t, repo)
	touch(t, filepath.Join(store, ".DS_Store")) // Finder's, beside it
	testutil.UserConfig(t, testutil.BoardEntry(central, "auto", scope))
	sub := filepath.Join(repo, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{repo, sub} {
		a, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if a.Dir != central || a.Source != SourceUserConfig || a.DefaultRepo != "me/repo" {
			t.Errorf("from %s: want the central board, scoped to the repo; got %s (%s, %q)", dir, a.Dir, a.Source, a.DefaultRepo)
		}
	}
	r := mustDoctor(t, repo)
	for _, i := range findProblems(r, "scope-shadowed") {
		if r.Problems[i].ID == repo {
			t.Errorf("the remains win over nothing, so they shadow nothing: %+v", r.Problems[i])
		}
	}
	for _, b := range r.Boards {
		if b.Store == store {
			t.Errorf("doctor must not list the remains as a board: %+v", b)
		}
	}

	pointed := mustInitBoard(t, filepath.Join(root, "pointed"))
	ptr := filepath.Join(repo, PointerName)
	if err := os.WriteFile(ptr, []byte("board = \""+pointed+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if a, err := Open(repo); err != nil || a.Dir != pointed || a.Source != SourcePointer {
		t.Errorf("a pointer beside the remains is followed: %+v, %v", a, err)
	}
	if err := os.Remove(ptr); err != nil {
		t.Fatal(err)
	}

	outer := mustInitBoard(t, scope)
	if a, err := Open(repo); err != nil || a.Dir != outer || a.Source != SourceLocal {
		t.Errorf("the walk goes on to an outer .furrow: %+v, %v", a, err)
	}
	testutil.UserConfig(t, "")
	if p, ok := nearestFurrow(repo); !ok || p != outer {
		t.Errorf("`config init` derives the board the walk opens: %q", p)
	}
}

// With nothing else to resolve to, the remains are "no board", in the words a
// repo that never had one gets, and the init they name makes a board there.
func TestRemovedBoardAloneIsNoBoard(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	testutil.UserConfig(t, "")
	repo := mkGitRepo(t, filepath.Join(t.TempDir(), "repo"))
	store := mkRemovedBoard(t, repo)

	if _, err := Open(repo); err == nil || !strings.Contains(err.Error(), "run `furrow init`") {
		t.Fatalf("want the walk's give-up with its init advice, got %v", err)
	}
	if _, err := Init(repo); err != nil {
		t.Fatalf("init fills a removed board's .furrow: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(store, "config.toml")); err != nil || string(got) != config.Template {
		t.Errorf("init writes the whole board, config.toml included: %v", err)
	}
	a, err := Open(repo)
	if err != nil || a.Dir != store || a.Source != SourceLocal {
		t.Fatalf("the new board is the repo's: %+v, %v", a, err)
	}
	if _, err := a.Add("first", AddOpts{}); err != nil {
		t.Error(err)
	}
}

// A configured path at the remains is refused like any other directory that is
// no store — it used to open as an empty, writable board — and the message
// says what is there and names an init that works when followed.
func TestConfiguredPathAtARemovedBoardIsRefused(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	tracker := mkGitRepo(t, filepath.Join(scope, "tracker"))
	store := mkRemovedBoard(t, tracker)
	repoX := mkGitRepo(t, filepath.Join(scope, "repoX"))
	refused := func(t *testing.T, err error, subject string, more ...string) {
		t.Helper()
		assertNotAStore(t, err, subject, store, "")
		for _, want := range append(more, "a removed board leaves behind") {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("message must contain %q: %v", want, err)
			}
		}
	}
	initCmd := "`furrow init " + tracker + "`"

	t.Run("FURROW_DIR", func(t *testing.T) {
		testutil.UserConfig(t, "")
		t.Setenv(EnvBoard, "")
		t.Setenv(EnvDir, store)
		_, err := Open(repoX)
		refused(t, err, `FURROW_DIR="`+store+`"`, initCmd)
		if n := findProblems(mustDoctor(t, ""), "env-override-broken"); len(n) != 1 {
			t.Errorf("doctor must call the override broken, got %d", len(n))
		}
	})
	t.Run("pointer", func(t *testing.T) {
		testutil.UserConfig(t, "")
		t.Setenv(EnvBoard, "")
		t.Setenv(EnvDir, "")
		ptr := filepath.Join(repoX, PointerName)
		if err := os.WriteFile(ptr, []byte("board = \""+store+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(ptr) })
		_, err := Open(repoX)
		refused(t, err, `board "`+store+`"`, initCmd)
	})
	t.Run("FURROW_BOARD", func(t *testing.T) {
		testutil.UserConfig(t, "")
		t.Setenv(EnvDir, "")
		t.Setenv(EnvBoard, store)
		_, err := Open(repoX)
		refused(t, err, `FURROW_BOARD="`+store+`"`, "fix it")
	})
	t.Run("the repo root around it", func(t *testing.T) {
		testutil.UserConfig(t, "")
		t.Setenv(EnvBoard, "")
		t.Setenv(EnvDir, tracker)
		_, err := Open(repoX)
		assertNotAStore(t, err, "root of a git work tree", tracker, store)
		if _, err := InitAt(tracker, ""); err == nil || !strings.Contains(err.Error(), "put the store at \""+store+"\"") {
			t.Errorf("init at the root names the .furrow to fill: %v", err)
		}
	})
	t.Run("not named .furrow", func(t *testing.T) {
		testutil.UserConfig(t, "")
		t.Setenv(EnvBoard, "")
		named := filepath.Join(t.TempDir(), "boardstore")
		if err := os.Mkdir(named, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := ensureLocalDir(named); err != nil {
			t.Fatal(err)
		}
		t.Setenv(EnvDir, named)
		if _, err := Open(repoX); err == nil || !strings.Contains(err.Error(), "`FURROW_DIR="+named+" furrow init`") {
			t.Errorf("`furrow init <dir>` cannot name this store, so the variable must: %v", err)
		}
		if _, err := InitAt(named, ""); err != nil {
			t.Errorf("the init it names must work: %v", err)
		}
	})
	t.Run("[[board]], and the remedy followed", func(t *testing.T) {
		t.Setenv(EnvDir, "")
		t.Setenv(EnvBoard, "")
		testutil.UserConfig(t, testutil.BoardEntry(store, "auto", scope))
		_, err := Open(repoX)
		refused(t, err, `[[board]] path "`+store+`"`, initCmd)
		r := mustDoctor(t, repoX)
		if n := findProblems(r, "board-missing"); len(n) != 1 || !strings.Contains(r.Problems[n[0]].Msg, "fix the [[board]] path in") || !strings.Contains(r.Problems[n[0]].Msg, initCmd) {
			t.Errorf("doctor must report the entry with the same ways out: %+v", r.Problems)
		}
		if _, err := Init(tracker); err != nil {
			t.Fatal(err)
		}
		if a, err := Open(repoX); err != nil || a.Dir != store {
			t.Errorf("the board the remedy made must resolve: %+v, %v", a, err)
		}
	})
}

// What the rule leaves alone: only furrow's own .local/ marks a removed board.
// A .furrow that is empty or holds other dot-entries is the store-to-be it
// was, and .local/ beside anything of a board's is a board.
//
// bite-exempt: it holds what the fix must not change.
func TestWhatIsNotARemovedBoard(t *testing.T) {
	t.Setenv(EnvDir, "")
	t.Setenv(EnvBoard, "")
	root := t.TempDir()
	scope := filepath.Join(root, "org")
	testutil.UserConfig(t, testutil.BoardEntry(mustInitBoard(t, filepath.Join(scope, "projects")), "auto", scope))
	dir := func(name string) func(*testing.T, string) {
		return func(t *testing.T, store string) {
			if err := os.MkdirAll(filepath.Join(store, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	file := func(name string) func(*testing.T, string) {
		return func(t *testing.T, store string) { touch(t, filepath.Join(store, name)) }
	}
	for _, tc := range []struct {
		name  string
		fills []func(*testing.T, string)
	}{
		{"empty", nil},
		{"DS_Store", []func(*testing.T, string){file(".DS_Store")}},
		{"gitkeep", []func(*testing.T, string){file(".gitkeep")}},
		{"tmp", []func(*testing.T, string){file(".tmp-1")}},
		{"git", []func(*testing.T, string){dir(".git")}},
		{"a file named .local", []func(*testing.T, string){file(localDir)}},
		{"local and bodies", []func(*testing.T, string){dir(localDir), dir("bodies")}},
		{"local and meta.json", []func(*testing.T, string){dir(localDir), file("meta.json")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			store := filepath.Join(repo, DirName)
			if err := os.Mkdir(store, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, fill := range tc.fills {
				fill(t, store)
			}
			if !isStoreDir(store) {
				t.Error("a configured path at it is accepted as before")
			}
			if res, err := discover(repo); err != nil || res.Dir != store || res.Source != SourceLocal {
				t.Errorf("the walk opens it as before: %+v, %v", res, err)
			}
		})
	}
}
