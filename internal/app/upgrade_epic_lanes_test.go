package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// writeStoreFile writes one file of a store, by its path from the store's root.
func writeStoreFile(t *testing.T, store, rel, data string) {
	t.Helper()
	p := filepath.Join(store, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// plantClaim puts the `claim` a v13 furrow wrote into a task shard: a holder
// and the instant it ran out, which the shard kept until another claim.
func plantClaim(t *testing.T, dir, rel string) {
	t.Helper()
	plantExtra(t, dir, rel, "claim", map[string]string{"by": "thread-7", "until": "2026-06-26T12:00:00Z"})
}

// plantV13Epic rewrites an epic shard into the shape a v13 furrow wrote: no
// `lane`, and the three flags it had instead.
func plantV13Epic(t *testing.T, dir, rel string, active, standing, pinned bool) {
	t.Helper()
	p := filepath.Join(dir, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "lane")
	m["active"], m["standing"], m["pinned"] = active, standing, pinned
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

const v13MetaJSON = "{\n  \"schema_version\": 13\n}\n"

// The upgrade places every epic of a board by role, whatever the board calls
// its lanes, and in both stores: from `closed` and the two flags, and for a
// closed epic from whether a task in the board's done lane is filed under it,
// on the board or in the archive. The shards are v13's, written here by hand,
// and what the upgrade left is read back as JSON, so neither end goes through
// the code under test.
func TestUpgradePlacesEveryEpicByRole(t *testing.T) {
	const (
		open   = `"closed": null,`
		closed = `"closed": "2026-07-16T08:36:29Z",`
		flags  = `"active": %t, "standing": %t, "pinned": false,`
	)
	f := func(active, standing bool) string { return fmt.Sprintf(flags, active, standing) }
	epics := []struct{ rel, id, repo, keys, role string }{
		{"epics", "e-0001", "o/a", open + f(false, false), "default"},
		{"epics", "e-0002", "o/b", open + f(true, false), "active"},
		{"epics", "e-0003", "o/c", open + f(false, true), "standing"},
		{"epics", "e-0004", "o/d", open + f(true, true), "active"},
		// Closed, with a done task: on the board, and in the archive alone.
		{"epics", "e-0005", "o/e", closed + f(false, false), "done"},
		{"epics", "e-0006", "o/e", closed + f(false, false), "done"},
		// Closed, with a member that is parked and not done; with no member.
		{"epics", "e-0007", "o/e", closed + f(false, false), "other"},
		{"epics", "e-0008", "o/e", closed + f(true, true), "other"},
		// A shard from before the keys existed, open with a done task.
		{"epics", "e-0009", "o/e", open, "default"},
		{"archive/epics", "e-0010", "o/e", closed + f(false, false), "done"},
		{"archive/epics", "e-0011", "o/e", closed + f(false, true), "other"},
	}
	type lanes = map[string]string
	for name, board := range map[string]struct {
		config           string
		done             string // the task done lane
		parked           string
		roles            lanes
		hot, archivedCnt []UpgradeLaneCount
	}{
		"recommended": {
			done: "done", parked: "icebox",
			roles:       lanes{"default": "someday", "active": "active", "standing": "standing", "done": "achieved", "other": "dropped"},
			hot:         []UpgradeLaneCount{{"active", 2}, {"someday", 2}, {"standing", 1}, {"achieved", 2}, {"dropped", 2}},
			archivedCnt: []UpgradeLaneCount{{"achieved", 1}, {"dropped", 1}},
		},
		// Every name changed, the task lanes' too: a done task is one in the
		// lane [lanes].done names, and one in a lane called "done" is not.
		"renamed": {
			config: `[lanes]
order = ["inbox", "ready", "done", "shipped"]
default = "inbox"
done = "shipped"
terminal = ["shipped", "done"]

[epic.lanes]
order = ["now", "queue", "pool", "keep", "won", "lost", "void"]
default = "pool"
active = "now"
standing = "keep"
done = "won"
closed = ["won", "lost", "void"]
`,
			done: "shipped", parked: "done",
			roles:       lanes{"default": "pool", "active": "now", "standing": "keep", "done": "won", "other": "lost"},
			hot:         []UpgradeLaneCount{{"now", 2}, {"pool", 2}, {"keep", 1}, {"won", 2}, {"lost", 2}},
			archivedCnt: []UpgradeLaneCount{{"won", 1}, {"lost", 1}},
		},
		// No standing lane, and the done lane is the only closed one.
		"fewer roles": {
			config: "[epic.lanes]\norder = [\"active\", \"someday\", \"achieved\"]\n",
			done:   "done", parked: "icebox",
			roles:       lanes{"default": "someday", "active": "active", "standing": "someday", "done": "achieved", "other": "achieved"},
			hot:         []UpgradeLaneCount{{"active", 2}, {"someday", 3}, {"achieved", 4}},
			archivedCnt: []UpgradeLaneCount{{"achieved", 2}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := Init(dir); err != nil {
				t.Fatal(err)
			}
			store := filepath.Join(dir, DirName)
			if board.config != "" {
				writeStoreFile(t, store, "config.toml", board.config)
			}
			writeStoreFile(t, store, "meta.json", v13MetaJSON)
			writeStoreFile(t, store, "archive/meta.json", v13MetaJSON)
			for _, e := range epics {
				writeStoreFile(t, store, e.rel+"/"+e.id+".json", fmt.Sprintf(
					`{"id":%q,"title":"x","goal":"","labels":[],"repos":[%q],"meta":{},"created":"2026-06-25T02:57:43Z","updated":"2026-07-16T08:36:29Z",%s"deps":[]}`,
					e.id, e.repo, e.keys))
			}
			task := func(rel, id, epic, lane string) {
				stamp := "null"
				if lane == board.done {
					stamp = `"2026-07-16T08:36:29Z"`
				}
				writeStoreFile(t, store, rel+"/"+id+".json", fmt.Sprintf(
					`{"id":%q,"title":"x","lane":%q,"priority":100,"labels":[],"repos":["o/e"],"deps":[],"refs":[],"checklist":[],"created":"2026-06-25T02:57:43Z","updated":"2026-07-16T08:36:29Z","closed":%s,"epic":%q}`,
					id, lane, stamp, epic))
			}
			task("tasks", "t-0001", "e-0005", board.done)
			task("archive/tasks", "t-0002", "e-0006", board.done)
			task("tasks", "t-0003", "e-0007", board.parked)
			task("tasks", "t-0004", "e-0009", board.done)
			task("archive/tasks", "t-0005", "e-0010", board.done)

			a, err := openAt(store)
			if err != nil {
				t.Fatal(err)
			}
			before := storeFiles(t, store)
			for _, apply := range []bool{false, true} {
				rep, err := a.Upgrade(apply)
				if err != nil {
					t.Fatal(err)
				}
				if len(rep.Stores) != 2 || !reflect.DeepEqual(rep.Stores[0].EpicsByLane, board.hot) || !reflect.DeepEqual(rep.Stores[1].EpicsByLane, board.archivedCnt) {
					t.Errorf("apply=%v: stores = %+v, want epics_by_lane %v and %v", apply, rep.Stores, board.hot, board.archivedCnt)
				}
				if !apply {
					wantSameStore(t, "the preview", storeFiles(t, store), before)
				}
			}
			after := storeFiles(t, store)
			for _, e := range epics {
				var was, is map[string]any
				rel := e.rel + "/" + e.id + ".json"
				if err := json.Unmarshal(before[rel], &was); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(after[rel], &is); err != nil {
					t.Fatal(err)
				}
				for _, k := range []string{"active", "standing", "pinned", "repos"} {
					delete(was, k)
				}
				was["lane"] = board.roles[e.role]
				if !reflect.DeepEqual(is, was) {
					t.Errorf("%s = %v\nwant %v (the %s lane, and nothing else moved)", rel, is, was, e.role)
				}
			}
			if string(after["config.toml"]) != string(before["config.toml"]) {
				t.Errorf("the upgrade edited config.toml:\n%s", after["config.toml"])
			}
		})
	}
}

// A table that cannot be read has no roles to place an epic by, and the
// defaults in force are not the board's: the upgrade refuses, preview and --yes
// alike, before the version or a shard is written. The message names the key and
// carries the cause itself, since `furrow lint` is refused on a board that
// still needs this upgrade. An upgrade with no epic to place is not held up.
func TestUpgradeIsRefusedWhileTheEpicLanesTableIsBroken(t *testing.T) {
	const broken = "[epic.lanes]\nactive = \"nowhere\"\n"
	plant := func(withEpics bool) (*App, string) {
		t.Helper()
		dir := t.TempDir()
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
		store := filepath.Join(dir, DirName)
		for name, data := range boardFiles(t, boardV13Dir) {
			if withEpics || !strings.HasPrefix(name, "epics/") {
				writeStoreFile(t, store, name, string(data))
			}
		}
		writeStoreFile(t, store, "config.toml", broken)
		a, err := openAt(store)
		if err != nil {
			t.Fatal(err)
		}
		return a, store
	}

	a, store := plant(true)
	before := storeFiles(t, store)
	for _, apply := range []bool{false, true} {
		rep, err := a.Upgrade(apply)
		fe := core.AsError(err)
		if rep != nil || fe == nil || fe.Kind != core.KindValidation || core.ExitCode(err) != 2 {
			t.Fatalf("Upgrade(%v) = %+v, %v; want a validation refusal at exit 2", apply, rep, err)
		}
		for _, want := range []string{"it involves epic.lanes.active", `epic.lanes.active "nowhere" is not in epic.lanes.order`} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("Upgrade(%v): the refusal lacks %q: %s", apply, want, fe.Msg)
			}
		}
		if strings.Contains(fe.Msg, "furrow lint") {
			t.Errorf("Upgrade(%v): the refusal sends the reader to lint, which this board refuses: %s", apply, fe.Msg)
		}
		wantSameStore(t, "a refused upgrade", storeFiles(t, store), before)
	}

	// The way on the message gives.
	if _, err := a.ConfigSetBoard("epic.lanes.active", "active"); err != nil {
		t.Fatal(err)
	}
	a, err := openAt(store)
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := a.Upgrade(true); err != nil || !rep.Applied {
		t.Errorf("after the repair: %+v (%v), want the upgrade applied", rep, err)
	}

	a, _ = plant(false)
	if rep, err := a.Upgrade(true); err != nil || !rep.Applied {
		t.Errorf("a board with no epic: %+v (%v), want it upgraded: no lane is written", rep, err)
	}
	if rep, err := a.Upgrade(true); err != nil || rep.Pending || rep.Applied {
		t.Errorf("a current board: %+v (%v), want the no-op", rep, err)
	}
}
