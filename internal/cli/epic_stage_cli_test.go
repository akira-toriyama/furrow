package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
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

// The epic view answers "what can start now, and what does finishing it free"
// from the deps: members are grouped by dep stage, parked ones by lane, done
// ones last. A dep outside the epic counts as one stage and a parked dep
// inside it counts too; the row names both, since no stage above shows them.
func TestEpicShowGroupsMembersByDepStage(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic")
	other := addEpic(t, "another epic")

	// The outside task has a chain of its own: it still counts as ONE stage
	// here, so another epic's shape never renumbers this one.
	deeper := addTask(t, "deeper outside", "-e", other, "--lane", "ready")
	outside := addTask(t, "outside the epic", "-e", other, "--lane", "backlog", "--dep", deeper)
	first := addTask(t, "first", "-e", epic, "--lane", "ready")
	finished := addTask(t, "finished", "-e", epic, "--lane", "ready")
	parked := addTask(t, "parked", "-e", epic, "--lane", "icebox")
	// backlog, no unfinished dep: stage 0 all the same — a stage is counted
	// from the deps, never from the lane.
	later := addTask(t, "not handed out yet", "-e", epic, "--lane", "backlog", "--dep", finished)
	second := addTask(t, "second", "-e", epic, "--lane", "backlog", "--dep", first)
	third := addTask(t, "third", "-e", epic, "--lane", "backlog", "--dep", second)
	waitsOutside := addTask(t, "waits outside", "-e", epic, "--lane", "backlog", "--dep", outside)
	waitsParked := addTask(t, "waits on the parked one", "-e", epic, "--lane", "backlog", "--dep", parked)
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
	ls := mustRun(t, "--json", "ls", "--all", "-e", epic)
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
		if strings.HasSuffix(line, "):") || strings.HasPrefix(line, "  done (") {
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
		{"done (1) — furrow ls -e " + epic + " --lane done --all-repos", nil},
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
	if row := rowOf(waitsOutside); !strings.HasSuffix(row, "← waits on "+outside+" (outside this epic)") {
		t.Errorf("a dep outside the epic should be named on the row:\n%s", row)
	}
	if row := rowOf(waitsParked); !strings.HasSuffix(row, "← waits on "+parked+" (icebox)") {
		t.Errorf("a parked dep should be named on the row:\n%s", row)
	}
	// A dep the stages above already show needs no tag.
	if row := rowOf(second); strings.Contains(row, "waits on") {
		t.Errorf("a dep inside the epic, in an earlier stage, should not be tagged:\n%s", row)
	}

	// `show <epic>` is the same view.
	if viaShow := mustRun(t, "show", epic); viaShow != text {
		t.Errorf("show and epic show diverged:\n--- show ---\n%s\n--- epic show ---\n%s", viaShow, text)
	}
}

// An epic whose members have no deps is one stage; an epic whose members are all
// done has no stage at all; an empty epic prints only its header.
func TestEpicShowStagesAtTheEdges(t *testing.T) {
	initStore(t)

	flat := addEpic(t, "no deps")
	a := addTask(t, "a", "-e", flat, "--lane", "ready")
	b := addTask(t, "b", "-e", flat, "--lane", "backlog")
	_, stage := stagesOf(t, flat)
	wantStage(t, stage, a, 0)
	wantStage(t, stage, b, 0)
	if block := memberBlock(t, mustRun(t, "epic", "show", flat)); len(block) != 3 || block[0] != "  stage 0 (2):" {
		t.Errorf("an epic with no deps should be one stage 0 group:\n%s", strings.Join(block, "\n"))
	}

	finished := addEpic(t, "all done")
	c := addTask(t, "c", "-e", finished, "--lane", "ready")
	d := addTask(t, "d", "-e", finished, "--lane", "ready", "--dep", c)
	mustRun(t, "done", c)
	mustRun(t, "done", d)
	_, stage = stagesOf(t, finished)
	wantNoStage(t, stage, c)
	wantNoStage(t, stage, d)
	if block := memberBlock(t, mustRun(t, "epic", "show", finished)); len(block) != 1 || !strings.HasPrefix(block[0], "  done (2) — furrow ls ") {
		t.Errorf("a finished epic should be the one done line:\n%s", strings.Join(block, "\n"))
	}

	empty := addEpic(t, "empty")
	if text := mustRun(t, "epic", "show", empty, "--no-body"); !strings.HasSuffix(text, "tasks (0):\n") {
		t.Errorf("an empty epic should print only the header:\n%s", text)
	}
}

// A dep cycle has no true stage, so the epic is listed as it was before stages
// existed: flat, canonical order, with one note on stderr naming the lint
// code. The read still succeeds — `lint` is where a cycle fails.
func TestEpicShowListsACycleWithoutStages(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic")
	a := addTask(t, "a", "-e", epic, "--lane", "backlog")
	b := addTask(t, "b", "-e", epic, "--lane", "backlog", "--dep", a)
	// A member that only WAITS on the cycle has no stage either.
	c := addTask(t, "c", "-e", epic, "--lane", "backlog", "--dep", b)
	free := addTask(t, "free", "-e", epic, "--lane", "ready")
	finished := addTask(t, "finished", "-e", epic, "--lane", "ready")
	mustRun(t, "done", finished)
	// `--add-dep` refuses to close a cycle; a hand edit or a merge still can.
	addDanglingDep(t, a, b)

	ids, stage := stagesOf(t, epic)
	for _, id := range []string{a, b, c, free, finished} {
		wantNoStage(t, stage, id)
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return id == finished })

	text, stderr := mustSplit(t, "epic", "show", epic)
	if !strings.Contains(stderr, "dep cycle") || !strings.Contains(stderr, "furrow lint --code dep-cycle") {
		t.Errorf("stderr should say why there are no stages and where the cycle is named:\n%s", stderr)
	}
	// Under --json too, and through `show <epic>`: a null stage on every row
	// would otherwise read as "all parked".
	for _, args := range [][]string{{"--json", "epic", "show", epic}, {"--json", "show", epic}, {"show", epic}} {
		if _, stderr := mustSplit(t, args...); strings.Count(stderr, "dep cycle") != 1 {
			t.Errorf("%v should say once on stderr why there are no stages:\n%s", args, stderr)
		}
	}
	block := memberBlock(t, text)
	if len(block) != len(ids)+1 || !strings.HasPrefix(block[len(ids)], "  done (1) — furrow ls ") {
		t.Fatalf("a cycle epic should list its unfinished members flat, one row each, then the done line:\n%s", text)
	}
	block = block[:len(ids)]
	for i, line := range block {
		if f := strings.Fields(line); len(f) < 2 || f[1] != ids[i] {
			t.Errorf("row %d = %q, want member %s (canonical order)", i, line, ids[i])
		}
		// Every dep here is a member on the list, so no row needs a tag.
		if strings.Contains(line, "waits on") {
			t.Errorf("row %d should carry no tag: its dep is a listed member:\n%s", i, line)
		}
	}
	// The note names a real lint code: `lint` reports this board under it.
	if out, _ := run(t, "lint", "--code", "dep-cycle"); !strings.Contains(out, "dep-cycle") {
		t.Errorf("lint --code dep-cycle should report the cycle:\n%s", out)
	}
}

// groupHeaders is the group header lines of a member block, trimmed.
func groupHeaders(block []string) []string {
	var hs []string
	for _, line := range block {
		if strings.HasSuffix(line, "):") {
			hs = append(hs, strings.TrimSpace(line))
		}
	}
	return hs
}

// rowIn is the member block's row for id.
func rowIn(t *testing.T, block []string, id string) string {
	t.Helper()
	for _, line := range block {
		if f := strings.Fields(line); len(f) > 1 && f[1] == id {
			return line
		}
	}
	t.Fatalf("no row for %s:\n%s", id, strings.Join(block, "\n"))
	return ""
}

// A parked member has no stage and gives none to what waits on it: a dep on
// it is one stage, like a dep outside the epic, however long the parked chain
// behind it. Counting the parked members' own stages printed `stage 0, stage
// 2` with nothing in between. The parked rows come after the stages, lane by
// lane in lane order, and carry no `waits on` tag.
func TestEpicShowStagesDoNotCountParkedMembers(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic")
	p1 := addTask(t, "parked root", "-e", epic, "--lane", "icebox")
	p2 := addTask(t, "parked behind the root", "-e", epic, "--lane", "icebox", "--dep", p1)
	held := addTask(t, "parked in another lane", "-e", epic, "--lane", "waiting")
	start := addTask(t, "can start", "-e", epic, "--lane", "ready")
	b := addTask(t, "behind the parked chain", "-e", epic, "--lane", "backlog", "--dep", p2)
	c := addTask(t, "after b", "-e", epic, "--lane", "backlog", "--dep", b)

	ids, stage := stagesOf(t, epic)
	wantStage(t, stage, start, 0)
	wantStage(t, stage, b, 1)
	wantStage(t, stage, c, 2)
	for _, id := range []string{p1, p2, held} {
		wantNoStage(t, stage, id)
	}

	block := memberBlock(t, mustRun(t, "epic", "show", epic))
	// The parked lanes follow the stages in the order the canonical read
	// lists them, which is lane order.
	lanes := map[string]string{p1: "icebox", p2: "icebox", held: "waiting"}
	want := []string{"stage 0 (1):", "stage 1 (1):", "stage 2 (1):"}
	for _, id := range ids {
		if l, parked := lanes[id]; parked {
			n := 1
			if l == "icebox" {
				n = 2
			}
			if h := fmt.Sprintf("%s (%d):", l, n); !slices.Contains(want, h) {
				want = append(want, h)
			}
		}
	}
	if got := groupHeaders(block); !slices.Equal(got, want) {
		t.Errorf("groups = %v, want %v\n%s", got, want, strings.Join(block, "\n"))
	}
	if row := rowIn(t, block, b); !strings.HasSuffix(row, "← waits on "+p2+" (icebox)") {
		t.Errorf("the dep on a parked member should be named with its lane:\n%s", row)
	}
	if row := rowIn(t, block, p2); strings.Contains(row, "← waits on") {
		t.Errorf("a parked row is not waiting to start, so it carries no tag:\n%s", row)
	}

	// A dep loop through a parked member is not a cycle among the staged
	// members: the epic keeps its stages (lint still reports the loop).
	addDanglingDep(t, p2, b)
	_, stage = stagesOf(t, epic)
	wantStage(t, stage, b, 1)
	wantStage(t, stage, c, 2)
}

// When every member waits on something the epic cannot show, nothing can
// start, and the list says so by beginning at stage 1. An id the board does
// not hold is called missing, not a task outside the epic.
func TestEpicShowStagesBeginAtOneWhenNothingCanStart(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic")
	other := addEpic(t, "another epic")
	outside := addTask(t, "outside", "-e", other, "--lane", "ready")
	m := addTask(t, "waits outside", "-e", epic, "--lane", "backlog", "--dep", outside)
	lost := addTask(t, "waits on nothing the board holds", "-e", epic, "--lane", "backlog")
	addDanglingDep(t, lost, "t-zzzzz")

	_, stage := stagesOf(t, epic)
	wantStage(t, stage, m, 1)
	wantStage(t, stage, lost, 1)
	block := memberBlock(t, mustRun(t, "epic", "show", epic))
	if got := groupHeaders(block); !slices.Equal(got, []string{"stage 1 (2):"}) {
		t.Errorf("groups = %v, want one stage 1 group\n%s", got, strings.Join(block, "\n"))
	}
	if row := rowIn(t, block, m); !strings.HasSuffix(row, "← waits on "+outside+" (outside this epic)") {
		t.Errorf("row = %q", row)
	}
	if row := rowIn(t, block, lost); !strings.HasSuffix(row, "← waits on t-zzzzz (missing)") {
		t.Errorf("a dep the board does not hold should be called missing:\n%s", row)
	}
}

// The stages are printed in number order, not in the order of their text:
// stage 10 comes after stage 9.
func TestEpicShowStagesPastNineStayInOrder(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "a long chain")
	prev := addTask(t, "link 0", "-e", epic, "--lane", "ready")
	var want []string
	for i := 1; i <= 11; i++ {
		want = append(want, fmt.Sprintf("stage %d (1):", i-1))
		prev = addTask(t, fmt.Sprintf("link %d", i), "-e", epic, "--lane", "backlog", "--dep", prev)
	}
	want = append(want, "stage 11 (1):")
	if got := groupHeaders(memberBlock(t, mustRun(t, "epic", "show", epic, "--no-body"))); !slices.Equal(got, want) {
		t.Errorf("groups = %v\nwant %v", got, want)
	}
}

// The done members are one line, and the command on it lists every one of them:
// from a checkout whose repo scope hides another repo's tasks, on a closed epic,
// and on a board whose done lane is named in two words. `--json` keeps the rows.
func TestEpicShowDoneLineListsEveryDoneMember(t *testing.T) {
	for name, lanes := range map[string]string{"done": "", "all done": spacedLanes} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(app.EnvBoard, "")
			t.Setenv(app.EnvDir, "")
			scope := filepath.Join(t.TempDir(), "org")
			if _, err := initBoard(filepath.Join(scope, "projects")); err != nil {
				t.Fatal(err)
			}
			board := filepath.Join(scope, "projects", app.DirName)
			if lanes != "" {
				if err := os.WriteFile(filepath.Join(board, "config.toml"), []byte(lanes), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			testutil.UserConfig(t, testutil.BoardEntry(board, "auto", scope))
			checkout := filepath.Join(scope, "code")
			if err := os.MkdirAll(filepath.Join(checkout, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			origin := "[remote \"origin\"]\n\turl = git@github.com:me/code.git\n"
			if err := os.WriteFile(filepath.Join(checkout, ".git", "config"), []byte(origin), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(checkout)

			epic := addEpic(t, "an epic")
			here := addTask(t, "finished here", "-e", epic)
			there := addTask(t, "finished in another repo", "-e", epic, "-r", "me/other")
			open := addTask(t, "still open", "-e", epic)
			mustRun(t, "done", here, there)

			line := func() string {
				t.Helper()
				text := mustRun(t, "epic", "show", epic)
				if strings.Contains(text, here) || strings.Contains(text, there) {
					t.Errorf("a done member still has a row:\n%s", text)
				}
				if viaShow := mustRun(t, "show", epic); viaShow != text {
					t.Errorf("show and epic show diverged:\n%s\n---\n%s", viaShow, text)
				}
				block := memberBlock(t, text)
				return block[len(block)-1]
			}
			listed := func(line string) []string {
				t.Helper()
				head, command, ok := strings.Cut(line, " — ")
				if !ok || head != "  "+name+" (2)" {
					t.Fatalf("done line = %q, want the lane, the count and a command", line)
				}
				var rows []struct {
					ID string `json:"id"`
				}
				out := mustRun(t, append([]string{"--json"}, shellWords(command)[1:]...)...)
				if err := json.Unmarshal([]byte(out), &rows); err != nil {
					t.Fatalf("`%s`: %v\n%s", command, err, out)
				}
				var ids []string
				for _, r := range rows {
					ids = append(ids, r.ID)
				}
				slices.Sort(ids)
				return ids
			}
			want := []string{here, there}
			slices.Sort(want)
			if got := listed(line()); !slices.Equal(got, want) {
				t.Errorf("the printed command lists %v, want every done member %v", got, want)
			}
			if ids, _ := stagesOf(t, epic); len(ids) != 3 {
				t.Errorf("--json tasks = %v, want all three members", ids)
			}

			mustRun(t, "done", open)
			mustRun(t, "epic", "done", epic)
			mustRun(t, "set", open, "--clear-epic")
			if got := listed(line()); !slices.Equal(got, want) {
				t.Errorf("on a closed epic the printed command lists %v, want %v", got, want)
			}
		})
	}
}
