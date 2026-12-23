package cli

import (
	"strings"
	"testing"
)

// t-kvsa: brief's due band is board-wide while its next band obeys the
// active-epic scope, and a drill session read the two as one scope when a
// due-today task appeared above and not below. On a board with epics the
// due header now says so; a board with no epics has no focus to differ from.
func TestCLIBriefDueBandNamesItsScopeOnABoardWithBoxes(t *testing.T) {
	initStore(t)
	freezeClock(t)
	today := dayOffset(t, 0)
	addTask(t, "dated, no epics yet", "--lane", "ready", "-r", "o/r", "--due", today)
	out, code := run(t, "brief")
	if code != 0 || !strings.Contains(out, "due (1):") {
		t.Fatalf("no epics: the plain header (exit %d):\n%s", code, out)
	}

	focus := addEpic(t, "focus", "--repo", "o/r")
	other := addEpic(t, "elsewhere", "--repo", "o/r")
	mustRun(t, "epic", "move", focus, "active")
	outside := addTask(t, "due today, outside the focus", "--lane", "ready", "-e", other, "--due", today)
	out, code = run(t, "brief")
	if code != 0 {
		t.Fatalf("brief exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "due (2, every epic):") {
		t.Errorf("with epics the due header must name its scope:\n%s", out)
	}
	due, next := strings.Index(out, "due ("), strings.Index(out, "next (")
	if !strings.Contains(out[due:next], outside) || strings.Contains(out[next:], outside) {
		t.Errorf("the task outside the focus belongs in the due band and not in next:\n%s", out)
	}
}

// t-b8dg: the header alone did not settle it — a later drill still took a
// due-band pick, found it missing from next, and re-ran `next -n 0` to learn
// why. A due row next cannot hand out now names the epic that keeps it out;
// rows next can hand out (the focus, the unfiled pile while an epic is active)
// stay unmarked, and with nothing active every row is out.
func TestCLIBriefDueRowNamesTheBoxNextLeavesOut(t *testing.T) {
	freezeClock(t)
	initStore(t)
	focus := addEpic(t, "focus", "--repo", "o/r")
	other := addEpic(t, "elsewhere", "--repo", "o/r")
	mustRun(t, "epic", "move", focus, "active")
	late := dayOffset(t, -2)
	inFocus := addTask(t, "in the focus", "--lane", "ready", "-r", "o/r", "-e", focus, "--due", late)
	outside := addTask(t, "in another epic", "--lane", "ready", "-r", "o/r", "-e", other, "--due", late)
	unfiled := addTask(t, "unfiled", "--lane", "ready", "-r", "o/r", "--unfiled", "--due", late)

	row := dueRow(t)
	out := mustRun(t, "brief")
	if r := row(out, outside); !strings.HasSuffix(r, "outside next: epic "+other) {
		t.Errorf("a row in an epic next leaves out must name it:\n%s", r)
	}
	for _, id := range []string{inFocus, unfiled} {
		if r := row(out, id); strings.Contains(r, "outside next") {
			t.Errorf("a row next can hand out must stay unmarked:\n%s", r)
		}
	}

	mustRun(t, "epic", "move", focus, "someday")
	out = mustRun(t, "brief")
	if r := row(out, inFocus); !strings.HasSuffix(r, "outside next: epic "+focus) {
		t.Errorf("with nothing active, a filed row is outside next:\n%s", r)
	}
	if r := row(out, unfiled); !strings.HasSuffix(r, "outside next: unfiled") {
		t.Errorf("with nothing active, the unfiled pile is outside next too:\n%s", r)
	}
}

// dueRow finds a task's row in brief's due band (overdue or today).
func dueRow(t *testing.T) func(out, id string) string {
	return func(out, id string) string {
		t.Helper()
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, id) && (strings.Contains(l, "(overdue ") || strings.Contains(l, "(today ")) {
				return l
			}
		}
		t.Fatalf("no due row for %s:\n%s", id, out)
		return ""
	}
}

// The due band ignores the board's automatic repo scope too, while next obeys
// it: a row from another repo, or a draft, is out of next whatever its epic —
// so the row names the repo first, and naming its epic (even an active one)
// would send the reader to an epic that does not bring it in. The epic is
// judged by the scope next applies for THIS repo, and an epic's repos are its
// tasks': an active epic that holds a task of this repo is using this repo,
// whatever else it works on, so that task is in next and stays unmarked.
// Today rows carry the mark as overdue rows do.
func TestCLIBriefDueRowNamesTheRepoBeforeTheBox(t *testing.T) {
	freezeClock(t)
	initStore(t)
	boxA := addEpic(t, "a's focus")
	boxB := addEpic(t, "b's focus")
	mustRun(t, "epic", "move", boxA, "active")
	mustRun(t, "epic", "move", boxB, "active")
	late, today := dayOffset(t, -2), dayOffset(t, 0)
	mine := addTask(t, "mine", "--lane", "ready", "-r", "o/a", "-e", boxA, "--due", late)
	theirs := addTask(t, "theirs, in b's ACTIVE epic", "--lane", "ready", "-r", "o/b", "-e", boxB, "--due", late)
	draft := addTask(t, "a dated draft", "--lane", "ready", "--draft", "-e", boxA, "--due", today)
	crossed := addTask(t, "this repo, b's epic", "--lane", "ready", "-r", "o/a", "-e", boxB, "--due", today)
	// Scoped only now: with a default_repo set first, add would make o/a the
	// assignee repo of every task filed for another repo.
	mustRun(t, "config", "set", "default_repo", "o/a")

	row := dueRow(t)
	out := mustRun(t, "brief")
	if r := row(out, mine); strings.Contains(r, "outside next") {
		t.Errorf("a row next lists must stay unmarked:\n%s", r)
	}
	if r := row(out, theirs); !strings.HasSuffix(r, "outside next: repo o/b") {
		t.Errorf("another repo's row names the repo, not its (active) epic:\n%s", r)
	}
	if r := row(out, draft); !strings.HasSuffix(r, "outside next: draft") {
		t.Errorf("a draft is outside a repo-scoped next:\n%s", r)
	}
	if r := row(out, crossed); strings.Contains(r, "outside next") {
		t.Errorf("a task of this repo makes its active epic one of this repo's:\n%s", r)
	}
}
