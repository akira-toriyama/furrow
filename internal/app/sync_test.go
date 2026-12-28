package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// These are the real-git two-clone e2e tests for `furrow sync`: what sync
// promises is git's own behavior, so nothing here stubs git.
//
// The real-git tests of the sync, autocommit and board-git families call
// t.Parallel: each owns its clones under t.TempDir and the process env is
// pinned once by TestMain, so they share nothing — and serial they were 44s
// of the package's 55s. Within those families, a test that mutates
// process-wide state stays serial: t.Setenv (also via testutil.UserConfig),
// a time.Local or defaultConcurrentWait swap. The serial phase completes —
// Cleanup included — before any parallel test resumes, so the parallel tests
// see the pinned env; marking one of those tests parallel would panic
// (Setenv) or race silently (the global swaps). The package's other real-git
// tests (gitorigin, global_*, store_marker: tens of milliseconds each) are
// simply not marked — nothing to gain.

// setupClones builds origin (bare) + clone A (board initialized and pushed) +
// clone B (cloned after, so it already has the board).
func setupClones(t *testing.T) (git, cloneA, cloneB string) {
	t.Helper()
	git = gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")

	cloneA = filepath.Join(t.TempDir(), "a")
	gittest.RunGit(t, git, filepath.Dir(cloneA), "clone", "-q", origin, cloneA)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, cloneA, "config", kv[0], kv[1])
	}
	if _, err := Init(cloneA); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "board")
	gittest.RunGit(t, git, cloneA, "push", "-q", "-u", "origin", "main")

	cloneB = filepath.Join(t.TempDir(), "b")
	gittest.RunGit(t, git, filepath.Dir(cloneB), "clone", "-q", origin, cloneB)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, cloneB, "config", kv[0], kv[1])
	}
	return git, cloneA, cloneB
}

func openBoard(t *testing.T, dir string) *App {
	t.Helper()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The happy path: adds on both machines converge through sync with no
// conflict — the payoff of per-task shards.
func TestSyncTwoClonesConverge(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB := setupClones(t)

	a := openBoard(t, cloneA)
	taskA, err := a.Add("from A", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("A sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pulled || !p.Pushed || p.Conflict {
		t.Errorf("A progress = %+v; want committed+pulled+pushed, no conflict", p)
	}

	b := openBoard(t, cloneB)
	taskB, err := b.Add("from B", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("B sync: %v", err)
	}
	if _, _, err := openBoard(t, cloneB).Get(taskA.ID); err != nil {
		t.Errorf("B must see A's task after sync: %v", err)
	}

	p, err = openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("A second sync: %v", err)
	}
	if p.Committed {
		t.Errorf("nothing changed on A; committed must be false, got %+v", p)
	}
	if _, _, err := openBoard(t, cloneA).Get(taskB.ID); err != nil {
		t.Errorf("A must see B's task after sync: %v", err)
	}
}

// The committed flag survives the pull rewriting the sync commit: when the
// remote is ahead, the pull --rebase picks our fresh auto-commit onto the
// remote head — a NEW sha — and the report must still say committed=true (the
// question it answers is "did this sync create a commit", not "is that exact
// sha still HEAD"). Pinned because a field observation (t-08gb) blamed exactly
// this path for a committed=false misreport.
func TestSyncCommittedTrueWhenPullRewritesTheCommit(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB := setupClones(t)

	// A pushes first, so B's sync will find the remote ahead of its base.
	a := openBoard(t, cloneA)
	if _, err := a.Add("from A", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("A sync: %v", err)
	}

	b := openBoard(t, cloneB)
	if _, err := b.Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := b.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("B sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pulled || !p.Pushed || p.Conflict {
		t.Errorf("B progress = %+v; want committed+pulled+pushed even though the rebase rewrote the commit", p)
	}
}

// The failure contract: both sides edit the SAME shard; the loser's sync hits a
// rebase conflict, aborts automatically (no conflict markers on the board, the
// local sync commit survives), and reports sync-conflict + the paths.
func TestSyncConflictAbortsAndReportsPaths(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)

	// A seeds one shared task and pushes it.
	a := openBoard(t, cloneA)
	shared, err := a.Add("shared", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil { // B pulls it
		t.Fatal(err)
	}

	// Both sides now retitle the same task, divergently.
	if _, err := openBoard(t, cloneA).mutate(shared.ID, func(tk *core.Task) { tk.Title = "A wins" }); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).mutate(shared.ID, func(tk *core.Task) { tk.Title = "B wins" }); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("B sync must fail on the conflicting shard")
	}
	if !p.Committed || p.Pulled || p.Pushed || !p.Conflict {
		t.Errorf("progress = %+v; want committed=true pulled=false pushed=false conflict=true", p)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict || fe.Code != core.CodeInternal {
		t.Fatalf("want sync-conflict internal error, got %+v", err)
	}
	details, ok := fe.Details.(map[string]any)
	if !ok {
		t.Fatalf("details missing: %+v", fe)
	}
	paths, _ := details["paths"].([]string)
	shardPath := ".furrow/tasks/" + shared.ID + ".json"
	found := false
	for _, p := range paths {
		if p == shardPath {
			found = true
		}
	}
	if !found {
		t.Errorf("details.paths = %v; must contain %s", paths, shardPath)
	}

	if strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")) != "" {
		t.Errorf("board must be clean after auto-abort:\n%s", gittest.RunGit(t, git, cloneB, "status", "--porcelain"))
	}
	tk, _, err := openBoard(t, cloneB).Get(shared.ID)
	if err != nil {
		t.Fatalf("board must still load after abort: %v", err)
	}
	if tk.Title != "B wins" {
		t.Errorf("local commit must survive the abort; title = %q", tk.Title)
	}
}

// Pre-flight: outside a git repo, sync is a validation error (exit 2) and the
// progress object still comes back (all false).
func TestSyncOutsideGitIsValidation(t *testing.T) {
	t.Parallel()
	gittest.GitOrSkip(t)
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openBoard(t, dir)
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("sync outside git must fail")
	}
	if got := core.ExitCode(err); got != int(core.CodeValidation) {
		t.Errorf("exit = %d, want %d", got, core.CodeValidation)
	}
	if p == nil || p.Committed || p.Pulled || p.Pushed || p.Conflict {
		t.Errorf("progress must be the all-false object, got %+v", p)
	}
}

// Pre-flight: a repo already mid-merge is refused before sync touches anything.
func TestSyncRefusesMidMerge(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)

	// Manufacture an unresolved merge in clone A on a plain file.
	gittest.RunGit(t, git, cloneA, "checkout", "-q", "-b", "x")
	if err := os.WriteFile(filepath.Join(cloneA, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "x")
	gittest.RunGit(t, git, cloneA, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(cloneA, "f.txt"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "y")
	cmd := exec.Command(git, "merge", "x")
	cmd.Dir = cloneA
	_ = cmd.Run() // conflicts; MERGE_HEAD left behind

	_, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("sync mid-merge must be refused")
	}
	if got := core.ExitCode(err); got != int(core.CodeValidation) {
		t.Errorf("exit = %d, want %d", got, core.CodeValidation)
	}
	if !strings.Contains(err.Error(), "merge") {
		t.Errorf("error should name the in-progress operation: %v", err)
	}
}

// startStuckRebase leaves dir with a real, non-clearing rebase in progress (an
// add/add conflict git stopped on), so sync's pre-flight sees op "rebase" — the
// concurrent-writer signature, here made permanent so the retry budget runs out.
func startStuckRebase(t *testing.T, git, dir string) {
	t.Helper()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gittest.RunGit(t, git, dir, "checkout", "-q", "-b", "topic")
	write("c.txt", "topic\n")
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-qm", "topic change")
	gittest.RunGit(t, git, dir, "checkout", "-q", "main")
	write("c.txt", "main\n")
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-qm", "main change")
	gittest.RunGit(t, git, dir, "checkout", "-q", "topic")
	cmd := exec.Command(git, "rebase", "main") // add/add conflict — git stops mid-rebase
	cmd.Dir = dir
	_ = cmd.Run()
}

// A rebase in progress is transient (a concurrent writer momentarily rebasing),
// so sync retries it out; if it never clears, the residual failure is retryable
// (exit 3, id sync-busy) — NOT a validation error (exit 2 = do not retry).
func TestSyncRebaseBusyIsRetryableNotValidation(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	startStuckRebase(t, git, cloneA)

	a := openBoard(t, cloneA)
	a.sleep = func(time.Duration) {} // ride out the retry budget instantly
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("sync on a never-clearing rebase must fail after the retry budget")
	}
	if got := core.ExitCode(err); got != int(core.CodeInternal) {
		t.Errorf("exit = %d, want %d (retryable, not validation)", got, core.CodeInternal)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncBusy {
		t.Fatalf("want id sync-busy, got %+v", err)
	}
	if p == nil || p.Committed || p.Pulled || p.Pushed || p.Conflict {
		t.Errorf("progress must be the all-false object, got %+v", p)
	}
}

// foreignRebaseClone builds a clone in which another writer starts a rebase
// while sync holds the board lock, after its pre-flight and before its pull:
// a post-commit hook runs start (shell, with $G the git binary and $W the
// checkout; "" rebases main onto the conflicting branch side, stopping on
// c.txt) and dirties the tracked outside.txt as that writer's work in
// progress — on its first call only, which is sync's auto-commit of the board
// write the clone is left with. remote.origin.uploadpack runs tail, the fetch's
// own part, with $first set on its first call. The fetch runs before the board
// lock, so the transport is too early for the rebase: the pre-flight would
// wait it out. Whatever sync does to it, it does to a rebase it did not start
// (t-z704).
func foreignRebaseClone(t *testing.T, start string, tail func(git string) string) (git, cloneA string) {
	t.Helper()
	git, cloneA, _ = setupClones(t)
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(cloneA, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("outside.txt", "clean\n")
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "outside")
	gittest.RunGit(t, git, cloneA, "checkout", "-q", "-b", "side")
	write("c.txt", "side\n")
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "side change")
	gittest.RunGit(t, git, cloneA, "checkout", "-q", "main")
	write("c.txt", "main\n")
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "main change")

	// git exports the repository-local variables to the hook and the
	// transport; left set, they would point the foreign rebase at the commit's
	// index, or at origin, instead of the checkout.
	dir := t.TempDir()
	if start == "" {
		start = `"$G" -C "$W" rebase side`
	}
	script := func(path, counter, body string) {
		text := "#!/bin/sh\nunset " + strings.Join(gittest.GitLocalEnvVars, " ") + "\n" +
			"G=" + strconv.Quote(git) + "\nW=" + strconv.Quote(cloneA) + "\n" +
			"first=\nif [ ! -f " + strconv.Quote(filepath.Join(dir, counter)) + " ]; then\n  first=1\n  : > " +
			strconv.Quote(filepath.Join(dir, counter)) + "\nfi\n" + body
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil { //nolint:gosec // a hook and a transport must be executable
			t.Fatal(err)
		}
	}
	script(filepath.Join(cloneA, ".git", "hooks", "post-commit"), "committed",
		"if [ -n \"$first\" ]; then\n  { "+start+"; } >/dev/null 2>&1\n"+
			"  echo wip >> "+strconv.Quote(filepath.Join(cloneA, "outside.txt"))+"\nfi\n")
	transport := filepath.Join(dir, "upload-pack")
	script(transport, "fetched", tail(git))
	gittest.RunGit(t, git, cloneA, "config", "remote.origin.uploadpack", transport)
	if _, err := openBoard(t, cloneA).Add("a write for the auto-commit", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	return git, cloneA
}

// assertForeignRebaseIntact checks the rebase foreignRebaseClone started is
// still exactly as it stopped: midway, c.txt unmerged, the writer's dirty
// outside.txt in the working tree and no stash taken.
func assertForeignRebaseIntact(t *testing.T, git, cloneA string) {
	t.Helper()
	if _, serr := os.Stat(filepath.Join(cloneA, ".git", "rebase-merge")); serr != nil {
		t.Errorf("the foreign rebase must still be in progress: %v", serr)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "diff", "--name-only", "--diff-filter=U")); got != "c.txt" {
		t.Errorf("unmerged paths = %q; want the foreign rebase's c.txt", got)
	}
	if b, err := os.ReadFile(filepath.Join(cloneA, "outside.txt")); err != nil || string(b) != "clean\nwip\n" {
		t.Errorf("outside.txt = %q (%v); want the foreign writer's dirty edit in place", b, err)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "stash", "list")); got != "" {
		t.Errorf("stash = %q; want none taken", got)
	}
}

// A fetch that failed, with another writer's rebase midway when the turn
// comes to it, reports the fetch's failure and leaves that rebase alone. Sync
// used to probe RebaseInProgress after the failed fetch, take the rebase for
// its own and abort it as sync-conflict, discarding the other writer's
// half-resolved conflict.
func TestSyncFailedFetchLeavesAForeignRebaseAlone(t *testing.T) {
	t.Parallel()
	git, cloneA := foreignRebaseClone(t, "", func(string) string { return "exit 1\n" })

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, "git fetch") {
		t.Errorf("want the fetch's git-failed, got %+v", err)
	}
	if p.Conflict || p.Pulled || p.Pushed {
		t.Errorf("progress = %+v; want no conflict, nothing pulled or pushed", p)
	}
	assertForeignRebaseIntact(t, git, cloneA)
}

// assertRebaseBusy checks sync answered a rebase it did not start the way
// preflight does: the retryable sync-busy, no conflict, nothing pulled.
func assertRebaseBusy(t *testing.T, p *SyncProgress, err error) {
	t.Helper()
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncBusy || !fe.Retryable {
		t.Errorf("want the retryable sync-busy, got %+v", err)
	}
	if p.Conflict || p.Pulled || p.Pushed {
		t.Errorf("progress = %+v; want no conflict, nothing pulled or pushed", p)
	}
}

// The fetch succeeds, but another writer's rebase began after the pre-flight,
// so it is midway when sync's own rebase is due: sync answers sync-busy and
// leaves the rebase as it stopped. It used to take git's refusal to start for a stop of
// its own rebase and abort the other writer's as sync-conflict.
func TestSyncRebaseMeetingAForeignRebaseIsBusy(t *testing.T) {
	t.Parallel()
	git, cloneA := foreignRebaseClone(t, "", func(git string) string {
		return "exec " + strconv.Quote(git) + " upload-pack \"$@\"\n"
	})

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	assertRebaseBusy(t, p, err)
	assertForeignRebaseIntact(t, git, cloneA)
}

// The probe before sync's own rebase is the only detector when git prints
// anything ahead of its refusal: GIT_TRACE=1 (gitEnv keeps it) puts a trace
// line first, so ErrRebaseAlreadyInProgress's first-line rule misses and the
// refusal comes back as a plain git-failed with a rebase in progress — which
// resolveRebaseStop would take for its own and abort. Serial: t.Setenv.
func TestSyncProbeCatchesAForeignRebaseGitPrefacesItsRefusal(t *testing.T) {
	git, cloneA := foreignRebaseClone(t, "", func(git string) string {
		return "exec " + strconv.Quote(git) + " upload-pack \"$@\"\n"
	})
	a := openBoard(t, cloneA)

	t.Setenv("GIT_TRACE", "1")
	p, err := a.Sync(context.Background(), SyncOpts{})
	// Off again before reading the state: RunGit returns CombinedOutput, where
	// trace lines would land.
	t.Setenv("GIT_TRACE", "")

	assertRebaseBusy(t, p, err)
	assertForeignRebaseIntact(t, git, cloneA)
}

// The first fetch loses a lock race (ErrTransientRace); the retry's fetch
// succeeds, a foreign rebase begins after the pre-flight, and sync's rebase
// meets it: the same sync-busy, the same rebase left alone.
func TestSyncTransientFetchThenForeignRebaseIsBusy(t *testing.T) {
	t.Parallel()
	git, cloneA := foreignRebaseClone(t, "", func(git string) string {
		return "if [ -n \"$first\" ]; then\n" +
			"  echo \"fatal: cannot lock ref 'refs/remotes/origin/main'\" >&2\n" +
			"  exit 1\n" +
			"fi\n" +
			"exec " + strconv.Quote(git) + " upload-pack \"$@\"\n"
	})

	a := openBoard(t, cloneA)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), SyncOpts{})
	assertRebaseBusy(t, p, err)
	assertForeignRebaseIntact(t, git, cloneA)
}

// A git am that stops, begun after the pre-flight, gets the same sync-busy as
// a rebase. Sync used to run its rebase, which git refused ("It looks like 'git
// am' is in progress", exit 128), then ran an abort git refused too, and
// reported "hit conflicts AND the automatic abort failed" (the only abort
// path, resolveRebaseStop, reports sync-conflict, so the kind shows it was
// not taken).
func TestSyncRebaseMeetingAForeignAmIsBusy(t *testing.T) {
	t.Parallel()
	_, cloneA := foreignRebaseClone(t, `"$G" -C "$W" format-patch -1 --stdout side | "$G" -C "$W" am`, func(git string) string {
		return "exec " + strconv.Quote(git) + " upload-pack \"$@\"\n"
	})

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	assertRebaseBusy(t, p, err)
	if err != nil && strings.Contains(err.Error(), "automatic abort") {
		t.Errorf("sync must not have tried to abort the am: %v", err)
	}
	for _, f := range []string{"applying", "patch", "next", "last"} {
		if _, serr := os.Stat(filepath.Join(cloneA, ".git", "rebase-apply", f)); serr != nil {
			t.Errorf("the foreign am's state must be intact: %v", serr)
		}
	}
	if b, rerr := os.ReadFile(filepath.Join(cloneA, "c.txt")); rerr != nil || string(b) != "main\n" {
		t.Errorf("c.txt = %q (%v); want main's content, the patch unapplied", b, rerr)
	}
	if b, rerr := os.ReadFile(filepath.Join(cloneA, "outside.txt")); rerr != nil || string(b) != "clean\nwip\n" {
		t.Errorf("outside.txt = %q (%v); want the foreign writer's dirty edit in place", b, rerr)
	}
}

// Sync's OWN rebase dying with exit 128 after it took the autostash is not a
// refusal to start, even when git prints a path that forges the refusal on a
// later stderr line: a tracked file whose name holds a newline, removed from
// the index with `git rm --cached`, makes the rebase's reset --hard fail. A
// match on any line took it for sync-busy and walked away, and until t-z0q8
// sync tried an abort that git refuses in this state, and left the state for
// every later sync to stop at. The answer is git's own failure, on every run,
// with the staged removal still in the index and no stash entry.
func TestSyncOwnDieQuotingTheRefusalOnALaterLineIsNotBusy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot hold a newline on Windows")
	}
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	name := "x\nfatal: It seems that there is already a rebase-merge directory"
	write := func(dir, file, content string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(cloneA, name, "base\n")
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "base")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	write(cloneB, "u.txt", "u\n")
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-qm", "up")
	gittest.RunGit(t, git, cloneB, "push", "-q")
	write(cloneA, "l.txt", "l\n")
	gittest.RunGit(t, git, cloneA, "add", "l.txt")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "local")
	gittest.RunGit(t, git, cloneA, "rm", "-q", "--cached", "--", name)

	for _, run := range []string{"first", "second"} {
		a := openBoard(t, cloneA)
		a.sleep = func(time.Duration) {}
		p, err := a.Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || !strings.Contains(fe.Msg, "git rebase:") || strings.Contains(fe.Msg, "abort") {
			t.Errorf("%s run: want git-failed in git's own words, got %+v", run, err)
		}
		if p.Conflict || p.Pulled || p.Pushed {
			t.Errorf("%s run: progress = %+v; want no conflict, nothing pulled or pushed", run, p)
		}
		if _, serr := os.Stat(filepath.Join(cloneA, ".git", "rebase-merge")); serr == nil {
			t.Errorf("%s run: the dead rebase's directory is still there", run)
		}
	}
	if got := gittest.RunGit(t, git, cloneA, "diff", "--cached", "--name-only", "-z", "--diff-filter=D"); got != name+"\x00" {
		t.Errorf("staged removals = %q; want the operator's removal of %q still in the index", got, name)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "stash", "list")); got != "" {
		t.Errorf("stash = %q; want none", got)
	}
}

// Sync's OWN conflict stop is settled even when the stopped commit's subject
// quotes git's refusal: the stop exits 1 and prints "error: could not apply
// <sha>... <subject>", which a substring match took for a refusal to start —
// sync answered sync-busy and walked away, leaving its rebase midway with
// conflict markers, and every re-run answered sync-busy again.
func TestSyncOwnStopQuotingTheRefusalIsAConflict(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	write := func(dir, content string) {
		if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(cloneA, "base\n")
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "base")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	gittest.RunGit(t, git, cloneB, "pull", "-q", "--rebase")
	write(cloneB, "upstream\n")
	gittest.RunGit(t, git, cloneB, "commit", "-qam", "upstream edit")
	gittest.RunGit(t, git, cloneB, "push", "-q")
	write(cloneA, "local\n")
	gittest.RunGit(t, git, cloneA, "commit", "-qam", "docs: explain 'there is already a rebase-merge directory'")

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncConflict {
		t.Errorf("want sync-conflict, got %+v", err)
	}
	if !p.Conflict || p.Pulled || p.Pushed {
		t.Errorf("progress = %+v; want a conflict, nothing pulled or pushed", p)
	}
	if _, serr := os.Stat(filepath.Join(cloneA, ".git", "rebase-merge")); serr == nil {
		t.Error("sync's own rebase must be aborted, but .git/rebase-merge is still there")
	}
	if b, rerr := os.ReadFile(filepath.Join(cloneA, "x.txt")); rerr != nil || string(b) != "local\n" {
		t.Errorf("x.txt = %q (%v); want the local commit's content, no conflict markers", b, rerr)
	}
}

// The class-split: a co-located operator's merely-modified body is NOT swept
// into another session's sync (it is left dirty and surfaced in PendingBodies),
// while machine-written shards and brand-new bodies still flow, and --include-body names the
// explicit opt-in. This is the fix for the shared-board WIP-sweep accident.
func TestSyncScopesBodiesToPreventForeignSweep(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)

	a := openBoard(t, cloneA)
	t1, err := a.Add("task one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil { // t1 shard + its new body committed
		t.Fatalf("initial sync: %v", err)
	}

	// A co-located operator is mid-edit on t1's body (now modified + tracked)…
	bodyPath := filepath.Join(cloneA, ".furrow", "bodies", t1.ID+".md")
	if err := os.WriteFile(bodyPath, []byte("# task one\n\nWIP progress note, not ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// …while this session adds its own task (new shard + new body).
	t2, err := a.Add("task two", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !p.Committed {
		t.Errorf("t2's shard must be committed: %+v", p)
	}
	// t1's modified body is left uncommitted and reported…
	bodySpec := ".furrow/bodies/" + t1.ID + ".md"
	if strings.TrimSpace(gittest.RunGit(t, git, cloneA, "status", "--porcelain", "--", bodySpec)) == "" {
		t.Errorf("foreign body %s must stay dirty (uncommitted), but the tree is clean for it", bodySpec)
	}
	if !slices.Contains(p.PendingBodies, t1.ID) {
		t.Errorf("PendingBodies = %v; want it to contain %s", p.PendingBodies, t1.ID)
	}
	// …while t2's brand-new body rode along automatically, and t1's did not.
	if !slices.Contains(p.CommittedBodies, t2.ID) {
		t.Errorf("CommittedBodies = %v; want it to contain the new body %s", p.CommittedBodies, t2.ID)
	}
	if slices.Contains(p.CommittedBodies, t1.ID) {
		t.Errorf("t1's foreign edit must not be committed: %v", p.CommittedBodies)
	}
	// t-5f43: the sync pushed but is NOT complete (a body is pending). The SAME
	// stdout summary that claims the push must name that, and --json exposes it as
	// complete=false — the incompleteness can't hide on a separate stream.
	if p.Complete {
		t.Errorf("Complete must be false while a body is pending: %+v", p)
	}
	if !strings.Contains(p.SyncSummary(), "pending_bodies=1") {
		t.Errorf("SyncSummary must name the pending count on the success line, got %q", p.SyncSummary())
	}

	// Explicit opt-in (--include-body) commits the named body and clears the pending nudge.
	p2, err := a.Sync(context.Background(), SyncOpts{Bodies: []string{t1.ID}})
	if err != nil {
		t.Fatalf("opt-in sync: %v", err)
	}
	if !slices.Contains(p2.CommittedBodies, t1.ID) || len(p2.PendingBodies) != 0 {
		t.Errorf("opt-in sync: committed=%v pending=%v; want t1 committed, none pending", p2.CommittedBodies, p2.PendingBodies)
	}
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "status", "--porcelain", "--", bodySpec)); got != "" {
		t.Errorf("t1 body must be clean after the opt-in sync, status: %q", got)
	}
	if !p2.Complete {
		t.Errorf("Complete must be true once nothing is pending: %+v", p2)
	}
	if strings.Contains(p2.SyncSummary(), "pending_bodies") {
		t.Errorf("a complete sync's summary must not mention pending_bodies, got %q", p2.SyncSummary())
	}
}

// A plain sync (no --message) commits under the grammar default,
// `:card_file_box:(board)= sync via furrow`. The literal is pinned here on
// purpose: both earlier defaults were glyph-rejected — the Conventional
// `chore(board):` token outright, and the sigil-less gitmoji form everywhere a
// board repo has closed its v1-acceptance window. Either is a latent exit-3 for
// every sync once a commit-msg hook lands on a board repo.
func TestSyncDefaultMessageGrammar(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	subject := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "log", "-1", "--format=%s"))
	if subject != ":card_file_box:(board)= sync via furrow" {
		t.Errorf("subject = %q, want %q", subject, ":card_file_box:(board)= sync via furrow")
	}
}

// --message overrides the default auto-commit message.
func TestSyncMessageOverride(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{Message: ":card_file_box:(board)= custom words"}); err != nil {
		t.Fatal(err)
	}
	subject := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "log", "-1", "--format=%s"))
	if subject != ":card_file_box:(board)= custom words" {
		t.Errorf("subject = %q", subject)
	}
}

// A context cancelled before/mid-sync (a Ctrl-C / SIGTERM) surfaces as one clean
// "sync-interrupted" error — NOT the misleading "not a git repository" that a
// cancelled rev-parse in Open would otherwise be classified as, nor a raw
// "git fetch: signal: killed" from a killed subprocess. The progress object still
// reports how far the sync got.
func TestSyncInterruptedByCancelledContext(t *testing.T) {
	t.Parallel()
	_, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("work", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled: every git subprocess dies immediately

	p, err := a.Sync(ctx, SyncOpts{})
	if err == nil {
		t.Fatal("a cancelled sync must return an error")
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncInterrupted {
		t.Fatalf("err = %v, want *core.Error id \"sync-interrupted\"", err)
	}
	if p.Pushed {
		t.Errorf("progress must not report pushed on an interrupted sync: %+v", p)
	}
}

// The pre-allowlist partition rule was "everything that is not a body is
// machine-written", which happily published an editor's swap file, a backup ~,
// and a crashed atomicWrite's .tmp-* — and a commit cannot be un-published.
// The allowlist leaves the first two in the working tree and disclosures ride
// in foreign_files + the summary line (t-4dgc). The .tmp-* is furrow's own,
// which sync removes (TestSyncRemovesAStagingFileAKilledWriterLeft).
func TestSyncSkipsForeignFilesInStore(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	t1, err := a.Add("task one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	junk := []string{
		".furrow/bodies/." + t1.ID + ".md.swp",
		".furrow/bodies/" + t1.ID + ".md~",
	}
	for _, f := range junk {
		if err := os.WriteFile(filepath.Join(cloneA, f), []byte("junk"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A real mutation alongside, so the sync has something legitimate to commit.
	t2, err := a.Add("task two", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}

	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !p.Committed || !p.Pushed {
		t.Fatalf("the legitimate shard must still commit and push: %+v", p)
	}
	if !slices.Contains(p.CommittedBodies, t2.ID) {
		t.Errorf("t2's new body must ride along: %v", p.CommittedBodies)
	}
	want := append([]string(nil), junk...)
	sort.Strings(want)
	if !slices.Equal(p.ForeignFiles, want) {
		t.Errorf("ForeignFiles = %v; want %v", p.ForeignFiles, want)
	}
	committed := gittest.RunGit(t, git, cloneA, "show", "--name-only", "--format=", "HEAD")
	tracked := gittest.RunGit(t, git, cloneA, "ls-files")
	for _, f := range junk {
		if strings.Contains(committed, filepath.Base(f)) {
			t.Errorf("%s must not be in the sync commit:\n%s", f, committed)
		}
		if strings.Contains(tracked, filepath.Base(f)) {
			t.Errorf("%s must not be tracked at all:\n%s", f, tracked)
		}
		if strings.TrimSpace(gittest.RunGit(t, git, cloneA, "status", "--porcelain", "--", f)) == "" {
			t.Errorf("%s must remain dirty in the working tree (not swept, not deleted)", f)
		}
	}
	// Foreign junk is not board content: the sync is still complete, but the
	// summary line names the skip on the same line that claims success.
	if !p.Complete {
		t.Errorf("Complete must stay true — foreign files are not board content: %+v", p)
	}
	if !strings.Contains(p.SyncSummary(), "foreign_files=2") {
		t.Errorf("summary must name the skip, got %q", p.SyncSummary())
	}
}

// startConflictedCherryPick leaves dir mid-cherry-pick on a conflicted plain
// file: CHERRY_PICK_HEAD exists and f.txt carries markers. The three-stage
// failure this pins (t-e381): MidOperation used to probe only rebase/merge, so
// sync (1) misdiagnosed the state as sync-unmerged with a misleading stash
// remedy, (2) after a `git add` fell through to a raw exit-3
// "cannot do a partial commit during a cherry-pick" — having staged the BOARD
// files, which (3) `git cherry-pick --continue` then absorbed into the
// operator's foreign commit.
func startConflictedCherryPick(t *testing.T, git, dir string) {
	t.Helper()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gittest.RunGit(t, git, dir, "checkout", "-q", "-b", "side")
	write("f.txt", "side\n")
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-qm", "side")
	gittest.RunGit(t, git, dir, "checkout", "-q", "main")
	write("f.txt", "main\n")
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-qm", "main")
	cmd := exec.Command(git, "cherry-pick", "side")
	cmd.Dir = dir
	_ = cmd.Run() // conflicts; CHERRY_PICK_HEAD left behind
}

func TestSyncRefusesMidCherryPickAndStagesNothing(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	startConflictedCherryPick(t, git, cloneA)
	// A board mutation the sync would want to commit (new, untracked files —
	// created mid-operation, exactly the agent-walks-in scenario).
	a := openBoard(t, cloneA)
	if _, err := a.Add("task one", AddOpts{}); err != nil {
		t.Fatal(err)
	}

	// Stage 1: conflicted cherry-pick. Refused as the classified op-in-progress
	// (exit 2), naming the operation and its exact way out — never the
	// stash-shaped sync-unmerged wording, never a raw git relay.
	_, err := a.Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("sync mid-cherry-pick must be refused")
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncOpInProgress {
		t.Fatalf("kind = %v, want %s (err: %v)", fe, core.KindSyncOpInProgress, err)
	}
	if got := core.ExitCode(err); got != int(core.CodeValidation) {
		t.Errorf("exit = %d, want %d", got, core.CodeValidation)
	}
	for _, want := range []string{"cherry-pick", "--continue", "--abort"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error must name %q, got: %v", want, err)
		}
	}

	// Stage 2: the operator resolves and `git add`s the conflicted file — index
	// clean, CHERRY_PICK_HEAD still present. Still the same classified refusal
	// (this exact state used to reach `git commit` and stage the board).
	if err := os.WriteFile(filepath.Join(cloneA, "f.txt"), []byte("resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "f.txt")
	_, err = a.Sync(context.Background(), SyncOpts{})
	fe = core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncOpInProgress {
		t.Fatalf("post-add kind = %v, want %s (err: %v)", fe, core.KindSyncOpInProgress, err)
	}
	// The refusal must have staged NOTHING: only the operator's own f.txt.
	if staged := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "diff", "--cached", "--name-only")); staged != "f.txt" {
		t.Errorf("staged = %q, want only f.txt — board files must never enter the foreign operation", staged)
	}

	// Stage 3: the operator backs out; sync now proceeds and commits the board.
	gittest.RunGit(t, git, cloneA, "cherry-pick", "--abort")
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync after abort: %v", err)
	}
	if !p.Committed || !p.Pushed {
		t.Errorf("board must commit and push once the operation is gone: %+v", p)
	}
	// And the board commit is furrow's own, not a cherry-pick absorption.
	if sub := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "log", "-1", "--format=%s")); sub != DefaultSyncMessage {
		t.Errorf("HEAD subject = %q, want the sync default %q", sub, DefaultSyncMessage)
	}
}

// The unattended path has the same pre-flight: a mutation during someone's
// cherry-pick must not stage the board into it — autocommit warns and skips.
func TestAutoCommitSkipsMidOperation(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	startConflictedCherryPick(t, git, cloneA)

	a := openBoard(t, cloneA)
	a.AutoCommit = true
	if _, err := a.Add("task one", AddOpts{}); err != nil {
		t.Fatal(err) // the mutation itself must survive
	}
	res := a.AutoCommitFlush(context.Background(), "add", nil, nil)
	if !res.Attempted || res.Committed {
		t.Fatalf("flush must attempt and skip: %+v", res)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "cherry-pick") {
		t.Errorf("the skip must be disclosed naming the operation: %v", res.Warnings)
	}
	// f.txt legitimately sits in the index (the conflict's unmerged entries);
	// what must NOT be there is anything of the board's.
	if staged := gittest.RunGit(t, git, cloneA, "diff", "--cached", "--name-only"); strings.Contains(staged, ".furrow") {
		t.Errorf("autocommit staged board files during a foreign operation:\n%s", staged)
	}
}

// The touched-bodies journal carries "furrow itself wrote this body" across
// processes: `furrow note` in one process, plain `furrow sync` in the next
// (t-dw9v — the progress record CLAUDE.md tells agents to keep in the body was
// exactly what a plain sync left unpublished). A co-located operator's hand
// edit must still stay pending in the same sync.
func TestSyncPublishesJournaledBodiesButNotHandEdits(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)

	a := openBoard(t, cloneA)
	t1, err := a.Add("mine", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := a.Add("theirs", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Process 1: furrow's own write (note → body + shard), then the process
	// ends — the CLI's post-run journals what autocommit did not commit.
	if _, err := a.AddNote(t1.ID, "progress: step 3 done, resume at parser"); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())

	// Meanwhile a co-located operator hand-edits t2's body (no furrow write).
	handEdit := filepath.Join(cloneA, ".furrow", "bodies", t2.ID+".md")
	if err := os.WriteFile(handEdit, []byte("# theirs\n\nWIP prose, not furrow's to publish\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Process 2: a PLAIN sync — no --include-body, no --all-bodies.
	b := openBoard(t, cloneA)
	p, err := b.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("plain sync: %v", err)
	}
	if !slices.Contains(p.CommittedBodies, t1.ID) {
		t.Errorf("furrow's own note must be committed by a plain sync: %+v", p)
	}
	if !slices.Contains(p.PendingBodies, t2.ID) || slices.Contains(p.CommittedBodies, t2.ID) {
		t.Errorf("the hand edit must stay pending: committed=%v pending=%v", p.CommittedBodies, p.PendingBodies)
	}

	// The other machine reads the note's prose.
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	remote, err := os.ReadFile(filepath.Join(cloneB, ".furrow", "bodies", t1.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(remote), "resume at parser") {
		t.Errorf("clone B must read the note, got:\n%s", remote)
	}

	// The journal is consumed: a THIRD sync must not re-name t1 (nothing dirty),
	// and the hand edit is still the only pending body.
	c := openBoard(t, cloneA)
	p2, err := c.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("third sync: %v", err)
	}
	if len(p2.CommittedBodies) != 0 {
		t.Errorf("nothing furrow-written is dirty anymore: %+v", p2)
	}
	if !slices.Contains(p2.PendingBodies, t2.ID) {
		t.Errorf("the hand edit still pends: %+v", p2)
	}
}

// A journaled body later published by other means (here: an explicit --include-body sync)
// must fall out of the journal instead of being re-committed forever; a clean
// tree clears the journal outright.
func TestSyncJournalDrainsOnCleanTree(t *testing.T) {
	t.Parallel()
	_, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	t1, err := a.Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddNote(t1.ID, "note rides the same sync as the add"); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	// Everything published; the next sync sees a clean tree and an empty (or
	// absent) journal — committing nothing.
	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Committed || len(p.CommittedBodies) != 0 || len(p.PendingBodies) != 0 {
		t.Errorf("clean tree must sync clean: %+v", p)
	}
}

// Every sync commit names its own execution — host, pid, launcher chain, board
// checkout — in a Furrow-sync trailer. The forensics this enables were
// impossible when three identical "sync via furrow" commits appeared on the
// shared board: author and committer are the same configured identity on every
// machine, so git had no answer to "which machine, which launcher?" and a wrong
// guess was reported as fact (t-zrjf). The subject stays untouched
// (TestSyncDefaultMessageGrammar pins it) — attribution rides below, invisible
// to --oneline — and -m does not suppress it: the writer nobody remembers
// launching is exactly the one that must stamp itself.
func TestSyncCommitCarriesAttributionTrailer(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("x", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	trailerOf := func() string {
		body := gittest.RunGit(t, git, cloneA, "log", "-1", "--format=%B")
		for _, l := range strings.Split(body, "\n") {
			if strings.HasPrefix(l, "Furrow-sync: ") {
				return l
			}
		}
		t.Fatalf("no Furrow-sync trailer in:\n%s", body)
		return ""
	}

	tr := trailerOf()
	for _, want := range []string{"host=", "pid=" + strconv.Itoa(os.Getpid()), "dir="} {
		if !strings.Contains(tr, want) {
			t.Errorf("trailer %q missing %s", tr, want)
		}
	}
	// dir names the board checkout this sync ran in (git may resolve symlinks,
	// so match on the unique leaf, not the whole path).
	if !strings.Contains(tr, "dir=") || !strings.Contains(tr, filepath.Base(cloneA)) {
		t.Errorf("trailer %q should name the board checkout %q", tr, filepath.Base(cloneA))
	}

	// -m overrides the subject, never the attribution.
	if _, err := a.Add("y", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{Message: ":card_file_box:(board)= custom subject"}); err != nil {
		t.Fatal(err)
	}
	subject := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "log", "-1", "--format=%s"))
	if subject != ":card_file_box:(board)= custom subject" {
		t.Errorf("subject = %q, want the -m override", subject)
	}
	trailerOf()
}

// A `.tmp-*` under bodies/assets/ is a crashed write's staging file, not a blob
// sync may publish (t-rns9).
func TestMachineSyncPathSkipsStagingFiles(t *testing.T) {
	if machineSyncPath(".furrow", ".furrow/bodies/assets/.tmp-crashed") {
		t.Error("a staging file under assets/ must not be a machine path")
	}
	if !machineSyncPath(".furrow", ".furrow/bodies/assets/t-x-shot.png") {
		t.Error("a real asset is a machine path")
	}
	if machineSyncPath(".furrow", ".furrow/archive/bodies/assets/.tmp-crashed") {
		t.Error("nor under the archive store")
	}
}

// A deleted shard is a change sync must publish: `git add -- <gone path>`
// refuses a file that no longer exists, so the first `furrow rm` (or a
// rebuild that empties the store) killed every later sync with "pathspec did
// not match any files" — the rebuild of furrow-usage-example hit it on
// 2026-09-24.
func TestSyncCommitsDeletedShards(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	task, err := a.Add("removed, deletion left unstaged", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := a.Add("removed, deletion staged by git rm", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if _, err := openBoard(t, cloneA).RemoveTasks([]string{task.ID, staged.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	// A staged deletion is the shape a rebuild leaves (`git rm` of the old
	// shards); `git add` refuses such a path outright.
	gittest.RunGit(t, git, cloneA, "add", "-A", "--", ".furrow/tasks/"+staged.ID+".json", ".furrow/bodies/"+staged.ID+".md")
	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync after rm: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pushed {
		t.Errorf("the deletion must be committed and pushed, got %+v", p)
	}
	if out := gittest.RunGit(t, git, cloneA, "status", "--porcelain", "--", ".furrow"); strings.TrimSpace(out) != "" {
		t.Errorf("tree must be clean after sync, got:\n%s", out)
	}
}
