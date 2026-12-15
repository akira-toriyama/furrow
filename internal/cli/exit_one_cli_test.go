package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// Exit 1 is "the command ran and the answer is negative"; exit 2 is "refused,
// fix it and run it again". lint and apply used to answer both with exit 2 and
// kind validation, so a gate could not tell a board with errors from a typo'd
// --code, nor a bad footer from a bad call of apply (t-fy67).
func TestLintErrorsAreExitOneUnderTheirOwnKind(t *testing.T) {
	initStore(t)
	addTask(t, "overdue", "--due", "2020-01-02")
	mustRun(t, "config", "set", "lint.severity.due-overdue", "error")

	fe, stdout := runErr(t, "--json", "lint")
	if fe == nil || fe.Code != 1 || fe.Kind != core.KindLintErrors || fe.Retryable {
		t.Fatalf("a board with a lint error want exit 1 kind lint-errors, got %+v", fe)
	}
	var findings []core.Problem
	if err := json.Unmarshal([]byte(stdout), &findings); err != nil || len(findings) == 0 {
		t.Errorf("the findings stay on stdout beside the verdict: %v\n%s", err, stdout)
	}

	// A lint that did not run is still a refusal, with what to fix.
	for _, args := range [][]string{
		{"lint", "--code", "no-such-code"},
		{"lint", "--exclude-code", "no-such-code"},
		{"lint", "--severity", "bogus"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || len(fe.Candidates) == 0 {
			t.Errorf("%v want exit 2 kind validation with candidates, got %+v", args, fe)
		}
	}

	// The filter drives the verdict: with the error filtered out, exit 0.
	if fe, _ := runErr(t, "lint", "--exclude-code", "due-overdue"); fe != nil {
		t.Errorf("lint with its one error excluded should exit 0, got %+v", fe)
	}
}

func TestApplyFailedIsExitOneWhateverTheReason(t *testing.T) {
	initStore(t)
	good := addTask(t, "good")
	other := addTask(t, "other")

	type outcome struct {
		ID         string   `json:"id"`
		Action     string   `json:"action"`
		Kind       string   `json:"kind"`
		Message    string   `json:"message"`
		Code       int      `json:"exit"`
		Candidates []string `json:"candidates"`
	}
	apply := func(text string, args ...string) (*core.Error, []outcome) {
		t.Helper()
		fe, stdout := runErrIn(t, text, append([]string{"--json", "apply", "--on", "merge"}, args...)...)
		var report struct {
			Outcomes []outcome `json:"outcomes"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("apply --json must print the report whatever the verdict: %v\n%s", err, stdout)
		}
		return fe, report.Outcomes
	}
	failed := func(os []outcome) (codes []int, kinds []string) {
		for _, o := range os {
			if o.Action == "error" {
				codes, kinds = append(codes, o.Code), append(kinds, o.Kind)
				if o.Message == "" {
					t.Errorf("a failed directive must carry its message: %+v", o)
				}
			}
		}
		return codes, kinds
	}

	// A missing id was exit 1 and an unknown lane exit 2; together they took
	// the worse number. Each is now exit 1, kind apply-failed, alone or mixed,
	// in the dry run as in the apply — and the outcome keeps its own reason,
	// spelled as a failed command spells it: the exit code it would have been
	// alone, and the kind to branch on.
	for _, c := range []struct {
		name  string
		text  string
		codes []int
		kinds []string
	}{
		{"missing id", "SetLane-task: t-zzzz9 done\n", []int{1}, []string{core.KindNotFound}},
		{"unknown lane", "SetLane-task: " + other + " ghostlane\n", []int{2}, []string{core.KindUnknownLane}},
		{"both", "SetLane-task: t-zzzz9 done\nSetLane-task: " + other + " ghostlane\n", []int{1, 2}, []string{core.KindNotFound, core.KindUnknownLane}},
		// A line that is not a directive fails the run as a bad directive does
		// (t-e2f8): the keyword before v11, and a directive naming no task.
		{"old keyword", "SetStatus-task: " + other + " done\n", []int{2}, []string{core.KindValidation}},
		{"no task named", "SetLane-task:\n", []int{2}, []string{core.KindValidation}},
	} {
		for _, dry := range []bool{true, false} {
			var args []string
			if dry {
				args = []string{"--dry-run"}
			}
			fe, os := apply(c.text, args...)
			if fe == nil || fe.Code != 1 || fe.Kind != core.KindApplyFailed {
				t.Errorf("%s (dry run %v): want exit 1 kind apply-failed, got %+v", c.name, dry, fe)
			}
			if codes, kinds := failed(os); !slices.Equal(codes, c.codes) || !slices.Equal(kinds, c.kinds) {
				t.Errorf("%s (dry run %v): the outcomes keep each reason's own exit and kind, got %v %v want %v %v", c.name, dry, codes, kinds, c.codes, c.kinds)
			}
		}
	}

	// Non-blocking: the valid directive beside a failed one still applies.
	fe, os := apply("SetLane-task: " + good + " done\nSetLane-task: " + other + " ghostlane\n")
	if fe == nil || fe.Kind != core.KindApplyFailed || len(os) != 2 {
		t.Fatalf("a mixed footer want apply-failed with both outcomes, got %+v %+v", fe, os)
	}
	if row := mustRun(t, "--json", "ls", "-q", "id:"+good); !strings.Contains(row, `"lane": "done"`) {
		t.Errorf("the valid directive should have applied to %s:\n%s", good, row)
	}

	// A bad call of apply itself is not a failed directive: exit 2, no report.
	if fe, stdout := runErrIn(t, "SetLane-task: "+good+" done\n", "--json", "apply", "--on", "sideways"); fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || stdout != "" {
		t.Errorf("apply --on sideways want exit 2 kind validation and no report, got %+v\n%s", fe, stdout)
	}
}

// The footer's keyword is SetLane-task and there is no second spelling. A
// footer written with the keyword before v11 used to be the same as no footer
// at all: "no directives found", exit 0, and the PR merged with its task left
// where it was (t-e2f8).
func TestApplyDoesNotReadTheOldKeywordAndSaysSo(t *testing.T) {
	initStore(t)
	habit := addTask(t, "written from habit")
	moved := addTask(t, "moved")
	text := "Fixes the thing.\n\nSetStatus-task: " + habit + " done\nSetLane-task: " + moved + " done\n"

	fe, stdout := runErrIn(t, text, "--json", "apply", "--on", "merge")
	if fe == nil || fe.Code != 1 || fe.Kind != core.KindApplyFailed {
		t.Fatalf("the old keyword want exit 1 kind apply-failed, got %+v", fe)
	}
	var report struct {
		Outcomes []map[string]any `json:"outcomes"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || len(report.Outcomes) != 2 {
		t.Fatalf("want a report of 2 outcomes: %v\n%s", err, stdout)
	}
	bad := report.Outcomes[0]
	if _, has := bad["id"]; has || bad["action"] != "error" || bad["kind"] != core.KindValidation {
		t.Errorf("a line that is not a directive names no task: want no id, action error, kind validation, got %v", bad)
	}
	if msg, _ := bad["message"].(string); !strings.Contains(msg, "SetStatus-task: "+habit+" done") || !strings.Contains(msg, "SetLane-task: <body URL or id> [<lane>]") {
		t.Errorf("the message quotes the line and names the directive, got %q", msg)
	}
	rows := mustRun(t, "--json", "ls", "--all", "-q", "id:"+habit+","+moved)
	if strings.Count(rows, `"lane": "done"`) != 1 || !strings.Contains(mustRun(t, "--json", "show", moved), `"lane": "done"`) {
		t.Errorf("only the SetLane-task directive's task moves:\n%s", rows)
	}

	// Outside --json the row has no id to lead with.
	_, human := runErrIn(t, "SetStatus-task: "+habit+" done\n", "apply", "--on", "merge", "--dry-run")
	if !strings.HasPrefix(human, "error: ") || strings.Contains(human, "no SetLane-task directives found") {
		t.Errorf("want one `error: …` line, got %q", human)
	}

	// Prose that mentions a keyword is not a directive-shaped line.
	if out, code := runIn(t, "Renames the footer from SetStatus-task: to SetLane-task: everywhere.\n", "apply", "--on", "merge"); code != 0 || !strings.Contains(out, "no SetLane-task directives found") {
		t.Errorf("prose must stay a clean no-op, got exit %d %q", code, out)
	}
}
