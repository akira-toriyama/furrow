package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// killPull leaves clone as a sync that was killed right after git had stashed
// its uncommitted changes for the rebase onto origin/main: the record of the
// pull, the dead rebase with its autostash, and the files without the changes.
// It returns the autostash.
func killPull(t *testing.T, git, clone string) (autostash string) {
	t.Helper()
	gittest.RunGit(t, git, clone, "fetch", "-q")
	rev := func(name string) string { return strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", name)) }
	start := gitrepo.PullStart{Branch: "main", Head: rev("HEAD"), Onto: rev("origin/main"),
		Snapshot: strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create"))}
	if err := writePullRecord(filepath.Join(clone, DirName), start, time.Now()); err != nil {
		t.Fatal(err)
	}
	autostash = plantDeadRebase(t, git, clone)
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
	return autostash
}

// noteAt notes id in clone at that time, on record as the CLI's own write.
func noteAt(t *testing.T, clone string, at time.Time, id, text string) {
	t.Helper()
	a := boardAt(t, clone, at)
	if _, err := a.AddNote(id, text); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())
}

// killedPullClones is two clones in which B was killed in its pull (killPull)
// with a note on id uncommitted, which upstream has noted too. With others, B
// had changed notes.md as well, which is no file of the board.
func killedPullClones(t *testing.T, others bool) (git, cloneA, cloneB, id, autostash string) {
	t.Helper()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")
	// This checkout writes first, so upstream's stamp is the later one.
	noteAt(t, cloneB, t1, id, "from b")
	if others {
		writeFiles(t, cloneB, map[string]string{"notes.md": "base\nlocal edit\n"})
	}
	noteAt(t, cloneA, t2, id, "from a")
	syncBodies(t, cloneA)
	return git, cloneA, cloneB, id, killPull(t, git, cloneB)
}

func stashList(t *testing.T, git, clone string) []string {
	t.Helper()
	return strings.Fields(gittest.RunGit(t, git, clone, "stash", "list", "--format=%H"))
}

// syncNoting runs a sync that waits for nothing, and returns its notes too.
func syncNoting(t *testing.T, clone string, opts SyncOpts) (*SyncProgress, string, error) {
	t.Helper()
	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), opts)
	return p, strings.Join(a.TakeNotes(), "\n"), err
}

// A sync that finds the dead rebase of a killed pull stores its autostash, and
// then puts the files back from the pull's own snapshot. The entry is a second
// copy from that moment, and stayed: one output called it changes that are not
// all in the working tree, an entry to pop, and a copy to drop and not to pop,
// and every sync after it named the pop alone. The sync that has put the files
// back drops the entry, and says so; none after it has anything to say of the
// stash.
func TestSyncDropsTheStashEntryOfAKilledPullOnceItsFilesAreBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		opts   SyncOpts
		others bool
	}{
		{name: "the board's files alone"},
		{name: "and another file", others: true},
		{name: "the board's files alone, --pull-only", opts: SyncOpts{PullOnly: true}},
		{name: "and another file, --pull-only", opts: SyncOpts{PullOnly: true}, others: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, _, cloneB, id, autostash := killedPullClones(t, tc.others)

			p, notes, err := syncNoting(t, cloneB, tc.opts)
			if err != nil {
				t.Fatalf("Sync = %+v, %v", p, err)
			}
			if c := p.ClearedRebase; c == nil || c.Autostash != autostash || c.Stashed || len(p.PendingStash) != 0 {
				t.Errorf("cleared_rebase = %+v, pending_stash = %+v; want the rebase cleared, its autostash %s in no entry", p.ClearedRebase, p.PendingStash, autostash)
			}
			if p.Complete == tc.opts.PullOnly {
				t.Errorf("complete = %v; want it for the plain sync alone, which publishes: %+v", p.Complete, p)
			}
			if want := "the stash entry that held the same changes is dropped (commit " + autostash + ")"; !strings.Contains(notes, want) {
				t.Errorf("notes = %s\nwant: %s", notes, want)
			}
			for _, not := range []string{"stash pop", "stash drop", "stash@{", "not all in the working tree"} {
				if strings.Contains(notes, not) {
					t.Errorf("notes say %q of an entry that is gone: %s", not, notes)
				}
			}
			if left := stashList(t, git, cloneB); len(left) != 0 {
				t.Errorf("git stash list = %v; want it empty", left)
			}
			if body := bodyOf(t, cloneB, id); !strings.Contains(body, "from a") || !strings.Contains(body, "from b") {
				t.Errorf("body = %q; want both notes", body)
			}
			if got := readFile(t, cloneB, "notes.md"); tc.others && got != "base\nlocal edit\n" {
				t.Errorf("notes.md = %q; want this checkout's edit", got)
			}

			p, notes, err = syncNoting(t, cloneB, tc.opts)
			if err != nil || p.ClearedRebase != nil || len(p.PendingStash) != 0 || strings.Contains(notes, "stash") {
				t.Errorf("the next sync = %+v, %v, notes %q; want nothing of a rebase or the stash", p, err, notes)
			}
		})
	}
}

// The drop is in what the sync tells of the stash from the moment it is made,
// and not only once the pull has looked at the stash again: a sync that stops
// in between, here on a commit that a hook refuses, would send its error out
// beside a cleared_rebase that has the changes in the stash and a
// pending_stash that names the entry.
func TestSyncThatStopsRightAfterTheDropTellsOfNoEntry(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook is a shell script")
	}
	git, _, cloneB, _, autostash := killedPullClones(t, true)
	hook := filepath.Join(cloneB, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'not today' >&2\nexit 1\n"), 0o755); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}

	p, notes, err := syncNoting(t, cloneB, SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindGitFailed || p.Committed || p.Pulled {
		t.Fatalf("Sync = %+v, %v; want the commit refused, before any pull", p, err)
	}
	if c := p.ClearedRebase; c == nil || c.Autostash != autostash || c.Stashed || len(p.PendingStash) != 0 {
		t.Errorf("cleared_rebase = %+v, pending_stash = %+v; want the autostash %s in no entry", p.ClearedRebase, p.PendingStash, autostash)
	}
	if want := "is dropped (commit " + autostash + ")"; !strings.Contains(notes, want) || len(stashList(t, git, cloneB)) != 0 {
		t.Errorf("notes = %s\ngit stash list = %v\nwant the entry dropped, and the note to say %q", notes, stashList(t, git, cloneB), want)
	}
}

// What the files do not hold as the entry does keeps the entry, sync after
// sync: a file somebody wrote after the pull was killed, which is left as it
// is, and the executable bit of a file with no other change, which the files
// do not get back.
func TestSyncKeepsTheStashEntryOfAKilledPullThatIsNotAllBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// before changes B's files ahead of the kill, and after once it was killed.
		before, after func(t *testing.T, cloneB string)
		kept          string
	}{
		{name: "a file somebody wrote since", after: func(t *testing.T, cloneB string) {
			writeFiles(t, cloneB, map[string]string{"notes.md": "base\nwritten since\n"})
		}, kept: "is left as it is (notes.md)"},
		{name: "an executable bit", before: func(t *testing.T, cloneB string) {
			if runtime.GOOS == "windows" {
				t.Skip("no executable bit")
			}
			if err := os.Chmod(filepath.Join(cloneB, "run.sh"), 0o755); err != nil { //nolint:gosec // the bit is the change
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")
			seedTrackedFile(t, git, cloneA, cloneB, "run.sh", "#!/bin/sh\n")
			writeFiles(t, cloneB, map[string]string{"notes.md": "base\nlocal edit\n"})
			if tc.before != nil {
				tc.before(t, cloneB)
			}
			noteAt(t, cloneB, t1, id, "from b")
			noteAt(t, cloneA, t2, id, "from a")
			syncBodies(t, cloneA)
			autostash := killPull(t, git, cloneB)
			if tc.after != nil {
				tc.after(t, cloneB)
			}

			for _, which := range []string{"the sync that clears the rebase", "the next sync"} {
				p, notes, err := syncNoting(t, cloneB, SyncOpts{})
				if err != nil {
					t.Fatalf("%s = %+v, %v", which, p, err)
				}
				if len(p.PendingStash) != 1 || p.PendingStash[0].Commit != autostash || p.Complete {
					t.Errorf("%s: progress = %+v; want the entry %s named, and the sync not complete", which, p, autostash)
				}
				if c := p.ClearedRebase; which == "the sync that clears the rebase" && (c == nil || !c.Stashed) {
					t.Errorf("cleared_rebase = %+v; want its autostash an entry of the stash", c)
				}
				if strings.Contains(notes, "stash entr") || !strings.Contains(notes, tc.kept) {
					t.Errorf("%s: notes = %q; want no entry dropped, and %q", which, notes, tc.kept)
				}
				if left := stashList(t, git, cloneB); len(left) != 1 || left[0] != autostash {
					t.Errorf("%s: git stash list = %v; want the entry left, %s", which, left, autostash)
				}
				tc.kept = ""
			}
		})
	}
}

// The entry is whoever's that made it of the pull's changes: git's, for a `git
// rebase --quit` typed over the dead rebase, or that of a sync which cleared
// the rebase and was killed before it put the files back. The next furrow
// write that holds the board lock puts the files back, drops it and names its
// commit, since an entry somebody made by hand does not go in silence.
func TestTheNextWriterDropsTheStashEntryOfAKilledPull(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		byHand bool // `git rebase --quit`, and then a write that is no sync
	}{
		{name: "git stored it for a rebase --quit, and a write comes next", byHand: true},
		{name: "a sync stored it and was killed, and a sync comes next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, _, cloneB, id, autostash := killedPullClones(t, true)
			if tc.byHand {
				gittest.RunGit(t, git, cloneB, "rebase", "--quit")
			} else {
				gittest.RunGit(t, git, cloneB, "stash", "store", "-q", "-m", gitrepo.AutostashSubject, autostash)
				if err := os.RemoveAll(filepath.Join(cloneB, ".git", "rebase-merge")); err != nil {
					t.Fatal(err)
				}
			}
			if left := stashList(t, git, cloneB); len(left) != 1 || left[0] != autostash {
				t.Fatalf("git stash list = %v; want the autostash, %s", left, autostash)
			}

			var notes string
			if tc.byHand {
				w := openBoard(t, cloneB)
				unlock, err := w.LockBoard(context.Background())
				if err != nil {
					t.Fatalf("the next writer's lock: %v", err)
				}
				unlock()
				notes = strings.Join(w.TakeNotes(), "\n")
			} else {
				p, said, err := syncNoting(t, cloneB, SyncOpts{})
				if err != nil || p.ClearedRebase != nil || len(p.PendingStash) != 0 || !p.Complete {
					t.Fatalf("Sync = %+v, %v; want a whole sync, with nothing of a rebase or the stash", p, err)
				}
				notes = said
			}
			for _, want := range []string{"an earlier furrow sync stopped", "back as this checkout had them",
				"; the stash entry that held the same changes is dropped (commit " + autostash + ")"} {
				if !strings.Contains(notes, want) {
					t.Errorf("the note must carry %q: %s", want, notes)
				}
			}
			if left := stashList(t, git, cloneB); len(left) != 0 {
				t.Errorf("git stash list = %v; want it empty", left)
			}
			assertNoPullRecord(t, cloneB)
			if body := bodyOf(t, cloneB, id); !strings.Contains(body, "from b") {
				t.Errorf("body = %q; want this checkout's note", body)
			}
			if got := readFile(t, cloneB, "notes.md"); got != "base\nlocal edit\n" {
				t.Errorf("notes.md = %q; want this checkout's edit", got)
			}
		})
	}
}

// A rebase whose checkout fails part-way puts its autostash back, and stores it
// when it cannot. The sync that saw git fail puts the files back itself
// (endPull), and the entry git stored a moment before is then the copy it
// drops: in a note, since the failure is one a sync tries again after, and the
// error of the first try is nobody's to read.
func TestSyncDropsTheStashEntryGitStoredAsItsRebaseStopped(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the filter is a shell script")
	}
	for _, tc := range []struct {
		name     string
		released bool // the lock is let go during the wait
	}{
		{name: "the lock is let go", released: true},
		{name: "the lock stays"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, _, cloneB, noted, other := tornClones(t)
			// An edit by hand, which a plain sync leaves uncommitted and git stashes.
			body := DirName + "/bodies/" + other + ".md"
			writeFiles(t, cloneB, map[string]string{body: "# written here\n\nedited by hand\n"})
			// The lock stops the checkout once upstream's files are written, and the
			// filter then fails git's write of the autostash back, once.
			taken := plantLocks(t, cloneB, "post-index-change", DirName+"/bodies/"+noted+".md", "HEAD.lock")
			lock := filepath.Join(cloneB, ".git", "HEAD.lock")
			failed := failOnceAfter(t, git, cloneB, taken)

			b := openBoard(t, cloneB)
			b.sleep = func(time.Duration) {
				if tc.released {
					_ = os.Remove(lock)
				}
			}
			p, err := b.Sync(context.Background(), SyncOpts{})
			notes := strings.Join(b.TakeNotes(), "\n")
			if _, serr := os.Stat(failed); serr != nil {
				t.Fatalf("the filter never failed, so git put its autostash back itself: %v (Sync = %+v, %v)", serr, p, err)
			}
			if tc.released {
				if err != nil || !p.Pulled {
					t.Fatalf("Sync = %+v, %v; want it to pull at its next try", p, err)
				}
			} else if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncLockStale || !strings.Contains(fe.Msg, "back as this checkout had") {
				t.Fatalf("Sync = %+v, %v; want sync-lock-stale, with the files back", p, err)
			}
			for _, want := range []string{"this sync's pull stopped", "the stash entry that held the same changes is dropped (commit "} {
				if !strings.Contains(notes, want) {
					t.Errorf("the note must carry %q: %s", want, notes)
				}
			}
			if left := stashList(t, git, cloneB); len(left) != 0 || len(p.PendingStash) != 0 {
				t.Errorf("git stash list = %v, pending_stash = %+v; want no entry", left, p.PendingStash)
			}
			if got := readFile(t, cloneB, body); !strings.Contains(got, "edited by hand") {
				t.Errorf("the body = %q; want the edit in the working tree", got)
			}
			assertNoPullRecord(t, cloneB)
		})
	}
}

// failOnceAfter has git's first write of a *.md file fail once the file after
// is there: with plantLocks's flag, the write that puts the autostash back
// after the checkout has stopped.
func failOnceAfter(t *testing.T, git, clone, after string) (failed string) {
	t.Helper()
	failed = filepath.ToSlash(filepath.Join(clone, ".git", "failed"))
	smudge := filepath.Join(clone, ".git", "fail-once-after")
	script := "#!/bin/sh\nif [ -f '" + after + "' ] && [ ! -f '" + failed + "' ]; then : > '" + failed + "'; exit 1; fi\nexec cat\n"
	if err := os.WriteFile(smudge, []byte(script), 0o755); err != nil { //nolint:gosec // a filter must be executable
		t.Fatal(err)
	}
	writeFiles(t, clone, map[string]string{".git/info/attributes": "*.md filter=once\n"})
	for _, kv := range [][2]string{{"filter.once.smudge", "'" + filepath.ToSlash(smudge) + "'"}, {"filter.once.clean", "cat"}, {"filter.once.required", "true"}} {
		gittest.RunGit(t, git, clone, "config", kv[0], kv[1])
	}
	return failed
}
