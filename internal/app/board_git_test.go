package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// `furrow board` is contractually the command that NEVER fails — the last one
// that still answers when board and binary disagree, which is what makes it a CI
// pre-flight. Probing git could have broken that, so every outcome must fold
// into the closed state vocabulary instead of an error. Each row here is one of
// those outcomes, driven through real git.
func TestBoardGitStates(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)

	g := openBoard(t, cloneA).Board().Git
	if g.State != GitOK {
		t.Fatalf("a pushed clone should be %q, got %q", GitOK, g.State)
	}
	if g.Commit == "" || g.CommitTime == nil || g.Subject != "board" {
		t.Errorf("HEAD not reported: %+v", g)
	}
	if !g.CommitTime.Equal(g.CommitTime.UTC()) {
		t.Errorf("commit_time must be UTC, got %s", g.CommitTime)
	}
	if g.Dirty || g.Ahead != 0 || g.Behind != 0 {
		t.Errorf("a freshly pushed board is clean and level: %+v", g)
	}

	// An uncommitted write under .furrow/ is dirty — the "someone is mid-edit"
	// signal a spot write needs before it starts.
	if _, err := openBoard(t, cloneA).Add("uncommitted", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if g := openBoard(t, cloneA).Board().Git; !g.Dirty {
		t.Errorf("an uncommitted shard must read as dirty: %+v", g)
	}

	// Committed but unpushed = ahead. With autocommit off, commit by hand.
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "local work")
	g = openBoard(t, cloneA).Board().Git
	if g.Ahead != 1 || g.Behind != 0 || g.Dirty {
		t.Errorf("one unpushed commit should be ahead=1, clean: %+v", g)
	}
	if g.Subject != "local work" {
		t.Errorf("subject should track HEAD, got %q", g.Subject)
	}
}

// A board outside git at all — the git-less arrangement, NOT a standalone board
// (which has git and reports no-upstream). It is a STATE, never an error, and
// the human line stays silent about it.
func TestBoardGitNotARepo(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	g := openBoard(t, dir).Board().Git
	if g.State != GitNotARepo {
		t.Errorf("a board outside git should be %q, got %q", GitNotARepo, g.State)
	}
}

// A git repo with NO commits: there is no HEAD to compare, and a board that is
// merely new must not report `unavailable`, i.e. "the probe broke".
func TestBoardGitFreshRepoIsNoUpstreamNotUnavailable(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")

	g := openBoard(t, dir).Board().Git
	if g.State != GitNoUpstream {
		t.Errorf("a repo with no commits should be %q, got %q", GitNoUpstream, g.State)
	}
	if g.Commit != "" || g.CommitTime != nil {
		t.Errorf("there is no HEAD to report: %+v", g)
	}
	if !g.Dirty {
		t.Errorf("the just-initialized board is uncommitted, so dirty: %+v", g)
	}
}

// Dirty is scoped to .furrow/ deliberately: a co-located operator's dirty code
// file is not the board's business, and on a repo-local board every ordinary
// source edit would otherwise report the BOARD as dirty.
func TestBoardGitDirtyIsScopedToTheStore(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	if err := os.WriteFile(filepath.Join(cloneA, "notes.md"), []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "status", "--porcelain") // sanity: the file is really there

	if g := openBoard(t, cloneA).Board().Git; g.Dirty {
		t.Errorf("a dirty file OUTSIDE .furrow must not mark the board dirty: %+v", g)
	}
}

// The dirty probe's pathspec is the store's path relative to the toplevel —
// sync's and autocommit's spelling — not the constant `.furrow`: a board at
// `<repo>/sub/.furrow` (or a FURROW_DIR of any name) matched nothing under the
// constant and reported Dirty:false forever (t-3t68).
func TestBoardGitDirtySeesANestedStore(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(sub); err != nil { // board at dir/sub/.furrow, untracked
		t.Fatal(err)
	}
	if g := openBoard(t, sub).Board().Git; !g.Dirty {
		t.Errorf("an untracked nested store is dirty: %+v", g)
	}
}

// The standalone recipe without its `git init`: the code repo around the board
// ignores it, so git status lists nothing, and the board read as clean with not
// one file of it in a commit (t-t1es).
func TestBoardGitDirtySeesABoardThatGitIgnores(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	code := t.TempDir()
	gittest.RunGit(t, git, code, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(code, ".gitignore"), "board/\n")
	gittest.RunGit(t, git, code, "add", "-A")
	gittest.RunGit(t, git, code, "commit", "-q", "-m", "code")
	board := filepath.Join(code, "board")
	mustInitBoard(t, board)
	if _, err := openBoard(t, board).Add("in no commit", AddOpts{}); err != nil {
		t.Fatal(err)
	}

	g := openBoard(t, board).Board().Git
	if !g.Dirty {
		t.Errorf("a board that git ignores is in no commit, so dirty: %+v", g)
	}
	if g.State != GitNoUpstream || g.Subject != "code" {
		t.Errorf("the rest is what the repo around it answers: %+v", g)
	}
}

// An ignored file that is not the board's leaves a committed board clean:
// .local/, which every board ignores, and what a user's own excludes name.
func TestBoardGitDirtyLeavesOutIgnoredFilesThatAreNotTheBoards(t *testing.T) {
	t.Parallel()
	_, clone, _ := setupClones(t)
	store := filepath.Join(clone, DirName)
	writeFile(t, filepath.Join(clone, ".git", "info", "exclude"), ".DS_Store\n*.swp\n")
	if err := writeLocal(store, "record", []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(store, ".DS_Store"), "x")
	writeFile(t, filepath.Join(store, "bodies", ".t-aaaa.md.swp"), "x")

	if g := openBoard(t, clone).Board().Git; g.State != GitOK || g.Dirty {
		t.Errorf("every file of the board is committed, so clean: %+v", g)
	}
}
