package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// renameInConfig puts the lane name `to` in place of `from` on every line of the
// board's config.toml that starts with one of keys.
func renameInConfig(t *testing.T, from, to string, keys ...string) {
	t.Helper()
	path := filepath.Join(os.Getenv(app.EnvDir), "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines, n := strings.Split(string(raw), "\n"), 0
	for i, l := range lines {
		key, _, _ := strings.Cut(l, " = ")
		if slices.Contains(keys, key) && strings.Contains(l, `"`+from+`"`) {
			lines[i] = strings.ReplaceAll(l, `"`+from+`"`, `"`+to+`"`)
			n++
		}
	}
	if n < len(keys) {
		t.Fatalf("%q is in %d of the keys %v", from, n, keys)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The board `furrow init` makes works with nothing edited, and still does with a
// task lane or an epic lane renamed in every key that has it: an epic opens, a
// plain add files under it, next hands the task out until it is done, and lint
// has nothing to say. All of it with a default_repo and without one.
func TestANewBoardWorksAsItIsAndWithALaneRenamed(t *testing.T) {
	for _, c := range []struct {
		name, working, active string
		rename                func(t *testing.T)
	}{
		{"as init writes it", "in-progress", "active", func(*testing.T) {}},
		{"in-progress is started", "started", "active", func(t *testing.T) {
			renameInConfig(t, "in-progress", "started", "order", "lanes", "ignore_lanes")
		}},
		{"the epic lane active is doing", "in-progress", "doing", func(t *testing.T) {
			renameInConfig(t, "active", "doing", "order", "active")
		}},
	} {
		for _, repo := range []string{"", "me/r1"} {
			t.Run(c.name+", default_repo "+repo, func(t *testing.T) {
				initStore(t)
				c.rename(t)
				if repo != "" {
					mustRun(t, "config", "set", "default_repo", repo)
				}
				clean := func(when string) {
					t.Helper()
					if ps, code := lintProblems(t); len(ps) != 0 || code != 0 {
						t.Errorf("lint %s = %+v, exit %d; want nothing", when, ps, code)
					}
				}
				handedOut := func(id string) bool {
					t.Helper()
					return strings.Contains(mustRun(t, "next"), id)
				}
				clean("of the new board")
				epic := addEpic(t, "first epic")
				mustRun(t, "epic", "move", epic, c.active)
				task := addTask(t, "first task", "--lane", "ready")
				if !handedOut(task) {
					t.Errorf("next leaves out the task a plain add filed:\n%s", mustRun(t, "next"))
				}
				if out := mustRun(t, "epic", "show", epic); !strings.Contains(out, task) {
					t.Errorf("the plain add did not file under the active epic:\n%s", out)
				}
				mustRun(t, "move", task, c.working)
				if !handedOut(task) {
					t.Errorf("next leaves out the task in %s:\n%s", c.working, mustRun(t, "next"))
				}
				clean("with work in progress")
				mustRun(t, "done", task)
				mustRun(t, "epic", "done", epic)
				if handedOut(task) {
					t.Error("next hands out a done task")
				}
				clean("after the close")
			})
		}
	}
}

// One key forgotten in a rename: lint names it. The keys of every other lane are
// TestTemplateRenamedLaneNamesTheForgottenKey's.
func TestLintNamesTheKeyARenameForgot(t *testing.T) {
	for _, c := range []struct {
		key, from, to string
		renamed       []string
	}{
		{"lanes.order", "in-progress", "started", []string{"lanes", "ignore_lanes"}},
		{"next.lanes", "in-progress", "started", []string{"order", "ignore_lanes"}},
		{"start.ignore_lanes", "in-progress", "started", []string{"order", "lanes"}},
		{"epic.lanes.active", "active", "doing", []string{"order"}},
	} {
		t.Run(c.key, func(t *testing.T) {
			initStore(t)
			renameInConfig(t, c.from, c.to, c.renamed...)
			ps, _ := lintProblems(t)
			clamps := withCode(ps, "config-clamp")
			if len(clamps) == 0 || len(clamps) != len(ps) {
				t.Fatalf("lint = %+v, want config-clamp alone", ps)
			}
			for _, p := range clamps {
				if !strings.Contains(p.Msg, c.key) {
					t.Errorf("%q does not name %s", p.Msg, c.key)
				}
			}
		})
	}
}

// The steps config.toml gives for renaming a task lane, taken with `config set`
// alone: no step is refused, no finished task loses the time it was closed, and
// the old name is gone. (The steps for an epic lane are
// TestRenamingAnEpicLaneKeepsItsEpicsAsTheyWere's.)
func TestRenamingATaskLaneByTheStepsInConfigToml(t *testing.T) {
	// The keys step 2 names. One the comment left out would keep the old name,
	// and step 4 would be refused.
	others := []string{"lanes.default", "lanes.done", "next.lanes", "start.ignore_lanes", "due.ignore_lanes",
		"revisit.watch_lanes", "epic.ignore_task_lanes", "epic.dropped_task_lanes"}
	for _, old := range []string{"inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox", "bin"} {
		t.Run(old, func(t *testing.T) {
			initStore(t)
			mustRun(t, "config", "set", "default_repo", "me/r1")
			moved := []string{addTask(t, "here", "--lane", old), addTask(t, "elsewhere", "-r", "me/r2", "--lane", old)}
			closedAt := func(id string) string {
				t.Helper()
				var row struct {
					Lane   string  `json:"lane"`
					Closed *string `json:"closed"`
				}
				if err := json.Unmarshal([]byte(mustRun(t, "show", id, "--json", "--no-body")), &row); err != nil {
					t.Fatal(err)
				}
				if row.Closed == nil {
					return row.Lane + ", open"
				}
				return row.Lane + ", closed " + *row.Closed
			}
			if old == "done" {
				// An archived task keeps its lane, so the steps bring it back first.
				mustRun(t, "archive", moved[0], "--yes")
				var archived []struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal([]byte(mustRun(t, "ls", "--archived", "--all-repos", "--json")), &archived); err != nil || len(archived) != 1 {
					t.Fatalf("ls --archived = %+v (%v), want the one task", archived, err)
				}
				mustRun(t, "unarchive", archived[0].ID)
			}
			var want []string
			for _, id := range moved {
				want = append(want, strings.Replace(closedAt(id), old, "renamed", 1))
			}
			value := func(key string) []string {
				t.Helper()
				raw, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "config.toml"))
				if err != nil {
					t.Fatal(err)
				}
				var doc map[string]any
				if err := toml.Unmarshal(raw, &doc); err != nil {
					t.Fatal(err)
				}
				table, name, _ := strings.Cut(key, ".")
				switch v := doc[table].(map[string]any)[name].(type) {
				case string:
					return []string{v}
				case []any:
					var lanes []string
					for _, l := range v {
						lanes = append(lanes, l.(string))
					}
					return lanes
				}
				t.Fatalf("config.toml has no %s", key)
				return nil
			}
			set := func(key string, edit func(lane string) []string) {
				t.Helper()
				var lanes []string
				for _, l := range value(key) {
					if l == old {
						lanes = append(lanes, edit(l)...)
					} else {
						lanes = append(lanes, l)
					}
				}
				mustRun(t, "config", "set", key, strings.Join(lanes, ","))
			}
			for _, key := range []string{"lanes.order", "lanes.terminal"} {
				set(key, func(l string) []string { return []string{l, "renamed"} })
			}
			for _, key := range others {
				set(key, func(string) []string { return []string{"renamed"} })
			}
			mustRun(t, "move", "-q", "lane:"+old, "renamed", "--all-repos", "--yes")
			for _, key := range []string{"lanes.terminal", "lanes.order"} {
				set(key, func(string) []string { return nil })
			}
			if ps, code := lintProblems(t); len(withCode(ps, "config-clamp")) != 0 || len(withCode(ps, "unknown-lane")) != 0 || code != 0 {
				t.Errorf("lint after the rename = %+v, exit %d", ps, code)
			}
			for i, id := range moved {
				if got := closedAt(id); got != want[i] {
					t.Errorf("%s = %q, want %q", id, got, want[i])
				}
			}
			if old == "done" {
				mustRun(t, "archive", moved[0], "--yes")
				if ps, _ := lintProblems(t); len(withCode(ps, "archived-not-done")) != 0 {
					t.Errorf("lint with a task archived again = %+v", ps)
				}
			}
		})
	}
}
