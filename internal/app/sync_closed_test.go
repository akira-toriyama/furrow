package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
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

var backticked = regexp.MustCompile("`[^`]*`")

// When the two sides' histories cannot be read, the remedy names no id — a
// guessed `furrow rm` list would delete the wrong tasks or leave a fork — but
// what it still says has to be true and enough to act on: the checkout with
// the real path, which tasks the removal is for, that an archived one is
// restored first, and that none of it may be synced half done — the fork check
// stops a half-done sync only where it can read the histories, which is
// exactly what failed here.
func TestCloseRemedyWithoutALineageNamesNoIDs(t *testing.T) {
	t.Parallel()
	ds := []closeDispute{{ID: "t-k3m9p", Path: ".furrow/tasks/t-k3m9p.json", Take: true}}
	msg := closeRemedy("/boards/my board", ds, false, false)
	for _, want := range []string{
		"`git -C '/boards/my board' checkout @{u} -- .furrow/tasks/t-k3m9p.json`",
		"any other field this checkout changed on t-k3m9p goes back to upstream's value",
		"every occurrence your own close minted",
		"restored with furrow unarchive first",
		"takes with it anything edited or noted on them and any change this checkout made to the repeat rule " +
			"before closing (the carrier upstream keeps its own rule: set it there if the change was meant)",
		"a run in between can publish both sides' occurrences as open carriers of the one series, which sync " +
			"stops only where it can read what each side minted",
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

// A backtick in the remedy opens a command to run as it stands, and nothing
// else: the first cut backticked a bare `furrow rm` and a `previous:` pattern
// in the fallback, which a reader (or a script) lifting the backticked spans
// would have run.
func TestCloseRemedyBackticksOnlyRunnableCommands(t *testing.T) {
	t.Parallel()
	full := closeDispute{
		ID: "t-k3m9p", Path: ".furrow/tasks/t-k3m9p.json", Take: true,
		Local: []string{"t-own1", "t-own2"}, Archived: []string{"t-own1"}, Upstream: []string{"t-up"}, Carriers: []string{"t-up"},
		Reverts: []string{"title"}, RevertsRead: true,
	}
	unread := closeDispute{ID: "t-other", Path: ".furrow/tasks/t-other.json", Take: true}
	for name, msg := range map[string]string{
		"read":           closeRemedy("/boards/my board", []closeDispute{full, unread}, true, false),
		"not read":       closeRemedy("/boards/my board", []closeDispute{full, unread}, false, false),
		"nothing minted": closeRemedy("/b", []closeDispute{{ID: "t-k3m9p", Path: ".furrow/tasks/t-k3m9p.json", Take: true, RevertsRead: true}}, true, false),
		"shards agree":   closeRemedy("/b", []closeDispute{{ID: "t-k3m9p", Path: ".furrow/tasks/t-k3m9p.json", Local: []string{"t-own1"}, Upstream: []string{"t-up"}}}, true, false),
		"archived":       closeRemedy("/b", []closeDispute{{ID: "t-k3m9p", Path: ".furrow/archive/tasks/t-k3m9p.json", Apart: true}}, false, false),
	} {
		spans := backticked.FindAllString(msg, -1)
		if len(spans) == 0 {
			t.Errorf("%s: the remedy prints no command at all:\n%s", name, msg)
		}
		for _, span := range spans {
			cmd := strings.Trim(span, "`")
			runnable := (strings.HasPrefix(cmd, "git -C ") || strings.HasPrefix(cmd, "furrow ")) &&
				!strings.ContainsAny(cmd, "<>") && len(strings.Fields(cmd)) > 2 || cmd == "furrow sync"
			if !runnable {
				t.Errorf("%s: %s is backticked and is not a command to run as it stands:\n%s", name, span, msg)
			}
		}
	}
}

// closeDisputes takes only a HOT task that holds a `closed` stamp on BOTH
// sides: a task one side reopened is a different race, an archived shard is
// not what the steps are worded for. And with no merge base to read the two
// sides from, it still names the dispute and says it read nothing — the
// envelope then omits details.occurrences rather than carrying a guess.
func TestCloseDisputesTakesOnlyADoubleCloseAndGuessesNothing(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	gittest.RunGit(t, git, dir, "init", "-q", "-b", "main")
	gittest.RunGit(t, git, dir, "config", "user.name", "t")
	gittest.RunGit(t, git, dir, "config", "user.email", "t@e")
	side := func(closedBoth, closedOneSide string) {
		t.Helper()
		for name, closed := range map[string]string{"t-k3m9p": closedBoth, "t-reopened": closedOneSide} {
			p := filepath.Join(dir, ".furrow", "tasks", name+".json")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(`{"id": "`+name+`", "closed": `+closed+"}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", "side")
	}
	// Upstream is an unrelated history: both tips resolve, no merge base.
	gittest.RunGit(t, git, dir, "checkout", "-q", "--orphan", "up")
	side(`"2026-11-02T09:00:00Z"`, `"2026-11-02T09:00:00Z"`)
	gittest.RunGit(t, git, dir, "checkout", "-q", "--orphan", "main")
	side(`"2026-11-02T09:05:00Z"`, "null")
	gittest.RunGit(t, git, dir, "branch", "-q", "--set-upstream-to=up")

	r, err := gitrepo.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cs := []shardConflict{
		{Path: ".furrow/tasks/t-k3m9p.json", Fields: []string{"closed", "title"}},
		{Path: ".furrow/tasks/t-reopened.json", Fields: []string{"closed"}},
		{Path: ".furrow/tasks/t-other.json", Fields: []string{"title"}},
		{Path: ".furrow/archive/tasks/t-old.json", Fields: []string{"closed"}},
		{Path: ".furrow/bodies/t-k3m9p.md"},
	}
	ds, read := closeDisputes(context.Background(), r, ".furrow", "HEAD", "@{u}", cs)
	if len(ds) != 1 || ds[0].ID != "t-k3m9p" {
		t.Fatalf("disputes = %+v, want only the hot task closed on both sides", ds)
	}
	if read || ds[0].Local != nil || ds[0].Upstream != nil || ds[0].Carriers != nil || ds[0].RevertsRead {
		t.Errorf("unrelated histories have no merge base, yet read = %v and the dispute carries %+v", read, ds[0])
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
