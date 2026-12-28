package cli

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// allReposCommands is every command that reads under the board's repo scope,
// and so takes -r and --all-repos, each with the arguments it needs to run.
// The three writes that SELECT under the scope take --all-repos beside -q and
// have no -r (selectingWrites, select_by_query_cli_test.go).
var allReposCommands = [][]string{
	{"ls"}, {"next"}, {"brief"}, {"revisit"}, {"stats"}, {"search", "otter"},
	{"epic", "ls"}, {"epic", "search", "otter"}, {"archive"},
}

// The flag that lifts the repo scope is --all-repos, on every command that
// takes the scope: an empty -r, which meant that until v11, is exit 2 and
// names the flag, and so is -r beside it (t-kr1g).
func TestAllReposIsTheOneSpellingOfTheWholeBoard(t *testing.T) {
	elsewhereBoard(t)
	for _, c := range allReposCommands {
		name := strings.Join(c, " ")
		if _, _, code := runSplit(t, append(slices.Clone(c), "--all-repos")...); code != 0 {
			t.Errorf("%s --all-repos: exit %d, want 0", name, code)
		}
		for _, empty := range []string{"", " "} {
			fe, _ := runErr(t, append(slices.Clone(c), "-r", empty)...)
			if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "--repo was given an empty value") || !strings.Contains(fe.Msg, "--all-repos") {
				t.Errorf("%s -r %q: want exit 2 naming --all-repos, got %+v", name, empty, fe)
			}
		}
		fe, _ := runErr(t, append(slices.Clone(c), "-r", "me/demo", "--all-repos")...)
		if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "-r and --all-repos cannot be combined") {
			t.Errorf("%s -r me/demo --all-repos: want exit 2, got %+v", name, fe)
		}
	}
	for _, c := range selectingWrites {
		if _, _, code := runSplit(t, append(slices.Clone(c), "-q", "otter", "--all-repos")...); code != 0 {
			t.Errorf("%s -q otter --all-repos: exit %d, want 0", strings.Join(c, " "), code)
		}
	}

	// The list above is the tree's: a command carries --all-repos exactly when
	// it is on it.
	want := map[string]bool{}
	for _, c := range slices.Concat(allReposCommands, selectingWrites) {
		path := "furrow " + c[0]
		if c[0] == "epic" {
			path += " " + c[1]
		}
		want[path] = true
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if has := c.LocalFlags().Lookup(allReposFlag) != nil; has != want[c.CommandPath()] {
			t.Errorf("%s: carries --all-repos = %t, want %t — update allReposCommands", c.CommandPath(), has, want[c.CommandPath()])
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRootCmd())
}

// --all-repos reads what the empty -r read: the whole board, drafts included,
// with no scope note left to print.
func TestAllReposReadsTheWholeBoard(t *testing.T) {
	elsewhereBoard(t)
	so, se := mustSplit(t, "ls", "--all-repos")
	for _, title := range []string{"only on board", "otter demo", "otter other one", "otter other two", "otter draft"} {
		if !strings.Contains(so, title) {
			t.Errorf("ls --all-repos is missing %q:\n%s", title, so)
		}
	}
	if se != "" {
		t.Errorf("ls --all-repos hid nothing, so stderr stays empty, got:\n%s", se)
	}
	// The sweep, too: it names the whole board, and reaches the other repo.
	mustRun(t, "done", "--all-repos", "-q", "otter other one", "--yes")
	testClock = shiftedClock{72 * time.Hour}
	t.Cleanup(func() { testClock = nil })
	if so := mustRun(t, "archive", "--all-repos", "--older-than", "1"); !strings.Contains(so, "across the whole board") || !strings.Contains(so, "otter other one") {
		t.Errorf("archive --all-repos should preview the other repo's closed task across the whole board:\n%s", so)
	}
	if so := mustRun(t, "archive", "--older-than", "1"); !strings.Contains(so, "in me/demo") || strings.Contains(so, "otter other one") {
		t.Errorf("a bare archive stays inside the board scope:\n%s", so)
	}
}

// ls counts on stderr the rows its repo scope hid (t-kr1g): the drafts, then
// the tasks of other repos, each under the read's other filters and before
// the -n cap. A scoped ls that prints neither note lists what the whole board
// holds under those filters. A session had read a scoped `ls -q` zero as "the
// board has no record".
func TestLs_CountsRowsOutsideTheScope(t *testing.T) {
	elsewhereBoard(t)
	const drafts = "note: 1 draft(s) hidden — " + lsDraftsRemedy + draftRepoRemedy + "\n"
	outside := func(n, repo, filters string) string {
		return "note: " + n + " outside " + repo + " hidden — furrow ls " + filters + "--all-repos\n"
	}
	cases := []struct {
		name   string
		args   []string
		stdout string // a title the read lists; "" = none checked
		stderr string
	}{
		{"scoped", []string{"ls"}, "otter demo", drafts + outside("3 task(s)", "me/demo", "")},
		{"--tree prints the same notes", []string{"ls", "--tree"}, "otter demo", drafts + outside("3 task(s)", "me/demo", "")},
		{"a zero that the scope made", []string{"ls", "-q", "other"}, "", outside("2 task(s)", "me/demo", "-q other ")},
		{"-l rides along", []string{"ls", "-l", "river"}, "", outside("1 task(s)", "me/demo", "-l river ")},
		{"-r hides the other repos as the scope does", []string{"ls", "-r", "me/other"}, "otter other two", drafts + outside("1 task(s)", "me/other", "")},
		{"the counts come before the -n cap", []string{"ls", "-r", "me/other", "-n", "1"}, "", drafts + outside("1 task(s)", "me/other", "") + "note: showing 1 of 3 (-n)\n"},
		{"--archived counts the archive", []string{"ls", "--archived"}, "otter retired from me/demo", outside("1 archived task(s)", "me/demo", "--archived ")},
		{"nothing outside under the filter", []string{"ls", "-q", "demo"}, "otter demo", ""},
		{"the drafts, as the note spells the read", []string{"ls", "-q", "is:draft", "--all-repos"}, "otter draft", ""},
		{"is:draft under the scope is a zero the scope made", []string{"ls", "-q", "is:draft"}, "", drafts},
		{"the whole board", []string{"ls", "--all-repos"}, "otter other one", ""},
	}
	for _, c := range cases {
		so, se := mustSplit(t, c.args...)
		if c.stdout != "" && !strings.Contains(so, c.stdout) {
			t.Errorf("%s: stdout is missing %q:\n%s", c.name, c.stdout, so)
		}
		if se != c.stderr {
			t.Errorf("%s: stderr =\n%swant\n%s", c.name, se, c.stderr)
		}
	}
	// The scoped rows themselves are unchanged: nothing from another repo.
	if so := mustRun(t, "ls"); strings.Contains(so, "only on board") || strings.Contains(so, "otter other") || strings.Contains(so, "otter draft") {
		t.Errorf("the scope must still hide the other repos' rows and the draft:\n%s", so)
	}
}

// The -l guard still fires under --all-repos: the caller named no repo, and a
// tag that matches nothing while it names one is the same slip.
func TestAllReposKeepsTheLabelGuard(t *testing.T) {
	elsewhereBoard(t)
	fe, _ := runErr(t, "ls", "-l", "other", "--all-repos")
	if fe == nil || exitOf(fe) != 2 || !slices.Contains(fe.Candidates, "me/other") {
		t.Errorf("ls -l other --all-repos: want exit 2 with me/other in candidates, got %+v", fe)
	}
}
