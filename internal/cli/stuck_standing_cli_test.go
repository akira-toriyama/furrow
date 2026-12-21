package cli

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// Two epics `next` reads (one active, one pinned) of the same shape — one open
// member, none actionable — differing in the standing declaration. Every read
// that says "stuck" must agree with revisit about both: the plain epic is stuck
// everywhere, the standing one nowhere.
func TestCLIStandingBoxIsStuckInNoRead(t *testing.T) {
	initStore(t)
	plain := addEpic(t, "plain epic", "-r", "o/r")
	addTask(t, "parked member", "--lane", "backlog", "-e", plain, "-r", "o/r")
	mustRun(t, "epic", "activate", plain)
	standing := addEpic(t, "standing epic")
	addTask(t, "awaiting triage", "--lane", "backlog", "-e", standing)
	if out, code := run(t, "epic", "set", standing, "--standing", "--pinned"); code != 0 {
		t.Fatalf("epic set --standing --pinned: exit %d:\n%s", code, out)
	}

	type flagged struct {
		ID    string `json:"id"`
		Stuck *bool  `json:"stuck"`
	}
	check := func(read, id string, got *bool) {
		t.Helper()
		if got == nil {
			t.Errorf("%s: %s carries no `stuck` key", read, id)
			return
		}
		if want := id == plain; *got != want {
			t.Errorf("%s: %s stuck = %v, want %v", read, id, *got, want)
		}
	}
	mustJSON := func(v any, args ...string) {
		t.Helper()
		out, code := run(t, append([]string{"--json"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
		if err := json.Unmarshal([]byte(out), v); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}

	var rows []flagged
	mustJSON(&rows, "epic", "ls")
	if len(rows) != 2 {
		t.Fatalf("epic ls: want both epics, got %+v", rows)
	}
	for _, r := range rows {
		check("epic ls", r.ID, r.Stuck)
	}

	for _, id := range []string{plain, standing} {
		var d flagged
		mustJSON(&d, "epic", "show", id)
		check("epic show", id, d.Stuck)

		var viaShow flagged
		mustJSON(&viaShow, "show", id)
		check("show <epic>", id, viaShow.Stuck)
	}

	var groups []struct {
		ID    *string `json:"id"`
		Stuck *bool   `json:"stuck"`
	}
	mustJSON(&groups, "ls", "--tree")
	seen := 0
	for _, g := range groups {
		if g.ID == nil {
			continue
		}
		seen++
		check("ls --tree", *g.ID, g.Stuck)
	}
	if seen != 2 {
		t.Fatalf("ls --tree: want both epics' groups, got %d", seen)
	}

	var boxes []flagged
	mustJSON(&boxes, "revisit", "--epics")
	if len(boxes) != 1 || boxes[0].ID != plain {
		t.Errorf("revisit --epics: want only %s, got %+v", plain, boxes)
	}
	// brief carries the flag twice: revisit's summary, and the pinned band's
	// rows (a mandate epic is standing + pinned, the shape that showed it).
	var brief struct {
		Pinned  []flagged `json:"pinned_epics"`
		Revisit struct {
			EpicStuck []string `json:"epic-stuck"`
		} `json:"revisit"`
	}
	mustJSON(&brief, "brief")
	if len(brief.Revisit.EpicStuck) != 1 || brief.Revisit.EpicStuck[0] != plain {
		t.Errorf("brief: revisit.epic-stuck = %v, want only %s", brief.Revisit.EpicStuck, plain)
	}
	if len(brief.Pinned) != 1 || brief.Pinned[0].ID != standing {
		t.Fatalf("brief: want the standing epic in the pinned band, got %+v", brief.Pinned)
	}
	check("brief pinned", standing, brief.Pinned[0].Stuck)

	// The human renderings: the marker rides the plain epic's line and no line
	// of the standing epic's.
	for _, args := range [][]string{{"epic", "ls"}, {"ls", "--tree"}} {
		out, code := run(t, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
		for _, line := range strings.Split(out, "\n") {
			marked := strings.Contains(line, "⚠ stuck")
			switch {
			case strings.Contains(line, plain) && !marked:
				t.Errorf("%v: the plain epic's line lost its marker: %q", args, line)
			case strings.Contains(line, standing) && marked:
				t.Errorf("%v: the standing epic's line is marked stuck: %q", args, line)
			}
		}
	}
	for _, id := range []string{plain, standing} {
		out, code := run(t, "epic", "show", id)
		if code != 0 {
			t.Fatalf("epic show %s: exit %d:\n%s", id, code, out)
		}
		if got, want := strings.Contains(out, "⚠ stuck"), id == plain; got != want {
			t.Errorf("epic show %s: stuck marker present = %v, want %v:\n%s", id, got, want, out)
		}
	}
}

// The exemption is about the flag, not about explaining an empty read: a
// standing epic that is the active focus hands `next` nothing just the same, so
// the note that says why still prints — without calling the epic stuck. The
// command it names runs, and lists every member with its reason: a lane is one
// as much as a dep, and a member can be in a repo the default scope hides.
func TestCLINextExplainsAnEmptyStandingFocus(t *testing.T) {
	hint := regexp.MustCompile("none are actionable; `furrow ([^`]+)`")
	for _, standing := range []bool{false, true} {
		initStore(t)
		mustRun(t, "config", "set", "default_repo", "o/r")
		box := addEpic(t, "the focus", "-r", "o/r")
		parked := addTask(t, "not yet ready", "--lane", "backlog", "-e", box, "-r", "o/r")
		dep := addTask(t, "outside the focus", "--lane", "backlog", "-r", "o/r")
		waiting := addTask(t, "needs the outside task", "--lane", "ready", "-e", box, "-r", "o/s")
		mustRun(t, "set", waiting, "--add-dep", dep)
		if standing {
			mustRun(t, "epic", "set", box, "--standing")
		}
		mustRun(t, "epic", "activate", box)

		_, stderr, code := runSplit(t, "next", "-r", "o/r")
		if code != 0 {
			t.Fatalf("standing=%v: next exit %d:\n%s", standing, code, stderr)
		}
		want := "note: focus " + box + ` "the focus" is stuck — it has open tasks but none are actionable`
		if standing {
			want = "note: focus " + box + ` "the focus" has open tasks but none are actionable`
		}
		if !strings.Contains(stderr, want) {
			t.Errorf("standing=%v: next must say why the focus is empty; want %q in:\n%s", standing, want, stderr)
		}

		named := hint.FindStringSubmatch(stderr)
		if named == nil {
			t.Fatalf("standing=%v: the note names no command:\n%s", standing, stderr)
		}
		out := mustRun(t, strings.Fields(named[1])...)
		for _, row := range []string{parked + "  [backlog]", waiting + "  [ready]", "blocked by: " + dep} {
			if !strings.Contains(out, row) {
				t.Errorf("standing=%v: `furrow %s` does not show %q:\n%s", standing, named[1], row, out)
			}
		}
	}
}
