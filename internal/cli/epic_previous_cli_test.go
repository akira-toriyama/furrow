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

// The previous line shows the UTC activation stamp in local time with its
// offset (humanTime), while --json keeps the stamp as recorded: printed bare,
// a JST operator's 17:51 switch read as 08:51 (t-8gmb). The clock is stopped
// at a known UTC instant, so a stamp recorded in any other zone fails too.
func TestEpicPreviousLineShowsLocalTime(t *testing.T) {
	pinLocalTZ(t, 9*3600)
	testClock = instantClock{time.Date(2026, 10, 28, 8, 51, 30, 0, time.UTC)}
	t.Cleanup(func() { testClock = nil })
	initStore(t)
	ea := addEpic(t, "box a", "-r", "me/r1")
	eb := addEpic(t, "box b", "-r", "me/r1")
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
	if env.Previous.At != "2026-10-28 08:51" {
		t.Errorf("--json at = %q, want the recorded UTC stamp 2026-10-28 08:51", env.Previous.At)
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

// epic done/deactivate suggest the previous active box: one human line and a
// `previous` key in --json — computed from the activation log, never executed.
func TestEpicDoneSuggestsPreviousActive(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "box a", "-r", "me/r1")
	eb := addEpic(t, "box b", "-r", "me/r1")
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
	if !strings.Contains(st, `"active": false`) {
		t.Errorf("suggestion must never activate; epic show:\n%s", st)
	}
}

func TestEpicDeactivateSuggestsPreviousActiveJSON(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "box a", "-r", "me/r1")
	eb := addEpic(t, "box b", "-r", "me/r1")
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
	if env.Previous == nil || env.Previous.ID != ea || env.Previous.Title != "box a" || env.Previous.At == "" {
		t.Errorf("previous = %+v, want %s 'box a' with a stamp", env.Previous, ea)
	}
}

// No record anywhere: the human line says unknown, the JSON key is null (still
// PRESENT, so "computed, no answer" differs from an older binary's absence).
func TestEpicDonePreviousUnknown(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "box a", "-r", "me/r1")

	got, code := run(t, "epic", "done", ea)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if !strings.Contains(got, "previous: unknown") {
		t.Errorf("done with no records should say unknown:\n%s", got)
	}

	eb := addEpic(t, "box b", "-r", "me/r1")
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

// Closing a parked box while another box holds its repo says none and names
// the holder (that repo's focus never left); a box with no repo says why it
// is unknown. --json keeps previous null for both.
func TestEpicDonePreviousSaysWhyThereIsNone(t *testing.T) {
	initStore(t)
	ea := addEpic(t, "box a", "-r", "me/r1")
	eb := addEpic(t, "box b", "-r", "me/r1")
	ec := addEpic(t, "box c", "-r", "me/r1")
	mustRun(t, "epic", "activate", ea)
	mustRun(t, "epic", "deactivate", ea)
	mustRun(t, "epic", "activate", eb)

	got, code := run(t, "epic", "done", ec)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if want := "previous: none (still held: me/r1 by " + eb + " — nothing to return to)"; !strings.Contains(got, want) {
		t.Errorf("done on a parked box beside an active one should say %q:\n%s", want, got)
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

	en := addEpic(t, "box n")
	var shown struct {
		Repos []string `json:"repos"`
	}
	if out, _ := run(t, "--json", "epic", "show", en); json.Unmarshal([]byte(out), &shown) != nil || len(shown.Repos) != 0 {
		t.Fatalf("fixture: box n should have no repo:\n%s", out)
	}
	got, code = run(t, "epic", "done", en)
	if code != 0 {
		t.Fatalf("epic done exit = %d:\n%s", code, got)
	}
	if !strings.Contains(got, "previous: unknown (this box has no repo") {
		t.Errorf("done on a repo-less box should say it has no repo:\n%s", got)
	}
}

// A previous box whose other repo is held is named with the reason, not with
// a command: `epic done --activate` used to print `return with furrow epic
// activate <q>` for a box the opened one had just taken a slot from, and that
// command was refused (t-aerf). --json carries the successor's fields.
func TestEpicDonePreviousNamesAHeldSlotInsteadOfACommand(t *testing.T) {
	initStore(t)
	ec := addEpic(t, "box c", "-r", "me/r1", "-r", "me/r2")
	eq := addEpic(t, "box q", "-r", "me/r1", "-r", "me/r2")
	eo := addEpic(t, "box o", "-r", "me/r1")
	mustRun(t, "epic", "activate", eq)
	mustRun(t, "epic", "deactivate", eq)
	mustRun(t, "epic", "activate", ec)

	jgot := mustRun(t, "--json", "epic", "done", ec, "--activate", eo)
	var env struct {
		Previous *struct {
			ID     string            `json:"id"`
			Reason string            `json:"reason"`
			Held   map[string]string `json:"held"`
		} `json:"previous"`
	}
	if err := json.Unmarshal([]byte(jgot), &env); err != nil || env.Previous == nil {
		t.Fatalf("parse previous: %v\n%s", err, jgot)
	}
	if p := env.Previous; p.ID != eq || p.Reason != "slot-held" || len(p.Held) != 1 || p.Held["me/r1"] != eo {
		t.Errorf("previous = %+v, want %s slot-held with me/r1 held by %s\n%s", p, eq, eo, jgot)
	}

	// The same situation through the standalone verbs: a third box holds the
	// slot when the box is left.
	mustRun(t, "epic", "reopen", ec)
	mustRun(t, "epic", "set", ec, "--rm-repo", "me/r1")
	mustRun(t, "epic", "activate", ec)
	for _, verb := range []string{"deactivate", "done"} {
		got := mustRun(t, "epic", verb, ec)
		want := "previous: " + eq + ` "box q" (activated `
		wantWhy := ") cannot open yet — its slot is held (me/r1 by " + eo + ")\n"
		if !strings.Contains(got, want) || !strings.Contains(got, wantWhy) {
			t.Errorf("epic %s should name the held slot (%q … %q):\n%s", verb, want, wantWhy, got)
		}
		if strings.Contains(got, "furrow epic activate "+eq) {
			t.Errorf("epic %s must not print a command that is refused:\n%s", verb, got)
		}
		if verb == "deactivate" {
			mustRun(t, "epic", "activate", ec)
		}
	}
	// What the line says is the refusal itself.
	if fe, _ := runErr(t, "epic", "activate", eq); fe == nil || fe.Kind != "epic-active-clash" {
		t.Errorf("activating %s should be an epic-active-clash, got %+v", eq, fe)
	}
}

// When the declared successor is the box whose slot is held, the successor
// line already says so. The previous line would name the same box for the
// same reason, so it is not printed a second time.
func TestEpicDoneActivateDoesNotRepeatAHeldSuccessorAsPrevious(t *testing.T) {
	initStore(t)
	ec := addEpic(t, "box c", "-r", "me/r1", "-r", "me/r2")
	ep := addEpic(t, "box p", "-r", "me/r1", "-r", "me/r2")
	eo := addEpic(t, "box o", "-r", "me/r1")
	mustRun(t, "epic", "activate", ep)
	mustRun(t, "epic", "deactivate", ep)
	mustRun(t, "epic", "activate", ec)
	mustRun(t, "epic", "set", ec, "--successor", ep)

	got := mustRun(t, "epic", "done", ec, "--activate", eo)
	if want := "successor: " + ep + ` "box p" cannot open yet — its slot is held (me/r1 by ` + eo + ")"; !strings.Contains(got, want) {
		t.Errorf("the successor line should say why it cannot open (%q):\n%s", want, got)
	}
	if strings.Contains(got, "previous:") {
		t.Errorf("the previous line would repeat the successor line:\n%s", got)
	}
}
