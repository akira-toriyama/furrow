package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// laneBoard is a board and what its lanes are called: the recommended names,
// and a board that changed every one. What the reads say about an epic's lane
// is tested on both, because a message that spells a recommended name passes
// the first and fails the second.
type laneBoard struct {
	name, config                        string
	active, def, noRole, standing, done string
}

func laneBoards() []laneBoard {
	return []laneBoard{
		{"recommended", recommendedEpicLaneTable, "active", "someday", "shortlist", "standing", "achieved"},
		{"renamed", renamedEpicLanes, "doing", "later", "next", "always", "finished"},
	}
}

const recommendedEpicLaneTable = `[epic.lanes]
order = ["active", "shortlist", "someday", "standing", "achieved", "dropped"]
default = "someday"
active = "active"
standing = "standing"
done = "achieved"
closed = ["achieved", "dropped"]
`

// with is the board's config after one edit.
func (b laneBoard) with(t *testing.T, old, new string) string {
	t.Helper()
	if strings.Count(b.config, old) != 1 {
		t.Fatalf("%s: %q is not in the config once", b.name, old)
	}
	return strings.Replace(b.config, old, new, 1)
}

func withCode(ps []core.Problem, code string) []core.Problem {
	return core.FilterProblems(ps, core.ProblemFilter{Codes: []string{code}})
}

// typeCommand runs the one `furrow <verb> …` command a message prints, word for
// word, with <lane> filled in.
func typeCommand(t *testing.T, msg, verb, lane string) {
	t.Helper()
	cmds := regexp.MustCompile("`furrow ("+verb+" [^`]*)`").FindAllStringSubmatch(msg, -1)
	if len(cmds) != 1 {
		t.Fatalf("the message prints %d `furrow %s` commands, want 1:\n%s", len(cmds), verb, msg)
	}
	mustRun(t, strings.Fields(strings.ReplaceAll(cmds[0][1], "<lane>", lane))...)
}

// stampClosed hand-edits an epic's shard to carry a closed timestamp, and
// leaves its lane: no command writes the two apart.
func stampClosed(t *testing.T, epic, at string) {
	t.Helper()
	path := filepath.Join(os.Getenv(app.EnvDir), "epics", epic+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stamped := bytes.Replace(raw, []byte(`"closed": null`), []byte(`"closed": "`+at+`"`), 1)
	if bytes.Equal(raw, stamped) {
		t.Fatalf("no null closed in %s", raw)
	}
	if err := os.WriteFile(path, stamped, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A lane that leaves the config strands its epics: one warning for all of
// them, exit 0, and the move it prints clears it.
func TestLintNamesTheEpicsOfALaneTheConfigDropped(t *testing.T) {
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			one, two := addEpic(t, "one"), addEpic(t, "two")
			for _, id := range []string{one, two} {
				addTask(t, "its work", "-e", id, "--draft") // an empty epic is a finding of its own
			}
			mustRun(t, "epic", "move", one, two, b.noRole)
			if ps, _ := lintProblems(t); len(ps) != 0 {
				t.Fatalf("lint before = %+v, want none", ps)
			}

			writeBoardConfig(t, b.with(t, `"`+b.noRole+`", `, ""))
			ps, code := lintProblems(t)
			if code != 0 || len(ps) != 1 || ps[0].Code != "epic-unknown-lane" || ps[0].Severity != core.SevWarn {
				t.Fatalf("lint = %+v, exit %d; want one epic-unknown-lane warning, exit 0", ps, code)
			}
			for _, s := range []string{one, two, `"` + b.noRole + `"`, b.def} {
				if !strings.Contains(ps[0].Msg, s) {
					t.Errorf("the finding does not say %s:\n%s", s, ps[0].Msg)
				}
			}
			typeCommand(t, ps[0].Msg, "epic move", b.def)
			if ps, _ := lintProblems(t); len(ps) != 0 {
				t.Errorf("lint after the move it printed = %+v, want none", ps)
			}
		})
	}
}

// An epic whose shard has a closed timestamp in an open lane: what a merge
// leaves when the other clone closed the epic with a furrow from before layout
// v14. The `epic done` lint prints clears it, and `closed` keeps the time.
func TestLintNamesAnEpicWhoseCloseTheMergeLost(t *testing.T) {
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			epic := addEpic(t, "closed elsewhere")
			unstamped := addEpic(t, "in a lane closed later")
			mustRun(t, "epic", "move", unstamped, b.noRole)
			writeBoardConfig(t, b.with(t, `closed = [`, `closed = ["`+b.noRole+`", `))
			if got := readEpicState(t, unstamped); got.Lane != b.noRole || got.Closed != nil {
				t.Fatalf("fixture: %+v, want a closed lane and no timestamp", got)
			}

			const closed = "2026-12-01T00:00:00Z"
			stampClosed(t, epic, closed)

			ps, code := lintProblems(t)
			if code != 0 || len(ps) != 1 || ps[0].Code != "epic-open-closed" || ps[0].Severity != core.SevWarn || ps[0].ID != epic {
				t.Fatalf("lint = %+v, exit %d; want one epic-open-closed warning on %s, exit 0", ps, code, epic)
			}
			typeCommand(t, ps[0].Msg, "epic done", "")
			if ps, _ := lintProblems(t); len(ps) != 0 {
				t.Errorf("lint after the close it printed = %+v, want none", ps)
			}
			if got := readEpicState(t, epic); got.Closed == nil || *got.Closed != closed {
				t.Errorf("closed = %v, want it kept at %s", got.Closed, closed)
			}
		})
	}
}

// While [epic.lanes] has a mistake, furrow reads its default lanes, so the
// board's active epic may be in one it does not know. `next`, `brief` and lint
// name the key at fault, and none of them sends the reader to `epic move`,
// which is refused until the table is fixed.
func TestReadsNameTheMistakeInTheEpicLaneTable(t *testing.T) {
	const key = "epic.lanes.active"
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			epic := addEpic(t, "an epic")
			addTask(t, "a task", "--lane", "ready", "-e", epic, "-r", "me/r1")
			stampClosed(t, epic, "2026-12-01T00:00:00Z")
			addEpic(t, "an epic with no task")

			// The board reads fine: the usual advice, and lint's epic-no-active.
			_, stderr, _ := runSplit(t, "next", "-r", "me/r1")
			if !strings.Contains(stderr, "`furrow epic move <id> "+b.active+"`") || strings.Contains(stderr, key) {
				t.Errorf("next on a good table:\n%s", stderr)
			}
			if ps, _ := lintProblems(t); len(withCode(ps, "epic-no-active")) != 1 || len(withCode(ps, "epic-open-closed")) != 1 || len(withCode(ps, "epic-empty")) != 1 {
				t.Fatalf("lint on a good table = %+v, want epic-no-active, epic-open-closed and epic-empty", ps)
			}

			writeBoardConfig(t, b.with(t, `active = "`+b.active+`"`, `active = "nope"`))
			names := func(what, got string) {
				t.Helper()
				if !strings.Contains(got, "[epic.lanes]") || !strings.Contains(got, key) {
					t.Errorf("%s does not name %s:\n%s", what, key, got)
				}
				if strings.Contains(got, "furrow epic move") {
					t.Errorf("%s offers a command that is refused:\n%s", what, got)
				}
			}
			stdout, stderr, _ := runSplit(t, "next", "-r", "me/r1")
			names("next with nothing listed", stderr)
			if !strings.Contains(stderr, "deliberately empty") || !strings.Contains(stderr, "1 actionable") {
				t.Errorf("next must still count what it left out:\n%s%s", stdout, stderr)
			}
			names("brief", mustRun(t, "brief", "-r", "me/r1"))
			_, stderr, _ = runSplit(t, "brief", "--json", "-r", "me/r1")
			names("brief --json", stderr)

			addTask(t, "handed over", "--lane", "ready", "-r", "me/r2", "--assignee-repo", "me/r1")
			stdout, stderr, _ = runSplit(t, "next", "-r", "me/r1")
			names("next with an assigned task", stderr)
			if !strings.Contains(stdout, "handed over") || strings.Contains(stderr, "deliberately empty") {
				t.Errorf("next with an assigned task:\n%s%s", stdout, stderr)
			}

			ps, code := lintProblems(t)
			clamps := withCode(ps, "config-clamp")
			if code != 0 || len(ps) != len(clamps) || len(clamps) == 0 || !strings.Contains(clamps[0].Msg, key) {
				t.Errorf("lint = %+v, exit %d; want the config-clamp for %s alone, exit 0", ps, code, key)
			}
		})
	}
}

// With the same mistake, a board that renamed its lanes reads every epic it ever
// finished as open and all done, and the moves epic-all-done and epic-dep-done
// ask for are refused. Both stay out of `revisit --epics` and of brief's counts,
// and a note says why.
func TestRevisitLeavesOutTheMovesABrokenLaneTableRefuses(t *testing.T) {
	const key = "epic.lanes.active"
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			finished, drained := addEpic(t, "finished"), addEpic(t, "drained")
			for _, e := range []string{finished, drained} {
				mustRun(t, "done", addTask(t, "a member", "-e", e, "-r", "me/r1"))
			}
			mustRun(t, "epic", "done", finished)
			mustRun(t, "epic", "set", addEpicIn(t, "its turn", "me/r1"), "--add-dep", finished)

			stdout, stderr, _ := runSplit(t, "revisit", "--epics", "-r", "me/r1")
			if strings.Count(stdout, "epic-all-done") != 1 || strings.Count(stdout, "epic-dep-done") != 1 || strings.Contains(stderr, key) {
				t.Fatalf("on a good table:\n%s%s\nwant one epic-all-done, one epic-dep-done, no note", stdout, stderr)
			}

			writeBoardConfig(t, b.with(t, `active = "`+b.active+`"`, `active = "nope"`))
			stdout, stderr, _ = runSplit(t, "revisit", "--epics", "-r", "me/r1")
			if strings.Contains(stdout, "epic-") || !strings.Contains(stderr, key) || !strings.Contains(stderr, "epic-all-done and epic-dep-done are left out") {
				t.Errorf("with the mistake:\n%s%s\nwant no signal, and a note naming %s", stdout, stderr, key)
			}
			if got := mustRun(t, "brief", "-r", "me/r1"); strings.Contains(got, "epic-all-done") || strings.Contains(got, "epic-dep-done") {
				t.Errorf("brief counts a signal that asks for a refused move:\n%s", got)
			}
		})
	}
}

// The members of an active epic are all done: revisit offers the close, and on
// a board with a standing lane the move back there, because a permanent epic
// opened for work looks the same. Each command runs as printed.
func TestAllDoneOffersTheStandingLaneToAnActiveEpic(t *testing.T) {
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			allDone := func(title, repo string) string {
				id := addEpic(t, title)
				mustRun(t, "done", addTask(t, "a member", "-e", id, "-r", repo))
				return id
			}
			signal := func(id string) string {
				t.Helper()
				for _, line := range strings.Split(mustRun(t, "revisit", "--epics"), "\n") {
					if strings.Contains(line, id) && strings.Contains(line, "epic-all-done") {
						return line
					}
				}
				return ""
			}
			inbox, parked, planned := allDone("inbox", "me/r1"), allDone("parked", "me/r2"), allDone("planned", "me/r3")
			mustRun(t, "epic", "move", inbox, planned, b.active)
			mustRun(t, "epic", "set", planned, "--successor", parked)

			back := func(id string) string { return "`furrow epic move " + id + " " + b.standing + "`" }
			if got := signal(inbox); !strings.Contains(got, "`furrow epic done "+inbox+"`") || !strings.Contains(got, back(inbox)) {
				t.Errorf("an active epic, a standing lane: %q, want the close and the move back", got)
			}
			// Not being worked, or planned to be followed (the standing lane
			// refuses that one): the close alone.
			for what, id := range map[string]string{"an epic not in the active lane": parked, "an epic with a successor": planned} {
				if got := signal(id); !strings.Contains(got, "`furrow epic done "+id+"`") || strings.Contains(got, "epic move") {
					t.Errorf("%s: %q, want the close alone", what, got)
				}
			}
			typeCommand(t, signal(inbox), "epic move", "")
			if got := signal(inbox); got != "" {
				t.Errorf("back in the standing lane it still says %q", got)
			}

			// The same board without the role.
			mustRun(t, "epic", "move", inbox, b.active)
			noStanding := strings.NewReplacer(`"`+b.standing+`", `, "", `standing = "`+b.standing+`"`, `standing = ""`).Replace(b.config)
			writeBoardConfig(t, noStanding)
			got := signal(inbox)
			if !strings.Contains(got, "`furrow epic done "+inbox+"`") || strings.Contains(got, "epic move") {
				t.Errorf("no standing lane: %q, want the close alone", got)
			}
			typeCommand(t, got, "epic done", "")
			if got := signal(inbox); got != "" {
				t.Errorf("closed, it still says %q", got)
			}
		})
	}
}
