package cli

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A repo beside an id has one answer on every command: an id is found wherever
// it lives, and the line to type. `epic move` had none, its variadic <epic>
// being read as the lane; done, move and set told a caller who had named the
// task how to select tasks; and -ro/r, joined, was any unknown flag (t-mw9e).
func TestARepoBesideAnIDIsAnsweredWithTheLineToType(t *testing.T) {
	initStore(t)
	id, epic := addTask(t, "one"), addEpic(t, "box")
	const drop = "an id is found wherever it lives, so drop the flag: `"
	for _, c := range []struct{ typed, line string }{
		{"epic move " + epic + " active -r o/a", "epic move " + epic + " active"},
		{"epic move -r o/a " + epic + " shortlist --note x", "epic move " + epic + " shortlist --note x"},
		{"epic show " + epic + " -ro/a", "epic show " + epic},
		{"show " + id + " -ro/a --json", "show " + id + " --json"},
		{"show " + id + " --repo o/a", "show " + id},
		{"note " + id + " text --all-repos", "note " + id + " text"},
		{"move " + id + " ready -r o/a", "move " + id + " ready"},
		{"move --repo=o/a " + id + " backlog", "move " + id + " backlog"},
		{"set " + id + " --value 3 -r o/a", "set " + id + " --value 3"},
		{"set " + id + " -ro/a --value 4", "set " + id + " --value 4"},
		{"done " + id + " -ro/a", "done " + id},
	} {
		line := "furrow " + c.line
		fe, _ := runErr(t, strings.Fields(c.typed)...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, drop+line+"`") || len(fe.Candidates) != 1 || fe.Candidates[0] != line {
			t.Errorf("%s = %+v, want exit 2 with the line %s", c.typed, fe, line)
			continue
		}
		mustRun(t, strings.Fields(c.line)...)
	}

	// `set -r` can have meant the repo to write, and names that too; alone it
	// can have meant nothing else.
	const attach = "attach a repo with --add-repo <repo>"
	if fe, _ := runErr(t, "set", id, "--value", "3", "-r", "o/a"); fe == nil || !strings.Contains(fe.Msg, "`, or "+attach) {
		t.Errorf("set --value -r = %+v, want --add-repo named too", fe)
	}
	if fe, _ := runErr(t, "set", id, "-r", "o/a"); fe == nil || !strings.Contains(fe.Msg, "`set` has no -r: "+attach) || strings.Contains(fe.Msg, "drop the flag") || len(fe.Candidates) != 0 {
		t.Errorf("set -r alone = %+v, want --add-repo and no line that edits nothing", fe)
	}
	// Without an id the caller is selecting.
	for _, typed := range []string{"done -r o/a", "move ready -r o/a", "set --value 3 -r o/a", "done -r o/a -q is:stale", "move ready -q is:stale -r o/a"} {
		if fe, _ := runErr(t, strings.Fields(typed)...); fe == nil || !strings.Contains(fe.Msg, "select another repo's tasks with --all-repos -q 'repo:<repo>'") {
			t.Errorf("%s = %+v, want how to select", typed, fe)
		}
	}
	// `-r` joined to a word that is no repo is a slip in some other flag.
	if fe, _ := runErr(t, "show", id, "-raw"); fe == nil || !strings.Contains(fe.Msg, "`furrow show` takes ") {
		t.Errorf("show -raw = %+v, want the flags there are", fe)
	}
}
