package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// twoSided commits, in a new repository, a file at path that `main` and the
// branch `side` then change in lines that do not touch, and leaves `side`
// checked out: the rebase of it onto main is one git merges by itself.
func twoSided(t *testing.T, git, path string) string {
	t.Helper()
	dir := initRepo(t, git)
	write := func(content, message string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", message)
	}
	write("{\n \"a\": 1,\n \"b\": 1,\n \"c\": 1\n}\n", "base")
	gittest.RunGit(t, git, dir, "branch", "side")
	write("{\n \"a\": 1,\n \"b\": 1,\n \"c\": 2\n}\n", "main")
	gittest.RunGit(t, git, dir, "checkout", "-q", "side")
	write("{\n \"a\": 2,\n \"b\": 1,\n \"c\": 1\n}\n", "side")
	return dir
}

func attributesOf(t *testing.T, git, dir string) string {
	t.Helper()
	at := strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "--git-path", "info/attributes"))
	if !filepath.IsAbs(at) {
		at = filepath.Join(dir, at)
	}
	data, err := os.ReadFile(at)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// The rule makes a rebase stop on a file both sides changed in different
// lines, which git merges by itself without it, and leaves every other file
// to git. It is written once: a second call finds it and adds nothing.
func TestNoLineMergeStopsTheRebaseOnAFileBothSidesChanged(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	for _, dirName := range []string{".furrow/tasks", "tasks", "a b[1]/#x/tasks", "プロジェクト/tasks"} {
		t.Run(dirName, func(t *testing.T) {
			t.Parallel()
			dir := twoSided(t, git, dirName+"/t-1.json")
			r, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.RebaseUpstream(ctx, "main"); err != nil {
				t.Fatalf("without the rule git merges the two sides by line, got %v", err)
			}
			gittest.RunGit(t, git, dir, "reset", "-q", "--hard", "ORIG_HEAD")

			globs := []FileGlob{{Dir: dirName, Name: "*.json"}}
			if err := r.NoLineMerge(ctx, "why it is here", globs...); err != nil {
				t.Fatal(err)
			}
			first := attributesOf(t, git, dir)
			if !strings.HasPrefix(first, "# why it is here\n") || strings.Count(first, " -merge\n") != 1 {
				t.Fatalf("info/attributes = %q, want the comment and one rule", first)
			}
			if err := r.NoLineMerge(ctx, "why it is here", globs...); err != nil {
				t.Fatal(err)
			}
			if again := attributesOf(t, git, dir); again != first {
				t.Errorf("a second call rewrote info/attributes:\n%q\nwas\n%q", again, first)
			}

			if err := r.RebaseUpstream(ctx, "main"); err == nil {
				t.Fatal("with the rule the rebase must stop on the file both sides changed")
			}
			if paths := r.ConflictedPaths(ctx); len(paths) != 1 || paths[0] != dirName+"/t-1.json" {
				t.Errorf("conflicted paths = %v, want the one file", paths)
			}
			base, ours, theirs := r.IndexStages(ctx, dirName+"/t-1.json")
			if !strings.Contains(string(base), `"a": 1`) || !strings.Contains(string(ours), `"c": 2`) || !strings.Contains(string(theirs), `"a": 2`) {
				t.Errorf("the stop must hold the three sides in the index, got base %q ours %q theirs %q", base, ours, theirs)
			}
			held, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(dirName), "t-1.json"))
			if err != nil || strings.Contains(string(held), "<<<<<<<") || string(held) != string(ours) {
				t.Errorf("the working tree must hold upstream's file with no conflict markers, got %q (%v)", held, err)
			}
			if err := r.AbortRebase(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The rule names its directory alone: a file of the same name one directory
// deeper, or beside the directory, is still git's to merge.
func TestNoLineMergeLeavesOtherFilesToGit(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	for _, path := range []string{"board/tasks/deeper/t-1.json", "board/t-1.json", "board/tasks/t-1.md", "tasks/t-1.json"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			dir := twoSided(t, git, path)
			r, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.NoLineMerge(ctx, "why", FileGlob{Dir: "board/tasks", Name: "*.json"}); err != nil {
				t.Fatal(err)
			}
			if err := r.RebaseUpstream(ctx, "main"); err != nil {
				t.Errorf("%s is outside the rule and must merge by line, got %v", path, err)
			}
		})
	}
}

// A linked worktree reads the info/attributes of the repository it belongs
// to: the rule written from one holds in every other.
func TestNoLineMergeHoldsInALinkedWorktree(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := twoSided(t, git, "board/tasks/t-1.json")
	gittest.RunGit(t, git, dir, "checkout", "-q", "main")
	linked := filepath.Join(t.TempDir(), "linked")
	gittest.RunGit(t, git, dir, "worktree", "add", "-q", linked, "side")

	r, err := Open(ctx, linked)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.NoLineMerge(ctx, "why", FileGlob{Dir: "board/tasks", Name: "*.json"}); err != nil {
		t.Fatal(err)
	}
	if got := attributesOf(t, git, dir); !strings.Contains(got, " -merge\n") {
		t.Errorf("the rule must be in the main checkout's info/attributes, which holds %q", got)
	}
	if err := r.RebaseUpstream(ctx, "main"); err == nil {
		t.Error("the rebase in the linked worktree must stop on the file both sides changed")
	}
}

// A rule written later into info/attributes outranks the lines above it. The
// call sees that git no longer answers `unset` and appends its lines again,
// below that rule, and keeps what the file held.
func TestNoLineMergeAppendsAgainBelowALaterRule(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := twoSided(t, git, "board/tasks/t-1.json")
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(dir, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info, "attributes"), []byte("*.png binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	glob := FileGlob{Dir: "board/tasks", Name: "*.json"}
	if err := r.NoLineMerge(ctx, "why", glob); err != nil {
		t.Fatal(err)
	}
	if got := attributesOf(t, git, dir); !strings.HasPrefix(got, "*.png binary\n# why\n") {
		t.Fatalf("the rule must follow what the file held, on a line of its own, got %q", got)
	}
	f, err := os.OpenFile(filepath.Join(info, "attributes"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("*.json merge=union\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.NoLineMerge(ctx, "why", glob); err != nil {
		t.Fatal(err)
	}
	got := attributesOf(t, git, dir)
	if strings.Count(got, " -merge\n") != 2 || !strings.HasSuffix(got, " -merge\n") || !strings.Contains(got, "*.json merge=union\n") {
		t.Errorf("the rule must be appended again below the later one, got %q", got)
	}
	if err := r.RebaseUpstream(ctx, "main"); err == nil {
		t.Error("the rebase must stop on the file both sides changed")
	}
}

// A rule in a .gitattributes of the tree is not what the call relies on: the
// rebase reads that file from upstream's tree, which may not have the line.
// The clone's own rule is written all the same.
func TestNoLineMergeDoesNotRelyOnTheTreesAttributes(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := twoSided(t, git, "board/tasks/t-1.json")
	if err := os.WriteFile(filepath.Join(dir, "board", ".gitattributes"), []byte("tasks/*.json -merge\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-q", "-m", "the rule, on this side alone")
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.NoLineMerge(ctx, "why", FileGlob{Dir: "board/tasks", Name: "*.json"}); err != nil {
		t.Fatal(err)
	}
	if got := attributesOf(t, git, dir); !strings.Contains(got, " -merge\n") {
		t.Errorf("info/attributes = %q, want the rule though the tree has one", got)
	}
	if err := r.RebaseUpstream(ctx, "main"); err == nil {
		t.Error("the rebase must stop on the file both sides changed")
	}
}
