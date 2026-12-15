package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// setEnv is the slice of the set mutation envelope these tests read.
type setEnv struct {
	After struct {
		Status   string `json:"lane"`
		Priority int    `json:"priority"`
	} `json:"after"`
	Changed    []string `json:"changed"`
	Renumbered []struct {
		ID   string `json:"id"`
		From int    `json:"from_priority"`
		To   int    `json:"to_priority"`
	} `json:"renumbered"`
}

func TestSetLanePlusPositionCLI(t *testing.T) {
	initStore(t)
	addTask(t, "b", "--lane", "ready")      // ready: 100
	c := addTask(t, "c", "--lane", "ready") // ready: 110
	x := addTask(t, "x")

	got, code := run(t, "--json", "set", x, "--lane", "ready", "--before", c)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, got)
	}
	var env setEnv
	if err := json.Unmarshal(soleElement(t, got), &env); err != nil {
		t.Fatal(err)
	}
	if env.After.Status != "ready" || env.After.Priority != 105 {
		t.Errorf("after = %s/%d, want ready/105", env.After.Status, env.After.Priority)
	}
	has := map[string]bool{}
	for _, ch := range env.Changed {
		has[ch] = true
	}
	if !has["lane"] || !has["priority"] {
		t.Errorf("changed = %v, want both lane and priority", env.Changed)
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal([]byte(got), &raw)
	if _, ok := raw["renumbered"]; ok {
		t.Errorf("renumbered key present on a plain midpoint drop: %s", got)
	}
}

func TestSetRelativeRespaceCLI(t *testing.T) {
	initStore(t)
	b := addTask(t, "b", "--lane", "ready")
	c := addTask(t, "c", "--lane", "ready")
	x := addTask(t, "x")
	if _, code := run(t, "set", b, "--priority", "10"); code != 0 {
		t.Fatal("seed set --priority failed")
	}
	if _, code := run(t, "set", c, "--priority", "11"); code != 0 {
		t.Fatal("seed set --priority failed")
	}

	got, code := run(t, "--json", "set", x, "--lane", "ready", "--before", c)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, got)
	}
	var env setEnv
	if err := json.Unmarshal(soleElement(t, got), &env); err != nil {
		t.Fatal(err)
	}
	if env.After.Priority != 110 {
		t.Errorf("target priority = %d, want 110", env.After.Priority)
	}
	if len(env.Renumbered) != 2 {
		t.Fatalf("renumbered = %v, want the two respaced neighbors", env.Renumbered)
	}
	if env.Renumbered[0].ID != b || env.Renumbered[0].To != 100 || env.Renumbered[1].ID != c || env.Renumbered[1].To != 120 {
		t.Errorf("renumbered = %+v, want %s->100, %s->120", env.Renumbered, b, c)
	}
}

func TestSetPriorityCLIValidation(t *testing.T) {
	initStore(t)
	b := addTask(t, "b", "--lane", "ready")
	x := addTask(t, "x")

	// --priority is exclusive with --before/--after (cobra-enforced).
	if _, code := run(t, "set", x, "--priority", "5", "--before", b); code != 2 {
		t.Errorf("priority+before: exit %d, want 2", code)
	}
	// A relative target outside the destination lane is refused (no --lane: the
	// destination is x's own lane).
	if _, code := run(t, "set", x, "--before", b); code != 2 {
		t.Errorf("cross-lane target: exit %d, want 2", code)
	}
	// Absolute --priority combines with the other facets in one write.
	got, code := run(t, "--json", "set", x, "-p", "7", "--value", "3")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, got)
	}
	var env setEnv
	if err := json.Unmarshal(soleElement(t, got), &env); err != nil {
		t.Fatal(err)
	}
	if env.After.Priority != 7 {
		t.Errorf("priority = %d, want 7", env.After.Priority)
	}
}

// `set --add-label` and `add -l` write the SAME field, so they must split a
// value the same way. As a StringArray flag, `set --add-label "a,b"` stored the
// single label "a,b" — which no read filter can ever match, since `-l "a,b"`
// means "a OR b". The write produced data unreachable by the tool that wrote it.
//
// bite-exempt: characterisation — both flags already split; the test's other
// writer was `label --add`, which is gone.
func TestSetLabelFlagsSplitOnCommaLikeAdd(t *testing.T) {
	initStore(t)
	viaSet := addTask(t, "via set")
	viaAdd := addTask(t, "via add", "-l", "a,b")

	if _, code := run(t, "set", viaSet, "--add-label", "a,b"); code != 0 {
		t.Fatalf("set --add-label exit = %d", code)
	}

	out, code := run(t, "--json", "ls", "-l", "a")
	if code != 0 {
		t.Fatalf("ls -l a exit = %d:\n%s", code, out)
	}
	for _, id := range []string{viaSet, viaAdd} {
		if !strings.Contains(out, id) {
			t.Errorf("-l a must find %s — a comma value must become two labels:\n%s", id, out)
		}
	}
	// And the unsplit form must not exist as a label at all.
	if out, _ := run(t, "--json", "ls", "-l", "a,b"); strings.Count(out, `"id"`) != 2 {
		t.Errorf("-l a,b (OR) should match both tasks, got:\n%s", out)
	}
}
