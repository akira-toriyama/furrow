package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// `brief -e` is the session read of one epic: next reads it as `next -e` does,
// active or not, every band of tasks holds its members alone, and the header
// and the epic counts are that epic's. The board's own counts stay the board's.
func TestCLIBriefEpic(t *testing.T) {
	freezeClock(t)
	initStore(t)
	focus, named := addEpic(t, "focus"), addEpic(t, "named trip")
	late := dayOffset(t, -2)
	add := func(title, epic string, more ...string) string {
		return addTask(t, append([]string{title, "-r", "o/r", "-e", epic}, more...)...)
	}
	add("focus ready", focus, "--lane", "ready", "--due", late)
	stuckDep := add("focus blocker", focus, "--lane", "backlog")
	add("focus blocked", focus, "--lane", "ready", "--dep", stuckDep)
	mustRun(t, "epic", "move", focus, "active")
	ready := add("named ready", named, "--lane", "ready", "--due", late)
	dep := add("named blocker", named, "--lane", "backlog")
	blocked := add("named blocked", named, "--lane", "ready", "--dep", dep)
	addTask(t, "a draft", "--lane", "inbox", "--unfiled")

	var b struct {
		Active []struct {
			ID   string `json:"id"`
			Lane string `json:"lane"`
		} `json:"active_epics"`
		Due struct {
			Overdue []struct {
				ID          string  `json:"id"`
				OutsideNext *string `json:"outside_next"`
			} `json:"overdue"`
		} `json:"due_now"`
		Next      []struct{ ID string } `json:"next"`
		NextTotal int                   `json:"next_total"`
		Blocked   []struct{ ID string } `json:"blocked"`
		Revisit   map[string][]string   `json:"revisit"`
		Drafts    int                   `json:"drafts"`
	}
	out := mustRun(t, "--json", "brief", "-e", "named")
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("parse brief: %v\n%s", err, out)
	}
	if len(b.Active) != 1 || b.Active[0].ID != named || b.Active[0].Lane != "someday" {
		t.Errorf("active_epics = %+v, want %s alone, in its own lane", b.Active, named)
	}
	if len(b.Next) != 1 || b.Next[0].ID != ready || b.NextTotal != 1 {
		t.Errorf("next = %+v of %d, want %s alone", b.Next, b.NextTotal, ready)
	}
	if len(b.Due.Overdue) != 1 || b.Due.Overdue[0].ID != ready || b.Due.Overdue[0].OutsideNext != nil {
		t.Errorf("due_now.overdue = %+v, want %s alone, within next's reach", b.Due.Overdue, ready)
	}
	if len(b.Blocked) != 1 || b.Blocked[0].ID != blocked {
		t.Errorf("blocked = %+v, want %s alone", b.Blocked, blocked)
	}
	if b.Drafts != 1 {
		t.Errorf("drafts = %d, want the board's 1", b.Drafts)
	}

	text, note := mustSplit(t, "brief", "-e", named)
	if !strings.Contains(text, "epic: "+named+"  0/3  named trip  [someday]\n") {
		t.Errorf("the header names the epic read, with its lane and no active mark:\n%s", text)
	}
	if !strings.Contains(text, "due (1):\n") || strings.Contains(text, focus) || strings.Contains(text, "none active") {
		t.Errorf("no band is of every epic, and none names another:\n%s", text)
	}
	if note != "" {
		t.Errorf("the scope hid nothing the reader did not leave out: %q", note)
	}
	if text := mustRun(t, "brief", "-e", focus); !strings.Contains(text, "epic: ▶ "+focus+"  0/3  focus\n") {
		t.Errorf("an active epic keeps the active header:\n%s", text)
	}

	// The epic signals are the named epic's: a stuck focus is not counted.
	mustRun(t, "move", ready, "backlog")
	mustRun(t, "set", "-q", "epic:"+focus+" lane:ready", "--lane", "backlog", "--yes")
	if s := mustRun(t, "brief"); !strings.Contains(s, "1 epic-stuck") {
		t.Fatalf("the focus should be stuck:\n%s", s)
	}
	if s := mustRun(t, "brief", "-e", named); strings.Contains(s, "epic-stuck") {
		t.Errorf("brief -e counted another epic's signal:\n%s", s)
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "brief", "-e", focus)), &b); err != nil || !slices.Equal(b.Revisit["epic-stuck"], []string{focus}) {
		t.Errorf("brief -e %s: epic-stuck = %v (%v), want it", focus, b.Revisit["epic-stuck"], err)
	}
	// Like the header, they are of the epic named, whatever repo it belongs to.
	addTask(t, "elsewhere", "-r", "o/other", "--unfiled")
	if s := mustRun(t, "brief", "-e", focus, "-r", "o/other"); !strings.Contains(s, "1 epic-stuck") {
		t.Errorf("brief -e lost the named epic's signal to the repo scope:\n%s", s)
	}
}
