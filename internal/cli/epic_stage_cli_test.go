package cli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// memberBlock is the `tasks (N):` block of `epic show`'s text: every line
// from the header to the blank line before the body (or the end).
func memberBlock(t *testing.T, out string) []string {
	t.Helper()
	_, rest, ok := strings.Cut(out, "\ntasks (")
	if !ok {
		t.Fatalf("no tasks block:\n%s", out)
	}
	block, _, _ := strings.Cut(rest, "\n\n")
	return strings.Split(strings.TrimRight(block, "\n"), "\n")[1:]
}

// stagesOf reads `epic show --json` and returns the member ids in array order
// with each one's `stage` (nil for JSON null). It fails when a row lacks the
// key: `stage` is always present, null included.
func stagesOf(t *testing.T, epic string) (ids []string, stage map[string]*int) {
	t.Helper()
	var box struct {
		Tasks []map[string]json.RawMessage `json:"tasks"`
	}
	out := mustRun(t, "--json", "epic", "show", epic)
	if err := json.Unmarshal([]byte(out), &box); err != nil {
		t.Fatalf("parse epic show --json: %v\n%s", err, out)
	}
	stage = map[string]*int{}
	for _, row := range box.Tasks {
		var id string
		if err := json.Unmarshal(row["id"], &id); err != nil {
			t.Fatal(err)
		}
		raw, ok := row["stage"]
		if !ok {
			t.Fatalf("member %s has no stage key:\n%s", id, out)
		}
		var s *int
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("member %s stage = %s: %v", id, raw, err)
		}
		ids = append(ids, id)
		stage[id] = s
	}
	return ids, stage
}

func wantStage(t *testing.T, stage map[string]*int, id string, want int) {
	t.Helper()
	if got := stage[id]; got == nil || *got != want {
		t.Errorf("stage of %s = %v, want %d", id, fmtStage(got), want)
	}
}

func wantNoStage(t *testing.T, stage map[string]*int, id string) {
	t.Helper()
	if got := stage[id]; got != nil {
		t.Errorf("stage of %s = %d, want null", id, *got)
	}
}

func fmtStage(s *int) string {
	if s == nil {
		return "null"
	}
	return fmt.Sprint(*s)
}

// The box view answers "what can start now, and what does finishing it free"
// from the deps: members are grouped by dep stage, parked ones by lane, done
// ones last. A dep outside the box counts as one stage and a parked dep
// inside it counts too; the row names both, since no stage above shows them.
func TestEpicShowGroupsMembersByDepStage(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "a box", "-r", "o/r")
	other := addEpic(t, "another box", "-r", "o/r")

	// The outside task has a chain of its own: it still counts as ONE stage
	// here, so another box's shape never renumbers this one.
	deeper := addTask(t, "deeper outside", "-e", other, "-s", "ready")
	outside := addTask(t, "outside the box", "-e", other, "-s", "backlog", "--dep", deeper)
	first := addTask(t, "first", "-e", epic, "-s", "ready")
	finished := addTask(t, "finished", "-e", epic, "-s", "ready")
	parked := addTask(t, "parked", "-e", epic, "-s", "icebox")
	// backlog, no unfinished dep: stage 0 all the same — a stage is counted
	// from the deps, never from the lane.
	later := addTask(t, "not handed out yet", "-e", epic, "-s", "backlog", "--dep", finished)
	second := addTask(t, "second", "-e", epic, "-s", "backlog", "--dep", first)
	third := addTask(t, "third", "-e", epic, "-s", "backlog", "--dep", second)
	waitsOutside := addTask(t, "waits outside", "-e", epic, "-s", "backlog", "--dep", outside)
	waitsParked := addTask(t, "waits on the parked one", "-e", epic, "-s", "backlog", "--dep", parked)
	mustRun(t, "done", finished)

	ids, stage := stagesOf(t, epic)
	wantStage(t, stage, first, 0)
	wantStage(t, stage, later, 0)
	wantStage(t, stage, second, 1)
	wantStage(t, stage, waitsOutside, 1)
	wantStage(t, stage, waitsParked, 1)
	wantStage(t, stage, third, 2)
	wantNoStage(t, stage, parked)
	wantNoStage(t, stage, finished)

	// The array keeps the canonical order every read uses: the stage is a
	// key, never the sort.
	var canonical []struct {
		ID string `json:"id"`
	}
	ls := mustRun(t, "--json", "ls", "-e", epic)
	if err := json.Unmarshal([]byte(ls), &canonical); err != nil {
		t.Fatalf("parse ls --json: %v\n%s", err, ls)
	}
	var want []string
	for _, r := range canonical {
		want = append(want, r.ID)
	}
	if !slices.Equal(ids, want) {
		t.Errorf("epic show --json reordered the members:\n got %v\nwant %v", ids, want)
	}

	text, stderr := mustSplit(t, "epic", "show", epic)
	if stderr != "" {
		t.Errorf("unexpected stderr: %s", stderr)
	}
	if !strings.Contains(text, "\ntasks (8):\n") {
		t.Errorf("the header should still count every member:\n%s", text)
	}
	// Group headers, in order, each followed by its member ids in the
	// canonical order the rows arrive in.
	type group struct {
		header string
		ids    []string
	}
	var got []group
	for _, line := range memberBlock(t, text) {
		if strings.HasSuffix(line, "):") {
			got = append(got, group{header: strings.TrimSpace(line)})
			continue
		}
		if len(got) == 0 {
			t.Fatalf("a member row before any group header:\n%s", text)
		}
		f := strings.Fields(line)
		got[len(got)-1].ids = append(got[len(got)-1].ids, f[1])
	}
	inOrder := func(members ...string) []string {
		var o []string
		for _, id := range ids {
			if slices.Contains(members, id) {
				o = append(o, id)
			}
		}
		return o
	}
	wantGroups := []group{
		{"stage 0 (2):", inOrder(first, later)},
		{"stage 1 (3):", inOrder(second, waitsOutside, waitsParked)},
		{"stage 2 (1):", []string{third}},
		{"icebox (1):", []string{parked}},
		{"done (1):", []string{finished}},
	}
	if len(got) != len(wantGroups) {
		t.Fatalf("groups = %+v, want %+v\n%s", got, wantGroups, text)
	}
	for i, w := range wantGroups {
		if got[i].header != w.header || !slices.Equal(got[i].ids, w.ids) {
			t.Errorf("group %d = %+v, want %+v\n%s", i, got[i], w, text)
		}
	}

	rowOf := func(id string) string {
		for _, line := range memberBlock(t, text) {
			if f := strings.Fields(line); len(f) > 1 && f[1] == id {
				return line
			}
		}
		t.Fatalf("no row for %s:\n%s", id, text)
		return ""
	}
	if row := rowOf(waitsOutside); !strings.HasSuffix(row, "← waits on "+outside+" (outside this box)") {
		t.Errorf("a dep outside the box should be named on the row:\n%s", row)
	}
	if row := rowOf(waitsParked); !strings.HasSuffix(row, "← waits on "+parked+" (icebox)") {
		t.Errorf("a parked dep should be named on the row:\n%s", row)
	}
	// A dep the stages above already show needs no tag.
	if row := rowOf(second); strings.Contains(row, "waits on") {
		t.Errorf("a dep inside the box, in an earlier stage, should not be tagged:\n%s", row)
	}

	// `show <epic>` is the same view.
	if viaShow := mustRun(t, "show", epic); viaShow != text {
		t.Errorf("show and epic show diverged:\n--- show ---\n%s\n--- epic show ---\n%s", viaShow, text)
	}
}

// A box whose members have no deps is one stage; a box whose members are all
// done has no stage at all; an empty box prints only its header.
func TestEpicShowStagesAtTheEdges(t *testing.T) {
	initStore(t)

	flat := addEpic(t, "no deps", "-r", "o/r")
	a := addTask(t, "a", "-e", flat, "-s", "ready")
	b := addTask(t, "b", "-e", flat, "-s", "backlog")
	_, stage := stagesOf(t, flat)
	wantStage(t, stage, a, 0)
	wantStage(t, stage, b, 0)
	if block := memberBlock(t, mustRun(t, "epic", "show", flat)); len(block) != 3 || block[0] != "  stage 0 (2):" {
		t.Errorf("a box with no deps should be one stage 0 group:\n%s", strings.Join(block, "\n"))
	}

	finished := addEpic(t, "all done", "-r", "o/r")
	c := addTask(t, "c", "-e", finished, "-s", "ready")
	d := addTask(t, "d", "-e", finished, "-s", "ready", "--dep", c)
	mustRun(t, "done", c)
	mustRun(t, "done", d)
	_, stage = stagesOf(t, finished)
	wantNoStage(t, stage, c)
	wantNoStage(t, stage, d)
	if block := memberBlock(t, mustRun(t, "epic", "show", finished)); len(block) != 3 || block[0] != "  done (2):" {
		t.Errorf("a finished box should be one done group:\n%s", strings.Join(block, "\n"))
	}

	empty := addEpic(t, "empty", "-r", "o/r")
	if text := mustRun(t, "epic", "show", empty, "--no-body"); !strings.HasSuffix(text, "tasks (0):\n") {
		t.Errorf("an empty box should print only the header:\n%s", text)
	}
}

// A dep cycle has no true stage, so the box is listed as it was before stages
// existed: flat, canonical order, with one note on stderr naming the lint
// code. The read still succeeds — `lint` is where a cycle fails.
func TestEpicShowListsACycleWithoutStages(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "a box", "-r", "o/r")
	a := addTask(t, "a", "-e", epic, "-s", "backlog")
	b := addTask(t, "b", "-e", epic, "-s", "backlog", "--dep", a)
	// A member that only WAITS on the cycle has no stage either.
	c := addTask(t, "c", "-e", epic, "-s", "backlog", "--dep", b)
	free := addTask(t, "free", "-e", epic, "-s", "ready")
	// `dep` refuses to close a cycle; a hand edit or a merge still can.
	addDanglingDep(t, a, b)

	ids, stage := stagesOf(t, epic)
	for _, id := range []string{a, b, c, free} {
		wantNoStage(t, stage, id)
	}

	text, stderr := mustSplit(t, "epic", "show", epic)
	if !strings.Contains(stderr, "dep cycle") || !strings.Contains(stderr, "furrow lint --code dep-cycle") {
		t.Errorf("stderr should say why there are no stages and where the cycle is named:\n%s", stderr)
	}
	block := memberBlock(t, text)
	if len(block) != len(ids) {
		t.Fatalf("a cycle box should list its members flat, one row each:\n%s", text)
	}
	for i, line := range block {
		if f := strings.Fields(line); len(f) < 2 || f[1] != ids[i] {
			t.Errorf("row %d = %q, want member %s (canonical order)", i, line, ids[i])
		}
	}
	// The note names a real lint code: `lint` reports this board under it.
	if out, _ := run(t, "lint", "--code", "dep-cycle"); !strings.Contains(out, "dep-cycle") {
		t.Errorf("lint --code dep-cycle should report the cycle:\n%s", out)
	}
}
