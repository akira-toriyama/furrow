package app

import (
	"fmt"
	"slices"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `furrow tidy` — the mechanized tidy pass (preview unless --yes), for the two
// prunes a hand-tidy kept performing and no command could: dead bookkeeping
// whose DETECTION is deterministic and whose REMOVAL changes no task's
// meaning. Everything judgment-shaped (retiring anchors, retitling, deciding
// what a parked dep should become) deliberately stays lint/revisit's to REPORT
// and the human's to do — tidy applies only what is safe to apply blind.
//
// Two classes, each behind its own selector because each is a policy decision:
//
//   - done-deps: dep edges from OPEN tasks to done-LANE tasks. Satisfied edges
//     gate nothing (`next` already treats them met) and only accrete — but a
//     board may keep them as HISTORY on purpose (this repo's own board wires
//     epic slices as deps and reads closed edges as a record), so pruning is
//     per-run opt-in (--done-deps), never config, never default. The hot store
//     alone: archive/ holds done tasks only (lint's archived-not-done).
//   - unknown-keys: the extras the passthrough parks (task, epic, and repo
//     shards, plus meta.json) in EVERY store of the board — the hot one and
//     archive/, which upgrade sweeps too. Preserving them is the store's
//     invariant; DROPPING them is legitimately a human's call — upgrade
//     carries them through, lint nags unknown-shard-key — and this is the tool
//     that call was missing: the only alternative was hand-editing a
//     machine-written shard, which the store contract forbids. A sweep that
//     stopped at the hot store left an archived shard's key with that
//     alternative alone (t-c6nn). The preview lists every (record, keys) pair;
//     --unknown-keys is the operator accepting that a key a NEWER binary wrote
//     (the passthrough's other cause) is dropped with the junk.
//
// The apply deliberately does NOT stamp `updated`: both prunes are positional
// bookkeeping in the respace sense — no content, estimate, lane, or
// promise changed — and a tidy that touched 30 tasks' clocks would reset
// `is:stale`, revisit's stale, and `-q updated:` across the board, making the
// staleness signals lie in bulk. The board repo's git history is the record of
// what a tidy removed.
type TidyOpts struct {
	// DoneDeps / UnknownKeys select the classes to report (and, with Apply, to
	// prune). The CLI defaults both ON for a bare preview and requires an
	// explicit selector beside --yes.
	DoneDeps    bool
	UnknownKeys bool
	Apply       bool
}

// TidyDoneDep is one open task whose dep set carries satisfied (done-lane)
// edges — the edges themselves, so the preview is the exact diff.
type TidyDoneDep struct {
	ID   string   `json:"id"`
	Deps []string `json:"deps"`
}

// TidyUnknownKeys is one record carrying parked unknown keys: the entity id (a
// task id, an epic id, an owner/repo, or meta.json's — "meta" for the board's,
// "archive" for its archive store's, lint's naming), the file those keys live
// in relative to the board directory (an `archive/` prefix is the archive
// store), and the keys — the same blame lint's unknown-shard-key assigns.
type TidyUnknownKeys struct {
	ID   string   `json:"id"`
	File string   `json:"file"`
	Keys []string `json:"keys"`
}

// TidyReport is what `furrow tidy` emits — preview and apply share the shape,
// upgrade-style: DryRun says the run had no --yes, Pending that the selected
// classes found something this run did not prune (re-run with --yes), Applied
// that --yes made it real. Pending and Applied both false is a board with
// nothing to tidy. Both lists are always there, [] when the class found nothing
// or was not selected.
type TidyReport struct {
	DryRun      bool              `json:"dry_run"`
	Applied     bool              `json:"applied"`
	Pending     bool              `json:"pending"`
	DoneDeps    []TidyDoneDep     `json:"done_deps"`
	UnknownKeys []TidyUnknownKeys `json:"unknown_keys"`
}

// Tidy computes (and with o.Apply, performs) the selected prunes. The apply is
// per-shard atomic and idempotent — a re-run after any interruption finds only
// what is still there — and an apply on a clean board writes nothing.
func (a *App) Tidy(o TidyOpts) (*TidyReport, error) {
	idx, err := a.load() // canonical order: the report lists rows as ls does
	if err != nil {
		return nil, err
	}

	rep := &TidyReport{DryRun: !o.Apply, DoneDeps: []TidyDoneDep{}, UnknownKeys: []TidyUnknownKeys{}}
	doneIDs := a.doneSet(idx)

	if o.DoneDeps {
		for i := range idx.Tasks {
			t := &idx.Tasks[i]
			if t.Closed != nil || t.Lane == a.Cfg.DoneLane {
				continue // a finished task's edges are pure history already
			}
			var dead []string
			for _, dep := range t.Deps {
				if doneIDs[dep] {
					dead = append(dead, dep)
				}
			}
			if len(dead) > 0 {
				rep.DoneDeps = append(rep.DoneDeps, TidyDoneDep{ID: t.ID, Deps: dead})
			}
		}
	}

	var stores []*tidyStore
	if o.UnknownKeys {
		if stores, err = a.tidyStores(idx); err != nil {
			return nil, err
		}
		if err := refuseOutdatedShards(stores); err != nil {
			return nil, err
		}
		if err := refuseEpicIDs(stores); err != nil {
			return nil, err
		}
		for _, s := range stores {
			rep.UnknownKeys = append(rep.UnknownKeys, s.rows...)
		}
	}

	rep.Pending = len(rep.DoneDeps) > 0 || len(rep.UnknownKeys) > 0
	if !rep.Pending {
		return rep, nil
	}
	if len(stores) > 0 && len(rep.DoneDeps) > 0 {
		stores[0].reindex = true // the hot store's one index save lands the dep prune
	}

	// A refusal has to be total (raiseMoveRefusals' rule), and the preview's as
	// well: every one the writes below would raise is raised HERE — the worktree
	// copy's, each written store's gate, and Save's duplicate-id check where the
	// index is rewritten — or archive/'s would fail the run after the hot prune
	// landed.
	if len(stores) == 0 { // --done-deps alone
		if err := a.refuseUnwritable(idx, nil, nil); err != nil {
			return nil, err
		}
	} else if err := a.refuseInCopy("write"); err != nil {
		return nil, err
	}
	for _, s := range stores {
		if len(s.rows) == 0 && !s.reindex {
			continue
		}
		if err := s.store.Writable(); err != nil {
			return nil, err
		}
		if !s.reindex {
			continue
		}
		if err := core.CheckUniqueIDs(s.idx); err != nil {
			if s.dir != "" {
				err = inArchiveStore(err)
			}
			return nil, err
		}
	}
	if !o.Apply {
		return rep, nil
	}

	// Apply. One pass over the in-memory records, then each store's own write
	// paths — Save and SaveEpic rewrite only the shards whose bytes
	// changed, and NOTHING here touches `updated` (see the type comment).
	prunedDeps := make(map[string]bool, len(rep.DoneDeps))
	for _, d := range rep.DoneDeps {
		prunedDeps[d.ID] = true
	}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if prunedDeps[t.ID] {
			kept := t.Deps[:0]
			for _, dep := range t.Deps {
				if !doneIDs[dep] {
					kept = append(kept, dep)
				}
			}
			t.Deps = kept
		}
	}
	if len(stores) == 0 { // --done-deps alone
		if err := a.saveIndex(idx); err != nil {
			return nil, err
		}
	}
	for _, s := range stores {
		if err := s.pruneUnknownKeys(); err != nil {
			return nil, err
		}
	}
	rep.Applied, rep.Pending = true, false
	return rep, nil
}

// refuseOutdatedShards stops the unknown-key sweep, preview and apply alike,
// on a board that holds a shard in the previous layout's shape (lint's
// shard-outdated). The sweep cannot tell that shard's keys from unknown ones
// — they are parked the same way — and pruning them deletes what they hold
// with nothing left to convert it from. Refusing the whole
// class rather than skipping those records keeps the preview and the apply
// one answer, with the command that clears it.
func refuseOutdatedShards(stores []*tidyStore) error {
	var files []string
	for _, s := range stores {
		for i := range s.idx.Tasks {
			if len(s.idx.Tasks[i].V13Keys()) > 0 {
				files = append(files, s.dir+core.TaskPath(s.idx.Tasks[i].ID))
			}
		}
		for i := range s.epics {
			if len(s.epics[i].V13Keys()) > 0 {
				files = append(files, s.dir+core.EpicPath(s.epics[i].ID))
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	named := files[0]
	if len(files) > 1 {
		named = fmt.Sprintf("%s and %d more", files[0], len(files)-1)
	}
	return core.UpgradeUnfinished(fmt.Sprintf("%d shard(s) are still in an older layout's shape (%s): the keys they carry from that layout are not unknown keys, and pruning them would delete what they hold for good — nothing was changed; run `furrow upgrade --yes` to convert them, then tidy again",
		len(files), named))
}

// refuseEpicIDs stops the unknown-key sweep, preview and apply alike, on a
// store that has an epic to prune and an epic id that every write of an epic
// to it refuses (epicIDs) — the epics' half of the tasks' CheckUniqueIDs
// above. A hand copy that kept its id is one: the prune writes each epic under
// its id, so the copy went over the epic it was copied from at exit 0
// (t-ayx8), and the preview had named that epic's file for the copy's keys.
func refuseEpicIDs(stores []*tidyStore) error {
	for _, s := range stores {
		if !slices.ContainsFunc(s.epics, func(e core.Epic) bool { return len(e.ExtraKeys()) > 0 }) {
			continue
		}
		if err := epicIDs(s.store, s.dir != ""); err != nil {
			return err
		}
	}
	return nil
}

// tidyStore is one store of the board as the unknown-key sweep reads it: its
// records, loaded once for both the report and the apply, and the rows found
// in them. The stores differ only in where they sit and how they are written —
// the hot store's index and epic writes go through saveIndex/saveEpic (the
// write-lint snapshots every mutation rides), archive/'s straight to the
// store, as archiveMove writes it.
type tidyStore struct {
	store Store
	// dir is the store's place under the board directory ("" or "archive/").
	dir       string
	saveIndex func(*core.Index) error
	saveEpic  func(*core.Epic) error
	idx       *core.Index
	epics     []core.Epic
	rows      []TidyUnknownKeys
	// reindex says the apply must save idx: a task shard carries a parked key,
	// or (hot store only) the dep prune changed one.
	reindex bool
}

// tidyStores returns the hot store over the index Tidy already loaded, then
// archive/ — absent for an app with no directory. A board that never archived
// reads as an empty archive (archiveLoad's contract): no rows, never written.
func (a *App) tidyStores(idx *core.Index) ([]*tidyStore, error) {
	hot, err := loadTidyStore(a.Store, idx, "", "meta", a.saveIndex, a.saveEpic)
	if err != nil {
		return nil, err
	}
	if a.Dir == "" {
		return []*tidyStore{hot}, nil
	}
	arc, arcIdx, err := a.archiveLoad()
	if err != nil {
		return nil, err
	}
	archived, err := loadTidyStore(arc, arcIdx, "archive/", "archive", arc.Save, arc.SaveEpic)
	if err != nil {
		return nil, inArchive(err)
	}
	return []*tidyStore{hot, archived}, nil
}

// loadTidyStore reads one store's epics and meta.json beside its index, and
// lists every record carrying parked keys: tasks in the index's order, then
// epics, meta. dir is the store's place under the board
// directory, prefixed to each row's File; metaID is the id meta.json's row
// carries.
func loadTidyStore(s Store, idx *core.Index, dir, metaID string, saveIndex func(*core.Index) error, saveEpic func(*core.Epic) error) (*tidyStore, error) {
	epics, err := s.LoadEpics()
	if err != nil {
		return nil, err
	}
	meta, err := s.LoadMeta()
	if err != nil {
		return nil, err
	}
	ts := &tidyStore{store: s, dir: dir, saveIndex: saveIndex, saveEpic: saveEpic, idx: idx, epics: epics}
	row := func(id, file string, keys []string) bool {
		if len(keys) == 0 {
			return false
		}
		ts.rows = append(ts.rows, TidyUnknownKeys{ID: id, File: dir + file, Keys: keys})
		return true
	}
	for i := range idx.Tasks {
		if row(idx.Tasks[i].ID, core.TaskPath(idx.Tasks[i].ID), idx.Tasks[i].ExtraKeys()) {
			ts.reindex = true
		}
	}
	for i := range epics {
		row(epics[i].ID, core.EpicPath(epics[i].ID), epics[i].ExtraKeys())
	}
	row(metaID, "meta.json", meta.ExtraKeys())
	return ts, nil
}

// pruneUnknownKeys drops every parked key in the store and writes back only
// what changed: the index when reindex says so (Save then rewrites only the
// shards whose bytes changed), each epic that carried a key, and meta.json (PruneMetaExtras writes nothing for a clean one). A store with
// nothing to prune writes nothing — not even a no-op Save, which would meet
// its write gate, stamp a not-yet-existing archive/ into being, and respell
// its misnamed shards.
func (s *tidyStore) pruneUnknownKeys() error {
	if s.reindex {
		for i := range s.idx.Tasks {
			s.idx.Tasks[i].ClearExtras()
		}
		if err := s.saveIndex(s.idx); err != nil {
			return err
		}
	}
	for i := range s.epics {
		if len(s.epics[i].ClearExtras()) == 0 {
			continue
		}
		if err := s.saveEpic(&s.epics[i]); err != nil {
			return err
		}
	}
	_, err := s.store.PruneMetaExtras()
	return err
}
