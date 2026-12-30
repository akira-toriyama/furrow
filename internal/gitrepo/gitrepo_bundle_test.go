package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// A git hook exports GIT_DIR / GIT_WORK_TREE / GIT_INDEX_FILE to its children,
// so a furrow run from another repo's hook used to resolve the board's
// toplevel to THAT repo and commit the board's shards into its history. The
// adapter names the directory it means and must not let the environment
// override it.
func TestGitEnvDropsTheHooksRepositoryVariables(t *testing.T) {
	git := gittest.GitOrSkip(t)
	other := initRepo(t, git) // the repo whose hook is running
	board := initRepo(t, git)
	fdir := filepath.Join(board, ".furrow")
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))

	r, err := Open(context.Background(), fdir)
	if err != nil {
		t.Fatal(err)
	}
	wantTop, _ := filepath.EvalSymlinks(board)
	if gotTop, _ := filepath.EvalSymlinks(r.Toplevel()); gotTop != wantTop {
		t.Fatalf("Toplevel under the hook's GIT_DIR = %q, want the board's own %q", gotTop, wantTop)
	}
	if err := os.WriteFile(filepath.Join(fdir, "meta.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "board write", ".furrow"); err != nil {
		t.Fatal(err)
	}
	if c, ok, err := r.LastCommit(context.Background()); err != nil || !ok || c.Subject != "board write" {
		t.Errorf("the board repo's HEAD = %+v (ok=%v err=%v); want the sync commit", c, ok, err)
	}
	o, err := Open(context.Background(), other)
	if err != nil {
		t.Fatal(err)
	}
	if c, _, _ := o.LastCommit(context.Background()); c.Subject != "base" {
		t.Errorf("the hook's repo gained the board's commit: HEAD = %+v", c)
	}
	if changes, _ := o.DirtyChanges(context.Background(), "."); len(changes) != 0 {
		t.Errorf("the hook's repo was touched: %+v", changes)
	}
}

// A git that is run with --literal-pathspecs hands GIT_LITERAL_PATHSPECS=1 to
// its hooks, and a furrow started by one had the ":(literal)" of Commit's
// paths read as part of a file's name: the commit matched no file. Under the
// glob or the icase setting git refuses --literal-pathspecs itself, which the
// status of every sync carries. The adapter says how each path is read and
// must not let the environment say otherwise.
//
// bite-exempt: it pins what the base already did in these two calls, where a
// status had no --literal-pathspecs and a commit no ":(literal)", so that
// t-rxzd's repair of them keeps doing it.
func TestGitEnvDropsThePathspecSettings(t *testing.T) {
	git := gittest.GitOrSkip(t)
	// Spelled out, so that this file builds against the source before the repair.
	for _, name := range []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		t.Run(name, func(t *testing.T) {
			dir := initRepo(t, git)
			if err := os.WriteFile(filepath.Join(dir, "f [1]"), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv(name, "1")
			r, err := Open(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if changes, err := r.DirtyChanges(context.Background(), "."); err != nil || len(changes) != 1 || changes[0].Path != "f [1]" {
				t.Fatalf("DirtyChanges under %s=1 = %+v, %v; want the one new file", name, changes, err)
			}
			if err := r.Commit(context.Background(), "board write", "f [1]"); err != nil {
				t.Fatalf("Commit under %s=1: %v", name, err)
			}
			if got := gittest.RunGit(t, git, dir, "show", "--name-only", "--format=", "-z", "HEAD"); got != "f [1]\x00" {
				t.Errorf("the commit under %s=1 holds %q; want the one file", name, got)
			}
		})
	}
}

// gitLocalEnvVars is frozen twice: here, for furrow's own git subprocesses
// (gitEnv), and as gittest.GitLocalEnvVars, which the test harness strips from
// the whole test process. The copies must not drift apart.
func TestGitLocalEnvVarsMatchTheHarness(t *testing.T) {
	if !reflect.DeepEqual(gitLocalEnvVars, gittest.GitLocalEnvVars) {
		t.Errorf("gitrepo.gitLocalEnvVars = %v\ngittest.GitLocalEnvVars = %v", gitLocalEnvVars, gittest.GitLocalEnvVars)
	}
}

// A path with a space or a quote came back C-quoted from the line-oriented
// porcelain, matched no classifier, and surfaced in foreign_files as
// `"odd \"name\".md"`. -z keeps it literal; --no-renames keeps a moved file as
// the deletion and the addition the callers classify.
func TestDirtyChangesKeepsOddPathsLiteralAndSplitsRenames(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	fdir := filepath.Join(dir, ".furrow")
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "a.md"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), fdir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "seed", ".furrow"); err != nil {
		t.Fatal(err)
	}
	odd := `odd "name" é.md`
	if err := os.WriteFile(filepath.Join(fdir, odd), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "mv", ".furrow/a.md", ".furrow/b.md")

	changes, err := r.DirtyChanges(context.Background(), ".furrow")
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{Path: ".furrow/a.md", Deleted: true},
		{Path: ".furrow/b.md"},
		{Path: ".furrow/" + odd, Untracked: true},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("DirtyChanges = %+v, want %+v", changes, want)
	}
}

// Ignored lists what an ignore rule keeps out of git, by its literal name, and
// neither a file git tracks all the same nor one under no rule.
func TestIgnoredListsWhatNoCommitWillHold(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	if err := os.MkdirAll(filepath.Join(dir, ".furrow", "bodies"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, dir, map[string]string{".furrow/bodies/tracked.md": "a\n"})
	r, err := Open(context.Background(), filepath.Join(dir, ".furrow"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "seed", ".furrow"); err != nil {
		t.Fatal(err)
	}
	odd := `.furrow/bodies/odd "name" é.md`
	put(t, dir, map[string]string{".git/info/exclude": ".furrow/bodies/\n", odd: "x\n", ".furrow/new.md": "x\n"})

	ignored, err := r.Ignored(context.Background(), ".furrow")
	if want := []Change{{Path: odd, Untracked: true}}; err != nil || !reflect.DeepEqual(ignored, want) {
		t.Errorf("Ignored = %+v, %v; want %+v", ignored, err, want)
	}
}
