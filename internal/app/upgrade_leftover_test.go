package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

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

// A v13-shaped shard reaches a board that already declares v14 through git — a
// clone's unpushed write from before the flag day, a branch merged after it.
// The upgrade converts the shards such a board still holds in the older shape:
// the preview lists the store and writes nothing, --yes converts those shards
// alone, and the run after it is the clean no-op. The epics that held
// `pinned: true` are counted; one that held false declared nothing. An epic a
// merge left with a lane beside a v13 key keeps its lane, and one with no lane
// gets it from its flags.
func TestUpgradeConvertsAV13ShardOnABoardThatDeclaresV14(t *testing.T) {
	a := newFSApp(t)
	mustAdd(t, a, "made after the upgrade", AddOpts{})
	kept := mustEpic(t, a, "declared after the upgrade", EpicAddOpts{})
	held := mustEpic(t, a, "pinned on a clone before it pulled the upgrade", EpicAddOpts{})
	never := mustEpic(t, a, "made on that clone too", EpicAddOpts{})
	plantExtra(t, a.Dir, core.EpicPath(held), "pinned", true)
	plantExtra(t, a.Dir, core.EpicPath(held), "budget", 1200)
	plantV13Epic(t, a.Dir, core.EpicPath(never), false, true, false)
	before := storeFiles(t, a.Dir)

	rep, err := a.Upgrade(false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pending || rep.Applied || len(rep.Stores) != 1 {
		t.Fatalf("preview = %+v, want the one store pending", rep)
	}
	st := rep.Stores[0]
	if st.From != core.SchemaVersion || st.To != core.SchemaVersion || st.Tasks != 0 || st.EpicsRewritten != 2 || st.Dropped.Pinned != 1 {
		t.Errorf("store = %+v, want v%d -> v%d with the two epics, one of them pinned", st, core.SchemaVersion, core.SchemaVersion)
	}
	if want := []UpgradeLaneCount{{"standing", 1}}; !reflect.DeepEqual(st.EpicsByLane, want) {
		t.Errorf("epic lanes = %v, want %v: the one epic that had none", st.EpicsByLane, want)
	}
	wantSameStore(t, "the preview", storeFiles(t, a.Dir), before)

	rep, err = a.Upgrade(true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending || !rep.Applied || len(rep.Stores) != 1 || !reflect.DeepEqual(rep.Stores[0], st) {
		t.Errorf("apply = %+v, want the preview's store applied", rep)
	}
	for id, want := range map[string][]string{held: {"budget"}, never: nil} {
		e, _, err := a.Store.LoadEpic(id)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.ExtraKeys(); !slices.Equal(got, want) {
			t.Errorf("%s after the upgrade still parks %v, want %v", id, got, want)
		}
		if lane := map[string]string{held: "someday", never: "standing"}[id]; e.Lane != lane {
			t.Errorf("%s after the upgrade is in %q, want %q", id, e.Lane, lane)
		}
	}
	after := storeFiles(t, a.Dir)
	for name, data := range after {
		if name != core.EpicPath(held) && name != core.EpicPath(never) && !bytes.Equal(data, before[name]) {
			t.Errorf("%s changed, and only %s and %s were in the older shape (%s is a v14 shard)", name, held, never, kept)
		}
	}

	rep, err = a.Upgrade(true)
	if err != nil || rep.Pending || rep.Applied || len(rep.Stores) != 0 {
		t.Errorf("the run after = %+v (%v), want a clean no-op", rep, err)
	}
	wantSameStore(t, "the run after", storeFiles(t, a.Dir), after)
}

// The task half of the same round: a `claim` a v13 furrow wrote goes, from the
// board and from the archive, and only the tasks that name a holder are
// counted. The shard is left with the bytes it would have had without one, and
// a board that held nothing else of the older shape lints clean.
func TestUpgradeDropsAClaimFromABoardThatDeclaresV14(t *testing.T) {
	a := newFSApp(t)
	archived, _ := archivedBoard(t, a)
	plain := mustAdd(t, a, "made after the upgrade", AddOpts{}).ID
	held := mustAdd(t, a, "claimed on a clone before it pulled the upgrade", AddOpts{}).ID
	null := mustAdd(t, a, "a claim of null, by hand", AddOpts{}).ID
	clean, findings := storeFiles(t, a.Dir), mustLint(t, a)

	plantClaim(t, a.Dir, core.TaskPath(held))
	plantClaim(t, a.Dir, "archive/"+core.TaskPath(archived))
	plantExtra(t, a.Dir, core.TaskPath(null), "claim", nil)
	before := storeFiles(t, a.Dir)

	want := []UpgradeStore{
		{Path: a.Dir, From: core.SchemaVersion, To: core.SchemaVersion, Tasks: 2, Dropped: UpgradeDropped{Claims: 1, ReposLost: []UpgradeLostRepos{}}, EpicsByLane: []UpgradeLaneCount{},
			Leftover: slices.Sorted(slices.Values([]string{held, null}))},
		{Path: filepath.Join(a.Dir, "archive"), From: core.SchemaVersion, To: core.SchemaVersion, Tasks: 1, Dropped: UpgradeDropped{Claims: 1, ReposLost: []UpgradeLostRepos{}}, EpicsByLane: []UpgradeLaneCount{},
			Leftover: []string{archived}},
	}
	rep, err := a.Upgrade(false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pending || rep.Applied || !reflect.DeepEqual(rep.Stores, want) {
		t.Errorf("preview = %+v, want %+v pending", rep, want)
	}
	wantSameStore(t, "the preview", storeFiles(t, a.Dir), before)

	if rep, err = a.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	if rep.Pending || !rep.Applied || !reflect.DeepEqual(rep.Stores, want) {
		t.Errorf("apply = %+v, want the preview's stores applied", rep)
	}
	wantSameStore(t, "the upgraded board ("+plain+" never held a claim)", storeFiles(t, a.Dir), clean)
	if got := mustLint(t, a); !reflect.DeepEqual(got, findings) {
		t.Errorf("lint after the upgrade = %+v, want what it said before the claims: %+v", got, findings)
	}
	if rep, err = a.Upgrade(true); err != nil || rep.Pending || rep.Applied || len(rep.Stores) != 0 {
		t.Errorf("the run after = %+v (%v), want a clean no-op", rep, err)
	}
}

// With no active epic in the read's repo, `next` lists the tasks assigned to
// that repo and nothing else: not the unfiled pile, not a standing epic's, and
// not those of an epic whose shard still holds the `pinned: true` a v13 furrow
// wrote. The key is parked, not followed, until the upgrade drops it. (A task
// of this repo filed under another repo's active epic is not a case any more:
// an epic's repos are its tasks', so that epic would be this repo's focus.)
func TestNextWithNoActiveEpicInTheRepoIsTheAssignedTasksAlone(t *testing.T) {
	a := newFSApp(t)
	ready := func(title, epic string, repos ...string) string {
		return mustAdd(t, a, title, AddOpts{Lane: "ready", Repos: repos, Epic: epic, NoEpic: epic == ""}).ID
	}
	open := mustEpic(t, a, "waiting its turn", EpicAddOpts{})
	standing := mustEpic(t, a, "a standing epic", EpicAddOpts{})
	setStanding(t, a, standing)
	held := mustEpic(t, a, "pinned by an older furrow", EpicAddOpts{})
	plantExtra(t, a.Dir, core.EpicPath(held), "pinned", true)
	elsewhere := mustEpic(t, a, "another repo's focus", EpicAddOpts{})
	mustActivate(t, a, elsewhere)
	ready("unfiled", "", "o/here")
	ready("in the open epic", open, "o/here")
	ready("in the standing epic", standing, "o/here")
	ready("in the older epic", held, "o/here")
	handed := ready("handed to this repo", elsewhere, "o/there")

	o := QueryOpts{ScopeRepo: "o/here"}
	if got, err := a.Next(o); err != nil || len(got) != 0 {
		t.Errorf("next in o/here = %v (%v), want nothing while none of its epics is active", idsOf(got), err)
	}
	if _, _, _, err := a.Set(handed, SetOpts{AssigneeRepo: ptr("o/here")}); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Next(o); err != nil || !slices.Equal(idsOf(got), []string{handed}) {
		t.Errorf("next in o/here = %v (%v), want only the task assigned to it, %s", idsOf(got), err, handed)
	}
}

// What the upgrade must leave alone on a board that declares v14, each of them
// a state the conversion has nothing to say about: an unknown key, the
// `status` a v12 furrow wrote (its conversion went with the floor), a task
// whose lane is lost (lint's unknown-lane names it), an epic whose prose holds
// a line that reads like the activation record v12 kept there, and an epic
// shard that is not in the marshaller's bytes. The run reports no store and
// writes nothing.
//
// bite-exempt: it holds what the change must not change — the base upgrade
// leaves a board on its own layout alone as well.
func TestUpgradeLeavesACurrentBoardAlone(t *testing.T) {
	a := newFSApp(t)
	unknown, _ := a.Add("carries a key from somewhere else", AddOpts{})
	oldKey, _ := a.Add("carries the lane under the name it had in v12", AddOpts{})
	lost, _ := a.Add("lost its lane to a prune", AddOpts{})
	prose, err := a.EpicAdd("never activated", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	respelled, err := a.EpicAdd("hand-edited", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	plantExtra(t, a.Dir, core.TaskPath(unknown.ID), "parent", "t-gone")
	plantExtra(t, a.Dir, core.TaskPath(oldKey.ID), "status", "ready")
	plantExtra(t, a.Dir, core.TaskPath(lost.ID), "lane", "")
	if err := a.Store.SaveBody(prose.ID, "# never activated\n\n2026-11-05 14:21 activated\n"); err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(a.Dir, core.EpicPath(respelled.ID))
	raw, err := os.ReadFile(shard)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shard, compact.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	before := storeFiles(t, a.Dir)

	for _, apply := range []bool{false, true} {
		rep, err := a.Upgrade(apply)
		if err != nil || rep.Pending || rep.Applied || len(rep.Stores) != 0 {
			t.Errorf("Upgrade(%v) = %+v (%v), want a clean no-op", apply, rep, err)
		}
	}
	wantSameStore(t, "a current board", storeFiles(t, a.Dir), before)
	if e, _, err := a.Store.LoadEpic(prose.ID); err != nil || e.Activated != nil {
		t.Errorf("an epic's prose became its activation record: %+v (%v)", e, err)
	}
}

// An upgrade killed outright cannot put anything back. It raises the version
// last, so each state a kill leaves — the converted files that had landed,
// over the v13 board — still declares v13: every read refuses it, naming the
// upgrade, where a board raised first read its unconverted epics as epics in
// no lane (t-2jx4). One more `upgrade --yes` must end on the bytes of an
// upgrade that was never interrupted.
func TestUpgradeFinishesAnUpgradeKilledPartWay(t *testing.T) {
	v13 := boardFiles(t, boardV13Dir)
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
	whole, wholeStore := plant(v13)
	if _, err := whole.Upgrade(true); err != nil {
		t.Fatal(err)
	}
	clean := boardFiles(t, wholeStore)

	// The order writeUpgrade lands its files in: the tasks, the epics, the
	// version.
	var order []string
	for _, dir := range []string{"tasks/", "epics/"} {
		var names []string
		for n := range v13 {
			if strings.HasPrefix(n, dir) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		order = append(order, names...)
	}
	order = append(order, "meta.json")
	for landed := 0; landed <= len(order); landed++ {
		files := map[string][]byte{}
		for name, data := range v13 {
			files[name] = data
		}
		for _, name := range order[:landed] {
			files[name] = clean[name]
		}
		a, store := plant(files)

		unfinished := landed < len(order)
		if _, err := a.Store.LoadEpics(); unfinished && (core.AsError(err) == nil || core.AsError(err).Kind != core.KindSchemaUpgradeRequired) {
			t.Errorf("killed after %d file(s): a read = %v, want schema-upgrade-required", landed, err)
		}
		rep, err := a.Upgrade(false)
		if err != nil || rep.Pending != unfinished || (len(rep.Stores) == 1) != unfinished {
			t.Fatalf("killed after %d file(s): preview = %+v (%v), want pending %v", landed, rep, err, unfinished)
		}
		if unfinished && rep.Stores[0].From != core.SchemaVersion-1 {
			t.Errorf("killed after %d file(s): the store is listed from v%d, want v%d", landed, rep.Stores[0].From, core.SchemaVersion-1)
		}
		if rep, err = a.Upgrade(true); err != nil || rep.Applied != unfinished {
			t.Fatalf("killed after %d file(s): the run after = %+v (%v)", landed, rep, err)
		}
		wantSameStore(t, "the run after a kill", boardFiles(t, store), clean)
		if rep, err := a.Upgrade(true); err != nil || len(rep.Stores) != 0 {
			t.Errorf("killed after %d file(s): a third run = %+v (%v), want a clean no-op", landed, rep, err)
		}
	}
}

// The order above, asked of a real run: an upgrade killed just before each of
// its files, with the board lock held (a Save of several shards is then
// recorded, and the next writer puts them back) and without it. After every
// kill the board still declares v13, so a read refuses it and names the
// upgrade, and the next `upgrade --yes` ends on the bytes of one that was
// never interrupted.
func TestAKilledUpgradeLeavesTheBoardDeclaringItsOlderLayout(t *testing.T) {
	plant := func() string {
		t.Helper()
		dir := t.TempDir()
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
		for name, data := range boardFiles(t, boardV13Dir) {
			p := filepath.Join(dir, DirName, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	upgrade := func(a *App) error { _, err := a.Upgrade(true); return err }
	whole := plant()
	if _, _, err := asProcess(t, whole, nil, upgrade); err != nil {
		t.Fatal(err)
	}
	clean := boardFiles(t, filepath.Join(whole, DirName))

	for _, locked := range []bool{true, false} {
		for n := 1; ; n++ {
			dir := plant()
			kill := beforeFile(n, func() error { panic(killedWrite{}) })
			var killed bool
			if locked {
				killed, _, _ = asProcess(t, dir, kill, upgrade)
			} else {
				func() {
					defer func() {
						if r := recover(); r != nil {
							if _, ok := r.(killedWrite); !ok {
								panic(r)
							}
							killed = true
						}
					}()
					a := openFixed(t, dir)
					a.Store.(*fsstore.Store).CutWrites(kill)
					_ = upgrade(a)
				}()
			}
			if !killed {
				if n == 1 {
					t.Fatal("the upgrade wrote no file")
				}
				break
			}
			_, err := openFixed(t, dir).Store.LoadEpics()
			if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSchemaUpgradeRequired {
				t.Errorf("locked %v, killed before file %d: a read = %v, want schema-upgrade-required", locked, n, err)
			}
			if _, _, err := asProcess(t, dir, nil, upgrade); err != nil {
				t.Fatalf("locked %v, killed before file %d: the run after = %v", locked, n, err)
			}
			wantSameStore(t, "the run after a kill", boardFiles(t, filepath.Join(dir, DirName)), clean)
		}
	}
}
