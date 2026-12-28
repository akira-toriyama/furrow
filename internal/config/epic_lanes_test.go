package config

import (
	"reflect"
	"strings"
	"testing"
)

func loadEpicLanes(t *testing.T, doc string) (*Config, []string) {
	t.Helper()
	c, warn, err := LoadBytes([]byte(doc), "config.toml")
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	return c, warn
}

// A board that says nothing, and one that keeps what `furrow init` wrote, have
// the same epic lanes: the template and the defaults are two copies of one
// recommendation.
func TestEpicLanesDefaults(t *testing.T) {
	want := EpicLanes{
		Order:   []string{"active", "shortlist", "someday", "standing", "achieved", "dropped"},
		Default: "someday", Active: "active", Standing: "standing", Done: "achieved",
		Closed: map[string]bool{"achieved": true, "dropped": true},
	}
	if got := Default().EpicLanes; !reflect.DeepEqual(got, want) {
		t.Errorf("Default() = %+v, want %+v", got, want)
	}
	for name, doc := range map[string]string{"no table": "", "empty table": "[epic.lanes]\n", "template": Template} {
		c, warn := loadEpicLanes(t, doc)
		if !reflect.DeepEqual(c.EpicLanes, want) || len(warn) != 0 || len(c.EpicLanesBroken) != 0 {
			t.Errorf("%s: %+v broken=%v warnings=%v, want %+v and neither", name, c.EpicLanes, c.EpicLanesBroken, warn, want)
		}
	}
	if !strings.Contains(Template, "\n[epic.lanes]\n") {
		t.Error("the template must carry a live [epic.lanes]")
	}
}

// What a board may write: every name its own, standing left out in either
// spelling, a lane with no role, closed lanes beyond done, and done closed
// whether or not `closed` lists it.
func TestEpicLanesAreTheBoardsOwn(t *testing.T) {
	cases := []struct {
		name, doc string
		want      EpicLanes
	}{
		{"every name changed", `[epic.lanes]
order = ["doing", "next", "later", "always", "finished", "abandoned"]
default = "later"
active = "doing"
standing = "always"
done = "finished"
closed = ["finished", "abandoned"]
`, EpicLanes{[]string{"doing", "next", "later", "always", "finished", "abandoned"}, "later", "doing", "always", "finished",
			map[string]bool{"finished": true, "abandoned": true}}},
		{"standing and dropped left out of the order", `[epic.lanes]
order = ["active", "someday", "achieved"]
`, EpicLanes{[]string{"active", "someday", "achieved"}, "someday", "active", "", "achieved", map[string]bool{"achieved": true}}},
		{"standing declared empty, its old lane kept without a role", `[epic.lanes]
standing = ""
`, EpicLanes{[]string{"active", "shortlist", "someday", "standing", "achieved", "dropped"}, "someday", "active", "", "achieved",
			map[string]bool{"achieved": true, "dropped": true}}},
		{"done outside closed is closed, and duplicates in order collapse", `[epic.lanes]
order = ["active", "someday", "achieved", "active", "dropped"]
closed = ["dropped"]
`, EpicLanes{[]string{"active", "someday", "achieved", "dropped"}, "someday", "active", "", "achieved",
			map[string]bool{"achieved": true, "dropped": true}}},
		{"the same names as the task lanes", `[lanes]
order = ["inbox", "ready", "done"]
[epic.lanes]
order = ["ready", "inbox", "done"]
default = "inbox"
active = "ready"
done = "done"
`, EpicLanes{[]string{"ready", "inbox", "done"}, "inbox", "ready", "", "done", map[string]bool{"done": true}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, warn := loadEpicLanes(t, tc.doc)
			if !reflect.DeepEqual(c.EpicLanes, tc.want) {
				t.Errorf("got %+v, want %+v", c.EpicLanes, tc.want)
			}
			for _, w := range warn {
				if strings.Contains(w, "epic") {
					t.Errorf("a legal table warned: %s", w)
				}
			}
			if len(c.EpicLanesBroken) != 0 {
				t.Errorf("broken = %v, want none", c.EpicLanesBroken)
			}
		})
	}
}

// One mistake drops the WHOLE table: the healthy keys beside it fall back too,
// because a lane picked for the broken role would be a guess. One line per
// cause, each naming its key, and the same keys in EpicLanesBroken for the
// commands that must refuse to write an epic's lane.
func TestEpicLanesMistakeDropsTheWholeTable(t *testing.T) {
	const custom = `order = ["doing", "later", "always", "finished", "abandoned"]
`
	cases := []struct {
		name, doc string
		warn      []string // how each warning opens, in order
		broken    []string
	}{
		{"default not in order", custom + "default = \"nope\"\nactive = \"doing\"\ndone = \"finished\"\n",
			[]string{`config.toml:3: epic.lanes.default "nope" is not in epic.lanes.order`}, []string{"epic.lanes.default"}},
		{"active not in order", custom + "default = \"later\"\nactive = \"nope\"\ndone = \"finished\"\n",
			[]string{`config.toml:4: epic.lanes.active "nope" is not in epic.lanes.order`}, []string{"epic.lanes.active"}},
		{"active empty", custom + "default = \"later\"\nactive = \"\"\ndone = \"finished\"\n",
			[]string{`config.toml:4: epic.lanes.active "" is not in epic.lanes.order`}, []string{"epic.lanes.active"}},
		{"standing not in order", custom + "default = \"later\"\nactive = \"doing\"\nstanding = \"nope\"\ndone = \"finished\"\n",
			[]string{`config.toml:5: epic.lanes.standing "nope" is not in epic.lanes.order`}, []string{"epic.lanes.standing"}},
		{"done not in order", custom + "default = \"later\"\nactive = \"doing\"\ndone = \"nope\"\n",
			[]string{`config.toml:5: epic.lanes.done "nope" is not in epic.lanes.order`}, []string{"epic.lanes.done"}},
		{"closed not in order", custom + "default = \"later\"\nactive = \"doing\"\ndone = \"finished\"\nclosed = [\"abandoned\", \"nope\"]\n",
			[]string{`config.toml:6: epic.lanes.closed entry "nope" is not in epic.lanes.order`}, []string{"epic.lanes.closed"}},
		{"only the order written, in the board's own names", custom,
			[]string{
				`config.toml:1: epic.lanes.default is unset, and its default "someday" is not in epic.lanes.order`,
				`config.toml:1: epic.lanes.active is unset, and its default "active" is not in epic.lanes.order`,
				`config.toml:1: epic.lanes.done is unset, and its default "achieved" is not in epic.lanes.order`,
			}, []string{"epic.lanes.default", "epic.lanes.active", "epic.lanes.done"}},
		{"default is the active lane", "default = \"active\"\nactive = \"active\"\n",
			[]string{`config.toml:2: epic.lanes.default and epic.lanes.active both name "active"`}, []string{"epic.lanes.default", "epic.lanes.active"}},
		{"standing is the active lane, active unset", "standing = \"active\"\n",
			[]string{`config.toml:1: epic.lanes.active (unset, so its default) and epic.lanes.standing both name "active"`}, []string{"epic.lanes.active", "epic.lanes.standing"}},
		{"default is the standing lane", "default = \"standing\"\n",
			[]string{`config.toml:2: epic.lanes.default and epic.lanes.standing (unset, so its default) both name "standing"`}, []string{"epic.lanes.default", "epic.lanes.standing"}},
		{"active is closed", "active = \"dropped\"\n",
			[]string{`config.toml:2: epic.lanes.active "dropped" is a closed lane, named by epic.lanes.closed (unset, so its default);`}, []string{"epic.lanes.active", "epic.lanes.closed"}},
		{"default is closed", "default = \"dropped\"\n",
			[]string{`config.toml:2: epic.lanes.default "dropped" is a closed lane, named by epic.lanes.closed (unset, so its default);`}, []string{"epic.lanes.default", "epic.lanes.closed"}},
		{"standing is closed", "closed = [\"standing\"]\nstanding = \"standing\"\n",
			[]string{`config.toml:3: epic.lanes.standing "standing" is a closed lane, named by epic.lanes.closed;`}, []string{"epic.lanes.standing", "epic.lanes.closed"}},
		{"default is the done lane, unlisted in closed", "default = \"shortlist\"\ndone = \"shortlist\"\nclosed = []\n",
			[]string{`config.toml:2: epic.lanes.default "shortlist" is a closed lane, named by epic.lanes.done;`}, []string{"epic.lanes.default", "epic.lanes.done"}},
		{"done is the active lane, active unset", "done = \"active\"\n",
			[]string{`config.toml:1: epic.lanes.active is unset, and its default "active" is a closed lane, named by epic.lanes.done;`}, []string{"epic.lanes.active", "epic.lanes.done"}},
		{"active is the done lane, which closed lists too", "active = \"achieved\"\n",
			[]string{`config.toml:2: epic.lanes.active "achieved" is a closed lane, named by epic.lanes.closed (unset, so its default) and epic.lanes.done (unset, so its default);`}, []string{"epic.lanes.active", "epic.lanes.closed", "epic.lanes.done"}},
		{"active is closed, done mistyped", "active = \"achieved\"\ndone = 3\n",
			[]string{`config.toml:3: key "epic.lanes.done" has the wrong type`, `config.toml:2: epic.lanes.active "achieved" is a closed lane, named by epic.lanes.closed (unset, so its default);`}, []string{"epic.lanes.done", "epic.lanes.active", "epic.lanes.closed"}},
		{"order names no lane", "order = []\nactive = \"doing\"\n",
			[]string{`config.toml:2: epic.lanes.order names no lane`}, []string{"epic.lanes.order"}},
		{"no cause hides another", "order = [\"active\", \"achieved\"]\ndefault = \"x\"\nclosed = [\"x\"]\n",
			[]string{
				`config.toml:3: epic.lanes.default "x" is not in epic.lanes.order`,
				`config.toml:4: epic.lanes.closed entry "x" is not in epic.lanes.order`,
				`config.toml:3: epic.lanes.default "x" is a closed lane`,
			}, []string{"epic.lanes.default", "epic.lanes.closed"}},

		// A wrong type reads as "unset" to the decoder, and an unset key is
		// legal: each must still count, on the keys it was written on alone.
		{"order mistyped", "order = \"doing\"\nactive = \"doing\"\ndefault = \"later\"\n",
			[]string{`config.toml:2: key "epic.lanes.order" has the wrong type`}, []string{"epic.lanes.order"}},
		{"an element of order mistyped", "order = [\"active\", 1]\n",
			[]string{`config.toml:2: key "epic.lanes.order" has the wrong type`}, []string{"epic.lanes.order"}},
		{"default mistyped", "default = 3\n", []string{`config.toml:2: key "epic.lanes.default" has the wrong type`}, []string{"epic.lanes.default"}},
		{"active mistyped", "active = 3\n", []string{`config.toml:2: key "epic.lanes.active" has the wrong type`}, []string{"epic.lanes.active"}},
		{"standing mistyped", "standing = false\n", []string{`config.toml:2: key "epic.lanes.standing" has the wrong type`}, []string{"epic.lanes.standing"}},
		{"done mistyped", "done = [\"dropped\"]\n", []string{`config.toml:2: key "epic.lanes.done" has the wrong type`}, []string{"epic.lanes.done"}},
		{"closed mistyped", "closed = \"dropped\"\nactive = \"shortlist\"\n", []string{`config.toml:2: key "epic.lanes.closed" has the wrong type`}, []string{"epic.lanes.closed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, warn := loadEpicLanes(t, "[epic.lanes]\n"+tc.doc)
			if !reflect.DeepEqual(c.EpicLanes, defaultEpicLanes()) {
				t.Errorf("a broken table must read as the defaults, got %+v", c.EpicLanes)
			}
			if !reflect.DeepEqual(c.EpicLanesBroken, tc.broken) {
				t.Errorf("broken = %q, want %q", c.EpicLanesBroken, tc.broken)
			}
			if len(warn) != len(tc.warn) {
				t.Fatalf("got %d warnings, want one per cause (%d):\n%s", len(warn), len(tc.warn), strings.Join(warn, "\n"))
			}
			for i, w := range warn {
				if !strings.HasPrefix(w, tc.warn[i]) || !strings.HasSuffix(w, "; "+epicLanesFallback) {
					t.Errorf("warning %d = %q, want %q … %q", i, w, tc.warn[i], epicLanesFallback)
				}
			}
		})
	}
}

// The table lost as a whole — a parent key that is no table, or an inline table
// holding one wrong value — is one mistake, not one per key inside it, though
// the decode that failed had already stored part of the inline table.
func TestEpicLanesLostAsAWholeWarnsOnce(t *testing.T) {
	for doc, broken := range map[string]string{
		"epic = 3\n":          "epic",
		"[epic]\nlanes = 3\n": "epic.lanes",
		"[epic]\nlanes = { default = \"x\", active = 3 }\n": "epic.lanes",
		"mode = \"shared\"\nepic.lanes.active = 3\n":        "epic.lanes.active",
	} {
		c, warn := loadEpicLanes(t, doc)
		if len(warn) != 1 || !strings.Contains(warn[0], `key "`+broken+`" has the wrong type`) {
			t.Errorf("%q: warnings = %q, want one naming %s", doc, warn, broken)
		}
		if !reflect.DeepEqual(c.EpicLanesBroken, []string{broken}) || !reflect.DeepEqual(c.EpicLanes, defaultEpicLanes()) {
			t.Errorf("%q: broken = %q, lanes = %+v; want %s and the defaults", doc, c.EpicLanesBroken, c.EpicLanes, broken)
		}
	}
}

// An unknown key in the table is the ordinary unknown key: ignored with a
// warning, and the rest of the table is honored.
func TestEpicLanesUnknownKeyIsNoMistake(t *testing.T) {
	c, warn := loadEpicLanes(t, "[epic.lanes]\nactiv = \"x\"\ndefault = \"shortlist\"\n")
	if len(warn) != 1 || !strings.Contains(warn[0], `unknown key "epic.lanes.activ"`) {
		t.Errorf("warnings = %q, want the unknown key", warn)
	}
	if c.EpicLanes.Default != "shortlist" || len(c.EpicLanesBroken) != 0 {
		t.Errorf("default = %q broken = %v; the known keys must be honored", c.EpicLanes.Default, c.EpicLanesBroken)
	}
}

// A table inside a section is settable by its dotted name, and a file without
// the table gains it.
func TestEpicLanesKeysAreSettable(t *testing.T) {
	var got []string
	for _, k := range BoardKeys() {
		if k.Section == epicLanesTable {
			got = append(got, k.dotted())
		}
	}
	want := []string{epicLanesOrderKey, epicLanesDefaultKey, epicLanesActiveKey, epicLanesStandingKey, epicLanesDoneKey, epicLanesClosedKey}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settable keys = %v, want %v", got, want)
	}
	k, name, ok := ResolveKey(BoardKeys(), "epic.lanes.closed")
	if !ok || k.Kind != KindStringSlice {
		t.Fatalf("ResolveKey(epic.lanes.closed) = %+v, %v", k, ok)
	}
	res, err := SetInSection("[lanes]\ndefault = \"inbox\"\n", k.Section, name, RenderTOMLValue([]string{"dropped"}))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[lanes]\ndefault = \"inbox\"\n\n[epic.lanes]\nclosed = [\"dropped\"]\n"; res.Doc != want {
		t.Errorf("doc = %q, want %q", res.Doc, want)
	}
}
