package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// An active epic with only shelved members takes no slot in its repo, and one with
// only waiting members does, so `next` reaches the two by different roads. It says
// the same of both, and names the same command (t-dwnn).
func TestNextSaysOneThingOfAStuckEpic(t *testing.T) {
	initStore(t)
	said := map[string]string{}
	for _, c := range []struct{ lane, repo string }{{"icebox", "o/c"}, {"waiting", "o/w"}} {
		e := addEpic(t, "plan "+c.lane)
		addTask(t, "x", "-e", e, "-r", c.repo, "--lane", c.lane)
		mustRun(t, "epic", "move", e, "active")
		notes := nextNotes(t, "-r", c.repo)
		_, rest, ok := strings.Cut(notes, e+` "plan `+c.lane+`" is `)
		says, _, end := strings.Cut(rest, " shows what is in the way")
		if !ok || !end {
			t.Fatalf("%s: next does not say what the epic is:\n%s", c.lane, notes)
		}
		said[c.lane] = strings.ReplaceAll(says, e, "<epic>")
		if out := mustRun(t, onlyPrinted(t, notes, "ls")...); !strings.Contains(out, "["+c.lane+"]  x") {
			t.Errorf("%s: the command named does not list the member:\n%s", c.lane, out)
		}
	}
	const want = "stuck — no open members, and 1 of 1 parked rather than done; `furrow ls -e <epic> --tree --all-repos`"
	if said["icebox"] != want || said["waiting"] != want {
		t.Errorf("next says %q, want %q of both", said, want)
	}
}

// The epics one command moves are not each other's previous epic: a rename of the
// active lane moves them all to the new name, and each was offered a return to the
// old one. An epic the command does not name still is.
func TestEpicsMovedTogetherAreNoPreviousEpic(t *testing.T) {
	initStore(t)
	clockAt(t, 9)
	older, a, b := addEpicIn(t, "older", "me/one"), addEpicIn(t, "a", "me/one"), addEpicIn(t, "b", "me/one")
	mustRun(t, "epic", "move", a, b, "active")
	mustRun(t, "config", "set", "epic.lanes.order", "doing,active,shortlist,someday,standing,achieved,dropped")

	clockAt(t, 10)
	got := mustRun(t, "epic", "move", a, b, "doing")
	if strings.Contains(got, "return with") || strings.Count(got, "previous: unknown (no other inactive open epic in its repos was ever activated") != 2 {
		t.Errorf("neither epic may be sent back to the old lane:\n%s", got)
	}

	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	mustRun(t, "epic", "move", a, b, "active")
	var envs []struct {
		Previous *struct {
			ID string `json:"id"`
		} `json:"previous"`
	}
	out := mustRun(t, "--json", "epic", "move", a, b, "doing")
	if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 2 {
		t.Fatalf("parse (%v):\n%s", err, out)
	}
	for i, e := range envs {
		if e.Previous == nil || e.Previous.ID != older {
			t.Errorf("envelope %d: previous = %+v, want %s", i, e.Previous, older)
		}
	}
	// Moved alone, each is the other's previous epic, as ever.
	clockAt(t, 11)
	mustRun(t, "epic", "move", a, b, "active")
	mustRun(t, "epic", "move", a, "doing")
	if got := mustRun(t, "epic", "move", b, "doing"); !strings.Contains(got, "previous: "+a) {
		t.Errorf("a separate command names the epic left before it:\n%s", got)
	}
}

// `→ then` names the epic the plan leads to while there is work in it. With one
// active epic per repo every later link of a chain finds its slot held by the epic
// at work, so a held slot does not take the tag off.
func TestThenNamesOnlyAPlanWithWorkInIt(t *testing.T) {
	initExclusiveStore(t)
	a, b, c := addEpicIn(t, "a", "me/r1"), addEpicIn(t, "b", "me/r1"), addEpicIn(t, "c", "me/r1")
	mustRun(t, "epic", "set", a, "--successor", b)
	mustRun(t, "epic", "set", b, "--successor", c)
	mustRun(t, "epic", "move", a, "active")
	row := func(id string, args ...string) string {
		t.Helper()
		out := mustRun(t, args...)
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, id+"  0/1") {
				return line
			}
		}
		t.Fatalf("%v has no row of %s:\n%s", args, id, out)
		return ""
	}
	check := func(when, id, then string, args ...string) {
		t.Helper()
		line := row(id, args...)
		_, tag, _ := strings.Cut(line, "→ then ")
		if tag != then {
			t.Errorf("%s: %v tags %s with %q, want %q", when, args, id, tag, then)
		}
	}
	check("a chain", a, b, "epic", "ls")
	check("a chain", a, b, "brief")
	check("a chain, the slot held by its first epic", b, c, "epic", "ls")

	mustRun(t, "done", epicWork(t, c))
	check("the last link is all done", b, "", "epic", "ls")

	mustRun(t, "epic", "move", b, "dropped")
	check("past a closed link, to an all-done one", a, "", "epic", "ls")
	addTask(t, "more", "-e", c, "-r", "me/r1", "--lane", "backlog")
	check("past a closed link", a, c, "epic", "ls")
	check("past a closed link", a, c, "brief")

	mustRun(t, "epic", "move", c, "dropped")
	check("the whole chain is closed", a, "", "epic", "ls")
	check("the whole chain is closed", a, "", "brief")
}
