package app

import (
	"cmp"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A number outside its range used to be taken: `--value 9` was stored as 5, and
// a priority past what an int holds sent the task meant for a lane's tail to its
// head. Every write that is given one refuses it and leaves the board as it was.
func TestWritesRefuseANumberOutsideItsRange(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	one, err := a.Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	two, err := a.Add("two", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(dir, DirName)
	before := boardBytes(t, board)
	for _, c := range []struct {
		field string
		n     int
		says  string
	}{
		{"priority", math.MaxInt, "is outside -1000000000..1000000000"},
		{"priority", core.PriorityMax + 1, "is outside -1000000000..1000000000"},
		{"priority", core.PriorityMin - 1, "is outside -1000000000..1000000000"},
		{"priority", math.MinInt, "is outside -1000000000..1000000000"},
		{"value", 0, "value 0 is outside 1..5"},
		{"value", 6, "value 6 is outside 1..5"},
		{"effort", 0, "effort 0 is outside 1..5"},
		{"effort", -2, "effort -2 is outside 1..5"},
	} {
		add, set := AddOpts{}, SetOpts{}
		switch c.field {
		case "priority":
			add.Priority, set.Priority = &c.n, &c.n
		case "value":
			add.Value, set.Value = &c.n, &c.n
		case "effort":
			add.Effort, set.Effort = &c.n, &c.n
		}
		writes := map[string]func() error{
			"add": func() error { _, err := a.Add("x", add); return err },
			"add --stdin": func() error {
				_, err := a.AddMany([]AddSpec{{Title: "good"}, {Title: "bad", AddOpts: add}}, "--stdin")
				return err
			},
			"add --batch": func() error {
				_, _, err := a.AddBatch([]BatchSpec{{AddSpec: AddSpec{Title: "good", Line: 1}}, {AddSpec: AddSpec{Title: "bad", AddOpts: add, Line: 3}}})
				return err
			},
			"set":                     func() error { _, err := edit(a, one.ID, set); return err },
			"set, the selection":      func() error { _, err := a.Do(SetWrite(set), []string{one.ID}); return err },
			"set, an empty selection": func() error { return a.VetSet(set) },
		}
		if c.field != "priority" {
			writes["set, several"] = func() error { _, _, err := a.SetMany([]string{one.ID, two.ID}, set); return err }
		}
		for name, write := range writes {
			err := write()
			fe := core.AsError(err)
			if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, c.says) {
				t.Errorf("%s with %s %d: err = %v, want exit 2 saying %q", name, c.field, c.n, err, c.says)
				continue
			}
			if name == "add --batch" && !strings.Contains(fe.Msg, "--batch line 3") {
				t.Errorf("a refused batch line is not named: %q", fe.Msg)
			}
		}
	}
	if after := boardBytes(t, board); !reflect.DeepEqual(after, before) {
		t.Error("a refused write changed the board")
	}
}

func TestWritesTakeTheEndsOfTheRange(t *testing.T) {
	a := newApp()
	for _, p := range []int{core.PriorityMin, core.PriorityMax} {
		tk, err := a.Add("x", AddOpts{Priority: ptr(p), Value: ptr(core.EstimateMin), Effort: ptr(core.EstimateMax)})
		if err != nil || tk.Priority != p {
			t.Errorf("add -p %d = %+v, %v", p, tk, err)
		}
	}
}

// laneOrder is the titles of a lane in the order it is read in.
func laneOrder(t *testing.T, a *App, lane string) []string {
	t.Helper()
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	tasks := slices.DeleteFunc(slices.Clone(idx.Tasks), func(tk core.Task) bool { return tk.Lane != lane })
	slices.SortFunc(tasks, func(x, y core.Task) int { return cmp.Compare(x.Priority, y.Priority) })
	titles := make([]string, 0, len(tasks))
	for _, tk := range tasks {
		titles = append(titles, tk.Title)
	}
	return titles
}

// A board may hold a priority outside the range already. Every write that
// places a task at a lane's tail still puts it there: the lane is respaced once,
// a note says so, and no other task's `updated` moves.
func TestTailPlacementsAfterAnOutOfRangePriority(t *testing.T) {
	for name, c := range map[string]struct {
		place func(t *testing.T, a *App)
		want  []string
	}{
		"add": {func(t *testing.T, a *App) {
			if _, err := a.Add("new", AddOpts{Lane: "ready"}); err != nil {
				t.Fatal(err)
			}
		}, []string{"first", "big", "new"}},
		"add, several": {func(t *testing.T, a *App) {
			if _, err := a.AddMany([]AddSpec{{Title: "new", AddOpts: AddOpts{Lane: "ready"}}, {Title: "newer", AddOpts: AddOpts{Lane: "ready"}}}, "--stdin"); err != nil {
				t.Fatal(err)
			}
		}, []string{"first", "big", "new", "newer"}},
		"a move onto a tie": {func(t *testing.T, a *App) {
			tk, err := a.Add("new", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			storeAsIs(t, a, tk.ID, func(tk *core.Task) { tk.Priority = math.MaxInt })
			a.TakeNotes()
			if _, _, err := a.MoveMany([]string{tk.ID}, "ready", nil); err != nil {
				t.Fatal(err)
			}
		}, []string{"first", "big", "new"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp()
			first, _ := a.Add("first", AddOpts{Lane: "ready"})
			big, _ := a.Add("big", AddOpts{Lane: "ready"})
			storeAsIs(t, a, big.ID, func(tk *core.Task) { tk.Priority = math.MaxInt })
			c.place(t, a)
			if got := laneOrder(t, a, "ready"); !slices.Equal(got, c.want) {
				t.Errorf("lane order = %v, want %v", got, c.want)
			}
			respaced := 0
			for _, n := range a.TakeNotes() {
				if strings.Contains(n, `lane "ready" had no priority left after its last task`) {
					respaced++
				}
			}
			if respaced != 1 {
				t.Errorf("the respace was noted %d times, want once", respaced)
			}
			for _, was := range []*core.Task{first, big} {
				now, _, err := a.Get(was.ID)
				if err != nil {
					t.Fatal(err)
				}
				if now.Priority < core.PriorityMin || now.Priority > core.PriorityMax || !now.Updated.Equal(was.Updated) {
					t.Errorf("%s: priority %d, updated %v (was %v)", was.Title, now.Priority, now.Updated, was.Updated)
				}
			}
		})
	}
}

// The occurrence a close generates is placed the same way, in the lane new tasks
// enter.
func TestGeneratedOccurrenceGoesToTheTailPastAnOutOfRangePriority(t *testing.T) {
	a := newRepeatApp(time.Date(2026, 7, 14, 9, 0, 0, 0, jst))
	tk, err := a.Add("series", AddOpts{Due: "2026-07-14", Repeat: "daily"})
	if err != nil {
		t.Fatal(err)
	}
	big, _ := a.Add("big", AddOpts{})
	storeAsIs(t, a, big.ID, func(tk *core.Task) { tk.Priority = math.MaxInt })
	if _, _, err := a.DoneMany([]string{tk.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := laneOrder(t, a, a.Cfg.DefaultLane), []string{"big", "series"}; !slices.Equal(got, want) {
		t.Errorf("lane order = %v, want %v", got, want)
	}
}

func TestRelativePlacementBesideAnOutOfRangePriority(t *testing.T) {
	for _, c := range []struct {
		held   int
		before bool
		want   []string
	}{
		{math.MaxInt, false, []string{"big", "new"}},
		{math.MaxInt, true, []string{"new", "big"}},
		{math.MinInt, false, []string{"big", "new"}},
		{math.MinInt, true, []string{"new", "big"}},
	} {
		a := newApp()
		big, _ := a.Add("big", AddOpts{Lane: "ready"})
		fresh, _ := a.Add("new", AddOpts{Lane: "ready"})
		storeAsIs(t, a, big.ID, func(tk *core.Task) { tk.Priority = c.held })
		o := SetOpts{After: big.ID}
		if c.before {
			o = SetOpts{Before: big.ID}
		}
		if _, err := edit(a, fresh.ID, o); err != nil {
			t.Fatal(err)
		}
		if got := laneOrder(t, a, "ready"); !slices.Equal(got, c.want) {
			t.Errorf("beside %d, before=%v: lane order = %v, want %v", c.held, c.before, got, c.want)
		}
	}
}

// internal/config imports nothing of furrow's, so it spells the bound itself.
func TestConfigPriorityBoundIsTheWritersBound(t *testing.T) {
	if config.MaxPriority != core.PriorityMax {
		t.Errorf("config.MaxPriority = %d, core.PriorityMax = %d", config.MaxPriority, core.PriorityMax)
	}
}
