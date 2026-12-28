package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"

	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// A directory whose name the disk holds decomposed (NFD: Finder writes
// "プロジェクト" so) is printed precomposed (NFC) by a git with
// core.precomposeUnicode, the macOS default. Sync spelled the board's pathspec
// as it was given the board, which prefixed none of git's paths: every file of
// the board was foreign, nothing was committed, and sync said pushed (t-re4r).
// Where git does not precompose (Linux, Windows) the two spellings are one and
// this passes either way; it bites on macOS.
func TestSyncPublishesABoardUnderADecomposedName(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	name := norm.NFD.String("プロジェクト")
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	clone := func() string {
		dir := filepath.Join(t.TempDir(), "c")
		gittest.RunGit(t, git, filepath.Dir(dir), "clone", "-q", origin, dir)
		gittest.RunGit(t, git, dir, "config", "user.name", "t")
		gittest.RunGit(t, git, dir, "config", "user.email", "t@e")
		return dir
	}
	cloneA := clone()
	if err := os.Mkdir(filepath.Join(cloneA, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(filepath.Join(cloneA, name)); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "board")
	gittest.RunGit(t, git, cloneA, "push", "-q", "-u", "origin", "main")
	cloneB := clone()

	a := openBoard(t, filepath.Join(cloneA, name))
	task, err := a.Add("from A", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pushed || len(p.ForeignFiles) != 0 {
		t.Fatalf("progress = %+v; want committed and pushed, nothing foreign", p)
	}
	if st := statusPorcelain(t, git, cloneA); st != "" {
		t.Errorf("the board must be clean after the sync:\n%s", st)
	}
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	if _, _, err := openBoard(t, filepath.Join(cloneB, name)).Get(task.ID); err != nil {
		t.Errorf("the other clone must have the task after a pull: %v", err)
	}
}

// The other way round: the repository's own directory is held decomposed and
// the board is reached by the precomposed spelling, which is what a typed path
// is. git printed the toplevel as the disk holds it, the board's path was not
// under it as a string, and sync failed while autocommit committed nothing
// (t-re4r). Only a disk that takes both spellings for one name can be reached
// so, and elsewhere this is skipped.
func TestSyncReachesARepoByAnotherSpellingOfItsName(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	parent := t.TempDir()
	repo := filepath.Join(parent, norm.NFD.String("é"))
	typed := filepath.Join(parent, norm.NFC.String("é"))
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if held, err := os.Stat(repo); err != nil {
		t.Fatal(err)
	} else if other, err := os.Stat(typed); err != nil || !os.SameFile(held, other) {
		t.Skip("this disk holds the two spellings as two names")
	}
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	gittest.RunGit(t, git, repo, "init", "-q", "-b", "main")
	gittest.RunGit(t, git, repo, "config", "user.name", "t")
	gittest.RunGit(t, git, repo, "config", "user.email", "t@e")
	if _, err := Init(repo); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, repo, "add", "-A")
	gittest.RunGit(t, git, repo, "commit", "-q", "-m", "board")
	gittest.RunGit(t, git, repo, "remote", "add", "origin", origin)
	gittest.RunGit(t, git, repo, "push", "-q", "-u", "origin", "main")

	a := openAC(t, typed)
	first, err := a.Add("autocommitted", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if res := a.AutoCommitFlush(context.Background(), "add", []string{first.ID}, nil); !res.Committed {
		t.Errorf("autocommit must commit the add: %+v", res)
	}
	b := openBoard(t, typed)
	if _, err := b.Add("synced", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := b.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pushed || len(p.ForeignFiles) != 0 {
		t.Fatalf("progress = %+v; want committed and pushed, nothing foreign", p)
	}
	if st := statusPorcelain(t, git, repo); st != "" {
		t.Errorf("the board must be clean after the sync:\n%s", st)
	}
}

// A writer killed between writing its staging file and renaming it over its
// target leaves a .tmp-<n> in the store (4 of 210 syncs killed with -9,
// t-v565). Sync called it foreign on every run after and told the operator to
// delete it. Under the board lock, which sync holds while it commits, no other
// furrow is midway, so the file is no one's: sync removes it and names nothing.
func TestSyncRemovesAStagingFileAKilledWriterLeft(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	if _, err := a.Add("task one", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	staged := []string{".furrow/tasks/.tmp-2894123012", ".furrow/bodies/.tmp-7", ".furrow/.tmp-31"}
	for _, f := range staged {
		if err := os.WriteFile(filepath.Join(cloneA, f), []byte(`{"half":`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Add("task two", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v (progress %+v)", err, p)
	}
	if !p.Committed || !p.Pushed || len(p.ForeignFiles) != 0 {
		t.Fatalf("progress = %+v; want committed and pushed, nothing foreign", p)
	}
	for _, f := range staged {
		if _, err := os.Lstat(filepath.Join(cloneA, f)); !os.IsNotExist(err) {
			t.Errorf("%s must be gone after the sync (err %v)", f, err)
		}
	}
	if st := statusPorcelain(t, git, cloneA); st != "" {
		t.Errorf("the board must be clean after the sync:\n%s", st)
	}
}

// Without the board lock a staging file may be a live writer's, so autocommit
// leaves it where it is — and still never calls it foreign. With the lock it
// is removed, as sync removes it.
func TestAutoCommitRemovesStagingOnlyUnderTheLock(t *testing.T) {
	t.Parallel()
	_, dir := setupACBoard(t)
	staged := filepath.Join(dir, ".furrow", "tasks", ".tmp-12")
	write := func() {
		if err := os.WriteFile(staged, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	a := openAC(t, dir)
	if _, err := a.Add("unlocked", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	res := a.AutoCommitFlush(context.Background(), "add", nil, nil)
	if !res.Committed {
		t.Fatalf("autocommit must commit the add: %+v", res)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "foreign") {
			t.Errorf("a staging file is not foreign: %q", w)
		}
	}
	if _, err := os.Lstat(staged); err != nil {
		t.Errorf("without the lock the staging file must stay: %v", err)
	}

	b := openAC(t, dir)
	unlock, err := b.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := b.Add("locked", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if res := b.AutoCommitFlush(context.Background(), "add", nil, nil); !res.Committed || len(res.Warnings) != 0 {
		t.Errorf("autocommit = %+v; want committed, no warning", res)
	}
	if _, err := os.Lstat(staged); !os.IsNotExist(err) {
		t.Errorf("under the lock the staging file must be removed (err %v)", err)
	}
}

// What counts as furrow's own staging file: os.CreateTemp's name, in a
// directory the store writes into, untracked. A look-alike elsewhere, or one
// git already tracks, is foreign as before.
func TestPartitionSyncSetsStagingFilesApart(t *testing.T) {
	changes := []gitrepo.Change{
		{Path: "b/.furrow/.tmp-1", Untracked: true},
		{Path: "b/.furrow/tasks/.tmp-2894123012", Untracked: true},
		{Path: "b/.furrow/epics/.tmp-3", Untracked: true},
		{Path: "b/.furrow/bodies/.tmp-4", Untracked: true},
		{Path: "b/.furrow/bodies/assets/.tmp-5", Untracked: true},
		{Path: "b/.furrow/archive/tasks/.tmp-6", Untracked: true},
		{Path: "b/.furrow/tasks/.tmp-x7", Untracked: true},
		{Path: "b/.furrow/tasks/.tmp-", Untracked: true},
		{Path: "b/.furrow/notes/.tmp-8", Untracked: true},
		{Path: "b/.furrow/tasks/.tmp-9"},
	}
	commit, _, _, foreign := partitionSync("b/.furrow", changes, SyncOpts{})
	if len(commit) != 0 {
		t.Errorf("commit = %v; want none", commit)
	}
	want := []string{"b/.furrow/notes/.tmp-8", "b/.furrow/tasks/.tmp-", "b/.furrow/tasks/.tmp-9", "b/.furrow/tasks/.tmp-x7"}
	if !slices.Equal(foreign, want) {
		t.Errorf("foreign = %v; want %v", foreign, want)
	}
}
