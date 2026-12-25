package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// journalOf is where a checkout keeps its touched-bodies journal.
func journalOf(clone string) string {
	return filepath.Join(clone, ".furrow", ".local", "touched-bodies")
}

// noteBody is one furrow process that writes a body and ends: the note, then
// the journal the CLI's post-run writes. It returns the notes the process
// queued.
func noteBody(t *testing.T, clone, id, text string) []string {
	t.Helper()
	a := openBoard(t, clone)
	if _, err := a.AddNote(id, text); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())
	return a.TakeNotes()
}

// A sandbox that lets furrow write the board and nothing else of its
// repository is the layout this pins: the journal lived in the checkout's git
// directory, the write there failed without a word, and a plain sync left the
// body uncommitted (measured 2026-12-20 on a board whose .furrow/ was the only
// writable part of its checkout). The git directory is read-only for the
// writing process here, and writable again for the sync, which commits. The
// journal is in the store, and git reports no file of it.
func TestPlainSyncPublishesABodyWrittenWhileTheGitDirWasReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)

	a := openBoard(t, cloneA)
	t1, err := a.Add("written in a sandbox", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	gitDir := filepath.Join(cloneA, ".git")
	if err := os.Chmod(gitDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gitDir, 0o755) })
	if notes := noteBody(t, cloneA, t1.ID, "result: measured, 3 of 3"); len(notes) != 0 {
		t.Errorf("a recorded body write has nothing to say, got notes: %q", notes)
	}
	if err := os.Chmod(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	blob := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "hash-object", ".furrow/bodies/"+t1.ID+".md"))
	if got, err := os.ReadFile(journalOf(cloneA)); err != nil || string(got) != t1.ID+" "+blob+"\n" {
		t.Errorf("the journal in the store must list the body and the blob of what was written (%s): %q, %v", blob, got, err)
	}
	if status := gittest.RunGit(t, git, cloneA, "status", "--porcelain", "-uall"); strings.Contains(status, ".local") {
		t.Errorf("git must report no file of the journal, got:\n%s", status)
	}

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("plain sync: %v", err)
	}
	if !slices.Contains(p.CommittedBodies, t1.ID) || len(p.PendingBodies) != 0 || len(p.ForeignFiles) != 0 {
		t.Errorf("a plain sync must commit the body furrow wrote and call nothing foreign: committed=%v pending=%v foreign=%v",
			p.CommittedBodies, p.PendingBodies, p.ForeignFiles)
	}
	if _, err := os.Stat(journalOf(cloneA)); !os.IsNotExist(err) {
		t.Errorf("a published body leaves the journal, and an empty journal is no file: %v", err)
	}
	if status := gittest.RunGit(t, git, cloneA, "status", "--porcelain", "-uall"); status != "" {
		t.Errorf("the checkout must be clean after the sync, got:\n%s", status)
	}
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	remote, err := os.ReadFile(filepath.Join(cloneB, ".furrow", "bodies", t1.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(remote), "3 of 3") {
		t.Errorf("the other clone must read the note, got:\n%s", remote)
	}
	if _, err := os.Stat(filepath.Join(cloneB, ".furrow", ".local")); !os.IsNotExist(err) {
		t.Errorf("the journal's directory is the writing checkout's alone and must not reach another clone: %v", err)
	}
}

// A body write that cannot be recorded used to be lost in silence. It is the
// old behavior still — the body pends and sync says so — but the writing
// process now names the ids, the command that publishes them and the
// directory furrow has to be able to write.
func TestBodyWriteThatCannotBeRecordedSaysSo(t *testing.T) {
	t.Parallel()
	_, cloneA, _ := setupClones(t)

	a := openBoard(t, cloneA)
	t1, err := a.Add("unrecorded", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	// A file where the journal's directory belongs: nothing can be created
	// under it, whoever runs the test.
	local := filepath.Join(cloneA, ".furrow", ".local")
	if err := os.RemoveAll(local); err != nil { // the sync left its pull mark there
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	notes := noteBody(t, cloneA, t1.ID, "progress nobody recorded")
	if len(notes) != 1 {
		t.Fatalf("one note for the one failed record, got %q", notes)
	}
	for _, want := range []string{
		"could not record 1 body write(s) (" + t1.ID + ")",
		"`furrow sync --include-body " + t1.ID + "`",
		local,
	} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the note must carry %q, got:\n%s", want, notes[0])
		}
	}

	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("plain sync: %v", err)
	}
	if !slices.Contains(p.PendingBodies, t1.ID) || slices.Contains(p.CommittedBodies, t1.ID) {
		t.Errorf("an unrecorded body stays pending: committed=%v pending=%v", p.CommittedBodies, p.PendingBodies)
	}
}

// A sync that commits a journaled body and then cannot rewrite the journal
// leaves the id recorded. The sync says so, and the next one that can write
// the journal clears it.
func TestSyncSaysWhenItCannotClearAPublishedBodyFromTheJournal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	t.Parallel()
	_, cloneA, _ := setupClones(t)

	a := openBoard(t, cloneA)
	t1, err := a.Add("published, still recorded", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	noteBody(t, cloneA, t1.ID, "a note the sync will publish")

	local := filepath.Dir(journalOf(cloneA))
	if err := os.Chmod(local, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(local, 0o755) })

	s := openBoard(t, cloneA)
	p, err := s.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("plain sync: %v", err)
	}
	if !slices.Contains(p.CommittedBodies, t1.ID) {
		t.Fatalf("the journaled body must be committed: %+v", p)
	}
	notes := s.TakeNotes()
	if len(notes) != 2 || !strings.Contains(notes[0], "could not drop 1 published id(s) ("+t1.ID+")") || !strings.Contains(notes[0], local) {
		t.Errorf("the sync must say which id stays recorded and where, got %q", notes)
	}
	// The pull's mark for this checkout's reads is kept in that directory too.
	if len(notes) == 2 && !strings.Contains(notes[1], "could not mark this sync's pull") {
		t.Errorf("the second note must be the pull mark's, got %q", notes[1])
	}
	if _, err := os.Stat(journalOf(cloneA)); err != nil {
		t.Errorf("the journal could not be rewritten, so it is still there: %v", err)
	}

	if err := os.Chmod(local, 0o755); err != nil {
		t.Fatal(err)
	}
	c := openBoard(t, cloneA)
	if _, err := c.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if notes := c.TakeNotes(); len(notes) != 0 {
		t.Errorf("a journal that can be written again clears without a word, got %q", notes)
	}
	if _, err := os.Stat(journalOf(cloneA)); !os.IsNotExist(err) {
		t.Errorf("the published id must leave the journal: %v", err)
	}
}

// A body furrow wrote stayed in the journal when somebody committed it by
// hand, since only a sync cleared the journal: the next plain sync then
// committed and pushed whatever had been typed into that body since, a
// co-located operator's unfinished text included (t-b8c8). The record names the
// text furrow wrote, and is over once a commit holds that text.
func TestPlainSyncLeavesAHandEditOfABodyThatWasCommittedByHand(t *testing.T) {
	t.Parallel()
	const wip = "HAND WIP\n"
	appendWIP := func(t *testing.T, clone, id string) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(clone, ".furrow", "bodies", id+".md"), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(wip); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		// write is what happens between furrow's write of the body and the sync.
		write     func(t *testing.T, git, clone, id string)
		published bool // the sync commits the body
		remote    int  // the hand edits the other clone then reads
	}{
		{name: "a hand commit, then a hand edit", write: func(t *testing.T, git, clone, id string) {
			noteBody(t, clone, id, "from furrow")
			gittest.RunGit(t, git, clone, "commit", "-qam", "by hand")
			appendWIP(t, clone, id)
		}},
		{name: "two hand commits, then a hand edit", write: func(t *testing.T, git, clone, id string) {
			noteBody(t, clone, id, "from furrow")
			gittest.RunGit(t, git, clone, "commit", "-qam", "by hand")
			appendWIP(t, clone, id)
			gittest.RunGit(t, git, clone, "commit", "-qam", "by hand again")
			appendWIP(t, clone, id)
		}, remote: 1},
		{name: "a hand edit over a write nothing has committed", write: func(t *testing.T, _, clone, id string) {
			noteBody(t, clone, id, "from furrow")
			appendWIP(t, clone, id)
		}, published: true, remote: 1},
		{name: "a write of a text the body had before", write: func(t *testing.T, git, clone, id string) {
			before, err := os.ReadFile(filepath.Join(clone, ".furrow", "bodies", id+".md"))
			if err != nil {
				t.Fatal(err)
			}
			appendWIP(t, clone, id)
			gittest.RunGit(t, git, clone, "commit", "-qam", "by hand")
			a := openBoard(t, clone)
			if _, _, err := a.SetBody(id, string(before), nil); err != nil {
				t.Fatal(err)
			}
			a.JournalTouchedBodies(context.Background())
		}, published: true},
		{name: "a record an older furrow wrote", write: func(t *testing.T, git, clone, id string) {
			noteBody(t, clone, id, "from furrow")
			if err := os.WriteFile(journalOf(clone), []byte(id+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			appendWIP(t, clone, id)
		}, published: true, remote: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			a := openBoard(t, cloneA)
			t1, err := a.Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
				t.Fatalf("initial sync: %v", err)
			}
			tc.write(t, git, cloneA, t1.ID)

			p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
			if err != nil {
				t.Fatalf("plain sync: %v", err)
			}
			if slices.Contains(p.CommittedBodies, t1.ID) != tc.published || slices.Contains(p.PendingBodies, t1.ID) == tc.published {
				t.Errorf("committed=%v pending=%v; want the body published: %v", p.CommittedBodies, p.PendingBodies, tc.published)
			}
			gittest.RunGit(t, git, cloneB, "pull", "-q")
			remote, err := os.ReadFile(filepath.Join(cloneB, ".furrow", "bodies", t1.ID+".md"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(string(remote), wip); got != tc.remote {
				t.Errorf("the other clone reads %d hand edit(s), want %d:\n%s", got, tc.remote, remote)
			}
			if _, err := os.Stat(journalOf(cloneA)); !os.IsNotExist(err) {
				t.Errorf("the record is over either way, and an empty journal is no file: %v", err)
			}
			// The edit left behind is a hand edit like any other from here on.
			if !tc.published {
				again, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{})
				if err != nil || !slices.Contains(again.PendingBodies, t1.ID) || again.Committed {
					t.Errorf("a second sync = %+v, %v; want the edit still pending and nothing committed", again, err)
				}
			}
		})
	}
}
