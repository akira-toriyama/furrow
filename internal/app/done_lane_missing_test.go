package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// noDoneLaneBoards are boards with no done lane, each the init template's with
// its done lane renamed in lanes.order alone: lanes.done still names "done", or
// it was deleted or emptied and so is "done" by default. The order ends with
// bin, which stands in for the done lane. says opens the refusal, warns the
// config's warning.
var noDoneLaneBoards = map[string]struct{ doc, says, warns string }{
	"lanes.done written": {
		"[lanes]\norder = [\"inbox\", \"ready\", \"完了\", \"icebox\", \"bin\"]\ndone = \"done\"\nterminal = [\"完了\", \"icebox\", \"bin\"]\n",
		`lanes.done "done" in the board's config.toml is not in lanes.order`,
		`lanes.done "done" is not in lanes.order`,
	},
	"lanes.done unset": {
		"[lanes]\norder = [\"inbox\", \"ready\", \"完了\", \"icebox\", \"bin\"]\nterminal = [\"完了\", \"icebox\", \"bin\"]\n",
		`lanes.done is unset in the board's config.toml, and its default "done" is not in lanes.order`,
		`lanes.done is unset, and its default "done" is not in lanes.order`,
	},
	"lanes.done empty": {
		"[lanes]\norder = [\"inbox\", \"ready\", \"完了\", \"icebox\", \"bin\"]\ndone = \"\"\nterminal = [\"完了\", \"icebox\", \"bin\"]\n",
		`lanes.done is empty in the board's config.toml, and its default "done" is not in lanes.order`,
		`lanes.done is empty, and its default "done" is not in lanes.order`,
	},
}

func noDoneLaneApp(t *testing.T, doc string) *App {
	t.Helper()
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

// refusedForNoDoneLane fails unless err is the refusal of a write that needs
// the done lane (exit 2), saying why and how to fix it.
func refusedForNoDoneLane(t *testing.T, what, says string, err error) {
	t.Helper()
	ce := core.AsError(err)
	if ce == nil || ce.Code != core.CodeValidation || ce.Kind != core.KindValidation {
		t.Errorf("%s = %v, want a validation refusal (exit 2)", what, err)
		return
	}
	if !strings.HasPrefix(ce.Msg, says) || !strings.Contains(ce.Msg, "furrow config set lanes.done") || !strings.Contains(ce.Msg, `add "done" to lanes.order`) {
		t.Errorf("%s: %q, want %q, then the fix", what, ce.Msg, says)
	}
}

// While the board has no done lane, every write that would close a task is
// refused (exit 2) and writes nothing: it closed the task into the stand-in,
// bin, without a word. A move to another lane lands, reads go on, and lint
// says it as an error.
func TestNoTaskIsClosedWhileTheDoneLaneIsNotInTheOrder(t *testing.T) {
	for name, b := range noDoneLaneBoards {
		t.Run(name, func(t *testing.T) {
			a := noDoneLaneApp(t, b.doc)
			tk := mustAdd(t, a, "work", AddOpts{Lane: "ready"})
			before := taskBoard(t, a)

			refused := func(what string, err error) {
				t.Helper()
				refusedForNoDoneLane(t, what, b.says, err)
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
			if len(res.Outcomes) != 1 || res.Outcomes[0].Action != "error" || !strings.Contains(res.Outcomes[0].Error, b.says) {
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
				return p.Severity == core.SevError && p.Code == "config-clamp" && strings.Contains(p.Msg, b.warns)
			}) {
				t.Errorf("lint = %+v, want the config's missing done lane as an error", ps)
			}
		})
	}
}

// While the board has no done lane, archive refuses too, by id and by age, a
// preview as well, and writes nothing: the stand-in's tasks are not done ones.
// `archive <id>` archived an open task of bin, and told to move any other task
// to bin first (a close this board refuses); the age sweep took a task a v11
// board had closed into its last lane. lint does not nudge toward an archive
// that refuses.
func TestNoTaskIsArchivedWhileTheBoardHasNoDoneLane(t *testing.T) {
	for name, b := range noDoneLaneBoards {
		t.Run(name, func(t *testing.T) {
			a := noDoneLaneApp(t, b.doc)
			a.Cfg.LintArchiveDone = 1
			closed := defaultNow.AddDate(-1, 0, 0)
			seedTask(t, a, core.Task{ID: "t-0001", Title: "closed into bin by v11", Lane: "bin", Closed: &closed}, "")
			seedTask(t, a, core.Task{ID: "t-0002", Title: "dropped", Lane: "bin"}, "")
			open := mustAdd(t, a, "open", AddOpts{})
			before := taskBoard(t, a)

			for _, dry := range []bool{true, false} {
				for _, id := range []string{"t-0001", "t-0002", open.ID} {
					_, err := a.ArchiveIDs([]string{id}, dry)
					refusedForNoDoneLane(t, fmt.Sprintf("archive %s (dry run %v)", id, dry), b.says, err)
				}
				_, err := a.Archive(0, dry)
				refusedForNoDoneLane(t, fmt.Sprintf("archive by age (dry run %v)", dry), b.says, err)
			}
			if after := taskBoard(t, a); after != before {
				t.Errorf("a refused archive changed the board:\n%s\n--- was\n%s", after, before)
			}

			ps, err := a.Lint()
			if err != nil {
				t.Fatal(err)
			}
			if i := slices.IndexFunc(ps, func(p core.Problem) bool { return p.Code == "archive-backlog" }); i >= 0 {
				t.Errorf("lint = %+v, want no nudge toward an archive that refuses", ps[i])
			}
		})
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
