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
	if got, err := os.ReadFile(journalOf(cloneA)); err != nil || strings.TrimSpace(string(got)) != t1.ID {
		t.Errorf("the journal in the store must list the body: %q, %v", got, err)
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
// leaves the id recorded, and a recorded id is what makes a later plain sync
// commit that body again — a hand edit of it included. The sync says so, and
// the next one that can write the journal clears it.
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
	if len(notes) != 1 || !strings.Contains(notes[0], "could not drop 1 published id(s) ("+t1.ID+")") || !strings.Contains(notes[0], local) {
		t.Errorf("the sync must say which id stays recorded and where, got %q", notes)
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
