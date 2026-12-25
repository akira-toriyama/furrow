// Package fsstore is the ONLY package that touches the filesystem for furrow's
// store. Everything else reaches it through the core.Store interface. Keeping
// os/filepath confined here is what lets the rest of the code be tested without
// a disk (see internal/store/memstore).
package fsstore

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// Store reads and writes a .furrow directory laid out as per-task shards:
// tasks/<id>.json (one metadata file per task), bodies/<id>.md (its prose), and
// meta.json (the one board-wide schema version). There is NO index.json — that
// monolithic array was abolished so two operators adding tasks on separate
// worktrees touch disjoint files and never git-conflict. The Store is
// constructed with the config-derived values it needs (the id prefixes and
// width for NextID/NextEpicID) so it never imports config.
type Store struct {
	root       string // absolute path to the .furrow directory
	laneOrder  []string
	idPrefix   string
	epicPrefix string
	idLen      int
	// refuse, when set, is what every mutating method returns instead of
	// writing (RefuseWrites).
	refuse error
	// upgrading turns the older-board read refusal off (ForUpgrade).
	upgrading bool
	// guard records a write of several files while it runs (GuardWrites). A
	// pointer, so the ForUpgrade twin records in the same one.
	guard *writeGuard
	// cut is asked before each file changes (CutWrites); nil outside tests.
	cut func(path string) error
}

// compile-time proof fsstore satisfies the port.
var _ core.Store = (*Store)(nil)

// New builds a Store rooted at the given .furrow directory.
func New(root string, laneOrder []string, idPrefix, epicPrefix string, idLen int) *Store {
	return &Store{root: root, laneOrder: laneOrder, idPrefix: idPrefix, epicPrefix: epicPrefix, idLen: idLen, guard: &writeGuard{}}
}

func (s *Store) tasksDir() string          { return filepath.Join(s.root, "tasks") }
func (s *Store) taskPath(id string) string { return filepath.Join(s.tasksDir(), id+".json") }
func (s *Store) metaPath() string          { return filepath.Join(s.root, "meta.json") }
func (s *Store) bodiesDir() string         { return filepath.Join(s.root, "bodies") }
func (s *Store) bodyPath(id string) string {
	return filepath.Join(s.bodiesDir(), id+".md")
}
func (s *Store) assetsDir() string         { return filepath.Join(s.bodiesDir(), "assets") }
func (s *Store) epicsDir() string          { return filepath.Join(s.root, "epics") }
func (s *Store) epicPath(id string) string { return filepath.Join(s.epicsDir(), id+".json") }

// BodyFile returns the absolute path of bodies/<id>.md for the CLI to hand to
// $EDITOR. It does not create the file.
func (s *Store) BodyFile(id string) string {
	if abs, err := filepath.Abs(s.bodyPath(id)); err == nil {
		return abs
	}
	return s.bodyPath(id)
}

// Load folds every tasks/<id>.json shard into one in-memory Index (meta.json is
// LoadMeta's, not read here). A missing tasks/ is not an error — a fresh
// .furrow returns an empty, well-formed Index so `furrow add` works day one.
// Shards are read in filename order (== id order), which is deterministic; the
// app canonicalizes into display order (lane->priority->id) afterward. The fold
// keeps every shard as a separate array entry, so a duplicate id introduced by a
// hand-edit surfaces to `furrow lint` rather than being silently merged.
//
// It refuses a board that does not declare this binary's layout
// (core.CheckReadable): a newer one, and an older one too.
func (s *Store) Load() (*core.Index, error) {
	if err := s.readable(); err != nil {
		return nil, err
	}
	return s.load()
}

// ForUpgrade returns this store as `furrow upgrade` reads it: the same
// directory with the older-board refusal off, so Load and the epic loads
// answer on a board below this binary's layout (a newer one is still
// refused). What they return is in the OLDER shape wherever that shape
// differs — a key this layout no longer has is parked in the record's extras —
// so nothing but the upgrade's conversion may read through it. Writes are
// gated as ever.
func (s *Store) ForUpgrade() core.Store {
	c := *s
	c.upgrading = true
	return &c
}

// readable is the read gate, asked by every load of a shard (tasks, epics,
// repos): nil for a board on this binary's layout and for a fresh store (no
// declared version and no task shard — the store the first write stamps),
// else core.CheckReadable's refusal. Bodies and assets are free text and are
// not gated; no read reaches one without loading a shard first.
func (s *Store) readable() error {
	ver, err := s.BoardVersion()
	if err != nil {
		return err
	}
	if s.upgrading {
		return core.CheckSchemaVersion(ver)
	}
	if ver == 0 {
		ids, err := s.ListTaskIDs()
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
	}
	return core.CheckReadable(ver)
}

func (s *Store) load() (*core.Index, error) {
	entries, err := os.ReadDir(s.tasksDir())
	if os.IsNotExist(err) {
		return &core.Index{Tasks: []core.Task{}}, nil
	}
	if err != nil {
		return nil, core.Internalf("index", "read tasks/: %v", err)
	}
	idx := &core.Index{}
	tasks := make([]core.Task, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.tasksDir(), e.Name()))
		if err != nil {
			return nil, core.Internalf("index", "read shard %s: %v", e.Name(), err)
		}
		t, err := core.UnmarshalTask(b)
		if err != nil {
			return nil, shardErr("tasks", e.Name(), err)
		}
		tasks = append(tasks, *t)
		// Remember the shard as read, under its FILENAME: Save deletes and
		// rewrites only what this index has met (see Save), and a misnamed shard
		// is met under the name it has, not the id it carries.
		idx.MarkSeen(strings.TrimSuffix(e.Name(), ".json"), b)
	}
	idx.Tasks = tasks
	return idx, nil
}

// BoardVersion returns the layout version meta.json DECLARES — the board's own
// number, never this binary's. 0 means the file is absent (a fresh store, or one
// predating meta.json); an unreadable file is an error.
//
// The old code defaulted BOTH of those cases to core.SchemaVersion, which
// quietly disabled the version gate: a corrupt meta.json made any binary believe
// the board was exactly as new as itself. A version we cannot read is a question
// for the operator, not something to guess.
func (s *Store) BoardVersion() (int, error) {
	m, err := s.LoadMeta()
	if err != nil {
		return 0, err
	}
	return m.SchemaVersion, nil
}

// LoadMeta reads meta.json whole — the declared version AND the unknown top-level
// keys the passthrough parked. An absent file is a zero-valued Meta (version 0),
// which is what gives BoardVersion its "0 means absent" contract; an unreadable
// one is an error, never a guess.
//
// Everything that touches meta.json goes through here: one parse, one error
// message, and no second place that could decide to fall back to "whatever
// version this binary is" — the fallback that silently disabled the gate on
// 2026-07-13.
func (s *Store) LoadMeta() (*core.Meta, error) {
	// #nosec G304 -- metaPath is a furrow-internal store path, not attacker-supplied.
	b, err := os.ReadFile(s.metaPath())
	if os.IsNotExist(err) {
		return &core.Meta{}, nil
	}
	if err != nil {
		return nil, core.Internalf("meta", "read meta.json: %v", err)
	}
	m, err := core.UnmarshalMeta(b)
	if err != nil {
		return nil, core.Internalf("meta", "meta.json is unreadable: %v — restore it from git", err)
	}
	return m, nil
}

// Writable answers "may this binary write this board?" without touching it —
// the predicate half of gateWrite, so `furrow board` / `furrow lint` / the
// archive flow can ask the question without performing the write.
//
// A GENUINELY fresh store — no version AND no shards — is writable: there is no
// prior layout to misrepresent, so the first write may stamp it. That is `furrow
// init`, and it is how .furrow/archive/ comes into being on its first archive. A
// store with shards but NO meta.json is the opposite: a board of unknown layout,
// and stamping it with our version would be a lie — refuse.
func (s *Store) Writable() error {
	v, err := s.BoardVersion()
	if err != nil {
		return err
	}
	if v == 0 {
		ids, err := s.ListTaskIDs()
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil // fresh: the one board a write may stamp
		}
	}
	return core.CheckWritable(v) // v == 0 here means "shards but no meta" -> refuse
}

// RefuseWrites makes every mutating method return err and write nothing. It is
// for a refusal the store cannot derive from its own bytes — the opener knows
// this directory must not be written (a git worktree's copy of a board). It is
// kept out of Writable on purpose: that answers the SCHEMA question, and
// `furrow board` reports a non-nil answer there as an outdated layout.
func (s *Store) RefuseWrites(err error) { s.refuse = err }

// gateWrite is the check every mutating method runs first, and the enforcement
// half of Writable: refuse, or (on a genuinely fresh store) stamp meta.json so
// the board declares the layout it is about to be written in.
//
// It guards the WHOLE store, not just the task shards, because a board this
// binary may not write has to take no write at all. An epic shard written
// onto a board that predates epics would plant a kind that board never
// promised, which is the very lie the shard gate exists to prevent, just
// through a different door. And a body/asset write that succeeded
// while its shard write was refused would leave an orphan behind, so a refusal
// would not be total.
//
// SetBoardVersion is the sole exemption from this gate; it is the raiser.
func (s *Store) gateWrite() error {
	if s.refuse != nil {
		return s.refuse
	}
	if err := s.Writable(); err != nil {
		return err
	}
	v, err := s.BoardVersion()
	if err != nil {
		return err
	}
	if v == 0 {
		if err := os.MkdirAll(s.root, 0o755); err != nil {
			return core.Internalf("meta", "create %s: %v", s.root, err)
		}
		return s.SetBoardVersion(core.SchemaVersion)
	}
	return nil
}

// SetBoardVersion stamps meta.json with a layout version, through the single
// marshaller path like every other write. This is the ONLY way a board's version
// ever moves: `furrow upgrade` calls it, ordinary mutations never do (they are
// all behind gateWrite, which this deliberately skips). Raising it is a flag day
// — every binary still on the old layout (a pinned CI's included) loses write
// access to this board the moment it lands.
func (s *Store) SetBoardVersion(v int) error {
	if s.refuse != nil {
		return s.refuse
	}
	// Read the meta we are about to raise, rather than building a fresh one: a
	// fresh core.Meta carries no unknown keys, so writing it would EAT anything a
	// newer furrow had put in meta.json. `furrow upgrade` — the one command whose
	// whole job is to move a board forward — would be the thing that destroys the
	// forward-compatible keys. Read, raise, write back (core/passthrough.go).
	m, err := s.LoadMeta() // absent file -> zero Meta, which is the fresh-store case
	if err != nil {
		return err
	}
	m.SchemaVersion = v

	b, err := core.MarshalMeta(m)
	if err != nil {
		return err
	}
	return s.writeIfChanged(s.metaPath(), b)
}

// PruneMetaExtras drops meta.json's unknown keys — the tidy prune's meta arm.
// The version comes back exactly as LoadMeta read it (raising is
// SetBoardVersion's monopoly), and the write is gated like every ordinary
// mutation: a board this binary may not write keeps its parked keys too. On a
// meta with nothing parked it writes nothing and reports nil.
func (s *Store) PruneMetaExtras() ([]string, error) {
	m, err := s.LoadMeta()
	if err != nil {
		return nil, err
	}
	keys := m.ClearExtras()
	if len(keys) == 0 {
		return nil, nil
	}
	if err := s.gateWrite(); err != nil {
		return nil, err
	}
	b, err := core.MarshalMeta(m)
	if err != nil {
		return nil, err
	}
	if err := s.writeIfChanged(s.metaPath(), b); err != nil {
		return nil, err
	}
	return keys, nil
}

// Save splits the index into per-task shards under tasks/ and deletes the shards
// this index loaded and no longer holds. It does NOT write meta.json — it READS
// it (gateWrite), and the only board it may stamp is a genuinely fresh one. Four
// properties matter:
//   - The board's layout version is an input, never an output: an ordinary write
//     never raises it. That one line — stamping meta.json with the binary's
//     version on every Save — is what took the shared board down on 2026-07-13.
//   - Determinism/no churn: each shard is serialized via the single
//     core.MarshalTask path and written ONLY when its bytes differ from disk, so
//     re-saving an untouched board rewrites nothing (zero git churn).
//   - Only what THIS index changed: a task is rewritten only when its bytes
//     moved from what Load read (Index.Seen), and a shard is deleted only when
//     Load met it and the index dropped it — never "every file the index does
//     not name". The store itself takes no lock — the board lock is the
//     app's (app.LockBoard), and a writer that holds none still exists: an
//     older binary, a filesystem that cannot lock, a hand edit — so two
//     processes can sit between each other's Load and Save; the old sweep
//     (ListTaskIDs minus the index)
//     deleted every shard the other process had just added — ten concurrent
//     `furrow add` on one board left ZERO shards and ten exit 0s — and the old
//     compare-against-disk rewrite put a stale copy over the other's edit of a
//     task this process never touched. A shard this index has not met belongs
//     to someone else and is left exactly as found.
//   - Atomicity: every file is written tmp+rename, so a crash never leaves a
//     half-written shard. A change of one shard (the common case) is therefore
//     whole. A change of several is whole on a guarded store, which is every
//     store whose writer holds the board lock: the write is recorded, and one
//     that stops part-way — a kill, a failed disk — is undone, here or by the
//     next writer, so the same command can be run again (unfinished.go). On
//     an unguarded store it is whole per shard only.
//   - Order: a shard this index never met — a task the write creates — is
//     written before a shard it changes. A write that makes one task out of
//     another (a close hands its repeat rule to the occurrence it mints) then
//     stops, where nothing undoes it, with the rule on both tasks, which lint
//     reports (repeat-fork), and never on neither: the other order closed the
//     task, lost the occurrence and ended the series at exit 0 (t-0b42).
//
// Afterward the index has met exactly what it wrote, so a second Save of the
// same index (drop a task, Save again) still deletes — a literal Index that was
// never loaded starts out having met nothing, and its first Save deletes nothing.
//
// index.json is never read or written — the abolished monolith stays abolished.
func (s *Store) Save(idx *core.Index) error {
	// The write gate. The board's declared version is an INPUT here, never an
	// output: this binary writes only a board that already speaks its exact
	// layout. Too new -> refuse (we'd strip fields we don't know). Too old ->
	// refuse (we'd write fields the board never promised, and silently perform a
	// flag day that locks out every pinned reader — the 2026-07-13 outage).
	if err := core.CheckSave(idx, s.gateWrite); err != nil {
		return err
	}
	if err := os.MkdirAll(s.tasksDir(), 0o755); err != nil {
		return core.Internalf("index", "create tasks/: %v", err)
	}

	// Decide the whole change before any of it is written: a write that is
	// recorded names every file ahead of the first one.
	type shard struct {
		id   string
		data []byte
	}
	var created, changed []shard
	want := make(map[string]bool, len(idx.Tasks))
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		want[t.ID] = true
		data, err := core.MarshalTask(t)
		if err != nil {
			return err
		}
		prev, met := idx.Seen(t.ID)
		if met && bytes.Equal(prev, data) {
			continue // untouched by this index: whatever is on disk now stands
		}
		// Comparing with the disk first is what makes a no-op Save produce
		// zero git churn: an unchanged shard keeps its contents and mtime.
		// #nosec G304 -- a store path built from a validated id.
		if cur, err := os.ReadFile(s.taskPath(t.ID)); err == nil && bytes.Equal(cur, data) {
			idx.MarkSeen(t.ID, data)
			continue
		}
		if met {
			changed = append(changed, shard{t.ID, data})
		} else {
			created = append(created, shard{t.ID, data})
		}
	}
	writes := append(created, changed...)

	// The shards this index met and let go of (done->archive, rm, a misnamed
	// shard now living under its id's own path) — and only those.
	//
	// A stem that differs from a wanted id only by letter case is, on a
	// case-insensitive filesystem (macOS's default), the SAME file the id's
	// path resolves to, so unlinking the stem would unlink the only copy. Its
	// spelling is fixed instead (respellShard).
	type alias struct{ stem, id string }
	var respelled []alias
	var dropped []string
	for _, stem := range idx.SeenStems() {
		if want[stem] {
			continue
		}
		if id := s.caseAliasOf(stem, want); id != "" {
			respelled = append(respelled, alias{stem, id})
		} else {
			dropped = append(dropped, stem)
		}
	}

	write := func() error {
		// Respell first, outside the record. A respelling changes no byte, so
		// there is nothing to put back; and ahead of the first change, a stop
		// inside one leaves the board as the write found it, that shard under
		// another name aside (respellShard).
		for _, a := range respelled {
			if err := s.reach(s.taskPath(a.stem)); err != nil {
				return err
			}
			if err := s.respellShard(a.stem, a.id); err != nil {
				return err
			}
			idx.Forget(a.stem)
		}
		noted := make([]change, 0, len(writes)+len(dropped))
		for _, w := range writes {
			noted = append(noted, change{path: s.taskPath(w.id), data: w.data})
		}
		for _, stem := range dropped {
			noted = append(noted, change{path: s.taskPath(stem), gone: true})
		}
		if err := s.recordBefore(noted...); err != nil {
			return err
		}
		for _, w := range writes {
			if err := s.reach(s.taskPath(w.id)); err != nil {
				return err
			}
			if err := WriteFileAtomic(s.taskPath(w.id), w.data); err != nil {
				return err
			}
			s.remark(idx, w.id, w.data)
		}
		for _, stem := range dropped {
			if err := s.reach(s.taskPath(stem)); err != nil {
				return err
			}
			if err := os.Remove(s.taskPath(stem)); err != nil && !os.IsNotExist(err) {
				return core.Internalf(stem, "delete stale shard: %v", err)
			}
			s.remark(idx, stem, nil)
		}
		return nil
	}
	return s.several(len(writes)+len(dropped)+len(respelled), write)
}

// several runs a store call that changes n files: as one recorded write when
// there is more than one (Whole), since a single file is whole by its rename.
func (s *Store) several(n int, write func() error) error {
	if n < 2 {
		return write()
	}
	return s.Whole(write)
}

// caseAliasOf returns the wanted id whose shard path is the same file as stem's
// (the two spellings differ only by case and the filesystem folds case), or ""
// when stem's file is its own. Ids are ASCII, so a case fold is the only alias
// a filesystem can create between two distinct stems.
func (s *Store) caseAliasOf(stem string, want map[string]bool) string {
	stemInfo, err := os.Stat(s.taskPath(stem))
	if err != nil {
		return ""
	}
	for id := range want {
		if id == stem || !strings.EqualFold(id, stem) {
			continue
		}
		if idInfo, err := os.Stat(s.taskPath(id)); err == nil && os.SameFile(stemInfo, idInfo) {
			return id
		}
	}
	return ""
}

// respellShard renames the directory entry stem to id's canonical spelling
// through a third name: POSIX lets a rename between two spellings of one
// entry do nothing. (APFS performs it, measured 2026-12-24; no other
// case-folding filesystem was measured.) The third name is a shard's own: it
// ends in ".json", so a run that stops between the two renames leaves the
// task where every read finds it, in a shard not named for its id, which the
// next Save files under tasks/<id>.json as it does any such shard. The name
// used to be one no read looks at (.tmp-respell-<id>), and a stop there left
// a board without the task and nothing to say so (t-ayx8).
func (s *Store) respellShard(stem, id string) error {
	via := s.taskPath(id + ".respell")
	if err := os.Rename(s.taskPath(stem), via); err != nil {
		return core.Internalf(stem, "respell shard: %v", err)
	}
	if err := s.reach(s.taskPath(id)); err != nil {
		return err
	}
	if err := os.Rename(via, s.taskPath(id)); err != nil {
		return core.Internalf(id, "respell shard: %v", err)
	}
	return nil
}

// writeIfChanged writes data atomically only when it differs from what is on
// disk. Comparing bytes first is what makes a no-op Save produce zero git churn:
// an unchanged shard keeps its exact contents and mtime.
func (s *Store) writeIfChanged(path string, data []byte) error {
	// #nosec G304 -- path is a furrow-internal store path (store dir joined
	// with a validated id), read back only to compare against what we are
	// about to write; not attacker-influenced.
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	return s.atomicWrite(path, data)
}

// LoadEpic returns the epic with this id, or ok=false when no shard exists. The
// per-epic twin of loading a task shard.
func (s *Store) LoadEpic(id string) (*core.Epic, bool, error) {
	if err := s.readable(); err != nil {
		return nil, false, err
	}
	// #nosec G304 -- epicPath is a furrow-internal store path (epics/ joined with
	// an id), not attacker-supplied.
	b, err := os.ReadFile(s.epicPath(id))
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, core.Internalf(id, "read epic shard: %v", err)
	}
	e, err := core.UnmarshalEpic(b)
	if err != nil {
		return nil, false, shardErr("epics", id+".json", err)
	}
	return e, true, nil
}

// LoadEpics returns every epic, sorted by ID. A missing epics/ dir yields nil (a
// board that has never declared an epic), not an error.
func (s *Store) LoadEpics() ([]core.Epic, error) {
	if err := s.readable(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.epicsDir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, core.Internalf("epics", "read epics/: %v", err)
	}
	var epics []core.Epic
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		// #nosec G304 -- epics/ entry path is store-internal, not attacker-supplied.
		b, err := os.ReadFile(filepath.Join(s.epicsDir(), e.Name()))
		if err != nil {
			return nil, core.Internalf("epics", "read epic shard %s: %v", e.Name(), err)
		}
		ep, err := core.UnmarshalEpic(b)
		if err != nil {
			return nil, shardErr("epics", e.Name(), err)
		}
		epics = append(epics, *ep)
	}
	sort.Slice(epics, func(i, j int) bool { return epics[i].ID < epics[j].ID })
	return epics, nil
}

// SaveEpic writes one epic shard via the single core.MarshalEpic path,
// atomically and only when its bytes changed (zero git churn on a no-op).
//
// It is gated on the board's layout version for the same reason Save is: an
// outdated board takes no write of ANY shard kind. A gate that covered
// tasks but not epics would let a stale board be mutated through its newest
// entity — the exact shape of the 2026-07-13 outage, one door further along.
//
// An epic with no id is refused with it (core.CheckSaveEpic).
func (s *Store) SaveEpic(e *core.Epic) error {
	if err := core.CheckSaveEpic(e, s.gateWrite); err != nil {
		return err
	}
	if err := os.MkdirAll(s.epicsDir(), 0o755); err != nil {
		return core.Internalf(e.ID, "create epics/: %v", err)
	}
	data, err := core.MarshalEpic(e)
	if err != nil {
		return err
	}
	return s.writeIfChanged(s.epicPath(e.ID), data)
}

// DeleteEpic removes epics/<id>.json; absent is not an error (DeleteBody's
// contract), so a re-run after a partial removal is idempotent.
func (s *Store) DeleteEpic(id string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}
	if err := s.remove(s.epicPath(id)); err != nil {
		return core.Internalf(id, "delete epic shard: %v", err)
	}
	return nil
}

// ListEpicIDs returns the filename stems of epics/<id>.json, sorted — the
// epics/ twin of ListTaskIDs. A missing epics/ dir yields nil, not an error.
func (s *Store) ListEpicIDs() ([]string, error) {
	return s.listStems(s.epicsDir(), ".json")
}

// StaleEpicShards names the epics whose shard differs from what MarshalEpic
// writes for it (core.Store has the contract). A shard that does not parse
// fails the call, as it fails LoadEpics.
func (s *Store) StaleEpicShards() ([]string, error) {
	return staleShards(s.epicsDir(), "epics", func(stem string, b []byte) (string, []byte, error) {
		e, err := core.UnmarshalEpic(b)
		if err != nil || e.ID != stem {
			return "", nil, err
		}
		data, err := core.MarshalEpic(e)
		return e.ID, data, err
	})
}

// staleShards walks dir's *.json shards and returns the name of each whose
// bytes differ from canon's. canon decodes a shard and re-encodes it, giving
// the record's name and canonical bytes; an empty name skips the shard (its
// filename stem is not the one its content would be saved under). A missing
// dir has no shards.
func staleShards(dir, kind string, canon func(stem string, b []byte) (name string, data []byte, err error)) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, core.Internalf(kind, "read %s/: %v", kind, err)
	}
	var stale []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		// #nosec G304 -- a store-internal shard path, not attacker-supplied.
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, core.Internalf(kind, "read %s shard %s: %v", kind, e.Name(), err)
		}
		name, data, err := canon(strings.TrimSuffix(e.Name(), ".json"), b)
		if err != nil {
			// The caller refuses a flag day on this.
			return nil, shardErr(kind, e.Name(), err)
		}
		if name != "" && !bytes.Equal(b, data) {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	return stale, nil
}

// shardErr says WHICH shard a failure is about: core's decoders see bytes, not
// files, and their error alone names none — on a board of hundreds, a shard
// git left conflict markers in could only be found by bisecting. The message
// leads with the file, store-relative as lint spells it (core.TaskPath,
// core.EpicPath); which store that is only the caller knows, so the archive's
// reader completes it. The subject is the file's stem, the id the shard is
// filed under.
func shardErr(dir, file string, err error) error {
	where := dir + "/" + file
	ce := core.AsError(err)
	if ce == nil {
		return core.Internalf(strings.TrimSuffix(file, ".json"), "%s: %v", where, err)
	}
	ce = ce.WithPrefixf("%s: ", where)
	ce.Subject = strings.TrimSuffix(file, ".json")
	ce.Msg += " — repair that file, or restore it from git"
	return ce
}

// NextEpicID returns a fresh random epic id: the configured epic prefix plus a
// random Crockford-base32 suffix, e.g. "e-k3m9". Same collision-resistance
// argument as NextID (no shared counter); the app verifies the id isn't already
// in the store, and `furrow lint` flags a duplicate as a backstop.
func (s *Store) NextEpicID() (string, error) {
	return core.RandomID(s.epicPrefix, s.idLen, rand.Reader)
}

// LoadBody returns bodies/<id>.md, or "" when absent (a task may legitimately
// have an empty body until someone writes one).
func (s *Store) LoadBody(id string) (string, error) {
	b, err := os.ReadFile(s.bodyPath(id))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", core.Internalf(id, "read body: %v", err)
	}
	return string(b), nil
}

// SaveBody writes bodies/<id>.md atomically, creating bodies/ as needed.
func (s *Store) SaveBody(id, content string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := os.MkdirAll(s.bodiesDir(), 0o755); err != nil {
		return core.Internalf(id, "create bodies/: %v", err)
	}
	return s.atomicWrite(s.bodyPath(id), []byte(content))
}

// SaveBodies writes every body in two phases — stage each one to a temp file
// (the part that can fail: space, permissions), then rename them all — so a
// staging failure leaves no body changed and no temp behind. See the port doc
// for why a loop of SaveBody was not that. Keys are written in sorted order,
// which is only for determinism of which failure is reported first. A process
// that dies between two renames is what the record is for (several).
func (s *Store) SaveBodies(bodies map[string]string) error {
	if len(bodies) == 0 {
		return nil
	}
	if err := s.gateWrite(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.bodiesDir(), 0o755); err != nil {
		return core.Internalf("", "create bodies/: %v", err)
	}
	ids := make([]string, 0, len(bodies))
	for id := range bodies {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return s.several(len(ids), func() error {
		noted := make([]change, 0, len(ids))
		for _, id := range ids {
			noted = append(noted, change{path: s.bodyPath(id), data: []byte(bodies[id])})
		}
		if err := s.recordBefore(noted...); err != nil {
			return err
		}
		staged := make([]stagedFile, 0, len(ids))
		committed := false
		defer func() {
			if !committed {
				for _, f := range staged {
					_ = os.Remove(f.tmp)
				}
			}
		}()
		for _, id := range ids {
			f, err := stage(s.bodyPath(id), []byte(bodies[id]))
			if err != nil {
				return err
			}
			staged = append(staged, f)
		}
		for _, f := range staged {
			if err := s.reach(f.path); err != nil {
				return err
			}
			if err := os.Rename(f.tmp, f.path); err != nil {
				return core.Internalf("", "rename temp -> %s: %v", f.path, err)
			}
		}
		committed = true
		return nil
	})
}

// BodyExists reports whether bodies/<id>.md is present.
func (s *Store) BodyExists(id string) bool {
	_, err := os.Stat(s.bodyPath(id))
	return err == nil
}

// HasTaskShard reports whether tasks/<id>.json is on disk: a filename probe
// with no parse and no read gate, so a corrupt shard, a newer layout, or a
// store path that is not a directory cannot fail it. Only a stat the OS
// refuses does (a permission): the probe guards an id, and a guard that cannot
// look must not guess. It answers the mint's "is this id retired to
// archive/?" (App.uniqueIDExcluding); a misnamed shard is invisible to it, and
// lint's shard-misnamed and duplicate-id cover that case.
func (s *Store) HasTaskShard(id string) (bool, error) {
	_, err := os.Stat(s.taskPath(id))
	switch {
	case err == nil:
		return true, nil
	case os.IsNotExist(err), errors.Is(err, syscall.ENOTDIR): // no directory, so no shard under it
		return false, nil
	default:
		return false, core.Internalf(id, "stat task shard: %v", err)
	}
}

// SaveAsset copies data into bodies/assets/<id>-<sanitized name>, picking a
// collision-free basename so an existing asset is never overwritten, and returns
// the final basename. The write is atomic (temp + rename), mirroring SaveBody.
func (s *Store) SaveAsset(id, srcName string, data []byte) (string, error) {
	if err := s.gateWrite(); err != nil {
		return "", err
	}

	if err := os.MkdirAll(s.assetsDir(), 0o755); err != nil {
		return "", core.Internalf(id, "create bodies/assets/: %v", err)
	}
	there, err := os.ReadDir(s.assetsDir())
	if err != nil {
		return "", core.Internalf(id, "read bodies/assets/: %v", err)
	}
	base := id + "-" + core.SanitizeAssetName(srcName)
	taken := make(map[string]bool, len(there))
	for _, e := range there {
		taken[core.FoldAssetName(e.Name())] = true
	}
	name := core.NextAssetName(base, func(cand string) bool { return taken[core.FoldAssetName(cand)] })
	if err := s.atomicWrite(filepath.Join(s.assetsDir(), name), data); err != nil {
		return "", err
	}
	return name, nil
}

// LoadAsset returns the bytes of bodies/assets/<name>. Missing is a NotFound
// error (archive lists first, so absence here is unexpected).
func (s *Store) LoadAsset(name string) ([]byte, error) {
	// #nosec G304 -- name is a store-internal asset name under assetsDir; the
	// path stays within furrow's own store, not attacker-supplied.
	data, err := os.ReadFile(filepath.Join(s.assetsDir(), name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, core.NotFound(name)
		}
		return nil, core.Internalf(name, "read asset: %v", err)
	}
	return data, nil
}

// SaveAssetRaw writes data to bodies/assets/<name> with the EXACT basename (no
// sanitize, no collision-avoidance), atomically — used by archive to move an
// asset while preserving its filename. (SaveAsset is the attach path, which
// derives a fresh collision-free name instead.)
func (s *Store) SaveAssetRaw(name string, data []byte) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := os.MkdirAll(s.assetsDir(), 0o755); err != nil {
		return core.Internalf(name, "create bodies/assets/: %v", err)
	}
	return s.atomicWrite(filepath.Join(s.assetsDir(), name), data)
}

// DeleteAsset removes bodies/assets/<name>. Absent is not an error (mirrors
// DeleteBody), so a re-run after a partial archive is idempotent.
func (s *Store) DeleteAsset(name string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := s.remove(filepath.Join(s.assetsDir(), name)); err != nil {
		return core.Internalf(name, "delete asset: %v", err)
	}
	return nil
}

// DeleteBody removes bodies/<id>.md (used by archive). Absent is not an error.
func (s *Store) DeleteBody(id string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := s.remove(s.bodyPath(id)); err != nil {
		return core.Internalf(id, "delete body: %v", err)
	}
	return nil
}

// ListBodyIDs returns the ids of every bodies/<id>.md, sorted, for the
// tasks<->body 1:1 lint check.
func (s *Store) ListBodyIDs() ([]string, error) {
	return s.listStems(s.bodiesDir(), ".md")
}

// ListTaskIDs returns the id of every tasks/<id>.json shard, sorted. lint uses
// it (paired with ListBodyIDs) to check the tasks/<->bodies/ 1:1 mapping and to
// confirm each shard's filename matches the id it carries — both by pure
// directory enumeration, no parse.
func (s *Store) ListTaskIDs() ([]string, error) {
	return s.listStems(s.tasksDir(), ".json")
}

// ListAssets returns every file under bodies/assets/ as name+size, sorted by
// name, for lint's orphan/oversized checks. Enumeration only — contents are not
// read. A missing bodies/assets/ dir yields nil and no error, so lint works on a
// board that never attached anything (mirroring listStems).
func (s *Store) ListAssets() ([]core.AssetInfo, error) {
	entries, err := os.ReadDir(s.assetsDir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, core.Internalf("assets", "read bodies/assets: %v", err)
	}
	var assets []core.AssetInfo
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), tempPrefix) {
			continue // a crashed write's staging file is not an asset (t-rns9)
		}
		fi, err := e.Info()
		if err != nil {
			return nil, core.Internalf(e.Name(), "stat asset: %v", err)
		}
		assets = append(assets, core.AssetInfo{Name: e.Name(), Size: fi.Size()})
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })
	return assets, nil
}

// listStems returns the sorted filename stems (name minus ext) of the files in
// dir with the given extension. A missing dir yields no ids and no error.
func (s *Store) listStems(dir, ext string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, core.Internalf(filepath.Base(dir), "read %s: %v", filepath.Base(dir), err)
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
			continue
		}
		ids = append(ids, strings.TrimSuffix(e.Name(), ext))
	}
	sort.Strings(ids)
	return ids, nil
}

// NextID returns a fresh random id: the configured prefix plus a random
// Crockford-base32 suffix (idLen chars), e.g. "t-k3m9p". There is no shared
// counter, so concurrent `furrow add` from separate operators/worktrees won't
// collide; the app verifies the id is neither in the index nor retired to
// archive/, and `furrow lint` flags any duplicate, within a store or across the
// two, as a backstop. Existing numeric ids (t-0042) stay frozen and coexist.
func (s *Store) NextID() (string, error) {
	return core.RandomID(s.idPrefix, s.idLen, rand.Reader)
}

// atomicWrite writes data to a temp file in the destination directory, fsyncs,
// and renames over the target — atomic on a single filesystem. Inside a
// recorded write it first records what path holds (recordBefore).
func (s *Store) atomicWrite(path string, data []byte) error {
	if err := s.recordBefore(change{path: path, data: data}); err != nil {
		return err
	}
	if err := s.reach(path); err != nil {
		return err
	}
	return WriteFileAtomic(path, data)
}

// WriteFileAtomic is the store's tmp+fsync+rename write for the files that
// live beside the shards but are not shards — config.toml, .gitattributes,
// the user-level config — and for the one shard write that does not go
// through Save: sync's field-wise merge of a conflicted shard, whose bytes
// core already canonicalised. They were written with os.WriteFile, which truncates
// first: a crash between truncate and write left a half TOML that config.Load
// refuses outright, so `furrow board` could not even open the board that had
// just been edited (t-ge22).
func WriteFileAtomic(path string, data []byte) error {
	// A rename replaces the directory entry, so a path that is a SYMLINK would
	// become a regular file and the link's target would keep the old bytes —
	// a config.toml that home-manager or dotfiles manage through a link was
	// silently detached by `config set --user` (t-9e0x). Write through the
	// link instead: the staged file lands beside and over the target, and a
	// target that cannot be replaced (a read-only /nix/store) fails naming it.
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	f, err := stage(target, data)
	if err != nil {
		return err
	}
	if err := os.Rename(f.tmp, f.path); err != nil {
		_ = os.Remove(f.tmp)
		if target != path {
			return core.Internalf("", "rename temp -> %s (the target of the symlink %s): %v", target, path, err)
		}
		return core.Internalf("", "rename temp -> %s: %v", path, err)
	}
	return nil
}

// tempPrefix names a staging file — what stage creates and what a crash can
// leave behind; ListAssets and sync's machine-path rule skip it by this prefix.
const tempPrefix = ".tmp-"

// stagedFile is a fully written, fsynced temp file waiting to be renamed over
// its target — the half of an atomic write that can fail, split from the half
// that practically cannot, so SaveBodies can do all of the first before any of
// the second.
type stagedFile struct{ tmp, path string }

// stage writes data to a temp file beside path and fsyncs it. The temp is the
// caller's to rename or remove.
func stage(path string, data []byte) (stagedFile, error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return stagedFile{}, core.Internalf("", "create temp in %s: %v", dir, err)
	}
	tmp := f.Name()
	fail := func(what string, err error) (stagedFile, error) {
		_ = f.Close()
		_ = os.Remove(tmp)
		return stagedFile{}, core.Internalf("", "%s temp: %v", what, err)
	}
	if _, err := f.Write(data); err != nil {
		return fail("write", err)
	}
	if err := f.Sync(); err != nil {
		return fail("fsync", err)
	}
	// CreateTemp opens 0600 and the rename carries that over, so every shard
	// and body a board holds was owner-only — unreadable the moment a board is
	// shared between users, while the directories above were 0755 (t-rns9).
	// A file being replaced keeps the mode it has; a new one gets 0644.
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := f.Chmod(mode); err != nil {
		return fail("chmod", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return stagedFile{}, core.Internalf("", "close temp: %v", err)
	}
	return stagedFile{tmp: tmp, path: path}, nil
}
