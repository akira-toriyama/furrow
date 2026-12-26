package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// noDoneLaneApp is a board whose done lane was renamed in lanes.order alone:
// lanes.done still names "done". The init template's order ends with bin, which
// stands in for the done lane.
func noDoneLaneApp(t *testing.T) *App {
	t.Helper()
	doc := "[lanes]\norder = [\"inbox\", \"ready\", \"完了\", \"icebox\", \"bin\"]\ndone = \"done\"\nterminal = [\"完了\", \"icebox\", \"bin\"]\n"
	cfg, warn, err := config.LoadBytes([]byte(doc), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DoneLaneMissing != "done" || cfg.DoneLane != "bin" {
		t.Fatalf("DoneLaneMissing = %q, DoneLane = %q; want \"done\" and its stand-in bin", cfg.DoneLaneMissing, cfg.DoneLane)
	}
	a := NewWithStore(newStore(cfg), cfg, &fixedClock{t: defaultNow})
	a.Warnings = warn
	return a
}

// While lanes.done names a lane the order does not have, every write that would
// close a task is refused (exit 2) and writes nothing: it closed the task into
// the stand-in, bin, without a word. A move to another lane lands, reads go on,
// and lint says it as an error.
func TestNoTaskIsClosedWhileTheDoneLaneIsNotInTheOrder(t *testing.T) {
	a := noDoneLaneApp(t)
	tk := mustAdd(t, a, "work", AddOpts{Lane: "ready"})
	before := taskBoard(t, a)

	refused := func(what string, err error) {
		t.Helper()
		ce := core.AsError(err)
		if ce == nil || ce.Code != core.CodeValidation || ce.Kind != core.KindValidation {
			t.Errorf("%s = %v, want a validation refusal (exit 2)", what, err)
			return
		}
		if !strings.Contains(ce.Msg, `lanes.done "done"`) || !strings.Contains(ce.Msg, "furrow config set lanes.done") {
			t.Errorf("%s: %q, want the key, its value and the fix", what, ce.Msg)
		}
	}
	_, _, err := a.DoneMany([]string{tk.ID}, nil)
	refused("done", err)
	_, _, err = a.MoveMany([]string{tk.ID}, "bin", nil)
	refused("move to the stand-in", err)
	_, _, _, err = a.Set(tk.ID, SetOpts{Lane: ptr("bin")})
	refused("set --lane", err)
	_, err = a.Add("born closed", AddOpts{Lane: "bin"})
	refused("add --lane", err)
	refused("CheckLane", a.CheckLane("bin"))
	_, err = a.PreviewWrite(DoneWrite(nil), []string{tk.ID})
	refused("done over a selection", err)
	res, err := a.ApplyDirectives("SetLane-task: "+tk.ID+" bin\n", "#1", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 1 || res.Outcomes[0].Action != "error" || !strings.Contains(res.Outcomes[0].Error, `lanes.done "done"`) {
		t.Errorf("apply's close = %+v, want it refused", res.Outcomes)
	}
	if after := taskBoard(t, a); after != before {
		t.Errorf("a refused close changed the board:\n%s\n--- was\n%s", after, before)
	}

	if _, _, err := a.MoveMany([]string{tk.ID}, "完了", nil); err != nil {
		t.Fatalf("a move to a lane that is not the stand-in: %v", err)
	}
	if got, _, _ := a.Get(tk.ID); got.Lane != "完了" || got.Closed != nil {
		t.Errorf("task = lane %q closed %v, want 完了 and open: no lane is the done lane", got.Lane, got.Closed)
	}

	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ps, func(p core.Problem) bool {
		return p.Severity == core.SevError && p.Code == "config-clamp" && strings.Contains(p.Msg, `lanes.done "done" is not in lanes.order`)
	}) {
		t.Errorf("lint = %+v, want the config's missing done lane as an error", ps)
	}
}

// taskBoard is every task shard and body as the store holds them.
func taskBoard(t *testing.T, a *App) string {
	t.Helper()
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := range idx.Tasks {
		shard, err := core.MarshalTask(&idx.Tasks[i])
		if err != nil {
			t.Fatal(err)
		}
		_, body, _ := a.Get(idx.Tasks[i].ID)
		b.WriteString(string(shard) + body)
	}
	return b.String()
}
