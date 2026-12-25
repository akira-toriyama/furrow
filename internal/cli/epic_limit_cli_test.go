package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// A board `init` just made, and one whose config has no such key, let two
// active epics use a repo. The second enters without a word about lint, the
// third is exit 2, and `config set`, as the refusal prints it, lets it in.
func TestEpicLimitOfANewBoardAndOfOneWithoutTheKey(t *testing.T) {
	for name, config := range map[string]string{"init": "", "no key": "[lanes]\ndefault = \"inbox\"\n"} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			if config != "" {
				writeBoardConfig(t, config)
			}
			var board struct {
				Limit *int `json:"epic_max_active_per_repo"`
			}
			if err := json.Unmarshal([]byte(mustRun(t, "--json", "board")), &board); err != nil || board.Limit == nil || *board.Limit != 2 {
				t.Fatalf("board --json epic_max_active_per_repo = %v (%v), want 2", board.Limit, err)
			}
			for _, title := range []string{"one", "two"} {
				id := addEpicIn(t, title, "me/r1")
				if _, stderr, code := runSplit(t, "epic", "move", id, "active"); code != 0 || strings.Contains(stderr, "epic-multi-active") {
					t.Fatalf("epic %s: exit %d, stderr %q; want it in, and no lint error", title, code, stderr)
				}
			}
			third := addEpicIn(t, "three", "me/r1")
			fe, _ := runErr(t, "epic", "move", third, "active")
			const raise = "furrow config set epic.max_active_per_repo 3"
			if fe == nil || fe.Kind != "epic-active-clash" || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "`"+raise+"`") {
				t.Fatalf("a third epic = %+v, want exit 2 saying `%s`", fe, raise)
			}
			mustRun(t, strings.Fields(raise)[1:]...)
			mustRun(t, "epic", "move", third, "active")
		})
	}
}

// A write to a task goes past the limit with exit 0, and lint then warns with
// exit 0: the state stops no push.
func TestATaskWritePastTheEpicLimitIsWrittenAndWarned(t *testing.T) {
	initExclusiveStore(t)
	one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r2")
	mustRun(t, "epic", "move", one, "active")
	mustRun(t, "epic", "move", two, "active")
	task := addTask(t, "more", "-e", two, "-r", "me/r1", "--lane", "ready")
	if _, err := os.Stat(filepath.Join(os.Getenv(app.EnvDir), "tasks", task+".json")); err != nil {
		t.Fatal(err)
	}
	ps, code := lintProblems(t)
	n := 0
	for _, p := range ps {
		if p.Code == "epic-multi-active" {
			n++
			if p.Severity != "warn" || p.ID != "me/r1" {
				t.Errorf("finding = %+v, want a warn about me/r1", p)
			}
		}
	}
	if n != 1 || code != 0 {
		t.Errorf("lint: %d epic-multi-active, exit %d; want 1 and exit 0", n, code)
	}
	mustRun(t, "config", "set", "epic.max_active_per_repo", "0")
	if ps, _ := lintProblems(t); len(ps) != 0 {
		t.Errorf("with no limit, lint = %+v", ps)
	}
	if got := mustRun(t, "board"); !strings.Contains(got, "epic limit:    (none)\n") {
		t.Errorf("board should say there is no limit:\n%s", got)
	}
}

// The human lines name every epic that fills a repo.
func TestAHeldSlotNamesEveryEpicThatFillsIt(t *testing.T) {
	initStore(t)
	one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r1")
	mustRun(t, "epic", "move", one, "active")
	mustRun(t, "epic", "move", two, "active")
	parked, plan := addEpicIn(t, "parked", "me/r1"), addEpicIn(t, "plan", "me/r1")
	mustRun(t, "epic", "set", parked, "--successor", plan)
	if one > two {
		one, two = two, one
	}
	got := mustRun(t, "epic", "done", parked)
	if want := "its slot is held (me/r1 by " + one + " + " + two + ")"; !strings.Contains(got, want) {
		t.Errorf("done does not say %q:\n%s", want, got)
	}
}

// overLimitNotes is the `note:` lines about the limit of active epics.
func overLimitNotes(stderr string) []string {
	return slices.DeleteFunc(stderrNotes(stderr), func(n string) bool { return !strings.Contains(n, "over the limit of") })
}

// Every command that writes a task says, in one line and with exit 0, that it
// took a repo past the limit, and says nothing when it adds one more task of an
// epic that is there already.
func TestEveryTaskWritePastTheEpicLimitSaysSo(t *testing.T) {
	batch := func(two string) string {
		return `{"title":"a","epic":"` + two + `","repos":["me/r1"],"lane":"ready"}` + "\n" +
			`{"title":"b","epic":"` + two + `","repos":["me/r1"],"lane":"ready"}` + "\n"
	}
	for _, c := range []struct {
		name string
		// setup files what the write needs, short of the limit, and returns the
		// write: its stdin and its arguments.
		setup func(t *testing.T, two string) (string, []string)
	}{
		{"add", func(_ *testing.T, two string) (string, []string) {
			return "", []string{"add", "more", "-e", two, "-r", "me/r1", "--lane", "ready"}
		}},
		{"add --json", func(_ *testing.T, two string) (string, []string) {
			return "", []string{"--json", "add", "more", "-e", two, "-r", "me/r1"}
		}},
		{"add --batch, by the flags", func(t *testing.T, two string) (string, []string) {
			return titleLines(t, "a", "b"), []string{"add", "--batch", "-", "-e", two, "-r", "me/r1"}
		}},
		{"add --batch", func(_ *testing.T, two string) (string, []string) {
			return batch(two), []string{"add", "--batch", "-"}
		}},
		{"set -e", func(t *testing.T, two string) (string, []string) {
			return "", []string{"set", addTask(t, "loose", "-r", "me/r1"), "-e", two}
		}},
		{"set --add-repo", func(t *testing.T, two string) (string, []string) {
			return "", []string{"set", epicWork(t, two), "--add-repo", "me/r1"}
		}},
		{"move", func(t *testing.T, two string) (string, []string) {
			return "", []string{"move", addTask(t, "shelved", "-e", two, "-r", "me/r1", "--lane", "icebox"), "ready"}
		}},
		{"apply", func(t *testing.T, two string) (string, []string) {
			// apply reopens no terminal lane, so the task waits in one that is not.
			mustRun(t, "config", "set", "epic.ignore_task_lanes", "inbox,icebox")
			id := addTask(t, "not triaged", "-e", two, "-r", "me/r1", "--lane", "inbox")
			return "SetLane-task: " + id + " done\n", []string{"apply", "--on", "open"}
		}},
		{"the next occurrence", func(t *testing.T, two string) (string, []string) {
			mustRun(t, "config", "set", "due.timezone", "UTC")
			return "", []string{"done", addTask(t, "weekly", "-e", two, "-r", "me/r1", "--lane", "icebox", "--due", "2099-01-05", "--repeat", "FREQ=WEEKLY")}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			initExclusiveStore(t)
			one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r2")
			mustRun(t, "epic", "move", one, "active")
			mustRun(t, "epic", "move", two, "active")
			stdin, args := c.setup(t, two)
			if ps, _ := lintProblems(t, "--code", "epic-multi-active"); len(ps) != 0 {
				t.Fatalf("fixture: over the limit before the write: %v", ps)
			}

			_, stderr, code := runSplitIn(t, stdin, args...)
			notes := overLimitNotes(stderr)
			if code != 0 || len(notes) != 1 {
				t.Fatalf("%v: exit %d, stderr %q; want exit 0 and one note about the limit", args, code, stderr)
			}
			for _, want := range []string{"me/r1 2 (", one, two, "-e <epic>`", "`furrow config set epic.max_active_per_repo 2`"} {
				if !strings.Contains(notes[0], want) {
					t.Errorf("note %q lacks %q", notes[0], want)
				}
			}
			if ps, code := lintProblems(t, "--code", "epic-multi-active"); len(ps) != 1 || code != 0 {
				t.Errorf("after the write lint = %v, exit %d; want the state on the board, as a warn", ps, code)
			}

			if _, stderr := mustSplit(t, "add", "one more", "-e", two, "-r", "me/r1"); len(overLimitNotes(stderr)) != 0 {
				t.Errorf("a second task of the same epic: %q, want no note about the limit", stderr)
			}
		})
	}
}

// Both ways out the note prints take the repo back under the limit.
func TestTheCommandsOfTheOverLimitNoteWork(t *testing.T) {
	for _, way := range []string{"refile", "raise"} {
		t.Run(way, func(t *testing.T) {
			initExclusiveStore(t)
			one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r2")
			mustRun(t, "epic", "move", one, "active")
			mustRun(t, "epic", "move", two, "active")
			_, stderr := mustSplit(t, "add", "more", "-e", two, "-r", "me/r1")
			prefix := map[string]string{"refile": "`furrow set ", "raise": "`furrow config set "}[way]
			_, rest, ok := strings.Cut(stderr, prefix)
			command, _, closed := strings.Cut(rest, "`")
			if !ok || !closed {
				t.Fatalf("no %q command in %q", way, stderr)
			}
			command = strings.TrimPrefix(prefix, "`furrow ") + strings.ReplaceAll(command, "<epic>", one)
			mustRun(t, strings.Fields(command)...)
			if ps, _ := lintProblems(t, "--code", "epic-multi-active"); len(ps) != 0 {
				t.Errorf("after `%s`: %v", command, ps)
			}
		})
	}
}

// A changed limit says what it now lets happen, and names the epics it leaves
// past it; the same limit written again says nothing.
func TestConfigSetSaysWhatTheEpicLimitNowLetsHappen(t *testing.T) {
	initStore(t)
	set := func(n string) []string {
		t.Helper()
		_, stderr := mustSplit(t, "config", "set", "epic.max_active_per_repo", n)
		return stderrNotes(stderr)
	}
	const unchecked = "furrow does not check whether they touch the same files"
	one, two := addEpicIn(t, "one", "me/r1"), addEpicIn(t, "two", "me/r1")
	for _, c := range []struct{ limit, want string }{
		{"2", ""}, // what `init` wrote
		{"1", "an active epic now has its repos to itself"},
		{"1", ""},
		{"2", "up to 2 active epics may now change the same repo at once; " + unchecked},
		{"0", "no limit any more: any number of active epics may now change the same repo at once; " + unchecked},
		{"3", "up to 3 active epics may now change the same repo at once; " + unchecked},
	} {
		if got := strings.Join(set(c.limit), "\n"); got != c.want {
			t.Errorf("limit %s: notes = %q, want %q", c.limit, got, c.want)
		}
	}

	mustRun(t, "epic", "move", one, "active")
	mustRun(t, "epic", "move", two, "active")
	ids := []string{one, two}
	slices.Sort(ids)
	want := []string{"an active epic now has its repos to itself", "over the new limit: me/r1 2 (" + strings.Join(ids, ", ") + ") — they stay active"}
	if got := set("1"); !slices.Equal(got, want) {
		t.Errorf("lowered under two active epics: notes = %q, want %q", got, want)
	}
	for _, id := range ids {
		if got := mustRun(t, "--json", "epic", "show", id); !strings.Contains(got, `"lane": "active"`) {
			t.Errorf("a lowered limit must move no epic: %s", got)
		}
	}
}

// epic-empty counts the archive: an epic whose only task was archived has work,
// one nothing was ever filed under does not.
func TestLintWarnsOfAnEpicWithNoTask(t *testing.T) {
	initStore(t)
	empty, standing, archived := addEpic(t, "empty"), addEpic(t, "standing"), addEpic(t, "archived")
	mustRun(t, "epic", "move", standing, "standing")
	task := addTask(t, "finished", "-e", archived, "-r", "me/r1")
	mustRun(t, "done", task)
	mustRun(t, "archive", task, "--yes")
	ps, code := lintProblems(t, "--code", "epic-empty")
	if len(ps) != 1 || ps[0].ID != empty || ps[0].Severity != "warn" || code != 0 {
		t.Errorf("epic-empty = %+v, exit %d; want one warn, about %s", ps, code, empty)
	}
}

// `config set` is the one write a board of another layout takes, so the limit
// changes there, and the note says the repos over it could not be listed. No
// limit leaves none to list.
func TestConfigSetOfTheLimitOnABoardItCannotRead(t *testing.T) {
	initStore(t)
	meta := filepath.Join(os.Getenv(app.EnvDir), "meta.json")
	if err := os.WriteFile(meta, []byte("{\n  \"schema_version\": 1\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr := mustSplit(t, "config", "set", "epic.max_active_per_repo", "1")
	if n := stderrNotes(stderr); len(n) != 2 || !strings.HasPrefix(n[1], "the board could not be read (") || !strings.HasSuffix(n[1], "so the repos over the new limit are not listed") {
		t.Errorf("notes = %q, want what 1 means and that the list could not be made", n)
	}
	_, stderr = mustSplit(t, "config", "set", "epic.max_active_per_repo", "0")
	if n := stderrNotes(stderr); len(n) != 1 || !strings.HasPrefix(n[0], "no limit any more") {
		t.Errorf("notes = %q, want only that there is no limit", n)
	}
}
