package app

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/text/unicode/norm"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// One directory, two spellings: Finder writes "プロジェクト" decomposed (NFD),
// an editor types it precomposed (NFC), and a shell's cwd is whichever was
// typed or tab-completed. APFS and HFS+ take both for one name, but discovery
// compared them as strings, so a [[board]] spelled one way missed the
// directory reached the other way: no board (exit 2), no worktree-copy guard,
// no store autocommit, and FURROW_BOARD likewise (t-3xwd). Each test runs every
// pairing of the disk's spelling with the config's (and the cwd's); on a disk
// that holds the two as two names they are two directories, and it skips.

var spellings = []struct {
	name string
	form norm.Form
}{{"NFC", norm.NFC}, {"NFD", norm.NFD}}

const spelledName = "プロジェクト"

// oneNameOrSkip skips unless the disk under parent takes both spellings of
// spelledName for one directory.
func oneNameOrSkip(t *testing.T, parent string) {
	t.Helper()
	held := filepath.Join(parent, norm.NFD.String(spelledName))
	if err := os.Mkdir(held, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(held) }()
	if !sameFile(held, filepath.Join(parent, norm.NFC.String(spelledName))) {
		t.Skip("this disk holds the two spellings as two names")
	}
}

// eachSpelling runs fn for the disk's spelling × the config's, under a fresh
// parent: disk is the directory as created, cfg the same directory as the
// config names it.
func eachSpelling(t *testing.T, fn func(t *testing.T, disk, cfg string)) {
	t.Helper()
	oneNameOrSkip(t, t.TempDir())
	for _, d := range spellings {
		for _, c := range spellings {
			t.Run("disk="+d.name+"/config="+c.name, func(t *testing.T) {
				t.Setenv(EnvDir, "")
				t.Setenv(EnvBoard, "")
				parent := t.TempDir()
				disk := filepath.Join(parent, d.form.String(spelledName))
				if err := os.Mkdir(disk, 0o755); err != nil {
					t.Fatal(err)
				}
				fn(t, disk, filepath.Join(parent, c.form.String(spelledName)))
			})
		}
	}
}

// The scope: a checkout under the directory resolves to the [[board]] whatever
// the spelling of the disk, the config and the cwd. The cwd's spelling is the
// one os.Getwd returns ($PWD when it names the directory, as a shell sets it).
func TestBoardScopeMatchesEitherSpelling(t *testing.T) {
	eachSpelling(t, func(t *testing.T, disk, cfg string) {
		store := mustInitBoard(t, filepath.Join(disk, "tracker"))
		testutil.UserConfig(t, testutil.BoardEntry(filepath.Join(cfg, "tracker", DirName), "", cfg))
		if err := os.Mkdir(filepath.Join(disk, "code"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, w := range spellings {
			cwd := filepath.Join(filepath.Dir(disk), w.form.String(spelledName), "code")
			a, err := Open(cwd)
			if err != nil {
				t.Fatalf("cwd spelled %s: %v", w.name, err)
			}
			if a.Source != SourceUserConfig || canonicalPath(a.Dir) != canonicalPath(store) {
				t.Errorf("cwd spelled %s: source %q, store %q; want the [[board]] %q", w.name, a.Source, a.Dir, store)
			}
		}
	})
}

// FURROW_BOARD's own scope (two levels above its store) matches either
// spelling of a cwd under it.
func TestFurrowBoardScopeMatchesEitherSpelling(t *testing.T) {
	eachSpelling(t, func(t *testing.T, disk, env string) {
		store := mustInitBoard(t, filepath.Join(disk, "tracker"))
		testutil.UserConfig(t, "# no boards\n")
		t.Setenv(EnvBoard, filepath.Join(env, "tracker", DirName))
		code := filepath.Join(disk, "code")
		if err := os.Mkdir(code, 0o755); err != nil {
			t.Fatal(err)
		}
		a, err := Open(code)
		if err != nil {
			t.Fatal(err)
		}
		if a.Source != SourceEnv || canonicalPath(a.Dir) != canonicalPath(store) {
			t.Errorf("source %q, store %q; want FURROW_BOARD's %q", a.Source, a.Dir, store)
		}
	})
}

// The store's autocommit comes from the [[board]] naming it, however the
// entry spells it: here the walk finds the store from inside its own tree.
func TestStoreAutoCommitMatchesEitherSpelling(t *testing.T) {
	eachSpelling(t, func(t *testing.T, disk, cfg string) {
		mustInitBoard(t, filepath.Join(disk, "tracker"))
		testutil.UserConfig(t, storeEntry(filepath.Join(cfg, "tracker", DirName), cfg, true))
		a, err := Open(filepath.Join(disk, "tracker"))
		if err != nil {
			t.Fatal(err)
		}
		if a.Source != SourceLocal || !a.AutoCommit {
			t.Errorf("source %q, autocommit %t; want local and on, from the [[board]] naming this store", a.Source, a.AutoCommit)
		}
	})
}

// A linked worktree of the configured board is a copy, however the entry
// spells the board: a write there is refused, not landed on the branch.
func TestWorktreeCopyGuardMatchesEitherSpelling(t *testing.T) {
	git := gittest.GitOrSkip(t)
	eachSpelling(t, func(t *testing.T, disk, cfg string) {
		main := filepath.Join(disk, "tracker")
		board := mustInitBoard(t, main)
		gittest.RunGit(t, git, main, "init", "-q", "-b", "main")
		gittest.RunGit(t, git, main, "config", "user.name", "t")
		gittest.RunGit(t, git, main, "config", "user.email", "t@e")
		gittest.RunGit(t, git, main, "add", "-A")
		gittest.RunGit(t, git, main, "commit", "-q", "-m", "board")
		wt := filepath.Join(disk, "tracker-topic")
		gittest.RunGit(t, git, main, "worktree", "add", "-q", wt, "-b", "topic")
		testutil.UserConfig(t, testutil.BoardEntry(filepath.Join(cfg, "tracker", DirName), "", cfg))

		a, err := Open(wt)
		if err != nil {
			t.Fatal(err)
		}
		if canonicalPath(a.CopyOf) != canonicalPath(board) {
			t.Fatalf("CopyOf = %q; want the board %q", a.CopyOf, board)
		}
		if _, err := a.Add("lands on the branch", AddOpts{}); core.AsError(err) == nil || core.AsError(err).Kind != core.KindWorktreeCopy {
			t.Errorf("add in the copy: err = %v; want kind %s", err, core.KindWorktreeCopy)
		}
	})
}

// The disk decides the fold: one directory under two spellings has one
// canonical path, two directories (a disk that holds two names) keep two, and
// a path that is not there keeps the spelling it was given.
func TestCanonicalPathFoldsOnlyWhatTheDiskTakesForOneName(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	nfd := filepath.Join(parent, norm.NFD.String(spelledName))
	nfc := filepath.Join(parent, norm.NFC.String(spelledName))
	if got := canonicalPath(nfd); got != filepath.Clean(nfd) {
		t.Errorf("a path that is not there must keep its spelling: got %q, want %q", got, filepath.Clean(nfd))
	}
	if err := os.Mkdir(nfd, 0o755); err != nil {
		t.Fatal(err)
	}
	if sameFile(nfd, nfc) {
		if canonicalPath(nfd) != canonicalPath(nfc) {
			t.Errorf("one directory, two canonical paths: %q and %q", canonicalPath(nfd), canonicalPath(nfc))
		}
		return
	}
	if err := os.Mkdir(nfc, 0o755); err != nil {
		t.Fatal(err)
	}
	if canonicalPath(nfd) == canonicalPath(nfc) {
		t.Errorf("two directories folded into one canonical path %q", canonicalPath(nfd))
	}
}
