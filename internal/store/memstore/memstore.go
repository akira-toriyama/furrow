// Package memstore is an in-memory core.Store. It is a normal (non-test)
// package so runtime code that must not touch disk could use it as well.
// Mirrors chord's AdapterTest-as-a-real-target convention.
package memstore

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// Store keeps each task as its own map entry, keyed by id — the in-memory twin
// of fsstore's one-shard-per-id layout, so tests exercise the same "every task
// is an independent record" semantics (no shared array to imply ordering). The
// zero value is not ready — use New.
type Store struct {
	tasks      map[string]core.Task // id -> task, one entry per shard
	bodies     map[string]string
	assets     map[string][]byte    // basename -> bytes, the in-memory twin of bodies/assets/<name>
	epics      map[string]core.Epic // id -> epic, one entry per epics/ shard
	idPrefix   string
	epicPrefix string
	idLen      int
	nextID     func() (string, error) // id generator; random by default
	// schemaVersion mirrors fsstore's meta.json so tests can exercise the
	// version gate (Load/Save refuse a board newer than the binary). Defaults
	// to the current core.SchemaVersion via New.
	schemaVersion int
	// upgrading turns the older-board read refusal off (ForUpgrade).
	upgrading bool
}

// compile-time proof memstore satisfies the port.
var _ core.Store = (*Store)(nil)

// New returns an empty in-memory store with the given id formatting.
func New(idPrefix, epicPrefix string, idLen int) *Store {
	s := &Store{
		tasks:         map[string]core.Task{},
		bodies:        map[string]string{},
		assets:        map[string][]byte{},
		epics:         map[string]core.Epic{},
		idPrefix:      idPrefix,
		epicPrefix:    epicPrefix,
		idLen:         idLen,
		schemaVersion: core.SchemaVersion,
	}
	s.nextID = s.randomID
	return s
}

// BoardVersion returns the layout version this board declares — the in-memory
// twin of reading meta.json. Never an error here: memory cannot be garbled.
func (s *Store) BoardVersion() (int, error) { return s.schemaVersion, nil }

// LoadMeta returns the board's meta record. A memstore has no meta.json to hand-
// edit and no bytes to parse, so it can never carry an unknown key: the record is
// synthesized from the version alone and its ExtraKeys() is always empty. That is
// faithful, not a shortcut — the passthrough is a property of the FILE format, so
// the in-memory twin has nothing to preserve.
func (s *Store) LoadMeta() (*core.Meta, error) {
	return &core.Meta{SchemaVersion: s.schemaVersion}, nil
}

// SetBoardVersion raises the board's layout version. As in fsstore, this is the
// ONE deliberate raiser (`furrow upgrade`'s engine) — Save never touches it, so
// a memstore seeded to an older version behaves exactly like an outdated board
// on disk and the app layer can be tested against the real refusal.
func (s *Store) SetBoardVersion(v int) error { s.schemaVersion = v; return nil }

// Writable mirrors fsstore's predicate: may this binary write the board? (No
// fresh-store case here — New always seeds a version, so a memstore is never
// unstamped.)
func (s *Store) Writable() error { return core.CheckWritable(s.schemaVersion) }

// PruneMetaExtras is fsstore's meta prune on a store whose meta can never
// carry an unknown key (see LoadMeta): always a clean no-op.
func (s *Store) PruneMetaExtras() ([]string, error) { return nil, nil }

// gateWrite mirrors fsstore's: every mutating method refuses a board that does
// not declare this binary's exact layout, so the fake is faithful where it
// matters most — the app layer's tests exercise the SAME refusal the real store
// performs. The ForUpgrade view's writes take a board the upgrade converts
// from, as fsstore's do.
func (s *Store) gateWrite() error {
	v := s.schemaVersion
	if s.upgrading && v > 0 && v < core.SchemaVersion && core.CheckUpgradable(v) == nil {
		return nil
	}
	return s.Writable()
}

// Load folds the per-id task entries into one Index, in id order (deterministic;
// the app canonicalizes into display order afterward), mirroring fsstore's
// glob-and-fold. The tasks are DEEP-copied out so callers mutating the result do
// not alter the store until they Save — including through the slice and pointer
// fields. A struct copy alone left every slice sharing its backing array with
// the store, so the routine Load -> Canonicalize (whose sortDedup sorts labels
// IN PLACE) rewrote the store without any Save: the test double was making a
// weaker isolation promise than fsstore, whose Load parses fresh bytes.
//
// It refuses what fsstore.Load refuses (core.CheckReadable): a board newer
// than this binary, and one older.
func (s *Store) Load() (*core.Index, error) {
	if err := s.readable(); err != nil {
		return nil, err
	}
	return s.load()
}

// ForUpgrade mirrors fsstore's: the same store (the maps are shared) with the
// older-board read refusal off, for `furrow upgrade` alone.
func (s *Store) ForUpgrade() core.Store {
	c := *s
	c.upgrading = true
	return &c
}

// readable mirrors fsstore's read gate. New always seeds a version, so there
// is no fresh-store case.
func (s *Store) readable() error {
	if s.upgrading {
		return core.CheckSchemaVersion(s.schemaVersion)
	}
	return core.CheckReadable(s.schemaVersion)
}

func (s *Store) load() (*core.Index, error) {
	idx := &core.Index{Tasks: make([]core.Task, 0, len(s.tasks))}
	for _, id := range slices.Sorted(maps.Keys(s.tasks)) {
		idx.Tasks = append(idx.Tasks, core.CloneTask(s.tasks[id]))
		// The bytes fsstore's Load would have read: the entry is already
		// canonical (Save round-trips it through the marshaller), so marshalling
		// the clone changes nothing observable and gives Save the same "did this
		// index move the task?" question the real store asks.
		data, err := core.MarshalTask(&idx.Tasks[len(idx.Tasks)-1])
		if err != nil {
			return nil, err
		}
		idx.MarkSeen(id, data)
	}
	return idx, nil
}

// cloneEpic is core.CloneTask's epic twin (slices + the Meta map).
func cloneEpic(e core.Epic) core.Epic {
	e.Labels = cloneStrings(e.Labels)
	e.Deps = cloneStrings(e.Deps)
	e.Meta = e.Meta.Clone()
	e.Closed = cloneTime(e.Closed)
	e.Activated = cloneTime(e.Activated)
	return e
}

func cloneStrings(ss []string) []string {
	if ss == nil {
		return nil
	}
	return append(make([]string, 0, len(ss)), ss...)
}

func cloneTime(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// marks is what a save and the store agree on, entry by entry — fsstore's
// marks. core.Index remembers them; a save of one record that loaded nothing
// has met nothing (unmet).
type marks interface {
	Seen(stem string) ([]byte, bool)
	MarkSeen(stem string, data []byte)
	Forget(stem string)
	SeenStems() []string
}

// unmet is the marks of a save that met no entry: it replaces a record whose
// bytes it holds, and drops nothing.
type unmet struct{}

func (unmet) Seen(string) ([]byte, bool) { return nil, false }
func (unmet) MarkSeen(string, []byte)    {}
func (unmet) Forget(string)              {}
func (unmet) SeenStems() []string        { return nil }

// saveShards is the one write of a record, for both kinds — the in-memory twin
// of fsstore's saveShards, entry for shard: touch only what this save changed.
// An entry m never met (another index's add) is neither replaced nor dropped,
// and a record whose bytes did not move from what m met is left as the store
// holds it now — so a co-writer's edit of a record this save did not touch
// survives here exactly as it does on disk.
//
// Each record round-trips through the kind's one encoder and decoder, which
// buys the two things a struct copy did not:
//
//   - the STORED record is canonicalized (sets sorted+deduped, nil
//     collections -> empty, timestamps UTC whole-second, a task's value/effort
//     clamped), so a test that saves a messy record reads back the same shape
//     fsstore would have persisted instead of the messy one;
//   - the CALLER's record is canonicalized IN PLACE, because the encoder
//     mutates through the pointer — exactly fsstore's side effect.
//
// Without it the double promised LESS than fsstore delivers, and app code grew
// point-fixes to paper over the gap. Re-parsing also isolates the stored
// record in both directions (fsstore serializes, so it is isolated too): a
// caller that keeps mutating its record after the save cannot reach the store
// through a shared backing array. The bytes are the same ones fsstore would
// write, extras included.
func saveShards[T any](k core.Shards[T], entries map[string]T, recs []*T, m marks) error {
	want := make(map[string]bool, len(recs))
	for _, rec := range recs {
		id := k.ID(rec)
		want[id] = true
		data, err := k.Marshal(rec)
		if err != nil {
			return err
		}
		if prev, ok := m.Seen(id); ok && bytes.Equal(prev, data) {
			continue
		}
		norm, err := k.Unmarshal(data)
		if err != nil {
			return err
		}
		entries[k.ID(norm)] = *norm
		m.MarkSeen(id, data)
	}
	for _, stem := range m.SeenStems() {
		if want[stem] {
			continue
		}
		delete(entries, stem)
		m.Forget(stem)
	}
	return nil
}

// Save replaces the task set from idx: every task becomes its own entry and any
// id this index met and no longer holds is dropped — the in-memory twin of
// writing one shard per task and deleting the shards of removed ids
// (saveShards). The caller's index is canonicalized in place, as fsstore's is.
func (s *Store) Save(idx *core.Index) error {
	// The write gate, same as fsstore: write only a board that already declares
	// this binary's layout — never raise it as a side effect.
	if err := core.CheckSave(idx, s.gateWrite); err != nil {
		return err
	}
	recs := make([]*core.Task, len(idx.Tasks))
	for i := range idx.Tasks {
		recs[i] = &idx.Tasks[i]
	}
	return saveShards(core.TaskShards, s.tasks, recs, idx)
}

// LoadEpic returns a copy of the epic, or ok=false when absent — the in-memory
// twin of reading epics/<id>.json.
func (s *Store) LoadEpic(id string) (*core.Epic, bool, error) {
	if err := s.readable(); err != nil {
		return nil, false, err
	}
	e, ok := s.epics[id]
	if !ok {
		return nil, false, nil
	}
	e = cloneEpic(e)
	return &e, true, nil
}

// LoadEpics returns every epic, sorted by ID — the in-memory twin of listing
// epics/. An empty store yields nil (a board with no epics declared).
func (s *Store) LoadEpics() ([]core.Epic, error) {
	if err := s.readable(); err != nil {
		return nil, err
	}
	if len(s.epics) == 0 {
		return nil, nil
	}
	epics := make([]core.Epic, 0, len(s.epics))
	for _, e := range s.epics {
		epics = append(epics, cloneEpic(e))
	}
	sort.Slice(epics, func(i, j int) bool { return epics[i].ID < epics[j].ID })
	return epics, nil
}

// DeleteEpic drops the epic shard; absent is a no-op — fsstore.DeleteEpic's
// contract. No entry here is under another id than its own (heldEpics), so
// there is nothing else for it to file.
func (s *Store) DeleteEpic(id string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}
	delete(s.epics, id)
	return nil
}

// SaveEpic stores one epic — the in-memory twin of writing an epics/ shard,
// through the one write of a record (saveShards), so the in-memory copy is
// canonicalized exactly as fsstore would persist it: a test that saves an epic
// with unsorted labels must read back the sorted ones, or memstore-backed
// tests would pass on shapes the disk rejects.
func (s *Store) SaveEpic(e *core.Epic) error {
	if err := s.gateWrite(); err != nil {
		return err
	}
	if err := core.EpicShards.CheckSave([]*core.Epic{e}, s.heldEpics); err != nil {
		return err
	}
	return saveShards(core.EpicShards, s.epics, []*core.Epic{e}, unmet{})
}

// heldEpics is the epic entries as core's refusals ask for them: each under
// the id it holds. Memory has no filename that can disagree with its content,
// so none is ever misnamed, and an epic save is of the one epic, as fsstore's
// is on a store whose every shard is named for its id.
func (s *Store) heldEpics() ([]core.ShardName, error) {
	names := make([]core.ShardName, 0, len(s.epics))
	for _, id := range slices.Sorted(maps.Keys(s.epics)) {
		e := s.epics[id] // canonical as stored, so the encoder changes nothing in it
		data, _ := core.MarshalEpic(&e)
		names = append(names, core.ShardName{Stem: id, ID: e.ID, Data: data})
	}
	return names, nil
}

// ListEpicIDs returns every epic id, sorted — the in-memory twin of listing
// epics/<id>.json filenames. Identical to the ids in LoadEpics here: memory has
// no filename that can disagree with its content.
func (s *Store) ListEpicIDs() ([]string, error) {
	if len(s.epics) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(s.epics))
	for id := range s.epics {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// StaleEpicShards is always empty here: SaveEpic keeps the record the
// marshaller round-trips to, so there are no stored bytes that could differ
// from it.
func (s *Store) StaleEpicShards() ([]string, error) { return nil, nil }

// NextEpicID returns a fresh random epic id — the epic prefix plus the same
// random suffix NextID uses.
func (s *Store) NextEpicID() (string, error) {
	return core.RandomID(s.epicPrefix, s.idLen, rand.Reader)
}

func (s *Store) LoadBody(id string) (string, error) { return s.bodies[id], nil }

func (s *Store) LoadBodies(ids []string) ([]string, error) {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = s.bodies[id]
	}
	return out, nil
}

func (s *Store) SaveBody(id, content string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	s.bodies[id] = content
	return nil
}

// SaveBodies is SaveBody over a batch — trivially all-or-nothing in memory,
// which is the contract fsstore's two-phase write approximates.
func (s *Store) SaveBodies(bodies map[string]string) error {
	if len(bodies) == 0 {
		return nil
	}
	if err := s.gateWrite(); err != nil {
		return err
	}
	for id, content := range bodies {
		s.bodies[id] = content
	}
	return nil
}

func (s *Store) BodyExists(id string) bool {
	_, ok := s.bodies[id]
	return ok
}

// SaveAsset stores data under a collision-free basename — the in-memory twin of
// fsstore copying into bodies/assets/<id>-<name>. Bytes are copied so a caller
// mutating its slice afterward cannot alter the store.
func (s *Store) SaveAsset(id, srcName string, data []byte) (string, error) {
	if err := s.gateWrite(); err != nil {
		return "", err
	}

	base := id + "-" + core.SanitizeAssetName(srcName)
	taken := make(map[string]bool, len(s.assets))
	for have := range s.assets {
		taken[core.FoldAssetName(have)] = true
	}
	name := core.NextAssetName(base, func(cand string) bool { return taken[core.FoldAssetName(cand)] })
	s.assets[name] = append([]byte(nil), data...)
	return name, nil
}

// SaveAssetRaw stores data under the exact basename — the in-memory twin of
// fsstore writing bodies/assets/<name> verbatim (the archive round trip's
// transport; attach goes through SaveAsset).
func (s *Store) SaveAssetRaw(name string, data []byte) error {
	if err := s.gateWrite(); err != nil {
		return err
	}
	s.assets[name] = append([]byte(nil), data...)
	return nil
}

// ListAssets returns every stored asset as name+size, sorted by name — the
// in-memory twin of fsstore reading bodies/assets/. Size is the byte length of
// the stored data. An empty store yields nil (no assets), matching fsstore's
// missing-dir behavior.
func (s *Store) ListAssets() ([]core.AssetInfo, error) {
	if len(s.assets) == 0 {
		return nil, nil
	}
	assets := make([]core.AssetInfo, 0, len(s.assets))
	for name, data := range s.assets {
		assets = append(assets, core.AssetInfo{Name: name, Size: int64(len(data))})
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Name < assets[j].Name })
	return assets, nil
}

// LoadAsset returns a copy of the stored asset's bytes, or a NotFound error when
// absent — the in-memory twin of fsstore reading bodies/assets/<name>.
func (s *Store) LoadAsset(name string) ([]byte, error) {
	data, ok := s.assets[name]
	if !ok {
		return nil, core.NotFound(name)
	}
	return append([]byte(nil), data...), nil
}

// DeleteAsset removes the stored asset; absent is not an error (mirrors fsstore).
func (s *Store) DeleteAsset(name string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	delete(s.assets, name)
	return nil
}

// BodyFile returns "" — an in-memory store is not file-backed, so $EDITOR
// shell-out is not supported against it.
func (s *Store) BodyFile(id string) string { return "" }

func (s *Store) DeleteBody(id string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	delete(s.bodies, id)
	return nil
}

// ListBodyIDs returns the ids that have a body, sorted; nil when there are none
// (slices.Sorted's contract), as fsstore's listStems answers for an empty or
// missing directory — a reflect-equal consumer once saw [] here.
func (s *Store) ListBodyIDs() ([]string, error) { return slices.Sorted(maps.Keys(s.bodies)), nil }

// ListTaskIDs returns the ids of all task shards, sorted and nil when there are
// none — the twin of fsstore.ListTaskIDs (in-memory the "shard filename" is
// just the map key, so it always matches the task's id).
func (s *Store) ListTaskIDs() ([]string, error) { return slices.Sorted(maps.Keys(s.tasks)), nil }

// NextID returns a fresh id via the configured generator (random by default,
// matching fsstore). No shared counter, so it is collision-resistant; the app
// verifies uniqueness against the index (memstore has no archive/ to probe).
func (s *Store) NextID() (string, error) { return s.nextID() }

func (s *Store) randomID() (string, error) {
	return core.RandomID(s.idPrefix, s.idLen, rand.Reader)
}

// SeedSequentialIDs switches NextID to deterministic, zero-padded sequential ids
// (t-00001, t-00002, …) so tests can assert on specific ids. Production never
// calls this — real stores keep the random generator.
func (s *Store) SeedSequentialIDs() {
	n := 0
	s.nextID = func() (string, error) {
		n++
		return fmt.Sprintf("%s%0*d", s.idPrefix, s.idLen, n), nil
	}
}
