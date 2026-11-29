package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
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
	c.on(c.b)
	fe, stdout, stderr := execCLI(c.t, "", "sync")
	if fe == nil || fe.Kind != core.KindSyncConflict {
		c.t.Fatalf("sync = %+v, want sync-conflict\n%s%s", fe, stdout, stderr)
	}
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
// pulls, on a — and nothing of b's own lineage left, shard or body.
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
			for _, rel := range []string{core.TaskPath(id), core.BodyPath(id)} {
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
func TestSyncClosedConflictPrintsTheStepsThatSettleIt(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mine := mintedBy(t, "done", id)[0]
	mustRun(t, "note", mine, "half done on this machine")

	fe := c.conflict(id)
	for _, want := range []string{
		closedShard(id) + ": closed",
		"No furrow command sets `closed`",
		"along with anything edited or noted on them",
		"redo the work on " + theirs + ", the live task that carries " + id + "'s series upstream",
	} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
	}
	if strings.Contains(fe.Msg, "set it with a furrow command") {
		t.Errorf("message still offers a command for `closed`, and there is none:\n%s", fe.Msg)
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
	if want := "redo the work on " + theirs2 + ", the live task"; !strings.Contains(fe.Msg, want) {
		t.Errorf("message lacks %q:\n%s", want, fe.Msg)
	}
	got := occurrences(t, fe)
	if !slices.Equal(got[id]["local"], []string{mine1, mine2}) || !slices.Equal(got[id]["upstream"], []string{theirs1, theirs2}) {
		t.Errorf("details.occurrences = %v, want each side's chain in order", got)
	}

	c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine1+" "+mine2+" --yes", "furrow sync")
	c.wantSettled([]string{theirs2}, mine1, mine2)
}

// The same stop also disputes a title on another task and on the closed one.
// The field-wise instruction still stands for the other task and is said
// first; the closed task's own title rides with upstream's shard, and the
// message says so instead of asking for both.
func TestSyncClosedConflictBesideOtherDisputedFields(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	other := addTask(t, "other")
	id := c.seed("weekly")
	c.on(c.a)
	mustRun(t, "retitle", other, "other upstream")
	mustRun(t, "retitle", id, "plants upstream")
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "retitle", other, "other mine")
	mustRun(t, "retitle", id, "plants mine")
	mine := mintedBy(t, "done", id)[0]

	fe := c.conflict(id)
	for _, want := range []string{
		"Decide " + closedShard(other) + ": title first: to take the other side's value, set it with a furrow command",
		"upstream's title of " + id + " with it",
	} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
	}
	if got := occurrences(t, fe); len(got) != 1 || !slices.Equal(got[id]["local"], []string{mine}) {
		t.Errorf("details.occurrences = %v, want only the closed task's, local [%s]", got, mine)
	}

	c.on(c.b)
	mustRun(t, "retitle", other, "other upstream")
	c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{theirs}, mine)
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
	if want := "nothing upstream carries a series on from " + id; !strings.Contains(fe.Msg, want) {
		t.Errorf("message lacks %q:\n%s", want, fe.Msg)
	}
	if strings.Contains(fe.Msg, "furrow rm") {
		t.Errorf("message prints a removal with nothing to remove:\n%s", fe.Msg)
	}
	if js := string(mustJSON(fe.Details)); !strings.Contains(js, `"local": []`) || !strings.Contains(js, `"upstream": []`) {
		t.Errorf("details.occurrences must say [] for a side that minted nothing:\n%s", js)
	}

	c.follow(fe.Msg, c.checkout(id), "furrow sync")
	c.wantSettled(nil)
}

// `closed` also conflicts when only ONE side closed a repeating task and the
// other edited it. The steps are the same; what differs is where the work is
// redone, and whether there is anything to remove.
func TestSyncClosedConflictAgainstAnEdit(t *testing.T) {
	t.Run("upstream edited, this checkout closed", func(t *testing.T) {
		c := newCloseBoards(t)
		id := c.seed("weekly")
		c.on(c.a)
		mustRun(t, "retitle", id, "plants upstream")
		mustRun(t, "sync")
		c.on(c.b)
		mine := mintedBy(t, "done", id)[0]

		fe := c.conflict(id)
		if want := "redo the work on " + id + " itself: it still carries its series upstream"; !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
		c.follow(fe.Msg, c.checkout(id), "furrow rm "+mine+" --yes", "furrow sync")
		c.wantSettled([]string{id}, mine)
	})

	t.Run("upstream closed, this checkout edited", func(t *testing.T) {
		c := newCloseBoards(t)
		id := c.seed("weekly")
		c.on(c.a)
		theirs := mintedBy(t, "done", id)[0]
		mustRun(t, "sync")
		c.on(c.b)
		mustRun(t, "retitle", id, "plants mine")

		fe := c.conflict(id)
		if want := "redo the work on " + theirs + ", the live task"; !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
		c.follow(fe.Msg, c.checkout(id), "furrow sync")
		c.wantSettled([]string{theirs})
	})
}
