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
	"slices"
	"strings"
	"syscall"

	"github.com/akira-toriyama/furrow/v12/internal/core"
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
	// named remembers, by kind, that every shard was found named for the id
	// it holds (writeRecord). A map, so the ForUpgrade twin shares it.
	named map[string]bool
	// board, when set, is the directory of the board this store lies in
	// (Inside): the store's own directory is then reached through it.
	board string
	// wayOut, when set, words the end of an error about a file that does not
	// parse (AskWayOut).
	wayOut func() string
}

// compile-time proof fsstore satisfies the port.
var _ core.Store = (*Store)(nil)

// New builds a Store rooted at the given .furrow directory.
func New(root string, laneOrder []string, idPrefix, epicPrefix string, idLen int) *Store {
	return &Store{root: root, laneOrder: laneOrder, idPrefix: idPrefix, epicPrefix: epicPrefix, idLen: idLen, guard: &writeGuard{}, named: map[string]bool{}}
}

// Inside says the store's directory lies in board, the directory of the board
// that holds it (a board's archive/), and makes every call reach it through
// that board: an archive/ that is a symbolic link out of the board is refused
// like any other name that leaves it (root.go).
func (s *Store) Inside(board string) { s.board = board }

// AskWayOut has ask say how to get a shard or a meta.json that does not parse
// back, at the end of the error about it. The store asks when it makes the
// error, and says "restore it from git" itself where ask answers "": it knows
// the file, and not what has the checkout's files as they are.
func (s *Store) AskWayOut(ask func() string) { s.wayOut = ask }

// orWayOut is what AskWayOut's ask answers, or own.
func (s *Store) orWayOut(own string) string {
	if s.wayOut != nil {
		if way := s.wayOut(); way != "" {
			return way
		}
	}
	return own
}

// The names of the store's files, relative to its directory and
// slash-separated: what the store's root takes (root.go).
const (
	metaFile  = "meta.json"
	bodiesDir = "bodies"
	assetsDir = bodiesDir + "/assets"
)

func (s *Store) taskRel(id string) string { return s.shardRel(core.TaskShards.Dir, id) }
func (s *Store) bodyRel(id string) string { return join(bodiesDir, id+".md") }

// BodyFile returns the absolute path of bodies/<id>.md for the CLI to hand to
// $EDITOR. It does not create the file.
func (s *Store) BodyFile(id string) string {
	p := filepath.Join(s.root, bodiesDir, id+".md")
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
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
// so nothing but the upgrade's conversion may read through it. Its writes take
// such a board too (gateWrite): the upgrade writes the converted shards
// through it, and raises the version last.
func (s *Store) ForUpgrade() core.Store {
	c := *s
	c.upgrading = true
	return &c
}

// readable is the read gate, asked by every load of a shard (tasks, epics,
// repos): nil for a board on this binary's layout and for a fresh store (no
// declared version and no shard of any kind — the store the first write
// stamps), else core.CheckReadable's refusal. Bodies and assets are free text
// and are not gated; no read reaches one without loading a shard first.
func (s *Store) readable() error {
	ver, err := s.BoardVersion()
	if err != nil {
		return err
	}
	if s.upgrading {
		return core.CheckSchemaVersion(ver)
	}
	if ver == 0 {
		held, err := s.holdsShards()
		if err != nil {
			return err
		}
		if !held {
			return nil
		}
	}
	return core.CheckReadable(ver)
}

func (s *Store) load() (*core.Index, error) {
	shards, err := readShards(s, core.TaskShards)
	if err != nil {
		return nil, err
	}
	idx := &core.Index{Tasks: make([]core.Task, 0, len(shards))}
	for _, m := range shards {
		idx.Tasks = append(idx.Tasks, *m.rec)
		// Remember the shard as read, under its FILENAME: Save deletes and
		// rewrites only what this index has met (see Save), and a misnamed shard
		// is met under the name it has, not the id it carries.
		idx.MarkSeen(m.stem, m.data)
	}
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
	b, err := s.readFile(metaFile)
	if os.IsNotExist(err) {
		return &core.Meta{}, nil
	}
	if err != nil {
		return nil, failed(err, "meta", "read meta.json: %v", err)
	}
	m, err := core.UnmarshalMeta(b)
	if err != nil {
		return nil, core.Internalf("meta", "meta.json is unreadable: %v — %s", err, s.orWayOut("restore it from git"))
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
// and stamping it with our version would be a lie — refuse. A shard of either
// kind counts (holdsShards).
func (s *Store) Writable() error {
	v, err := s.BoardVersion()
	if err != nil {
		return err
	}
	if v == 0 {
		held, err := s.holdsShards()
		if err != nil {
			return err
		}
		if !held {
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
// SetBoardVersion is exempt from this gate; it is the raiser. The ForUpgrade
// view is let through on a board `furrow upgrade` converts from
// (core.CheckUpgradable): the upgrade writes the converted shards before it
// raises the version, so a run killed part-way leaves the board declaring
// the older layout, which every read refuses until the upgrade is run again,
// instead of one that declares this layout over shards that are not in it.
func (s *Store) gateWrite() error {
	if s.refuse != nil {
		return s.refuse
	}
	if s.upgrading {
		v, err := s.BoardVersion()
		if err != nil {
			return err
		}
		if v > 0 && v < core.SchemaVersion && core.CheckUpgradable(v) == nil {
			return nil
		}
	}
	if err := s.Writable(); err != nil {
		return err
	}
	v, err := s.BoardVersion()
	if err != nil {
		return err
	}
	if v == 0 {
		if err := s.makeDir(); err != nil {
			return failed(err, "meta", "create %s: %v", s.root, err)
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
	return s.writeIfChanged(metaFile, b)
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
	if err := s.writeIfChanged(metaFile, b); err != nil {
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
// The writing is saveShards, the one write of a shard, which SaveEpic goes
// through too: the properties above hold for an epic shard as they do here.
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
	recs := make([]*core.Task, len(idx.Tasks))
	for i := range idx.Tasks {
		recs[i] = &idx.Tasks[i]
	}
	return saveShards(s, core.TaskShards, recs, idx)
}

// several runs a store call that changes n files: as one recorded write when
// there is more than one (Whole), since a single file is whole by its rename.
func (s *Store) several(n int, write func() error) error {
	if n < 2 {
		return write()
	}
	return s.Whole(write)
}

// writeIfChanged writes data atomically only when it differs from what is on
// disk. Comparing bytes first is what makes a no-op Save produce zero git churn:
// an unchanged shard keeps its exact contents and mtime.
func (s *Store) writeIfChanged(name string, data []byte) error {
	if cur, err := s.readFile(name); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	return s.atomicWrite(name, data)
}

// LoadEpic returns the epic with this id, or ok=false when no shard exists. The
// per-epic twin of loading a task shard.
func (s *Store) LoadEpic(id string) (*core.Epic, bool, error) {
	if err := s.readable(); err != nil {
		return nil, false, err
	}
	return readShard(s, core.EpicShards, id)
}

// LoadEpics returns every epic, sorted by ID. A missing epics/ dir yields nil (a
// board that has never declared an epic), not an error.
func (s *Store) LoadEpics() ([]core.Epic, error) {
	if err := s.readable(); err != nil {
		return nil, err
	}
	shards, err := readShards(s, core.EpicShards)
	if err != nil {
		return nil, err
	}
	var epics []core.Epic
	for _, m := range shards {
		epics = append(epics, *m.rec)
	}
	// Stable: two shards of one id stay in the order of their names, the
	// "later" a lookup falls back to (core.Shards.Misfiled).
	slices.SortStableFunc(epics, func(a, b core.Epic) int { return strings.Compare(a.ID, b.ID) })
	return epics, nil
}

// SaveEpic writes one epic shard through the one write of a shard
// (saveShards), atomically and only when its bytes changed (zero git churn on
// a no-op).
//
// It is gated on the board's layout version for the same reason Save is: an
// outdated board takes no write of ANY shard kind. A gate that covered
// tasks but not epics would let a stale board be mutated through its newest
// entity — the exact shape of the 2026-07-13 outage, one door further along.
//
// On a store with an epic shard not named for the id it holds it is a write
// of every epic, as a task Save is of every task: it refuses what Save
// refuses of the ids, and files each misnamed shard under its id
// (writeRecord).
func (s *Store) SaveEpic(e *core.Epic) error { return writeRecord(s, core.EpicShards, e, "") }

// DeleteEpic removes the epic's shard; absent is not an error (DeleteBody's
// contract), so a re-run after a partial removal is idempotent. It is
// SaveEpic's write with the epic left out, and so files the store's misnamed
// epic shards under their ids too, and removes the epic from a shard under
// another name. Two shards that hold the id are refused, as SaveEpic refuses
// them: removing both took the copy, and whatever a hand edit put in it.
func (s *Store) DeleteEpic(id string) error {
	return writeRecord[core.Epic](s, core.EpicShards, nil, id)
}

// ListEpicIDs returns the filename stems of epics/<id>.json, sorted — the
// epics/ twin of ListTaskIDs. A missing epics/ dir yields nil, not an error.
func (s *Store) ListEpicIDs() ([]string, error) {
	return s.listStems(core.EpicShards.Dir, ".json")
}

// StaleEpicShards names the epics whose shard differs from what MarshalEpic
// writes for it (core.Store has the contract). A shard that does not parse
// fails the call, as it fails LoadEpics.
func (s *Store) StaleEpicShards() ([]string, error) { return staleShards(s, core.EpicShards) }

// shardErr says WHICH shard a failure is about: core's decoders see bytes, not
// files, and their error alone names none — on a board of hundreds, a shard
// git left conflict markers in could only be found by bisecting. The message
// leads with the file, store-relative as lint spells it (core.TaskPath,
// core.EpicPath); which store that is only the caller knows, so the archive's
// reader completes it. The subject is the file's stem, the id the shard is
// filed under.
func (s *Store) shardErr(dir, file string, err error) error {
	where := dir + "/" + file
	ce := core.AsError(err)
	if ce == nil {
		return core.Internalf(strings.TrimSuffix(file, ".json"), "%s: %v", where, err)
	}
	ce = ce.WithPrefixf("%s: ", where)
	ce.Subject = strings.TrimSuffix(file, ".json")
	ce.Msg += " — " + s.orWayOut("repair that file, or restore it from git")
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
	b, err := s.readFile(s.bodyRel(id))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", failed(err, id, "read body: %v", err)
	}
	return string(b), nil
}

// LoadBodies is LoadBody for each of ids: the same body or error for each,
// through one open of bodies/ (tree.within) and on several goroutines (eachOf).
func (s *Store) LoadBodies(ids []string) ([]string, error) {
	out := make([]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	t, err := s.open()
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, failed(err, ids[0], "read body: %v", err)
	}
	defer t.close()
	read, done := t.within(bodiesDir)
	defer done()
	errs := make([]error, len(ids))
	eachOf(len(ids), func(i int) {
		b, err := read(ids[i] + ".md")
		if err != nil && !os.IsNotExist(err) {
			errs[i] = err
			return
		}
		out[i] = string(b)
	})
	for i, err := range errs {
		if err != nil {
			return nil, failed(err, ids[i], "read body: %v", err)
		}
	}
	return out, nil
}

// SaveBody writes bodies/<id>.md atomically, creating bodies/ as needed.
func (s *Store) SaveBody(id, content string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := s.mkdirAll(bodiesDir); err != nil {
		return failed(err, id, "create bodies/: %v", err)
	}
	return s.atomicWrite(s.bodyRel(id), []byte(content))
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
	if err := s.mkdirAll(bodiesDir); err != nil {
		return failed(err, "", "create bodies/: %v", err)
	}
	ids := make([]string, 0, len(bodies))
	for id := range bodies {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return s.several(len(ids), func() error {
		noted := make([]change, 0, len(ids))
		for _, id := range ids {
			noted = append(noted, change{path: s.bodyRel(id), data: []byte(bodies[id])})
		}
		if err := s.recordBefore(noted...); err != nil {
			return err
		}
		t, err := s.open()
		if err != nil {
			return failed(err, "", "open %s: %v", s.root, err)
		}
		defer t.close()
		staged := make([]stagedFile, 0, len(ids))
		committed := false
		defer func() {
			if !committed {
				for _, f := range staged {
					_ = t.root.Remove(f.tmp)
				}
			}
		}()
		for _, id := range ids {
			tmp, err := t.stage(s.bodyRel(id), []byte(bodies[id]))
			if err != nil {
				return err
			}
			staged = append(staged, stagedFile{tmp: tmp, path: s.bodyRel(id)})
		}
		for _, f := range staged {
			if err := s.reach(f.path); err != nil {
				return err
			}
			if err := t.rename(f.tmp, f.path); err != nil {
				return failed(err, "", "rename temp -> %s: %v", t.abs(f.path), err)
			}
		}
		committed = true
		return nil
	})
}

// BodyExists reports whether bodies/<id>.md is present.
func (s *Store) BodyExists(id string) bool {
	_, err := s.stat(s.bodyRel(id))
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
	_, err := s.stat(s.taskRel(id))
	switch {
	case err == nil:
		return true, nil
	case os.IsNotExist(err), errors.Is(err, syscall.ENOTDIR): // no directory, so no shard under it
		return false, nil
	default:
		return false, failed(err, id, "stat task shard: %v", err)
	}
}

// SaveAsset copies data into bodies/assets/<id>-<sanitized name>, picking a
// collision-free basename so an existing asset is never overwritten, and returns
// the final basename. The write is atomic (temp + rename), mirroring SaveBody.
func (s *Store) SaveAsset(id, srcName string, data []byte) (string, error) {
	if err := s.gateWrite(); err != nil {
		return "", err
	}

	if err := s.mkdirAll(assetsDir); err != nil {
		return "", failed(err, id, "create bodies/assets/: %v", err)
	}
	there, err := s.readDir(assetsDir)
	if err != nil {
		return "", failed(err, id, "read bodies/assets/: %v", err)
	}
	base := id + "-" + core.SanitizeAssetName(srcName)
	taken := make(map[string]bool, len(there))
	for _, e := range there {
		taken[core.FoldAssetName(e.Name())] = true
	}
	name := core.NextAssetName(base, func(cand string) bool { return taken[core.FoldAssetName(cand)] })
	if err := s.atomicWrite(join(assetsDir, name), data); err != nil {
		return "", err
	}
	return name, nil
}

// LoadAsset returns the bytes of bodies/assets/<name>. Missing is a NotFound
// error (archive lists first, so absence here is unexpected).
func (s *Store) LoadAsset(name string) ([]byte, error) {
	data, err := s.readFile(join(assetsDir, name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, core.NotFound(name)
		}
		return nil, failed(err, name, "read asset: %v", err)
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

	if err := s.mkdirAll(assetsDir); err != nil {
		return failed(err, name, "create bodies/assets/: %v", err)
	}
	return s.atomicWrite(join(assetsDir, name), data)
}

// DeleteAsset removes bodies/assets/<name>. Absent is not an error (mirrors
// DeleteBody), so a re-run after a partial archive is idempotent.
func (s *Store) DeleteAsset(name string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := s.remove(join(assetsDir, name)); err != nil {
		return failed(err, name, "delete asset: %v", err)
	}
	return nil
}

// DeleteBody removes bodies/<id>.md (used by archive). Absent is not an error.
func (s *Store) DeleteBody(id string) error {
	if err := s.gateWrite(); err != nil {
		return err
	}

	if err := s.remove(s.bodyRel(id)); err != nil {
		return failed(err, id, "delete body: %v", err)
	}
	return nil
}

// ListBodyIDs returns the ids of every bodies/<id>.md, sorted, for the
// tasks<->body 1:1 lint check.
func (s *Store) ListBodyIDs() ([]string, error) {
	return s.listStems(bodiesDir, ".md")
}

// ListTaskIDs returns the id of every tasks/<id>.json shard, sorted. lint uses
// it (paired with ListBodyIDs) to check the tasks/<->bodies/ 1:1 mapping and to
// confirm each shard's filename matches the id it carries — both by pure
// directory enumeration, no parse.
func (s *Store) ListTaskIDs() ([]string, error) {
	return s.listStems(core.TaskShards.Dir, ".json")
}

// ListAssets returns every file under bodies/assets/ as name+size, sorted by
// name, for lint's orphan/oversized checks. Enumeration only — contents are not
// read. A missing bodies/assets/ dir yields nil and no error, so lint works on a
// board that never attached anything (mirroring listStems).
//
// A file that is a symbolic link out of the store fails the listing as it
// fails a read (symlink-escape): nothing else reads an attached file until an
// archive moves it, so this is where lint comes to say one is there.
func (s *Store) ListAssets() ([]core.AssetInfo, error) {
	t, err := s.open()
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(err, "assets", "read bodies/assets: %v", err)
	}
	defer t.close()
	entries, err := t.readDir(assetsDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(err, "assets", "read bodies/assets: %v", err)
	}
	var assets []core.AssetInfo
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), tempPrefix) {
			continue // a crashed write's staging file is not an asset (t-rns9)
		}
		if e.Type()&os.ModeSymlink != 0 {
			if _, err := t.stat(join(assetsDir, e.Name())); core.AsError(err) != nil {
				return nil, err
			}
		}
		fi, err := e.Info()
		if err != nil {
			return nil, core.Internalf(e.Name(), "stat asset: %v", err)
		}
		assets = append(assets, core.AssetInfo{Name: e.Name(), Size: fi.Size()})
	}
	slices.SortFunc(assets, func(a, b core.AssetInfo) int { return strings.Compare(a.Name, b.Name) })
	return assets, nil
}

// listStems returns the sorted filename stems (name minus ext) of the files in
// dir, a directory of the store, with the given extension. A missing dir
// yields no ids and no error.
func (s *Store) listStems(dir, ext string) ([]string, error) {
	entries, err := s.readDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(err, dir, "read %s: %v", dir, err)
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
			continue
		}
		ids = append(ids, strings.TrimSuffix(e.Name(), ext))
	}
	slices.Sort(ids)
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

// atomicWrite writes data to a temp file beside name, a file of the store,
// fsyncs, and renames over the target — atomic on a single filesystem. Inside
// a recorded write it first records what name holds (recordBefore).
func (s *Store) atomicWrite(name string, data []byte) error {
	if err := s.recordBefore(change{path: name, data: data}); err != nil {
		return err
	}
	if err := s.reach(name); err != nil {
		return err
	}
	return s.write(name, data)
}

// write is tree.write on the store's directory, opened for this call.
func (s *Store) write(name string, data []byte) error {
	t, err := s.open()
	if err != nil {
		return failed(err, "", "open %s: %v", s.root, err)
	}
	defer t.close()
	return t.write(name, data)
}

// WriteFileAtomic is the tmp+fsync+rename write of the user-level config. It
// was os.WriteFile, which truncates first: a crash between truncate and write
// left a half TOML that config.LoadBytes refuses outright, so `furrow board` could
// not even open the board that had just been edited (t-ge22).
//
// It takes a path and follows it, a symbolic link included (below), so it is
// for no file in a board. The board's own files go through its root: the
// store's through the store (root.go), and the ones beside the shards —
// config.toml, .gitattributes, .local/ — and sync's merged shards and bodies
// through WriteFileIn. A board's config.toml linked out of the board was
// written there by `config set`, and a linked .local/ had its records written
// there (t-nn87): what is in a board came with a pull, and a link out of it
// leads to another clone's files.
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
	dir := filepath.Dir(target)
	r, err := os.OpenRoot(dir)
	if err != nil {
		return core.Internalf("", "create temp in %s: %v", dir, err)
	}
	t := &tree{root: r, dir: dir}
	defer t.close()
	// The mode is the target's, read by its path as the target was found: the
	// root here is only where the temp is made.
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(target); err == nil {
		mode = fi.Mode().Perm()
	}
	name := filepath.Base(target)
	tmp, err := t.stageAs(name, data, mode)
	if err != nil {
		return err
	}
	if err := t.root.Rename(tmp, name); err != nil {
		_ = t.root.Remove(tmp)
		if target != path {
			return core.Internalf("", "rename temp -> %s (the target of the symlink %s): %v", target, path, err)
		}
		return core.Internalf("", "rename temp -> %s: %v", path, err)
	}
	return nil
}

// WriteFileIn writes data atomically to name, a slash-separated path under
// the directory dir, and refuses a name that leaves dir as the store refuses
// one that leaves the board (kind symlink-escape, root.go). It is for a file
// of a board that holds no Store: the app's config.toml, .gitattributes and
// .local/, and sync's merged shards and bodies, which have the path git names.
// A link at name that stays inside dir is replaced by the file, as the store
// replaces one.
func WriteFileIn(dir, name string, data []byte) error {
	t, err := openIn(dir)
	if err != nil {
		return core.Internalf("", "open %s: %v", dir, err)
	}
	defer t.close()
	return t.named(t.write(name, data))
}

// ReadFileIn reads name, a slash-separated path under the directory dir, and
// refuses a name that leaves dir: WriteFileIn's read.
func ReadFileIn(dir, name string) ([]byte, error) {
	t, err := openIn(dir)
	if err != nil {
		return nil, err
	}
	defer t.close()
	b, err := t.readFile(name)
	return b, t.named(err)
}

// StatIn is WriteFileIn's stat: it follows a link that stays inside dir and
// refuses a name that leaves it.
func StatIn(dir, name string) (os.FileInfo, error) {
	t, err := openIn(dir)
	if err != nil {
		return nil, err
	}
	defer t.close()
	fi, err := t.stat(name)
	return fi, t.named(err)
}

// MkdirAllIn is WriteFileIn's mkdir -p: it makes the directory name under
// dir, and refuses a name that leaves dir.
func MkdirAllIn(dir, name string) error {
	t, err := openIn(dir)
	if err != nil {
		return err
	}
	defer t.close()
	return t.named(t.mkdirAll(name))
}

// RemoveIn is WriteFileIn's remove: a file that is not there is not an
// error, and a name that leaves dir — a link out of it included — is refused
// and left as it is (tree.remove).
func RemoveIn(dir, name string) error {
	t, err := openIn(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer t.close()
	return t.named(t.remove(name))
}

// named is err, an error of the ...In functions, with the name in an
// *os.PathError the root returned made the path it is (the root names a file
// relative to dir): a caller's message then says where.
func (t *tree) named(err error) error {
	pe, ok := err.(*os.PathError)
	if !ok || filepath.IsAbs(pe.Path) {
		return err
	}
	c := *pe
	c.Path = t.abs(filepath.ToSlash(pe.Path))
	return &c
}

// openIn opens dir as the root of the ...In functions.
func openIn(dir string) (*tree, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &tree{root: r, dir: dir}, nil
}

// tempPrefix names a staging file — what stage creates and what a crash can
// leave behind; ListAssets and sync's machine-path rule skip it by this prefix.
const tempPrefix = ".tmp-"

// stagedFile is a fully written, fsynced temp file waiting to be renamed over
// its target — the half of an atomic write that can fail, split from the half
// that practically cannot, so SaveBodies can do all of the first before any of
// the second. Both names are relative to the store's directory.
type stagedFile struct{ tmp, path string }
