package app

import (
	"slices"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// Another tracker's word for a lane is answered by the lane's role, not its
// name, and the near lane leads the candidates, which still hold every lane.
func TestNearLanes(t *testing.T) {
	renamed := []string{"new", "can start", "進行中", "closed-2", "完了"}
	for _, c := range []struct {
		typed string
		order []string
		roles laneRoles
		want  []string
	}{
		{"doing", renamed, laneRoles{"完了", "進行中", "can start"}, []string{"進行中"}},
		{"In Progress", renamed, laneRoles{"完了", "進行中", "can start"}, []string{"進行中"}},
		{"done", renamed, laneRoles{"完了", "進行中", "can start"}, []string{"完了"}},
		{"TODO", renamed, laneRoles{"完了", "進行中", "can start"}, []string{"can start"}},
		{"Can_Start", renamed, laneRoles{}, []string{"can start"}}, // the name itself, spelled another way
		{"neww", renamed, laneRoles{}, []string{"new"}},
		{"wip", renamed, laneRoles{}, nil}, // a board that does not say which lane that is
		{"nosuch", renamed, laneRoles{"完了", "進行中", "can start"}, nil},
	} {
		if got := nearLanes(c.typed, c.order, c.roles); !slices.Equal(got, c.want) {
			t.Errorf("nearLanes(%q) = %q, want %q", c.typed, got, c.want)
		}
	}

	a := newFSApp(t)
	fe := core.AsError(a.CheckLane("wip"))
	if fe == nil || fe.Kind != core.KindUnknownLane || fe.Candidates[0] != "in-progress" || len(fe.Candidates) != len(a.Cfg.Lanes) {
		t.Errorf("wip = %+v, want in-progress first of all the lanes", fe)
	}
	if fe := a.unknownEpicLaneErr("", "done"); fe.Candidates[0] != a.EpicLanes().Done || len(fe.Candidates) != len(a.EpicLanes().Order) {
		t.Errorf("an epic's done = %+v, want the lane finished epics go to first", fe)
	}
}
