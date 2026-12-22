package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The standing declaration rides epic set: the envelope names what changed, an
// explicit =false clears it, and the displays (ls / show) follow.
func TestEpicSetStanding(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an inbox", "-r", "o/r")

	set := func(flag string) (changed []string, standing bool) {
		t.Helper()
		var env struct {
			Changed []string `json:"changed"`
			After   struct {
				Standing bool `json:"standing"`
			} `json:"after"`
		}
		out := mustRun(t, "--json", "epic", "set", epic, flag)
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse: %v\n%s", err, out)
		}
		return env.Changed, env.After.Standing
	}
	if changed, standing := set("--standing"); !standing || !slices.Equal(changed, []string{"standing"}) {
		t.Errorf("--standing: standing = %v, changed = %v; want true and [standing]", standing, changed)
	}
	if out := mustRun(t, "epic", "ls"); !strings.Contains(out, "[standing]") {
		t.Errorf("epic ls must mark the declaration:\n%s", out)
	}
	if out := mustRun(t, "epic", "show", epic); !strings.Contains(out, "state:    open, standing\n") {
		t.Errorf("epic show must state the declaration:\n%s", out)
	}
	if changed, standing := set("--standing=false"); standing || !slices.Equal(changed, []string{"standing"}) {
		t.Errorf("--standing=false: standing = %v, changed = %v; want false and [standing]", standing, changed)
	}
	if out := mustRun(t, "epic", "ls"); strings.Contains(out, "[standing]") {
		t.Errorf("epic ls still marks a cleared declaration:\n%s", out)
	}
}
