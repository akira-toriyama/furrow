package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// killPull leaves clone as a sync that was killed right after git had stashed
// its uncommitted changes for the rebase onto origin/main: the record of the
// pull, the dead rebase with its autostash, and the files without the changes.
func killPull(t *testing.T, git, clone string) {
	t.Helper()
	gittest.RunGit(t, git, clone, "fetch", "-q")
	rev := func(name string) string { return strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", name)) }
	start := gitrepo.PullStart{Branch: "main", Head: rev("HEAD"), Onto: rev("origin/main"),
		Snapshot: strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create"))}
	if err := writePullRecord(filepath.Join(clone, DirName), start, time.Now()); err != nil {
		t.Fatal(err)
	}
	plantDeadRebase(t, git, clone)
	gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
}

// stashAfterSync runs a sync and returns the one entry it found in the stash,
// as the CLI reports it, and what the sync noted.
func stashAfterSync(t *testing.T, clone string, opts SyncOpts) (StashEntry, string) {
	t.Helper()
	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	p, err := a.Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync = %+v, %v", p, err)
	}
	a.MarkStashCopies(context.Background(), p)
	if len(p.PendingStash) != 1 || p.Complete {
		t.Fatalf("progress = %+v; want the one entry, and a sync that is not complete while it is there", p)
	}
	return p.PendingStash[0], strings.Join(a.TakeNotes(), "\n")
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

// A sync that clears a dead rebase keeps its autostash in the stash, and then
// puts the files back from the pull's own snapshot. The entry is a copy from
// there on: the sync that put them back and every one after it says so, for as
// long as this checkout has the changes, merged with upstream's or written on.
// One of them discarded here is in the entry alone, and it is no copy then.
func TestTheStashOfAKilledPullIsACopyWhileItsChangesAreHere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts SyncOpts
		// notes.md, which is no file of the board, has a change too.
		others bool
	}{
		{name: "the board's files alone"},
		{name: "and another file", others: true},
		{name: "the board's files alone, --pull-only", opts: SyncOpts{PullOnly: true}},
		{name: "and another file, --pull-only", opts: SyncOpts{PullOnly: true}, others: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")
			// This checkout writes first, so upstream's stamp is the later one.
			noteAt(t, cloneB, t1, id, "from b")
			if tc.others {
				writeFiles(t, cloneB, map[string]string{"notes.md": "base\nlocal edit\n"})
			}
			noteAt(t, cloneA, t2, id, "from a")
			syncBodies(t, cloneA)
			killPull(t, git, cloneB)

			entry, notes := stashAfterSync(t, cloneB, tc.opts)
			if !entry.Copy {
				t.Errorf("entry = %+v; want a copy, as the sync put its files back", entry)
			}
			drop := "`git -C " + gitTop(t, git, cloneB) + " stash drop 'stash@{0}'`"
			if !strings.Contains(notes, "is a copy to drop ("+drop+"), not to pop") {
				t.Errorf("notes = %s\nwant the entry named as a copy, with %s", notes, drop)
			}
			body := bodyOf(t, cloneB, id)
			if !strings.Contains(body, "from a") || !strings.Contains(body, "from b") {
				t.Fatalf("body = %q; want both notes", body)
			}
			if entry, _ := stashAfterSync(t, cloneB, tc.opts); !entry.Copy {
				t.Errorf("the next sync: entry = %+v; want a copy still", entry)
			}
			noteAt(t, cloneB, t2.Add(time.Hour), id, "more from b")
			if tc.others {
				writeFiles(t, cloneB, map[string]string{"notes.md": "base\nlocal edit\nand more\n"})
			}
			if entry, _ := stashAfterSync(t, cloneB, tc.opts); !entry.Copy {
				t.Errorf("after more was written: entry = %+v; want a copy still", entry)
			}
			if tc.others {
				gittest.RunGit(t, git, cloneB, "checkout", "HEAD", "--", "notes.md")
				if entry, _ := stashAfterSync(t, cloneB, tc.opts); entry.Copy {
					t.Errorf("with the change of notes.md discarded: entry = %+v; want no copy", entry)
				}
			}
			gittest.RunGit(t, git, cloneB, "stash", "drop", "-q", "stash@{0}")
			p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
			if err != nil || !p.Complete {
				t.Errorf("with the entry dropped: Sync = %+v, %v; want it complete", p, err)
			}
		})
	}
}

// gitTop is the toplevel as git prints it: a temporary directory can be behind
// a link.
func gitTop(t *testing.T, git, clone string) string {
	t.Helper()
	return strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "--show-toplevel"))
}

// What makes an entry a copy, change by change. base is what notes.md held when
// it was stashed and stashed what the entry has, "" for no file; now is what
// the checkout has, committed or not.
func TestStashCopyIsNeverClaimedForAChangeThatIsNotHere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		base, stashed, now string
		commit             []string // what notes.md held in the commits since, in order
		staged             string   // the version the entry has of it in the index, when another
		mode               bool     // the entry makes the file executable
		want               bool
	}{
		{name: "as it was stashed", base: "a\n", stashed: "a\nb\n", now: "a\nb\n", want: true},
		{name: "not here", base: "a\n", stashed: "a\nb\n", now: "a\n"},
		{name: "another change in its place", base: "a\nb\n", stashed: "a\nmine\n", now: "a\ntheirs\n"},
		{name: "merged with another", base: "a\nb\nc\nd\ne\n", stashed: "a\nb\nc\nd\nmine\n", now: "theirs\nb\nc\nd\nmine\n", want: true},
		{name: "written on", base: "a\n", stashed: "a\nb\n", now: "a\nb\nc\n", want: true},
		{name: "committed, and replaced since", base: "a\n", stashed: "b\n", commit: []string{"b\n", "c\n"}, now: "c\n", want: true},
		{name: "back to what an older commit had", base: "b\n", stashed: "a\n", now: "b\n"},
		{name: "a file it added", stashed: "new\n", now: "new\n", want: true},
		{name: "a file it added, not here", stashed: "new\n"},
		{name: "a file it removed", base: "a\n", want: true},
		{name: "a file it removed, still here", base: "a\n", now: "a\n"},
		{name: "a line it removed", base: "a\nb\n", stashed: "a\n", now: "a\n", want: true},
		{name: "a line it removed, still here beside a new one", base: "a\nb\n", stashed: "a\n", now: "a\nb\nc\n"},
		{name: "a line it wrote, here in another place", base: "# a\nx\n# b\ny\n", stashed: "# a\nx\nnew\n# b\ny\n", now: "# a\nx\n# b\ny\nnew\n"},
		{name: "a line it wrote, with the one before it gone since", base: "# a\nx\n# b\n", stashed: "# a\nx\nnew\n# b\n", now: "# a\nnew\n# b\n", want: true},
		{name: "lines it put in another order, not here", base: "a\nb\nc\n", stashed: "c\na\nb\n", now: "a\nb\nc\n"},
		{name: "a version that was staged alone", base: "a\n", staged: "staged\n", stashed: "a\nb\n", now: "a\nb\n"},
		{name: "a staged part of what is here", base: "a\n", staged: "a\nb\n", stashed: "a\nb\nc\n", now: "a\nb\nc\n", want: true},
		{name: "a mode, not here", base: "a\n", stashed: "a\n", now: "a\n", mode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git := gittest.GitOrSkip(t)
			clone := t.TempDir()
			gittest.RunGit(t, git, clone, "init", "-q", "-b", "main")
			file := filepath.Join(clone, "notes.md")
			hold := func(text string) {
				t.Helper()
				if text == "" {
					_ = os.Remove(file)
				} else {
					writeFiles(t, clone, map[string]string{"notes.md": text})
				}
			}
			commit := func(text string) {
				t.Helper()
				hold(text)
				gittest.RunGit(t, git, clone, "add", "-A")
				gittest.RunGit(t, git, clone, "commit", "-q", "--allow-empty", "-m", "notes")
			}
			commit("a\n") // the older commit
			commit(tc.base)
			if tc.staged != "" {
				hold(tc.staged)
				gittest.RunGit(t, git, clone, "add", "-A")
			}
			hold(tc.stashed)
			if tc.base == "" {
				gittest.RunGit(t, git, clone, "add", "-A")
			}
			if tc.mode {
				if err := os.Chmod(file, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			entry := strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create"))
			if entry == "" {
				t.Skip("git sees no change to stash here")
			}
			gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
			for _, text := range tc.commit {
				commit(text)
			}
			hold(tc.now)
			if tc.base == "" && tc.now != "" {
				gittest.RunGit(t, git, clone, "add", "-A")
			}

			if got := isCopy(t, clone, entry); got != tc.want {
				t.Errorf("hasStashed = %v, want %v", got, tc.want)
			}
		})
	}
}

// notesRepo is a repository with notes.md in one commit, and what writes the
// file, commits it, and makes a stash entry of it and resets.
func notesRepo(t *testing.T, base string) (git, clone string, hold, commit func(text string), stash func(text string) string) {
	t.Helper()
	return fileRepo(t, "notes.md", base)
}

// fileRepo is notesRepo for a file of another name.
func fileRepo(t *testing.T, name, base string) (git, clone string, hold, commit func(text string), stash func(text string) string) {
	t.Helper()
	git, clone = gittest.GitOrSkip(t), t.TempDir()
	gittest.RunGit(t, git, clone, "init", "-q", "-b", "main")
	hold = func(text string) {
		t.Helper()
		writeFiles(t, clone, map[string]string{name: text})
	}
	commit = func(text string) {
		t.Helper()
		hold(text)
		gittest.RunGit(t, git, clone, "add", "-A")
		gittest.RunGit(t, git, clone, "commit", "-q", "-m", "notes")
	}
	stash = func(text string) string {
		t.Helper()
		hold(text)
		entry := strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create"))
		gittest.RunGit(t, git, clone, "reset", "-q", "--hard")
		return entry
	}
	commit(base)
	return git, clone, hold, commit, stash
}

func isCopy(t *testing.T, clone, entry string) bool {
	t.Helper()
	r, err := gitrepo.Open(context.Background(), clone)
	if err != nil {
		t.Fatal(err)
	}
	return hasStashed(context.Background(), r, entry)
}

// The entry takes back what a local commit did, and that commit was rebased
// since. Upstream's commit took the file away from what the entry puts it back
// to, which is not to have it.
func TestAStashedRevertOfARebasedCommitIsNotHere(t *testing.T) {
	t.Parallel()
	git, clone, _, commit, stash := notesRepo(t, "top\n1\n2\n3\nend\n")
	gittest.RunGit(t, git, clone, "branch", "up")
	commit("top\n1\n2\n3\nmine\n")
	entry := stash("top\n1\n2\n3\nend\n")
	gittest.RunGit(t, git, clone, "switch", "-q", "up")
	commit("theirs\n1\n2\n3\nend\n")
	gittest.RunGit(t, git, clone, "switch", "-q", "main")
	gittest.RunGit(t, git, clone, "rebase", "-q", "up")
	if isCopy(t, clone, entry) {
		t.Error("the commit the entry takes back is on the branch, and the entry is called a copy")
	}
}

// The entry takes the file back to a text an older commit had written, and a
// commit HEAD has got since wrote that text too: the older commit of the
// branch, which the rebase made again, or one of upstream's. That is not the
// entry's change: the file is as the newest commit of the branch left it.
func TestAStashedReturnToATextACommitWroteIsNotHere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		base         string
		mine, theirs []string // what the branch and upstream committed since base
		entry        string
	}{
		{name: "an older commit of the branch, with the newest taken back",
			base: "top\n", mine: []string{"top\nfirst\n", "top\nfirst\nsecond\n"}, entry: "top\nfirst\n"},
		{name: "an older commit of the branch, done over after the newest took it back",
			base: "top\n", mine: []string{"top\nfirst\n", "top\n"}, entry: "top\nfirst\n"},
		{name: "upstream, which took the file away from the text and back",
			base: "top\nend\n", mine: []string{"top\nmine\n"}, theirs: []string{"theirs\nend\n", "top\nend\n"}, entry: "top\nend\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, clone, _, commit, stash := notesRepo(t, tc.base)
			gittest.RunGit(t, git, clone, "branch", "up")
			for _, text := range tc.mine {
				commit(text)
			}
			entry := stash(tc.entry)
			gittest.RunGit(t, git, clone, "switch", "-q", "up")
			gittest.RunGit(t, git, clone, "commit", "-q", "--allow-empty", "-m", "theirs")
			for _, text := range tc.theirs {
				commit(text)
			}
			gittest.RunGit(t, git, clone, "switch", "-q", "main")
			gittest.RunGit(t, git, clone, "rebase", "-q", "up")
			if isCopy(t, clone, entry) {
				t.Errorf("notes.md holds %q, and the entry, which has %q, is called a copy", tc.mine[len(tc.mine)-1], tc.entry)
			}
		})
	}
}

// The conflict of an entry git could not re-apply has its lines, between the
// markers, and the steps out of it name the entry: it is a copy once they are
// done, and not before. The second name is one git quotes where a diff lists
// the unmerged files.
func TestAStashInAnUnresolvedConflictIsNoCopyYet(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"notes.md", `no"tes.md`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, hold, commit, stash := fileRepo(t, name, "a\nb\nc\n")
			entry := stash("a\nmine\nc\n")
			commit("a\ntheirs\nc\n")
			apply := exec.Command(git, "stash", "apply", "-q", entry)
			apply.Dir = clone
			if out, err := apply.CombinedOutput(); err == nil {
				t.Fatalf("git stash apply went through: %s; want a conflict", out)
			}
			if isCopy(t, clone, entry) {
				t.Error("the file is unmerged, and the entry is called a copy")
			}
			hold("a\ntheirs\nmine\nc\n")
			gittest.RunGit(t, git, clone, "add", "-A")
			if !isCopy(t, clone, entry) {
				t.Error("the conflict is resolved with both lines, and the entry is called no copy")
			}
		})
	}
}

// A shard the entry has, which this checkout merged field by field with a
// later write of upstream's: as text the two stamps would be a conflict.
func TestAStashedShardMergedWithUpstreamsIsHere(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	if _, err := boardAt(t, cloneB, t1).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	entry := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "stash", "create"))
	if _, err := boardAt(t, cloneA, t2).Done(id); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil {
		t.Fatal(err)
	}
	r, err := gitrepo.Open(context.Background(), filepath.Join(cloneB, DirName))
	if err != nil {
		t.Fatal(err)
	}
	if !hasStashed(context.Background(), r, entry) {
		t.Errorf("the tick is on the board, and the entry that has it is called no copy:\n%s", shardBytes(t, cloneB, id))
	}
	if _, err := boardAt(t, cloneB, t2.Add(time.Hour)).Check(id, 0, false); err != nil {
		t.Fatal(err)
	}
	if hasStashed(context.Background(), r, entry) {
		t.Error("the tick was taken back, and the entry that has it is called a copy")
	}
}
