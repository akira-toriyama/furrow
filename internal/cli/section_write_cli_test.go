package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// What `note --section` and `edit --section` write, to a task and to an epic:
// the two share one body file and one meaning of a section.

const sectioned = "# a long one\n\nintro\n\n## Findings\n\n- x\n\n### Detail\n\ny\n\n## Result\n\n## Result (review)\n\nok\n"

var sectionedHeadings = []string{"## Findings", "### Detail", "## Result", "## Result (review)"}

// sectionTargets is a task and an epic that hold the sectioned body, on a
// board whose every later write is stamped an hour on.
func sectionTargets(t *testing.T) []string {
	t.Helper()
	initStore(t)
	ids := []string{addTask(t, "a long one", "--body", sectioned), addEpic(t, "a long one", "--body", sectioned)}
	laterWrites(t, time.Hour)
	return ids
}

func TestNoteSectionLandsWhereTheSectionEnds(t *testing.T) {
	for _, id := range sectionTargets(t) {
		was := shownUpdated(t, id)
		// After the section below it, and the line says which heading.
		if got, want := mustRun(t, "note", id, "--section", "Findings", "found: z\n\n"), "noted "+id+" in ## Findings  a long one\n"; got != want {
			t.Errorf("%s: note --section = %q, want %q", id, got, want)
		}
		want := strings.Replace(sectioned, "y\n\n## Result\n", "y\n\nfound: z\n\n## Result\n", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}
		if now := shownUpdated(t, id); now == was {
			t.Errorf("%s: a note to a section left updated at %s", id, was)
		}

		// How the heading begins is enough, so --json names the one reached.
		out, code := runIn(t, "### Sub\n\n- seen\n", "--json", "note", id, "--section", "Result (", "-")
		if code != 0 {
			t.Fatalf("%s: note --section - exit = %d:\n%s", id, code, out)
		}
		env := parseEnvelope(t, out)
		if env["section"] != "## Result (review)" || env["appended"] != "### Sub\n\n- seen" {
			t.Errorf("%s: section = %v, appended = %q; want the heading reached and the text", id, env["section"], env["appended"])
		}
		if got := readBody(t, id); got != want+"\n### Sub\n\n- seen\n" {
			t.Errorf("%s: body = %q, want the text after the last section", id, got)
		}

		// A heading with nothing under it yet, from a file.
		path := filepath.Join(t.TempDir(), "result.md")
		if err := os.WriteFile(path, []byte("done\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustRun(t, "note", id, "--section", "## Result", "--file", path)
		if got := readBody(t, id); !strings.Contains(got, "\n## Result\n\ndone\n\n## Result (review)\n") {
			t.Errorf("%s: body = %q, want the note under the bare heading", id, got)
		}
	}
}

// unwritten runs a write that must be refused, and fails unless the body and
// `updated` stand as they were.
func unwritten(t *testing.T, id, stdin string, args ...string) *core.Error {
	t.Helper()
	body, was := readBody(t, id), shownUpdated(t, id)
	fe, stdout := runErrIn(t, stdin, args...)
	if fe == nil || fe.Code != 2 || stdout != "" {
		t.Fatalf("%v: %+v, stdout %q; want exit 2 and nothing on stdout", args, fe, stdout)
	}
	if got := readBody(t, id); got != body {
		t.Errorf("%v: the refused write changed the body to %q", args, got)
	}
	if now := shownUpdated(t, id); now != was {
		t.Errorf("%v: the refused write moved updated from %s to %s", args, was, now)
	}
	return fe
}

func TestNoteSectionRefusalsWriteNothing(t *testing.T) {
	for _, id := range sectionTargets(t) {
		note := func(args ...string) []string { return append([]string{"note", id}, args...) }

		r := unwritten(t, id, "", note("--section", "Reslt", "x")...)
		if r.Kind != "section-not-found" || r.Subject != id || !slices.Equal(r.Candidates, sectionedHeadings) || !strings.Contains(r.Msg, "`furrow note "+id+" -`") {
			t.Errorf("%s: a heading the body does not have: %+v; want section-not-found, every heading, and how to add one", id, r)
		}
		// What stdin held is kept for the corrected command.
		if r := unwritten(t, id, "x\n", note("--section", "Reslt", "-")...); !strings.Contains(r.Msg, "is kept") {
			t.Errorf("%s: a refused note from stdin: %q; want the kept file named", id, r.Msg)
		}
		if r := unwritten(t, id, "", note("--section", "Res", "x")...); r.Kind != "section-ambiguous" || !slices.Equal(r.Candidates, []string{"## Result", "## Result (review)"}) {
			t.Errorf("%s: how two headings begin: %+v; want section-ambiguous and the two", id, r)
		}
		if r := unwritten(t, id, "", note("--section", "", "x")...); !strings.Contains(r.Msg, "empty value") {
			t.Errorf("%s: --section '': %q", id, r.Msg)
		}
		if r := unwritten(t, id, "", note("--section", "Result", "--prepend", "x")...); !strings.Contains(r.Msg, "--prepend and --section") {
			t.Errorf("%s: --section with --prepend: %q", id, r.Msg)
		}
		if r := unwritten(t, id, "", note("--section", "Findings", "```\nx")...); r.Kind != "validation" || !strings.Contains(r.Msg, "code fence open") {
			t.Errorf("%s: a fence left open ahead of a heading: %+v", id, r)
		}
		if r := unwritten(t, id, "", note("--section", "Findings", "## Result\n\nr")...); r.Kind != "section-ambiguous" || !slices.Equal(r.Candidates, []string{"## Result"}) || !strings.Contains(r.Msg, "a second time") {
			t.Errorf("%s: a note that gives the body a heading it holds a second time: %+v", id, r)
		}
	}
}

// A note with a heading is refused where the body ends in a fence or a
// comment nothing closes: the heading would land in it, and neither
// --outline nor --section would find it. The note that closes it goes in.
func TestNoteRefusesAHeadingIntoAnOpenFence(t *testing.T) {
	initStore(t)
	for open, closer := range map[string]string{"```": "```", "<!--": "-->"} {
		body := "# open\n\nx\n\n" + open + "\nopen\n"
		for _, id := range []string{addTask(t, "open", "--body", body), addEpic(t, "open", "--body", body)} {
			r := unwritten(t, id, "", "note", id, "## C\n\nc")
			if r.Kind != "validation" || r.Subject != id || !strings.Contains(r.Msg, "opened on its line 5") || !strings.Contains(r.Msg, "a line of "+closer+" alone") {
				t.Errorf("%s %s: a heading into an open %s: %+v", id, open, open, r)
			}
			mustRun(t, "note", id, "a line without a heading")
			if out, code := runIn(t, closer+"\n\n## C\n\nc\n", "note", id, "-"); code != 0 {
				t.Fatalf("%s %s: the note that closes it: exit %d\n%s", id, open, code, out)
			}
			if got := mustRun(t, "show", id, "--outline"); !strings.HasSuffix(got, "  ## C\n") {
				t.Errorf("%s %s: the note that closes it: --outline = %q, want ## C", id, open, got)
			}
		}
	}
}

// A lane move's note is held to the same rule as `note`: its heading would
// land in the fence or the comment the body ends in. Nothing moves either.
func TestLaneNoteRefusesAHeadingIntoAnOpenFence(t *testing.T) {
	initStore(t)
	for open, closer := range map[string]string{"```": "```", "<!--": "-->"} {
		body := "# open\n\nx\n\n" + open + "\nopen\n"
		for _, args := range [][]string{{"done", "", "--note"}, {"move", "", "ready", "--note"}, {"set", "", "--lane", "ready", "--note"}} {
			id := addTask(t, "open", "--body", body)
			args = append(slices.Clone(args), "## 結果\n\nok")
			args[1] = id
			r := unwritten(t, id, "", args...)
			if r.Kind != "validation" || r.Subject != id || !strings.Contains(r.Msg, "opened on its line 5") || !strings.Contains(r.Msg, "a line of "+closer+" alone") {
				t.Errorf("%v into an open %s: %+v", args[0], open, r)
			}
			if got := mustRun(t, "--json", "show", id); !strings.Contains(got, `"lane": "backlog"`) && !strings.Contains(got, `"lane": "inbox"`) {
				t.Errorf("%v: the refused note moved the task: %s", args[0], got)
			}
			args[len(args)-1] = closer + "\n\n## 結果\n\nok"
			mustRun(t, args...)
			if got := mustRun(t, "show", id, "--outline"); !strings.HasSuffix(got, "  ## 結果\n") {
				t.Errorf("%v: the note that closes it: --outline = %q, want ## 結果", args[0], got)
			}
		}
	}
	// One refused body refuses the whole close, and no note lands.
	open, plain := addTask(t, "open", "--body", "# open\n\n```\nopen\n"), addTask(t, "plain", "--body", "# plain\n")
	was := readBody(t, plain)
	if fe, _ := runErr(t, "done", plain, open, "--note", "## 結果\n\nok"); fe == nil || fe.Subject != open {
		t.Errorf("done of two, one open: %+v; want the open one refused", fe)
	}
	if got := readBody(t, plain); got != was {
		t.Errorf("done of two, one open: the other body is now %q", got)
	}
}

// `note --prepend` puts the note ahead of the rest of the body, so a note that
// leaves a fence or a comment open would take all of it in: refused, and a
// note that closes it goes in. With nothing after it, the note is the end of
// the body, as a plain note is.
func TestPrependRefusesAnOpenFence(t *testing.T) {
	initStore(t)
	body := "# open\n\nintro\n\n## A\n\na\n"
	for _, id := range []string{addTask(t, "open", "--body", body), addEpic(t, "open", "--body", body)} {
		for open, closer := range map[string]string{"```": "```", "<!--": "-->"} {
			r := unwritten(t, id, open+"\nx\n", "note", id, "--prepend", "-")
			if r.Kind != "validation" || r.Subject != id || !strings.Contains(r.Msg, "opened on its line 1") || !strings.Contains(r.Msg, "a line of "+closer+" alone") {
				t.Errorf("%s: a prepend that leaves %s open: %+v", id, open, r)
			}
		}
		mustRun(t, "note", id, "--prepend", "```\nx\n```")
		if got := mustRun(t, "show", id, "--outline"); !strings.HasSuffix(got, "  ## A\n") {
			t.Errorf("%s: a prepend that closes its fence: --outline = %q, want ## A", id, got)
		}
	}
	for _, id := range []string{addTask(t, "bare", "--body", "# bare\n"), addEpic(t, "bare", "--body", "# bare\n")} {
		if out, code := runIn(t, "```\nx\n", "note", id, "--prepend", "-"); code != 0 {
			t.Errorf("%s: a prepend to a body of its title alone: exit %d\n%s", id, code, out)
		}
	}
}

// A note that names no section is written when it gives the body a heading it
// already holds (a record that adds a section of the same heading again and
// again is how notes are used), and a `note:` line says --section can no
// longer name it. A note to a section is refused instead.
func TestNoteSaysAHeadingIsRepeated(t *testing.T) {
	initStore(t)
	body := "# r\n\n## A\n\na\n"
	says := func(id string) string {
		return "note: " + id + " has the heading \"## A\" more than once now: a --section that names it is section-ambiguous until one of them reads otherwise\n"
	}
	for _, id := range []string{addTask(t, "r", "--body", body), addEpic(t, "r", "--body", body)} {
		for _, args := range [][]string{{"note", id, "## A\n\nb"}, {"note", id, "--prepend", "## A\n\nb"}} {
			stdout, stderr := mustSplit(t, args...)
			if !strings.HasPrefix(stdout, "noted "+id) || !strings.Contains(stderr, says(id)) {
				t.Errorf("%v: stdout %q, stderr %q; want the note written and %q", args, stdout, stderr, says(id))
			}
		}
		if _, stderr := mustSplit(t, "note", id, "## B\n\nb"); strings.Contains(stderr, "more than once") {
			t.Errorf("%s: a new heading: stderr %q", id, stderr)
		}
	}
	id := addTask(t, "r", "--body", body)
	if _, stderr := mustSplit(t, "done", id, "--note", "## A\n\nb"); !strings.Contains(stderr, says(id)) {
		t.Errorf("done --note: stderr %q; want %q", stderr, says(id))
	}
}

func TestEditSectionReplacesOneSection(t *testing.T) {
	for _, id := range sectionTargets(t) {
		was := shownUpdated(t, id)
		// Read the section, change it, write it back: the heading comes with it.
		read := mustRun(t, "show", id, "--section", "Findings")
		if out, code := runIn(t, strings.Replace(read, "- x", "- x (checked)", 1), "edit", id, "--section", "Findings", "--body", "-"); code != 0 || out != "edited "+id+" in ## Findings  a long one\n" {
			t.Errorf("%s: edit --section = %q (exit %d)", id, out, code)
		}
		want := strings.Replace(sectioned, "- x", "- x (checked)", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}
		stamped := shownUpdated(t, id)
		if stamped == was {
			t.Errorf("%s: a replaced section left updated at %s", id, was)
		}

		// What was read, written back as it is, writes nothing.
		laterWrites(t, 2*time.Hour)
		for _, mode := range [][]string{nil, {"--json"}} {
			args := append(slices.Clone(mode), "edit", id, "--section", "Findings", "--body", "-")
			out, code := runIn(t, mustRun(t, "show", id, "--section", "Findings"), args...)
			if code != 0 {
				t.Fatalf("%v exit = %d:\n%s", args, code, out)
			}
			if mode == nil {
				if out != "unchanged "+id+" in ## Findings  a long one\n" {
					t.Errorf("%s: the same section again = %q", id, out)
				}
			} else if env := parseEnvelope(t, out); env["section"] != "## Findings" || env["replaced_bytes"] != nil {
				t.Errorf("%s: the same section again --json: section %v, replaced_bytes %v; want the heading and no count", id, env["section"], env["replaced_bytes"])
			}
		}
		if got, now := readBody(t, id), shownUpdated(t, id); got != want || now != stamped {
			t.Errorf("%s: the same section again wrote: body %q, updated %s (was %s)", id, got, now, stamped)
		}

		// Without its heading, the text goes under the one that is there, and
		// the count is the section's, as --outline has it.
		out, code := runIn(t, "\nall done\n\n", "--json", "edit", id, "--section", "## Result", "--body", "-")
		if code != 0 {
			t.Fatalf("%s: edit --section without the heading exit = %d:\n%s", id, code, out)
		}
		want = strings.Replace(want, "## Result\n\n## Result (review)", "## Result\n\nall done\n\n## Result (review)", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}
		env := parseEnvelope(t, out)
		var outlined float64
		for _, h := range *readPart(t, "show", id, "--outline").Outline {
			if h.Heading == "## Result" {
				outlined = float64(h.Bytes)
			}
		}
		if env["section"] != "## Result" || env["replaced_bytes"] != outlined || outlined != float64(len("## Result\n\nall done\n\n")) {
			t.Errorf("%s: section %v, replaced_bytes %v; want ## Result and the %v bytes --outline counts", id, env["section"], env["replaced_bytes"], outlined)
		}

		// A first line of the section's level is its new heading, from a file.
		path := filepath.Join(t.TempDir(), "result.md")
		if err := os.WriteFile(path, []byte("## Result (final)\n\nall done\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, wantLine := mustRun(t, "edit", id, "--section", "## Result", "--body-file", path), "edited "+id+" in ## Result (final)  a long one\n"; got != wantLine {
			t.Errorf("%s: a reworded heading = %q, want %q", id, got, wantLine)
		}
		want = strings.Replace(want, "## Result\n\nall done", "## Result (final)\n\nall done", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}

		// The stamp of the read guards a section as it guards a body.
		current := shownUpdated(t, id)
		if r := unwritten(t, id, "", "edit", id, "--section", "Detail", "--body", "z", "--expect-updated", was); r.Kind != "stale-read" {
			t.Errorf("%s: a section written from an old read: %+v; want stale-read", id, r)
		}
		mustRun(t, "edit", id, "--section", "Detail", "--body", "z", "--expect-updated", current)
		if got := readBody(t, id); !strings.Contains(got, "\n### Detail\n\nz\n\n## Result (final)\n") {
			t.Errorf("%s: body = %q, want the section written from the current read", id, got)
		}
	}
}

func TestEditSectionRefusalsWriteNothing(t *testing.T) {
	for _, id := range sectionTargets(t) {
		edit := func(args ...string) []string { return append([]string{"edit", id}, args...) }

		r := unwritten(t, id, "", edit("--section", "Reslt", "--body", "x")...)
		if r.Kind != "section-not-found" || r.Subject != id || !slices.Equal(r.Candidates, sectionedHeadings) || !strings.Contains(r.Msg, "`furrow note "+id+" -`") {
			t.Errorf("%s: a heading the body does not have: %+v; want section-not-found, every heading, and how to add one", id, r)
		}
		if r := unwritten(t, id, "", edit("--section", "Res", "--body", "x")...); r.Kind != "section-ambiguous" || !slices.Equal(r.Candidates, []string{"## Result", "## Result (review)"}) {
			t.Errorf("%s: how two headings begin: %+v; want section-ambiguous and the two", id, r)
		}
		// The whole body, handed over for one section of it.
		if r := unwritten(t, id, sectioned, edit("--section", "Findings", "--body", "-")...); r.Kind != "validation" || !strings.Contains(r.Msg, "above the level") {
			t.Errorf("%s: the whole body for one section: %+v", id, r)
		}
		if r := unwritten(t, id, "", edit("--section", "Detail", "--body", "z\n\n## Next\n\nx")...); r.Kind != "validation" || !strings.Contains(r.Msg, `"## Next"`) {
			t.Errorf("%s: a replacement that holds a second section: %+v", id, r)
		}
		// A heading reworded to one the body holds: neither could be named after it.
		if r := unwritten(t, id, "", edit("--section", "Findings", "--body", "## Result\n\nr")...); r.Kind != "section-ambiguous" || r.Subject != id || !slices.Equal(r.Candidates, []string{"## Result"}) || !strings.Contains(r.Msg, `"## Result" a second time`) {
			t.Errorf("%s: a replacement that gives the body a heading it holds a second time: %+v", id, r)
		}
		if r := unwritten(t, id, "", edit("--section", "Findings")...); !strings.Contains(r.Msg, "--body / --body-file") {
			t.Errorf("%s: --section with no replacement: %q", id, r.Msg)
		}
		if r := unwritten(t, id, "", edit("--section", "", "--body", "x")...); !strings.Contains(r.Msg, "empty value") {
			t.Errorf("%s: --section '': %q", id, r.Msg)
		}
		if r := unwritten(t, id, " \n", edit("--section", "Findings", "--body", "-")...); !strings.Contains(r.Msg, "empty") {
			t.Errorf("%s: an empty replacement: %q", id, r.Msg)
		}
	}
}

// `note --help` and `edit --help` are where a caller learns the flag: each
// names the two kinds a section that cannot be written is refused with.
func TestSectionWriteHelpNamesTheRefusals(t *testing.T) {
	for _, cmd := range []string{"note", "edit"} {
		help := mustRun(t, cmd, "--help")
		for _, want := range []string{"--section", "section-not-found", "section-ambiguous", "in ## <heading>", "`section`"} {
			if !strings.Contains(help, want) {
				t.Errorf("`furrow %s --help` does not say %q", cmd, want)
			}
		}
	}
}
