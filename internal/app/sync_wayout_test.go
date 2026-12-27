package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The stops below are the ones t-0b42 found no furrow command got a checkout
// out of: the message said "resolve the paths by hand (pull, fix, commit)",
// and doing on this side what upstream had done changed nothing, as the rebase
// replays the local commits one at a time and kept stopping at the first. Each
// test follows the printed step to the letter and syncs again.

// syncStops runs a sync that has to stop as a sync-conflict, and checks what
// every such stop promises: the board as it was, and a message whose
// backticked spans are commands to run as they stand.
func syncStops(t *testing.T, git, clone string) *core.Error {
	t.Helper()
	p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict || !p.Conflict || p.Pushed {
		t.Fatalf("Sync = %+v, %v; want it stopped as a sync-conflict", p, err)
	}
	if out := gittest.RunGit(t, git, clone, "status", "--porcelain"); out != "" {
		t.Errorf("status after the stop = %q; want the checkout as the local commit left it", out)
	}
	for _, span := range backticked.FindAllString(fe.Msg, -1) {
		cmd := strings.Trim(span, "`")
		if !strings.HasPrefix(cmd, "git -C ") && !strings.HasPrefix(cmd, "furrow ") || strings.ContainsAny(cmd, "<>") {
			t.Errorf("%s is backticked and is no command to run as it stands:\n%s", span, fe.Msg)
		}
	}
	if strings.Contains(fe.Msg, "by hand") {
		t.Errorf("the message leaves the way out to the reader:\n%s", fe.Msg)
	}
	return fe
}

// syncGoesOn runs a sync that has to publish everything this checkout holds.
func syncGoesOn(t *testing.T, git, clone string) *App {
	t.Helper()
	a := openBoard(t, clone)
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || p.Conflict {
		t.Fatalf("Sync = %+v, %v; want it pulled and pushed", p, err)
	}
	if out := gittest.RunGit(t, git, clone, "log", "--oneline", "@{u}..HEAD"); out != "" {
		t.Errorf("unpushed commits remain:\n%s", out)
	}
	if out := gittest.RunGit(t, git, clone, "status", "--porcelain"); out != "" {
		t.Errorf("status after the sync = %q; want a clean checkout", out)
	}
	return a
}

// sharedTask adds one task on A, done when asked, and brings it to B.
func sharedTask(t *testing.T, git, cloneA, cloneB string, done bool) string {
	t.Helper()
	a := openBoard(t, cloneA)
	tk, err := a.Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if done {
		if _, err := a.Done(tk.ID); err != nil {
			t.Fatal(err)
		}
	}
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)
	return tk.ID
}

// noteOn writes a note as `furrow note` does: the body, and the record that
// has the next plain sync publish it.
func noteOn(t *testing.T, clone, id, text string) {
	t.Helper()
	a := openBoard(t, clone)
	if _, err := a.AddNote(id, text); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())
}

// attachTo attaches a file as `furrow attach` does, the body line recorded for
// the next plain sync.
func attachTo(t *testing.T, clone, id, name, data string) string {
	t.Helper()
	a := openBoard(t, clone)
	res, err := a.Attach(id, name, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())
	return res.Name
}

// toplevel is the clone as git names it, and as a message prints it.
func toplevel(t *testing.T, clone string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(clone)
	if err != nil {
		t.Fatal(err)
	}
	return top
}

func noLintErrors(t *testing.T, clone string) {
	t.Helper()
	ps, err := openBoard(t, clone).Lint()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Severity == core.SevError {
			t.Errorf("%s: lint error %s on %s: %s", filepath.Base(clone), p.Code, p.ID, p.Msg)
		}
	}
}

// Upstream removed (or archived) a task this checkout wrote to. The stop is by
// design; the same removal here then has to end it, and it did not: the commit
// that wrote to the task is replayed first, and met upstream's deletion every
// time (t-0b42 finding 4).
func TestSyncGoesOnOnceThisCheckoutRemovedWhatUpstreamRemoved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		done    bool
		drop    func(a *App, id string) error
		command string
	}{
		{"rm", false, func(a *App, id string) error {
			_, err := a.RemoveTasks([]string{id}, RemoveOpts{Apply: true})
			return err
		}, "`furrow rm %s --yes`"},
		{"archive", true, func(a *App, id string) error {
			_, err := a.ArchiveIDs([]string{id}, false)
			return err
		}, "`furrow archive %s --yes`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			id := sharedTask(t, git, cloneA, cloneB, tc.done)
			if err := tc.drop(openBoard(t, cloneA), id); err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneA)
			noteOn(t, cloneB, id, "written on B")

			fe := syncStops(t, git, cloneB)
			if want := strings.ReplaceAll(tc.command, "%s", id); !strings.Contains(fe.Msg, want) {
				t.Errorf("the message lacks the step %s:\n%s", want, fe.Msg)
			}
			// The body, which a note always changes. Its shard is in the stop
			// only when the note fell in a later second than the shard's
			// `updated`: within one second the note leaves the shard as it was.
			if paths := conflictDetail[[]string](fe, "paths"); !slices.Contains(paths, ".furrow/bodies/"+id+".md") {
				t.Errorf("details.paths = %v; want the task's body in it", paths)
			}

			if err := tc.drop(openBoard(t, cloneB), id); err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneB)
			// What is written afterwards goes out too: the stop held every later
			// write of the checkout back.
			later, err := openBoard(t, cloneB).Add("later", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneB)
			a := syncGoesOn(t, git, cloneA)
			if _, _, err := a.Get(later.ID); err != nil {
				t.Errorf("A lacks the task B added after the stop: %v", err)
			}
			if _, _, err := a.Get(id); err == nil {
				t.Errorf("%s is on A's board again; both sides had dropped it", id)
			}
			if tc.done {
				// Nothing B wrote is lost to the step: the two archived copies merge.
				if body := readFile(t, cloneA, ".furrow/archive/bodies/"+id+".md"); !strings.Contains(body, "written on B") {
					t.Errorf("the archived body lacks B's note:\n%s", body)
				}
			}
			noLintErrors(t, cloneA)
		})
	}
}

// The other way round, for an archive: this checkout archived what upstream
// wrote to. `furrow unarchive` takes the archiving back, and the commit that
// archived is then passed over where it meets upstream's write.
func TestSyncGoesOnOnceThisCheckoutUnarchivedWhatUpstreamWrote(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, true)
	noteOn(t, cloneA, id, "written on A")
	syncGoesOn(t, git, cloneA)
	if _, err := openBoard(t, cloneB).ArchiveIDs([]string{id}, false); err != nil {
		t.Fatal(err)
	}

	fe := syncStops(t, git, cloneB)
	if want := "`furrow unarchive " + id + "`"; !strings.Contains(fe.Msg, want) {
		t.Errorf("the message lacks the step %s:\n%s", want, fe.Msg)
	}

	if _, err := openBoard(t, cloneB).Unarchive([]string{id}); err != nil {
		t.Fatal(err)
	}
	b := syncGoesOn(t, git, cloneB)
	if _, body, err := b.Get(id); err != nil || !strings.Contains(body, "written on A") {
		t.Errorf("Get(%s) = %q, %v; want the task on the board with A's note", id, body, err)
	}
	if _, err := os.Stat(filepath.Join(cloneB, ".furrow", "archive", "tasks", id+".json")); err == nil {
		t.Error("the task is in archive/ as well as on the board")
	}
	noLintErrors(t, cloneB)
}

// This checkout removed what upstream wrote to, and no furrow command brings a
// removed task back: the step is a git restore of upstream's files, printed
// whole — the body and the attached file too, which the removal took and the
// stop does not name (upstream changed neither).
func TestSyncGoesOnOnceThisCheckoutTookBackARemovalUpstreamWrote(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	a := openBoard(t, cloneA)
	tk, err := a.Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	attachTo(t, cloneA, tk.ID, "shot.txt", "the file\n")
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)
	two := 2
	if _, err := edit(openBoard(t, cloneA), tk.ID, SetOpts{Value: &two}); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	if _, err := openBoard(t, cloneB).RemoveTasks([]string{tk.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}

	fe := syncStops(t, git, cloneB)
	var checkout string
	for _, span := range backticked.FindAllString(fe.Msg, -1) {
		if strings.Contains(span, " restore --source=@{u} --worktree -- ") {
			checkout = strings.Trim(span, "`")
		}
	}
	for _, file := range []string{"tasks/" + tk.ID + ".json", "bodies/" + tk.ID + ".md", "bodies/assets/" + tk.ID + "-shot.txt"} {
		if !strings.Contains(checkout, " .furrow/"+file) {
			t.Errorf("the step %q lacks %s:\n%s", checkout, file, fe.Msg)
		}
	}
	if paths := conflictDetail[[]string](fe, "paths"); len(paths) != 1 {
		t.Errorf("details.paths = %v; want the shard alone, the one file upstream changed", paths)
	}

	cmd := exec.Command("sh", "-c", checkout)
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(git)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", checkout, err, out)
	}
	b := syncGoesOn(t, git, cloneB)
	got, body, err := b.Get(tk.ID)
	if err != nil || got.Value == nil || *got.Value != 2 || !strings.Contains(body, "shot.txt") {
		t.Errorf("Get(%s) = %+v, %q, %v; want the task back as upstream has it, body and all", tk.ID, got, body, err)
	}
	if data := readFile(t, cloneB, ".furrow/bodies/assets/"+tk.ID+"-shot.txt"); data != "the file\n" {
		t.Errorf("the attached file = %q; want it back", data)
	}
	noLintErrors(t, cloneB)
	syncGoesOn(t, git, cloneA)
	if _, _, err := openBoard(t, cloneA).Get(tk.ID); err != nil {
		t.Errorf("A lost the task to B's sync: %v", err)
	}
}

// The steps above end in a shard both sides ADD: the archived copy each side
// made, or the task `furrow unarchive` put back where upstream's is. git has no
// ancestor for that stop, and the merge then ran against the empty shard. A
// field upstream had cleared read there as one it never wrote, so this
// checkout's stale value went back in and out to everybody; a field upstream
// alone had changed read as a dispute, with a value this checkout never set.
// The ancestor is the shard the two sides diverged from (ancestorShard).
func TestSyncMergesAShardBothSidesAddedAgainstTheOneTheyDivergedFrom(t *testing.T) {
	t.Parallel()
	labelled := func(t *testing.T, git, cloneA, cloneB string) string {
		t.Helper()
		a := openBoard(t, cloneA)
		tk, err := a.Add("one", AddOpts{Labels: []string{"bar", "foo"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Done(tk.ID); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		syncGoesOn(t, git, cloneB)
		return tk.ID
	}

	t.Run("both sides archived it, and upstream had cleared a field", func(t *testing.T) {
		t.Parallel()
		git, cloneA, cloneB := setupClones(t)
		id := labelled(t, git, cloneA, cloneB)
		a := openBoard(t, cloneA)
		if _, err := edit(a, id, SetOpts{RmLabels: []string{"bar", "foo"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ArchiveIDs([]string{id}, false); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		noteOn(t, cloneB, id, "written on B")

		syncStops(t, git, cloneB)
		if _, err := openBoard(t, cloneB).ArchiveIDs([]string{id}, false); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneB)
		syncGoesOn(t, git, cloneA)
		for _, clone := range []string{cloneA, cloneB} {
			tk, err := core.UnmarshalTask([]byte(readFile(t, clone, ".furrow/archive/tasks/"+id+".json")))
			if err != nil {
				t.Fatal(err)
			}
			if len(tk.Labels) != 0 {
				t.Errorf("%s: labels = %v; upstream removed them, and this checkout never wrote the field", filepath.Base(clone), tk.Labels)
			}
		}
		if body := readFile(t, cloneA, ".furrow/archive/bodies/"+id+".md"); !strings.Contains(body, "written on B") {
			t.Errorf("the archived body lacks B's note:\n%s", body)
		}
	})

	t.Run("this checkout brought it back, and upstream had changed a field", func(t *testing.T) {
		t.Parallel()
		git, cloneA, cloneB := setupClones(t)
		id := labelled(t, git, cloneA, cloneB)
		if _, err := edit(openBoard(t, cloneA), id, SetOpts{RmLabels: []string{"foo"}}); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		if _, err := openBoard(t, cloneB).ArchiveIDs([]string{id}, false); err != nil {
			t.Fatal(err)
		}

		syncStops(t, git, cloneB)
		if _, err := openBoard(t, cloneB).Unarchive([]string{id}); err != nil {
			t.Fatal(err)
		}
		// One sync: the step's message says it goes on from where upstream is.
		b := syncGoesOn(t, git, cloneB)
		if tk, _, err := b.Get(id); err != nil || !slices.Equal(tk.Labels, []string{"bar"}) {
			t.Errorf("Get(%s) = %+v, %v; want upstream's labels, [bar]", id, tk, err)
		}
	})

	// No step is involved here, and the ancestor is in the board's other half:
	// the shard both sides add on the board is the one the fork has in archive/.
	t.Run("both sides unarchived it, and upstream then changed a field", func(t *testing.T) {
		t.Parallel()
		git, cloneA, cloneB := setupClones(t)
		id := labelled(t, git, cloneA, cloneB)
		a := openBoard(t, cloneA)
		if _, err := a.ArchiveIDs([]string{id}, false); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		syncGoesOn(t, git, cloneB)
		if _, err := openBoard(t, cloneA).Unarchive([]string{id}); err != nil {
			t.Fatal(err)
		}
		if _, err := edit(openBoard(t, cloneA), id, SetOpts{RmLabels: []string{"foo"}}); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		if _, err := openBoard(t, cloneB).Unarchive([]string{id}); err != nil {
			t.Fatal(err)
		}

		b := syncGoesOn(t, git, cloneB)
		if tk, _, err := b.Get(id); err != nil || !slices.Equal(tk.Labels, []string{"bar"}) {
			t.Errorf("Get(%s) = %+v, %v; want upstream's labels, [bar]", id, tk, err)
		}
	})
}

// Two closes of a repeating task stop before the rebase, on the occurrences
// they minted, and with the task archived on both sides the steps of that stop
// end in a shard both sides add. The shard the two diverged from carries the
// rule: taken as the ancestor it made the two stamps the conflict a repeating
// task's `closed` is, a stop after the last step that no command settles. The
// closes merge as those of any other task do (core.MergeAddedShard).
func TestSyncGoesOnPastARepeatingTaskBothSidesClosedAndArchived(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
	chore, err := boardAt(t, cloneA, t1).Add("weekly chore", AddOpts{Due: "2026-10-06", Repeat: "weekly"})
	if err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)
	for i, clone := range []string{cloneA, cloneB} {
		b := boardAt(t, clone, t1.Add(time.Duration(i)*time.Second))
		if _, err := b.Done(chore.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := b.ArchiveIDs([]string{chore.ID}, false); err != nil {
			t.Fatal(err)
		}
		if clone == cloneA {
			syncGoesOn(t, git, cloneA)
		}
	}

	fe := syncStops(t, git, cloneB)
	mine := conflictDetail[map[string]map[string][]string](fe, "occurrences")[chore.ID]["local"]
	if len(mine) != 1 {
		t.Fatalf("details.occurrences[%s].local = %v; want the one occurrence this checkout's close minted:\n%s", chore.ID, mine, fe.Msg)
	}
	if _, err := openBoard(t, cloneB).RemoveTasks(mine, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneB)
	tk, err := core.UnmarshalTask([]byte(readFile(t, cloneB, ".furrow/archive/tasks/"+chore.ID+".json")))
	if err != nil || tk.Closed == nil || !tk.Closed.Equal(t1) {
		t.Errorf("the archived task = %+v, %v; want it closed at the first close, %s", tk, err, t1)
	}
}

// A body alone can meet a removal: `sync --include-body` commits a hand edit of
// the body of a task upstream removed. The task's own step ends that stop too.
func TestSyncGoesOnOnceThisCheckoutRemovedATaskWhoseBodyItEdited(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	a := openBoard(t, cloneA)
	tk, err := a.Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	noteOn(t, cloneA, tk.ID, "a body")
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)
	if _, err := openBoard(t, cloneA).RemoveTasks([]string{tk.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	appendToBody(t, cloneB, tk.ID, "\nedited by hand on B\n")

	_, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{Bodies: []string{tk.ID}})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("Sync = %v; want a sync-conflict", err)
	}
	if paths := conflictDetail[[]string](fe, "paths"); len(paths) != 1 || paths[0] != ".furrow/bodies/"+tk.ID+".md" {
		t.Errorf("details.paths = %v; want the body alone", paths)
	}
	if want := "`furrow rm " + tk.ID + " --yes`"; !strings.Contains(fe.Msg, want) {
		t.Errorf("the message lacks the step %s:\n%s", want, fe.Msg)
	}
	if _, err := openBoard(t, cloneB).RemoveTasks([]string{tk.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneB)
}

// config.toml is no shard, and two sides that set one key differently stop on
// it. Setting the key to upstream's value ends the stop (t-0b42 finding 4).
func TestSyncGoesOnOnceAConfigKeyIsSetToUpstreamsValue(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	if _, err := openBoard(t, cloneA).ConfigSetBoard("priority.step", "20"); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	if _, err := openBoard(t, cloneB).ConfigSetBoard("priority.step", "30"); err != nil {
		t.Fatal(err)
	}

	fe := syncStops(t, git, cloneB)
	for _, want := range []string{"furrow config set", "`git -C " + toplevel(t, cloneB) + " diff HEAD @{u} -- .furrow/config.toml`"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message lacks %q:\n%s", want, fe.Msg)
		}
	}

	if _, err := openBoard(t, cloneB).ConfigSetBoard("priority.step", "20"); err != nil {
		t.Fatal(err)
	}
	b := syncGoesOn(t, git, cloneB)
	if b.Cfg.PriorityStep != 20 {
		t.Errorf("priority.step = %d; want upstream's 20", b.Cfg.PriorityStep)
	}
}

// A file that is not the board's is not furrow's to settle: the message names
// the git rebase that stops on it, and no furrow command.
func TestSyncConflictOutsideTheBoardNamesTheGitRebase(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	for clone, text := range map[string]string{cloneA: "from A\n", cloneB: "from B\n"} {
		if err := os.WriteFile(filepath.Join(clone, "NOTES.md"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, clone, "add", "NOTES.md")
		gittest.RunGit(t, git, clone, "commit", "-q", "-m", "notes")
		if clone == cloneA {
			gittest.RunGit(t, git, clone, "push", "-q")
		}
	}
	fe := syncStops(t, git, cloneB)
	if want := "No furrow command settles NOTES.md: `git -C " + toplevel(t, cloneB) + " pull --rebase` stops on "; !strings.Contains(fe.Msg, want) {
		t.Errorf("the message lacks %q:\n%s", want, fe.Msg)
	}
}

// Two clones attached a file under one name to one task: the two commits add
// different bytes at one path, and no command renames an attached file, so the
// stop had no way out (t-0b42 finding 10). Both files stay, as after two
// `attach` in one checkout: upstream's under the name, this checkout's under
// the next free one, each linked from the body once. Names that differ only in
// case are one name: as two, they stopped every later sync on macOS (t-57yh).
func TestSyncKeepsBothFilesAttachedUnderOneName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, theirs, ours string }{
		{"one name", "shot.txt", "shot.txt"},
		{"upper case upstream", "Shot.txt", "shot.txt"},
		{"upper case here", "shot.txt", "SHOT.TXT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			id := sharedTask(t, git, cloneA, cloneB, false)
			for _, at := range []struct{ clone, src, data string }{{cloneA, tc.theirs, "A's bytes\n"}, {cloneB, tc.ours, "B's bytes\n"}} {
				if name := attachTo(t, at.clone, id, at.src, at.data); name != id+"-shot.txt" {
					t.Fatalf("attached as %s; want both sides to name the file alike", name)
				}
			}
			syncGoesOn(t, git, cloneA)

			b := syncGoesOn(t, git, cloneB)
			first, second := ".furrow/bodies/assets/"+id+"-shot.txt", ".furrow/bodies/assets/"+id+"-shot-2.txt"
			notes := strings.Join(b.TakeNotes(), "\n")
			for _, want := range []string{first, second, ".furrow/bodies/" + id + ".md"} {
				if !strings.Contains(notes, want) {
					t.Errorf("the sync's note lacks %s: %q", want, notes)
				}
			}
			syncGoesOn(t, git, cloneA)
			for _, clone := range []string{cloneA, cloneB} {
				if got := readFile(t, clone, first); got != "A's bytes\n" {
					t.Errorf("%s = %q; want upstream's file under the name both chose", first, got)
				}
				if got := readFile(t, clone, second); got != "B's bytes\n" {
					t.Errorf("%s = %q; want B's file under the next name", second, got)
				}
				body := readFile(t, clone, ".furrow/bodies/"+id+".md")
				for _, link := range []string{"[" + tc.theirs + "](assets/" + id + "-shot.txt)", "[" + tc.ours + "](assets/" + id + "-shot-2.txt)"} {
					if strings.Count(body, link) != 1 {
						t.Errorf("the body has %d of %s, want 1:\n%s", strings.Count(body, link), link, body)
					}
				}
				noLintErrors(t, clone)
				ps, err := openBoard(t, clone).Lint()
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range ps {
					if strings.Contains(p.Code, "asset") {
						t.Errorf("lint names an asset after the merge: %s %s", p.Code, p.Msg)
					}
				}
			}
		})
	}
}

func TestSettledWhole(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		st        gitrepo.Stages
		tip, onto string
		known     bool
		want      settlement
		settled   bool
	}{
		{name: "upstream removed it, and the branch ends without it",
			st: gitrepo.Stages{Base: "b", Theirs: "t"}, known: true,
			want: settlement{"p", "HEAD", false}, settled: true},
		{name: "upstream removed it, and the branch still has it",
			st: gitrepo.Stages{Base: "b", Theirs: "t"}, tip: "t2", known: true},
		{name: "the branch ends on what the rebase has built",
			st: gitrepo.Stages{Base: "b", Ours: "o", Theirs: "t"}, tip: "o", onto: "u", known: true,
			want: settlement{"p", "HEAD", true}, settled: true},
		{name: "the branch ends on upstream's file, under an earlier commit's change",
			st: gitrepo.Stages{Base: "b", Ours: "o", Theirs: "t"}, tip: "u", onto: "u", known: true,
			want: settlement{"p", "tip", true}, settled: true},
		{name: "upstream's file unread is no agreement",
			st: gitrepo.Stages{Base: "b", Ours: "o", Theirs: "t"}},
		{name: "the branch removed it and has it again",
			st: gitrepo.Stages{Base: "b", Ours: "o"}, tip: "t2", onto: "o2", known: true,
			want: settlement{"p", "HEAD", true}, settled: true},
		{name: "the branch removed what upstream wrote to",
			st: gitrepo.Stages{Base: "b", Ours: "o"}, onto: "o", known: true},
		{name: "both sides changed it, and the branch still differs",
			st: gitrepo.Stages{Base: "b", Ours: "o", Theirs: "t"}, tip: "t", onto: "o", known: true},
	} {
		got, settled := settledWhole("p", "tip", tc.st, tc.tip, tc.onto, tc.known)
		if settled != tc.settled || got != tc.want {
			t.Errorf("%s: settledWhole = %+v, %v; want %+v, %v", tc.name, got, settled, tc.want, tc.settled)
		}
	}
}

func TestRelinkAsset(t *testing.T) {
	t.Parallel()
	const link, moved = "[shot.png](assets/t-x-shot.png)", "[shot.png](assets/t-x-shot-2.png)"
	for _, tc := range []struct{ name, merged, upstream, own, want string }{
		{"both sides wrote the same line, and git kept one",
			"# t\n" + link + "\n", "# t\n" + link + "\n", "# t\n" + link + "\n",
			"# t\n" + link + "\n" + moved + "\n"},
		{"both sides wrote the same line, and git kept both",
			"# t\nA\n" + link + "\n" + link + "\n", "# t\nA\n" + link + "\n", "# t\n" + link + "\n",
			"# t\nA\n" + link + "\n" + moved + "\n"},
		{"the two sides' lines differ",
			"# t\n[a.png](assets/t-x-shot.png)\n" + link + "\n", "# t\n[a.png](assets/t-x-shot.png)\n", "# t\n" + link + "\n",
			"# t\n[a.png](assets/t-x-shot.png)\n" + moved + "\n"},
		{"the line is already rewritten",
			"# t\n" + link + "\n" + moved + "\n", "# t\n" + link + "\n" + moved + "\n", "# t\n" + link + "\n",
			"# t\n" + link + "\n" + moved + "\n"},
		{"the merge lost the line",
			"# t\n", "# t\n", "# t\n" + link + "\n",
			"# t\n" + moved + "\n"},
		{"no final newline",
			"# t", "# t", "# t\n" + link,
			"# t\n" + moved},
		{"another file's link is left alone",
			"# t\n[b](assets/t-x-b.png)\n", "# t\n", "# t\n[b](assets/t-x-b.png)\n",
			"# t\n[b](assets/t-x-b.png)\n"},
	} {
		if got := relinkAsset(tc.merged, tc.upstream, tc.own, "t-x-shot.png", "t-x-shot-2.png"); got != tc.want {
			t.Errorf("%s: relinkAsset = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// spacedClone clones the board's remote into a directory whose name holds a
// space, where a command printed with the bare path does not run as pasted.
func spacedClone(t *testing.T, git, from string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "my board")
	gittest.RunGit(t, git, filepath.Dir(clone), "clone", "-q", originOf(t, git, from), clone)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, clone, "config", kv[0], kv[1])
	}
	return clone
}

// runPrinted runs the one backticked command of msg that holds part, as a
// reader pastes it.
func runPrinted(t *testing.T, git, msg, part string) {
	t.Helper()
	for _, span := range backticked.FindAllString(msg, -1) {
		if !strings.Contains(span, part) {
			continue
		}
		cmd := exec.Command("sh", "-c", strings.Trim(span, "`"))
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(git)+string(os.PathListSeparator)+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", span, err, out)
		}
		return
	}
	t.Fatalf("no backticked command holds %q:\n%s", part, msg)
}

// sync's messages print `git -C <checkout> …` to be pasted, and the path went
// in bare: in a checkout whose path holds a space, the command ran in another
// directory or not at all (t-2jj5). Each is run here as printed.
func TestSyncPrintsGitCommandsThatRunInAPathWithASpace(t *testing.T) {
	t.Parallel()

	// A remote of its own for each: the printed commands push to it.
	t.Run("a file the index no longer has", func(t *testing.T) {
		t.Parallel()
		git, cloneA, _ := setupClones(t)
		clone := spacedClone(t, git, cloneA)
		writeFiles(t, clone, map[string]string{"my notes.md": "notes\n"})
		gittest.RunGit(t, git, clone, "add", "-A")
		gittest.RunGit(t, git, clone, "commit", "-qm", "prose")
		gittest.RunGit(t, git, clone, "push", "-q")
		gittest.RunGit(t, git, clone, "rm", "-q", "--cached", "my notes.md")
		a := openBoard(t, clone)
		a.sleep = func(time.Duration) {}
		_, err := a.Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindGitFailed {
			t.Fatalf("Sync = %v; want git-failed", err)
		}
		runPrinted(t, git, fe.Msg, " add -- 'my notes.md'")
		if p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
			t.Fatalf("Sync after the printed command = %+v, %v; want it pulled", p, err)
		}
	})

	t.Run("a detached HEAD, and a branch with no upstream", func(t *testing.T) {
		t.Parallel()
		git, cloneA, _ := setupClones(t)
		clone := spacedClone(t, git, cloneA)
		quoted := "`git -C '" + toplevel(t, clone) + "' "
		gittest.RunGit(t, git, clone, "branch", "--unset-upstream")
		_, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{})
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncNoUpstream || !strings.Contains(fe.Msg, quoted+"push -u origin main`") {
			t.Errorf("Sync on a branch with no upstream = %v; want the push printed with the path quoted", err)
		} else {
			runPrinted(t, git, fe.Msg, " push -u origin main")
		}
		gittest.RunGit(t, git, clone, "checkout", "-q", "--detach")
		_, err = openBoard(t, clone).Sync(context.Background(), SyncOpts{})
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncDetachedHead || !strings.Contains(fe.Msg, quoted+"switch <branch>`") {
			t.Errorf("Sync on a detached HEAD = %v; want the switch printed with the path quoted", err)
		}
	})

	t.Run("an edit of a body upstream removed", func(t *testing.T) {
		t.Parallel()
		git, cloneA, _ := setupClones(t)
		a := openBoard(t, cloneA)
		tk, err := a.Add("one", AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		clone := spacedClone(t, git, cloneA)
		if _, err := openBoard(t, cloneA).RemoveTasks([]string{tk.ID}, RemoveOpts{Apply: true}); err != nil {
			t.Fatal(err)
		}
		syncGoesOn(t, git, cloneA)
		appendToBody(t, clone, tk.ID, "\nan edit\n")
		_, err = openBoard(t, clone).Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindSyncConflict {
			t.Fatalf("Sync = %v; want the stop before the rebase", err)
		}
		runPrinted(t, git, fe.Msg, " checkout HEAD -- ")
		if p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
			t.Fatalf("Sync after the printed command = %+v, %v; want it pulled", p, err)
		}
	})

	for name, msg := range map[string]string{
		"a foreign rebase":     rebaseBusy("/boards/my board").Msg,
		"an abort that failed": gitAbortFailed(os.ErrInvalid, os.ErrInvalid, nil, "/boards/my board").Error(),
	} {
		if !strings.Contains(msg, "`git -C '/boards/my board' ") {
			t.Errorf("%s: the command is printed with the path bare: %s", name, msg)
		}
	}
}

// An untracked file where upstream added one stops the rebase before it
// begins, and git names the file on the line after the one sync quoted: the
// message ended in "would be overwritten by checkout:" (t-b8c8).
func TestSyncNamesTheUntrackedFileUpstreamAddedAFileOver(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	writeFiles(t, cloneA, map[string]string{"my notes.md": "A's\n"})
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "prose")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	writeFiles(t, cloneB, map[string]string{"my notes.md": "B's\n"})

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || p.Pulled {
		t.Fatalf("Sync = %+v, %v; want git-failed", p, err)
	}
	if !strings.Contains(fe.Msg, "upstream added my notes.md") || strings.HasSuffix(fe.Msg, ":") {
		t.Errorf("the message does not name the file in the way: %s", fe.Msg)
	}
	// git wrote nothing, and the file is this checkout's own. The message went
	// on to say that git had begun to write upstream's files, and that this
	// one held "what neither side is known to have written" (t-79qd).
	for _, not := range []string{"git had begun to write upstream's files", "neither side", "Put right what stopped git"} {
		if strings.Contains(fe.Msg, not) {
			t.Errorf("the message says %q of a pull that wrote no file: %s", not, fe.Msg)
		}
	}
	if !strings.HasSuffix(fe.Msg, "then re-run furrow sync") {
		t.Errorf("the message must end with its way out: %s", fe.Msg)
	}
	assertNoPullRecord(t, cloneB)
	if got := readFile(t, cloneB, "my notes.md"); got != "B's\n" {
		t.Errorf("the untracked file = %q; want it as it was", got)
	}
	// The way out the message names.
	if err := os.Rename(filepath.Join(cloneB, "my notes.md"), filepath.Join(t.TempDir(), "kept.md")); err != nil {
		t.Fatal(err)
	}
	if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("Sync with the file moved away = %+v, %v; want it pulled", p, err)
	}
}

// The same with a file that one commit of this checkout added and the next
// removed: git meets the untracked one as it replays the first, says "by merge"
// instead, and sync's message ended there (t-79qd's review).
func TestSyncNamesTheUntrackedFileAReplayedCommitAdds(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	writeFiles(t, cloneA, map[string]string{"a.md": "A's\n"})
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "prose")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	writeFiles(t, cloneB, map[string]string{"my notes.md": "committed\n"})
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-qm", "add it")
	gittest.RunGit(t, git, cloneB, "rm", "-q", "my notes.md")
	gittest.RunGit(t, git, cloneB, "commit", "-qm", "remove it")
	writeFiles(t, cloneB, map[string]string{"my notes.md": ""})
	head := gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || p.Pulled {
		t.Fatalf("Sync = %+v, %v; want git-failed", p, err)
	}
	if !strings.Contains(fe.Msg, "added my notes.md, and there is an untracked file") || !strings.HasSuffix(fe.Msg, "(or delete it), then re-run furrow sync") {
		t.Errorf("the message must name the file and end with its way out: %s", fe.Msg)
	}
	if got := gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"); got != head || readFile(t, cloneB, "my notes.md") != "" {
		t.Errorf("HEAD = %s (was %s), the file %q; want both as they were", got, head, readFile(t, cloneB, "my notes.md"))
	}
	if err := os.Remove(filepath.Join(cloneB, "my notes.md")); err != nil {
		t.Fatal(err)
	}
	if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pushed {
		t.Fatalf("Sync with the file out of the way = %+v, %v; want it through", p, err)
	}
}

// A rebase its pre-rebase hook refuses never began. The message was git's one
// line, or the first line of what the hook printed: neither that nothing had
// been pulled, nor what to do next (t-w2zk).
func TestSyncSaysWhatAPreRebaseHookRefusedAndTheWayOn(t *testing.T) {
	t.Parallel()
	for name, said := range map[string]string{"a hook with words": "no rebases on friday", "a hook with none": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			writeFiles(t, cloneA, map[string]string{"a.md": "A's\n"})
			gittest.RunGit(t, git, cloneA, "add", "-A")
			gittest.RunGit(t, git, cloneA, "commit", "-qm", "prose")
			gittest.RunGit(t, git, cloneA, "push", "-q")
			refuse := "exit 1\n"
			if said != "" {
				refuse = "echo checking...\necho '" + said + "'\n" + refuse
			}
			writeHook(t, cloneB, "pre-rebase", refuse)

			p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || fe.Retryable || p.Pulled || p.Pushed {
				t.Fatalf("Sync = %+v, %v; want git-failed, not retryable, with nothing pulled", p, err)
			}
			for _, want := range []string{"pre-rebase hook refused", said, "That pull brought nothing in"} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the message must say %q: %s", want, fe.Msg)
				}
			}
			if !strings.HasSuffix(fe.Msg, "then re-run furrow sync") {
				t.Errorf("the message must end with its way on: %s", fe.Msg)
			}
			if d, _ := fe.Details.(map[string]any); d["command"] != "git rebase" || !strings.Contains(d["stderr"].(string), said) {
				t.Errorf("details = %v; want all the hook said, under git rebase", fe.Details)
			}
			if err := os.Remove(filepath.Join(cloneB, ".git", "hooks", "pre-rebase")); err != nil {
				t.Fatal(err)
			}
			if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
				t.Fatalf("Sync without the hook = %+v, %v; want it pulled", p, err)
			}
		})
	}
}

// What is in the way stays, whatever it holds: an empty file was taken for the
// beginning of upstream's and removed, as "back as this checkout had it", and a
// directory was not named at all (t-79qd).
func TestSyncLeavesWhatIsInTheWayOfUpstreamsFile(t *testing.T) {
	t.Parallel()
	for name, inTheWay := range map[string]map[string]string{
		"an empty file":                 {"notes": ""},
		"the beginning of upstream's":   {"notes": "A"},
		"a directory of files":          {"notes/draft.md": "B's\n"},
		"a file, and one with its text": {"notes": "", "other": "B's\n"},
		"a link to a directory":         {"notes.d/.furrow/meta.json": ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			writeFiles(t, cloneA, map[string]string{"notes": "A's\n", "other": "A's\n"})
			gittest.RunGit(t, git, cloneA, "add", "-A")
			gittest.RunGit(t, git, cloneA, "read-tree", "--prefix=notes.d/", "HEAD")
			gittest.RunGit(t, git, cloneA, "commit", "-qm", "prose")
			gittest.RunGit(t, git, cloneA, "push", "-q")
			if link := filepath.Join(cloneB, "notes.d"); strings.Contains(name, "link") && os.Symlink(t.TempDir(), link) != nil {
				t.Fatal("no link in the way")
			}
			for path := range inTheWay {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(cloneB, path)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			writeFiles(t, cloneB, inTheWay)

			_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, "upstream added notes") ||
				!strings.HasSuffix(fe.Msg, "then re-run furrow sync") || strings.Contains(fe.Msg, "git had begun to write") {
				t.Fatalf("Sync = %v; want git-failed that names what is in the way, and nothing about files git wrote", err)
			}
			for path, want := range inTheWay {
				if got := readFile(t, cloneB, path); got != want {
					t.Errorf("%s = %q; want it as it was, %q", path, got, want)
				}
			}
		})
	}
}
