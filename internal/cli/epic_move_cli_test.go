package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// onlyMove decodes the one envelope of an `epic move --json` of one epic: the
// output is an array whatever the count.
func onlyMove(t *testing.T, stdout string, v any) {
	t.Helper()
	var envs []json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("want an array of one envelope (%v):\n%s", err, stdout)
	}
	if err := json.Unmarshal(envs[0], v); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, stdout)
	}
}

// renamedEpicLanes is a board that kept none of the recommended names.
const renamedEpicLanes = `[epic.lanes]
order = ["doing", "next", "later", "always", "finished", "abandoned"]
default = "later"
active = "doing"
standing = "always"
done = "finished"
closed = ["abandoned", "finished"]
`

type epicState struct {
	Lane      string  `json:"lane"`
	Closed    *string `json:"closed"`
	Activated *string `json:"activated"`
	Updated   string  `json:"updated"`
}

func readEpicState(t *testing.T, id string) epicState {
	t.Helper()
	var s epicState
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "show", id)), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// boardFiles is every shard and body of the board, by path.
func boardFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range []string{"tasks", "epics", "bodies"} {
		paths, err := filepath.Glob(filepath.Join(os.Getenv(app.EnvDir), dir, "*"))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			files[p] = string(b)
		}
	}
	return files
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for p, s := range a {
		if b[p] != s {
			return false
		}
	}
	return true
}

// `epic move --json` is an array, one envelope per epic in argument order, and
// a key is there when its event happened: what may open next when the epic left
// the active lane, what it left behind when it closed.
func TestEpicMoveEnvelopes(t *testing.T) {
	initStore(t)
	ea := addEpicIn(t, "epic a", "me/r1")
	eb := addEpicIn(t, "epic b", "me/r2")
	member := addTask(t, "member", "-e", eb)
	keysOf := func(args ...string) []map[string]json.RawMessage {
		t.Helper()
		var envs []map[string]json.RawMessage
		if out := mustRun(t, append([]string{"--json"}, args...)...); json.Unmarshal([]byte(out), &envs) != nil {
			t.Fatalf("%v: not an array of envelopes:\n%s", args, out)
		}
		return envs
	}
	want := func(what string, env map[string]json.RawMessage, changed string, keys ...string) {
		t.Helper()
		var got []string
		for k := range env {
			if k != "before" && k != "after" && k != "changed" {
				got = append(got, k)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, keys) {
			t.Errorf("%s: extra keys %v, want %v", what, got, keys)
		}
		var ch []string
		if json.Unmarshal(env["changed"], &ch) != nil || strings.Join(ch, " ") != changed {
			t.Errorf("%s: changed %s, want [%s]", what, env["changed"], changed)
		}
	}

	envs := keysOf("epic", "move", eb, ea, "active")
	if len(envs) != 2 || !strings.Contains(string(envs[0]["after"]), eb) {
		t.Fatalf("want %s's envelope and then %s's, got %d", eb, ea, len(envs))
	}
	want("into the active lane", envs[0], "activated lane")
	want("already there", keysOf("epic", "move", ea, "active")[0], "")
	want("out of the active lane", keysOf("epic", "move", ea, "someday")[0], "lane", "previous")
	want("between two open lanes", keysOf("epic", "move", ea, "standing")[0], "lane")
	env := keysOf("epic", "move", eb, "dropped", "--activate", ea)[0]
	want("closed, another opened", env, "closed lane", "open_members", "opened", "previous", "successor_resolved")
	if !strings.Contains(string(env["open_members"]), member) {
		t.Errorf("open_members = %s, want %s", env["open_members"], member)
	}
	want("between two closed lanes", keysOf("epic", "move", eb, "achieved")[0], "lane")

	out := mustRun(t, "--ndjson", "epic", "move", ea, eb, "someday")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 2 || !json.Valid([]byte(lines[0])) || !json.Valid([]byte(lines[1])) {
		t.Errorf("--ndjson must print one envelope per line:\n%s", out)
	}
	// `epic done` takes one epic, so it prints one object.
	if out := mustRun(t, "--json", "epic", "done", ea); !strings.HasPrefix(out, "{") {
		t.Errorf("epic done --json must be one object:\n%s", out)
	}
}

// `epic done --json` always carries what may open next and what is left open:
// on an epic that was closed before it answers as the close did, and only the
// stderr note, which tells of a close, is gone.
func TestEpicDoneOnAClosedEpicStillAnswers(t *testing.T) {
	initStore(t)
	older := addEpicIn(t, "older", "me/r1")
	plan := addEpicIn(t, "plan", "me/r1")
	epic := addEpic(t, "epic")
	member := addTask(t, "member", "-e", epic, "-r", "me/r1")
	mustRun(t, "epic", "set", epic, "--successor", plan)
	mustRun(t, "epic", "move", older, "active")
	mustRun(t, "epic", "move", older, "someday", "--activate", epic)

	answers := func(want string) (keys [3]string, stderr string) {
		t.Helper()
		stdout, stderr, code := runSplit(t, "--json", "epic", "done", epic)
		var env map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || code != 0 {
			t.Fatalf("%s: exit %d (%v):\n%s", want, code, err, stdout)
		}
		for i, c := range []struct{ key, id string }{{"previous", older}, {"successor_resolved", plan}, {"open_members", member}} {
			if keys[i] = string(env[c.key]); !strings.Contains(keys[i], c.id) {
				t.Errorf("%s: %s = %q, want it to name %s", want, c.key, keys[i], c.id)
			}
		}
		return keys, stderr
	}
	first, stderr := answers("the close")
	if !strings.Contains(stderr, "1 open member(s)") {
		t.Errorf("the close must disclose the open member:\n%s", stderr)
	}
	for _, from := range []string{"achieved", "dropped"} {
		mustRun(t, "epic", "move", epic, from)
		if again, stderr := answers("again, from " + from); again != first || strings.Contains(stderr, "open member") {
			t.Errorf("from %s: %v, want the close's %v and no note:\n%s", from, again, first, stderr)
		}
	}

	// To a human, only a close and a move out of the active lane say what may
	// open next.
	for _, args := range [][]string{{"epic", "done", epic}, {"epic", "move", epic, "shortlist"}, {"epic", "move", epic, "active"}} {
		if out := mustRun(t, args...); out != epic+"  epic\n" {
			t.Errorf("%v printed more than the epic:\n%s", args, out)
		}
	}
}

// Every command furrow suggests names the board's own lanes, on a board that
// renamed them all.
func TestEpicSuggestionsNameTheBoardsLanes(t *testing.T) {
	initStore(t)
	writeBoardConfig(t, "[epic]\nmax_active_per_repo = 1\n"+renamedEpicLanes)
	old := addEpicIn(t, "old", "me/r1")
	plan := addEpicIn(t, "plan", "me/r1")
	focus := addEpicIn(t, "focus", "me/r1")
	member := addTask(t, "member", "--lane", "ready", "-e", focus, "-r", "me/r1")
	mustRun(t, "epic", "move", old, "doing")

	fe, _ := runErr(t, "epic", "move", focus, "doing")
	if fe == nil || fe.Kind != core.KindEpicActiveClash || !strings.Contains(fe.Msg, "`furrow epic move "+old+" later`") {
		t.Errorf("a held slot = %+v, want the move that frees it", fe)
	}
	if fe, _ = runErr(t, "epic", "move", focus, "active"); fe == nil || fe.Kind != core.KindUnknownLane || !slices.Contains(fe.Candidates, "doing") {
		t.Errorf("a recommended name this board does not have = %+v, want unknown-lane with its own", fe)
	}
	if fe, _ = runErr(t, "epic", "add", "new", "--lane", "doing"); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "`furrow epic move <epic> doing`") {
		t.Errorf("epic add --lane <active> = %+v, want exit 2 naming the move", fe)
	}

	says := func(what, got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("%s does not say %q:\n%s", what, want, got)
		}
	}
	mustRun(t, "epic", "move", old, "later")
	mustRun(t, "epic", "move", focus, "doing")
	says("leaving the active lane", mustRun(t, "epic", "move", focus, "later"), "return with `furrow epic move "+old+" doing`")
	mustRun(t, "epic", "set", focus, "--successor", plan)
	mustRun(t, "epic", "move", focus, "doing")
	says("the close", mustRun(t, "epic", "done", focus), "open with `furrow epic move "+plan+" doing`")
	says("brief on the plan", mustRun(t, "brief"), "`furrow epic move "+plan+" doing`")
	says("a closed successor", errMsg(t, "epic", "set", old, "--successor", focus), "`furrow epic move "+focus+" later`")

	mustRun(t, "epic", "rm", plan, "--force", "--yes")
	says("brief with no plan", mustRun(t, "brief"), "`furrow epic move <id> doing`")
	_, stderr, _ := runSplit(t, "next")
	says("next with nothing active", stderr, "`furrow epic move <id> doing`")
	lint, _ := run(t, "lint")
	says("lint on the open member "+member, lint, "`furrow epic move "+focus+" later`")
	says("lint on the idle repo", lint, "`furrow epic move <id> doing`")

	after := addEpicIn(t, "after", "me/r1")
	mustRun(t, "epic", "move", old, "always")
	says("a plan on a standing epic", errMsg(t, "epic", "set", old, "--successor", after), "`furrow epic move "+old+" later`")
}

func errMsg(t *testing.T, args ...string) string {
	t.Helper()
	fe, _ := runErr(t, args...)
	if fe == nil {
		t.Fatalf("%v must be refused", args)
	}
	return fe.Msg
}

// The lane an epic is created in, through the flag.
func TestEpicAddLaneFlag(t *testing.T) {
	initStore(t)
	id := strings.Fields(mustRun(t, "epic", "add", "inbox", "--lane", "standing"))[0]
	if got := readEpicState(t, id); got.Lane != "standing" {
		t.Errorf("--lane standing put the epic in %q", got.Lane)
	}
	if fe, _ := runErr(t, "epic", "add", "x", "--lane", ""); fe == nil || exitOf(fe) != 2 {
		t.Errorf("--lane '' = %+v, want exit 2", fe)
	}
}

// The three verbs v12 removed are exit 2 and name the move that replaced them,
// in the board's lanes, with or without the flags they used to take.
func TestRemovedEpicVerbsNameTheMove(t *testing.T) {
	initStore(t)
	epic := addEpicIn(t, "an epic", "me/r1")
	for _, board := range []struct{ config, active, def, standing string }{
		{"", "active", "someday", "standing"},
		{renamedEpicLanes, "doing", "later", "always"},
	} {
		writeBoardConfig(t, board.config)
		before := boardFiles(t)
		for verb, lane := range map[string]string{"activate": board.active, "deactivate": board.def, "reopen": board.def} {
			call := "furrow epic move " + epic + " " + lane
			for _, tail := range [][]string{{epic}, {epic, "--note", "user: go"}, {epic, "--json"}, {"an epic"}} {
				fe, _ := runErr(t, append([]string{"epic", verb}, tail...)...)
				if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindUnknownSubcommand ||
					!strings.Contains(fe.Msg, "`"+call+"`") || !slices.Equal(fe.Candidates, []string{"move"}) {
					t.Errorf("epic %s %v = %+v, want exit 2 naming `%s`", verb, tail, fe, call)
				}
			}
			for _, tail := range [][]string{nil, {"--help"}, {"--note", "x", epic}, {"e-nothere"}} {
				fe, _ := runErr(t, append([]string{"epic", verb}, tail...)...)
				if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "`furrow epic move <epic> "+lane+"`") {
					t.Errorf("epic %s %v = %+v, want exit 2 naming the move", verb, tail, fe)
				}
			}
		}
		for _, flag := range []string{"--standing", "--standing=false"} {
			fe, _ := runErr(t, "epic", "set", epic, flag)
			if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "`furrow epic move <epic> "+board.standing+"`") {
				t.Errorf("epic set %s = %+v, want exit 2 naming the move", flag, fe)
			}
		}
		if !sameFiles(before, boardFiles(t)) {
			t.Error("a removed command wrote the board")
		}
	}
	if out := mustRun(t, "epic", "--help"); strings.Contains(out, "\n  reopen ") || strings.Contains(out, "\n  activate ") {
		t.Errorf("epic --help still lists a removed verb:\n%s", out)
	}
}

// The flags that kept a repo list on an epic are gone, and each names the write
// that gives an epic a repo. `epic add` still reads a title starting with `-`
// as its own mistake.
func TestTheRepoFlagsOfAnEpicNameItsTasks(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "epic")
	before := boardFiles(t)
	for _, args := range [][]string{
		{"epic", "add", "new", "-r", "o/r"}, {"epic", "add", "-r", "o/r", "new"}, {"epic", "add", "new", "--repo=o/r"},
		{"epic", "set", epic, "--add-repo", "o/r"}, {"epic", "set", epic, "--rm-repo", "o/r"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "`furrow add \"<title>\" -e <epic> -r <repo>`") {
			t.Errorf("%v = %+v, want exit 2 naming the task that gives the epic a repo", args, fe)
		}
	}
	if fe, _ := runErr(t, "epic", "add", "-rough idea"); fe == nil || !strings.Contains(fe.Msg, "needs a `--` separator") {
		t.Errorf("epic add '-rough idea' = %+v, want the `--` separator named", fe)
	}
	if !sameFiles(before, boardFiles(t)) {
		t.Error("a removed flag wrote the board")
	}
}

// While [epic.lanes] has a mistake, every command that would write an epic's
// lane is exit 2, says which key, and writes nothing. The rest of the board
// goes on: a task's lane is not an epic's, and `epic set` writes no lane.
func TestABrokenEpicLaneTableStopsOnlyLaneWrites(t *testing.T) {
	initStore(t)
	epic := addEpicIn(t, "an epic", "me/r1")
	next := addEpicIn(t, "next", "me/r1")
	task := addTask(t, "a task", "--lane", "ready", "-e", epic)
	writeBoardConfig(t, "[epic.lanes]\nactive = \"nope\"\n")

	before := boardFiles(t)
	for _, args := range [][]string{
		{"epic", "add", "new"},
		{"epic", "add", "new", "--lane", "standing"},
		{"epic", "move", epic, "active"},
		{"epic", "move", epic, next, "someday", "--note", "why"},
		{"epic", "move", epic, "dropped", "--activate", next},
		{"epic", "done", epic},
		{"epic", "done", epic, "--activate", next},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "epic.lanes.active") {
			t.Errorf("%v = %+v, want exit 2 naming epic.lanes.active", args, fe)
		}
	}
	if !sameFiles(before, boardFiles(t)) {
		t.Error("a refused command wrote the board")
	}

	added := addTask(t, "another task")
	mustRun(t, "move", task, "backlog")
	mustRun(t, "done", added)
	mustRun(t, "epic", "set", epic, "--title", "renamed")
}

// Renaming a lane, as `epic move --help` lays it out: add the new name to the
// order (and to `closed` for a closed lane), move the epics, point the role at
// it, remove the old one. No epic loses a stamp on the way, and the board has
// no lint finding at the end. The active lane is renamed on a board whose repo
// already holds two active epics — the order of the steps is what lets it.
func TestRenamingAnEpicLaneKeepsItsEpicsAsTheyWere(t *testing.T) {
	for _, c := range []struct {
		name, old, new string
		steps          [][2]string // before the move
		after          [][2]string // after it
	}{
		{"the done lane", "achieved", "finished",
			[][2]string{{"order", "active,shortlist,someday,standing,finished,achieved,dropped"}, {"closed", "finished,achieved,dropped"}},
			[][2]string{{"done", "finished"}, {"closed", "finished,dropped"}, {"order", "active,shortlist,someday,standing,finished,dropped"}}},
		{"the active lane", "active", "doing",
			[][2]string{{"order", "doing,active,shortlist,someday,standing,achieved,dropped"}},
			[][2]string{{"active", "doing"}, {"order", "doing,shortlist,someday,standing,achieved,dropped"}}},
		{"a lane with no role", "shortlist", "soon",
			[][2]string{{"order", "active,soon,shortlist,someday,standing,achieved,dropped"}},
			[][2]string{{"order", "active,soon,someday,standing,achieved,dropped"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			clockAt(t, 9)
			initStore(t)
			var ids []string
			for _, title := range []string{"one", "two"} {
				id := addEpic(t, title)
				mustRun(t, "epic", "move", id, "active")
				mustRun(t, "epic", "move", id, c.old)
				ids = append(ids, id)
			}
			if c.old == "active" {
				// Both use me/one now: no move would let the second one in.
				for _, id := range ids {
					addTask(t, "work in one", "-e", id, "-r", "me/one")
				}
			}
			was := map[string]epicState{}
			for _, id := range ids {
				was[id] = readEpicState(t, id)
			}

			clockAt(t, 12)
			for _, s := range c.steps {
				mustRun(t, "config", "set", "epic.lanes."+s[0], s[1])
			}
			mustRun(t, append(append([]string{"epic", "move"}, ids...), c.new)...)
			for _, s := range c.after {
				mustRun(t, "config", "set", "epic.lanes."+s[0], s[1])
			}

			for _, id := range ids {
				got, want := readEpicState(t, id), was[id]
				if got.Lane != c.new {
					t.Errorf("%s is in %q, want %q", id, got.Lane, c.new)
				}
				if (got.Closed == nil) != (want.Closed == nil) || got.Closed != nil && *got.Closed != *want.Closed {
					t.Errorf("%s: the rename moved closed: %v, was %v", id, got.Closed, want.Closed)
				}
				if got.Activated == nil || *got.Activated != *want.Activated {
					t.Errorf("%s: the rename moved activated: %v, was %v", id, got.Activated, want.Activated)
				}
			}
			if closed := c.old == "achieved"; closed != (was[ids[0]].Closed != nil) {
				t.Errorf("fixture: closed = %v", was[ids[0]].Closed)
			}
			ps, _ := lintProblems(t)
			for _, p := range ps {
				if p.Code == "epic-empty" && c.old != "active" {
					continue // no task was filed under them, before the rename either
				}
				if p.Code != "epic-multi-active" || c.old != "active" {
					t.Errorf("lint after the rename: %+v", p)
				}
			}
		})
	}
}
