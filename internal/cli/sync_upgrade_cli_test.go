package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// flagDay is a board two clones hold as a v11 furrow left it: one epic, a task
// filed under it, both pushed. The writes a v11 furrow makes from there are
// planted by their bytes, since this one refuses the board.
type flagDay struct {
	*closeBoards
	epic, task string
}

const closedAt = `"closed": "2026-11-01T00:00:00Z"`

func newFlagDay(t *testing.T, active, closed bool) *flagDay {
	t.Helper()
	c := newCloseBoards(t)
	c.on(c.a)
	f := &flagDay{closeBoards: c, epic: addEpic(t, "big")}
	f.task = addTask(t, "one", "-e", f.epic)
	flag := "false"
	if active {
		flag = "true"
	}
	f.plant(c.a, epicShard(f.epic), `"goal": "",`, "\"goal\": \"\",\n  \"active\": "+flag+",",
		`"labels": [],`, "\"labels\": [],\n  \"repos\": [],", `"lane": "someday"`, "\"standing\": false,\n  \"pinned\": false")
	if closed {
		f.plant(c.a, epicShard(f.epic), `"closed": null`, closedAt)
	}
	f.plant(c.a, closedShard(f.task), ",\n  \"meta\": {}", "")
	f.plant(c.a, ".furrow/meta.json", "14", "13")
	gittest.RunGit(t, c.git, c.a, "add", "-A")
	gittest.RunGit(t, c.git, c.a, "commit", "-q", "-m", "the board before the flag day")
	gittest.RunGit(t, c.git, c.a, "push", "-q")
	gittest.RunGit(t, c.git, c.b, "pull", "-q")
	return f
}

// plant replaces pairs of text in a clone's file, each of which must be there.
func (f *flagDay) plant(clone, rel string, pairs ...string) {
	f.t.Helper()
	p := filepath.Join(clone, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	for i := 0; i < len(pairs); i += 2 {
		if !strings.Contains(string(b), pairs[i]) {
			f.t.Fatalf("no %q in %s:\n%s", pairs[i], rel, b)
		}
		b = []byte(strings.Replace(string(b), pairs[i], pairs[i+1], 1))
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// upgrade is step 3 of `furrow upgrade --help`, on a. renamed names the lanes
// first, as the help has an operator do who wants other names.
func (f *flagDay) upgrade(renamed bool) {
	f.t.Helper()
	f.on(f.a)
	if renamed {
		mustRun(f.t, "config", "set", "epic.lanes.order", "active,doing,shortlist,someday,standing,achieved,dropped")
		mustRun(f.t, "config", "set", "epic.lanes.active", "doing")
		mustRun(f.t, "config", "set", "epic.lanes.order", "doing,shortlist,someday,standing,achieved,dropped")
	}
	mustRun(f.t, "upgrade", "--yes")
	mustRun(f.t, "sync")
}

// asksForUpgrade is the stop step 4 names: the way on is the upgrade, then the
// same sync.
func (f *flagDay) asksForUpgrade(sync ...string) {
	f.t.Helper()
	f.on(f.b)
	fe, _ := runErr(f.t, sync...)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		f.t.Fatalf("%v = %v, want sync-conflict", sync, fe)
	}
	if got, want := printedCommands(fe.Msg), []string{"furrow upgrade --yes", "furrow " + strings.Join(sync, " ")}; !slices.Equal(got, want) {
		f.t.Fatalf("the message prints %q, want %q:\n%s", got, want, fe.Msg)
	}
	details, _ := fe.Details.(map[string]any)
	if paths, _ := details["paths"].([]string); !slices.Equal(paths, []string{epicShard(f.epic)}) {
		f.t.Errorf("details.paths = %v, want the epic's shard", details["paths"])
	}
	if out := gittest.RunGit(f.t, f.git, f.b, "stash", "list"); out != "" {
		f.t.Errorf("the stop left a stash:\n%s", out)
	}
	mustRun(f.t, "upgrade", "--yes")
}

// wantEpic is the epic's lane and whether it is closed, on both clones.
func (f *flagDay) wantEpic(lane string, closed bool) {
	f.t.Helper()
	f.wantSettled(nil)
	for _, dir := range []string{f.a, f.b} {
		f.on(dir)
		var e struct {
			Lane   string  `json:"lane"`
			Closed *string `json:"closed"`
		}
		if err := json.Unmarshal([]byte(mustRun(f.t, "--json", "epic", "show", f.epic)), &e); err != nil {
			f.t.Fatal(err)
		}
		if e.Lane != lane || (e.Closed != nil) != closed {
			f.t.Errorf("%s: the epic is in %q, closed %v; want %q, closed %v", filepath.Base(dir), e.Lane, e.Closed != nil, lane, closed)
		}
	}
}

// A v11 `epic done` or `epic reopen` this checkout had not pushed, and the
// upgrade upstream. The old schema says it in `closed`, the new one in `lane`:
// two lines of the shard, which git merged without a word, and the epic stayed
// as upstream had it (t-zdqh). The sync stops first now, and once this
// checkout is upgraded the two lanes are an ordinary dispute, which the
// operator settles for the close.
func TestSyncStopsBeforeItLosesAnEpicCloseToAnUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name           string
		closed         bool // on the board before the flag day
		upstream, mine string
		sync           []string
	}{
		{"done", false, "someday", "dropped", []string{"sync"}},
		{"reopen", true, "dropped", "someday", []string{"sync"}},
		{"done, with nothing committed", false, "someday", "dropped", []string{"sync", "--pull-only"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFlagDay(t, false, tc.closed)
			f.upgrade(false)
			from, to := `"closed": null`, closedAt
			if tc.closed {
				from, to = to, from
			}
			f.plant(f.b, epicShard(f.epic), from, to)

			f.asksForUpgrade(tc.sync...)
			fe := f.stop()
			f.follow(fe.Msg, f.show(epicShard(f.epic)), "furrow epic move "+f.epic+" "+tc.upstream, "furrow sync")
			f.on(f.b)
			mustRun(t, "epic", "move", f.epic, tc.mine)
			mustRun(t, "sync")
			f.wantEpic(tc.mine, !tc.closed)
		})
	}
}

// Step 4 of `furrow upgrade --help` in a clone with unpushed work, on a board
// whose lanes keep their names and on one that renamed them first. A write to
// any other key goes through at the first sync.
func TestTheFlagDayStepsReachTheEndInEveryClone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		renamed bool
		lane    string
	}{{"the default lanes", false, "active"}, {"renamed lanes", true, "doing"}} {
		t.Run(tc.name+", no epic closed", func(t *testing.T) {
			f := newFlagDay(t, true, false)
			f.upgrade(tc.renamed)
			f.plant(f.b, epicShard(f.epic), `"title": "big"`, `"title": "bigger"`)
			f.plant(f.b, closedShard(f.task), `"title": "one"`, `"title": "one, renamed"`)
			f.on(f.b)
			mustRun(t, "sync")
			f.wantEpic(tc.lane, false)
			if got := f.tasks(f.a)[f.task].Title; got != "one, renamed" {
				t.Errorf("the task's title upstream = %q, want the clone's write", got)
			}
		})
		t.Run(tc.name+", an epic closed", func(t *testing.T) {
			f := newFlagDay(t, true, false)
			f.upgrade(tc.renamed)
			f.plant(f.b, epicShard(f.epic), `"closed": null`, closedAt, `"active": true`, `"active": false`)
			f.asksForUpgrade("sync")
			fe := f.stop()
			way := "furrow epic move " + f.epic + " " + tc.lane
			if tc.renamed { // the lane's name comes with the pull
				way = f.take(epicShard(f.epic))
			}
			f.follow(fe.Msg, f.show(epicShard(f.epic)), way, "furrow sync")
			f.wantEpic(tc.lane, false)
		})
	}
}

// A clone upgraded before it pulled the lanes the operator had named: each
// active epic is in `active` there and in the renamed lane upstream, which no
// command could write here.
func TestSyncGoesOnInACloneUpgradedBeforeItHadTheRenamedLanes(t *testing.T) {
	f := newFlagDay(t, true, false)
	f.upgrade(true)
	f.on(f.b)
	mustRun(t, "upgrade", "--yes")
	fe := f.stop()
	f.follow(fe.Msg, f.show(epicShard(f.epic)), f.take(epicShard(f.epic)), "furrow sync")
	f.wantEpic("doing", false)
}

// A task a v11 furrow added arrived after the upgrade. Its shard lacks `meta`
// alone, which reads as it should, so `furrow lint` has nothing to say of it:
// the preview counted it and sent the reader there for its name (t-zdqh).
func TestUpgradeNamesTheShardsLeftInTheOlderShape(t *testing.T) {
	f := newFlagDay(t, false, false)
	f.upgrade(false)
	f.on(f.a)
	f.plant(f.a, closedShard(f.task), ",\n  \"meta\": {}", "")

	out := mustRun(t, "upgrade")
	if !strings.Contains(out, "(1 task shard(s) re-serialized)\n  shards: "+f.task+"\n") || strings.Contains(out, "furrow lint") {
		t.Errorf("the preview does not name %s itself:\n%s", f.task, out)
	}
	mustRun(t, "upgrade", "--yes")
	if out := mustRun(t, "upgrade"); strings.Contains(out, f.task) {
		t.Errorf("the shard is still listed after --yes:\n%s", out)
	}
}
