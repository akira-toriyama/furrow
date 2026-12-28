package cli

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// `epic move <epic> active` read the same the second time, so a session could
// not tell that another had opened the epic before it. The epic writes say so in
// the task writes' words: `unchanged`, and `noted` when only the --note landed.
func TestAnEpicWriteThatChangesNothingSaysSo(t *testing.T) {
	initStore(t)
	e, other := addEpic(t, "box"), addEpic(t, "other")
	for _, c := range []struct {
		args string
		want string
	}{
		{"move " + e + " active", e + "  box\n"},
		{"move " + e + " active", "unchanged " + e + "  box\n"},
		{"move " + e + " active --note again", "noted " + e + "  box\n"},
		{"move " + e + " " + other + " active", "unchanged " + e + "  box\n" + other + "  other\n"},
		{"set " + e + " --goal g --add-label x", e + "  box\n"},
		{"set " + e + " --goal g --add-label x", "unchanged " + e + "  box\n"},
		{"set " + e + " --anchor 2027-01-04", e + "  box\nanchor 2027-01-04\n"},
		{"set " + e + " --anchor 2027-01-04", "unchanged " + e + "  box\nanchor 2027-01-04 (unchanged)\n"},
	} {
		if out := mustRun(t, append([]string{"epic"}, strings.Fields(c.args)...)...); out != c.want {
			t.Errorf("epic %s printed\n%s\nwant\n%s", c.args, out, c.want)
		}
	}
	first, _, _ := strings.Cut(mustRun(t, "epic", "done", e), "\n")
	if first != e+"  box" {
		t.Errorf("the close printed %q", first)
	}
	if out := mustRun(t, "epic", "done", e); out != "unchanged "+e+"  box\n" {
		t.Errorf("a second epic done printed\n%s", out)
	}
	if out := mustRun(t, "epic", "done", e, "--note", "n"); out != "noted "+e+"  box\n" {
		t.Errorf("a second epic done --note printed\n%s", out)
	}
	if out := mustRun(t, "epic", "move", e, "dropped"); out != e+"  box\n" {
		t.Errorf("a move between two closed lanes is a change, got\n%s", out)
	}
	// --activate opens the other epic, and the line of the first is its own.
	mustRun(t, "epic", "move", other, "someday")
	if out := mustRun(t, "epic", "move", e, "dropped", "--activate", other); !strings.HasPrefix(out, "unchanged "+e+"  box\nopened: "+other) {
		t.Errorf("epic move --activate printed\n%s", out)
	}
}

var epicNoteLine = regexp.MustCompile(`(?m)^note: (\d+) .* — furrow (.*)$`)

// The line a note of `epic ls` or `epic search` names lists what the note
// counted, whatever flags the read had: with a bare `epic ls --all` named under
// --all-repos and a bare `epic ls --all-repos` under --all, the two notes led to
// each other and never to the closed epic (t-mw9e).
func TestTheNotesOfAnEpicReadNameALineThatShowsWhatTheyCount(t *testing.T) {
	pointerRepoLayout(t)
	addEpicIn(t, "here", "me/demo")
	closed := addEpicIn(t, "closed there", "me/other")
	mustRun(t, "epic", "done", closed)
	addEpicIn(t, "open there", "me/other")
	mustRun(t, "epic", "add", "nowhere", "-l", "red,blue")
	mustRun(t, "epic", "set", closed, "--add-label", "red")

	rows := func(args ...string) (n int, stderr string) {
		so, se := mustSplit(t, append([]string{"--ndjson"}, args...)...)
		return strings.Count(so, "\n"), se
	}
	for _, read := range []string{
		"epic ls", "epic ls --all", "epic ls --all-repos", "epic ls -r me/other", "epic ls -r me/other --all",
		"epic ls -l red", "epic ls --all-repos -l red", "epic ls --all -l red,blue", "epic ls --lane achieved", "epic ls --lane someday,achieved",
		"epic search there", "epic search there -r me/demo", "epic search ere -l red", "epic search ^clo.* --regex", "epic search where --lane someday", "epic search -- -x",
	} {
		listed, stderr := rows(strings.Fields(read)...)
		counted := map[string]int{} // by the line named: both scope notes name one
		for _, m := range epicNoteLine.FindAllStringSubmatch(stderr, -1) {
			if strings.HasPrefix(m[2], "epic ") { // not the tasks that match too
				n, _ := strconv.Atoi(m[1])
				counted[m[2]] += n
			}
		}
		for line, hidden := range counted {
			if got, _ := rows(shellWords(line)...); got != listed+hidden {
				t.Errorf("%s lists %d and counts %d more, and %q lists %d", read, listed, hidden, line, got)
			}
		}
	}
	// From every read, the notes lead to the closed epic of the other repo.
	for _, at := range []string{"epic ls", "epic ls --all", "epic ls --all-repos", "epic ls -r me/other"} {
		for step := 0; ; step++ {
			so, se := mustSplit(t, strings.Fields(at)...)
			if strings.Contains(so, closed) {
				break
			}
			m := epicNoteLine.FindStringSubmatch(se)
			if m == nil || step > 2 {
				t.Fatalf("no way from %q to %s:\n%s", at, closed, se)
			}
			at = m[2]
		}
	}
}
