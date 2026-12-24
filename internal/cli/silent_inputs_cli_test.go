package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The inputs t-sgar found answered at exit 0 though furrow had not read them
// as written.

// Two -q values were joined before they were read, so a quote left open in one
// was closed by the other and two broken queries passed as one.
func TestEachQueryFlagIsReadAlone(t *testing.T) {
	initStore(t)
	addTask(t, "task 1")
	for _, cmd := range [][]string{{"ls"}, {"next"}, {"search", "task"}, {"stats"}, {"revisit"}, {"done"}, {"set", "--value", "1"}, {"move", "backlog"}} {
		fe, _ := runErr(t, append(cmd, "-q", "title:'task", "-q", "1'")...)
		if fe == nil || fe.Kind != core.KindQueryParse || !strings.Contains(fe.Msg, "unterminated quote") {
			t.Errorf("%v: want query-parse for the open quote, got %+v", cmd, fe)
		}
	}
	// The offset counts over the queries joined by a space, as it does for a
	// term that parses and does not bind.
	for _, second := range []string{"value:", "value:x"} {
		fe, _ := runErr(t, "ls", "-q", "is:open", "-q", " ", "-q", second)
		if fe == nil {
			t.Fatalf("-q %q must be refused", second)
		}
		if d, _ := fe.Details.(map[string]any); d["term"] != second || d["offset"] != len("is:open ") {
			t.Errorf("-q is:open -q %q: details = %+v, want offset %d", second, fe.Details, len("is:open "))
		}
	}
}

// --reverse flips a --sort order and did nothing at all without one.
func TestLsReverseNeedsASort(t *testing.T) {
	initStore(t)
	addTask(t, "a")
	for _, args := range [][]string{{"ls", "--reverse"}, {"ls", "--tree", "--reverse"}, {"ls", "--archived", "--reverse"}} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "furrow ls --sort updated --reverse") {
			t.Errorf("%v: want exit 2 with an example that names a sort, got %+v", args, fe)
		}
	}
	mustRun(t, "ls", "--sort", "updated", "--reverse")
	mustRun(t, "ls", "--reverse=false")
}

// next hands out nothing from a terminal lane, so --lanes with one answered
// "(nothing actionable)" about a lane that held tasks.
func TestNextLanesRefusesATerminalLane(t *testing.T) {
	initStore(t)
	addTask(t, "parked", "--lane", "waiting")
	addTask(t, "ready", "--lane", "ready")
	for _, c := range []struct{ lanes, list string }{
		{"waiting", "`furrow ls --lane waiting`"},
		{"waiting,ready", "`furrow ls --lane waiting`"},
		{"ready,waiting,done", "`furrow ls --lane waiting,done`"},
	} {
		fe, _ := runErr(t, "next", "--lanes", c.lanes)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "terminal") || !strings.Contains(fe.Msg, c.list) {
			t.Errorf("next --lanes %s: want exit 2 naming %s, got %+v", c.lanes, c.list, fe)
			continue
		}
		if slices.Contains(fe.Candidates, "waiting") || !slices.Contains(fe.Candidates, "backlog") {
			t.Errorf("next --lanes %s: candidates = %v, want the lanes next can read", c.lanes, fe.Candidates)
		}
	}
	if fe, _ := runErr(t, "next", "--lanes", "waiting,nosuch"); fe == nil || fe.Kind != core.KindUnknownLane {
		t.Errorf("an unknown lane is still named first, got %+v", fe)
	}
	mustRun(t, "next", "--lanes", "backlog,ready")
}
