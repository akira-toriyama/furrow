package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// A sync publishing an `epic activate` reports the switch in its progress.
// Real-git e2e (the setupClones harness), because the capture reads the epic
// shards the unpushed commits moved (@{upstream}..HEAD), which no memstore
// can fake. `at` is the epic's `activated`, the instant the clock gave — the
// machine zone is moved off UTC so a local rendering of it cannot pass.
func TestSyncReportsPublishedEpicSwitches(t *testing.T) {
	orig := time.Local
	time.Local = jst
	t.Cleanup(func() { time.Local = orig })
	_, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	now := time.Date(2026, 10, 28, 8, 51, 7, 0, time.UTC)
	clk := &fixedClock{t: now}
	a.Clock = clk
	id := mustEpic(t, a, "focus epic", EpicAddOpts{Repos: []string{"o/r"}})
	quiet := mustEpic(t, a, "never opened", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, _, err := a.EpicActivate(id, "session start"); err != nil {
		t.Fatal(err)
	}
	// A line typed into a body in the shape furrow writes is prose: the
	// switches are read from shards.
	if _, _, _, err := a.EpicSetBody(quiet, "# never opened\n\n2026-10-28 08:00 activated — typed by hand\n", nil); err != nil {
		t.Fatal(err)
	}

	sync := func(step string) []EpicSwitch {
		t.Helper()
		p, err := a.Sync(context.Background(), SyncOpts{AllBodies: true})
		if err != nil {
			t.Fatalf("%s: sync: %v (progress %+v)", step, err, p)
		}
		return p.Switches
	}
	sws := sync("the activation")
	if len(sws) != 1 {
		t.Fatalf("switches = %+v, want exactly the one activation", sws)
	}
	if sw := sws[0]; sw.Epic != id || sw.Title != "focus epic" || !sw.At.Equal(now) || sw.At.Location() != time.UTC {
		t.Errorf("switch = %+v, want epic %s titled, at its activated %s in UTC", sw, id, now)
	}

	// Once published, the switch must not re-report on every later sync — it
	// belongs to the session that made it. Nor does a write that leaves
	// `activated` alone (a deactivation, a retitle).
	if sws := sync("nothing new"); len(sws) != 0 {
		t.Errorf("an already-published switch re-reported: %+v", sws)
	}
	if _, _, err := a.EpicDeactivate(id, "stepping away"); err != nil {
		t.Fatal(err)
	}
	if sws := sync("the deactivation"); len(sws) != 0 {
		t.Errorf("a deactivation reported as a switch: %+v", sws)
	}

	// Opening it again is a switch again, at the new instant. An epic opened
	// and left before the sync is named too: the switch happened.
	clk.t = now.Add(time.Hour)
	mustActivate(t, a, id)
	if _, _, err := a.EpicDeactivate(id, ""); err != nil {
		t.Fatal(err)
	}
	if sws := sync("the second activation"); len(sws) != 1 || sws[0].Epic != id || !sws[0].At.Equal(clk.t) {
		t.Errorf("switches = %+v, want %s once more at %s", sws, id, clk.t)
	}
}

// The sync that publishes a `furrow upgrade` names no switch. The upgrade
// fills `activated` from each epic's v12 body record, so against the upstream
// — still on v12 — every such epic would read as activated just now (104 of
// them on the board this was written for). The first activation after it is
// reported as usual.
func TestSyncPublishingAnUpgradeReportsNoSwitches(t *testing.T) {
	git, cloneA, _ := setupClones(t)
	store := filepath.Join(cloneA, DirName)
	for name, data := range boardFiles(t, boardV12Dir) {
		p := filepath.Join(store, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "the board a v12 furrow wrote")
	gittest.RunGit(t, git, cloneA, "push", "-q")

	a := openBoard(t, cloneA)
	rep, err := a.Upgrade(true)
	if err != nil || !rep.Applied {
		t.Fatalf("upgrade: %+v (%v)", rep, err)
	}
	e, ok, err := a.Store.LoadEpic("e-frzn1")
	if err != nil || !ok || e.Activated == nil {
		t.Fatalf("fixture: the upgrade must fill e-frzn1's activated from its body (%+v, %v)", e, err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed {
		t.Fatalf("sync the upgrade: %v (progress %+v)", err, p)
	}
	if len(p.Switches) != 0 {
		t.Errorf("the upgrade's own push reported switches: %+v", p.Switches)
	}
	// The same push carries the removal of the shard kind v13 dropped: left
	// out of the commit, the deleted repos/ file would sit in this checkout
	// as a change no sync ever publishes, and stay on every other machine.
	if left := gittest.RunGit(t, git, cloneA, "ls-tree", "-r", "--name-only", "@{upstream}", "--", DirName+"/repos"); strings.TrimSpace(left) != "" {
		t.Errorf("upstream still holds repos/ after the upgrade was synced:\n%s", left)
	}
	if dirty := gittest.RunGit(t, git, cloneA, "status", "--porcelain"); strings.TrimSpace(dirty) != "" {
		t.Errorf("the sync left the checkout dirty:\n%s", dirty)
	}

	if _, _, err := a.EpicDeactivate("e-frzn1", ""); err != nil {
		t.Fatal(err)
	}
	mustActivate(t, a, "e-frzn2")
	p, err = a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync after the upgrade: %v (progress %+v)", err, p)
	}
	if len(p.Switches) != 1 || p.Switches[0].Epic != "e-frzn2" {
		t.Errorf("switches = %+v, want the one activation made after the upgrade", p.Switches)
	}
}

// LintErrorCounts is a.Lint() plus counting: errors only, keyed by code — the
// numbers the sync summary prints. A board that requires an epic
// ([lint].epic_required) and has one must show an open unfiled task as
// epic-required here, because surfacing that state in the loop that always
// runs is the whole point of the ride-along.
func TestLintErrorCountsCountsErrorsByCode(t *testing.T) {
	a := newApp()
	a.Cfg.LintEpicRequired = true
	mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	if _, err := a.Add("open and unfiled", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	sum, err := a.LintErrorCounts()
	if err != nil {
		t.Fatal(err)
	}
	if sum.Codes["epic-required"] == 0 {
		t.Errorf("counts = %+v, want epic-required counted as an error", sum)
	}
	if sum.Errors == 0 {
		t.Errorf("errors = 0, want the total to include every counted code")
	}
}
