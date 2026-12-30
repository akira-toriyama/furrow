package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// printedSteps are the commands a message prints, in order.
func printedSteps(msg string) []string {
	var steps []string
	for _, span := range backticked.FindAllString(msg, -1) {
		steps = append(steps, strings.Trim(span, "`"))
	}
	return steps
}

// typeStep runs one printed command on clone, as it stands: git through a
// shell, whose failure is the caller's to judge, and furrow through the App.
func typeStep(t *testing.T, git, clone, step string) (out string, err error) {
	t.Helper()
	words := strings.Fields(step)
	if words[0] == "git" {
		cmd := exec.Command("sh", "-c", step)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(git)+string(os.PathListSeparator)+os.Getenv("PATH"))
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	ids := slices.DeleteFunc(slices.Clone(words[2:]), func(w string) bool { return strings.HasPrefix(w, "--") })
	switch a := openBoard(t, clone); words[1] {
	case "unarchive":
		_, err = a.Unarchive(ids)
	case "archive":
		_, err = a.ArchiveIDs(ids, false)
	case "rm":
		_, err = a.RemoveTasks(ids, RemoveOpts{Apply: true})
	default:
		t.Fatalf("no such step is known here: %s", step)
	}
	return "", err
}

// syncStopsAs is a sync, --pull-only or plain, that must stop as a
// sync-conflict with what was uncommitted where it was.
func syncStopsAs(t *testing.T, git, clone string, pullOnly bool) *core.Error {
	t.Helper()
	before := gittest.RunGit(t, git, clone, "status", "--porcelain")
	p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{PullOnly: pullOnly})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict || !p.Conflict || p.Pushed || len(p.PendingStash) > 0 {
		t.Fatalf("Sync (pull-only %v) = %+v, %v; want it stopped as a sync-conflict", pullOnly, p, err)
	}
	if after := gittest.RunGit(t, git, clone, "status", "--porcelain"); pullOnly && after != before {
		t.Errorf("status after the stop = %q; want it as before the pull, %q", after, before)
	}
	return fe
}

// Upstream wrote over a file attached to a task, and this checkout removed or
// archived the task, or wrote over the file too; or the other way round. No
// furrow command writes over an attached file, so that is a hand edit, and the
// stop sent the reader to a `git pull --rebase`, which git refuses over any
// uncommitted change: those a --pull-only sync leaves, and the half-written
// body of any other task under a plain one. There was no way out of the stop
// (t-x3tx). The steps are typed here as printed.
func TestSyncNamesAWayOutThatRunsWhereAnAttachedFileWasWrittenOver(t *testing.T) {
	t.Parallel()
	restore := " restore --source=@{u} --worktree -- "
	for _, tc := range []struct {
		here, up string
		// want is the step the first stop prints: a furrow command, or how the
		// git one goes on after the toplevel.
		want  func(id, file string) string
		data  string // the attached file, in the end
		where string // the half of the board the task is in then, "" for neither
	}{
		{"rm", "write", func(id, file string) string {
			return restore + file + " .furrow/bodies/" + id + ".md .furrow/tasks/" + id + ".json"
		}, "upstream's\n", ".furrow/"},
		{"archive", "write", func(id, _ string) string { return "furrow unarchive " + id }, "upstream's\n", ".furrow/"},
		{"write", "write", func(_, file string) string { return " checkout @{u} -- " + file }, "upstream's\n", ".furrow/"},
		{"write", "rm", func(id, _ string) string { return "furrow rm " + id + " --yes" }, "", ""},
		{"write", "archive", func(id, _ string) string { return "furrow archive " + id + " --yes" }, "this checkout's\n", ".furrow/archive/"},
	} {
		for _, mode := range []string{"plain", "--pull-only", "plain, with a half-written body"} {
			t.Run(tc.here+" here, "+tc.up+" upstream, "+mode, func(t *testing.T) {
				t.Parallel()
				git, cloneA, cloneB := setupClones(t)
				a := openBoard(t, cloneA)
				id, other := mustAdd(t, a, "one", AddOpts{}).ID, mustAdd(t, a, "two", AddOpts{}).ID
				name := attachTo(t, cloneA, id, "shot-one.txt", "shared\n")
				file := ".furrow/bodies/assets/" + name
				if _, err := openBoard(t, cloneA).Done(id); err != nil {
					t.Fatal(err)
				}
				syncGoesOn(t, git, cloneA)
				syncGoesOn(t, git, cloneB)

				do := func(clone, op, data string) {
					t.Helper()
					var err error
					switch op {
					case "write":
						writeFiles(t, clone, map[string]string{file: data})
					case "rm":
						removeHere(t, clone, id)
					case "archive":
						_, err = openBoard(t, clone).ArchiveIDs([]string{id}, false)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				do(cloneA, tc.up, "upstream's\n")
				syncGoesOn(t, git, cloneA)
				do(cloneB, tc.here, "this checkout's\n")
				pullOnly, dirt := mode == "--pull-only", ""
				if strings.HasSuffix(mode, "body") {
					appendToBody(t, cloneB, other, "\nhalf written\n")
					dirt = " M .furrow/bodies/" + other + ".md\n"
				}

				fe := syncStopsAs(t, git, cloneB, pullOnly)
				want := tc.want(id, file)
				if !strings.HasPrefix(want, "furrow ") {
					want = "git -C " + toplevel(t, cloneB) + want
				}
				steps := printedSteps(fe.Msg)
				if len(steps) == 0 || steps[0] != want {
					t.Fatalf("the message prints the commands %q; want %q first:\n%s", steps, want, fe.Msg)
				}
				if out, err := typeStep(t, git, cloneB, steps[0]); err != nil {
					t.Fatalf("%s: %v\n%s", steps[0], err, out)
				}

				goesThrough(t, cloneB, pullOnly)
				if dirt != "" {
					if got := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); got != dirt {
						t.Errorf("status after the sync = %q; want the half-written body alone, %q", got, dirt)
					}
					if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{Bodies: []string{other}}); err != nil {
						t.Fatal(err)
					}
				}
				sameBoards(t, git, cloneA, cloneB)
				for _, clone := range []string{cloneA, cloneB} {
					if dirt != "" && !strings.Contains(bodyOf(t, clone, other), "half written") {
						t.Errorf("the half-written text is gone:\n%s", bodyOf(t, clone, other))
					}
					for _, half := range []string{".furrow/", ".furrow/archive/"} {
						files, err := filepath.Glob(filepath.Join(clone, half, "bodies", "assets", id+"-*"))
						if err != nil {
							t.Fatal(err)
						}
						if half != tc.where {
							if len(files) > 0 {
								t.Errorf("%q is left; want %s's file under %q", files, id, tc.where)
							}
							continue
						}
						if len(files) != 1 {
							t.Errorf("the attached files are %q; want the one", files)
						}
						if got := readFile(t, clone, half+"bodies/assets/"+name); got != tc.data {
							t.Errorf("the attached file = %q, want %q", got, tc.data)
						}
						if prose := readFile(t, clone, half+"bodies/"+id+".md"); !strings.Contains(prose, "](assets/"+name+")") {
							t.Errorf("the body does not link %s:\n%s", name, prose)
						}
					}
				}
			})
		}
	}
}

// A file that is not the board's is not furrow's to settle: the message names
// the git rebase that stops on it. git begins none over an uncommitted change,
// so the command carries the half-written body along, and a --pull-only sync,
// which leaves the board's own files uncommitted, names the plain one first.
func TestSyncConflictOutsideTheBoardNamesTheGitRebase(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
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
	two := 2
	if _, err := edit(openBoard(t, cloneB), id, SetOpts{Value: &two}); err != nil {
		t.Fatal(err)
	}
	appendToBody(t, cloneB, id, "\nhalf written\n")

	fe := syncStopsAs(t, git, cloneB, true)
	if steps := printedSteps(fe.Msg); !slices.Equal(steps, []string{"furrow sync"}) || !strings.Contains(fe.Msg, "No furrow command settles NOTES.md: run") {
		t.Errorf("--pull-only prints the commands %q; want the plain sync:\n%s", steps, fe.Msg)
	}
	fe = syncStopsAs(t, git, cloneB, false)
	step := "git -C " + toplevel(t, cloneB) + " pull --rebase --autostash"
	if steps := printedSteps(fe.Msg); !slices.Equal(steps, []string{step, "furrow sync"}) || !strings.Contains(fe.Msg, "No furrow command settles NOTES.md: `"+step+"` stops on it") {
		t.Fatalf("the message prints the commands %q; want %q, then the plain sync:\n%s", steps, step, fe.Msg)
	}
	if out, err := typeStep(t, git, cloneB, step); err == nil || !strings.Contains(out, "NOTES.md") {
		t.Fatalf("%s = %v; want it stopped on NOTES.md\n%s", step, err, out)
	}
	if err := os.WriteFile(filepath.Join(cloneB, "NOTES.md"), []byte("from both\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "NOTES.md")
	gittest.RunGit(t, git, cloneB, "-c", "core.editor=true", "rebase", "--continue")

	goesThrough(t, cloneB, false)
	if got, want := gittest.RunGit(t, git, cloneB, "status", "--porcelain"), " M .furrow/bodies/"+id+".md\n"; got != want {
		t.Errorf("status after the sync = %q; want the half-written body alone, %q", got, want)
	}
	if !strings.Contains(bodyOf(t, cloneB, id), "half written") {
		t.Errorf("the half-written text is gone:\n%s", bodyOf(t, cloneB, id))
	}
}
