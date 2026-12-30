package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// takenStep runs the one step a stop over a removed or an archived id prints,
// as a reader does, and returns it. After it the message names the sync that
// stopped, and no other: "re-run furrow sync" sent the reader of a --pull-only
// stop to the plain one, which publishes what that flag had kept back.
func takenStep(t *testing.T, git, clone string, fe *core.Error, pullOnly bool) string {
	t.Helper()
	steps := printedSteps(fe.Msg)
	again := "furrow sync"
	if pullOnly {
		again = "furrow sync --pull-only"
	}
	if len(steps) != 2 || steps[1] != again {
		t.Fatalf("the message prints the commands %q; want one step, then %q:\n%s", steps, again, fe.Msg)
	}
	if id, ok := strings.CutPrefix(steps[0], "furrow unarchive "); ok {
		if _, err := openBoard(t, clone).Unarchive([]string{id}); err != nil {
			t.Fatalf("%s: %v", steps[0], err)
		}
		return steps[0]
	}
	runPrinted(t, git, fe.Msg, "git -C ")
	return steps[0]
}

// This checkout removed or archived what upstream then wrote to, and the sync
// is a plain one or a --pull-only one, whose own writes are in no commit when
// it words the way out. Either has to name the same step, and that step, taken
// as printed, has to end with both clones holding the task or the epic whole.
// The one for --pull-only was read from HEAD, where the removed body still is
// and the archived shard is not: it restored the shard alone, and the next
// plain sync published the removal of the body, with exit 0 (t-r307). Where
// upstream had written to the body alone, the stop was a stranded stash, whose
// first step dropped what upstream wrote.
func TestSyncNamesTheSameWayOutWhereThisCheckoutsRemovalIsUncommitted(t *testing.T) {
	t.Parallel()
	set := func(t *testing.T, clone, id string) {
		t.Helper()
		a := openBoard(t, clone)
		if strings.HasPrefix(id, "e-") {
			goal := "upstream's goal"
			if _, _, _, err := a.EpicSet(id, EpicSetOpts{Goal: &goal}); err != nil {
				t.Fatal(err)
			}
			return
		}
		two := 2
		if _, err := edit(a, id, SetOpts{Value: &two}); err != nil {
			t.Fatal(err)
		}
	}
	note := func(t *testing.T, clone, id, text string) {
		t.Helper()
		if !strings.HasPrefix(id, "e-") {
			noteOn(t, clone, id, text)
			return
		}
		a := openBoard(t, clone)
		if _, _, err := a.EpicNote(id, text); err != nil {
			t.Fatal(err)
		}
		a.JournalTouchedBodies(context.Background())
	}
	handEdit := func(t *testing.T, clone, id, text string) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(clone, ".furrow", "bodies", id+".md"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString("\n" + text + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	writes := []struct {
		name                    string
		set, note, attach, hand bool
	}{
		{name: "set", set: true},
		{name: "note", note: true},
		{name: "set and note", set: true, note: true},
		{name: "attach", attach: true},
		{name: "a hand edit of the body", hand: true}, // no write of the shard
	}
	for _, here := range []string{"rm", "archive", "epic rm"} {
		for _, up := range writes {
			for _, pullOnly := range []bool{false, true} {
				if up.attach && here == "epic rm" {
					continue // only a task takes an attachment
				}
				name := here + " here, " + up.name + " upstream"
				if pullOnly {
					name += ", --pull-only"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					git, cloneA, cloneB := setupClones(t)
					a := openBoard(t, cloneA)
					var id, shard string
					var kept []string // what the two sides shared, but for the shard
					if here == "epic rm" {
						id = mustEpic(t, a, "one", EpicAddOpts{})
						shard = ".furrow/epics/" + id + ".json"
					} else {
						id = mustAdd(t, a, "one", AddOpts{}).ID
						shard = ".furrow/tasks/" + id + ".json"
						kept = append(kept, ".furrow/bodies/assets/"+attachTo(t, cloneA, id, "old.txt", "old file\n"))
					}
					body := ".furrow/bodies/" + id + ".md"
					kept = append(kept, body)
					note(t, cloneA, id, "shared text")
					syncGoesOn(t, git, cloneA)
					syncGoesOn(t, git, cloneB)

					texts := []string{"shared text"}
					if up.set {
						set(t, cloneA, id)
					}
					if up.note {
						note(t, cloneA, id, "written upstream")
						texts = append(texts, "written upstream")
					}
					added := ""
					if up.attach {
						added = ".furrow/bodies/assets/" + attachTo(t, cloneA, id, "new.txt", "new file\n")
						texts = append(texts, "new.txt")
					}
					if up.hand {
						handEdit(t, cloneA, id, "written by hand")
						texts = append(texts, "written by hand")
						if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{Bodies: []string{id}}); err != nil {
							t.Fatal(err)
						}
					}
					syncGoesOn(t, git, cloneA)

					b := openBoard(t, cloneB)
					var err error
					switch here {
					case "rm":
						_, err = b.RemoveTasks([]string{id}, RemoveOpts{Apply: true})
					case "epic rm":
						_, err = b.RemoveEpic(id, RemoveOpts{Apply: true})
					case "archive":
						if _, err = b.Done(id); err == nil {
							_, err = b.ArchiveIDs([]string{id}, false)
						}
					}
					if err != nil {
						t.Fatal(err)
					}

					var fe *core.Error
					if pullOnly {
						before := gittest.RunGit(t, git, cloneB, "status", "--porcelain")
						p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
						fe = core.AsError(err)
						if fe == nil || fe.Kind != core.KindSyncConflict || !p.Conflict || p.Pulled {
							t.Fatalf("Sync --pull-only = %+v, %v; want it stopped as a sync-conflict", p, err)
						}
						if got := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); got != before {
							t.Errorf("status after the stop = %q; want it as before the pull, %q", got, before)
						}
					} else {
						fe = syncStops(t, git, cloneB)
					}

					step := takenStep(t, git, cloneB, fe, pullOnly)
					if here == "archive" {
						if want := "furrow unarchive " + id; step != want {
							t.Errorf("the step is %q, want %q", step, want)
						}
					} else {
						// A file that is new upstream is one the pull brings, and in the
						// working tree git refuses a --pull-only sync over it.
						want := append(slices.Clone(kept), shard)
						if added != "" && !pullOnly {
							want = append(want, added)
						}
						_, files, _ := strings.Cut(step, " restore --source=@{u} --worktree -- ")
						got := strings.Fields(files)
						slices.Sort(got)
						slices.Sort(want)
						if !slices.Equal(got, want) {
							t.Errorf("the step restores %q, want %q:\n%s", got, want, fe.Msg)
						}
					}

					if pullOnly {
						p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
						if err != nil || !p.Pulled || p.Conflict {
							t.Fatalf("Sync --pull-only after the step = %+v, %v; want it pulled", p, err)
						}
					}
					syncGoesOn(t, git, cloneB)
					syncGoesOn(t, git, cloneA)

					treeA := gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD^{tree}")
					treeB := gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD^{tree}")
					if treeA != treeB {
						t.Errorf("the clones differ:\n%s", gittest.RunGit(t, git, cloneB, "diff", "--stat", "HEAD", "@{u}"))
					}
					for _, clone := range []string{cloneA, cloneB} {
						readFile(t, clone, shard)
						for _, file := range kept {
							readFile(t, clone, file)
						}
						prose := readFile(t, clone, body)
						for _, text := range texts {
							if !strings.Contains(prose, text) {
								t.Errorf("the body lacks %q:\n%s", text, prose)
							}
						}
						if added != "" && readFile(t, clone, added) != "new file\n" {
							t.Errorf("%s is not what upstream attached", added)
						}
						noLintErrors(t, clone)
					}
				})
			}
		}
	}
}
