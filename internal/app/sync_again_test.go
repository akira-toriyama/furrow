package app

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// syncToRerun finds each sync that a message tells its reader to run again:
// what stands after "re-run" or "re-running", up to the end of the command.
var syncToRerun = regexp.MustCompile("[Rr]e-run(?:ning)? (`furrow sync[^`]*`|['\"]?furrow sync)")

// A stop's message names the sync that stopped as the one to run again. Most
// of them said "re-run furrow sync" to a --pull-only sync too, and the plain
// one publishes what that flag had kept back (t-rxzd).
func TestAStoppedSyncNamesItselfAsTheSyncToRunAgain(t *testing.T) {
	t.Parallel()
	publish := func(t *testing.T, git, clone string, files map[string]string) {
		t.Helper()
		writeFiles(t, clone, files)
		gittest.RunGit(t, git, clone, "add", "-A")
		gittest.RunGit(t, git, clone, "commit", "-qm", "files")
		gittest.RunGit(t, git, clone, "push", "-q")
	}
	// strand leaves this checkout's edit of notes.md in the stash: upstream
	// changed the same line, and git cannot put the edit back.
	strand := func(t *testing.T, git, up, here string) {
		t.Helper()
		publish(t, git, up, map[string]string{"notes.md": "shared\n"})
		gittest.RunGit(t, git, here, "pull", "-q", "--rebase")
		publish(t, git, up, map[string]string{"notes.md": "upstream's\n"})
		writeFiles(t, here, map[string]string{"notes.md": "this checkout's\n"})
	}
	for _, tc := range []struct {
		name string
		kind string
		stop func(t *testing.T, git, up, here string)
	}{
		{"a detached HEAD", core.KindSyncDetachedHead, func(t *testing.T, git, _, here string) {
			gittest.RunGit(t, git, here, "checkout", "-q", "--detach")
		}},
		{"a branch with no upstream", core.KindSyncNoUpstream, func(t *testing.T, git, _, here string) {
			gittest.RunGit(t, git, here, "branch", "--unset-upstream")
		}},
		{"a branch with no commit", core.KindSyncNoUpstream, func(t *testing.T, git, _, here string) {
			gittest.RunGit(t, git, here, "switch", "-q", "--orphan", "new")
			mustInitBoard(t, here)
		}},
		{"a bisect in progress", core.KindSyncOpInProgress, func(t *testing.T, git, _, here string) {
			gittest.RunGit(t, git, here, "bisect", "start")
		}},
		{"a rebase of another git", core.KindSyncBusy, func(t *testing.T, _, _, here string) {
			if err := os.Mkdir(filepath.Join(here, ".git", "rebase-apply"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, here, map[string]string{".git/rebase-apply/applying": ""})
		}},
		{"a rebase that looks dead under a held index", core.KindSyncBusy, func(t *testing.T, _, _, here string) {
			if err := os.Mkdir(filepath.Join(here, ".git", "rebase-merge"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, here, map[string]string{".git/index.lock": ""})
		}},
		{"a lost meta.json", core.KindMetaMissing, func(t *testing.T, _, _, here string) {
			if err := os.Remove(filepath.Join(here, DirName, "meta.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"an edit of a file upstream removed", core.KindSyncConflict, func(t *testing.T, git, up, here string) {
			id := mustAdd(t, openBoard(t, up), "one", AddOpts{}).ID
			syncGoesOn(t, git, up)
			syncGoesOn(t, git, here)
			if _, err := openBoard(t, up).RemoveTasks([]string{id}, RemoveOpts{Apply: true}); err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, up)
			appendToBody(t, here, id, "\nan edit\n")
		}},
		{"changes git could not put back", core.KindSyncStashStranded, strand},
		{"the unmerged paths that left", core.KindSyncUnmerged, func(t *testing.T, git, up, here string) {
			strand(t, git, up, here)
			if _, err := openBoard(t, here).Sync(context.Background(), SyncOpts{PullOnly: true}); err == nil {
				t.Fatal("the sync before must leave notes.md unmerged")
			}
		}},
		{"an untracked file where upstream added one", core.KindGitFailed, func(t *testing.T, git, up, here string) {
			publish(t, git, up, map[string]string{"notes.md": "upstream's\n"})
			writeFiles(t, here, map[string]string{"notes.md": "this checkout's\n"})
		}},
		{"a file the index lost", core.KindGitFailed, func(t *testing.T, git, up, here string) {
			publish(t, git, up, map[string]string{"notes.md": "shared\n"})
			gittest.RunGit(t, git, here, "pull", "-q", "--rebase")
			gittest.RunGit(t, git, here, "rm", "-q", "--cached", "notes.md")
		}},
		{"a pre-rebase hook that refuses", core.KindGitFailed, func(t *testing.T, git, up, here string) {
			publish(t, git, up, map[string]string{"notes.md": "upstream's\n"})
			writeHook(t, here, "pre-rebase", "exit 1\n")
		}},
		{"files git could not finish writing", core.KindGitFailed, func(t *testing.T, git, up, here string) {
			id := mustAdd(t, openBoard(t, up), "one", AddOpts{}).ID
			syncGoesOn(t, git, up)
			syncGoesOn(t, git, here)
			noteOn(t, up, id, "written upstream")
			syncGoesOn(t, git, up)
			unwritable(t, filepath.Join(here, DirName, "bodies"))
		}},
	} {
		for _, pullOnly := range []bool{false, true} {
			t.Run(tc.name+", "+syncAgain(pullOnly), func(t *testing.T) {
				t.Parallel()
				git, up, here := setupClones(t)
				tc.stop(t, git, up, here)
				a, err := Open(here)
				if err != nil { // the lost meta.json: a board opened before it went
					gittest.RunGit(t, git, here, "restore", ".")
					a = openBoard(t, here)
					tc.stop(t, git, up, here)
				}
				a.sleep = func(time.Duration) {}
				_, err = a.Sync(context.Background(), SyncOpts{PullOnly: pullOnly})
				fe := core.AsError(err)
				if fe == nil || fe.Kind != tc.kind {
					t.Fatalf("Sync = %v (%+v); want %s", err, fe, tc.kind)
				}
				named := syncToRerun.FindAllStringSubmatch(fe.Msg, -1)
				if len(named) == 0 {
					t.Errorf("the message names no sync to run again: %s", fe.Msg)
				}
				for _, m := range named {
					if m[1] != syncAgain(pullOnly) {
						t.Errorf("the message names %s as the sync to run again, want %s: %s", m[1], syncAgain(pullOnly), fe.Msg)
					}
				}
			})
		}
	}
}

// The standalone recipe without its `git init`: the code repository around the
// board ignores it, and a sync committed nothing and said nothing of it, at
// exit 0 with complete true, on a board whose commits are its only backup
// (t-rxzd). It says why now, and the step it names, typed as printed, makes the
// next sync commit the board. The result itself is what it was.
func TestSyncSaysThatGitIgnoresTheBoard(t *testing.T) {
	t.Parallel()
	for _, pullOnly := range []bool{false, true} {
		t.Run(syncAgain(pullOnly), func(t *testing.T) {
			t.Parallel()
			git := gittest.GitOrSkip(t)
			code := t.TempDir()
			gittest.RunGit(t, git, code, "init", "-q", "-b", "main")
			writeFile(t, filepath.Join(code, ".gitignore"), "my board/\n")
			gittest.RunGit(t, git, code, "add", "-A")
			gittest.RunGit(t, git, code, "commit", "-q", "-m", "code")
			board := filepath.Join(code, "my board")
			mustInitBoard(t, board)
			setStandalone(t, board)
			mustAdd(t, openStandalone(t, board), "in no commit", AddOpts{})

			a := openStandalone(t, board)
			p, err := a.Sync(context.Background(), SyncOpts{PullOnly: pullOnly})
			if err != nil || p.Committed || !p.LocalOnly || !p.Complete {
				t.Fatalf("Sync = %+v, %v; want nothing committed, at exit 0", p, err)
			}
			notes := strings.Join(a.TakeNotes(), "\n")
			step := "git -C " + core.ShellQuote(a.Dir) + " init"
			for _, want := range []string{"nothing of this board was committed", toplevel(t, code) + ", ignores it", "Run `git init` in the board's own directory (`" + step + "`)", "re-run " + syncAgain(pullOnly)} {
				if strings.Count(notes, want) != 1 {
					t.Errorf("the notes must say %q once:\n%s", want, notes)
				}
			}

			if out, err := typeStep(t, git, code, step); err != nil {
				t.Fatalf("%s: %v\n%s", step, err, out)
			}
			for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
				gittest.RunGit(t, git, a.Dir, "config", kv[0], kv[1])
			}
			a = openStandalone(t, board)
			p, err = a.Sync(context.Background(), SyncOpts{PullOnly: pullOnly})
			if err != nil || p.Committed == pullOnly || p.Complete == pullOnly || (p.Unpublished != nil) != pullOnly {
				t.Fatalf("Sync after the step = %+v, %v; want the board committed, or counted by --pull-only", p, err)
			}
			if notes := a.TakeNotes(); len(notes) != 0 {
				t.Errorf("the sync after the step still notes %q", notes)
			}
		})
	}
}

// A clean board that git tracks has nothing to commit either, and no note: nor
// has one beside which a user's own excludes name a file.
func TestSyncNotesNoIgnoredBoardWhereGitHoldsIt(t *testing.T) {
	t.Parallel()
	git, dir := standaloneRepo(t, true)
	writeFile(t, filepath.Join(dir, ".git", "info", "exclude"), "*.swp\n")
	writeFile(t, filepath.Join(dir, DirName, "bodies", ".t-aaaa.md.swp"), "x")
	a := openStandalone(t, dir)
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil || p.Committed || !p.Complete {
		t.Fatalf("Sync = %+v, %v; want nothing to commit", p, err)
	}
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Errorf("the sync notes %q; want nothing", notes)
	}
	if out := porcelain(t, git, dir); out != "" {
		t.Errorf("git status = %q", out)
	}
}
