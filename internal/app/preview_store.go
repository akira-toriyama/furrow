package app

import (
	"maps"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// previewStore is the Store a preview fork writes through: reads go to the
// real store, the three writes a mutation's apply makes (Save, SaveBody,
// SaveBodies) are absorbed into memory after the same refusals the real store
// raises, and every other write fails closed. Every method is written out —
// the port is deliberately NOT embedded — so a method added to Store is a
// compile error here until someone decides which of the three it is
// (TestPreviewStorePortClassified holds the decision).
//
// The board is read once per preview: the first Load is kept as base, and
// every later Load, of this pass or the next, answers from it or from the
// index this pass staged. reset starts the next pass on the same snapshot.
type previewStore struct {
	real Store
	// refuse is the forked app's worktree-copy refusal (nil outside one). The
	// real store raises it from its own write gate, which an absorbed write
	// never reaches, so the preview has to raise it here to answer as the
	// apply would.
	refuse  error
	base    *core.Index
	baseErr error
	loaded  bool
	staged  *core.Index
	bodies  map[string]string
}

var _ Store = (*previewStore)(nil)

func newPreviewStore(real Store, refuse error) *previewStore {
	return &previewStore{real: real, refuse: refuse, bodies: map[string]string{}}
}

// writable is the gate an absorbed write passes: the refusal the real store
// was armed with, then the real store's schema gate.
func (s *previewStore) writable() error {
	if s.refuse != nil {
		return s.refuse
	}
	return s.real.Writable()
}

// reset drops what the last pass staged, keeping the board snapshot.
func (s *previewStore) reset() {
	s.staged = nil
	s.bodies = map[string]string{}
}

// refused is the fail-closed answer of a write the preview cannot absorb: an
// apply that reaches one is a write path this store was never classified for.
func refused(subject, method string) error {
	return core.Internalf(subject, "a preview cannot run %s — the write would leave the board; nothing was written", method)
}

// Load returns a private copy of the staged index (read-your-writes), else of
// the board as first read. The copy carries no Seen (core.CloneIndex drops
// it): Seen is what a store's Save diffs against, and the only Save a fork's
// index reaches is this store's, which stages whole and diffs nothing.
func (s *previewStore) Load() (*core.Index, error) {
	if !s.loaded {
		s.loaded = true
		s.base, s.baseErr = s.real.Load()
	}
	if s.baseErr != nil {
		return nil, s.baseErr
	}
	from := s.staged
	if from == nil {
		from = s.base
	}
	return core.CloneIndex(from), nil
}

// Save refuses what fsstore.Save refuses (core.CheckSave over the real
// Writable), canonicalizes idx in place as every Save does — callers return
// tasks straight out of it — and stages a copy instead of writing. idx's Seen
// is left as it came: only a store's Save reads Seen, this one never does, and
// the staged copy drops it.
func (s *previewStore) Save(idx *core.Index) error {
	if err := core.CheckSave(idx, s.writable); err != nil {
		return err
	}
	for i := range idx.Tasks {
		if _, err := core.MarshalTask(&idx.Tasks[i]); err != nil {
			return err
		}
	}
	s.staged = core.CloneIndex(idx)
	return nil
}

// savable is the refusal a Save of the board as it was read would meet. It asks
// base and not a copy of it, whose Seen names the shards to repair.
func (s *previewStore) savable() error {
	if _, err := s.Load(); err != nil {
		return err
	}
	return core.CheckSave(s.base, s.writable)
}

func (s *previewStore) SaveBody(id, content string) error {
	if err := s.writable(); err != nil {
		return err
	}
	s.bodies[id] = content
	return nil
}

// SaveBodies mirrors fsstore's: an empty batch is a no-op before the gate.
func (s *previewStore) SaveBodies(bodies map[string]string) error {
	if len(bodies) == 0 {
		return nil
	}
	if err := s.writable(); err != nil {
		return err
	}
	maps.Copy(s.bodies, bodies)
	return nil
}

func (s *previewStore) LoadBody(id string) (string, error) {
	if b, ok := s.bodies[id]; ok {
		return b, nil
	}
	return s.real.LoadBody(id)
}

// LoadBodies answers each id as LoadBody does: a body this pass staged, else
// the real store's, which reads the rest in one call.
func (s *previewStore) LoadBodies(ids []string) ([]string, error) {
	out := make([]string, len(ids))
	var rest []string
	var at []int
	for i, id := range ids {
		if b, ok := s.bodies[id]; ok {
			out[i] = b
			continue
		}
		rest, at = append(rest, id), append(at, i)
	}
	if len(rest) == 0 {
		return out, nil
	}
	read, err := s.real.LoadBodies(rest)
	if err != nil {
		return nil, err
	}
	for k, i := range at {
		out[i] = read[k]
	}
	return out, nil
}

func (s *previewStore) BodyExists(id string) bool {
	if _, ok := s.bodies[id]; ok {
		return true
	}
	return s.real.BodyExists(id)
}

// ForUpgrade is the board's own, not a view of the staged index: `furrow
// upgrade` previews itself (apply false) and never runs in a fork.
func (s *previewStore) ForUpgrade() core.Store { return s.real.ForUpgrade() }

func (s *previewStore) BoardVersion() (int, error)            { return s.real.BoardVersion() }
func (s *previewStore) LoadMeta() (*core.Meta, error)         { return s.real.LoadMeta() }
func (s *previewStore) Writable() error                       { return s.real.Writable() }
func (s *previewStore) ListBodyIDs() ([]string, error)        { return s.real.ListBodyIDs() }
func (s *previewStore) ListTaskIDs() ([]string, error)        { return s.real.ListTaskIDs() }
func (s *previewStore) ListAssets() ([]core.AssetInfo, error) { return s.real.ListAssets() }
func (s *previewStore) LoadAsset(name string) ([]byte, error) { return s.real.LoadAsset(name) }
func (s *previewStore) NextID() (string, error)               { return s.real.NextID() }
func (s *previewStore) LoadEpic(id string) (*core.Epic, bool, error) {
	return s.real.LoadEpic(id)
}
func (s *previewStore) LoadEpics() ([]core.Epic, error)    { return s.real.LoadEpics() }
func (s *previewStore) ListEpicIDs() ([]string, error)     { return s.real.ListEpicIDs() }
func (s *previewStore) StaleEpicShards() ([]string, error) { return s.real.StaleEpicShards() }
func (s *previewStore) NextEpicID() (string, error)        { return s.real.NextEpicID() }
func (s *previewStore) BodyFile(id string) string          { return s.real.BodyFile(id) }

func (s *previewStore) SetBoardVersion(int) error { return refused("meta", "SetBoardVersion") }
func (s *previewStore) PruneMetaExtras() ([]string, error) {
	return nil, refused("meta", "PruneMetaExtras")
}
func (s *previewStore) SaveAsset(id, _ string, _ []byte) (string, error) {
	return "", refused(id, "SaveAsset")
}
func (s *previewStore) SaveAssetRaw(name string, _ []byte) error {
	return refused(name, "SaveAssetRaw")
}
func (s *previewStore) DeleteAsset(name string) error { return refused(name, "DeleteAsset") }
func (s *previewStore) SaveEpic(e *core.Epic) error   { return refused(e.ID, "SaveEpic") }
func (s *previewStore) DeleteEpic(id string) error    { return refused(id, "DeleteEpic") }
func (s *previewStore) DeleteBody(id string) error    { return refused(id, "DeleteBody") }
