package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// t-cgpc (fourth drill run, reschedule #2 / #6 / #8 / #21): four facts the
// help did not state. Each case measures the fact first, then asserts the
// help now states it.

// reschedule #6: a bare datetime is read in the board's [due].timezone; the
// stored instant is UTC and `ls --json` / `show --json` print it that way.
func TestSetHelpNamesTheZoneABareDueIsReadIn(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
	id := addTask(t, "load-in", "--due", "2026-03-02T16:00")
	var rows []struct {
		Due string `json:"due"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id)), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("show: %v", err)
	}
	if rows[0].Due != "2026-03-02T07:00:00Z" {
		t.Errorf("due = %q, want 16:00 JST stored as 07:00Z", rows[0].Due)
	}
	if help, _ := run(t, "set", "--help"); !strings.Contains(help, "read in the board's [due].timezone") {
		t.Errorf("set --help does not say which zone a bare --due is read in")
	}
}

// reschedule #8: --repeat alone re-binds the rule to the due the task already
// carries — the anchor stays, the rule changes.
func TestSetRepeatAloneReanchorsToTheExistingDue(t *testing.T) {
	initStore(t)
	id := addTask(t, "tally", "--due", "2026-03-02", "--repeat", "weekly")
	mustRun(t, "set", id, "--repeat", "every 2 weeks")
	var rows []struct {
		Repeat       string `json:"repeat"`
		RepeatAnchor string `json:"repeat_anchor"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id)), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("show: %v", err)
	}
	if !strings.Contains(rows[0].Repeat, "INTERVAL=2") || !endOfLocalDay(t, rows[0].RepeatAnchor, 2026, 3, 2) {
		t.Errorf("repeat %q anchor %q, want the new rule bound to the existing due", rows[0].Repeat, rows[0].RepeatAnchor)
	}
	if help, _ := run(t, "set", "--help"); !strings.Contains(help, "--repeat alone re-anchors the rule to the due the task already carries") {
		t.Errorf("set --help does not say what --repeat alone does")
	}
}

// reschedule #2, as v11 answers it: with no --lane, ls lists every lane's open
// tasks — the parked lanes included, the closed ones behind --all — and the
// help says so.
func TestLsHelpSaysWhatTheDefaultLists(t *testing.T) {
	initStore(t)
	shipped := addTask(t, "shipped")
	mustRun(t, "done", shipped)
	addTask(t, "parked", "--lane", "icebox")
	lanesOf := func(args ...string) string {
		t.Helper()
		var rows []struct {
			Lane string `json:"lane"`
		}
		if err := json.Unmarshal([]byte(mustRun(t, append([]string{"--json", "ls"}, args...)...)), &rows); err != nil {
			t.Fatal(err)
		}
		var lanes []string
		for _, r := range rows {
			lanes = append(lanes, r.Lane)
		}
		slices.Sort(lanes)
		return strings.Join(lanes, ",")
	}
	if got := lanesOf(); got != "icebox" {
		t.Errorf("bare ls = %q, want the icebox row alone", got)
	}
	if got := lanesOf("--all"); got != "done,icebox" {
		t.Errorf("ls --all = %q, want the done row and the icebox row", got)
	}
	if help, _ := run(t, "ls", "--help"); !strings.Contains(help, "the parked lanes included") || !strings.Contains(help, "--all adds the closed tasks") {
		t.Errorf("ls --help does not say what the default lists")
	}
}

// reschedule #21: `lint --json` is ONE top-level array of findings on stdout,
// with the exit-2 envelope on stderr beside it when an error is among them.
func TestLintHelpNamesTheJSONShape(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "lint.severity.due-overdue", "error")
	addTask(t, "late", "--due", "2000-01-01")
	fe, stdout, _ := execCLI(t, "", "--json", "lint")
	var findings []struct {
		Severity string `json:"severity"`
		Code     string `json:"code"`
		ID       string `json:"id"`
		Message  string `json:"message"`
	}
	if err := json.Unmarshal([]byte(stdout), &findings); err != nil {
		t.Fatalf("stdout is not one array: %v\n%s", err, stdout)
	}
	overdue := 0
	for _, f := range findings {
		if f.Code == "due-overdue" && f.Severity == "error" && f.ID != "" && f.Message != "" {
			overdue++
		}
	}
	// The harness captures the envelope as the structured error the binary
	// prints to stderr; stdout must still be the whole array.
	if fe == nil || exitOf(fe) != 2 || overdue != 1 {
		t.Errorf("error %+v, %d due-overdue finding(s) — want exit 2 and one finding in the stdout array", fe, overdue)
	}
	if help, _ := run(t, "lint", "--help"); !strings.Contains(help, "ONE top-level array of {severity, code, id, message}") {
		t.Errorf("lint --help does not name the --json shape")
	}
}
