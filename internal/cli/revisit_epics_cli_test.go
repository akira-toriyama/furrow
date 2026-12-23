package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

type revisitBoxRow struct {
	ID      string `json:"id"`
	Revisit []struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"signals"`
}

// `revisit --epics` is the read the sync/brief nudge names for the epic counts:
// the epics with a signal, as an array of epics carrying the same `signals`
// array a task row does — and the plain task read stays an array of tasks
// (ridge decodes it as one), so an epic never shows up there.
func TestCLIRevisitBoxesListsFlaggedEpics(t *testing.T) {
	initStore(t)
	stuck := addEpic(t, "an epic with nothing actionable", "-r", "o/r")
	held := addTask(t, "parked member", "--lane", "backlog", "-e", stuck, "-r", "o/r")
	mustRun(t, "epic", "move", stuck, "active")
	quiet := addEpic(t, "an epic that is fine", "-r", "o/q")
	addTask(t, "ready member", "--lane", "ready", "-e", quiet, "-r", "o/q")
	mustRun(t, "epic", "move", quiet, "active")
	parked := addEpic(t, "an epic waiting its turn")
	addTask(t, "not started", "--lane", "backlog", "-e", parked)

	out, code := run(t, "--json", "revisit", "--epics")
	if code != 0 {
		t.Fatalf("revisit --epics --json exit = %d:\n%s", code, out)
	}
	var rows []revisitBoxRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("revisit --epics --json should be an array of epics, got %v:\n%s", err, out)
	}
	if len(rows) != 1 || rows[0].ID != stuck {
		t.Fatalf("want exactly the stuck epic %s, got %+v", stuck, rows)
	}
	if len(rows[0].Revisit) != 1 || rows[0].Revisit[0].Code != core.RevisitEpicStuck {
		t.Errorf("want one epic-stuck reason, got %+v", rows[0].Revisit)
	}
	// The member to move is in the detail, so this one read, in either form,
	// says which id unsticks the epic.
	if d := rows[0].Revisit[0].Detail; !strings.HasSuffix(d, " — only the lane holds "+held) {
		t.Errorf("the detail should name %s, got %q", held, d)
	}

	hout, hcode := run(t, "revisit", "--epics")
	if hcode != 0 {
		t.Fatalf("revisit --epics exit = %d:\n%s", hcode, hout)
	}
	if !strings.Contains(hout, stuck) || !strings.Contains(hout, "← "+core.RevisitEpicStuck+": "+rows[0].Revisit[0].Detail+"\n") {
		t.Errorf("the human row should name the epic and end with its signal's code and detail:\n%s", hout)
	}
	if strings.Contains(hout, quiet) || strings.Contains(hout, parked) {
		t.Errorf("an epic with no signal must not be listed:\n%s", hout)
	}

	tout, tcode := run(t, "--json", "revisit")
	if tcode != 0 {
		t.Fatalf("revisit --json exit = %d:\n%s", tcode, tout)
	}
	var trows []revisitRow
	if err := json.Unmarshal([]byte(tout), &trows); err != nil {
		t.Fatalf("revisit --json should stay an array of tasks: %v\n%s", err, tout)
	}
	for _, r := range trows {
		if strings.HasPrefix(r.ID, "e-") {
			t.Errorf("the task read must stay tasks-only; an epic row leaked into it: %+v", r)
		}
	}
}

// A clean board lists no epic: [] in --json, exit 0 — the same healthy-empty
// contract as the task read.
func TestCLIRevisitBoxesEmptyExit0(t *testing.T) {
	initStore(t)
	out, code := run(t, "--json", "revisit", "--epics")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Errorf("empty revisit --epics --json = %q (exit %d), want [] exit 0", out, code)
	}
	hout, hcode := run(t, "revisit", "--epics")
	if hcode != 0 || strings.TrimSpace(hout) != "(no epics)" {
		t.Errorf("empty human revisit --epics = %q (exit %d), want (no epics) exit 0", hout, hcode)
	}
}

// The task-shaped filters have no meaning on an epic row, so combining them
// with --epics is a usage error rather than a silently ignored flag.
func TestCLIRevisitBoxesRefusesTaskFilters(t *testing.T) {
	initStore(t)
	for _, args := range [][]string{
		{"revisit", "--epics", "-q", "label:cli"},
		{"revisit", "--epics", "-l", "cli"},
		{"revisit", "--epics", "-e", "e-none"},
		{"revisit", "--epics", "-e", ""}, // presence refuses, not the value
	} {
		fe, _ := runErr(t, append([]string{"--json"}, args...)...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "--epics") {
			t.Errorf("%v: want a validation error naming --epics, got %+v", args, fe)
		}
	}
}
