package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// The keys that name a lane, and the limit of active epics, are written out in
// what `furrow init` makes, not left to a comment: a key left to its default
// keeps the default's name when the board renames the lane.
func TestTemplateWritesEveryKeyThatNamesALane(t *testing.T) {
	var doc map[string]any
	if err := toml.Unmarshal([]byte(Template), &doc); err != nil {
		t.Fatal(err)
	}
	list := func(lanes ...any) []any { return lanes }
	for key, want := range map[string]any{
		"lanes.order":              list("inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox", "bin"),
		"lanes.default":            "inbox",
		"lanes.done":               "done",
		"lanes.terminal":           list("done", "icebox", "waiting", "bin"),
		"next.lanes":               list("ready", "in-progress"),
		"start.ignore_lanes":       list("in-progress", "icebox", "bin"),
		"due.ignore_lanes":         list("icebox", "bin"),
		"revisit.watch_lanes":      list("waiting"),
		"epic.max_active_per_repo": int64(2),
		"epic.ignore_task_lanes":   list("icebox"),
		"epic.dropped_task_lanes":  list("bin"),
		"epic.lanes.order":         list("active", "shortlist", "someday", "standing", "achieved", "dropped"),
		"epic.lanes.default":       "someday",
		"epic.lanes.active":        "active",
		"epic.lanes.standing":      "standing",
		"epic.lanes.done":          "achieved",
		"epic.lanes.closed":        list("achieved", "dropped"),
	} {
		var got any = doc
		for _, name := range strings.Split(key, ".") {
			table, _ := got.(map[string]any)
			got = table[name]
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}

// A board that sets no key reads as a new one does, [revisit].watch_lanes apart:
// unset, that one watches nothing.
func TestTemplateAndDefaultsAgree(t *testing.T) {
	got, warn, err := LoadBytes([]byte(Template), "config.toml")
	if err != nil || len(warn) != 0 {
		t.Fatalf("the template: %v, warnings %v", err, warn)
	}
	if !got.IsRevisitWatched("waiting") {
		t.Errorf("the template watches %v, want waiting", got.RevisitWatchLanes)
	}
	got.RevisitWatchLanes = nil
	if want := Default(); !reflect.DeepEqual(got, want) {
		t.Errorf("the template reads as\n%+v\nand the defaults are\n%+v", got, want)
	}
}

// Every lane of the template can be renamed: written anew in every key that has
// it, the file reads without a warning. With one key forgotten, a warning names
// that key, whichever it is. A forgotten `order` is named by the other keys'
// warnings.
func TestTemplateRenamedLaneNamesTheForgottenKey(t *testing.T) {
	lines := strings.Split(Template, "\n")
	type place struct {
		line int
		key  string
	}
	places := map[bool]map[string][]place{false: {}, true: {}} // epic lane? -> lane -> its keys
	table := ""
	for i, l := range lines {
		if name, _, ok := headerName(l); ok {
			table = name
			continue
		}
		key, value, ok := strings.Cut(l, " = ")
		if !ok || strings.HasPrefix(l, "#") {
			continue
		}
		epic := table == epicLanesTable
		all := defaultLanes
		if epic {
			all = defaultEpicLanes().Order
		}
		for _, lane := range all {
			if strings.Contains(value, `"`+lane+`"`) {
				places[epic][lane] = append(places[epic][lane], place{i, table + "." + key})
			}
		}
	}
	renamed := func(lane string, at []place, but int) string {
		doc := slices.Clone(lines)
		for i, p := range at {
			if i != but {
				doc[p.line] = strings.ReplaceAll(doc[p.line], `"`+lane+`"`, `"renamed"`)
			}
		}
		return strings.Join(doc, "\n")
	}
	for epic, lanes := range places {
		if want := map[bool]int{false: len(defaultLanes), true: len(defaultEpicLanes().Order)}[epic]; len(lanes) != want {
			t.Fatalf("epic lanes %v: found %d lanes in the template, want %d", epic, len(lanes), want)
		}
		for lane, at := range lanes {
			t.Run(fmt.Sprintf("%s epic=%v", lane, epic), func(t *testing.T) {
				if _, warn, err := LoadBytes([]byte(renamed(lane, at, -1)), "config.toml"); err != nil || len(warn) != 0 {
					t.Errorf("renamed everywhere: %v, warnings %v", err, warn)
				}
				if len(at) == 1 {
					return // only `order` has it, so nothing can disagree
				}
				for i, p := range at {
					_, warn, err := LoadBytes([]byte(renamed(lane, at, i)), "config.toml")
					if err != nil || !strings.Contains(strings.Join(warn, "\n"), p.key) {
						t.Errorf("%s forgotten: %v, warnings %v; want one that names it", p.key, err, warn)
					}
				}
			})
		}
	}
}
