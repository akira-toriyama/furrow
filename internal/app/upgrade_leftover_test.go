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

// An upgrade killed outright cannot put the version back: it leaves meta.json
// raised over whatever shards it had not reached. Each state below is one a
// kill leaves — the converted files that had landed, over the v13 board — and
// one more `upgrade --yes` must end on the bytes of an upgrade that was never
// interrupted.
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

	// The order writeUpgrade lands its files in: the version, the tasks, the
	// epics.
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
	for landed := 0; landed <= len(order); landed++ {
		files := map[string][]byte{}
		for name, data := range v13 {
			files[name] = data
		}
		files["meta.json"] = clean["meta.json"]
		for _, name := range order[:landed] {
			files[name] = clean[name]
		}
		a, store := plant(files)

		if _, err := a.Upgrade(true); err != nil {
			t.Fatalf("killed after %d shard(s): the run after: %v", landed, err)
		}
		wantSameStore(t, "the run after a kill", boardFiles(t, store), clean)
		if rep, err := a.Upgrade(true); err != nil || len(rep.Stores) != 0 {
			t.Errorf("killed after %d shard(s): a third run = %+v (%v), want a clean no-op", landed, rep, err)
		}
	}
}
