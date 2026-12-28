package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// runBoth runs args with --json and with --ndjson, and returns what each
// printed. Each run must end with the exit code want.
func runBoth(t *testing.T, want int, args ...string) (indented, ndjson string) {
	t.Helper()
	for _, mode := range []string{"--json", "--ndjson"} {
		out, stderr, code := runSplit(t, append([]string{mode}, args...)...)
		if code != want {
			t.Fatalf("%s %v: exit %d, want %d:\n%s%s", mode, args, code, want, out, stderr)
		}
		if mode == "--json" {
			indented = out
		} else {
			ndjson = out
		}
	}
	return indented, ndjson
}

// What board, sync, doctor and lint print fits the schema furrow prints for it,
// and each schema allows nothing that none of them printed (see
// TestEveryReadFitsItsSchema).
func TestEveryReportFitsItsSchema(t *testing.T) {
	r := schemaReads{t, map[string]bool{}, map[string]bool{}}
	hold := func(name string, want int, args ...string) {
		t.Helper()
		indented, ndjson := runBoth(t, want, args...)
		r.hold(name, indented, ndjson, args)
	}

	// A board with a meta key, a task in a lane its config.toml does not have
	// (a lint warn), and no git.
	b := newRowsBoard(t)
	store := os.Getenv(app.EnvDir)
	mustRun(t, "move", b.bare, "waiting")
	writeConfig(t, strings.NewReplacer(`"waiting", `, "", `, "waiting"`, "", `["waiting"]`, "[]").Replace(readConfig(t)))
	hold("board", 0, "board")
	hold("lint", 1, "lint")
	// One board that is there and one that is not: a problem, so exit 1.
	testutil.UserConfig(t, testutil.BoardEntry(store, "me/r1", t.TempDir())+testutil.BoardEntry(filepath.Join(t.TempDir(), "gone", ".furrow"), "", t.TempDir()))
	hold("doctor", 1, "doctor")

	// sync where there is no git: it fails, and prints how far it got.
	hold("sync", 2, "sync")
	// On a board in git, with a commit: what it committed, then a body it left
	// alone, then months later a stale task.
	clone := initGitBoard(t)
	hold("board", 0, "board")
	id := addTask(t, "a task", "--lane", "ready")
	r.hold("sync", mustRun(t, "--json", "sync"), "", []string{"sync"})
	if err := os.WriteFile(filepath.Join(clone, app.DirName, "bodies", id+".md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.hold("sync", mustRun(t, "--json", "sync"), "", []string{"sync", "(a body left alone)"})
	testClock = instantClock{time.Now().AddDate(0, 6, 0)}
	t.Cleanup(func() { testClock = nil })
	r.hold("sync", "", mustRun(t, "--ndjson", "sync"), []string{"sync", "(months later)"})
	// What only a remote, a rebase or a stash brings about, as the type
	// prints it: every key with a value, then the keys inside left out.
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	full := syncOutput{
		SyncProgress: &app.SyncProgress{
			Committed: true, Pulled: true, Pushed: true, Conflict: true, Complete: true, LocalOnly: true,
			CommittedBodies: []string{"t-1"}, PendingBodies: []string{"t-2"},
			PendingStash: []app.StashEntry{{Ref: "stash@{0}", Commit: "abc", Paths: []string{".furrow/tasks/t-1.json"}, Copy: true},
				{Ref: "stash@{1}", Commit: "def", Paths: []string{"notes.md"}}},
			ClearedRebase: &app.ClearedRebase{Autostash: "abc", Stashed: true},
			ForeignFiles:  []string{".furrow/tasks/t-1.json~"},
			Switches:      []app.EpicSwitch{{Epic: "e-1", Title: "an epic", At: at}},
			Incoming:      []app.IncomingChange{{ID: "t-1", Title: "a task", Kind: "moved", From: "ready", To: "done"}},
			MergedShards:  []string{".furrow/tasks/t-1.json"},
			Unpublished:   &app.Unpublished{Commits: 1, Files: 2, PendingBodies: []string{"t-2"}},
		},
		Revisit: &app.RevisitSummary{Stale: []string{"t-1"}, EpicAllDone: []string{"e-1"}, EpicStuck: []string{"e-2"}, EpicStale: []string{"e-3"}, EpicDepDone: []string{"e-4"}},
		Lint:    &app.LintErrorSummary{Errors: 1, Codes: map[string]int{"epic-required": 1}},
	}
	sparse := syncOutput{
		SyncProgress: &app.SyncProgress{ClearedRebase: &app.ClearedRebase{}, Unpublished: &app.Unpublished{Commits: 1}, Incoming: []app.IncomingChange{{ID: "t-1", Kind: "created"}}},
		Revisit:      &app.RevisitSummary{EpicStuck: []string{"e-2"}},
	}
	for _, v := range []syncOutput{full, sparse} {
		r.hold("sync", string(mustJSON(v)), "", []string{"sync", "(a syncOutput)"})
	}

	r.allHeld([]string{"board", "sync", "doctor", "lint"})
}

// What the writes print fits `furrow schema envelope` and `furrow schema epic
// envelope`, an array of them or one, whatever events ride beside them.
func TestEveryWriteFitsItsEnvelope(t *testing.T) {
	r := schemaReads{t, map[string]bool{}, map[string]bool{}}
	b := newRowsBoard(t)
	hold := func(name string, args ...string) {
		t.Helper()
		r.hold(name, mustRun(t, append([]string{"--json"}, args...)...), "", args)
	}
	holdLines := func(name string, args ...string) {
		t.Helper()
		r.hold(name, "", mustRun(t, append([]string{"--ndjson"}, args...)...), args)
	}

	follower := addTask(t, "a follower", "-e", b.fullEpic, "-r", "me/r1", "--lane", "ready", "--due", dayOffset(t, 20), "--follows", b.fullEpic)
	for _, id := range []string{b.bare, b.full, follower} {
		hold("envelope", "note", id, "a note")
		holdLines("envelope", "set", id, "--priority", "5")
		hold("envelope", "move", id, "backlog")
	}
	hold("envelope", "done", b.full)
	archived := addTask(t, "archived", "--unfiled", "--draft", "--lane", "ready")
	mustRun(t, "done", archived)
	mustRun(t, "archive", archived, "--yes")
	hold("envelope", "unarchive", archived)

	for _, id := range []string{b.bareEpic, b.fullEpic} {
		hold("epic envelope", "note", id, "a note")
		hold("epic envelope", "epic", "set", id, "--goal", "another")
	}
	hold("epic envelope", "epic", "move", b.bareEpic, "active")
	holdLines("epic envelope", "epic", "done", b.fullEpic)

	r.allHeld([]string{"envelope", "epic envelope"})
}

// readConfig is the board's config.toml.
func readConfig(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
