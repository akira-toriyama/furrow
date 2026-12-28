package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// passedBoard is zoneBoard, whose clock stands at noon of 2026-11-29 in Tokyo,
// with that calendar declared.
func passedBoard(t *testing.T) {
	t.Helper()
	zoneBoard(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
}

// lintSays is the message of one code on one task, "" when lint has none.
func lintSays(t *testing.T, code, id string) string {
	t.Helper()
	var ps []struct{ Code, ID, Message string }
	if err := json.Unmarshal([]byte(mustRun(t, "lint", "--code", code, "--json")), &ps); err != nil {
		t.Fatal(err)
	}
	msg := ""
	for _, p := range ps {
		if p.ID == id {
			msg = p.Message
		}
	}
	return msg
}

// What start-passed offers depends on why the task still sits there, and every
// command it prints runs as printed. Each but the dropped dep answers the
// finding: lint is quiet about the task afterwards.
func TestStartPassedOffersWhatTheTaskCanDo(t *testing.T) {
	const passed = "start 2026-11-20 00:00 +09:00 has passed"
	for _, c := range []struct {
		name string
		add  []string // beside --start; <dep> is an open task, <done> a finished one
		say  string   // the whole message; <id> and <dep> filled in
		runs int
	}{
		{name: "in a lane next does not read", add: []string{"--lane", "backlog"}, runs: 3,
			say: passed + " — begin it (`furrow move <id> in-progress`), push the date (`furrow set <id> --start +1d`), or drop it (`furrow set <id> --clear-start`)"},
		{name: "in the queue", add: []string{"--lane", "ready", "--due", "2027-01-31"}, runs: 3,
			say: passed + " — begin it (`furrow move <id> in-progress`), push the date (`furrow set <id> --start +1d`), or drop it (`furrow set <id> --clear-start`): a start that has passed holds nothing back, so a task queued in \"ready\" no longer needs it"},
		{name: "parked", add: []string{"--lane", "waiting"}, runs: 3,
			say: passed + " with the task still parked in \"waiting\" — see how it stands, then close it (`furrow done <id>`), push the date (`furrow set <id> --start +1d`), or drop it (`furrow set <id> --clear-start`)"},
		{name: "behind a dep", add: []string{"--lane", "backlog", "--dep", "<dep>"}, runs: 2,
			say: passed + " while the task still waits on <dep> — push the date (`furrow set <id> --start +1d`), or drop the dep (`furrow set <id> --rm-dep <dep>`)"},
		{name: "behind a dep that is done", add: []string{"--lane", "backlog", "--dep", "<done>"}, runs: 3,
			say: passed + " — begin it (`furrow move <id> in-progress`), push the date (`furrow set <id> --start +1d`), or drop it (`furrow set <id> --clear-start`)"},
		{name: "behind one dep of two", add: []string{"--lane", "backlog", "--dep", "<done>", "--dep", "<dep>"}, runs: 2,
			say: passed + " while the task still waits on <dep> — push the date (`furrow set <id> --start +1d`), or drop the dep (`furrow set <id> --rm-dep <dep>`)"},
		{name: "parked behind a dep", add: []string{"--lane", "waiting", "--dep", "<dep>"}, runs: 2,
			say: passed + " while the task still waits on <dep> — push the date (`furrow set <id> --start +1d`), or drop the dep (`furrow set <id> --rm-dep <dep>`)"},
		{name: "a series of start dates", add: []string{"--lane", "ready", "--repeat", "monthly"}, runs: 3,
			say: passed + " — do it and close it (`furrow done <id>`), push the date (`furrow set <id> --start +1d`), or end the series (`furrow set <id> --clear-repeat --clear-start`)"},
		{name: "a parked series of start dates", add: []string{"--lane", "waiting", "--repeat", "monthly"}, runs: 3,
			say: passed + " with the task still parked in \"waiting\" — see how it stands, then close it (`furrow done <id>`), push the date (`furrow set <id> --start +1d`), or end the series (`furrow set <id> --clear-repeat --clear-start`)"},
		{name: "a series of dues keeps its rule without the start", add: []string{"--lane", "backlog", "--due", "2027-01-31", "--repeat", "monthly on last"}, runs: 3,
			say: passed + " — begin it (`furrow move <id> in-progress`), push the date (`furrow set <id> --start +1d`), or drop it (`furrow set <id> --clear-start`)"},
		{name: "a due less than a day ahead", add: []string{"--lane", "backlog", "--due", "2026-11-30T09:00"}, runs: 3,
			say: passed + " — begin it (`furrow move <id> in-progress`), push both dates, since its due is 2026-11-30 09:00 +09:00 (`furrow set <id> --start +1d --due +1d`), or drop it (`furrow set <id> --clear-start`)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			board := func() (id, msg string) {
				passedBoard(t)
				dep := addTask(t, "comes first", "--lane", "ready")
				done := addTask(t, "came first", "--lane", "done")
				ids := strings.NewReplacer("<dep>", dep, "<done>", done)
				args := append([]string{"the task", "--start", "2026-11-20"}, c.add...)
				for i := range args {
					args[i] = ids.Replace(args[i])
				}
				id = addTask(t, args...)
				msg = lintSays(t, "start-passed", id)
				if want := strings.NewReplacer("<id>", id, "<dep>", dep).Replace(c.say); msg != want {
					t.Fatalf("lint says %q\nwant      %q", msg, want)
				}
				return id, msg
			}
			_, msg := board()
			if n := len(printedCommands(msg)); n != c.runs {
				t.Fatalf("%d commands in %q, want %d", n, msg, c.runs)
			}
			for i := range c.runs {
				id, msg := board()
				command := printedCommands(msg)[i]
				mustRun(t, shellWords(command)[1:]...)
				if left := lintSays(t, "start-passed", id); (left != "") != strings.Contains(command, "--rm-dep") {
					t.Errorf("after `%s` lint says %q", command, left)
				}
			}
		})
	}
}

// A board with no lane that is both read by next and free of start dates has
// none to name for a task that begins.
func TestStartPassedNamesNoLaneABoardDoesNotHave(t *testing.T) {
	passedBoard(t)
	mustRun(t, "config", "set", "start.ignore_lanes", "icebox")
	id := addTask(t, "the task", "--lane", "in-progress", "--start", "2026-11-20")
	if msg := lintSays(t, "start-passed", id); !strings.Contains(msg, "has passed — begin it, push the date") {
		t.Errorf("lint says %q, want no lane to begin in", msg)
	}
}

// brief lists a passed start under the due band and beside no due of the same
// task; next counts both in its one note.
func TestBriefAndNextCarryPassedStarts(t *testing.T) {
	passedBoard(t)
	read := func() (rows map[string]json.RawMessage) {
		if err := json.Unmarshal([]byte(mustRun(t, "brief", "--json")), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if got := string(read()["start_passed"]); got != "[]" {
		t.Errorf("start_passed on a board with none = %s, want []", got)
	}
	if out := mustRun(t, "brief"); strings.Contains(out, "start passed") {
		t.Errorf("an empty band is printed:\n%s", out)
	}

	epic := addEpic(t, "not active")
	past := addTask(t, "look again", "--lane", "waiting", "-r", "o/r", "-e", epic, "--start", "2026-11-20")
	_, stderr := mustSplit(t, "next")
	if want := "note: 1 past the start date — `furrow brief` lists them"; !strings.Contains(stderr, want) {
		t.Errorf("next: want %q in\n%s", want, stderr)
	}

	both := addTask(t, "late", "--lane", "backlog", "-r", "o/r", "--start", "2026-11-20", "--due", "2026-11-25")
	out := mustRun(t, "brief")
	dueAt, startAt := strings.Index(out, "due (1, every epic):\n  ! "+both), strings.Index(out, "start passed (1, every epic):\n  · "+past)
	if dueAt != 0 || startAt < dueAt || strings.Count(out, both) != 1 {
		t.Errorf("brief: want %s under due alone, then %s under start passed:\n%s", both, past, out)
	}
	if want := "look again  (start 2026-11-20 00:00 +09:00)  outside next: epic " + epic; !strings.Contains(out, want) {
		t.Errorf("brief: want %q in\n%s", want, out)
	}
	var rows []struct {
		ID          string `json:"id"`
		Start       string `json:"start"`
		Actionable  *bool  `json:"actionable"`
		BlockedBy   []string
		OutsideNext string `json:"outside_next"`
	}
	if err := json.Unmarshal(read()["start_passed"], &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != past || rows[0].Start != "2026-11-19T15:00:00Z" || rows[0].Actionable == nil || rows[0].OutsideNext != "epic "+epic {
		t.Errorf("start_passed = %+v, want the one row of %s", rows, past)
	}
	_, stderr = mustSplit(t, "next")
	if want := "note: 1 due (1 OVERDUE), 1 past the start date — `furrow brief` lists them"; !strings.Contains(stderr, want) {
		t.Errorf("next: want %q in\n%s", want, stderr)
	}
}

// next does not call an epic stuck that brief and epic show say is waiting.
func TestNextSaysTheFocusWaits(t *testing.T) {
	passedBoard(t)
	epic := addEpic(t, "the focus")
	first := addTask(t, "first", "--lane", "backlog", "-r", "o/r", "-e", epic, "--start", "2027-01-05")
	addTask(t, "then", "--lane", "backlog", "-r", "o/r", "-e", epic, "--dep", first)
	mustRun(t, "epic", "move", epic, "active")
	const wait = "⏳ waiting until 2027-01-05 00:00 +09:00 ("
	_, stderr := mustSplit(t, "next")
	if strings.Contains(stderr, "is stuck") || !strings.Contains(stderr, "note: focus "+epic+" \"the focus\" is "+wait+first+")") {
		t.Errorf("next's note on a focus that waits:\n%s", stderr)
	}
	if out := mustRun(t, "epic", "show", epic, "--no-body"); !strings.Contains(out, wait+first+") — nothing left in it can start before that date") {
		t.Errorf("epic show:\n%s", out)
	}
}

// The read next's lane note names lists the tasks it counted, on a board where a
// lane outside next ignores start dates too.
func TestTheLaneNoteListsWhatItCounts(t *testing.T) {
	passedBoard(t)
	mustRun(t, "config", "set", "start.ignore_lanes", "backlog")
	addTask(t, "later", "--lane", "backlog", "--start", "2027-01-05")
	if _, stderr := mustSplit(t, "next"); strings.Contains(stderr, "wait outside them") {
		t.Errorf("next offers a move that its start would hold:\n%s", stderr)
	}
	free := addTask(t, "any day", "--lane", "backlog")
	_, stderr := mustSplit(t, "next")
	if want := "1 task(s) with every dep done wait outside them (backlog 1)"; !strings.Contains(stderr, want) {
		t.Fatalf("next: want %q in\n%s", want, stderr)
	}
	for _, command := range printedCommands(stderr) {
		if words := shellWords(command); words[1] == "next" {
			out, _ := mustSplit(t, words[1:]...)
			if strings.Contains(out, "later") || !strings.Contains(out, free) {
				t.Errorf("`%s` lists:\n%s\nwant %s alone", command, out, free)
			}
			return
		}
	}
	t.Errorf("the note names no read:\n%s", stderr)
}

// A calendar change that prints the write putting a due back on its day carries
// the start too, at the clock it showed: the due alone would land before the
// stored start, which no write may do.
func TestTheWriteACalendarChangePrintsCarriesTheStart(t *testing.T) {
	for _, c := range []struct {
		name, start, due string
		then             []string // one more write, the id put after its verb
		command          string
		wantStart        string
		wantDue          string
	}{
		{name: "the anchor moves", start: "2027-01-20T23:00", due: "2027-01-20",
			command:   "furrow set <id> --start 2027-01-20T23:00 --due 2027-01-20 --repeat 'FREQ=MONTHLY'",
			wantStart: "2027-01-20T09:00:00Z", wantDue: "2027-01-20T09:59:59Z"},
		{name: "a bare start", start: "2027-01-20", due: "2027-01-20",
			command:   "furrow set <id> --start 2027-01-20 --due 2027-01-20 --repeat 'FREQ=MONTHLY'",
			wantStart: "2027-01-19T10:00:00Z", wantDue: "2027-01-20T09:59:59Z"},
		{name: "a start with seconds", start: "2027-01-20T23:00:30", due: "2027-01-20",
			command:   "furrow set <id> --start 2027-01-20T23:00:30 --due 2027-01-20 --repeat 'FREQ=MONTHLY'",
			wantStart: "2027-01-20T09:00:30Z", wantDue: "2027-01-20T09:59:59Z"},
		{name: "only the due moves", start: "2027-01-20T23:00", due: "2027-01-20T23:30", then: []string{"set", "--due", "2027-01-20"},
			command:   "furrow set <id> --start 2027-01-20T23:00 --due 2027-01-20",
			wantStart: "2027-01-20T09:00:00Z", wantDue: "2027-01-20T09:59:59Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			passedBoard(t)
			id := addTask(t, "bill", "--start", c.start, "--due", c.due, "--repeat", "monthly")
			if len(c.then) > 0 {
				mustRun(t, append([]string{c.then[0], id}, c.then[1:]...)...)
			}
			_, stderr := mustSplit(t, "config", "set", "due.timezone", "Pacific/Kiritimati")
			printed := printedCommands(stderr)
			if want := strings.ReplaceAll(c.command, "<id>", id); len(printed) != 1 || printed[0] != want {
				t.Fatalf("printed %q\nwant    %q", printed, want)
			}
			mustRun(t, shellWords(printed[0])[1:]...)
			if start, due, _, _ := shownDates(t, id); start != c.wantStart || due != c.wantDue {
				t.Errorf("after it: start %s, due %s; want %s and %s", start, due, c.wantStart, c.wantDue)
			}
		})
	}
}

// A merge can leave a start after its due. No command that keeps both days is
// legal then, so the note prints none and says why.
func TestACalendarChangePrintsNoWriteForAnInvertedPair(t *testing.T) {
	passedBoard(t)
	id := addTask(t, "bill", "--start", "2027-01-20", "--due", "2027-01-20", "--repeat", "monthly")
	editShard(t, "tasks/"+id+".json", func(m map[string]any) { m["start"] = "2027-01-21T03:00:00Z" })
	_, stderr := mustSplit(t, "config", "set", "due.timezone", "Pacific/Kiritimati")
	if len(printedCommands(stderr)) != 0 || !strings.Contains(stderr, "no rebind from the day its due stood on (2027-01-20) is offered: its start, 2027-01-21T12:00, would be after that day") {
		t.Errorf("notes:\n%s", stderr)
	}
}

// The day an epic waited for: start-passed takes over from the wait.
func TestTheWaitEndsInStartPassed(t *testing.T) {
	passedBoard(t)
	epic := addEpic(t, "the focus")
	id := addTask(t, "first", "--lane", "waiting", "-r", "o/r", "-e", epic, "--start", "2026-12-20")
	mustRun(t, "epic", "move", epic, "active")
	if out := mustRun(t, "brief"); !strings.Contains(out, "⏳ waiting until 2026-12-20 00:00 +09:00 ("+id+")") || strings.Contains(out, "epic-stuck") {
		t.Errorf("before the day:\n%s", out)
	}
	testClock = instantClock{time.Date(2026, 12, 20, 0, 0, 0, 0, time.FixedZone("", 9*3600))}
	if out := mustRun(t, "brief"); !strings.Contains(out, "start passed (1, every epic):\n  · "+id) || strings.Contains(out, "⏳") || !strings.Contains(out, "1 epic-stuck") {
		t.Errorf("on the day:\n%s", out)
	}
}
