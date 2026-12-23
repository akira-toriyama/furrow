package core

import (
	"strings"
	"testing"
	"time"
)

// laneFindings is EpicProblems cut to the two rules about an epic's own lane.
func laneFindings(epics []Epic, l EpicLanes) []Problem {
	return FilterProblems(EpicProblems(&Index{}, epics, nil, nil, l, 1, nil, false),
		ProblemFilter{Codes: []string{"epic-unknown-lane", "epic-open-closed"}})
}

func wantFinding(t *testing.T, got Problem, code, id string, says ...string) {
	t.Helper()
	if got.Severity != SevWarn || got.Code != code || got.ID != id {
		t.Errorf("finding = %s %s on %q, want warn %s on %q", got.Severity, got.Code, got.ID, code, id)
	}
	for _, s := range says {
		if !strings.Contains(got.Msg, s) {
			t.Errorf("%s does not say %q:\n%s", code, s, got.Msg)
		}
	}
}

// One finding per lane the board does not name, whatever the number of epics
// in it, and each prints the move that takes all of them. The empty lane is
// unknown too, and the one no config can add.
func TestEpicUnknownLaneIsOneFindingPerLane(t *testing.T) {
	for _, l := range []EpicLanes{recLanes, renamedLanes} {
		if got := laneFindings([]Epic{{ID: "e-1", Lane: l.Default}, {ID: "e-2", Lane: l.Order[1]}, {ID: "e-3", Lane: l.Done}}, l); len(got) != 0 {
			t.Errorf("epics in the board's own lanes = %v, want none", got)
		}

		got := laneFindings([]Epic{{ID: "e-1", Lane: "gone"}}, l)
		if len(got) != 1 {
			t.Fatalf("one stray epic = %v, want one finding", got)
		}
		wantFinding(t, got[0], "epic-unknown-lane", "e-1",
			`"gone"`, "("+strings.Join(l.Order, ", ")+")", "`furrow epic move e-1 <lane>`", `add "gone" to [epic.lanes].order`)

		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		got = laneFindings([]Epic{{ID: "e-3", Lane: "gone", Closed: &at}, {ID: "e-4", Lane: ""}, {ID: "e-1", Lane: "gone"}}, l)
		if len(got) != 2 {
			t.Fatalf("two stray lanes = %v, want one finding each and no epic-open-closed", got)
		}
		wantFinding(t, got[0], "epic-unknown-lane", "board", "2 epics", `"gone"`, "`furrow epic move e-1 e-3 <lane>`")
		wantFinding(t, got[1], "epic-unknown-lane", "e-4", `""`, "`furrow epic move e-4 <lane>`")
		if strings.Contains(got[1].Msg, "[epic.lanes].order") {
			t.Errorf("the empty lane cannot be added to the config, so the finding must not say so:\n%s", got[1].Msg)
		}
	}
}

// An epic in an open lane whose shard says when it closed: reported in every
// open lane, one finding per lane. A closed lane with no timestamp is not the
// same thing the other way round — closing a lane in the config leaves it.
func TestEpicOpenClosedReadsTheLaneAndTheStamp(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, l := range []EpicLanes{recLanes, renamedLanes} {
		quiet := []Epic{{ID: "e-1", Lane: l.Done, Closed: &at}, {ID: "e-2", Lane: l.Done}, {ID: "e-3", Lane: l.Order[5]}, {ID: "e-4", Lane: l.Default}}
		if got := laneFindings(quiet, l); len(got) != 0 {
			t.Errorf("lane and timestamp agree, or a closed lane has none = %v, want no finding", got)
		}

		for _, lane := range l.Order[:4] {
			got := laneFindings([]Epic{{ID: "e-1", Lane: lane, Closed: &at}}, l)
			if len(got) != 1 {
				t.Fatalf("%s = %v, want one finding", lane, got)
			}
			wantFinding(t, got[0], "epic-open-closed", "e-1", `"`+lane+`"`, "`furrow epic done e-1`")
			// Only a lane with no role can be closed instead.
			if offers := strings.Contains(got[0].Msg, "[epic.lanes].closed"); offers != (lane == l.Order[1]) {
				t.Errorf("%s: offers to close the lane = %v:\n%s", lane, offers, got[0].Msg)
			}
		}

		got := laneFindings([]Epic{{ID: "e-2", Lane: l.Order[1], Closed: &at}, {ID: "e-1", Lane: l.Order[1], Closed: &at}}, l)
		if len(got) != 1 {
			t.Fatalf("two in one lane = %v, want one finding", got)
		}
		wantFinding(t, got[0], "epic-open-closed", "board", "2 epics have", "they read as open", "`furrow epic move e-1 e-2 "+l.Done+"`")
	}
}
