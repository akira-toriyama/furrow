package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// metaBoard defines one key of every type.
func metaBoard() appOpt {
	return metaTypes(map[string]string{
		"weather": "string", "estimate": "number", "urgent": "boolean",
		"paths": "array", "review": "object",
	})
}

// metaOf renders a meta as key=JSON lines, sorted, for a comparison that
// shows what differs.
func metaOf(m core.MetaValues) string {
	var lines []string
	for k, v := range m {
		lines = append(lines, k+"="+string(v))
	}
	slices.Sort(lines)
	return strings.Join(lines, " ")
}

// A key the board does not define is refused on every write that sets one,
// task and epic alike, and nothing is written: on a board that defines others
// the refusal names them as candidates, and on a board that defines none it
// says how to define this one.
func TestAnUndefinedMetaKeyIsRefusedAndWritesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		opts       []appOpt
		msg        string
		candidates []string
	}{
		"some defined": {[]appOpt{metaKeys("paths", "weather")},
			"unknown meta key \"wether\" (this board defines: paths, weather) — `furrow config set meta.<key>.type <type>` defines a new one",
			[]string{"paths", "weather"}},
		"none defined": {nil,
			"unknown meta key \"wether\": this board defines none yet — define it first: `furrow config set meta.wether.type string`",
			nil},
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(c.opts...)
			task := mustAdd(t, a, "a task", AddOpts{})
			epic := mustEpic(t, a, "an epic", EpicAddOpts{})
			bad := map[string]string{"wether": "rain"}
			writes := map[string]func() error{
				"add":      func() error { _, err := a.Add("another", AddOpts{Meta: bad}); return err },
				"set":      func() error { _, _, _, err := a.Set(task.ID, SetOpts{SetMeta: bad}); return err },
				"epic add": func() error { _, err := a.EpicAdd("another", EpicAddOpts{Meta: bad}); return err },
				"epic set": func() error { _, _, _, err := a.EpicSet(epic, EpicSetOpts{SetMeta: bad}); return err },
				"add --batch": func() error {
					_, _, err := a.AddBatch([]BatchSpec{
						{AddSpec: AddSpec{Title: "first, fine"}},
						{AddSpec: AddSpec{Title: "second", AddOpts: AddOpts{MetaValues: core.MetaValues{"wether": json.RawMessage(`"rain"`)}}}},
					})
					return err
				},
			}
			for wname, write := range writes {
				err := write()
				var ce *core.Error
				if !errors.As(err, &ce) || ce.Code != core.CodeValidation || !strings.Contains(ce.Msg, c.msg) || !slices.Equal(ce.Candidates, c.candidates) {
					t.Errorf("%s: got %v (candidates %v), want exit 2 %q", wname, err, candidatesOf(ce), c.msg)
				}
			}
			tasks := mustList(t, a, QueryOpts{})
			epics, err := a.Store.LoadEpics()
			if err != nil {
				t.Fatal(err)
			}
			if len(tasks) != 1 || len(epics) != 1 || len(tasks[0].Meta) != 0 || len(epics[0].Meta) != 0 || !tasks[0].Updated.Equal(task.Updated) {
				t.Errorf("a refused write wrote: %d task(s) %+v, %d epic(s) %+v", len(tasks), tasks, len(epics), epics)
			}
		})
	}
}

func candidatesOf(ce *core.Error) []string {
	if ce == nil {
		return nil
	}
	return ce.Candidates
}

// Each of the five types is written and read back on a task and an epic: a
// string as the text after "=" (commas, spaces, an empty text), any other as
// JSON, a number with its spelling, an object with its keys in order.
func TestMetaValuesOfEveryTypeAreWrittenAsTyped(t *testing.T) {
	a, _ := newAppWith(metaBoard())
	flags := map[string]string{
		"weather":  " rain, then sun ",
		"estimate": "1.10",
		"urgent":   "true",
		"paths":    `[ "internal/app", "docs" ]`,
		"review":   `{"z": 1, "a": 1234567890123456789}`,
	}
	want := `estimate=1.10 paths=["internal/app","docs"] review={"a":1234567890123456789,"z":1} urgent=true weather=" rain, then sun "`
	task := mustAdd(t, a, "typed", AddOpts{Meta: flags})
	if got := metaOf(stored(t, a, task.ID).Meta); got != want {
		t.Errorf("task meta:\n got %s\nwant %s", got, want)
	}
	epic := mustEpic(t, a, "typed", EpicAddOpts{Meta: flags})
	if got := metaOf(mustLoadEpic(t, a, epic).Meta); got != want {
		t.Errorf("epic meta:\n got %s\nwant %s", got, want)
	}

	// An empty string is a value (upstream_watch.py writes `--meta untracked=`),
	// and a 19-digit number keeps every digit.
	if _, _, _, err := a.Set(task.ID, SetOpts{SetMeta: map[string]string{"weather": "", "estimate": "1234567890123456789"}}); err != nil {
		t.Fatal(err)
	}
	got := stored(t, a, task.ID).Meta
	if string(got["weather"]) != `""` || string(got["estimate"]) != "1234567890123456789" {
		t.Errorf("after set: %s", metaOf(got))
	}
}

// A value of another type is refused, with a write that is of the key's
// type; the example keeps what was typed when that was one value.
func TestAMetaValueOfAnotherTypeIsRefused(t *testing.T) {
	a, _ := newAppWith(metaBoard())
	task := mustAdd(t, a, "typed", AddOpts{})
	for flag, msg := range map[string]string{
		"paths=docs":         `meta key "paths" is an array: write it as JSON — --meta 'paths=["docs"]'`,
		"paths=":             `meta key "paths" is an array: write it as JSON — --meta 'paths=["docs"]'`,
		"paths=it's":         `meta key "paths" is an array: write it as JSON — --meta 'paths=["it'\''s"]'`,
		`paths={"a":1}`:      `meta key "paths" is an array: write it as JSON`,
		"estimate=about 3":   `meta key "estimate" is a number: write it as JSON — --meta estimate=1.5`,
		`estimate="3"`:       `meta key "estimate" is a number`,
		"urgent=yes":         `meta key "urgent" is a boolean: write it as JSON — --meta urgent=true`,
		"review=[1]":         `meta key "review" is an object: write it as JSON — --meta 'review={"a":1}'`,
		"review={} {}":       `meta key "review" is an object`,
		"estimate=null":      `meta key "estimate" is a number`,
		"urgent=true, false": `meta key "urgent" is a boolean`,
	} {
		k, v, _ := strings.Cut(flag, "=")
		for name, write := range map[string]func() error{
			"set":      func() error { _, _, _, err := a.Set(task.ID, SetOpts{SetMeta: map[string]string{k: v}}); return err },
			"epic add": func() error { _, err := a.EpicAdd("e", EpicAddOpts{Meta: map[string]string{k: v}}); return err },
		} {
			var ce *core.Error
			if err := write(); !errors.As(err, &ce) || ce.Code != core.CodeValidation || !strings.Contains(ce.Msg, msg) {
				t.Errorf("%s --meta %s: got %v, want exit 2 %q", name, flag, err, msg)
			}
		}
	}
	if got := stored(t, a, task.ID).Meta; len(got) != 0 {
		t.Errorf("a refused write wrote %s", metaOf(got))
	}
}

// A batch line's "meta" is layered over the --meta flags, and the line wins
// a key both name; its values are checked as the flags are.
func TestABatchLinesMetaLayersOverTheFlags(t *testing.T) {
	a, _ := newAppWith(metaBoard())
	flags := map[string]string{"weather": "rain", "urgent": "true"}
	tasks, _, err := a.AddBatch([]BatchSpec{
		{AddSpec: AddSpec{Title: "line wins", AddOpts: AddOpts{Meta: flags, MetaValues: core.MetaValues{"weather": json.RawMessage(`"sun"`), "paths": json.RawMessage(`[ "docs" ]`)}}}},
		{AddSpec: AddSpec{Title: "flags only", AddOpts: AddOpts{Meta: flags}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := metaOf(tasks[0].Meta); got != `paths=["docs"] urgent=true weather="sun"` {
		t.Errorf("line over flags: %s", got)
	}
	if got := metaOf(tasks[1].Meta); got != `urgent=true weather="rain"` {
		t.Errorf("flags only: %s", got)
	}
	_, _, err = a.AddBatch([]BatchSpec{{AddSpec: AddSpec{Title: "x", AddOpts: AddOpts{MetaValues: core.MetaValues{"paths": json.RawMessage(`"docs"`)}}}}})
	if ce := (*core.Error)(nil); !errors.As(err, &ce) || !strings.Contains(ce.Msg, `meta key "paths" is an array: write it as JSON — "meta": {"paths": ["docs"]}`) {
		t.Errorf("a wrongly typed line: %v", err)
	}
}

// --rm-meta removes a key and --meta sets one in the same write, the removal
// first; a write of only meta stamps updated, and the next occurrence of a
// repeating task carries the meta on.
func TestSetAndRemoveMeta(t *testing.T) {
	a, _ := newAppWith(metaBoard())
	task := mustAdd(t, a, "t", AddOpts{Meta: map[string]string{"weather": "rain", "urgent": "false"}})
	after, _, _, err := a.Set(task.ID, SetOpts{SetMeta: map[string]string{"weather": "sun", "estimate": "2"}, RmMeta: []string{"urgent", "weather"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := metaOf(after.Meta); got != `estimate=2 weather="sun"` {
		t.Errorf("after set: %s", got)
	}
	after, _, _, err = a.Set(task.ID, SetOpts{RmMeta: []string{"weather", "estimate"}})
	if err != nil || len(after.Meta) != 0 {
		t.Fatalf("removing every key: %v %s", err, metaOf(after.Meta))
	}
}

func TestTheNextOccurrenceCarriesTheMeta(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC)), zone(jst), metaBoard())
	pred := mustAddRepeating(t, a, "水やり", "2026-03-01", "monthly", AddOpts{Meta: map[string]string{"paths": `["docs"]`, "estimate": "1.10"}})
	closed, rep, err := a.moveOne(pred.ID, a.Cfg.DoneLane)
	if err != nil || rep == nil || rep.Created == nil {
		t.Fatalf("no occurrence: %v %+v", err, rep)
	}
	succ := other(t, a, closed.ID)
	if got := metaOf(succ.Meta); got != `estimate=1.10 paths=["docs"]` {
		t.Errorf("the next occurrence's meta: %s", got)
	}
	succ.Meta["paths"] = json.RawMessage(`["changed"]`)
	if got := metaOf(stored(t, a, closed.ID).Meta); got != `estimate=1.10 paths=["docs"]` {
		t.Errorf("the occurrence shares its meta with the closed one: %s", got)
	}
}

// After a key's definition is deleted, its values still read; --meta of it
// is refused, --rm-meta of it and any other write to a record holding it go
// through, and lint warns ONCE per key, naming every record.
func TestAKeyWhoseDefinitionWentAway(t *testing.T) {
	a, _ := newAppWith(metaBoard())
	t1 := mustAdd(t, a, "one", AddOpts{Meta: map[string]string{"paths": `["docs"]`, "urgent": "true"}})
	t2 := mustAdd(t, a, "two", AddOpts{Meta: map[string]string{"paths": `["cmd"]`}})
	epic := mustEpic(t, a, "epic", EpicAddOpts{Meta: map[string]string{"paths": `[]`}})
	delete(a.Cfg.MetaKeys, "paths")
	delete(a.Cfg.MetaKeys, "urgent")

	if got := metaOf(stored(t, a, t1.ID).Meta); got != `paths=["docs"] urgent=true` {
		t.Errorf("the values must still read: %s", got)
	}
	if _, _, _, err := a.Set(t1.ID, SetOpts{SetMeta: map[string]string{"paths": `["x"]`}}); err == nil {
		t.Error("--meta of a key no longer defined must be refused")
	}
	title := "one, renamed"
	if _, _, _, err := a.Set(t1.ID, SetOpts{Title: &title, SetMeta: map[string]string{"weather": "rain"}}); err != nil {
		t.Errorf("another write to a record holding the key: %v", err)
	}
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{AddLabels: []string{"x"}}); err != nil {
		t.Errorf("another write to an epic holding the key: %v", err)
	}

	lint := problemsWhere(mustLint(t, a), func(p core.Problem) bool { return p.Code == "unknown-meta-key" })
	if len(lint) != 2 || lint[0].ID != "board" || lint[0].Severity != core.SevWarn ||
		!strings.Contains(lint[0].Msg, `meta key "paths" is on `) || !strings.Contains(lint[1].Msg, `meta key "urgent" is on `+t1.ID) {
		t.Fatalf("want one warn per key (paths, urgent), got %+v", lint)
	}
	for _, id := range []string{t1.ID, t2.ID, epic} {
		if !strings.Contains(lint[0].Msg, id) {
			t.Errorf("the paths finding must name %s: %s", id, lint[0].Msg)
		}
	}

	if _, _, _, err := a.Set(t1.ID, SetOpts{RmMeta: []string{"paths", "urgent"}}); err != nil {
		t.Errorf("--rm-meta of a key no longer defined: %v", err)
	}
	if _, _, _, err := a.Set(t2.ID, SetOpts{RmMeta: []string{"paths"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{RmMeta: []string{"paths"}}); err != nil {
		t.Errorf("epic --rm-meta of a key no longer defined: %v", err)
	}
	if lint := problemsWhere(mustLint(t, a), func(p core.Problem) bool { return p.Code == "unknown-meta-key" }); len(lint) != 0 {
		t.Errorf("every value removed, the finding must go: %+v", lint)
	}
}

// A value whose key changed type is warned once per key, and reads on.
func TestLintWarnsAValueOfAnotherTypeOncePerKey(t *testing.T) {
	a, _ := newAppWith(metaBoard())
	mustAdd(t, a, "one", AddOpts{Meta: map[string]string{"estimate": "3"}})
	mustAdd(t, a, "two", AddOpts{Meta: map[string]string{"estimate": "4"}})
	mustAdd(t, a, "fine", AddOpts{Meta: map[string]string{"weather": "rain"}})
	a.Cfg.MetaKeys["estimate"] = config.MetaKey{Type: config.MetaString}
	lint := problemsWhere(mustLint(t, a), func(p core.Problem) bool { return p.Code == "meta-type" })
	if len(lint) != 1 || lint[0].ID != "board" || !strings.Contains(lint[0].Msg, `meta key "estimate" is a string in config.toml`) {
		t.Fatalf("want one meta-type warn for estimate, got %+v", lint)
	}
}

// Archiving a task and bringing it back keeps its meta as written.
func TestArchiveAndUnarchiveKeepTheMeta(t *testing.T) {
	a := newFSApp(t)
	a.Cfg.MetaKeys = map[string]config.MetaKey{"estimate": {Type: "number"}, "review": {Type: "object"}}
	task := mustAdd(t, a, "kept", AddOpts{Lane: "done", Meta: map[string]string{"estimate": "1.10", "review": `{"b":1,"a":2}`}})
	if _, err := a.ArchiveIDs([]string{task.ID}, false); err != nil {
		t.Fatal(err)
	}
	item, err := a.ShowArchived(task.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := metaOf(item.Task.Meta); got != `estimate=1.10 review={"a":2,"b":1}` {
		t.Errorf("archived: %s", got)
	}
	if _, err := a.Unarchive([]string{task.ID}); err != nil {
		t.Fatal(err)
	}
	if got := metaOf(stored(t, a, task.ID).Meta); got != `estimate=1.10 review={"a":2,"b":1}` {
		t.Errorf("unarchived: %s", got)
	}
}
