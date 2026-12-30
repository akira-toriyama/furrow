package cli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// boardEpicLanes is the six epic keys of `board --json`, as a consumer reads
// them.
type boardEpicLanes struct {
	Lanes    []string `json:"epic_lanes"`
	Default  string   `json:"epic_default_lane"`
	Active   string   `json:"epic_active_lane"`
	Standing *string  `json:"epic_standing_lane"`
	Done     string   `json:"epic_done_lane"`
	Closed   []string `json:"epic_closed_lanes"`
}

func readBoardEpicLanes(t *testing.T) boardEpicLanes {
	t.Helper()
	var b boardEpicLanes
	if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

//go:fix inline
func strp(s string) *string { return new(s) }

var recommendedEpicLanes = boardEpicLanes{
	Lanes:   []string{"active", "shortlist", "someday", "standing", "achieved", "dropped"},
	Default: "someday", Active: "active", Standing: new("standing"), Done: "achieved",
	Closed: []string{"achieved", "dropped"},
}

// `board` answers with the board's own epic lanes and the role of each: the
// recommended ones when config.toml has no [epic.lanes], the board's names when
// it has, and "" for a standing lane the board leaves out (which is no lint
// finding).
func TestBoardReportsTheEpicLanes(t *testing.T) {
	initStore(t)
	writeBoardConfig(t, "")
	if got := readBoardEpicLanes(t); !reflect.DeepEqual(got, recommendedEpicLanes) {
		t.Errorf("no [epic.lanes]: %+v, want the recommended lanes", got)
	}

	writeBoardConfig(t, `[epic.lanes]
order = ["doing", "next", "later", "always", "finished", "abandoned"]
default = "later"
active = "doing"
standing = "always"
done = "finished"
closed = ["abandoned", "finished"]
`)
	want := boardEpicLanes{
		Lanes:   []string{"doing", "next", "later", "always", "finished", "abandoned"},
		Default: "later", Active: "doing", Standing: new("always"), Done: "finished",
		Closed: []string{"finished", "abandoned"}, // in the order's order
	}
	if got := readBoardEpicLanes(t); !reflect.DeepEqual(got, want) {
		t.Errorf("renamed: %+v, want %+v", got, want)
	}
	human := mustRun(t, "board")
	for _, line := range []string{
		"epic lanes:    doing, next, later, always, finished, abandoned",
		"epic default:  later", "epic active:   doing", "epic standing: always",
		"epic done:     finished", "epic closed:   finished, abandoned",
	} {
		if !strings.Contains(human, line+"\n") {
			t.Errorf("board must print %q:\n%s", line, human)
		}
	}

	writeBoardConfig(t, "[epic.lanes]\norder = [\"active\", \"shortlist\", \"someday\", \"achieved\", \"dropped\"]\n")
	if got := readBoardEpicLanes(t); got.Standing == nil || *got.Standing != "" {
		t.Errorf("a board without a standing lane must answer \"\", got %+v", got)
	}
	if human := mustRun(t, "board"); !strings.Contains(human, "epic standing: (none)\n") {
		t.Errorf("board must say the board has no standing lane:\n%s", human)
	}
	if ps, code := lintProblems(t); code != 0 || len(ps) != 0 {
		t.Errorf("leaving standing out is legal, lint said (exit %d) %+v", code, ps)
	}
}

// One mistake of each kind: the board reads as the recommended lanes and lint
// names the key.
func TestLintNamesTheKeyThatBrokeTheEpicLanes(t *testing.T) {
	initStore(t)
	for doc, key := range map[string]string{
		"default = \"active\"\n":   "epic.lanes.default",
		"active = \"dropped\"\n":   "epic.lanes.active",
		"default = \"achieved\"\n": "epic.lanes.default",
		"order = [\"a\"]\ndefault = \"a\"\nactive = \"nope\"\ndone = \"a\"\n": "epic.lanes.active",
		"active = 3\n": "epic.lanes.active",
	} {
		writeBoardConfig(t, "[epic.lanes]\nstanding = \"\"\n"+doc)
		if got := readBoardEpicLanes(t); !reflect.DeepEqual(got, recommendedEpicLanes) {
			t.Errorf("%q: board = %+v, want the recommended lanes", doc, got)
		}
		ps, code := lintProblems(t)
		named := false
		for _, p := range ps {
			if p.Code != "config-clamp" || p.Severity != core.SevWarn {
				t.Errorf("%q: unexpected finding %+v", doc, p)
			}
			named = named || strings.Contains(p.Msg, key)
		}
		if code != 0 || !named {
			t.Errorf("%q: lint (exit %d) must warn naming %s, got %+v", doc, code, key, ps)
		}
	}
}

// The strict writer on [epic.lanes]: a legal value is written, one the reader
// would drop the table for is exit 2 with nothing written.
func TestConfigSetEpicLanes(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "epic.lanes.default", "shortlist")
	if got := readBoardEpicLanes(t); got.Default != "shortlist" {
		t.Errorf("default = %q after the set, want shortlist", got.Default)
	}
	before := readBoardConfig(t)
	for _, kv := range [][2]string{
		{"epic.lanes.default", "nope"},   // no such lane
		{"epic.lanes.default", "active"}, // the active lane's
		{"epic.lanes.active", "dropped"}, // closed
		{"epic.lanes.done", "active"},    // closes the active lane
		{"epic.lanes.order", ""},         // no lane at all
	} {
		fe, _ := runErr(t, "config", "set", kv[0], kv[1])
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "epic.lanes.") {
			t.Errorf("config set %s %q must be exit 2 naming the key, got %+v", kv[0], kv[1], fe)
		}
	}
	if readBoardConfig(t) != before {
		t.Error("a refused set must write nothing")
	}

	// The whole rename config.toml's comments describe: widen the order, move the key,
	// narrow the order. And the standing lane, given up in two sets.
	mustRun(t, "config", "set", "epic.lanes.order", "active,doing,shortlist,someday,standing,achieved,dropped")
	mustRun(t, "config", "set", "epic.lanes.active", "doing")
	leaveKeyEmpty(t, "epic.lanes.standing")
	mustRun(t, "config", "set", "epic.lanes.order", "doing,shortlist,someday,achieved,dropped")
	want := boardEpicLanes{
		Lanes:   []string{"doing", "shortlist", "someday", "achieved", "dropped"},
		Default: "shortlist", Active: "doing", Standing: new(""), Done: "achieved", Closed: []string{"achieved", "dropped"},
	}
	if got := readBoardEpicLanes(t); !reflect.DeepEqual(got, want) {
		t.Errorf("after the rename: %+v, want %+v", got, want)
	}
	if ps, _ := lintProblems(t); len(ps) != 0 {
		t.Errorf("lint after the rename: %+v", ps)
	}
}
