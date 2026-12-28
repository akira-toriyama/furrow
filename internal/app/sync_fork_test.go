package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// A fork is one predecessor each side minted a DIFFERENT occurrence from. The
// same id on both sides is one occurrence (a cherry-pick), a side that minted
// nothing from the task has nothing to fork with, and a shared occurrence
// beside a different one on each side is still a fork.
func TestForkedFrom(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name            string
		local, upstream map[string][]string
		want            []string
	}{
		{"each side minted its own", map[string][]string{"t-x": {"t-mine"}}, map[string][]string{"t-x": {"t-theirs"}}, []string{"t-x"}},
		{"the same occurrence on both sides", map[string][]string{"t-x": {"t-same"}}, map[string][]string{"t-x": {"t-same"}}, nil},
		{"only this checkout minted", map[string][]string{"t-x": {"t-mine"}}, map[string][]string{}, nil},
		{"only upstream minted", map[string][]string{}, map[string][]string{"t-x": {"t-theirs"}}, nil},
		{"each minted from a different task", map[string][]string{"t-x": {"t-mine"}}, map[string][]string{"t-y": {"t-theirs"}}, nil},
		{"upstream holds this checkout's and one more", map[string][]string{"t-x": {"t-same"}}, map[string][]string{"t-x": {"t-same", "t-theirs"}}, nil},
		{"a shared one beside one each", map[string][]string{"t-x": {"t-mine", "t-same"}}, map[string][]string{"t-x": {"t-same", "t-theirs"}}, []string{"t-x"}},
		{"two forks, sorted", map[string][]string{"t-y": {"t-m2"}, "t-x": {"t-m1"}}, map[string][]string{"t-x": {"t-t1"}, "t-y": {"t-t2"}}, []string{"t-x", "t-y"}},
	} {
		if got := forkedFrom(row.local, row.upstream); !slices.Equal(got, row.want) {
			t.Errorf("%s: forkedFrom = %v, want %v", row.name, got, row.want)
		}
	}
}

// Two closes in one second leave the closed task's shard identical on both
// sides, so there is nothing to take from upstream: the remedy is the removal
// and the sync, with no checkout, no word about the closed stamp and no
// one-unit warning for a single step. And a task a side archived says what
// the steps cannot settle instead of promising the sync goes through.
func TestCloseRemedyTakesUpstreamsShardOnlyWhereClosedIsDisputed(t *testing.T) {
	t.Parallel()
	agree := closeDispute{
		ID: "t-k3m9p", Path: ".furrow/tasks/t-k3m9p.json",
		Local: []string{"t-own"}, Upstream: []string{"t-up"}, Carriers: []string{"t-up"},
	}
	msg := closeRemedy("/b", []closeDispute{agree}, true, false)
	if want := "Settle t-k3m9p on upstream's side. In this order: (1) `furrow rm t-own --yes` deletes"; !strings.HasPrefix(msg, want) {
		t.Errorf("remedy for shards that agree opens\n  %s\nwant it to open\n  %s", msg, want)
	}
	for _, not := range []string{"checkout @{u}", "closed stamp", "one unit"} {
		if strings.Contains(msg, not) {
			t.Errorf("remedy for shards that agree says %q:\n%s", not, msg)
		}
	}

	// rm says that the series ends with the occurrence it deletes. The remedy
	// names the task that carries it on, and only where there is one.
	alarm := "(rm says that this ends the series, as it sees this checkout alone: t-up upstream carries on t-k3m9p's series)"
	if !strings.Contains(msg, alarm) {
		t.Errorf("remedy for a fork lacks %q:\n%s", alarm, msg)
	}
	spent := agree
	spent.Carriers = nil
	if msg := closeRemedy("/b", []closeDispute{spent}, true, false); strings.Contains(msg, "rm says") {
		t.Errorf("remedy where upstream's series is over says that it is carried on:\n%s", msg)
	}

	disputed := agree
	disputed.ID, disputed.Path, disputed.Take, disputed.RevertsRead = "t-taken", ".furrow/tasks/t-taken.json", true, true
	disputed.Local = []string{"t-own2"}
	// A --pull-only sync that stopped is named with its flag: the plain one
	// would publish what the operator kept back (t-h455).
	if msg := closeRemedy("/b", []closeDispute{agree}, true, true); !strings.Contains(msg, "`furrow sync --pull-only`") || strings.Contains(msg, "`furrow sync`") {
		t.Errorf("the remedy of a pull-only stop must name `furrow sync --pull-only`, and no other sync:\n%s", msg)
	}
	if strings.Contains(msg, "--pull-only") {
		t.Errorf("the remedy of a plain sync's stop must not name --pull-only:\n%s", msg)
	}
	msg = closeRemedy("/b", []closeDispute{agree, disputed}, true, false)
	for _, want := range []string{
		"No furrow command sets the closed stamp, so settle t-k3m9p, t-taken on upstream's side",
		"sync holds to it: run after the checkout alone it stops again before rebasing",
		"(1) `git -C /b checkout @{u} -- .furrow/tasks/t-taken.json` puts upstream's shard in place of yours; (2) `furrow rm t-own t-own2 --yes`",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("remedy for one agreeing and one disputed shard lacks %q:\n%s", want, msg)
		}
	}

	// Only this checkout minted: no fork for the check to see, so the half-run
	// warning must not promise a stop.
	alone := disputed
	alone.Upstream, alone.Carriers = nil, nil
	msg = closeRemedy("/b", []closeDispute{alone}, true, false)
	if want := "a sync run after the checkout alone publishes the occurrences your own close minted, still open, and nothing stops it"; !strings.Contains(msg, want) {
		t.Errorf("remedy with nothing minted upstream lacks %q:\n%s", want, msg)
	}

	apart := agree
	apart.Path, apart.Apart = ".furrow/archive/tasks/t-k3m9p.json", true
	for _, read := range []bool{true, false} {
		msg = closeRemedy("/b", []closeDispute{apart}, read, false)
		if want := "`furrow sync` — which can still stop on t-k3m9p: a side archived or removed it"; !strings.Contains(msg, want) {
			t.Errorf("read=%v: remedy for an archived task lacks %q:\n%s", read, want, msg)
		}
		if strings.Contains(msg, "checkout @{u}") {
			t.Errorf("read=%v: remedy prints a checkout of a shard a side no longer holds hot:\n%s", read, msg)
		}
	}
}

// bite-exempt: pins unchanged behavior across the split of the pull into a
// fetch and a rebase. A fetch that cannot reach the remote fails the sync as
// git-failed naming the fetch, after the commit and before any rebase: not a
// conflict, nothing pulled, no rebase left in progress.
func TestSyncUnreachableRemoteFailsInTheFetch(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("offline", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "remote", "set-url", "origin", t.TempDir()+"/gone")

	p, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !strings.HasPrefix(fe.Msg, "git fetch: ") {
		t.Fatalf("sync against an unreachable remote = %v, want git-failed naming the fetch", err)
	}
	if !p.Committed || p.Pulled || p.Pushed || p.Conflict || p.Complete {
		t.Errorf("progress = %+v, want committed and nothing else", p)
	}
	if out := gittest.RunGit(t, git, cloneA, "status"); strings.Contains(out, "rebase") {
		t.Errorf("a rebase is in progress after a failed fetch:\n%s", out)
	}
}

// The fork check runs mintedSince on every pull with commits on both sides,
// so its cost must not grow with what a side ADDED: it read each added body
// with a git process of its own, and 300 local adds put two seconds on the
// sync (review of #570). Counted here through a git that logs its calls: one
// diff and one batched read, whatever the number of tasks.
func TestMintedSinceSpawnsNoGitPerAddedTask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the call-counting git is a POSIX shell script")
	}
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "base")
	const added = 40
	for i := range added {
		id := fmt.Sprintf("t-%05d", i)
		body := "# task\n"
		if i == 7 {
			body = "previous: [[t-root]]\n\n# task\n"
		}
		for rel, content := range map[string]string{core.TaskPath(id): "{}\n", core.BodyPath(id): body} {
			p := filepath.Join(dir, ".furrow", filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-q", "-m", "adds")

	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"$*\" >>'" + calls + "'\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { // #nosec G306 -- a test's executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r, err := gitrepo.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(calls, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	minted := mintedSince(context.Background(), r, ".furrow", "HEAD~1", "HEAD")
	if len(minted) != 1 || !slices.Equal(minted["t-root"], []string{"t-00007"}) {
		t.Errorf("mintedSince = %v, want the one occurrence among the %d adds", minted, added)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "\n"); n != 2 {
		t.Errorf("mintedSince over %d added tasks ran git %d times, want 2 (one diff, one batched read):\n%s", added, n, log)
	}
}

// A --pull-only sync commits nothing, so a close typed in its checkout is in
// the working tree alone, with the occurrence it minted. The reads that set
// this checkout against upstream asked HEAD. Closed in one second on both
// sides, the two occurrences were pulled together, and the next sync published
// both as open carriers of one series; closed a second apart, the stop's steps
// left out the occurrence minted here, and following them published it
// (t-b8c8). The steps are followed here as printed.
func TestPullOnlySyncReadsTheCloseNoCommitHolds(t *testing.T) {
	t.Parallel()
	for name, apart := range map[string]time.Duration{"closed in one second": 0, "closed a second apart": time.Second} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
			chore, err := boardAt(t, cloneA, t1).Add("weekly chore", AddOpts{Due: "2026-10-06", Repeat: "weekly"})
			if err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)
			theirs := closeMinting(t, boardAt(t, cloneA, t1), chore.ID)
			syncGoesOn(t, git, cloneA)
			if _, err := boardAt(t, cloneB, t1.Add(apart)).Done(chore.ID); err != nil {
				t.Fatal(err)
			}
			idx, err := openBoard(t, cloneB).load()
			if err != nil {
				t.Fatal(err)
			}
			var mine string
			for _, tk := range idx.Tasks {
				if tk.ID != chore.ID {
					mine = tk.ID
				}
			}
			before := gittest.RunGit(t, git, cloneB, "status", "--porcelain")

			p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindSyncConflict || p.Pulled {
				t.Fatalf("pull-only sync = %+v, %v; want sync-conflict before anything is pulled", p, err)
			}
			if !strings.Contains(fe.Msg, "`furrow rm "+mine+" --yes`") {
				t.Fatalf("the steps leave out the occurrence this checkout's close minted (%s): %s", mine, fe.Msg)
			}
			if want := theirs + " upstream carries on " + chore.ID + "'s"; !strings.Contains(fe.Msg, want) {
				t.Errorf("the steps do not say %q beside the rm that says the series ends: %s", want, fe.Msg)
			}
			details, _ := fe.Details.(map[string]any)
			occ, _ := details["occurrences"].(map[string]map[string][]string)
			if got := occ[chore.ID]["local"]; !slices.Equal(got, []string{mine}) {
				t.Errorf("details.occurrences[%s].local = %v; want [%s]", chore.ID, got, mine)
			}
			if apart == 0 {
				if after := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); after != before {
					t.Errorf("the stop before the rebase changed the checkout:\n%s\nwas:\n%s", after, before)
				}
			} else {
				runPrinted(t, git, fe.Msg, " checkout @{u} -- ")
			}
			if _, err := openBoard(t, cloneB).RemoveTasks([]string{mine}, RemoveOpts{Apply: true}); err != nil {
				t.Fatal(err)
			}
			if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || !p.Pulled {
				t.Fatalf("pull-only sync after the steps = %+v, %v; want it pulled", p, err)
			}
			syncGoesOn(t, git, cloneB)
			ps, err := openBoard(t, cloneB).Lint()
			if err != nil {
				t.Fatal(err)
			}
			for _, pr := range ps {
				if pr.Code == "repeat-fork" {
					t.Errorf("the series runs twice over after the steps: %s", pr.Msg)
				}
			}
		})
	}
}
