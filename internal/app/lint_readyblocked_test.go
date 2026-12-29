package app

import (
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// A task in an actionable ([next].lanes) lane whose dep is still open is a
// board-state ERROR: `furrow next` will never hand it out, so its lane is lying.
func TestLintErrorsReadyTaskWithOpenDep(t *testing.T) {
	a := newApp()
	seedTask(t, a, core.Task{ID: "t-work", Lane: "ready", Deps: []string{"t-dep"}}, "# work\n")
	seedTask(t, a, core.Task{ID: "t-dep", Lane: "backlog"}, "# dep\n")

	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if !hasProblem(ps, "ready-blocked", "t-work", core.SevError) {
		t.Errorf("expected a ready-blocked error on t-work: %+v", ps)
	}
	if !core.HasErrors(ps) {
		t.Errorf("ready-blocked must fail lint: %+v", ps)
	}
}

// The same blocked shape parked OUTSIDE the next lanes is fine — waiting on a
// dep is exactly what backlog is for. And once the dep is done, the ready task
// is clean.
func TestLintReadyBlockedQuietWhenParkedOrSatisfied(t *testing.T) {
	a := newApp()
	seedTask(t, a, core.Task{ID: "t-parked", Lane: "backlog", Deps: []string{"t-open"}}, "# parked\n")
	seedTask(t, a, core.Task{ID: "t-open", Lane: "backlog"}, "# open\n")
	closed := a.Clock.Now()
	seedTask(t, a, core.Task{ID: "t-work", Lane: "ready", Deps: []string{"t-shipped"}}, "# work\n")
	seedTask(t, a, core.Task{ID: "t-shipped", Lane: "done", Closed: &closed}, "# shipped\n")

	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t-parked", "t-work"} {
		if hasProblem(ps, "ready-blocked", id, core.SevError) {
			t.Errorf("unexpected ready-blocked error on %s: %+v", id, ps)
		}
	}
}

// Through the board's own config: the default lanes, one the board made terminal
// itself, and the level [lint.severity] gives the code. A warn, so lint has no
// error to fail on.
func TestLintWarnsOpenTaskBehindParkedDep(t *testing.T) {
	a := newApp()
	a.Cfg.Lanes = append(a.Cfg.Lanes, "later")
	a.Cfg.Terminal["later"] = true
	seedTask(t, a, core.Task{ID: "t-ice", Lane: "icebox"}, "# ice\n")
	seedTask(t, a, core.Task{ID: "t-bin", Lane: "bin"}, "# bin\n")
	seedTask(t, a, core.Task{ID: "t-later", Lane: "later"}, "# later\n")
	seedTask(t, a, core.Task{ID: "t-wice", Lane: "backlog", Deps: []string{"t-ice"}}, "# w\n")
	seedTask(t, a, core.Task{ID: "t-wbin", Lane: "backlog", Deps: []string{"t-bin"}}, "# w\n")
	seedTask(t, a, core.Task{ID: "t-wlater", Lane: "backlog", Deps: []string{"t-later"}}, "# w\n")

	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t-wice", "t-wbin", "t-wlater"} {
		if !hasProblem(ps, "dep-parked", id, core.SevWarn) {
			t.Errorf("expected a dep-parked warn on %s: %+v", id, ps)
		}
	}
	if n := len(problemsWithCode(ps, "dep-parked")); n != 3 || core.HasErrors(ps) {
		t.Errorf("want 3 dep-parked findings and no error, got %d: %+v", n, ps)
	}

	a.Cfg.LintSeverity = map[string]string{"dep-parked": core.SevError}
	if ps, err = a.Lint(); err != nil || !hasProblem(ps, "dep-parked", "t-wice", core.SevError) {
		t.Errorf("[lint.severity] dep-parked = error must re-level it (%v): %+v", err, ps)
	}
}
