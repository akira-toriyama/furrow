package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// lsTitles is the sorted titles of an `ls --json` read, and its stderr.
func lsTitles(t *testing.T, args ...string) (titles, stderr string) {
	t.Helper()
	so, se := mustSplit(t, append([]string{"--json", "ls"}, args...)...)
	var rows []struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(so), &rows); err != nil {
		t.Fatalf("ls %v: stdout is not a JSON array: %v\n%s", args, err, so)
	}
	var ts []string
	for _, r := range rows {
		ts = append(ts, r.Title)
	}
	slices.Sort(ts)
	return strings.Join(ts, ","), se
}

// ls lists the open tasks and --all adds the closed ones, as on epic ls
// (t-vzd3). A parked lane is open: only the done lane closes a task. A read
// that names closed tasks lists them without --all, because a task is closed
// exactly while it sits in the done lane and `ls --lane done` would otherwise
// always be empty. When the default does hide rows, stderr counts them.
func TestLsListsOpenTasksUnlessTheReadNamesClosedOnes(t *testing.T) {
	initStore(t)
	ready := addTask(t, "ready", "--lane", "ready", "-r", "me/demo")
	addTask(t, "iced", "--lane", "icebox", "-r", "me/demo")
	addTask(t, "waited", "--lane", "waiting", "-r", "me/demo")
	shipped := addTask(t, "shipped", "-r", "me/demo")
	mustRun(t, "done", shipped)
	retired := addTask(t, "retired", "-r", "me/demo")
	mustRun(t, "done", retired)
	mustRun(t, "archive", retired, "--yes")

	const (
		open   = "iced,ready,waited"
		hidden = "note: 1 closed task(s) hidden — furrow ls --all\n"
	)
	cases := []struct {
		name   string
		args   []string
		titles string
		stderr string
	}{
		{"the default", nil, open, hidden},
		{"--all", []string{"--all"}, "iced,ready,shipped,waited", ""},
		{"a parked lane is open", []string{"--lane", "icebox,waiting"}, "iced,waited", ""},
		{"--lane names the done lane", []string{"--lane", "done"}, "shipped", ""},
		{"--lane names it among others", []string{"--lane", "ready,done"}, "ready,shipped", ""},
		{"-q lane: names it", []string{"-q", "lane:done"}, "shipped", ""},
		{"-q is:closed", []string{"-q", "is:closed"}, "shipped", ""},
		{"-q -is:open", []string{"-q", "-is:open"}, "shipped", ""},
		{"-q closed: with a date", []string{"-q", "closed:>=2000-01-01"}, "shipped", ""},
		{"-q has:closed", []string{"-q", "has:closed"}, "shipped", ""},
		{"-q is:open hides nothing the read asked for", []string{"-q", "is:open"}, open, ""},
		{"-q id: names its task", []string{"-q", "id:" + shipped}, "shipped", ""},
		{"-q -id: names the rest of the board", []string{"-q", "-id:" + ready}, "iced,waited", strings.Replace(hidden, "ls ", "ls -q -id:"+ready+" ", 1)},
		{"a filter that names no closed task", []string{"-q", "shipped"}, "", strings.Replace(hidden, "ls ", "ls -q shipped ", 1)},
		{"another lane's filter hides nothing", []string{"--lane", "ready"}, "ready", ""},
		{"--archived reads closed tasks", []string{"--archived"}, "retired", ""},
		{"--sort keeps the default", []string{"--sort", "updated"}, open, hidden},
		{"the count comes before the -n cap", []string{"-n", "1"}, "ready", hidden + "note: showing 1 of 3 (-n)\n"},
	}
	for _, c := range cases {
		titles, se := lsTitles(t, c.args...)
		if titles != c.titles {
			t.Errorf("%s: ls %v lists %q, want %q", c.name, c.args, titles, c.titles)
		}
		if se != c.stderr {
			t.Errorf("%s: stderr =\n%swant\n%s", c.name, se, c.stderr)
		}
	}

	// --tree is the same read: the same rows, the same note.
	so, se := mustSplit(t, "ls", "--tree")
	if strings.Contains(so, "shipped") || !strings.Contains(so, "iced") || se != hidden {
		t.Errorf("ls --tree must list the open tasks and count the closed one:\n%s%s", so, se)
	}
	if so, se := mustSplit(t, "ls", "--tree", "--all"); !strings.Contains(so, "shipped") || se != "" {
		t.Errorf("ls --tree --all must list the closed task with no note:\n%s%s", so, se)
	}
}

// Each of ls's three notes counts what its own flag adds to the read: the
// scope notes count open rows while the default is on, and the closed note
// counts rows inside the scope. A row that needs both flags is in neither
// count until one flag is given.
func TestLsNotesCountWhatEachFlagAdds(t *testing.T) {
	elsewhereBoard(t)
	mustRun(t, "done", "--all-repos", "-q", "otter demo", "--yes")
	mustRun(t, "done", "--all-repos", "-q", "otter other one", "--yes")
	const drafts = "note: 1 draft(s) hidden — " + lsDraftsRemedy + draftRepoRemedy + "\n"
	outside := func(n, filters string) string {
		return "note: " + n + " task(s) outside me/demo hidden — furrow ls " + filters + "--all-repos\n"
	}
	closed := func(n, filters string) string {
		return "note: " + n + " closed task(s) hidden — furrow ls " + filters + "--all\n"
	}
	cases := []struct {
		args   []string
		titles string
		stderr string
	}{
		{nil, "", drafts + outside("2", "") + closed("1", "")},
		{[]string{"--all"}, "otter demo", strings.Replace(drafts, "furrow ls", "furrow ls --all", 1) + outside("3", "--all ")},
		{[]string{"--all-repos"}, "only on board,otter draft,otter other two", closed("2", "--all-repos ")},
		{[]string{"--all", "--all-repos"}, "only on board,otter demo,otter draft,otter other one,otter other two", ""},
		{[]string{"-q", "is:draft", "--all-repos"}, "otter draft", ""},
	}
	for _, c := range cases {
		titles, se := lsTitles(t, c.args...)
		if titles != c.titles {
			t.Errorf("ls %v lists %q, want %q", c.args, titles, c.titles)
		}
		if se != c.stderr {
			t.Errorf("ls %v: stderr =\n%swant\n%s", c.args, se, c.stderr)
		}
	}
}

// epic ls has had the default since it shipped; it now counts what the default
// hid, as ls does.
func TestEpicLsCountsTheClosedEpicsItHid(t *testing.T) {
	initStore(t)
	mustRun(t, "epic", "add", "open epic")
	shut := addEpic(t, "shut epic")
	mustRun(t, "epic", "done", shut)

	so, se := mustSplit(t, "epic", "ls")
	if !strings.Contains(so, "open epic") || strings.Contains(so, "shut epic") {
		t.Errorf("epic ls lists the open epics:\n%s", so)
	}
	if want := "note: 1 closed epic(s) hidden — furrow epic ls --all\n"; se != want {
		t.Errorf("epic ls stderr = %q, want %q", se, want)
	}
	so, se = mustSplit(t, "epic", "ls", "--all")
	if !strings.Contains(so, "shut epic") || se != "" {
		t.Errorf("epic ls --all lists the closed epic with no note:\n%s%s", so, se)
	}
}

// A done/move/set selection has no open-only default: it matches what `ls
// --all` lists under the same filters.
func TestASelectionMatchesClosedTasksToo(t *testing.T) {
	initStore(t)
	addTask(t, "open one", "-l", "pick")
	shipped := addTask(t, "shipped one", "-l", "pick")
	mustRun(t, "done", shipped)
	preview := mustRun(t, "set", "-q", "label:pick", "--value", "3")
	if !strings.Contains(preview, "would set 2 task(s)") || !strings.Contains(preview, "shipped one") {
		t.Errorf("the selection must match the closed task as well:\n%s", preview)
	}
	if titles, _ := lsTitles(t, "--all", "-l", "pick"); titles != "open one,shipped one" {
		t.Errorf("ls --all -l pick = %q, want both tasks", titles)
	}
}
