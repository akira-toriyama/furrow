package cli

import (
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epic-required through the CLI: an open unfiled task on a board with an epic is
// no finding on the shipped config, and `furrow config set lint.epic_required
// true` — the one line a board that gates on it writes — makes it the exit-2
// error it was on every board until v11.
func TestCLILintEpicRequiredIsOptIn(t *testing.T) {
	initStore(t)
	mustRun(t, "epic", "add", "the epic", "-r", "o/r")
	unfiled := addTask(t, "unfiled", "--lane", "ready", "-r", "o/r", "--unfiled")

	if ps, code := lintProblems(t); code != 0 || hasCode(ps, "epic-required") {
		t.Fatalf("lint on the shipped config = exit %d, want 0 and no epic-required: %+v", code, ps)
	}
	mustRun(t, "config", "set", "lint.epic_required", "true")
	ps, code := lintProblems(t, "--code", "epic-required")
	if code != 1 || len(ps) != 1 || ps[0].ID != unfiled || ps[0].Severity != core.SevError {
		t.Fatalf("lint with lint.epic_required = exit %d, want 1 and one error on %s: %+v", code, unfiled, ps)
	}
}

// The two codes v11 removed are gone from the closed vocabulary: naming one is
// the same exit-2 refusal as any unknown code.
func TestCLILintRemovedConventionCodesAreUnknown(t *testing.T) {
	initStore(t)
	for _, gone := range []string{"title-scope-marker", "provenance-missing"} {
		if fe, _ := runErr(t, "lint", "--code", gone); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("lint --code %s = %+v, want the exit-2 unknown-code refusal", gone, fe)
		}
	}
}
