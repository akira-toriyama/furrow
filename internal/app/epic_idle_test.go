package app

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// epic-no-active folds: one idle repo keeps the targeted per-repo line, several
// collapse into ONE problem naming them all (22 one-per-repo lines measured on
// a dormant-heavy board — a wall the reader scrolls past). Same code either
// way, so the filters are unaffected. The fold parts the repos too: an epic to
// open where one has work, the tasks to file where none has.
func TestEpicNoActiveFoldsManyRepos(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			noActive := func() []core.Problem { return problemsWithCode(mustLint(t, a), "epic-no-active") }
			one := func() string {
				t.Helper()
				ps := noActive()
				if len(ps) != 1 || ps[0].ID != "board" || ps[0].Severity != core.SevWarn {
					t.Fatalf("several idle repos must fold into one warn about the board, got %+v", ps)
				}
				return ps[0].Msg
			}
			active := a.EpicLanes().Active

			focus := mustEpicIn(t, a, "in me/a", "me/a")
			if ps := noActive(); len(ps) != 1 || ps[0].ID != "me/a" ||
				ps[0].Msg != "no active epic for me/a — pick one with `furrow epic ls -r me/a` + `furrow epic move <id> "+active+"`" {
				t.Fatalf("one idle repo keeps the per-repo line, got %+v", ps)
			}

			mustEpicIn(t, a, "in the others", "me/b", "me/c")
			mustMember(t, a, focus, "done", "me/quiet")
			pick := "pick one per repo you are working in: `furrow epic ls -r <repo>` + `furrow epic move <id> " + active + "`"
			if got, want := one(), "no active epic for 3 repos with open work (me/a, me/b, me/c) — "+pick; got != want {
				t.Errorf("fold = %q, want %q", got, want)
			}

			// A repo an active epic is using is not idle: only the uncovered ones
			// fold.
			mustActivate(t, a, focus)
			if got, want := one(), "no active epic for 2 repos with open work (me/b, me/c) — "+pick; got != want {
				t.Errorf("fold = %q, want %q", got, want)
			}

			// me/loose has work no epic holds, so no move of an epic ends it.
			mustAdd(t, a, "loose", AddOpts{Lane: "ready", Repos: []string{"me/loose"}, NoEpic: true})
			if got, want := one(), "no active epic for 3 repos with open work (me/b, me/c, me/loose) — "+pick+
				"; no epic to open has work in me/loose, so file the open tasks there under one (`furrow set <id>... -e <epic>`)"; got != want {
				t.Errorf("fold = %q, want %q", got, want)
			}

			// me/a's work is over and a loose task is left: the focus is still
			// there, and next is where its state is told.
			idx, err := a.load()
			if err != nil {
				t.Fatal(err)
			}
			for i := range idx.Tasks {
				if idx.Tasks[i].Epic == focus {
					if _, err := a.Move(idx.Tasks[i].ID, "done"); err != nil {
						t.Fatal(err)
					}
				}
			}
			mustAdd(t, a, "loose too", AddOpts{Lane: "ready", Repos: []string{"me/a"}, NoEpic: true})
			if got := one(); !strings.Contains(got, "4 repos with open work (me/a, me/b, me/c, me/loose)") ||
				!strings.Contains(got, "has work in me/a, me/loose, so file") || !strings.HasSuffix(got, "; an active epic hands out nothing in me/a, and `furrow next -r <repo>` says what to do with it") {
				t.Errorf("fold with a finished focus = %q", got)
			}
		})
	}
}

// A repo's shelved tasks ask for no epic: an epic that holds nothing else uses
// no repo, so the warning would outlast every move. That is so of an open lane
// too, once [epic].ignore_task_lanes names it.
func TestEpicNoActiveCountsNoShelvedTask(t *testing.T) {
	a, _ := newAppWith()
	a.Cfg.EpicIgnoreTaskLanes = map[string]bool{"icebox": true, "backlog": true}
	e := mustEpicIn(t, a, "shelved", "o/r") // its task is in the backlog
	idle := func() []core.Problem { return problemsWithCode(mustLint(t, a), "epic-no-active") }
	if got := idle(); len(got) != 0 {
		t.Errorf("only shelved work in o/r: got %+v", got)
	}
	mustActivate(t, a, e)
	if got := idle(); len(got) != 0 {
		t.Errorf("the epic is active, and only shelved work in o/r: got %+v", got)
	}
	mustAdd(t, a, "work", AddOpts{Lane: "ready", Repos: []string{"o/r"}, NoEpic: true})
	got := idle()
	if len(got) != 1 || !strings.Contains(got[0].Msg, e+" \"shelved\" is stuck — 1 open member but none actionable") ||
		!strings.Contains(got[0].Msg, "or file the repo's open tasks under another epic (`furrow set t-") {
		t.Errorf("work no epic holds beside a stuck epic: got %+v", got)
	}
}

// A board can raise epic-no-active to an error, and the write that causes one is
// told of it. Lint runs over both sides of every write, so the finding there is
// worded from the board alone: an epic whose tasks are all archived would have
// each write read the archive twice.
func TestAWriteIsToldOfARaisedEpicNoActive(t *testing.T) {
	a := newFSApp(t)
	a.Cfg.LintSeverity = map[string]string{"epic-no-active": "error"}
	focus := mustEpic(t, a, "finished", EpicAddOpts{})
	did := mustMember(t, a, focus, "done", "o/r")
	mustActivate(t, a, focus)
	if _, err := a.ArchiveIDs([]string{did.ID}, false); err != nil {
		t.Fatal(err)
	}

	b := NewWithStore(a.Store, a.Cfg, a.Clock)
	b.Dir = a.Dir
	loose := mustAdd(t, b, "loose", AddOpts{Lane: "ready", Repos: []string{"o/r"}, NoEpic: true})
	ps, err := lintErrorsOf(b)
	if err != nil || len(ps) != 1 || ps[0].Code != "epic-no-active" || ps[0].ID != "o/r" || !strings.Contains(ps[0].Msg, "`furrow set "+loose.ID+" -e ") {
		t.Fatalf("new errors = %+v (%v), want epic-no-active for o/r, naming %s", ps, err, loose.ID)
	}
	if strings.Contains(ps[0].Msg, "archived") {
		t.Errorf("the write read the archive: %s", ps[0].Msg)
	}
	if ps := problemsWithCode(mustLint(t, b), "epic-no-active"); len(ps) != 1 || !strings.Contains(ps[0].Msg, focus+" \"finished\" is finished — its one member is done and archived") {
		t.Errorf("lint must name the finished epic: %+v", ps)
	}
}

// Several idle repos are one finding about the board, so its id says nothing of
// which: a write that adds one more is told of, and a write that takes one away
// is not, whether one or several are left.
func TestAWriteIsToldOfOneMoreIdleRepo(t *testing.T) {
	a, _ := newAppWith()
	a.Cfg.LintSeverity = map[string]string{"epic-no-active": "error"}
	mustEpic(t, a, "any", EpicAddOpts{})
	var ids []string
	loose := func(repo string) func(*App) {
		return func(b *App) {
			ids = append(ids, mustAdd(t, b, "loose", AddOpts{Lane: "ready", Repos: []string{repo}, NoEpic: true}).ID)
		}
	}
	finish := func(b *App) {
		if _, err := b.Move(ids[0], "done"); err != nil {
			t.Fatal(err)
		}
		ids = ids[1:]
	}
	for i, c := range []struct {
		write func(*App)
		told  bool
	}{
		{loose("o/a"), true},
		{loose("o/b"), true},
		{loose("o/c"), true},
		{loose("O/C"), false}, // the same repo
		{finish, false},
		{finish, false},
	} {
		b := NewWithStore(a.Store, a.Cfg, a.Clock)
		c.write(b)
		ps, err := lintErrorsOf(b)
		if err != nil || (len(problemsWithCode(ps, "epic-no-active")) == 1) != c.told {
			t.Errorf("write %d: new errors = %+v (%v), want one: %v", i, ps, err, c.told)
		}
	}
}
