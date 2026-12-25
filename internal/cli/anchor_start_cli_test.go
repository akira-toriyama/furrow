package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

var wantMoveKeys = []string{"due_move", "id", "lane", "start_move", "title"}

// An anchor move over followers with a start: the human row names each date it
// moves, the JSON row holds both keys with null for the date the task has not,
// and `show` counts D-N from the due, or from the start when there is no due.
func TestEpicSetAnchorMovesStarts(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
	epic := addEpicWithAnchor(t, "会場", "2026-11-21")
	begins := addTask(t, "仕込み", "-e", epic, "--start", "2026-11-07", "--follows", epic)
	both := addTask(t, "試食会", "-e", epic, "--start", "2026-11-10T09:00", "--due", "2026-11-14", "--follows", epic)
	if show := mustRun(t, "show", begins, "--no-body"); !strings.Contains(show, "follows:  "+epic+"  会場  2026-11-21  (start at D-14)") {
		t.Errorf("show of a follower with a start alone:\n%s", show)
	}

	preview := mustRun(t, "epic", "set", epic, "--anchor", "2026-11-28")
	for _, want := range []string{
		"would move 2 follower(s) of " + epic + ": anchor 2026-11-21 → 2026-11-28 (+7d)",
		begins + "  [inbox] 仕込み  start 2026-11-07 00:00 → 2026-11-14 00:00\n",
		both + "  [inbox] 試食会  start 2026-11-10 09:00 → 2026-11-17 09:00  due 2026-11-14 23:59 → 2026-11-21 23:59\n",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview lacks %q:\n%s", want, preview)
		}
	}

	// The preview and the applied envelope carry one object.
	var plans []string
	for _, args := range [][]string{nil, {"--yes"}} {
		out := mustRun(t, append([]string{"--json", "epic", "set", epic, "--anchor", "2026-11-28"}, args...)...)
		var raw struct {
			Anchor struct {
				Moves json.RawMessage `json:"moves"`
			} `json:"anchor_move"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		plans = append(plans, string(raw.Anchor.Moves))
		for _, keys := range moveKeys(t, raw.Anchor.Moves) {
			if !slices.Equal(keys, wantMoveKeys) {
				t.Errorf("%v: a row's keys = %v; want %v", args, keys, wantMoveKeys)
			}
		}
		var moves []moveJSON
		if err := json.Unmarshal(raw.Anchor.Moves, &moves); err != nil || len(moves) != 2 {
			t.Fatalf("%v: moves = %s (%v)", args, raw.Anchor.Moves, err)
		}
		alone, pair := moves[0], moves[1]
		if alone.ID != begins || alone.DueMove != nil || alone.StartMove == nil ||
			*alone.StartMove != (fromToJS{"2026-11-06T15:00:00Z", "2026-11-13T15:00:00Z"}) {
			t.Errorf("%v: the start alone: %s", args, raw.Anchor.Moves)
		}
		if pair.ID != both || pair.StartMove == nil || pair.DueMove == nil ||
			*pair.StartMove != (fromToJS{"2026-11-10T00:00:00Z", "2026-11-17T00:00:00Z"}) ||
			*pair.DueMove != (fromToJS{"2026-11-14T14:59:59Z", "2026-11-21T14:59:59Z"}) {
			t.Errorf("%v: both dates: %s", args, raw.Anchor.Moves)
		}
	}
	if plans[0] != plans[1] {
		t.Errorf("the preview's moves are not the write's:\n%s\n%s", plans[0], plans[1])
	}

	for id, want := range map[string][]string{
		begins: {"start:    2026-11-14 00:00 +09:00", "2026-11-28  (start at D-14)"},
		both:   {"start:    2026-11-17 09:00 +09:00", "due:      2026-11-21 23:59 +09:00", "2026-11-28  (due at D-7)"},
	} {
		show := mustRun(t, "show", id, "--no-body")
		for _, w := range want {
			if !strings.Contains(show, w) {
				t.Errorf("show %s after the move lacks %q:\n%s", id, w, show)
			}
		}
	}
	if human := mustRun(t, "epic", "set", epic, "--anchor", "2026-11-21", "--yes"); !strings.Contains(human, "anchor 2026-11-28 → 2026-11-21 (-7d): moved 2 follower(s)\n") {
		t.Errorf("the report of a move:\n%s", human)
	}
}

// A batch line and a set follow with a start alone, and --clear-due beside
// --follows is judged on the date it leaves.
func TestFollowsTakesAStartAlone(t *testing.T) {
	initStore(t)
	epic := addEpicWithAnchor(t, "会場", "2026-11-21")
	line := `{"title": "batch one", "start": "2026-11-10", "follows": "` + epic + `"}` + "\n"
	if out, code := runIn(t, line, "--json", "add", "--batch", "-", "-e", epic); code != 0 || !strings.Contains(out, `"follows": "`+epic+`"`) {
		t.Errorf("a batch line with a start alone, exit %d:\n%s", code, out)
	}
	begins := addTask(t, "begins", "-e", epic, "--start", "2026-11-10")
	mustRun(t, "set", begins, "--follows", epic)
	if got := taskFollows(t, begins); got != epic {
		t.Errorf("set --follows on a start alone: follows %q", got)
	}
	both := addTask(t, "both", "-e", epic, "--start", "2026-11-10", "--due", "2026-11-14")
	mustRun(t, "set", both, "--follows", epic, "--clear-due")
	if got := taskFollows(t, both); got != epic {
		t.Errorf("set --follows --clear-due with a start left: follows %q", got)
	}
	out := mustRun(t, "--json", "set", both, "--clear-start")
	var cleared []struct {
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(out), &cleared); err != nil || len(cleared) != 1 {
		t.Fatalf("set --json: %v\n%s", err, out)
	}
	if !slices.Contains(cleared[0].Changed, "follows") || taskFollows(t, both) != "" {
		t.Errorf("clearing the last date must drop the pointer and say so in changed:\n%s", out)
	}
	due := addTask(t, "due", "-e", epic, "--due", "2026-11-14")
	if fe, _ := runErr(t, "set", due, "--follows", epic, "--clear-due"); fe == nil || fe.Code != 2 || !slices.Equal(detailIDs(fe, "undated"), []string{due}) {
		t.Errorf("--follows --clear-due that leaves no date: %v", fe)
	}
}

// The preview of a selection shows a start the write moves as it shows a due:
// an arrow for each, and one row of `moves` with the anchor move's keys.
func TestSetPreviewShowsAMovedStart(t *testing.T) {
	freezeClock(t)
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
	begins := addTask(t, "begins", "--start", "2026-11-07")
	both := addTask(t, "both", "--start", "2026-11-07", "--due", "2026-11-14")
	addTask(t, "undated") // gets a start: set, not moved
	args := []string{"set", "-q", everyTaskQuery, "--all-repos", "--start", "2026-11-09"}
	human := mustRun(t, args...)
	for _, want := range []string{
		begins + "  [inbox] begins  start 2026-11-07 00:00  start → 2026-11-09 00:00\n",
		both + "  [inbox] both  start 2026-11-07 00:00  due 2026-11-14 23:59  start → 2026-11-09 00:00\n",
		"[inbox] undated\n",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("preview lacks %q:\n%s", want, human)
		}
	}
	if human := mustRun(t, append(args, "--due", "2026-11-16")...); !strings.Contains(human, "due 2026-11-14 23:59  start → 2026-11-09 00:00  due → 2026-11-16 23:59\n") {
		t.Errorf("both dates moved:\n%s", human)
	}

	out := mustRun(t, append([]string{"--json"}, args...)...)
	var raw struct {
		Moves json.RawMessage `json:"moves"`
	}
	var moves []moveJSON
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := json.Unmarshal(raw.Moves, &moves); err != nil || len(moves) != 2 {
		t.Fatalf("moves = %s (%v); want the two rows that had a start", raw.Moves, err)
	}
	for i, keys := range moveKeys(t, raw.Moves) {
		if !slices.Equal(keys, wantMoveKeys) {
			t.Errorf("row %d: keys = %v; want %v", i, keys, wantMoveKeys)
		}
	}
	for i, id := range []string{begins, both} {
		m := moves[i]
		if m.ID != id || m.Lane != "inbox" || m.DueMove != nil || m.StartMove == nil ||
			*m.StartMove != (fromToJS{"2026-11-06T15:00:00Z", "2026-11-08T15:00:00Z"}) {
			t.Errorf("row %d = %+v", i, m)
		}
	}
}
