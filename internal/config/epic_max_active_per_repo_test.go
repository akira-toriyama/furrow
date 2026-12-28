package config

import (
	"slices"
	"strings"
	"testing"
)

// [epic].max_active_per_repo is how many epics of the active lane may use one
// repo. A board from before the key and a new one agree on the default, 0 is an
// answer (no limit), and a negative number clamps to 1 with a warning.
func TestEpicMaxActivePerRepo(t *testing.T) {
	const key = "epic.max_active_per_repo"
	for _, c := range []struct {
		name, file string
		want       int
		warns      bool
	}{
		{"no key", "", 2, false},
		{"what init writes", Template, 2, false},
		{"beside [epic.lanes] alone", "[epic.lanes]\ndefault = \"someday\"\n", 2, false},
		{"one", "[epic]\nmax_active_per_repo = 1\n", 1, false},
		{"zero is no limit", "[epic]\nmax_active_per_repo = 0\n", 0, false},
		{"negative", "[epic]\nmax_active_per_repo = -3\n", 1, true},
		{"the wrong type", "[epic]\nmax_active_per_repo = \"4\"\n", 2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, warn, err := LoadBytes([]byte(c.file), "config.toml")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.EpicMaxActivePerRepo != c.want {
				t.Errorf("EpicMaxActivePerRepo = %d, want %d", cfg.EpicMaxActivePerRepo, c.want)
			}
			if got := strings.Contains(strings.Join(warn, "\n"), key); got != c.warns {
				t.Errorf("warnings %q name %s = %v, want %v", warn, key, got, c.warns)
			}
		})
	}
	if got := Default().EpicMaxActivePerRepo; got != 2 {
		t.Errorf("Default() = %d, want 2", got)
	}
	if !slices.Contains(BoardKeys(), Key{Section: "epic", Name: "max_active_per_repo", Kind: KindInt}) {
		t.Errorf("BoardKeys() has no %s of kind int", key)
	}
}
