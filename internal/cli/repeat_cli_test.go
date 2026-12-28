package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// addedID reads the id out of `add`'s human line, refusing rather than panicking
// when the add did not happen — a test binary that panics takes the whole
// package down with it, and the go-bite gate then cannot judge any test in it.
func addedID(t *testing.T, out string, code int) string {
	t.Helper()
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	f := strings.Fields(out)
	if len(f) < 2 {
		t.Fatalf("unexpected add output: %q", out)
	}
	return f[1]
}

// The close that advances a series has to SAY so. Without the line, the only
// evidence a new task exists is a later read — and the id of the occurrence you
// just created is exactly what a caller wants to act on.
func TestDonePrintsTheSeriesLine(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "水やり", "--due", "2026-03-01", "--repeat", "monthly")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	id := addedID(t, out, code)

	out, code = run(t, "done", id)
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	if !strings.Contains(out, id+"  repeat: next due ") {
		t.Errorf("close said nothing about the series:\n%s", out)
	}
}

func TestDoneJSONCarriesTheRepeatKey(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "水やり", "--due", "2026-03-01", "--repeat", "monthly", "--json")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	var created struct {
		ID           string `json:"id"`
		Repeat       string `json:"repeat"`
		RepeatAnchor string `json:"repeat_anchor"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("add --json: %v\n%s", err, out)
	}
	if created.Repeat != "FREQ=MONTHLY" || created.RepeatAnchor == "" {
		t.Fatalf("add stored %q / %q, want the compiled rule and an anchor", created.Repeat, created.RepeatAnchor)
	}

	out, code = run(t, "done", created.ID, "--json")
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	var envs []struct {
		After struct {
			ID     string `json:"id"`
			Repeat string `json:"repeat"`
		} `json:"after"`
		Repeat *struct {
			Created   *string `json:"occurrence"`
			Due       *string `json:"due"`
			Skipped   int     `json:"lapsed"`
			Completed bool    `json:"completed"`
		} `json:"repeat_report"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("done --json: %v\n%s", err, out)
	}
	if len(envs) != 1 {
		t.Fatalf("%d envelopes, want 1", len(envs))
	}
	e := envs[0]
	if e.Repeat == nil || e.Repeat.Created == nil || e.Repeat.Due == nil {
		t.Fatalf("envelope has no occurrence: %+v", e.Repeat)
	}
	if e.Repeat.Completed {
		t.Error("a live series reported completed")
	}
	if e.After.Repeat != "" {
		t.Errorf("the closed occurrence still carries the rule: %q", e.After.Repeat)
	}

	// The id the envelope names must be a real task carrying the series on.
	out, code = run(t, "show", *e.Repeat.Created, "--no-body", "--json")
	if code != 0 {
		t.Fatalf("show exit %d: %s", code, out)
	}
	if !strings.Contains(out, "FREQ=MONTHLY") {
		t.Errorf("the occurrence does not carry the rule:\n%s", out)
	}
}

// A bare-date close on a later day than its due's settles that day too, so an
// occurrence the rule has on it is neither created nor counted in `skipped` —
// and the receipt said only where the series went next: the weekly due
// 2026-11-10, closed on the 17th, printed `next due 2026-11-24` and nothing
// about the 17th (t-z2qt). Every close runs at 14:00 on the 17th in its
// board's calendar with the viewer at +12:00, and the day must be read in
// that calendar: Tokyo's settled instant (14:59:59Z) is the 18th at +12:00,
// and New York's (04:59:59Z on the 18th) is the 18th in UTC too, so a day
// read in the viewer's zone fails both boards and one read in UTC fails New
// York's.
func TestACloseSaysWhichDayItSettled(t *testing.T) {
	cases := []struct {
		name, zone string
		now        time.Time // 14:00 on 2026-11-17 in the board's calendar
		due        string
		head       string // the receipt up to the new occurrence's id
		tail       string // the receipt after it
		settled    string // the JSON value, verbatim
	}{
		{"a bare-date series closed days late", "Asia/Tokyo", time.Date(2026, 11, 17, 5, 0, 0, 0, time.UTC), "2026-11-10",
			"repeat: next due 2026-11-24 23:59 +09:00", " — settled through 2026-11-17", `"2026-11-17T14:59:59Z"`},
		{"a bare-date series closed days late, west of UTC", "America/New_York", time.Date(2026, 11, 17, 19, 0, 0, 0, time.UTC), "2026-11-10",
			"repeat: next due 2026-11-24 23:59 -05:00", " — settled through 2026-11-17", `"2026-11-18T04:59:59Z"`},
		{"a bare-date series closed on its day", "Asia/Tokyo", time.Date(2026, 11, 17, 5, 0, 0, 0, time.UTC), "2026-11-17",
			"repeat: next due 2026-11-24 23:59 +09:00", "", "null"},
		{"a timed series closed days late", "Asia/Tokyo", time.Date(2026, 11, 17, 5, 0, 0, 0, time.UTC), "2026-11-10T09:00",
			"repeat: next due 2026-11-24 09:00 +09:00", " — 1 occurrence(s) skipped", "null"},
	}
	t.Cleanup(func() { testClock = nil })
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			testClock = instantClock{c.now}
			pinLocalTZ(t, 12*3600) // the viewer, +12:00
			initStore(t)
			mustRun(t, "config", "set", "due.timezone", c.zone)
			human := addTask(t, "wk", "--due", c.due, "--repeat", "weekly")
			machine := addTask(t, "wk", "--due", c.due, "--repeat", "weekly")

			out := mustRun(t, "done", human)
			var line string
			for _, l := range strings.Split(out, "\n") {
				if strings.HasPrefix(l, human+"  repeat:") {
					line = l
				}
			}
			head, tail := human+"  "+c.head+" (", ")"+c.tail
			id := strings.TrimSuffix(strings.TrimPrefix(line, head), tail)
			if !strings.HasPrefix(line, head) || !strings.HasSuffix(line, tail) || !strings.HasPrefix(id, "t-") || strings.ContainsAny(id, " ()") {
				t.Errorf("receipt = %q, want %q<new-id>%q", line, head, tail)
			}

			out = mustRun(t, "done", machine, "--json")
			var envs []struct {
				Repeat map[string]json.RawMessage `json:"repeat_report"`
			}
			if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
				t.Fatalf("done --json: %v\n%s", err, out)
			}
			got, ok := envs[0].Repeat["settled"]
			if !ok {
				t.Fatalf("the repeat report has no `settled` — null is part of its shape:\n%s", out)
			}
			if string(got) != c.settled {
				t.Errorf("settled = %s, want %s", got, c.settled)
			}
		})
	}
}

// A day past 28 is legal, RFC-correct, and almost never what was meant — so it
// is said once, at bind time, on stderr.
func TestAddWarnsAboutASkippingDayOfMonth(t *testing.T) {
	initStore(t)
	out, se, code := runSplit(t, "add", "月末", "--due", "2026-03-31", "--repeat", "monthly on 31")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if !strings.Contains(se, "does not exist in every month") {
		t.Errorf("no note about the skipped months on stderr:\n%s", se)
	}

	out, se, code = runSplit(t, "add", "月末2", "--due", "2026-03-31", "--repeat", "monthly on last")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if strings.Contains(se, "does not exist in every month") {
		t.Errorf("`monthly on last` always lands; it must not be warned about:\n%s", se)
	}
}

// February 29 is the same defect with a four-year feedback loop: the operator
// spells the rule `yearly`, the occurrence is minted silently, and the next
// occurrence is 2032. So it is said at bind time too — with the date, and never
// with the monthly remedy, which is a rule of another frequency.
func TestAddWarnsAboutALeapDayRule(t *testing.T) {
	initStore(t)
	out, se, code := runSplit(t, "add", "うるう", "--due", "2028-02-29", "--repeat", "yearly")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if !strings.Contains(se, "February 29 exists only in leap years") {
		t.Errorf("no note about the skipped years on stderr:\n%s", se)
	}
	if !strings.Contains(se, "the next occurrence is 2032-02-29") {
		t.Errorf("the note does not name the date the rule really lands on:\n%s", se)
	}
	if strings.Contains(se, "on last") || strings.Contains(se, "every month") {
		t.Errorf("a yearly rule was handed the monthly remedy:\n%s", out)
	}

	// The other half of the same question: a yearly rule on any other day past
	// 28 names its month and lands every year, so it stays silent.
	out, code = run(t, "add", "1月末", "--due", "2026-01-31", "--repeat", "yearly")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if strings.Contains(out, "RFC 5545") {
		t.Errorf("`yearly` on January 31 lands every January; it must not be warned about:\n%s", out)
	}
}

// A 5th weekday is the same RFC 5545 skip as day 31 — `monthly on 5th fri`
// lands 4 or 5 times a year — and it bound with no note at all, while `monthly
// on 31` said so. 2027-01-29 is January's 5th Friday.
func TestAddWarnsAboutAFifthWeekday(t *testing.T) {
	initStore(t)
	// skipNote is the note naming RFC 5545; an off-lattice anchor adds its own.
	add := func(title, rule string) (skipNote, stderr, stdout string) {
		t.Helper()
		stdout, se, code := runSplit(t, "add", title, "--due", "2027-01-29", "--repeat", rule, "--json")
		if code != 0 {
			t.Fatalf("add --repeat %q exit %d: %s%s", rule, code, stdout, se)
		}
		var created struct {
			RepeatWarnings []string `json:"repeat_warnings"`
		}
		if err := json.Unmarshal([]byte(stdout), &created); err != nil {
			t.Fatalf("add --json: %v\n%s", err, stdout)
		}
		for _, w := range created.RepeatWarnings {
			if strings.Contains(w, "RFC 5545") {
				return w, se, stdout
			}
		}
		return "", se, stdout
	}

	w, se, stdout := add("第5金曜", "monthly on 5th fri")
	if !strings.HasPrefix(w, "a 5th Friday exists in only 4 or 5 months a year, so the rule skips the months without one") ||
		!strings.HasSuffix(w, "(`… on last fri`) always lands") {
		t.Errorf("`monthly on 5th fri` did not carry the skipped-months note in repeat_warnings:\n%s", stdout)
	}
	if w == "" || !strings.Contains(se, "note: "+w+"\n") {
		t.Errorf("want the same note as `note: <it>` on stderr:\njson: %q\nstderr: %s", w, se)
	}

	if w, _, stdout = add("最後から5番目", "FREQ=MONTHLY;BYDAY=-5FR"); !strings.HasPrefix(w, "a fifth-to-last Friday exists in only 4 or 5 months a year") ||
		!strings.HasSuffix(w, "(`… on 1st fri`) always lands") {
		t.Errorf("a fifth-to-last Friday was not given its own note and the first-Friday remedy:\n%s", stdout)
	}

	// Confined to one month of the year, the rule skips YEARS, and the note
	// names the month and the date it next lands on.
	if w, _, stdout = add("1月の第5金曜", "FREQ=YEARLY;BYMONTH=1;BYDAY=+5FR"); !strings.HasPrefix(w, "January has a 5th Friday only in some years, so the rule skips the years without one") ||
		!strings.Contains(w, "the next occurrence is 2031-01-31") ||
		!strings.HasSuffix(w, "(`… on last fri`, or `BYDAY=-1FR` in a raw line) always lands") {
		t.Errorf("a 5th Friday of January alone did not carry the skipped-years note:\n%s", stdout)
	}
	if w, _, stdout = add("1月の最後から5番目", "FREQ=YEARLY;BYMONTH=1;BYDAY=-5FR"); !strings.HasPrefix(w, "January has a fifth-to-last Friday only in some years") ||
		!strings.HasSuffix(w, "(`… on 1st fri`, or `BYDAY=+1FR` in a raw line) always lands") {
		t.Errorf("a fifth-to-last Friday of January alone did not carry its skipped-years note:\n%s", stdout)
	}

	if _, _, stdout = add("最終金曜", "monthly on last fri"); !strings.Contains(stdout, `"repeat_warnings": []`) {
		t.Errorf("`monthly on last fri` always lands; it must not be warned about:\n%s", stdout)
	}
}

func TestRepeatRefusalsAreExitTwo(t *testing.T) {
	initStore(t)
	cases := []struct {
		name string
		args []string
	}{
		{"--repeat with no --due", []string{"add", "水やり", "--repeat", "weekly"}},
		{"until and for together", []string{"add", "x", "--due", "2026-03-31", "--repeat", "monthly until 2026-12-31 for 3 times"}},
		{"an unknown spelling", []string{"add", "y", "--due", "2026-03-31", "--repeat", "fortnightly"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if out, code := run(t, c.args...); code != 2 {
				t.Errorf("exit %d, want 2:\n%s", code, out)
			}
		})
	}
}

// has:repeat is "the live occurrences on this board": the rule sits on exactly
// one task of a series, so the query cannot return the closed ones.
func TestHasRepeatFindsOnlyTheLiveOccurrence(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "水やり", "--due", "2026-03-01", "--repeat", "monthly")
	id := addedID(t, out, code)
	if _, code := run(t, "done", id); code != 0 {
		t.Fatalf("done: %s", out)
	}

	out, code = run(t, "ls", "-q", "has:repeat", "--json")
	if code != 0 {
		t.Fatalf("ls exit %d: %s", code, out)
	}
	var tasks []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		t.Fatalf("ls --json: %v\n%s", err, out)
	}
	if len(tasks) != 1 {
		t.Fatalf("has:repeat returned %d tasks, want 1 (the live occurrence)", len(tasks))
	}
	if tasks[0].ID == id {
		t.Error("has:repeat returned the CLOSED occurrence; the rule should have moved on")
	}
}

// Refusals the review found missing. Each was a silent accept before.
func TestRepeatRefusalsAddedAfterReview(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "水やり", "--due", "2026-10-01", "--repeat", "monthly")
	id := addedID(t, out, code)

	cases := []struct {
		name string
		args []string
	}{
		{"an empty --repeat, like an empty --due", []string{"add", "z", "--repeat", ""}},
		{"a rule on a task closed at birth", []string{"add", "z", "--lane", "done", "--due", "2026-10-01", "--repeat", "monthly"}},
		{"rebinding and clearing at once", []string{"set", id, "--repeat", "weekly", "--clear-repeat"}},
		{"an empty closing note", []string{"done", id, "--note", ""}},
		{"a sub-daily rule", []string{"add", "z", "--due", "2026-10-01", "--repeat", "FREQ=MINUTELY"}},
		{"a raw rule that already ends itself, plus a count", []string{"add", "z", "--due", "2026-10-01", "--repeat", "FREQ=MONTHLY;COUNT=3 for 5 times"}},
		{"a DTSTART on set", []string{"set", id, "--repeat", "FREQ=DAILY;DTSTART=20200101T000000Z"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if out, code := run(t, c.args...); code != 2 {
				t.Errorf("exit %d, want 2:\n%s", code, out)
			}
		})
	}
}

// A raw RRULE line carries its own terminator; the compiler used to overwrite
// it with the zero value, turning a bounded series into an endless one.
func TestARawRuleKeepsItsOwnTerminator(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "3 回", "--due", "2026-10-01", "--repeat", "FREQ=MONTHLY;COUNT=3", "--json")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if !strings.Contains(out, "FREQ=MONTHLY;COUNT=3") {
		t.Errorf("the stored rule lost its COUNT:\n%s", out)
	}
}

// `set --lane done` closes like `done` does, so it owes the same receipt.
func TestSetToDoneReportsTheSeries(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "水やり", "--due", "2026-10-01", "--repeat", "monthly")
	id := addedID(t, out, code)

	out, code = run(t, "set", id, "--lane", "done")
	if code != 0 {
		t.Fatalf("set exit %d: %s", code, out)
	}
	if !strings.Contains(out, id+"  repeat: next due ") {
		t.Errorf("`set --lane done` advanced the series in silence:\n%s", out)
	}
}

// A close CONSUMES the rule, so the envelope must say the shard changed.
func TestChangedNamesTheRepeatFields(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "水やり", "--due", "2026-10-01", "--repeat", "monthly")
	id := addedID(t, out, code)

	out, code = run(t, "done", id, "--json")
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	var envs []struct {
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("done --json: %v\n%s", err, out)
	}
	joined := strings.Join(envs[0].Changed, ",")
	if !strings.Contains(joined, "repeat") || !strings.Contains(joined, "repeat_anchor") {
		t.Errorf("changed = %v, want it to name repeat and repeat_anchor", envs[0].Changed)
	}
}

// A write that BINDS a rule and CLOSES in one go hands the rule straight to the
// occurrence, so the returned task carries none — the note has to follow it, or
// it is silent exactly when a rule was just bound.
func TestTheBindNoteFollowsTheRuleToTheOccurrence(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "y", "--due", "2026-01-31")
	id := addedID(t, out, code)

	out, se, code := runSplit(t, "set", id, "--lane", "done", "--repeat", "every 3 months")
	if code != 0 {
		t.Fatalf("set exit %d: %s", code, out)
	}
	if !strings.Contains(se, "does not exist in every month") {
		t.Errorf("no bind-time note when the rule was bound and closed at once:\n%s", se)
	}
	// The remedy must not prescribe a different frequency to someone who wrote
	// `every 3 months`.
	if strings.Contains(se, "`monthly on last`") {
		t.Errorf("the note prescribes a monthly rule for an every-3-months one:\n%s", out)
	}
}

// A close CREATES a task. A preview that reports it as a plain lane move hides
// that one is coming.
func TestApplyDryRunSaysItWouldCreateTheNextOccurrence(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "x", "--due", "2026-10-01", "--repeat", "monthly")
	id := addedID(t, out, code)

	out, code = runIn(t, "SetLane-task: "+id+" done\n", "apply", "--on", "merge", "--dry-run")
	if code != 0 {
		t.Fatalf("apply exit %d: %s", code, out)
	}
	if !strings.Contains(out, "would also create the next occurrence") {
		t.Errorf("the preview reported a close as a plain lane move:\n%s", out)
	}
}

// A preview must not promise an occurrence the close refuses to mint. A stored
// rule the close refuses (a hand-edited FREQ=HOURLY) got "would also create
// the next occurrence" while lint called it an error (t-4qy8). The lane move
// itself is still previewed, as for a rule with no due: the dry run does not
// replay the close's refusals, so its exit is not asserted here.
func TestApplyDryRunPromisesNothingForARuleTheCloseRefuses(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "x", "--due", "2026-10-01", "--repeat", "weekly")
	id := addedID(t, out, code)
	path := filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json")
	raw, err := os.ReadFile(path) // #nosec G304 -- a path this test just created
	if err != nil {
		t.Fatal(err)
	}
	planted := strings.Replace(string(raw), `"repeat": "FREQ=WEEKLY"`, `"repeat": "FREQ=HOURLY"`, 1)
	if planted == string(raw) {
		t.Fatalf("no weekly rule to replace in the shard:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _ = runIn(t, "SetLane-task: "+id+" done\n", "apply", "--on", "merge", "--dry-run")
	if !strings.Contains(out, id) {
		t.Fatalf("the dry run previewed nothing for %s:\n%s", id, out)
	}
	if strings.Contains(out, "would also create") {
		t.Errorf("the preview promised an occurrence the close refuses to mint:\n%s", out)
	}
	if fe, _ := runErr(t, "done", id); fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "--clear-repeat") {
		t.Errorf("done = %+v, want the validation refusal naming the remedy", fe)
	}
}

// A DTSTART used to be taken at exit 0 and then dropped by the renderer: the
// task was created carrying a rule the operator did not type. Both spellings are
// refused as a validation error now, and nothing is created.
func TestADtstartIsRefusedAtTheDoor(t *testing.T) {
	initStore(t)
	for _, spec := range []string{
		"FREQ=DAILY;DTSTART=20200101T000000Z",
		"DTSTART:20200101T000000Z\nRRULE:FREQ=DAILY",
	} {
		fe, out := runErr(t, "add", "watering", "--due", "2026-10-01", "--repeat", spec)
		if fe == nil {
			t.Fatalf("--repeat %q was accepted:\n%s", spec, out)
		}
		if fe.Kind != "validation" || !strings.Contains(fe.Msg, "DTSTART") {
			t.Errorf("--repeat %q failed as %+v, want a validation error naming the DTSTART", spec, fe)
		}
	}
	out, code := run(t, "ls", "--json")
	if code != 0 {
		t.Fatalf("ls exit %d: %s", code, out)
	}
	// Not a substring check: every task row carries empty arrays of its own.
	var tasks []struct{}
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		t.Fatalf("ls --json: %v\n%s", err, out)
	}
	if len(tasks) != 0 {
		t.Errorf("a refused add left %d task(s) behind:\n%s", len(tasks), out)
	}
}

// assertRepeatTag checks every row of a human listing: the ids in `tagged` must
// carry the tag, the ids in `plain` must not. Both halves matter — a tag that
// leaked onto every row is as useless as a missing one, and only the pair can
// tell them apart.
func assertRepeatTag(t *testing.T, out string, tagged, plain []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		for _, id := range tagged {
			if strings.Contains(line, id) {
				seen[id] = true
				if !strings.Contains(line, "repeats") {
					t.Errorf("a repeating row carries no tag:\n%s", line)
				}
			}
		}
		for _, id := range plain {
			if strings.Contains(line, id) && strings.Contains(line, "repeats") {
				t.Errorf("a one-off row carries a repeat tag:\n%s", line)
			}
		}
	}
	for _, id := range tagged {
		if !seen[id] {
			t.Errorf("%s never appeared in the listing:\n%s", id, out)
		}
	}
}

// A row whose close MINTS the next occurrence must not render like a one-off.
// The date tag beside it says nothing about recurrence: two rows promised for
// the same day are the same row until one of them is marked.
func TestCLILsShowsRepeat(t *testing.T) {
	initStore(t)
	series := addTask(t, "water the plants", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, 30), "--repeat", "daily")
	dated := addTask(t, "ship the thing", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, 30))
	bare := addTask(t, "no dates at all", "--lane", "ready", "-r", "o/r")

	out, code := run(t, "ls", "-r", "o/r")
	if code != 0 {
		t.Fatalf("ls exit = %d:\n%s", code, out)
	}
	assertRepeatTag(t, out, []string{series}, []string{dated, bare})
}

// `--tree` is the same matched rows regrouped, so it must not be the one view
// where a series disappears.
func TestCLITreeShowsRepeat(t *testing.T) {
	initStore(t)
	epic, code := run(t, "--json", "epic", "add", "ops")
	if code != 0 {
		t.Fatalf("epic add exit = %d:\n%s", code, epic)
	}
	var e struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(epic), &e); err != nil {
		t.Fatalf("parse epic add: %v\n%s", err, epic)
	}
	series := addTask(t, "water the plants", "--lane", "ready", "-r", "o/r", "-e", e.ID, "--due", dayOffset(t, 30), "--repeat", "daily")
	dated := addTask(t, "ship the thing", "--lane", "ready", "-r", "o/r", "-e", e.ID, "--due", dayOffset(t, 30))

	out, code := run(t, "ls", "-r", "o/r", "--tree")
	if code != 0 {
		t.Fatalf("ls --tree exit = %d:\n%s", code, out)
	}
	assertRepeatTag(t, out, []string{series}, []string{dated})

	// The epic's own detail view lists the same members and is a place a close is
	// launched from just as much as the tree is.
	out, code = run(t, "epic", "show", e.ID)
	if code != 0 {
		t.Fatalf("epic show exit = %d:\n%s", code, out)
	}
	assertRepeatTag(t, out, []string{series}, []string{dated})
}

// `next` and `revisit` share one table, and it is the table a session picks work
// off: the row it hands you is the row whose close writes another task.
func TestCLINextAndRevisitShowRepeat(t *testing.T) {
	initStore(t)
	series := addTask(t, "water the plants", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, 30), "--repeat", "daily")
	dated := addTask(t, "ship the thing", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, 30))

	for _, cmd := range []string{"next", "revisit"} {
		out, code := run(t, cmd, "-r", "o/r")
		if code != 0 {
			t.Fatalf("%s exit = %d:\n%s", cmd, code, out)
		}
		assertRepeatTag(t, out, []string{series}, []string{dated})
	}
}

// brief tags ALL THREE task bands, which is wider than the due tag rides: the
// due band is the only surface a date is guaranteed, while a rule has none —
// a chore promised for next month reaches the session only as a `next` row.
func TestCLIBriefBandsShowRepeat(t *testing.T) {
	freezeClock(t)
	initStore(t)
	// The blocker sits in no band of its own: it is named only by the ← edge of
	// the rows that wait on it, which the per-row assert must not read as a row.
	blocker := addTask(t, "upstream answer", "--lane", "waiting", "-r", "o/r")
	lateSeries := addTask(t, "weekly review", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, -1), "--repeat", "weekly")
	lateOnce := addTask(t, "one-off overdue", "--lane", "waiting", "-r", "o/r", "--due", dayOffset(t, -1))
	nextSeries := addTask(t, "water the plants", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, 30), "--repeat", "daily")
	blockedSeries := addTask(t, "monthly rotation", "--lane", "ready", "-r", "o/r", "--due", dayOffset(t, 30), "--repeat", "monthly", "--dep", blocker)
	blockedOnce := addTask(t, "ship the thing", "--lane", "ready", "-r", "o/r", "--dep", blocker)

	out, code := run(t, "brief")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	for _, band := range []string{"due (", "next (", "blocked ("} {
		if !strings.Contains(out, band) {
			t.Fatalf("brief printed no %q band:\n%s", band, out)
		}
	}
	assertRepeatTag(t, out, []string{lateSeries, nextSeries, blockedSeries}, []string{lateOnce, blockedOnce})
}

// The rule sits on exactly one task of a series, so the tag has to move with it:
// a closed occurrence advertising a mint that already happened would be the same
// defect in the other direction.
func TestRepeatTagFollowsTheLiveOccurrence(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "water the plants", "--due", dayOffset(t, 30), "--repeat", "daily")
	closed := addedID(t, out, code)
	if out, code := run(t, "done", closed); code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}

	out, code = run(t, "ls", "--all")
	if code != 0 {
		t.Fatalf("ls exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, closed) {
		t.Fatalf("ls --all must list the closed occurrence:\n%s", out)
	}
	tagged := 0
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "repeats") {
			continue
		}
		tagged++
		if strings.Contains(line, closed) {
			t.Errorf("the closed occurrence still advertises the series:\n%s", line)
		}
	}
	if tagged != 1 {
		t.Errorf("%d rows carry the tag, want exactly the live occurrence:\n%s", tagged, out)
	}
}

// A batch close prints one verb line per task but only as many receipts as
// there were series, so a receipt has to name the occurrence it belongs to.
// Two spent series otherwise render byte-identical lines and the mapping is
// unrecoverable from the text.
func TestABatchCloseNamesTheOccurrenceEachReceiptBelongsTo(t *testing.T) {
	freezeClock(t)
	initStore(t)
	out, code := run(t, "add", "alpha", "--due", "2026-10-01", "--repeat", "daily for 2 times")
	a := addedID(t, out, code)
	out, code = run(t, "add", "beta", "--due", "2026-10-01", "--repeat", "daily for 2 times")
	b := addedID(t, out, code)

	out, code = run(t, "done", a, b)
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	for _, id := range []string{a, b} {
		if !strings.Contains(out, id+"  repeat: next due ") {
			t.Errorf("no receipt naming %s:\n%s", id, out)
		}
	}

	// The occurrences carry the last slot of each series, so closing both in one
	// batch is the case where the two lines say the same words.
	last := liveRepeatIDs(t)
	if len(last) != 2 {
		t.Fatalf("want 2 live occurrences, got %v", last)
	}
	out, code = run(t, append([]string{"done"}, last...)...)
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	for _, id := range last {
		if !strings.Contains(out, id+"  repeat: series complete") {
			t.Errorf("no receipt naming %s:\n%s", id, out)
		}
	}
}

// liveRepeatIDs reads the ids of the occurrences that still carry a rule.
func liveRepeatIDs(t *testing.T) []string {
	t.Helper()
	out, code := run(t, "ls", "-q", "has:repeat", "--json")
	if code != 0 {
		t.Fatalf("ls exit %d: %s", code, out)
	}
	var tasks []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		t.Fatalf("ls --json: %v\n%s", err, out)
	}
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	return ids
}

// The mixed batch is where position — the only mapping an unprefixed receipt
// offered — pointed at the WRONG task: one trailing line under a block whose
// first entry is the task that does not repeat.
func TestAMixedBatchCloseNamesTheRepeatingTask(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "plain")
	plain := addedID(t, out, code)
	out, code = run(t, "add", "chore", "--due", "2026-10-01", "--repeat", "daily")
	rep := addedID(t, out, code)

	out, code = run(t, "done", plain, rep)
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	if !strings.Contains(out, rep+"  repeat: next due ") {
		t.Errorf("the receipt does not name the repeating task %s:\n%s", rep, out)
	}
	if strings.Contains(out, plain+"  repeat:") {
		t.Errorf("a receipt was attached to the task that does not repeat:\n%s", out)
	}
}

// An anchor the rule does not land on is legal and RFC 5545 §3.8.5.3 leaves it
// undefined; furrow's answer is that the anchor stands OUTSIDE the series, so
// `for 3 times` hands out four tasks. The operator cannot see that from the
// shard or from the count, so it is said once, at bind time, on stderr — and
// `set --repeat` binds too.
func TestBindingAnOffLatticeAnchorSaysSo(t *testing.T) {
	initStore(t)
	// 2026-09-18 is a Friday; the rule lands on Mondays.
	out, se, code := runSplit(t, "add", "週次", "--due", "2026-09-18", "--repeat", "weekly on mon for 3 times")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if !strings.Contains(se, "not a date this rule lands on") {
		t.Errorf("no note about the off-lattice anchor on stderr:\n%s", se)
	}
	if !strings.Contains(se, "2026-09-21") {
		t.Errorf("the note does not name the rule's own first date:\n%s", se)
	}

	out, se, code = runSplit(t, "add", "週次2", "--due", "2026-09-21", "--repeat", "weekly on mon for 3 times")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, out)
	}
	if strings.Contains(se, "not a date this rule lands on") {
		t.Errorf("an anchor ON the lattice was warned about:\n%s", se)
	}

	out, code = run(t, "add", "後付け", "--due", "2026-09-18")
	id := addedID(t, out, code)
	out, se, code = runSplit(t, "set", id, "--repeat", "weekly on mon")
	if code != 0 {
		t.Fatalf("set exit %d: %s", code, out)
	}
	if !strings.Contains(se, "not a date this rule lands on") {
		t.Errorf("`set --repeat` bound an off-lattice anchor silently:\n%s", se)
	}
	// This rule carries no COUNT, so there is no n for the anchor to add to.
	for _, clause := range []string{"MORE", "for n times"} {
		if strings.Contains(se, clause) {
			t.Errorf("the note for a rule with no COUNT says %q:\n%s", clause, se)
		}
	}
}

// The LAST occurrence of a bounded series carries its rule like every other
// one, so a preview that tested the field alone promised an occurrence the apply
// then did not create — the preview stating the opposite of the write.
func TestApplyDryRunSaysWhenTheCloseWouldEndTheSeries(t *testing.T) {
	freezeClock(t)
	initStore(t)
	out, code := run(t, "add", "x", "--due", "2026-10-01", "--repeat", "daily for 2 times")
	first := addedID(t, out, code)

	// Closing the first occurrence mints the second, which is the last.
	out, code = run(t, "done", first, "--json")
	if code != 0 {
		t.Fatalf("done exit %d: %s", code, out)
	}
	last := repeatCreated(t, out)

	out, code = runIn(t, "SetLane-task: "+last+" done\n", "apply", "--on", "merge", "--dry-run")
	if code != 0 {
		t.Fatalf("apply exit %d: %s", code, out)
	}
	if strings.Contains(out, "would also create the next occurrence") {
		t.Errorf("the preview promised an occurrence the series has no room for:\n%s", out)
	}
	if !strings.Contains(out, "would complete the series") {
		t.Errorf("the preview did not say the close would end the series:\n%s", out)
	}

	// --json says the same thing, in the shape a machine branches on.
	out, code = runIn(t, "SetLane-task: "+last+" done\n", "apply", "--on", "merge", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("apply --json exit %d: %s", code, out)
	}
	var res struct {
		Outcomes []struct {
			WillRepeat   bool `json:"will_repeat"`
			WillComplete bool `json:"will_complete"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("apply --json: %v\n%s", err, out)
	}
	if len(res.Outcomes) != 1 || res.Outcomes[0].WillRepeat || !res.Outcomes[0].WillComplete {
		t.Errorf("outcomes = %+v, want one {will_repeat:false, will_complete:true}", res.Outcomes)
	}

	// And the real apply agrees with its own preview.
	out, code = runIn(t, "SetLane-task: "+last+" done\n", "apply", "--on", "merge")
	if code != 0 {
		t.Fatalf("apply exit %d: %s", code, out)
	}
	if !strings.Contains(out, "series complete") {
		t.Errorf("the apply did not report the series ending:\n%s", out)
	}
}

// repeatCreated is the occurrence id out of a `done --json` envelope.
func repeatCreated(t *testing.T, out string) string {
	t.Helper()
	var envs []struct {
		Repeat struct {
			Created string `json:"occurrence"`
		} `json:"repeat_report"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("done --json: %v\n%s", err, out)
	}
	if len(envs) != 1 || envs[0].Repeat.Created == "" {
		t.Fatalf("no occurrence in the done envelope:\n%s", out)
	}
	return envs[0].Repeat.Created
}

// The preview of a write that MINTS tasks is the row a close is launched from —
// the case repeatTag exists for. Rendered without the shared row tags, a
// repeating match and a one-off match were the same line, and `--yes` then
// wrote a task the gate never named.
func TestASelectionPreviewTagsTheRowsThatWillMintTasks(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "water the plants", "--due", "2026-10-01", "--repeat", "weekly")
	repeating := addedID(t, out, code)
	out, code = run(t, "add", "ship the thing", "--due", "2026-10-01")
	oneOff := addedID(t, out, code)

	for _, args := range [][]string{
		{"done", "-q", "has:due"},
		{"move", "-q", "has:due", "ready"},
		{"set", "-q", "has:due", "--value", "3"},
	} {
		out, code := run(t, args...)
		if code != 0 {
			t.Fatalf("%v exit %d: %s", args, code, out)
		}
		for _, line := range strings.Split(out, "\n") {
			switch {
			case strings.Contains(line, repeating):
				if !strings.Contains(line, "repeats") {
					t.Errorf("%v previewed the repeating row untagged: %q", args, line)
				}
				if !strings.Contains(line, "due 2026-10-01") {
					t.Errorf("%v previewed the repeating row with no due: %q", args, line)
				}
			case strings.Contains(line, oneOff):
				if strings.Contains(line, "repeats") {
					t.Errorf("%v tagged a one-off row as repeating: %q", args, line)
				}
			}
		}
	}
}

// The bind-time notes are two-sided like every other advisory: a front-end
// reads only stdout on exit 0, so a note said on stderr alone never reached
// it. Each envelope carries its OWN task's notes, verbatim, while stderr still
// says a note shared by several tasks once.
func TestSetRepeatJSONCarriesTheBindWarnings(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "月末", "--due", "2026-03-31")
	onDay := addedID(t, out, code)
	out, code = run(t, "add", "月半ば", "--due", "2026-03-15")
	offDay := addedID(t, out, code)

	stdout, se, code := runSplit(t, "set", onDay, "--repeat", "monthly on 31", "--json")
	if code != 0 {
		t.Fatalf("set exit %d: %s%s", code, stdout, se)
	}
	var one []struct {
		RepeatWarnings []string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &one); err != nil {
		t.Fatalf("set --json: %v\n%s", err, stdout)
	}
	if len(one) != 1 || len(one[0].RepeatWarnings) != 1 || !strings.Contains(one[0].RepeatWarnings[0], "does not exist in every month") {
		t.Fatalf("set --json did not carry the skip note:\n%s", stdout)
	}
	// The envelope carries the bare message; `note: ` is stderr's framing of it.
	if w := one[0].RepeatWarnings[0]; strings.HasPrefix(w, "note:") || !strings.Contains(se, "note: "+w+"\n") {
		t.Errorf("want the bare message in the envelope and `note: <it>` on stderr:\nenvelope: %q\nstderr: %s", w, se)
	}

	// The batch arm: the 15th is off `on 31`'s lattice too, so it carries both
	// notes, and the skip note both tasks share is said on stderr once.
	stdout, se, code = runSplit(t, "set", onDay, offDay, "--repeat", "monthly on 31", "--json")
	if code != 0 {
		t.Fatalf("set exit %d: %s%s", code, stdout, se)
	}
	var many []struct {
		After struct {
			ID string `json:"id"`
		} `json:"after"`
		RepeatWarnings []string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &many); err != nil {
		t.Fatalf("set --json: %v\n%s", err, stdout)
	}
	got := map[string]int{}
	for _, e := range many {
		got[e.After.ID] = len(e.RepeatWarnings)
	}
	if got[onDay] != 1 || got[offDay] != 2 {
		t.Errorf("per-task warning counts = %v, want %s:1 %s:2\n%s", got, onDay, offDay, stdout)
	}
	if n := strings.Count(se, "does not exist in every month"); n != 1 {
		t.Errorf("the shared skip note was said %d times on stderr, want once:\n%s", n, se)
	}

	// A clean rule has nothing to say, so the envelope has no such key.
	stdout, code = run(t, "set", onDay, "--repeat", "monthly on last", "--json")
	if code != 0 {
		t.Fatalf("set exit %d: %s", code, stdout)
	}
	if strings.Contains(stdout, "repeat_warnings") {
		t.Errorf("a clean rule carried repeat_warnings:\n%s", stdout)
	}
}

// A write that binds a rule and closes in one go hands the rule to the
// occurrence, which has no envelope of its own in set's output — so its notes
// ride the closed task's, beside the receipt that names the occurrence.
func TestABindAndCloseCarriesTheWarningsOnTheClosedEnvelope(t *testing.T) {
	initStore(t)
	out, code := run(t, "add", "y", "--due", "2026-01-31")
	id := addedID(t, out, code)

	stdout, se, code := runSplit(t, "set", id, "--lane", "done", "--repeat", "every 3 months", "--json")
	if code != 0 {
		t.Fatalf("set exit %d: %s%s", code, stdout, se)
	}
	var envs []struct {
		After struct {
			ID string `json:"id"`
		} `json:"after"`
		Repeat struct {
			Created string `json:"occurrence"`
		} `json:"repeat_report"`
		RepeatWarnings []string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &envs); err != nil {
		t.Fatalf("set --json: %v\n%s", err, stdout)
	}
	if len(envs) != 1 || envs[0].After.ID != id || envs[0].Repeat.Created == "" {
		t.Fatalf("want one envelope for %s naming its occurrence:\n%s", id, stdout)
	}
	if len(envs[0].RepeatWarnings) != 1 || !strings.Contains(envs[0].RepeatWarnings[0], "does not exist in every month") {
		t.Errorf("the closed task's envelope did not carry the bound rule's note:\n%s", stdout)
	}
}

// `add` has no {before,after,changed} envelope — its JSON is the created task —
// so the notes ride beside the task's own fields, on every add path.
func TestAddRepeatJSONCarriesTheBindWarnings(t *testing.T) {
	initStore(t)
	// 2026-09-15 is a Tuesday; the rule lands on Mondays.
	stdout, se, code := runSplit(t, "add", "隔週", "--due", "2026-09-15", "--repeat", "every 2 weeks on mon", "--json")
	if code != 0 {
		t.Fatalf("add exit %d: %s%s", code, stdout, se)
	}
	var created struct {
		ID             string   `json:"id"`
		RepeatWarnings []string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &created); err != nil {
		t.Fatalf("add --json: %v\n%s", err, stdout)
	}
	if created.ID == "" || len(created.RepeatWarnings) != 1 || !strings.Contains(created.RepeatWarnings[0], "not a date this rule lands on") {
		t.Fatalf("add --json did not carry the off-lattice note:\n%s", stdout)
	}
	if w := created.RepeatWarnings[0]; strings.HasPrefix(w, "note:") || !strings.Contains(se, "note: "+w+"\n") {
		t.Errorf("want the bare message in the JSON and `note: <it>` on stderr:\njson: %q\nstderr: %s", w, se)
	}

	// The leap-day note is the third wording, and bare too.
	stdout, se, code = runSplit(t, "add", "うるう", "--due", "2028-02-29", "--repeat", "yearly", "--json")
	if code != 0 {
		t.Fatalf("add exit %d: %s%s", code, stdout, se)
	}
	var leap struct {
		RepeatWarnings []string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &leap); err != nil {
		t.Fatalf("add --json: %v\n%s", err, stdout)
	}
	if len(leap.RepeatWarnings) != 1 || !strings.HasPrefix(leap.RepeatWarnings[0], "February 29 exists only in leap years") || !strings.Contains(se, "note: "+leap.RepeatWarnings[0]+"\n") {
		t.Errorf("want the bare leap-day message in the JSON and `note: <it>` on stderr:\n%s\nstderr: %s", stdout, se)
	}

	stdout, code = run(t, "add", "隔週2", "--due", "2026-09-21", "--repeat", "every 2 weeks on mon", "--json")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, stdout)
	}
	if !strings.Contains(stdout, `"repeat_warnings": []`) {
		t.Errorf("an anchor ON the lattice: want an empty repeat_warnings:\n%s", stdout)
	}

	// --batch with the shared flags: every task carries the note while stderr
	// says it once.
	stdout, se, code = runSplitIn(t, titleLines(t, "a", "b"), "add", "--batch", "-", "--due", "2026-09-15", "--repeat", "every 2 weeks on mon", "--json")
	if code != 0 {
		t.Fatalf("add --batch - exit %d: %s%s", code, stdout, se)
	}
	var rows []struct {
		RepeatWarnings []string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("add --batch - --json: %v\n%s", err, stdout)
	}
	if len(rows) != 2 || len(rows[0].RepeatWarnings) != 1 || len(rows[1].RepeatWarnings) != 1 {
		t.Errorf("add --batch - --json: want the note on both tasks:\n%s", stdout)
	}
	if n := strings.Count(se, "not a date this rule lands on"); n != 1 {
		t.Errorf("the shared note was said %d times on stderr, want once:\n%s", n, se)
	}

	// --batch: each line's own rule, so only the off-lattice line carries it.
	in := `{"key":"off","title":"off","due":"2026-09-15","repeat":"every 2 weeks on mon"}` + "\n" +
		`{"key":"on","title":"on","due":"2026-09-21","repeat":"every 2 weeks on mon"}` + "\n"
	stdout, se, code = runSplitIn(t, in, "add", "--batch", "-", "--json")
	if code != 0 {
		t.Fatalf("add --batch exit %d: %s%s", code, stdout, se)
	}
	var keyed []struct {
		Key            string    `json:"key"`
		RepeatWarnings *[]string `json:"repeat_warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &keyed); err != nil {
		t.Fatalf("add --batch --json: %v\n%s", err, stdout)
	}
	if len(keyed) != 2 || keyed[0].Key != "off" || keyed[0].RepeatWarnings == nil || len(*keyed[0].RepeatWarnings) != 1 || keyed[1].RepeatWarnings == nil || len(*keyed[1].RepeatWarnings) != 0 {
		t.Errorf("add --batch --json: want the note on the off-lattice line only:\n%s", stdout)
	}
}

// An UNTIL before the due got the text a series of one gets — "no occurrence
// after the first one" — so nothing showed the until was the problem (t-ny6w).
// add and set name it now, both stamps in the board calendar; an until on the
// due's own board day is a series of one and keeps that text, as does a rule
// refused for another reason. A raw DATE until is its board day, as the short
// spelling's is; a raw clock with no Z is read in UTC, so the stamp in the
// refusal is what shows a midnight west of UTC to be the evening before.
func TestAnUntilBeforeTheDueIsNamedAsTheCause(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
	for _, c := range []struct{ rule, want, not string }{
		{"daily until 2026-01-01", "the rule ends (until 2026-01-01 23:59 +09:00) before the series begins (its due, 2027-01-04 23:59 +09:00)", "no occurrence after the first one"},
		{"daily until 2026-12-31", "the rule ends (until 2026-12-31 23:59 +09:00)", "no occurrence after the first one"},
		{"FREQ=DAILY;UNTIL=20260101T000000Z", "the rule ends (until 2026-01-01 09:00 +09:00)", "no occurrence after the first one"},
		{"daily until 2027-01-04", "no occurrence after the first one", "before the series begins"},
		{"daily until 2027-01-04T23:59", "no occurrence after the first one", "before the series begins"},
		{"daily until 2027-01-04T12:00", "no occurrence after the first one", "before the series begins"},
		{"daily until 2027-01-04T08:00", "no occurrence after the first one", "before the series begins"}, // 2027-01-03 in UTC
		{"FREQ=DAILY;UNTIL=20270104", "no occurrence after the first one", "before the series begins"},
		{"FREQ=DAILY;UNTIL=20270103", "the rule ends (until 2027-01-03 23:59 +09:00)", "no occurrence after the first one"},
		{"weekly until 2027-01-08", "no occurrence after the first one", "before the series begins"},
		{"FREQ=DAILY;INTERVAL=20000;UNTIL=20260101T000000Z", "interval", "before the series begins"},
	} {
		fe, _ := runErr(t, "add", "x", "--due", "2027-01-04", "--repeat", c.rule)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, c.want) || strings.Contains(fe.Msg, c.not) {
			t.Errorf("add --repeat %q = %+v, want exit 2 saying %q and not %q", c.rule, fe, c.want, c.not)
		}
	}
	id := addTask(t, "y", "--due", "2027-01-04")
	fe, _ := runErr(t, "set", id, "--repeat", "daily until 2026-01-01")
	if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "before the series begins (its due, 2027-01-04 23:59 +09:00)") {
		t.Errorf("set --repeat with an until before the due = %+v, want exit 2 naming both dates", fe)
	}

	mustRun(t, "config", "set", "due.timezone", "America/New_York")
	for _, c := range []struct{ rule, want string }{
		{"FREQ=DAILY;UNTIL=20270104", "no occurrence after the first one"},
		{"FREQ=DAILY;UNTIL=20270104T000000", "the rule ends (until 2027-01-03 19:00 -05:00) before the series begins (its due, 2027-01-04 23:59 -05:00)"},
	} {
		fe, _ = runErr(t, "add", "z", "--due", "2027-01-04", "--repeat", c.rule)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("add --repeat %q in New York = %+v, want exit 2 saying %q", c.rule, fe, c.want)
		}
	}
}

// A raw UNTIL that is a bare DATE is the short spelling's `until <date>`: the
// board's whole day. The library reads one as UTC midnight, and the series
// ended a day short in Tokyo and in UTC and two days short in New York, where
// a rule until the day after its due was refused as having nothing left. An
// UNTIL with a clock is an instant, and stays one.
func TestARawDateUntilEndsWithItsDay(t *testing.T) {
	// series binds the rule on the 5th and closes it until it completes.
	series := func(t *testing.T, rule string, loc *time.Location) string {
		t.Helper()
		id := addTask(t, rule, "--due", "2027-01-05", "--repeat", rule)
		dates := []string{"2027-01-05"}
		for len(dates) < 10 {
			var envs []struct {
				Repeat struct {
					Occurrence *string `json:"occurrence"`
					Due        *string `json:"due"`
					Completed  bool    `json:"completed"`
				} `json:"repeat_report"`
			}
			out := mustRun(t, "done", id, "--json")
			if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
				t.Fatalf("done --json: %v\n%s", err, out)
			}
			r := envs[0].Repeat
			if r.Completed {
				break
			}
			if r.Occurrence == nil || r.Due == nil {
				t.Fatalf("no occurrence and not completed:\n%s", out)
			}
			id = *r.Occurrence
			at, err := time.Parse(time.RFC3339, *r.Due)
			if err != nil {
				t.Fatal(err)
			}
			dates = append(dates, at.In(loc).Format("2006-01-02"))
		}
		return strings.Join(dates, " ")
	}
	const through8 = "2027-01-05 2027-01-06 2027-01-07 2027-01-08"
	for _, c := range []struct{ zone, withClock string }{
		{"America/New_York", "2027-01-05 2027-01-06 2027-01-07"},
		{"Asia/Tokyo", through8},
		{"UTC", through8},
	} {
		t.Run(c.zone, func(t *testing.T) {
			loc, err := time.LoadLocation(c.zone)
			if err != nil {
				t.Skipf("no tzdata for %s: %v", c.zone, err)
			}
			initStore(t)
			mustRun(t, "config", "set", "due.timezone", c.zone)
			for _, r := range []struct{ rule, want string }{
				{"daily until 2027-01-08", through8},
				{"FREQ=DAILY;UNTIL=20270108", through8},
				{"rrule:until=20270108;freq=daily", through8},
				{"FREQ=DAILY;UNTIL=20270106", "2027-01-05 2027-01-06"},
				{"FREQ=DAILY;UNTIL=20270108T235959", c.withClock},
				{"FREQ=DAILY;UNTIL=20270108T235959Z", c.withClock},
			} {
				if got := series(t, r.rule, loc); got != r.want {
					t.Errorf("%q runs %s, want %s", r.rule, got, r.want)
				}
			}
		})
	}
}

// The library keeps the last of a part written twice and reads INTERVAL=0 as no
// INTERVAL, so each of these stored a rule nobody typed, at exit 0 — the first
// an endless one.
func TestARawRuleTheLibraryWouldRewriteIsExitTwo(t *testing.T) {
	initStore(t)
	for _, c := range []struct{ rule, want string }{
		{"FREQ=DAILY;COUNT=2;COUNT=0", "COUNT is written twice"},
		{"FREQ=DAILY;FREQ=WEEKLY", "FREQ is written twice"},
		{"FREQ=DAILY;INTERVAL=2;INTERVAL=3", "INTERVAL is written twice"},
		{"FREQ=DAILY;UNTIL=20270108;UNTIL=20270109", "UNTIL is written twice"},
		{"rrule:freq=weekly;byday=mo;byday=tu", "BYDAY is written twice"},
		{"FREQ=DAILY;INTERVAL=0", `the interval in "FREQ=DAILY;INTERVAL=0" must be a positive whole number`},
		{"every 0 days", `the interval in "every 0 days" must be a positive whole number`},
		{"rrule:count=0;freq=daily", `the count in "rrule:count=0;freq=daily" must be a positive whole number`},
	} {
		fe, _ := runErr(t, "add", "x", "--due", "2027-01-05", "--repeat", c.rule)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("add --repeat %q = %+v, want exit 2 saying %q", c.rule, fe, c.want)
		}
	}
}

// One mistake in a typed rule reads as one sentence, whichever spelling made it,
// and never as a stored rule's or in Go's words. An INTERVAL past the ceiling in
// a raw line went on to the expansion, which said `stored recurrence rule`; a
// negative one in the short spelling was an unknown spelling; a number past an
// int was the library's `strconv.Atoi: … value out of range` (t-ha50).
func TestATypedRulesNumberIsRefusedInOneSentence(t *testing.T) {
	initStore(t)
	const big = "99999999999999999999"
	for _, c := range []struct{ rule, want string }{
		{"FREQ=DAILY;INTERVAL=10001", `the interval in "FREQ=DAILY;INTERVAL=10001" must be at most 10000`},
		{"every 10001 days", `the interval in "every 10001 days" must be at most 10000`},
		{"FREQ=DAILY;INTERVAL=" + big, `the interval in "FREQ=DAILY;INTERVAL=` + big + `" must be at most 10000`},
		{"every " + big + " days", `the interval in "every ` + big + ` days" must be at most 10000`},
		{"FREQ=DAILY;INTERVAL=-1", `the interval in "FREQ=DAILY;INTERVAL=-1" must be a positive whole number`},
		{"every -1 days", `the interval in "every -1 days" must be a positive whole number`},
		{"FREQ=DAILY;INTERVAL=two", `the interval in "FREQ=DAILY;INTERVAL=two" must be a positive whole number`},
		{"FREQ=DAILY;COUNT=" + big, `the count in "FREQ=DAILY;COUNT=` + big + `" must be at most 9223372036854775807`},
		{"daily for " + big + " times", `the count in "daily for ` + big + ` times" must be at most 9223372036854775807`},
		{"FREQ=DAILY;COUNT=-1", `the count in "FREQ=DAILY;COUNT=-1" must be a positive whole number`},
		{"daily for -1 times", `the count in "daily for -1 times" must be a positive whole number`},
		{"FREQ=MONTHLY;BYMONTHDAY=two", `the BYMONTHDAY in "FREQ=MONTHLY;BYMONTHDAY=two" must be a whole number from 1 to 31 or from -1 to -31, or several with commas between them`},
		{"rrule:freq=monthly;bysetpos=x", `the BYSETPOS in "rrule:freq=monthly;bysetpos=x" must be a whole number from 1 to 366 or from -1 to -366, or several with commas between them`},
		{"FREQ=MONTHLY;BYDAY=" + big + "FR", `the BYDAY in "FREQ=MONTHLY;BYDAY=` + big + `FR" must be a weekday (MO, TU, WE, TH, FR, SA, SU), alone or after a whole number from 1 to 53 or from -1 to -53 (2TU, -1FR), or several with commas between them`},
		{"FREQ=MONTHLY;UNTIL=two", `the UNTIL in "FREQ=MONTHLY;UNTIL=two" must be a date that exists, as YYYYMMDD (the whole day), or an instant in UTC, as YYYYMMDDTHHMMSSZ`},
		{"FREQ=WEEKLY;WKST=xx", `the WKST in "FREQ=WEEKLY;WKST=xx" must be a weekday (MO, TU, WE, TH, FR, SA, SU)`},
	} {
		fe, _ := runErr(t, "add", "x", "--due", "2027-01-05", "--repeat", c.rule)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, c.want) {
			t.Errorf("add --repeat %q = %+v, want exit 2 saying %q", c.rule, fe, c.want)
			continue
		}
		for _, not := range []string{"stored", "strconv", "unknown recurrence spelling"} {
			if strings.Contains(fe.Msg, not) {
				t.Errorf("add --repeat %q says %q: %s", c.rule, not, fe.Msg)
			}
		}
	}
}

// A day counted from the end is missing from the same months and years as its
// twin counted from the start, and so are the year's own 366th day, 53rd week
// and 53rd weekday. Each bound with no note.
//
// A list of days is missing only where all of them are. The note read the
// first one past the 28th, so `BYMONTHDAY=15,31` and the raw spelling of a
// month's last day (`28,29,30,31;BYSETPOS=-1`) were told they skip months.
//
// A BYSETPOS needs that many of the list's days, in the year when the rule is
// YEARLY. The note did not count them: every December 31 was told it skips
// months, and `1,31;BYSETPOS=2` skipped five of them without a word.
func TestAddWarnsAboutEveryDaySomePeriodsLack(t *testing.T) {
	initStore(t)
	for _, c := range []struct{ due, rule, says, remedy string }{
		{"2027-01-01", "FREQ=MONTHLY;BYMONTHDAY=-31", "day -31, counted from the end of the month, does not exist in every month, so the rule skips those months", "(`… on 1`, or `BYMONTHDAY=1` in a raw line) always lands"},
		{"2027-01-02", "FREQ=MONTHLY;BYMONTHDAY=-30", "day -30, counted from the end of the month, does not exist in every month", "(`… on 1`, or `BYMONTHDAY=1` in a raw line) always lands"},
		{"2028-02-01", "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-29", "day -29 of February, counted from its end, exists only in leap years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-02-01", "(`BYMONTH=2;BYMONTHDAY=1`) lands every year"},
		{"2028-12-31", "FREQ=YEARLY;BYYEARDAY=366", "day 366 of the year exists only in leap years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-12-31", "(`BYYEARDAY=-1`) lands every year"},
		{"2028-01-01", "FREQ=YEARLY;BYYEARDAY=-366", "day -366, counted from the end of the year, exists only in leap years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-01-01", "(`BYYEARDAY=1`) lands every year"},
		{"2026-12-28", "FREQ=YEARLY;BYWEEKNO=53;BYDAY=MO", "week 53 exists only in some years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-12-27", "(`BYWEEKNO=-1`) lands every year"},
		{"2026-01-02", "FREQ=YEARLY;BYWEEKNO=-53;BYDAY=FR", "week -53, counted from the end of the year, exists only in some years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-01-02", "(`BYWEEKNO=1`) lands every year"},
		{"2029-12-31", "FREQ=YEARLY;BYDAY=53MO", "a year has a 53rd Monday only in some years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2035-12-31", "(`BYDAY=-1MO`) lands every year"},
		{"2027-01-01", "FREQ=YEARLY;BYDAY=-53FR", "a year has a 53rd-to-last Friday only in some years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-01-02", "(`BYDAY=+1FR`) lands every year"},
		{"2027-01-30", "FREQ=MONTHLY;BYMONTHDAY=31,30", "day 30 does not exist in every month, so the rule skips those months", "(`… on last`) always lands"},
		{"2027-01-31", "FREQ=MONTHLY;BYMONTHDAY=1,31;BYSETPOS=2", "day 31 does not exist in every month, so the rule skips those months", "(`… on last`) always lands"},
		{"2028-03-29", "FREQ=YEARLY;BYMONTH=2,3;BYMONTHDAY=29;BYSETPOS=2", "February 29 exists only in leap years, so the rule skips the years without one (RFC 5545) — the next occurrence is 2032-03-29", "(`BYMONTH=2;BYMONTHDAY=-1`), lands every year"},
	} {
		_, stderr := mustSplit(t, "add", c.rule, "--due", c.due, "--repeat", c.rule)
		if !strings.Contains(stderr, "note: "+c.says) || !strings.Contains(stderr, c.remedy+"\n") {
			t.Errorf("add --repeat %q said:\n%swant a note saying %q and ending in %q", c.rule, stderr, c.says, c.remedy)
		}
	}
	for _, rule := range []string{
		"FREQ=MONTHLY;BYMONTHDAY=-28", "FREQ=YEARLY;BYYEARDAY=-365", "FREQ=YEARLY;BYYEARDAY=1,366", "FREQ=YEARLY;BYWEEKNO=52", "FREQ=YEARLY;BYDAY=52MO",
		"FREQ=MONTHLY;BYMONTHDAY=28,29,30,31;BYSETPOS=-1", "FREQ=MONTHLY;BYMONTHDAY=30,-1", "FREQ=MONTHLY;BYMONTHDAY=15,31", "FREQ=MONTHLY;BYMONTHDAY=1,-31",
		"FREQ=YEARLY;BYMONTHDAY=31;BYSETPOS=-1", "FREQ=MONTHLY;BYMONTHDAY=1,31;BYSETPOS=1",
	} {
		if _, stderr := mustSplit(t, "add", rule, "--due", "2027-01-05", "--repeat", rule); strings.Contains(stderr, "RFC 5545") {
			t.Errorf("%q lands in every month or year, and add said:\n%s", rule, stderr)
		}
	}
}
