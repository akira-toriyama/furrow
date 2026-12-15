package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// lsItemView mirrors the flat `ls --json` row: the task fields we assert on plus
// the derived facts.
type lsItemView struct {
	ID         string   `json:"id"`
	Status     string   `json:"lane"`
	Actionable bool     `json:"actionable"`
	BlockedBy  []string `json:"blocked_by"`
	Container  bool     `json:"container"`
	Stuck      bool     `json:"stuck"`
}

func lsJSON(t *testing.T, args ...string) []lsItemView {
	t.Helper()
	out, code := run(t, append([]string{"ls", "--json"}, args...)...)
	if code != 0 {
		t.Fatalf("ls --json exit = %d:\n%s", code, out)
	}
	var views []lsItemView
	if err := json.Unmarshal([]byte(out), &views); err != nil {
		t.Fatalf("parse ls --json: %v\n%s", err, out)
	}
	return views
}

// TestCLILsDerivedFactsJSON: ls --json carries actionable / blocked_by / container
// / stuck on every row (the derived facts were tree-only before).
func TestCLILsDerivedFactsJSON(t *testing.T) {
	initStore(t)
	gate := addTask(t, "gate", "--lane", "ready")
	blocked := addTask(t, "waits on gate", "--lane", "ready")
	if _, code := run(t, "set", blocked, "--add-dep", gate); code != 0 {
		t.Fatalf("dep exit = %d", code)
	}

	views := lsJSON(t)
	byID := map[string]lsItemView{}
	for _, v := range views {
		byID[v.ID] = v
	}
	if g := byID[gate]; !g.Actionable || len(g.BlockedBy) != 0 || g.Container {
		t.Errorf("gate row should be actionable/unblocked/non-container: %+v", g)
	}
	if b := byID[blocked]; b.Actionable || len(b.BlockedBy) != 1 || b.BlockedBy[0] != gate {
		t.Errorf("blocked row should be non-actionable with blocked_by=[gate]: %+v", b)
	}
}

// TestCLILsActionableBlockedFilters: -q is:actionable / is:blocked narrow the
// flat list by derived state. A task can't be both, so the two together are an
// empty read (exit 0), as any contradictory -q is.
func TestCLILsActionableBlockedFilters(t *testing.T) {
	initStore(t)
	gate := addTask(t, "gate", "--lane", "ready")
	blocked := addTask(t, "waits on gate", "--lane", "ready")
	if _, code := run(t, "set", blocked, "--add-dep", gate); code != 0 {
		t.Fatalf("dep exit = %d", code)
	}

	act := lsJSON(t, "-q", "is:actionable")
	if len(act) != 1 || act[0].ID != gate {
		t.Errorf("is:actionable should keep only the gate: %+v", act)
	}
	blk := lsJSON(t, "-q", "is:blocked")
	if len(blk) != 1 || blk[0].ID != blocked {
		t.Errorf("is:blocked should keep only the blocked task: %+v", blk)
	}

	// ANDed with a lane, as the flags they replace were.
	if got := lsJSON(t, "--lane", "ready", "-q", "is:blocked"); len(got) != 1 || got[0].ID != blocked {
		t.Errorf("--lane ready -q is:blocked should keep only the blocked task: %+v", got)
	}
	if got := lsJSON(t, "--lane", "backlog", "-q", "is:actionable"); len(got) != 0 {
		t.Errorf("--lane backlog -q is:actionable should be empty: %+v", got)
	}
	if both := lsJSON(t, "-q", "is:actionable is:blocked"); len(both) != 0 {
		t.Errorf("is:actionable is:blocked matches nothing: %+v", both)
	}
}

// TestCLILsGlyphColumn: the human `ls` gains a leading one-character state glyph —
// ★ for an actionable task, · for one that is merely open (blocked).
func TestCLILsGlyphColumn(t *testing.T) {
	initStore(t)
	gate := addTask(t, "gate", "--lane", "ready")
	blocked := addTask(t, "waits on gate", "--lane", "ready")
	if _, code := run(t, "set", blocked, "--add-dep", gate); code != 0 {
		t.Fatalf("dep exit = %d", code)
	}

	out, code := run(t, "ls")
	if code != 0 {
		t.Fatalf("ls exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, "★  "+gate) {
		t.Errorf("actionable gate should render with a ★ glyph:\n%s", out)
	}
	if !strings.Contains(out, "·  "+blocked) {
		t.Errorf("blocked task should render with a · glyph:\n%s", out)
	}
}

// TestCLINextLanesOverride: --lanes widens the lanes `next` considers for this call
// only; an unknown lane is exit 2 with candidates, and --json's reason names the
// matched lane.
func TestCLINextLanesOverride(t *testing.T) {
	initStore(t)
	ready := addTask(t, "ready one", "--lane", "ready")
	back := addTask(t, "backlog one", "--lane", "backlog")

	out, _ := run(t, "next", "--json")
	if strings.Contains(out, back) {
		t.Errorf("default next must not surface a backlog task:\n%s", out)
	}

	out, code := run(t, "next", "--lanes", "backlog,ready", "--json")
	if code != 0 {
		t.Fatalf("next --lanes exit = %d:\n%s", code, out)
	}
	var rows []struct {
		ID     string `json:"id"`
		Reason struct {
			InNextLane string `json:"in_next_lane"`
		} `json:"why"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("parse next --json: %v\n%s", err, out)
	}
	seen := map[string]string{}
	for _, r := range rows {
		seen[r.ID] = r.Reason.InNextLane
	}
	if seen[back] != "backlog" || seen[ready] != "ready" {
		t.Errorf("--lanes should surface both with why.in_next_lane naming the lane: %v", seen)
	}

	fe, _ := runErr(t, "next", "--lanes", "nope")
	if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) == 0 {
		t.Errorf("unknown --lanes token should be exit 2 + candidates, got %+v", fe)
	}
}
