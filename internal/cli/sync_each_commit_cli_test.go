package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The tests below give b two commits or more on a shard upstream wrote too
// (under --pull-only the last of them is the one sync holds an uncommitted
// write in), or one commit written in the second upstream's write carries. A
// rebase replays commits one at a time, and git merged by line each one whose
// lines did not touch upstream's: what came out had not passed
// core.MergeShard (t-z812).

// followAll runs the commands msg prints, as c.follow does, without a list to
// hold them against: which commands take upstream's value is
// sync_take_cli_test.go's to say. The last one is the sync, spelled as last.
func (c *closeBoards) followAll(msg, last string) {
	c.t.Helper()
	steps := printedCommands(msg)
	if len(steps) == 0 || steps[len(steps)-1] != last {
		c.t.Fatalf("the printed steps %q do not end in `%s`:\n%s", steps, last, msg)
	}
	c.on(c.b)
	for _, step := range steps {
		switch words := shellWords(step); words[0] {
		case "git":
			gittest.RunGit(c.t, c.git, c.t.TempDir(), words[1:]...)
		case "furrow":
			mustRun(c.t, words[1:]...)
		}
	}
}

// stopOn syncs b with args, which must stop on field of shard alone.
func (c *closeBoards) stopOn(shard, field string, args ...string) *core.Error {
	c.t.Helper()
	fe, stdout := runErr(c.t, append([]string{"sync"}, args...)...)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		c.t.Fatalf("sync %v = %+v, want sync-conflict\n%s", args, fe, stdout)
	}
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if len(fields) != 1 || !slices.Equal(fields[shard], []string{field}) {
		c.t.Fatalf("details.fields = %v, want %s of %s alone:\n%s", fields, field, shard, fe.Msg)
	}
	return fe
}

// fieldOf is one field of a shard in dir's working tree, as compact JSON.
func fieldOf(t *testing.T, dir, shard, field string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, shard))
	if err != nil {
		t.Fatal(err)
	}
	values, err := core.ShardFieldValues(data, []string{field})
	if err != nil {
		t.Fatal(err)
	}
	return values[field]
}

// levelAndClean is c.level, and b with nothing left to commit or to push.
func (c *closeBoards) levelAndClean() {
	c.t.Helper()
	c.level()
	if s := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "status", "--porcelain")); s != "" {
		c.t.Errorf("b is dirty after the steps:\n%s", s)
	}
	if s := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "log", "--oneline", "@{u}..HEAD")); s != "" {
		c.t.Errorf("b holds unpushed commits after the steps:\n%s", s)
	}
}

// Both clones add an item to one checklist, b in two commits. The stop is
// meant: a list is one value. Its steps put upstream's list on b's tip, and
// the sync after them has to go through. It stopped for good instead. The
// rebase settled b's first commit in upstream's favour, git merged the second
// by line into a list of a's item and b's second one, which nobody had
// written, and b's last commit, the one that took upstream's list, disputed
// that: `checkout @{u}` and `sync` again changed nothing, any number of times.
func TestSyncTakesUpstreamsListAcrossTwoCommits(t *testing.T) {
	for _, s := range []struct {
		name     string
		apart    bool // b's two writes carry different stamps
		pullOnly bool // the sync is --pull-only, which holds the step that takes upstream's list in a commit of its own
	}{
		{"two commits in one instant", false, false},
		{"two commits a minute apart", true, false},
		{"under --pull-only", true, true},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := newCloseBoards(t)
			c.on(c.a)
			id := addTask(t, "one")
			mustRun(t, "check", id, "--add", "seed")
			c.level()
			c.on(c.a)
			mustRun(t, "check", id, "--add", "a0")
			mustRun(t, "sync")
			shard := closedShard(id)
			upstream := fieldOf(t, c.a, shard, "checklist")

			c.on(c.b)
			mustRun(t, "check", id, "--add", "b1")
			gittest.RunGit(t, c.git, c.b, "commit", "-qam", "by hand")
			if s.apart {
				c.on(c.b)
			}
			mustRun(t, "check", id, "--add", "b0")
			sync := []string{"sync"}
			if s.pullOnly {
				gittest.RunGit(t, c.git, c.b, "commit", "-qam", "by hand, again")
				sync = append(sync, "--pull-only")
			}
			c.on(c.b)
			fe := c.stopOn(shard, "checklist", sync[1:]...)
			c.followAll(fe.Msg, "furrow "+strings.Join(sync, " "))

			if got := fieldOf(t, c.b, shard, "checklist"); got != upstream {
				t.Errorf("checklist on b after the steps = %s, want upstream's %s", got, upstream)
			}
			c.levelAndClean()
			for name, dir := range map[string]string{"a": c.a, "b": c.b} {
				if got := fieldOf(t, dir, shard, "checklist"); got != upstream {
					t.Errorf("checklist on %s after both synced = %s, want upstream's %s", name, got, upstream)
				}
			}
		})
	}
}

// sorted is n tasks or epics made by add, by id: the order a shard lists the
// ids it waits on.
func sorted(n int, add func() string) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = add()
	}
	slices.Sort(ids)
	return ids
}

// Upstream writes one end of a list and b the other. Each list is one value,
// so a sync stops on it and prints the steps that take upstream's. It stopped
// only where git did. With b's write in its second commit, or in the second
// upstream's write carries, the two sides' lines did not touch: git merged
// them, the sync exited 0, and both clones held a list neither had written.
func TestSyncStopsOnAListBothSidesWroteInAnyCommit(t *testing.T) {
	type writes struct{ head, tail, other []string }
	type list struct {
		name, field string
		shard       func(id string) string
		// make files a shard whose list has three members, and says how to
		// write the list's first line, its last, and another field.
		make func(t *testing.T) (id string, w writes)
	}
	set := func(id string, head, tail string) writes {
		return writes{[]string{"set", id, head}, []string{"set", id, tail}, []string{"set", id, "--value", "3"}}
	}
	lists := []list{
		{"checklist", "checklist", closedShard, func(t *testing.T) (string, writes) {
			id := addTask(t, "one")
			mustRun(t, "check", id, "--add", "one", "--add", "two", "--add", "three")
			return id, writes{[]string{"check", id, "1"}, []string{"check", id, "--add", "four"}, []string{"set", id, "--value", "3"}}
		}},
		{"labels", "labels", closedShard, func(t *testing.T) (string, writes) {
			id := addTask(t, "one", "-l", "f,m,s")
			return id, set(id, "--add-label=a", "--add-label=z")
		}},
		{"refs", "refs", closedShard, func(t *testing.T) (string, writes) {
			id := addTask(t, "one")
			mustRun(t, "set", id, "--add-ref", "r1.go:1", "--add-ref", "r2.go:1", "--add-ref", "r3.go:1")
			return id, set(id, "--rm-ref=r1.go:1", "--add-ref=r4.go:1")
		}},
		{"deps", "deps", closedShard, func(t *testing.T) (string, writes) {
			id := addTask(t, "one")
			on := sorted(5, func() string { return addTask(t, "waited on") })
			mustRun(t, "set", id, "--add-dep", strings.Join(on[1:4], ","))
			return id, set(id, "--add-dep="+on[0], "--add-dep="+on[4])
		}},
		{"an epic's labels", "labels", epicShard, func(t *testing.T) (string, writes) {
			id := addEpic(t, "an epic")
			mustRun(t, "epic", "set", id, "--add-label", "f,m,s")
			return id, writes{[]string{"epic", "set", id, "--add-label", "a"}, []string{"epic", "set", id, "--add-label", "z"}, []string{"epic", "set", id, "--goal", "a goal"}}
		}},
		{"an epic's deps", "deps", epicShard, func(t *testing.T) (string, writes) {
			id := addEpic(t, "an epic")
			on := sorted(5, func() string { return addEpic(t, "waited on") })
			mustRun(t, "epic", "set", id, "--add-dep", strings.Join(on[1:4], ","))
			return id, writes{[]string{"epic", "set", id, "--add-dep", on[0]}, []string{"epic", "set", id, "--add-dep", on[4]}, []string{"epic", "set", id, "--goal", "a goal"}}
		}},
	}
	run := func(t *testing.T, l list, oneSecond bool) {
		c := newCloseBoards(t)
		c.on(c.a)
		id, w := l.make(t)
		c.level()
		c.on(c.a)
		mustRun(t, w.head...)
		mustRun(t, "sync")
		shard := l.shard(id)
		upstream := fieldOf(t, c.a, shard, l.field)

		if oneSecond {
			c.sameInstant(c.b)
		} else {
			c.on(c.b)
			mustRun(t, w.other...)
			// A commit of the operator's own, with a file that is not the
			// board's: it is replayed as it is, under its message.
			if err := os.WriteFile(filepath.Join(c.b, "notes.txt"), []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, c.git, c.b, "add", "notes.txt")
			gittest.RunGit(t, c.git, c.b, "commit", "-qam", "by hand")
			c.on(c.b)
		}
		mustRun(t, w.tail...)
		fe := c.stopOn(shard, l.field)
		c.followAll(fe.Msg, "furrow sync")

		c.levelAndClean()
		for name, dir := range map[string]string{"a": c.a, "b": c.b} {
			if got := fieldOf(t, dir, shard, l.field); got != upstream {
				t.Errorf("%s on %s after the steps = %s, want upstream's %s", l.field, name, got, upstream)
			}
		}
		if oneSecond {
			return
		}
		if got := strings.TrimSpace(gittest.RunGit(t, c.git, c.a, "log", "--format=%s", "--", "notes.txt")); got != "by hand" {
			t.Errorf("the commits of notes.txt on a = %q, want b's one commit under its message", got)
		}
	}
	for _, l := range lists {
		t.Run(l.name+", in b's second commit", func(t *testing.T) { run(t, l, false) })
	}
	t.Run("labels, in one commit and upstream's second", func(t *testing.T) { run(t, lists[1], true) })
}

// Upstream makes a task repeating while b closes it: `closed` is a conflict
// then, whoever changed it (core's repeatCloseConflict), and the sync stops.
// It stopped only where git did. With the close in b's second commit no line
// of the two sides touched: git merged them, the sync exited 0, and both
// clones held a done task that carries a repeat rule, which nothing had minted
// an occurrence for (lint's repeat-on-closed). A close in b's only commit
// changes `updated`, the line above `closed`, which upstream changed too: git
// stopped there, in upstream's second as well.
func TestSyncStopsOnACloseThatMeetsARepeatRuleInAnyCommit(t *testing.T) {
	for _, s := range []struct {
		name     string
		instant  bool // b writes in the second upstream wrote in
		pullOnly bool // the close stays uncommitted, and the sync is --pull-only, which holds it in a commit
	}{
		{"in upstream's second", true, false},
		{"later", false, false},
		{"uncommitted, under --pull-only", false, true},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := newCloseBoards(t)
			c.on(c.a)
			// The epic's line lies between `closed` and the rule's: without
			// it the two sides' lines touch, and git itself stops.
			id := addTask(t, "water the plants", "-e", addEpic(t, "the garden"))
			c.level()
			c.on(c.a)
			mustRun(t, "set", id, "--due", "2027-01-05", "--repeat", "daily")
			mustRun(t, "sync")
			published := gittest.RunGit(t, c.git, c.a, "rev-parse", "HEAD")

			turn := c.on
			if s.instant {
				turn = c.sameInstant
			}
			turn(c.b)
			mustRun(t, "set", id, "--value", "3")
			gittest.RunGit(t, c.git, c.b, "commit", "-qam", "by hand")
			turn(c.b)
			mustRun(t, "done", id)

			sync := []string{"sync"}
			if s.pullOnly {
				sync = append(sync, "--pull-only")
			}
			fe := c.stopOn(closedShard(id), "closed", sync[1:]...)
			if got := c.tasks(c.b)[id]; got.Closed == nil || got.Repeat != "" {
				t.Errorf("b's task after the stop: closed %v, repeat %q; want b's own close and no rule, as before the sync", got.Closed, got.Repeat)
			}
			if got := gittest.RunGit(t, c.git, c.b, "rev-parse", "@{u}"); got != published {
				t.Errorf("upstream after the stop is %s, want what a published, %s", got, published)
			}

			c.followAll(fe.Msg, "furrow "+strings.Join(sync, " "))
			c.levelAndClean()
			for name, dir := range map[string]string{"a": c.a, "b": c.b} {
				got := c.tasks(dir)[id]
				if got.Closed != nil || got.Repeat == "" {
					t.Errorf("%s after the steps: closed %v, repeat %q; want the open task upstream made repeating", name, got.Closed, got.Repeat)
				}
			}
		})
	}
}
