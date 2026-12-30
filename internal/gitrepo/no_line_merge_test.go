package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// writeFile writes content to path, relative to dir, with its directory.
func writeFile(t *testing.T, dir, path, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitFiles writes files, by path relative to dir, and commits them.
func commitFiles(t *testing.T, git, dir, message string, files map[string]string) {
	t.Helper()
	for path, content := range files {
		writeFile(t, dir, path, content)
	}
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-q", "-m", message)
}

// fields is a file of seven lines between its braces, one for each letter of
// "abcdefg", with the value 2 at the letters of changed and 1 at the others.
// Two such files that differ from a third in letters with one between them are
// what git merges by line.
func fields(changed string) string {
	var b strings.Builder
	b.WriteString("{\n")
	for _, c := range "abcdefg" {
		v := "1"
		if strings.ContainsRune(changed, c) {
			v = "2"
		}
		b.WriteString(` "` + string(c) + `": ` + v + ",\n")
	}
	b.WriteString(" \"z\": 0\n}\n")
	return b.String()
}

// twoSided commits, in a new repository, a file at path that `main` and the
// branch `side` then change in lines that do not touch, and leaves `side`
// checked out: the rebase of it onto main is one git merges by itself. Each
// file of clash is one line that the two change differently, which git stops
// on.
func twoSided(t *testing.T, git, path string, clash ...string) string {
	t.Helper()
	dir := initRepo(t, git)
	write := func(message, changed string) {
		t.Helper()
		files := map[string]string{path: fields(changed)}
		for _, c := range clash {
			files[c] = message + "\n"
		}
		commitFiles(t, git, dir, message, files)
	}
	write("base", "")
	gittest.RunGit(t, git, dir, "branch", "side")
	write("main", "g")
	gittest.RunGit(t, git, dir, "checkout", "-q", "side")
	write("side", "a")
	return dir
}

// infoAttributes is what the repository's info/attributes holds, "" for none.
func infoAttributes(t *testing.T, git, dir string) string {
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

// ruleFor is the rule for a rebase of dir onto main, closed when the test ends.
func ruleFor(t *testing.T, r *Repo, globs ...FileGlob) *NoLineMerge {
	t.Helper()
	rule, err := r.NoLineMerge(context.Background(), "main", globs...)
	if err != nil {
		t.Fatal(err)
	}
	if rule == nil {
		t.Fatal("NoLineMerge gave no rule")
	}
	t.Cleanup(rule.Close)
	return rule
}

// Under the rule a rebase stops on a file both sides changed in different
// lines, which git merges by itself without it. The rule is that rebase's: the
// clone holds nothing of it, and a rebase without it merges by line as before,
// which is what the operator's own git does after a sync (t-z812's review).
func TestNoLineMergeStopsTheRebaseOnAFileBothSidesChanged(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	for _, dirName := range []string{".furrow/tasks", "tasks", "a b[1]/#x/tasks", "プロジェクト/tasks"} {
		t.Run(dirName, func(t *testing.T) {
			t.Parallel()
			path := dirName + "/t-1.json"
			dir := twoSided(t, git, path)
			r, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			rule, err := r.NoLineMerge(ctx, "main", FileGlob{Dir: dirName, Name: "*.json"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(rule.Close)
			if err := r.RebaseUpstream(ctx, "main", rule); err == nil {
				t.Fatal("under the rule the rebase must stop on the file both sides changed")
			}
			if paths := r.ConflictedPaths(ctx); len(paths) != 1 || paths[0] != path {
				t.Errorf("conflicted paths = %v, want the one file", paths)
			}
			base, ours, theirs := r.IndexStages(ctx, path)
			if string(base) != fields("") || string(ours) != fields("g") || string(theirs) != fields("a") {
				t.Errorf("the stop must hold the three sides in the index, got base %q ours %q theirs %q", base, ours, theirs)
			}
			held, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
			if err != nil || string(held) != string(ours) {
				t.Errorf("the working tree must hold upstream's file with no conflict markers, got %q (%v)", held, err)
			}
			if err := r.AbortRebase(ctx); err != nil {
				t.Fatal(err)
			}

			rule.Close()
			if _, err := os.Stat(rule.file); !os.IsNotExist(err) {
				t.Errorf("the rule's file after Close: %v, want none", err)
			}
			if got := infoAttributes(t, git, dir); got != "" {
				t.Errorf("the clone's info/attributes holds %q, want nothing of the rule", got)
			}
			if err := r.RebaseUpstream(ctx, "main", nil); err != nil {
				t.Fatalf("without the rule git merges the two sides by line, got %v", err)
			}
			merged, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
			if err != nil || string(merged) != fields("ag") {
				t.Errorf("the file after the rebase without the rule = %q (%v), want both sides' lines", merged, err)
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
			rule := ruleFor(t, r, FileGlob{Dir: "board/tasks", Name: "*.json"})
			if err := r.RebaseUpstream(ctx, "main", rule); err != nil {
				t.Errorf("%s is outside the rule and must merge by line, got %v", path, err)
			}
		})
	}
}

// git keeps nothing of the rule between two commands of one rebase: the step
// on from a stop carries it again, and the commits after the stop are stopped
// on as the first was. A step without it hands them to git.
func TestNoLineMergeHoldsThroughTheStepsOfARebase(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	const path = "board/tasks/t-1.json"
	// Three commits on side, each one line of the file, onto a main that
	// changed a fourth.
	threeCommits := func(t *testing.T) (string, *Repo, *NoLineMerge) {
		t.Helper()
		dir := twoSided(t, git, path)
		commitFiles(t, git, dir, "side, again", map[string]string{path: fields("ac")})
		commitFiles(t, git, dir, "side, a third time", map[string]string{path: fields("ace")})
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		rule := ruleFor(t, r, FileGlob{Dir: "board/tasks", Name: "*.json"})
		if err := r.RebaseUpstream(ctx, "main", rule); err == nil {
			t.Fatal("under the rule the rebase must stop on the first commit")
		}
		return dir, r, rule
	}
	// settle resolves the stop as a caller does: the file it merged, staged.
	settle := func(t *testing.T, dir string, r *Repo, changed string) {
		t.Helper()
		writeFile(t, dir, path, fields(changed))
		if err := r.Stage(ctx, path); err != nil {
			t.Fatal(err)
		}
	}
	stoppedOn := func(t *testing.T, r *Repo, step string, err error, theirs string) {
		t.Helper()
		if err == nil || !r.RebaseInProgress(ctx) {
			t.Fatalf("%s under the rule = %v; want the rebase stopped on the next commit", step, err)
		}
		if _, _, got := r.IndexStages(ctx, path); string(got) != fields(theirs) {
			t.Fatalf("%s stopped on a commit that holds %q, want %q", step, got, fields(theirs))
		}
	}

	t.Run("under the rule", func(t *testing.T) {
		t.Parallel()
		dir, r, rule := threeCommits(t)
		settle(t, dir, r, "ag")
		stoppedOn(t, r, "ContinueRebase", r.ContinueRebase(ctx, rule), "ac")
		stoppedOn(t, r, "SkipRebase", r.SkipRebase(ctx, rule), "ace")
		if err := r.AbortRebase(ctx); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("without it", func(t *testing.T) {
		t.Parallel()
		dir, r, _ := threeCommits(t)
		settle(t, dir, r, "ag")
		if err := r.ContinueRebase(ctx, nil); err != nil || r.RebaseInProgress(ctx) {
			t.Fatalf("ContinueRebase without the rule = %v; want git to merge the other two commits by line", err)
		}
		merged, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || string(merged) != fields("aceg") {
			t.Errorf("the file after the rebase = %q (%v), want every side's lines", merged, err)
		}
	})
}

// A linked worktree runs its rebase under the rule as the main checkout does.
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
	rule := ruleFor(t, r, FileGlob{Dir: "board/tasks", Name: "*.json"})
	if err := r.RebaseUpstream(ctx, "main", rule); err == nil {
		t.Error("the rebase in the linked worktree must stop on the file both sides changed")
	}
}

// The rule is handed to git as its core.attributesFile, which takes the place
// of the operator's own file of that name. That file's rules hold in the rebase
// all the same, wherever git finds the file, and the rule's lines outrank them
// where the two name one file.
func TestNoLineMergeKeepsTheOperatorsOwnAttributes(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	const shard, notes = "board/tasks/t-1.json", "notes.txt"
	// No newline at its end: the rule's lines must not join the last one.
	const own = "*.txt merge=union\n*.json merge=union"
	conflicted := func(t *testing.T, place func(t *testing.T, dir string)) []string {
		t.Helper()
		// A home with no attributes file, whatever this machine's has.
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir := twoSided(t, git, shard, notes)
		place(t, dir)
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		rule := ruleFor(t, r, FileGlob{Dir: "board/tasks", Name: "*.json"})
		if err := r.RebaseUpstream(ctx, "main", rule); err == nil {
			t.Fatal("the rebase must stop")
		}
		paths := r.ConflictedPaths(ctx)
		slices.Sort(paths)
		return paths
	}
	write := func(t *testing.T, file string) {
		t.Helper()
		writeFile(t, filepath.Dir(file), filepath.Base(file), own)
	}
	for _, c := range []struct {
		name  string
		place func(t *testing.T, dir string)
	}{
		{"core.attributesFile", func(t *testing.T, dir string) {
			file := filepath.Join(t.TempDir(), "my attributes")
			write(t, file)
			gittest.RunGit(t, git, dir, "config", "core.attributesFile", file)
		}},
		{"core.attributesFile, relative", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, ".git", "mine"))
			gittest.RunGit(t, git, dir, "config", "core.attributesFile", ".git/mine")
		}},
		{"$XDG_CONFIG_HOME/git/attributes", func(t *testing.T, _ string) {
			write(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "git", "attributes"))
		}},
		{"$HOME/.config/git/attributes", func(t *testing.T, _ string) {
			home := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("HOME", home)
			write(t, filepath.Join(home, ".config", "git", "attributes"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := conflicted(t, c.place); !slices.Equal(got, []string{shard}) {
				t.Errorf("conflicted paths = %v; want %s alone: the operator's rule merges %s, and the rule of the rebase "+
					"outranks theirs for the shard", got, shard, notes)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		if got := conflicted(t, func(*testing.T, string) {}); !slices.Equal(got, []string{shard, notes}) {
			t.Errorf("conflicted paths = %v; want both files, with no rule of the operator's for %s", got, notes)
		}
	})
}

// A .gitattributes of the tree the rebase replays the commits in, and the
// clone's info/attributes, outrank the rule: one that sets `merge` for the
// files would have git merge them by line with nothing to say so. The rule is
// not made then, and the error names both places and the way on. A rule that
// only this side's tree still has is not in the rebase's way.
func TestNoLineMergeRefusesWhereAnotherRuleOutranksIt(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	const path = "board/tasks/t-1.json"
	glob := FileGlob{Dir: "board/tasks", Name: "*.json"}
	refused := func(t *testing.T, dir string, said string) {
		t.Helper()
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		rule, err := r.NoLineMerge(ctx, strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "main")), glob)
		t.Cleanup(rule.Close)
		fe := core.AsError(err)
		if rule != nil || fe == nil || fe.Kind != core.KindGitFailed {
			t.Fatalf("NoLineMerge = %v, %+v; want no rule and git-failed", rule, err)
		}
		main := strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "--short=12", "main"))
		for _, want := range []string{
			"`merge` is `" + said + "` for board/tasks/*.json in " + main + ", the commit this sync rebases onto",
			"A rule in a .gitattributes of that commit, or in " + filepath.Join(r.Toplevel(), ".git", "info", "attributes") + ", outranks",
			"commit its removal and push that with git itself. Then re-run `furrow sync`",
		} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("the message must carry %q: %s", want, fe.Msg)
			}
		}
	}

	t.Run("a .gitattributes upstream", func(t *testing.T) {
		t.Parallel()
		dir := twoSided(t, git, path)
		gittest.RunGit(t, git, dir, "checkout", "-q", "main")
		commitFiles(t, git, dir, "a rule of the repository's", map[string]string{".gitattributes": "*.json merge=union\n"})
		gittest.RunGit(t, git, dir, "checkout", "-q", "side")
		refused(t, dir, "union")
	})
	t.Run("info/attributes", func(t *testing.T) {
		t.Parallel()
		dir := twoSided(t, git, path)
		writeFile(t, dir, ".git/info/attributes", "/board/tasks/* merge\n")
		refused(t, dir, "set")
	})
	t.Run("a .gitattributes upstream has dropped", func(t *testing.T) {
		t.Parallel()
		dir := initRepo(t, git)
		commitFiles(t, git, dir, "base", map[string]string{path: fields(""), ".gitattributes": "*.json merge=union\n"})
		gittest.RunGit(t, git, dir, "branch", "side")
		gittest.RunGit(t, git, dir, "rm", "-q", ".gitattributes")
		commitFiles(t, git, dir, "main", map[string]string{path: fields("g")})
		gittest.RunGit(t, git, dir, "checkout", "-q", "side")
		commitFiles(t, git, dir, "side", map[string]string{path: fields("a")})
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.RebaseUpstream(ctx, "main", ruleFor(t, r, glob)); err == nil {
			t.Error("the rebase must stop on the file both sides changed: upstream's tree, which it replays the commit in, has no rule")
		}
	})
}

// A git older than 2.40 cannot be asked what a commit's tree answers. The rule
// is made there all the same, unchecked: a sync must not need a newer git than
// its rebase does.
func TestNoLineMergeIsMadeUncheckedByAGitWithoutSource(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for an old git is a shell script")
	}
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := twoSided(t, git, "board/tasks/t-1.json")
	old := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in --source=*) echo \"error: unknown option \\`${a#--}'\" >&2; exit 129;; esac; done\n" +
		"exec " + core.ShellQuote(git) + " \"$@\"\n"
	if err := os.WriteFile(old, []byte(script), 0o755); err != nil { //nolint:gosec // a script the test runs
		t.Fatal(err)
	}
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	r.git = old
	if err := r.RebaseUpstream(ctx, "main", ruleFor(t, r, FileGlob{Dir: "board/tasks", Name: "*.json"})); err == nil {
		t.Error("the rebase must stop on the file both sides changed")
	}
}

// The rule's file is one process's, in the temporary directory, and is gone
// when the rule is closed or was refused.
func TestNoLineMergeLeavesNoFileBehind(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	tmp := t.TempDir()
	dir := twoSided(t, git, "board/tasks/t-1.json")
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	left := func() []string {
		t.Helper()
		entries, err := os.ReadDir(tmp)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		return names
	}
	t.Setenv("TMPDIR", tmp)
	glob := FileGlob{Dir: "board/tasks", Name: "*.json"}
	rule, err := r.NoLineMerge(ctx, "main", glob)
	if err != nil {
		t.Fatal(err)
	}
	if got := left(); len(got) != 1 || filepath.Join(tmp, got[0]) != rule.file {
		t.Fatalf("the temporary directory holds %v, want the rule's file %s alone", got, rule.file)
	}
	rule.Close()
	if got := left(); len(got) != 0 {
		t.Errorf("after Close the temporary directory holds %v", got)
	}

	writeFile(t, dir, ".git/info/attributes", "*.json merge=union\n")
	if rule, err := r.NoLineMerge(ctx, "main", glob); err == nil {
		rule.Close()
		t.Fatal("NoLineMerge must refuse under an info/attributes that outranks it")
	}
	if got := left(); len(got) != 0 {
		t.Errorf("after a refusal the temporary directory holds %v", got)
	}

	// A temporary directory the file cannot be made in stops the call, with the
	// directory and the way on in its error.
	missing := filepath.Join(tmp, "missing")
	t.Setenv("TMPDIR", missing)
	if rule, err := r.NoLineMerge(ctx, "main", glob); rule != nil || err == nil {
		rule.Close()
		t.Fatalf("NoLineMerge with no temporary directory = %v, %v; want it refused", rule, err)
	} else if fe := core.AsError(err); fe == nil || fe.Kind != core.KindGitFailed ||
		!strings.Contains(fe.Msg, "Make "+missing+" writable for this user, then re-run `furrow sync`") {
		t.Errorf("NoLineMerge with no temporary directory = %+v; want git-failed that names the directory and the way on", err)
	}
	t.Setenv("TMPDIR", tmp)

	// No rule to make is no file, and nil is a rule to every step.
	none, err := r.NoLineMerge(ctx, "main")
	if none != nil || err != nil {
		t.Errorf("NoLineMerge of no file = %v, %v; want no rule", none, err)
	}
	none.Close()
	if got := none.config(); got != nil {
		t.Errorf("the config of no rule = %v", got)
	}
}
