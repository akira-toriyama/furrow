package app

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// fillRepo makes n epics that use repos and puts them in the active lane
// without asking the limit, as a task write or a merge can.
func fillRepo(t *testing.T, a *App, n int, repos ...string) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = mustEpicIn(t, a, fmt.Sprintf("%s %d", repos[0], i), repos...)
		placeEpic(t, a, ids[i], a.EpicLanes().Active)
	}
	slices.Sort(ids)
	return ids
}

// activation is one of the two commands that put an epic in the active lane.
// The epic --activate stands beside uses no repo, so it frees nothing.
var activations = map[string]func(t *testing.T, a *App, id string) (*EpicMoveResult, error){
	"epic move": func(_ *testing.T, a *App, id string) (*EpicMoveResult, error) {
		return a.EpicMove([]string{id}, a.EpicLanes().Active, EpicMoveOpts{})
	},
	"--activate": func(t *testing.T, a *App, id string) (*EpicMoveResult, error) {
		t.Helper()
		beside := mustEpic(t, a, "beside", EpicAddOpts{})
		return a.EpicMove([]string{beside}, a.EpicLanes().Done, EpicMoveOpts{Activate: &id})
	},
}

// wantLimitErr checks a refusal names exactly the repos of want, each with the
// epics active there, and returns its message.
func wantLimitErr(t *testing.T, err error, limit int, want map[string][]string) string {
	t.Helper()
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindEpicActiveClash || fe.Code != core.CodeValidation {
		t.Fatalf("want an epic-active-clash refusal, got %v", err)
	}
	d, _ := fe.Details.(map[string]any)
	held, _ := d["held"].(map[string][]string)
	tasks, _ := d["slot_tasks"].(map[string]map[string][]string)
	if d["limit"] != limit || len(held) != len(want) {
		t.Errorf("details = %v, want limit %d and the repos of %v", d, limit, want)
	}
	for repo, ids := range want {
		if !slices.Equal(held[repo], ids) {
			t.Errorf("held[%s] = %v, want %v", repo, held[repo], ids)
		}
		for _, id := range ids {
			ts := tasks[repo][id]
			if len(ts) == 0 || !strings.Contains(fe.Msg, id+" (task "+ts[0]) {
				t.Errorf("slot_tasks[%s][%s] = %v; want its tasks there, and in the message: %s", repo, id, ts, fe.Msg)
			}
		}
	}
	return fe.Msg
}

// The active lane takes as many epics per repo as the board lets in, by either
// command, and refuses the next one without a write. 0 takes any number.
func TestTheActiveLaneTakesEpicsUpToTheLimit(t *testing.T) {
	for name, activate := range activations {
		for board, opts := range map[string][]appOpt{"the shipped config": nil, "2 written": {activeLimit(2)}} {
			t.Run(name+", "+board, func(t *testing.T) {
				a, _ := newAppWith(opts...)
				var ids []string
				for i := range 2 {
					id := mustEpicIn(t, a, fmt.Sprintf("epic %d", i), "o/r")
					if _, err := activate(t, a, id); err != nil {
						t.Fatalf("active epic %d of 2: %v", i+1, err)
					}
					ids = append(ids, id)
				}
				slices.Sort(ids)
				if ps := problemsWithCode(mustLint(t, a), "epic-multi-active"); len(ps) != 0 {
					t.Errorf("at the limit, lint = %v, want nothing", ps)
				}
				third := mustEpicIn(t, a, "third", "o/r")
				before := epicBoardBytes(t, a)
				_, err := activate(t, a, third)
				wantLimitErr(t, err, 2, map[string][]string{"o/r": ids})
				if e := mustLoadEpic(t, a, third); e.IsActive(a.EpicLanes()) || e.Activated != nil {
					t.Errorf("a refused move wrote %+v", e)
				}
				if got := epicBoardBytes(t, a); name == "epic move" && got != before {
					t.Errorf("a refused move wrote the board:\n%s\nwant\n%s", got, before)
				}
			})
		}
		t.Run(name+", no limit", func(t *testing.T) {
			a, _ := newAppWith(activeLimit(0))
			for i := range 5 {
				if _, err := activate(t, a, mustEpicIn(t, a, fmt.Sprintf("epic %d", i), "o/r")); err != nil {
					t.Fatalf("epic %d on a board with no limit: %v", i+1, err)
				}
			}
			if ps := problemsWithCode(mustLint(t, a), "epic-multi-active"); len(ps) != 0 {
				t.Errorf("with no limit, lint = %v, want nothing", ps)
			}
		})
	}
}

// A repo that is over the limit already refuses only a command that adds an
// epic there. One that takes one out and puts one in goes through, by `epic
// done` and by `epic move`, and says the repo is still over.
func TestARepoOverTheLimitLetsASwapThrough(t *testing.T) {
	for _, lane := range []string{"achieved", "someday"} {
		t.Run(lane, func(t *testing.T) {
			a, _ := newAppWith(activeLimit(2))
			ids := fillRepo(t, a, 3, "o/r")
			next := mustEpicIn(t, a, "next", "o/r")

			_, err := a.EpicMove([]string{next}, "active", EpicMoveOpts{})
			wantLimitErr(t, err, 2, map[string][]string{"o/r": ids})
			if n := a.TakeNotes(); len(n) != 0 {
				t.Errorf("a refusal left notes: %q", n)
			}

			if _, err := a.EpicMove(ids[:1], lane, EpicMoveOpts{Activate: &next}); err != nil {
				t.Fatalf("a swap in a repo over the limit: %v", err)
			}
			now := []string{ids[1], ids[2], next}
			slices.Sort(now)
			want := "still over the limit of 2 active epic(s) per repo, as before this move: o/r 3 (" + strings.Join(now, ", ") + ")"
			if n := a.TakeNotes(); !slices.Equal(n, []string{want}) {
				t.Errorf("notes = %q, want %q", n, want)
			}
		})
	}
}

// A swap counts a repo by its folded name on both sides: taking out the one epic
// that spells it with a capital changes the name the repo goes by, not the
// number of epics there.
func TestASwapThatRespellsTheRepoAddsNoEpic(t *testing.T) {
	a, _ := newAppWith(activeLimit(1))
	ids := fillRepo(t, a, 2, "o/r")
	next := mustEpicIn(t, a, "next", "o/r")
	respellMembers(t, a, ids[0], "O/r")
	if _, err := a.EpicMove(ids[:1], "someday", EpicMoveOpts{Activate: &next}); err != nil {
		t.Fatalf("a swap that keeps the number: %v", err)
	}
	if n := a.TakeNotes(); len(n) != 1 || !strings.Contains(n[0], "o/r 2 (") {
		t.Errorf("notes = %q, want the one about o/r", n)
	}
}

// The note about a repo still over the limit is about the epic that entered: a
// repo it does not use was over it for reasons of its own.
func TestTheStillOverNoteLeavesOutReposTheEpicDoesNotUse(t *testing.T) {
	a, _ := newAppWith(activeLimit(1))
	fillRepo(t, a, 2, "o/far")
	next := mustEpicIn(t, a, "next", "o/near")
	if _, err := a.EpicMove([]string{next}, "active", EpicMoveOpts{}); err != nil {
		t.Fatal(err)
	}
	if n := a.TakeNotes(); len(n) != 0 {
		t.Errorf("notes = %q, want none: %s does not use o/far", n, next)
	}
}

// One repo that gains an epic past the limit refuses the command, and is the
// only one the refusal names: a repo as far over it as before is not its reason.
func TestALimitRefusalNamesOnlyTheReposThatGain(t *testing.T) {
	a, _ := newAppWith(activeLimit(2))
	over := fillRepo(t, a, 3, "o/over")
	full := fillRepo(t, a, 2, "o/full")
	next := mustEpicIn(t, a, "next", "o/over", "o/full")

	_, err := a.EpicMove(over[:1], "someday", EpicMoveOpts{Activate: &next})
	msg := wantLimitErr(t, err, 2, map[string][]string{"o/full": full})
	if strings.Contains(msg, "o/over") {
		t.Errorf("the refusal names o/over, which gains nothing: %s", msg)
	}
}

// Each of the two ways out runs as printed, and the refused command then goes
// through — also where the repo was far past the limit, where one more than it
// or one epic parked would not be enough, and with two repos in the way.
func TestTheCommandsOfALimitRefusalWork(t *testing.T) {
	raise := regexp.MustCompile("`furrow config set epic.max_active_per_repo ([0-9]+)`")
	park := regexp.MustCompile("`furrow epic move ([^`]+) someday`")
	for _, c := range []struct {
		name  string
		limit int
		fill  map[string]int // repo -> epics active in it alone
	}{
		{"at the limit", 2, map[string]int{"o/r": 2}},
		{"over a limit of 1", 1, map[string]int{"o/r": 3}},
		{"two repos, the fuller one last", 2, map[string]int{"o/r": 2, "o/s": 4}},
		{"two repos, the fuller one first", 2, map[string]int{"o/r": 4, "o/s": 2}},
	} {
		for _, way := range []string{"raise", "park"} {
			t.Run(c.name+", "+way, func(t *testing.T) {
				a, _ := newAppWith(activeLimit(c.limit))
				var repos []string
				for repo, n := range c.fill {
					fillRepo(t, a, n, repo)
					repos = append(repos, repo)
				}
				next := mustEpicIn(t, a, "next", repos...)
				_, err := a.EpicMove([]string{next}, "active", EpicMoveOpts{})
				if err == nil {
					t.Fatal("fixture: the move must be refused")
				}
				if way == "raise" {
					m := raise.FindStringSubmatch(err.Error())
					if m == nil {
						t.Fatalf("no command raises the limit: %v", err)
					}
					a.Cfg.EpicMaxActivePerRepo, _ = strconv.Atoi(m[1])
				} else {
					m := park.FindStringSubmatch(err.Error())
					if m == nil {
						t.Fatalf("no command makes room: %v", err)
					}
					if _, err := a.EpicMove(strings.Fields(m[1]), "someday", EpicMoveOpts{}); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := a.EpicMove([]string{next}, "active", EpicMoveOpts{}); err != nil {
					t.Errorf("after the command it printed: %v", err)
				}
			})
		}
	}
}

// Too many epics in one command is the command's to fix: parking an epic it
// names again would undo itself, so none is offered.
func TestALimitRefusalDoesNotParkWhatTheCommandNames(t *testing.T) {
	a, _ := newAppWith(activeLimit(1))
	here := fillRepo(t, a, 1, "o/r")[0]
	next := mustEpicIn(t, a, "next", "o/r")
	_, err := a.EpicMove([]string{here, next}, "active", EpicMoveOpts{})
	if err == nil || !strings.Contains(err.Error(), "name fewer epics in one command") || strings.Contains(err.Error(), "furrow epic move") {
		t.Errorf("err = %v, want it to ask for fewer epics and park none", err)
	}
}

// The proposals read a repo as free while it is under the limit, and as held by
// every epic that fills it once it is not.
func TestProposalsCountByTheLimit(t *testing.T) {
	a, _ := newAppWith(activeLimit(2))
	before := mustEpicIn(t, a, "before", "o/r")
	activateAndLeave(t, a, before)
	left := mustEpicIn(t, a, "left", "o/r")
	next := mustEpicIn(t, a, "next", "o/r")
	mustSetSuccessor(t, a, left, next)
	one := fillRepo(t, a, 1, "o/r")

	if s := a.SuccessorSuggest(left); s == nil || s.ID != next || s.Reason != "" || s.Held != nil {
		t.Errorf("one of two: successor = %+v, want %s proposed plainly", s, next)
	}
	if prev, held := a.PreviousActiveSuggest(left); prev == nil || prev.ID != before || held != nil {
		t.Errorf("one of two: previous = %+v, held = %v; want %s", prev, held, before)
	}

	both := append(one, fillRepo(t, a, 1, "o/r")...)
	slices.Sort(both)
	if s := a.SuccessorSuggest(left); s == nil || s.Reason != SuccessorSlotHeld || !slices.Equal(s.Held["o/r"], both) {
		t.Errorf("two of two: successor = %+v, want slot-held by %v", s, both)
	}
	if prev, held := a.PreviousActiveSuggest(left); prev != nil || !slices.Equal(held["o/r"], both) {
		t.Errorf("two of two: previous = %+v, held = %v; want none, held by %v", prev, held, both)
	}

	a.Cfg.EpicMaxActivePerRepo = 0
	if s := a.SuccessorSuggest(left); s == nil || s.Reason != "" {
		t.Errorf("no limit: successor = %+v, want it proposed plainly", s)
	}
}

// On a board that raises epic-multi-active to an error, the note about new lint
// errors goes by repo, though several repos are one finding: leaving one of two
// repos over the limit is no new error, and a second one is.
func TestARaisedMultiActiveIsNewPerRepo(t *testing.T) {
	a, _ := newAppWith(activeLimit(1), withCfg(func(c *config.Config) {
		c.LintSeverity = map[string]string{"epic-multi-active": "error"}
	}))
	fresh := func() *App { return NewWithStore(a.Store, a.Cfg, a.Clock) }
	x := fillRepo(t, a, 2, "o/x")
	y := fillRepo(t, a, 2, "o/y")

	b := fresh()
	if _, err := b.EpicMove(y[:1], "someday", EpicMoveOpts{}); err != nil {
		t.Fatal(err)
	}
	if ps, err := lintErrorsOf(b); err != nil || len(ps) != 0 {
		t.Errorf("leaving o/y at the limit, with o/x still over: new errors %v (%v), want none", ps, err)
	}

	b = fresh()
	mustMember(t, b, y[1], "ready", "o/z")
	b = fresh()
	mustMember(t, b, x[0], "ready", "o/z")
	if ps, err := lintErrorsOf(b); err != nil || len(ps) != 1 || ps[0].Code != "epic-multi-active" {
		t.Errorf("a task that takes o/z over the limit: new errors %v (%v), want one epic-multi-active", ps, err)
	}
}

// overLimit is what the App's writes say about the limit.
func overLimit(t *testing.T, a *App) string {
	t.Helper()
	f, err := a.WriteFindings()
	if err != nil {
		t.Fatal(err)
	}
	return f.OverLimit
}

// A task write is told of the limit when it brings one more active epic to a
// repo past it, and of nothing else: not of a repo that was over already, one at
// the limit, an epic that is not active, or a board without a limit.
func TestATaskWriteIsToldOnlyOfTheRepoItTakesPastTheLimit(t *testing.T) {
	for _, c := range []struct {
		name  string
		limit int
		here  int    // epics active in o/r already
		lane  string // the lane of the epic the task is filed under
		told  bool
	}{
		{"one past it", 1, 1, "active", true},
		{"past it, and it was over", 1, 2, "active", true},
		{"at it", 2, 1, "active", false},
		{"no limit", 0, 3, "active", false},
		{"an epic not active", 1, 1, "someday", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := newAppWith(activeLimit(c.limit))
			here := fillRepo(t, a, c.here, "o/r")
			fillRepo(t, a, 2, "o/far")
			mine := mustEpicIn(t, a, "mine", "o/mine")
			placeEpic(t, a, mine, c.lane)

			b := NewWithStore(a.Store, a.Cfg, a.Clock)
			task := mustMember(t, b, mine, "ready", "o/r")
			got := overLimit(t, b)
			if (got != "") != c.told {
				t.Fatalf("told %q, want told = %v", got, c.told)
			}
			if c.told {
				epics := append(slices.Clone(here), mine)
				slices.Sort(epics)
				for _, want := range []string{
					fmt.Sprintf("the limit of %d active epic(s) per repo: o/r %d (%s) — ", c.limit, len(epics), strings.Join(epics, ", ")),
					"`furrow set " + task.ID + " -e <epic>`",
					fmt.Sprintf("`furrow config set epic.max_active_per_repo %d`", len(epics)),
				} {
					if !strings.Contains(got, want) {
						t.Errorf("told %q, which lacks %q", got, want)
					}
				}
			}

			b = NewWithStore(a.Store, a.Cfg, a.Clock)
			mustMember(t, b, mine, "ready", "o/r")
			if got := overLimit(t, b); got != "" {
				t.Errorf("a second task of the epic brings none, told %q", got)
			}
		})
	}
}

// The repos of one write are one line, with the number that lets the fullest of
// them in, and the tasks to refile are named only where all of them fit.
func TestTheOverLimitLineNamesEveryRepoAndTaskOrNone(t *testing.T) {
	a, _ := newAppWith(activeLimit(1))
	fillRepo(t, a, 3, "o/a")
	fillRepo(t, a, 1, "o/b")
	mine := mustEpicIn(t, a, "mine", "o/mine")
	placeEpic(t, a, mine, "active")
	add := func(n int) (ids []string, told string) {
		b := NewWithStore(a.Store, a.Cfg, a.Clock)
		for range n {
			ids = append(ids, mustMember(t, b, mine, "ready", "o/a", "o/b").ID)
		}
		slices.Sort(ids)
		return ids, overLimit(t, b)
	}

	ids, got := add(3)
	for _, want := range []string{"o/a 4 (", "o/b 2 (", "`furrow set " + strings.Join(ids, " ") + " -e <epic>`", "max_active_per_repo 4`"} {
		if !strings.Contains(got, want) {
			t.Errorf("told %q, which lacks %q", got, want)
		}
	}
	if _, err := a.RemoveTasks(ids, RemoveOpts{Force: true, Apply: true}); err != nil {
		t.Fatal(err)
	}
	if _, got = add(4); !strings.Contains(got, "`furrow set <id>... -e <epic>`") {
		t.Errorf("four tasks: told %q, want no part of them named", got)
	}
}

// The tasks to refile are the write's own, also when it changes the spelling the
// repo is reported in: the epic that was there is not a newcomer.
func TestTheOverLimitLineNamesOnlyTheTasksThatTookTheSlot(t *testing.T) {
	a, _ := newAppWith(activeLimit(1))
	fillRepo(t, a, 1, "o/r")
	mine := mustEpic(t, a, "mine", EpicAddOpts{})
	mustMember(t, a, mine, "done", "o/r") // holds no slot, so not one to refile
	task := mustMember(t, a, mine, "icebox", "o/r")
	placeEpic(t, a, mine, "active")
	respellMembers(t, a, mine, "O/r")

	b := NewWithStore(a.Store, a.Cfg, a.Clock)
	if _, err := b.Move(task.ID, "ready"); err != nil {
		t.Fatal(err)
	}
	if got := overLimit(t, b); !strings.Contains(got, "O/r 2 (") || !strings.Contains(got, "`furrow set "+task.ID+" -e <epic>`") {
		t.Errorf("told %q, want O/r and the task %s alone", got, task.ID)
	}
}
