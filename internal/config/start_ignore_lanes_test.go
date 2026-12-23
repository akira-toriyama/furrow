package config

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// [start].ignore_lanes reads as [due].ignore_lanes does: a list the file writes
// is the answer, an empty one included; a lane the board does not have is warned
// about when the FILE named it, and dropped without a word when it is a default.
func TestStartIgnoreLanes(t *testing.T) {
	withBin := "[lanes]\norder = [\"ready\", \"in-progress\", \"done\", \"icebox\", \"bin\"]\nterminal = [\"done\", \"icebox\", \"bin\"]\n"
	for _, c := range []struct {
		name, toml string
		want       []string
		warns      bool
	}{
		{"unset on the shipped lanes", "", []string{"icebox", "in-progress"}, false},
		{"unset on a board with a bin", withBin, []string{"bin", "icebox", "in-progress"}, false},
		{"unset on a board with none of them", "[lanes]\norder = [\"todo\", \"done\"]\nterminal = [\"done\"]\n", nil, false},
		{"a list is taken as written", "[start]\nignore_lanes = [\"waiting\"]\n", []string{"waiting"}, false},
		{"an empty list is an answer", "[start]\nignore_lanes = []\n", nil, false},
		{"a written entry that is no lane warns", "[start]\nignore_lanes = [\"icebox\", \"nolane\"]\n", []string{"icebox"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, warn, err := Load(writeTOML(t, c.toml))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := slices.Sorted(maps.Keys(cfg.StartIgnoreLanes)); !slices.Equal(got, c.want) {
				t.Errorf("StartIgnoreLanes = %v, want %v", got, c.want)
			}
			if got := strings.Contains(strings.Join(warn, "\n"), `start.ignore_lanes entry "nolane" is not a lane; ignored`); got != c.warns {
				t.Errorf("the warning: %v, want %v (%v)", got, c.warns, warn)
			}
		})
	}
	if got := slices.Sorted(maps.Keys(Default().StartIgnoreLanes)); !slices.Equal(got, []string{"icebox", "in-progress"}) {
		t.Errorf("Default() = %v, want what an unset key reads as", got)
	}
}
