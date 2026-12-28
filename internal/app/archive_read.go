package app

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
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
	arc.Inside(a.Dir) // an archive/ that links out of the board is refused, not followed
	arc.AskWayOut(func() string { return midRebaseWayOut(a.Dir) })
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
	if ce := core.AsError(err); ce != nil && ce.Kind == core.KindSymlinkEscape {
		// A refusal with a remedy of its own: it keeps its kind and its link.
		return false, ce.WithPrefixf("cannot check archive/ for retired ids, so no new id was minted: ")
	}
	if err != nil { // the drawn id is a discarded candidate, so the failure's subject is the store
		return false, core.Internalf("archive", "cannot check archive/ for retired ids, so no new id was minted: %v", err)
	}
	return retired, nil
}

// archiveLoad is the ONE path that reads the archive index: open the sibling
// store, load it and canonicalize it like the hot index (core.Canonicalize),
// so every archived read — ls/show/search --archived, the retired-id probes,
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
		board, _ := a.Store.BoardVersion() // unreadable reads as 0: the plain wording stands
		return nil, nil, inArchive(archiveFloor(err, filepath.Join(a.Dir, "archive"), board))
	}
	core.Canonicalize(idx, a.Cfg.Lanes)
	return arc, idx, nil
}

// inArchive names the archive store in an error one of its loads returned. The
// store's own message speaks of "the board" or of `meta.json` for either store,
// so an archive that fell behind read as the whole board being refused (t-rns9),
// and one whose meta.json does not parse sent the operator to the file next door
// (t-mh2d). A shard that does not parse — the load's one validation error —
// arrives under its store-relative path (`tasks/<id>.json: …`), which names a
// file of the hot store until `archive/` leads it.
func inArchive(err error) error {
	ce := core.AsError(err)
	switch {
	case ce == nil:
		return err
	case ce.Kind == core.KindValidation:
		return ce.WithPrefixf("archive/")
	}
	return ce.WithPrefixf("archive store: ")
}

// archiveFloor gives the floor's refusal (core.CheckUpgradable) of the archive
// store in dir a remedy that works when only archive/ is below the floor and
// board, the hot store's version, is above it. The refusal names an older
// furrow, and that one refuses the board first: `.furrow/` is on a layout it
// does not know. Pointed at archive/ as a board of its own, it raises it
// (measured with v11 on a v12 archive/). No ordinary write makes this state: an
// upgrade raises both stores. Any other error is returned as it is.
func archiveFloor(err error, dir string, board int) error {
	ce := core.AsError(err)
	if ce == nil || ce.Kind != core.KindSchemaTooOld || board <= core.UpgradeFloor {
		return err
	}
	c := *ce
	what, _, _ := strings.Cut(ce.Msg, " — ")
	c.Msg = fmt.Sprintf("%s — archive/ alone is behind, so raise it by itself first: run `FURROW_DIR=%s furrow upgrade --yes` with a furrow %s release, then `furrow upgrade --yes` with this one",
		what, core.ShellQuote(dir), core.UpgradeFloorRelease)
	return &c
}

// inArchiveStore names the archive store in a refusal about the ids of its
// index (core.CheckUniqueIDs). That refusal names a shard from its store's
// root (`tasks/<id>.json`) or no file at all, so without `archive store:` it
// reads as one about the board, where no such file is.
func inArchiveStore(err error) error {
	if ce := core.AsError(err); ce != nil {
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
// The rows are the archive's; what each dep is, is answered by the store that
// holds it, the archive and then the board (archivedDone, fillHotDeps).
// `furrow archive` takes a done task whose done dep stays behind, so an edge
// from retired work into the board is ordinary. Answered from the archive
// alone, that dep was `[?]` and in blocked_by for ever, and a reader of the JSON
// took a finished task for a stuck one (t-ayjw). The reverse edges (Blocks) stay
// the archive's: a task on the board that names an archived one is lint's
// dep-missing, and the board's own reads say so.
func (a *App) GetBatchArchived(ids []string, withBody bool) ([]ShowItem, []string, error) {
	arc, idx, err := a.archiveLoad()
	if err != nil {
		return nil, nil, err
	}
	hot := a.otherIndex(true)
	doneIDs := a.archivedDone(idx, hot)
	items, missing, err := a.getBatchFrom(idx, doneIDs, arc.LoadBody, ids, withBody)
	if err != nil {
		return nil, nil, err
	}
	if hot != nil {
		a.fillHotDeps(items, idx, hot)
	}
	// The epic title comes from the live epic store, the only one an epic has
	// ever lived in: epics are never archived. Read at most once, and only when
	// something in the batch is actually filed.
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
		items[i].EpicRef = epicRefFor(epics, items[i].Task.Epic, a.EpicLanes())
	}
	if withBody {
		a.fillHandedOnTo(items, &seriesPool{idx: idx, loadBody: arc.LoadBody, doneIDs: doneIDs}, hot)
	}
	return items, missing, nil
}

// archivedDone is doneSet for a read of arc, the archive's index: the tasks
// done there, and those done on the board (hot, nil when it cannot be loaded).
// Every archived read takes blocked_by from it — show, ls, its tree and
// `-q is:blocked` — so no two of them disagree about one task.
//
// It goes one way only. A task on the board whose dep is archived still reads
// as blocked: `furrow archive` holds back a dep that a staying task names
// (depHolds), so that edge is a defect of the board, which lint reports as
// dep-missing.
func (a *App) archivedDone(arc, hot *core.Index) map[string]bool {
	done := a.doneSet(arc)
	if hot != nil {
		maps.Copy(done, a.doneSet(hot))
	}
	return done
}

// readDone is the done set of a read of idx: the archive's index when archived
// (archivedDone), else the board's.
func (a *App) readDone(idx *core.Index, archived bool) map[string]bool {
	if archived {
		return a.archivedDone(idx, a.otherIndex(true))
	}
	return a.doneSet(idx)
}

// fillHotDeps names the deps of archived items that arc does not hold and the
// board does, each as the board's own `show` would name it. A dep neither store
// holds keeps its place with an empty title, which `show` prints as `[?]`.
func (a *App) fillHotDeps(items []ShowItem, arc, hot *core.Index) {
	doneIDs := a.doneSet(hot)
	for i := range items {
		for j, dep := range items[i].Deps {
			if !arc.Has(dep.ID) {
				items[i].Deps[j] = resolveTaskRef(hot, dep.ID, doneIDs)
			}
		}
	}
}

// ShowArchived is the read behind `furrow show <id> --archived`: ONE task, from
// the archive alone, its deps named by the store that holds each
// (GetBatchArchived). The archive holds tasks only, so a ref that names an epic
// is refused as bad usage rather than reported missing — the epic may well
// exist, and a caller branching on not-found would conclude it is gone.
func (a *App) ShowArchived(id string, withBody bool) (ShowItem, error) {
	items, _, err := a.GetBatchArchived([]string{id}, withBody)
	if err != nil {
		return ShowItem{}, err
	}
	if len(items) == 0 {
		// Not RefTargetsEpic: a ref several epics match is not "an epic".
		if epic, miss, rerr := a.routeRef(id); rerr == nil && (epic || miss != nil && a.isEpicIDShape(id)) {
			return ShowItem{}, core.Validationf(id, "%s is an epic — --archived reads the task archive, and epics are never archived (drop the flag to read it)", id)
		}
		// The mirror of the plain read's archive hint: a live task is a
		// different situation from a typo. Best effort, as that probe is.
		e := core.NotFound(id)
		e.Msg = fmt.Sprintf("%s is not in the archive", id)
		if idx, lerr := a.load(); lerr == nil && idx.Has(id) {
			e.Msg += fmt.Sprintf(" (it is on the board — read it with `furrow show %s`)", id)
		}
		return ShowItem{}, e
	}
	return items[0], nil
}

// fillHandedOnTo names each archived item's successor: from the archive when
// it holds it, else from the HOT store: a series runs out of the archive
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
// Each pool reads a candidate body at most once per batch
// (seriesPool.previous). hotIdx is nil when the hot store cannot be loaded.
// Best effort, as the epic title is: an unreadable hot store must not turn a
// retired task's read into an error.
func (a *App) fillHandedOnTo(items []ShowItem, archive *seriesPool, hotIdx *core.Index) {
	var hot *seriesPool
	if hotIdx != nil {
		hot = &seriesPool{idx: hotIdx, loadBody: a.Store.LoadBody, doneIDs: a.doneSet(hotIdx)}
	}
	for i := range items {
		t := &items[i].Task
		if t.Closed == nil {
			continue
		}
		if items[i].HandedOnTo = a.handedOnTo(t, archive); items[i].HandedOnTo != nil {
			continue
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
// archive, no enrichment — never a different error. An id that is an EPIC's
// is a third situation (otherKind), and the miss says so; notFoundTaskAs
// names the epic command that does what the task command was asked.
func (a *App) notFoundTask(id string) *core.Error {
	return a.notFoundTaskAs(id, epicUse{})
}

// notFoundTaskAs is notFoundTask for a write that has an epic twin (u).
func (a *App) notFoundTaskAs(id string, u epicUse) *core.Error {
	e := core.NotFound(id)
	if epics := a.otherKind([]string{id}, true); len(epics) > 0 {
		e.Msg += " (it is an epic" + a.epicRemedy(epics, u) + ")"
		return e
	}
	if arch, unread := a.ArchivedContains([]string{id}); len(arch) > 0 {
		e.Msg += " (it is archived" + archivedWay(unread, fmt.Sprintf(" — restore it with `furrow unarchive %s`, or read it with `furrow show %s --archived`", id, id)) + ")"
		e.Details = map[string]any{"archived": arch}
	}
	return e
}

// archivedWay ends the sentence that says an id is archived: with way, the
// commands that reach it there, or, while archive/ cannot be read (unread, from
// ArchivedContains), with what stops them all.
func archivedWay(unread error, way string) string {
	if unread != nil {
		return fmt.Sprintf(", and archive/ cannot be read now — %v", unread)
	}
	return way
}

// epicUse is the task write a miss on an epic's id came from, so the miss can
// name the epic command that does the same, spelled with the epic's id to be
// pasted. "use `furrow epic set|done|…`" named no command a shell takes.
type epicUse struct {
	cmd   string   // done, move, set, rm, archive, reconcile; "" = a write with no epic twin
	lane  string   // move: the lane the tasks were to go to
	flags []string // set: the flags given, in SetOpts.requested order
}

// epicSetFlags are the flags `furrow epic set` shares with `furrow set`, by name.
var epicSetFlags = []string{"--title", "--add-label", "--rm-label", "--add-dep", "--rm-dep", "--meta", "--rm-meta"}

// epicRemedy is the clause a miss on epics' ids (ids) ends with: what u does
// to an epic. A move to the task done lane is a close (`epic done`); a lane an
// epic can be in is passed on, any other is a placeholder beside the epic
// lanes. An epic command that takes one epic is spelled once per id.
func (a *App) epicRemedy(ids []string, u epicUse) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = core.ShellQuote(id)
	}
	// each spells an epic command that takes one epic once per id; the
	// ids are the only text put into it.
	each := func(head, tail string) string {
		cmds := make([]string, len(quoted))
		for i, id := range quoted {
			cmds[i] = "`" + head + " " + id + tail + "`"
		}
		return strings.Join(cmds, ", then ")
	}
	switch u.cmd {
	case "done":
		return " — use " + each("furrow epic done", "")
	case "move":
		if u.lane == a.Cfg.DoneLane {
			return " — use " + each("furrow epic done", "")
		}
		lanes := a.EpicLanes().Order
		if slices.Contains(lanes, u.lane) {
			return fmt.Sprintf(" — use `furrow epic move %s %s`", strings.Join(quoted, " "), core.ShellQuote(u.lane))
		}
		return fmt.Sprintf(" — use `furrow epic move %s <lane>` with an epic lane (%s)", strings.Join(quoted, " "), strings.Join(lanes, ", "))
	case "set":
		var missing []string
		for _, f := range u.flags {
			if !slices.Contains(epicSetFlags, f) {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			return " — `furrow epic set` takes no " + strings.Join(missing, " / ")
		}
		return " — use " + each("furrow epic set", " "+strings.Join(u.flags, " … ")+" …")
	case "rm":
		return " — use " + each("furrow epic rm", "")
	case "archive":
		return ", and epics are never archived"
	case "reconcile":
		return " — `reconcile` takes tasks; " + each("furrow note", " <text>") + " writes in an epic's body"
	}
	return ", and this command takes tasks only"
}

// batchMissingErr is the batch mutators' all-or-nothing not-found shape
// (details.missing, the show batch contract) with the same archived
// enrichment: the archived subset of the misses rides in details.archived and
// the message counts it. total is the whole (deduped) batch size; verb is the
// past participle the message reports ("moved", "set"), and names the epic
// command of the misses that are epics where there is one.
func (a *App) batchMissingErr(missing []string, total int, verb string) *core.Error {
	var u epicUse
	switch verb {
	case "removed":
		u.cmd = "rm"
	case "archived":
		u.cmd = "archive"
	case "reconciled":
		u.cmd = "reconcile"
	}
	epics := a.otherKind(missing, true)
	return a.batchMissErr(missing, total, verb, epics, epics, u)
}

// epicMovedErr is batchMissingErr for a task move that was handed an epic, by
// id, prefix or title (resolveEpicIn); nil when no id of the batch is one. The
// close shares the move, so the done lane names `epic done` (epicRemedy). Best
// effort, as otherKind is: epics that cannot be read name nothing.
func (a *App) epicMovedErr(idx *core.Index, ids []string, lane, verb string) *core.Error {
	return a.epicMissErr(idx, ids, verb, epicUse{cmd: "move", lane: lane})
}

// epicMissErr is epicMovedErr for any task write u that has an epic twin.
func (a *App) epicMissErr(idx *core.Index, ids []string, verb string, u epicUse) *core.Error {
	var uniq, missing, named, epicIDs []string
	for _, id := range ids {
		if slices.Contains(uniq, id) {
			continue
		}
		if uniq = append(uniq, id); !idx.Has(idx.ResolveID(id)) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil
	}
	for _, ref := range missing {
		id, err := a.resolveEpicIn(ref, epics)
		if err != nil {
			continue
		}
		epicIDs = append(epicIDs, id)
		if id != ref {
			id = fmt.Sprintf("%s %q", id, ref)
		}
		named = append(named, id)
	}
	if len(named) == 0 {
		return nil
	}
	return a.batchMissErr(missing, len(uniq), verb, named, epicIDs, u)
}

// epicSetLaneErr is epicMovedErr for `set <ids> --lane`: nil when o moves no
// lane. A write of one id keeps that id as the subject, as every other miss of
// it does.
func (a *App) epicSetLaneErr(idx *core.Index, ids []string, o SetOpts) error {
	if o.Lane == nil {
		return nil
	}
	e := a.epicMovedErr(idx, ids, *o.Lane, "set")
	if e == nil {
		return nil
	}
	if len(ids) == 1 {
		e.Subject = ids[0]
	}
	return e
}

// epicSetFieldsErr is epicSetLaneErr for a `set` of several ids that moves no
// lane: an epic among them is refused naming `epic set` with the flags given.
// A write of one id has notFoundTaskAs, the shape of every other miss of it.
func (a *App) epicSetFieldsErr(idx *core.Index, ids []string, o SetOpts) error {
	if o.Lane != nil {
		return nil
	}
	if e := a.epicMissErr(idx, ids, "set", o.asEpicUse()); e != nil {
		return e // not the bare return: a nil *core.Error is a non-nil error
	}
	return nil
}

// asEpicUse is the `set` o asks, as epicRemedy reads it.
func (o SetOpts) asEpicUse() epicUse {
	return epicUse{cmd: "set", flags: givenFlags(o.requested())}
}

// vetSet is validateSetOpts for a write that knows its ids. An epic's lanes are
// not the tasks', so a lane no task has is asked of the ids before it is called
// unknown: `set <epic> --lane active` was refused as a mistyped lane and never
// told of `epic move`, as `move <epic> active` had been.
func (a *App) vetSet(subject string, ids []string, o SetOpts) error {
	err := a.validateSetOpts(subject, o)
	if ce := core.AsError(err); ce == nil || ce.Kind != core.KindUnknownLane {
		return err
	}
	if idx, lerr := a.load(); lerr == nil {
		if eerr := a.epicSetLaneErr(idx, ids, o); eerr != nil {
			return eerr
		}
	}
	return err
}

// batchMissErr is the one shape of both: named names the misses that are
// epics as the message shows them, epicIDs are their ids, and u the write
// epicRemedy turns into the epic command.
func (a *App) batchMissErr(missing []string, total int, verb string, named, epicIDs []string, u epicUse) *core.Error {
	details := map[string]any{"missing": missing}
	msg := fmt.Sprintf("%d of %d ids not found — nothing was %s", len(missing), total, verb)
	if arch, unread := a.ArchivedContains(missing); len(arch) > 0 {
		details["archived"] = arch
		ids := strings.Join(arch, " ")
		msg += fmt.Sprintf(" (%d archived%s)", len(arch), archivedWay(unread, fmt.Sprintf(" — restore with `furrow unarchive %s`, or read with `furrow show %s --archived`", ids, ids)))
	}
	msg += a.epicsClause(named, epicIDs, u)
	return &core.Error{Code: core.CodeNotFound, Kind: core.KindNotFound, Msg: msg, Details: details}
}

// epicsClause ends a batch miss with the ids of it that are epics (batchMissErr's
// named and epicIDs), "" when none is.
func (a *App) epicsClause(named, epicIDs []string, u epicUse) string {
	if len(named) == 0 {
		return ""
	}
	is := "is an epic"
	if len(named) > 1 {
		is = "are epics"
	}
	return fmt.Sprintf(" (%s %s%s)", strings.Join(named, ", "), is, a.epicRemedy(epicIDs, u))
}

// otherKind returns the ids that exist as the OTHER entity than the one a
// lookup wanted: an epic's id handed to a task command (wantTask), a task's
// handed to an epic command. Such an id is real, so "not found" alone reads
// as a typo. It is read in any letter case, as every id is, and comes back as
// the board spells it, once. The shard filenames answer, never a read of the id
// as a path, and best effort as ArchivedContains is: a listing that fails names
// nothing.
func (a *App) otherKind(ids []string, wantTask bool) []string {
	list := a.Store.ListTaskIDs
	if wantTask {
		list = a.Store.ListEpicIDs
	}
	have, err := list()
	if err != nil {
		return nil
	}
	var other []string
	for _, id := range ids {
		i := slices.IndexFunc(have, func(h string) bool { return strings.EqualFold(h, id) })
		if i >= 0 && !slices.Contains(other, have[i]) {
			other = append(other, have[i])
		}
	}
	return other
}

// epicSubjectMiss completes the epic resolver's miss on an epic COMMAND's own
// operand that is a task's id, archived or not, notFoundTask's twin. Only there:
// a `-e <ref>` names the epic of a task write, where the task commands are no
// remedy. u is what the epic command was asked, for taskRemedy.
func (a *App) epicSubjectMiss(ref string, u taskUse, err error) error {
	ce := core.AsError(err)
	if ce == nil || ce.Kind != core.KindEpicNotFound {
		return err
	}
	c := *ce
	if tasks := a.otherKind([]string{ref}, false); len(tasks) > 0 {
		c.Msg += " (it is a task" + a.taskRemedy(tasks[0], u) + ")"
		return &c
	}
	arch, unread := a.ArchivedContains([]string{ref})
	if len(arch) == 0 {
		return err
	}
	c.Msg += " (it is an archived task" + archivedWay(unread, fmt.Sprintf(" — read it with `furrow show %s --archived`", ref)) + ")"
	return &c
}

// taskMovedErr is epicMovedErr the other way round, for an epic move to a lane
// no epic has: the miss on the first ref that is a task's id, nil when none is.
// The tasks' lanes are not an epic's, so `epic move <task> ready` was refused as
// a mistyped lane and never told that the id is a task's.
func (a *App) taskMovedErr(refs []string, lane string) error {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil
	}
	for _, ref := range refs {
		_, miss := a.resolveEpicIn(ref, epics)
		// A miss that comes back as it was is on no task.
		if err := a.epicSubjectMiss(ref, taskUse{cmd: "move", lane: lane}, miss); err != miss {
			return err
		}
	}
	return nil
}

// taskUse is epicUse the other way round: the epic command a miss on a task's
// id came from.
type taskUse struct {
	cmd   string   // show, set, move, rm; "" = a write that names no task command
	lane  string   // move: the lane the epics were to go to
	flags []string // set: the flags given, in EpicSetOpts.requested order
}

// taskRemedy is epicRemedy the other way round: the clause a miss on a task's
// id ends with, what u does to a task. A move to the lane of finished epics is
// a close (`furrow done`); a lane tasks have too is passed on, any other is a
// placeholder beside the task lanes.
func (a *App) taskRemedy(id string, u taskUse) string {
	id = core.ShellQuote(id)
	switch u.cmd {
	case "":
		return ""
	case "show":
		return fmt.Sprintf(" — read it with `furrow show %s`", id)
	case "set":
		shared := SetOpts{}.requested()
		var missing []string
		for _, f := range u.flags {
			if !slices.ContainsFunc(shared, func(s optFlag) bool { return s.name == f }) {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			return " — `furrow set` takes no " + strings.Join(missing, " / ")
		}
		return fmt.Sprintf(" — use `furrow set %s %s …`", id, strings.Join(u.flags, " … "))
	case "move":
		switch {
		case u.lane == a.EpicLanes().Done:
			return fmt.Sprintf(" — use `furrow done %s`", id)
		case a.Cfg.IsLane(u.lane):
			return fmt.Sprintf(" — use `furrow move %s %s`", id, core.ShellQuote(u.lane))
		}
		return fmt.Sprintf(" — use `furrow move %s <lane>` with a task lane (%s)", id, strings.Join(a.Cfg.Lanes, ", "))
	}
	return fmt.Sprintf(" — use `furrow %s %s`", u.cmd, id)
}

// archiveLookup is the index behind "is this id in archive/?": the loaded one,
// or, while archive/ does not load, one that holds its ids alone, read off the
// shard filenames, beside the error that says why. An index that was nil then
// had every miss say that an archived task exists nowhere (t-mh2d): a failure to
// look must not turn a miss into a failure of another kind, and must not turn it
// into a false one either. nil, nil for a store that has no archive.
func (a *App) archiveLookup() (idx *core.Index, unread error) {
	if a.Dir == "" {
		return nil, nil
	}
	_, idx, unread = a.archiveLoad()
	if unread == nil {
		return idx, nil
	}
	arc, err := a.archiveStore()
	if err != nil {
		return nil, unread
	}
	ids, err := arc.ListTaskIDs()
	if err != nil {
		return nil, unread
	}
	idx = &core.Index{Tasks: make([]core.Task, len(ids))}
	for i, id := range ids {
		idx.Tasks[i].ID = id
	}
	return idx, unread
}

// archiveIndex loads the archive store's index, best-effort: a non-file-backed
// store, a missing archive dir or an unreadable one all read as nil, never an
// error — for a read that counts archived work beside the board's and is still
// an answer without it.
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
// board under an archived read, else the archive (its ids alone while it does
// not load, archiveLookup); nil when it cannot be loaded or there is none (an
// in-memory store has no archive).
func (a *App) otherIndex(archived bool) *core.Index {
	if !archived {
		idx, _ := a.archiveLookup()
		return idx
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
// input order and in any letter case (core.Index.ResolveID), each as the
// archived task spells it — what turns a hot-store miss into "it is
// archived" — and, while archive/ cannot be read, the error that says why
// (archiveLookup): its ids are known then, and no command reaches the tasks.
func (a *App) ArchivedContains(ids []string) (held []string, unread error) {
	if len(ids) == 0 {
		return nil, nil
	}
	idx, unread := a.archiveLookup()
	if idx == nil {
		return nil, unread
	}
	for _, id := range ids {
		if id = idx.ResolveID(id); idx.Has(id) {
			held = append(held, id) // as the task spells it, typed in any case
		}
	}
	return held, unread
}
