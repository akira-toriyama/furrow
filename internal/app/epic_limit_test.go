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
		{"two repos", 2, map[string]int{"o/r": 2, "o/s": 4}},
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
	if ps, err := b.NewLintErrors(); err != nil || len(ps) != 0 {
		t.Errorf("leaving o/y at the limit, with o/x still over: new errors %v (%v), want none", ps, err)
	}

	b = fresh()
	mustMember(t, b, y[1], "ready", "o/z")
	b = fresh()
	mustMember(t, b, x[0], "ready", "o/z")
	if ps, err := b.NewLintErrors(); err != nil || len(ps) != 1 || ps[0].Code != "epic-multi-active" {
		t.Errorf("a task that takes o/z over the limit: new errors %v (%v), want one epic-multi-active", ps, err)
	}
}
