package cli

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// selectingWrites is every command that takes a selection, with the argv that
// makes a selection of it a complete command.
var selectingWrites = [][]string{{"done"}, {"move", "icebox"}, {"set", "--value", "3"}}

// previewIDs runs a selecting write with no --yes and returns the ids its
// preview lists, sorted.
func previewIDs(t *testing.T, args ...string) []string {
	t.Helper()
	so, _ := mustSplit(t, append([]string{"--json"}, args...)...)
	var pv struct {
		DryRun bool `json:"dry_run"`
		Tasks  []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(so), &pv); err != nil || !pv.DryRun {
		t.Fatalf("%v: stdout is not a preview object: %v\n%s", args, err, so)
	}
	ids := []string{}
	for _, r := range pv.Tasks {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	return ids
}

// listedIDs is the ids `ls --all <args>` lists, sorted: a selection has no
// open-only default, so --all is the read that matches it.
func listedIDs(t *testing.T, args ...string) []string {
	t.Helper()
	ids := qIDs2(t, append([]string{"ls", "--all"}, args...)...)
	if ids == nil {
		ids = []string{}
	}
	slices.Sort(ids)
	return ids
}

// done, move and set select with -q alone (t-d5pq): the -l and -r they
// carried selected by a field that the same letters WRITE on `add`. What
// those two selected, -q selects — the same rows the reads' -l and -r list.
//
// bite-exempt: characterization. -q selected these rows before the change
// too; what is pinned is that it covers everything the removed flags did.
func TestAWriteSelectsWithQWhatLAndRSelected(t *testing.T) {
	elsewhereBoard(t)
	mustRun(t, "add", "otter demo river", "-l", "river")
	mustRun(t, "add", "otter demo bank", "-l", "bank")
	mustRun(t, "done", "--all-repos", "-q", "otter other two", "--yes") // a closed row: a selection reaches it

	for _, c := range []struct {
		name  string
		query []string // the selection
		read  []string // the read flags that list the same rows
	}{
		{"a label, under the board scope", []string{"-q", "label:river"}, []string{"-l", "river"}},
		{"an OR of labels", []string{"-q", "label:river,bank"}, []string{"-l", "river,bank"}},
		{"another repo", []string{"--all-repos", "-q", "repo:me/other"}, []string{"-r", "me/other"}},
		{"another repo by its short name", []string{"--all-repos", "-q", "repo:other"}, []string{"-r", "other"}},
		{"a repo and a label", []string{"--all-repos", "-q", "repo:me/other label:river"}, []string{"-r", "me/other", "-l", "river"}},
		{"a label over the whole board", []string{"--all-repos", "-q", "label:river"}, []string{"--all-repos", "-l", "river"}},
	} {
		want := listedIDs(t, c.read...)
		if len(want) == 0 {
			t.Fatalf("%s: the fixture lists nothing under %v, so the comparison would hold of any selection", c.name, c.read)
		}
		for _, w := range selectingWrites {
			if got := previewIDs(t, append(slices.Clone(w), c.query...)...); !slices.Equal(got, want) {
				t.Errorf("%s: %s %v previews %v, and ls --all %v lists %v", c.name, w[0], c.query, got, c.read, want)
			}
		}
	}
}

// The reads' -l and -r are unknown flags on a write, and the refusal says
// what the command does have: -q to select by the field, and on `set` the
// flag that writes it — the two things the letter could have meant.
func TestAWriteHasNoLOrR(t *testing.T) {
	initStore(t)
	id := addTask(t, "plain", "-r", "o/a")
	for _, w := range selectingWrites {
		for flag, wants := range map[string][]string{
			"-l":      {"-q 'label:<label>'", "--add-label"},
			"--label": {"-q 'label:<label>'", "--add-label"},
			"-r":      {"--all-repos -q 'repo:<repo>'", "--add-repo"},
			"--repo":  {"--all-repos -q 'repo:<repo>'", "--add-repo"},
		} {
			if w[0] != "set" {
				wants = wants[:1] // done and move write no label and no repo
			}
			besideID := wants
			if flag == "-r" || flag == "--repo" { // an id needs no selection by repo
				besideID = append([]string{dropRepoFlag}, wants[1:]...)
			}
			for _, c := range []struct{ args, wants []string }{
				{append(slices.Clone(w), flag, "bug"), wants}, // as a selection
				{append(append([]string{w[0], id}, w[1:]...), flag, "bug"), besideID},
			} {
				fe, _ := runErr(t, c.args...)
				if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "unknown") {
					t.Errorf("%v: want exit 2 for an unknown flag, got %+v", c.args, fe)
					continue
				}
				for _, want := range c.wants {
					if !strings.Contains(fe.Msg, want) {
						t.Errorf("%v: the refusal must name %q, got %q", c.args, want, fe.Msg)
					}
				}
			}
		}
	}
	// The hint answers the flag the reads carry, in each spelling cobra
	// parses, and no other flag that merely begins like it.
	for _, args := range [][]string{{"done", "-lbug"}, {"done", "--label=bug"}, {"set", "--value", "3", "-ro/a"}, {"move", "icebox", "--repo=o/a"}} {
		if fe, _ := runErr(t, args...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "has no -") {
			t.Errorf("%v: want exit 2 with the hint, got %+v", args, fe)
		}
	}
	for _, args := range [][]string{{"done", "--labels", "bug"}, {"done", "--reporter", "x"}, {"set", "--value", "3", "--repos", "o/a"}, {"done", "--zzz"}} {
		if fe, _ := runErr(t, args...); fe == nil || exitOf(fe) != 2 || !strings.HasPrefix(fe.Msg, "unknown flag: ") || strings.Contains(fe.Msg, "has no -") {
			t.Errorf("%v: want cobra's own unknown-flag refusal and no hint, got %+v", args, fe)
		}
	}

	// Nothing was written on the way: the label the old spelling would have
	// selected by is not on the task, and the task is where it was.
	var got struct {
		Labels []string `json:"labels"`
		Lane   string   `json:"lane"`
		Value  *int     `json:"value"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id, "--no-body")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Labels) != 0 || got.Lane != "inbox" || got.Value != nil {
		t.Errorf("a refused flag wrote the task: %+v", got)
	}
}

// --all-repos widens a -q selection and names no target of its own: alone it
// selected the whole board, and beside ids it meant nothing. Both are refused
// before any write, and so is an id list beside -q, in words that name -q.
func TestAllReposOnAWriteNeedsASelection(t *testing.T) {
	elsewhereBoard(t)
	id := listedIDs(t, "-q", "otter demo")[0]
	for _, w := range selectingWrites {
		withID := append([]string{w[0], id}, w[1:]...)
		for _, c := range []struct {
			args []string
			want string
		}{
			{append(slices.Clone(w), "--all-repos"), "add -q"},
			{append(slices.Clone(w), "--all-repos", "--yes"), "add -q"},
			{append(slices.Clone(withID), "--all-repos"), "drop --all-repos"},
			{append(slices.Clone(withID), "-q", "otter"), "ids and -q name the targets two different ways"},
			{append(slices.Clone(withID), "--yes"), "--yes confirms a -q selection"},
			{append(slices.Clone(withID), "--yes=false"), "--yes=false asks for a preview, and explicit ids have none"},
		} {
			fe, _ := runErr(t, c.args...)
			if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, c.want) {
				t.Errorf("%v: want exit 2 naming %q, got %+v", c.args, c.want, fe)
			}
		}
		// The query the refusals offer for "every task" leaves none out, a
		// closed one included, and --all-repos lifts the scope it reads under.
		if got, want := previewIDs(t, append(slices.Clone(w), "-q", everyTaskQuery, "--all-repos")...), listedIDs(t, "--all", "--all-repos"); !slices.Equal(got, want) {
			t.Errorf("%s -q %s --all-repos previews %v, want the whole board %v", w[0], everyTaskQuery, got, want)
		}
	}
	if got := listedIDs(t, "--all-repos", "-q", "lane:done,icebox"); len(got) != 0 {
		t.Errorf("a refused command wrote: %v are closed or parked", got)
	}
	if so := mustRun(t, "--json", "ls", "--all-repos", "-q", "has:value"); strings.TrimSpace(so) != "[]" {
		t.Errorf("a refused set wrote a value:\n%s", so)
	}
}

// A scoped selection counts on stderr the tasks of other repos its query
// matches and the scope left out, as `ls` does: -q is the one spelling a write
// has of "that repo's tasks", and `done -q repo:<another>` under the scope is
// a zero the scope made.
func TestAScopedSelectionCountsWhatTheScopeLeftOut(t *testing.T) {
	elsewhereBoard(t)
	other := listedIDs(t, "-r", "me/other")
	if len(other) == 0 {
		t.Fatal("the fixture has no task in me/other")
	}
	note := "note: " + strconv.Itoa(len(other)) + " task(s) outside me/demo not selected — --all-repos lifts the board scope\n"
	for _, w := range selectingWrites {
		for _, yes := range [][]string{nil, {"--yes"}} {
			args := append(append(slices.Clone(w), "-q", "repo:me/other"), yes...)
			so, se, code := runSplit(t, args...)
			if code != 0 || !strings.Contains(se, note) {
				t.Errorf("%v: exit %d, want 0 and the note %q on stderr, got:\n%s%s", args, code, note, so, se)
			}
		}
		// Lifted, the scope leaves nothing out; and a query the scope alone
		// answers has nothing to count.
		for _, args := range [][]string{
			append(slices.Clone(w), "-q", "repo:me/other", "--all-repos"),
			append(slices.Clone(w), "-q", "otter demo"),
		} {
			if _, se := mustSplit(t, args...); strings.Contains(se, "outside") {
				t.Errorf("%v: nothing was left out, got:\n%s", args, se)
			}
		}
	}
	// A draft belongs to no repo, and keeps its own note: the two counts add
	// up to what --all-repos would select more.
	want := "note: 1 draft(s) hidden — --all-repos lifts the board scope" + draftRepoRemedy + "\n" +
		"note: " + strconv.Itoa(len(listedIDs(t, "-r", "me/other", "-q", "otter"))) + " task(s) outside me/demo not selected — --all-repos lifts the board scope\n"
	if _, se := mustSplit(t, "done", "-q", "otter"); se != want {
		t.Errorf("done -q otter: stderr =\n%swant\n%s", se, want)
	}
	if got := listedIDs(t, "--all-repos", "-q", "lane:done,icebox"); len(got) != 0 {
		t.Errorf("a selection of nothing wrote: %v", got)
	}
}
