package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// startBoard is a board on Tokyo's calendar at noon of 2026-12-24 there, read
// by a viewer at +12:00, so a date printed in the viewer's zone is a day off.
func startBoard(t *testing.T) {
	t.Helper()
	testClock = instantClock{time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)}
	t.Cleanup(func() { testClock = nil })
	pinLocalTZ(t, 12*3600)
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
}

// shownDates is a task's start, due and repeat anchor as `show --json` gives
// them, "" for one it does not carry.
func shownDates(t *testing.T, id string) (start, due, anchor, rule string) {
	t.Helper()
	var got struct {
		Start, Due   string
		RepeatAnchor string `json:"repeat_anchor"`
		Repeat       string
	}
	out := mustRun(t, "show", id, "--no-body", "--json")
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("show --json: %v\n%s", err, out)
	}
	return got.Start, got.Due, got.RepeatAnchor, got.Repeat
}

// A close says which dates the occurrence it minted carries, on the human line
// and in `repeat_report`: a start alone for a series of start dates, both for
// a task that carries both.
func TestACloseNamesTheDatesOfTheOccurrence(t *testing.T) {
	cases := []struct {
		name       string
		dates      []string
		line       string // the receipt up to the new occurrence's id
		start, due string // repeat_report's values, verbatim
	}{
		{"a series of start dates", []string{"--start", "2027-01-20"},
			"repeat: next start 2027-02-20 00:00 +09:00", `"2027-02-19T15:00:00Z"`, "null"},
		{"a start and a due", []string{"--start", "2027-01-18", "--due", "2027-01-20"},
			"repeat: next start 2027-02-18 00:00 +09:00, due 2027-02-20 23:59 +09:00", `"2027-02-17T15:00:00Z"`, `"2027-02-20T14:59:59Z"`},
		{"a due alone", []string{"--due", "2027-01-20"},
			"repeat: next due 2027-02-20 23:59 +09:00", "null", `"2027-02-20T14:59:59Z"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			startBoard(t)
			add := func() string {
				return addTask(t, append([]string{"更新", "--repeat", "monthly"}, c.dates...)...)
			}
			human, machine, applied := add(), add(), add()

			viaApply, code := runIn(t, "SetLane-task: "+applied+" done\n", "apply", "--on", "merge")
			if code != 0 {
				t.Fatalf("apply exit %d:\n%s", code, viaApply)
			}
			for name, out := range map[string]string{"done": mustRun(t, "done", human), "apply": viaApply} {
				if !strings.Contains(out, "  "+c.line+" (t-") {
					t.Errorf("%s receipt lacks %q:\n%s", name, c.line, out)
				}
			}

			out := mustRun(t, "done", machine, "--json")
			var envs []struct {
				Repeat map[string]json.RawMessage `json:"repeat_report"`
			}
			if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
				t.Fatalf("done --json: %v\n%s", err, out)
			}
			rep := envs[0].Repeat
			for _, key := range []string{"occurrence", "start", "due", "lapsed", "completed", "settled"} {
				if _, ok := rep[key]; !ok {
					t.Errorf("repeat_report has no %q — null is part of its shape:\n%s", key, out)
				}
			}
			if len(rep) != 6 {
				t.Errorf("repeat_report has %d keys, want the six:\n%s", len(rep), out)
			}
			if string(rep["start"]) != c.start || string(rep["due"]) != c.due {
				t.Errorf("repeat_report start = %s, due = %s; want %s and %s", rep["start"], rep["due"], c.start, c.due)
			}
			var next string
			if err := json.Unmarshal(rep["occurrence"], &next); err != nil {
				t.Fatal(err)
			}
			start, due, _, rule := shownDates(t, next)
			quoted := func(s string) string {
				if s == "" {
					return "null"
				}
				return `"` + s + `"`
			}
			if quoted(start) != c.start || quoted(due) != c.due || rule != "FREQ=MONTHLY" {
				t.Errorf("the occurrence: start %q, due %q, rule %q; want what the report said", start, due, rule)
			}
		})
	}
}

// A series that ended reports no occurrence and no dates: of a series of start
// dates `due` is null on every close, so `occurrence` is what says it ended.
func TestTheLastCloseOfASeriesOfStartDates(t *testing.T) {
	startBoard(t)
	id := addTask(t, "二回", "--start", "2027-01-20", "--repeat", "monthly for 2 times")
	var envs []struct {
		Repeat struct {
			Created   *string `json:"occurrence"`
			Start     *string `json:"start"`
			Due       *string `json:"due"`
			Completed bool    `json:"completed"`
		} `json:"repeat_report"`
	}
	read := func(out string) {
		t.Helper()
		envs = nil
		if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
			t.Fatalf("done --json: %v\n%s", err, out)
		}
	}
	read(mustRun(t, "done", id, "--json"))
	first := envs[0].Repeat
	if first.Created == nil || first.Start == nil || first.Due != nil || first.Completed {
		t.Fatalf("first close: %+v; want an occurrence with a start and no due", first)
	}
	// The human receipt first, on a copy of the same last occurrence's state:
	// the close below consumes the rule.
	twin := addTask(t, "二回", "--start", "2027-01-20", "--repeat", "monthly for 2 times")
	read(mustRun(t, "done", twin, "--json"))
	if out := mustRun(t, "done", *envs[0].Repeat.Created); !strings.Contains(out, "repeat: series complete — no further occurrences") {
		t.Errorf("the human receipt of a series that ended:\n%s", out)
	}
	read(mustRun(t, "done", *first.Created, "--json"))
	if last := envs[0].Repeat; last.Created != nil || last.Start != nil || last.Due != nil || !last.Completed {
		t.Errorf("last close: %+v; want no occurrence, no dates, completed", last)
	}
}

// A write that would change which date a series counts from is exit 2 without
// --repeat, writes nothing, and prints the write that does it — which runs as
// printed.
func TestChangingWhichDateASeriesCountsFrom(t *testing.T) {
	cases := []struct {
		name    string
		add     []string
		write   []string
		said    string
		command string // the printed write, after `furrow set <id> `
		// what the task is after the printed write
		start, due, anchor string
		next               string // the receipt of a close after it
	}{
		{"the due cleared, the start moved", []string{"--due", "2027-01-20"},
			[]string{"--start", "2027-01-20", "--clear-due"},
			"counts from its due, and this write would leave it counting from its start (2027-01-20 00:00 +09:00)",
			"--start 2027-01-20 --clear-due --repeat 'FREQ=MONTHLY'",
			"2027-01-19T15:00:00Z", "", "2027-01-19T15:00:00Z", "repeat: next start 2027-02-20 00:00 +09:00 (t-"},
		{"the due cleared from a task with a start", []string{"--start", "2027-01-18", "--due", "2027-01-20"},
			[]string{"--clear-due"},
			"counts from its due, and this write would leave it counting from its start (2027-01-18 00:00 +09:00)",
			"--clear-due --repeat 'FREQ=MONTHLY'",
			"2027-01-17T15:00:00Z", "", "2027-01-17T15:00:00Z", "repeat: next start 2027-02-18 00:00 +09:00 (t-"},
		{"a due given to a series of start dates", []string{"--start", "2027-01-20"},
			[]string{"--due", "2027-01-25"},
			"counts from its start, and this write would leave it counting from its due (2027-01-25 23:59 +09:00)",
			"--due 2027-01-25 --repeat 'FREQ=MONTHLY'",
			"2027-01-19T15:00:00Z", "2027-01-25T14:59:59Z", "2027-01-25T14:59:59Z",
			"repeat: next start 2027-02-20 00:00 +09:00, due 2027-02-25 23:59 +09:00 (t-"},
		{"a due given by a datetime with a space", []string{"--start", "2027-01-20"},
			[]string{"--due", "2027-01-25 18:00"},
			"counting from its due (2027-01-25 18:00 +09:00)",
			"--due '2027-01-25 18:00' --repeat 'FREQ=MONTHLY'",
			"2027-01-19T15:00:00Z", "2027-01-25T09:00:00Z", "2027-01-25T09:00:00Z",
			"repeat: next start 2027-02-20 00:00 +09:00, due 2027-02-25 18:00 +09:00 (t-"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			startBoard(t)
			id := addTask(t, append([]string{"更新", "--repeat", "monthly"}, c.add...)...)
			dir := os.Getenv(app.EnvDir)
			before := boardBytes(t, dir)

			fe, stdout, stderr := execCLI(t, "", append([]string{"set", id}, c.write...)...)
			if fe == nil || fe.Code != core.CodeValidation || exitOf(fe) != 2 {
				t.Fatalf("set %v = %v, want exit 2 (validation)\n%s%s", c.write, fe, stdout, stderr)
			}
			if after := boardBytes(t, dir); after != before {
				t.Fatalf("the refused write changed the board:\n%s", after)
			}
			if !strings.Contains(fe.Msg, c.said) {
				t.Errorf("the refusal lacks %q:\n%s", c.said, fe.Msg)
			}
			printed := printedCommands(fe.Msg)
			if want := "furrow set " + id + " " + c.command; len(printed) != 1 || printed[0] != want {
				t.Fatalf("the refusal prints %q, want the one command %q:\n%s", printed, want, fe.Msg)
			}

			// As printed, through a shell's reading of it.
			mustRun(t, shellWords(printed[0])[1:]...)
			start, due, anchor, rule := shownDates(t, id)
			if start != c.start || due != c.due || anchor != c.anchor || rule != "FREQ=MONTHLY" {
				t.Errorf("after the printed write: start %q, due %q, anchor %q, rule %q; want %q, %q, %q", start, due, anchor, rule, c.start, c.due, c.anchor)
			}
			if out := mustRun(t, "done", id); !strings.Contains(out, c.next) {
				t.Errorf("the close after it lacks %q:\n%s", c.next, out)
			}
		})
	}
}

// Under --json the refusal is the error envelope, and the same command is in
// its message.
func TestChangingWhichDateASeriesCountsFromUnderJSON(t *testing.T) {
	startBoard(t)
	id := addTask(t, "更新", "--due", "2027-01-20", "--repeat", "monthly for 3 times")
	fe, stdout, stderr := execCLI(t, "", "set", id, "--start", "2027-01-20", "--clear-due", "--json")
	if fe == nil || exitOf(fe) != 2 || stdout != "" {
		t.Fatalf("set --json = %v, stdout %q; want exit 2 and an empty stdout\n%s", fe, stdout, stderr)
	}
	want := "`furrow set " + id + " --start 2027-01-20 --clear-due --repeat 'FREQ=MONTHLY;COUNT=3'` (its COUNT starts over from that date)"
	if !strings.Contains(fe.Msg, want) {
		t.Errorf("the refusal lacks %q:\n%s", want, fe.Msg)
	}
}

// Clearing the only date of a repeating task is exit 2 with the write that
// ends the series, whichever date the series counts from.
func TestClearingTheDateOfASeriesOfStartDates(t *testing.T) {
	startBoard(t)
	id := addTask(t, "更新", "--start", "2027-01-20", "--repeat", "monthly")
	dir := os.Getenv(app.EnvDir)
	before := boardBytes(t, dir)
	fe, _, _ := execCLI(t, "", "set", id, "--clear-start")
	if fe == nil || exitOf(fe) != 2 {
		t.Fatalf("set --clear-start = %v, want exit 2", fe)
	}
	if boardBytes(t, dir) != before {
		t.Fatal("the refused write changed the board")
	}
	printed := printedCommands(fe.Msg)
	if want := "furrow set " + id + " --clear-repeat --clear-start"; len(printed) != 1 || printed[0] != want {
		t.Fatalf("the refusal prints %q, want %q:\n%s", printed, want, fe.Msg)
	}
	mustRun(t, shellWords(printed[0])[1:]...)
	if start, due, anchor, rule := shownDates(t, id); start+due+anchor+rule != "" {
		t.Errorf("after the printed write: start %q, due %q, anchor %q, rule %q; want none", start, due, anchor, rule)
	}
}

// The notes a set owes a series reach stderr and `repeat_warnings` for a start
// as they do for a due.
func TestSetStartOnASeriesSaysSoOnBothChannels(t *testing.T) {
	startBoard(t)
	only := addTask(t, "更新", "--start", "2027-01-20", "--repeat", "monthly")
	both := addTask(t, "更新", "--start", "2027-01-18", "--due", "2027-01-20", "--repeat", "monthly")

	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a series of start dates moved past a slot", []string{"set", only, "--start", "2027-03-05"},
			only + " repeats, and --start alone moves THIS occurrence only — the occurrence between its old date and this one is never created; " +
				"the series stands where it was: a close now mints the next one for 2027-03-20 00:00 +09:00; " +
				"to move the series here instead, bind the rule again in the same write: `furrow set " + only + " --start 2027-03-05 --repeat 'FREQ=MONTHLY'`"},
		{"the start of a task with both", []string{"set", both, "--start", "2027-01-10"},
			both + " repeats, and the days between its start and its due go on to the next occurrence as a close finds them: " +
				"a close now mints the next one with start 2027-02-10 00:00 +09:00 and due 2027-02-20 23:59 +09:00"},
		{"the due of a task with both, by an offset", []string{"set", both, "--due-shift", "+2d"},
			both + " repeats, and the days between its start and its due go on to the next occurrence as a close finds them: " +
				"a close now mints the next one with start 2027-02-08 00:00 +09:00 and due 2027-02-20 23:59 +09:00"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stdout, stderr := mustSplit(t, append(c.args, "--json")...)
			if !strings.Contains(stderr, "note: "+c.want+"\n") {
				t.Errorf("stderr lacks the note %q:\n%s", c.want, stderr)
			}
			var envs []struct {
				RepeatWarnings []string `json:"repeat_warnings"`
			}
			if err := json.Unmarshal([]byte(stdout), &envs); err != nil || len(envs) != 1 {
				t.Fatalf("set --json: %v\n%s", err, stdout)
			}
			if ws := envs[0].RepeatWarnings; len(ws) != 1 || ws[0] != c.want {
				t.Errorf("repeat_warnings = %q, want the one note %q", ws, c.want)
			}
		})
	}

	// A start added to a task that repeats on its due alone says what the next
	// occurrence gets, too: from here on the series carries both.
	alone := addTask(t, "更新", "--due", "2027-01-20", "--repeat", "monthly")
	if _, stderr := mustSplit(t, "set", alone, "--start", "2027-01-15"); !strings.Contains(stderr, "with start 2027-02-15 00:00 +09:00 and due 2027-02-20 23:59 +09:00") {
		t.Errorf("a start added to a series of dues said:\n%s", stderr)
	}
	// A write that moves neither date owes nothing.
	if stdout, stderr := mustSplit(t, "set", both, "--add-label", "x", "--json"); strings.Contains(stdout, "repeat_warnings") || strings.Contains(stderr, "repeats") {
		t.Errorf("a label spoke about the series:\n%s%s", stdout, stderr)
	}
}

// `rm` names the date the series it ends was counted from.
func TestRmOfASeriesOfStartDatesNamesTheStart(t *testing.T) {
	startBoard(t)
	id := addTask(t, "更新", "--start", "2027-01-20", "--repeat", "monthly")
	want := "repeat: " + id + " carries a series (FREQ=MONTHLY, start 2027-01-20 00:00 +09:00) — removing it ends the series; no next occurrence is minted"
	if out := mustRun(t, "rm", id); !strings.Contains(out, want) {
		t.Errorf("the preview lacks %q:\n%s", want, out)
	}
}

// `add` binds a rule to a start alone, says what the anchor is in `show`, and
// names both flags when neither date is given.
func TestAddRepeatOnAStartAlone(t *testing.T) {
	startBoard(t)
	id := addTask(t, "更新", "--start", "2027-01-20", "--repeat", "monthly")
	if start, due, anchor, rule := shownDates(t, id); start != "2027-01-19T15:00:00Z" || due != "" || anchor != start || rule != "FREQ=MONTHLY" {
		t.Errorf("added: start %q, due %q, anchor %q, rule %q; want the anchor on the start and no due", start, due, anchor, rule)
	}
	if out := mustRun(t, "show", id, "--no-body"); !strings.Contains(out, "FREQ=MONTHLY (since 2027-01-20 00:00 +09:00)") {
		t.Errorf("show does not name the date the series counts from:\n%s", out)
	}
	fe, _, _ := execCLI(t, "", "add", "日付なし", "--repeat", "monthly")
	if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "--repeat needs a --due or a --start") {
		t.Errorf("add with no date = %v, want exit 2 naming both flags", fe)
	}
	if ps := mustRun(t, "lint", "--code", "repeat-invalid"); strings.Contains(ps, id) {
		t.Errorf("lint reads the series of start dates as invalid:\n%s", ps)
	}
}

// A calendar change reads a series of start dates by the START of its days:
// the note names the field, what the bare date reads now, and the write that
// binds the series from the day its start stood on — which runs as printed.
func TestACalendarChangeListsASeriesOfStartDates(t *testing.T) {
	cases := []struct {
		name, declared, to string
		then               []string // one more write, the id put after its verb
		note               string   // whole; <id> is the task
		anchor             string   // the anchor after the printed write
	}{
		{name: "the anchor and the start become a clock", declared: "Asia/Tokyo", to: "America/New_York",
			note: "<id>: its anchor and its start were read in Asia/Tokyo as the start of 2027-01-04 and are 2027-01-03 10:00 -05:00 in America/New_York, " +
				"so the series is a timed one now and a close settles an instant instead of a day; " +
				"to bind it from the day its start stood on: `furrow set <id> --start 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`",
			anchor: "2027-01-04T05:00:00Z"},
		{name: "a day's start on another date", declared: "Pacific/Kiritimati", to: "Pacific/Honolulu",
			note: "<id>: its anchor and its start were read in Pacific/Kiritimati as the start of 2027-01-04 and are the start of 2027-01-03 in Pacific/Honolulu, " +
				"so the series now counts from that day; " +
				"to bind it from the day its start stood on: `furrow set <id> --start 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`",
			anchor: "2027-01-04T10:00:00Z"},
		{name: "a start moved off the rule's days", declared: "Asia/Tokyo", to: "America/New_York", then: []string{"set", "--start", "2027-01-06"},
			note: "<id>: its anchor was read in Asia/Tokyo as the start of 2027-01-04 and is 2027-01-03 10:00 -05:00 in America/New_York, " +
				"so the series is a timed one now and a close settles an instant instead of a day; " +
				"its start was read as the start of 2027-01-06 and is 2027-01-05 10:00 -05:00; " +
				"its start stood on 2027-01-06, which the rule it carries (FREQ=WEEKLY;BYDAY=MO) does not land on, " +
				"so the write that binds a bare date there needs a rule that does: `furrow set <id> --start 2027-01-06 --repeat <rule>`"},
		{name: "a zone that keeps every day's start", declared: "Asia/Tokyo", to: "Asia/Seoul"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			zoneBoard(t)
			mustRun(t, "config", "set", "due.timezone", c.declared)
			id := addTask(t, "chore", "--start", "2027-01-04", "--repeat", "weekly on mon")
			if len(c.then) > 0 {
				mustRun(t, append([]string{c.then[0], id}, c.then[1:]...)...)
			}
			_, stderr := mustSplit(t, "config", "set", "due.timezone", c.to)
			notes := stderrNotes(stderr)
			if c.note == "" {
				if len(notes) != 0 {
					t.Fatalf("notes = %q, want none", notes)
				}
				return
			}
			if want := strings.ReplaceAll(c.note, "<id>", id); len(notes) != 1 || notes[0] != want {
				t.Fatalf("notes = %q\nwant    %q", notes, want)
			}
			printed := printedCommands(notes[0])
			if c.anchor == "" {
				if len(printed) != 0 {
					t.Fatalf("the note prints %q, want a template only", printed)
				}
				return
			}
			if len(printed) != 1 {
				t.Fatalf("the note prints %q, want one command", printed)
			}
			mustRun(t, shellWords(printed[0])[1:]...)
			if start, due, anchor, _ := shownDates(t, id); start != c.anchor || anchor != c.anchor || due != "" {
				t.Errorf("after the printed write: start %q, due %q, anchor %q; want both on %s and no due", start, due, anchor, c.anchor)
			}
		})
	}
}
