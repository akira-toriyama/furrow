package cli

import (
	"encoding/json"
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

// `furrow epic foo` is an unknown subcommand with the known names in the
// message, like `config foo` and the root (it was a bare validation error).
func TestEpicUnknownSubcommandNamesTheKnownOnes(t *testing.T) {
	initStore(t)
	fe, _ := runErr(t, "epic", "foo")
	if fe == nil || fe.Kind != core.KindUnknownSubcommand || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "(known: add, done, ls, move, rm, search, set, show)") {
		t.Errorf("epic foo = %+v; want unknown-subcommand with the subcommands in the message", fe)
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

	// clause is what a miss adds after the epic's own words, given what a live
	// task's id adds there for the command (TestMissOnTheOtherEntitysIdNamesItsCommands).
	refuse := func(ref string, clause func(live string) string) {
		t.Helper()
		before, id := state(), strings.ToLower(ref) // the hint has the board's spelling
		// The epic the command is about: the miss says what the id is.
		const anyLane = " <lane>` with a task lane (inbox, backlog, ready, in-progress, waiting, done, icebox, bin)"
		for _, c := range []struct {
			args []string
			live string
		}{
			{[]string{"epic", "show", ref}, "read it with `furrow show " + id + "`"},
			{[]string{"epic", "set", ref, "--goal", "x"}, "`furrow set` takes no --goal"},
			{[]string{"epic", "set", ref, "--anchor", "2027-02-05"}, "`furrow set` takes no --anchor"},
			{[]string{"epic", "move", ref, "active"}, "use `furrow move " + id + anyLane},
			{[]string{"epic", "move", ref, "someday"}, "use `furrow move " + id + anyLane},
			{[]string{"epic", "done", ref}, "use `furrow done " + id + "`"},
			{[]string{"epic", "done", ref, "--activate", next}, "use `furrow done " + id + "`"},
			{[]string{"epic", "rm", ref}, "use `furrow rm " + id + "`"},
			{[]string{"epic", "rm", ref, "--yes"}, "use `furrow rm " + id + "`"},
		} {
			fe, _ := runErr(t, c.args...)
			want := "unknown epic \"" + ref + "\"" + clause(" (it is a task — "+c.live+")")
			if fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation || fe.Msg != want {
				t.Errorf("%q = %+v; want epic-not-found exit 2 saying %q", c.args, fe, want)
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
	refuse(task, func(live string) string { return live })
	refuse(strings.ToUpper(task), func(live string) string { return live })
	mustRun(t, "done", task)
	mustRun(t, "archive", task, "--yes")
	archived := " (it is an archived task — read it with `furrow show " + task + " --archived`)"
	refuse(task, func(string) string { return archived })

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
// command handed an epic's id says so and names the epic command that does
// what was asked, spelled with the epic's id so it can be pasted (t-q5jt:
// "use `furrow epic set|done|…`" named none), or that the command has no epic
// twin; an epic command handed a task's id names the task command the same way
// (t-s000: "use `furrow set|done|…`"), and the flag a task has none of. Kind and
// exit stay the miss's own, and an id that exists nowhere gets no such clause.
func TestMissOnTheOtherEntitysIdNamesItsCommands(t *testing.T) {
	boxOne, boxTwo, task := epicRefBoard(t)
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		args []string
		hint string
	}{
		{[]string{"set", boxOne, "--add-label", "q"}, " — use `furrow epic set " + boxOne + " --add-label …`"},
		{[]string{"set", boxOne, "--title", "x"}, " — use `furrow epic set " + boxOne + " --title …`"},
		{[]string{"set", boxOne, "--title", "x", "--add-dep", boxTwo}, " — use `furrow epic set " + boxOne + " --title … --add-dep …`"},
		{[]string{"set", boxOne, "--value", "3", "--title", "x"}, " — `furrow epic set` takes no --value"},
		{[]string{"check", boxOne, "0"}, ", and this command takes tasks only"},
		{[]string{"attach", boxOne, file}, ", and this command takes tasks only"},
	} {
		fe, _ := runErr(t, c.args...)
		if want := "task not found: " + boxOne + " (it is an epic" + c.hint + ")"; fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != want {
			t.Errorf("%q = %+v; want not-found exit 1 saying %q", c.args, fe, want)
		}
	}
	for _, c := range []struct {
		args       []string
		of         string // the batch's size
		verb, hint string
	}{
		{[]string{"done", boxOne}, "1", "moved", " — use `furrow epic done " + boxOne + "`"},
		{[]string{"move", boxOne, "done"}, "1", "moved", " — use `furrow epic done " + boxOne + "`"},
		{[]string{"set", boxOne, "--lane", "done"}, "1", "set", " — use `furrow epic done " + boxOne + "`"},
		{[]string{"set", task, boxOne, "--add-label", "q"}, "2", "set", " — use `furrow epic set " + boxOne + " --add-label …`"},
		{[]string{"archive", boxOne, "--yes"}, "1", "archived", ", and epics are never archived"},
		{[]string{"reconcile", boxOne}, "1", "reconciled", " — `reconcile` takes tasks; `furrow note " + boxOne + " <text>` writes in an epic's body"},
		{[]string{"rm", boxOne, "--yes"}, "1", "removed", " — use `furrow epic rm " + boxOne + "`"},
	} {
		fe, _ := runErr(t, c.args...)
		want := "1 of " + c.of + " ids not found — nothing was " + c.verb + " (" + boxOne + " is an epic" + c.hint + ")"
		if fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != want {
			t.Errorf("%q = %+v; want not-found exit 1 saying %q", c.args, fe, want)
		}
	}
	both := []string{boxOne, boxTwo}
	slices.Sort(both)
	fe, _ := runErr(t, "done", both[0], "t-nope0", both[1])
	if want := "3 of 3 ids not found — nothing was moved (" + both[0] + ", " + both[1] + " are epics — use `furrow epic done " + both[0] + "`, then `furrow epic done " + both[1] + "`)"; fe == nil || fe.Msg != want {
		t.Errorf("done <epic> <miss> <epic> = %+v; want %q", fe, want)
	}
	// What the hint says is what the epic command takes.
	if out := mustRun(t, "epic", "set", boxOne, "--title", "x", "--add-dep", boxTwo); !strings.Contains(out, boxOne) {
		t.Errorf("the hinted `epic set` did not run: %s", out)
	}

	// The one that only reads names the task's read instead.
	if fe, _ := runErr(t, "epic", "show", task); fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation ||
		fe.Msg != "unknown epic \""+task+"\" (it is a task — read it with `furrow show "+task+"`)" || len(fe.Candidates) != 2 {
		t.Errorf("epic show <task> = %+v; want epic-not-found exit 2 with its candidates, naming `furrow show %s`", fe, task)
	}
	// An epic lane that tasks have too is passed on.
	mustRun(t, "config", "set", "epic.lanes.order", "active,shortlist,someday,standing,waiting,achieved,dropped")
	const taskLanes = "inbox, backlog, ready, in-progress, waiting, done, icebox, bin"
	for _, c := range []struct {
		args []string
		hint string
	}{
		{[]string{"epic", "set", task, "--title", "x"}, "use `furrow set " + task + " --title …`"},
		{[]string{"epic", "set", task, "--add-dep", boxTwo, "--title", "x"}, "use `furrow set " + task + " --title … --add-dep …`"},
		{[]string{"epic", "set", task, "--title", "x", "--goal", "g", "--splice", "--successor", boxTwo}, "`furrow set` takes no --goal / --successor / --splice"},
		{[]string{"epic", "set", task, "--title", "x", "--anchor", "2027-01-02"}, "`furrow set` takes no --anchor"},
		{[]string{"epic", "set", task, "--title", "x", "--clear-anchor"}, "`furrow set` takes no --clear-anchor"},
		{[]string{"epic", "move", task, "active"}, "use `furrow move " + task + " <lane>` with a task lane (" + taskLanes + ")"},
		{[]string{"epic", "move", boxTwo, task, "dropped"}, "use `furrow move " + task + " <lane>` with a task lane (" + taskLanes + ")"},
		{[]string{"epic", "move", task, "waiting"}, "use `furrow move " + task + " waiting`"},
		{[]string{"epic", "move", task, "achieved"}, "use `furrow done " + task + "`"},
		{[]string{"epic", "done", task}, "use `furrow done " + task + "`"},
		{[]string{"epic", "done", task, "--activate", boxOne}, "use `furrow done " + task + "`"},
		{[]string{"epic", "rm", task}, "use `furrow rm " + task + "`"},
	} {
		fe, _ := runErr(t, c.args...)
		if want := "unknown epic \"" + task + "\" (it is a task — " + c.hint + ")"; fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation || fe.Msg != want || len(fe.Candidates) != 2 {
			t.Errorf("%q = %+v; want epic-not-found exit 2 with its candidates, saying %q", c.args, fe, want)
		}
	}
	// What the hint says is what the task command takes.
	for _, args := range [][]string{{"set", task, "--title", "x"}, {"move", task, "waiting"}, {"done", task}, {"rm", task, "--yes"}} {
		if out := mustRun(t, args...); !strings.Contains(out, task) {
			t.Errorf("the hinted %q did not run: %s", args, out)
		}
	}
	task = addTask(t, "another", "-e", boxOne)

	// A plain miss on either side keeps its message. A `-e` that names a task
	// says so and names no command: none of the task's files under an epic.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"set", "t-nope0", "--add-label", "q"}, "task not found: t-nope0"},
		{[]string{"set", "e-nope0", "--add-label", "q"}, "task not found: e-nope0"},
		{[]string{"epic", "show", "t-nope0"}, "unknown epic \"t-nope0\""},
		{[]string{"add", "x", "-e", task}, "unknown epic \"" + task + "\" (it is a task)"},
	} {
		if fe, _ := runErr(t, c.args...); fe == nil || fe.Msg != c.want {
			t.Errorf("%q = %+v; want the miss %q", c.args, fe, c.want)
		}
	}
}

// An id is read in any letter case, so the other entity's id typed in upper case
// is that entity's too, and the command named for it has the id as the board
// spells it. It was a plain miss, which reads as a typo.
func TestTheOtherEntitysIdIsKnownInUpperCase(t *testing.T) {
	boxOne, _, task := epicRefBoard(t)
	epic, upper := strings.ToUpper(boxOne), strings.ToUpper(task)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"set", epic, "--title", "x"}, "task not found: " + epic + " (it is an epic — use `furrow epic set " + boxOne + " --title …`)"},
		{[]string{"check", epic, "0"}, "task not found: " + epic + " (it is an epic, and this command takes tasks only)"},
		{[]string{"set", task, epic, "--add-label", "q"}, "1 of 2 ids not found — nothing was set (" + boxOne + ` "` + epic + `" is an epic — use ` + "`furrow epic set " + boxOne + " --add-label …`)"},
		{[]string{"rm", epic, "--yes"}, "1 of 1 ids not found — nothing was removed (" + boxOne + " is an epic — use `furrow epic rm " + boxOne + "`)"},
		{[]string{"rm", epic, boxOne, "--yes"}, "2 of 2 ids not found — nothing was removed (" + boxOne + " is an epic — use `furrow epic rm " + boxOne + "`)"},
		{[]string{"archive", epic, "--yes"}, "1 of 1 ids not found — nothing was archived (" + boxOne + " is an epic, and epics are never archived)"},
		{[]string{"unarchive", epic}, "1 of 1 ids not found in the archive — nothing was restored (" + boxOne + " is an epic, and epics are never archived)"},
		{[]string{"reconcile", epic}, "1 of 1 ids not found — nothing was reconciled (" + boxOne + " is an epic — `reconcile` takes tasks; `furrow note " + boxOne + " <text>` writes in an epic's body)"},
		{[]string{"epic", "show", upper}, "unknown epic \"" + upper + "\" (it is a task — read it with `furrow show " + task + "`)"},
		{[]string{"epic", "move", upper, "ready"}, "unknown epic \"" + upper + "\" (it is a task — use `furrow move " + task + " ready`)"},
	} {
		if fe, _ := runErr(t, c.args...); fe == nil || fe.Msg != c.want {
			t.Errorf("%q = %+v; want %q", c.args, fe, c.want)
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
	const epicLanes = "active, shortlist, someday, standing, achieved, dropped"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"move", boxOne, "active"}, "1 of 1 ids not found — nothing was moved (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " active`)"},
		{[]string{"move", boxOne, "ready"}, "1 of 1 ids not found — nothing was moved (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " <lane>` with an epic lane (" + epicLanes + "))"},
		{[]string{"move", "Epic One", "active"}, "1 of 1 ids not found — nothing was moved (" + boxOne + ` "Epic One" is an epic — use ` + "`furrow epic move " + boxOne + " active`)"},
		{[]string{"move", task, boxOne, "active"}, "1 of 2 ids not found — nothing was moved (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " active`)"},
		{[]string{"set", boxOne, "--lane", "active"}, "1 of 1 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " active`)"},
		{[]string{"set", boxOne, "--lane", "ready"}, "1 of 1 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " <lane>` with an epic lane (" + epicLanes + "))"},
		{[]string{"set", "Epic One", "--lane", "active"}, "1 of 1 ids not found — nothing was set (" + boxOne + ` "Epic One" is an epic — use ` + "`furrow epic move " + boxOne + " active`)"},
		{[]string{"set", task, boxOne, "--lane", "active"}, "1 of 2 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " active`)"},
		{[]string{"set", task, boxOne, "--lane", "ready"}, "1 of 2 ids not found — nothing was set (" + boxOne + " is an epic — use `furrow epic move " + boxOne + " <lane>` with an epic lane (" + epicLanes + "))"},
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

// The other way round, `furrow epic move` handed a task's id says so before it
// judges the lane: `epic move <task> ready` answered with the epic lanes and never
// said that the id is a task's (t-s000). A command that names no task still hears
// about the lane.
func TestEpicMoveOnATaskSaysSoBeforeTheLane(t *testing.T) {
	boxOne, boxTwo, task := epicRefBoard(t)
	const taskLanes = "inbox, backlog, ready, in-progress, waiting, done, icebox, bin"
	refuse := func(clause string, args ...string) {
		t.Helper()
		fe, _ := runErr(t, append([]string{"epic", "move"}, args...)...)
		if want := "unknown epic \"" + task + "\" (" + clause + ")"; fe == nil || fe.Kind != core.KindEpicNotFound || fe.Code != core.CodeValidation || fe.Msg != want || len(fe.Candidates) != 2 {
			t.Errorf("epic move %q = %+v; want epic-not-found exit 2 with its candidates, saying %q", args, fe, want)
		}
	}
	refuse("it is a task — use `furrow move "+task+" ready`", task, "ready")
	refuse("it is a task — use `furrow move "+task+" done`", task, "done")
	refuse("it is a task — use `furrow move "+task+" <lane>` with a task lane ("+taskLanes+")", task, "nolane")
	refuse("it is a task — use `furrow move "+task+" ready`", boxOne, "t-nope0", task, "ready")
	refuse("it is a task — use `furrow move "+task+" ready`", task, "ready", "--activate", boxOne)
	for _, args := range [][]string{{boxOne, "ready"}, {boxOne, boxTwo, "ready"}, {"t-nope0", "ready"}, {"no such epic", "nolane"}} {
		if fe, _ := runErr(t, append([]string{"epic", "move"}, args...)...); fe == nil || fe.Kind != core.KindUnknownLane {
			t.Errorf("epic move %q = %+v; want unknown-lane", args, fe)
		}
	}
	// What the hint says is what the task command takes.
	mustRun(t, "move", task, "ready")
	mustRun(t, "done", task)
	mustRun(t, "archive", task, "--yes")
	refuse("it is an archived task — read it with `furrow show "+task+" --archived`", task, "ready")
}

// A merge footer naming an epic gets the epic command `move` names for the same
// lane (t-q5jt): apply checks the id before moveOne, with the single-id miss,
// so it said "use `furrow epic set|done|…`" in every lane. A footer that names
// no lane moves nothing, and has no epic twin.
func TestApplyFooterOnAnEpicNamesTheEpicCommand(t *testing.T) {
	boxOne, _, _ := epicRefBoard(t)
	for _, c := range []struct{ line, hint string }{
		{boxOne + " done", " — use `furrow epic done " + boxOne + "`"},
		{boxOne + " active", " — use `furrow epic move " + boxOne + " active`"},
		{boxOne, ", and this command takes tasks only"},
	} {
		out, code := runIn(t, "SetLane-task: "+c.line+"\n", "--json", "apply", "--on", "merge")
		var res struct {
			Outcomes []struct {
				Kind, Message string
			}
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%q: %v\n%s", c.line, err, out)
		}
		want := "task not found: " + boxOne + " (it is an epic" + c.hint + ")"
		if code != 1 || len(res.Outcomes) != 1 || res.Outcomes[0].Kind != core.KindNotFound || res.Outcomes[0].Message != want {
			t.Errorf("footer %q: exit %d, %+v; want exit 1 and one not-found saying %q", c.line, code, res.Outcomes, want)
		}
	}
}
