package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

func epicRefBoard(t *testing.T) (boxOne, boxTwo, task string) {
	t.Helper()
	initStore(t)
	boxOne = addEpicWithAnchor(t, "epic one", "")
	boxTwo = addEpicWithAnchor(t, "epic two", "")
	task = addTask(t, "member", "-e", boxOne)
	return
}

// A task read handed an epic ref fails as `epic show` would: an ambiguous title
// is epic-ambiguous with the candidates (it used to fold into "1 of 1 ids not
// found", exit 1, candidates lost); an epic-shaped id naming no epic is
// epic-not-found at exit 2 like every other reader; a LIVE epic's id says it is
// an epic and points at `epic show`; a task miss stays not-found exit 1.
func TestShowReportsABoxRefAsTheBoxResolutionWould(t *testing.T) {
	boxOne, boxTwo, _ := epicRefBoard(t)
	fe, _ := runErr(t, "show", "epic")
	if fe == nil || fe.Kind != core.KindEpicAmbiguous || fe.Code != core.CodeValidation || !slices.Contains(fe.Candidates, boxOne) || !slices.Contains(fe.Candidates, boxTwo) {
		t.Errorf("show <ambiguous title> = %+v; want epic-ambiguous exit 2 naming both epics", fe)
	}
	fe, _ = runErr(t, "show", "e-nope0")
	if fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation {
		t.Errorf("show e-nope0 = %+v; want epic-not-found exit 2", fe)
	}
	if out, code := run(t, "--json", "show", boxOne, "--no-body"); code != 0 || !strings.Contains(out, boxOne) {
		t.Errorf("show <epic id> still reads the epic: %d\n%s", code, out)
	}
	fe, _ = runErr(t, "show", "t-nope0")
	if fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound {
		t.Errorf("show t-nope0 = %+v; want not-found exit 1", fe)
	}
}

// One kind, one exit code: epic-not-found is exit 2 on every command that
// resolves an epic ref (show used to say exit 1 for the same kind).
func TestEpicNotFoundExitsTheSameEverywhere(t *testing.T) {
	_, _, task := epicRefBoard(t)
	for _, args := range [][]string{
		{"show", "e-nope0"},
		{"epic", "show", "e-nope0"},
		{"epic", "set", "e-nope0", "--goal", "x"},
		{"ls", "-e", "e-nope0"},
		{"ls", "-q", "epic:e-nope0"},
		{"set", task, "-e", "e-nope0"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation {
			t.Errorf("%v = %+v; want epic-not-found exit 2", args, fe)
		}
	}
}

// `furrow epic foo` is an unknown subcommand with the known names in
// candidates, like `config foo` and the root (it was a bare validation
// error with no candidates).
func TestEpicUnknownSubcommandNamesTheKnownOnes(t *testing.T) {
	initStore(t)
	fe, _ := runErr(t, "epic", "foo")
	if fe == nil || fe.Kind != core.KindUnknownSubcommand || fe.Code != core.CodeValidation || !slices.Contains(fe.Candidates, "add") || !slices.Contains(fe.Candidates, "activate") {
		t.Errorf("epic foo = %+v; want unknown-subcommand with the subcommands as candidates", fe)
	}
	if out, code := run(t, "epic"); code != 0 || !strings.Contains(out, "Usage") {
		t.Errorf("a bare `epic` still prints help: %d\n%s", code, out)
	}
}

// `ls <epic>`, with --tree or without, names both spellings that take an epic
// instead of "unknown command": ls takes no argument.
func TestLsPositionalNamesTheFlag(t *testing.T) {
	boxOne, _, _ := epicRefBoard(t)
	for _, args := range [][]string{{"ls", boxOne}, {"ls", "--tree", boxOne}} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "ls -e "+boxOne) || !strings.Contains(fe.Msg, "ls --tree -e "+boxOne) {
			t.Errorf("%v = %+v; want a refusal naming `ls -e` and `ls --tree -e`", args, fe)
		}
	}
	if out, code := run(t, "ls", "--tree", "-e", boxOne); code != 0 {
		t.Errorf("ls --tree -e <epic> works: %d\n%s", code, out)
	}
}

// `epic add <task> <epic>` in either order points at the exact `set -e`
// call, by resolution: the reversed spelling used to propose `set <epic> -e
// <task>`, and ids that did not exist got a call too. A title spelling of the
// epic resolves as well.
func TestEpicAddRedirectResolvesEitherOrder(t *testing.T) {
	boxOne, _, task := epicRefBoard(t)
	want := "furrow set " + task + " -e " + boxOne
	for _, args := range [][]string{{task, boxOne}, {boxOne, task}, {"epic one", task}} {
		fe, _ := runErr(t, append([]string{"epic", "add"}, args...)...)
		if fe == nil || fe.Code != core.CodeValidation || !slices.Equal(fe.Candidates, []string{want}) {
			t.Errorf("epic add %v = %+v; want candidates [%s]", args, fe, want)
		}
	}
	for _, args := range [][]string{{"t-nope0", boxOne}, {task, "e-nope0"}, {task, boxOne, "extra"}} {
		fe, _ := runErr(t, append([]string{"epic", "add"}, args...)...)
		if fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("epic add %v = %+v; want exit 2", args, fe)
		}
		if len(args) == 2 && len(fe.Candidates) != 0 {
			t.Errorf("epic add %v must not propose a call for an id that does not exist: %v", args, fe.Candidates)
		}
	}
}

// `note` and `edit` take either entity, and answered a ref several epics match
// as a task miss — not-found exit 1, "task not found", no candidates — where
// `show` answers epic-ambiguous exit 2 with them. The three read a ref one
// way (app.routeRef).
func TestNoteAndEditAnswerAnAmbiguousEpicRefAsShowDoes(t *testing.T) {
	boxOne, boxTwo, _ := epicRefBoard(t)
	for _, ref := range []string{"epic", "e-"} { // a shared title word, a shared id prefix
		for _, args := range [][]string{
			{"show", ref},
			{"note", ref, "x"},
			{"edit", ref, "--body", "x"},
			{"edit", ref},
		} {
			fe, _ := runErr(t, args...)
			if fe == nil || fe.Kind != core.KindEpicAmbiguous || fe.Code != core.CodeValidation || !slices.Equal(fe.Candidates, []string{boxOne, boxTwo}) && !slices.Equal(fe.Candidates, []string{boxTwo, boxOne}) {
				t.Errorf("%q = %+v; want epic-ambiguous exit 2 with both epics as candidates", args, fe)
			}
		}
	}
	// An empty note is still refused before any lookup, whatever the ref.
	if fe, _ := runErr(t, "note", "epic", " "); fe == nil || fe.Kind != core.KindValidation {
		t.Errorf("note <ambiguous> <blank> = %+v; want the empty-note refusal", fe)
	}
	// And the sides the prefix suggests are where they were.
	if fe, _ := runErr(t, "note", "e-nope0", "x"); fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation {
		t.Errorf("note e-nope0 = %+v; want epic-not-found exit 2", fe)
	}
	if fe, _ := runErr(t, "note", "t-nope0", "x"); fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound {
		t.Errorf("note t-nope0 = %+v; want not-found exit 1", fe)
	}
}

// An id that was not found but IS the other entity's is not a typo: a task
// command handed an epic's id says so and names the epic commands, an epic
// command handed a task's id the task commands. Kind and exit stay the
// miss's own, and an id that exists nowhere gets no such clause.
func TestMissOnTheOtherEntitysIdNamesItsCommands(t *testing.T) {
	boxOne, boxTwo, task := epicRefBoard(t)
	t.Setenv("FURROW_AS", "tester")
	const epicHint, taskHint = " — use `furrow epic set|done|…`)", " (it is a task — use `furrow set|done|…`)"
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"set", boxOne, "--add-label", "q"},
		{"check", boxOne, "0"},
		{"attach", boxOne, file},
		{"claim", boxOne},
		{"release", boxOne},
		{"archive", boxOne, "--yes"},
	} {
		fe, _ := runErr(t, args...)
		if want := "task not found: " + boxOne + " (it is an epic" + epicHint; fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != want {
			t.Errorf("%q = %+v; want not-found exit 1 saying %q", args, fe, want)
		}
	}
	for _, c := range []struct {
		args []string
		verb string
	}{
		{[]string{"done", boxOne}, "moved"},
		{[]string{"move", boxOne, "ready"}, "moved"},
		{[]string{"rm", boxOne, "--yes"}, "removed"},
	} {
		fe, _ := runErr(t, c.args...)
		if want := "1 of 1 ids not found — nothing was " + c.verb + " (" + boxOne + " is an epic" + epicHint; fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != want {
			t.Errorf("%q = %+v; want not-found exit 1 saying %q", c.args, fe, want)
		}
	}
	both := []string{boxOne, boxTwo}
	slices.Sort(both)
	fe, _ := runErr(t, "done", both[0], "t-nope0", both[1])
	if want := "3 of 3 ids not found — nothing was moved (" + both[0] + ", " + both[1] + " are epics" + epicHint; fe == nil || fe.Msg != want {
		t.Errorf("done <epic> <miss> <epic> = %+v; want %q", fe, want)
	}

	for _, args := range [][]string{
		{"epic", "show", task},
		{"epic", "set", task, "--title", "x"},
		{"epic", "activate", task},
		{"epic", "deactivate", task},
		{"epic", "done", task},
		{"epic", "done", task, "--activate", boxOne},
		{"epic", "reopen", task},
		{"epic", "rm", task},
	} {
		fe, _ := runErr(t, args...)
		if want := "unknown epic \"" + task + "\"" + taskHint; fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation || fe.Msg != want || len(fe.Candidates) != 2 {
			t.Errorf("%q = %+v; want epic-not-found exit 2 with its candidates, saying %q", args, fe, want)
		}
	}

	// A plain miss on either side, and a `-e` that names a task (the task
	// commands are no remedy for filing under an epic), keep their message.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"set", "t-nope0", "--add-label", "q"}, "task not found: t-nope0"},
		{[]string{"set", "e-nope0", "--add-label", "q"}, "task not found: e-nope0"},
		{[]string{"epic", "show", "t-nope0"}, "unknown epic \"t-nope0\""},
		{[]string{"add", "x", "-e", task}, "unknown epic \"" + task + "\""},
	} {
		if fe, _ := runErr(t, c.args...); fe == nil || fe.Msg != c.want {
			t.Errorf("%q = %+v; want the plain miss %q", c.args, fe, c.want)
		}
	}
}
