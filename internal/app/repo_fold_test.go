package app

import (
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A repo name compares case-insensitively everywhere a repo is matched; the
// active-slot check compared exactly, so `O/R` and `o/r` held two active
// epics for one repo — activate accepted the second and next admitted both.
func TestEpicActivateFoldsRepoCase(t *testing.T) {
	a := newExclusiveApp()
	upper := mustEpicIn(t, a, "upper", "o/r")
	respellMembers(t, a, upper, "O/R")
	lower := mustEpicIn(t, a, "lower", "o/r")
	if got := epicReposOf(t, a, upper).Slot; len(got) != 1 || got[0] != "O/R" {
		t.Fatalf("fixture: upper uses %v, want [O/R]", got)
	}
	mustActivate(t, a, upper)
	_, _, _, err := epicActivate(a, lower, "")
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindEpicActiveClash {
		t.Fatalf("activating o/r beside active O/R = %v; want epic-active-clash", err)
	}
}
