package gitrepo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// behindClone is a clone with one commit of its own whose origin has moved one
// commit ahead since: the state a pull starts from.
func behindClone(t *testing.T, git string) (clone string) {
	t.Helper()
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	seed := initRepo(t, git)
	gittest.RunGit(t, git, seed, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, seed, "push", "-q", "-u", "origin", "main")

	clone = filepath.Join(t.TempDir(), "b")
	gittest.RunGit(t, git, filepath.Dir(clone), "clone", "-q", origin, clone)
	gittest.RunGit(t, git, clone, "config", "user.name", "t")
	gittest.RunGit(t, git, clone, "config", "user.email", "t@e")

	for dir, file := range map[string]string{seed: "upstream.txt", clone: "local.txt"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", file)
	}
	gittest.RunGit(t, git, seed, "push", "-q")
	return clone
}

// RebaseUpstream over a rebase or a git am that another writer left stopped
// is git's refusal to start: ErrRebaseAlreadyInProgress, with the operation's
// state, HEAD, the index, the writer's dirty file and the stash exactly as
// they were (the refusal takes no autostash) — what lets the caller answer
// sync-busy instead of settling a rebase it did not start (t-z704).
func TestRebaseUpstreamRefusesOverAForeignOperation(t *testing.T) {
	for _, tc := range []struct{ name, dir, marker string }{
		{"rebase", "rebase-merge", "head-name"},
		{"am", "rebase-apply", "applying"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git := gittest.GitOrSkip(t)
			ctx := context.Background()
			clone := behindClone(t, git)
			r, err := Open(ctx, clone)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Fetch(ctx, "", 0); err != nil {
				t.Fatal(err)
			}
			write := func(file, content string) {
				if err := os.WriteFile(filepath.Join(clone, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gittest.RunGit(t, git, clone, "checkout", "-q", "-b", "side")
			write("c.txt", "side\n")
			gittest.RunGit(t, git, clone, "add", "-A")
			gittest.RunGit(t, git, clone, "commit", "-qm", "side")
			gittest.RunGit(t, git, clone, "checkout", "-q", "main")
			write("c.txt", "main\n")
			gittest.RunGit(t, git, clone, "add", "-A")
			gittest.RunGit(t, git, clone, "commit", "-qm", "main")
			args := []string{"-C", clone, "rebase", "side"}
			if tc.name == "am" {
				patch := strings.TrimSpace(gittest.RunGit(t, git, clone, "format-patch", "-1", "side", "-o", t.TempDir()))
				args = []string{"-C", clone, "am", patch}
			}
			if exec.Command(git, args...).Run() == nil { //nolint:gosec // the test's own git and arguments
				t.Fatalf("git %v must stop midway", args[2:])
			}
			if _, serr := os.Stat(filepath.Join(clone, ".git", tc.dir, tc.marker)); serr != nil {
				t.Fatalf("the foreign %s is not midway: %v", tc.name, serr)
			}
			write("local.txt", "local.txt\nwip\n")
			state := func() string {
				return gittest.RunGit(t, git, clone, "rev-parse", "HEAD") + gittest.RunGit(t, git, clone, "ls-files", "-s") +
					gittest.RunGit(t, git, clone, "status", "--porcelain") + gittest.RunGit(t, git, clone, "stash", "list")
			}
			before := state()

			err = r.RebaseUpstream(ctx, "@{u}", nil)
			if !errors.Is(err, ErrRebaseAlreadyInProgress) {
				t.Errorf("RebaseUpstream over a foreign %s = %v, want ErrRebaseAlreadyInProgress", tc.name, err)
			}
			if after := state(); after != before {
				t.Errorf("RebaseUpstream changed the checkout:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if _, serr := os.Stat(filepath.Join(clone, ".git", tc.dir, tc.marker)); serr != nil {
				t.Errorf("the foreign %s's state must be intact: %v", tc.name, serr)
			}
		})
	}
}

// The pull is two calls so the caller can read both sides in between. That
// only works if Fetch moves the tracking ref and NOTHING else — HEAD, the
// index and a dirty file are as they were — and RebaseUpstream then replays
// onto exactly the ref Fetch moved.
func TestFetchMovesOnlyTheTrackingRef(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	clone := behindClone(t, git)
	if err := os.WriteFile(filepath.Join(clone, "README"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		return gittest.RunGit(t, git, clone, "rev-parse", "HEAD") + gittest.RunGit(t, git, clone, "write-tree") +
			gittest.RunGit(t, git, clone, "status", "--porcelain") + gittest.RunGit(t, git, clone, "stash", "list")
	}
	before, upstream := state(), gittest.RunGit(t, git, clone, "rev-parse", "@{u}")

	r, err := Open(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Fetch(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != before {
		t.Errorf("Fetch changed the checkout:\n got %s\nwant %s", got, before)
	}
	if gittest.RunGit(t, git, clone, "rev-parse", "@{u}") == upstream {
		t.Error("Fetch left the tracking ref where it was; there is nothing to read between the halves")
	}
	if ahead, behind, _, err := r.AheadBehind(ctx); err != nil || ahead != 1 || behind != 1 {
		t.Errorf("after Fetch: ahead %d behind %d (%v), want 1 and 1", ahead, behind, err)
	}

	if err := r.RebaseUpstream(ctx, "@{u}", nil); err != nil {
		t.Fatal(err)
	}
	if ahead, behind, _, err := r.AheadBehind(ctx); err != nil || ahead != 1 || behind != 0 {
		t.Errorf("after RebaseUpstream: ahead %d behind %d (%v), want 1 and 0", ahead, behind, err)
	}
	if data, err := os.ReadFile(filepath.Join(clone, "README")); err != nil || string(data) != "dirty\n" {
		t.Errorf("the dirty file did not come back from the autostash: %q (%v)", data, err)
	}
}

// A fetch that loses the tracking ref's lock is the co-writer race sync
// retries; one that cannot reach the remote is a plain git-failed naming the
// fetch. Both classifications lived in the one-call pull and must survive the
// split.
func TestFetchClassifiesItsFailures(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()

	t.Run("a locked tracking ref is transient", func(t *testing.T) {
		clone := behindClone(t, git)
		lock := filepath.Join(clone, ".git", "refs", "remotes", "origin", "main.lock")
		if err := os.WriteFile(lock, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := Open(ctx, clone)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Fetch(ctx, "", 0); !errors.Is(err, ErrTransientRace) {
			t.Errorf("Fetch against a locked ref = %v, want ErrTransientRace", err)
		}
	})

	t.Run("an unreachable remote is git-failed", func(t *testing.T) {
		clone := behindClone(t, git)
		gittest.RunGit(t, git, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
		r, err := Open(ctx, clone)
		if err != nil {
			t.Fatal(err)
		}
		err = r.Fetch(ctx, "", 0)
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindGitFailed || !strings.HasPrefix(fe.Msg, "git fetch: ") || errors.Is(err, ErrTransientRace) {
			t.Errorf("Fetch from a remote that is gone = %v, want a terminal git-failed naming the fetch", err)
		}
	})
}

// ChangedBlobs names the blob behind every path a range touched, over several
// pathspecs in one diff, and Blobs reads them in one process: the same bytes
// FileAt gives per path (a file without a final newline, an empty one, a name
// with a space), and a name git does not hold simply absent — it must not
// shift the answers that follow it.
func TestChangedBlobsAndBlobsReadWhatARangeAdded(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := initRepo(t, git)
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) string {
		t.Helper()
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", msg)
		return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "HEAD"))
	}
	write("docs/old.md", "old\n")
	write("docs/gone.md", "gone\n")
	write("other/x.txt", "x\n")
	base := commit("base")

	added := map[string]string{
		"docs/a.md":       "previous: [[t-x]]\n\n# a\n",
		"docs/no newline": "tail",
		"docs/empty.md":   "",
		"notes/deep.txt":  "one\ntwo\n",
	}
	for name, content := range added {
		write(name, content)
	}
	write("docs/old.md", "new\n")
	write("other/x.txt", "y\n")
	if err := os.Remove(filepath.Join(dir, "docs", "gone.md")); err != nil {
		t.Fatal(err)
	}
	commit("one side's work")
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]byte{}
	missing := strings.Repeat("0", 40)
	names := []string{missing}
	changes := r.ChangedBlobs(ctx, base, "HEAD", "docs/", "notes/")
	for _, c := range changes {
		status[c.Path] = c.Status
		if (c.Blob == "") != (c.Status == 'D') {
			t.Errorf("%s (%c) carries blob %q; only a deletion has none", c.Path, c.Status, c.Blob)
		}
		if c.Blob != "" {
			names = append(names, c.Blob)
		}
	}
	wantStatus := map[string]byte{
		"docs/a.md": 'A', "docs/no newline": 'A', "docs/empty.md": 'A', "notes/deep.txt": 'A', "docs/old.md": 'M', "docs/gone.md": 'D',
	}
	if !reflect.DeepEqual(status, wantStatus) {
		t.Errorf("ChangedBlobs over docs/ and notes/ = %v, want %v", status, wantStatus)
	}

	blobs := r.Blobs(ctx, append(names, "HEAD:docs/gone.md", "HEAD:other/x.txt"))
	for _, c := range changes {
		if c.Status == 'D' {
			continue
		}
		got, ok := blobs[c.Blob]
		if !ok || string(got) != string(r.FileAt(ctx, "HEAD", c.Path)) {
			t.Errorf("Blobs[%s] = %q (present %v), want what FileAt reads", c.Path, got, ok)
		}
		if want, isAdded := added[c.Path]; isAdded && string(got) != want {
			t.Errorf("Blobs[%s] = %q, want %q", c.Path, got, want)
		}
	}
	if got := string(blobs["HEAD:other/x.txt"]); got != "y\n" {
		t.Errorf("Blobs by rev:path, after two names git does not hold = %q, want the file", got)
	}
	for _, name := range []string{missing, "HEAD:docs/gone.md"} {
		if got, ok := blobs[name]; ok {
			t.Errorf("Blobs[%s] = %q, want it absent", name, got)
		}
	}
}

// A rebase git will not begin over an untracked file names the file, and the
// failure carries it: the caller then knows the file for this checkout's own,
// which nothing in the repository says once git has gone (t-79qd). Any other
// failure carries none.
func TestRebaseUpstreamCarriesTheUntrackedFilesInItsWay(t *testing.T) {
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	clone := behindClone(t, git)
	gittest.RunGit(t, git, clone, "fetch", "-q")
	if err := os.WriteFile(filepath.Join(clone, "upstream.txt"), []byte("this checkout's own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	err = r.RebaseUpstream(ctx, "@{u}", nil)
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, "upstream added upstream.txt") {
		t.Fatalf("RebaseUpstream = %v; want git-failed that names the file", err)
	}
	if got := UntrackedInTheWay(err); !reflect.DeepEqual(got, []string{"upstream.txt"}) {
		t.Errorf("UntrackedInTheWay = %v; want upstream.txt", got)
	}
	reworded := UntrackedWayOn(err, "Do that")
	if fe := core.AsError(reworded); fe == nil || fe.Kind != core.KindGitFailed || !strings.HasSuffix(fe.Msg, "nothing was rebased. Do that") {
		t.Errorf("UntrackedWayOn = %v; want the same failure with the other way on", reworded)
	}
	if got := UntrackedInTheWay(reworded); !reflect.DeepEqual(got, []string{"upstream.txt"}) {
		t.Errorf("UntrackedInTheWay after UntrackedWayOn = %v; want upstream.txt", got)
	}
	if plain := errors.New("plain"); UntrackedWayOn(plain, "Do that") != plain || UntrackedWayOn(nil, "Do that") != nil {
		t.Error("UntrackedWayOn must leave any other failure as it is")
	}
	for _, other := range []error{nil, errors.New("plain"), gitFailed("git rebase: anything else"), ErrTransientRace} {
		if got := UntrackedInTheWay(other); got != nil {
			t.Errorf("UntrackedInTheWay(%v) = %v; want none", other, got)
		}
	}
}
