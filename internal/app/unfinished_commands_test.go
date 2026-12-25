package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// The commands that write a body and a shard in separate store calls, asked
// what unfinished_test.go asks of a close: stopped before any of their files,
// the same command run again leaves the board an unstopped run leaves. A note
// stopped between its body and its shard was written a second time by the
// re-run, and an add left a body no task owns (t-h8wm).

// anHourOn moves a's clock past the instant the test's board was built at. A
// body write stamps `updated`, and a stamp of the second the shard already
// carries leaves the shard's bytes alone: the write would be one file.
func anHourOn(a *App) { a.Clock = &fixedClock{t: defaultNow.Add(time.Hour)} }

// proseBoard is a board with one task and one epic, in a fresh temp dir.
func proseBoard(t *testing.T) (dir string, task *core.Task, epic *core.Epic) {
	t.Helper()
	dir = t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openFixed(t, dir)
	task = mustAdd(t, a, "write the report", AddOpts{Repos: []string{"o/r"}})
	epic, err := a.EpicAdd("this quarter", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	return dir, task, epic
}

// A note, a prepended note and a body replacement, on a task and on an epic:
// the body and then the shard that stamps it.
func TestNoteAndBodyReplacementStoppedPartWayRunAgain(t *testing.T) {
	t.Parallel()
	dir, task, epic := proseBoard(t)
	for name, write := range map[string]func(*App) error{
		"note": func(a *App) error {
			_, err := a.AddNote(task.ID, "half done")
			return err
		},
		"note --prepend": func(a *App) error {
			_, err := a.PrependNote(task.ID, "read this first")
			return err
		},
		"edit --body": func(a *App) error {
			_, _, err := a.SetBody(task.ID, "# write the report\n\nrewritten\n", nil)
			return err
		},
		"note on an epic": func(a *App) error {
			_, _, err := a.EpicNote(epic.ID, "half done")
			return err
		},
		"note --prepend on an epic": func(a *App) error {
			_, _, err := a.EpicPrependNote(epic.ID, "read this first")
			return err
		},
		"edit --body on an epic": func(a *App) error {
			_, _, _, err := a.EpicSetBody(epic.ID, "# this quarter\n\nrewritten\n", nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkRunsAgain(t, dir, 2, func(a *App) error { anHourOn(a); return write(a) })
		})
	}
}

// An add is a body and a shard per task, and every form of it is one write: a
// batch refuses whole when one line is bad, so it lands whole too.
func TestAddStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir, task, _ := proseBoard(t)
	repo := AddOpts{Repos: []string{"o/r"}}
	t.Run("add", func(t *testing.T) {
		t.Parallel()
		checkRunsAgain(t, dir, 2, func(a *App) error {
			_, err := a.Add("one more", repo)
			return err
		})
	})
	t.Run("add --stdin", func(t *testing.T) {
		t.Parallel()
		checkRunsAgain(t, dir, 6, func(a *App) error {
			_, err := a.AddMany([]AddSpec{{Title: "first", AddOpts: repo}, {Title: "second", AddOpts: repo}, {Title: "third", AddOpts: repo}}, "--stdin")
			return err
		})
	})
	t.Run("add --batch", func(t *testing.T) {
		t.Parallel()
		checkRunsAgain(t, dir, 4, func(a *App) error {
			first := AddSpec{Title: "dig", AddOpts: repo}
			// One dep: a shard keeps its deps sorted by id, and two runs draw
			// two ids for "dig".
			second := AddSpec{Title: "plant", AddOpts: AddOpts{Repos: repo.Repos, Deps: []string{"dig"}, Body: "# plant\n\nafter [[dig]] and [[" + task.ID + "]]\n"}}
			_, _, err := a.AddBatch([]BatchSpec{{Key: "dig", AddSpec: first}, {Key: "plant", AddSpec: second}})
			return err
		})
	})
	t.Run("epic add", func(t *testing.T) {
		t.Parallel()
		checkRunsAgain(t, dir, 2, func(a *App) error {
			_, err := a.EpicAdd("next quarter", EpicAddOpts{Goal: "ship it"})
			return err
		})
	})
}

// One `apply` directive is one write: the move, and the line that records the
// pull request in the body. The annotation alone is a body and its stamp; the
// close of a repeating task is the occurrence's body, its shard and the closed
// shard, and then the line.
func TestApplyDirectiveStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 1)
	repeating, plain := ids[0], ids[1]
	t.Run("annotation", func(t *testing.T) {
		t.Parallel()
		checkRunsAgain(t, dir, 2, func(a *App) error {
			anHourOn(a)
			_, err := a.ApplyDirectives("SetLane-task: "+plain+"\n", "o/r#7", OnMerge, "")
			return err
		})
	})
	t.Run("close of a repeating task", func(t *testing.T) {
		t.Parallel()
		checkRunsAgain(t, dir, 4, func(a *App) error {
			anHourOn(a)
			res, err := a.ApplyDirectives("SetLane-task: "+repeating+" done\n", "o/r#7", OnMerge, "")
			if err == nil && res.WorstCode() != 0 {
				t.Errorf("the directive was refused: %+v", res.Outcomes)
			}
			return err
		})
	})
}

// `apply` writes directive by directive, on purpose: one that is stopped
// leaves the ones before it landed. Only the stopped directive is undone, and
// the run again passes over the ones that landed.
func TestApplyStoppedInsideADirectiveKeepsTheOnesBeforeIt(t *testing.T) {
	t.Parallel()
	base, ids := seriesBoard(t, 1)
	first, second := ids[1], ids[0]
	before := boardFiles(t, filepath.Join(base, DirName))
	apply := func(a *App) error {
		anHourOn(a)
		_, err := a.ApplyDirectives("SetLane-task: "+first+"\nSetLane-task: "+second+" done\n", "o/r#7", OnMerge, "")
		return err
	}
	ref := copyBoard(t, base)
	if _, _, err := asProcess(t, ref, nil, apply); err != nil {
		t.Fatal(err)
	}
	want := boardNow(t, ref, before)

	// The first directive is two files, the second four.
	for n := 3; n <= 6; n++ {
		dir := copyBoard(t, base)
		if killed, _, _ := asProcess(t, dir, beforeFile(n, func() error { panic(killedWrite{}) }), apply); !killed {
			t.Fatalf("the apply ended before its file %d", n)
		}
		if _, _, err := asProcess(t, dir, nil, func(a *App) error { _, err := a.load(); return err }); err != nil {
			t.Fatal(err)
		}
		half := boardNow(t, dir, before)
		line := "- 🔗 `o/r#7` merged\n"
		if !strings.HasSuffix(half["bodies/"+first+".md"], line) {
			t.Errorf("killed before file %d: the directive that had landed is gone: %q", n, half["bodies/"+first+".md"])
		}
		for name, text := range half {
			if name == "bodies/"+first+".md" || name == "tasks/"+first+".json" {
				continue
			}
			if was, ok := before[name]; !ok || string(was) != text {
				t.Errorf("killed before file %d: the stopped directive left %s changed", n, name)
			}
		}
		if _, _, err := asProcess(t, dir, nil, apply); err != nil {
			t.Fatalf("killed before file %d: the same apply, run again: %v", n, err)
		}
		if d := diffBoards(boardNow(t, dir, before), want); d != "" {
			t.Errorf("killed before file %d, then run again: not what the apply leaves when nothing stops it:\n%s", n, d)
		}
	}
}

// A reconcile is a paragraph in each body and each shard's stamp.
func TestReconcileStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openFixed(t, dir)
	dep := mustAdd(t, a, "dep", AddOpts{Repos: []string{"o/r"}, Lane: "ready"})
	var waiting []string
	for _, title := range []string{"waits", "waits too"} {
		waiting = append(waiting, mustAdd(t, a, title, AddOpts{Repos: []string{"o/r"}, Lane: "backlog", Deps: []string{dep.ID}}).ID)
	}
	anHourOn(a)
	if _, err := a.Done(dep.ID); err != nil {
		t.Fatal(err)
	}
	checkRunsAgain(t, dir, 4, func(a *App) error {
		a.Clock = &fixedClock{t: defaultNow.Add(2 * time.Hour)}
		_, _, err := a.Reconcile(waiting)
		return err
	})
}

// An attach is the asset, the line that shows it in the body, and the stamp.
// Stopped after the asset, the re-run stored it under a second name.
func TestAttachStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir, task, _ := proseBoard(t)
	checkRunsAgain(t, dir, 3, func(a *App) error {
		anHourOn(a)
		_, err := a.Attach(task.ID, "shot.png", []byte("not really a png"))
		return err
	})
}

// A removal is the shards, the bodies that linked to the target, the target's
// body and its assets. Stopped after the shards, the re-run found no task to
// remove and left the rest for good.
func TestRemoveStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	t.Run("rm", func(t *testing.T) {
		t.Parallel()
		dir, task, _ := proseBoard(t)
		a := openFixed(t, dir)
		if _, err := a.Attach(task.ID, "shot.png", []byte("not really a png")); err != nil {
			t.Fatal(err)
		}
		mustAdd(t, a, "after it", AddOpts{Repos: []string{"o/r"}, Deps: []string{task.ID}, Body: "# after it\n\nsee [[" + task.ID + "]]\n"})
		// The dependent's shard and the target's, the dependent's body, the
		// target's body, its asset.
		checkRunsAgain(t, dir, 5, func(a *App) error {
			_, err := a.RemoveTasks([]string{task.ID}, RemoveOpts{Force: true, Apply: true})
			return err
		})
	})
	t.Run("epic rm", func(t *testing.T) {
		t.Parallel()
		dir, _, epic := proseBoard(t)
		a := openFixed(t, dir)
		mustAdd(t, a, "member", AddOpts{Repos: []string{"o/r"}, Epic: epic.ID, Body: "# member\n\nfor [[" + epic.ID + "]]\n"})
		waits, err := a.EpicAdd("the quarter after", EpicAddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := a.EpicSet(waits.ID, EpicSetOpts{AddDeps: []string{epic.ID}}); err != nil {
			t.Fatal(err)
		}
		// The member's shard, the waiting epic's, the member's body, the
		// epic's shard, its body.
		checkRunsAgain(t, dir, 5, func(a *App) error {
			_, err := a.RemoveEpic(epic.ID, RemoveOpts{Force: true, Apply: true})
			return err
		})
	})
}

// An archive commits archive/ first and then takes the tasks off the board:
// their shards, their bodies, their assets. archive/ is another store and has
// no record, but the board's half is one write: stopped after the shards, the
// re-run had no task to name, and the bodies stayed on the board for good.
func TestArchiveStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir, task, _ := proseBoard(t)
	a := openFixed(t, dir)
	if _, err := a.Attach(task.ID, "shot.png", []byte("not really a png")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Done(task.ID); err != nil {
		t.Fatal(err)
	}
	checkRunsAgain(t, dir, 3, func(a *App) error {
		_, err := a.ArchiveIDs([]string{task.ID}, false)
		if err != nil {
			return err
		}
		for _, name := range []string{"tasks/" + task.ID + ".json", "bodies/" + task.ID + ".md", "bodies/assets/" + task.ID + "-shot.png"} {
			if _, serr := os.Stat(filepath.Join(a.Dir, "archive", filepath.FromSlash(name))); serr != nil {
				t.Errorf("the archive finished without archive/%s: %v", name, serr)
			}
		}
		return nil
	})
}

// A write of several store calls is never recorded in a directory that is not
// a board yet: the record's .local/ would be all it holds. The two writes
// that can be a board's first stamp it beforehand (the test below); any other
// that got here is refused before it changes a file.
func TestRecordIsNotMadeInAStoreToBe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := filepath.Join(dir, DirName)
	if err := os.Mkdir(store, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := asProcess(t, dir, nil, func(a *App) error {
		return a.whole(func() error {
			if err := a.saveBody("t-aaaaa", "# first\n"); err != nil {
				return err
			}
			return a.saveBody("t-bbbbb", "# second\n")
		})
	})
	if err == nil || !strings.Contains(err.Error(), "holds no board yet") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("the write = %v, want the refusal that names the missing board", err)
	}
	if entries, _ := os.ReadDir(store); len(entries) != 0 {
		t.Errorf("the refused write left %v in the directory", entries)
	}
}

// The first write of a directory that is not a board yet makes it one. The
// record of that write goes in .local/, and a .local/ with no board file
// beside it is what a removed board leaves: discovery passes such a directory
// over for the central board (boardRemoved), so the same command run again
// would write there. The board's meta.json therefore lands before the record
// is made, whichever file the write stops at, and whether it is killed or
// fails.
func TestFirstWriteOfAStoreToBeStoppedPartWayLeavesItABoard(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(*App) error{
		"add": func(a *App) error {
			_, err := a.Add("the first task", AddOpts{Repos: []string{"o/r"}})
			return err
		},
		"epic add": func(a *App) error {
			_, err := a.EpicAdd("the first epic", EpicAddOpts{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			storeToBeDir := func() string {
				dir := t.TempDir()
				if err := os.Mkdir(filepath.Join(dir, DirName), 0o755); err != nil {
					t.Fatal(err)
				}
				return dir
			}
			ref := storeToBeDir()
			if _, _, err := asProcess(t, ref, nil, write); err != nil {
				t.Fatal(err)
			}
			want := boardNow(t, ref, nil)

			stops := map[string]func() error{
				"killed": func() error { panic(killedWrite{}) },
				"failed": func() error { return errors.New("disk full") },
			}
			for how, stop := range stops {
				for n := 1; ; n++ {
					dir := storeToBeDir()
					store := filepath.Join(dir, DirName)
					killed, _, err := asProcess(t, dir, beforeFile(n, stop), write)
					if !killed && err == nil {
						if n != 4 {
							t.Fatalf("%s: the write changed %d files, want meta.json, a body and a shard", how, n-1)
						}
						break
					}
					if boardRemoved(store) || !isStoreDir(store) {
						entries, _ := os.ReadDir(store)
						t.Fatalf("%s before file %d: the directory reads as a removed board, which discovery passes over: %v", how, n, entries)
					}
					if _, _, err := asProcess(t, dir, nil, write); err != nil {
						t.Fatalf("%s before file %d: the same write, run again: %v", how, n, err)
					}
					if d := diffBoards(boardNow(t, dir, nil), want); d != "" {
						t.Errorf("%s before file %d, then run again: not what the write leaves when nothing stops it:\n%s", how, n, d)
					}
				}
			}
		})
	}
}

// A write that was put back takes with it the word that it had been made on a
// task someone else holds: the same process writing that task again says so
// again. Without that, the claim was reported once, for a write that did not
// happen, and never for the one that did.
func TestWriteThatWasPutBackTellsOfAClaimAgain(t *testing.T) {
	t.Parallel()
	dir, task, _ := proseBoard(t)
	holder := openFixed(t, dir)
	holder.As = "X"
	if _, err := holder.Claim(task.ID); err != nil {
		t.Fatal(err)
	}

	a := openFixed(t, dir)
	a.As = "Y"
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	apply := func() error {
		_, err := a.ApplyDirectives("SetLane-task: "+task.ID+" in-progress\n", "o/r#7", OnMerge, "")
		return err
	}
	claimed := func(notes []string) bool { return strings.Contains(strings.Join(notes, "\n"), "is claimed by X") }

	// The move lands and is told of the claim; the line in the body fails.
	st := a.Store.(*fsstore.Store)
	st.CutWrites(beforeFile(2, func() error { return errors.New("disk full") }))
	if err := apply(); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("apply = %v, want its failure", err)
	}
	if notes := a.TakeNotes(); claimed(notes) {
		t.Errorf("a write that was put back still says it went through: %q", notes)
	}
	st.CutWrites(nil)
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	if notes := a.TakeNotes(); !claimed(notes) {
		t.Errorf("the write that landed says nothing of the claim it was made under: %q", notes)
	}
}
