package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// zoneBoard is a fresh board on a machine whose zone is +09:00 and named TST,
// read at a stopped clock well before every date these tests bind.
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

// zoneSeries is one series and the history it has when the calendar changes.
type zoneSeries struct {
	due, rule string    // rule "" adds a one-off
	then      []string  // one more write at the board's first clock, the id put after its verb
	closeAt   time.Time // or a close at this instant, which hands the series on
}

// under builds the series on a fresh zoneBoard that declares zone ("" = none,
// read in the machine's) and returns its live occurrence.
func (s zoneSeries) under(t *testing.T, zone string) string {
	t.Helper()
	zoneBoard(t)
	if zone != "" {
		mustRun(t, "config", "set", "due.timezone", zone)
	}
	args := []string{"chore", "--due", s.due}
	if s.rule != "" {
		args = append(args, "--repeat", s.rule)
	}
	id := addTask(t, args...)
	switch {
	case len(s.then) > 0:
		mustRun(t, append([]string{s.then[0], id}, s.then[1:]...)...)
	case !s.closeAt.IsZero():
		testClock = instantClock{s.closeAt}
		mustRun(t, "done", id)
	default:
		return id
	}
	ids := liveRepeatIDs(t)
	if len(ids) != 1 {
		t.Fatalf("live occurrences = %v, want one", ids)
	}
	return ids[0]
}

// A calendar change moved no stored instant, so the bare dates an operator
// reads off a series moved instead, and the write said nothing while lint went
// quiet: an anchor that came back as a clock ran the series as a timed one, and
// a due that came back on the next day had its on-time close settle that day
// and lose one. `config set` names each series with a bare date that moved —
// anchor, due or both, what each reads now — and the write that puts it back.
// The day's end is the zone's own (America/Nuuk's 2027-03-27 ends at
// 22:59:59), on both sides of the change.
func TestACalendarChangeListsTheSeriesWhoseDatesMove(t *testing.T) {
	const (
		timed  = ", so the series is a timed one now and a close settles an instant instead of a day"
		hedge  = "no series is listed, which is this machine's reading only: the board declared no [due].timezone, so its 1 repeating task(s) were read here in this machine's zone (TST), and a series bound from a machine in another zone cannot be told from here — `furrow show <id>` prints what "
		unzone = "the board declares no [due].timezone now, so its 1 repeating task(s) are read in the zone of whichever machine runs furrow (this one's is TST), and `furrow lint` errors repeat-no-timezone until one is declared"
	)
	weekly := zoneSeries{due: "2027-01-04", rule: "weekly on mon"}
	cases := []struct {
		name     string
		declared string // "" = none: the machine's zone, TST
		series   zoneSeries
		key, to  string
		exact    string   // the series' note, whole; <id> is the live occurrence
		want     []string // or parts of it
		not      []string
		tail     string // a last note that is about no one series
	}{
		{name: "undeclared to another zone", series: weekly, key: "due.timezone", to: "America/New_York",
			exact: "<id>: its anchor and its due were read in this machine's zone, TST, as the end of 2027-01-04 and are 2027-01-04 09:59 -05:00 in America/New_York" + timed +
				"; to bind it from the day its due stood on: `furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`"},
		{name: "declared to another zone", declared: "Asia/Tokyo", series: weekly, key: "due.timezone", to: "America/New_York",
			want: []string{"were read in Asia/Tokyo as the end of 2027-01-04 and are 2027-01-04 09:59 -05:00 in America/New_York" + timed},
			not:  []string{"this machine's zone"}},
		{name: "a declaration dropped", declared: "America/New_York", series: weekly, key: "due.timezone", to: "",
			want: []string{"were read in America/New_York as the end of 2027-01-04 and are 2027-01-05 13:59 +09:00 in this machine's zone, TST" + timed,
				"`furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`"},
			tail: unzone},
		{name: "a declaration dropped on a machine in the declared zone", declared: "Asia/Tokyo", series: weekly, key: "due.timezone", to: "", tail: unzone},
		{name: "a counted rule", series: zoneSeries{due: "2027-01-04", rule: "weekly on mon for 5 times"}, key: "due.timezone", to: "America/New_York",
			want: []string{"`furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;COUNT=5;BYDAY=MO'` (its COUNT starts over from that date)"}},
		{name: "a series that has advanced", series: zoneSeries{due: "2027-01-04", rule: "weekly on mon", then: []string{"done"}}, key: "due.timezone", to: "America/New_York",
			exact: "<id>: its anchor was read in this machine's zone, TST, as the end of 2027-01-04 and is 2027-01-04 09:59 -05:00 in America/New_York" + timed +
				"; its due was read as the end of 2027-01-11 and is 2027-01-11 09:59 -05:00; to bind it from the day its due stood on: `furrow set <id> --due 2027-01-11 --repeat 'FREQ=WEEKLY;BYDAY=MO'`"},
		{name: "a rule with nothing left after that day", series: zoneSeries{due: "2027-01-04", rule: "weekly on mon until 2027-01-11", then: []string{"done"}}, key: "due.timezone", to: "America/New_York",
			want: []string{"; no rebind from the day its due stood on (2027-01-11) is offered: that rule has no occurrence after the first one"},
			not:  []string{"furrow set"}},
		{name: "a due moved off the rule's days", series: zoneSeries{due: "2027-01-04", rule: "weekly on mon", then: []string{"set", "--due", "2027-01-06"}}, key: "due.timezone", to: "America/New_York",
			want: []string{"; its due stood on 2027-01-06, which the rule it carries (FREQ=WEEKLY;BYDAY=MO) does not land on, so the write that binds a bare date there needs a rule that does: `furrow set <id> --due 2027-01-06 --repeat <rule>`"},
			not:  []string{"--repeat 'FREQ"}},
		{name: "only the due moves", declared: "UTC", series: zoneSeries{due: "2027-01-04", rule: "daily", closeAt: time.Date(2027, 7, 9, 12, 0, 0, 0, time.UTC)}, key: "due.timezone", to: "Europe/London",
			exact: "<id>: its due was read in UTC as the end of 2027-07-10 and is 2027-07-11 00:59 +01:00 in Europe/London, so a close would settle 2027-07-11 instead (its anchor did not move); to put the due back on its day: `furrow set <id> --due 2027-07-10`"},
		{name: "only a due off the series moves", declared: "UTC", series: zoneSeries{due: "2027-01-04", rule: "weekly on mon", then: []string{"set", "--due", "2027-07-07"}}, key: "due.timezone", to: "Europe/London",
			exact: "<id>: its due was read in UTC as the end of 2027-07-07 and is 2027-07-08 00:59 +01:00 in Europe/London, so a close would settle 2027-07-08 instead (its anchor did not move); `furrow set <id> --due 2027-07-07` puts the due back on that day, which is not one the series lands on, as before"},
		{name: "a day's end on another date", declared: "Pacific/Kiritimati", series: weekly, key: "due.timezone", to: "Pacific/Honolulu",
			exact: "<id>: its anchor and its due were read in Pacific/Kiritimati as the end of 2027-01-04 and are the end of 2027-01-03 in Pacific/Honolulu, so the series now counts from that day; to bind it from the day its due stood on: `furrow set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'`"},
		{name: "a day the old zone ends early", declared: "America/Nuuk", series: zoneSeries{due: "2027-03-27", rule: "daily"}, key: "due.timezone", to: "UTC",
			want: []string{"its anchor and its due were read in America/Nuuk as the end of 2027-03-27 and are 2027-03-28 00:59 +00:00 in UTC" + timed,
				"`furrow set <id> --due 2027-03-27 --repeat 'FREQ=DAILY'`"}},

		{name: "a day the new zone ends early", declared: "Atlantic/Cape_Verde", series: zoneSeries{due: "2027-03-27", rule: "daily"}, key: "due.timezone", to: "America/Nuuk"},
		{name: "a zone that keeps every day's end", declared: "Asia/Tokyo", series: weekly, key: "due.timezone", to: "Asia/Seoul"},
		{name: "a timed series the new zone reads as a day's end", declared: "America/New_York", series: zoneSeries{due: "2027-01-04T09:59:59", rule: "weekly on mon"}, key: "due.timezone", to: "Asia/Tokyo"},
		{name: "another key", series: weekly, key: "lanes.default", to: "ready"},
		{name: "no series on the board", series: zoneSeries{due: "2027-01-04"}, key: "due.timezone", to: "America/New_York"},
		{name: "undeclared to the machine's own zone", series: weekly, key: "due.timezone", to: "Asia/Tokyo", tail: hedge + "Asia/Tokyo reads"},
		{name: "undeclared with a timed series", series: zoneSeries{due: "2027-01-04T21:00", rule: "weekly on mon"}, key: "due.timezone", to: "America/New_York", tail: hedge + "America/New_York reads"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := c.series.under(t, c.declared)
			_, stderr := mustSplit(t, "config", "set", c.key, c.to)
			notes := stderrNotes(stderr)
			listed := c.exact != "" || len(c.want) > 0
			n := 0
			if listed {
				n++
			}
			if c.tail != "" {
				n++
			}
			if len(notes) != n {
				t.Fatalf("notes = %d, want %d:\n%s", len(notes), n, stderr)
			}
			if c.tail != "" && notes[n-1] != c.tail {
				t.Errorf("the last note:\n got %s\nwant %s", notes[n-1], c.tail)
			}
			if !listed {
				return
			}
			if want := strings.ReplaceAll(c.exact, "<id>", id); c.exact != "" && notes[0] != want {
				t.Errorf("the series' note:\n got %s\nwant %s", notes[0], want)
			}
			for _, w := range c.want {
				if w = strings.ReplaceAll(w, "<id>", id); !strings.Contains(notes[0], w) {
					t.Errorf("the note lacks %q:\n%s", w, notes[0])
				}
			}
			for _, x := range c.not {
				if strings.Contains(notes[0], x) {
					t.Errorf("the note must not carry %q:\n%s", x, notes[0])
				}
			}
		})
	}
}

// seriesLines is what `show` reads off a series: its rule with the anchor,
// and its due.
func seriesLines(t *testing.T, id string) string {
	t.Helper()
	var keep []string
	for _, l := range strings.Split(mustRun(t, "show", id, "--no-body"), "\n") {
		if strings.HasPrefix(l, "repeat:") || strings.HasPrefix(l, "due:") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// nextDues closes the series n times and returns the due each close mints.
func nextDues(t *testing.T, id string, n int) []string {
	t.Helper()
	var dues []string
	for i := 0; i < n; i++ {
		out := mustRun(t, "done", id, "--json")
		var envs []struct {
			Repeat struct {
				Created string `json:"occurrence"`
				Due     string `json:"due"`
			} `json:"repeat_report"`
		}
		if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 || envs[0].Repeat.Created == "" {
			t.Fatalf("done --json minted nothing: %v\n%s", err, out)
		}
		dues = append(dues, envs[0].Repeat.Due)
		id = envs[0].Repeat.Created
	}
	return dues
}

// Every write a note prints has to work, not only be printed: run as printed,
// it leaves the series where a board that declared the new zone from the start
// has it — the same anchor and due on `show`, and the same days from the next
// three closes. `--due` alone where only the due moved (the anchor, and with
// it a COUNT, is untouched), the rule bound again where the anchor did.
func TestTheWriteACalendarChangePrintsPutsTheSeriesBack(t *testing.T) {
	cases := []struct {
		name, old, new string
		series         zoneSeries
		command        string
	}{
		{"the anchor reads as a clock", "", "America/New_York", zoneSeries{due: "2027-01-04", rule: "weekly on mon"},
			"set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'"},
		{"the anchor reads as another day's end", "Pacific/Kiritimati", "Pacific/Honolulu", zoneSeries{due: "2027-01-04", rule: "weekly on mon"},
			"set <id> --due 2027-01-04 --repeat 'FREQ=WEEKLY;BYDAY=MO'"},
		{"the anchor's day ended early", "America/Nuuk", "UTC", zoneSeries{due: "2027-03-27", rule: "daily"},
			"set <id> --due 2027-03-27 --repeat 'FREQ=DAILY'"},
		{"only the due moved", "UTC", "Europe/London", zoneSeries{due: "2027-01-04", rule: "daily", closeAt: time.Date(2027, 7, 9, 12, 0, 0, 0, time.UTC)},
			"set <id> --due 2027-07-10"},
		{"only a due off the series moved", "UTC", "Europe/London", zoneSeries{due: "2027-01-04", rule: "weekly on mon", then: []string{"set", "--due", "2027-07-07"}},
			"set <id> --due 2027-07-07"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ref := c.series.under(t, c.new)
			wantShow, wantDues := seriesLines(t, ref), nextDues(t, ref, 3)

			id := c.series.under(t, c.old)
			_, stderr := mustSplit(t, "config", "set", "due.timezone", c.new)
			_, rest, found := strings.Cut(stderr, "`furrow ")
			command, _, closed := strings.Cut(rest, "`")
			if !found || !closed {
				t.Fatalf("no command in the note:\n%s", stderr)
			}
			if want := strings.ReplaceAll(c.command, "<id>", id); command != want {
				t.Fatalf("command = %q, want %q", command, want)
			}
			if seriesLines(t, id) == wantShow {
				t.Fatalf("the calendar change should have moved what show reads:\n%s", wantShow)
			}
			args := strings.Fields(command)
			for i := range args {
				args[i] = strings.Trim(args[i], "'")
			}
			mustRun(t, args...)

			if got := seriesLines(t, id); got != wantShow {
				t.Errorf("after `furrow %s`, show reads\n%s\nand a board that declared %s from the start reads\n%s", command, got, c.new, wantShow)
			}
			if got := nextDues(t, id, 3); strings.Join(got, " ") != strings.Join(wantDues, " ") {
				t.Errorf("after `furrow %s`, the next closes mint %v; a board that declared %s from the start mints %v", command, got, c.new, wantDues)
			}
		})
	}
}

// `config set` is the one write an older-layout board takes from this binary,
// so the calendar changes there — but the series it moves are tasks, and that
// board's tasks are not read (schema-upgrade-required). The one note says the
// list is missing and why, and the reason names `furrow upgrade`; it prints no
// task write, which that board would refuse.
func TestACalendarChangeOnAnOlderLayoutSaysTheSeriesAreNotListed(t *testing.T) {
	zoneBoard(t)
	id := addTask(t, "chore", "--due", "2027-01-04", "--repeat", "weekly on mon")
	meta := filepath.Join(os.Getenv(app.EnvDir), "meta.json")
	raw, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	older := strings.Replace(string(raw), fmt.Sprintf(`"schema_version": %d`, core.SchemaVersion), fmt.Sprintf(`"schema_version": %d`, core.SchemaVersion-1), 1)
	if older == string(raw) {
		t.Fatalf("meta.json does not carry the binary's layout version:\n%s", raw)
	}
	if err := os.WriteFile(meta, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if fe, _ := runErr(t, "set", id, "--due", "2027-01-04"); fe == nil || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Fatalf("a task write on the older layout = %+v, want schema-upgrade-required", fe)
	}

	_, stderr := mustSplit(t, "config", "set", "due.timezone", "America/New_York")
	notes := stderrNotes(stderr)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "the board's tasks could not be read (") ||
		!strings.Contains(notes[0], "run `furrow upgrade`") || !strings.Contains(notes[0], "are not listed") ||
		strings.Contains(notes[0], "furrow set") || strings.Contains(notes[0], id) {
		t.Errorf("notes = %q, want the one note that the series are not listed, naming `furrow upgrade`, and no task write", notes)
	}
	if !strings.Contains(readBoardConfig(t), `timezone = "America/New_York"`) {
		t.Error("the config write itself must still land")
	}
}

// --json carries the same messages under `repeat_warnings` — strings, as the
// task writes carry theirs — the two lines about what this machine cannot
// tell included, and the key is absent whenever there is nothing to say: a
// no-op set (nothing was written), and a key that is not the calendar.
func TestConfigSetJSONCarriesWhatACalendarChangeMoved(t *testing.T) {
	zoneBoard(t)
	first := addTask(t, "a", "--due", "2027-01-04", "--repeat", "weekly on mon")
	second := addTask(t, "b", "--due", "2027-02-15", "--repeat", "monthly on 15")
	addTask(t, "timed", "--due", "2027-01-04T21:00", "--repeat", "daily")
	addTask(t, "one-off", "--due", "2027-01-04")

	edit := func(args ...string) (map[string]json.RawMessage, []string) {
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
		if notes := stderrNotes(stderr); strings.Join(notes, "\n") != strings.Join(warns, "\n") {
			t.Errorf("stderr must say exactly the messages the envelope carries:\nstderr %q\njson   %q", notes, warns)
		}
		return raw, warns
	}

	_, warns := edit("due.timezone", "America/New_York")
	if len(warns) != 2 || !strings.HasPrefix(warns[0], first+": its anchor and its due were read in this machine's zone, TST,") || !strings.HasPrefix(warns[1], second+": its anchor and its due were read in") {
		t.Fatalf("repeat_warnings = %q, want the two series whose dates moved, in board order", warns)
	}
	if !strings.Contains(warns[1], "`furrow set "+second+" --due 2027-02-15 --repeat 'FREQ=MONTHLY;BYMONTHDAY=15'`") {
		t.Errorf("the second series' message lacks its own rebind:\n%s", warns[1])
	}

	raw, warns := edit("due.timezone", "America/New_York")
	if _, ok := raw["repeat_warnings"]; ok || len(warns) != 0 || string(raw["changed"]) != "[]" {
		t.Errorf("a no-op set wrote nothing and must warn about nothing: %s", raw)
	}
	if raw, _ = edit("lanes.default", "ready"); raw["repeat_warnings"] != nil {
		t.Errorf("a key that is not the calendar never carries the key: %s", raw)
	}

	// New York reads none of the three as a bare date, so dropping it moves
	// none — and still leaves them read per machine.
	if _, warns = edit("due.timezone", ""); len(warns) != 1 || !strings.HasPrefix(warns[0], "the board declares no [due].timezone now, so its 3 repeating task(s) are read in the zone of whichever machine runs furrow (this one's is TST)") {
		t.Errorf("repeat_warnings after dropping the declaration = %q, want the one line", warns)
	}
	if _, warns = edit("due.timezone", "Asia/Tokyo"); len(warns) != 1 || !strings.HasPrefix(warns[0], "no series is listed, which is this machine's reading only: ") || !strings.Contains(warns[0], "its 3 repeating task(s) were read here in this machine's zone (TST)") {
		t.Errorf("repeat_warnings after declaring the machine's own zone = %q, want the one hedge", warns)
	}
}

// `config set` is the one write that works on a board whose tasks this binary
// cannot read, so the calendar change still lands there — and says the list
// could not be made, rather than passing for a change that moved nothing.
func TestACalendarChangeOnAnUnreadableBoardSaysTheListIsMissing(t *testing.T) {
	zoneBoard(t)
	id := addTask(t, "chore", "--due", "2027-01-04", "--repeat", "weekly on mon")
	shard := filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json")
	if err := os.WriteFile(shard, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr := mustSplit(t, "config", "set", "due.timezone", "America/New_York")
	notes := stderrNotes(stderr)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "the board's tasks could not be read (") || !strings.Contains(notes[0], "so the series whose dates this calendar change moves are not listed") {
		t.Errorf("notes = %q, want the one saying the series could not be listed", notes)
	}
	if !strings.Contains(readBoardConfig(t), `timezone = "America/New_York"`) {
		t.Error("the write itself must still land")
	}
}

// The remedy lint prints is the write that re-reads every date, so its message
// says what that write lists and what it cannot tell.
func TestRepeatNoTimezoneSaysWhatTheDeclarationLists(t *testing.T) {
	zoneBoard(t)
	addTask(t, "chore", "--due", "2027-01-04", "--repeat", "weekly on mon")
	out, _ := run(t, "lint")
	for _, want := range []string{
		"repeat-no-timezone",
		"declare the calendar with `furrow config set due.timezone <IANA zone>` — it rewrites no task, and lists the series whose dates the declared zone moves as this machine read them (one bound from a machine in another zone it cannot tell)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lint lacks %q:\n%s", want, out)
		}
	}
}
