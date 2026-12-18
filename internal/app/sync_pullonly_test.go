package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// A clone that only reads the board: its remote takes no push, which is what
// a read-only deploy key is. A plain sync has nothing to send and still runs
// `git push`, so it fails there; a pull-only sync never runs it.
func TestSyncPullOnlyNeedsNoPush(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	// The push URL names no repository: the fetch still reads origin, and any
	// push fails.
	gittest.RunGit(t, git, cloneB, "remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "takes-no-push"))

	// Positive control: this clone cannot push, and a plain sync with nothing
	// to send finds that out.
	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err == nil || !p.Pulled || p.Pushed || p.Complete {
		t.Fatalf("a plain sync on a clone that cannot push: err = %v, progress %+v; want the push to fail after the pull", err, p)
	}

	a := openBoard(t, cloneA)
	task, err := a.Add("from A", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("A sync: %v", err)
	}

	p, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil {
		t.Fatalf("pull-only sync: %v (progress %+v)", err, p)
	}
	if p.Committed || !p.Pulled || p.Pushed || p.Conflict || !p.Complete || p.Unpublished != nil {
		t.Errorf("progress = %+v (unpublished %+v); want pulled and complete, nothing committed, pushed or unpublished", p, p.Unpublished)
	}
	if len(p.Incoming) != 1 || p.Incoming[0].ID != task.ID {
		t.Errorf("incoming = %+v; want A's task, as a plain sync reports it", p.Incoming)
	}
	if _, _, err := openBoard(t, cloneB).Get(task.ID); err != nil {
		t.Errorf("B must see A's task after a pull-only sync: %v", err)
	}
}

// A pull-only sync in a checkout that holds work of its own: the commit is
// replayed onto upstream and the uncommitted write put back, neither is
// published, and the progress counts both instead of reading as complete.
func TestSyncPullOnlyLeavesLocalWorkAndCountsIt(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)

	// B: one commit the remote lacks, and one write not committed at all.
	committed, err := openBoard(t, cloneB).Add("committed on B", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "local")
	dirty, err := openBoard(t, cloneB).Add("dirty on B", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	status := func() []string {
		return strings.Fields(strings.ReplaceAll(gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall", "--", DirName), "?? ", ""))
	}
	dirtyFiles := status()
	if len(dirtyFiles) == 0 {
		t.Fatal("the uncommitted add left no dirty file to count")
	}

	// A publishes, so B's pull has something to replay its commit onto.
	a := openBoard(t, cloneA)
	fromA, err := a.Add("from A", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("A sync: %v", err)
	}
	published := gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD")

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil {
		t.Fatalf("pull-only sync: %v (progress %+v)", err, p)
	}
	if p.Committed || !p.Pulled || p.Pushed || p.Complete {
		t.Errorf("progress = %+v; want pulled, and nothing committed, pushed or complete", p)
	}
	if u := p.Unpublished; u == nil || u.Commits != 1 || u.Files != len(dirtyFiles) {
		t.Errorf("unpublished = %+v; want 1 commit and %d file(s) (%v)", u, len(dirtyFiles), dirtyFiles)
	}
	if got := status(); strings.Join(got, " ") != strings.Join(dirtyFiles, " ") {
		t.Errorf("dirty files after the pull = %v; want them put back as they were, %v", got, dirtyFiles)
	}
	b := openBoard(t, cloneB)
	for _, id := range []string{committed.ID, dirty.ID, fromA.ID} {
		if _, _, err := b.Get(id); err != nil {
			t.Errorf("B must hold %s after a pull-only sync: %v", id, err)
		}
	}
	if remote := strings.Fields(gittest.RunGit(t, git, cloneB, "ls-remote", "origin", "refs/heads/main")); len(remote) == 0 || remote[0] != strings.TrimSpace(published) {
		t.Errorf("origin's main = %v; want it where A left it (%s) — a pull-only sync publishes nothing", remote, published)
	}

	// The plain sync the count points at publishes both.
	p, err = b.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("plain sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pushed || !p.Complete || p.Unpublished != nil {
		t.Errorf("progress = %+v (unpublished %+v); want committed, pushed, complete", p, p.Unpublished)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil {
		t.Fatalf("A pull-only sync: %v", err)
	}
	for _, id := range []string{committed.ID, dirty.ID} {
		if _, _, err := openBoard(t, cloneA).Get(id); err != nil {
			t.Errorf("A must see %s once B's plain sync published it: %v", id, err)
		}
	}
}
