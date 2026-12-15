package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// t-5r9g: `epic add <epic> <task>` is the other first-time mistake (the agent
// means "put this task into that epic"). The usage error must say which
// command does that, and when the arguments look like ids it names the exact
// call in candidates. A multi-word unquoted title gets the quoting hint and no
// candidate.
func TestEpicAddWithIDsPointsAtSetEpic(t *testing.T) {
	initStore(t)
	task := addTask(t, "a task")
	box := addEpic(t, "an epic")

	fe, _ := runErr(t, "epic", "add", box, task)
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("epic add <epic> <task>: want exit 2, got %+v", fe)
	}
	if !strings.Contains(fe.Msg, "set") || !strings.Contains(fe.Msg, "-e") {
		t.Errorf("message must point at `set -e`: %q", fe.Msg)
	}
	want := "furrow set " + task + " -e " + box
	if !slices.Contains(fe.Candidates, want) {
		t.Errorf("candidates = %v, want to contain %q", fe.Candidates, want)
	}

	fe, _ = runErr(t, "epic", "add", "two", "words", "here")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("epic add with an unquoted title: want exit 2, got %+v", fe)
	}
	if !strings.Contains(fe.Msg, "quote") {
		t.Errorf("message must say to quote the title: %q", fe.Msg)
	}
	if len(fe.Candidates) != 0 {
		t.Errorf("an unquoted title has no concrete remedy; candidates = %v", fe.Candidates)
	}

	// The one-argument call is untouched.
	if _, code := run(t, "epic", "add", "a quoted title"); code != 0 {
		t.Errorf("epic add with one title: exit %d", code)
	}
}
