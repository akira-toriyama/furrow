package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// spacedLanes is the recommended board with every lane named in two words, which
// the config takes and every read and write works with, and one more lane that a
// footer can name: it takes one word.
const spacedLanes = `[lanes]
order = ["in tray", "not yet", "to do", "in progress", "q&a", "on hold", "all done", "on ice", "thrown out"]
default = "in tray"
done = "all done"
terminal = ["all done", "on ice", "on hold", "thrown out"]
[next]
lanes = ["to do", "in progress"]
[start]
ignore_lanes = ["in progress", "on ice", "thrown out"]
[due]
ignore_lanes = ["on ice", "thrown out"]
[revisit]
watch_lanes = ["on hold"]
[epic]
max_active_per_repo = 1
ignore_task_lanes = ["on ice"]
dropped_task_lanes = ["thrown out"]
[epic.lanes]
order = ["in work", "coming up", "not now", "always on", "all done", "let go"]
default = "not now"
active = "in work"
standing = "always on"
done = "all done"
closed = ["all done", "let go"]
`

// A command is printed to be pasted, so a lane named in two words is one word of
// it (core.ShellQuote). Each case brings the board to one message, and every
// command there that names a lane runs as printed, its <placeholders> filled in.
func TestPrintedCommandsNameALaneAsOneWord(t *testing.T) {
	for _, c := range []struct {
		name string
		// say returns the message, and what its <placeholders> stand for.
		say  func(t *testing.T) (msg string, fill map[string]string)
		want []string // the lanes the commands name, in order
	}{
		{"next, with no active epic in the repo", func(t *testing.T) (string, map[string]string) {
			e := epicWith(t, "Alpha", "o/r")
			return nextNotes(t, "-r", "o/r"), map[string]string{"<id>": e}
		}, []string{"in work"}},
		{"next, with no active epic on the board", func(t *testing.T) (string, map[string]string) {
			e := epicWith(t, "Alpha", "o/r")
			return nextNotes(t), map[string]string{"<id>": e}
		}, []string{"in work"}},
		{"next, with work in no lane it reads", func(t *testing.T) (string, map[string]string) {
			x := addTask(t, "x", "--lane", "not yet")
			return nextNotes(t), map[string]string{"<id>": x}
		}, []string{"to do", "not yet"}},
		{"lint, of one idle repo", func(t *testing.T) (string, map[string]string) {
			e := epicWith(t, "Alpha", "o/r")
			return oneFinding(t, "epic-no-active"), map[string]string{"<id>": e, "<repo>": "o/r"}
		}, []string{"in work"}},
		{"lint, of two idle repos", func(t *testing.T) (string, map[string]string) {
			e := epicWith(t, "Alpha", "o/r", "o/q")
			return oneFinding(t, "epic-no-active"), map[string]string{"<id>": e, "<repo>": "o/r"}
		}, []string{"in work"}},
		{"lint, of an open task in a closed epic", func(t *testing.T) (string, map[string]string) {
			e := epicWith(t, "Alpha", "o/r")
			mustRun(t, "epic", "done", e)
			return oneFinding(t, "epic-closed"), nil
		}, []string{"not now"}},
		{"lint, of a repo over the limit", func(t *testing.T) (string, map[string]string) {
			a, b := addEpic(t, "Alpha"), epicWith(t, "Beta", "o/r")
			mustRun(t, "epic", "move", a, b, "in work")
			addTask(t, "x", "-e", a, "-r", "o/r")
			return oneFinding(t, "epic-multi-active"), map[string]string{"<id>...": a}
		}, []string{"not now"}},
		{"lint, of epics whose close was lost", func(t *testing.T) (string, map[string]string) {
			stampClosed(t, addEpic(t, "Alpha"), "2026-12-01T00:00:00Z")
			stampClosed(t, addEpic(t, "Beta"), "2026-12-01T00:00:00Z")
			return oneFinding(t, "epic-open-closed"), nil
		}, []string{"all done"}},
		{"lint, of a standing epic with a successor", func(t *testing.T) (string, map[string]string) {
			a, b := addEpic(t, "Alpha"), addEpic(t, "Beta")
			mustRun(t, "epic", "set", a, "--successor", b)
			editShard(t, "epics/"+a+".json", func(m map[string]any) { m["lane"] = "always on" })
			return oneFinding(t, "epic-successor-standing"), nil
		}, []string{"not now"}},
		{"lint, of an epic with no task that another waits on", func(t *testing.T) (string, map[string]string) {
			a, b := addEpic(t, "Alpha"), epicWith(t, "Beta", "o/r")
			mustRun(t, "epic", "set", b, "--add-dep", a)
			return oneFinding(t, "epic-empty"), nil
		}, []string{"let go"}},
		{"lint, of a task past its start", func(t *testing.T) (string, map[string]string) {
			addTask(t, "x", "--start", "2026-06-01")
			return oneFinding(t, "start-passed"), nil
		}, []string{"in progress"}},
		{"lint, of a rule on a closed task", func(t *testing.T) (string, map[string]string) {
			x := addTask(t, "x", "--due", "2126-06-01", "--repeat", "weekly", "--lane", "to do")
			editShard(t, "tasks/"+x+".json", func(m map[string]any) { m["lane"] = "all done" })
			return oneFinding(t, "repeat-on-closed"), nil
		}, []string{"in tray"}},
		{"set, of a rule on a closed task", func(t *testing.T) (string, map[string]string) {
			x := addTask(t, "x", "--due", "2126-06-01")
			mustRun(t, "done", x)
			return refusal(t, "set", x, "--repeat", "weekly"), nil
		}, []string{"in tray"}},
		{"revisit, of an epic whose work was dropped", func(t *testing.T) (string, map[string]string) {
			e := addEpic(t, "Alpha")
			mustRun(t, "move", addTask(t, "x", "-e", e), "thrown out")
			mustRun(t, "epic", "move", e, "in work")
			return mustRun(t, "revisit", "--epics"), nil
		}, []string{"let go", "always on"}},
		{"epic add, into the active lane", func(t *testing.T) (string, map[string]string) {
			return refusal(t, "epic", "add", "Beta", "--lane", "in work"), map[string]string{"<epic>": addEpic(t, "Alpha")}
		}, []string{"in work"}},
		{"epic set, of a closed successor", func(t *testing.T) (string, map[string]string) {
			a, b := addEpic(t, "Alpha"), addEpic(t, "Beta")
			mustRun(t, "epic", "done", b)
			return refusal(t, "epic", "set", a, "--successor", b), nil
		}, []string{"not now"}},
		{"epic set, of a successor on a standing epic", func(t *testing.T) (string, map[string]string) {
			a, b := addEpic(t, "Alpha"), addEpic(t, "Beta")
			mustRun(t, "epic", "move", a, "always on")
			return refusal(t, "epic", "set", a, "--successor", b), nil
		}, []string{"not now"}},
		{"epic set, with the flag the standing lane replaced", func(t *testing.T) (string, map[string]string) {
			a := addEpic(t, "Alpha")
			return refusal(t, "epic", "set", a, "--standing"), map[string]string{"<epic>": a}
		}, []string{"always on"}},
		{"epic activate, which the move replaced", func(t *testing.T) (string, map[string]string) {
			return refusal(t, "epic", "activate", addEpic(t, "Alpha")), nil
		}, []string{"in work"}},
		{"epic move, of several with --activate", func(t *testing.T) (string, map[string]string) {
			a, b, next := addEpic(t, "Alpha"), addEpic(t, "Beta"), addEpic(t, "Gamma")
			return refusal(t, "epic", "move", a, b, "let go", "--activate", next), map[string]string{"<epic>": next}
		}, []string{"in work"}},
		{"epic move, to a slot that is held", func(t *testing.T) (string, map[string]string) {
			a, b := epicWith(t, "Alpha", "o/r"), epicWith(t, "Beta", "o/r")
			mustRun(t, "epic", "move", a, "in work")
			return refusal(t, "epic", "move", b, "in work"), nil
		}, []string{"not now"}},
		{"epic done, with a successor", func(t *testing.T) (string, map[string]string) {
			a, b := epicWith(t, "Alpha", "o/r"), epicWith(t, "Beta", "o/r")
			mustRun(t, "epic", "set", a, "--successor", b)
			return mustRun(t, "epic", "done", a), nil
		}, []string{"in work"}},
		{"epic done, with a previous epic", func(t *testing.T) (string, map[string]string) {
			a, b := epicWith(t, "Alpha", "o/r"), epicWith(t, "Beta", "o/r")
			mustRun(t, "epic", "move", b, "in work")
			mustRun(t, "epic", "move", b, "not now")
			mustRun(t, "epic", "move", a, "in work")
			return mustRun(t, "epic", "done", a), nil
		}, []string{"in work"}},
		{"brief, with a plan", func(t *testing.T) (string, map[string]string) {
			a, b := epicWith(t, "Alpha", "o/r"), epicWith(t, "Beta", "o/r")
			mustRun(t, "epic", "set", a, "--successor", b)
			mustRun(t, "epic", "done", a)
			return mustRun(t, "brief"), nil
		}, []string{"in work"}},
		{"brief, with an epic to pick", func(t *testing.T) (string, map[string]string) {
			e := epicWith(t, "Alpha", "o/r")
			return mustRun(t, "brief"), map[string]string{"<id>": e}
		}, []string{"in work"}},
		{"apply, of a footer that does not reopen", func(t *testing.T) (string, map[string]string) {
			x := addTask(t, "x", "--lane", "on ice")
			fe, _, stderr := execCLI(t, "SetLane-task: "+x+" q&a\n", "apply", "--on", "merge")
			if fe != nil {
				t.Fatal(fe)
			}
			return stderr, nil
		}, []string{"q&a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			if err := os.WriteFile(filepath.Join(os.Getenv(app.EnvDir), "config.toml"), []byte(spacedLanes), 0o600); err != nil {
				t.Fatal(err)
			}
			msg, fill := c.say(t)
			var got []string
			for _, m := range regexp.MustCompile("`(furrow [^`]+)`").FindAllStringSubmatch(msg, -1) {
				line := m[1]
				lane := spacedLaneIn(line)
				if lane == "" {
					continue
				}
				got = append(got, lane)
				for hole, id := range fill {
					line = strings.ReplaceAll(line, hole, id)
				}
				if !strings.HasSuffix(line, " '"+lane+"'") {
					t.Errorf("`%s` does not quote the lane %q", line, lane)
					continue
				}
				mustRun(t, shellWords(line)[1:]...)
			}
			if strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Errorf("the commands name %q, want %q:\n%s", got, c.want, msg)
			}
		})
	}
}

// spacedLaneIn is the lane of spacedLanes that ends a printed command, quoted or
// not, "" when none does.
func spacedLaneIn(line string) string {
	line = strings.TrimSuffix(line, "'")
	for _, lane := range []string{"in tray", "not yet", "to do", "in progress", "q&a", "in work", "not now", "always on", "all done", "let go"} {
		if strings.HasSuffix(line, lane) {
			return lane
		}
	}
	return ""
}

// epicWith is an epic with a task in each repo, in the lane new tasks enter.
func epicWith(t *testing.T, title string, repos ...string) string {
	t.Helper()
	e := addEpic(t, title)
	for _, r := range repos {
		addTask(t, "its work", "-e", e, "-r", r)
	}
	return e
}

func refusal(t *testing.T, args ...string) string {
	t.Helper()
	fe, _ := runErr(t, args...)
	if fe == nil {
		t.Fatalf("%q must be refused", args)
	}
	return fe.Msg
}
