package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// closeBoards is one shared board in two clones, driven through the real CLI:
// a is "upstream" (it syncs first), b is the checkout whose sync stops.
type closeBoards struct {
	t    *testing.T
	git  string
	a, b string
	now  time.Time
}

func newCloseBoards(t *testing.T) *closeBoards {
	t.Helper()
	a := initGitBoard(t)
	git := gittest.GitOrSkip(t)
	origin := strings.TrimSpace(gittest.RunGit(t, git, a, "remote", "get-url", "origin"))
	// A space in b's path: the git command the conflict prints has to survive
	// it as one runnable line.
	b := filepath.Join(t.TempDir(), "clone b")
	gittest.RunGit(t, git, filepath.Dir(b), "clone", "-q", origin, b)
	gittest.RunGit(t, git, b, "config", "user.name", "t")
	gittest.RunGit(t, git, b, "config", "user.email", "t@e")
	t.Cleanup(func() { testClock = nil })
	return &closeBoards{t: t, git: git, a: a, b: b, now: time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)}
}

// on points the CLI at one clone and moves the clock a minute on: two closes
// in one second carry the same `closed` and do not conflict at all.
func (c *closeBoards) on(dir string) {
	c.t.Helper()
	c.now = c.now.Add(time.Minute)
	testClock = instantClock{c.now}
	c.t.Setenv(app.EnvDir, filepath.Join(dir, app.DirName))
}

// seed files one repeating task on a and brings b level with it.
func (c *closeBoards) seed(rule string) string {
	c.t.Helper()
	c.on(c.a)
	id := addTask(c.t, "water the plants", "--due", "2026-11-03", "--repeat", rule)
	mustRun(c.t, "sync")
	c.on(c.b)
	mustRun(c.t, "sync")
	return id
}

func closedShard(id string) string { return ".furrow/tasks/" + id + ".json" }

// conflict syncs b, which must stop on id's `closed`, and returns the error.
func (c *closeBoards) conflict(id string) *core.Error {
	c.t.Helper()
	fe := c.stop()
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if !slices.Contains(fields[closedShard(id)], "closed") {
		c.t.Fatalf("details.fields = %v, want closed disputed on %s", fields, id)
	}
	return fe
}

var printedCommand = regexp.MustCompile("`((?:git|furrow) [^`<]*)`")

// printedCommands are the commands a message prints to be run as they stand:
// every backticked span opening `git ` or `furrow `. A span with a
// <placeholder> is a template, not a command.
func printedCommands(msg string) []string {
	var out []string
	for _, m := range printedCommand.FindAllStringSubmatch(msg, -1) {
		out = append(out, m[1])
	}
	return out
}

// follow runs the commands msg prints, exactly as printed and in order, on b:
// each split into words as a shell would (shellWords), git run from an
// unrelated directory (the line carries its own -C), furrow through the CLI. The last one must be the sync, and it must succeed.
func (c *closeBoards) follow(msg string, want ...string) {
	c.t.Helper()
	steps := printedCommands(msg)
	if !slices.Equal(steps, want) {
		c.t.Fatalf("the message prints the commands\n  %q\nwant\n  %q\nin:\n%s", steps, want, msg)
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
	if steps[len(steps)-1] != "furrow sync" {
		c.t.Fatalf("the printed steps do not end in the sync: %q", steps)
	}
}

// checkout is the first printed step: upstream's shard of each id, by the
// toplevel as git itself names it, quoted for the space in b's path.
func (c *closeBoards) checkout(ids ...string) string {
	c.t.Helper()
	top := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "rev-parse", "--show-toplevel"))
	cmd := "git -C '" + top + "' checkout @{u} --"
	for _, id := range ids {
		cmd += " " + closedShard(id)
	}
	return cmd
}

// showUpstream is the command the field-wise sentence prints for id's shard:
// the real toplevel and path, where it printed `<board>` and `<path>`.
func (c *closeBoards) showUpstream(id string) string {
	c.t.Helper()
	top := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "rev-parse", "--show-toplevel"))
	return "`git -C " + core.ShellQuote(top) + " show @{u}:" + closedShard(id) + "`"
}

// bothSides renders id's disputed fields as the stop prints them: each with
// the value upstream's shard carries and the value b's carries, read off the
// two shards.
func (c *closeBoards) bothSides(id string, fields []string) string {
	c.t.Helper()
	read := func(data string) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			c.t.Fatalf("shard of %s: %v", id, err)
		}
		return m
	}
	show := func(m map[string]json.RawMessage, f string) string {
		v, ok := m[f]
		if !ok {
			return "unset"
		}
		var buf bytes.Buffer
		if err := json.Compact(&buf, v); err != nil {
			c.t.Fatal(err)
		}
		return buf.String()
	}
	upstream := read(gittest.RunGit(c.t, c.git, c.b, "show", "@{u}:"+closedShard(id)))
	local := read(gittest.RunGit(c.t, c.git, c.b, "show", "HEAD:"+closedShard(id)))
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = f + " (upstream " + show(upstream, f) + ", yours " + show(local, f) + ")"
	}
	return strings.Join(parts, ", ")
}

// tasks reads a clone's hot tasks straight off disk, by id.
func (c *closeBoards) tasks(dir string) map[string]*core.Task {
	c.t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, app.DirName, "tasks", "*.json"))
	if err != nil {
		c.t.Fatal(err)
	}
	out := map[string]*core.Task{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			c.t.Fatal(err)
		}
		task, err := core.UnmarshalTask(data)
		if err != nil {
			c.t.Fatal(err)
		}
		out[task.ID] = task
	}
	return out
}

// wantSettled is the state the printed steps must leave: b level with origin,
// carriers the only open tasks still holding a repeat rule — on b and, once it
// pulls, on a — and nothing of b's own lineage left, shard or body, hot or
// archived.
func (c *closeBoards) wantSettled(carriers []string, gone ...string) {
	c.t.Helper()
	if s := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "status", "--porcelain")); s != "" {
		c.t.Errorf("b is dirty after the steps:\n%s", s)
	}
	if s := strings.TrimSpace(gittest.RunGit(c.t, c.git, c.b, "log", "--oneline", "@{u}..HEAD")); s != "" {
		c.t.Errorf("b holds unpushed commits after the steps:\n%s", s)
	}
	c.on(c.a)
	mustRun(c.t, "sync")
	for name, dir := range map[string]string{"a": c.a, "b": c.b} {
		live := []string{}
		for id, task := range c.tasks(dir) {
			if task.Repeat != "" && task.Closed == nil {
				live = append(live, id)
			}
		}
		sort.Strings(live)
		want := slices.Sorted(slices.Values(carriers))
		if !slices.Equal(live, want) {
			c.t.Errorf("%s: open tasks carrying a series = %v, want %v", name, live, want)
		}
		for _, id := range gone {
			for _, rel := range []string{core.TaskPath(id), core.BodyPath(id), "archive/" + core.TaskPath(id), "archive/" + core.BodyPath(id)} {
				if _, err := os.Stat(filepath.Join(dir, app.DirName, rel)); err == nil {
					c.t.Errorf("%s: %s of the removed lineage is still there", name, rel)
				}
			}
		}
	}
}

// occurrences is details.occurrences as the --json envelope carries it.
func occurrences(t *testing.T, fe *core.Error) map[string]map[string][]string {
	t.Helper()
	var details struct {
		Occurrences map[string]map[string][]string `json:"occurrences"`
	}
	if err := json.Unmarshal(mustJSON(fe.Details), &details); err != nil {
		t.Fatalf("details: %v\n%s", err, mustJSON(fe.Details))
	}
	return details.Occurrences
}

// Two clones close the same repeating task and sync in turn. The stop is meant
// (each close minted its own occurrence), but the remedy it printed — "set it
// with a furrow command" — named a command that does not exist: nothing sets
// `closed` (t-w8vh). The message now prints the steps that do settle it, with
// the real path and ids, and this runs them AS PRINTED: the sync goes through,
// upstream's occurrence is the one live series, the local one — noted on,
// which the message warns is lost — is gone.
//
// Since t-rkww the stop comes from the fork check, BEFORE the rebase: no
// rebase is started to be aborted, and the one-unit sentence says what a
// half-run now does (it stops again) instead of "nothing stops it".
func TestSyncClosedConflictPrintsTheStepsThatSettleIt(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mine := mintedBy(t, "done", id)[0]
	mustRun(t, "note", mine, "half done on this machine")

	rebases := c.rebases()
	fe := c.conflict(id)
	if got := c.rebases(); got != rebases {
		t.Errorf("the stop left %d rebase entries in b's reflog; the check runs before any rebase", got-rebases)
	}
	for _, want := range []string{
		"each minted an occurrence from the same task (" + id + ": " + mine + " here, " + theirs + " upstream)",
		closedShard(id) + ": closed",
		"no rebase is in progress and nothing is stashed",
		"No furrow command sets the closed stamp",
		"The steps are one unit, and sync holds to it: run after the checkout alone it stops again before rebasing, " +
			"on the occurrences both sides still hold, and publishes nothing. In this order: (1) ",
		"along with anything edited or noted on them and any change this checkout made to the repeat rule before " +
			"closing (the carrier upstream keeps its own rule: set it there if the change was meant) — work sync cannot see",
		"redo the work on " + theirs + ", the open task that carries " + id + "'s series upstream",
	} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
	}
	if strings.Contains(fe.Msg, "set it with a furrow command") || strings.Contains(fe.Msg, "the whole shard") {
		t.Errorf("message offers a command for `closed`, or names fields to set again when the close changed none:\n%s", fe.Msg)
	}
	got := occurrences(t, fe)
	if len(got) != 1 || !slices.Equal(got[id]["local"], []string{mine}) || !slices.Equal(got[id]["upstream"], []string{theirs}) {
		t.Errorf("details.occurrences = %v, want {%s: {local: [%s], upstream: [%s]}}", got, id, mine, theirs)
	}

	c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{theirs}, mine)
}

// Each side closed the task AND the occurrence that close minted. The local
// lineage is then child and grandchild: `rm` of the child alone is refused (the
// grandchild's body links it), so the printed command names the whole chain,
// and the carrier named is the END of upstream's chain, not its first link.
func TestSyncClosedConflictRemovesTheWholeLocalLineage(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs1 := mintedBy(t, "done", id)[0]
	c.on(c.a)
	theirs2 := mintedBy(t, "done", theirs1)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mine1 := mintedBy(t, "done", id)[0]
	c.on(c.b)
	mine2 := mintedBy(t, "done", mine1)[0]

	fe := c.conflict(id)
	if want := "redo the work on " + theirs2 + ", the open task"; !strings.Contains(fe.Msg, want) {
		t.Errorf("message lacks %q:\n%s", want, fe.Msg)
	}
	got := occurrences(t, fe)
	if !slices.Equal(got[id]["local"], []string{mine1, mine2}) || !slices.Equal(got[id]["upstream"], []string{theirs1, theirs2}) {
		t.Errorf("details.occurrences = %v, want each side's chain in order", got)
	}

	c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine1+" "+mine2+" --yes", "furrow sync")
	c.wantSettled([]string{theirs2}, mine1, mine2)
}

// The rebase stop's message on a double close that forks nothing (both closes
// ran a bounded series out). The same stop also disputes a title on another
// task and on the closed one. The field-wise instruction still stands for the other
// task and is said first; the closed task's own title rides with upstream's
// shard, and the message says so instead of asking for both.
func TestSyncClosedConflictBesideOtherDisputedFields(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	other := addTask(t, "other")
	first := c.seed("weekly for 2 times")
	c.on(c.a)
	id := mintedBy(t, "done", first)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "sync")
	c.on(c.a)
	mustRun(t, "set", other, "--title", "other upstream")
	mustRun(t, "set", id, "--title", "plants upstream")
	mustRun(t, "done", id)
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", other, "--title", "other mine")
	mustRun(t, "set", id, "--title", "plants mine")
	mustRun(t, "done", id)

	fe := c.conflict(id)
	for _, want := range []string{
		"Decide " + closedShard(other) + ": title first (upstream's shard: " + c.showUpstream(other) + "). To take upstream's value, set it with a furrow command",
		"the whole shard, so title of " + id + ", changed on this checkout, go back to upstream's values and have to be set again after the sync",
	} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
	}
	if got := occurrences(t, fe); len(got) != 1 || got[id] == nil {
		t.Errorf("details.occurrences = %v, want only the closed task's", got)
	}

	c.follow(fe.Msg, strings.Trim(c.showUpstream(other), "`"), "furrow set "+other+" --title 'other upstream'", c.checkout(id), "furrow sync")
	c.wantSettled(nil)
	tasks := c.tasks(c.b)
	if got := tasks[other].Title; got != "other upstream" {
		t.Errorf("other's title = %q, want the value both sides now agree on", got)
	}
	if got := tasks[id].Title; got != "plants upstream" {
		t.Errorf("the closed task's title = %q, want upstream's, taken with its shard", got)
	}
}

// Both closes ran a bounded series out, so neither minted anything. It is
// still a conflict (the base repeats), and the way out is the same minus the
// removal: no `furrow rm` with nothing to remove, no carrier invented.
func TestSyncClosedConflictWithNothingMintedPrintsNoRemoval(t *testing.T) {
	c := newCloseBoards(t)
	first := c.seed("weekly for 2 times")
	c.on(c.a)
	id := mintedBy(t, "done", first)[0] // the series' last occurrence, on both clones
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "sync")
	c.on(c.a)
	mustRun(t, "done", id)
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "done", id)

	fe := c.conflict(id)
	if want := "upstream links no occurrence to " + id + " that still repeats"; !strings.Contains(fe.Msg, want) {
		t.Errorf("message lacks %q:\n%s", want, fe.Msg)
	}
	if strings.Contains(fe.Msg, "furrow rm") || strings.Contains(fe.Msg, "one unit") {
		t.Errorf("message prints a removal, or warns of two carriers, with nothing minted:\n%s", fe.Msg)
	}
	if js := string(mustJSON(fe.Details)); !strings.Contains(js, `"local": []`) || !strings.Contains(js, `"upstream": []`) {
		t.Errorf("details.occurrences must say [] for a side that minted nothing:\n%s", js)
	}

	c.follow(fe.Msg, c.checkout(id), "furrow sync")
	c.wantSettled(nil)
}

// The checkout in step 1 replaces the WHOLE shard, so what this checkout
// changed on the task before closing it — a retitle, a value — goes back to
// upstream's. Review of #568 measured it: the title reverted while the body's
// heading kept the new one, and nothing said so. The message names the fields
// — those that really go back: a field both sides set to the same value stays
// as it is, and naming it sent the operator to set a value already there.
func TestSyncClosedConflictNamesTheFieldsTheCheckoutTakesBack(t *testing.T) {
	for _, row := range []struct {
		name          string
		upstreamValue bool // upstream set the same value this checkout sets
		named         string
	}{
		{"only this checkout set the value", false, "title, value"},
		{"both sides set the same value", true, "title"},
	} {
		t.Run(row.name, func(t *testing.T) {
			c := newCloseBoards(t)
			id := c.seed("weekly")
			c.on(c.a)
			if row.upstreamValue {
				mustRun(t, "set", id, "--value", "5")
			}
			theirs := mintedBy(t, "done", id)[0]
			mustRun(t, "sync")
			c.on(c.b)
			mustRun(t, "set", id, "--title", "water the ferns")
			mustRun(t, "set", id, "--value", "5")
			mine := mintedBy(t, "done", id)[0]

			fe := c.conflict(id)
			want := "the whole shard, so " + row.named + " of " + id + ", changed on this checkout, go back to " +
				"upstream's values and have to be set again after the sync"
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("message lacks %q:\n%s", want, fe.Msg)
			}
			c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine+" --yes", "furrow sync")
			c.wantSettled([]string{theirs}, mine)
			got := c.tasks(c.b)[id]
			if got.Title != "water the plants" {
				t.Errorf("after the steps the title is %q; the message said it goes back to upstream's", got.Title)
			}
			if kept := got.Value != nil && *got.Value == 5; kept != row.upstreamValue {
				t.Errorf("after the steps the value is %v; it stays only where upstream holds it too", got.Value)
			}
		})
	}
}

// This checkout closed its own occurrence too and ARCHIVED it. `furrow rm`
// refuses an archived id, so the steps restore it first — and running them
// proves the restore sound for an occurrence no sync ever published.
func TestSyncClosedConflictRestoresAnArchivedOccurrenceBeforeRemovingIt(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mine1 := mintedBy(t, "done", id)[0]
	c.on(c.b)
	mine2 := mintedBy(t, "done", mine1)[0]
	mustRun(t, "archive", mine1, "--yes")

	fe := c.conflict(id)
	if got := occurrences(t, fe); !slices.Equal(got[id]["local"], []string{mine1, mine2}) {
		t.Errorf("details.occurrences = %v, want the archived occurrence listed with the hot one", got)
	}
	c.follow(fe.Msg, c.checkout(id), "furrow unarchive "+mine1, "furrow rm "+mine1+" "+mine2+" --yes", "furrow sync")
	c.wantSettled([]string{theirs}, mine1, mine2)
}

// `closed` is also refused when only ONE side holds a stamp: a close against a
// newly bound rule, a close against a reopen. No furrow command writes
// upstream's stamp (one typed now carries another second), so "set it with a
// furrow command" never ended these stops. Upstream's shard does, and it takes
// this checkout's rule, or its reopen, with it: the message names what has to
// be set again, and carries no details.occurrences.
func TestSyncClosedOnUpstreamAloneTakesItsShard(t *testing.T) {
	want := func(t *testing.T, c *closeBoards, id, reverted string) {
		t.Helper()
		fe := c.conflict(id)
		details, _ := fe.Details.(map[string]any)
		fields, _ := details["fields"].(map[string][]string)
		msg := "pull --rebase hit conflicts that no field-wise merge resolves (" + closedShard(id) + ": " +
			c.bothSides(id, fields[closedShard(id)]) + "); the rebase was aborted and the board restored " +
			"(your local sync commit is intact). Decide those fields (upstream's shard: " + c.showUpstream(id) +
			"). No furrow command here can write upstream's closed on " + id + ", so take upstream's whole " +
			"shard with `" + c.checkout(id) + "`: what this checkout also changed there (" + reverted + " of " + id +
			") goes back to upstream's value with it, and has to be set again after the sync. Then re-run " +
			"`furrow sync`. To keep yours, take upstream's all the same, then set yours again and sync once more. " +
			"Shards that differ in other fields merge on their own"
		if fe.Msg != msg {
			t.Errorf("message:\n got %s\nwant %s", fe.Msg, msg)
		}
		if got := occurrences(t, fe); got != nil {
			t.Errorf("details.occurrences = %v, want none outside a double close", got)
		}
		upstream := gittest.RunGit(t, c.git, c.b, "show", "@{u}:"+closedShard(id))
		c.follow(fe.Msg, strings.Trim(c.showUpstream(id), "`"), c.checkout(id), "furrow sync")
		c.wantSettled(nil)
		if got, _ := os.ReadFile(filepath.Join(c.b, closedShard(id))); string(got) != upstream {
			t.Errorf("the shard after the steps:\n%s\nwant upstream's:\n%s", got, upstream)
		}
	}

	t.Run("upstream closed it, this checkout bound a rule to it", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		id := addTask(t, "water the plants", "--due", "2026-11-03")
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "sync")
		c.on(c.a)
		mustRun(t, "done", id)
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "set", id, "--repeat", "daily")
		want(t, c, id, "repeat")
	})

	t.Run("upstream closed it again, this checkout reopened it", func(t *testing.T) {
		c := newCloseBoards(t)
		c.on(c.a)
		id := addTask(t, "water the plants")
		mustRun(t, "done", id)
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "sync")
		c.on(c.a)
		mustRun(t, "move", id, "inbox")
		c.on(c.a)
		mustRun(t, "done", id)
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "move", id, "inbox")
		want(t, c, id, "lane")
	})
}
