package app

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// UpgradeStore is one store's part of a flag day. A board is usually two stores
// on disk — the hot one and, once anything has been archived, .furrow/archive/ —
// and BOTH carry a meta.json. Raising only the hot one leaves the archive on the
// old layout, where the next `furrow archive` would meet its own write gate and
// fail on a store nobody remembers exists.
type UpgradeStore struct {
	Path string `json:"path"`        // absolute store path
	From int    `json:"from_schema"` // the layout it declares now (0 = unstamped)
	To   int    `json:"to_schema"`   // the layout it will declare after
	// Tasks counts the task shards the conversion rewrites: every one in a
	// store below this layout, and in a store that already declares it (From
	// == To) the ones left in the older shape.
	Tasks int `json:"tasks_rewritten"`
	// EpicsRewritten counts the epics/ shards the upgrade writes — the ones a
	// conversion step changed (on a v12 board that is every epic: each one
	// loses its `body` path) and the ones whose bytes were not the current
	// marshaller's (Store.StaleEpicShards): the same number in preview and
	// apply. Always present; 0 when every such shard was already in today's
	// shape.
	EpicsRewritten int `json:"epics_rewritten"`
	// Dropped is what the conversion leaves behind — the record v13 has no
	// place for. The same numbers in preview and apply, and always present,
	// so "nothing was lost" is a 0 a machine can read.
	Dropped UpgradeDropped `json:"dropped"`
}

// UpgradeDropped counts what a store loses to the v12 -> v13 conversion: the
// review record, which v13 does not have.
type UpgradeDropped struct {
	// Reviewed is the task and epic shards that carried a `reviewed` stamp
	// (a null one is not counted: it said "never").
	Reviewed int `json:"reviewed"`
	// Repos is the repos/*.json files removed — the per-repo review records.
	// `repo_shards`, not `repos`: that key is a task's or an epic's list of
	// repositories.
	Repos int `json:"repo_shards"`
}

// UpgradeReport is what `furrow upgrade` emits. Pending says a store is out of
// date and this run left it so (the default preview); Applied says --yes
// converted it, so a machine can tell "nothing to do" (both false) from "I
// would do this" (pending:true) and "done" (applied:true) without parsing
// prose. A store is out of date when it declares an older layout, and also
// when it declares this one and still holds shards in the older shape: that
// store is listed with From == To, and Pending / Applied mean the same.
type UpgradeReport struct {
	From    int            `json:"from_schema"` // the oldest store's current layout
	To      int            `json:"to_schema"`   // core.SchemaVersion
	Pending bool           `json:"pending"`     // a store is out of date and this run did not convert it
	Applied bool           `json:"applied"`     // --yes was passed and the write happened
	Stores  []UpgradeStore `json:"stores"`
}

// pendingUpgrade is one outdated store, loaded and converted in memory but not
// yet written.
type pendingUpgrade struct {
	sv  storeVersion
	idx *core.Index
	// tasks is how many task shards the conversion rewrites.
	tasks int
	// epics are the epics a convertEpicsV13 step changed, as they will be
	// saved.
	epics []core.Epic
	// The epics/ shards to re-save. Listed before any write so a shard that
	// does not parse refuses the upgrade before the first one.
	staleEpics []string
	// dropped is what the conversion left behind, counted while converting.
	dropped UpgradeDropped
}

// epicsRewritten counts the epics/ shards the apply writes: the ones a step
// changed and the ones only re-spelled, an epic in both counted once.
func (p pendingUpgrade) epicsRewritten() int {
	ids := map[string]bool{}
	for i := range p.epics {
		ids[p.epics[i].ID] = true
	}
	for _, id := range p.staleEpics {
		ids[id] = true
	}
	return len(ids)
}

// Upgrade raises the board's on-disk layout version to the one this binary
// writes. It is the ONLY thing in furrow that may do that — every ordinary write
// refuses instead (core.CheckWritable), because a routine `furrow sync` from a
// source build once performed this exact migration as a silent side effect and
// locked every pinned release out of the shared tracker.
//
// It is a FLAG DAY, not a fix-up: once it lands, no binary older than this one
// can write the board (and none older than the release that introduced the
// layout can read it). The ordering that keeps that safe — release furrow, bump
// every caller's pin, THEN upgrade — is a human's to run; furrow cannot see the
// fleet's pins, so it previews by default and states the checklist.
//
// It starts from core.UpgradeFloor and no lower: a board below the floor is
// refused whole (schema-too-old, exit 2) before any store is loaded, because
// the conversions that would have carried it up are no longer in this binary.
//
// Every hop re-serializes BOTH shard kinds, not tasks alone: Save rewrites
// the task shards, resaveStaleShards the epics/ ones an older layout wrote (a
// hop that makes a key required is otherwise honoured by tasks only). What a
// hop changes beyond the spelling — a key renamed, dropped or carried in from
// somewhere else — is convertV13's and convertEpicsV13's, and nowhere else;
// a shard kind the layout dropped is removed by the store
// (RemoveRetiredShards).
//
// The run is three steps so that what can be refused is refused before the
// first byte moves: gate every store, then load and convert every outdated one
// in memory (a shard that does not parse, or an id held twice, stops here),
// then write them. A write that fails part-way puts that store's version
// back (upgradeStopped), so the next run converts what this one did not reach.
//
// Outdated is asked of the SHARDS as well as of meta.json. A store that
// already declares this layout can still hold shards in the older shape: the
// version is raised before the shards are written, so a run killed outright
// leaves them, and git brings them in afterwards (a clone's unpushed write
// from before the flag day, a branch cut before it). Such a store is loaded
// like an older one and only its older-shaped records are converted (leftover),
// through the same steps — each is a no-op on a record already converted — so
// the run after a kill ends where an uninterrupted one does.
//
// A board that is current in both senses is a clean no-op (Pending:false, zero
// bytes written, exit 0), so this is safe to run at any time.
func (a *App) Upgrade(apply bool) (*UpgradeReport, error) {
	if a.Dir == "" {
		return nil, core.Internalf("", "upgrade requires a file-backed store")
	}

	rep := &UpgradeReport{To: core.SchemaVersion, Stores: []UpgradeStore{}}
	// `from` is the OLDEST store's version, not the hot one's. Taking it from the
	// hot store alone made a board whose only outdated store was the archive report
	// from 4, to 4 and "something to do" — keys contradicting each other, and a
	// machine branching on from != to reads "nothing to do".
	rep.From = core.SchemaVersion

	// Gate every store before loading any, so the answer does not depend on
	// which store is read first.
	stores := a.boardStores()
	for _, t := range stores {
		if t.Err != nil {
			return nil, t.Err
		}
		// A board NEWER than this binary is not an upgrade problem — it is a stale
		// binary. Refuse loudly (schema-too-new, exit 3) rather than "downgrading"
		// it: there is no downgrade path, and inventing one would strip the very
		// fields the gate exists to protect. Recovery is `git revert` on the board.
		if err := core.CheckSchemaVersion(t.Version); err != nil {
			return nil, err
		}
	}
	for _, t := range stores {
		if t.Version < rep.From {
			rep.From = t.Version
		}
		// The floor is for a store the write gate calls outdated. One it would
		// stamp itself (no meta.json and no task shard — Store.Writable) has no
		// old layout to convert from, and upgrade stamps it as the first
		// ordinary write would. Any other answer from the gate is not about the
		// layout and is returned as it is.
		werr := t.Store.Writable()
		if werr == nil {
			continue
		}
		if ce := core.AsError(werr); ce == nil || ce.Kind != core.KindSchemaUpgradeRequired {
			return nil, werr
		}
		if err := core.CheckUpgradable(t.Version); err != nil {
			if ce := core.AsError(err); ce != nil && t.Path != a.Dir {
				return nil, ce.WithPrefixf("%s: ", t.Path)
			}
			return nil, err
		}
	}

	// Load and convert every outdated store. Nothing is written.
	var pend []pendingUpgrade
	for _, t := range stores {
		// leftover: the store declares this layout, so only a record still in
		// the older shape is converted, and with none of them the store is
		// current and is not listed.
		leftover := t.Version == core.SchemaVersion
		view := t.Store.ForUpgrade()
		idx, err := view.Load()
		if err != nil {
			return nil, err
		}
		tasks := len(idx.Tasks)
		if leftover {
			tasks = 0
			for i := range idx.Tasks {
				if len(idx.Tasks[i].V12Keys()) > 0 {
					tasks++
				}
			}
		}
		dropped := UpgradeDropped{Reviewed: convertV13(idx)}
		// Save's own refusal, asked here: it would otherwise come after this
		// store's version is raised. A store that takes no Save (writeUpgrade)
		// is not asked: a duplicate id there is lint's to report.
		if err := core.CheckUniqueIDs(idx); err != nil && (!leftover || tasks > 0) {
			return nil, a.inStore(t, err)
		}
		var staleEpics []string
		if !leftover {
			if staleEpics, err = t.Store.StaleEpicShards(); err != nil {
				return nil, a.inStore(t, err)
			}
		}
		retired, err := t.Store.RetiredShards()
		if err != nil {
			return nil, a.inStore(t, err)
		}
		dropped.Repos = len(retired)
		// After the listing: it names a shard that does not parse by its
		// path, which this load would not.
		epics, reviewed, err := convertEpicsV13(view, leftover)
		if err != nil {
			return nil, a.inStore(t, err)
		}
		dropped.Reviewed += reviewed
		if leftover && tasks == 0 && len(epics) == 0 && len(retired) == 0 {
			continue
		}
		pend = append(pend, pendingUpgrade{sv: t, idx: idx, tasks: tasks, epics: epics, staleEpics: staleEpics, dropped: dropped})
	}

	// A worktree copy takes no upgrade, and its preview says so too: listing
	// the stores there promised a --yes the store then refused, after the
	// run had started. With nothing to convert the copy is a no-op like any
	// current board.
	if len(pend) > 0 {
		if err := a.refuseInCopy("upgrade"); err != nil {
			return nil, err
		}
	}

	// Write each store.
	rep.Pending = len(pend) > 0 && !apply
	for _, p := range pend {
		st := UpgradeStore{
			Path: p.sv.Path, From: p.sv.Version, To: core.SchemaVersion,
			Tasks:          p.tasks,
			EpicsRewritten: p.epicsRewritten(), Dropped: p.dropped,
		}
		rep.Stores = append(rep.Stores, st)
		if !apply {
			continue
		}

		if err := writeUpgrade(p); err != nil {
			return nil, upgradeStopped(p, err)
		}
		rep.Applied = true
	}
	return rep, nil
}

// writeUpgrade writes one store's conversion. The version is raised first: it
// is what unblocks this binary's writes to the store. Then the tasks, the
// epics a step changed, the epics/ shards that are only re-spelled, and last
// the removal of the shard kind v13 dropped — last, so a run that stops
// before it leaves the files for the next run to count and remove.
func writeUpgrade(p pendingUpgrade) error {
	s := p.sv.Store
	if err := s.SetBoardVersion(core.SchemaVersion); err != nil {
		return err
	}
	// A store that already declared this layout and has no task to convert
	// takes no Save: it would respell shards the conversion has nothing to do
	// with.
	if p.sv.Version != core.SchemaVersion || p.tasks > 0 {
		if err := s.Save(p.idx); err != nil {
			return err
		}
	}
	for i := range p.epics {
		if err := s.SaveEpic(&p.epics[i]); err != nil {
			return err
		}
	}
	if err := resaveStaleShards(s, p.staleEpics); err != nil {
		return err
	}
	_, err := s.RemoveRetiredShards()
	return err
}

// upgradeStopped answers a write that failed part-way through a store: it
// puts the store's version back to the one it declared, and says so in err.
// A store left declaring v13 is skipped by the next `furrow upgrade`, and
// every shard the failed run did not reach would then stay unconverted with
// nothing reporting it — a task without its lane shows, an epic without its
// `activated` does not, and after the upgrade no code reads the body it would
// have come from. Declared old again, the store is refused by every read
// until the upgrade is run again, and that run converts the rest: each step
// is a no-op on a shard the failed run already wrote.
//
// A run killed outright cannot put anything back and leaves the version
// raised; the next run finds the shards it did not reach by their shape
// (Upgrade's leftover stores). A store that declared this layout before the
// run has no version to put back either.
func upgradeStopped(p pendingUpgrade, err error) error {
	if p.sv.Version == 0 {
		// A store the upgrade only stamps (no shard to convert): nothing to
		// put back.
		return err
	}
	if p.sv.Version == core.SchemaVersion {
		prefix := fmt.Sprintf("upgrade stopped part-way in %s — run `furrow upgrade --yes` again to convert the rest: ", p.sv.Path)
		if ce := core.AsError(err); ce != nil {
			return ce.WithPrefixf("%s", prefix)
		}
		return core.Internalf("", "%s%v", prefix, err)
	}
	prefix := fmt.Sprintf("upgrade stopped part-way, and %s declares v%d again — run `furrow upgrade --yes` again to convert the rest: ", p.sv.Path, p.sv.Version)
	if back := p.sv.Store.SetBoardVersion(p.sv.Version); back != nil {
		prefix = fmt.Sprintf("upgrade stopped part-way, and %s still declares v%d (its v%d could not be put back: %v) — restore the board with git before anything reads it, then upgrade again: ",
			p.sv.Path, core.SchemaVersion, p.sv.Version, back)
	}
	if ce := core.AsError(err); ce != nil {
		return ce.WithPrefixf("%s", prefix)
	}
	return core.Internalf("", "%s%v", prefix, err)
}

// convertV13 is the v12 -> v13 conversion, and the ONE place it lives. Save and
// resaveStaleShards only re-spell a shard in today's byte recipe; whatever v13
// changes about what a shard SAYS is done here, on the loaded index, before
// anything is written — so the preview reports the board the apply will write.
//
// v13 is furrow v11's layout, and each v11 change that moves a shard's shape
// adds its step here in the same pull
// request (a key v13 no longer has arrives parked in the record's extras —
// the passthrough — and is consumed by name in core, which owns extras; an
// epic step loads the epics beside the index, before any write, through the
// same Store.ForUpgrade view — every other load refuses a board below this
// layout).
// Every step must be a no-op on a shard already in the v13 shape. A step that
// writes a body goes through App.saveBody on the hot store: `furrow sync`
// commits a tracked body only when the body journal names it (t-gqe6).
//
// The proof a step is right is TestUpgradeTurnsTheV12BoardIntoTheFrozenBoard:
// testdata/board-v12 is a board a v12 furrow wrote, and upgrading it must give
// fsstore's frozen board byte for byte. Its doc comment has the recipe for
// moving both.
//
// Steps so far: each task's own (core.Task.ConvertV13 — `status` -> `lane`,
// `anchor` -> `follows`, `reviewed` and `body` dropped), and each epic's own in
// convertEpicsV13. It returns how many tasks carried a review stamp, the one
// thing the steps lose.
func convertV13(idx *core.Index) (reviewed int) {
	for i := range idx.Tasks {
		if idx.Tasks[i].ConvertV13() {
			reviewed++
		}
	}
	return reviewed
}

// convertEpicsV13 is convertV13 for the epics: it loads the store's epics
// through view (Store.ForUpgrade — the one load that reads a v12 board), runs
// each epic's own step (core.Epic.ConvertV13 — `activated` from the body's
// last activation line, `reviewed` and `body` dropped) and returns the epics a step
// changed, for the apply to save, with how many of them carried a review
// stamp. Nothing is written here, and no body is.
//
// An epic with no body file has no record and is left as it is. A body that is
// there and cannot be read refuses the upgrade before anything is written:
// converting past it would drop that epic's record for good, and nothing
// reads the body again afterwards.
//
// leftover is a store that already declares v13: there the step runs only on
// an epic still carrying a v12 key. One without is a v13 epic, and a line in
// its body that reads like an activation is prose, not a record to carry in.
func convertEpicsV13(view core.Store, leftover bool) (changed []core.Epic, reviewed int, err error) {
	epics, err := view.LoadEpics()
	if err != nil {
		return nil, 0, err
	}
	for i := range epics {
		if leftover && len(epics[i].V12Keys()) == 0 {
			continue
		}
		body, err := view.LoadBody(epics[i].ID)
		if err != nil {
			return nil, 0, err
		}
		moved, dropped := epics[i].ConvertV13(body)
		if moved {
			changed = append(changed, epics[i])
		}
		if dropped {
			reviewed++
		}
	}
	return changed, reviewed, nil
}

// inStore completes a store-relative shard path in err for the archive store
// (`archive/epics/…`, lint's spelling); the hot store's is already whole.
func (a *App) inStore(t storeVersion, err error) error {
	if ce := core.AsError(err); ce != nil && t.Path != a.Dir {
		return ce.WithPrefixf("archive/")
	}
	return err
}

// resaveStaleShards puts every listed epic shard through today's marshaller.
// Save does this for tasks on any write (it rewrites a shard whose bytes
// moved from the canonical form); an epic shard is written only by an edit to
// that epic, so without this pass an epic made before a key became required
// keeps lacking it across every upgrade and reads back as `"deps": null`. A
// record gone since the listing is skipped.
func resaveStaleShards(s Store, epics []string) error {
	for _, id := range epics {
		e, ok, err := s.LoadEpic(id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := s.SaveEpic(e); err != nil {
			return err
		}
	}
	return nil
}
