package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
)

// zoneBoard is a fresh board on a machine whose zone is +09:00, read at a
// stopped clock well before every date these tests bind.
func zoneBoard(t *testing.T) {
	t.Helper()
	testClock = instantClock{time.Date(2026, 11, 29, 3, 0, 0, 0, time.UTC)}
	t.Cleanup(func() { testClock = nil })
	pinLocalTZ(t, 9*3600)
	initStore(t)
}

// stderrNotes is the `note:` lines of a stderr capture, prefix dropped.
func stderrNotes(stderr string) []string {
	var notes []string
	for _, l := range strings.Split(stderr, "\n") {
		if n, ok := strings.CutPrefix(l, "note: "); ok {
			notes = append(notes, n)
		}
	}
	return notes
}

// Declaring a zone moved no stored instant, so a series bound on a bare date
// under the old calendar came back as a timed one — `show` printed `since
// 2027-01-04 09:59 -05:00`, a close settled that instant instead of a day —
// and the write said nothing while lint went quiet. `config set` now names
// each such series, the old and the new reading of its anchor, and the write
// that binds it on a bare date again where the bind door would take it. The
// rows that list nothing are the boundary: only a day's end that stops being
// one is reported.
func TestAZoneChangeListsTheSeriesItTurnsTimed(t *testing.T) {
	const undeclared = "the board declared no [due].timezone, so another machine may have read it differently"
	cases := []struct {
		name     string
		declared string // the zone the series is bound under; "" = the machine's (+09:00)
		due      string
		rule     string
		then     []string // one more write to the task before the change, id appended after "set"/"done"
		key, to  string
		want     []string // each must be in the one note; <id> is the live occurrence
		not      []string
		none     bool
	}{
		{name: "undeclared to another zone", due: "2027-01-04", rule: "weekly on mon", key: "due.timezone", to: "America/New_York",
			want: []string{
				"<id> was bound on a bare date and is now a timed series",
				"which this machine's zone read as the end of 2027-01-04 (" + undeclared + ") and America/New_York reads as 2027-01-04 09:59 -05:00",
				"so a close settles that instant instead of a day; to bind it on a bare date again, from the day its due stood on: `furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`",
			}, not: []string{"COUNT"}},
		{name: "declared to another zone", declared: "Asia/Tokyo", due: "2027-01-04", rule: "weekly on mon", key: "due.timezone", to: "America/New_York",
			want: []string{"which Asia/Tokyo read as the end of 2027-01-04 and America/New_York reads as 2027-01-04 09:59 -05:00, so"},
			not:  []string{"this machine's zone"}},
		{name: "a declaration dropped", declared: "America/New_York", due: "2027-01-04", rule: "weekly on mon", key: "due.timezone", to: "",
			want: []string{"which America/New_York read as the end of 2027-01-04 and this machine's zone reads as 2027-01-05 13:59 +09:00 (the board declares no [due].timezone now, so another machine may read it differently)",
				"`furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`"}},
		{name: "a counted rule", due: "2027-01-04", rule: "weekly on mon for 5 times", key: "due.timezone", to: "America/New_York",
			want: []string{"`furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;COUNT=5;BYDAY=MO'` (its COUNT starts over from that date)"}},
		{name: "a series that has advanced names its due's day", due: "2027-01-04", rule: "weekly on mon", then: []string{"done"}, key: "due.timezone", to: "America/New_York",
			want: []string{"read as the end of 2027-01-04 (", "from the day its due stood on: `furrow set <id> --due 2027-01-11 --repeat 'FREQ=WEEKLY;BYDAY=MO'`"}},
		{name: "a rule with nothing left after that day", due: "2027-01-04", rule: "weekly on mon until 2027-01-11", then: []string{"done"}, key: "due.timezone", to: "America/New_York",
			want: []string{"<id> was bound on a bare date and is now a timed series",
				"; no rebind from the day its due stood on (2027-01-11) is offered: that rule has no occurrence after the first one"},
			not: []string{"furrow set"}},
		{name: "a due moved off the rule's days", due: "2027-01-04", rule: "weekly on mon", then: []string{"set", "--due", "2027-01-06"}, key: "due.timezone", to: "America/New_York",
			want: []string{"; its due stood on 2027-01-06, which the rule it carries (FREQ=WEEKLY;BYDAY=MO) does not land on, so the write that binds a bare date there needs a rule that does: `furrow set <id> --due 2027-01-06 --repeat <rule>`"},
			not:  []string{"--repeat 'FREQ"}},

		{name: "undeclared to the machine's own zone", due: "2027-01-04", rule: "weekly on mon", key: "due.timezone", to: "Asia/Tokyo", none: true},
		{name: "a zone that keeps the day's end", declared: "Asia/Tokyo", due: "2027-01-04", rule: "weekly on mon", key: "due.timezone", to: "Asia/Seoul", none: true},
		{name: "a timed series", due: "2027-01-04T21:00", rule: "weekly on mon", key: "due.timezone", to: "America/New_York", none: true},
		{name: "a timed series the new zone reads as a day's end", declared: "America/New_York", due: "2027-01-04T09:59:59", rule: "weekly on mon", key: "due.timezone", to: "Asia/Tokyo", none: true},
		{name: "another key", due: "2027-01-04", rule: "weekly on mon", key: "lanes.default", to: "ready", none: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			zoneBoard(t)
			if c.declared != "" {
				mustRun(t, "config", "set", "due.timezone", c.declared)
			}
			id := addTask(t, "chore", "--due", c.due, "--repeat", c.rule)
			if len(c.then) > 0 {
				// The note re-dating prints is not this test's subject.
				mustRun(t, append([]string{c.then[0], id}, c.then[1:]...)...)
				if ids := liveRepeatIDs(t); len(ids) != 1 {
					t.Fatalf("live occurrences = %v, want one", ids)
				} else {
					id = ids[0]
				}
			}

			_, stderr := mustSplit(t, "config", "set", c.key, c.to)
			notes := stderrNotes(stderr)
			if c.none {
				if len(notes) != 0 {
					t.Errorf("this write turns no bare-date series timed and must say nothing:\n%s", stderr)
				}
				return
			}
			if len(notes) != 1 {
				t.Fatalf("notes = %d, want the one series named once:\n%s", len(notes), stderr)
			}
			for _, w := range c.want {
				if w = strings.ReplaceAll(w, "<id>", id); !strings.Contains(notes[0], w) {
					t.Errorf("the note lacks %q:\n%s", w, notes[0])
				}
			}
			for _, n := range c.not {
				if strings.Contains(notes[0], n) {
					t.Errorf("the note must not carry %q:\n%s", n, notes[0])
				}
			}
		})
	}
}

// The remedy has to work, not only be printed: run as printed, it leaves the
// series a bare-date one in the new calendar — `show` reads a day's end again
// and the next close hands out a day's end, where before the rebind it read
// 09:59.
func TestTheRebindAZoneChangePrintsRestoresTheBareDate(t *testing.T) {
	zoneBoard(t)
	id := addTask(t, "chore", "--due", "2027-01-04", "--repeat", "weekly on mon")
	_, stderr := mustSplit(t, "config", "set", "due.timezone", "America/New_York")
	if show := mustRun(t, "show", id, "--no-body"); !strings.Contains(show, "(since 2027-01-04 09:59 -05:00)") {
		t.Fatalf("the declaration should leave the stored anchor reading 09:59 in New York:\n%s", show)
	}

	_, rest, found := strings.Cut(stderr, "`furrow ")
	command, _, closed := strings.Cut(rest, "`")
	if !found || !closed {
		t.Fatalf("no command in the note:\n%s", stderr)
	}
	args := strings.Fields(command)
	for i := range args {
		args[i] = strings.Trim(args[i], "'")
	}
	mustRun(t, args...)

	show := mustRun(t, "show", id, "--no-body")
	for _, want := range []string{"repeat:   FREQ=WEEKLY;BYDAY=MO (since 2027-01-04 23:59 -05:00)", "due:      2027-01-04 23:59 -05:00"} {
		if !strings.Contains(show, want) {
			t.Errorf("after `%s`, show lacks %q:\n%s", command, want, show)
		}
	}
	if out := mustRun(t, "done", id); !strings.Contains(out, "repeat: next due 2027-01-11 23:59 -05:00") {
		t.Errorf("the rebound series must hand out the next day's end:\n%s", out)
	}
	// A day's end under New York now, which is what moving the zone away reports.
	if _, stderr := mustSplit(t, "config", "set", "due.timezone", "Asia/Tokyo"); !strings.Contains(stderr, "which America/New_York read as the end of 2027-01-04 and Asia/Tokyo reads as 2027-01-05 13:59 +09:00") {
		t.Errorf("the rebound series must read as a bare date under New York:\n%s", stderr)
	}
}

// --json carries the same messages under `repeat_warnings` — strings, as the
// task writes carry theirs, one per series — and the key is absent whenever
// there is nothing to say: a no-op set (nothing was written), and a key that
// is not the calendar.
func TestConfigSetJSONCarriesTheSeriesAZoneChangeTurnsTimed(t *testing.T) {
	zoneBoard(t)
	first := addTask(t, "a", "--due", "2027-01-04", "--repeat", "weekly on mon")
	second := addTask(t, "b", "--due", "2027-02-15", "--repeat", "monthly on 15")
	addTask(t, "timed", "--due", "2027-01-04T21:00", "--repeat", "daily")
	addTask(t, "one-off", "--due", "2027-01-04")

	edit := func(args ...string) (map[string]json.RawMessage, []string, []string) {
		t.Helper()
		stdout, stderr := mustSplit(t, append([]string{"--json", "config", "set"}, args...)...)
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
			t.Fatalf("config set --json: %v\n%s", err, stdout)
		}
		var warns []string
		if w, ok := raw["repeat_warnings"]; ok {
			if err := json.Unmarshal(w, &warns); err != nil {
				t.Fatalf("repeat_warnings is not an array of strings: %v\n%s", err, w)
			}
		}
		return raw, warns, stderrNotes(stderr)
	}

	_, warns, notes := edit("due.timezone", "America/New_York")
	if len(warns) != 2 || !strings.HasPrefix(warns[0], first+" was bound on a bare date") || !strings.HasPrefix(warns[1], second+" was bound on a bare date") {
		t.Fatalf("repeat_warnings = %q, want the two bare-date series in board order", warns)
	}
	if !strings.Contains(warns[1], "`furrow set "+second+" --due 2027-02-15 --repeat 'FREQ=MONTHLY;BYMONTHDAY=15'`") {
		t.Errorf("the second series' message lacks its own rebind:\n%s", warns[1])
	}
	if strings.Join(notes, "\n") != strings.Join(warns, "\n") {
		t.Errorf("stderr must say exactly the messages the envelope carries:\nstderr %q\njson   %q", notes, warns)
	}

	raw, _, notes := edit("due.timezone", "America/New_York")
	if _, ok := raw["repeat_warnings"]; ok || len(notes) != 0 || string(raw["changed"]) != "[]" {
		t.Errorf("a no-op set wrote nothing and must warn about nothing: %s / %q", raw, notes)
	}
	raw, _, notes = edit("lanes.default", "ready")
	if _, ok := raw["repeat_warnings"]; ok || len(notes) != 0 {
		t.Errorf("a key that is not the calendar never carries the key: %s / %q", raw, notes)
	}
}

// `config set` is the one write that works on a board whose tasks this binary
// cannot read, so the calendar change still lands there — and says the list
// could not be made, rather than passing for a change that turned nothing.
func TestAZoneChangeOnAnUnreadableBoardSaysTheListIsMissing(t *testing.T) {
	zoneBoard(t)
	id := addTask(t, "chore", "--due", "2027-01-04", "--repeat", "weekly on mon")
	shard := filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json")
	if err := os.WriteFile(shard, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr := mustSplit(t, "config", "set", "due.timezone", "America/New_York")
	notes := stderrNotes(stderr)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "the board's tasks could not be read (") || !strings.Contains(notes[0], "are not listed") {
		t.Errorf("notes = %q, want the one saying the series could not be listed", notes)
	}
	if !strings.Contains(readBoardConfig(t), `timezone = "America/New_York"`) {
		t.Error("the write itself must still land")
	}
}

// The remedy lint prints is the write that re-reads every date, so its message
// says what that write reports.
func TestRepeatNoTimezoneSaysWhatTheDeclarationLists(t *testing.T) {
	zoneBoard(t)
	addTask(t, "chore", "--due", "2027-01-04", "--repeat", "weekly on mon")
	out, _ := run(t, "lint")
	for _, want := range []string{
		"repeat-no-timezone",
		"declare the calendar with `furrow config set due.timezone <IANA zone>` — it rewrites no task, and lists each bare-date series the declared zone turns into a timed one",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lint lacks %q:\n%s", want, out)
		}
	}
}
