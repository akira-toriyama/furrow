package config

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// [epic].ignore_task_lanes names the task lanes whose tasks take no repo slot
// for their epic. It reads as [due].ignore_lanes does: a list the file writes
// is the answer, an empty one included; a lane the board does not have is
// warned about when the FILE named it, and dropped without a word when it is
// one of the defaults — the shipped board has no `bin`, and must not warn about
// a lane it never named.
func TestEpicIgnoreTaskLanes(t *testing.T) {
	const key = "epic.ignore_task_lanes"
	withBin := "[lanes]\norder = [\"inbox\", \"ready\", \"done\", \"icebox\", \"bin\"]\nterminal = [\"done\", \"icebox\", \"bin\"]\n"
	for _, c := range []struct {
		name, toml string
		want       []string
		warns      bool
	}{
		{"unset on the shipped lanes: icebox", "", []string{"icebox"}, false},
		{"unset on a board with a bin: both", withBin, []string{"bin", "icebox"}, false},
		{"unset on a board with neither: none", "[lanes]\norder = [\"todo\", \"done\"]\nterminal = [\"done\"]\n", nil, false},
		{"a list is taken as written", "[epic]\nignore_task_lanes = [\"waiting\"]\n", []string{"waiting"}, false},
		{"an empty list is an answer", "[epic]\nignore_task_lanes = []\n", nil, false},
		{"a written entry that is no lane warns", "[epic]\nignore_task_lanes = [\"icebox\", \"nolane\"]\n", []string{"icebox"}, true},
		{"beside [epic.lanes]", "[epic]\nignore_task_lanes = [\"waiting\"]\n[epic.lanes]\ndefault = \"someday\"\n", []string{"waiting"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, warn, err := Load(writeTOML(t, c.toml))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := slices.Sorted(maps.Keys(cfg.EpicIgnoreTaskLanes)); !slices.Equal(got, c.want) {
				t.Errorf("EpicIgnoreTaskLanes = %v, want %v", got, c.want)
			}
			if got := strings.Contains(strings.Join(warn, "\n"), key); got != c.warns {
				t.Errorf("a warning about %s: %v, want %v (%v)", key, got, c.warns, warn)
			}
		})
	}

	// Default() and a file that sets nothing agree.
	loaded, _, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(loaded.EpicIgnoreTaskLanes, Default().EpicIgnoreTaskLanes) {
		t.Errorf("Default() = %v, a read of no file = %v", Default().EpicIgnoreTaskLanes, loaded.EpicIgnoreTaskLanes)
	}
	if !slices.Contains(BoardKeys(), Key{Section: "epic", Name: "ignore_task_lanes", Kind: KindStringSlice}) {
		t.Errorf("%s is not a list `config set` knows: %v", key, BoardKeys())
	}
}
