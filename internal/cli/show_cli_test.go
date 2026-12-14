package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// soleElement unwraps the --json output of a command that takes a LIST of ids
// (done / move / set: an array at every arity) when the test passed one: it
// asserts a one-element array and returns that element's raw JSON for the
// caller's own struct. `show` takes one id and emits one object, so its
// output is parsed directly.
func soleElement(t *testing.T, out string) []byte {
	t.Helper()
	var arr []json.RawMessage
	if err := json.Unmarshal([]byte(out), &arr); err != nil {
		t.Fatalf("--json must be an array (a command that takes <id>... emits one): %v\n%s", err, out)
	}
	if len(arr) != 1 {
		t.Fatalf("want a one-element array, got %d elements:\n%s", len(arr), out)
	}
	return arr[0]
}

// jsonIDs parses a JSON task array and returns the ids in order.
func jsonIDs(t *testing.T, s string) []string {
	t.Helper()
	var arr []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		t.Fatalf("parse task array: %v\n%s", err, s)
	}
	ids := []string{}
	for _, e := range arr {
		ids = append(ids, e.ID)
	}
	return ids
}

// `show <id>` handles one thing, so --json is that thing: an object a caller
// reads a key off directly. It was a one-element array (the signature said
// `<id>...`), and one single-id read in six was parsed as the object it now is
// (t-zea4: 33 of 206 over two months, each in a fresh session).
func TestShowJSONIsOneObject(t *testing.T) {
	initStore(t)
	a := addTask(t, "task a")

	out, code := run(t, "--json", "show", a)
	if code != 0 {
		t.Fatalf("show exit=%d:\n%s", code, out)
	}
	var item map[string]any
	if err := json.Unmarshal([]byte(out), &item); err != nil {
		t.Fatalf("--json must be an object: %v\n%s", err, out)
	}
	if item["id"] != a || item["title"] != "task a" {
		t.Errorf("want the object carrying %s, got:\n%s", a, out)
	}
	if _, ok := item["body_text"]; !ok {
		t.Errorf("show carries the body unless --no-body:\n%s", out)
	}
}

// --ndjson is the same object on one line.
func TestShowNDJSONIsOneLine(t *testing.T) {
	initStore(t)
	a := addTask(t, "task a", "--body", "SECRETBODY")

	for _, args := range [][]string{{"--ndjson", "show", a}, {"--ndjson", "show", a, "--no-body"}} {
		out, code := run(t, args...)
		if code != 0 {
			t.Fatalf("%v exit=%d:\n%s", args, code, out)
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		var item map[string]any
		if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &item) != nil || item["id"] != a {
			t.Errorf("%v should emit exactly one JSON object line:\n%s", args, out)
		}
		if _, hasBody := item["body_text"]; hasBody != (len(args) == 3) {
			t.Errorf("%v: body_text present = %v:\n%s", args, hasBody, out)
		}
	}
}

// A second id is bad usage, and the refusal names the read that does take
// several — with the caller's own ids in it, so the retry is a paste. Nothing
// is read: one found id out of two would otherwise look like an answer.
//
// The read it names must return EVERY id it was given, whatever `ls` hides by
// default: here one task is outside the board's repo scope and one is closed.
// A change to ls's defaults that drops either fails this test until the hint
// (showManyHint) names the flag that brings it back.
func TestShowRefusesASecondID(t *testing.T) {
	initStore(t)
	a := addTask(t, "task a", "-r", "o/a")
	b := addTask(t, "task b", "-r", "o/b")
	mustRun(t, "done", b)
	mustRun(t, "config", "set", "default_repo", "o/a")

	for _, flags := range [][]string{{"--json"}, {"--ndjson"}, {}} {
		fe, out := runErr(t, append(append(flags, "show"), a, b)...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation {
			t.Fatalf("%v show <id> <id> want kind validation exit 2, got %+v", flags, fe)
		}
		if out != "" {
			t.Errorf("%v: a refused show prints nothing on stdout, got:\n%s", flags, out)
		}
		if !strings.Contains(fe.Msg, "`"+showManyHint([]string{a, b})+"`") {
			t.Errorf("the refusal should name %q, got %q", showManyHint([]string{a, b}), fe.Msg)
		}
	}
	// The read it names is real: run it as spelled (the quotes are the
	// shell's) and both rows come back.
	hint := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(showManyHint([]string{a, b}), "furrow "), "'", ""))
	stdout, _, code := runSplit(t, hint...)
	if got := jsonIDs(t, stdout); code != 0 || len(got) != 2 {
		t.Errorf("%v should return both rows, got %v (exit %d)", hint, got, code)
	}

	if fe, _ := runErr(t, "show"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("show with no id want exit 2, got %+v", fe)
	}
}

func TestShowNoBodyOmitsBodyTextKey(t *testing.T) {
	initStore(t)
	a := addTask(t, "task a", "--body", "SECRETBODY")

	out, code := run(t, "--json", "show", a, "--no-body")
	if code != 0 {
		t.Fatalf("show --no-body exit=%d:\n%s", code, out)
	}
	if strings.Contains(out, "body_text") || strings.Contains(out, "SECRETBODY") {
		t.Errorf("--no-body must drop the body_text key entirely:\n%s", out)
	}
}

func TestShowNoBodyHumanOmitsBodySection(t *testing.T) {
	initStore(t)
	a := addTask(t, "task a", "--body", "SECRETBODY")

	out, code := run(t, "show", a, "--no-body")
	if code != 0 {
		t.Fatalf("show --no-body exit=%d:\n%s", code, out)
	}
	if strings.Contains(out, "SECRETBODY") {
		t.Errorf("--no-body human output must omit the body section:\n%s", out)
	}
	if !strings.Contains(out, "task a") {
		t.Errorf("--no-body must still print the metadata:\n%s", out)
	}
}

// A miss prints nothing on stdout — there is no found half of one id — and the
// error is the single-id shape: the id in subject, no details unless the
// archive holds it (archived_read_cli_test.go).
func TestShowMissIsNotFoundWithNothingOnStdout(t *testing.T) {
	initStore(t)
	addTask(t, "task a")

	for _, flags := range [][]string{{"--json"}, {"--ndjson"}, {}} {
		fe, out := runErr(t, append(append(flags, "show"), "t-zzzz1")...)
		if fe == nil || fe.Code != core.CodeNotFound || fe.Kind != core.KindNotFound {
			t.Fatalf("%v: a miss want kind not-found exit 1, got %+v", flags, fe)
		}
		if fe.Subject != "t-zzzz1" || fe.Msg != "t-zzzz1 names no task and no epic" {
			t.Errorf("%v: the miss should name the id, got %+v", flags, fe)
		}
		if fe.Details != nil {
			t.Errorf("%v: a plain miss carries no details, got %#v", flags, fe.Details)
		}
		if out != "" {
			t.Errorf("%v: a miss prints nothing on stdout, got:\n%s", flags, out)
		}
	}
}

func TestShowBacklinksJSON(t *testing.T) {
	initStore(t)
	target := addTask(t, "target task")
	other := addTask(t, "other task")
	mentioner := addTask(t, "the mentioner", "--body", "see [["+target+"]]")

	type shown struct {
		ID          string `json:"id"`
		MentionedBy []struct {
			ID string `json:"id"`
		} `json:"mentioned_by"`
	}
	read := func(id string) shown {
		t.Helper()
		var v shown
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id, "--backlinks")), &v); err != nil {
			t.Fatalf("parse show %s --backlinks: %v", id, err)
		}
		return v
	}
	if v := read(target); len(v.MentionedBy) != 1 || v.MentionedBy[0].ID != mentioner {
		t.Errorf("target should be mentioned by %s, got %+v", mentioner, v.MentionedBy)
	}
	if v := read(other); v.MentionedBy == nil {
		t.Errorf("mentioned_by must be [] (never null) for an unmentioned task")
	}

	out, code := run(t, "--json", "show", target, "--backlinks", "--no-body")
	if code != 0 {
		t.Fatalf("show --no-body --backlinks exit=%d:\n%s", code, out)
	}
	if strings.Contains(out, "body_text") {
		t.Errorf("--no-body must drop body_text even with --backlinks:\n%s", out)
	}
	if !strings.Contains(out, "mentioned_by") {
		t.Errorf("--backlinks must keep mentioned_by with --no-body:\n%s", out)
	}
}
