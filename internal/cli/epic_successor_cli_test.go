package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

type successorJSON struct {
	ID         string              `json:"id"`
	Title      string              `json:"title"`
	State      string              `json:"state"`
	Declared   string              `json:"declared"`
	DeclaredBy string              `json:"declared_by"`
	Reason     string              `json:"reason"`
	Skipped    []string            `json:"skipped"`
	OpenDeps   []string            `json:"open_deps"`
	Held       map[string][]string `json:"held"`
}

type doneEnvelope struct {
	Changed   []string             `json:"changed"`
	Previous  *struct{ ID string } `json:"previous"`
	Successor *successorJSON       `json:"successor_resolved"`
}

func parseDone(t *testing.T, out string) doneEnvelope {
	t.Helper()
	var env doneEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, out)
	}
	return env
}

// `epic done` proposes the declared successor in place of the previous epic:
// one human line with the command, a `successor` object in --json, and no
// previous line when the proposal covers every freed slot.
func TestEpicDoneProposesTheDeclaredSuccessor(t *testing.T) {
	initExclusiveStore(t)
	ea := addEpicIn(t, "aws migration", "me/r1")
	eb := addEpicIn(t, "standardization", "me/r1")
	older := addEpicIn(t, "older focus", "me/r1")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")

	out, code := run(t, "--json", "epic", "set", ea, "--successor", "standard")
	if code != 0 {
		t.Fatalf("epic set --successor exit = %d:\n%s", code, out)
	}
	if env := parseDone(t, out); len(env.Changed) != 1 || env.Changed[0] != "successor" {
		t.Errorf("changed = %v, want [successor]", env.Changed)
	}
	if ls := mustRun(t, "epic", "ls"); !strings.Contains(ls, "→ then "+eb) {
		t.Errorf("epic ls must show the plan on the declarer's row:\n%s", ls)
	}
	if show := mustRun(t, "epic", "show", ea); !strings.Contains(show, "successor: "+eb+" (open)") {
		t.Errorf("epic show must print the resolved successor:\n%s", show)
	}

	mustRun(t, "epic", "move", ea, "active")
	got, code := run(t, "epic", "done", ea)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if !strings.Contains(got, "successor: "+eb) || !strings.Contains(got, "furrow epic move "+eb+" active`") {
		t.Errorf("the successor line must name the epic and the command:\n%s", got)
	}
	if strings.Contains(got, "previous:") {
		t.Errorf("the proposal covers the freed slot, so no previous line:\n%s", got)
	}
	if brief := mustRun(t, "brief"); !strings.Contains(brief, "epic: (none active — "+eb) || !strings.Contains(brief, "to follow "+ea) {
		t.Errorf("brief must name the plan while nothing is active:\n%s", brief)
	}
	if ls := mustRun(t, "epic", "ls"); strings.Contains(ls, "→ then") {
		t.Errorf("the closed declarer leaves the default ls, so no plan tag remains:\n%s", ls)
	}

	// The JSON side, on a second declarer: the proposal is a plain object,
	// previous rides alongside as always.
	ec := addEpicIn(t, "c", "me/r1")
	mustRun(t, "epic", "set", ec, "--successor", eb)
	mustRun(t, "epic", "move", ec, "active")
	env := parseDone(t, mustRun(t, "--json", "epic", "done", ec))
	if env.Successor == nil || env.Successor.ID != eb || env.Successor.Declared != eb || env.Successor.DeclaredBy != ec || env.Successor.Reason != "" || env.Successor.State != "open" {
		t.Errorf("successor = %+v, want the plain proposal of %s", env.Successor, eb)
	}
	if env.Successor != nil && (env.Successor.Skipped == nil || env.Successor.OpenDeps == nil) {
		t.Errorf("skipped and open_deps are arrays, never null: %+v", env.Successor)
	}
	if env.Previous == nil {
		t.Errorf("previous is always computed in --json:\n%s", out)
	}
}

// With no declaration the close behaves exactly as before (previous line,
// successor null); with a spent one the previous line speaks for the slot.
func TestEpicDoneFallsBackToPreviousWhenThePlanIsSpent(t *testing.T) {
	initExclusiveStore(t)
	ea := addEpicIn(t, "a", "me/r1")
	eb := addEpicIn(t, "b", "me/r1")
	older := addEpicIn(t, "older", "me/r1")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	mustRun(t, "epic", "set", ea, "--successor", eb)
	ec := addEpicIn(t, "c", "me/r1")
	mustRun(t, "epic", "set", ec, "--successor", eb)
	mustRun(t, "epic", "done", eb)

	mustRun(t, "epic", "move", ea, "active")
	got := mustRun(t, "epic", "done", ea)
	if !strings.Contains(got, "successor: "+eb) || !strings.Contains(got, "is closed") {
		t.Errorf("a spent plan is reported as closed:\n%s", got)
	}
	if !strings.Contains(got, "previous: "+older) {
		t.Errorf("the previous line speaks for the uncovered slot:\n%s", got)
	}

	env := parseDone(t, mustRun(t, "--json", "epic", "done", older))
	if env.Successor != nil {
		t.Errorf("an epic that declared nothing carries successor: null, got %+v", env.Successor)
	}

	// An INACTIVE declarer frees no slot: the spent plan is reported and no
	// previous line follows (nor any text pointing at one).
	got = mustRun(t, "epic", "done", ec)
	if !strings.Contains(got, "is closed") || strings.Contains(got, "previous") {
		t.Errorf("an inactive declarer with a spent plan prints the successor line alone:\n%s", got)
	}
}

// The refusals surface as exit 2 with the reason, and the two flags cannot
// ride one line.
func TestEpicSetSuccessorRefusals(t *testing.T) {
	initExclusiveStore(t)
	ea := addEpicIn(t, "a", "me/r1")
	eb := addEpicIn(t, "b", "me/r1")
	mustRun(t, "epic", "done", eb)
	fe, _ := runErr(t, "epic", "set", ea, "--successor", eb)
	if fe == nil || core.ExitCode(fe) != 2 || !strings.Contains(fe.Msg, "is closed") {
		t.Errorf("a closed target is exit 2 naming it: %+v", fe)
	}
	fe, _ = runErr(t, "epic", "set", ea, "--successor", "")
	if fe == nil || core.ExitCode(fe) != 2 || !strings.Contains(fe.Msg, "empty value") {
		t.Errorf("an empty --successor is exit 2: %+v", fe)
	}
	if _, code := run(t, "epic", "set", ea, "--successor", eb, "--clear-successor"); code == 0 {
		t.Error("--successor with --clear-successor must be refused")
	}
	ec := addEpicIn(t, "c", "me/r1")
	mustRun(t, "epic", "set", ea, "--successor", ec)
	fe, _ = runErr(t, "epic", "rm", ec, "--yes")
	if fe == nil || !strings.Contains(fe.Msg, "successor declaration") {
		t.Errorf("rm must refuse over the declaration: %+v", fe)
	}
	out := mustRun(t, "epic", "rm", ec, "--force", "--yes")
	if !strings.Contains(out, "successor "+ea+" -> "+ec) {
		t.Errorf("the severed declaration is named:\n%s", out)
	}
	if lint := mustRun(t, "lint", "--code", "epic-successor-missing", "--code", "epic-successor-closed"); strings.Contains(lint, ea) {
		t.Errorf("after the sever nothing dangles:\n%s", lint)
	}
}

// `epic set --successor <next> --splice` puts <next> between an epic and the
// successor it already declared, in one command: the chain reads A→B→S in
// `epic ls`, the second epic rides the envelope as `spliced`, and the text
// output names it on a second line.
func TestEpicSetSpliceWritesBothBoxesAndReportsThem(t *testing.T) {
	initExclusiveStore(t)
	ea := addEpicIn(t, "first", "me/r1")
	es := addEpicIn(t, "last", "me/r1")
	eb := addEpicIn(t, "between", "me/r1")
	mustRun(t, "epic", "set", ea, "--successor", es)

	out := mustRun(t, "epic", "set", ea, "--successor", eb, "--splice", "--json")
	var env struct {
		Changed []string `json:"changed"`
		After   struct {
			Successor string `json:"successor"`
		} `json:"after"`
		Spliced *struct {
			Changed []string `json:"changed"`
			Before  struct {
				Successor string `json:"successor"`
			} `json:"before"`
			After struct {
				ID        string `json:"id"`
				Successor string `json:"successor"`
			} `json:"after"`
		} `json:"spliced"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, out)
	}
	if env.After.Successor != eb || env.Spliced == nil || env.Spliced.After.ID != eb ||
		env.Spliced.Before.Successor != "" || env.Spliced.After.Successor != es {
		t.Errorf("envelope must carry both writes (%s→%s, %s→%s):\n%s", ea, eb, eb, es, out)
	}
	if len(env.Spliced.Changed) == 0 || env.Spliced.Changed[0] != "successor" {
		t.Errorf("spliced.changed = %v, want [successor …]", env.Spliced.Changed)
	}

	ls := mustRun(t, "epic", "ls")
	for _, want := range []string{"→ then " + eb, "→ then " + es} {
		if !strings.Contains(ls, want) {
			t.Errorf("epic ls must show the chain link %q:\n%s", want, ls)
		}
	}

	// Text mode: a second line for the epic that went in. A plain --successor
	// (nothing to hand over) prints no such line.
	ec := addEpicIn(t, "another", "me/r1")
	text := mustRun(t, "epic", "set", eb, "--successor", ec, "--splice")
	if !strings.Contains(text, "spliced: "+ec) || !strings.Contains(text, "→ then "+es) {
		t.Errorf("text output must name the spliced epic and what it now leads to:\n%s", text)
	}
	ed := addEpicIn(t, "tail", "me/r1")
	if plain := mustRun(t, "epic", "set", es, "--successor", ed, "--splice"); strings.Contains(plain, "spliced:") {
		t.Errorf("an epic with no successor takes --splice as a plain declaration:\n%s", plain)
	}

	fe, _ := runErr(t, "epic", "set", ea, "--splice", "--title", "x")
	if fe == nil || core.ExitCode(fe) != 2 || !strings.Contains(fe.Msg, "pass --successor") {
		t.Errorf("--splice without --successor is exit 2: %+v", fe)
	}
	// The epic going in already declares another successor: refused, and the
	// message names the plain command that would replace it.
	fe, _ = runErr(t, "epic", "set", ea, "--successor", es, "--splice")
	if fe == nil || core.ExitCode(fe) != 2 || !strings.Contains(fe.Msg, "already declares") {
		t.Errorf("a successor with its own plan is exit 2: %+v", fe)
	}
}

// --yes on `epic set` confirms an --anchor move and nothing else; its usage
// line says so.
func TestEpicSetYesUsageNamesTheAnchorMove(t *testing.T) {
	help := mustRun(t, "epic", "set", "--help")
	if !strings.Contains(help, "apply a previewed --anchor move") {
		t.Errorf("epic set --help must tie --yes to the --anchor move:\n%s", help)
	}
}

// A successor declared before it has a task belongs to no repo, and is taken to
// follow in its declarer's: the reads scoped to that repo name it, as the whole
// board's do. They asked for a task under an `<epic>` of the reader's choice,
// where v11 named the plan (t-ayjw).
func TestTheReadsOfARepoNameASuccessorWithNoTask(t *testing.T) {
	initExclusiveStore(t)
	older := addEpicIn(t, "older", "me/r1")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	mustRun(t, "done", epicWork(t, older))
	from := addEpicIn(t, "from", "me/r1")
	next := addEpic(t, "the next one")
	mustRun(t, "epic", "set", from, "--successor", next)
	mustRun(t, "epic", "move", from, "active")
	mustRun(t, "done", epicWork(t, from))

	got := mustRun(t, "epic", "done", from)
	if !strings.Contains(got, "successor: "+next+` "the next one" — open with`) || strings.Contains(got, "previous") {
		t.Errorf("the plan answers for the repo it follows in, so there is no previous line:\n%s", got)
	}
	plan := next + ` "the next one" was declared to follow ` + from
	if got := mustRun(t, "brief", "-r", "me/r1"); !strings.Contains(got, "(none active — "+plan) {
		t.Errorf("brief must name the plan:\n%s", got)
	}
	open, add := "`furrow epic move "+next+" active`", "`furrow add \"<title>\" -e "+next+" -r me/r1`"
	nextNote := func(repo string) string {
		t.Helper()
		fe, _, stderr := execCLI(t, "", "next", "-r", repo)
		if fe != nil {
			t.Fatalf("next -r %s: %+v", repo, fe)
		}
		return stderr
	}
	for read, got := range map[string]string{"next": nextNote("me/r1"), "brief": mustRun(t, "brief", "-r", "me/r1")} {
		if !strings.Contains(got, plan) || !strings.Contains(got, open) || !strings.Contains(got, add) || strings.Contains(got, "<epic>") {
			t.Errorf("%s must name the plan, the move that opens it and its first task's command:\n%s", read, got)
		}
	}
	if got := mustRun(t, "brief", "--all-repos"); !strings.Contains(got, open+", and add its first task (`furrow add \"<title>\" -e "+next+" -r <repo>`)") {
		t.Errorf("brief of the whole board must leave the repo to the reader:\n%s", got)
	}

	// Another repo of the board is none of the plan's.
	elsewhere := addTask(t, "elsewhere", "-r", "me/r2", "--lane", "ready")
	if got := nextNote("me/r2") + mustRun(t, "brief", "-r", "me/r2"); strings.Contains(got, next) {
		t.Errorf("a repo the declarer never belonged to must not be sent to %s:\n%s", next, got)
	}

	// A task no epic holds goes under the plan, not beside it.
	loose := addTask(t, "loose", "-r", "me/r1", "--lane", "ready")
	for read, got := range map[string]string{"next": nextNote("me/r1"), "brief": mustRun(t, "brief", "-r", "me/r1")} {
		if !strings.Contains(got, open) || !strings.Contains(got, "`furrow set "+loose+" -e "+next+"`") {
			t.Errorf("%s must file the repo's open task under the plan:\n%s", read, got)
		}
	}
	mustRun(t, "done", loose, elsewhere)

	// Opened, it still belongs to no repo: the advice names it as it stands.
	mustRun(t, "epic", "move", next, "active")
	want := next + " is active and has no task in a repo yet"
	if got := nextNote("me/r1"); !strings.Contains(got, want) {
		t.Errorf("next must name the open epic that waits for a task:\n%s", got)
	}
	if got := mustRun(t, "brief", "-r", "me/r1"); !strings.Contains(got, want) {
		t.Errorf("brief must name it too:\n%s", got)
	}
	// A draft names no repo, so with one the epic is still in none.
	draft := addTask(t, "a draft", "-e", next, "--lane", "ready")
	if got := nextNote("me/r1"); !strings.Contains(got, want) {
		t.Errorf("next must say no more of an epic that holds %s alone:\n%s", draft, got)
	}

	// Its first task gives it the repo, and the reads their focus.
	first := addTask(t, "first", "-r", "me/r1", "-e", next, "--lane", "ready")
	if got := mustRun(t, "next", "-r", "me/r1"); !strings.Contains(got, first) {
		t.Errorf("next must hand out the plan's first task:\n%s", got)
	}
}
