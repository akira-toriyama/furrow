package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// instantClock is a Clock stopped at one instant, for asserting exact stamps.
type instantClock struct{ t time.Time }

func (c instantClock) Now() time.Time { return c.t }

// The previous line shows the epic's `activated` in local time with its offset
// (humanTime), while --json gives it in RFC3339 like every other instant
// furrow emits (until v13 it was the one `at` that was not: "2026-10-28
// 08:51", a body line's stamp). Printed as the UTC wall clock, a JST
// operator's 17:51 switch read as 08:51 (t-8gmb). The clock is stopped at a
// known UTC instant, so a stamp recorded in any other zone fails too.
func TestEpicPreviousLineShowsLocalTime(t *testing.T) {
	pinLocalTZ(t, 9*3600)
	testClock = instantClock{time.Date(2026, 10, 28, 8, 51, 30, 0, time.UTC)}
	t.Cleanup(func() { testClock = nil })
	initStore(t)
	ea := addEpic(t, "epic a", "-r", "me/r1")
	eb := addEpic(t, "epic b", "-r", "me/r1")
	mustRun(t, "epic", "activate", ea)
	mustRun(t, "epic", "deactivate", ea)
	mustRun(t, "epic", "activate", eb)

	jgot, code := run(t, "--json", "epic", "deactivate", eb)
	if code != 0 {
		t.Fatalf("epic deactivate --json exit = %d:\n%s", code, jgot)
	}
	var env struct {
		Previous *struct {
			At string `json:"at"`
		} `json:"previous"`
	}
	if err := json.Unmarshal([]byte(jgot), &env); err != nil || env.Previous == nil {
		t.Fatalf("parse previous: %v\n%s", err, jgot)
	}
	if env.Previous.At != "2026-10-28T08:51:30Z" {
		t.Errorf("--json at = %q, want epic a's activated in RFC3339, 2026-10-28T08:51:30Z", env.Previous.At)
	}
	var shown struct {
		Activated string `json:"activated"`
	}
	if out := mustRun(t, "--json", "epic", "show", ea); json.Unmarshal([]byte(out), &shown) != nil || shown.Activated != env.Previous.At {
		t.Errorf("`epic show --json` activated = %q, want the same instant as previous.at %q:\n%s", shown.Activated, env.Previous.At, out)
	}
	if out := mustRun(t, "epic", "show", ea); !strings.Contains(out, "activated: 2026-10-28 17:51 +09:00\n") {
		t.Errorf("`epic show` should print the activated line in local time:\n%s", out)
	}

	mustRun(t, "epic", "activate", eb)
	got, code := run(t, "epic", "deactivate", eb)
	if code != 0 {
		t.Fatalf("epic deactivate exit = %d:\n%s", code, got)
	}
	if want := "(activated 2026-10-28 17:51 +09:00)"; !strings.Contains(got, want) {
		t.Errorf("previous line should carry %q (local time with offset):\n%s", want, got)
	}
}

// epic done/deactivate suggest the previous active epic: one human line and a
// `previous` key in --json — computed from each epic's `activated`, never executed.
func TestEpicDoneSuggestsPreviousActive(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "epic a", "-r", "me/r1")
	eb := addEpic(t, "epic b", "-r", "me/r1")
	mustRun(t, "epic", "activate", ea)
	mustRun(t, "epic", "deactivate", ea)
	mustRun(t, "epic", "activate", eb)

	got, code := run(t, "epic", "done", eb)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if !strings.Contains(got, "previous: "+ea) || !strings.Contains(got, "furrow epic activate "+ea) {
		t.Errorf("done should suggest %s with the activate command:\n%s", ea, got)
	}
	st, _ := run(t, "--json", "epic", "show", ea)
	if !strings.Contains(st, `"lane": "someday"`) {
		t.Errorf("suggestion must never activate; epic show:\n%s", st)
	}
}

func TestEpicDeactivateSuggestsPreviousActiveJSON(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "epic a", "-r", "me/r1")
	eb := addEpic(t, "epic b", "-r", "me/r1")
	mustRun(t, "epic", "activate", ea)
	mustRun(t, "epic", "deactivate", ea)
	mustRun(t, "epic", "activate", eb)

	got, code := run(t, "--json", "epic", "deactivate", eb)
	if code != 0 {
		t.Fatalf("epic deactivate exit = %d:\n%s", code, got)
	}
	var env struct {
		Previous *struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			At    string `json:"at"`
		} `json:"previous"`
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, got)
	}
	if env.Previous == nil || env.Previous.ID != ea || env.Previous.Title != "epic a" || env.Previous.At == "" {
		t.Errorf("previous = %+v, want %s 'epic a' with a stamp", env.Previous, ea)
	}
}

// No record anywhere: the human line says unknown, the JSON key is null (still
// PRESENT, so "computed, no answer" differs from an older binary's absence).
func TestEpicDonePreviousUnknown(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "epic a", "-r", "me/r1")

	got, code := run(t, "epic", "done", ea)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if !strings.Contains(got, "previous: unknown") {
		t.Errorf("done with no records should say unknown:\n%s", got)
	}

	eb := addEpic(t, "epic b", "-r", "me/r1")
	jgot, _ := run(t, "--json", "epic", "done", eb)
	var env map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jgot), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, jgot)
	}
	raw, ok := env["previous"]
	if !ok {
		t.Fatalf("previous key must be present:\n%s", jgot)
	}
	if string(raw) != "null" {
		t.Errorf("previous = %s, want null", raw)
	}
}

// Closing a parked epic while another epic holds its repo says none and names
// the holder (that repo's focus never left); an epic with no repo says why it
// is unknown. --json keeps previous null for both.
func TestEpicDonePreviousSaysWhyThereIsNone(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "epic a", "-r", "me/r1")
	eb := addEpic(t, "epic b", "-r", "me/r1")
	ec := addEpic(t, "epic c", "-r", "me/r1")
	mustRun(t, "epic", "activate", ea)
	mustRun(t, "epic", "deactivate", ea)
	mustRun(t, "epic", "activate", eb)

	got, code := run(t, "epic", "done", ec)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if want := "previous: none (still held: me/r1 by " + eb + " — nothing to return to)"; !strings.Contains(got, want) {
		t.Errorf("done on a parked epic beside an active one should say %q:\n%s", want, got)
	}
	jgot, code := run(t, "--json", "epic", "deactivate", ea)
	if code != 0 {
		t.Fatalf("epic deactivate exit = %d:\n%s", code, jgot)
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jgot), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, jgot)
	}
	if raw, ok := env["previous"]; !ok || string(raw) != "null" {
		t.Errorf("previous = %s (present %v), want null", raw, ok)
	}

	en := addEpic(t, "epic n")
	var shown struct {
		Repos []string `json:"repos"`
	}
	if out, _ := run(t, "--json", "epic", "show", en); json.Unmarshal([]byte(out), &shown) != nil || len(shown.Repos) != 0 {
		t.Fatalf("fixture: epic n should have no repo:\n%s", out)
	}
	got, code = run(t, "epic", "done", en)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if !strings.Contains(got, "previous: unknown (this epic has no repo") {
		t.Errorf("done on a repo-less epic should say it has no repo:\n%s", got)
	}
}

// heldPreviousFixture leaves epic c active on me/r1 and me/r2, with two
// recorded epics behind it: q (both repos, the newer record) and old (me/r2
// alone, the older one). Epic o, on me/r1, has no record.
func heldPreviousFixture(t *testing.T) (ec, eq, eold, eo string) {
	t.Helper()
	initStore(t)
	ec = addEpic(t, "epic c", "-r", "me/r1", "-r", "me/r2")
	eq = addEpic(t, "epic q", "-r", "me/r1", "-r", "me/r2")
	eold = addEpic(t, "epic old", "-r", "me/r2")
	eo = addEpic(t, "epic o", "-r", "me/r1")
	clockAt(t, 8)
	mustRun(t, "epic", "activate", eold)
	mustRun(t, "epic", "deactivate", eold)
	clockAt(t, 9)
	mustRun(t, "epic", "activate", eq)
	mustRun(t, "epic", "deactivate", eq)
	clockAt(t, 10)
	mustRun(t, "epic", "activate", ec)
	return ec, eq, eold, eo
}

// `epic done --activate` used to print `return with furrow epic activate <q>`
// for an epic the opened one had just taken a slot from, and that command was
// refused (t-aerf). The epic that cannot open is passed over: the line and the
// JSON key name the newest epic that can, and the command they give works.
func TestEpicDoneActivatePreviousPassesOverABoxThatCannotOpen(t *testing.T) {
	ec, eq, eold, eo := heldPreviousFixture(t)

	got := mustRun(t, "epic", "done", ec, "--activate", eo)
	if want := "previous: " + eold + ` "epic old" (activated `; !strings.Contains(got, want) ||
		!strings.Contains(got, "return with `furrow epic activate "+eold+"`") {
		t.Errorf("the previous line should name %s, the newest epic that can open:\n%s", eold, got)
	}
	if strings.Contains(got, "furrow epic activate "+eq) {
		t.Errorf("the line must not print a command that is refused:\n%s", got)
	}
	if fe, _ := runErr(t, "epic", "activate", eq); fe == nil || fe.Kind != "epic-active-clash" {
		t.Errorf("fixture: activating %s should be an epic-active-clash, got %+v", eq, fe)
	}
	mustRun(t, "epic", "activate", eold) // the command the line gave
}

// --json: a non-null `previous` is an epic `epic activate` accepts, in the
// shape it always had ({id, title, at}).
func TestEpicDoneActivatePreviousJSONIsABoxThatCanOpen(t *testing.T) {
	ec, _, eold, eo := heldPreviousFixture(t)

	jgot := mustRun(t, "--json", "epic", "done", ec, "--activate", eo)
	var env struct {
		Previous map[string]any `json:"previous"`
	}
	if err := json.Unmarshal([]byte(jgot), &env); err != nil {
		t.Fatalf("parse previous: %v\n%s", err, jgot)
	}
	if env.Previous["id"] != eold || len(env.Previous) != 3 || env.Previous["title"] != "epic old" || env.Previous["at"] == nil {
		t.Errorf("previous = %v, want {id: %s, title, at} and no other key\n%s", env.Previous, eold, jgot)
	}
	mustRun(t, "epic", "activate", eold)
}

// When every recorded epic waits on a held slot, the standalone verbs say so
// and name the newest with its holder. `unknown (… no activation record)`
// would be false, and --json answers null as for every "no suggestion".
func TestEpicPreviousSaysWhenEveryRecordedBoxIsHeld(t *testing.T) {
	ec, eq, eold, eo := heldPreviousFixture(t)
	// c lets me/r1 go to o and keeps me/r2; the one epic that could open closes.
	mustRun(t, "epic", "deactivate", ec)
	mustRun(t, "epic", "set", ec, "--rm-repo", "me/r1")
	mustRun(t, "epic", "activate", ec)
	mustRun(t, "epic", "activate", eo)
	mustRun(t, "epic", "done", eold)

	want := "previous: none can open yet (the one activated last is " + eq + ` "epic q", which waits on a held slot: me/r1 by ` + eo + ") — pick one with `furrow epic ls`\n"
	for _, verb := range []string{"deactivate", "done"} {
		got := mustRun(t, "epic", verb, ec)
		if !strings.Contains(got, want) {
			t.Errorf("epic %s should say why nothing can open (%q):\n%s", verb, want, got)
		}
		if strings.Contains(got, "furrow epic activate "+eq) {
			t.Errorf("epic %s must not print a command that is refused:\n%s", verb, got)
		}
		if verb == "deactivate" {
			mustRun(t, "epic", "activate", ec)
		}
	}
	mustRun(t, "epic", "reopen", ec)
	mustRun(t, "epic", "activate", ec)
	if jgot := mustRun(t, "--json", "epic", "deactivate", ec); !strings.Contains(jgot, `"previous": null`) {
		t.Errorf("--json should answer previous: null when nothing can open:\n%s", jgot)
	}
}

// When the declared successor is the epic whose slot is held, the successor
// line says so for the plan, and the freed slot the plan left uncovered still
// gets its previous line — the epic is the one activated last there too.
func TestEpicDoneActivateHeldSuccessorStillGetsAPreviousLine(t *testing.T) {
	initStore(t)
	ec := addEpic(t, "epic c", "-r", "me/r1", "-r", "me/r2")
	ep := addEpic(t, "epic p", "-r", "me/r1", "-r", "me/r2")
	eo := addEpic(t, "epic o", "-r", "me/r1")
	mustRun(t, "epic", "activate", ep)
	mustRun(t, "epic", "deactivate", ep)
	mustRun(t, "epic", "activate", ec)
	mustRun(t, "epic", "set", ec, "--successor", ep)

	got := mustRun(t, "epic", "done", ec, "--activate", eo)
	if want := "successor: " + ep + ` "epic p" cannot open yet — its slot is held (me/r1 by ` + eo + ")"; !strings.Contains(got, want) {
		t.Errorf("the successor line should say why it cannot open (%q):\n%s", want, got)
	}
	if want := "previous: none can open yet (the one activated last is " + ep + ` "epic p"`; !strings.Contains(got, want) {
		t.Errorf("the freed slot should get a previous line (%q):\n%s", want, got)
	}
	if strings.Contains(got, "furrow epic activate "+ep) {
		t.Errorf("no line may print a command that is refused:\n%s", got)
	}
}
