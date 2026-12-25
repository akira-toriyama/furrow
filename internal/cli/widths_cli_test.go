package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The human tables pad each column to its longest cell, never to a guessed
// constant: brief's lane column is as wide as the board's longest lane, lint's
// code and id columns as wide as the longest code and id it lists. A fixed
// `%-16s` had nine of fifty-eight lint codes spilling past it, doctor's `%-22s`
// two, and brief's `%-12s` left every lane a trailing blank (t-62c1).
func TestHumanColumnsPadToTheirLongestCell(t *testing.T) {
	initStore(t)
	id := addTask(t, "ready a", "--lane", "ready")
	brief := mustRun(t, "brief")
	// The default lane set's longest is in-progress (11): the lane column
	// is exactly that wide, then the single space before the title.
	if want := fmt.Sprintf("  ★ %s  %-*s %s", id, len("in-progress"), "ready", "ready a"); !strings.Contains(brief, want+"\n") {
		t.Errorf("brief pads the lane to the longest configured lane; want %q in:\n%s", want, brief)
	}

	// A typo'd ignore entry is a config-clamp warn under id "config"; whatever
	// else the board reports, the row is padded to the longest code and id
	// among the findings actually printed.
	writeConfig(t, "[lint]\nignore_codes = [\"totally-made-up\"]\n")
	jsonOut, _ := run(t, "--json", "lint")
	var ps []struct {
		Severity string `json:"severity"`
		Code     string `json:"code"`
		ID       string `json:"id"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &ps); err != nil || len(ps) == 0 {
		t.Fatalf("lint --json: %v\n%s", err, jsonOut)
	}
	wCode, wID := 0, 0
	for _, p := range ps {
		wCode, wID = max(wCode, len(p.Code)), max(wID, len(p.ID))
	}
	human, _ := run(t, "lint")
	for _, p := range ps {
		if row := fmt.Sprintf("%-5s  %-*s  %-*s  ", p.Severity, wCode, p.Code, wID, p.ID); !strings.Contains(human, row) {
			t.Errorf("lint pads code to %d and id to %d; want %q in:\n%s", wCode, wID, row, human)
		}
	}
}

// A lane name may be in Japanese, whose characters take two terminal cells and
// three bytes each: every table that prints a lane pads to cells, so the column
// after it starts at the same place on every row. The rows are spelled out, not
// computed, so the test does not repeat the arithmetic it checks.
func TestHumanColumnsPadWideLaneNames(t *testing.T) {
	initStore(t)
	writeConfig(t, "[lanes]\norder = [\"着手できる\", \"wip\", \"done\"]\ndefault = \"wip\"\ndone = \"done\"\n[next]\nlanes = [\"着手できる\", \"wip\"]\n")
	wide := addTask(t, "wide", "--lane", "着手できる", "--due", "2026-01-01")
	narrow := addTask(t, "narrow", "--lane", "wip", "--due", "2026-01-01")

	next := mustRun(t, "next")
	for _, want := range []string{
		"ID       LANE         PRIO  TITLE\n",
		wide + "  着手できる    100  wide",
		narrow + "  wip           100  narrow",
	} {
		if !strings.Contains(next, want) {
			t.Errorf("next: want %q in:\n%s", want, next)
		}
	}

	brief := mustRun(t, "brief")
	for _, want := range []string{
		"  ★ " + wide + "  着手できる wide\n",
		"  ★ " + narrow + "  wip        narrow\n",
		"  ! " + wide + "  着手できる wide  (overdue ",
		"  ! " + narrow + "  wip        narrow  (overdue ",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief: want %q in:\n%s", want, brief)
		}
	}
}

func TestDisplayWidth(t *testing.T) {
	for _, c := range []struct {
		s    string
		want int
	}{
		{"", 0},
		{"in-progress", 11},
		{"着手できる", 10},
		{"レビュー待ち", 12},
		{"진행", 4},
		{"ＡＢ", 4},         // fullwidth Latin
		{"ｱｲ", 2},         // halfwidth kana
		{"か\u3099", 2},    // が as two characters: the voicing mark takes no cell
		{"cafe\u0301", 4}, // é as two characters
		{"🚀 now", 6},      // an emoji
		{"⏸\ufe0f 1", 4},  // a character asked to show as an emoji
		{"★", 1},          // ambiguous width
		{"a\u200db", 2},   // a zero-width joiner
	} {
		if got := displayWidth(c.s); got != c.want {
			t.Errorf("displayWidth(%q) = %d, want %d", c.s, got, c.want)
		}
	}
}
