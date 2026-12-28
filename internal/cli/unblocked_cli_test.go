package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// unblockedOf is each envelope's `unblocked`, "" where the key is absent.
func unblockedOf(t *testing.T, out string) []string {
	t.Helper()
	var envs []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("not an array of envelopes: %v\n%s", err, out)
	}
	got := make([]string, len(envs))
	for i, e := range envs {
		raw, ok := e["unblocked"]
		if !ok {
			continue
		}
		var rows []struct{ ID, Title, Lane string }
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			t.Fatalf("unblocked is there with no row: %s (%v)", raw, err)
		}
		for _, r := range rows {
			got[i] += r.ID + "/" + r.Title + "/" + r.Lane + ";"
		}
	}
	return got
}

// `show` said "unblocks on this close" before the close, and the close said
// nothing, though the task it unblocked waits in a lane that no `next` reads
// (t-7ahy).
func TestACloseNamesTheTasksItUnblocked(t *testing.T) {
	initStore(t)
	a, b := addTask(t, "a", "--lane", "ready"), addTask(t, "b", "--lane", "ready")
	one := addTask(t, "waits on a", "--lane", "backlog", "--dep", a)
	two := addTask(t, "waits on both", "--lane", "backlog", "--dep", a+","+b)
	addTask(t, "parked", "--lane", "icebox", "--dep", a)
	reopen := func() { mustRun(t, "move", a, b, "ready") }

	// Every spelling of a close, and only what it freed: not the task that
	// waits on b too, not the parked one.
	want := "unblocked: 1 — `furrow move " + one + " ready`\n  " + one + "  [backlog]  waits on a\n"
	for _, args := range [][]string{{"done", a}, {"move", a, "done"}, {"set", a, "--lane", "done"}, {"done", "-q", "id:" + a, "--yes"}} {
		if out := mustRun(t, args...); !strings.HasSuffix(out, "  a\n"+want) {
			t.Errorf("%v: want the output to end\n%s\ngot\n%s", args, want, out)
		}
		// Closed already: this write unblocked nothing.
		if out := mustRun(t, "done", a); out != "unchanged "+a+"  a\n" {
			t.Errorf("a second close = %q", out)
		}
		reopen()
	}

	// Two closed in one write: a task that waited on both is one row, and is
	// under both envelopes.
	both := "unblocked: 2 — `furrow move " + one + " " + two + " ready`\n"
	if out := mustRun(t, "done", a, b); !strings.Contains(out, both) && !strings.Contains(out, "unblocked: 2 — `furrow move "+two+" "+one+" ready`\n") || strings.Count(out, "waits on both") != 1 {
		t.Errorf("done a b: want two rows under one command, got\n%s", out)
	}
	reopen()
	got := unblockedOf(t, mustRun(t, "--json", "done", a, b))
	onA, onB := one+"/waits on a/backlog;", two+"/waits on both/backlog;"
	if len(got) != 2 || got[0] != onA+onB && got[0] != onB+onA || got[1] != onB {
		t.Errorf("done a b --json: unblocked = %q", got)
	}
	reopen()

	// The key is there only when it happened: not on a close that frees none,
	// nor on a write that is no close.
	for _, args := range [][]string{{"done", b}, {"set", b, "--rm-dep", a}, {"move", b, "icebox"}} {
		if got := unblockedOf(t, mustRun(t, append([]string{"--json"}, args...)...)); got[0] != "" {
			t.Errorf("%v: unblocked = %q, want no key", args, got)
		}
	}
	reopen()

	// A task that waits where `next` reads already needs no move: it is named
	// without a command. The board has to allow that state.
	mustRun(t, "config", "set", "lint.severity.ready-blocked", "warn")
	mustRun(t, "move", one, "ready")
	if out := mustRun(t, "done", a); !strings.HasSuffix(out, "unblocked: 1\n  "+one+"  [ready]  waits on a\n") {
		t.Errorf("a freed task that is queued already: got\n%s", out)
	}
}

// Two sessions that started one task both read "moved": the line of a write
// that changed nothing has to say so, as `edit`'s does (t-x193).
func TestALaneOrFieldWriteThatChangedNothingSaysUnchanged(t *testing.T) {
	initStore(t)
	id := addTask(t, "x", "--lane", "ready", "--value", "3")
	other := addTask(t, "y", "--lane", "ready")
	for _, c := range []struct{ args, want string }{
		{"move " + id + " in-progress", "moved " + id + "  x\n"},
		{"move " + id + " in-progress", "unchanged " + id + "  x\n"},
		{"move " + id + " " + other + " in-progress", "unchanged " + id + "  x\nmoved " + other + "  y\n"},
		{"set " + id + " --lane in-progress --value 3", "unchanged " + id + "  x\n"},
		{"set " + id + " --value 4", "set " + id + "  x\n"},
		// The body is part of the task: a note is a change with no field, and no move.
		{"move " + id + " in-progress --note again", "noted " + id + "  x\n"},
		{"done " + id, "done " + id + "  x\n"},
		{"done " + id, "unchanged " + id + "  x\n"},
		{"done " + id + " --note why", "noted " + id + "  x\n"},
	} {
		if out := mustRun(t, strings.Fields(c.args)...); out != c.want {
			t.Errorf("%s = %q, want %q", c.args, out, c.want)
		}
	}
	// A rename that moves only the body's heading changed the task.
	mustRun(t, "edit", id, "--body", "# old heading")
	if out := mustRun(t, "set", id, "--title", "x"); out != "set "+id+"  x\n" {
		t.Errorf("a set that moved the heading = %q", out)
	}
}
