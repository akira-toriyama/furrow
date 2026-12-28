package cli

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// lsDraftsRemedy is the read the hidden-drafts note of an unfiltered `ls` names.
const lsDraftsRemedy = "furrow ls -q is:draft --all-repos"

// noteLine is the command the stderr note holding what names, as the words a
// shell passes, and the number the note counts.
func noteLine(t *testing.T, stderr, what string) (line []string, n int) {
	t.Helper()
	for note := range strings.Lines(stderr) {
		counted, cmd, ok := strings.Cut(strings.TrimSpace(note), " — furrow ")
		if !ok || !strings.Contains(counted, what) {
			continue
		}
		cmd, _, _ = strings.Cut(cmd, " (to give one a repo")
		n, err := strconv.Atoi(strings.Fields(strings.TrimPrefix(counted, "note: "))[0])
		if err != nil {
			t.Fatalf("note %q opens with no count", note)
		}
		return shellWords(cmd), n
	}
	t.Fatalf("no note on %q in:\n%s", what, stderr)
	return nil, 0
}

// rowTitles is the titles of a listing read's --json rows.
func rowTitles(t *testing.T, line []string) []string {
	t.Helper()
	var rows []struct{ Title string }
	if err := json.Unmarshal([]byte(mustRun(t, append([]string{"--json"}, line...)...)), &rows); err != nil {
		t.Fatalf("%v: %v", line, err)
	}
	titles := make([]string, len(rows))
	for i, r := range rows {
		titles[i] = r.Title
	}
	return titles
}

// The hidden-drafts note named `furrow ls -q is:draft --all-repos` whatever the
// read, so after `ls --archived`, `ls --all` or a filter it listed other drafts, or
// none. It keeps the read's flags, and lists as many drafts as it counts, each one
// of them.
func TestTheDraftsNoteListsTheDraftsItCounts(t *testing.T) {
	initStore(t)
	e, other := addEpic(t, "the plan"), addEpic(t, "other plan")
	mustRun(t, "epic", "move", e, "active")
	draft := func(title, lane string, more ...string) string {
		return addTask(t, append([]string{title, "--draft", "--lane", lane}, more...)...)
	}
	draft("queued", "ready", "--unfiled")
	draft("queued x", "ready", "--unfiled", "-l", "x")
	draft("planned x", "ready", "-e", e, "-l", "x")
	draft("elsewhere", "ready", "-e", other)
	draft("inbox", "inbox", "-e", e)
	draft("handed here", "ready", "-e", e, "--assignee-repo", "o/a", "-l", "x")
	mustRun(t, "done", draft("closed", "ready", "-e", e))
	mustRun(t, "archive", draft("retired", "done", "-e", e), "--yes")
	addTask(t, "of the repo", "-r", "o/a", "--lane", "ready", "-e", e)
	mustRun(t, "config", "set", "default_repo", "o/a")

	for _, c := range []struct {
		args []string
		line string
	}{
		{[]string{"ls"}, "ls -q is:draft --all-repos"},
		{[]string{"ls", "-q", "is:draft"}, "ls -q is:draft --all-repos"},
		{[]string{"ls", "--all", "-n1"}, "ls --all -q is:draft --all-repos"},
		{[]string{"ls", "--archived"}, "ls --archived -q is:draft --all-repos"},
		{[]string{"ls", "--archived", "--tree"}, "ls --archived -q is:draft --all-repos"},
		{[]string{"ls", "--lane", "ready,done", "-r", "o/a"}, "ls --lane ready,done -q is:draft --all-repos"},
		{[]string{"ls", "-e", "the plan", "-l", "x", "-q", "is:open"}, "ls -e the plan -l x -q is:open -q is:draft --all-repos"},
		{[]string{"next"}, "next -q is:draft -assignee-repo:o/a --all-repos"},
		{[]string{"next", "-l", "x"}, "next -l x -q is:draft -assignee-repo:o/a --all-repos"},
		{[]string{"next", "--all-epics", "--lanes", "inbox,ready", "-q", "-label:x"}, "next --all-epics --lanes inbox,ready -q -label:x -q is:draft --all-repos"},
		{[]string{"next", "-e", e, "--lanes", "ready"}, "ls -e " + e + " --lane ready -q is:draft -assignee-repo:o/a --all-repos"},
		{[]string{"brief", "-e", e, "-l", "x"}, "ls -e " + e + " -l x -q is:draft -assignee-repo:o/a --all-repos"},
		{[]string{"brief", "-e", other}, "ls -e " + other + " -q is:draft --all-repos"},
	} {
		_, stderr := mustSplit(t, c.args...)
		line, n := noteLine(t, stderr, "draft(s) hidden")
		if got := strings.Join(line, " "); got != c.line {
			t.Errorf("%v names `%s`, want `%s`", c.args, got, c.line)
		}
		if got := rowTitles(t, line); len(got) != n {
			t.Errorf("%v counts %d, and `%s` lists %q", c.args, n, strings.Join(line, " "), got)
		}
		// `set` refuses an archived task, so the note does not send one there.
		if archived := strings.Contains(c.line, "--archived"); archived == strings.Contains(stderr, draftRepoRemedy) {
			t.Errorf("%v: the write that gives a draft a repo belongs on every note but the archive's:\n%s", c.args, stderr)
		}
	}
	if _, stderr := mustSplit(t, "search", "retired", "--archived"); !strings.Contains(stderr, "note: 1 draft(s) hidden — furrow search --archived -q is:draft --all-repos retired\n") {
		t.Errorf("search --archived: stderr = %q", stderr)
	}
}

// The notes of `ls` and the two searches on what a read left out named `furrow
// search ... --all-repos`, and typed so it searched for three dots. The line has
// the read's own term and filters, and lists as many more rows as the note counts.
func TestANoteOnHiddenRowsNamesALineThatListsThem(t *testing.T) {
	elsewhereBoard(t)
	addTask(t, "an -otter's den", "-r", "me/other", "-e", addEpic(t, "an -otter's den, the plan"))
	mustRun(t, "done", addTask(t, "otter closed", "-r", "me/demo", "-l", "river", "--unfiled"))

	const (
		drafts, outside, closed = "draft(s) hidden", "outside me/demo", "closed task(s)"
		archived, board         = "archived task(s) also", "on the board also"
		epics, tasks            = "epic(s) also", "task(s) also"
	)
	for _, c := range []struct {
		args  []string
		lines map[string]string // what a note counts: the line it names
	}{
		{[]string{"ls"}, map[string]string{
			drafts: "ls -q is:draft --all-repos", outside: "ls --all-repos", closed: "ls --all"}},
		{[]string{"ls", "-l", "river", "-q", "otter", "--tree"}, map[string]string{
			outside: "ls -l river -q otter --all-repos", closed: "ls -l river -q otter --all"}},
		{[]string{"ls", "--archived", "-n1"}, map[string]string{outside: "ls --archived --all-repos"}},
		{[]string{"search", "otter"}, map[string]string{
			drafts: "search -q is:draft --all-repos otter", outside: "search --all-repos otter",
			archived: "search --archived --all-repos otter", epics: "epic search --all-repos otter"}},
		{[]string{"search", "otter", "--archived"}, map[string]string{
			outside: "search --archived --all-repos otter", board: "search --all-repos otter", epics: "epic search --all-repos otter"}},
		{[]string{"search", "otter", "other", "-r", "me/demo", "--all-matches"}, map[string]string{
			outside: "search --all-repos 'otter other'"}},
		{[]string{"search", "--regex", "otter (other|barge|retired)", "-l", "river", "-n1"}, map[string]string{
			outside:  "search -l river --regex --all-repos 'otter (other|barge|retired)'",
			archived: "search -l river --regex --archived --all-repos 'otter (other|barge|retired)'",
			epics:    "epic search -l river --regex --all-repos 'otter (other|barge|retired)'"}},
		{[]string{"search", "otter", "--lane", "inbox,done", "-q", "-label:river"}, map[string]string{
			drafts:   "search --lane inbox,done -q -label:river -q is:draft --all-repos otter",
			outside:  "search --lane inbox,done -q -label:river --all-repos otter",
			archived: "search --lane inbox,done -q -label:river --archived --all-repos otter"}},
		{[]string{"search", "other", "-e", "otter barge"}, map[string]string{outside: "search -e 'otter barge' --all-repos other"}},
		{[]string{"search", "--", "-otter's den"}, map[string]string{
			outside: `search --all-repos -- '-otter'\''s den'`, epics: `epic search --all-repos -- '-otter'\''s den'`}},
		{[]string{"epic", "search", "otter"}, map[string]string{
			outside: "epic search --all-repos otter", tasks: "search --all-repos otter"}},
		{[]string{"epic", "search", "--regex", "otter (other|barge)", "-l", "river"}, map[string]string{
			outside: "epic search -l river --regex --all-repos 'otter (other|barge)'",
			tasks:   "search -l river --regex --all-repos 'otter (other|barge)'"}},
	} {
		_, stderr := mustSplit(t, c.args...)
		if n := strings.Count(stderr, " — furrow "); n != len(c.lines) {
			t.Errorf("%v prints %d notes with a line, want %d:\n%s", c.args, n, len(c.lines), stderr)
		}
		for what, want := range c.lines {
			if !strings.Contains(stderr, " — furrow "+want+"\n") && !strings.Contains(stderr, " — furrow "+want+draftRepoRemedy+"\n") {
				t.Errorf("%v names no `furrow %s`:\n%s", c.args, want, stderr)
				continue
			}
			line, n := noteLine(t, stderr, what)
			got := rowTitles(t, line)
			if what == outside || what == closed {
				// The line lifts the scope or the open-only default of the read, so it
				// lists the read's rows and the drafts beside the ones counted.
				listed := rowTitles(t, slices.DeleteFunc(slices.Clone(c.args), func(a string) bool {
					return a == "--tree" || a == "-n1" // the rows alone, all of them
				}))
				if draftsLine := c.lines[drafts]; what == outside && draftsLine != "" {
					listed = append(listed, rowTitles(t, shellWords(draftsLine))...)
				}
				got = slices.DeleteFunc(got, func(title string) bool { return slices.Contains(listed, title) })
			}
			if len(got) != n {
				t.Errorf("%v counts %d %s, and `furrow %s` adds %q", c.args, n, what, want, got)
			}
		}
	}
}

// The note on the tasks that another repo works named an `ls` that listed the
// ones assigned to the read's own repo too, and those of an epic next keeps out.
func TestTheAssigneeNoteListsTheTasksItCounts(t *testing.T) {
	initStore(t)
	active, resting := addEpic(t, "active"), addEpic(t, "resting")
	mustRun(t, "epic", "move", active, "active")
	for _, in := range [][]string{
		{"handed over", "-e", active, "--assignee-repo", "o/c", "--lane", "ready"},
		{"handed over x", "--unfiled", "--assignee-repo", "o/c", "--lane", "ready", "-l", "x"},
		{"kept", "-e", active, "--assignee-repo", "o/b", "--lane", "ready"},
		{"nobody's", "-e", active, "--lane", "ready"},
		{"of a resting epic", "-e", resting, "--assignee-repo", "o/c", "--lane", "ready"},
		{"not queued", "-e", active, "--assignee-repo", "o/c", "--lane", "backlog"},
	} {
		addTask(t, append(in, "-r", "o/b")...)
	}
	addTask(t, "of another repo", "-e", active, "-r", "o/d", "--assignee-repo", "o/c", "--lane", "ready")
	mustRun(t, "config", "set", "default_repo", "o/a")

	const query = " --all-repos -q repo:o/b has:assignee-repo -assignee-repo:o/b"
	for _, c := range []struct {
		args []string
		line string
		n    int
	}{
		{[]string{"next", "-r", "b"}, "next" + query, 2},
		{[]string{"next", "-r", "b", "-n1", "-l", "x"}, "next -l x" + query, 1},
		{[]string{"next", "-r", "b", "--all-epics"}, "next --all-epics" + query, 3},
		{[]string{"next", "-r", "b", "-e", resting}, "next -e " + resting + query, 1},
		{[]string{"next", "-r", "b", "--lanes", "backlog"}, "next --lanes backlog" + query, 1},
		{[]string{"brief", "-r", "b", "-l", "x"}, "next -l x" + query, 1},
	} {
		_, stderr := mustSplit(t, c.args...)
		line, n := noteLine(t, stderr, "left to another repo's next")
		if got := strings.Join(line, " "); got != c.line || n != c.n {
			t.Errorf("%v counts %d with `%s`, want %d with `%s`", c.args, n, got, c.n, c.line)
		}
		if got := rowTitles(t, line); len(got) != c.n {
			t.Errorf("%v counts %d, and `%s` lists %q", c.args, n, strings.Join(line, " "), got)
		}
	}
}

// A --since past the --until is an empty window that reads as "nothing happened
// then", and a negative --stale-days read as 0, which is "never".
func TestAnImpossibleWindowIsRefused(t *testing.T) {
	initStore(t)
	addTask(t, "a task")
	for _, c := range []struct {
		args []string
		says string // "" = accepted
	}{
		{[]string{"stats", "--since", "2026-12-20", "--until", "2026-12-01"}, "the range is backwards, so it holds nothing; write --since 2026-12-01 --until 2026-12-20"},
		{[]string{"stats", "--since", "2026-12-20T10:00:01Z", "--until", "2026-12-20T10:00:00Z"}, "the range is backwards, so it holds nothing; write --since 2026-12-20T10:00:00Z --until 2026-12-20T10:00:01Z"},
		{[]string{"stats", "--since", "2026-12-20", "--until", "2026-12-20"}, ""},
		{[]string{"stats", "--since", "2026-12-20T10:00:00Z", "--until", "2026-12-20"}, ""},
		{[]string{"stats", "--since", "2026-12-20T10:00:00Z", "--until", "2026-12-20T10:00:00Z"}, ""},
		{[]string{"stats", "--since", "2026-12-20"}, ""},
		{[]string{"stats", "--until", "2026-12-01"}, ""},
		{[]string{"revisit", "--stale-days", "-1"}, "--stale-days -1: a number of days cannot be negative (0 = never)"},
		{[]string{"revisit", "--epics", "--stale-days", "-1"}, "--stale-days -1: a number of days cannot be negative (0 = never)"},
		{[]string{"brief", "--stale-days", "-1"}, "--stale-days -1: a number of days cannot be negative (0 = never)"},
		{[]string{"revisit", "--stale-days", "0"}, ""},
		{[]string{"brief", "--stale-days", "0"}, ""},
	} {
		fe, out := runErr(t, c.args...)
		switch {
		case c.says == "" && fe != nil:
			t.Errorf("%v: %v", c.args, fe)
		case c.says != "" && (fe == nil || fe.Code != core.CodeValidation || fe.Msg != c.says || out != ""):
			t.Errorf("%v = %+v, stdout %q; want exit 2 saying %q", c.args, fe, out, c.says)
		}
	}
}

// `show <task> <epic>` named one `ls -q id:…` for both, and no `ls` lists an
// epic. What it names lists every id it was given.
func TestShowOfSeveralIDsNamesTheReadOfAnEpic(t *testing.T) {
	initStore(t)
	e, e2 := addEpic(t, "the plan"), addEpic(t, "other")
	a, b := addTask(t, "task a", "-r", "o/a"), addTask(t, "task b", "-r", "o/b")
	mustRun(t, "config", "set", "default_repo", "o/a")

	tasks := func(ids string) string {
		return "several tasks with `furrow ls --all-repos -q 'id:" + ids + "' --json` (rows, no body)"
	}
	for _, c := range []struct {
		ids  []string
		read string
	}{
		{[]string{a, e}, tasks(a) + ", and an epic with `furrow epic show " + e + "`"},
		{[]string{e, a, "the plan", b}, tasks(a+","+b) + ", and an epic with `furrow epic show " + e + "`, `furrow epic show 'the plan'`"},
		{[]string{e, e2}, "an epic with `furrow epic show " + e + "`, `furrow epic show " + e2 + "`"},
		{[]string{a, b, "t-gone0"}, tasks(a + "," + b + ",t-gone0")},
	} {
		fe, _ := runErr(t, append([]string{"show"}, c.ids...)...)
		want := "show takes one id, got " + strconv.Itoa(len(c.ids)) + " — read " + c.read + ", or run show once per id"
		if fe == nil || fe.Code != core.CodeValidation || fe.Msg != want {
			t.Errorf("show %v = %+v, want exit 2 saying %q", c.ids, fe, want)
			continue
		}
		for _, line := range printed(fe.Msg) {
			mustRun(t, line...)
		}
	}
	// With no board to ask, the refusal is still the arity's.
	t.Setenv("FURROW_DIR", t.TempDir())
	if fe, _ := runErr(t, "show", a, e); fe == nil || !strings.HasPrefix(fe.Msg, "show takes one id, got 2") {
		t.Errorf("show of two ids without a board = %+v", fe)
	}
}

// `unarchive <epic>` said only that the id is not in the archive. It gives the
// reason `archive <epic>` does.
func TestUnarchiveOfAnEpicSaysEpicsAreNeverArchived(t *testing.T) {
	initStore(t)
	e, e2 := addEpic(t, "one"), addEpic(t, "two")
	archived := archiveOne(t, "stays")
	for _, c := range []struct {
		ids  []string
		want string
	}{
		{[]string{e}, "1 of 1 ids not found in the archive — nothing was restored (" + e + " is an epic, and epics are never archived)"},
		{[]string{archived, e, "t-gone0", e2}, "3 of 4 ids not found in the archive — nothing was restored (" + e + ", " + e2 + " are epics, and epics are never archived)"},
		{[]string{"t-gone0"}, "1 of 1 ids not found in the archive — nothing was restored"},
	} {
		fe, _ := runErr(t, append([]string{"unarchive"}, c.ids...)...)
		if fe == nil || fe.Kind != core.KindNotFound || fe.Code != core.CodeNotFound || fe.Msg != c.want {
			t.Errorf("unarchive %v = %+v, want not-found exit 1 saying %q", c.ids, fe, c.want)
		}
	}
}
