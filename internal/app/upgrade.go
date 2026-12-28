package app

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/akira-toriyama/furrow/v11/internal/core"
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
	// conversion step changed (on a v13 board that is every epic: each one
	// loses its `pinned`) and the ones whose bytes were not the current
	// marshaller's (Store.StaleEpicShards): the same number in preview and
	// apply. Always present; 0 when every such shard was already in today's
	// shape.
	EpicsRewritten int `json:"epics_rewritten"`
	// Dropped is what the conversion leaves behind — what v14 has no place
	// for. The same numbers in preview and apply, and always present, so
	// "nothing was lost" is a 0 a machine can read.
	Dropped UpgradeDropped `json:"dropped"`
	// EpicsByLane counts the epics the conversion puts in each lane, in the
	// board's [epic.lanes] order, a lane that takes none left out. The upgrade
	// is the one moment every epic of a board is placed at once, from flags no
	// reader will see again, so the preview says where they land before --yes
	// writes it. The same numbers in preview and apply; always present.
	EpicsByLane []UpgradeLaneCount `json:"epics_by_lane"`
	// Leftover is the ids of the shards to convert in a store that already
	// declares this layout (From == To), sorted, for the text report to name:
	// `furrow lint` does not name them all, since a task shard that lacks only
	// its empty `meta` reads as it should. JSON has the two counts.
	Leftover []string `json:"-"`
}

// UpgradeLaneCount is one lane and how many of a store's epics the conversion
// puts there.
type UpgradeLaneCount struct {
	Lane  string `json:"lane"`
	Count int    `json:"count"`
}

// UpgradeDropped counts what a store loses to the v13 -> v14 conversion.
type UpgradeDropped struct {
	// Pinned is the epic shards that held `pinned: true` (a false one is not
	// counted: it declared nothing).
	Pinned int `json:"pinned"`
	// Claims is the task shards that held a `claim`, one that had run out
	// included: v13 left it in the shard until the next claim replaced it.
	Claims int `json:"claims"`
	// ReposDeclared is how many repos the epic shards declared, summed over the
	// epics. v14 computes an epic's repos from its tasks, so a declared one is
	// lost only when no task of the epic names it: ReposLost lists those, and
	// the difference between the two counts is what the tasks still say.
	ReposDeclared int                `json:"repos_declared"`
	ReposLost     []UpgradeLostRepos `json:"repos_lost"`
}

// UpgradeLostRepos is one epic and the repos it declared that none of its tasks
// names, on the board or in the archive: nothing on the board says them once
// the epic is converted. Title and Lane (the one the conversion gives it) are
// there because an epic may be told from its namesakes by its repo alone.
type UpgradeLostRepos struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Lane  string   `json:"lane"`
	Repos []string `json:"repos"`
}

// UpgradeActiveRepo is one repo that more epics of the active lane are using
// than its limit allows.
type UpgradeActiveRepo struct {
	Repo  string   `json:"repo"`
	Limit int      `json:"limit"`
	Epics []string `json:"epics"`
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
	DryRun  bool           `json:"dry_run"`     // --yes was not passed: a preview
	Pending bool           `json:"pending"`     // a store is out of date and this run did not convert it
	Applied bool           `json:"applied"`     // --yes was passed and the write happened
	Stores  []UpgradeStore `json:"stores"`
	// ActiveOverLimit is the repos whose limit the board exceeds once it is
	// converted. A v13 board counted an epic in the repos it declared and v14
	// counts it in the repos of its unfinished tasks, so a board that kept to
	// the limit can come out above it. It is reported and never refused: which
	// epic leaves the active lane is a choice only the board's owner can make,
	// and `furrow lint` reports the same repos afterwards. The same in preview
	// and apply, always present, and empty when there is nothing to convert.
	ActiveOverLimit []UpgradeActiveRepo `json:"active_over_limit"`
	// UndefinedMeta is the meta keys the board's epics hold and its
	// config.toml does not define ([meta.<key>]), each with the epics that hold
	// it, sorted by key. Until v14 an epic's meta took any key; from v14 a key
	// has to be defined to be written. The upgrade changes no config and drops
	// no value: the values stay and read as they are, `--meta` refuses the key
	// until it is defined, and `furrow lint` reports it (unknown-meta-key).
	// Always present, and empty when there is nothing to convert.
	UndefinedMeta []UpgradeUndefinedMeta `json:"undefined_meta"`
}

// UpgradeUndefinedMeta is one meta key no [meta.<key>] defines, and the ids of
// the epics, in any store, that hold it.
type UpgradeUndefinedMeta struct {
	Key   string   `json:"key"`
	Epics []string `json:"epics"`
}

// pendingUpgrade is one outdated store, loaded and converted in memory but not
// yet written.
type pendingUpgrade struct {
	sv storeVersion
	// view is the store as the upgrade reads it (Store.ForUpgrade), which is
	// also what its shards are written through: the store declares its older
	// layout until the last write.
	view core.Store
	idx  *core.Index
	// tasks is how many task shards the conversion rewrites.
	tasks int
	// epics are the epics a convertEpicsV14 step changed, as they will be
	// saved.
	epics []core.Epic
	// dropped is what the conversion left behind, counted while converting.
	dropped UpgradeDropped
	// placed is lane -> how many epics the conversion put there.
	placed map[string]int
	// leftover is UpgradeStore.Leftover.
	leftover []string
	// The epics/ shards to re-save. Listed before any write so a shard that
	// does not parse refuses the upgrade before the first one.
	staleEpics []string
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
// somewhere else — is convertV14's and convertEpicsV14's, and nowhere else.
//
// The run is three steps so that what can be refused is refused before the
// first byte moves: gate every store, then load and convert every outdated one
// in memory (a shard that does not parse, an id held twice, a shard with no
// id, or an epic that needs a lane on a board whose [epic.lanes] cannot be
// read stops here), then write them. A store's version is raised after its
// shards are written (writeUpgrade), so a write that fails or is killed
// part-way leaves the store declaring its older layout, which every read
// refuses until the next run converts what this one did not reach.
//
// Outdated is asked of the SHARDS as well as of meta.json. A store that
// already declares this layout can still hold shards in the older shape: git
// brings them in after the flag day (a clone's unpushed write from before it,
// a branch cut before it). Such a store is loaded like an older one and only
// its older-shaped records are converted (leftover), through the same steps —
// each is a no-op on a record already converted.
//
// A board that is current in both senses is a clean no-op (Pending:false, zero
// bytes written, exit 0), so this is safe to run at any time.
func (a *App) Upgrade(apply bool) (*UpgradeReport, error) {
	if a.Dir == "" {
		return nil, core.Internalf("", "upgrade requires a file-backed store")
	}

	rep := &UpgradeReport{DryRun: !apply, To: core.SchemaVersion, Stores: []UpgradeStore{}, ActiveOverLimit: []UpgradeActiveRepo{}, UndefinedMeta: []UpgradeUndefinedMeta{}}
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
			return nil, t.refusal()
		}
		// A board NEWER than this binary is not an upgrade problem — it is a stale
		// binary. Refuse loudly (schema-too-new, exit 3) rather than "downgrading"
		// it: there is no downgrade path, and inventing one would strip the very
		// fields the gate exists to protect. Recovery is `git revert` on the board.
		if t.Version > core.SchemaVersion {
			return nil, t.refusal()
		}
	}
	for _, t := range stores {
		if t.Version < rep.From {
			rep.From = t.Version
		}
		// The floor is for a store the write gate refuses. One it would stamp
		// itself (no meta.json and no shard — Store.Writable) has no old
		// layout to convert from, and upgrade stamps it as the first ordinary
		// write would.
		if t.Store.Writable() != nil && core.CheckUpgradable(t.Version) != nil {
			return nil, t.refusal()
		}
	}

	// Load every store and convert its tasks. Nothing is written.
	type loadedStore struct {
		sv         storeVersion
		view       core.Store
		idx        *core.Index
		tasks      int
		claims     int
		staleEpics []string
		// leftover: the store declares this layout, so only a record still in
		// the older shape is converted, and with none of them the store is
		// current and is not listed.
		leftover      bool
		leftoverTasks []string
	}
	var loaded []loadedStore
	for _, t := range stores {
		l := loadedStore{sv: t, view: t.Store.ForUpgrade(), leftover: t.Version == core.SchemaVersion}
		idx, err := l.view.Load()
		if err != nil {
			return nil, a.inStore(t, err)
		}
		l.idx, l.tasks = idx, len(idx.Tasks)
		if l.leftover {
			for i := range idx.Tasks {
				if len(idx.Tasks[i].V13Keys()) > 0 || lacksMeta(&idx.Tasks[i]) {
					l.leftoverTasks = append(l.leftoverTasks, idx.Tasks[i].ID)
				}
			}
			l.tasks = len(l.leftoverTasks)
		}
		l.claims = convertV14(idx)
		// Save's own refusal, asked here: it would otherwise come after this
		// store's version is raised. A store that takes no Save (writeUpgrade)
		// is not asked: a duplicate id there is lint's to report.
		if err := core.CheckUniqueIDs(idx); err != nil && (!l.leftover || l.tasks > 0) {
			if t.Path != a.Dir {
				err = inArchiveStore(err)
			}
			return nil, err
		}
		if !l.leftover {
			if l.staleEpics, err = t.Store.StaleEpicShards(); err != nil {
				return nil, a.inStore(t, err)
			}
		}
		loaded = append(loaded, l)
	}

	// Convert every store's epics, after every store's tasks are in hand: where
	// a closed epic lands asks whether it has a done task (core.Epic.ConvertV14),
	// what it loses asks which repos its tasks name, and an epic closed long ago
	// has its tasks in the archive, not on the board. "Done" is the board's own
	// done lane, whatever it is named.
	hasDone := map[string]bool{}
	var tasks []core.Task
	for _, l := range loaded {
		tasks = append(tasks, l.idx.Tasks...)
		for i := range l.idx.Tasks {
			if t := &l.idx.Tasks[i]; t.Epic != "" && t.Lane == a.Cfg.DoneLane {
				hasDone[t.Epic] = true
			}
		}
	}
	named := core.DeriveEpicRepos(tasks, nil)
	var pend []pendingUpgrade
	placedAny := false
	var overLimit []UpgradeActiveRepo
	undefined := map[string][]string{} // meta key -> the epics holding it
	for _, l := range loaded {
		// After the listing of stale shards: it names a shard that does not
		// parse by its path, which this load would not.
		conv, err := convertEpicsV14(l.view, l.leftover, a.EpicLanes(), hasDone, named)
		if err != nil {
			return nil, a.inStore(l.sv, err)
		}
		// The epics' half of the duplicate-id refusal above, and like it asked
		// only of a store whose epics are about to be written.
		if !l.leftover || len(conv.changed) > 0 {
			if err := epicIDs(l.view, l.sv.Path != a.Dir); err != nil {
				return nil, err
			}
		}
		if l.sv.Path == a.Dir {
			overLimit = activeOverLimit(conv.all, a.epicRepos(l.idx), a.EpicLanes(), a.Cfg.EpicMaxActivePerRepo)
		}
		for i := range conv.all {
			for k := range conv.all[i].Meta {
				if _, ok := a.Cfg.MetaKeys[k]; !ok {
					undefined[k] = append(undefined[k], conv.all[i].ID)
				}
			}
		}
		if l.leftover && l.tasks == 0 && len(conv.changed) == 0 {
			continue
		}
		conv.dropped.Claims = l.claims
		placedAny = placedAny || len(conv.placed) > 0
		left := l.leftoverTasks
		if l.leftover {
			for i := range conv.changed {
				left = append(left, conv.changed[i].ID)
			}
			slices.Sort(left)
		}
		pend = append(pend, pendingUpgrade{sv: l.sv, view: l.view, idx: l.idx, tasks: l.tasks, epics: conv.changed,
			dropped: conv.dropped, placed: conv.placed, leftover: left, staleEpics: l.staleEpics})
	}
	// The lanes just assigned are furrow's defaults when the board's own table
	// could not be read, and --yes would write them into every epic. Refused in
	// the preview as well: the lanes it would list are not the ones the fixed
	// board converts into.
	if placedAny {
		if err := a.epicLanesWritable(""); err != nil {
			return nil, err
		}
	}

	// A worktree copy takes no upgrade, and its preview says so too: listing
	// the stores there promised a --yes the store then refused, after the
	// run had started. With nothing to convert the copy is a no-op like any
	// current board.
	if len(pend) > 0 {
		if err := a.refuseInCopy("upgrade"); err != nil {
			return nil, err
		}
		rep.ActiveOverLimit = overLimit
		for _, k := range slices.Sorted(maps.Keys(undefined)) {
			rep.UndefinedMeta = append(rep.UndefinedMeta, UpgradeUndefinedMeta{Key: k, Epics: slices.Sorted(slices.Values(undefined[k]))})
		}
	}

	// Write each store.
	rep.Pending = len(pend) > 0 && !apply
	for _, p := range pend {
		st := UpgradeStore{
			Path: p.sv.Path, From: p.sv.Version, To: core.SchemaVersion,
			Tasks:          p.tasks,
			EpicsRewritten: p.epicsRewritten(), Dropped: p.dropped,
			EpicsByLane: a.laneCounts(p.placed), Leftover: p.leftover,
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

// lacksMeta says that a task's shard has no `meta`, the key v14 gives every
// task shard (an empty one for a task with none). The shard is in the v13
// shape though it names no v13 key: one git brought in after the upgrade, as
// from a branch cut before it. It reads as a task with no meta, so nothing
// waits on it; the Save of the next upgrade gives it the key. A task reads
// with an empty Meta all the same, and its decoder notes that the shard has
// none (Task.ShardLacksMeta).
func lacksMeta(t *core.Task) bool { return t.ShardLacksMeta() }

// writeUpgrade writes one store's conversion: the tasks, the epics a step
// changed, and the epics/ shards that are only re-spelled, through the
// upgrade's view of the store (its writes take the older layout), and the
// version last. A run stopped or killed before the last write leaves the
// store declaring its older layout: every read refuses it, naming `furrow
// upgrade`, and the next run converts the rest, since each step is a no-op on
// a shard this one already wrote. Raised first, as it was, the version had a
// killed run leave a board that declared this layout over shards in the older
// shape, which reads took at their word: an epic with no lane was listed in
// none, and `next` said only that no epic was active (t-2jx4).
//
// The calls are not one write. Where the store is guarded, a Save of several
// task shards is recorded by itself (fsstore's unfinished.go): a run killed
// inside it has those shards put back by the board's next writer, which finds
// the store still declaring its older layout. A step that is NOT a no-op on a
// shard it already wrote (a value read differently under the same key) would
// convert such a shard twice, so it needs these calls to be one write
// (fsstore.Store.Whole).
func writeUpgrade(p pendingUpgrade) error {
	// A store that already declared this layout and has no task to convert
	// takes no Save: it would respell shards the conversion has nothing to do
	// with.
	if p.sv.Version != core.SchemaVersion || p.tasks > 0 {
		if err := p.view.Save(p.idx); err != nil {
			return err
		}
	}
	for i := range p.epics {
		if err := p.view.SaveEpic(&p.epics[i]); err != nil {
			return err
		}
	}
	if err := resaveStaleShards(p.view, p.staleEpics); err != nil {
		return err
	}
	return p.sv.Store.SetBoardVersion(core.SchemaVersion)
}

// upgradeStopped answers a write that failed part-way through a store, and
// says in err what the store declares. The version is written last
// (writeUpgrade), so a store that declared an older layout still declares it,
// and the next run converts the rest. It is put back all the same: a failure
// of that last write can come after its file has landed.
//
// A store that declared this layout before the run has no version to put
// back: the next run finds the shards this one did not reach by their shape
// (Upgrade's leftover stores).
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
	prefix := fmt.Sprintf("upgrade stopped part-way, and %s still declares v%d — run `furrow upgrade --yes` again to convert the rest: ", p.sv.Path, p.sv.Version)
	if back := p.sv.Store.SetBoardVersion(p.sv.Version); back != nil {
		prefix = fmt.Sprintf("upgrade stopped part-way, and %s may declare v%d (its v%d could not be written back: %v) — restore the board with git before anything reads it, then upgrade again: ",
			p.sv.Path, core.SchemaVersion, p.sv.Version, back)
	}
	if ce := core.AsError(err); ce != nil {
		return ce.WithPrefixf("%s", prefix)
	}
	return core.Internalf("", "%s%v", prefix, err)
}

// convertV14 is the v13 -> v14 conversion, and the ONE place it lives. Save and
// resaveStaleShards only re-spell a shard in today's byte recipe; whatever v14
// changes about what a shard SAYS is done here, on the loaded index, before
// anything is written — so the preview reports the board the apply will write.
//
// v14 is furrow v12's layout, and each v12 change that moves a shard's shape
// adds its step here in the same pull request, with its line in the preview
// and in `furrow upgrade --help` (a key v14 no longer has arrives parked in
// the record's extras — the passthrough — and is consumed by name in core,
// which owns extras; an epic step loads the epics beside the index, before any
// write, through the same Store.ForUpgrade view — every other load refuses a
// board below this layout).
// Every step must be a no-op on a shard already in the v14 shape. A step that
// writes a body goes through App.saveBody on the hot store: `furrow sync`
// commits a tracked body only when the body journal names it (t-gqe6).
//
// The proof a step is right is TestUpgradeTurnsTheV13BoardIntoTheFrozenBoard:
// testdata/board-v13 is a board a v13 furrow wrote, and upgrading it must give
// fsstore's frozen board byte for byte. Its doc comment has the recipe for
// moving both.
//
// Steps so far: each epic's own (core.Epic.ConvertV14 — `pinned` and `repos`
// dropped; `active`, `standing` and the open/closed reading of `closed` turned
// into the epic's lane), in convertEpicsV14; and each task's own
// (core.Task.ConvertV14 — `claim` dropped), here. claims is how many tasks held
// one.
func convertV14(idx *core.Index) (claims int) {
	for i := range idx.Tasks {
		if idx.Tasks[i].ConvertV14().Claimed {
			claims++
		}
	}
	return claims
}

// epicsV14 is what convertEpicsV14 did to one store's epics.
type epicsV14 struct {
	all     []core.Epic    // every epic of the store, as it reads afterwards
	changed []core.Epic    // the epics a step changed, as the apply will save them
	dropped UpgradeDropped // what the step left behind
	placed  map[string]int // lane -> the epics the step put there
}

// convertEpicsV14 is convertV14 for the epics: it loads the store's epics
// through view (Store.ForUpgrade — the one load that reads a v13 board), runs
// each epic's own step (core.Epic.ConvertV14) and returns what it did. Nothing
// is written here.
//
// lanes is the board's epic lane roles, and hasDone the ids of the epics with
// at least one done task anywhere on the board — the two things the step
// reads beyond the epic itself. named is the repos each epic's tasks name,
// anywhere on the board: a declared repo outside them is lost.
//
// leftover is a store that already declares v14: there the step runs only on
// an epic still carrying a v13 key. One without is a v14 epic, and has nothing
// to convert.
func convertEpicsV14(view core.Store, leftover bool, lanes core.EpicLanes, hasDone map[string]bool, named map[string]core.EpicRepos) (epicsV14, error) {
	out := epicsV14{dropped: UpgradeDropped{ReposLost: []UpgradeLostRepos{}}}
	epics, err := view.LoadEpics()
	if err != nil {
		return out, err
	}
	for i := range epics {
		if leftover && len(epics[i].V13Keys()) == 0 {
			continue
		}
		step := epics[i].ConvertV14(lanes, hasDone[epics[i].ID])
		if step.Changed {
			out.changed = append(out.changed, epics[i])
		}
		if step.Pinned {
			out.dropped.Pinned++
		}
		out.dropped.ReposDeclared += len(step.Repos)
		lost := slices.DeleteFunc(step.Repos, func(r string) bool {
			return anyRepoMatch(named[epics[i].ID].Member, []string{r})
		})
		if len(lost) > 0 {
			out.dropped.ReposLost = append(out.dropped.ReposLost,
				UpgradeLostRepos{ID: epics[i].ID, Title: epics[i].Title, Lane: epics[i].Lane, Repos: lost})
		}
		if step.Lane != "" {
			if out.placed == nil {
				out.placed = map[string]int{}
			}
			out.placed[step.Lane]++
		}
	}
	out.all = epics
	// The epics still open first, wherever the board's order puts its closed
	// lanes: a repo a closed epic loses is history, one an open epic loses is
	// work. Then by lane, as every listing of epics goes.
	place := func(e UpgradeLostRepos) int {
		if lanes.IsClosed(e.Lane) {
			return len(lanes.Order) + 1 + lanes.Rank(e.Lane)
		}
		return lanes.Rank(e.Lane)
	}
	slices.SortFunc(out.dropped.ReposLost, func(a, b UpgradeLostRepos) int {
		return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// activeOverLimit is the repos that more epics of the active lane use than the
// limit allows: lint's epic-multi-active, asked of the converted board. Never
// nil, so the JSON key is always an array.
func activeOverLimit(epics []core.Epic, repos map[string]core.EpicRepos, lanes core.EpicLanes, limit int) []UpgradeActiveRepo {
	out := []UpgradeActiveRepo{}
	for _, u := range core.OverActiveLimit(core.ActiveEpicsByRepo(epics, repos, lanes), limit) {
		out = append(out, UpgradeActiveRepo{Repo: u.Repo, Limit: limit, Epics: u.Epics})
	}
	return out
}

// laneCounts is placed as the report lists it: the board's [epic.lanes] order,
// the lanes that took an epic only. Never nil, so the JSON key is always an
// array.
func (a *App) laneCounts(placed map[string]int) []UpgradeLaneCount {
	out := []UpgradeLaneCount{}
	for _, l := range a.EpicLanes().Order {
		if n := placed[l]; n > 0 {
			out = append(out, UpgradeLaneCount{Lane: l, Count: n})
		}
	}
	return out
}

// inStore names the archive store in an error one of its loads returned
// (inArchive); the hot store's is already whole.
func (a *App) inStore(t storeVersion, err error) error {
	if t.Path == a.Dir {
		return err
	}
	return inArchive(err)
}

// resaveStaleShards puts every listed epic shard through today's marshaller.
// Save does this for tasks on any write (it rewrites a shard whose bytes
// moved from the canonical form); an epic shard is written only by an edit to
// that epic, so without this pass an epic made before a key became required
// keeps lacking it across every upgrade and reads back as `"deps": null`. A
// record gone since the listing is skipped.
func resaveStaleShards(s core.Store, epics []string) error {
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
