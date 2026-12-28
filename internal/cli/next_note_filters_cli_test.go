package cli

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// The line a note of next's names keeps the filters of the read, so it lists what
// the note counted. A bare `furrow next --lanes …` listed the other tasks too.
func TestTheReadANoteNamesKeepsTheFilters(t *testing.T) {
	initStore(t)
	plan, other := addEpic(t, "the plan"), addEpic(t, "other plan")
	for _, in := range []struct{ repo, lane, label string }{
		{"o/a", "inbox", "x"}, {"o/a", "backlog", "p q"}, {"o/b", "inbox", "x"}, {"o/b", "backlog", "y"},
	} {
		addTask(t, "planned", "-e", plan, "-r", in.repo, "--lane", in.lane, "-l", in.label)
		addTask(t, "elsewhere", "-e", other, "-r", in.repo, "--lane", in.lane, "-l", in.label)
		addTask(t, "in no epic", "--unfiled", "-r", in.repo, "--lane", in.lane, "-l", in.label)
	}
	mustRun(t, "config", "set", "default_repo", "o/a")
	mustRun(t, "epic", "move", plan, "active")

	lists := func(line []string) int {
		t.Helper()
		var rows []struct{ ID string }
		out := mustRun(t, append([]string{"--json"}, line...)...)
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("parse %v: %v\n%s", line, err, out)
		}
		return len(rows)
	}
	for _, c := range []struct {
		args []string
		n    string
		line string
	}{
		{[]string{"next", "-e", "the plan", "-n1"}, "2", "next -e the plan --lanes inbox,backlog"},
		{[]string{"next", "-e", other, "--all-repos", "--json"}, "4", "next -e " + other + " --all-repos --lanes inbox,backlog"},
		{[]string{"next", "-l", "x,y", "-l", "p q"}, "4", "next -l x,y -l p q --lanes inbox,backlog"},
		{[]string{"next", "-r", "o/b", "-q", "label:x", "-q", "-lane:backlog"}, "2", "next -r o/b -q label:x -q -lane:backlog --lanes inbox"},
		{[]string{"next", "--all-epics"}, "6", "next --all-epics --lanes inbox,backlog"},
		{[]string{"brief", "-e", other, "-l", "x", "--stale-days", "3"}, "1", "next -e " + other + " -l x --lanes inbox"},
		{[]string{"brief", "--all-repos", "-n", "1"}, "8", "next --all-repos --lanes inbox,backlog"},
	} {
		_, stderr := mustSplit(t, c.args...)
		_, note, ok := strings.Cut(stderr, "next reads only the lanes ready, in-progress: ")
		if !ok || !strings.HasPrefix(note, c.n+" task(s) with every dep done wait outside them") {
			t.Errorf("%v: want a note of %s tasks:\n%s", c.args, c.n, stderr)
			continue
		}
		line := onlyPrinted(t, note, "next")
		if got := strings.Join(line, " "); got != c.line {
			t.Errorf("%v names `%s`, want `%s`", c.args, got, c.line)
		}
		if got := lists(line); c.n != strconv.Itoa(got) {
			t.Errorf("%v counts %s, and `%s` lists %d", c.args, c.n, strings.Join(line, " "), got)
		}
	}

	// The note on the focus names a next too.
	for _, id := range []string{plan, other} {
		addTask(t, "queued", "-e", id, "-r", "o/a", "--lane", "ready", "-l", "z")
	}
	addTask(t, "queued without the label", "-e", other, "-r", "o/a", "--lane", "ready")
	if notes := nextNotes(t, "-l", "z", "--lanes", "ready"); !strings.Contains(notes, "note: 1 actionable task(s) in other epic(s) hidden by the active-epic scope — furrow next -l z --lanes ready --all-epics\n") {
		t.Errorf("the note on the focus drops the filters:\n%s", notes)
	}
	if n := lists([]string{"next", "-l", "z", "--lanes", "ready", "--all-epics"}); n != 2 {
		t.Errorf("the read it names lists %d, want the one shown and the one hidden", n)
	}
}

// `next -e` and `brief -e` of an epic whose tasks are another repo's came back
// empty without a word. They count what the repo scope hides as `ls -e` does, and
// the read they name lists it.
func TestAReadOfOneEpicSaysWhatTheRepoScopeHides(t *testing.T) {
	initStore(t)
	e := addEpic(t, "Alpha")
	addTask(t, "ready", "-e", e, "-r", "o/b", "--lane", "ready", "-l", "x")
	addTask(t, "not queued", "-e", e, "-r", "o/b", "--lane", "inbox")
	addTask(t, "finished", "-e", e, "-r", "o/b", "--lane", "done")
	addTask(t, "of no epic", "--unfiled", "-r", "o/b", "--lane", "ready")
	mustRun(t, "config", "set", "default_repo", "o/a")
	notes := func(args ...string) string {
		t.Helper()
		_, stderr := mustSplit(t, args...)
		return stderr
	}

	_, ls, _ := strings.Cut(notes("ls", "-e", e), "note: ")
	const count = "2 task(s) outside o/a hidden — "
	if !strings.HasPrefix(ls, count) {
		t.Fatalf("fixture: ls -e says %q", ls)
	}
	for _, args := range [][]string{{"next"}, {"brief"}, {"--json", "next"}, {"--json", "brief"}} {
		if got, want := notes(append(args, "-e", e)...), "note: "+count+"furrow ls -e "+e+" --all-repos\n"; got != want {
			t.Errorf("%v -e: stderr = %q, want %q", args, got, want)
		}
		if got, want := notes(append(args, "-e", e, "-l", "x")...), "note: 1 task(s) outside o/a hidden — furrow ls -e "+e+" -l x --all-repos\n"; got != want {
			t.Errorf("%v -e -l: stderr = %q, want %q", args, got, want)
		}
		// The whole board hides nothing, and without -e the repo is what is asked about.
		for _, more := range [][]string{{"-e", e, "--all-repos"}, {}} {
			if got := notes(append(args, more...)...); strings.Contains(got, "outside o/a") {
				t.Errorf("%v %v: stderr = %q", args, more, got)
			}
		}
	}
	if got := mustRun(t, "ls", "-e", e, "--all-repos"); strings.Count(got, "(o/b)") != 2 {
		t.Errorf("the read named must list the two:\n%s", got)
	}
	if got, want := notes("next", "-e", e, "--lanes", "inbox"), "note: 1 task(s) outside o/a hidden — furrow ls -e "+e+" --lane inbox --all-repos\n"; got != want {
		t.Errorf("next --lanes: stderr = %q, want %q", got, want)
	}

	// A draft is hidden too, and a task handed to this repo is not.
	addTask(t, "a draft", "-e", e, "--lane", "inbox", "--draft")
	addTask(t, "handed here", "-e", e, "-r", "o/b", "--assignee-repo", "o/a", "--lane", "ready")
	for _, cmd := range []string{"next", "brief"} {
		got := notes(cmd, "-e", e)
		if !strings.Contains(got, "note: 1 draft(s) hidden — furrow ls -e "+e+" -q is:draft --all-repos") || !strings.Contains(got, "note: "+count) {
			t.Errorf("%s -e: want the draft and the two tasks:\n%s", cmd, got)
		}
	}
}

// A checkout of one repo asks about another with -r, and the read a note names
// keeps to it: without the -r the line listed the checkout's own tasks, or none.
func TestTheReadANoteNamesKeepsTheRepo(t *testing.T) {
	initStore(t)
	addTask(t, "handed over", "-r", "o/b", "--assignee-repo", "o/c", "--lane", "ready", "-l", "x")
	addTask(t, "handed over, no label", "-r", "o/b", "--assignee-repo", "o/c", "--lane", "ready")
	addTask(t, "not yet", "-r", "o/b", "--lane", "ready", "--start", "2099-01-01", "-l", "x")
	addTask(t, "not yet, no label", "-r", "o/b", "--lane", "ready", "--start", "2099-01-01")
	mustRun(t, "config", "set", "default_repo", "o/a")
	for _, cmd := range []string{"next", "brief"} {
		_, stderr := mustSplit(t, cmd, "-r", "o/b", "-l", "x")
		for _, c := range []struct{ note, read, title string }{
			{"note: 1 task(s) held back by a start date still ahead — furrow ", "ls -l x -r o/b -q ", "not yet  [x]"},
			{"note: 1 actionable task(s) of o/b left to another repo's next (their assignee repo) — furrow ", "next -l x --all-repos -q 'repo:o/b ", "handed over  [x]"},
		} {
			_, rest, ok := strings.Cut(stderr, c.note)
			line, _, _ := strings.Cut(rest, "\n")
			if !ok || !strings.HasPrefix(line, c.read) {
				t.Errorf("%s: want %q and a read that keeps the filters:\n%s", cmd, c.note, stderr)
				continue
			}
			if got := mustRun(t, shellWords(line)...); strings.Count(got, "(o/b)") != 1 || !strings.Contains(got, c.title) {
				t.Errorf("%s: `furrow %s` must list the one task counted:\n%s", cmd, line, got)
			}
		}
	}
}
