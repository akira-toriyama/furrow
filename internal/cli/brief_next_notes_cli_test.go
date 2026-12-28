package cli

import (
	"strings"
	"testing"
)

// `brief` is the read a session starts with, and its `next (0/0)` said nothing
// of why: the sections do not hold it, and `next` had said it on stderr all along
// (t-yp8r). brief prints the notes of next's that none of its sections covers,
// word for word, and stdout does not change.
func TestBriefSaysWhyNextIsShort(t *testing.T) {
	const (
		lanes = "next reads only the lanes "
		focus = " by the active-epic scope — furrow next --all-epics"
		moved = " left to another repo's next (their assignee repo)"
	)
	for _, c := range []struct {
		name  string
		build func(t *testing.T)
		args  []string
		says  []string // the notes both print, in this order
	}{
		{"tasks wait outside next's lanes", func(t *testing.T) {
			initStore(t)
			addTask(t, "in the inbox")
			addTask(t, "in the backlog", "--lane", "backlog")
		}, nil, []string{lanes}},
		{"the focus has nothing to hand out and leaves another epic's task out", func(t *testing.T) {
			initStore(t)
			on, off := addEpic(t, "on"), addEpic(t, "off")
			mustRun(t, "epic", "move", on, "active")
			addTask(t, "planned", "-e", on, "--lane", "backlog")
			addTask(t, "another", "-e", off, "--lane", "ready")
		}, nil, []string{"note: 1 actionable task(s) in other epic(s) hidden" + focus, lanes}},
		{"another repo works the task", func(t *testing.T) {
			initStore(t)
			addTask(t, "handed over", "-r", "o/here", "--assignee-repo", "o/there", "--lane", "ready")
			addTask(t, "not queued", "-r", "o/here")
			addTask(t, "not yet", "-r", "o/here", "--lane", "ready", "--start", "2099-01-01")
		}, []string{"-r", "o/here"}, []string{lanes, "held back by a start date still ahead", "note: 1 actionable task(s) of o/here" + moved}},
		{"nothing is left out", func(t *testing.T) {
			initStore(t)
			addTask(t, "queued", "--lane", "ready")
		}, nil, nil},
		{"next lists a row, so the lanes are its plain meaning", func(t *testing.T) {
			initStore(t)
			addTask(t, "queued", "--lane", "ready")
			addTask(t, "in the inbox")
		}, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.build(t)
			_, next := mustSplit(t, append([]string{"next"}, c.args...)...)
			for _, args := range [][]string{{"brief"}, {"--json", "brief"}} {
				_, stderr := mustSplit(t, append(args, c.args...)...)
				lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
				if stderr == "" {
					lines = nil
				}
				if len(lines) != len(c.says) {
					t.Fatalf("%v: %d notes, want %d:\n%s", args, len(lines), len(c.says), stderr)
				}
				for i, want := range c.says {
					if !strings.Contains(lines[i], want) {
						t.Errorf("%v: note %d = %q, want %q in it", args, i, lines[i], want)
					}
					if !strings.Contains(next, lines[i]+"\n") {
						t.Errorf("%v: next words it otherwise:\n%s\nnext:\n%s", args, lines[i], next)
					}
				}
			}
		})
	}
}

// Beside rows, `next` alone counts what the focus hides: brief names the active
// epics above them, and a session starts with brief.
func TestBriefCountsWhatTheFocusHidesOnlyWhenNextIsEmpty(t *testing.T) {
	initStore(t)
	on, off := addEpic(t, "on"), addEpic(t, "off")
	mustRun(t, "epic", "move", on, "active")
	addTask(t, "the plan", "-e", on, "--lane", "ready")
	addTask(t, "another", "-e", off, "--lane", "ready")
	if _, stderr := mustSplit(t, "next"); !strings.Contains(stderr, "note: 1 actionable task(s) in other epic(s) hidden by the active-epic scope") {
		t.Errorf("next: stderr = %q", stderr)
	}
	if stdout, stderr := mustSplit(t, "brief"); !strings.Contains(stdout, on) || !strings.Contains(stdout, "next (1/1)") || stderr != "" {
		t.Errorf("brief: stderr = %q, want none beside:\n%s", stderr, stdout)
	}
}

// With no epic active, brief's header says that next has no focus, so the note
// adds only how much that hides.
func TestBriefCountsWhatNoActiveEpicHides(t *testing.T) {
	initStore(t)
	addTask(t, "planned", "-e", addEpic(t, "plan"), "--lane", "ready")
	addTask(t, "unfiled", "--lane", "ready")
	stdout, stderr := mustSplit(t, "brief")
	if !strings.Contains(stdout, "none active") {
		t.Errorf("the header should say that nothing is active:\n%s", stdout)
	}
	if want := "note: 2 actionable task(s) (1 in other epic(s), 1 unfiled) hidden by the active-epic scope — furrow next --all-epics\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}
