package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// startInstant reads a task's stored start back through show --json; zero when
// the task has none.
func startInstant(t *testing.T, id string) time.Time {
	t.Helper()
	var task struct {
		Start *time.Time `json:"start"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id)), &task); err != nil {
		t.Fatal(err)
	}
	if task.Start == nil {
		return time.Time{}
	}
	return *task.Start
}

// --start is written by add, by a batch line and by set, removed by
// --clear-start, and each one binds a bare day to its first instant in the
// board's calendar — whatever zone the viewer sits in.
func TestCLIStartIsWrittenAndCleared(t *testing.T) {
	initCalendarBoard(t) // the board +09:00, the viewer +12:00
	want := time.Date(2030, 9, 19, 15, 0, 0, 0, time.UTC)

	id := addTask(t, "added", "--start", "2030-09-20", "--due", "2030-09-21")
	if got := startInstant(t, id); !got.Equal(want) {
		t.Errorf("add --start = %s, want %s", got, want)
	}

	plan := writeBodyFile(t, "plan.ndjson", `{"title": "its own", "start": "2030-09-20"}`+"\n"+`{"title": "the flag's"}`+"\n")
	var rows []struct {
		ID    string     `json:"id"`
		Start *time.Time `json:"start"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "add", "--batch", plan, "--start", "2030-01-01")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Start == nil || !rows[0].Start.Equal(want) || rows[1].Start == nil || rows[1].Start.Equal(want) {
		t.Errorf("add --batch: %+v; want the line's own start, and the shared flag's where a line has none", rows)
	}

	bare := addTask(t, "set later")
	if out := mustRun(t, "set", bare, "--start", "2030-09-20"); !strings.Contains(out, "start 2030-09-20 00:00") {
		t.Errorf("set must echo the start it bound, in the board's calendar:\n%s", out)
	}
	if got := startInstant(t, bare); !got.Equal(want) {
		t.Errorf("set --start = %s, want %s", got, want)
	}
	var envs []struct {
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "set", bare, "--clear-start")), &envs); err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || strings.Join(envs[0].Changed, ",") != "start" {
		t.Errorf("--clear-start: changed = %+v, want [start]", envs)
	}
	if got := startInstant(t, bare); !got.IsZero() {
		t.Errorf("after --clear-start the task still starts at %s", got)
	}
}

func TestCLIStartRefusals(t *testing.T) {
	initStore(t)
	id := addTask(t, "report", "--start", "2030-09-20", "--due", "2030-09-21")
	plan := writeBodyFile(t, "plan.ndjson", `{"title": "empty", "start": ""}`+"\n")
	// Only the middle line is crossed: the line before it must not be written.
	crossed := writeBodyFile(t, "crossed.ndjson", `{"key": "a", "title": "first"}`+"\n"+
		`{"title": "crossed", "start": "2030-09-22", "due": "2030-09-21", "deps": ["a"]}`+"\n"+`{"title": "last"}`+"\n")
	before := shardSnapshot(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "x", "--start", ""}, "--start"},
		{[]string{"add", "x", "--start", "soon"}, "--start"},
		{[]string{"add", "x", "--start", "2030-09-22", "--due", "2030-09-21"}, "is after due"},
		{[]string{"add", "--batch", plan}, `"start" is empty`},
		{[]string{"add", "--batch", crossed}, `--batch line 2 ("crossed"): start `},
		{[]string{"set", id, "--start", ""}, "--clear-start"},
		{[]string{"set", id, "--start", "2030-09-22"}, "--start <date> --due <date>"},
		{[]string{"set", id, "--due", "2030-09-19"}, "--start <date> --due <date>"},
		{[]string{"set", id, "--due-shift", "-1w"}, "--start <date> --due <date>"},
		{[]string{"set", id, "--start", "2030-09-20", "--clear-start"}, "clear-start"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("%v = %v, want exit 2 saying %q", c.args, fe, c.want)
		}
	}
	after := shardSnapshot(t)
	if len(after) != len(before) {
		t.Errorf("a refused write added a shard: %d, want %d", len(after), len(before))
	}
	for path, want := range before {
		if after[path] != want {
			t.Errorf("a refused write changed %s:\n%s", path, after[path])
		}
	}
}

// A start a second after its due is refused with both dates to the second: to
// the minute, the two read the same, `start 2027-01-10 00:00 -05:00 is after
// due 2027-01-10 00:00 -05:00` (t-ha50). Dates with no seconds keep the minute.
func TestCLIStartAfterDuePrintsTheSecondsThatTellThemApart(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "America/New_York")
	for _, c := range []struct {
		start, due, want string
	}{
		{"2027-01-10T05:00:01Z", "2027-01-10T00:00:00-05:00", "start 2027-01-10 00:00:01 -05:00 is after due 2027-01-10 00:00:00 -05:00"},
		{"2027-01-10T00:00:30-05:00", "2027-01-10T00:00:00-05:00", "start 2027-01-10 00:00:30 -05:00 is after due 2027-01-10 00:00:00 -05:00"},
		{"2027-01-10T00:01", "2027-01-10T00:00", "start 2027-01-10 00:01 -05:00 is after due 2027-01-10 00:00 -05:00"},
	} {
		fe, _ := runErr(t, "add", "x", "--start", c.start, "--due", c.due)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("add --start %s --due %s = %v, want exit 2 saying %q", c.start, c.due, fe, c.want)
		}
	}
}

// Dates less than a second apart are one instant on disk, so a start behind its
// due by a fraction alone lands. It was refused, with two dates that read the
// same to the second (t-s000).
func TestCLIStartAndDueAreComparedAsTheyAreStored(t *testing.T) {
	initStore(t)
	const due = "2027-01-10T05:00:00Z"
	for _, start := range []string{"2027-01-10T05:00:00.5Z", "2027-01-10T05:00:00.999999999Z", due} {
		id := addTask(t, "from "+start, "--start", start, "--due", due)
		mustRun(t, "set", id, "--start", start)
		for _, field := range []string{"start", "due"} {
			if out := mustRun(t, "--json", "show", id); !strings.Contains(out, `"`+field+`": "`+due+`"`) {
				t.Errorf("--start %s --due %s: %s is not stored as %s:\n%s", start, due, field, due, out)
			}
		}
	}
	fe, _ := runErr(t, "add", "x", "--start", "2027-01-10T05:00:01.2Z", "--due", "2027-01-10T05:00:00.9Z")
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "is after due") {
		t.Errorf("a start that is a second later as stored = %v, want exit 2", fe)
	}
}

// A row and `show` print the start in the board's calendar, before the due, and
// show says when the date is what holds the task.
func TestCLIStartIsPrinted(t *testing.T) {
	initCalendarBoard(t)
	held := addTask(t, "held", "--lane", "ready", "--start", "2130-09-20", "--due", "2130-09-21")
	begun := addTask(t, "begun early", "--lane", "in-progress", "--start", "2130-09-20")

	const row = "start 2130-09-20 00:00  due 2130-09-21 23:59"
	for _, args := range [][]string{{"ls"}, {"ls", "--tree"}, {"set", "-q", "id:" + held, "--value", "3"}} {
		if out := mustRun(t, args...); !strings.Contains(out, row) {
			t.Errorf("%v must print %q:\n%s", args, row, out)
		}
	}
	const line = "start:    2130-09-20 00:00 +09:00"
	if out := mustRun(t, "show", held); !strings.Contains(out, line+"  (not yet)\ndue: ") {
		t.Errorf("show must print the start before the due, and that it holds the task:\n%s", out)
	}
	if out := mustRun(t, "show", begun); !strings.Contains(out, line+"\n") {
		t.Errorf("in-progress ignores the start, so show must not mark it:\n%s", out)
	}
}

// next and brief leave a task out until its start and say on stderr how many
// they left out; the read the note names lists them.
func TestCLINextAndBriefCountWhatAStartHoldsBack(t *testing.T) {
	initStore(t)
	free := addTask(t, "free", "--lane", "ready")
	const says = "note: 1 task(s) held back by a start date still ahead — furrow ls -q 'start:>+0d'\n"
	for _, cmd := range []string{"next", "brief"} {
		if _, stderr := mustSplit(t, cmd); strings.Contains(stderr, "start date") {
			t.Errorf("%s: nothing is held back, so nothing is to be said:\n%s", cmd, stderr)
		}
	}
	held := addTask(t, "held", "--lane", "ready", "--start", "2130-09-20")
	addTask(t, "in another lane", "--lane", "backlog", "--start", "2130-09-20")
	for _, args := range [][]string{{"next"}, {"next", "--json"}, {"next", "-n1"}, {"brief"}, {"brief", "--json"}} {
		stdout, stderr := mustSplit(t, args...)
		if strings.Contains(stdout, held) || !strings.Contains(stdout, free) {
			t.Errorf("%v must list %s and not %s:\n%s", args, free, held, stdout)
		}
		if !strings.Contains(stderr, says) {
			t.Errorf("%v must say %q:\n%s", args, says, stderr)
		}
	}
	if out := mustRun(t, "ls", "-q", "start:>+0d"); !strings.Contains(out, held) || strings.Contains(out, free) {
		t.Errorf("the read the note names must list the dated tasks:\n%s", out)
	}
}
