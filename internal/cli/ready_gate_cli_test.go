package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// refusedReadyBlocked runs a write that must be refused as ready-blocked with
// not one byte of the board changed, `updated` stamps included.
func refusedReadyBlocked(t *testing.T, args ...string) *core.Error {
	t.Helper()
	dir := os.Getenv(app.EnvDir)
	before := boardBytes(t, dir)
	fe, _, stderr := execCLI(t, "", args...)
	if fe == nil || fe.Kind != core.KindReadyBlocked || fe.Code != core.CodeValidation || fe.Retryable {
		t.Fatalf("%v: got %+v, want an exit-2 %s", args, fe, core.KindReadyBlocked)
	}
	if stderr != "" {
		t.Errorf("%v: a refused write has no result to note:\n%s", args, stderr)
	}
	if boardBytes(t, dir) != before {
		t.Errorf("%v: the refused write changed the board", args)
	}
	return fe
}

// blockedDetails is details.blocked as a caller reads it.
func blockedDetails(t *testing.T, fe *core.Error) string {
	t.Helper()
	raw, err := json.Marshal(fe.Details)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func taskByID(t *testing.T, id string) core.Task {
	t.Helper()
	var task core.Task
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id)), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

// A task with an open dep in a lane `next` reads is a lint error, and the
// board's pre-push check then stops every session's push. The writes that would
// make one were let through with a note that their callers did not read
// (t-jtdg): they are refused, whichever way they get there.
func TestWriteThatWouldBlockAReadyTaskIsRefused(t *testing.T) {
	freezeClock(t)
	initStore(t)
	dep := addTask(t, "dep", "--lane", "backlog")
	waiter := addTask(t, "waiter", "--lane", "backlog", "--dep", dep)

	for _, args := range [][]string{
		{"move", waiter, "in-progress"},
		{"move", waiter, "ready", "--note", "starting"},
		{"set", waiter, "--lane", "ready", "--title", "renamed"},
	} {
		fe := refusedReadyBlocked(t, args...)
		if fe.Subject != waiter || fe.Candidates != nil {
			t.Errorf("%v: subject %q, candidates %q; want the task and no command that only drops its dep", args, fe.Subject, fe.Candidates)
		}
	}
	fe := refusedReadyBlocked(t, "move", waiter, "in-progress")
	if got, want := blockedDetails(t, fe), `{"blocked":[{"id":"`+waiter+`","lane":"in-progress","deps":[{"id":"`+dep+`","lane":"backlog"}]}]}`; got != want {
		t.Errorf("details = %s\nwant      %s", got, want)
	}
	if !strings.Contains(fe.Msg, "nothing was written") || !strings.Contains(fe.Msg, "wait until the dep is done, or drop it if the work no longer needs it") {
		t.Errorf("message = %q", fe.Msg)
	}

	// A dep put on a task that is already in such a lane.
	edge := addTask(t, "edge", "--lane", "ready")
	fe = refusedReadyBlocked(t, "set", edge, "--add-dep", dep)
	want := "furrow set " + edge + " --lane backlog --add-dep " + dep
	if fe.Subject != edge || !slices.Equal(fe.Candidates, []string{want}) || strings.Contains(fe.Msg, "--rm-dep") {
		t.Errorf("--add-dep: subject %q, candidates %q, message %q; want the command %q", fe.Subject, fe.Candidates, fe.Msg, want)
	}
	// The candidate is the whole write or it is not there.
	settled := addTask(t, "settled", "--lane", "backlog")
	mustRun(t, "done", settled)
	mustRun(t, "set", edge, "--add-dep", settled)
	for _, more := range [][]string{{"--value", "3"}, {"--rm-dep", settled}, {"--lane", "in-progress"}} {
		fe = refusedReadyBlocked(t, append([]string{"set", edge, "--add-dep", dep}, more...)...)
		if fe.Candidates != nil || !strings.Contains(fe.Msg, "`--lane backlog`") || strings.Contains(fe.Msg, "furrow set") {
			t.Errorf("--add-dep beside %q: candidates %q leave that out; message %q", more, fe.Candidates, fe.Msg)
		}
	}

	// A close taken back under the task that waited on it.
	closed := addTask(t, "closed", "--lane", "backlog")
	mustRun(t, "done", closed)
	next := addTask(t, "next", "--lane", "ready", "--dep", closed)
	fe = refusedReadyBlocked(t, "move", closed, "backlog")
	if steps := printedCommands(fe.Msg); fe.Subject != next || fe.Candidates != nil ||
		!slices.Equal(steps, []string{"furrow move " + next + " backlog", "furrow set " + next + " --rm-dep " + closed}) {
		t.Errorf("a reopen: subject %q, candidates %q, commands %q", fe.Subject, fe.Candidates, steps)
	}
	if out, code := run(t, "lint", "--code", "ready-blocked"); code != 0 {
		t.Errorf("the refused writes left lint an error:\n%s", out)
	}
}

// Every command the refusals print runs as printed, and the write that was
// refused passes after it.
func TestReadyBlockedRefusalsPrintAWayOn(t *testing.T) {
	freezeClock(t)
	furrow := func(command string) {
		t.Helper()
		mustRun(t, shellWords(command)[1:]...)
	}
	t.Run("move", func(t *testing.T) {
		initStore(t)
		mustRun(t, "config", "set", "mode", "standalone") // no `furrow sync` among the commands
		dep, ice := addTask(t, "dep"), addTask(t, "ice", "--lane", "icebox")
		waiter := addTask(t, "waiter", "--dep", dep, "--dep", ice)
		fe := refusedReadyBlocked(t, "move", waiter, "ready")
		if !strings.Contains(fe.Msg, "unpark "+ice+", ") {
			t.Errorf("waiting does not settle a parked dep: %q", fe.Msg)
		}
		steps := printedCommands(fe.Msg)
		if len(steps) != 1 {
			t.Fatalf("commands %q in %q, want the one --rm-dep", steps, fe.Msg)
		}
		furrow(steps[0])
		mustRun(t, "move", waiter, "ready")
	})
	t.Run("add-dep", func(t *testing.T) {
		initStore(t)
		dep, x, y := addTask(t, "dep"), addTask(t, "x", "--lane", "ready"), addTask(t, "y", "--lane", "in-progress")
		fe := refusedReadyBlocked(t, "set", x, y, "--add-dep", dep)
		if fe.Subject != "" || len(fe.Candidates) != 1 {
			t.Fatalf("two tasks: subject %q, candidates %q", fe.Subject, fe.Candidates)
		}
		furrow(fe.Candidates[0])
		for _, id := range []string{x, y} {
			if task := taskByID(t, id); task.Lane != "backlog" || !slices.Equal(task.Deps, []string{dep}) {
				t.Errorf("%s is in %s with deps %q after the candidate", id, task.Lane, task.Deps)
			}
		}
	})
	t.Run("reopen", func(t *testing.T) {
		initStore(t)
		dep := addTask(t, "dep")
		mustRun(t, "done", dep)
		waiter := addTask(t, "waiter", "--lane", "ready", "--dep", dep)
		// Moved by the same write, the waiting task is not in the lane to leave.
		if both := refusedReadyBlocked(t, "move", dep, waiter, "in-progress").Msg; strings.Contains(both, "furrow move") {
			t.Errorf("a move that would not let the write pass: %q", both)
		}
		furrow(printedCommands(refusedReadyBlocked(t, "move", dep, "backlog").Msg)[0])
		mustRun(t, "move", dep, "backlog")
		if task := taskByID(t, waiter); task.Lane != "backlog" {
			t.Errorf("the waiting task is in %s", task.Lane)
		}
	})
}

// What is judged is the board the write leaves, and only for a task the write
// put there: these all pass.
func TestReadyBlockedRefusalLetsTheRestThrough(t *testing.T) {
	freezeClock(t)
	initStore(t)
	dep := addTask(t, "dep", "--lane", "backlog")

	// add records the task, with the note other new lint errors get.
	out, se, code := runSplit(t, "--json", "add", "born blocked", "--lane", "ready", "--dep", dep)
	var born core.Task
	if err := json.Unmarshal([]byte(out), &born); err != nil || code != 0 || !strings.Contains(se, "raised lint error ready-blocked on "+born.ID) {
		t.Fatalf("add is never refused for this (exit %d, %v):\n%s%s", code, err, out, se)
	}
	// A task that is in the error is not moved on in it, and takes every edit
	// that leaves its lane alone or takes it out of there.
	refusedReadyBlocked(t, "move", born.ID, "in-progress")
	other := addTask(t, "other", "--lane", "backlog")
	for _, args := range [][]string{
		{"set", born.ID, "--title", "renamed"},
		{"note", born.ID, "a word"},
		{"move", born.ID, "ready"},
		{"set", born.ID, "--add-dep", other},
		{"set", born.ID, "--rm-dep", other},
		{"set", born.ID, "--lane", "backlog"},
	} {
		if _, se, code := runSplit(t, args...); code != 0 || strings.Contains(se, "lint error") {
			t.Errorf("%v: exit %d\n%s", args, code, se)
		}
	}
	mustRun(t, "set", born.ID, "--lane", "ready", "--rm-dep", dep)
	mustRun(t, "set", born.ID, "--lane", "backlog", "--add-dep", dep)
	mustRun(t, "done", born.ID) // closing it does not wait
	// One write that settles the dep and starts the task.
	pair := addTask(t, "pair", "--lane", "backlog", "--dep", dep)
	mustRun(t, "done", dep)
	mustRun(t, "move", pair, "ready")
	mustRun(t, "move", dep, pair, "backlog")
}

// Several tasks: one that is blocked refuses them all, every blocked one is
// named, and a selection's preview tags the rows to leave out.
func TestReadyBlockedRefusalOfSeveralTasks(t *testing.T) {
	freezeClock(t)
	initStore(t)
	dep := addTask(t, "dep", "--lane", "backlog")
	free := addTask(t, "free", "--lane", "backlog")
	x := addTask(t, "x", "--lane", "backlog", "--dep", dep)
	y := addTask(t, "y", "--lane", "backlog", "--dep", dep)

	fe := refusedReadyBlocked(t, "move", free, x, y, "ready")
	if details := blockedDetails(t, fe); fe.Subject != "" || !strings.Contains(fe.Msg, x) || !strings.Contains(fe.Msg, y) ||
		!strings.Contains(details, `"id":"`+x+`"`) || !strings.Contains(details, `"id":"`+y+`"`) || strings.Contains(details, free) {
		t.Errorf("subject %q, message %q, details %s", fe.Subject, fe.Msg, details)
	}

	var preview struct {
		Refused  []string `json:"refused"`
		Refusals []struct {
			IDs  []string `json:"ids"`
			Kind string   `json:"kind"`
		} `json:"refusals"`
	}
	read := func(args ...string) {
		t.Helper()
		preview.Refused, preview.Refusals = nil, nil
		if err := json.Unmarshal([]byte(mustRun(t, append([]string{"--json"}, args...)...)), &preview); err != nil {
			t.Fatal(err)
		}
	}
	read("move", "-q", "id:"+free+","+x+","+y, "ready")
	slices.Sort(preview.Refused)
	if want := []string{min(x, y), max(x, y)}; !slices.Equal(preview.Refused, want) || len(preview.Refusals) != 1 || preview.Refusals[0].Kind != core.KindReadyBlocked {
		t.Errorf("preview = %+v, want one refusal of %q", preview, want)
	}

	// A reopen is the dep's fault: the row to leave out is the dep, also when
	// the task that waits on it is in the selection.
	mustRun(t, "done", dep)
	mustRun(t, "move", x, "ready")
	read("move", "-q", "id:"+dep+","+x+","+free, "ready")
	if !slices.Equal(preview.Refused, []string{dep}) {
		t.Errorf("a selection that reopens a dep: refused %q, want %q", preview.Refused, dep)
	}
}

// The refusal is lint's error said earlier, so a board whose policy does not
// call the state an error takes the write.
func TestReadyBlockedRefusalFollowsTheBoardPolicy(t *testing.T) {
	freezeClock(t)
	for name, config := range map[string][]string{
		"re-leveled": {"config", "set", "lint.severity.ready-blocked", "warn"},
		"ignored":    {"config", "set", "lint.ignore_codes", "ready-blocked"},
	} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			dep := addTask(t, "dep", "--lane", "backlog")
			waiter := addTask(t, "waiter", "--lane", "backlog", "--dep", dep)
			edge := addTask(t, "edge", "--lane", "ready")
			refusedReadyBlocked(t, "move", waiter, "ready")
			mustRun(t, config...)
			for _, args := range [][]string{{"move", waiter, "ready"}, {"set", edge, "--add-dep", dep}, {"move", waiter, "in-progress"}} {
				if _, se, code := runSplit(t, args...); code != 0 || strings.Contains(se, "lint error") {
					t.Errorf("%v: exit %d\n%s", args, code, se)
				}
			}
		})
	}
}

// apply reports the refusal as the directive's own outcome and applies the
// others, in the dry run as in the apply.
func TestApplyReportsAReadyBlockedDirective(t *testing.T) {
	freezeClock(t)
	initStore(t)
	dep := addTask(t, "dep", "--lane", "backlog")
	waiter := addTask(t, "waiter", "--lane", "backlog", "--dep", dep)
	free := addTask(t, "free", "--lane", "backlog")
	text := "SetLane-task: " + waiter + " done\nSetLane-task: " + free + " done\n"
	was := boardBytes(t, os.Getenv(app.EnvDir))
	for _, flags := range [][]string{{"--dry-run"}, nil} {
		fe, out := runErrIn(t, text, append([]string{"--json", "apply", "--on", "open", "--source", "o/r#1"}, flags...)...)
		if fe == nil || fe.Kind != core.KindApplyFailed || fe.Code != core.CodeUnhealthy {
			t.Fatalf("%v: got %+v, want apply-failed", flags, fe)
		}
		var res app.ApplyResult
		if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Outcomes) != 2 {
			t.Fatalf("%v: %v\n%s", flags, err, out)
		}
		if o := res.Outcomes[0]; o.Action != "error" || o.Kind != core.KindReadyBlocked || o.Code != int(core.CodeValidation) || !strings.Contains(o.Error, dep) || o.Note != "" {
			t.Errorf("%v: the blocked directive: %+v", flags, o)
		}
		if o := res.Outcomes[1]; o.Action != "moved" || o.To != "in-progress" {
			t.Errorf("%v: the directive beside it: %+v", flags, o)
		}
		if flags != nil && boardBytes(t, os.Getenv(app.EnvDir)) != was {
			t.Error("the dry run wrote to the board")
		}
	}
	if task := taskByID(t, waiter); task.Lane != "backlog" {
		t.Errorf("the refused task is in %s", task.Lane)
	}
	if task := taskByID(t, free); task.Lane != "in-progress" {
		t.Errorf("the other task is in %s", task.Lane)
	}
	// The merge of the same footer closes the task: a close waits on no dep.
	if _, code := runIn(t, text, "apply", "--on", "merge", "--source", "o/r#1"); code != 0 {
		t.Errorf("apply --on merge exit = %d", code)
	}
	if task := taskByID(t, waiter); task.Lane != "done" {
		t.Errorf("after the merge the task is in %s", task.Lane)
	}
}

// On a shared board the dep may be closed already, in a clone this one has not
// synced with, so the message names the sync first. A standalone board has
// nothing to sync with.
func TestReadyBlockedRefusalNamesTheSyncThatSettlesIt(t *testing.T) {
	c := newCloseBoards(t)
	c.on(c.a)
	dep := addTask(t, "dep", "--lane", "backlog")
	waiter := addTask(t, "waiter", "--lane", "backlog", "--dep", dep)
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "sync")
	c.on(c.a)
	mustRun(t, "done", dep)
	mustRun(t, "sync")

	c.on(c.b)
	fe := refusedReadyBlocked(t, "move", waiter, "in-progress")
	if steps := printedCommands(fe.Msg); len(steps) == 0 || steps[0] != "furrow sync" {
		t.Fatalf("commands %q in %q, want the sync first", steps, fe.Msg)
	}
	mustRun(t, "sync")
	mustRun(t, "move", waiter, "in-progress")

	mustRun(t, "config", "set", "mode", "standalone")
	other := addTask(t, "other", "--lane", "backlog", "--dep", waiter)
	if fe = refusedReadyBlocked(t, "move", other, "ready"); strings.Contains(fe.Msg, "sync") {
		t.Errorf("a standalone board has nothing to sync: %q", fe.Msg)
	}
}

// A dep that names no task has no lane, and no wait settles it.
func TestReadyBlockedRefusalOverADepThatIsGone(t *testing.T) {
	freezeClock(t)
	initStore(t)
	mustRun(t, "config", "set", "mode", "standalone")
	waiter := addTask(t, "waiter", "--lane", "backlog")
	addDanglingDep(t, waiter, "t-gone0")
	fe := refusedReadyBlocked(t, "move", waiter, "ready")
	if !strings.Contains(blockedDetails(t, fe), `{"id":"t-gone0","lane":null}`) || !strings.Contains(fe.Msg, "t-gone0 (not on this board)") || strings.Contains(fe.Msg, "wait until") {
		t.Errorf("details %s, message %q", blockedDetails(t, fe), fe.Msg)
	}
	mustRun(t, shellWords(printedCommands(fe.Msg)[0])[1:]...)
	mustRun(t, "move", waiter, "ready")
}

// The lane the refusal names is the board's own: the nearest one back that next
// does not read, or one that parks where the board has no other, and none where
// it has neither.
func TestReadyBlockedRefusalNamesALaneOfTheBoard(t *testing.T) {
	freezeClock(t)
	for name, tc := range map[string]struct {
		order, terminal, next []string
		from, want            string
	}{
		"nearest back": {[]string{"new", "some day", "queue", "doing", "done"}, []string{"done"}, []string{"queue", "doing"}, "doing", "'some day'"},
		"only ahead":   {[]string{"queue", "held", "done"}, []string{"done"}, []string{"queue"}, "queue", "held"},
		"only parked":  {[]string{"queue", "done", "ice"}, []string{"done", "ice"}, []string{"queue"}, "queue", "ice"},
		"none":         {[]string{"queue", "done"}, []string{"done"}, []string{"queue"}, "queue", ""},
	} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			config := fmt.Sprintf("[lanes]\norder = %s\ndefault = %q\ndone = \"done\"\nterminal = %s\n[next]\nlanes = %s\n",
				tomlList(tc.order), tc.order[0], tomlList(tc.terminal), tomlList(tc.next))
			if err := os.WriteFile(filepath.Join(os.Getenv(app.EnvDir), "config.toml"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			dep, id := addTask(t, "dep"), addTask(t, "task", "--lane", tc.from)
			fe := refusedReadyBlocked(t, "set", id, "--add-dep", dep)
			if tc.want == "" {
				if fe.Candidates != nil || strings.Contains(fe.Msg, "--lane") {
					t.Errorf("candidates %q, message %q name a lane the board does not have", fe.Candidates, fe.Msg)
				}
				return
			}
			if want := "furrow set " + id + " --lane " + tc.want + " --add-dep " + dep; !slices.Equal(fe.Candidates, []string{want}) {
				t.Fatalf("candidates %q, want %q", fe.Candidates, want)
			}
			mustRun(t, shellWords(fe.Candidates[0])[1:]...)
		})
	}
}

func tomlList(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = fmt.Sprintf("%q", w)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
