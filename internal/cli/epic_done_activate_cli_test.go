package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// clockAt stops every App's clock at hour h of 2026-12-01 UTC for the rest of
// the test, so activation records order by the hour each one was written.
func clockAt(t *testing.T, h int) {
	t.Helper()
	testClock = instantClock{time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC)}
	t.Cleanup(func() { testClock = nil })
}

// `epic done --activate` prints done's line and the opened epic, then done's
// successor and previous lines for the freed repos the opened epic does not
// span. Here the plan spans only me/r1, which the opened epic took, so it gets
// no line, and me/r2 gets the previous line. An inactive closing epic freed
// nothing, so it prints neither, though its plan spans a repo the opened epic
// does not.
func TestEpicDoneActivateHumanLines(t *testing.T) {
	initExclusiveStore(t)
	older := addEpicIn(t, "older", "me/r2")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	from := addEpicIn(t, "from", "me/r1", "me/r2")
	planned := addEpicIn(t, "planned", "me/r1")
	to := addEpicIn(t, "to", "me/r1")
	mustRun(t, "epic", "set", from, "--successor", planned)
	mustRun(t, "epic", "move", from, "active")

	got := mustRun(t, "epic", "done", from, "--activate", to, "--note", "user: from is finished")
	if !strings.HasPrefix(got, from+"  from\n") {
		t.Errorf("the first line is done's own:\n%s", got)
	}
	if !strings.Contains(got, "opened: "+to+` "to"`+"\n") {
		t.Errorf("the opened epic must be named:\n%s", got)
	}
	if strings.Contains(got, "successor") {
		t.Errorf("the plan spans only me/r1, which %s took, so no successor line:\n%s", to, got)
	}
	if !strings.Contains(got, "previous: "+older) {
		t.Errorf("me/r2, which %s does not span, gets the previous line:\n%s", to, got)
	}

	next := addEpicIn(t, "next", "me/r1")
	got = mustRun(t, "epic", "done", to, "--activate", next)
	if strings.Contains(got, "previous") {
		t.Errorf("the opened epic spans every freed repo, so no previous line:\n%s", got)
	}

	parked := addEpicIn(t, "parked", "me/r1", "me/r5")
	parkedPlan := addEpicIn(t, "parked plan", "me/r5")
	mustRun(t, "epic", "set", parked, "--successor", parkedPlan)
	got = mustRun(t, "epic", "done", parked, "--activate", next)
	if !strings.Contains(got, "opened: "+next+` "next" was already active — no switch to make`) {
		t.Errorf("an already-active next epic is said to be so:\n%s", got)
	}
	if strings.Contains(got, "successor") || strings.Contains(got, "previous") {
		t.Errorf("an inactive closing epic freed no slot, so neither its plan's line nor a previous line:\n%s", got)
	}
}

// A plan gets no successor line, whatever its state, when the epic that line
// would name spans none of the freed repos the opened epic leaves: here a spent
// plan whose closed epic spans another repo. One with no task, so with no repo
// yet, follows in every repo of the epic that declared it, and has its line.
func TestEpicDoneActivateGivesNoLineToAPlanSpanningNoneOfTheRest(t *testing.T) {
	initExclusiveStore(t)
	from := addEpicIn(t, "from", "me/r1", "me/r2")
	unplaced := addEpic(t, "unplaced")
	to := addEpicIn(t, "to", "me/r1")
	mustRun(t, "epic", "set", from, "--successor", unplaced)
	mustRun(t, "epic", "move", from, "active")
	if got := mustRun(t, "epic", "done", from, "--activate", to); !strings.Contains(got, "successor: "+unplaced) || strings.Contains(got, "previous") {
		t.Errorf("a plan with no repo yet follows in me/r2, which %s does not take:\n%s", to, got)
	}

	again := addEpicIn(t, "again", "me/r3", "me/r4")
	spent := addEpicIn(t, "spent", "me/r9")
	next := addEpicIn(t, "next", "me/r3")
	mustRun(t, "epic", "set", again, "--successor", spent)
	mustRun(t, "epic", "done", spent)
	mustRun(t, "epic", "move", again, "active")
	if got := mustRun(t, "epic", "done", again, "--activate", next); strings.Contains(got, "successor") {
		t.Errorf("the spent plan's closed epic spans only me/r9, none of me/r4, so no successor line:\n%s", got)
	}
}

// The declared successor opened by the close itself is the whole answer, also
// before its first task gives it a repo: no line proposes it again, and none
// goes back to an earlier epic.
func TestEpicDoneActivateOfAPlanWithNoTaskLeavesNothingToPropose(t *testing.T) {
	initExclusiveStore(t)
	older := addEpicIn(t, "older", "me/r1")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	from := addEpicIn(t, "from", "me/r1")
	next := addEpic(t, "next")
	mustRun(t, "epic", "set", from, "--successor", next)
	mustRun(t, "epic", "move", from, "active")
	got := mustRun(t, "epic", "done", from, "--activate", next)
	if !strings.Contains(got, "opened: "+next) || strings.Contains(got, "successor") || strings.Contains(got, "previous") {
		t.Errorf("want the opened line alone:\n%s", got)
	}
}

// A freed repo the opened epic does not take keeps done's own answer: the
// declared plan where it spans that repo, and the previous epic only for the
// rest — not the newest epic of a repo the plan covers.
func TestEpicDoneActivateKeepsThePlanForTheReposItLeaves(t *testing.T) {
	initExclusiveStore(t)
	clockAt(t, 1)
	older := addEpicIn(t, "older", "me/r2")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	clockAt(t, 2)
	recent := addEpicIn(t, "recent", "me/r1")
	mustRun(t, "epic", "move", recent, "active")
	mustRun(t, "epic", "move", recent, "someday")
	clockAt(t, 3)
	from := addEpicIn(t, "from", "me/r1", "me/r2")
	planned := addEpicIn(t, "planned", "me/r1")
	elsewhere := addEpicIn(t, "elsewhere", "me/r9")
	mustRun(t, "epic", "set", from, "--successor", planned)
	mustRun(t, "epic", "move", from, "active")

	got := mustRun(t, "epic", "done", from, "--activate", elsewhere)
	if !strings.Contains(got, "successor: "+planned+` "planned" — open with`) {
		t.Errorf("me/r1, which %s does not take, keeps the plan's line:\n%s", elsewhere, got)
	}
	if !strings.Contains(got, "previous: "+older) || strings.Contains(got, recent) {
		t.Errorf("the previous line answers for me/r2 alone (%s), never for the planned me/r1 (%s):\n%s", older, recent, got)
	}
}

// A plan that cannot open yet keeps its line for the freed repo it spans, and
// covers nothing, so the previous line answers for that repo too.
func TestEpicDoneActivateNamesAPlanThatCannotOpenYet(t *testing.T) {
	initExclusiveStore(t)
	older := addEpicIn(t, "older", "me/r2")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	holder := addEpicIn(t, "holder", "me/r3")
	mustRun(t, "epic", "move", holder, "active")
	from := addEpicIn(t, "from", "me/r1", "me/r2")
	planned := addEpicIn(t, "planned", "me/r2", "me/r3")
	to := addEpicIn(t, "to", "me/r1")
	mustRun(t, "epic", "set", from, "--successor", planned)
	mustRun(t, "epic", "move", from, "active")

	got := mustRun(t, "epic", "done", from, "--activate", to)
	if !strings.Contains(got, "successor: "+planned+` "planned" cannot open yet — its slot is held (me/r3 by `+holder+")") {
		t.Errorf("me/r2, which %s does not take, keeps the plan's line, held as it is:\n%s", to, got)
	}
	if !strings.Contains(got, "previous: "+older) {
		t.Errorf("a plan that cannot open covers nothing, so me/r2 gets the previous line too:\n%s", got)
	}
}

// A plan that can open covers the freed repo it spans, so with the opened epic
// taking the other, no repo is left for the previous line, though an epic with
// a record shares one.
func TestEpicDoneActivateLeavesNoPreviousLineWhenThePlanCoversTheRest(t *testing.T) {
	initExclusiveStore(t)
	older := addEpicIn(t, "older", "me/r2")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	from := addEpicIn(t, "from", "me/r1", "me/r2")
	planned := addEpicIn(t, "planned", "me/r2")
	to := addEpicIn(t, "to", "me/r1")
	mustRun(t, "epic", "set", from, "--successor", planned)
	mustRun(t, "epic", "move", from, "active")

	got := mustRun(t, "epic", "done", from, "--activate", to)
	if !strings.Contains(got, "successor: "+planned+` "planned" — open with`) {
		t.Errorf("me/r2, which %s does not take, gets the plan's line:\n%s", to, got)
	}
	if strings.Contains(got, "previous") {
		t.Errorf("the plan covers me/r2 and %s took me/r1, so no previous line:\n%s", to, got)
	}
}

// --json is done's envelope — previous, successor and open_members computed
// after both writes — plus `activated`, the opened epic's before/after/changed
// with its open_deps; done's and activate's warnings go to stderr as each
// command's own do. `epic done` alone carries no `activated` key.
func TestEpicDoneActivateJSON(t *testing.T) {
	initExclusiveStore(t)
	clockAt(t, 1)
	older := addEpicIn(t, "older", "me/r2")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	// to's record is newer than older's, so a previous computed before the
	// switch, while to was still open and idle, would name to.
	clockAt(t, 2)
	to := addEpicIn(t, "to", "me/r1")
	mustRun(t, "epic", "move", to, "active")
	mustRun(t, "epic", "move", to, "someday")
	clockAt(t, 3)
	from := addEpic(t, "from")
	planned := addEpicIn(t, "planned", "me/r1")
	other := addEpicIn(t, "other", "me/r9")
	mustRun(t, "epic", "set", from, "--successor", planned)
	mustRun(t, "epic", "set", to, "--add-dep", other)
	// from's one member gives it its repos, and is still open at the close.
	member := addTask(t, "member", "-e", from, "-r", "me/r1,me/r2")
	mustRun(t, "epic", "move", from, "active")

	stdout, stderr, code := runSplit(t, "--json", "epic", "done", from, "--activate", to)
	if code != 0 {
		t.Fatalf("exit = %d:\n%s%s", code, stdout, stderr)
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, stdout)
	}
	for _, k := range []string{"before", "after", "changed", "previous", "successor_resolved", "open_members", "opened"} {
		if _, ok := env[k]; !ok {
			t.Errorf("key %q missing:\n%s", k, stdout)
		}
	}
	var prev struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(env["previous"], &prev); err != nil || prev.ID != older {
		t.Errorf("previous = %s, want %s: computed after the switch, the active %s is out of the running", env["previous"], older, to)
	}
	var succ struct {
		ID     string              `json:"id"`
		Reason string              `json:"reason"`
		Held   map[string][]string `json:"held"`
	}
	if err := json.Unmarshal(env["successor_resolved"], &succ); err != nil || succ.ID != planned || succ.Reason != "slot-held" || !slices.Equal(succ.Held["me/r1"], []string{to}) {
		t.Errorf("successor_resolved = %s, want %s with me/r1 held by the opened %s", env["successor_resolved"], planned, to)
	}
	var members []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(env["open_members"], &members); err != nil || len(members) != 1 || members[0].ID != member {
		t.Errorf("open_members = %s, want [%s]", env["open_members"], member)
	}
	if !strings.Contains(stderr, "note: "+from+" closed with 1 open member(s): "+member) {
		t.Errorf("the open-members note goes to stderr:\n%s", stderr)
	}
	var closed struct {
		Lane   string  `json:"lane"`
		Closed *string `json:"closed"`
	}
	if err := json.Unmarshal(env["after"], &closed); err != nil || closed.Lane != "achieved" || closed.Closed == nil {
		t.Errorf("after is the closed epic: %s (%v)", env["after"], err)
	}
	var opened struct {
		Before struct{ Lane string } `json:"before"`
		After  struct {
			ID   string
			Lane string
		} `json:"after"`
		Changed  []string `json:"changed"`
		OpenDeps []string `json:"open_deps"`
	}
	if err := json.Unmarshal(env["opened"], &opened); err != nil {
		t.Fatalf("parse opened: %v\n%s", err, env["opened"])
	}
	if opened.Before.Lane != "someday" || opened.After.Lane != "active" || opened.After.ID != to {
		t.Errorf("opened = %s, want %s going from someday to active", env["opened"], to)
	}
	if strings.Join(opened.Changed, ",") != "activated,lane" || strings.Join(opened.OpenDeps, ",") != other {
		t.Errorf("opened changed=%v open_deps=%v, want [activated lane] and [%s]", opened.Changed, opened.OpenDeps, other)
	}
	// `activated` is the opened epic's own field, an instant; the envelope
	// key for the epic itself is `opened`, so the word names one thing.
	if _, ok := env["activated"]; ok {
		t.Errorf("the envelope must not carry a top-level `activated` beside the field of that name:\n%s", stdout)
	}
	if !strings.Contains(stderr, "note: "+to+" still waits on open epic(s) "+other) {
		t.Errorf("the open-deps warning goes to stderr:\n%s", stderr)
	}

	alone := addEpicIn(t, "alone", "me/r3")
	var plain map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "done", alone)), &plain); err != nil {
		t.Fatal(err)
	}
	if _, ok := plain["opened"]; ok {
		t.Error("`epic done` alone must not carry an opened key")
	}
}

// An empty --activate is refused before anything is written, with --reason
// or without — never run as a plain close.
func TestEpicDoneActivateRefusesWithoutANextBox(t *testing.T) {
	initExclusiveStore(t)
	box := addEpicIn(t, "epic", "me/r1")
	mustRun(t, "epic", "move", box, "active")
	before := mustRun(t, "--json", "epic", "show", box)

	for _, args := range [][]string{
		{"epic", "done", box, "--activate", "", "--note", "why"},
		{"epic", "done", box, "--activate", ""},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || core.ExitCode(fe) != 2 || !strings.Contains(fe.Msg, "--activate") {
			t.Errorf("%v: want exit 2 naming --activate, got %+v", args, fe)
		}
		if after := mustRun(t, "--json", "epic", "show", box); after != before {
			t.Errorf("%v wrote the epic:\n%s\nwant\n%s", args, after, before)
		}
	}
}

// On an autocommit board the switch is one commit whose subject names both
// epics, the opened one after its flag; for an epic named by its title, the
// subject echoes the flag alone. A flag the command does not mark as an
// operand stays out of the subject, and so does free text shaped like one.
func TestEpicDoneActivateAutoCommitNamesBothBoxes(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	subjectEndsWith := func(want, why string) {
		t.Helper()
		if subj := strings.TrimSpace(gitAt("log", "-1", "--format=%s")); !strings.HasSuffix(subj, want) {
			t.Errorf("commit subject = %q, want it to end with %q%s", subj, want, why)
		}
	}
	from := addEpicIn(t, "from", "o/r")
	to := addEpicIn(t, "to", "o/r")
	mustRun(t, "epic", "move", from, "active")

	before := commitCount()
	mustRun(t, "epic", "done", from, "--activate", to, "--note", "why")
	if got := commitCount(); got != before+1 {
		t.Errorf("want one autocommit for the switch, commit count %d -> %d", before, got)
	}
	if s := strings.TrimSpace(gitAt("status", "--porcelain")); s != "" {
		t.Errorf("the board must be clean after the switch:\n%s", s)
	}
	subjectEndsWith("furrow epic done "+from+" --activate "+to, "")

	next := addEpicIn(t, "next epic", "o/r")
	mustRun(t, "epic", "done", to, "--activate", "next epic")
	subjectEndsWith("furrow epic done "+to+" --activate", ": for the epic named by its title, the subject echoes the flag alone")

	later := addEpicIn(t, "later", "o/r")
	mustRun(t, "epic", "set", next, "--successor", later)
	subjectEndsWith("furrow epic set "+next, ": --successor is no operand")

	mustRun(t, "note", next, "--", "--see="+later)
	subjectEndsWith("furrow note "+next, ": free text after -- is no operand")
}
