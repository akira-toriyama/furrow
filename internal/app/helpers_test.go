package app

import (
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/memstore"
)

// The one way an app test builds its App. Twenty constructors used to spell
// the same three lines with a different clock, zone or config edit, and
// nineteen of them hard-coded the epic id prefix instead of reading it from
// the config — a test changing [ids].epic_prefix would have built a store
// that disagreed with its config.

// fixedClock is the Clock every app test runs under; tests advance it through
// the pointer newAppWith returns.
type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t.UTC().Truncate(time.Second) }

// jst is the operator zone the due/repeat tests assume (UTC+9, no DST).
var jst = time.FixedZone("JST", 9*60*60)

// defaultNow is the clock a test gets unless it asks for another: a weekday
// noon, so a bare-date due neither starts out overdue nor lands on today.
var defaultNow = time.Date(2026, 6, 25, 12, 0, 0, 0, time.UTC)

// appOpt tunes newAppWith.
type appOpt func(*appSpec)

type appSpec struct {
	now  time.Time
	cfg  []func(*config.Config)
	loc  *time.Location
	seed bool
}

// at sets the clock's starting instant.
func at(now time.Time) appOpt { return func(s *appSpec) { s.now = now } }

// zone sets the board calendar ([due].timezone).
func zone(loc *time.Location) appOpt { return withCfg(func(c *config.Config) { c.DueTimezone = loc }) }

// machineZone sets App.Loc — the zone of the machine, which a board that
// declares none falls back to.
func machineZone(loc *time.Location) appOpt { return func(s *appSpec) { s.loc = loc } }

// withCfg edits the shipped config before the App and its store are built.
func withCfg(edit func(*config.Config)) appOpt {
	return func(s *appSpec) { s.cfg = append(s.cfg, edit) }
}

// renamedEpicLanes gives the board the six epic lane roles under names of its
// own, none of them a recommended one: a reader that passes on the shipped
// config and fails here compares a lane with a name instead of asking its role.
func renamedEpicLanes() appOpt {
	return withCfg(func(c *config.Config) {
		c.EpicLanes = config.EpicLanes{
			Order:   []string{"now", "queue", "pool", "keep", "won", "lost"},
			Default: "pool", Active: "now", Standing: "keep", Done: "won",
			Closed: map[string]bool{"won": true, "lost": true},
		}
	})
}

// metaKeys defines string meta keys ([meta.<key>]) on the board, and
// metaTypes keys of the types it names.
func metaKeys(keys ...string) appOpt {
	types := map[string]string{}
	for _, k := range keys {
		types[k] = config.MetaString
	}
	return metaTypes(types)
}

func metaTypes(types map[string]string) appOpt {
	return withCfg(func(c *config.Config) {
		if c.MetaKeys == nil {
			c.MetaKeys = map[string]config.MetaKey{}
		}
		for k, typ := range types {
			c.MetaKeys[k] = config.MetaKey{Type: typ}
		}
	})
}

// activeLimit sets [epic].max_active_per_repo.
func activeLimit(n int) appOpt {
	return withCfg(func(c *config.Config) { c.EpicMaxActivePerRepo = n })
}

// withBin gives the board a `bin`, the parked lane [epic].dropped_task_lanes
// names when it is unset. The shipped board has no such lane.
func withBin() appOpt {
	return withCfg(func(c *config.Config) {
		c.Lanes = append(c.Lanes, "bin")
		c.Terminal["bin"] = true
		c.EpicDroppedTaskLanes = map[string]bool{"bin": true}
	})
}

// epicBoards is the two boards an epic lane rule is shown on: the recommended
// lanes, and every name changed.
func epicBoards() map[string][]appOpt {
	return map[string][]appOpt{"recommended": nil, "renamed": {renamedEpicLanes()}}
}

// seeded makes the store mint sequential ids (t-0001, …) so a test can name
// them in advance.
func seeded() appOpt { return func(s *appSpec) { s.seed = true } }

// newStore is the memstore every app test writes to, built from the config's
// own id settings so the two can never disagree.
func newStore(cfg *config.Config) *memstore.Store {
	return memstore.New(cfg.IDPrefix, cfg.EpicIDPrefix, cfg.IDWidth)
}

// newAppWith builds a memstore App from the shipped config plus opts and
// returns the clock it runs under.
func newAppWith(opts ...appOpt) (*App, *fixedClock) {
	spec := appSpec{now: defaultNow}
	for _, o := range opts {
		o(&spec)
	}
	cfg := config.Default()
	for _, edit := range spec.cfg {
		edit(cfg)
	}
	st := newStore(cfg)
	if spec.seed {
		st.SeedSequentialIDs()
	}
	clk := &fixedClock{t: spec.now}
	a := NewWithStore(st, cfg, clk)
	if spec.loc != nil {
		a.Loc = spec.loc
	}
	return a, clk
}

// newApp is the plain fixture: shipped config, default clock.
func newApp() *App { a, _ := newAppWith(); return a }

// newExclusiveApp is newApp on a board that lets ONE active epic use a repo:
// the shortest way to a held slot, for the tests about what a held slot does.
func newExclusiveApp() *App { a, _ := newAppWith(activeLimit(1)); return a }

// newDueApp runs at now on a JST machine with no board zone declared — the
// due tests' fixture.
func newDueApp(now time.Time) *App { a, _ := newAppWith(at(now), machineZone(jst)); return a }

// newRepeatApp runs at now on a board whose calendar is JST — the repeat
// tests' fixture (a shared board must declare its zone).
func newRepeatApp(now time.Time) *App { a, _ := newAppWith(at(now), zone(jst)); return a }

// newSeededApp mints sequential ids — the apply tests name ids in advance.
func newSeededApp() *App { a, _ := newAppWith(seeded()); return a }

// revisitApp starts on 2026-01-01 so the staleness clocks have room to run.
func revisitApp() (*App, *fixedClock) {
	return newAppWith(at(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)))
}

// ptr is the pointer literal every optional field takes (SetOpts.Value,
// EpicSetOpts.Standing, a *time.Time, …).
func ptr[T any](v T) *T { return &v }

// idsOf projects any task-bearing read result to its ids, in order. A tree
// group with no epic (the unfiled group) reads as "(none)".
func idsOf[T any](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		switch v := any(x).(type) {
		case core.Task:
			out[i] = v.ID
		case ListItem:
			out[i] = v.Task.ID
		case DelegatedItem:
			out[i] = v.Task.ID
		case ShowItem:
			out[i] = v.Task.ID
		case EpicItem:
			out[i] = v.Epic.ID
		case TreeGroup:
			if v.Epic == nil {
				out[i] = "(none)"
			} else {
				out[i] = v.Epic.ID
			}
		default:
			panic("idsOf: unsupported element type")
		}
	}
	return out
}

// mustLint runs lint and fails the test on an error — the findings every
// lint assertion starts from.
func mustLint(t *testing.T, a *App) []core.Problem {
	t.Helper()
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

// problemsWhere keeps the findings keep accepts — the one walk the lint
// tests' filters are built on, so a case asserts on ITS finding and not on
// the rest of a board's lint output.
func problemsWhere(ps []core.Problem, keep func(core.Problem) bool) []core.Problem {
	var out []core.Problem
	for _, p := range ps {
		if keep(p) {
			out = append(out, p)
		}
	}
	return out
}

// problemsWithCode keeps the findings carrying any of codes.
func problemsWithCode(ps []core.Problem, codes ...string) []core.Problem {
	return problemsWhere(ps, func(p core.Problem) bool {
		for _, c := range codes {
			if p.Code == c {
				return true
			}
		}
		return false
	})
}

// hasProblem reports whether a finding with code and subject id is present,
// at severity sev ("" for either).
func hasProblem(ps []core.Problem, code, id string, sev string) bool {
	return len(problemsWhere(ps, func(p core.Problem) bool {
		return p.Code == code && p.ID == id && (sev == "" || p.Severity == sev)
	})) > 0
}

// byID indexes findings by their subject id; a later finding on the same id
// wins, which the callers (one finding per file kind) never hit.
func byID(ps []core.Problem) map[string]core.Problem {
	out := map[string]core.Problem{}
	for _, p := range ps {
		out[p.ID] = p
	}
	return out
}

// storeAsIs writes a task's shard with a field as a hand edit or a git merge
// would leave it, past every check a command makes.
func storeAsIs(t *testing.T, a *App, id string, change func(*core.Task)) {
	t.Helper()
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	tk, i := idx.Find(id)
	if i < 0 {
		t.Fatalf("no task %s", id)
	}
	change(tk)
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
}

// edit is Set for a test that wants the saved task alone, not the respace or
// the series report a set can also return.
func edit(a *App, id string, o SetOpts) (*core.Task, error) {
	t, _, _, err := a.Set(id, o)
	return t, err
}
