package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// sameBoards publishes what cloneB holds, brings cloneA level, and checks that
// the two then have one tree, no lint error and nothing stashed.
func sameBoards(t *testing.T, git, cloneA, cloneB string) {
	t.Helper()
	syncGoesOn(t, git, cloneB)
	syncGoesOn(t, git, cloneA)
	if a, b := gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD^{tree}"), gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD^{tree}"); a != b {
		t.Errorf("the clones differ:\n%s", gittest.RunGit(t, git, cloneB, "diff", "--stat", "HEAD", "@{u}"))
	}
	for _, clone := range []string{cloneA, cloneB} {
		noLintErrors(t, clone)
		if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
			t.Errorf("%s: stash = %q; want nothing stashed", filepath.Base(clone), out)
		}
	}
}

// goesThrough syncs clone, --pull-only or plain, which must neither stop nor
// leave anything in the stash.
func goesThrough(t *testing.T, clone string, pullOnly bool) {
	t.Helper()
	p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{PullOnly: pullOnly})
	if err != nil || !p.Pulled || p.Conflict || len(p.PendingStash) > 0 {
		t.Fatalf("Sync (pull-only %v) = %+v, %v; want it pulled", pullOnly, p, err)
	}
}

func removeHere(t *testing.T, clone string, ids ...string) {
	t.Helper()
	if _, err := openBoard(t, clone).RemoveTasks(ids, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
}

// This checkout removed a task that upstream archived. A plain sync goes
// through, and the task is in the archive. A --pull-only one left the body's
// removal to git's autostash, which put it on the archived body and stopped;
// the first command the stop named dropped that body on every clone (t-x3tx).
func TestSyncKeepsTheArchivedBodyOfATaskRemovedHere(t *testing.T) {
	t.Parallel()
	for _, up := range []string{"archive", "a hand edit, then archive", "attach, then archive"} {
		for _, here := range []string{"rm", "rm of two", "note, then rm", "rm, then add of the same title"} {
			for _, pullOnly := range []bool{false, true} {
				name := here + " here, " + up + " upstream"
				if pullOnly {
					name += ", --pull-only"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					git, cloneA, cloneB := setupClones(t)
					a := openBoard(t, cloneA)
					id, second := mustAdd(t, a, "one", AddOpts{}).ID, mustAdd(t, a, "two", AddOpts{}).ID
					noteOn(t, cloneA, id, "shared text")
					files := map[string]string{attachTo(t, cloneA, id, "old.txt", "old file\n"): "old file\n"}
					if _, err := openBoard(t, cloneA).Done(id); err != nil {
						t.Fatal(err)
					}
					syncGoesOn(t, git, cloneA)
					syncGoesOn(t, git, cloneB)

					texts := []string{"shared text"}
					switch up {
					case "a hand edit, then archive":
						appendToBody(t, cloneA, id, "\nwritten by hand\n")
						texts = append(texts, "written by hand")
						if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{Bodies: []string{id}}); err != nil {
							t.Fatal(err)
						}
					case "attach, then archive":
						files[attachTo(t, cloneA, id, "new.txt", "new file\n")] = "new file\n"
						texts = append(texts, "new.txt")
					}
					if _, err := openBoard(t, cloneA).ArchiveIDs([]string{id}, false); err != nil {
						t.Fatal(err)
					}
					syncGoesOn(t, git, cloneA)

					added := ""
					switch here {
					case "rm of two":
						removeHere(t, cloneB, id, second)
					case "note, then rm":
						noteOn(t, cloneB, id, "gone with it")
						removeHere(t, cloneB, id)
					default:
						removeHere(t, cloneB, id)
					}
					if here == "rm, then add of the same title" {
						added = mustAdd(t, openBoard(t, cloneB), "one", AddOpts{}).ID
						noteOn(t, cloneB, added, "shared text")
					}

					goesThrough(t, cloneB, pullOnly)
					sameBoards(t, git, cloneA, cloneB)
					for _, clone := range []string{cloneA, cloneB} {
						readFile(t, clone, ".furrow/archive/tasks/"+id+".json")
						prose := readFile(t, clone, ".furrow/archive/bodies/"+id+".md")
						for _, text := range texts {
							if !strings.Contains(prose, text) {
								t.Errorf("the archived body lacks %q:\n%s", text, prose)
							}
						}
						for file, data := range files {
							if got := readFile(t, clone, ".furrow/archive/bodies/assets/"+file); got != data {
								t.Errorf("archived %s = %q, want %q", file, got, data)
							}
						}
						if _, err := os.Stat(filepath.Join(clone, ".furrow", "tasks", id+".json")); err == nil {
							t.Errorf("%s is on the board as well as in the archive", id)
						}
						if added != "" && !strings.Contains(bodyOf(t, clone, added), "shared text") {
							t.Errorf("the task added here lost its body:\n%s", bodyOf(t, clone, added))
						}
					}
				})
			}
		}
	}
}

// Both sides removed a task or an epic, and upstream added one under the same
// title: the removed body and the new one are much alike. The autostash of a
// --pull-only sync put this checkout's removal on the new body, another id's,
// and the stop's first command dropped it (t-x3tx).
func TestSyncKeepsTheBodyUpstreamAddedUnderARemovedTitle(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"task", "epic"} {
		for _, pullOnly := range []bool{false, true} {
			name := kind
			if pullOnly {
				name += ", --pull-only"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				git, cloneA, cloneB := setupClones(t)
				add := func() string {
					t.Helper()
					if kind == "epic" {
						return mustEpic(t, openBoard(t, cloneA), "one", EpicAddOpts{})
					}
					return mustAdd(t, openBoard(t, cloneA), "one", AddOpts{}).ID
				}
				remove := func(clone, id string) {
					t.Helper()
					if kind == "task" {
						removeHere(t, clone, id)
						return
					}
					if _, err := openBoard(t, clone).RemoveEpic(id, RemoveOpts{Apply: true}); err != nil {
						t.Fatal(err)
					}
				}
				id := add()
				syncGoesOn(t, git, cloneA)
				syncGoesOn(t, git, cloneB)
				remove(cloneA, id)
				again := add()
				want := bodyOf(t, cloneA, again)
				syncGoesOn(t, git, cloneA)
				remove(cloneB, id)

				goesThrough(t, cloneB, pullOnly)
				sameBoards(t, git, cloneA, cloneB)
				for _, clone := range []string{cloneA, cloneB} {
					if got := bodyOf(t, clone, again); got != want {
						t.Errorf("%s: the body of the %s upstream added = %q, want %q", filepath.Base(clone), kind, got, want)
					}
				}
			})
		}
	}
}
