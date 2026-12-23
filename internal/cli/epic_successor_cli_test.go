package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

type successorJSON struct {
	ID         string            `json:"id"`
	Title      string            `json:"title"`
	State      string            `json:"state"`
	Declared   string            `json:"declared"`
	DeclaredBy string            `json:"declared_by"`
	Reason     string            `json:"reason"`
	Skipped    []string          `json:"skipped"`
	OpenDeps   []string          `json:"open_deps"`
	Held       map[string]string `json:"held"`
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
	initStore(t)
	ea := addEpic(t, "aws migration", "-r", "me/r1")
	eb := addEpic(t, "standardization", "-r", "me/r1")
	older := addEpic(t, "older focus", "-r", "me/r1")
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
	ec := addEpic(t, "c", "-r", "me/r1")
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
	initStore(t)
	ea := addEpic(t, "a", "-r", "me/r1")
	eb := addEpic(t, "b", "-r", "me/r1")
	older := addEpic(t, "older", "-r", "me/r1")
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday")
	mustRun(t, "epic", "set", ea, "--successor", eb)
	ec := addEpic(t, "c", "-r", "me/r1")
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
	initStore(t)
	ea := addEpic(t, "a", "-r", "me/r1")
	eb := addEpic(t, "b", "-r", "me/r1")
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
	ec := addEpic(t, "c", "-r", "me/r1")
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
	initStore(t)
	ea := addEpic(t, "first", "-r", "me/r1")
	es := addEpic(t, "last", "-r", "me/r1")
	eb := addEpic(t, "between", "-r", "me/r1")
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
	ec := addEpic(t, "another", "-r", "me/r1")
	text := mustRun(t, "epic", "set", eb, "--successor", ec, "--splice")
	if !strings.Contains(text, "spliced: "+ec) || !strings.Contains(text, "→ then "+es) {
		t.Errorf("text output must name the spliced epic and what it now leads to:\n%s", text)
	}
	ed := addEpic(t, "tail", "-r", "me/r1")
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
