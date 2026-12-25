package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What `edit --replace` writes and refuses, to a task and to an epic. Where a
// replacement lands in a body is core.ReplaceText's, and tested there.

const tabled = "# a long one\n\nintro\n\n| port | state |\n| 80 | open |\n| 81 | open |\n\nNext: `measure`.\n"

func tabledTargets(t *testing.T) []string {
	t.Helper()
	initStore(t)
	ids := []string{addTask(t, "a long one", "--body", tabled), addEpic(t, "a long one", "--body", tabled)}
	laterWrites(t, time.Hour)
	return ids
}

func TestEditReplaceChangesTheStringsItNames(t *testing.T) {
	for _, id := range tabledTargets(t) {
		was := shownUpdated(t, id)
		const two = `{"old": "| 81 | open |", "new": "| 81 | <shut> |"}` + "\n\n" + `{"new": "Next: write.\n\n- 二つ目 $x", "old": "Next: ` + "`measure`" + `."}` + "\n"
		want := strings.NewReplacer("| 81 | open |", "| 81 | <shut> |", "Next: `measure`.", "Next: write.\n\n- 二つ目 $x").Replace(tabled)
		if out, code := runIn(t, two, "edit", id, "--replace", "-"); code != 0 || out != "edited "+id+"  a long one\n" {
			t.Errorf("%s: edit --replace - = %q (exit %d)", id, out, code)
		}
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}
		stamped := shownUpdated(t, id)
		if stamped == was {
			t.Errorf("%s: a replacement left updated at %s", id, was)
		}

		// Sent again it is refused, whichever way the first run left the text.
		laterWrites(t, 2*time.Hour)
		if r := unwritten(t, id, two, "edit", id, "--replace", "-"); r.Kind != "validation" || !strings.Contains(r.Msg, "`new` is there already") || !strings.Contains(r.Msg, "is kept") {
			t.Errorf("%s: the same replacements again: %+v", id, r)
		}

		// From a file, with the count in --json and no other effect key.
		path := filepath.Join(t.TempDir(), "changes.ndjson")
		if err := os.WriteFile(path, []byte(`{"old":"intro\n","new":"intro\n\nmore\n"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env := parseEnvelope(t, mustRun(t, "--json", "edit", id, "--replace", path))
		if env["replacements"] != float64(1) || env["replaced_bytes"] != nil || env["section"] != nil {
			t.Errorf("%s: --json = %v, want replacements 1 alone", id, env)
		}
		want = strings.Replace(want, "intro\n", "intro\n\nmore\n", 1)
		if got := readBody(t, id); got != want {
			t.Errorf("%s: body = %q, want %q", id, got, want)
		}
		if r := unwritten(t, id, "", "edit", id, "--replace", path); !strings.Contains(r.Msg, "reads `new` already") {
			t.Errorf("%s: an insertion again: %+v", id, r)
		}

		// A body that reads the same afterwards is not written.
		stamped = shownUpdated(t, id)
		laterWrites(t, 3*time.Hour)
		const same = `{"old":"intro","new":"x-intro"}` + "\n" + `{"old":"x-intro","new":"intro"}` + "\n"
		if out, code := runIn(t, same, "edit", id, "--replace", "-", "--expect-updated", was); code != 0 || out != "unchanged "+id+"  a long one\n" {
			t.Errorf("%s: replacements that undo each other = %q (exit %d)", id, out, code)
		}
		out, code := runIn(t, same, "--json", "edit", id, "--replace", "-")
		if env := parseEnvelope(t, out); code != 0 || env["replacements"] != nil {
			t.Errorf("%s: the same --json: %v (exit %d), want no replacements key", id, env, code)
		}
		if got, now := readBody(t, id), shownUpdated(t, id); got != want || now != stamped {
			t.Errorf("%s: wrote: body %q, updated %s (was %s)", id, got, now, stamped)
		}

		// A stamp that was passed is judged.
		if r := unwritten(t, id, `{"old":"intro","new":"x"}`, "edit", id, "--replace", "-", "--expect-updated", was); r.Kind != "stale-read" {
			t.Errorf("%s: an old stamp: %+v, want stale-read", id, r)
		}
	}
}

func TestEditReplaceRefusalsWriteNothing(t *testing.T) {
	for _, id := range tabledTargets(t) {
		// The first of two is not left behind when the second is refused.
		r := unwritten(t, id, `{"old":"intro","new":"x"}`+"\n"+`{"old":"open","new":"shut"}`+"\n", "edit", id, "--replace", "-")
		want := map[string]any{"replacement": 2, "old_matches": 2, "new_matches": 0}
		if r.Kind != "validation" || r.Subject != id || !mapsEqual(r.Details, want) || !strings.Contains(r.Msg, "replacement 2 of 2: `old` is in 2 places") {
			t.Errorf("%s: a text in two places: %+v; want details %v", id, r, want)
		}
		// The title is the entity's own command's.
		rename := "`furrow set " + id + " --title "
		if strings.HasPrefix(id, "e-") {
			rename = "`furrow epic set " + id + " --title "
		}
		if r := unwritten(t, id, `{"old":"a long one","new":"a short one"}`, "edit", id, "--replace", "-"); !strings.Contains(r.Msg, rename) {
			t.Errorf("%s: the title line: %q, want it to name %s", id, r.Msg, rename)
		}

		for stdin, says := range map[string]string{
			"":                                         "no replacements in the input",
			`{"old":"intro"}`:                          `line 1: "new" is missing`,
			"\n" + `{"new":"x"}`:                       `line 2: "old" is missing`,
			`{"old":"","new":"x"}`:                     `line 1: "old" is empty`,
			`{"old":"intro","new":null}`:               `line 1: "new" must be a string, got null`,
			`{"old":["intro"],"new":"x"}`:              `line 1: "old" must be a string, got ["intro"]`,
			`{"old":"a","new":"b","n":1}`:              "line 1: unknown field(s) n (valid: old, new)",
			`{"Old":"intro","new":"b"}`:                "line 1: unknown field(s) Old",
			`{"old":"a","new":"b","old":1}`:            `line 1: the key "old" is written twice`,
			`[{"old":"intro","new":"x"}]`:              "line 1: not a JSON object, one replacement per line",
			"null":                                     "line 1: not a JSON object, one replacement per line",
			"{\"old\":\"intro\n\",\"new\":\"x\"}":      `inside its text a line break is written \n, a double quote \" and a backslash \\`,
			`{"old":"intro","new":"` + "`\\bx`" + `"}`: `line 1: "new" has \b in it, which JSON reads as a control character and not as a backslash and a letter; double the backslash (\\b)`,
			`{"old":"a\\\f","new":"x"}`:                `line 1: "old" has \f in it`,
		} {
			if r := unwritten(t, id, stdin, "edit", id, "--replace", "-"); r.Kind != "validation" || !strings.Contains(r.Msg, "--replace") || !strings.Contains(r.Msg, says) {
				t.Errorf("%s: %q: %+v; want %q", id, stdin, r, says)
			}
		}

		// Beside another way to write the body, before stdin is read.
		for _, other := range [][]string{{"--body", "x"}, {"--body-file", "x.md"}, {"--section", "Plan"}} {
			if r := unwritten(t, id, `{"old":"intro","new":"x"}`, append([]string{"edit", id, "--replace", "-"}, other...)...); !strings.Contains(r.Msg, "pass it alone") || strings.Contains(r.Msg, "stdin") {
				t.Errorf("%s: with %v: %q", id, other, r.Msg)
			}
		}
		if r := unwritten(t, id, "", "edit", id, "--replace", `{"old":"intro","new":"x"}`); !strings.Contains(r.Msg, "`furrow edit "+id+" --replace -`") {
			t.Errorf("%s: the replacements as the value: %q", id, r.Msg)
		}
		if r := unwritten(t, id, "", "edit", "a long one", "--replace", "{}"); strings.HasPrefix(id, "e-") && !strings.Contains(r.Msg, "`furrow edit 'a long one' --replace -`") {
			t.Errorf("%s: the replacements as the value, the epic by its title: %q", id, r.Msg)
		}
		if r := unwritten(t, id, "", "edit", id, "--replace", ""); !strings.Contains(r.Msg, "empty value") {
			t.Errorf("%s: --replace '': %q", id, r.Msg)
		}
		if r := unwritten(t, id, "", "edit", id, "--replace", filepath.Join(t.TempDir(), "none")); !strings.Contains(r.Msg, "--replace: open ") {
			t.Errorf("%s: a file that is not there: %q", id, r.Msg)
		}
	}
}

// A text with backslashes and quotes in it goes in as JSON spells it, the
// characters `\b` would make included when they are named by number.
func TestEditReplaceReadsEscapesAsJSONDoes(t *testing.T) {
	initStore(t)
	id := addTask(t, "x", "--body", "the regex `\\bfoo\\b`, \"quoted\"\n")
	in := `{"old":"` + "`\\\\bfoo\\\\b`" + `, \"quoted\"","new":"C:\\back\\new \u0008"}`
	if out, code := runIn(t, in, "edit", id, "--replace", "-"); code != 0 || readBody(t, id) != "the regex C:\\back\\new \b\n" {
		t.Errorf("exit %d, body %q\n%s", code, readBody(t, id), out)
	}
}

// An epic's heading in words of its own is its body's: `epic set --title`
// leaves it alone, so the body is where it changes.
func TestEditReplaceChangesAnEpicsOwnHeading(t *testing.T) {
	initStore(t)
	id := addEpic(t, "a long title for the list", "--body", "# short\n\nintro\n")
	if out, code := runIn(t, `{"old":"# short","new":"# brief"}`, "edit", id, "--replace", "-"); code != 0 || readBody(t, id) != "# brief\n\nintro\n" {
		t.Errorf("exit %d, body %q\n%s", code, readBody(t, id), out)
	}
}

// `note` takes `-` as its text; `edit` has a flag for each thing stdin can be,
// and says so to a caller who wrote it note's way.
func TestEditWithASecondArgumentNamesTheFlags(t *testing.T) {
	for _, id := range sectionTargets(t) {
		for _, args := range [][]string{{"-"}, {"--section", "Result", "-"}, {"--replace", "x.ndjson", "-"}, {"--section", "Result", "(review)", "--body", "x"}} {
			r := unwritten(t, id, "x\n", append([]string{"edit", id}, args...)...)
			if !strings.Contains(r.Msg, "`--body -`") || !strings.Contains(r.Msg, "`--replace -`") {
				t.Errorf("%s: %v: %q", id, args, r.Msg)
			}
		}
	}
}

func TestEditHelpStatesTheReplaceContract(t *testing.T) {
	help := strings.Join(strings.Fields(mustRun(t, "edit", "--help")), " ") // wherever its lines break
	for _, want := range []string{
		"--replace - <<'EOF'", `{"old": "<text>", "new": "<text>"}`, "exactly one place", "{replacement, old_matches, new_matches}",
		"`furrow set <id> --title`", "`furrow epic set <id> --title`", "`replacements`", "--expect-updated is not needed",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow edit --help lacks %q", want)
		}
	}
}
