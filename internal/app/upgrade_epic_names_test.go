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

// The upgrade writes every epic to the path its id names, so a shard under
// another name was written over the epic it was copied from: that epic was gone
// from the board at exit 0, with the preview silent. Such a shard is refused
// before the first write, in the preview as with --yes, and the refusal names
// each file and the id it holds.
func TestUpgradeRefusesAnEpicShardNotNamedForItsID(t *testing.T) {
	cases := []struct {
		name    string
		meta    string
		shards  map[string]string
		subject string
		want    []string
	}{
		{"a copy that kept its id", v13MetaJSON, map[string]string{
			"epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"epics/e-0009.json": v13EpicShard("e-0001", "second"),
		}, "e-0009", []string{"epics/e-0009.json (id e-0001)"}},
		{"no id", v13MetaJSON, map[string]string{
			"epics/e-0001.json": v13EpicShard("", "first"),
		}, "e-0001", []string{"epics/e-0001.json (no id)"}},
		{"no id and no name", v13MetaJSON, map[string]string{
			"epics/.json": v13EpicShard("", "first"),
		}, "", []string{"epics/.json (no id)"}},
		{"another name, the id held once", v13MetaJSON, map[string]string{
			"epics/e-0009.json": v13EpicShard("e-0001", "first"),
		}, "e-0009", []string{"epics/e-0009.json (id e-0001)"}},
		{"several", v13MetaJSON, map[string]string{
			"epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"epics/e-0008.json": v13EpicShard("e-0001", "second"),
			"epics/e-0009.json": v13EpicShard("", "third"),
		}, "e-0008", []string{"epics/e-0008.json (id e-0001), epics/e-0009.json (no id)"}},
		{"in the archive", v13MetaJSON, map[string]string{
			"archive/meta.json":         v13MetaJSON,
			"archive/epics/e-0001.json": v13EpicShard("e-0001", "first"),
			"archive/epics/e-0009.json": v13EpicShard("e-0001", "second"),
		}, "e-0009", []string{": archive/epics/e-0009.json (id e-0001)"}},
		// A v13 copy that git brought to a board already on this layout.
		{"on a board that declares this layout", string(metaAt(core.SchemaVersion)), map[string]string{
			"epics/e-0009.json": v13EpicShard("e-0001", "second"),
		}, "e-0009", []string{"epics/e-0009.json (id e-0001)"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newFSApp(t)
			writeStoreFile(t, a.Dir, "meta.json", c.meta)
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
				for _, w := range append(c.want, "nothing was written") {
					if !strings.Contains(fe.Msg, w) {
						t.Errorf("apply=%t: the refusal does not say %q: %s", apply, w, fe.Msg)
					}
				}
				wantSameStore(t, "after the refusal", storeFiles(t, a.Dir), before)
			}
		})
	}

	// With nothing to convert no epic is written, so the misnamed shard stops
	// nothing: the run is the no-op it is on any current board.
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
