package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// initRepo creates a git repo with committable identity and one base commit.
func initRepo(t *testing.T, git string) string {
	t.Helper()
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	gittest.RunGit(t, git, dir, "config", "user.name", "t")
	gittest.RunGit(t, git, dir, "config", "user.email", "t@e")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-q", "-m", "base")
	return dir
}

func TestOpenOutsideGitIsValidation(t *testing.T) {
	gittest.GitOrSkip(t)
	_, err := Open(context.Background(), t.TempDir())
	if err == nil {
		t.Fatal("Open outside a git repo must fail")
	}
	if got := core.ExitCode(err); got != int(core.CodeValidation) {
		t.Errorf("exit = %d, want %d (validation)", got, core.CodeValidation)
	}
}

func TestOpenResolvesToplevelFromSubdir(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	sub := filepath.Join(dir, ".furrow")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	// macOS tempdirs live under /var -> /private/var; compare resolved paths.
	wantTop, _ := filepath.EvalSymlinks(dir)
	gotTop, _ := filepath.EvalSymlinks(r.Toplevel())
	if gotTop != wantTop {
		t.Errorf("Toplevel = %q, want %q", gotTop, wantTop)
	}
	if spec := r.DirSpec(); spec != ".furrow" {
		t.Errorf("DirSpec = %q, want .furrow", spec)
	}
	top, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if spec := top.DirSpec(); spec != "." {
		t.Errorf("DirSpec at the toplevel = %q, want .", spec)
	}
}

// DirSpec is the prefix of the paths git prints for the directory, however
// the caller spelled it: a git with core.precomposeUnicode (the macOS default)
// prints a name the disk holds decomposed (NFD) precomposed, and a spec
// spelled as the caller's path prefixed none of them (t-re4r). Where git
// prints names as the disk holds them, the two spellings are one.
func TestDirSpecPrefixesThePathsGitPrints(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	sub := filepath.Join(dir, "e\u0301", ".furrow") // é, decomposed
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "meta.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	spec := r.DirSpec()
	changes, err := r.DirtyChanges(context.Background(), spec)
	if err != nil || len(changes) != 1 {
		t.Fatalf("DirtyChanges(%q) = %v, %v; want the one file", spec, changes, err)
	}
	if want := spec + "/meta.json"; changes[0].Path != want {
		t.Errorf("git printed %q (% x) under DirSpec %q (% x)", changes[0].Path, changes[0].Path, spec, spec)
	}
}

// The auto-commit is pathspec-limited: a dirty file OUTSIDE .furrow must
// survive uncommitted — sweeping a user's notes into a sync commit is the
// exact failure the pathspec exists to prevent.
func TestCommitIsPathspecLimited(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	fdir := filepath.Join(dir, ".furrow")
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "meta.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("private\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := Open(context.Background(), fdir)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := r.DirtyChanges(context.Background(), ".furrow")
	if err != nil || len(changed) == 0 {
		t.Fatalf("DirtyChanges = %v, %v; want a non-empty list, nil", changed, err)
	}
	if err := r.Commit(context.Background(), "test: sync", ".furrow"); err != nil {
		t.Fatal(err)
	}

	status := gittest.RunGit(t, git, dir, "status", "--porcelain")
	if !strings.Contains(status, "notes.md") {
		t.Errorf("notes.md must stay uncommitted, status:\n%s", status)
	}
	if strings.Contains(status, ".furrow") {
		t.Errorf(".furrow must be committed, status:\n%s", status)
	}
	if changed, _ := r.DirtyChanges(context.Background(), ".furrow"); len(changed) != 0 {
		t.Errorf("DirtyChanges must be empty after the commit, got %v", changed)
	}
}

// A path is the file it names, and no pattern: `b [1]/f` took in `b 1/f`, which
// the commit then held too, and where the commit alone was told otherwise the
// add before it had still staged the second file (t-rxzd).
func TestCommitTakesAPathAsTheFileItNames(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	write := func(content string) {
		t.Helper()
		for _, name := range []string{"b [1]/f", "b 1/f"} {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("shared\n")
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-q", "-m", "two files")
	write("written\n")

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "test: sync", "b [1]/f"); err != nil {
		t.Fatal(err)
	}
	if got := gittest.RunGit(t, git, dir, "show", "--name-only", "--format=", "-z", "HEAD"); got != "b [1]/f\x00" {
		t.Errorf("the commit holds %q; want the one file it was given", got)
	}
	if got := gittest.RunGit(t, git, dir, "status", "--porcelain", "-z"); got != " M b 1/f\x00" {
		t.Errorf("status = %q; want the file beside it modified and not staged", got)
	}
}

// DirtyChanges enumerates the dirty paths under a pathspec, tagging untracked
// files, and a variadic Commit of only the shard/meta paths leaves a modified
// body dirty — the two primitives app.Sync's class-split is built on.
func TestDirtyChangesTagsUntrackedAndScopesCommit(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	fdir := filepath.Join(dir, ".furrow")
	bdir := filepath.Join(fdir, "bodies")
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	bodyPath := filepath.Join(bdir, "t-1.md")
	if err := os.WriteFile(bodyPath, []byte("# one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), fdir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "seed", ".furrow"); err != nil { // body now tracked + committed
		t.Fatal(err)
	}
	if err := os.WriteFile(bodyPath, []byte("# one\n\nedited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "meta.json"), []byte("{\"schema_version\":3}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changes, err := r.DirtyChanges(context.Background(), ".furrow")
	if err != nil {
		t.Fatal(err)
	}
	untracked := map[string]bool{}
	seen := map[string]bool{}
	for _, c := range changes {
		seen[c.Path] = true
		untracked[c.Path] = c.Untracked
	}
	if !seen[".furrow/bodies/t-1.md"] || untracked[".furrow/bodies/t-1.md"] {
		t.Errorf("modified body: seen=%v untracked=%v; want seen, tracked", seen[".furrow/bodies/t-1.md"], untracked[".furrow/bodies/t-1.md"])
	}
	if !seen[".furrow/meta.json"] || !untracked[".furrow/meta.json"] {
		t.Errorf("new meta.json: seen=%v untracked=%v; want seen, untracked", seen[".furrow/meta.json"], untracked[".furrow/meta.json"])
	}

	if err := r.Commit(context.Background(), "meta only", ".furrow/meta.json"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(gittest.RunGit(t, git, dir, "status", "--porcelain", "--", ".furrow/bodies/t-1.md")) == "" {
		t.Error("modified body must remain uncommitted after a meta-only commit")
	}
}

// Push against a remote that moved is classified ErrNonFastForward — the push
// failure Sync retries (pull once, push again).
func TestPushClassifiesNonFastForward(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")

	seed := initRepo(t, git)
	gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")

	cloneDir := filepath.Join(t.TempDir(), "b")
	gittest.RunGit(t, git, filepath.Dir(cloneDir), "clone", "-q", origin, cloneDir)
	gittest.RunGit(t, git, cloneDir, "config", "user.name", "t")
	gittest.RunGit(t, git, cloneDir, "config", "user.email", "t@e")

	// Remote moves ahead (seed pushes a new commit)…
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, seed, "add", "-A")
	gittest.RunGit(t, git, seed, "commit", "-q", "-m", "ahead")
	gittest.RunGit(t, git, seed, "push", "-q")

	// …while the clone commits its own and pushes without pulling.
	if err := os.WriteFile(filepath.Join(cloneDir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneDir, "add", "-A")
	gittest.RunGit(t, git, cloneDir, "commit", "-q", "-m", "behind")

	r, err := Open(context.Background(), cloneDir)
	if err != nil {
		t.Fatal(err)
	}
	err = r.Push(context.Background(), "main", r.Head(context.Background()), 0)
	if err == nil {
		t.Fatal("push from a behind clone must fail")
	}
	if !errors.Is(err, ErrNonFastForward) {
		t.Errorf("want ErrNonFastForward, got: %v", err)
	}
}

func TestMidOperationDetectsMerge(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)

	// Build two diverging branches editing the same file, then start a merge
	// that conflicts — MERGE_HEAD exists while it is unresolved.
	gittest.RunGit(t, git, dir, "checkout", "-q", "-b", "x")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("from x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "commit", "-aqm", "x")
	gittest.RunGit(t, git, dir, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "commit", "-aqm", "y")
	cmd := exec.Command(git, "merge", "x")
	cmd.Dir = dir
	_ = cmd.Run() // expected to fail with a conflict

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	op, busy := r.MidOperation(context.Background())
	if !busy || op != "merge" {
		t.Errorf("MidOperation = %q,%v; want merge,true", op, busy)
	}
}

// isRebaseRefusedToStart fires only on git's refusal to begin over a rebase
// or am already midway (exit 128, a line starting "fatal: ..."), never on a
// conflict stop of the call's own rebase whose commit subject quotes the
// phrase (exit 1, "error: could not apply ...").
func TestIsRebaseRefusedToStart(t *testing.T) {
	const merge = "fatal: It seems that there is already a rebase-merge directory, and\nI wonder if you are in the middle of another rebase.  If that is the\n"
	const apply = "fatal: It seems that there is already a rebase-apply directory, and\nI wonder if you are in the middle of another rebase.  If that is the\n"
	const am = "fatal: It looks like 'git am' is in progress. Cannot rebase.\n"
	const stop = "error: could not apply 1a2b3c4... docs: explain 'there is already a rebase-merge directory'\n" +
		"hint: Resolve all conflicts manually, mark them as resolved with\n"
	tests := []struct {
		name   string
		exit   int
		stderr string
		want   bool
	}{
		{"rebase-merge refusal", 128, merge, true},
		{"rebase-apply refusal", 128, apply, true},
		{"git am refusal", 128, am, true},
		{"own conflict stop quoting the phrase in a subject", 1, stop, false},
		{"own conflict stop quoting a fatal line in a subject", 1, "error: could not apply 1a2b3c4... " + am, false},
		{"a refusal line with exit 1", 1, merge, false},
		{"exit 128 without a refusal line", 128, "fatal: invalid upstream '@{u}'\n", false},
		{"a refusal prefix on a later line with exit 128", 128,
			"error: The following untracked working tree files would be overwritten by reset:\n\tx\n" + merge, false},
		{"empty stderr", 128, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRebaseRefusedToStart(tc.exit, tc.stderr); got != tc.want {
				t.Errorf("isRebaseRefusedToStart(%d, %q) = %v, want %v", tc.exit, tc.stderr, got, tc.want)
			}
		})
	}
}

// isTransientRace must fire on the concurrent-writer signatures a shared
// checkout produces (a co-writer's fetch clobbering FETCH_HEAD or contending a
// ref/index lock) and NOT on a genuine conflict, a non-fast-forward, or an
// ordinary failure — misclassifying either of the latter as transient would
// spin the retry loop on an error that never clears.
func TestIsTransientRace(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   bool
	}{
		{"multiple branches (FETCH_HEAD clobbered)", "fatal: Cannot rebase onto multiple branches.", true},
		{"cannot lock ref during fetch", "error: cannot lock ref 'refs/remotes/origin/main': is at 0000 but expected 1111", true},
		{"unable to update local ref", "error: unable to update local ref refs/remotes/origin/main", true},
		{"index.lock held by a co-writer", "fatal: Unable to create '/b/.git/index.lock': File exists.", true},
		{"another git process running", "fatal: Another git process seems to be running this repository", true},
		{"a real rebase conflict is NOT transient", "CONFLICT (content): Merge conflict in .furrow/tasks/t-k3m9p.json", false},
		{"a non-fast-forward push is NOT transient", "! [rejected]        main -> main (non-fast-forward)", false},
		{"an ordinary failure is NOT transient", "fatal: not a git repository", false},
		{"empty stderr", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientRace(tc.stderr); got != tc.want {
				t.Errorf("isTransientRace(%q) = %v, want %v", tc.stderr, got, tc.want)
			}
		})
	}
}

// AheadBehind reads only local knowledge (no fetch), so the counts move when
// commits land locally or a fetch updates the tracking ref — exactly what
// `furrow doctor` reports.
func TestAheadBehind(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()

	t.Run("no upstream is a state, not an error", func(t *testing.T) {
		dir := initRepo(t, git)
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		ahead, behind, hasUpstream, err := r.AheadBehind(ctx)
		if err != nil {
			t.Fatalf("AheadBehind on an upstream-less repo must not error: %v", err)
		}
		if hasUpstream || ahead != 0 || behind != 0 {
			t.Errorf("got ahead=%d behind=%d hasUpstream=%t, want 0/0/false", ahead, behind, hasUpstream)
		}
	})

	// A repository that has not been pushed yet has no upstream to compare
	// against, in git's two other wordings for it: "no such branch" (no commits,
	// no upstream configured) and "ambiguous argument '@{u}'" (a clone of an
	// empty remote: the upstream is configured and names no ref). Both were
	// git-failed, which doctor and board printed as "unavailable" (t-g0s9).
	notPushed := func(t *testing.T, dir string) {
		t.Helper()
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if tracked, err := r.HasUpstream(ctx); err != nil || tracked {
			t.Errorf("HasUpstream = %t, %v; want false, nil", tracked, err)
		}
		if ahead, behind, hasUpstream, err := r.AheadBehind(ctx); err != nil || hasUpstream || ahead != 0 || behind != 0 {
			t.Errorf("AheadBehind = %d/%d/%t, %v; want 0/0/false, nil", ahead, behind, hasUpstream, err)
		}
	}
	t.Run("a repo with no commits has no upstream", func(t *testing.T) {
		dir := t.TempDir()
		gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
		notPushed(t, dir)
	})
	t.Run("a clone of an empty remote has no upstream until its first push", func(t *testing.T) {
		origin := t.TempDir()
		gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
		dir := filepath.Join(t.TempDir(), "c")
		gittest.RunGit(t, git, filepath.Dir(dir), "clone", "-q", origin, dir)
		gittest.RunGit(t, git, dir, "config", "user.name", "t")
		gittest.RunGit(t, git, dir, "config", "user.email", "t@e")
		notPushed(t, dir) // no commit yet
		gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "first")
		notPushed(t, dir) // a commit, never pushed
		gittest.RunGit(t, git, dir, "push", "-q", "-u", "origin", "main")
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if tracked, err := r.HasUpstream(ctx); err != nil || !tracked {
			t.Errorf("after the first push HasUpstream = %t, %v; want true, nil", tracked, err)
		}
	})

	t.Run("counts local commits as ahead and fetched ones as behind", func(t *testing.T) {
		origin := t.TempDir()
		gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
		seed := initRepo(t, git)
		gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
		gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")

		cloneDir := filepath.Join(t.TempDir(), "b")
		gittest.RunGit(t, git, filepath.Dir(cloneDir), "clone", "-q", origin, cloneDir)
		gittest.RunGit(t, git, cloneDir, "config", "user.name", "t")
		gittest.RunGit(t, git, cloneDir, "config", "user.email", "t@e")

		r, err := Open(ctx, cloneDir)
		if err != nil {
			t.Fatal(err)
		}
		ahead, behind, hasUpstream, err := r.AheadBehind(ctx)
		if err != nil || !hasUpstream || ahead != 0 || behind != 0 {
			t.Fatalf("fresh clone: got ahead=%d behind=%d hasUpstream=%t err=%v, want 0/0/true/nil", ahead, behind, hasUpstream, err)
		}

		// A local commit -> ahead 1.
		if err := os.WriteFile(filepath.Join(cloneDir, "b.txt"), []byte("b\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, cloneDir, "add", "-A")
		gittest.RunGit(t, git, cloneDir, "commit", "-q", "-m", "local")

		// The remote moves too (seed pushes), and the clone FETCHES (no rebase) —
		// so the tracking ref knows, the way a real stale board does.
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, seed, "add", "-A")
		gittest.RunGit(t, git, seed, "commit", "-q", "-m", "remote")
		gittest.RunGit(t, git, seed, "push", "-q")
		gittest.RunGit(t, git, cloneDir, "fetch", "-q")

		ahead, behind, hasUpstream, err = r.AheadBehind(ctx)
		if err != nil || !hasUpstream {
			t.Fatalf("AheadBehind: hasUpstream=%t err=%v, want true/nil", hasUpstream, err)
		}
		if ahead != 1 || behind != 1 {
			t.Errorf("got ahead=%d behind=%d, want 1/1", ahead, behind)
		}
	})
}

// TestRunGitForcesCLocale pins that furrow's git subprocesses run under LC_ALL=C
// regardless of the caller's locale. furrow classifies transient sync races by
// matching English git stderr substrings (isTransientRace); a localized git
// (e.g. LANG=ja_JP) would defeat that and misread a retryable race as a
// permanent failure. A fake "git" reports the locale vars it actually receives.
func TestRunGitForcesCLocale(t *testing.T) {
	// a non-C locale in the environment must NOT reach git
	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	t.Setenv("LANG", "ja_JP.UTF-8")
	t.Setenv("LANGUAGE", "ja")

	dir := t.TempDir()
	fake := filepath.Join(dir, "git")
	script := "#!/bin/sh\necho \"LC_ALL=[$LC_ALL]\"\necho \"LANGUAGE=[$LANGUAGE]\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out, _, err := runGit(context.Background(), fake, dir, "status")
	if err != nil {
		t.Fatalf("runGit(fake git): %v", err)
	}
	if !strings.Contains(out, "LC_ALL=[C]") {
		t.Errorf("git must run under LC_ALL=C, got: %q", strings.TrimSpace(out))
	}
	if !strings.Contains(out, "LANGUAGE=[]") {
		t.Errorf("LANGUAGE must be cleared (it overrides LC_ALL for gettext), got: %q", strings.TrimSpace(out))
	}
}

// A push a pre-push hook refused says why in the hook's own words, which match
// none of errorLine's error:/fatal:/! prefixes: all of them in the details, on
// whichever stream the hook wrote, and the last three in the message. The
// reason once died in runGit's buffer and the operator saw only pushed=false
// (t-7kvj, measured on the projects board whose only gate is this hook). Then
// the details had it and the message was git's "failed to push some refs", and
// a hook that wrote to stdout was heard nowhere (t-hqp5).
func TestPushSaysWhyAHookRefused(t *testing.T) {
	git := gittest.GitOrSkip(t)
	for name, tc := range map[string]struct {
		hook string
		want string // the message after "git push: "; "" for git's own closing line
		all  []string
	}{
		"on stderr": {
			hook: "{ echo 'error  epic-required: t-xxxxx is filed under no epic'; echo; echo 'pre-push: projects lint found errors'; echo 'escape hatch: git push --no-verify'; } >&2",
			want: "error  epic-required: t-xxxxx is filed under no epic; pre-push: projects lint found errors; escape hatch: git push --no-verify",
		},
		"on stdout, at length": {
			hook: "for n in 1 2 3 4 5; do echo \"epic-required: t-$n\"; done",
			want: "… (2 more before these); epic-required: t-3; epic-required: t-4; epic-required: t-5",
			all:  []string{"epic-required: t-1\nepic-required: t-2\n"},
		},
		"on both, in the order written": {
			hook: "echo 'checked 3 shards'; echo 'lint: 1 error' >&2; echo 'bypass: git push --no-verify'",
			want: "checked 3 shards; lint: 1 error; bypass: git push --no-verify",
		},
		// Its child's "fatal:" was the whole message: the first such line.
		"after a git of its own failed": {
			hook: "echo 'fatal: Not a valid commit name 0123' >&2; echo 'non-fast-forward push: pull first' >&2",
			want: "fatal: Not a valid commit name 0123; non-fast-forward push: pull first",
		},
		"without a word": {},
	} {
		t.Run(name, func(t *testing.T) {
			dir, origin := pushClone(t, git)
			if err := os.WriteFile(filepath.Join(dir, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\n"+tc.hook+"\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			r, err := Open(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			pushErr := r.Push(context.Background(), "main", r.Head(context.Background()), 0)
			var fe *core.Error
			if !errors.As(pushErr, &fe) || fe.Kind != core.KindGitFailed || fe.Retryable {
				t.Fatalf("push = %v, want kind git-failed, not retryable", pushErr)
			}
			closing := "error: failed to push some refs to '" + origin + "'"
			want := tc.want
			if want == "" {
				want = closing
			}
			if fe.Msg != "git push: "+want {
				t.Errorf("message = %q\nwant      %q", fe.Msg, "git push: "+want)
			}
			m, _ := fe.Details.(map[string]any)
			said, _ := m["stderr"].(string)
			if m["command"] != CommandPush || !strings.HasSuffix(said, closing) {
				t.Errorf("details = %#v; want the command and all that the push printed, down to git's closing line", fe.Details)
			}
			for _, part := range append(tc.all, strings.Split(strings.TrimPrefix(tc.want, "… (2 more before these); "), "; ")...) {
				if !strings.Contains(said, part) {
					t.Errorf("details.stderr lacks %q:\n%s", part, said)
				}
			}
		})
	}
}

// A git that died before the push began says why in its "fatal:" line and puts
// advice after it, so the end of what it printed is no reason. A push with
// no closing line keeps errorLine's pick.
func TestPushWordsOfAGitThatDiedBeforeThePush(t *testing.T) {
	for said, want := range map[string]string{
		"fatal: unable to access 'https://x/': Could not resolve host: x\n":                                          "fatal: unable to access 'https://x/': Could not resolve host: x",
		"git@x: Permission denied (publickey).\nfatal: Could not read from remote repository.\n\nPlease make sure\n": "fatal: Could not read from remote repository.",
		"lint: 1 error\n" + pushClosing + "'x'\n":                                                                    "lint: 1 error",
		pushClosing + "'x'\n": pushClosing + "'x'",
	} {
		if got := pushWords(said, errors.New("exit status 1")); got != want {
			t.Errorf("pushWords(%q) = %q, want %q", said, got, want)
		}
	}
}

// A commit a hook of the repository refused says why as a push does. git sends
// a commit hook's stdout to stderr, and the message was the first line of
// that: what the hook set out to check.
func TestCommitSaysWhyAHookRefused(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	hook := "#!/bin/sh\necho 'hook: checking...'\necho\necho 'bad message: needs ticket id'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "hooks", "commit-msg"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	fe := core.AsError(r.Commit(context.Background(), "no ticket", "README"))
	if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable {
		t.Fatalf("commit = %+v, want kind git-failed, not retryable", fe)
	}
	if want := "git commit: hook: checking...; bad message: needs ticket id"; fe.Msg != want {
		t.Errorf("message = %q\nwant      %q", fe.Msg, want)
	}
	m, _ := fe.Details.(map[string]any)
	if m["command"] != CommandCommit || m["stderr"] != "hook: checking...\n\nbad message: needs ticket id" {
		t.Errorf("details = %#v; want the command and all the hook printed", fe.Details)
	}
}

// The verdict on a failed push is read off git's stderr. A lost race must be
// pushed again in every wording a server has for it, or a close from CI is lost
// (t-3t68), and a rule of the remote's must not, or a caller repeats it for ever.
// A reason nobody listed counts as a race, which sync gives up by itself.
func TestClassifyPushWordings(t *testing.T) {
	for _, tc := range []struct {
		stderr string
		want   pushVerdict
	}{
		{" ! [rejected]        main -> main (non-fast-forward)", pushRaced},
		{" ! [rejected]        main -> main (fetch first)", pushRaced},
		{" ! [remote rejected] main -> main (incorrect old value provided)", pushRaced},
		{" ! [remote rejected] main -> main (reference already exists)", pushRaced},
		{" ! [remote rejected] main -> main (failed to update ref)", pushRaced},
		{" ! [remote rejected] main -> main (cannot lock ref 'refs/heads/main': is at X but expected Y)", pushRaced},
		{" ! [remote rejected] hook-declined -> hook-declined (cannot lock ref 'refs/heads/hook-declined': is at X but expected Y)", pushRaced},
		{" ! [remote rejected] main -> main (words of tomorrow)", pushRaced},

		{" ! [remote rejected] main -> main (pre-receive hook declined)", pushRefused},
		{" ! [remote rejected] main -> main (hook declined)", pushRefused},
		{" ! [remote rejected] main -> main (protected branch hook declined)", pushRefused},
		{" ! [remote rejected] main -> main (push declined due to repository rule violations)", pushRefused},
		{" ! [remote rejected] main -> main (refusing to allow an OAuth App to create or update workflow `.github/workflows/ci.yml` without `workflow` scope)", pushRefused},
		{" ! [remote rejected] main -> main (branch is currently checked out)", pushRefused},
		{" ! [remote rejected] main -> main (deny updating a hidden ref)", pushRefused},

		// Nobody won a race here, and no re-run stores the pack.
		{"error: remote unpack failed: unable to create temporary object directory\n ! [remote rejected] main -> main (unpacker error)", pushUnstored},
		{" ! [remote rejected] main -> main (unpacker error)\n ! [remote rejected] dev -> dev (unpacker error)", pushUnstored},
		{" ! [rejected]        main -> main (unpacker error)", pushRaced},

		// Two refs in one push: the one that raced can still go through.
		{" ! [remote rejected] main -> main (hook declined)\n ! [rejected]        dev -> dev (fetch first)", pushRaced},
		// What a hook prints is not git's verdict.
		{"remote: ! [rejected] fetch first\n ! [remote rejected] main -> main (pre-receive hook declined)", pushRefused},
		{"lint: non-fast-forward, fetch first\nerror: failed to push some refs to 'x'", pushFailed},
		{"remote: error: GH006: Protected branch update failed", pushFailed},
		{"fatal: unable to access 'https://…': Could not resolve host", pushFailed},
		{"", pushFailed},
	} {
		if got, _ := classifyPush(tc.stderr); got != tc.want {
			t.Errorf("classifyPush(%q) = %v, want %v", tc.stderr, got, tc.want)
		}
	}
}

// What the server said is what the reader of a refused push needs, so the
// message quotes it: on one line, not all of a long answer, and not the
// progress a server mixes in. An operator who has git colour everything gets the
// same verdict.
func TestPushQuotesTheRemoteThatRefused(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	dir := initRepo(t, git)
	gittest.RunGit(t, git, dir, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, dir, "push", "-q", "-u", "origin", "main")
	for _, key := range []string{"color.ui", "color.push", "color.transport", "color.remote"} {
		gittest.RunGit(t, git, dir, "config", key, "always")
	}
	script := "#!/bin/sh\nprintf 'Resolving deltas: 50%%\\rResolving deltas: 100%%, done.\\n' >&2\n" +
		"for w in 'error: the board has lint errors' '' 'epic-required: t-1' 'epic-required: t-2' 'epic-required: t-3' 'ask the owner'; do echo \"$w\" >&2; done\nexit 1\n"
	if err := os.WriteFile(filepath.Join(origin, "hooks", "pre-receive"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "refused")

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	head := r.Head(context.Background())
	pushErr := r.Push(context.Background(), "main", head, 0)
	fe := core.AsError(pushErr)
	if !errors.Is(pushErr, ErrRemoteRefused) || errors.Is(pushErr, ErrNonFastForward) || fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable {
		t.Fatalf("push = %+v; want ErrRemoteRefused around a git-failed that is not retryable", pushErr)
	}
	// git names what it was given to send: the commit, and not the branch.
	want := "git push: ! [remote rejected] " + head + " -> main (pre-receive hook declined); the remote said: " +
		"error: the board has lint errors; epic-required: t-1; epic-required: t-2; … (2 more in details.stderr)"
	if fe.Msg != want {
		t.Errorf("message = %q\nwant      %q", fe.Msg, want)
	}
	if m, _ := fe.Details.(map[string]any); !strings.Contains(fmt.Sprint(m["stderr"]), "ask the owner") {
		t.Errorf("details = %v; want all the remote said", fe.Details)
	}
}

// A remote that cannot store what it is sent refuses every ref with git's
// "unpacker error". No co-writer is behind that, so it is neither the race it
// was read as nor a rule of the remote's, and the message has git's own line
// on why the unpacking failed.
func TestPushSaysTheRemoteCouldNotStoreIt(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this user may not write")
	}
	git := gittest.GitOrSkip(t)
	dir, origin := pushClone(t, git)
	objects := filepath.Join(origin, "objects")
	if err := os.Chmod(objects, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(objects, 0o755) })

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	head := r.Head(context.Background())
	pushErr := r.Push(context.Background(), "main", head, 0)
	fe := core.AsError(pushErr)
	if !errors.Is(pushErr, ErrRemoteUnpack) || errors.Is(pushErr, ErrNonFastForward) || errors.Is(pushErr, ErrRemoteRefused) ||
		fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable {
		t.Fatalf("push = %+v; want ErrRemoteUnpack around a git-failed that is not retryable", pushErr)
	}
	if want := "git push: ! [remote rejected] " + head + " -> main (unpacker error); error: remote unpack failed: "; !strings.HasPrefix(fe.Msg, want) {
		t.Errorf("message = %q\nwant it to begin %q", fe.Msg, want)
	}
	if m, _ := fe.Details.(map[string]any); m["command"] != CommandPush || !strings.Contains(fmt.Sprint(m["stderr"]), "unpacker error") {
		t.Errorf("details = %v; want all that the push printed", fe.Details)
	}
}

// The tracking ref answers for the push's target while the last fetch found the
// branch there, also when a push from this checkout has moved the ref since: in
// a checkout with several writers that is the usual state of things.
func TestPushTargetFetched(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	dir := initRepo(t, git)
	gittest.RunGit(t, git, dir, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, dir, "push", "-q", "-u", "origin", "main")
	gittest.RunGit(t, git, dir, "config", "fetch.prune", "false")
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	expect := func(want bool, when string) {
		t.Helper()
		if got := r.PushTargetFetched(context.Background(), "main"); got != want {
			t.Errorf("%s: PushTargetFetched = %v, want %v", when, got, want)
		}
	}
	fetch := func() {
		t.Helper()
		if err := r.Fetch(context.Background(), "", 0); err != nil {
			t.Fatal(err)
		}
	}
	fetch()
	expect(true, "after a fetch")
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "a co-writer's")
	gittest.RunGit(t, git, dir, "push", "-q")
	expect(true, "after a push that followed the fetch")
	gittest.RunGit(t, git, origin, "branch", "-m", "main", "trunk")
	fetch()
	expect(false, "after a fetch that found the branch gone")
	gittest.RunGit(t, git, dir, "fetch", "-q", "origin", "trunk")
	expect(false, "after a co-writer's fetch of another branch")
}

// The reads behind sync's switch disclosure — which files the unpushed
// commits moved (ChangedFiles against @{upstream}) and a file's bytes on
// either side (FileAt) — must answer the same under any operator git config.
// The disclosure once read a patch, and diff.noprefix, diff.mnemonicPrefix and
// `color.ui = always` each silenced it (t-3t68); the forms read now are not
// touched by them, and this holds that.
func TestUnpushedChangesReadTheSameUnderOperatorDiffConfig(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	seed := initRepo(t, git)
	shard := filepath.Join(seed, "epic.json")
	if err := os.WriteFile(shard, []byte("{\"active\": false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, seed, "add", "-A")
	gittest.RunGit(t, git, seed, "commit", "-q", "-m", "published")
	gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")
	for _, kv := range [][2]string{{"diff.noprefix", "true"}, {"diff.mnemonicPrefix", "true"}, {"color.ui", "always"}} {
		gittest.RunGit(t, git, seed, "config", kv[0], kv[1])
	}

	if err := os.WriteFile(shard, []byte("{\"active\": true}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "new.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, seed, "add", "-A")
	gittest.RunGit(t, git, seed, "commit", "-q", "-m", "unpushed")

	r, err := Open(context.Background(), seed)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got := r.ChangedFiles(ctx, "@{upstream}", "HEAD", ".")
	want := []FileChange{{Status: 'M', Path: "epic.json"}, {Status: 'A', Path: "new.json"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedFiles(@{upstream}..HEAD) = %+v, want %+v", got, want)
	}
	if before, after := string(r.FileAt(ctx, "@{upstream}", "epic.json")), string(r.FileAt(ctx, "HEAD", "epic.json")); before != "{\"active\": false}\n" || after != "{\"active\": true}\n" {
		t.Errorf("FileAt: upstream %q, HEAD %q; want the published and the unpushed bytes", before, after)
	}
	if got := r.FileAt(ctx, "@{upstream}", "new.json"); got != nil {
		t.Errorf("FileAt of a file the upstream lacks = %q, want nil", got)
	}
}

// `git add`/`commit` take .git/index.lock, so a co-writer in a shared checkout
// makes Commit lose the same lock race the pull classifies as transient. It
// used to come back as a terminal git-failed (t-cdx9).
func TestCommitClassifiesIndexLockAsTransient(t *testing.T) {
	git := gittest.GitOrSkip(t)
	repo := initRepo(t, git)
	if err := os.WriteFile(filepath.Join(repo, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	err = r.Commit(context.Background(), "locked", "x.txt")
	if !errors.Is(err, ErrTransientRace) {
		t.Fatalf("Commit under a held index.lock = %v, want ErrTransientRace", err)
	}
	if err := os.Remove(filepath.Join(repo, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "unlocked", "x.txt"); err != nil {
		t.Fatalf("Commit after the lock cleared: %v", err)
	}
}

// "File exists" is the one reason for a missing lock that waiting can end. The
// stderrs are git 2.54's, but for the last two paths.
func TestOnlyAHeldLockIsATransientRace(t *testing.T) {
	const another = "\n\nAnother git process seems to be running in this repository, or the lock file may be stale\n"
	for stderr, want := range map[string]bool{
		"fatal: Unable to create '/b/.git/index.lock': File exists." + another:                                                                true,
		"error: Unable to create '/b/.git/index.lock': File exists." + another + "error: could not write index\nfatal: Cannot autostash\n":    true,
		"error: cannot lock ref 'refs/remotes/origin/main': is at 1111111 but expected 2222222\n":                                             true,
		"error: cannot lock ref 'refs/remotes/origin/main': Unable to create '/b/.git/refs/remotes/origin/main.lock': File exists." + another: true,

		"fatal: Unable to create '/b/.git/index.lock': No space left on device\n":                                                          false,
		"fatal: Unable to create '/b/.git/index.lock': Permission denied\n":                                                                false,
		"fatal: Unable to create '/b/.git/index.lock': Read-only file system\n":                                                            false,
		"error: Unable to create '/b/.git/index.lock': Permission denied\nerror: could not write index\nfatal: Cannot autostash\n":         false,
		"error: cannot lock ref 'refs/remotes/origin/main': Unable to create '/b/.git/refs/remotes/origin/main.lock': Permission denied\n": false,
		"fatal: cannot lock ref 'HEAD': Unable to create '/b/.git/refs/heads/main.lock': No space left on device\n":                        false,

		"fatal: Unable to create '/b/x.lock': y/.git/index.lock': File exists." + another:      true,
		"fatal: Unable to create '/b/x.lock': File exists/.git/index.lock': Permission denied": false,
	} {
		if got := isTransientRace(stderr); got != want {
			t.Errorf("isTransientRace(%q) = %v, want %v", stderr, got, want)
		}
	}
}

// A board's first sync may send more paths than one command line holds. git did
// not start, and sync said "git add: (no output)" (t-pfkj).
func TestCommitTakesMorePathsThanACommandLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the long names below are longer than a path may be there")
	}
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := initRepo(t, git)
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("d", 230)
	under := filepath.Join(long, long, long)
	if err := os.MkdirAll(filepath.Join(dir, under), 0o755); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 3200) // of 700 bytes each: 2.2 MB
	for i := range paths {
		paths[i] = filepath.ToSlash(filepath.Join(under, fmt.Sprintf("%04d", i)))
		if err := os.WriteFile(filepath.Join(dir, paths[i]), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec.Command(git, append([]string{"version", "--"}, paths...)...).Run(); err == nil { //nolint:gosec // the resolved git
		t.Skip("a command line holds them all on this system")
	}
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("not asked for\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := r.Commit(ctx, "all of them", paths...); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if got := strings.Count(gittest.RunGit(t, git, dir, "show", "--format=", "--name-only", "HEAD"), "\n"); got != len(paths) {
		t.Errorf("the commit has %d files, want %d", got, len(paths))
	}
	if err := r.Commit(ctx, "again", paths...); !errors.Is(err, ErrNothingToCommit) {
		t.Errorf("Commit of the same paths again = %v, want ErrNothingToCommit", err)
	}
	if err := os.Remove(filepath.Join(dir, paths[0])); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "one gone", paths...); err != nil {
		t.Errorf("Commit with one file gone: %v", err)
	}
	if got := gittest.RunGit(t, git, dir, "status", "--porcelain"); got != " M README\n" {
		t.Errorf("status = %q; want only the file nobody asked for", got)
	}
}

// git gives some reasons on stdout, and none at all when it does not start. The
// message was "(no output)" for both (t-pfkj).
func TestAFailureWithoutStderrStillHasItsReason(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	open := func(t *testing.T) (*Repo, string) {
		t.Helper()
		dir := initRepo(t, git)
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		return r, dir
	}
	write := func(t *testing.T, dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	says := func(t *testing.T, err error, want string) {
		t.Helper()
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindGitFailed || !strings.HasPrefix(fe.Msg, want) {
			t.Errorf("err = %v; want git-failed that begins %q", err, want)
		}
	}

	t.Run("commit", func(t *testing.T) {
		r, dir := open(t)
		// A repository inside this one, with a change of its own: the path differs
		// from HEAD, and there is nothing of it to commit here.
		sub := filepath.Join(dir, "sub")
		if err := os.Rename(initRepo(t, git), sub); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, dir, "-c", "advice.addEmbeddedRepo=false", "add", "sub")
		gittest.RunGit(t, git, dir, "commit", "-qm", "sub")
		write(t, sub, "README", "dirty\n")
		says(t, r.Commit(ctx, "m", "sub"), "git commit: no changes added to commit")
	})
	t.Run("rebase --continue", func(t *testing.T) {
		r, dir := open(t)
		write(t, dir, "other", "x\n")
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-qm", "other")
		gittest.RunGit(t, git, dir, "branch", "up")
		write(t, dir, "README", "ours\n")
		gittest.RunGit(t, git, dir, "commit", "-qam", "ours")
		gittest.RunGit(t, git, dir, "checkout", "-q", "up")
		write(t, dir, "README", "theirs\n")
		gittest.RunGit(t, git, dir, "commit", "-qam", "theirs")
		gittest.RunGit(t, git, dir, "checkout", "-q", "main")
		rebase := exec.Command(git, "rebase", "-q", "up")
		rebase.Dir = dir
		if out, err := rebase.CombinedOutput(); err == nil {
			t.Fatalf("the rebase must stop on its conflict:\n%s", out)
		}
		write(t, dir, "README", "both\n")
		if err := r.Stage(ctx, "README"); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "other", "unstaged\n")
		says(t, r.ContinueRebase(ctx, nil), "git rebase --continue: You must edit all merge conflicts and then mark them as resolved using git add")
	})
	t.Run("git does not start", func(t *testing.T) {
		r, dir := open(t)
		write(t, dir, "README", "changed\n")
		r.git = filepath.Join(dir, "no-such-git")
		says(t, r.Commit(ctx, "m", "README"), "git add: fork/exec "+r.git+": ")
		if _, detached, err := r.Branch(ctx); err == nil || detached {
			t.Errorf("Branch = detached %v, %v; want the failure, not a detached HEAD", detached, err)
		}
	})
}

// A commit that finds its pathspecs already committed (a co-writer in the same
// checkout won the race) is ErrNothingToCommit, never a terminal git-failed:
// git exits 1 for it with an empty stderr, which no message classifier can
// read (t-4jcj).
func TestCommitOfAlreadyCommittedPathsIsNothingToCommit(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	fdir := filepath.Join(dir, ".furrow")
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "meta.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(context.Background(), fdir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(context.Background(), "first writer", ".furrow"); err != nil {
		t.Fatal(err)
	}
	err = r.Commit(context.Background(), "second writer, too late", ".furrow")
	if !errors.Is(err, ErrNothingToCommit) {
		t.Fatalf("a lost commit race must be ErrNothingToCommit, got %v", err)
	}
}

// MergeBase names the commit two diverged sides last shared — and "" where
// there is none to name, by the best-effort contract of the readers beside it.
func TestMergeBase(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := initRepo(t, git)
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	fork := strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "HEAD"))
	commit := func(branch, file string) {
		t.Helper()
		gittest.RunGit(t, git, dir, "checkout", "-q", "-B", branch, fork)
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", file)
	}
	commit("left", "l")
	commit("right", "r")
	if got := r.MergeBase(ctx, "left", "right"); got != fork {
		t.Errorf("MergeBase(left, right) = %q, want the fork point %s", got, fork)
	}
	if got := r.MergeBase(ctx, "right", "right~1"); got != fork {
		t.Errorf("MergeBase of a commit and its parent = %q, want the parent %s", got, fork)
	}
	if got := r.MergeBase(ctx, "left", "no-such-rev"); got != "" {
		t.Errorf("MergeBase with an unresolvable rev = %q, want empty", got)
	}
	gittest.RunGit(t, git, dir, "checkout", "-q", "--orphan", "island")
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "island")
	if got := r.MergeBase(ctx, "left", "island"); got != "" {
		t.Errorf("MergeBase of unrelated histories = %q, want empty", got)
	}
}

// isNoUpstream answers for git's own "there is no upstream" wordings only. A
// revision git cannot resolve decides nothing by its wording — not even
// `@{u}`, which upstreamNotPushedYet checks against the remote's refs — and
// every other failure stays an error.
func TestIsNoUpstreamReadsOnlyTheUpstreamAnswers(t *testing.T) {
	for stderr, want := range map[string]bool{
		"fatal: no upstream configured for branch 'main'":                                     true,
		"fatal: HEAD does not point to a branch":                                              true,
		"fatal: no such branch: 'main'":                                                       true,
		"fatal: ambiguous argument '@{u}': unknown revision or path not in the working tree.": false,
		"fatal: ambiguous argument 'HEAD': unknown revision or path not in the working tree.": false,
		"fatal: not a git repository (or any of the parent directories): .git":                false,
		"fatal: bad object HEAD":                                                              false,
		"":                                                                                    false,
	} {
		if got := isNoUpstream(stderr); got != want {
			t.Errorf("isNoUpstream(%q) = %t, want %t", stderr, got, want)
		}
	}
}

// "ambiguous argument '@{u}'" is also what git says when the upstream is
// damaged or gone, and "no upstream" must never paper over either: sync would
// answer `git push -u`, which fails against a remote that has moved on, or
// recreates a branch someone removed. Only a remote that lists no ref at all
// is "not pushed yet".
func TestAnUpstreamThatIsDamagedOrGoneStaysAnError(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	pushed := func(t *testing.T) (origin, dir string) {
		t.Helper()
		origin = t.TempDir()
		gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
		seed := initRepo(t, git)
		gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
		gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")
		dir = filepath.Join(t.TempDir(), "c")
		gittest.RunGit(t, git, filepath.Dir(dir), "clone", "-q", origin, dir)
		return origin, dir
	}
	stillAnError := func(t *testing.T, dir string) {
		t.Helper()
		r, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if tracked, err := r.HasUpstream(ctx); err == nil || core.ExitCode(err) != int(core.CodeInternal) {
			t.Errorf("HasUpstream = %t, %v; want git-failed", tracked, err)
		}
		if _, _, hasUpstream, err := r.AheadBehind(ctx); err == nil || hasUpstream {
			t.Errorf("AheadBehind = hasUpstream %t, %v; want an error", hasUpstream, err)
		}
	}

	t.Run("a tracking ref that is damaged", func(t *testing.T) {
		_, dir := pushed(t)
		// A zero-length loose ref: what a power loss leaves. The clone's ref may
		// be packed, so write the loose file that shadows it.
		ref := filepath.Join(dir, ".git", "refs", "remotes", "origin", "main")
		if err := os.MkdirAll(filepath.Dir(ref), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ref, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		stillAnError(t, dir)
	})
	t.Run("an upstream branch renamed on the remote and pruned here", func(t *testing.T) {
		origin, dir := pushed(t)
		gittest.RunGit(t, git, origin, "branch", "-m", "main", "trunk")
		gittest.RunGit(t, git, dir, "fetch", "-q", "--prune")
		stillAnError(t, dir)
	})
}

// CommitNames must name a commit alike before and after a rebase gave it a
// new sha: app.Sync asks it whether its own commit is among those still
// unpushed, and a co-writer in the same checkout may have rebased in between.
func TestCommitNamesNamesACommitAlikeAcrossARebase(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	dir := initRepo(t, git)
	run := func(args ...string) string { return strings.TrimSpace(gittest.RunGit(t, git, dir, args...)) }
	run("commit", "-q", "--allow-empty", "-m", "base")
	run("remote", "add", "origin", origin)
	run("push", "-q", "-u", "origin", "HEAD:main")
	run("branch", "-q", "-u", "origin/main")
	base := run("rev-parse", "HEAD")

	run("commit", "-q", "--allow-empty", "-m", "ours", "-m", "with a body\nof two lines")
	ours := run("rev-parse", "HEAD")
	// Another clone's commit reaches the remote, and ours is replayed on it.
	run("checkout", "-q", "--detach", base)
	run("commit", "-q", "--allow-empty", "-m", "theirs")
	run("push", "-q", "origin", "HEAD:main")
	run("checkout", "-q", "-")
	run("rebase", "-q", "@{u}")
	if run("rev-parse", "HEAD") == ours {
		t.Fatal("the rebase kept the sha, so this test proves nothing")
	}
	run("commit", "-q", "--allow-empty", "-m", "a co-writer's")

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	was, err := r.CommitNames(context.Background(), "@{u}", ours)
	if err != nil || len(was) != 1 {
		t.Fatalf("CommitNames(ours) = %q, %v; want one", was, err)
	}
	now, err := r.CommitNames(context.Background(), "@{u}", "HEAD")
	if err != nil || len(now) != 2 || !slices.Contains(now, was[0]) {
		t.Fatalf("CommitNames(HEAD) = %q, %v; want two, %q among them", now, err, was[0])
	}
	run("push", "-q", "origin", "HEAD:main")
	if left, err := r.CommitNames(context.Background(), "@{u}", "HEAD"); err != nil || len(left) != 0 {
		t.Errorf("after the push, CommitNames(HEAD) = %q, %v; want none", left, err)
	}
}

// WorktreeTree is how a caller reads writes no commit holds, and it runs
// inside a sync that promised to write nothing: the tree must hold what the
// working tree does under the pathspec — an edit, a removal, an untracked file
// — and leave the index and the working tree as they were.
func TestWorktreeTreeHoldsTheWorkingTreeAndLeavesTheIndexAlone(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("board/kept.json", "kept\n")
	write("board/edited.json", "old\n")
	write("board/removed.json", "gone\n")
	write("elsewhere.txt", "old\n")
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-qm", "base")
	write("board/edited.json", "new\n")
	write("board/added.json", "added\n")
	write("elsewhere.txt", "new\n")
	if err := os.Remove(filepath.Join(dir, "board", "removed.json")); err != nil {
		t.Fatal(err)
	}
	status := gittest.RunGit(t, git, dir, "status", "--porcelain")

	ctx := context.Background()
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	tree := r.WorktreeTree(ctx, "board")
	if tree == "" {
		t.Fatal("WorktreeTree = \"\"; want a tree")
	}
	for path, want := range map[string]string{
		"board/kept.json": "kept\n", "board/edited.json": "new\n", "board/added.json": "added\n",
		"board/removed.json": "", "elsewhere.txt": "old\n", // outside the pathspec: as the index has it
	} {
		if got := string(r.FileAt(ctx, tree, path)); got != want {
			t.Errorf("%s in the tree = %q, want %q", path, got, want)
		}
	}
	if after := gittest.RunGit(t, git, dir, "status", "--porcelain"); after != status {
		t.Errorf("status after WorktreeTree:\n%s\nwas:\n%s", after, status)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".git", "furrow-index-*")); len(left) > 0 {
		t.Errorf("the scratch index was left behind: %v", left)
	}
}

// git prints the files it refused to overwrite on the lines after the one
// that says so, each behind a tab, and names the step that met them.
func TestUntrackedUnder(t *testing.T) {
	t.Parallel()
	const checkout = "error: The following untracked working tree files would be overwritten by checkout:\n" +
		"\tN2.md\n\tNOTES one.md\nPlease move or remove them before you switch branches.\nAborting\nerror: could not detach HEAD\n"
	if got, want := untrackedUnder(checkout, "checkout"), []string{"N2.md", "NOTES one.md"}; !slices.Equal(got, want) {
		t.Errorf("untrackedUnder(checkout) = %q, want %q", got, want)
	}
	const merge = "error: The following untracked working tree files would be overwritten by merge:\n\tN3.md\n" +
		"Please move or remove them before you merge.\nAborting\nhint: Could not execute the todo command\n"
	if got, want := untrackedUnder(merge, "merge"), []string{"N3.md"}; !slices.Equal(got, want) {
		t.Errorf("untrackedUnder(merge) = %q, want %q", got, want)
	}
	if got := untrackedUnder(checkout, "reset"); got != nil {
		t.Errorf("untrackedUnder(a checkout's refusal, reset) = %q, want none", got)
	}
	if got := untrackedUnder("fatal: invalid upstream '@{u}'\n", "checkout"); got != nil {
		t.Errorf("untrackedUnder(another failure) = %q, want none", got)
	}
	const both = checkout + "error: Updating the following directories would lose untracked files in them:\n\tdrafts\n\nAborting\n"
	if got, want := untrackedDirs(both), []string{"drafts"}; !slices.Equal(got, want) {
		t.Errorf("untrackedDirs = %q, want %q", got, want)
	}
	if got := untrackedDirs(checkout); got != nil {
		t.Errorf("untrackedDirs(files only) = %q, want none", got)
	}
}

// PushSplit is what makes a refused push final (sync-push-rejected with
// `retryable` false), so it answers only for a branch that is sure to push
// elsewhere: each of git's three ways to send a push to another place, and
// "no" for the clone that pushes where it pulls from.
func TestPushSplit(t *testing.T) {
	git := gittest.GitOrSkip(t)
	origin, elsewhere := t.TempDir(), t.TempDir()
	for _, bare := range []string{origin, elsewhere} {
		gittest.RunGit(t, git, bare, "init", "-q", "--bare", "-b", "main")
	}
	dir := initRepo(t, git)
	gittest.RunGit(t, git, dir, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, dir, "push", "-q", "-u", "origin", "main")
	ctx := context.Background()
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	expect := func(when string, want PushSplit, wantOK bool) {
		t.Helper()
		if got, ok := r.PushSplit(ctx, "main"); ok != wantOK || got != want {
			t.Errorf("%s: PushSplit = %+v, %v; want %+v, %v", when, got, ok, want, wantOK)
		}
	}
	expect("a clone that pushes where it pulls from", PushSplit{}, false)

	gittest.RunGit(t, git, dir, "remote", "set-url", "--push", "origin", elsewhere)
	expect("a push URL", PushSplit{Remote: "origin", From: origin, Ref: "main", PushRemote: "origin", To: elsewhere, PushRef: "main"}, true)
	gittest.RunGit(t, git, dir, "remote", "set-url", "--push", "origin", origin)
	expect("a push URL that is the fetch URL", PushSplit{}, false)
	gittest.RunGit(t, git, dir, "config", "--unset", "remote.origin.pushurl")

	gittest.RunGit(t, git, dir, "remote", "add", "fork", elsewhere)
	gittest.RunGit(t, git, dir, "config", "branch.main.pushRemote", "fork")
	// git resolves no single destination under push.default=simple, and
	// pushes the branch to the other remote all the same.
	expect("a pushRemote", PushSplit{Remote: "origin", From: origin, Ref: "main", PushRemote: "fork", To: elsewhere}, true)
	gittest.RunGit(t, git, dir, "config", "--unset", "branch.main.pushRemote")

	gittest.RunGit(t, git, dir, "config", "remote.origin.push", "refs/heads/main:refs/heads/other")
	expect("a push refspec", PushSplit{Remote: "origin", From: origin, Ref: "main", PushRemote: "origin", To: origin, PushRef: "other"}, true)
	gittest.RunGit(t, git, dir, "config", "--unset", "remote.origin.push")

	gittest.RunGit(t, git, dir, "branch", "--unset-upstream")
	expect("a branch with no upstream", PushSplit{}, false)
}
