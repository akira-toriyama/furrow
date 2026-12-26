package config

import (
	"slices"
	"strings"
	"testing"
)

// A lanes.done the order does not have is no done lane: DoneLaneMissing names
// it, DoneLane is a stand-in for reads, and the warning is one lint reports as
// an error. Left unset, the done lane is "done" or the order's last lane, as it
// always was.
func TestDoneLaneNotInTheOrder(t *testing.T) {
	for name, c := range map[string]struct {
		doc           string
		done, missing string
		warned        bool
	}{
		"written, not in the order": {"[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndone = \"done\"\n", "bin", "done", true},
		"written, in the order":     {"[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndone = \"完了\"\n", "完了", "", false},
		"unset, with a done lane":   {"[lanes]\norder = [\"inbox\", \"done\", \"bin\"]\n", "done", "", false},
		"unset, with none":          {"[lanes]\norder = [\"inbox\", \"finished\"]\n", "finished", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, warn, err := LoadBytes([]byte(c.doc), "config.toml")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DoneLane != c.done || cfg.DoneLaneMissing != c.missing {
				t.Errorf("DoneLane = %q, DoneLaneMissing = %q; want %q and %q", cfg.DoneLane, cfg.DoneLaneMissing, c.done, c.missing)
			}
			want := `config.toml:3: lanes.done "done" is not in lanes.order, so the board has no done lane: a write that closes a task is refused, and reads take "bin" for it`
			if !c.warned {
				if len(warn) != 0 || len(cfg.Errors) != 0 {
					t.Errorf("warn = %q, errors = %q; want none", warn, cfg.Errors)
				}
				return
			}
			if !slices.Equal(warn, []string{want}) || !slices.Equal(cfg.Errors, []string{want}) {
				t.Errorf("warn = %q\nerrors = %q\nwant both [%q]", warn, cfg.Errors, want)
			}
		})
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
