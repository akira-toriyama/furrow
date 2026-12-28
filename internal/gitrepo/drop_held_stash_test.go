package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// heldRepo is a repository with uncommitted changes, the Snapshot of them, and
// an autostash of the same changes in the stash: what a pull that did not
// happen leaves once RestorePull has put its files back. more changes files
// before the two are taken.
//
//	file         HEAD   index    working tree
//	edited.txt   base   base     edited
//	staged.txt   base   staged   staged
//	twice.txt    base   staged   edited again
//	gone.txt     base   base     (removed)
func heldRepo(t *testing.T, more func(t *testing.T, git, dir string)) (git, dir string, r *Repo, snapshot, entry string) {
	t.Helper()
	git = gittest.GitOrSkip(t)
	ctx := context.Background()
	dir = initRepo(t, git)
	base := map[string]string{}
	for _, f := range []string{"edited.txt", "staged.txt", "twice.txt", "gone.txt", "notes.md"} {
		base[f] = "base of " + f + "\nline 2\n"
	}
	put(t, dir, base)
	gittest.RunGit(t, git, dir, "add", "-A")
	gittest.RunGit(t, git, dir, "commit", "-qm", "files")
	put(t, dir, map[string]string{"edited.txt": "edited\n", "staged.txt": "staged\n", "twice.txt": "staged\n"})
	gittest.RunGit(t, git, dir, "add", "staged.txt", "twice.txt")
	put(t, dir, map[string]string{"twice.txt": "staged\nedited again\n"})
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if more != nil {
		more(t, git, dir)
	}
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot, err = r.Snapshot(ctx); err != nil || snapshot == "" {
		t.Fatalf("Snapshot = %q, %v; want a commit, the repository is dirty", snapshot, err)
	}
	return git, dir, r, snapshot, storeStash(t, git, dir, "autostash", AutostashSubject)
}

// storeStash makes the uncommitted changes of dir an entry of the stash under
// subject, and leaves them where they are. message is the commit's own, as
// `git stash create` takes it: two entries of the same changes are two commits
// when it differs.
func storeStash(t *testing.T, git, dir, message, subject string) (commit string) {
	t.Helper()
	// The commit is the last word: a clone that converts line ends warns first.
	out := strings.Fields(gittest.RunGit(t, git, dir, "stash", "create", message))
	if len(out) == 0 {
		t.Fatal("nothing to stash")
	}
	commit = out[len(out)-1]
	gittest.RunGit(t, git, dir, "stash", "store", "-q", "-m", subject, commit)
	return commit
}

func stashCommits(t *testing.T, git, dir string) []string {
	t.Helper()
	return strings.Fields(gittest.RunGit(t, git, dir, "stash", "list", "--format=%H"))
}

// An autostash of changes that are all in the index and the working tree goes,
// and nothing else moves: the files, the index and `git status` are as before.
func TestDropHeldStashDropsTheEntryThisCheckoutHoldsAllOf(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		more func(t *testing.T, git, dir string)
	}{
		{name: "edited, staged, staged and edited again, removed"},
		{name: "names git quotes", more: func(t *testing.T, git, dir string) {
			names := map[string]string{"with space.md": "a\n", " leading.md": "b\n", "日本語.md": "c\n"}
			if runtime.GOOS != "windows" {
				names[`no"te.md`] = "d\n"
			}
			put(t, dir, names)
			gittest.RunGit(t, git, dir, "add", "-A")
			gittest.RunGit(t, git, dir, "commit", "-qm", "names")
			for name := range names {
				names[name] = "changed\n"
			}
			put(t, dir, names)
		}},
		{name: "a file with CRLF in a clone that converts line ends", more: func(t *testing.T, git, dir string) {
			gittest.RunGit(t, git, dir, "config", "core.autocrlf", "true")
			put(t, dir, map[string]string{"notes.md": "base of notes.md\r\nline 2\r\nline 3\r\n"})
		}},
		{name: "a file added to the index alone", more: func(t *testing.T, git, dir string) {
			put(t, dir, map[string]string{"new.txt": "new\n"})
			gittest.RunGit(t, git, dir, "add", "new.txt")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, dir, r, snapshot, entry := heldRepo(t, tc.more)
			status := gittest.RunGit(t, git, dir, "status", "--porcelain")

			dropped, err := r.DropHeldStash(context.Background(), snapshot)
			if err != nil || !slices.Equal(dropped, []string{entry}) {
				t.Fatalf("DropHeldStash = %v, %v; want the one entry, %s", dropped, err, entry)
			}
			if left := stashCommits(t, git, dir); len(left) != 0 {
				t.Errorf("git stash list = %v; want it empty", left)
			}
			if got := gittest.RunGit(t, git, dir, "status", "--porcelain"); got != status {
				t.Errorf("git status =\n%swant it as before:\n%s", got, status)
			}
			// What the entry held is what the snapshot holds, which nothing dropped.
			if out, _, err := runGit(context.Background(), git, dir, "diff", "--quiet", snapshot); err != nil {
				t.Errorf("the working tree is not the snapshot's any more: %s", out)
			}
		})
	}
}

// One byte, one file or one bit that the checkout does not hold as the entry
// does keeps the entry: it may be the only place that change is in. The forms
// two reviews found an entry called a copy in are here by what the checkout
// held in each: the entry's text nowhere, in another place, beside other
// lines, in a commit and not in the files, or between conflict markers.
func TestDropHeldStashLeavesAnEntryThisCheckoutDoesNotHoldAllOf(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		more  func(t *testing.T, git, dir string)
		after func(t *testing.T, git, dir string)
	}{
		{name: "one more line in a file", after: func(t *testing.T, _, dir string) {
			put(t, dir, map[string]string{"edited.txt": "edited\nand more\n"})
		}},
		{name: "the change of a file discarded", after: func(t *testing.T, git, dir string) {
			gittest.RunGit(t, git, dir, "checkout", "HEAD", "--", "edited.txt")
		}},
		{name: "a file it changed is gone", after: func(t *testing.T, _, dir string) {
			if err := os.Remove(filepath.Join(dir, "edited.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a file it removed is back", after: func(t *testing.T, _, dir string) {
			put(t, dir, map[string]string{"gone.txt": "base of gone.txt\nline 2\n"})
		}},
		{name: "the file is not executable as the entry has it", more: func(t *testing.T, _, dir string) {
			if runtime.GOOS == "windows" {
				t.Skip("no executable bit")
			}
			if err := os.Chmod(filepath.Join(dir, "notes.md"), 0o755); err != nil { //nolint:gosec // the bit is the change
				t.Fatal(err)
			}
		}, after: func(t *testing.T, _, dir string) {
			if err := os.Chmod(filepath.Join(dir, "notes.md"), 0o644); err != nil { //nolint:gosec // as git checks it out
				t.Fatal(err)
			}
		}},
		{name: "the index without what was staged", after: func(t *testing.T, git, dir string) {
			gittest.RunGit(t, git, dir, "reset", "-q", "--", "staged.txt")
		}},
		{name: "the index with more staged", after: func(t *testing.T, git, dir string) {
			gittest.RunGit(t, git, dir, "add", "edited.txt")
		}},
		{name: "its line under another heading", more: func(t *testing.T, _, dir string) {
			put(t, dir, map[string]string{"notes.md": "# one\nmine\n# two\n"})
		}, after: func(t *testing.T, _, dir string) {
			put(t, dir, map[string]string{"notes.md": "# one\n# two\nmine\n"})
		}},
		{name: "its line beside one upstream wrote", more: func(t *testing.T, _, dir string) {
			put(t, dir, map[string]string{"notes.md": "base of notes.md\nline 2\nfrom b\n"})
		}, after: func(t *testing.T, _, dir string) {
			put(t, dir, map[string]string{"notes.md": "base of notes.md\nline 2\nfrom a\nfrom b\n"})
		}},
		{name: "its changes in a commit made since", after: func(t *testing.T, git, dir string) {
			gittest.RunGit(t, git, dir, "add", "-A")
			gittest.RunGit(t, git, dir, "commit", "-qm", "what was uncommitted")
		}},
		{name: "the text a commit wrote, which the entry takes back", more: func(t *testing.T, git, dir string) {
			put(t, dir, map[string]string{"notes.md": "written by a commit\n"})
			gittest.RunGit(t, git, dir, "commit", "-qm", "notes", "--", "notes.md")
			put(t, dir, map[string]string{"notes.md": "base of notes.md\nline 2\n"})
		}, after: func(t *testing.T, git, dir string) {
			gittest.RunGit(t, git, dir, "checkout", "HEAD", "--", "notes.md")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, dir, r, snapshot, entry := heldRepo(t, tc.more)
			tc.after(t, git, dir)
			status := gittest.RunGit(t, git, dir, "status", "--porcelain")

			dropped, err := r.DropHeldStash(context.Background(), snapshot)
			if err != nil || len(dropped) != 0 {
				t.Errorf("DropHeldStash = %v, %v; want nothing dropped", dropped, err)
			}
			if left := stashCommits(t, git, dir); !slices.Equal(left, []string{entry}) {
				t.Errorf("git stash list = %v; want the entry left, %s", left, entry)
			}
			if got := gittest.RunGit(t, git, dir, "status", "--porcelain"); got != status {
				t.Errorf("git status =\n%swant it as before:\n%s", got, status)
			}
		})
	}
}

// The entry git stores when it cannot put its autostash back stays while the
// files hold the conflict it left, under a name git quotes too, and goes once
// RestorePull has put them back from the snapshot.
func TestDropHeldStashWaitsForTheFilesToBeBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	git, clone, r, start := tornClone(t)
	autostash := strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create", "autostash"))
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
	gittest.RunGit(t, git, clone, "read-tree", "-m", "-u", start.Head, start.Onto)
	if out, err := runStash(git, clone, "apply", autostash); err == nil {
		t.Fatalf("git stash apply went through, want a conflict in both.txt: %s", out)
	}
	gittest.RunGit(t, git, clone, "stash", "store", "-m", AutostashSubject, "-q", autostash)

	if dropped, err := r.DropHeldStash(ctx, start.Snapshot); err != nil || len(dropped) != 0 {
		t.Fatalf("DropHeldStash over the conflict = %v, %v; want nothing dropped", dropped, err)
	}
	if _, err := r.RestorePull(ctx, start); err != nil {
		t.Fatal(err)
	}
	dropped, err := r.DropHeldStash(ctx, start.Snapshot)
	if err != nil || !slices.Equal(dropped, []string{autostash}) {
		t.Fatalf("DropHeldStash with the files back = %v, %v; want %s", dropped, err, autostash)
	}
	assertTree(t, git, clone, before, statusBefore)
	if left := stashCommits(t, git, clone); len(left) != 0 {
		t.Errorf("git stash list = %v; want it empty", left)
	}
}

// Only the autostash of the pull's own changes is asked, each entry of it: the
// commit stored a second time, and another commit of the same content. An
// operator's entry of that content stays, and so do an autostash of other
// content and one that has untracked files, though the checkout holds all of
// each.
func TestDropHeldStashLeavesWhatIsNotThePullsAutostash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	git, dir, r, snapshot, entry := heldRepo(t, nil)
	rev := func(name string) string { return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", name)) }

	// With untracked files, as `git stash push -u` makes one: a third parent.
	untracked := strings.TrimSpace(gittest.RunGit(t, git, dir, "commit-tree", "-m", "untracked files", rev("HEAD^{tree}")))
	third := strings.TrimSpace(gittest.RunGit(t, git, dir, "commit-tree", "-m", "On main: autostash",
		"-p", rev(entry+"^1"), "-p", rev(entry+"^2"), "-p", untracked, rev(entry+"^{tree}")))
	gittest.RunGit(t, git, dir, "stash", "store", "-q", "-m", AutostashSubject, third)
	const wip = "WIP on main: the operator's own"
	own := storeStash(t, git, dir, wip, wip)
	// A second entry of the commit: git makes none of a commit the stash is at.
	gittest.RunGit(t, git, dir, "stash", "store", "-q", "-m", AutostashSubject, entry)
	second := storeStash(t, git, dir, "the autostash of another rebase", AutostashSubject)
	// An autostash of one change more, the newest entry: another pull's, or
	// another worktree's. The working tree holds all of that one too.
	put(t, dir, map[string]string{"notes.md": "one change more\n"})
	other := storeStash(t, git, dir, "autostash", AutostashSubject)

	if dropped, err := r.DropHeldStash(ctx, ""); err != nil || len(dropped) != 0 {
		t.Errorf("DropHeldStash with no snapshot = %v, %v; want nothing dropped", dropped, err)
	}
	dropped, err := r.DropHeldStash(ctx, snapshot)
	if err != nil || !slices.Equal(dropped, []string{second, entry, entry}) {
		t.Fatalf("DropHeldStash = %v, %v; want the three autostash entries of the snapshot's content, %s and %s twice", dropped, err, second, entry)
	}
	if left := stashCommits(t, git, dir); !slices.Equal(left, []string{other, own, third}) {
		t.Errorf("git stash list = %v; want the other three left: %s, %s, %s", left, other, own, third)
	}
}

// The stash is the repository's, and a `git stash` in another worktree moves
// every number. One that comes between the list and the drop has git drop
// another entry than was meant: it is stored again under its subject, the
// autostash stays, and nothing is reported as dropped.
func TestDropHeldStashStoresAgainAnEntryItDidNotMean(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the git in the way is a shell script")
	}
	for _, storeFails := range []bool{false, true} {
		name := "and is stored again"
		if storeFails {
			name = "and cannot be stored again"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			git, dir, r, snapshot, entry := heldRepo(t, nil)
			// The entry another worktree pushes in that moment, of other content.
			put(t, dir, map[string]string{"notes.md": "another worktree's\n"})
			// As `git stash push -m` words both the commit and the entry.
			const subject = "On main: from another worktree"
			pushed := strings.TrimSpace(gittest.RunGit(t, git, dir, "stash", "create", "from another worktree"))
			gittest.RunGit(t, git, dir, "checkout", "HEAD", "--", "notes.md")

			bin := t.TempDir()
			script := "#!/bin/sh\ncase \" $* \" in\n" +
				"*' stash drop '*)\n  if [ ! -f '" + bin + "/pushed' ]; then\n    : > '" + bin + "/pushed'\n" +
				"    '" + git + "' -C '" + dir + "' stash store -q -m '" + subject + "' " + pushed + "\n  fi ;;\n"
			if storeFails {
				script += "*' stash store '*) echo 'fatal: cannot lock ref' >&2; exit 128 ;;\n"
			}
			script += "esac\nexec '" + git + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil { //nolint:gosec // a script must be executable
				t.Fatal(err)
			}
			slow := *r
			slow.git = filepath.Join(bin, "git")

			dropped, err := slow.DropHeldStash(ctx, snapshot)
			if len(dropped) != 0 {
				t.Errorf("DropHeldStash = %v; want nothing reported as dropped", dropped)
			}
			left := stashCommits(t, git, dir)
			if storeFails {
				if err == nil || !strings.Contains(err.Error(), " stash store -m '"+subject+"' "+pushed+"`") {
					t.Errorf("DropHeldStash = %v; want an error with the command that stores %s again", err, pushed)
				}
				if !slices.Equal(left, []string{entry}) {
					t.Errorf("git stash list = %v; want the autostash alone, %s", left, entry)
				}
				return
			}
			if err != nil {
				t.Errorf("DropHeldStash = %v; want no error", err)
			}
			if !slices.Equal(left, []string{pushed, entry}) {
				t.Fatalf("git stash list = %v; want both entries: %s, %s", left, pushed, entry)
			}
			if got := strings.TrimSpace(gittest.RunGit(t, git, dir, "stash", "list", "--format=%gs", "-1")); got != subject {
				t.Errorf("the entry stored again is %q; want its subject, %q", got, subject)
			}
		})
	}
}
