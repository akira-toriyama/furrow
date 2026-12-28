package config

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// [epic].dropped_task_lanes names the parked lanes whose tasks an epic does not
// count. Unset it is `bin`, on a board that has that lane parked, and a board
// that has not is told nothing: it never named one. An entry the file wrote is
// kept only when it is a parked lane, and the warning says why it was not.
func TestEpicDroppedTaskLanes(t *testing.T) {
	const key = "epic.dropped_task_lanes"
	withBin := "[lanes]\norder = [\"inbox\", \"ready\", \"done\", \"icebox\", \"bin\"]\nterminal = [\"done\", \"icebox\", \"bin\"]\n"
	openBin := "[lanes]\norder = [\"inbox\", \"bin\", \"done\"]\nterminal = [\"done\"]\n"
	binDone := "[lanes]\norder = [\"inbox\", \"bin\"]\ndone = \"bin\"\nterminal = [\"bin\"]\n"
	for _, c := range []struct {
		name, toml string
		want       []string
		warning    string
	}{
		{"unset on the shipped lanes: bin", "", []string{"bin"}, ""},
		{"unset on a board without one: none", "[lanes]\norder = [\"todo\", \"done\"]\nterminal = [\"done\"]\n", nil, ""},
		{"unset where bin is an open lane: none", openBin, nil, ""},
		{"unset where bin is the done lane: none", binDone, nil, ""},
		{"a list is taken as written", withBin + "[epic]\ndropped_task_lanes = [\"icebox\"]\n", []string{"icebox"}, ""},
		{"an empty list is an answer", withBin + "[epic]\ndropped_task_lanes = []\n", nil, ""},
		{"an entry that is no lane", withBin + "[epic]\ndropped_task_lanes = [\"bin\", \"nolane\"]\n", []string{"bin"}, `"nolane" is not in lanes.order; ignored`},
		{"the done lane", withBin + "[epic]\ndropped_task_lanes = [\"done\"]\n", nil, `"done" is the done lane (a finished task counts as done); ignored`},
		{"an open lane", withBin + "[epic]\ndropped_task_lanes = [\"ready\", \"bin\"]\n", []string{"bin"}, `"ready" is not a terminal lane (a task there is still to do); ignored`},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, warn, err := Load(writeTOML(t, c.toml))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := slices.Sorted(maps.Keys(cfg.EpicDroppedTaskLanes)); !slices.Equal(got, c.want) {
				t.Errorf("EpicDroppedTaskLanes = %v, want %v", got, c.want)
			}
			got := strings.Join(warn, "\n")
			if c.warning == "" && strings.Contains(got, key) || !strings.Contains(got, c.warning) {
				t.Errorf("warnings = %q, want %q", got, c.warning)
			}
		})
	}

	// Default() and a file that sets nothing agree.
	loaded, _, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(loaded.EpicDroppedTaskLanes, Default().EpicDroppedTaskLanes) {
		t.Errorf("Default() = %v, a read of no file = %v", Default().EpicDroppedTaskLanes, loaded.EpicDroppedTaskLanes)
	}
	if !slices.Contains(BoardKeys(), Key{Section: "epic", Name: "dropped_task_lanes", Kind: KindStringSlice}) {
		t.Errorf("%s is not a list `config set` knows: %v", key, BoardKeys())
	}
}
