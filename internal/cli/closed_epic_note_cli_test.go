package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// closedEpicNotes is the stderr lines about a closed epic.
func closedEpicNotes(stderr string) []string {
	var lines []string
	for line := range strings.Lines(stderr) {
		if strings.Contains(line, " is closed, and this files ") {
			lines = append(lines, strings.TrimSuffix(line, "\n"))
		}
	}
	return lines
}

// `add -e` and `set -e` filed an open task under a closed epic at exit 0 and said
// nothing. `furrow next` keeps to the active epics, so only lint's epic-closed told
// anyone, later. The write still goes through, and one note names the epic, the
// tasks and the line that files them elsewhere.
func TestFilingAnOpenTaskUnderAClosedEpicSaysSo(t *testing.T) {
	initStore(t)
	open := addEpic(t, "at work")
	closed := addEpic(t, "over")
	dropped := addEpic(t, "given up")
	mustRun(t, "epic", "done", closed)
	mustRun(t, "epic", "move", dropped, "dropped")
	reopen := "`furrow epic move " + closed + " someday`"

	// one checks the single note of a command that filed ids in closed.
	one := func(t *testing.T, stderr, count string, ids ...string) {
		t.Helper()
		notes := closedEpicNotes(stderr)
		if len(notes) != 1 {
			t.Fatalf("%d notes on a closed epic, want 1:\n%s", len(notes), stderr)
		}
		refile := "`furrow set " + strings.Join(ids, " ") + " -e <epic>`"
		for _, want := range []string{"note: epic " + closed + " is closed", count + " open task(s)", refile, reopen} {
			if !strings.Contains(notes[0], want) {
				t.Errorf("the note lacks %q: %s", want, notes[0])
			}
		}
	}
	none := func(t *testing.T, stderr string) {
		t.Helper()
		if notes := closedEpicNotes(stderr); len(notes) != 0 {
			t.Errorf("a note on a closed epic: %q", notes)
		}
	}

	t.Run("add -e", func(t *testing.T) {
		stdout, stderr := mustSplit(t, "--json", "add", "late", "-e", closed)
		one(t, stderr, "1", parseAddID(t, stdout))
	})
	t.Run("set -e", func(t *testing.T) {
		a, b := addTask(t, "a"), addTask(t, "b", "-e", open)
		_, stderr := mustSplit(t, "set", a, b, "-e", closed)
		one(t, stderr, "2", a, b)
	})
	t.Run("set -q -e, the preview and the write", func(t *testing.T) {
		id := addTask(t, "picked", "-l", "pick")
		stdout, stderr := mustSplit(t, "set", "-q", "label:pick", "-e", closed)
		if !strings.Contains(stdout, "would set 1 task(s)") {
			t.Errorf("stdout = %q, want a preview", stdout)
		}
		one(t, stderr, "1", id)
		_, stderr = mustSplit(t, "set", "-q", "label:pick", "-e", closed, "--yes")
		one(t, stderr, "1", id)
	})
	t.Run("many tasks", func(t *testing.T) {
		batch := strings.Repeat(`{"title":"one of many","epic":"`+closed+`"}`+"\n", 4)
		_, stderr, code := runSplitIn(t, batch, "add", "--batch", "-")
		if code != 0 {
			t.Fatalf("add --batch exit = %d:\n%s", code, stderr)
		}
		one(t, stderr, "4", "<id>...")
		if !strings.Contains(stderr, "+1 more") {
			t.Errorf("the note names three ids and counts the rest: %s", stderr)
		}
	})
	t.Run("one line per epic", func(t *testing.T) {
		batch := `{"title":"a","epic":"` + closed + `"}` + "\n" +
			`{"title":"b","epic":"` + dropped + `"}` + "\n" +
			`{"title":"c","epic":"` + open + `"}` + "\n"
		_, stderr, code := runSplitIn(t, batch, "add", "--batch", "-")
		notes := closedEpicNotes(stderr)
		if code != 0 || len(notes) != 2 || !strings.Contains(stderr, "epic "+closed) || !strings.Contains(stderr, "epic "+dropped) {
			t.Errorf("exit %d, notes %q; want one for %s and one for %s", code, notes, closed, dropped)
		}
	})
	t.Run("the next occurrence of a close", func(t *testing.T) {
		id := addTask(t, "daily", "--due", futureDay(), "--repeat", "daily")
		stdout, stderr := mustSplit(t, "--json", "set", id, "--lane", "done", "-e", closed)
		var env []struct {
			Report struct {
				Created string `json:"occurrence"`
			} `json:"repeat_report"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || len(env) != 1 || env[0].Report.Created == "" {
			t.Fatalf("no occurrence in %s (%v)", stdout, err)
		}
		one(t, stderr, "1", env[0].Report.Created)
	})

	// lint's epic-closed is quiet about these, and so is the write.
	t.Run("no note", func(t *testing.T) {
		done := addTask(t, "finished")
		mustRun(t, "done", done)
		member := addTask(t, "a member", "-e", closed)
		for _, args := range [][]string{
			{"add", "born done", "--lane", "done", "-e", closed},
			{"add", "parked", "--lane", "icebox", "-e", closed},
			{"set", done, "-e", closed},
			{"set", addTask(t, "closing"), "--lane", "done", "-e", closed},
			{"set", "-q", "id:" + done, "-e", closed},
			{"add", "at work", "-e", open},
			{"set", member, "-e", open},
			{"set", addTask(t, "another member", "-e", closed), "--value", "3"},
		} {
			_, stderr := mustSplit(t, args...)
			none(t, stderr)
		}
	})
}
