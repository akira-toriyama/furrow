package cli

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An archived task keeps its lane, so renaming [lanes].done leaves every one of
// them under the old name. lint says so, whatever became of that name, and the
// commands it prints, run as they stand, leave no error and every task closed
// when it was.
func TestLintNamesARenamedDoneLaneInTheArchive(t *testing.T) {
	const with, without = "ready,done,NEW,icebox", "ready,NEW,icebox"
	for _, c := range []struct {
		name, order, terminal, done string
		tasks                       int
	}{
		{"the old name is gone", without, "NEW,icebox", "finished", 3},
		{"the old name is still in the order", with, "done,NEW,icebox", "finished", 3},
		{"the old name is an open lane now", with, "NEW,icebox", "finished", 3},
		{"the new name is two words", without, "NEW,icebox", "all done", 3},
		{"one task", without, "NEW,icebox", "finished", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			var ids []string
			for i := range c.tasks {
				id := addTask(t, "finished work", "-r", "me/r1", "--lane", "ready")
				if i > 0 { // unarchive takes neither without the other
					mustRun(t, "set", id, "--add-dep", ids[i-1])
				}
				mustRun(t, "done", id)
				ids = append(ids, id)
			}
			mustRun(t, append([]string{"archive", "--yes"}, ids...)...)
			closed := closedTimes(t, "--archived")

			lanes := func(s string) string { return strings.ReplaceAll(s, "NEW", c.done) }
			mustRun(t, "config", "set", "lanes.order", "inbox,backlog,in-progress,waiting,bin,done,"+lanes(without))
			mustRun(t, "config", "set", "lanes.done", c.done)
			mustRun(t, "config", "set", "lanes.terminal", "waiting,bin,"+lanes(c.terminal))
			mustRun(t, "config", "set", "lanes.order", "inbox,backlog,in-progress,waiting,bin,"+lanes(c.order))

			ps, code := lintProblems(t, "--severity", "error")
			wantID := "board"
			if c.tasks == 1 {
				wantID = ids[0]
			}
			if code != 1 || len(ps) != 1 || ps[0].Code != "archived-not-done" || ps[0].ID != wantID {
				t.Fatalf("lint = %+v, exit %d; want one archived-not-done on %s", ps, code, wantID)
			}
			msg := ps[0].Msg
			if !strings.Contains(msg, "[lanes].done was renamed") || strings.Contains(msg, "crossed") {
				t.Errorf("the finding names another cause: %s", msg)
			}
			if n := runPrintedCommands(t, msg); n != 3 {
				t.Errorf("the finding prints %d commands, want unarchive, done and archive: %s", n, msg)
			}
			if ps, code := lintProblems(t, "--severity", "error"); code != 0 {
				t.Errorf("lint after the commands = %+v, exit %d", ps, code)
			}
			got := closedTimes(t, "--all", "--all-repos")
			if c.tasks == 1 { // by id, archive asks no age
				got = closedTimes(t, "--archived")
			}
			for _, id := range ids {
				if got[id] != closed[id] || closed[id] == "" {
					t.Errorf("%s closed %q, want %q", id, got[id], closed[id])
				}
			}
		})
	}
}

// A reopen that crossed the archive in a sync leaves an open task there, which
// is no part of the rename: `furrow done` over both would close it.
func TestLintTellsACrossedReopenFromARenamedDoneLane(t *testing.T) {
	initStore(t)
	var ids []string
	for range 3 {
		ids = append(ids, addTask(t, "work", "-r", "me/r1", "--lane", "done"))
	}
	mustRun(t, append([]string{"archive", "--yes"}, ids...)...)
	editShard(t, "archive/tasks/"+ids[0]+".json", func(m map[string]any) { m["lane"], m["closed"] = "ready", nil })
	mustRun(t, "config", "set", "lanes.order", "inbox,backlog,ready,in-progress,waiting,done,finished,icebox,bin")
	mustRun(t, "config", "set", "lanes.done", "finished")

	ps, _ := lintProblems(t, "--code", "archived-not-done")
	var crossed, renamed core.Problem
	for _, p := range ps {
		if p.ID == ids[0] {
			crossed = p
		} else {
			renamed = p
		}
	}
	if len(ps) != 2 || !strings.Contains(crossed.Msg, "an archive and a reopen crossed") || !strings.Contains(renamed.Msg, "2 finished task(s)") {
		t.Fatalf("lint = %+v; want the open task on its own and the 2 finished ones together", ps)
	}
	runPrintedCommands(t, renamed.Msg)
	if ps, _ := lintProblems(t, "--severity", "error"); len(ps) != 1 || ps[0].ID != ids[0] {
		t.Errorf("lint after the commands = %+v; want the open task alone", ps)
	}
}

// closedTimes is when each task `furrow ls <args>` lists was closed.
func closedTimes(t *testing.T, args ...string) map[string]string {
	t.Helper()
	var rows []struct {
		ID     string `json:"id"`
		Closed string `json:"closed"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, append([]string{"ls", "--json"}, args...)...)), &rows); err != nil {
		t.Fatal(err)
	}
	at := map[string]string{}
	for _, r := range rows {
		at[r.ID] = r.Closed
	}
	return at
}

// runPrintedCommands runs every furrow command a message prints, in order, and
// returns how many. It takes one substitution, `$(furrow … --ndjson | jq -r .id)`.
func runPrintedCommands(t *testing.T, msg string) int {
	t.Helper()
	ids := regexp.MustCompile(`\$\((furrow .*) \| jq -r \.id\)`)
	lines := regexp.MustCompile("`(furrow [^`]+)`").FindAllStringSubmatch(msg, -1)
	for _, m := range lines {
		line := ids.ReplaceAllStringFunc(m[1], func(sub string) string {
			var got []string
			for row := range strings.Lines(mustRun(t, shellWords(ids.FindStringSubmatch(sub)[1])[1:]...)) {
				var r struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal([]byte(row), &r); err != nil {
					t.Fatalf("`%s` printed %q: %v", sub, row, err)
				}
				got = append(got, r.ID)
			}
			return strings.Join(got, " ")
		})
		mustRun(t, shellWords(line)[1:]...)
	}
	return len(lines)
}
