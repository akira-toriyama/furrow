package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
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
	if fe == nil || fe.Kind != core.KindUnknownSubcommand || fe.Code != core.CodeValidation || !slices.Contains(fe.Candidates, "add") || !slices.Contains(fe.Candidates, "move") || slices.Contains(fe.Candidates, "activate") {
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

// A task id the board does not hold resolved to the one epic whose TITLE quotes
// it, at exit 0: `show` printed that epic, `note` wrote into its body and `edit
// --body` replaced it. The id is not on the board when the task is archived;
// it is a task's miss there, and every ref that names the epic still reaches
// it. Typed in another case, the id names the task itself (t-knwc; it was a
// miss), and never the epic either.
func TestATaskIDNeverNamesTheEpicWhoseTitleQuotesIt(t *testing.T) {
	initStore(t)
	task := addTask(t, "the first cut")
	box := addEpicWithAnchor(t, "what "+task+" left behind", "")
	before := mustRun(t, "--json", "show", box)
	upper := strings.ToUpper(task)

	for _, args := range [][]string{
		{"note", upper, "noted in another case"},
		{"note", upper, "prepended in another case", "--prepend"},
		{"show", upper},
	} {
		if out := mustRun(t, args...); !strings.Contains(out, task) {
			t.Errorf("%q = %q; want the task %s", args, out, task)
		}
	}
	if out := mustRun(t, "show", task); !strings.Contains(out, "noted in another case") || !strings.Contains(out, "prepended in another case") {
		t.Errorf("show %s = %q; want both notes in the task's body", task, out)
	}
	mustRun(t, "edit", upper, "--body", "replaced in another case")
	if out := mustRun(t, "show", task); !strings.Contains(out, "replaced in another case") {
		t.Errorf("show %s = %q; want the body edit typed in another case", task, out)
	}
	if after := mustRun(t, "--json", "show", box); after != before {
		t.Fatalf("a command on %s changed the epic:\n%s\nwant\n%s", upper, after, before)
	}

	mustRun(t, "done", task)
	mustRun(t, "archive", task, "--yes")
	for _, ref := range []string{task, upper} {
		for _, args := range [][]string{{"show", ref}, {"note", ref, "x"}, {"note", ref, "x", "--prepend"}, {"edit", ref, "--body", "replaced"}, {"edit", ref}} {
			fe, _ := runErr(t, args...)
			if fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || !strings.Contains(fe.Msg, "is archived") {
				t.Errorf("%q = %+v; want not-found exit 1 saying the task is archived", args, fe)
			}
		}
		if out := mustRun(t, "show", ref, "--archived"); !strings.Contains(out, task) {
			t.Errorf("show %s --archived = %q; want the archived task %s", ref, out, task)
		}
	}
	if after := mustRun(t, "--json", "show", box); after != before {
		t.Fatalf("a command on %s changed the epic:\n%s\nwant\n%s", task, after, before)
	}

	// The epic's own refs, a title phrase that holds the task id among them.
	for i, ref := range []string{box, strings.ToUpper(box), box[:len(box)-1], "left behind", "what " + task} {
		note := "progress " + strconv.Itoa(i)
		mustRun(t, "note", ref, note)
		if out := mustRun(t, "show", ref); !strings.Contains(out, box) || !strings.Contains(out, note) {
			t.Errorf("show %q after a note there = %s; want %s with %q", ref, out, box, note)
		}
	}
}

// The same id handed to a command or a flag that takes ONLY an epic resolved to
// the epic quoting it too, also while the task was on the board: `epic rm` deleted
// that epic, `epic done` closed it, and `add -e` filed a task there, at exit 0.
func TestATaskIDIsNoEpicReference(t *testing.T) {
	initStore(t)
	task := addTask(t, "the first cut")
	other := addTask(t, "a bystander", "--due", "2027-01-05")
	box := addEpicWithAnchor(t, "what "+task+" left behind", "2027-01-05")
	next := addEpicWithAnchor(t, "what comes after", "")
	state := func() string {
		return mustRun(t, "--json", "epic", "ls", "--all") + mustRun(t, "--json", "ls", "--all")
	}

	// clause is what a miss adds after the epic's own words; show is what
	// `epic show` adds, the one command here that only reads.
	refuse := func(ref, clause, show string) {
		t.Helper()
		before := state()
		// The epic the command is about: the miss says what the id is.
		for _, args := range [][]string{
			{"epic", "show", ref},
			{"epic", "set", ref, "--goal", "x"},
			{"epic", "set", ref, "--anchor", "2027-02-05"},
			{"epic", "move", ref, "active"},
			{"epic", "move", ref, "someday"},
			{"epic", "done", ref},
			{"epic", "done", ref, "--activate", next},
			{"epic", "move", ref, "someday"},
			{"epic", "rm", ref},
			{"epic", "rm", ref, "--yes"},
		} {
			fe, _ := runErr(t, args...)
			want := "unknown epic \"" + ref + "\"" + clause
			if args[1] == "show" {
				want = "unknown epic \"" + ref + "\"" + show
			}
			if fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation || fe.Msg != want {
				t.Errorf("%q = %+v; want epic-not-found exit 2 saying %q", args, fe, want)
			}
		}
		// An epic another command or flag names.
		for _, args := range [][]string{
			{"add", "probe", "-e", ref},
			{"add", "probe", "--due", "2027-01-05", "--follows", ref},
			{"set", other, "-e", ref},
			{"set", other, "--follows", ref},
			{"epic", "done", next, "--activate", ref},
			{"epic", "set", next, "--add-dep", ref},
			{"epic", "set", next, "--successor", ref},
			{"epic", "search", "left", "-e", ref},
			{"ls", "-e", ref},
			{"ls", "-q", "epic:" + ref},
		} {
			fe, _ := runErr(t, args...)
			if fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation {
				t.Errorf("%q = %+v; want epic-not-found exit 2", args, fe)
			}
		}
		if after := state(); after != before {
			t.Fatalf("a command on %s changed the board:\n%s\nwant\n%s", ref, after, before)
		}
	}
	refuse(task, " (it is a task — use `furrow set|done|…`)", " (it is a task — read it with `furrow show "+task+"`)")
	refuse(strings.ToUpper(task), "", "")
	mustRun(t, "done", task)
	mustRun(t, "archive", task, "--yes")
	archived := " (it is an archived task — read it with `furrow show " + task + " --archived`)"
	refuse(task, archived, archived)

	// The epic's own refs, a title phrase that holds the task id among them.
	for i, ref := range []string{box, strings.ToUpper(box), box[:len(box)-1], "left behind", "what " + task} {
		goal := "goal " + strconv.Itoa(i)
		mustRun(t, "epic", "set", ref, "--goal", goal)
		if out := mustRun(t, "epic", "show", box); !strings.Contains(out, goal) {
			t.Errorf("epic set %q --goal %q did not reach %s:\n%s", ref, goal, box, out)
		}
	}
}

// An id that was not found but IS the other entity's is not a typo: a task
// command handed an epic's id says so and names the epic commands, an epic
// command handed a task's id the task commands. Kind and exit stay the
// miss's own, and an id that exists nowhere gets no such clause.
func TestMissOnTheOtherEntitysIdNamesItsCommands(t *testing.T) {
	boxOne, boxTwo, task := epicRefBoard(t)
	const epicHint, taskHint = " — use `furrow epic set|done|…`)", " (it is a task — use `furrow set|done|…`)"
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"set", boxOne, "--add-label", "q"},
		{"check", boxOne, "0"},
		{"attach", boxOne, file},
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
		{[]string{"move", boxOne, "done"}, "moved"},
		{[]string{"archive", boxOne, "--yes"}, "archived"},
	} {
		fe, _ := runErr(t, c.args...)
		if want := "1 of 1 ids not found — nothing was " + c.verb + " (" + boxOne + " is an epic" + epicHint; fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != want {
			t.Errorf("%q = %+v; want not-found exit 1 saying %q", c.args, fe, want)
		}
	}
	if fe, _ := runErr(t, "rm", boxOne, "--yes"); fe == nil || fe.Kind != core.KindNotFound || fe.Msg != "1 of 1 ids not found — nothing was removed ("+boxOne+" is an epic — use `furrow epic rm`)" {
		t.Errorf("rm <epic> = %+v; want not-found naming `furrow epic rm`", fe)
	}
	both := []string{boxOne, boxTwo}
	slices.Sort(both)
	fe, _ := runErr(t, "done", both[0], "t-nope0", both[1])
	if want := "3 of 3 ids not found — nothing was moved (" + both[0] + ", " + both[1] + " are epics" + epicHint; fe == nil || fe.Msg != want {
		t.Errorf("done <epic> <miss> <epic> = %+v; want %q", fe, want)
	}

	// The one that only reads names the task's read instead.
	if fe, _ := runErr(t, "epic", "show", task); fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation ||
		fe.Msg != "unknown epic \""+task+"\" (it is a task — read it with `furrow show "+task+"`)" || len(fe.Candidates) != 2 {
		t.Errorf("epic show <task> = %+v; want epic-not-found exit 2 with its candidates, naming `furrow show %s`", fe, task)
	}
	for _, args := range [][]string{
		{"epic", "set", task, "--title", "x"},
		{"epic", "move", task, "active"},
		{"epic", "move", task, "someday"},
		{"epic", "done", task},
		{"epic", "done", task, "--activate", boxOne},
		{"epic", "move", task, "someday"},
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

// `furrow move` and `set --lane` handed an epic say so before they judge the
// lane: an epic's lanes are not the tasks', so `move <epic> active` answered with
// the task lanes and never named `furrow epic move`. The epic may be named by its
// title, as `epic move` takes it; a miss that is no epic still hears about the
// lane.
func TestMoveOnAnEpicNamesEpicMove(t *testing.T) {
	boxOne, _, task := epicRefBoard(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"move", boxOne, "active"}, "1 of 1 ids not found — nothing was moved (" + boxOne + " is an epic — use `furrow epic move`)"},
		{[]string{"move", boxOne, "ready"}, "1 of 1 ids not found — nothing was moved (" + boxOne + " is an epic — use `furrow epic move`)"},
		{[]string{"move", "Epic One", "active"}, "1 of 1 ids not found — nothing was moved (" + boxOne + ` "Epic One" is an epic — use ` + "`furrow epic move`)"},
		{[]string{"move", task, boxOne, "active"}, "1 of 2 ids not found — nothing was moved (" + boxOne + " is an epic — use `furrow epic move`)"},
		{[]string{"set", boxOne, "--lane", "active"}, "1 of 1 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move`)"},
		{[]string{"set", boxOne, "--lane", "ready"}, "1 of 1 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move`)"},
		{[]string{"set", "Epic One", "--lane", "active"}, "1 of 1 ids not found — nothing was set (" + boxOne + ` "Epic One" is an epic — use ` + "`furrow epic move`)"},
		{[]string{"set", task, boxOne, "--lane", "active"}, "1 of 2 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move`)"},
		{[]string{"set", task, boxOne, "--lane", "ready"}, "1 of 2 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move`)"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != c.want {
			t.Errorf("%q = %+v; want not-found exit 1 saying %q", c.args, fe, c.want)
		}
	}
	for _, args := range [][]string{{"move", task, "active"}, {"move", "t-nope0", "active"}, {"set", task, "--lane", "active"}, {"set", "t-nope0", "--lane", "active"}} {
		if fe, _ := runErr(t, args...); fe == nil || fe.Kind != core.KindUnknownLane {
			t.Errorf("%q = %+v; want unknown-lane", args, fe)
		}
	}
}
