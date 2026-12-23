package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// A board `init` just made, and one whose config has no such key, let two
// active epics use a repo. The second enters without a word about lint, the
// third is exit 2, and `config set`, as the refusal prints it, lets it in.
func TestEpicLimitOfANewBoardAndOfOneWithoutTheKey(t *testing.T) {
	for name, config := range map[string]string{"init": "", "no key": "[lanes]\ndefault = \"inbox\"\n"} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			if config != "" {
				writeBoardConfig(t, config)
			}
			var board struct {
				Limit *int `json:"epic_max_active_per_repo"`
			}
			if err := json.Unmarshal([]byte(mustRun(t, "--json", "board")), &board); err != nil || board.Limit == nil || *board.Limit != 2 {
				t.Fatalf("board --json epic_max_active_per_repo = %v (%v), want 2", board.Limit, err)
			}
			for _, title := range []string{"one", "two"} {
				id := addEpicIn(t, title, "me/r1")
				if _, stderr, code := runSplit(t, "epic", "move", id, "active"); code != 0 || strings.Contains(stderr, "epic-multi-active") {
					t.Fatalf("epic %s: exit %d, stderr %q; want it in, and no lint error", title, code, stderr)
				}
			}
			third := addEpicIn(t, "three", "me/r1")
			fe, _ := runErr(t, "epic", "move", third, "active")
			const raise = "furrow config set epic.max_active_per_repo 3"
			if fe == nil || fe.Kind != "epic-active-clash" || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "`"+raise+"`") {
				t.Fatalf("a third epic = %+v, want exit 2 saying `%s`", fe, raise)
			}
			mustRun(t, strings.Fields(raise)[1:]...)
			mustRun(t, "epic", "move", third, "active")
		})
	}
}

// A write to a task goes past the limit with exit 0, and lint then warns with
// exit 0: the state stops no push.
func TestATaskWritePastTheEpicLimitIsWrittenAndWarned(t *testing.T) {
	initExclusiveStore(t)
	one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r2")
	mustRun(t, "epic", "move", one, "active")
	mustRun(t, "epic", "move", two, "active")
	task := addTask(t, "more", "-e", two, "-r", "me/r1", "--lane", "ready")
	if _, err := os.Stat(filepath.Join(os.Getenv(app.EnvDir), "tasks", task+".json")); err != nil {
		t.Fatal(err)
	}
	ps, code := lintProblems(t)
	n := 0
	for _, p := range ps {
		if p.Code == "epic-multi-active" {
			n++
			if p.Severity != "warn" || p.ID != "me/r1" {
				t.Errorf("finding = %+v, want a warn about me/r1", p)
			}
		}
	}
	if n != 1 || code != 0 {
		t.Errorf("lint: %d epic-multi-active, exit %d; want 1 and exit 0", n, code)
	}
	mustRun(t, "config", "set", "epic.max_active_per_repo", "0")
	if ps, _ := lintProblems(t); len(ps) != 0 {
		t.Errorf("with no limit, lint = %+v", ps)
	}
	if got := mustRun(t, "board"); !strings.Contains(got, "epic limit:    (none)\n") {
		t.Errorf("board should say there is no limit:\n%s", got)
	}
}

// The human lines name every epic that fills a repo.
func TestAHeldSlotNamesEveryEpicThatFillsIt(t *testing.T) {
	initStore(t)
	one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r1")
	mustRun(t, "epic", "move", one, "active")
	mustRun(t, "epic", "move", two, "active")
	parked, plan := addEpicIn(t, "parked", "me/r1"), addEpicIn(t, "plan", "me/r1")
	mustRun(t, "epic", "set", parked, "--successor", plan)
	if one > two {
		one, two = two, one
	}
	got := mustRun(t, "epic", "done", parked)
	if want := "its slot is held (me/r1 by " + one + " + " + two + ")"; !strings.Contains(got, want) {
		t.Errorf("done does not say %q:\n%s", want, got)
	}
}
