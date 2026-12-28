package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCLIBriefJSONShape(t *testing.T) {
	initStore(t)
	ra := addTask(t, "ready a", "--lane", "ready", "-r", "o/r")
	addTask(t, "wip task", "--lane", "in-progress", "-r", "o/r")
	bl := addTask(t, "blocked b", "--lane", "ready", "-r", "o/r", "--dep", ra)
	addTask(t, "loose idea") // no repo = a draft

	out, code := run(t, "--json", "brief", "-n", "1")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	var b struct {
		Repo string `json:"repo"`
		Next []struct {
			ID   string `json:"id"`
			Body string `json:"body"`
		} `json:"next"`
		NextTotal int `json:"next_total"`
		Blocked   []struct {
			ID        string   `json:"id"`
			BlockedBy []string `json:"blocked_by"`
		} `json:"blocked"`
		Revisit map[string]any `json:"revisit"`
		Drafts  int            `json:"drafts"`
	}
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("parse brief --json: %v\n%s", err, out)
	}
	if len(b.Next) != 1 || b.Next[0].ID != ra {
		t.Fatalf("next = %+v, want just ready-a (the -n cap)", b.Next)
	}
	if !strings.Contains(b.Next[0].Body, "# ready a") {
		t.Errorf("next picks must carry body, got %q", b.Next[0].Body)
	}
	if b.NextTotal != 2 {
		t.Errorf("next_total = %d, want 2 (cap must not hide the queue size)", b.NextTotal)
	}
	if len(b.Blocked) != 1 || b.Blocked[0].ID != bl || strings.Join(b.Blocked[0].BlockedBy, ",") != ra {
		t.Errorf("blocked = %+v, want blocked-b waiting on ready-a", b.Blocked)
	}
	if b.Drafts != 1 {
		t.Errorf("drafts = %d, want 1", b.Drafts)
	}
	if b.Revisit == nil {
		t.Errorf("revisit summary must be present in brief:\n%s", out)
	}
	// A task's dep-done is no part of the summary, in brief or in sync.
	if _, ok := b.Revisit["dep-done"]; ok {
		t.Errorf("brief must not report dep-done:\n%s", out)
	}
}

// brief always shows the revisit section, so each of its lists is there on a
// board with nothing to look at again: [], neither null nor a missing key.
func TestCLIBriefRevisitHasEveryListWhenNothingIsFlagged(t *testing.T) {
	initStore(t)
	out := mustRun(t, "--json", "brief")
	var b struct {
		Revisit map[string]json.RawMessage `json:"revisit"`
	}
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("parse brief --json: %v\n%s", err, out)
	}
	keys := []string{"stale", "epic-all-done", "epic-stuck", "epic-stale", "epic-dep-done"}
	for _, key := range keys {
		if got := string(b.Revisit[key]); got != "[]" {
			t.Errorf("revisit.%s = %q, want []", key, got)
		}
	}
	if len(b.Revisit) != len(keys) {
		t.Errorf("revisit has %d keys, want the %d this test names:\n%s", len(b.Revisit), len(keys), out)
	}
}

func TestCLIBriefHumanAndEmpty(t *testing.T) {
	initStore(t)

	// An empty board is a healthy brief: exit 0, every section present.
	out, code := run(t, "brief")
	if code != 0 {
		t.Fatalf("empty brief exit = %d:\n%s", code, out)
	}
	for _, want := range []string{"next", "blocked", "revisit", "drafts"} {
		if !strings.Contains(out, want) {
			t.Errorf("human brief missing the %q section:\n%s", want, out)
		}
	}

	addTask(t, "ready a", "--lane", "ready", "-r", "o/r")
	out, code = run(t, "brief")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, "ready a") {
		t.Errorf("human brief should list the next pick:\n%s", out)
	}
	if strings.Contains(out, "# ready a") {
		t.Errorf("human brief must NOT dump bodies (that is --json's payload):\n%s", out)
	}

	// A done dep is no nudge: it is on neither the human line nor the JSON
	// summary, which carries what the line does.
	dep := addTask(t, "the dep", "--lane", "ready", "-r", "o/r")
	mustRun(t, "done", dep)
	user := addTask(t, "needs the dep", "--lane", "ready", "-r", "o/r", "--dep", dep)
	out = mustRun(t, "brief")
	if !strings.Contains(out, "revisit: 0 stale\n") || strings.Contains(out, "dep-done") {
		t.Errorf("human brief's revisit line must count stale only:\n%s", out)
	}
	var jb struct {
		Revisit map[string][]string `json:"revisit"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "brief")), &jb); err != nil {
		t.Fatalf("parse brief --json: %v", err)
	}
	for key, ids := range jb.Revisit {
		if len(ids) != 0 {
			t.Errorf("brief --json revisit.%s = %v, want nothing for a done dep", key, ids)
		}
	}
	if rout := mustRun(t, "--json", "revisit"); !strings.Contains(rout, user) || !strings.Contains(rout, `"dep-done"`) {
		t.Errorf("revisit must still list %s under dep-done:\n%s", user, rout)
	}
}

func TestCLIBriefNDJSONIsOneLine(t *testing.T) {
	initStore(t)
	addTask(t, "ready a", "--lane", "ready", "-r", "o/r")

	out, code := run(t, "--ndjson", "brief")
	if code != 0 {
		t.Fatalf("brief --ndjson exit = %d:\n%s", code, out)
	}
	if n := strings.Count(strings.TrimRight(out, "\n"), "\n"); n != 0 {
		t.Errorf("--ndjson must emit ONE compact line (single-object command), got %d extra newlines:\n%s", n, out)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("ndjson line must be valid JSON: %v\n%s", err, out)
	}
}

func TestCLIBriefEmptyCollectionsAreNeverNull(t *testing.T) {
	initStore(t)

	// A board with nothing to report must still emit [] everywhere — an agent
	// indexes the arrays unconditionally (the house nil-slice rule). sync hides
	// an empty revisit summary behind omitempty; brief always shows it, so it
	// must normalize.
	out, code := run(t, "--json", "brief")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	if strings.Contains(out, "null") {
		t.Errorf("brief --json must not contain null (empty = []):\n%s", out)
	}
}

// The epic header end to end: JSON carries active[] + epics_declared (and the
// lint ride-along when the board has errors); human mode explains BOTH states —
// the active focus line, and why next is empty when nothing is active.
func TestCLIBriefEpicHeader(t *testing.T) {
	initStore(t)
	addTask(t, "ready a", "--lane", "ready", "-r", "o/r")
	run(t, "epic", "add", "the focus")

	out, code := run(t, "brief")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, "none active") {
		t.Errorf("human brief must explain the empty next on a participating board:\n%s", out)
	}

	out, code = run(t, "epic", "move", "focus", "active")
	if code != 0 {
		t.Fatalf("activate exit = %d:\n%s", code, out)
	}

	out, code = run(t, "--json", "brief")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	var b struct {
		Active []struct {
			ID       string `json:"id"`
			Progress struct {
				Total int `json:"total"`
			} `json:"progress"`
		} `json:"active_epics"`
		EpicsDeclared bool `json:"epics_declared"`
		Lint          *struct {
			Errors int            `json:"errors"`
			Codes  map[string]int `json:"codes"`
		} `json:"lint"`
	}
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("parse brief --json: %v\n%s", err, out)
	}
	if !b.EpicsDeclared || len(b.Active) != 1 || !strings.HasPrefix(b.Active[0].ID, "e-") {
		t.Fatalf("active/epics_declared = %+v, want the one active epic", b)
	}
	// The open task is unfiled, which is no error until the board requires an
	// epic; once it does, the lint ride-along must surface epic-required — the
	// state a session must fix.
	if b.Lint != nil {
		t.Errorf("an unfiled task is not a lint error on the shipped config, got %+v\n%s", b.Lint, out)
	}
	mustRun(t, "config", "set", "lint.epic_required", "true")
	out, _ = run(t, "--json", "brief")
	b.Lint = nil
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("parse brief --json: %v\n%s", err, out)
	}
	if b.Lint == nil || b.Lint.Codes["epic-required"] == 0 {
		t.Errorf("lint ride-along should count epic-required, got %+v\n%s", b.Lint, out)
	}

	out, _ = run(t, "brief")
	if !strings.Contains(out, "epic: ▶") {
		t.Errorf("human brief must lead with the active focus line:\n%s", out)
	}
	if !strings.Contains(out, "lint:") {
		t.Errorf("human brief must print the lint line when errors exist:\n%s", out)
	}
}

// epic show folds the body in, both modes — the prose (goal context, the
// activated lines) is the follow-up read a session actually wants.
func TestCLIEpicShowCarriesTheBody(t *testing.T) {
	initStore(t)
	run(t, "epic", "add", "the focus", "--body", "# the focus\n\nthe plan lives here\n")

	out, code := run(t, "--json", "epic", "show", "focus")
	if code != 0 {
		t.Fatalf("epic show exit = %d:\n%s", code, out)
	}
	var v struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("parse epic show --json: %v\n%s", err, out)
	}
	if !strings.Contains(v.Body, "the plan lives here") {
		t.Errorf("body must carry the body, got %q", v.Body)
	}

	out, _ = run(t, "epic", "show", "focus")
	if !strings.Contains(out, "the plan lives here") {
		t.Errorf("human epic show must print the body:\n%s", out)
	}
}

// TestCLIBriefBlockedBandNamesItsScope: the band once printed a bare
// "blocked (0)" on a board whose open work was mostly waiting on a dep, which
// read as "nothing is stuck". Both surfaces must now carry the wider count.
func TestCLIBriefBlockedBandNamesItsScope(t *testing.T) {
	initStore(t)
	gate := addTask(t, "the gate", "--lane", "ready", "-r", "o/r")
	addTask(t, "blocked in backlog", "--lane", "backlog", "-r", "o/r", "--dep", gate)
	addTask(t, "blocked but parked", "--lane", "icebox", "-r", "o/r", "--dep", gate)

	out, code := run(t, "brief")
	if code != 0 {
		t.Fatalf("brief exit = %d:\n%s", code, out)
	}
	// Nothing is blocked inside ready+in-progress, but one open row is.
	want := "blocked (0 in ready+in-progress / 1 in all open lanes):"
	if !strings.Contains(out, want) {
		t.Errorf("human band must name its lanes and the wider count.\nwant line: %s\ngot:\n%s", want, out)
	}

	jout, code := run(t, "--json", "brief")
	if code != 0 {
		t.Fatalf("brief --json exit = %d:\n%s", code, jout)
	}
	var b struct {
		Blocked      []map[string]any `json:"blocked"`
		BlockedTotal int              `json:"blocked_total"`
	}
	if err := json.Unmarshal([]byte(jout), &b); err != nil {
		t.Fatalf("parse brief --json: %v\n%s", err, jout)
	}
	if len(b.Blocked) != 0 {
		t.Errorf("blocked = %+v, want empty (nothing stuck in a next lane)", b.Blocked)
	}
	if b.BlockedTotal != 1 {
		t.Errorf("blocked_total = %d, want 1 (the backlog row; the icebox one is terminal)", b.BlockedTotal)
	}
}

// The revisit line's stale count leaves out the open members of an epic
// waiting its turn, and `furrow revisit` lists them: the line says how many it
// left out, so the two numbers add up. A session had compared `36 stale` on
// the line with 89 in the read and could not tell which was wrong (t-fy67).
func TestCLIBriefStaleCountAddsUpToRevisit(t *testing.T) {
	initStore(t)
	var box struct {
		ID   string `json:"id"`
		Lane string `json:"lane"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "add", "waits its turn")), &box); err != nil {
		t.Fatal(err)
	}
	if box.Lane != "someday" {
		t.Fatalf("this test needs an epic that is open and not active, got %+v", box)
	}
	addTask(t, "member of the waiting epic", "--lane", "ready", "-r", "o/r", "-e", box.ID)
	addTask(t, "on its own", "--lane", "ready", "-r", "o/r", "--unfiled")

	testClock = shiftedClock{400 * 24 * time.Hour}
	t.Cleanup(func() { testClock = nil })

	const line = "revisit: 1 stale (1 more in epics waiting their turn)\n"
	if out := mustRun(t, "brief"); !strings.Contains(out, line) {
		t.Errorf("brief should carry %q:\n%s", line, out)
	}
	var rows []struct {
		Revisit []struct {
			Code string `json:"code"`
		} `json:"signals"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "revisit")), &rows); err != nil {
		t.Fatal(err)
	}
	stale := 0
	for _, r := range rows {
		for _, s := range r.Revisit {
			if s.Code == "stale" {
				stale++
			}
		}
	}
	if stale != 2 {
		t.Errorf("revisit lists %d stale task(s), want the line's 1 + 1", stale)
	}
}
