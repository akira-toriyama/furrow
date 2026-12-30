package cli

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What `note --before` and `note --after` write, to a task and to an epic:
// core.InsertBeside has the places, and these the command around it.

const planned = "# a long one\n\n## Next plan\n\n- x\n\n**Notes the leads added**\n- y\n\n### Detail\n\n- twice\n- twice\n\n```sh\nrun it\n```\n"

func besideTargets(t *testing.T) []string {
	t.Helper()
	initStore(t)
	ids := []string{addTask(t, "a long one", "--body", planned), addEpic(t, "a long one", "--body", planned)}
	laterWrites(t, time.Hour)
	return ids
}

func TestNoteBesideALine(t *testing.T) {
	for _, id := range besideTargets(t) {
		was := shownUpdated(t, id)
		// Quotes, backticks and line breaks come in as they are, on stdin.
		text := "**\"New\" rule**: run `make \\ check`.\n\nIt has two paragraphs."
		out, code := runIn(t, text+"\n", "note", id, "--before", "Notes the leads", "-")
		if want := "noted " + id + " before \"**Notes the leads added**\"  a long one\n"; code != 0 || out != want {
			t.Fatalf("%s: note --before: exit %d, %q; want %q", id, code, out, want)
		}
		want := strings.Replace(planned, "**Notes", text+"\n\n**Notes", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}
		if now := shownUpdated(t, id); now == was {
			t.Errorf("%s: the note left updated at %s", id, was)
		}

		// The line reached and the side of it, for a caller that gave a part.
		env := parseEnvelope(t, mustRun(t, "--json", "note", id, "--after", "## Next", "first here"))
		if env["inserted"] != "first here" || env["after_line"] != "## Next plan" || env["before_line"] != nil || env["appended"] != nil {
			t.Errorf("%s: inserted %v, after_line %v, before_line %v, appended %v", id, env["inserted"], env["after_line"], env["before_line"], env["appended"])
		}
		env = parseEnvelope(t, mustRun(t, "--json", "note", id, "--before", "### Detail", "last here"))
		if env["inserted"] != "last here" || env["before_line"] != "### Detail" || env["after_line"] != nil {
			t.Errorf("%s: inserted %v, before_line %v, after_line %v", id, env["inserted"], env["before_line"], env["after_line"])
		}
		want = strings.Replace(want, "## Next plan\n", "## Next plan\n\nfirst here\n", 1)
		want = strings.Replace(want, "### Detail", "last here\n\n### Detail", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}

		// A long line is cut short in the text line, never in JSON.
		long := strings.Repeat("a long line ", 10) + "ends"
		mustRun(t, "note", id, long)
		if got := mustRun(t, "note", id, "--after", "line ends", "n"); !strings.Contains(got, " after \""+long[:60]+"…\"  ") {
			t.Errorf("%s: beside a long line: %q", id, got)
		}
		if env := parseEnvelope(t, mustRun(t, "--json", "note", id, "--after", "line ends", "n")); env["after_line"] != long {
			t.Errorf("%s: after_line = %v, want the whole line", id, env["after_line"])
		}
	}
}

func TestNoteBesideRefusalsWriteNothing(t *testing.T) {
	for _, id := range besideTargets(t) {
		note := func(args ...string) []string { return append([]string{"note", id}, args...) }

		// What stdin held is kept for the corrected command.
		r := unwritten(t, id, "x\n", note("--before", "notes the LEADS", "-")...)
		if r.Kind != "validation" || r.Subject != id || !slices.Equal(r.Candidates, []string{"**Notes the leads added**"}) || !strings.Contains(r.Msg, "is kept") {
			t.Errorf("%s: a line the body does not have: %+v; want the near line, and the kept file named", id, r)
		}
		if r := unwritten(t, id, "", note("--after", "- ", "x")...); r.Kind != "validation" || !slices.Equal(r.Candidates, []string{"- x", "- y", "- twice"}) {
			t.Errorf("%s: a text in several lines: %+v; want each line once", id, r)
		}
		if r := unwritten(t, id, "", note("--after", "run it", "x")...); !strings.Contains(r.Msg, "inside a code fence") {
			t.Errorf("%s: a place in a fence: %q", id, r.Msg)
		}
		for _, two := range [][]string{{"--before", "- x", "--after", "- y"}, {"--section", "Detail", "--before", "- x"}, {"--prepend", "--after", "- x"}} {
			if r := unwritten(t, id, "", note(append(two, "x")...)...); !strings.Contains(r.Msg, "each say where the paragraph goes") {
				t.Errorf("%s: %v: %q", id, two, r.Msg)
			}
		}
		for _, flag := range []string{"--before", "--after"} {
			if r := unwritten(t, id, "", note(flag, "", "x")...); !strings.Contains(r.Msg, "empty value") {
				t.Errorf("%s: %s '': %q", id, flag, r.Msg)
			}
		}
	}
}

// A heading put in beside a line is a note that names no section: written, and
// said when the body then holds it twice.
func TestNoteBesideSaysAHeadingIsRepeated(t *testing.T) {
	for _, id := range besideTargets(t) {
		stdout, stderr := mustSplit(t, "note", id, "--after", "- y", "### Detail\n\nb")
		if !strings.HasPrefix(stdout, "noted "+id) || !strings.Contains(stderr, id+" has the heading \"### Detail\" more than once now") {
			t.Errorf("%s: stdout %q, stderr %q", id, stdout, stderr)
		}
	}
}
