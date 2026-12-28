package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// epicProgressIn finds the epic id in any --json output and returns its
// progress. ok is false when the output holds no such epic object.
func epicProgressIn(t *testing.T, out, id string) (finished, total float64, ok bool) {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if p, has := x["progress"].(map[string]any); has && x["id"] == id {
				finished, _ = p["finished"].(float64)
				total, _ = p["total"].(float64)
				ok = len(p) == 2
				return
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(doc)
	return finished, total, ok
}

// Every read that prints an epic's progress leaves the dropped members out of
// it, so none of them says 1/2 about an epic revisit calls all done.
func TestEveryProgressLeavesOutTheDroppedMembers(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "lanes.order", "inbox,backlog,ready,in-progress,waiting,done,icebox,bin")
	mustRun(t, "config", "set", "lanes.terminal", "done,icebox,waiting,bin")
	e := addEpic(t, "otter plan")
	mustRun(t, "done", addTask(t, "finished", "-e", e, "-r", "me/r1", "--lane", "ready"))
	addTask(t, "dropped", "-e", e, "-r", "me/r1", "--lane", "bin")
	mustRun(t, "epic", "move", e, "active")

	for _, args := range [][]string{
		{"epic", "ls"}, {"epic", "show", e}, {"epic", "show", e, "--no-body"}, {"show", e},
		{"ls", "--tree", "--all"}, {"brief", "-r", "me/r1"},
	} {
		out := mustRun(t, append([]string{"--json"}, args...)...)
		if finished, total, ok := epicProgressIn(t, out, e); !ok || finished != 1 || total != 1 {
			t.Errorf("%v --json: progress = %v/%v (found: %v), want {finished: 1, total: 1} and no other key:\n%s", args, finished, total, ok, out)
		}
		if out := mustRun(t, args...); !strings.Contains(out, "1/1") || strings.Contains(out, "1/2") {
			t.Errorf("%v: want 1/1:\n%s", args, out)
		}
	}
	if out := mustRun(t, "revisit", "--epics"); !strings.Contains(out, "epic-all-done: its one member is done (1 more dropped)") {
		t.Errorf("revisit --epics: want epic-all-done:\n%s", out)
	}
	// Out of the count is not out of sight: the member is still listed.
	if out := mustRun(t, "epic", "show", e, "--no-body"); !strings.Contains(out, "dropped") {
		t.Errorf("epic show must still list the dropped member:\n%s", out)
	}
}

// `config set` refuses what a read would only warn about: a lane whose tasks
// are finished or still to do cannot be a dropped one.
func TestConfigSetRefusesADroppedLaneThatIsNotParked(t *testing.T) {
	initStore(t)
	for lane, why := range map[string]string{"done": "is the done lane", "ready": "is not a terminal lane", "nolane": "is not in lanes.order"} {
		fe, _ := runErr(t, "config", "set", "epic.dropped_task_lanes", lane)
		if exitOf(fe) != 2 || !strings.Contains(fe.Msg, why) {
			t.Errorf("config set epic.dropped_task_lanes %s: %+v, want exit 2 saying %q", lane, fe, why)
		}
	}
	mustRun(t, "config", "set", "epic.dropped_task_lanes", "icebox")
}
