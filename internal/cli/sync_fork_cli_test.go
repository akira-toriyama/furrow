package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// sameInstant points the CLI at one clone WITHOUT moving the clock: what is
// closed next carries the very stamp the other clone's close did.
func (c *closeBoards) sameInstant(dir string) {
	c.t.Helper()
	testClock = instantClock{c.now}
	c.t.Setenv(app.EnvDir, filepath.Join(dir, app.DirName))
}

// stop syncs b, which must refuse with sync-conflict (exit 3) and say so on
// the progress line too, and returns the error.
func (c *closeBoards) stop() *core.Error {
	c.t.Helper()
	c.on(c.b)
	fe, stdout, stderr := execCLI(c.t, "", "sync")
	if fe == nil || fe.Kind != core.KindSyncConflict || fe.Code != core.CodeInternal {
		c.t.Fatalf("sync = %+v, want sync-conflict (exit 3)\n%s%s", fe, stdout, stderr)
	}
	if !strings.Contains(stdout, "pulled=false pushed=false conflict=true") || !strings.HasSuffix(stdout, " failed=sync-conflict\n") {
		c.t.Errorf("the progress line of a stopped sync reads:\n%s", stdout)
	}
	return fe
}

// rebases counts the entries rebases have left in b's reflog. A pull that
// reaches the rebase adds some even when it is aborted; a stop before it adds
// none.
func (c *closeBoards) rebases() int {
	c.t.Helper()
	return strings.Count(gittest.RunGit(c.t, c.git, c.b, "reflog"), "rebase (")
}

// checkoutState is everything of b a sync could have written: HEAD and its
// reflog, the index, the working tree against both, the stash.
func (c *closeBoards) checkoutState() string {
	c.t.Helper()
	var b strings.Builder
	for _, args := range [][]string{
		{"rev-parse", "HEAD"}, {"reflog"}, {"write-tree"}, {"status", "--porcelain"}, {"diff"}, {"stash", "list"},
	} {
		b.WriteString(strings.Join(args, " ") + ":\n" + gittest.RunGit(c.t, c.git, c.b, args...))
	}
	return b.String()
}

// Two clones close the same repeating task in the SAME second and sync in
// turn. The closed task's shard is then identical on both sides and the two
// occurrences are separate shards, so the rebase had nothing to stop on: both
// syncs said conflict=false and the board kept two open carriers of one
// series (t-rkww). The check between the fetch and the rebase stops the second
// sync — exit 3, sync-conflict, both occurrences named — having written
// nothing, and the steps it prints settle it: no checkout (the shards agree),
// the removal, the sync.
func TestSyncSameSecondDoubleCloseStopsBeforeTheRebase(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.sameInstant(c.b)
	mine := mintedBy(t, "done", id)[0]

	fe := c.stop()
	details, _ := fe.Details.(map[string]any)
	if paths, _ := details["paths"].([]string); !slices.Equal(paths, []string{closedShard(id)}) {
		t.Errorf("details.paths = %v, want the forked task's shard, repo-relative", details["paths"])
	}
	if _, disputed := details["fields"]; disputed {
		t.Errorf("details.fields = %v; two closes in one second dispute no field", details["fields"])
	}
	got := occurrences(t, fe)
	if len(got) != 1 || !slices.Equal(got[id]["local"], []string{mine}) || !slices.Equal(got[id]["upstream"], []string{theirs}) {
		t.Errorf("details.occurrences = %v, want {%s: {local: [%s], upstream: [%s]}}", got, id, mine, theirs)
	}
	for _, want := range []string{
		"each minted an occurrence from the same task (" + id + ": " + mine + " here, " + theirs + " upstream)",
		"so sync stopped before it; no rebase is in progress and nothing is stashed, and your local sync commit is intact. " +
			"The steps settle the fork: a field the two sides set differently on another task is found only by the " +
			"rebase, and stops the next sync with its own message. Settle " + id + " on upstream's side. In this order: (1) ",
		"redo the work on " + theirs + ", the open task that carries " + id + "'s series upstream",
	} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message lacks %q:\n%s", want, fe.Msg)
		}
	}
	for _, not := range []string{"checkout @{u}", "closed stamp", "one unit"} {
		if strings.Contains(fe.Msg, not) {
			t.Errorf("message says %q though the two shards agree:\n%s", not, fe.Msg)
		}
	}

	// A hand-edited body is what a rebase would autostash: with it dirty, a
	// second stop must leave every part of the checkout as it found it.
	body := filepath.Join(c.b, app.DirName, filepath.FromSlash(core.BodyPath(mine)))
	prose, err := os.ReadFile(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(body, append(prose, "\nhalf-written by hand\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	before := c.checkoutState()
	if again := c.stop(); again.Msg != fe.Msg {
		t.Errorf("the second stop reads differently:\n%s\nfirst:\n%s", again.Msg, fe.Msg)
	}
	if after := c.checkoutState(); after != before {
		t.Errorf("the stop wrote to the checkout:\n--- before\n%s\n--- after\n%s", before, after)
	}
	if err := os.WriteFile(body, prose, 0o600); err != nil {
		t.Fatal(err)
	}

	c.follow(fe.Msg, "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{theirs}, mine)
}

// The remedy's first step alone, then a sync: upstream's shard is in place,
// so the rebase no longer conflicts on `closed`, and it used to publish both
// occurrences as open carriers — "nothing stops it", the message itself said
// (#568). The check stops it, with the steps that are left: the checkout is
// done, so it is not printed again.
func TestSyncAfterTheCheckoutAloneStopsAgain(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mine := mintedBy(t, "done", id)[0]

	steps := printedCommands(c.conflict(id).Msg)
	if len(steps) == 0 || steps[0] != c.checkout(id) {
		t.Fatalf("the first printed step is not the checkout: %q", steps)
	}
	gittest.RunGit(t, c.git, t.TempDir(), shellWords(steps[0])[1:]...)

	fe := c.stop()
	if tree := gittest.RunGit(t, c.git, c.b, "ls-tree", "-r", "--name-only", "@{u}"); strings.Contains(tree, mine) {
		t.Fatalf("the half-run published %s beside upstream's %s", mine, theirs)
	}
	if strings.Contains(fe.Msg, "checkout @{u}") {
		t.Errorf("the checkout is done, and the message prints it again:\n%s", fe.Msg)
	}
	if got := occurrences(t, fe); !slices.Equal(got[id]["local"], []string{mine}) || !slices.Equal(got[id]["upstream"], []string{theirs}) {
		t.Errorf("details.occurrences = %v, want both sides' occurrences still named", got)
	}
	c.follow(fe.Msg, "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{theirs}, mine)
}

// Both sides retitle the task differently and then close it in the same
// second. The closes agree, so the shard is not taken from upstream — and the
// stop named no field, so its steps (the removal, the sync) ran into a second
// stop on the title (review of #570). The fork stop now reports every field
// the two tips dispute on the forked task and says the field-wise sentence
// first, as the rebase's mixed stop does; followed, it settles in one pass.
func TestSyncForkStopNamesEveryFieldTheForkedTaskDisputes(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	mustRun(t, "set", id, "--title", "plants upstream")
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.sameInstant(c.b)
	mustRun(t, "set", id, "--title", "plants mine")
	mine := mintedBy(t, "done", id)[0]

	fe := c.stop()
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if len(fields) != 1 || !slices.Equal(fields[closedShard(id)], []string{"title"}) {
		t.Errorf("details.fields = %v, want the title the two sides dispute on %s", details["fields"], id)
	}
	set := "furrow set " + id + " --title 'plants upstream'"
	if want := "Decide " + closedShard(id) + ": title first (upstream's shard: " + c.showUpstream(id) + "). To take " +
		"upstream's value, set it with a furrow command on this checkout: `" + set + "`. To keep yours, take upstream's " +
		"now and set yours again after the sync. Settle " + id + " on upstream's side. In this order: (1) "; !strings.Contains(fe.Msg, want) {
		t.Errorf("message lacks %q:\n%s", want, fe.Msg)
	}
	if strings.Contains(fe.Msg, "checkout @{u}") {
		t.Errorf("the closes agree, and the message takes upstream's shard:\n%s", fe.Msg)
	}

	c.follow(fe.Msg, strings.Trim(c.showUpstream(id), "`"), set, "furrow rm "+mine+" --yes", "furrow sync")
	c.wantSettled([]string{theirs}, mine)
	if got := c.tasks(c.b)[id].Title; got != "plants upstream" {
		t.Errorf("the title = %q, want the value both sides now agree on", got)
	}
}

// Upstream's occurrence shard does not decode. The fork is still known — the
// bodies say who minted what — so the sync stops rather than pull the fork
// in; but who carries the rule upstream is not, so the remedy names no id.
// It has to name the shard that is in the way: "could not name those tasks"
// alone left the operator nothing to look at.
func TestSyncForkStopNamesAnUpstreamShardThatDoesNotDecode(t *testing.T) {
	c := newCloseBoards(t)
	id := c.seed("weekly")
	c.on(c.a)
	theirs := mintedBy(t, "done", id)[0]
	if err := os.WriteFile(filepath.Join(c.a, app.DirName, filepath.FromSlash(core.TaskPath(theirs))), []byte("{ not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, c.git, c.a, "add", "-A")
	gittest.RunGit(t, c.git, c.a, "commit", "-q", "-m", "a close whose occurrence shard is broken")
	gittest.RunGit(t, c.git, c.a, "push", "-q")
	c.on(c.b)
	mine := mintedBy(t, "done", id)[0]

	fe := c.stop()
	if want := "upstream's " + closedShard(theirs) + " does not decode as a task"; !strings.HasSuffix(fe.Msg, want) {
		t.Errorf("message does not end by naming the shard (%q):\n%s", want, fe.Msg)
	}
	if strings.Contains(fe.Msg, "furrow rm "+mine) || occurrences(t, fe) != nil {
		t.Errorf("the remedy names ids, or details carry occurrences, though upstream's side was not read:\n%s\n%s", fe.Msg, mustJSON(fe.Details))
	}
	if tree := gittest.RunGit(t, c.git, c.b, "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(tree, theirs) {
		t.Errorf("the stopped sync pulled upstream's broken %s in", theirs)
	}
}

// A forked double close beside a title both sides set on ANOTHER task. The
// check stops before the rebase, so it knows nothing of the title: its message
// names the series alone, and the title is the rebase's stop once the fork is
// gone — two stops, each with its own remedy, where one message carried both.
func TestSyncForkStopLeavesOtherDisputesToTheRebase(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	other := addTask(t, "other")
	id := c.seed("weekly")
	c.on(c.a)
	mustRun(t, "set", other, "--title", "other upstream")
	theirs := mintedBy(t, "done", id)[0]
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", other, "--title", "other mine")
	mine := mintedBy(t, "done", id)[0]

	fe := c.conflict(id)
	if strings.Contains(fe.Msg, other) {
		t.Errorf("the fork stop names %s, which only a rebase could have found disputed:\n%s", other, fe.Msg)
	}
	steps := printedCommands(fe.Msg)
	if want := []string{c.checkout(id), "furrow rm " + mine + " --yes", "furrow sync"}; !slices.Equal(steps, want) {
		t.Fatalf("printed steps = %q, want %q", steps, want)
	}
	gittest.RunGit(t, c.git, t.TempDir(), shellWords(steps[0])[1:]...)
	c.on(c.b)
	mustRun(t, shellWords(steps[1])[1:]...)

	fe = c.stop()
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if len(fields) != 1 || !slices.Equal(fields[closedShard(other)], []string{"title"}) || !strings.Contains(fe.Msg, "Decide those fields") {
		t.Fatalf("with the fork gone the sync must stop on the title alone: fields %v\n%s", fields, fe.Msg)
	}
	c.on(c.b)
	mustRun(t, "set", other, "--title", "other upstream")
	mustRun(t, "sync")
	c.wantSettled([]string{theirs}, mine)
}

// bite-exempt: pins unchanged behavior — what the fork check must let through.
// A mint on one side only is the series advancing; the same occurrence on both
// sides (a's close cherry-picked onto b's own commit) is one occurrence, not
// two.
func TestSyncForkCheckLetsOneOccurrenceThrough(t *testing.T) {
	t.Run("only this checkout minted", func(t *testing.T) {
		c := newCloseBoards(t)
		id := c.seed("weekly")
		c.on(c.a)
		addTask(t, "elsewhere")
		mustRun(t, "sync")
		c.on(c.b)
		mine := mintedBy(t, "done", id)[0]
		c.on(c.b)
		mustRun(t, "sync")
		c.wantSettled([]string{mine})
	})

	t.Run("only upstream minted", func(t *testing.T) {
		c := newCloseBoards(t)
		id := c.seed("weekly")
		c.on(c.a)
		theirs := mintedBy(t, "done", id)[0]
		mustRun(t, "sync")
		c.on(c.b)
		addTask(t, "elsewhere")
		c.on(c.b)
		mustRun(t, "sync")
		c.wantSettled([]string{theirs})
	})

	t.Run("the same occurrence on both sides", func(t *testing.T) {
		c := newCloseBoards(t)
		id := c.seed("weekly")
		c.on(c.a)
		same := mintedBy(t, "done", id)[0]
		mustRun(t, "sync")
		c.on(c.b)
		addTask(t, "elsewhere")
		gittest.RunGit(t, c.git, c.b, "add", "-A")
		gittest.RunGit(t, c.git, c.b, "commit", "-q", "-m", "own")
		gittest.RunGit(t, c.git, c.b, "fetch", "-q")
		gittest.RunGit(t, c.git, c.b, "cherry-pick", "@{u}")
		if tree := gittest.RunGit(t, c.git, c.b, "ls-tree", "-r", "--name-only", "HEAD"); !strings.Contains(tree, same) {
			t.Fatalf("the cherry-pick did not bring %s onto b's own history", same)
		}
		c.on(c.b)
		mustRun(t, "sync")
		c.wantSettled([]string{same})
	})
}

// The stop on a field two sides set differently prints both values. A planner
// session moved a task to backlog while a worker session moved it to
// in-progress; the message named `lane` alone, the planner took upstream's
// value as told, and the worker had closed the task meanwhile — the second
// stop read word for word like the first, as if the step had failed. With the
// values in the line, the second stop shows upstream moved.
func TestSyncConflictPrintsBothSidesValues(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	id := addTask(t, "write the changelog", "--lane", "ready")
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "sync")

	c.on(c.a)
	mustRun(t, "move", id, "in-progress")
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", id, "--lane", "backlog")
	fe := c.stop()
	if want := closedShard(id) + `: lane (upstream "in-progress", yours "backlog")`; !strings.Contains(fe.Msg, want) {
		t.Fatalf("the stop does not print the two lanes (%s):\n%s", want, fe.Msg)
	}

	// Upstream moves on before this checkout has taken its value.
	c.on(c.a)
	mustRun(t, "done", id)
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "set", id, "--lane", "in-progress")
	fe = c.stop()
	if want := `lane (upstream "done", yours "in-progress")`; !strings.Contains(fe.Msg, want) {
		t.Fatalf("the second stop does not show that upstream moved (%s):\n%s", want, fe.Msg)
	}
	c.on(c.b)
	mustRun(t, "set", id, "--lane", "done")
	mustRun(t, "sync")
}
