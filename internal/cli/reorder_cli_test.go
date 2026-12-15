package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// `set --priority` / `--before` / `--after` is the one way to place a task in
// its lane (the `reorder` command is gone, t-gcj5): these pin what it reports.

// bite-exempt: characterisation — `set --before` already did this beside
// `reorder`; with `reorder` gone this is the pin that is left.
func TestSetPositionCLIMidpoint(t *testing.T) {
	initStore(t)
	addTask(t, "a")
	b := addTask(t, "b")
	c := addTask(t, "c") // inbox: a=100, b=110, c=120

	got := mustRun(t, "--json", "set", c, "--before", b)
	var envs []setEnvelope
	if err := json.Unmarshal([]byte(got), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("want one envelope: %v\n%s", err, got)
	}
	env := envs[0]
	if env.After.Priority != 105 {
		t.Errorf("priority = %d, want 105", env.After.Priority)
	}
	if len(env.Changed) != 1 || env.Changed[0] != "priority" {
		t.Errorf("changed = %v, want [priority]", env.Changed)
	}
	// No respace happened, so the envelope must not carry a renumbered key.
	if strings.Contains(got, "renumbered") {
		t.Errorf("renumbered key present on a plain midpoint move: %s", got)
	}
}

// bite-exempt: characterisation, as TestSetPositionCLIMidpoint.
func TestSetPositionCLIRespace(t *testing.T) {
	initStore(t)
	a := addTask(t, "a")
	b := addTask(t, "b")
	c := addTask(t, "c")
	// Exhaust the gap between a and b.
	mustRun(t, "set", a, "--priority", "10")
	mustRun(t, "set", b, "--priority", "11")

	got, se, code := runSplit(t, "--json", "set", c, "--before", b)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, got)
	}
	var envs []setEnvelope
	if err := json.Unmarshal([]byte(got), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("want one envelope: %v\n%s", err, got)
	}
	env := envs[0]
	if env.After.Priority != 110 {
		t.Errorf("target priority = %d, want 110", env.After.Priority)
	}
	if len(env.Renumbered) != 2 {
		t.Fatalf("renumbered = %v, want the two respaced neighbors", env.Renumbered)
	}
	if env.Renumbered[0].ID != a || env.Renumbered[0].From != 10 || env.Renumbered[0].To != 100 {
		t.Errorf("renumbered[0] = %+v, want %s 10->100", env.Renumbered[0], a)
	}
	if env.Renumbered[1].ID != b || env.Renumbered[1].From != 11 || env.Renumbered[1].To != 120 {
		t.Errorf("renumbered[1] = %+v, want %s 11->120", env.Renumbered[1], b)
	}
	if !strings.Contains(se, "respaced 2") {
		t.Errorf("stderr must note the respace, got: %q", se)
	}
}

// bite-exempt: characterisation, as TestSetPositionCLIMidpoint.
func TestSetPositionCLIValidation(t *testing.T) {
	initStore(t)
	a := addTask(t, "a")
	b := addTask(t, "b")

	// Absolute and relative are exclusive, and so are the two relative sides.
	if _, code := run(t, "set", a, "--priority", "50", "--before", b); code != 2 {
		t.Errorf("absolute+relative: exit %d, want 2", code)
	}
	if _, code := run(t, "set", a, "--before", b, "--after", b); code != 2 {
		t.Errorf("--before with --after: exit %d, want 2", code)
	}
	// Relative order across lanes is refused.
	mustRun(t, "move", b, "ready")
	if _, code := run(t, "set", a, "--before", b); code != 2 {
		t.Errorf("cross-lane: exit %d, want 2", code)
	}
	// A missing relative target is a not-found (exit 1), like any requested id.
	if _, code := run(t, "set", a, "--after", "t-none"); code != 1 {
		t.Errorf("missing ref: exit %d, want 1", code)
	}
	// The absolute form sets the integer as given.
	if env := setOne(t, a, "--priority", "42"); env.After.Priority != 42 {
		t.Errorf("absolute priority = %d, want 42", env.After.Priority)
	}
}
