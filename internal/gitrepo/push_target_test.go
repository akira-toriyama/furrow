package gitrepo

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// pushClone is a repository on main, pushed to and tracking a bare origin,
// with one commit the remote lacks.
func pushClone(t *testing.T, git string) (dir, origin string) {
	t.Helper()
	origin = t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	dir = initRepo(t, git)
	gittest.RunGit(t, git, dir, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, dir, "push", "-q", "-u", "origin", "main")
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "ahead")
	return dir, origin
}

// Push names the ref only where a plain `git push` on the branch writes that
// ref and no other, so that naming it changes which commit is sent and never
// where to. Each case is held against git's own answer: what a plain push
// would send, by --dry-run.
func TestPushTargetIsWhereAPlainPushGoes(t *testing.T) {
	git := gittest.GitOrSkip(t)
	other := func(t *testing.T, dir string) {
		t.Helper()
		elsewhere := t.TempDir()
		gittest.RunGit(t, git, elsewhere, "init", "-q", "--bare", "-b", "main")
		gittest.RunGit(t, git, dir, "remote", "add", "other", elsewhere)
		gittest.RunGit(t, git, dir, "push", "-q", "other", "main")
	}
	for _, tc := range []struct {
		name   string
		config [][2]string
		setup  func(t *testing.T, dir string)
		branch string
		ok     bool
	}{
		{name: "a clone as git makes it", ok: true},
		{name: "push.default=simple", config: [][2]string{{"push.default", "simple"}}, ok: true},
		{name: "push.default=current", config: [][2]string{{"push.default", "current"}}, ok: true},
		{name: "push.default=upstream", config: [][2]string{{"push.default", "upstream"}}, ok: true},
		{name: "a mirror that is switched off", config: [][2]string{{"remote.origin.mirror", "false"}}, ok: true},
		{name: "a branch named unlike its upstream, under push.default=upstream", branch: "work",
			config: [][2]string{{"push.default", "upstream"}},
			setup:  func(t *testing.T, dir string) { gittest.RunGit(t, git, dir, "branch", "-m", "main", "work") }, ok: true},
		{name: "a branch named unlike its upstream", branch: "work",
			setup: func(t *testing.T, dir string) { gittest.RunGit(t, git, dir, "branch", "-m", "main", "work") }},
		{name: "push.default=matching", config: [][2]string{{"push.default", "matching"}}},
		{name: "push.default=nothing", config: [][2]string{{"push.default", "nothing"}}},
		{name: "a push refspec of the remote's", config: [][2]string{{"remote.origin.push", "refs/heads/main:refs/heads/main"}}},
		{name: "a mirror", config: [][2]string{{"remote.origin.mirror", "true"}}},
		{name: "a pushRemote", config: [][2]string{{"branch.main.pushRemote", "other"}}, setup: other},
		{name: "remote.pushDefault", config: [][2]string{{"remote.pushDefault", "other"}}, setup: other},
		{name: "another remote's refspec and mirror", config: [][2]string{{"remote.other.push", "refs/heads/*:refs/heads/*"}, {"remote.other.mirror", "true"}}, setup: other, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := pushClone(t, git)
			if tc.setup != nil {
				tc.setup(t, dir)
			}
			for _, kv := range tc.config {
				gittest.RunGit(t, git, dir, "config", kv[0], kv[1])
			}
			branch := tc.branch
			if branch == "" {
				branch = "main"
			}
			r, err := Open(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			remote, ref, ok := r.pushTarget(context.Background(), branch)
			if ok != tc.ok {
				t.Fatalf("pushTarget = %q, %q, %v; want ok = %v", remote, ref, ok, tc.ok)
			}
			if !ok {
				return
			}
			// git's own answer, and it must be this ref alone at this remote.
			out, _, err := runGit(context.Background(), git, dir, "push", "--dry-run", "--porcelain")
			if err != nil {
				t.Fatalf("a plain push would fail here (%v), so there is nothing to hold the target against:\n%s", err, out)
			}
			var to string
			var sent []string
			for line := range strings.SplitSeq(out, "\n") {
				if url, found := strings.CutPrefix(line, "To "); found {
					to = url
				} else if f := strings.Split(line, "\t"); len(f) == 3 {
					sent = append(sent, f[1])
				}
			}
			if remote != "origin" || to != origin || len(sent) != 1 || sent[0] != "refs/heads/"+branch+":"+ref {
				t.Errorf("pushTarget = %q, %q, and a plain push sends %v to %s; want that one ref at origin (%s)", remote, ref, sent, to, origin)
			}
		})
	}
}

// Push sends the commit it is given: not what the branch has come to hold
// since, and with HEAD on no branch too.
func TestPushSendsTheCommitItIsGiven(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir, origin := pushClone(t, git)
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	prepared := r.Head(ctx)
	remoteMain := func() string {
		return strings.TrimSpace(gittest.RunGit(t, git, origin, "rev-parse", "main"))
	}
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "a co-writer's, made after the turn")
	later := r.Head(ctx)
	if err := r.Push(ctx, "main", prepared, 0); err != nil {
		t.Fatal(err)
	}
	if got := remoteMain(); got != prepared {
		t.Errorf("origin's main = %s, want the commit Push was given (%s), not the branch's (%s)", got, prepared, later)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "origin/main")); got != prepared {
		t.Errorf("the tracking ref = %s, want it moved to what was pushed (%s)", got, prepared)
	}

	gittest.RunGit(t, git, dir, "checkout", "-q", "--detach")
	if err := r.Push(ctx, "main", later, 0); err != nil {
		t.Fatalf("a push while HEAD is on no branch, as during another sync's rebase: %v", err)
	}
	if got := remoteMain(); got != later {
		t.Errorf("origin's main = %s, want %s", got, later)
	}
}

// Where git names no single ref for the branch, Push is the plain `git push`
// it was: it goes where git's own configuration sends it.
func TestPushFallsBackToAPlainPush(t *testing.T) {
	git := gittest.GitOrSkip(t)
	dir, origin := pushClone(t, git)
	elsewhere := t.TempDir()
	gittest.RunGit(t, git, elsewhere, "init", "-q", "--bare", "-b", "main")
	gittest.RunGit(t, git, dir, "remote", "add", "other", elsewhere)
	gittest.RunGit(t, git, dir, "config", "branch.main.pushRemote", "other")
	gittest.RunGit(t, git, dir, "config", "push.default", "current")
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	head := r.Head(ctx)
	if err := r.Push(ctx, "main", head, 0); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, elsewhere, "rev-parse", "main")); got != head {
		t.Errorf("the pushRemote's main = %s, want %s", got, head)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, origin, "rev-parse", "main")); got == head {
		t.Error("origin's main moved: the push went where the branch pulls from, and git sends it to the pushRemote")
	}
}

// Under push.default=simple, git's default, a plain push from a branch named
// unlike the one it pulls sends nothing and dies. No other place has anything
// of such a branch, so the tracking ref answers for it (PushTargetFetched) and
// a sync with nothing to send runs no push; one with something to send is told
// the setting that changes it, where it got the first line of git's advice.
// Each case is held against git's own answer, by --dry-run.
func TestSimpleMismatchIsWhereGitRefusesToPush(t *testing.T) {
	git := gittest.GitOrSkip(t)
	other := func(t *testing.T, dir string) {
		t.Helper()
		elsewhere := t.TempDir()
		gittest.RunGit(t, git, elsewhere, "init", "-q", "--bare", "-b", "main")
		gittest.RunGit(t, git, dir, "remote", "add", "other", elsewhere)
		gittest.RunGit(t, git, dir, "push", "-q", "other", "work:main")
		gittest.RunGit(t, git, dir, "fetch", "-q", "other")
	}
	for _, tc := range []struct {
		name     string
		config   [][2]string
		setup    func(t *testing.T, dir string)
		branch   string
		mismatch bool
	}{
		{name: "a branch named unlike its upstream", branch: "work", mismatch: true},
		{name: "the same, with simple spelled out", branch: "work", config: [][2]string{{"push.default", "simple"}}, mismatch: true},
		{name: "a branch named like its upstream", branch: "main"},
		{name: "push.default=upstream", branch: "work", config: [][2]string{{"push.default", "upstream"}}},
		{name: "push.default=current", branch: "work", config: [][2]string{{"push.default", "current"}}},
		{name: "push.default=nothing", branch: "work", config: [][2]string{{"push.default", "nothing"}}},
		{name: "a push refspec of the remote's", branch: "work", config: [][2]string{{"remote.origin.push", "refs/heads/work:refs/heads/main"}}},
		{name: "a pushRemote", branch: "work", config: [][2]string{{"branch.work.pushRemote", "other"}}, setup: other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := pushClone(t, git)
			if tc.branch != "main" {
				gittest.RunGit(t, git, dir, "branch", "-m", "main", tc.branch)
			}
			if tc.setup != nil {
				tc.setup(t, dir)
			}
			for _, kv := range tc.config {
				gittest.RunGit(t, git, dir, "config", kv[0], kv[1])
			}
			ctx := context.Background()
			r, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			remote, ref, mismatch := r.simpleMismatch(ctx, tc.branch)
			if mismatch != tc.mismatch || mismatch && (remote != "origin" || ref != "main") {
				t.Fatalf("simpleMismatch = %q, %q, %v; want %v, of main on origin", remote, ref, mismatch, tc.mismatch)
			}
			// git's own answer: it dies with these words for this reason alone.
			_, stderr, dryErr := runGit(ctx, git, dir, "push", "--dry-run")
			if died := dryErr != nil && strings.Contains(stderr, "The upstream branch of your current branch does not match"); died != tc.mismatch {
				t.Fatalf("simpleMismatch = %v, and a plain push says (%v):\n%s", mismatch, dryErr, stderr)
			}
			if !tc.mismatch {
				return
			}

			if err := r.Fetch(ctx, "origin", 0); err != nil {
				t.Fatal(err)
			}
			if !r.PushTargetFetched(ctx, tc.branch) {
				t.Error("PushTargetFetched = false; the upstream is the only place this branch can be compared with")
			}
			pushErr := r.Push(ctx, tc.branch, r.Head(ctx), 0)
			fe := core.AsError(pushErr)
			if !errors.Is(pushErr, ErrPushUnresolved) || fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable {
				t.Fatalf("push = %+v; want ErrPushUnresolved around a git-failed that is not retryable", pushErr)
			}
			for _, want := range []string{"nothing is pushed from branch work", "main on origin", "`git -C " + core.ShellQuote(r.Toplevel()) + " config push.default upstream`"} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the message lacks %q: %s", want, fe.Msg)
				}
			}
			// The way on it names.
			gittest.RunGit(t, git, dir, "config", "push.default", "upstream")
			if err := r.Push(ctx, tc.branch, r.Head(ctx), 0); err != nil {
				t.Errorf("push after the setting the message names: %v", err)
			}
		})
	}
}
