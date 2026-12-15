package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The relocation a lane change performs on a priority tie reaches the operator
// as a stderr note, in human and --json mode alike, and the write's after row
// carries the new priority.
func TestMoveNotesRelocatedPriority(t *testing.T) {
	initStore(t)
	addTask(t, "A", "--lane", "backlog")
	mover := addTask(t, "C", "--lane", "ready", "-p", "100")
	_, stderr, code := runSplit(t, "move", mover, "backlog")
	if code != 0 {
		t.Fatalf("move exit = %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "note: priority 100 was already taken in lane \"backlog\"") {
		t.Fatalf("stderr = %q, want the relocation note", stderr)
	}
	stdout, stderr, code := runSplit(t, "--json", "add", "Y", "--lane", "backlog", "-p", "100")
	if code != 0 {
		t.Fatalf("add exit = %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "note: priority 100 in lane \"backlog\" is now shared with") {
		t.Fatalf("stderr = %q, want the shared-priority note", stderr)
	}
	if strings.Contains(stdout, "note:") {
		t.Fatalf("stdout must stay pure JSON: %q", stdout)
	}
}

// A close lands on a tie as often as not (every finished task ends in one
// lane), and nobody orders the done lane: the task still moves to the tail,
// and no note asks the session to position it. Four sessions closing 36 tasks
// printed the note 32 times.
func TestCloseOnAPriorityTiePrintsNoNote(t *testing.T) {
	initStore(t)
	first := addTask(t, "A", "--lane", "ready", "-p", "100")
	if _, stderr, code := runSplit(t, "done", first); code != 0 || strings.Contains(stderr, "note:") {
		t.Fatalf("done %s: exit %d, stderr %q", first, code, stderr)
	}
	for _, cmd := range [][]string{{"done"}, {"move", "", "done"}, {"set", "", "--lane", "done"}} {
		id := addTask(t, "B", "--lane", "ready", "-p", "100")
		args := []string{"--json", cmd[0], id}
		if len(cmd) > 1 {
			args = append(args, cmd[2:]...)
		}
		stdout, stderr, code := runSplit(t, args...)
		if code != 0 {
			t.Fatalf("%v exit %d: %s", args, code, stderr)
		}
		if strings.Contains(stderr, "already taken") {
			t.Errorf("%v on a priority tie in the done lane prints a note:\n%s", args, stderr)
		}
		var res struct {
			After struct {
				Lane     string `json:"lane"`
				Priority int    `json:"priority"`
			} `json:"after"`
		}
		raw := stdout
		if strings.HasPrefix(strings.TrimSpace(raw), "[") { // `set` answers with an array at every arity
			raw = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(raw), "["), "]")
		}
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, stdout)
		}
		if res.After.Lane != "done" || res.After.Priority == 100 {
			t.Errorf("%v: after = %+v, want the done lane's tail, off the tied 100", args, res.After)
		}
	}
}

// A `set --lane` that also positions the task (--before, --after, -p) never
// took the tail: the tail note described a position the write did not leave,
// and recommended the flag that was just passed. A lane move that carries no
// position, landing on a tie, still says where it went.
func TestSetLaneWithAPositionPrintsNoTailNote(t *testing.T) {
	const tail = "placed at the lane's tail"
	initStore(t)
	a := addTask(t, "A", "--lane", "ready") // 100
	addTask(t, "B", "--lane", "ready")      // 110
	for _, c := range []struct {
		flags []string
		want  int
	}{
		{[]string{"--before", a}, 90},
		{[]string{"--after", a}, 105},
		{[]string{"-p", "555"}, 555},
	} {
		mover := addTask(t, "C", "-p", "100") // inbox, on A's priority
		stdout, stderr, code := runSplit(t, append([]string{"--json", "set", mover, "--lane", "ready"}, c.flags...)...)
		if code != 0 {
			t.Fatalf("set --lane ready %v exit %d: %s", c.flags, code, stderr)
		}
		if strings.Contains(stderr, tail) {
			t.Errorf("set --lane ready %v says the task went to the tail:\n%s", c.flags, stderr)
		}
		if !strings.Contains(stdout, fmt.Sprintf("\"priority\": %d", c.want)) {
			t.Errorf("set --lane ready %v: want priority %d in the after row:\n%s", c.flags, c.want, stdout)
		}
	}
	// An explicit priority that lands on a tie keeps its own note.
	mover := addTask(t, "D", "-p", "100")
	if _, stderr := mustSplit(t, "set", mover, "--lane", "ready", "-p", "100"); strings.Contains(stderr, tail) || !strings.Contains(stderr, "is now shared with") {
		t.Errorf("set --lane ready -p 100: want the shared-priority note alone:\n%s", stderr)
	}
	// No position: the tie is relocated, and said — by `set` and by `move`.
	for _, verb := range [][]string{{"set", "--lane", "ready"}, {"move", "ready"}} {
		mover := addTask(t, "E", "-p", "100")
		args := append([]string{verb[0], mover}, verb[1:]...)
		if _, stderr := mustSplit(t, args...); !strings.Contains(stderr, tail) {
			t.Errorf("%q landed on a tie with no position, and printed no tail note:\n%s", args, stderr)
		}
	}
}
