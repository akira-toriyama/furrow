package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// pastClock stamps writes at a fixed past instant so tests can seed aged tasks.
type pastClock struct{ t time.Time }

func (c pastClock) Now() time.Time { return c.t.UTC().Truncate(time.Second) }

type revisitRow struct {
	ID      string `json:"id"`
	Revisit []struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"signals"`
}

func TestCLIRevisitJSONReasons(t *testing.T) {
	initStore(t)
	id := addTask(t, "needs estimates", "--lane", "ready") // fresh, no value/effort

	out, code := run(t, "--json", "revisit")
	if code != 0 {
		t.Fatalf("revisit --json exit = %d:\n%s", code, out)
	}
	var rows []revisitRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("revisit --json should be an array with reasons, got %v:\n%s", err, out)
	}
	var got *revisitRow
	for i := range rows {
		if rows[i].ID == id {
			got = &rows[i]
		}
	}
	if got == nil {
		t.Fatalf("unestimated task %s should surface for revisit:\n%s", id, out)
	}
	codes := map[string]bool{}
	for _, r := range got.Revisit {
		codes[r.Code] = true
	}
	if !codes[core.RevisitValueUnset] || !codes[core.RevisitEffortUnset] {
		t.Errorf("expected value-unset + effort-unset, got %+v", got.Revisit)
	}
}

// --lane keeps the flagged tasks of the lanes it names, a watched parked lane
// included. A lane revisit never reads is exit 2, as on `next --lanes`: an empty
// list would say that nothing in it needs a look.
func TestCLIRevisitLane(t *testing.T) {
	initStore(t)
	inbox, ready := addTask(t, "in the inbox", "--lane", "inbox"), addTask(t, "ready", "--lane", "ready")
	addTask(t, "backlog", "--lane", "backlog")
	if got := qIDs2(t, "revisit", "--lane", "ready"); !slices.Equal(got, []string{ready}) {
		t.Errorf("--lane ready = %v, want %s", got, ready)
	}
	if got := qIDs2(t, "revisit", "--lane", "inbox,ready"); !slices.Equal(got, []string{inbox, ready}) {
		t.Errorf("--lane inbox,ready = %v, want %s then %s", got, inbox, ready)
	}
	if fe, _ := runErr(t, "revisit", "--lane", "nosuch,done"); fe == nil || fe.Kind != core.KindUnknownLane {
		t.Errorf("an unknown lane is named first, got %+v", fe)
	}
	mustRun(t, "config", "set", "revisit.watch_lanes", "waiting")
	mustRun(t, "revisit", "--lane", "waiting")
	fe, _ := runErr(t, "revisit", "--lane", "done,ready,icebox,waiting")
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "`furrow ls --lane done,icebox`") {
		t.Fatalf("want exit 2 naming the lanes revisit does not read, got %+v", fe)
	}
	if slices.Contains(fe.Candidates, "done") || !slices.Contains(fe.Candidates, "waiting") || !slices.Contains(fe.Candidates, "ready") {
		t.Errorf("candidates = %v, want the lanes revisit reads", fe.Candidates)
	}
}

func TestCLIRevisitEmptyExit0(t *testing.T) {
	initStore(t)
	// nothing to revisit is the healthy state: exit 0 (diverges from `next`),
	// and --json is [] not null.
	out, code := run(t, "--json", "revisit")
	if code != 0 {
		t.Errorf("empty revisit should exit 0, got %d:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("empty revisit --json should be [], got %q", out)
	}
}

func TestCLIRevisitStaleDaysFlagParses(t *testing.T) {
	initStore(t)
	addTask(t, "estimated", "--lane", "ready", "--value", "3", "--effort", "2", "-r", "o/r")
	// estimated + repo-attached + fresh + no deps + stale disabled -> nothing surfaces.
	out, code := run(t, "--json", "revisit", "--stale-days", "0")
	if code != 0 {
		t.Fatalf("revisit --stale-days exit = %d:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("estimated fresh task should not surface with stale disabled, got %q", out)
	}
}

func TestCLIRevisitNDJSON(t *testing.T) {
	initStore(t)
	id := addTask(t, "needs estimates", "--lane", "ready")

	out, code := run(t, "--ndjson", "revisit")
	if code != 0 {
		t.Fatalf("revisit --ndjson exit = %d:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly 1 ndjson line, got %d:\n%s", len(lines), out)
	}
	var row revisitRow
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil {
		t.Fatalf("ndjson line is not valid JSON: %v\n%s", err, lines[0])
	}
	if row.ID != id || len(row.Revisit) == 0 {
		t.Errorf("ndjson row should carry id %s and a non-empty revisit array, got %+v", id, row)
	}

	// empty store: zero lines, no stray blank line, still exit 0.
	initStore(t)
	out, code = run(t, "--ndjson", "revisit")
	if code != 0 {
		t.Errorf("empty revisit --ndjson should exit 0, got %d", code)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("empty revisit --ndjson should print nothing, got %q", out)
	}
}

// TestCLIRevisitConfigStaleDaysDefault pins the precedence at the CLI seam: with
// no --stale-days flag, the bare command must drive staleness from
// [revisit].stale_days in config. A task aged past the configured window surfaces
// as `stale`. (Aged via a past-clock app over the same store, since the CLI uses
// the real system clock.)
func TestCLIRevisitConfigStaleDaysDefault(t *testing.T) {
	dir := t.TempDir()
	if _, err := app.Init(dir); err != nil {
		t.Fatal(err)
	}
	fdir := filepath.Join(dir, app.DirName)
	if err := os.WriteFile(filepath.Join(fdir, "config.toml"), []byte("[revisit]\nstale_days = 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(app.EnvDir, fdir)

	// Seed an estimated task whose Updated is 30 days ago (so only `stale` can fire).
	cfg, _, err := config.Load(filepath.Join(fdir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st := fsstore.New(fdir, cfg.Lanes, cfg.IDPrefix, cfg.EpicIDPrefix, cfg.IDWidth)
	aged := app.NewWithStore(st, cfg, pastClock{t: time.Now().AddDate(0, 0, -30)})
	v, e := 3, 2
	old, err := aged.Add("aged task", app.AddOpts{Lane: "ready", Value: &v, Effort: &e, Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}

	out, code := run(t, "--json", "revisit")
	if code != 0 {
		t.Fatalf("revisit exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, old.ID) || !strings.Contains(out, core.RevisitStale) {
		t.Errorf("config [revisit].stale_days should surface the aged task as stale:\n%s", out)
	}
}

// TestCLIRevisitHumanRowsEndWithSignals pins the human table's trailer: every
// row ends `← code: detail` (several signals joined by `; `), the same reasons
// --json attaches. The row is still ONE line per task, so `revisit | grep <id>`
// yields the signal with it. A dep-done row names the deps, and there is none
// while one of them is open.
func TestCLIRevisitHumanRowsEndWithSignals(t *testing.T) {
	initStore(t)
	gate := addTask(t, "gate", "--lane", "ready", "--value", "3", "--effort", "2", "-r", "o/r")
	other := addTask(t, "still open", "--lane", "ready", "--value", "3", "--effort", "2", "-r", "o/r")
	waits := addTask(t, "waits on gate and other", "--lane", "backlog", "--value", "3", "--effort", "2", "-r", "o/r", "--dep", gate, "--dep", other)
	one := addTask(t, "waits on gate", "--lane", "backlog", "--value", "3", "--effort", "2", "-r", "o/r", "--dep", gate)
	mustRun(t, "done", gate)
	if out := mustRun(t, "revisit"); strings.Contains(out, waits) {
		t.Errorf("%s still waits on %s, so it has no signal:\n%s", waits, other, out)
	}
	mustRun(t, "done", other)
	quiet := addTask(t, "no signal", "--lane", "ready", "--value", "3", "--effort", "2", "-r", "o/r")
	unest := addTask(t, "needs estimates", "--lane", "ready", "-r", "o/r")

	out, code := run(t, "revisit")
	if code != 0 {
		t.Fatalf("revisit exit = %d:\n%s", code, out)
	}
	rowOf := func(id string) string {
		t.Helper()
		var hits []string
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, id) {
				hits = append(hits, line)
			}
		}
		if len(hits) != 1 {
			t.Fatalf("%s should be exactly one row (grep-able), got %d:\n%s", id, len(hits), out)
		}
		return hits[0]
	}
	deps := []string{gate, other}
	slices.Sort(deps)
	if row, want := rowOf(waits), "  ← dep-done: all 2 deps are done ("+strings.Join(deps, ", ")+")"; !strings.HasSuffix(row, want) {
		t.Errorf("the row of a task with two done deps should end %q, got:\n%s", want, row)
	}
	if row, want := rowOf(one), "  ← dep-done: dep "+gate+" is done"; !strings.HasSuffix(row, want) {
		t.Errorf("the row of a task with one done dep should end %q, got:\n%s", want, row)
	}
	if row, want := rowOf(unest), "  ← value-unset: value estimate missing; effort-unset: effort estimate missing"; !strings.HasSuffix(row, want) {
		t.Errorf("multi-signal row should end %q, got:\n%s", want, row)
	}
	if strings.Contains(out, quiet) {
		t.Errorf("a task with no signal must not surface (%s):\n%s", quiet, out)
	}
}

// A waiting task nobody touched is stale on a new board, which watches the lane
// ([revisit].watch_lanes): `revisit` lists it and `brief` counts it on its
// revisit line. It reaches no routine read on a board that watches no lane. One
// `furrow note` answers it. (Aged via a past-clock app over the same store, as above.)
func TestCLIRevisitReadsWatchLanesFromConfig(t *testing.T) {
	initStore(t)
	fdir := os.Getenv(app.EnvDir)
	cfg, _, err := config.Load(filepath.Join(fdir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st := fsstore.New(fdir, cfg.Lanes, cfg.IDPrefix, cfg.EpicIDPrefix, cfg.IDWidth)
	aged := app.NewWithStore(st, cfg, pastClock{t: time.Now().AddDate(0, 0, -45)})
	old, err := aged.Add("check once the upstream fix ships", app.AddOpts{Lane: "waiting", Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	surfaces := func() (listed bool, briefLine string) {
		t.Helper()
		out, code := run(t, "--json", "revisit", "--all-repos")
		if code != 0 {
			t.Fatalf("revisit exit = %d:\n%s", code, out)
		}
		var rows []revisitRow
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("revisit --json: %v\n%s", err, out)
		}
		for _, r := range rows {
			if r.ID != old.ID {
				continue
			}
			if len(r.Revisit) != 1 || r.Revisit[0].Code != core.RevisitStale {
				t.Errorf("a parked task with no due and no dep carries stale alone, got %+v", r.Revisit)
			}
			listed = true
		}
		out, code = run(t, "brief", "--all-repos")
		if code != 0 {
			t.Fatalf("brief exit = %d:\n%s", code, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "revisit: ") {
				briefLine = line
			}
		}
		// The JSON agrees with the line: the id is in revisit.stale exactly
		// when the row is listed.
		out, code = run(t, "--json", "brief", "--all-repos")
		if code != 0 {
			t.Fatalf("brief --json exit = %d:\n%s", code, out)
		}
		var b struct {
			Revisit struct {
				Stale []string `json:"stale"`
			} `json:"revisit"`
		}
		if err := json.Unmarshal([]byte(out), &b); err != nil {
			t.Fatalf("brief --json: %v\n%s", err, out)
		}
		if got := len(b.Revisit.Stale) == 1 && b.Revisit.Stale[0] == old.ID; got != listed {
			t.Errorf("brief --json revisit.stale = %v, but revisit listed=%v", b.Revisit.Stale, listed)
		}
		return listed, briefLine
	}

	mustRun(t, "config", "set", "revisit.watch_lanes", "")
	if listed, line := surfaces(); listed || !strings.HasPrefix(line, "revisit: 0 stale") {
		t.Errorf("with no lane watched the waiting task must stay out: listed=%v, brief %q", listed, line)
	}
	mustRun(t, "config", "set", "revisit.watch_lanes", "waiting")
	if listed, line := surfaces(); !listed || !strings.HasPrefix(line, "revisit: 1 stale") {
		t.Errorf("with the lane named, as init names it, the waiting task must surface: listed=%v, brief %q", listed, line)
	}
	if out, code := run(t, "note", old.ID, "still waiting — the fix is not out"); code != 0 {
		t.Fatalf("note exit = %d:\n%s", code, out)
	}
	if listed, line := surfaces(); listed || !strings.HasPrefix(line, "revisit: 0 stale") {
		t.Errorf("a note must answer the stale signal: listed=%v, brief %q", listed, line)
	}
}
