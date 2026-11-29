package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// The lineage is everything minted from the id down, a parent before what was
// minted from it — and a `previous:` loop someone wrote by hand ends the walk
// instead of spinning it.
func TestLineageOf(t *testing.T) {
	t.Parallel()
	minted := map[string][]string{
		"t-a":  {"t-b1", "t-b2"},
		"t-b1": {"t-c"},
		"t-c":  {"t-a", "t-b1"},
		"t-x":  {"t-y"},
	}
	if got, want := lineageOf(minted, "t-a"), []string{"t-b1", "t-b2", "t-c"}; !slices.Equal(got, want) {
		t.Errorf("lineageOf(t-a) = %v, want %v", got, want)
	}
	if got := lineageOf(minted, "t-none"); got == nil || len(got) != 0 {
		t.Errorf("lineageOf of a task nothing was minted from = %#v, want [] (the envelope prints it)", got)
	}
}

// When the two sides' histories cannot be read, the remedy names no id — a
// guessed `furrow rm` list would delete the wrong tasks or leave a fork — but
// what it still says has to be true and enough to act on: the checkout with
// the real path, and which tasks the removal is for.
func TestCloseRemedyWithoutALineageNamesNoIDs(t *testing.T) {
	t.Parallel()
	ds := []closeDispute{{ID: "t-k3m9p", Path: ".furrow/tasks/t-k3m9p.json"}}
	msg := closeRemedy("/boards/my board", ds, false)
	for _, want := range []string{
		"`git -C '/boards/my board' checkout @{u} -- .furrow/tasks/t-k3m9p.json`",
		"every occurrence your own close minted",
		"anything edited or noted on them goes with them",
		"sync could not name those tasks",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("fallback remedy lacks %q:\n%s", want, msg)
		}
	}
	for _, not := range []string{"furrow rm t-", "--yes", "(1)"} {
		if strings.Contains(msg, not) {
			t.Errorf("fallback remedy prints %q, a step it has no ids for:\n%s", not, msg)
		}
	}
}

// With no merge base to read the two sides from, closeDisputes still names
// the disputed shard and says it could not read the rest — the envelope then
// omits details.occurrences rather than carrying a guess. Only a HOT task
// refused over `closed` is a dispute: `furrow rm` and the checkout are worded
// for that store.
func TestCloseDisputesWithoutAMergeBaseGuessesNothing(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	gittest.RunGit(t, git, dir, "config", "user.name", "t")
	gittest.RunGit(t, git, dir, "config", "user.email", "t@e")
	gittest.RunGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", "base")
	r, err := gitrepo.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cs := []shardConflict{
		{Path: ".furrow/tasks/t-k3m9p.json", Fields: []string{"closed", "title"}},
		{Path: ".furrow/tasks/t-other.json", Fields: []string{"title"}},
		{Path: ".furrow/archive/tasks/t-old.json", Fields: []string{"closed"}},
		{Path: ".furrow/bodies/t-k3m9p.md"},
	}
	ds, read := closeDisputes(context.Background(), r, ".furrow", cs)
	if read {
		t.Error("a branch with no upstream has no merge base: nothing was read")
	}
	if len(ds) != 1 || ds[0].ID != "t-k3m9p" || !slices.Equal(ds[0].Others, []string{"title"}) {
		t.Fatalf("disputes = %+v, want the one hot task refused over closed, with its other field", ds)
	}
	if ds[0].Local != nil || ds[0].Upstream != nil || ds[0].Carriers != nil {
		t.Errorf("an unread dispute carries a lineage: %+v", ds[0])
	}
}

// mintedSince reads a side's occurrences off its tree. A task archived since
// the base is a move, not a mint; an occurrence minted AND archived since is
// still one, and the chain runs through it; a `previous:` line below the first
// is prose; a task with no body is no occurrence.
func TestMintedSinceReadsOccurrencesOffTheTree(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	gittest.RunGit(t, git, dir, "config", "user.name", "t")
	gittest.RunGit(t, git, dir, "config", "user.email", "t@e")
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, ".furrow", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) string {
		t.Helper()
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", msg)
		return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "HEAD"))
	}

	write("tasks/t-root.json", "{}\n")
	write("tasks/t-old.json", "{}\n")
	write("bodies/t-old.md", "previous: [[t-gone]]\n")
	base := commit("base")

	for _, rel := range []string{"tasks/t-old.json", "bodies/t-old.md"} {
		if err := os.Remove(filepath.Join(dir, ".furrow", filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	write("archive/tasks/t-old.json", "{}\n")
	write("archive/bodies/t-old.md", "previous: [[t-gone]]\n")
	write("archive/tasks/t-kid.json", "{}\n")
	write("archive/bodies/t-kid.md", "previous: [[t-root]]\n\n# Chore\n")
	write("tasks/t-grand.json", "{}\n")
	write("bodies/t-grand.md", "previous: [[t-kid]]\r\n# Chore\r\n")
	write("tasks/t-prose.json", "{}\n")
	write("bodies/t-prose.md", "# Notes\nprevious: [[t-root]]\n")
	write("tasks/t-bare.json", "{}\n")
	commit("one side's work")

	r, err := gitrepo.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	minted := mintedSince(context.Background(), r, ".furrow", base, "HEAD")
	want := map[string][]string{"t-root": {"t-kid"}, "t-kid": {"t-grand"}}
	if !reflect.DeepEqual(minted, want) {
		t.Errorf("mintedSince = %v, want %v", minted, want)
	}
	if got, want := lineageOf(minted, "t-root"), []string{"t-kid", "t-grand"}; !slices.Equal(got, want) {
		t.Errorf("lineage of t-root = %v, want %v", got, want)
	}
}
