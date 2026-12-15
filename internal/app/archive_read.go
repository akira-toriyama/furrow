package app

import (
	"fmt"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/store/fsstore"
)

// archiveStore opens the sibling .furrow/archive/ store — the full sharded
// fsstore that Archive writes retired tasks into. It backs the archived-read
// paths (show/ls --archived, the not-found archived hint). A non-file-backed app
// (an in-memory test store) has no archive on disk, which is a usage error:
// asking to read the archive of a store that can't have one.
func (a *App) archiveStore() (*fsstore.Store, error) {
	if a.Dir == "" {
		return nil, core.Validationf("", "no archive: this store is not file-backed")
	}
	arc := fsstore.New(filepath.Join(a.Dir, "archive"), a.Cfg.Lanes, a.Cfg.IDPrefix, a.Cfg.EpicIDPrefix, a.Cfg.IDWidth)
	if a.CopyOf != "" {
		arc.RefuseWrites(worktreeCopyErr("write", a.Dir, a.CopyOf))
	}
	return arc, nil
}

// isRetiredID reports whether archive/ holds a task shard named id — the
// mint's one archive read, a stat per draw rather than a parse, so a corrupt
// shard, a newer layout, or an archive/ that is not a directory cannot stop an
// add (lint and the moves report that store; an add never needed to read it).
// An archive/ the process may not search (stat through) still fails every
// mint (fsstore.HasTaskShard): an add, a batch, an import, and the close of a
// repeating task, which mints its successor before it writes anything. An
// in-memory app has no archive, so nothing is retired there.
func (a *App) isRetiredID(id string) (bool, error) {
	if a.Dir == "" {
		return false, nil
	}
	arc, err := a.archiveStore()
	if err != nil {
		return false, err
	}
	retired, err := arc.HasTaskShard(id)
	if err != nil { // the drawn id is a discarded candidate, so the failure's subject is the store
		return false, core.Internalf("archive", "cannot check archive/ for retired ids, so no new id was minted: %v", err)
	}
	return retired, nil
}

// archiveLoad is the ONE path that reads the archive index: open the sibling
// store, load it, canonicalize it and settle its claims like the hot index
// (core.Canonicalize, settleClaims), so every archived read — ls/show/search --archived, the retired-id probes,
// Archive and Unarchive themselves — renders and resolves from the same normal
// form. Three of the six load sites used to canonicalize on their own and the
// other three not at all (t-bt89). A missing archive dir loads as an empty
// index (fsstore.Load), so a never-archived board is a clean empty result.
func (a *App) archiveLoad() (*fsstore.Store, *core.Index, error) {
	arc, err := a.archiveStore()
	if err != nil {
		return nil, nil, err
	}
	idx, err := arc.Load()
	if err != nil {
		return nil, nil, inArchive(err)
	}
	core.Canonicalize(idx, a.Cfg.Lanes)
	a.settleClaims(idx)
	return arc, idx, nil
}

// inArchive names the archive store in a layout refusal. The store's own
// message says "board is schema vN" for either store, and an archive that fell
// behind a current board read as the whole board being refused (t-rns9).
// `furrow upgrade` raises both, so the remedy the message names is right as
// it stands. Any other error is returned as it is.
func inArchive(err error) error {
	ce := core.AsError(err)
	if ce == nil {
		return err
	}
	switch ce.Kind {
	case core.KindSchemaUpgradeRequired, core.KindSchemaTooOld, core.KindSchemaTooNew:
		return ce.WithPrefixf("archive store: ")
	}
	return err
}

// listIndex picks List's source index: the archive store when o.Archived, else
// the hot index. Both are canonicalized the same way so display order matches.
// A missing archive dir loads as an empty index (fsstore.Load), so `ls
// --archived` on a never-archived board is a clean empty result.
func (a *App) listIndex(o QueryOpts) (*core.Index, error) {
	if !o.Archived {
		return a.load()
	}
	_, idx, err := a.archiveLoad()
	return idx, err
}

// GetBatchArchived is GetBatch against the archive store — the read side of
// `show --archived`. A missing archive dir loads as an empty index, so an id
// that was never archived simply comes back in missing.
//
// The derived facts come from the ARCHIVE SNAPSHOT ALONE, which is what makes
// this read agree with `ls --archived` (a.listIndex makes the same choice). The
// tempting alternative — resolve dep edges across both stores so an edge from
// retired work into live work renders its real lane instead of `[?]` — was
// built and measured, and it split the board's answer in two: with an archived
// task whose only dep was done and still hot, `ls --archived` reported
// blocked_by [that dep] while `show --archived` reported [], and the human
// block printed `deps: 1/1 done` where the archive alone says 0/1. Two reads
// disagreeing about one task is the defect this whole change exists to close,
// so the union is refused and `[?]` is accepted: it is the honest answer for a
// snapshot read, and it matches the live `show`, which will not resolve an
// archived id either (exit 1, not found).
func (a *App) GetBatchArchived(ids []string, withBody bool) ([]ShowItem, []string, error) {
	arc, idx, err := a.archiveLoad()
	if err != nil {
		return nil, nil, err
	}
	items, missing, err := a.getBatchFrom(idx, nil, arc.LoadBody, ids, withBody)
	if err != nil {
		return nil, nil, err
	}
	// The epic title DOES cross the line (fillHandedOnTo's pointer is the only
	// other fact that does), and for a reason
	// the deps do not share: epics are never archived, so the live epic store is
	// not "the other snapshot" — it is the only store an epic has ever lived in,
	// and no listing read renders an epic title to disagree with. Read at most
	// once, and only when something in the batch is actually filed.
	var epics []core.Epic
	loaded := false
	for i := range items {
		if items[i].Task.Epic == "" {
			continue
		}
		if !loaded {
			// Best effort, exactly as the hot read's task branch is: an
			// unreadable epic store must not turn a retired task's read into an
			// error, and a nil ref falls back to the bare id.
			epics, _ = a.Store.LoadEpics()
			loaded = true
		}
		items[i].EpicRef = epicRefFor(epics, items[i].Task.Epic)
	}
	if withBody {
		a.fillHandedOnTo(items, &seriesPool{idx: idx, loadBody: arc.LoadBody, doneIDs: a.doneSet(idx)})
	}
	return items, missing, nil
}

// ShowArchived is the read behind `furrow show <id> --archived`: ONE task, from
// the archive alone (GetBatchArchived's snapshot rule). The archive holds tasks
// only, so a ref that names an epic is refused as bad usage rather than reported
// missing — the epic may well exist, and a caller branching on not-found would
// conclude it is gone.
func (a *App) ShowArchived(id string, withBody bool) (ShowItem, error) {
	items, _, err := a.GetBatchArchived([]string{id}, withBody)
	if err != nil {
		return ShowItem{}, err
	}
	if len(items) == 0 {
		if epic, rerr := a.RefTargetsEpic(id); rerr == nil && epic {
			return ShowItem{}, core.Validationf(id, "%s is an epic — --archived reads the task archive, and epics are never archived (drop the flag to read it)", id)
		}
		// The mirror of the plain read's archive hint: a live task is a
		// different situation from a typo. Best effort, as that probe is.
		e := core.NotFound(id)
		e.Msg = fmt.Sprintf("%s is not in the archive", id)
		if idx, lerr := a.load(); lerr == nil && idx.Has(id) {
			e.Msg += fmt.Sprintf(" (it is a live task — read it with `furrow show %s`)", id)
		}
		return ShowItem{}, e
	}
	return items[0], nil
}

// fillHandedOnTo names each archived item's successor: from the archive when
// it holds it, else from the HOT store — the second fact that crosses the
// line, on the epic title's own grounds. No listing read renders the pointer,
// so no two reads can disagree about it; and a series runs out of the archive
// toward the hot store, never back: archive/ takes done tasks only, so the
// open occurrence is never in it, and the age sweep retires a predecessor no
// later than its successor (its closed is the successor's created). Stopping
// at the archive's edge would end every retired chain one step short of the
// task that is still running.
//
// "Never back" is the age sweep's rule, not the archive's: `archive <id>`
// takes explicit ids and can put a successor in the archive ahead of its
// predecessor, which is the one combination the hot read does not name
// (ShowBatch).
//
// The hot index is loaded at most once per batch, and only when some item's
// successor is not in the archive; each pool reads a candidate body at most
// once per batch (seriesPool.previous). Best effort, as the epic title is: an
// unreadable hot store must not turn a retired task's read into an error.
func (a *App) fillHandedOnTo(items []ShowItem, archive *seriesPool) {
	var hot *seriesPool
	tried := false
	for i := range items {
		t := &items[i].Task
		if t.Closed == nil {
			continue
		}
		if items[i].HandedOnTo = a.handedOnTo(t, archive); items[i].HandedOnTo != nil {
			continue
		}
		if !tried {
			tried = true
			if idx, err := a.load(); err == nil {
				hot = &seriesPool{idx: idx, loadBody: a.Store.LoadBody, doneIDs: a.doneSet(idx)}
			}
		}
		if hot != nil {
			items[i].HandedOnTo = a.handedOnTo(t, hot)
		}
	}
}

// notFoundTask builds the single-id task not-found error, enriched when the id
// is actually ARCHIVED: a retired task is a different situation from a typo,
// and until t-yszb every mutator returned the bare miss while only `show` knew
// to mention the archive. Best-effort probe (ArchivedContains' contract): no
// archive, no enrichment — never a different error.
func (a *App) notFoundTask(id string) *core.Error {
	e := core.NotFound(id)
	if arch := a.ArchivedContains([]string{id}); len(arch) > 0 {
		e.Msg += fmt.Sprintf(" (it is archived — restore it with `furrow unarchive %s`, or read it with `furrow show %s --archived`)", id, id)
		e.Details = map[string]any{"archived": arch}
	}
	return e
}

// batchMissingErr is the batch mutators' all-or-nothing not-found shape
// (details.missing, the show batch contract) with the same archived
// enrichment: the archived subset of the misses rides in details.archived and
// the message counts it. total is the whole (deduped) batch size; verb is the
// past participle the message reports ("moved", "set").
func (a *App) batchMissingErr(missing []string, total int, verb string) *core.Error {
	details := map[string]any{"missing": missing}
	msg := fmt.Sprintf("%d of %d ids not found — nothing was %s", len(missing), total, verb)
	if arch := a.ArchivedContains(missing); len(arch) > 0 {
		details["archived"] = arch
		msg += fmt.Sprintf(" (%d archived — restore with `furrow unarchive`, or read with `furrow show --archived`)", len(arch))
	}
	return &core.Error{Code: core.CodeNotFound, Kind: core.KindNotFound, Msg: msg, Details: details}
}

// archiveIndex loads the archive store's index, best-effort: a non-file-backed
// store, a missing archive dir or an unreadable one all read as nil, never an
// error — it backs the "is this retired?" checks (ArchivedContains, a query's
// ref miss), where a failure to look must not turn a plain miss into a failure
// of a different kind.
func (a *App) archiveIndex() *core.Index {
	if a.Dir == "" {
		return nil
	}
	_, idx, err := a.archiveLoad()
	if err != nil {
		return nil
	}
	return idx
}

// otherIndex is the snapshot a read of one task store does not scan: the hot
// board under an archived read, else the archive; nil when it cannot be
// loaded or there is none (an in-memory store has no archive).
func (a *App) otherIndex(archived bool) *core.Index {
	if !archived {
		return a.archiveIndex()
	}
	idx, err := a.load()
	if err != nil {
		return nil
	}
	return idx
}

// archiveSnapshot loads the archive store's index and body loader for a union read — nil, nil, nil when the store is not
// file-backed (no archive); a missing archive dir loads empty. Unlike
// archiveIndex it reports a read failure, since a union read that silently
// lost its archive half would narrow.
func (a *App) archiveSnapshot() (*core.Index, func(string) (string, error), error) {
	if a.Dir == "" {
		return nil, nil, nil
	}
	arc, idx, err := a.archiveLoad()
	if err != nil {
		return nil, nil, err
	}
	return idx, arc.LoadBody, nil
}

// ArchivedContains returns the subset of ids present in the archive store, in
// input order — used to enrich a hot-store not-found error with a "retry with
// --archived" hint (archiveIndex's best-effort contract: nothing archived on
// any failure to look).
func (a *App) ArchivedContains(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	idx := a.archiveIndex()
	if idx == nil {
		return nil
	}
	var out []string
	for _, id := range ids {
		if idx.Has(id) {
			out = append(out, id)
		}
	}
	return out
}
