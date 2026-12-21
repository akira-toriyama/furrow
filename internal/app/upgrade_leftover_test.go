package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// asV12 rewrites a shard on disk into the shape a v12 furrow wrote: each key
// of rename takes its v12 name, and add's keys join it. It is how a v12-shaped
// shard reaches a board in these tests, as git brings one in: by its bytes.
func asV12(t *testing.T, store, rel string, rename map[string]string, add map[string]any) {
	t.Helper()
	p := filepath.Join(store, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for from, to := range rename {
		if v, ok := m[from]; ok {
			m[to] = v
			delete(m, from)
		}
	}
	for k, v := range add {
		m[k] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// v12Task is asV12 for a task shard: `lane` and `follows` under their v12
// names, with the `reviewed` and `body` keys every v12 task carried. dir is
// the shard's store under the board directory ("" or "archive/").
func v12Task(t *testing.T, store, dir, id string) {
	t.Helper()
	asV12(t, store, dir+core.TaskPath(id), map[string]string{"lane": "status", "follows": "anchor"},
		map[string]any{"reviewed": "2026-07-10T00:00:00Z", "body": "bodies/" + id + ".md"})
}

// storeFiles reads every file under a store, keyed by relative path.
func storeFiles(t *testing.T, store string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(store, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(store, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// wantSameStore fails when two reads of a store differ in any file.
func wantSameStore(t *testing.T, what string, got, want map[string][]byte) {
	t.Helper()
	names := map[string]bool{}
	for n := range got {
		names[n] = true
	}
	for n := range want {
		names[n] = true
	}
	for n := range names {
		g, gok := got[n]
		w, wok := want[n]
		switch {
		case gok != wok:
			t.Errorf("%s: %s is in one store only (got %v, want %v)", what, n, gok, wok)
		case !bytes.Equal(g, w):
			t.Errorf("%s: %s differs:\n--- got\n%s--- want\n%s", what, n, g, w)
		}
	}
}

// A v12-shaped shard reaches a board that already declares v13 through git —
// a clone's unpushed write from before the flag day, a branch merged after it
// — and `furrow upgrade` used to call that board done: the task had no lane,
// no `follows`, and no command would ever give them back. The upgrade now
// converts the shard a board that declares the layout still holds in the
// older shape: the preview lists the store and writes nothing, --yes converts
// that shard alone, and the run after it is the clean no-op.
func TestUpgradeConvertsAV12ShardOnABoardThatDeclaresV13(t *testing.T) {
	a := newFSApp(t)
	epic, err := a.EpicAdd("launch", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := a.Add("made after the upgrade", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	late, err := a.Add("made on a clone before it pulled the upgrade", AddOpts{Lane: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	asV12(t, a.Dir, core.TaskPath(late.ID), map[string]string{"lane": "status"},
		map[string]any{"anchor": epic.ID, "reviewed": "2026-07-10T00:00:00Z", "body": "bodies/" + late.ID + ".md"})
	before := storeFiles(t, a.Dir)

	rep, err := a.Upgrade(false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pending || rep.Applied || len(rep.Stores) != 1 {
		t.Fatalf("preview = %+v, want the one store pending", rep)
	}
	st := rep.Stores[0]
	if st.From != core.SchemaVersion || st.To != core.SchemaVersion || st.Tasks != 1 || st.EpicsRewritten != 0 || st.Dropped.Reviewed != 1 {
		t.Errorf("store = %+v, want v%d -> v%d with the one task and its review stamp", st, core.SchemaVersion, core.SchemaVersion)
	}
	wantSameStore(t, "the preview", storeFiles(t, a.Dir), before)

	rep, err = a.Upgrade(true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending || !rep.Applied || len(rep.Stores) != 1 || rep.Stores[0] != st {
		t.Errorf("apply = %+v, want the preview's store applied", rep)
	}
	got, _, err := a.Get(late.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Lane != "ready" || got.Follows != epic.ID || len(got.ExtraKeys()) != 0 {
		t.Errorf("the converted task = lane %q, follows %q, parked %v; want ready, %s and nothing parked", got.Lane, got.Follows, got.ExtraKeys(), epic.ID)
	}
	after := storeFiles(t, a.Dir)
	for name, data := range after {
		if name != core.TaskPath(late.ID) && !bytes.Equal(data, before[name]) {
			t.Errorf("%s changed, and only %s was in the older shape (%s is a v13 shard)", name, core.TaskPath(late.ID), kept.ID)
		}
	}

	rep, err = a.Upgrade(true)
	if err != nil || rep.Pending || rep.Applied || len(rep.Stores) != 0 {
		t.Errorf("the run after = %+v (%v), want a clean no-op", rep, err)
	}
	wantSameStore(t, "the run after", storeFiles(t, a.Dir), after)
}

// A v11 write to a v12-shaped task leaves `"lane": ""` beside the parked
// `status`: the lane was never read, so the write had none to keep. The
// upgrade takes the `status` then. A task that carries a lane of its own
// keeps it and loses the parked key — the write that set the lane was made
// knowing the board, the `status` was not.
func TestUpgradeTakesAParkedStatusOnlyForAnEmptyLane(t *testing.T) {
	a := newFSApp(t)
	empty, err := a.Add("written by this furrow while its lane was parked", AddOpts{Lane: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := a.Add("moved by this furrow afterwards", AddOpts{Lane: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	asV12(t, a.Dir, core.TaskPath(empty.ID), nil, map[string]any{"lane": "", "status": "in-progress"})
	asV12(t, a.Dir, core.TaskPath(moved.ID), nil, map[string]any{"status": "in-progress"})

	if rep, err := a.Upgrade(true); err != nil || !rep.Applied || rep.Stores[0].Tasks != 2 {
		t.Fatalf("upgrade = %+v (%v), want both tasks converted", rep, err)
	}
	for id, want := range map[string]string{empty.ID: "in-progress", moved.ID: "ready"} {
		got, _, err := a.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Lane != want || len(got.ExtraKeys()) != 0 {
			t.Errorf("%s = lane %q with %v parked, want lane %q and nothing parked", id, got.Lane, got.ExtraKeys(), want)
		}
	}
}

// What the upgrade must leave alone on a board that declares v13, each of
// them a state the conversion has nothing to say about: an unknown key, a
// `status` that is not a string (the conversion leaves it parked), a task
// whose lane is already lost (`tidy --unknown-keys` pruned its `status` — the
// lane cannot be recovered from the shard, and lint's unknown-lane names it),
// a v13 epic whose prose holds a line that reads like a v12 activation
// record, and an epic shard that is not in the marshaller's bytes. The run
// reports no store and writes nothing.
//
// bite-exempt: it holds what the fix must not change — the base upgrade never
// looked past meta.json on such a board.
func TestUpgradeLeavesACurrentBoardAlone(t *testing.T) {
	a := newFSApp(t)
	unknown, _ := a.Add("carries a key from somewhere else", AddOpts{})
	notString, _ := a.Add("carries a status no furrow wrote", AddOpts{})
	lost, _ := a.Add("lost its lane to a prune", AddOpts{})
	prose, err := a.EpicAdd("never activated", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	respelled, err := a.EpicAdd("hand-edited", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	asV12(t, a.Dir, core.TaskPath(unknown.ID), nil, map[string]any{"parent": "t-gone"})
	asV12(t, a.Dir, core.TaskPath(notString.ID), nil, map[string]any{"status": 7})
	asV12(t, a.Dir, core.TaskPath(lost.ID), nil, map[string]any{"lane": ""})
	if err := a.Store.SaveBody(prose.ID, "# never activated\n\n2026-11-05 14:21 activated\n"); err != nil {
		t.Fatal(err)
	}
	asV12(t, a.Dir, core.EpicPath(respelled.ID), nil, nil)
	before := storeFiles(t, a.Dir)

	for _, apply := range []bool{false, true} {
		rep, err := a.Upgrade(apply)
		if err != nil || rep.Pending || rep.Applied || len(rep.Stores) != 0 {
			t.Errorf("Upgrade(%v) = %+v (%v), want a clean no-op", apply, rep, err)
		}
	}
	wantSameStore(t, "a current board", storeFiles(t, a.Dir), before)
	if e, _, err := a.Store.LoadEpic(prose.ID); err != nil || e.Activated != nil {
		t.Errorf("a v13 epic's prose became its activation record: %+v (%v)", e, err)
	}
}

// An upgrade killed outright cannot put the version back: it leaves meta.json
// raised over whatever shards it had not reached, and the next run saw a
// board on the current layout and did nothing. Each state below is one a
// kill leaves — the converted files that had landed, over the v12 board — and
// one more `upgrade --yes` must end on the bytes of an upgrade that was never
// interrupted, the repos/ shards gone with it.
func TestUpgradeFinishesAnUpgradeKilledPartWay(t *testing.T) {
	v12 := boardFiles(t, boardV12Dir)
	plant := func(files map[string][]byte) (*App, string) {
		t.Helper()
		dir := t.TempDir()
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
		store := filepath.Join(dir, DirName)
		for name, data := range files {
			p := filepath.Join(store, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a, err := openAt(store)
		if err != nil {
			t.Fatal(err)
		}
		return a, store
	}
	whole, wholeStore := plant(v12)
	if _, err := whole.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	clean := boardFiles(t, wholeStore)

	// The order writeUpgrade lands its files in: the version, the tasks, the
	// epics, and the removal of repos/ last.
	var order []string
	for _, dir := range []string{"tasks/", "epics/"} {
		var names []string
		for n := range v12 {
			if strings.HasPrefix(n, dir) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		order = append(order, names...)
	}
	for landed := 0; landed <= len(order); landed++ {
		files := map[string][]byte{}
		for name, data := range v12 {
			files[name] = data
		}
		files["meta.json"] = clean["meta.json"]
		for _, name := range order[:landed] {
			files[name] = clean[name]
		}
		a, store := plant(files)

		rep, err := a.Upgrade(false)
		if err != nil || !rep.Pending || len(rep.Stores) != 1 || rep.Stores[0].From != core.SchemaVersion {
			t.Fatalf("killed after %d shard(s): preview = %+v (%v), want the store pending at v%d", landed, rep, err, core.SchemaVersion)
		}
		if rep, err = a.Upgrade(true); err != nil || !rep.Applied {
			t.Fatalf("killed after %d shard(s): the run after = %+v (%v)", landed, rep, err)
		}
		wantSameStore(t, "the run after a kill", boardFiles(t, store), clean)
		if rep, err = a.Upgrade(true); err != nil || len(rep.Stores) != 0 {
			t.Errorf("killed after %d shard(s): a third run = %+v (%v), want a clean no-op", landed, rep, err)
		}
	}
}
