package cli

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The [lint.severity] loop, end to end through the CLI: a board with an
// overdue task leaves `furrow lint` at exit 0 (due-overdue ships as a warn)
// until the board promotes the code — written through `furrow config set
// lint.severity.due-overdue error`, the dynamic sub-table spelling — after
// which the same finding is an error and the exit is 2; demoting it again
// keeps the finding shown and returns the exit to 0. A typo'd LEVEL is refused at
// set time (the regression guard sees the loader's clamp warning), and so is a
// typo'd CODE (TestConfigSetRefusesAnUnknownLintCode); one already in the file
// loads, and `furrow lint` carries the config-clamp warn naming it (the
// ignore_codes split).
func TestCLILintSeverityOverride(t *testing.T) {
	initStore(t)
	run(t, "add", "overdue promise", "--due", "2020-01-02")

	if _, code := lintProblems(t); code != 0 {
		t.Fatalf("lint on an overdue board = exit %d, want 0 on the shipped level", code)
	}
	if out, code := run(t, "config", "set", "lint.severity.due-overdue", "error"); code != 0 {
		t.Fatalf("config set lint.severity.due-overdue error: exit %d\n%s", code, out)
	}
	if ps, code := lintProblems(t); code != 1 {
		t.Fatalf("lint after the promotion = exit %d, want 1: %+v", code, ps)
	}

	if out, code := run(t, "config", "set", "lint.severity.due-overdue", "warn"); code != 0 {
		t.Fatalf("config set lint.severity.due-overdue: exit %d\n%s", code, out)
	}
	ps, code := lintProblems(t)
	if code != 0 {
		t.Fatalf("lint after the demotion = exit %d, want 0", code)
	}
	var demoted bool
	for _, p := range ps {
		if p.Code == "due-overdue" && p.Severity == core.SevWarn {
			demoted = true
		}
	}
	if !demoted {
		t.Errorf("due-overdue is not a warn after the demotion: %+v", ps)
	}

	// A level the reader would clamp away is refused BEFORE the write.
	if fe, _ := runErr(t, "config", "set", "lint.severity.due-overdue", "loud"); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "clamp") {
		t.Fatalf("config set with a bad level = %+v, want the exit-2 clamp refusal", fe)
	}

	// A dead CODE in the file is lint's to warn about: the loader cannot tell.
	writeBoardConfig(t, strings.Replace(readBoardConfig(t), "\n[lint.severity]\n", "\n[lint.severity]\nreconile-gap = \"warn\"\n", 1))
	ps, _ = lintProblems(t)
	var dead bool
	for _, p := range ps {
		if p.Code == "config-clamp" && strings.Contains(p.Msg, `"reconile-gap"`) {
			dead = true
		}
	}
	if !dead {
		t.Errorf("no config-clamp warn names the dead lint.severity entry: %+v", ps)
	}
}
