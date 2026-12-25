package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
	"github.com/spf13/cobra"
)

// shownUpdated reads an entity's current `updated` stamp the way a caller of
// the stale-read guard would: off `show --json`, which takes a task or an epic.
func shownUpdated(t *testing.T, id string) string {
	t.Helper()
	var item struct {
		Updated time.Time `json:"updated"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id, "--no-body")), &item); err != nil {
		t.Fatalf("parse show --json: %v", err)
	}
	return item.Updated.UTC().Format(time.RFC3339)
}

// diskBody reads bodies/<id>.md as it is on disk.
func diskBody(t *testing.T, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "bodies", id+".md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// laterWrites moves the clock on for every write after this call: `updated`
// has one-second resolution, so a write in the second of the one before it
// would leave the stamp where it was.
func laterWrites(t *testing.T, d time.Duration) {
	t.Helper()
	testClock = shiftedClock{d}
	t.Cleanup(func() { testClock = nil })
}

// A replacement written from the entity's current state lands: the stamp the
// read emitted is the stamp the write finds.
func TestEditExpectUpdatedPassesACurrentRead(t *testing.T) {
	initStore(t)
	id := addTask(t, "guarded")
	ts := shownUpdated(t, id)

	stdout, stderr, code := runSplit(t, "--json", "edit", id, "--body", "v2", "--expect-updated", ts)
	if code != 0 {
		t.Fatalf("edit with the current stamp exit = %d:\n%s\n%s", code, stdout, stderr)
	}
	if got := diskBody(t, id); got != "v2\n" {
		t.Errorf("body = %q, want the replacement", got)
	}
	if strings.Contains(stdout, "stale") || stderr != "" {
		t.Errorf("a current read must say nothing about staleness:\n%s\n%s", stdout, stderr)
	}
}

// A +09:00 spelling of the same instant is the same read: instants are
// compared, not strings.
func TestEditExpectUpdatedComparesInstants(t *testing.T) {
	initStore(t)
	id := addTask(t, "zoned")
	ts, err := time.Parse(time.RFC3339, shownUpdated(t, id))
	if err != nil {
		t.Fatal(err)
	}
	local := ts.In(time.FixedZone("JST", 9*3600)).Format(time.RFC3339)

	if out, code := run(t, "edit", id, "--body", "v2", "--expect-updated", local); code != 0 {
		t.Fatalf("the same instant in another zone want exit 0, got %d:\n%s", code, out)
	}
}

// The case the flag exists for, on both entities. One writer reads, another
// appends a note, and the first replaces the whole body with text built from
// its read. With the read's stamp the replacement is refused (exit 2, kind
// stale-read, both stamps in details) and nothing is written: the note is
// still in the body, and `updated` is the note's. Without the stamp the same
// replacement lands and the note is gone — the loss the flag prevents.
func TestEditExpectUpdatedRefusesAStaleReadAndWritesNothing(t *testing.T) {
	for name, add := range map[string]func(*testing.T) string{
		"task": func(t *testing.T) string { return addTask(t, "raced") },
		"epic": func(t *testing.T) string { return addEpic(t, "raced epic") },
	} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			id := add(t)
			read := shownUpdated(t, id)

			laterWrites(t, time.Hour)
			mustRun(t, "note", id, "the other writer's note")
			noted, bodyAfterNote := shownUpdated(t, id), diskBody(t, id)
			if noted == read {
				t.Fatalf("the note did not advance updated (%s): the test would prove nothing", noted)
			}

			laterWrites(t, 2*time.Hour)
			fe, stdout, stderr := execCLI(t, "", "--json", "edit", id, "--body", "rewritten from the old read", "--expect-updated", read)
			if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindStaleRead {
				t.Fatalf("a stale read want exit 2 + stale-read, got %+v:\n%s", fe, stdout)
			}
			if fe.Retryable {
				t.Error("stale-read must not be retryable: the same command is refused again")
			}
			if fe.Subject != id {
				t.Errorf("subject = %q, want %q", fe.Subject, id)
			}
			if want := map[string]any{"expected": read, "actual": noted}; !mapsEqual(fe.Details, want) {
				t.Errorf("details = %v, want %v", fe.Details, want)
			}
			if !strings.Contains(fe.Msg, "furrow show "+id) || !strings.Contains(fe.Msg, "nothing was written") {
				t.Errorf("the message must say nothing was written and name the re-read:\n%s", fe.Msg)
			}
			if stdout != "" {
				t.Errorf("a refusal prints nothing on stdout:\n%s", stdout)
			}
			if strings.Contains(stderr, "note:") {
				t.Errorf("a refusal carries no write note:\n%s", stderr)
			}
			if got := diskBody(t, id); got != bodyAfterNote {
				t.Errorf("the refused replacement touched the body:\n%q\nwant\n%q", got, bodyAfterNote)
			}
			if got := shownUpdated(t, id); got != noted {
				t.Errorf("the refused replacement moved updated: %s, want %s", got, noted)
			}

			// The way on the message names: read again, pass that stamp.
			if out, code := run(t, "edit", id, "--body", "rewritten from the new read", "--expect-updated", noted); code != 0 {
				t.Fatalf("the re-read stamp want exit 0, got %d:\n%s", code, out)
			}
			if got := diskBody(t, id); got != "rewritten from the new read\n" {
				t.Errorf("body = %q, want the second replacement", got)
			}
		})
	}
}

// The stamp rides every spelling of the replacement: the value, stdin and a
// file are one write.
func TestEditExpectUpdatedGuardsEverySpellingOfTheBody(t *testing.T) {
	initStore(t)
	id := addTask(t, "three ways in")
	file := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(file, []byte("from a file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := diskBody(t, id)
	for name, c := range map[string]struct {
		stdin string
		args  []string
	}{
		"--body":      {"", []string{"--body", "the value"}},
		"--body -":    {"from stdin\n", []string{"--body", "-"}},
		"--body-file": {"", []string{"--body-file", file}},
	} {
		fe, _ := runErrIn(t, c.stdin, append([]string{"edit", id, "--expect-updated", "2000-01-01T00:00:00Z"}, c.args...)...)
		if fe == nil || fe.Kind != core.KindStaleRead {
			t.Errorf("%s with a stale stamp want stale-read, got %+v", name, fe)
		}
	}
	if got := diskBody(t, id); got != before {
		t.Errorf("a refused replacement wrote the body:\n%s", got)
	}
}

// Any instant but the stored one is refused, and the refusal says what the
// two stamps are. A stamp AHEAD of the stored one (another entity's, a board
// rolled back) is not "written after your read", so the message does not say
// so; a stamp with a fraction no read emitted is echoed with it, never
// rounded into the stored stamp it was refused for differing from.
func TestEditExpectUpdatedRefusalNamesBothStamps(t *testing.T) {
	initStore(t)
	id := addTask(t, "stamps")
	stored := shownUpdated(t, id)
	at, err := time.Parse(time.RFC3339, stored)
	if err != nil {
		t.Fatal(err)
	}
	for name, stamp := range map[string]string{
		"ahead":      "2099-01-01T00:00:00Z",
		"fractional": at.Add(500 * time.Millisecond).Format(time.RFC3339Nano),
	} {
		fe, _ := runErr(t, "edit", id, "--body", "v2", "--expect-updated", stamp)
		if fe == nil || fe.Kind != core.KindStaleRead {
			t.Fatalf("%s: want stale-read, got %+v", name, fe)
		}
		if want := map[string]any{"expected": stamp, "actual": stored}; !mapsEqual(fe.Details, want) {
			t.Errorf("%s: details = %v, want %v", name, fe.Details, want)
		}
		if !strings.Contains(fe.Msg, "is at updated "+stored+", not the "+stamp+" you read") {
			t.Errorf("%s: the message must name both stamps as given:\n%s", name, fe.Msg)
		}
	}
}

// A refusal is not a write: on a board that commits each write, it makes no
// commit and leaves nothing behind for the next command to sweep up.
func TestAutoCommit_EditStaleReadCommitsNothing(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	id := addTask(t, "refused")
	before := commitCount()
	if fe, _ := runErr(t, "edit", id, "--body", "v2", "--expect-updated", "2000-01-01T00:00:00Z"); fe == nil || fe.Kind != core.KindStaleRead {
		t.Fatalf("want stale-read, got %+v", fe)
	}
	if got := commitCount(); got != before {
		t.Errorf("a refused replacement must not commit; commit count %d -> %d", before, got)
	}
	if s := strings.TrimSpace(gitAt("status", "--porcelain")); s != "" {
		t.Errorf("a refused replacement left the board dirty:\n%s", s)
	}
}

// `furrow edit --help` is the flag's contract: the kind, that nothing is
// written, the way on, and what the stamp cannot see.
func TestEditHelpStatesTheStaleReadContract(t *testing.T) {
	help := mustRun(t, "edit", "--help")
	for _, want := range []string{
		"kind `stale-read`", "`details` {expected, actual}",
		"nothing is written, neither the body nor `updated`",
		"read\nit again (`furrow show <id> --json`)",
		"one-second\nresolution", "hand edit of the body file", "`rm --force`\nrewrites",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow edit --help lacks %q", want)
		}
	}
}

// Without the flag a replacement lands whatever was written in between — the
// behaviour the flag is the opt-out from, pinned so the guard never becomes
// the default by accident.
func TestEditBodyWithoutTheStampOverwrites(t *testing.T) {
	initStore(t)
	id := addTask(t, "unguarded")
	laterWrites(t, time.Hour)
	mustRun(t, "note", id, "the other writer's note")

	mustRun(t, "edit", id, "--body", "rewritten from the old read")
	if got := diskBody(t, id); strings.Contains(got, "the other writer's note") {
		t.Errorf("an unguarded replacement kept the note:\n%s", got)
	}
}

// An edit that would change nothing can lose nothing, so its stamp is not
// judged: a replacement that landed is sent again with the arguments it had,
// the stamp from before it included, and answers `unchanged`. One that is
// refused for its text is still a stale read first: that text may be gone
// because of the write the stamp missed.
func TestAnEditThatLandedCanBeSentAgainWithItsStamp(t *testing.T) {
	initStore(t)
	for _, id := range []string{
		addTask(t, "same text", "--body", "v1\n\n## Plan\n\nx\n"),
		addEpic(t, "same text", "--body", "v1\n\n## Plan\n\nx\n"),
	} {
		read := shownUpdated(t, id)
		laterWrites(t, time.Hour)
		for _, args := range [][]string{
			{"edit", id, "--section", "Plan", "--body", "y", "--expect-updated", read},
			{"edit", id, "--body", "v2", "--expect-updated", read},
		} {
			if args[2] == "--body" { // the section's edit moved the stamp
				args[len(args)-1] = shownUpdated(t, id)
				laterWrites(t, 2*time.Hour)
			}
			if out := mustRun(t, args...); !strings.HasPrefix(out, "edited "+id) {
				t.Fatalf("%v = %q", args, out)
			}
			body, stamp := diskBody(t, id), shownUpdated(t, id)
			if stamp == args[len(args)-1] {
				t.Fatalf("%v left the stamp; the case proves nothing", args)
			}
			if out := mustRun(t, args...); !strings.HasPrefix(out, "unchanged "+id) {
				t.Errorf("%v again = %q, want unchanged", args, out)
			}
			if diskBody(t, id) != body || shownUpdated(t, id) != stamp {
				t.Errorf("%v again wrote", args)
			}
		}
		if fe, _ := runErr(t, "edit", id, "--section", "Plan", "--body", "y", "--expect-updated", read); fe == nil || fe.Kind != core.KindStaleRead {
			t.Errorf("%s: a section that is gone, written from an old read = %+v, want stale-read", id, fe)
		}
	}
}

// The stamp is an argument, never quietly dropped: malformed is exit 2, and so
// is empty — a script whose variable came up empty asked for the guard.
func TestEditExpectUpdatedRejectsABadStamp(t *testing.T) {
	initStore(t)
	id := addTask(t, "guarded")
	for _, stamp := range []string{"yesterday-ish", "", "2026-12-15", "2026-12-24 23:38 +09:00"} { // the last is how the text form of `show` prints it
		fe, _ := runErr(t, "edit", id, "--body", "v2", "--expect-updated", stamp)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "--expect-updated") || !strings.Contains(fe.Msg, "`furrow show "+id+" --json`") {
			t.Errorf("--expect-updated %q want exit 2 naming the flag and the read that prints the stamp, got %+v", stamp, fe)
		}
	}
	if got := diskBody(t, id); strings.Contains(got, "v2") {
		t.Errorf("a refused replacement wrote the body:\n%s", got)
	}
}

// Only `edit` carries the flag. A replacement is the one write that can lose
// what another writer made; every other write changes what it names and
// leaves the rest, so the flag on it would guard nothing. Walking the tree
// keeps a new command from growing it back.
func TestOnlyEditTakesExpectUpdated(t *testing.T) {
	var holders []string
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Flags().Lookup(expectUpdatedFlag) != nil {
			holders = append(holders, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRootCmd())
	if !slices.Equal(holders, []string{"furrow edit"}) {
		t.Errorf("--expect-updated is on %v, want only `furrow edit`", holders)
	}

	// And a command without it refuses the flag as unknown, writing nothing.
	initStore(t)
	id := addTask(t, "target")
	before := shown(t, id)
	for name, args := range map[string][]string{
		"note":  {"note", id, "text"},
		"done":  {"done", id},
		"move":  {"move", id, "ready"},
		"set":   {"set", id, "--value", "3"},
		"check": {"check", id, "--add", "item"},
	} {
		fe, _ := runErr(t, append(args, "--expect-updated", "2026-01-01T00:00:00Z")...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "unknown flag: --expect-updated") {
			t.Errorf("%s --expect-updated want exit 2 unknown flag, got %+v", name, fe)
		}
	}
	if after := shown(t, id); !after.Updated.Equal(before.Updated) || after.Lane != before.Lane {
		t.Errorf("a refused command wrote the task: %+v", after)
	}
}

// mapsEqual compares an error's details with the string map a test expects.
func mapsEqual(got any, want map[string]any) bool {
	m, ok := got.(map[string]any)
	if !ok || len(m) != len(want) {
		return false
	}
	for k, v := range want {
		if m[k] != v {
			return false
		}
	}
	return true
}

// --expect-updated compares with this checkout's copy of the board, and
// `edit --help` says so. A second clone rewrites the body and publishes it;
// the first clone, which has not pulled, replaces the body from its older
// read with the stamp of that read — the write lands. The sync where the two
// meet keeps both sides' lines (bodies are merge=union), so neither writer's
// text is lost and the rewritten section holds both versions. Three readers
// of twelve put a sync around the edit without a help sentence to go on.
func TestEditExpectUpdatedDoesNotSeeAWriteThisCloneHasNotPulled(t *testing.T) {
	git := gittest.GitOrSkip(t)
	t.Setenv(app.EnvBoard, "")
	gitAt := func(dir string, args ...string) string { return gittest.RunGit(t, git, dir, args...) }
	origin := t.TempDir()
	gitAt(origin, "init", "-q", "--bare", "-b", "main")
	clone := func(name string) string {
		t.Helper()
		root := filepath.Join(t.TempDir(), name)
		gitAt(filepath.Dir(root), "clone", "-q", origin, root)
		for _, kv := range [][2]string{{"user.name", name}, {"user.email", name + "@e"}} {
			gitAt(root, "config", kv[0], kv[1])
		}
		return root
	}
	in := func(root string) {
		t.Helper()
		t.Setenv(app.EnvDir, filepath.Join(root, app.DirName))
		t.Chdir(root)
	}
	body := func(plan string) string { return "# guarded\n\n## Plan\n\n- " + plan + "\n\n## Notes\n\nkept\n" }

	other := clone("other")
	if _, err := app.Init(other); err != nil {
		t.Fatal(err)
	}
	gitAt(other, "add", "-A")
	gitAt(other, "commit", "-q", "-m", "board")
	gitAt(other, "push", "-q", "-u", "origin", "main")
	in(other)
	id := addTask(t, "guarded")
	mustRun(t, "edit", id, "--body", body("the first plan"))
	mustRun(t, "sync")

	mine := clone("mine")
	in(mine)
	mustRun(t, "sync")
	read := shownUpdated(t, id)

	laterWrites(t, time.Hour)
	in(other)
	mustRun(t, "edit", id, "--body", body("the other clone's plan"))
	mustRun(t, "sync")

	in(mine)
	if out, code := run(t, "edit", id, "--body", body("my plan"), "--expect-updated", read); code != 0 {
		t.Fatalf("the stamp of this clone's own read was refused (exit %d) though nothing was pulled:\n%s", code, out)
	}
	mustRun(t, "sync")
	got := diskBody(t, id)
	for _, want := range []string{"- the other clone's plan\n", "- my plan\n", "## Notes\n\nkept\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("after the sync the body lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "the first plan") || strings.Count(got, "## Plan") != 1 {
		t.Errorf("the merged body should hold both rewrites of the one section and nothing older:\n%s", got)
	}
	// Once the other write is here, the same old stamp is refused.
	if _, code := run(t, "edit", id, "--body", body("a third plan"), "--expect-updated", read); code != 2 {
		t.Errorf("after the pull the old stamp exit = %d, want the stale-read refusal (2)", code)
	}

	help := flatHelp(t, "edit")
	for _, want := range []string{
		"The flag compares with this checkout's copy of the board",
		"What another clone wrote and this one has not pulled is not seen",
		"the `furrow sync` where the two writes meet merges the bodies line by line and keeps both sides' lines",
		"a section both rewrote then holds both versions",
		"run `furrow sync` before the read, and read the body again after the sync that follows the write",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow edit --help lacks %q", want)
		}
	}
}
