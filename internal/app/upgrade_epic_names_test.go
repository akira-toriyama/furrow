package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// v13EpicShard is an epic shard a v13 furrow wrote; an empty id leaves the key
// out.
func v13EpicShard(id, title string) string {
	if id != "" {
		id = `"id": "` + id + `", `
	}
	return `{` + id + `"title": "` + title + `", "goal": "goal of ` + title + `", "active": false, "standing": false, "pinned": false, "repos": [], "deps": [], "labels": [], "closed": null, "created": "2026-07-16T08:36:29Z", "updated": "2026-07-16T08:36:29Z"}` + "\n"
}

// The upgrade writes every epic to the path its id names, so a copy of a shard
// under another name was written over the epic it was copied from: that epic
// was gone from the board at exit 0, with the preview silent. An id every
// write refuses — held twice, none, one that names a path — is refused before
// the first write, in the preview as with --yes, and the refusal names the id
// or each file. An id held twice names the copy to remove, or the other epic
// to give an id of its own, and no `furrow lint`, which refuses the board
// until it is upgraded (t-knwc).
func TestUpgradeRefusesAnEpicIDEveryWriteRefuses(t *testing.T) {
	cases := []struct {
		name    string
		shards  map[string]string
		subject string
		want    string
	}{
		{"a copy that kept its id", map[string]string{
			"epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"epics/e-0009.json": v13EpicShard("e-0001", "first"),
		}, "e-0001", "duplicate epic id e-0001 in epics/e-0001.json and epics/e-0009.json (id e-0001) — a save keeps one shard per id and DELETES the rest, so nothing was written; repair by hand: remove epics/e-0009.json, a copy of the shard kept"},
		// Another epic, which removing the file would lose (t-2jx4).
		{"another epic under the id", map[string]string{
			"epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"epics/e-0009.json": v13EpicShard("e-0001", "second"),
		}, "e-0001", "repair by hand: write the id \"e-0009\" (its file's name) in epics/e-0009.json: it holds another epic, which removing the file would lose"},
		{"no id", map[string]string{
			"epics/e-0001.json": v13EpicShard("", "first"),
		}, "e-0001", "epic shard with no id: epics/e-0001.json"},
		{"no id and no name", map[string]string{
			"epics/.json": v13EpicShard("", "first"),
		}, "", "epic shard with no id: epics/.json"},
		{"an id that names a path", map[string]string{
			"epics/e-0001.json": v13EpicShard("../escaped", "first"),
		}, "e-0001", "epic shard whose id names a path: epics/e-0001.json (id ../escaped)"},
		{"several", map[string]string{
			"epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"epics/e-0008.json": v13EpicShard("e-0001", "second"),
			"epics/e-0009.json": v13EpicShard("", "third"),
		}, "e-0009", "epic shard with no id: epics/e-0009.json"},
		{"in the archive", map[string]string{
			"archive/meta.json":         v13MetaJSON,
			"archive/epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"archive/epics/e-0009.json": v13EpicShard("e-0001", "second"),
		}, "e-0001", "archive store: duplicate epic id e-0001 in epics/e-0001.json and epics/e-0009.json (id e-0001) — "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newFSApp(t)
			writeStoreFile(t, a.Dir, "meta.json", v13MetaJSON)
			for rel, data := range c.shards {
				writeStoreFile(t, a.Dir, rel, data)
			}
			before := storeFiles(t, a.Dir)
			for _, apply := range []bool{false, true} {
				_, err := a.Upgrade(apply)
				fe := core.AsError(err)
				if fe == nil || fe.Kind != core.KindValidation || fe.Code != core.CodeValidation || fe.Subject != c.subject {
					t.Fatalf("apply=%t: upgrade = %+v, want validation, exit 2, about %q", apply, err, c.subject)
				}
				for _, w := range []string{c.want, "nothing was written"} {
					if !strings.Contains(fe.Msg, w) {
						t.Errorf("apply=%t: the refusal does not say %q: %s", apply, w, fe.Msg)
					}
				}
				if strings.Contains(c.want, "duplicate") && strings.Contains(fe.Msg, "furrow lint") {
					t.Errorf("apply=%t: the refusal points at lint, which refuses this board: %s", apply, fe.Msg)
				}
				wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)
			}
		})
	}

	// With nothing to convert no epic is written, so the copy stops nothing:
	// the run is the no-op it is on any current board.
	t.Run("not asked of a current board", func(t *testing.T) {
		a := newFSApp(t)
		id := mustEpic(t, a, "an epic", EpicAddOpts{})
		b, err := os.ReadFile(filepath.Join(a.Dir, core.EpicPath(id)))
		if err != nil {
			t.Fatal(err)
		}
		writeStoreFile(t, a.Dir, "epics/e-0009.json", string(b))
		before := storeFiles(t, a.Dir)
		rep, err := a.Upgrade(true)
		if err != nil || rep.Applied || rep.Pending {
			t.Fatalf("upgrade = %+v, %v; want the no-op of a current board", rep, err)
		}
		wantSameStore(t, "after the no-op", storeFiles(t, a.Dir), before)
	})
}

// A shard under another name whose id is held once is converted and filed
// under its id, as the upgrade does with a task's (t-z4b1) — also a v13 copy
// that git brought to a board already on this layout. The preview writes
// nothing.
func TestUpgradeFilesAMisnamedEpicShardUnderItsID(t *testing.T) {
	for _, c := range []struct{ name, meta string }{
		{"an older board", v13MetaJSON},
		{"on a board that declares this layout", string(metaAt(core.SchemaVersion))},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newFSApp(t)
			writeStoreFile(t, a.Dir, "meta.json", c.meta)
			writeStoreFile(t, a.Dir, "epics/e-0009.json", v13EpicShard("e-0001", "first"))
			before := storeFiles(t, a.Dir)
			if _, err := a.Upgrade(false); err != nil {
				t.Fatal(err)
			}
			wantSameStore(t, "after the preview", storeFiles(t, a.Dir), before)
			if _, err := openBoard(t, a.Dir).Upgrade(true); err != nil {
				t.Fatal(err)
			}
			after := storeFiles(t, a.Dir)
			if _, ok := after["epics/e-0009.json"]; ok {
				t.Error("epics/e-0009.json is still there")
			}
			e, ok, err := openBoard(t, a.Dir).Store.LoadEpic("e-0001")
			if err != nil || !ok || e.Title != "first" || e.Lane == "" {
				t.Fatalf("LoadEpic(e-0001) = %+v, %v, %v; want the epic converted under its id", e, ok, err)
			}
		})
	}
}

// A refusal about the archive says so in a form that reads: a shard that does
// not parse by its path under archive/ (it was given the path a hot shard would
// have, where there is no such file), and a duplicate task id, which names no
// path, by the store.
func TestUpgradeNamesTheArchiveInItsRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, arc, id string)
		lead  func(id string) string
	}{
		{"a task shard that does not parse",
			func(t *testing.T, arc, id string) { writeStoreFile(t, arc, core.TaskPath(id), "{\n") },
			func(id string) string { return "archive/" + core.TaskPath(id) + ": task shard is not valid JSON: " }},
		{"a task id held twice",
			func(t *testing.T, arc, id string) { copyShard(t, arc, id, "t-zzzzz") },
			func(id string) string { return "archive store: duplicate task id " + id + " " }},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newMoveBoard(t)
			arc := filepath.Join(b.a.Dir, "archive")
			outdate(t, b.a.Dir)
			outdate(t, arc)
			c.spoil(t, arc, b.archived)
			before := storeFiles(t, b.a.Dir)
			for _, apply := range []bool{false, true} {
				_, err := b.a.Upgrade(apply)
				fe := core.AsError(err)
				if fe == nil || fe.Kind != core.KindValidation || fe.Subject != b.archived || !strings.HasPrefix(fe.Msg, c.lead(b.archived)) {
					t.Errorf("apply=%t: upgrade = %+v; want validation about %s, opening %q", apply, err, b.archived, c.lead(b.archived))
				}
				wantSameStore(t, "after the refusal", storeFiles(t, b.a.Dir), before)
			}
		})
	}
}
