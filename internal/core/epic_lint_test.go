package core

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// activeProblems is epic-multi-active over a board whose every lane but done
// takes a slot.
func activeProblems(tasks []Task, epics []Epic) []Problem {
	noSlot := map[string]bool{"done": true}
	return activeEpicProblems(epics, DeriveEpicRepos(tasks, noSlot), recLanes, 1)
}

// idleRepos is the idle repos of the same board.
func idleRepos(tasks []Task, epics []Epic) []IdleRepo {
	done := map[string]bool{"done": true}
	return IdleRepos(tasks, epics, DeriveEpicRepos(tasks, done), done, done, recLanes)
}

func problemsOf(ps []Problem, code string) []Problem {
	var out []Problem
	for _, p := range ps {
		if p.Code == code {
			out = append(out, p)
		}
	}
	return out
}

// Two active epics whose members name one repo in two spellings are using one
// repo twice: the slot arithmetic folds case, as every repo match does, and
// the problem names the repo in the smallest spelling the members carry, not
// the fold's. One epic whose members name the repo in two spellings holds ONE
// slot.
func TestActiveEpicProblemsFoldRepoCase(t *testing.T) {
	epics := []Epic{
		{ID: "e-upper", Title: "u", Lane: "active"},
		{ID: "e-lower", Title: "l", Lane: "active"},
	}
	tasks := []Task{
		{ID: "t-u", Lane: "ready", Epic: "e-upper", Repos: []string{"O/R"}},
		{ID: "t-l", Lane: "ready", Epic: "e-lower", Repos: []string{"o/r"}},
	}
	got := problemsOf(activeProblems(tasks, epics), "epic-multi-active")
	if len(got) != 1 || got[0].ID != "O/R" {
		t.Errorf("want one epic-multi-active with id O/R, got %+v", got)
	}

	one := []Epic{{ID: "e-both", Title: "b", Lane: "active"}}
	tasks = []Task{
		{ID: "t-u", Lane: "ready", Epic: "e-both", Repos: []string{"O/R"}},
		{ID: "t-l", Lane: "ready", Epic: "e-both", Repos: []string{"o/r"}},
	}
	if got := problemsOf(activeProblems(tasks, one), "epic-multi-active"); len(got) != 0 {
		t.Errorf("one epic whose members name O/R and o/r: got %+v", got)
	}
}

// The idle-repo direction folds the same way: an active epic whose member is
// spelled `foo-bar/BAZ` covers open work spelled `Foo-Bar/baz` (the slot map
// is keyed folded since #489, and the lookup compared the task's raw spelling
// against it — t-5h94), and open work in two spellings of one repo with no
// epic is ONE idle repo, reported in the spelling its tasks carry.
func TestIdleReposFoldCase(t *testing.T) {
	epics := []Epic{{ID: "e-epic", Title: "epic", Lane: "active"}}
	tasks := []Task{
		{ID: "t-0", Lane: "ready", Epic: "e-epic", Repos: []string{"foo-bar/BAZ"}},
		{ID: "t-1", Lane: "ready", Repos: []string{"Foo-Bar/baz"}},
	}
	if got := idleRepos(tasks, epics); len(got) != 0 {
		t.Errorf("active epic with a member in foo-bar/BAZ, open task Foo-Bar/baz: got %+v", got)
	}

	tasks = []Task{
		{ID: "t-1", Lane: "ready", Repos: []string{"foo-bar/baz"}},
		{ID: "t-2", Lane: "ready", Repos: []string{"Foo-Bar/baz"}},
	}
	closed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	epics = []Epic{{ID: "e-closed", Title: "closed", Lane: "achieved", Closed: &closed}}
	got := idleRepos(tasks, epics)
	if len(got) != 1 || got[0].Repo != "Foo-Bar/baz" || !slices.Equal(got[0].Unfiled, []string{"t-1", "t-2"}) {
		t.Errorf("two spellings of one idle repo: want Foo-Bar/baz alone, with both tasks, got %+v", got)
	}
}

// Both active-lane rules ask which epic is USING a repo (EpicRepos.Slot), not
// which one belongs to it (Member). Read by Member, the first case below would
// report a clash between an epic at work in o/r and one whose work there is
// done, and the second would call o/r covered by an epic that is finished
// with it.
func TestActiveEpicRulesCountTheSlotNotTheMembers(t *testing.T) {
	epics := []Epic{
		{ID: "e-work", Title: "at work", Lane: "active"},
		{ID: "e-over", Title: "over in o/r", Lane: "active"},
	}
	tasks := []Task{
		{ID: "t-1", Lane: "ready", Epic: "e-work", Repos: []string{"o/r"}},
		{ID: "t-2", Lane: "done", Epic: "e-over", Repos: []string{"o/r"}},
		{ID: "t-3", Lane: "ready", Epic: "e-over", Repos: []string{"o/other"}},
	}
	if got := problemsOf(activeProblems(tasks, epics), "epic-multi-active"); len(got) != 0 {
		t.Errorf("an epic whose work in o/r is done holds no slot there: got %+v", got)
	}

	// e-work's task moves to done too: nobody is using o/r, and the unfiled
	// open task there has no active epic.
	tasks[0].Lane = "done"
	tasks = append(tasks, Task{ID: "t-4", Lane: "ready", Repos: []string{"o/r"}})
	got := idleRepos(tasks, epics)
	if len(got) != 1 || got[0].Repo != "o/r" || !slices.Equal(got[0].Active, []string{"e-work", "e-over"}) {
		t.Errorf("open work in o/r, and every active epic finished with it: want o/r idle beside both, got %+v", got)
	}
}

// epic-required is the board's to switch on: an open unfiled task on a board
// with an epic is no finding until requireEpic, and even then the rule waits for
// the first epic and exempts a terminal-lane task.
func TestEpicRequiredIsOffUntilTheBoardAsks(t *testing.T) {
	idx := &Index{Tasks: []Task{
		{ID: "t-open0", Lane: "ready"},
		{ID: "t-done0", Lane: "done"},
		{ID: "t-filed", Lane: "ready", Epic: "e-epic"},
	}}
	terminal := map[string]bool{"done": true}
	box := []Epic{{ID: "e-epic", Title: "b", Lane: "active"}}
	required := func(ps []Problem) []string {
		var ids []string
		for _, p := range ps {
			if p.Code == "epic-required" {
				if p.Severity != SevError {
					t.Errorf("epic-required = %+v, want an error", p)
				}
				ids = append(ids, p.ID)
			}
		}
		return ids
	}
	if got := required(EpicProblems(idx, box, terminal, nil, recLanes, 1, nil, false)); len(got) != 0 {
		t.Errorf("off by default: got epic-required on %v", got)
	}
	if got := required(EpicProblems(idx, nil, terminal, nil, recLanes, 1, nil, true)); len(got) != 0 {
		t.Errorf("a board with no epic has nothing to file under: got epic-required on %v", got)
	}
	if got := required(EpicProblems(idx, box, terminal, nil, recLanes, 1, nil, true)); len(got) != 1 || got[0] != "t-open0" {
		t.Errorf("switched on = %v, want only the open unfiled task t-open0", got)
	}
}

// epic-multi-active counts by the board's limit: a repo AT it is fine, one past
// it is a warn that says both numbers, 0 is no limit, and several repos fold
// into one finding, as epic-no-active's do.
func TestEpicMultiActiveCountsByTheLimit(t *testing.T) {
	epics := []Epic{
		{ID: "e-a", Lane: "active"}, {ID: "e-b", Lane: "active"}, {ID: "e-c", Lane: "active"},
		{ID: "e-idle", Lane: "someday"},
	}
	var tasks []Task
	for epic, repos := range map[string][]string{"e-a": {"o/x", "o/y"}, "e-b": {"o/x", "o/y"}, "e-c": {"o/x"}, "e-idle": {"o/x", "o/y"}} {
		tasks = append(tasks, Task{ID: "t-" + epic, Lane: "ready", Epic: epic, Repos: repos})
	}
	repos := DeriveEpicRepos(tasks, nil)
	for _, c := range []struct {
		limit int
		id    string // "" = no finding
		says  []string
	}{
		{0, "", nil},
		{3, "", nil},
		{2, "o/x", []string{"3 epics are active for o/x (e-a, e-b, e-c), over the limit of 2", "`furrow config set epic.max_active_per_repo 3`", "`furrow epic move <id>... someday`"}},
		{1, "board", []string{"2 repos have more active epics than the limit of 1: o/x 3 (e-a, e-b, e-c), o/y 2 (e-a, e-b)", "`furrow config set epic.max_active_per_repo 3`"}},
	} {
		got := problemsOf(activeEpicProblems(epics, repos, recLanes, c.limit), "epic-multi-active")
		if c.id == "" {
			if len(got) != 0 {
				t.Errorf("limit %d: %+v, want no finding", c.limit, got)
			}
			continue
		}
		if len(got) != 1 || got[0].ID != c.id || got[0].Severity != SevWarn {
			t.Errorf("limit %d: %+v, want one warn about %s", c.limit, got, c.id)
			continue
		}
		for _, s := range c.says {
			if !strings.Contains(got[0].Msg, s) {
				t.Errorf("limit %d: %q does not say %q", c.limit, got[0].Msg, s)
			}
		}
	}
}

// The tasks that hold an epic's slot in a repo are its members there whose work
// is not over, whatever the case either names the repo in.
func TestSlotTasksAreTheMembersThatHoldTheRepo(t *testing.T) {
	tasks := []Task{
		{ID: "t-2", Lane: "ready", Epic: "e-a", Repos: []string{"o/y", "O/X"}},
		{ID: "t-1", Lane: "waiting", Epic: "e-a", Repos: []string{"o/x"}},
		{ID: "t-3", Lane: "done", Epic: "e-a", Repos: []string{"o/x"}},
		{ID: "t-4", Lane: "ready", Epic: "e-a", Repos: []string{"o/y"}},
		{ID: "t-5", Lane: "ready", Epic: "e-b", Repos: []string{"o/x"}},
	}
	if got := SlotTasks(tasks, map[string]bool{"done": true}, "e-a", "o/x"); !slices.Equal(got, []string{"t-1", "t-2"}) {
		t.Errorf("SlotTasks = %v, want t-1 and t-2", got)
	}
}

// A repo over the limit is the write's doing only when it gains an epic there,
// and it is one repo however each side spells it.
func TestSplitOverLimit(t *testing.T) {
	before := []RepoEpics{
		{"O/same", []string{"e-a", "e-b"}},
		{"o/fewer", []string{"e-a", "e-b", "e-c"}},
		{"o/more", []string{"e-a", "e-b"}},
	}
	after := []RepoEpics{
		{"o/at", []string{"e-a"}},
		{"o/fewer", []string{"e-a", "e-b"}},
		{"o/more", []string{"e-a", "e-b", "e-c"}},
		{"o/new", []string{"e-a", "e-b"}},
		{"o/same", []string{"e-b", "e-c"}},
	}
	names := func(us []RepoEpics) string {
		var out []string
		for _, u := range us {
			out = append(out, u.Repo)
		}
		return strings.Join(out, " ")
	}
	grown, kept := SplitOverLimit(before, after, 1)
	if got := names(grown); got != "o/more o/new" {
		t.Errorf("grown = %q, want o/more and o/new", got)
	}
	if got := names(kept); got != "o/fewer o/same" {
		t.Errorf("kept = %q, want o/fewer and o/same", got)
	}
	if grown, kept := SplitOverLimit(before, after, 0); len(grown)+len(kept) != 0 {
		t.Errorf("with no limit: %v and %v, want nothing", grown, kept)
	}
}

// epic-empty is about an epic someone could still file work under: open, not
// standing, in a lane that is not in doubt, with no task in any store.
func TestEpicEmpty(t *testing.T) {
	closed := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	epics := []Epic{
		{ID: "e-empty", Lane: "someday"},
		{ID: "e-work", Lane: "active"},
		{ID: "e-unsaid", Lane: "nowhere"},
		{ID: "e-lost", Lane: "someday", Closed: &closed},
		{ID: "e-archived", Lane: "active"},
		{ID: "e-board", Lane: "active"},
		{ID: "e-standing", Lane: "standing"},
		{ID: "e-closed", Lane: "achieved"},
		{ID: "e-dropped", Lane: "dropped"},
	}
	board := []Task{{ID: "t-1", Epic: "e-board", Lane: "icebox"}, {ID: "t-2"}}
	archive := []Task{{ID: "t-3", Epic: "e-archived", Lane: "done"}}
	var got []string
	for _, p := range EmptyEpicProblems(epics, recLanes, nil, board, archive) {
		if p.Code != "epic-empty" || p.Severity != SevWarn || !strings.Contains(p.Msg, "`furrow epic done "+p.ID+"`") {
			t.Errorf("finding = %+v, want an epic-empty warn that says how to close it", p)
		}
		got = append(got, p.ID)
	}
	if want := []string{"e-empty", "e-work"}; !slices.Equal(got, want) {
		t.Errorf("epic-empty for %v, want %v", got, want)
	}
}
