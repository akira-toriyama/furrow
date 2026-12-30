package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// The tests below follow a sync-conflict's message to the letter, and nothing
// else: every command it prints, in its order, has to end in a sync that goes
// through with upstream's value in place (t-zn0x).

func epicShard(id string) string { return ".furrow/epics/" + id + ".json" }

// gitOn is a git command on b's board as a message prints it: the toplevel as
// git itself names it, quoted for the space in b's path.
func (c *closeBoards) gitOn(args string) string {
	c.t.Helper()
	top := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "rev-parse", "--show-toplevel"))
	return "git -C " + core.ShellQuote(top) + " " + args
}

func (c *closeBoards) show(shard string) string { return c.gitOn("show @{u}:" + shard) }

func (c *closeBoards) take(shards ...string) string {
	return c.gitOn("checkout @{u} -- " + strings.Join(shards, " "))
}

// level syncs both clones, a first, so that each holds the other's work.
func (c *closeBoards) level() {
	c.t.Helper()
	for _, dir := range []string{c.a, c.b, c.a} {
		c.on(dir)
		mustRun(c.t, "sync")
	}
}

// wantUpstreams is upstream's shard, byte for byte, in b's working tree.
func (c *closeBoards) wantUpstreams(shard, upstream string) {
	c.t.Helper()
	got, err := os.ReadFile(filepath.Join(c.b, shard))
	if err != nil || string(got) != upstream {
		c.t.Errorf("%s after the steps (%v):\n%s\nwant upstream's:\n%s", shard, err, got, upstream)
	}
}

func wantIn(t *testing.T, msg string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
}

// Upstream's value names something only upstream has, so no furrow command
// writes it here until the pull brings that thing, and the pull is what the
// dispute stops. The message sent the reader to a furrow command all the same,
// and each one refused (epic-not-found, not-found, validation).
func TestSyncTakesTheWholeShardForWhatOnlyUpstreamHas(t *testing.T) {
	for _, tc := range []struct {
		field string
		// theirs runs on a, mine on b; both return the shard they wrote to.
		theirs, mine func(t *testing.T, task, epic string) string
		reverted     string
		again        func(task, epic string) []string
	}{
		{
			field: "epic", reverted: "value",
			theirs: func(t *testing.T, task, _ string) string {
				mustRun(t, "set", task, "-e", addEpic(t, "only upstream"))
				return closedShard(task)
			},
			mine: func(t *testing.T, task, epic string) string {
				mustRun(t, "set", task, "-e", epic, "--value", "3")
				return closedShard(task)
			},
			again: func(task, _ string) []string { return []string{"set", task, "--value", "3"} },
		},
		{
			field: "deps", reverted: "value",
			theirs: func(t *testing.T, task, _ string) string {
				mustRun(t, "set", task, "--add-dep", addTask(t, "only upstream"))
				return closedShard(task)
			},
			mine: func(t *testing.T, task, _ string) string {
				mustRun(t, "set", task, "--add-dep", addTask(t, "only here"), "--value", "3")
				return closedShard(task)
			},
			again: func(task, _ string) []string { return []string{"set", task, "--value", "3"} },
		},
		{
			field: "successor", reverted: "goal",
			theirs: func(t *testing.T, _, epic string) string {
				mustRun(t, "epic", "set", epic, "--successor", addEpic(t, "only upstream"))
				return epicShard(epic)
			},
			mine: func(t *testing.T, _, epic string) string {
				mustRun(t, "epic", "set", epic, "--successor", addEpic(t, "only here"), "--goal", "mine")
				return epicShard(epic)
			},
			again: func(_, epic string) []string { return []string{"epic", "set", epic, "--goal", "mine"} },
		},
		{
			field: "lane", reverted: "value",
			theirs: func(t *testing.T, task, _ string) string {
				mustRun(t, "config", "set", "lanes.order", "inbox,backlog,doing,ready,in-progress,waiting,done,icebox,bin")
				mustRun(t, "move", task, "doing")
				return closedShard(task)
			},
			mine: func(t *testing.T, task, _ string) string {
				mustRun(t, "move", task, "backlog")
				mustRun(t, "set", task, "--value", "3")
				return closedShard(task)
			},
			again: func(task, _ string) []string { return []string{"set", task, "--value", "3"} },
		},
	} {
		t.Run(tc.field, func(t *testing.T) {
			c := newCloseBoards(t)
			c.on(c.a)
			task, epic := addTask(t, "one"), addEpic(t, "old")
			c.level()
			shard := tc.theirs(t, task, epic)
			mustRun(t, "sync")
			c.on(c.b)
			tc.mine(t, task, epic)

			fe := c.stop()
			id := strings.TrimSuffix(filepath.Base(shard), ".json")
			wantIn(t, fe.Msg, "No furrow command here can write upstream's "+tc.field+" on "+id+", so take upstream's whole shard",
				"what this checkout also changed there ("+tc.reverted+" of "+id+") goes back to upstream's value with it")
			upstream := gittest.RunGit(t, c.git, c.b, "show", "@{u}:"+shard)
			c.follow(fe.Msg, c.show(shard), c.take(shard), "furrow sync")
			c.wantUpstreams(shard, upstream)
			c.on(c.b)
			mustRun(t, tc.again(task, epic)...)
			mustRun(t, "sync")
			c.wantSettled(nil)
		})
	}
}

// Every value this checkout can write comes as the command that writes it.
// `sync --help` promised that, and the message printed the values and no
// command at all (t-zdqh). The fields nobody disputes stay as they are here.
func TestSyncPrintsTheCommandsThatTakeUpstreamsValues(t *testing.T) {
	t.Run("the fields of a task", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		epic, id := addEpic(t, "shared"), addTask(t, "one", "--due", "2026-12-01")
		c.level()
		mustRun(t, "set", id, "--title", "as upstream has it", "--lane", "backlog", "--effort", "3", "--add-label", "up",
			"--add-ref", "http://x/?a=1,2", "--clear-due", "-e", epic)
		mustRun(t, "check", id, "--add", "one", "--add", "-two")
		mustRun(t, "check", id, "1")
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "set", id, "--title", "mine", "--lane", "ready", "--effort", "5", "--add-label", "own",
			"--add-ref", "own:1", "--due", "2026-12-24", "-e", addEpic(t, "only here"), "--value", "4")
		mustRun(t, "check", id, "--add", "uno")

		fe := c.stop()
		c.follow(fe.Msg, c.show(closedShard(id)),
			"furrow set "+id+" --clear-due --effort 3 --epic "+epic+" --add-label up --rm-label own --lane backlog "+
				"--add-ref 'http://x/?a=1,2' --rm-ref own:1 --title 'as upstream has it'",
			"furrow check "+id+" 0 --reword one", "furrow check "+id+" --add=-two", "furrow check "+id+" 1", "furrow sync")
		c.wantSettled(nil)
		got := c.tasks(c.a)[id]
		if got.Title != "as upstream has it" || got.Lane != "backlog" || got.Epic != epic || got.Due != nil || got.Effort == nil || *got.Effort != 3 ||
			!slices.Equal(got.Labels, []string{"up"}) || !slices.Equal(got.Refs, []string{"http://x/?a=1,2"}) ||
			!slices.Equal(got.Checklist, []core.ChecklistItem{{Text: "one"}, {Text: "-two", Done: true}}) {
			t.Errorf("the task after the steps = %+v, want upstream's values", got)
		}
		if got.Value == nil || *got.Value != 4 {
			t.Errorf("value = %v, want this checkout's 4, which nothing disputed", got.Value)
		}
	})

	t.Run("the fields of an epic", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		id := addEpic(t, "one")
		c.level()
		mustRun(t, "epic", "set", id, "--goal", "theirs")
		mustRun(t, "epic", "move", id, "shortlist")
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "epic", "set", id, "--goal", "mine", "--add-label", "own")
		mustRun(t, "epic", "move", id, "dropped")

		fe := c.stop()
		c.follow(fe.Msg, c.show(epicShard(id)), "furrow epic set "+id+" --goal theirs", "furrow epic move "+id+" shortlist", "furrow sync")
		c.wantSettled(nil)
		if out := mustRun(t, "--json", "epic", "show", id); !strings.Contains(out, `"goal": "theirs"`) ||
			!strings.Contains(out, `"lane": "shortlist"`) || !strings.Contains(out, `"own"`) {
			t.Errorf("the epic after the steps:\n%s\nwant upstream's goal and lane, and this checkout's label", out)
		}
	})

	// The two lists open with the same item, and both were cut before the one
	// that differs: "upstream X…, yours X…", the same X (t-zdqh).
	t.Run("a checklist longer than a line", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		id := addTask(t, "one")
		mustRun(t, "check", id, "--add", "a first item that is long enough to fill what the message shows", "--add", "second", "--add", "third")
		c.level()
		mustRun(t, "check", id, "1")
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "check", id, "2")

		fe := c.stop()
		_, values, _ := strings.Cut(fe.Msg, "checklist (upstream ")
		values, _, _ = strings.Cut(values, "); the rebase")
		theirs, mine, _ := strings.Cut(values, ", yours ")
		if theirs == mine || !strings.Contains(theirs, `"second","done":true`) || !strings.Contains(mine, `"second","done":false`) {
			t.Errorf("the message shows upstream's list as %s and this checkout's as %s, want the item that differs in both", theirs, mine)
		}
		c.follow(fe.Msg, c.show(closedShard(id)), "furrow check "+id+" 1", "furrow check "+id+" 2 --off", "furrow sync")
		c.wantSettled(nil)
	})
}

// The commands can take more than the field the stop names: one that a later
// commit of this checkout disputes, which the rebase had not come to, or one
// that goes with the disputed value. The message said that the merge keeps the
// other fields, and these were lost without a word.
func TestSyncNamesTheOtherFieldsItsCommandsUndo(t *testing.T) {
	t.Run("a field a later commit disputes", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		id := addTask(t, "one")
		c.level()
		mustRun(t, "set", id, "--title", "theirs", "--add-label", "up")
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "set", id, "--title", "mine")
		gittest.RunGit(t, c.git, c.b, "commit", "-qam", "the title")
		mustRun(t, "set", id, "--add-label", "own", "--value", "2")

		fe := c.stop()
		wantIn(t, fe.Msg, "This also undoes what this checkout changed in labels of "+id+": after the sync, set again what should stay. ")
		c.follow(fe.Msg, c.show(closedShard(id)), "furrow set "+id+" --add-label up --rm-label own --title theirs", "furrow sync")
		c.wantSettled(nil)
		if got := c.tasks(c.a)[id]; got.Value == nil || *got.Value != 2 {
			t.Errorf("value = %v, want this checkout's 2, which the message does not name", got.Value)
		}
	})

	t.Run("a pointer that goes with its date", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		id, epic := addTask(t, "one", "--due", "2026-12-01"), addEpic(t, "trip", "--anchor", "2026-12-10")
		c.level()
		mustRun(t, "set", id, "--clear-due")
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "set", id, "--due", "2026-12-08", "--follows", epic)

		fe := c.stop()
		wantIn(t, fe.Msg, "This also undoes what this checkout changed in follows of "+id+": ")
		c.follow(fe.Msg, c.show(closedShard(id)), "furrow set "+id+" --clear-due", "furrow sync")
		c.wantSettled(nil)
	})
}

// One stop with a value this checkout can write on one task and one it cannot
// on another: a command for the first, the whole shard for the second alone.
func TestSyncTakesOnlyTheShardsNoCommandWrites(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	plain, filed, epic := addTask(t, "one"), addTask(t, "two"), addEpic(t, "old")
	c.level()
	mustRun(t, "set", plain, "--title", "theirs")
	mustRun(t, "set", filed, "-e", addEpic(t, "only upstream"))
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", plain, "--title", "mine", "--value", "2")
	mustRun(t, "set", filed, "-e", epic)

	fe := c.stop()
	shows := []string{c.show(closedShard(plain)), c.show(closedShard(filed))}
	slices.Sort(shows)
	c.follow(fe.Msg, append(shows, "furrow set "+plain+" --title theirs", c.take(closedShard(filed)), "furrow sync")...)
	c.wantSettled(nil)
	if got := c.tasks(c.a)[plain]; got.Title != "theirs" || got.Value == nil || *got.Value != 2 {
		t.Errorf("the task with a command = %+v, want upstream's title and this checkout's value", got)
	}
}

// The same beside a repeating task both sides closed, which has steps of its
// own: the shard to take whole is said first, and the steps end in the sync.
func TestSyncTakesAWholeShardBesideADoubleClose(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	other, epic := addTask(t, "other"), addEpic(t, "old")
	first := c.seed("weekly for 2 times")
	c.on(c.a)
	id := mintedBy(t, "done", first)[0]
	c.level()
	mustRun(t, "set", other, "-e", addEpic(t, "only upstream"))
	mustRun(t, "done", id)
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", other, "-e", epic)
	mustRun(t, "done", id)

	fe := c.conflict(id)
	upstream := gittest.RunGit(t, c.git, c.b, "show", "@{u}:"+closedShard(other))
	c.follow(fe.Msg, c.show(closedShard(other)), c.take(closedShard(other)), c.checkout(id), "furrow sync")
	c.wantSettled(nil)
	c.wantUpstreams(closedShard(other), upstream)
}

// This checkout closed a repeating task that upstream holds open, and has to
// take upstream's whole shard. The shard brings the rule back, and the
// occurrence the close minted holds it too: with the checkout alone, the sync
// would publish two open carriers of one series.
func TestSyncTakesTheOccurrenceAwayWithTheShardThatMintedIt(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	epic := addEpic(t, "old")
	id := c.seed("weekly")
	c.on(c.a)
	mustRun(t, "set", id, "-e", addEpic(t, "only upstream"))
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", id, "-e", epic)
	mine := mintedBy(t, "done", id)[0]

	fe := c.conflict(id)
	wantIn(t, fe.Msg, "redo the work on "+id+", the open task that carries "+id+"'s series upstream")
	c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{id}, mine)
}

// This checkout closed a task, minting the next occurrence, and upstream holds
// the task open with a rule it set since the two diverged. Each disputed field
// has a command, and the stop printed those: the sync after them took
// upstream's rule for the task, the occurrence kept the one it was minted
// with, and one series went out with two open carriers and exit 0 (lint's
// repeat-fork; t-rxzd). The steps are the ones that take the occurrence away.
func TestSyncTakesTheOccurrenceAwayWhereUpstreamSetTheRuleSinceTheFork(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	id := addTask(t, "water the plants")
	c.level()
	mustRun(t, "set", id, "--due", "2027-01-07", "--repeat", "weekly")
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", id, "--due", "2027-01-05", "--repeat", "daily")
	mine := mintedBy(t, "done", id)[0]

	fe := c.conflict(id)
	wantIn(t, fe.Msg, "redo the work on "+id+", the open task that carries "+id+"'s series upstream")
	c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{id}, mine)
}

// A rule the two sides shared is another matter: the close cleared it here and
// upstream did not write it, so the merge keeps it cleared. The commands
// settle that stop, and the occurrence is the one carrier of the series.
func TestSyncKeepsTheOccurrenceWhereUpstreamLeftTheRuleAsItWas(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	mustRun(t, "set", id, "--value", "3")
	mustRun(t, "sync")
	c.on(c.b)
	mine := mintedBy(t, "done", id)[0]

	fe := c.conflict(id)
	c.follow(fe.Msg, c.show(closedShard(id)), "furrow set "+id+" --lane inbox", "furrow sync")
	c.wantSettled([]string{mine})
}

// The steps end in the sync that stopped: `furrow sync` would commit and
// publish what --pull-only had left alone.
func TestSyncPullOnlyEndsItsStepsInAPullOnlySync(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	id := addTask(t, "one")
	c.level()
	mustRun(t, "set", id, "--title", "theirs")
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", id, "--title", "mine", "--value", "2")

	fe, _ := runErr(t, "sync", "--pull-only")
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("sync --pull-only = %v, want sync-conflict", fe)
	}
	want := []string{c.show(closedShard(id)), "furrow set " + id + " --title theirs", "furrow sync --pull-only"}
	if got := printedCommands(fe.Msg); !slices.Equal(got, want) {
		t.Fatalf("the message prints %q, want %q:\n%s", got, want, fe.Msg)
	}
	mustRun(t, "set", id, "--title", "theirs")
	mustRun(t, "sync", "--pull-only")
	if ahead := gittest.RunGit(t, c.git, c.b, "log", "--oneline", "@{u}..HEAD"); ahead != "" {
		t.Errorf("the steps of a --pull-only sync left commits to push:\n%s", ahead)
	}
	if got := c.tasks(c.b)[id]; got.Title != "theirs" || got.Value == nil || *got.Value != 2 {
		t.Errorf("the task after the steps = %+v, want upstream's title and this checkout's value", got)
	}
}
