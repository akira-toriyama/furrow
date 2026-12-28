package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// A task's `claim` goes whatever it holds, in any case encoding/json folds onto
// the key (a v13 furrow read those too), and only one that names something is
// counted. V13Keys names what ConvertV14 consumes and nothing else: a key the
// conversion leaves parked is not one, or the shard would be reported forever
// by a lint error whose fix changes nothing. The keys a v12 furrow wrote are
// such keys: their conversion went when the upgrade floor rose to v13.
func TestTaskConvertV14DropsClaim(t *testing.T) {
	const named = `{"by":"thread-7","until":"2026-12-16T09:00:00Z"},`
	shard := func(claim string) string {
		return `{"id":"t-0001","title":"x","lane":"ready","priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],` + v13Stamps + claim + v12Keys + `}`
	}
	bytesOf := func(t *testing.T, tk *Task) string {
		t.Helper()
		b, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	never, err := UnmarshalTask([]byte(shard("")))
	if err != nil {
		t.Fatal(err)
	}
	want := bytesOf(t, never)
	for _, c := range []struct {
		name, key string
		keys      []string
		claimed   bool
	}{
		{"a holder", `"claim":` + named, []string{"claim"}, true},
		{"null", `"claim":null,`, []string{"claim"}, false},
		{"another case", `"Claim":` + named, []string{"Claim"}, true},
		{"two spellings", `"claim":null,"CLAIM":` + named, []string{"CLAIM", "claim"}, true},
		{"absent", ``, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tk, err := UnmarshalTask([]byte(shard(c.key)))
			if err != nil {
				t.Fatal(err)
			}
			if got := tk.V13Keys(); !slices.Equal(got, c.keys) {
				t.Errorf("Task.V13Keys = %v, want %v", got, c.keys)
			}
			if step := tk.ConvertV14(); step.Claimed != c.claimed {
				t.Errorf("Task.ConvertV14 = %+v, want claimed %v", step, c.claimed)
			}
			if got := bytesOf(t, tk); got != want {
				t.Errorf("the converted shard is not the one that never had the key:\n got %s\nwant %s", got, want)
			}
			if step := tk.ConvertV14(); step != (TaskV14Step{}) || tk.V13Keys() != nil {
				t.Errorf("a second conversion = %+v, V13Keys %v; want a no-op", step, tk.V13Keys())
			}
		})
	}
}

const (
	v13Stamps = `"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,`
	v12Keys   = `"status":"ready","reviewed":null,"body":"bodies/t-0001.md","parent":"t-0002"`
)

// An epic's `pinned` goes whatever it holds, in any case encoding/json folds
// onto the key (a v13 furrow read those too), and only a true one was a pin. A
// shard without the key was not pinned. The keys v14 does not know stay
// parked, and a second run finds nothing.
func TestEpicConvertV14DropsPinned(t *testing.T) {
	for _, c := range []struct {
		name, key string
		keys      []string
		pinned    bool
	}{
		{"true", `"pinned":true,`, []string{"pinned"}, true},
		{"false", `"pinned":false,`, []string{"pinned"}, false},
		{"null", `"pinned":null,`, []string{"pinned"}, false},
		{"another case", `"Pinned":true,`, []string{"Pinned"}, true},
		{"absent", ``, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"","labels":[],"meta":{},` + v13Stamps + `"deps":[],"lane":"someday",` + c.key + v12Keys + `}`))
			if err != nil {
				t.Fatal(err)
			}
			if got := e.V13Keys(); !slices.Equal(got, c.keys) {
				t.Errorf("Epic.V13Keys = %v, want %v", got, c.keys)
			}
			if step := e.ConvertV14(recLanes, false); step.Changed != (c.keys != nil) || step.Pinned != c.pinned || step.Lane != "" {
				t.Errorf("Epic.ConvertV14 = %+v; want changed %v, pinned %v, and the lane left alone", step, c.keys != nil, c.pinned)
			}
			if got, want := e.ExtraKeys(), []string{"body", "parent", "reviewed", "status"}; !slices.Equal(got, want) {
				t.Errorf("parked after the conversion = %v, want the unknown keys %v", got, want)
			}
			if step := e.ConvertV14(recLanes, false); !reflect.DeepEqual(step, EpicV14Step{}) || e.V13Keys() != nil {
				t.Errorf("a second conversion = %+v, V13Keys %v; want a no-op", step, e.V13Keys())
			}
		})
	}
}

// An epic's `repos` goes and the conversion hands back what it declared, sorted
// and once each. A value no furrow could read as a list is left parked, where
// lint names it: it is not dropped without a word.
func TestEpicConvertV14DropsRepos(t *testing.T) {
	for _, c := range []struct {
		name, key    string
		keys, parked []string
		want         []string
	}{
		{"a list", `"repos":["o/b","o/a","o/b"],`, []string{"repos"}, nil, []string{"o/a", "o/b"}},
		{"another case", `"Repos":["o/a"],`, []string{"Repos"}, nil, []string{"o/a"}},
		{"empty", `"repos":[],`, []string{"repos"}, nil, nil},
		{"null", `"repos":null,`, []string{"repos"}, nil, nil},
		{"no list", `"repos":"o/a",`, nil, []string{"repos"}, nil},
		{"absent", ``, nil, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"","labels":[],"meta":{},` + v13Stamps + c.key + `"deps":[],"lane":"someday"}`))
			if err != nil {
				t.Fatal(err)
			}
			if got := e.V13Keys(); !slices.Equal(got, c.keys) {
				t.Errorf("V13Keys = %v, want %v", got, c.keys)
			}
			if step := e.ConvertV14(recLanes, false); step.Changed != (c.keys != nil) || !slices.Equal(step.Repos, c.want) {
				t.Errorf("ConvertV14 = %+v; want changed %v, repos %v", step, c.keys != nil, c.want)
			}
			if got := e.ExtraKeys(); !slices.Equal(got, c.parked) {
				t.Errorf("parked after the conversion = %v, want %v", got, c.parked)
			}
		})
	}
}

// v13Epic is an epic shard as a v13 furrow wrote it, its `repos` left out
// (TestEpicConvertV14DropsRepos), with the state keys a case names: `"active":true,"standing":false,` and so on. closed is the
// shard's `closed` value.
func v13Epic(t *testing.T, closed, keys string) *Epic {
	t.Helper()
	e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"",` + keys + `"labels":[],"meta":{},"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":` + closed + `,"deps":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// The v13 state becomes a lane BY ROLE, so a board that named its lanes before
// upgrading is converted into those names: the table of v14LaneFor, on the
// recommended board and on one that changed every name. A missing key reads as
// false, in any case encoding/json folds onto it; a closed epic's flags are
// not read; and `closed` stays as it was.
func TestEpicConvertV14TurnsTheFlagsIntoALane(t *testing.T) {
	const at = `"2026-07-01T00:00:00Z"`
	for _, l := range []EpicLanes{recLanes, renamedLanes} {
		for _, c := range []struct {
			name, closed, keys string
			hasDone            bool
			want               string
			consumed           []string
		}{
			{"open, neither", "null", `"active":false,"standing":false,`, false, l.Default, []string{"active", "standing"}},
			{"open, neither, with a done task", "null", `"active":false,"standing":false,`, true, l.Default, []string{"active", "standing"}},
			{"open and active", "null", `"active":true,"standing":false,`, false, l.Active, []string{"active", "standing"}},
			{"open and standing", "null", `"active":false,"standing":true,`, false, l.Standing, []string{"active", "standing"}},
			{"open, active and standing", "null", `"active":true,"standing":true,`, false, l.Active, []string{"active", "standing"}},
			{"closed with a done task", at, `"active":false,"standing":false,`, true, l.Done, []string{"active", "standing"}},
			{"closed with none", at, `"active":false,"standing":false,`, false, l.Order[5], []string{"active", "standing"}},
			{"closed, flags left on, with a done task", at, `"active":true,"standing":true,`, true, l.Done, []string{"active", "standing"}},
			{"closed, flags left on, with none", at, `"active":true,"standing":true,`, false, l.Order[5], []string{"active", "standing"}},
			{"no key at all, open", "null", ``, false, l.Default, nil},
			{"no key at all, closed", at, ``, false, l.Order[5], nil},
			{"only standing, in another case", "null", `"Standing":true,`, false, l.Standing, []string{"Standing"}},
			{"only active, in another case", "null", `"ACTIVE":true,`, false, l.Active, []string{"ACTIVE"}},
			{"a null flag is false", "null", `"active":null,"standing":null,`, false, l.Default, []string{"active", "standing"}},
		} {
			e := v13Epic(t, c.closed, c.keys)
			if got := e.V13Keys(); !slices.Equal(got, c.consumed) {
				t.Errorf("%v: %s: V13Keys = %v, want %v", l.Order, c.name, got, c.consumed)
			}
			wasClosed := e.Closed != nil
			step := e.ConvertV14(l, c.hasDone)
			if e.Lane != c.want || step.Lane != c.want || !step.Changed || step.Pinned {
				t.Errorf("%v: %s: lane %q, step %+v; want lane %q, changed, not pinned", l.Order, c.name, e.Lane, step, c.want)
			}
			if (e.Closed != nil) != wasClosed || e.ExtraKeys() != nil {
				t.Errorf("%v: %s: closed %v, parked %v; want closed as it was and no key left", l.Order, c.name, e.Closed, e.ExtraKeys())
			}
			if e.IsOpen(l) == wasClosed {
				t.Errorf("%v: %s: lane %q reads open %v for an epic whose closed was set: %v", l.Order, c.name, e.Lane, e.IsOpen(l), wasClosed)
			}
			if again := e.ConvertV14(l, !c.hasDone); !reflect.DeepEqual(again, EpicV14Step{}) || e.Lane != c.want {
				t.Errorf("%v: %s: a second conversion = %+v, lane %q; want a no-op", l.Order, c.name, again, e.Lane)
			}
		}
	}
}

// A board may leave roles out or share them: with no standing lane a standing
// epic lands in the default lane, and where the done lane is the only closed
// one an epic closed with no done task lands there too.
func TestEpicConvertV14OnABoardWithFewerLanes(t *testing.T) {
	noStanding := EpicLanes{Order: []string{"active", "someday", "achieved", "dropped"},
		Default: "someday", Active: "active", Done: "achieved", Closed: map[string]bool{"achieved": true, "dropped": true}}
	if e := v13Epic(t, "null", `"active":false,"standing":true,`); e.ConvertV14(noStanding, false).Lane != "someday" {
		t.Errorf("standing, on a board with no standing lane: lane %q, want the default lane", e.Lane)
	}
	oneClosed := EpicLanes{Order: []string{"active", "someday", "achieved"},
		Default: "someday", Active: "active", Done: "achieved", Closed: map[string]bool{"achieved": true}}
	if e := v13Epic(t, `"2026-07-01T00:00:00Z"`, ``); e.ConvertV14(oneClosed, false).Lane != "achieved" {
		t.Errorf("closed with no done task, on a board whose one closed lane is the done lane: lane %q, want it", e.Lane)
	}
	// The first closed lane of the ORDER that is not the done lane, wherever
	// the done lane sits in it.
	doneFirst := EpicLanes{Order: []string{"achieved", "someday", "active", "void", "dropped"},
		Default: "someday", Active: "active", Done: "achieved", Closed: map[string]bool{"achieved": true, "void": true, "dropped": true}}
	if e := v13Epic(t, `"2026-07-01T00:00:00Z"`, ``); e.ConvertV14(doneFirst, false).Lane != "void" {
		t.Errorf("closed with no done task: lane %q, want void, the first closed lane of the order after the done lane is set aside", e.Lane)
	}
}

// An epic that already has a lane keeps it, whatever v13 keys ride beside it:
// the conversion drops the keys and reports no lane written.
func TestEpicConvertV14KeepsALaneAlreadyThere(t *testing.T) {
	e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"","active":true,"labels":[],"repos":[],"meta":{},` + v13Stamps + `"deps":[],"standing":true,"lane":"shortlist"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := e.V13Keys(), []string{"active", "repos", "standing"}; !slices.Equal(got, want) {
		t.Errorf("V13Keys = %v, want %v", got, want)
	}
	if step := e.ConvertV14(recLanes, true); !step.Changed || step.Lane != "" || e.Lane != "shortlist" || e.ExtraKeys() != nil {
		t.Errorf("step %+v, lane %q, parked %v; want the keys dropped and the lane kept", step, e.Lane, e.ExtraKeys())
	}
}

// An epic with no lane and no v13 key is not a conversion left undone:
// V13Keys names nothing, so `furrow upgrade` on a v14 board leaves it alone.
func TestEpicWithNoLaneAndNoV13KeyIsNotOutdated(t *testing.T) {
	e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"","labels":[],"meta":{},` + v13Stamps + `"deps":[],"lane":""}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := e.V13Keys(); got != nil {
		t.Errorf("V13Keys = %v, want none", got)
	}
}

// consumedKeys is how V13Keys reads a conversion's answer off the parked keys:
// the ones that went, sorted, and nil when none did.
func TestConsumedKeysNamesTheKeysThatWent(t *testing.T) {
	parked := func(keys ...string) extras {
		x := extras{}
		for _, k := range keys {
			x[k] = json.RawMessage(`1`)
		}
		return x
	}
	for _, c := range []struct {
		name          string
		before, after extras
		want          []string
	}{
		{"some went", parked("c", "a", "b"), parked("b"), []string{"a", "c"}},
		{"all went", parked("b", "a"), nil, []string{"a", "b"}},
		{"none went", parked("a"), parked("a"), nil},
	} {
		if got := consumedKeys(c.before, c.after); !slices.Equal(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("%s: consumedKeys = %v, want %s", c.name, got, strings.Join(c.want, ","))
		}
	}
}

// V14Shape tells the shards an upgrade has converted from the ones it has not
// reached, which V13Keys cannot: a v13 task that held no claim has no v13 key.
func TestV14ShapeTellsAConvertedShardFromAnOlderOne(t *testing.T) {
	for shard, want := range map[string]bool{
		`{"id": "t-1", "title": "x", "lane": "inbox"}`:                false,
		`{"id": "t-1", "title": "x", "lane": "inbox", "claim": null}`: false,
		`{"id": "t-1", "title": "x", "lane": "inbox", "meta": {}}`:    true,
	} {
		task, err := UnmarshalTask([]byte(shard))
		if err != nil {
			t.Fatal(err)
		}
		if got := task.V14Shape(); got != want {
			t.Errorf("task %s: V14Shape = %v, want %v", shard, got, want)
		}
	}
	for shard, want := range map[string]bool{
		`{"id": "e-1", "title": "x", "active": true, "meta": {}}`:       false,
		`{"id": "e-1", "title": "x", "meta": {}}`:                       false,
		`{"id": "e-1", "title": "x", "lane": "active", "meta": {}}`:     true,
		`{"id": "e-1", "title": "x", "lane": "active", "active": true}`: true,
	} {
		epic, err := UnmarshalEpic([]byte(shard))
		if err != nil {
			t.Fatal(err)
		}
		if got := epic.V14Shape(); got != want {
			t.Errorf("epic %s: V14Shape = %v, want %v", shard, got, want)
		}
	}
}
