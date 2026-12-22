package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// --standing moves an epic to the standing lane, =false moves it back to the
// lane new epics enter: the envelope names the lane as what changed, and the
// displays (ls / show) follow.
func TestEpicSetStanding(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an inbox", "-r", "o/r")

	set := func(flag string) (changed []string, lane string) {
		t.Helper()
		var env struct {
			Changed []string `json:"changed"`
			After   struct {
				Lane string `json:"lane"`
			} `json:"after"`
		}
		out := mustRun(t, "--json", "epic", "set", epic, flag)
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse: %v\n%s", err, out)
		}
		return env.Changed, env.After.Lane
	}
	if changed, lane := set("--standing"); lane != "standing" || !slices.Equal(changed, []string{"lane"}) {
		t.Errorf("--standing: lane = %q, changed = %v; want standing and [lane]", lane, changed)
	}
	if out := mustRun(t, "epic", "ls"); !strings.Contains(out, "[standing]") {
		t.Errorf("epic ls must mark an epic in the standing lane:\n%s", out)
	}
	if out := mustRun(t, "epic", "show", epic); !strings.Contains(out, "state:    open, standing\n") {
		t.Errorf("epic show must state the standing lane:\n%s", out)
	}
	if changed, lane := set("--standing=false"); lane != "someday" || !slices.Equal(changed, []string{"lane"}) {
		t.Errorf("--standing=false: lane = %q, changed = %v; want someday and [lane]", lane, changed)
	}
	if out := mustRun(t, "epic", "ls"); strings.Contains(out, "[standing]") {
		t.Errorf("epic ls still marks an epic that left the standing lane:\n%s", out)
	}
}
