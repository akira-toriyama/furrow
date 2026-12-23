package app

import (
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A repo name compares case-insensitively everywhere a repo is matched; the
// active-slot check compared exactly, so `O/R` and `o/r` held two active
// epics for one repo — activate accepted the second and next admitted both.
func TestEpicActivateFoldsRepoCase(t *testing.T) {
	a := newApp()
	upper, err := a.EpicAdd("upper", EpicAddOpts{Repos: []string{"O/R"}})
	if err != nil {
		t.Fatal(err)
	}
	lower, err := a.EpicAdd("lower", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := epicActivate(a, upper.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = epicActivate(a, lower.ID, "")
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindEpicActiveClash {
		t.Fatalf("activating o/r beside active O/R = %v; want epic-active-clash", err)
	}
}
