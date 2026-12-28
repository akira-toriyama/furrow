package cli

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// lint, next, brief, revisit --epics and epic ls each say something of the same
// epics. The tests here hold them to one answer about a board, and to commands
// that end what they are printed for (t-s9w3).

// printed is the commands a message prints between backquotes, as the words a
// shell would pass.
func printed(msg string) [][]string {
	var out [][]string
	for _, m := range regexp.MustCompile("`furrow ([^`]+)`").FindAllStringSubmatch(msg, -1) {
		out = append(out, shellWords(m[1]))
	}
	return out
}

// onlyPrinted is the one command of msg that starts with words.
func onlyPrinted(t *testing.T, msg string, words ...string) []string {
	t.Helper()
	var found [][]string
	for _, c := range printed(msg) {
		if strings.HasPrefix(strings.Join(c, " ")+" ", strings.Join(words, " ")+" ") {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one `furrow %s …` in %q, got %q", strings.Join(words, " "), msg, found)
	}
	return found[0]
}

// noActive is lint's epic-no-active message, "" when there is none.
func noActive(t *testing.T) string {
	t.Helper()
	ps, _ := lintProblems(t)
	switch got := withCode(ps, "epic-no-active"); len(got) {
	case 0:
		return ""
	case 1:
		return got[0].Msg
	default:
		t.Fatalf("want at most one epic-no-active, got %+v", got)
		return ""
	}
}

func nextNotes(t *testing.T, args ...string) string {
	t.Helper()
	_, stderr := mustSplit(t, append([]string{"next"}, args...)...)
	return stderr
}

// The active epic of the repo is finished and a task no epic holds is left. No
// epic is there to open, so lint must not ask for one: it says what next says,
// and the task filed as printed ends the warning.
func TestNoActiveEpicSaysWhatNextSaysOfAFinishedOne(t *testing.T) {
	initStore(t)
	e := addEpic(t, "Alpha")
	did := addTask(t, "x", "-e", e, "-r", "o/r", "--lane", "ready")
	mustRun(t, "epic", "move", e, "active")
	mustRun(t, "done", did)
	loose := addTask(t, "y", "--unfiled", "-r", "o/r", "--lane", "ready")

	msg := noActive(t)
	subject, advice, _ := strings.Cut(msg, " — ")
	if subject != "no active epic has open work in o/r" || !strings.HasPrefix(advice, e+" \"Alpha\" is finished — its one member is done — ") || strings.Contains(msg, "epic ls") {
		t.Fatalf("lint = %q, want the finished epic and no epic to pick", msg)
	}
	if notes := nextNotes(t, "-r", "o/r"); !strings.Contains(notes, subject) || !strings.Contains(notes, advice) {
		t.Errorf("next and lint must say the same of o/r:\nlint: %s\nnext: %s", msg, notes)
	}
	file := onlyPrinted(t, msg, "set")
	if strings.Join(file, " ") != "set "+loose+" -e "+e {
		t.Errorf("filing = %q, want %s under %s", file, loose, e)
	}
	mustRun(t, file...)
	if msg := noActive(t); msg != "" {
		t.Errorf("filed as printed, and lint still says %q", msg)
	}
}

// The open tasks of the repo are in no open epic: none, or a closed one. `epic
// ls -r` has nothing to pick, so the tasks are what lint, next and brief name.
func TestNoActiveEpicNamesTheTasksNoEpicHolds(t *testing.T) {
	initStore(t)
	focus := addEpic(t, "Alpha")
	addTask(t, "x", "-e", focus, "-r", "o/q", "--lane", "ready")
	mustRun(t, "epic", "move", focus, "active")
	closed := addEpic(t, "Closed")
	left := addTask(t, "left open", "-e", closed, "-r", "o/r", "--lane", "ready")
	mustRun(t, "epic", "done", closed)
	loose := addTask(t, "y", "--unfiled", "-r", "o/r", "--lane", "ready")

	msg := noActive(t)
	const advice = "no open epic has work there, so file its open tasks under one (`furrow set "
	if !strings.HasPrefix(msg, "no active epic for o/r — "+advice) {
		t.Fatalf("lint = %q, want the tasks to file", msg)
	}
	if notes := nextNotes(t, "-r", "o/r"); !strings.Contains(notes, advice) {
		t.Errorf("next must ask for the same:\n%s", notes)
	}
	if brief := mustRun(t, "brief", "-r", "o/r"); !strings.Contains(brief, "epic: (none active — "+advice) {
		t.Errorf("brief must ask for the same:\n%s", brief)
	}
	file := onlyPrinted(t, msg, "set")
	if len(file) != 5 || !strings.Contains(msg, left) || !strings.Contains(msg, loose) || file[4] != "<epic>" {
		t.Fatalf("filing = %q, want both tasks", file)
	}
	file[4] = focus
	mustRun(t, file...)
	if msg := noActive(t); msg != "" {
		t.Errorf("filed as printed, and lint still says %q", msg)
	}
}

// Nothing is left to do in the repo, and lint is quiet. `epic ls -r` has no epic
// that would use the repo from the active lane, so next and brief name the task
// that is missing, and after it the epic to open.
func TestARepoWithNoWorkLeftIsAskedForATask(t *testing.T) {
	for _, c := range []struct {
		name  string
		shape func(e string)
	}{
		{"its epic closed", func(e string) { mustRun(t, "epic", "done", e) }},
		{"its epic finished and never opened", func(string) {}},
		{"but for a task another repo handed over", func(string) {
			addTask(t, "handed over", "-e", addEpic(t, "Other"), "-r", "o/z", "--assignee-repo", "o/r", "--lane", "ready")
			mustRun(t, "epic", "move", "Other", "active")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			e := addEpic(t, "Alpha")
			mustRun(t, "done", addTask(t, "x", "-e", e, "-r", "o/r"))
			c.shape(e)
			planned := addEpic(t, "Planned")

			const advice = "no task that belongs there is left to work on, so add the next one under an epic (`furrow add \"<title>\" -e <epic> -r o/r`)"
			notes := nextNotes(t, "-r", "o/r")
			if !strings.Contains(notes, advice) || strings.Contains(notes, "epic ls") {
				t.Fatalf("next must ask for a task, and for no epic to pick:\n%s", notes)
			}
			if brief := mustRun(t, "brief", "-r", "o/r"); !strings.Contains(brief, "epic: (none active — "+advice+")") {
				t.Errorf("brief must ask for the same:\n%s", brief)
			}
			if msg := noActive(t); msg != "" {
				t.Errorf("no work waits for an epic, and lint says %q", msg)
			}
			add := onlyPrinted(t, notes, "add")
			add[3] = planned
			mustRun(t, add...)
			notes = nextNotes(t, "-r", "o/r")
			if ls := mustRun(t, onlyPrinted(t, notes, "epic", "ls")...); !strings.Contains(ls, planned) {
				t.Errorf("then the listing next names must hold %s:\n%s", planned, ls)
			}
		})
	}
}

// With an epic that has work in the repo, opening it is still the answer, beside
// a finished one too.
func TestNoActiveEpicPicksAnEpicThatHasWorkThere(t *testing.T) {
	initExclusiveStore(t)
	e := addEpic(t, "Alpha")
	did := addTask(t, "x", "-e", e, "-r", "o/r", "--lane", "ready")
	mustRun(t, "epic", "move", e, "active")
	mustRun(t, "done", did)
	next := addEpicIn(t, "Beta", "o/r")

	msg := noActive(t)
	const pick = "; then pick the next epic with `furrow epic ls -r o/r` + `furrow epic move <id> active`"
	if !strings.HasSuffix(msg, pick) || !strings.Contains(nextNotes(t, "-r", "o/r"), pick) {
		t.Fatalf("lint = %q, want it and next to name the epic to open", msg)
	}
	if ls := mustRun(t, onlyPrinted(t, msg, "epic", "ls")...); !strings.Contains(ls, next) {
		t.Errorf("the listing must hold %s:\n%s", next, ls)
	}
	mustRun(t, "epic", "move", next, "active")
	if msg := noActive(t); msg != "" {
		t.Errorf("opened as printed, and lint still says %q", msg)
	}
}

// `furrow archive` takes the last done task of an epic nobody closed. The epic
// is as finished as it was, and every read must go on saying so, in its repo.
func TestAnArchivedEpicIsStillAllDoneInItsRepo(t *testing.T) {
	initStore(t)
	before := addEpicIn(t, "Before", "o/r")
	mustRun(t, "epic", "move", before, "active")
	mustRun(t, "epic", "move", before, "someday")
	e := addEpic(t, "Alpha")
	did := addTask(t, "x", "-e", e, "-r", "o/r", "--lane", "ready")
	mustRun(t, "epic", "move", e, "active")
	mustRun(t, "done", did)
	mustRun(t, "archive", did, "--yes")

	says := "its one member is done and archived — consider closing it (`furrow epic done " + e + "`)"
	for _, args := range [][]string{{"revisit", "--epics"}, {"revisit", "--epics", "-r", "o/r"}} {
		if out := mustRun(t, args...); !strings.Contains(out, e+"  Alpha  [active]  ← epic-all-done: "+says) {
			t.Errorf("%v must report the epic:\n%s", args, out)
		}
	}
	if notes := nextNotes(t, "-r", "o/r"); !strings.Contains(notes, "no active epic has open work in o/r") || !strings.Contains(notes, e+" \"Alpha\" is finished — "+says) {
		t.Errorf("next must name the epic in the way:\n%s", notes)
	}
	if brief := mustRun(t, "brief", "-r", "o/r"); !strings.Contains(brief, "epic: ▶ "+e+"  1/1  Alpha") || !strings.Contains(brief, "epics: 1 epic-all-done") {
		t.Errorf("brief must keep the epic in its header:\n%s", brief)
	}
	if ls := mustRun(t, "epic", "ls", "-r", "o/r"); !strings.Contains(ls, "▶ "+e+"  1/1  Alpha") {
		t.Errorf("epic ls -r must list the epic:\n%s", ls)
	}
	for _, args := range [][]string{{"epic", "ls", "-r", "o/r"}, {"epic", "show", e}, {"revisit", "--epics"}, {"ls", "--tree", "-e", e}} {
		if repos, _, ok := epicReposIn(t, mustRun(t, append([]string{"--json"}, args...)...), e); !ok || strings.Join(repos, ",") != "o/r" {
			t.Errorf("%v: repos = %v (%v), want o/r", args, repos, ok)
		}
	}
	if show := mustRun(t, "epic", "show", e); !strings.Contains(show, "progress: 1/1 (every one archived: `furrow ls --archived --all-repos -e "+e+"`)") {
		t.Errorf("epic show must say where the members are:\n%s", show)
	} else if ls := mustRun(t, onlyPrinted(t, show, "ls")...); !strings.Contains(ls, did) {
		t.Errorf("the read it names must list %s:\n%s", did, ls)
	}

	// A plain add of another repo's task is not the next one of this epic.
	other := addTask(t, "elsewhere", "-r", "o/q")
	var row struct{ Epic *string }
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", other)), &row); err != nil || row.Epic != nil {
		t.Errorf("a task of o/q was filed under %v (%v), an epic that belongs to o/r", row.Epic, err)
	}
	if done := mustRun(t, "epic", "done", e); !strings.Contains(done, "previous: "+before) {
		t.Errorf("the close must propose for o/r, the repo the epic left:\n%s", done)
	}
}

// An epic whose tasks were done and archived before its turn is finished too:
// asking for it to be opened would be wrong. One that was never active is left
// as empty as the board shows it, so that planning ahead does not have every
// read of the epics read the archive.
func TestArchivedMembersCountForAnEpicThatWasActive(t *testing.T) {
	initStore(t)
	waited := addEpic(t, "Waited for")
	mustRun(t, "epic", "done", waited)
	archived := func(title string) string {
		t.Helper()
		e := addEpic(t, title)
		mustRun(t, "epic", "set", e, "--add-dep", waited)
		did := addTask(t, "x", "-e", e, "-r", "o/r")
		mustRun(t, "done", did)
		mustRun(t, "archive", did, "--yes")
		return e
	}
	was, never := archived("Was active"), archived("Never active")
	mustRun(t, "epic", "move", was, "active")
	mustRun(t, "epic", "move", was, "someday")

	rows := map[string]string{}
	for _, line := range strings.Split(mustRun(t, "revisit", "--epics"), "\n") {
		for _, id := range []string{was, never} {
			if strings.Contains(line, id) {
				rows[id] = line
			}
		}
	}
	if got := rows[was]; !strings.Contains(got, "epic-all-done: its one member is done and archived") || strings.Contains(got, "epic-dep-done") {
		t.Errorf("the epic that was active = %q, want epic-all-done alone", got)
	}
	if got := rows[never]; !strings.Contains(got, "epic-dep-done") || strings.Contains(got, "epic-all-done") {
		t.Errorf("the epic never active = %q, want epic-dep-done alone", got)
	}
}

// Every dep of the epic is closed, and so is its own work: the close is the one
// thing to ask for.
func TestAFinishedEpicHasNoTurnToOpen(t *testing.T) {
	initStore(t)
	first, second := addEpic(t, "Alpha"), addEpic(t, "Beta")
	mustRun(t, "epic", "set", second, "--add-dep", first)
	work := addTask(t, "x", "-e", second, "-r", "o/r")
	mustRun(t, "epic", "done", first)
	if out := mustRun(t, "revisit", "--epics"); !strings.Contains(out, "epic-dep-done") {
		t.Fatalf("with work left it is the epic's turn:\n%s", out)
	}
	mustRun(t, "done", work)
	if out := mustRun(t, "revisit", "--epics"); !strings.Contains(out, "epic-all-done") || strings.Contains(out, "epic-dep-done") {
		t.Errorf("revisit --epics must ask for the close alone:\n%s", out)
	}
	if brief := mustRun(t, "brief"); !strings.Contains(brief, "epics: 1 epic-all-done\n") {
		t.Errorf("brief must count one signal:\n%s", brief)
	}
}

// next says why the focus hands out nothing in the words of the read that lists
// the epic, whatever lane holds what is left of it.
func TestNextSaysWhyTheFocusHandsOutNothing(t *testing.T) {
	for _, c := range []struct{ name, lane, code string }{
		{"an open lane next does not read", "backlog", core.RevisitEpicStuck},
		{"parked", "waiting", core.RevisitEpicStuck},
		{"done", "done", core.RevisitEpicAllDone},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			e := addEpic(t, "Alpha")
			x := addTask(t, "x", "-e", e, "-r", "o/r", "--lane", "ready")
			mustRun(t, "epic", "move", e, "active")
			if notes := nextNotes(t); strings.Contains(notes, "focus") {
				t.Errorf("the focus hands out %s, so there is nothing to say:\n%s", x, notes)
			}
			mustRun(t, "move", x, c.lane)

			_, detail, ok := strings.Cut(strings.TrimSpace(mustRun(t, "revisit", "--epics")), "← "+c.code+": ")
			if !ok {
				t.Fatalf("revisit --epics must report %s", c.code)
			}
			is, flag := "stuck", true
			if c.code == core.RevisitEpicAllDone {
				is, flag = "finished", false
			}
			notes := nextNotes(t)
			if want := "note: focus " + e + ` "Alpha" is ` + is + " — " + detail; !strings.Contains(notes, want) {
				t.Errorf("next must say %q:\n%s", want, notes)
			}
			for _, args := range [][]string{{"epic", "ls"}, {"brief"}, {"ls", "--tree", "--all"}} {
				if out := mustRun(t, args...); strings.Contains(out, "⚠ stuck") != flag {
					t.Errorf("%v marks the epic stuck: %v, want %v:\n%s", args, !flag, flag, out)
				}
			}
			if c.code == core.RevisitEpicStuck {
				if notes := nextNotes(t, "-r", "o/r"); !strings.Contains(notes, "is stuck — "+detail) {
					t.Errorf("next -r must say it too:\n%s", notes)
				}
			}
		})
	}

	t.Run("parked until a date", func(t *testing.T) {
		initStore(t)
		e := addEpic(t, "Alpha")
		x := addTask(t, "x", "-e", e, "-r", "o/r", "--lane", "waiting", "--start", "2126-10-01")
		mustRun(t, "epic", "move", e, "active")
		if notes := nextNotes(t, "-r", "o/r"); !strings.Contains(notes, "note: focus "+e+` "Alpha" is ⏳ waiting until 2126-10-01`) || !strings.Contains(notes, "("+x+")") {
			t.Errorf("next must name the date:\n%s", notes)
		}
	})
}

// The add that next names for a finished epic runs as printed once it has a
// title, and gives the repo an epic at work again.
func TestTheNextTaskOfAFinishedEpicIsAddedAsPrinted(t *testing.T) {
	for _, scoped := range []bool{true, false} {
		initStore(t)
		e := addEpic(t, "Alpha")
		did := addTask(t, "x", "-e", e, "-r", "o/r", "--lane", "ready")
		mustRun(t, "epic", "move", e, "active")
		mustRun(t, "done", did)
		var args []string
		if scoped {
			args = []string{"-r", "o/r"}
		}
		add := onlyPrinted(t, nextNotes(t, args...), "add")
		if got, want := strings.Join(add, " "), "add <title> -e "+e+" -r o/r"; got != want {
			t.Fatalf("next %v names %q, want %q", args, got, want)
		}
		mustRun(t, add...)
		if repos, _, ok := epicReposIn(t, mustRun(t, "--json", "epic", "ls"), e); !ok || strings.Join(repos, ",") != "o/r" {
			t.Errorf("added as printed, and the epic uses %v (%v), want o/r", repos, ok)
		}
	}
}

// [next].lanes may name a terminal lane, and next hands nothing out of it: a
// move there loses the task to next and to the note.
func TestNextOffersNoMoveToALaneItDoesNotRead(t *testing.T) {
	initStore(t)
	x := addTask(t, "x", "--lane", "backlog")

	mustRun(t, "config", "set", "next.lanes", "waiting,in-progress")
	notes := nextNotes(t)
	if !strings.Contains(notes, "next reads only the lanes in-progress: 1 task(s)") {
		t.Errorf("waiting is no lane next reads:\n%s", notes)
	}
	move := onlyPrinted(t, notes, "move")
	move[1] = x
	mustRun(t, move...)
	if out := mustRun(t, "next"); !strings.Contains(out, x) {
		t.Errorf("%q must make %s actionable:\n%s", move, x, out)
	}

	mustRun(t, "move", x, "backlog")
	mustRun(t, "config", "set", "next.lanes", "waiting")
	notes = nextNotes(t)
	if !strings.Contains(notes, "next reads no lane, since [next].lanes names only terminal ones (waiting): 1 task(s)") || strings.Contains(notes, "furrow move") {
		t.Errorf("no move makes a task actionable there:\n%s", notes)
	}
}

// revisit --epics asks for the close of an epic with nothing left to do, so no
// read may ask for it to be opened: not the close of the epic that declared it,
// nor brief after it.
func TestAFinishedEpicIsNotProposedAsTheSuccessor(t *testing.T) {
	initStore(t)
	first, second, third := addEpicIn(t, "Alpha", "o/r"), addEpic(t, "Beta"), addEpicIn(t, "Gamma", "o/r")
	mustRun(t, "done", addTask(t, "y", "-e", second, "-r", "o/r"))
	mustRun(t, "epic", "set", first, "--successor", second)
	mustRun(t, "epic", "set", second, "--successor", third)
	mustRun(t, "epic", "move", first, "active")

	says := "its one member is done — consider closing it (`furrow epic done " + second + "`)"
	done := mustRun(t, "epic", "done", first)
	if want := "successor: " + second + ` "Beta" is finished — ` + says + "\n"; !strings.Contains(done, want) || strings.Contains(done, "furrow epic move "+second) {
		t.Fatalf("epic done must ask for the close of %s:\n%s", second, done)
	}
	if env := parseDone(t, mustRun(t, "--json", "epic", "done", first)); env.Successor == nil || env.Successor.ID != second || env.Successor.Reason != "all-done" || env.Successor.State != "open" {
		t.Errorf("successor_resolved = %+v, want %s and all-done", env.Successor, second)
	}
	for _, args := range [][]string{{"brief"}, {"brief", "-r", "o/r"}} {
		brief := mustRun(t, args...)
		if !strings.Contains(brief, second+` "Beta" was declared to follow `+first+", closed ") || !strings.Contains(brief, ", and is finished — "+says+")\n") || strings.Contains(brief, "furrow epic move") {
			t.Errorf("%v must ask for the close of %s:\n%s", args, second, brief)
		}
		if out := mustRun(t, append(args, "--json")...); strings.Contains(out, "successor_resolved") {
			t.Errorf("%v --json holds a successor that cannot be opened:\n%s", args, out)
		}
	}

	mustRun(t, onlyPrinted(t, done, "epic", "done")...)
	if brief := mustRun(t, "brief", "-r", "o/r"); !strings.Contains(brief, third+` "Gamma" was declared to follow `) || !strings.Contains(brief, "`furrow epic move "+third+" active`") {
		t.Errorf("closed as printed, and brief must name the next plan:\n%s", brief)
	}
}

// The plan that can be taken is the answer, though an epic that is only waiting
// for its close was declared later.
func TestBriefPrefersAPlanThatCanBeTaken(t *testing.T) {
	initStore(t)
	a, open, b, finished := addEpicIn(t, "A", "o/r"), addEpicIn(t, "Open", "o/r"), addEpicIn(t, "B", "o/r"), addEpic(t, "Finished")
	mustRun(t, "done", addTask(t, "x", "-e", finished, "-r", "o/r"))
	mustRun(t, "epic", "set", a, "--successor", open)
	mustRun(t, "epic", "set", b, "--successor", finished)
	mustRun(t, "epic", "done", a)
	mustRun(t, "epic", "done", b)
	stampClosedAt(t, a, "2026-01-01T00:00:00Z")
	if brief := mustRun(t, "brief", "-r", "o/r"); !strings.Contains(brief, "`furrow epic move "+open+" active`") {
		t.Errorf("brief must name %s:\n%s", open, brief)
	}
}

// stampClosedAt backdates the close of an epic.
func stampClosedAt(t *testing.T, epic, at string) {
	t.Helper()
	editShard(t, "epics/"+epic+".json", func(m map[string]any) { m["closed"] = at })
}

// The epic the focus came from is finished meanwhile: there is nothing to return
// to in it, and an older one with work left is the answer where there is one.
func TestAFinishedEpicIsNotThePreviousOne(t *testing.T) {
	initExclusiveStore(t)
	older, before, e := addEpicIn(t, "Older", "o/q"), addEpic(t, "Before"), addEpicIn(t, "Now", "o/r")
	work := addTask(t, "x", "-e", before, "-r", "o/r")
	for _, id := range []string{older, before} {
		mustRun(t, "epic", "move", id, "active")
		mustRun(t, "epic", "move", id, "someday")
	}
	mustRun(t, "done", work)
	mustRun(t, "epic", "move", e, "active")

	left := mustRun(t, "epic", "move", e, "someday")
	want := "previous: none (the one activated last is finished: " + before + ` "Before", its one member is done — consider closing it (` + "`furrow epic done " + before + "`)) — pick one with `furrow epic ls`\n"
	if !strings.Contains(left, want) {
		t.Fatalf("epic move = %q, want %q", left, want)
	}
	if env := parseMoved(t, mustRun(t, "--json", "epic", "move", e, "active"), mustRun(t, "--json", "epic", "move", e, "someday")); env.Previous != nil {
		t.Errorf("previous = %+v, want null", env.Previous)
	}

	addTask(t, "y", "-e", older, "-r", "o/r")
	mustRun(t, "epic", "move", e, "active")
	if left := mustRun(t, "epic", "move", e, "someday"); !strings.Contains(left, "previous: "+older) {
		t.Errorf("the older epic has work in o/r:\n%s", left)
	}
}

// parseMoved is the one envelope of the last output.
func parseMoved(t *testing.T, outs ...string) doneEnvelope {
	t.Helper()
	var envs []doneEnvelope
	if err := json.Unmarshal([]byte(outs[len(outs)-1]), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("want one envelope (%v):\n%s", err, outs[len(outs)-1])
	}
	return envs[0]
}

// `furrow archive` takes the tasks of a closed epic, and with them its repos on
// the board: the plan it left is still its repo's.
func TestAPlanOutlivesTheTasksOfItsEpic(t *testing.T) {
	initStore(t)
	first, next := addEpic(t, "Alpha"), addEpicIn(t, "Beta", "o/r", "o/q")
	did := addTask(t, "x", "-e", first, "-r", "o/r")
	mustRun(t, "epic", "set", first, "--successor", next)
	mustRun(t, "done", did)
	mustRun(t, "epic", "done", first)
	plan := func(repo string) bool {
		t.Helper()
		return strings.Contains(mustRun(t, "brief", "-r", repo), "`furrow epic move "+next+" active`")
	}
	if !plan("o/r") || plan("o/q") {
		t.Fatalf("the plan is o/r's: o/r %v, o/q %v", plan("o/r"), plan("o/q"))
	}
	mustRun(t, "archive", did, "--yes")
	if !plan("o/r") || plan("o/q") {
		t.Errorf("archived, and the plan is still o/r's: o/r %v, o/q %v", plan("o/r"), plan("o/q"))
	}
}

// A board with no open epic has none to list and none to file a task under, so
// every read asks for the epic first, and the commands lead to a focus.
func TestWithNoOpenEpicOneIsAddedFirst(t *testing.T) {
	const add = "`furrow epic add \"<title>\"`"
	for _, args := range [][]string{nil, {"-r", "o/r"}} {
		for _, loose := range []bool{true, false} {
			initStore(t)
			mustRun(t, "epic", "done", addEpic(t, "Closed"))
			want := "no epic is open and no task is left to work on, so add an epic (" + add + ") and its first task (`furrow add \"<title>\" -e <epic>"
			if args != nil {
				want += " -r o/r"
			}
			want += "`)"
			if loose {
				id := addTask(t, "x", "--unfiled", "-r", "o/r", "--lane", "ready")
				want = "no epic is open, so add one (" + add + ") and file the open tasks under it (`furrow set " + id + " -e <epic>`)"
			}
			notes := nextNotes(t, args...)
			if !strings.Contains(notes, want) || strings.Contains(notes, "epic ls") {
				t.Fatalf("next %v = %q, want %q", args, notes, want)
			}
			if brief := mustRun(t, append([]string{"brief"}, args...)...); !strings.Contains(brief, "epic: (none active — "+want+")\n") {
				t.Errorf("brief %v must ask for the same:\n%s", args, brief)
			}
			if msg := noActive(t); loose != (msg == "no active epic for o/r — "+want) {
				t.Errorf("lint = %q, with a task to file: %v", msg, loose)
			}

			mustRun(t, onlyPrinted(t, notes, "epic", "add")...)
			verb := "add"
			if loose {
				verb = "set"
			}
			file := onlyPrinted(t, notes, verb)
			for i := range file {
				file[i] = strings.Replace(file[i], "<epic>", "<title>", 1) // the epic's title is the one it was given
			}
			mustRun(t, file...)
			if notes := nextNotes(t, args...); !strings.Contains(notes, "pick one with `furrow epic ls") {
				t.Errorf("done as printed, next %v must have an epic to pick:\n%s", args, notes)
			}
		}
	}

	initStore(t)
	mustRun(t, "epic", "done", addEpic(t, "Closed"))
	for _, r := range []string{"o/a", "o/b"} {
		addTask(t, "x", "--unfiled", "-r", r, "--lane", "ready")
	}
	if msg, want := noActive(t), "no active epic for 2 repos with open work (o/a, o/b) — no epic is open, so add one ("+add+") and file the open tasks under it (`furrow set <id>... -e <epic>`)"; msg != want {
		t.Errorf("lint = %q, want %q", msg, want)
	}
}

// An active epic with no task has no repo, so a read of the whole board is the
// one that meets it: the empty result has a reason, and the task to add.
func TestNextSaysThatTheFocusIsEmpty(t *testing.T) {
	initStore(t)
	e := addEpic(t, "Alpha")
	mustRun(t, "epic", "move", e, "active")
	notes := nextNotes(t)
	if want := "note: focus " + e + ` "Alpha" is empty — file its first task (` + "`furrow add \"<title>\" -e " + e + " -r <repo>`)\n"; notes != want {
		t.Fatalf("next = %q, want %q", notes, want)
	}
	add := onlyPrinted(t, notes, "add")
	add[len(add)-1] = "o/r"
	mustRun(t, append(add, "--lane", "ready")...)
	if notes := nextNotes(t); notes != "" {
		t.Errorf("filed as printed, and next still says %q", notes)
	}
}

// `epic rm` refuses an epic something names, so epic-empty offers it for no such
// epic. Every command it prints runs as printed.
func TestAnEmptyEpicIsOfferedOnlyWhatWorks(t *testing.T) {
	for _, c := range []struct {
		name  string
		names func(t *testing.T, e, other string)
		rm    bool
	}{
		{"nothing names it", func(*testing.T, string, string) {}, true},
		{"a dep", func(t *testing.T, e, other string) { mustRun(t, "epic", "set", other, "--add-dep", e) }, false},
		{"a successor", func(t *testing.T, e, other string) { mustRun(t, "epic", "set", other, "--successor", e) }, false},
		{"a follower", func(t *testing.T, e, other string) {
			mustRun(t, "epic", "set", e, "--anchor", "2126-06-01")
			addTask(t, "y", "-e", other, "--follows", e, "--due", "2126-05-01")
		}, false},
		{"a link", func(t *testing.T, e, other string) { mustRun(t, "note", other, "after [["+e+"]]") }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			verbs := []string{"set", "epic done", "epic move"}
			if c.rm {
				verbs[2] = "epic rm"
			}
			for _, verb := range verbs {
				initStore(t)
				e, other := addEpic(t, "Empty"), addEpicIn(t, "Other", "o/r")
				c.names(t, e, other)
				msg := oneFinding(t, "epic-empty")
				if n := len(printed(msg)); n != 3 {
					t.Fatalf("%d commands, want 3: %s", n, msg)
				}
				cmd := onlyPrinted(t, msg, strings.Fields(verb)...)
				for i := range cmd {
					cmd[i] = strings.Replace(cmd[i], "<id>", addTask(t, "x"), 1)
				}
				if verb == "epic rm" {
					cmd = append(cmd, "--yes") // what its preview asks for
				}
				mustRun(t, cmd...)
				if ps, _ := lintProblems(t, "--code", "epic-empty"); len(ps) != 0 {
					t.Errorf("%q as printed, and lint still says %+v", cmd, ps)
				}
			}
		})
	}
}

// oneFinding is what lint says of the one entity it finds code on.
func oneFinding(t *testing.T, code string) string {
	t.Helper()
	ps, _ := lintProblems(t)
	got := withCode(ps, code)
	if len(got) != 1 {
		t.Fatalf("want one %s, got %+v", code, ps)
	}
	return got[0].Msg
}
