package config

import (
	"slices"
	"strings"
	"testing"
)

// A lanes.done the order does not have is no done lane: DoneLaneMissing names
// it, DoneLane is a stand-in for reads, and the warning is one lint reports as
// an error. Unset, it is "done": an order without that lane has no done lane
// either, where it once closed into the order's last lane (the init
// template's is bin) without a word. So it is when the file has the key and no
// lane in it, and the warning, which names the key's own line, says which: it
// called `done = ""` and `done = 5` unset (t-s000).
func TestDoneLaneNotInTheOrder(t *testing.T) {
	for name, c := range map[string]struct {
		doc           string
		done, missing string
		unnamed       string
		warned        string
	}{
		"written, not in the order": {"[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndone = \"done\"\n", "bin", "done", "",
			`config.toml:3: lanes.done "done" is not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take "bin" for it`},
		"written, not in the order, done is": {"[lanes]\norder = [\"inbox\", \"done\", \"bin\"]\ndone = \"完了\"\n", "done", "完了", "",
			`config.toml:3: lanes.done "完了" is not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take "done" for it`},
		"written, in the order":   {"[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndone = \"完了\"\n", "完了", "", "", ""},
		"unset, with a done lane": {"[lanes]\norder = [\"inbox\", \"done\", \"bin\"]\n", "done", "", "", ""},
		"empty, with a done lane": {"[lanes]\norder = [\"inbox\", \"done\", \"bin\"]\ndone = \"\"\n", "done", "", "", ""},
		"unset, with none": {"[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\n", "bin", "done", "unset",
			`config.toml:1: lanes.done is unset, and its default "done" is not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take "bin" for it`},
		"unset, with none, in a later table": {"[ids]\nwidth = 4\n\n[lanes]\norder = [\"inbox\", \"finished\"]\n", "finished", "done", "unset",
			`config.toml:4: lanes.done is unset, and its default "done" is not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take "finished" for it`},
		"empty, with none": {"[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndone = \"\"\n", "bin", "done", "empty",
			`config.toml:3: lanes.done is empty, and its default "done" is not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take "bin" for it`},
		"no [lanes] at all": {"[ids]\nwidth = 4\n", "done", "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, warn, err := LoadBytes([]byte(c.doc), "config.toml")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DoneLane != c.done || cfg.DoneLaneMissing != c.missing || cfg.DoneLaneUnnamed != c.unnamed {
				t.Errorf("DoneLane = %q, DoneLaneMissing = %q, DoneLaneUnnamed = %q; want %q, %q and %q", cfg.DoneLane, cfg.DoneLaneMissing, cfg.DoneLaneUnnamed, c.done, c.missing, c.unnamed)
			}
			if c.warned == "" {
				if len(warn) != 0 || len(cfg.Errors) != 0 {
					t.Errorf("warn = %q, errors = %q; want none", warn, cfg.Errors)
				}
				return
			}
			if !slices.Equal(warn, []string{c.warned}) || !slices.Equal(cfg.Errors, []string{c.warned}) {
				t.Errorf("warn = %q\nerrors = %q\nwant both [%q]", warn, cfg.Errors, c.warned)
			}
		})
	}
}

// A lanes.done of the wrong type is warned about as any such key is, and that
// it leaves the board with no done lane is an error of its own.
func TestDoneLaneOfTheWrongTypeIsNotCalledUnset(t *testing.T) {
	cfg, warn, err := LoadBytes([]byte("[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndone = 5\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	missing := `config.toml:3: lanes.done is of the wrong type, and its default "done" is not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take "bin" for it`
	if want := []string{`config.toml:3: key "lanes.done" has the wrong type (done = 5); using the default`, missing}; !slices.Equal(warn, want) {
		t.Errorf("warn = %q\nwant %q", warn, want)
	}
	if !slices.Equal(cfg.Errors, []string{missing}) || cfg.DoneLaneUnnamed != "of the wrong type" {
		t.Errorf("errors = %q, DoneLaneUnnamed = %q; want [%q]", cfg.Errors, cfg.DoneLaneUnnamed, missing)
	}
}

// A lane name with a comma cannot be named: --lane, `ls -q lane:` and `config
// set` split a list at it. Such a lane is no lane, in [lanes] as in
// [epic.lanes], and lint says so as an error; a key naming it is then not in
// the order.
func TestALaneNameHoldsNoComma(t *testing.T) {
	t.Run("a task lane", func(t *testing.T) {
		doc := "[lanes]\norder = [\"inbox\", \"a,b\", \"done\"]\ndefault = \"a,b\"\n"
		cfg, warn, err := LoadBytes([]byte(doc), "config.toml")
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(cfg.Lanes, "a,b") || cfg.DefaultLane != "inbox" {
			t.Errorf("lanes = %q, default = %q; want a,b dropped", cfg.Lanes, cfg.DefaultLane)
		}
		comma := `config.toml:2: lanes.order entry "a,b" holds a comma, and a lane argument reads it as two lanes; ignored`
		if !slices.Equal(cfg.Errors, []string{comma}) {
			t.Errorf("errors = %q, want [%q]", cfg.Errors, comma)
		}
		if len(warn) != 2 || warn[0] != comma || !strings.Contains(warn[1], `lanes.default "a,b" is not in lanes.order`) {
			t.Errorf("warn = %q, want the comma and the default naming the lane", warn)
		}
	})
	t.Run("an epic lane", func(t *testing.T) {
		doc := "[epic.lanes]\norder = [\"active\", \"some,day\", \"standing\", \"achieved\", \"dropped\"]\ndefault = \"some,day\"\n"
		cfg, warn, err := LoadBytes([]byte(doc), "config.toml")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.EpicLanesBroken, []string{epicLanesOrderKey, epicLanesDefaultKey}) {
			t.Errorf("broken = %q, want the order and the default", cfg.EpicLanesBroken)
		}
		comma := `config.toml:2: epic.lanes.order entry "some,day" holds a comma, and a lane argument reads it as two lanes; ` + epicLanesFallback
		if !slices.Equal(cfg.Errors, []string{comma}) {
			t.Errorf("errors = %q, want [%q]", cfg.Errors, comma)
		}
		if len(warn) != 2 || warn[0] != comma || !strings.Contains(warn[1], `epic.lanes.default "some,day" is not in epic.lanes.order`) {
			t.Errorf("warn = %q, want the comma and the default naming the lane", warn)
		}
	})
}
