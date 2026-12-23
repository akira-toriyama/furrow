package cli

import (
	"strings"
	"testing"
)

// t-ga1k: the active-epic scope is `next`'s definition, but the root contract
// (a read never narrows silently) still holds for it — on the
// furrow-usage-example board the scope hid four actionable tasks, one of them
// the best pick, and two independent sessions read the scoped rows as the whole
// actionable set. The count rides stderr; stdout stays the scoped rows.
func TestCLINextDisclosesActionableHiddenByFocus(t *testing.T) {
	initStore(t)
	focus := addEpic(t, "focus epic", "--repo", "o/r")
	other := addEpic(t, "other epic", "--repo", "o/r")
	mustRun(t, "epic", "move", focus, "active")
	in := addTask(t, "in focus", "-e", focus, "--lane", "ready")
	out1 := addTask(t, "elsewhere one", "-e", other, "--lane", "ready")
	out2 := addTask(t, "elsewhere two", "-e", other, "--lane", "ready")
	addTask(t, "elsewhere but not actionable", "-e", other) // default lane: not in [next].lanes

	stdout, stderr, code := runSplit(t, "next")
	if code != 0 {
		t.Fatalf("next exit %d:\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, in) || strings.Contains(stdout, out1) || strings.Contains(stdout, out2) {
		t.Fatalf("stdout must stay the scoped rows:\n%s", stdout)
	}
	if !strings.Contains(stderr, "note: 2 actionable task(s) in other epic(s) hidden by the active-epic scope — furrow next --all-epics") {
		t.Errorf("stderr must count what the focus hid and name the escape, got:\n%s", stderr)
	}

	// The escape itself hides nothing, so it says nothing; -n on top of it
	// still discloses its own cap through the ordinary note.
	stdout, stderr, code = runSplit(t, "next", "--all-epics")
	if code != 0 {
		t.Fatalf("next --all-epics exit %d:\n%s", code, stdout)
	}
	if !strings.Contains(stdout, out1) || !strings.Contains(stdout, out2) {
		t.Errorf("--all-epics must list the hidden rows:\n%s", stdout)
	}
	if strings.Contains(stderr, "hidden by the active-epic scope") {
		t.Errorf("--all-epics hides nothing, so no note:\n%s", stderr)
	}

	// -e reads one epic explicitly: the scope is off, the note with it.
	_, stderr, code = runSplit(t, "next", "-e", other)
	if code != 0 || strings.Contains(stderr, "hidden by the active-epic scope") {
		t.Errorf("-e bypasses the scope, so no note (exit %d):\n%s", code, stderr)
	}

	// A focus that hides nothing stays quiet — the classic read is byte-identical.
	mustRun(t, "move", out1, "done")
	mustRun(t, "move", out2, "done")
	_, stderr, _ = runSplit(t, "next")
	if strings.Contains(stderr, "hidden by the active-epic scope") {
		t.Errorf("nothing hidden, so no note:\n%s", stderr)
	}
}

// With nothing active the existing "deliberately empty" note carries the same
// count, so a session sees at once that the board has work and that an epic
// must be opened to reach it.
func TestCLINextNoActiveEpicCountsHiddenWork(t *testing.T) {
	initStore(t)
	box := addEpic(t, "closed for now", "--repo", "o/r")
	addTask(t, "waiting in the epic", "-e", box, "--lane", "ready")

	_, stderr, code := runSplit(t, "next")
	if code != 0 {
		t.Fatalf("next exit %d:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "deliberately empty (1 actionable in other epic(s) hidden)") {
		t.Errorf("the no-focus note must carry the hidden count:\n%s", stderr)
	}
}

// t-gwqf (C1): the count named "other epic(s)" whatever it counted. With
// nothing active the unfiled pile is out of next too, so a board whose only
// actionable task is unfiled was told of a task "in other epic(s)" that is
// filed nowhere. The note says where the hidden tasks are filed.
func TestCLINextNoActiveEpicSaysWhereTheHiddenAreFiled(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "not open yet", "--repo", "o/r")
	note := func() string {
		t.Helper()
		_, stderr, code := runSplit(t, "next")
		if code != 0 {
			t.Fatalf("next exit %d:\n%s", code, stderr)
		}
		return stderr
	}

	if got := note(); !strings.Contains(got, "deliberately empty (nothing actionable hidden)") {
		t.Errorf("an empty board hides nothing:\n%s", got)
	}
	unfiled := addTask(t, "filed nowhere", "--lane", "ready")
	if got := note(); !strings.Contains(got, "deliberately empty (1 actionable unfiled hidden)") || strings.Contains(got, "other epic") {
		t.Errorf("an unfiled task is not in another epic:\n%s", got)
	}
	addTask(t, "a member", "-e", epic, "--lane", "ready")
	if got := note(); !strings.Contains(got, "deliberately empty (2 actionable hidden: 1 in other epic(s), 1 unfiled)") {
		t.Errorf("both kinds are counted apart:\n%s", got)
	}
	mustRun(t, "move", unfiled, "done")
	if got := note(); !strings.Contains(got, "deliberately empty (1 actionable in other epic(s) hidden)") {
		t.Errorf("a member alone keeps the wording it had:\n%s", got)
	}
}

// t-gwqf (B15): `(nothing actionable)` over an inbox of startable work said
// nothing about the lanes next reads. An empty next names the tasks that only
// their lane keeps out — every dep done, in an open lane outside [next].lanes
// — by lane, with the write that makes one actionable and the read that lists
// them.
func TestCLINextEmptySaysWhatWaitsOutsideItsLanes(t *testing.T) {
	initStore(t)
	const lead = "note: next reads only the lanes ready, in-progress: "
	first := addTask(t, "still in the inbox")
	addTask(t, "another")

	stdout, stderr, code := runSplit(t, "next")
	want := lead + "2 task(s) with every dep done wait outside them (inbox 2) — `furrow move <id> ready` makes one actionable; `furrow next --lanes inbox` lists them"
	if code != 0 || !strings.Contains(stdout, "(nothing actionable)") || !strings.Contains(stderr, want) {
		t.Fatalf("exit %d, want the lane note:\n%s\n%s", code, stdout, stderr)
	}
	// stdout stays pure data under --json; the note rides stderr all the same.
	stdout, stderr, _ = runSplit(t, "--json", "next")
	if strings.TrimSpace(stdout) != "[]" || !strings.Contains(stderr, want) {
		t.Errorf("--json keeps stdout an empty array and the note on stderr:\n%s\n%s", stdout, stderr)
	}

	// A task waiting on a dep is not one a move makes actionable (the move
	// would raise ready-blocked), and a terminal lane is parked on purpose.
	blocked := addTask(t, "waits on the first", "--lane", "backlog")
	mustRun(t, "set", blocked, "--add-dep", first)
	addTask(t, "free in backlog", "--lane", "backlog")
	addTask(t, "parked", "--lane", "waiting")
	_, stderr, _ = runSplit(t, "next")
	if !strings.Contains(stderr, lead+"3 task(s) with every dep done wait outside them (inbox 2, backlog 1) — ") || !strings.Contains(stderr, "`furrow next --lanes inbox,backlog` lists them") {
		t.Errorf("lanes in board order, the blocked and the parked task left out:\n%s", stderr)
	}
	// The read the note names lists exactly what it counted.
	if stdout, _, _ := runSplit(t, "next", "--lanes", "inbox,backlog"); strings.Count(stdout, "\n") != 4 || strings.Contains(stdout, blocked) {
		t.Errorf("the named read lists the three counted tasks:\n%s", stdout)
	}

	// The read's own filters ride along: a label nothing outside carries is quiet.
	mustRun(t, "set", first, "--add-label", "bug")
	if _, stderr, _ := runSplit(t, "next", "-l", "bug"); !strings.Contains(stderr, "(inbox 1)") {
		t.Errorf("-l narrows the count with the read:\n%s", stderr)
	}
	// A read that named its lanes chose what it leaves out.
	if _, stderr, _ := runSplit(t, "next", "--lanes", "waiting"); strings.Contains(stderr, "next reads only the lanes") {
		t.Errorf("--lanes is the caller's own choice, so no note:\n%s", stderr)
	}
	// Following the note ends it: beside a row, the lanes are the listing's meaning.
	mustRun(t, "move", first, "ready")
	stdout, stderr, _ = runSplit(t, "next")
	if !strings.Contains(stdout, first) || strings.Contains(stderr, "next reads only the lanes") {
		t.Errorf("a next with rows says nothing about lanes:\n%s\n%s", stdout, stderr)
	}
}

// The lane note counts inside the active-epic scope, like the read: with no
// epic active next is empty by definition and the scope's own note speaks;
// once the epic opens, its members outside the lanes are what the note counts.
func TestCLINextLaneNoteFollowsTheEpicScope(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "the plan", "--repo", "o/r")
	other := addEpic(t, "another plan", "--repo", "o/r")
	addTask(t, "member in backlog", "-e", epic, "--lane", "backlog")
	addTask(t, "elsewhere in backlog", "-e", other, "--lane", "backlog")

	_, stderr, _ := runSplit(t, "next")
	if !strings.Contains(stderr, "deliberately empty (nothing actionable hidden)") || strings.Contains(stderr, "next reads only the lanes") {
		t.Errorf("no active epic: the scope's note alone:\n%s", stderr)
	}
	mustRun(t, "epic", "move", epic, "active")
	_, stderr, _ = runSplit(t, "next")
	if !strings.Contains(stderr, "1 task(s) with every dep done wait outside them (backlog 1)") {
		t.Errorf("the focus's member is counted, the other epic's is not:\n%s", stderr)
	}
}

// The move the lane note names is typed as printed, so it names one lane:
// `ready` wherever next reads it, whatever [next].lanes lists first, and the
// first of next's lanes on a board that has no lane of that name.
func TestCLINextLaneNoteNamesTheQueueLane(t *testing.T) {
	initStore(t)
	addTask(t, "in the inbox")
	mustRun(t, "config", "set", "next.lanes", "in-progress,ready")
	if _, stderr, _ := runSplit(t, "next"); !strings.Contains(stderr, "next reads only the lanes in-progress, ready: ") || !strings.Contains(stderr, "`furrow move <id> ready` makes one actionable") {
		t.Errorf("ready is the queue whatever the order:\n%s", stderr)
	}
	mustRun(t, "config", "set", "next.lanes", "in-progress")
	if _, stderr, _ := runSplit(t, "next"); !strings.Contains(stderr, "`furrow move <id> in-progress` makes one actionable; `furrow next --lanes inbox` lists them") {
		t.Errorf("without ready among next's lanes, the first of them:\n%s", stderr)
	}
}
