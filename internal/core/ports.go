package core

import "time"

// Ports. These interfaces are the seams between the pure core and the outside
// world. They are declared HERE (in core) and implemented by adapters
// (internal/store/fsstore for the real filesystem, internal/store/memstore for
// an in-memory fake used by tests). The app/CLI layers depend
// on these interfaces, never on a concrete adapter — that is what keeps core
// testable without touching disk.

// Store persists the tasks (one metadata shard per id) and the per-task body
// files. Implementations own all path construction (callers never assemble
// ".furrow/tasks/<id>.json" by hand) and all atomicity guarantees (Save must
// never leave a half-written shard).
type Store interface {
	// Load folds every task shard into one Index. A fresh store returns an
	// empty, well-formed Index (Tasks == [], nothing Seen) rather than an error,
	// so `furrow add` works in a fresh repo; the layout version is LoadMeta's.
	// A board that does not declare this binary's layout is refused
	// (CheckReadable), older as well as newer — by this and by every other
	// load of a shard (LoadEpic, LoadEpics, LoadRepo, ListRepos).
	Load() (*Index, error)
	// ForUpgrade returns this store with the older-board read refusal off, for
	// `furrow upgrade` alone: its loads (tasks, epics, repos) answer on a board
	// below this binary's layout, in that layout's shape, which only the
	// upgrade's conversion may read. A newer board is still refused, and writes
	// are gated as ever.
	ForUpgrade() Store
	// Save writes each task as its own shard (via core.MarshalTask) and deletes
	// the shards this index loaded and no longer holds — all atomically and
	// touching ONLY what this index changed: a task is rewritten when its bytes
	// moved from what Load read (Index.Seen), a shard is deleted when Load met
	// it and the index dropped it, and a shard the index never met — another
	// process's add or edit, landed between our Load and our Save — is left as
	// found. The store takes no lock itself; this rule is what makes two
	// writers that hold none lose nothing but a same-task race (the app's
	// board lock closes that one for furrow's own writers). It does NOT raise the board's
	// layout version: it refuses a board that does not already declare this
	// binary's SchemaVersion (CheckWritable), and stamps meta.json only for a
	// genuinely fresh store.
	//
	// Save CANONICALIZES, in both directions, and callers rely on it: the stored
	// task takes the on-disk shape, and idx's own tasks are normalized IN PLACE
	// (that is what MarshalTask does to each &idx.Tasks[i]). So the app returns
	// the just-saved task straight out of idx — sorted+deduped sets, [] not null,
	// UTC whole-second stamps, value/effort clamped — with no re-read. An
	// implementation that skips it does not merely normalize later; it hands its
	// callers a shape no board can hold. The in-memory twin did exactly that, and
	// the app grew point-fixes for it until memstore.Save started round-tripping
	// through the same marshaller.
	Save(idx *Index) error

	// BoardVersion is the layout version the board DECLARES (meta.json), read
	// ungated: 0 means no meta.json at all, and a garbled one is an error, never
	// a guess. Ungated is load-bearing — it is what lets `furrow board` diagnose
	// a board that no other command can open.
	BoardVersion() (int, error)
	// LoadMeta returns meta.json as a record: the declared layout version PLUS the
	// top-level keys this binary does not know (parked by the passthrough). An
	// absent file yields a zero-valued Meta, not an error — the same "0 means no
	// meta.json" contract BoardVersion has, which is derived from this.
	//
	// It exists because BoardVersion cannot answer the question lint needs to ask:
	// it projects the one field it wants and throws the rest away, so a typo in
	// meta.json would be invisible. meta.json's published schema now declares
	// additionalProperties:true (furrow legitimately writes unknown keys back), so
	// `furrow lint` is the only check left that can flag one — and nothing deletes
	// an extra implicitly (only the operator, via `furrow tidy --unknown-keys`), so
	// an unflagged typo is permanent.
	LoadMeta() (*Meta, error)
	// Writable reports whether this binary may write the board: nil = yes, else
	// the refusal every mutation would raise (schema-upgrade-required /
	// schema-too-new). It has no side effects, so callers that only want to
	// REPORT the state (`furrow board`, `furrow lint`, and a move between the
	// hot store and archive/, which must gate both before it writes either) ask
	// this instead of re-deriving the rule — a second copy of the rule is how the two
	// halves drift apart.
	Writable() error
	// SetBoardVersion raises the board to a layout version. It is the ONE
	// deliberate raiser (the engine of `furrow upgrade`); no ordinary mutation
	// may call it, because doing so locks out every binary still on the old
	// layout — including a pinned CI's.
	SetBoardVersion(v int) error
	// PruneMetaExtras drops meta.json's unknown keys and reports their names —
	// `furrow tidy --unknown-keys`' meta arm. It is deliberately this narrow
	// (not a SaveMeta): the layout version must come back exactly as declared,
	// so a general meta writer would be one more door to the version-stamping
	// bug the write guard exists for. An ORDINARY write — gated like every
	// mutation, and a no-op (nil, nil) when meta carries nothing unknown.
	PruneMetaExtras() ([]string, error)

	// LoadBody returns the markdown body for id, or "" if the file is absent.
	LoadBody(id string) (string, error)
	// SaveBody writes the markdown body for id (creating bodies/ as needed).
	SaveBody(id, content string) error
	// SaveBodies writes several bodies as ONE step: every file is prepared
	// before any lands, so a write that fails leaves none of them changed.
	// It exists for the batch prose writes — `done <id>... --note`, a close's
	// generated occurrence bodies — whose all-or-nothing contract a loop of
	// SaveBody calls broke: a note is not idempotent, and a failure on the
	// third body left the first two annotated and duplicated them on the
	// retry. Only the final rename can still split a batch (fsstore), and a
	// rename on one filesystem practically never fails.
	SaveBodies(bodies map[string]string) error
	// BodyExists reports whether bodies/<id>.md is present.
	BodyExists(id string) bool
	// ListBodyIDs returns the ids of all bodies/<id>.md files, for the
	// tasks<->body 1:1 lint check.
	ListBodyIDs() ([]string, error)
	// ListTaskIDs returns the ids of all task shards (tasks/<id>.json), for the
	// tasks<->body 1:1 lint check and shard filename/id integrity.
	ListTaskIDs() ([]string, error)

	// SaveAsset copies data into the task's asset area (bodies/assets/<id>-<name>),
	// choosing a collision-free basename (via NextAssetName) so an existing asset
	// is never overwritten, and returns the final basename it stored. srcName is
	// the caller's file name; the store sanitizes it (SanitizeAssetName) and
	// prefixes the id. The write is atomic. This is the store half of `furrow
	// attach`; the body's markdown reference is added by the app layer.
	SaveAsset(id, srcName string, data []byte) (name string, err error)

	// SaveAssetRaw writes data under the EXACT basename — no sanitizing, no
	// collision suffix. It is the archive round trip's transport (both
	// directions copy an already-final name between the hot store and
	// archive/), never `furrow attach`'s: attach must go through SaveAsset so a
	// caller's file name can neither collide nor escape the assets dir.
	SaveAssetRaw(name string, data []byte) error

	// ListAssets returns every file under bodies/assets/ as name+size, sorted by
	// name (enumeration only — contents are not read), for lint's orphan and
	// oversized checks. A missing bodies/assets/ dir yields nil, not an error, so
	// lint works on a board that never attached anything.
	ListAssets() ([]AssetInfo, error)

	// LoadAsset returns the bytes of the asset with this exact basename, or a
	// NotFound error if it is absent. Used by archive to move an asset with its
	// task (the caller lists first, so absence is unexpected).
	LoadAsset(name string) ([]byte, error)

	// DeleteAsset removes the asset with this exact basename. Absent is not an
	// error (mirrors DeleteBody), so a re-run after a partial archive is idempotent.
	DeleteAsset(name string) error

	// NextID returns a fresh, random, collision-resistant id (e.g. "t-k3m9p":
	// prefix + a random Crockford-base32 suffix). There is no shared counter, so
	// concurrent adds in separate worktrees won't collide. The caller (app) is
	// responsible for ensuring the id is not already present in the index, nor
	// retired to the archive store, which this port does not see.
	NextID() (string, error)

	// LoadRepo returns the review record for an owner/repo, or ok=false when the
	// repo has never been reviewed (no shard yet). One shard per repo under
	// repos/, the per-repo twin of a task shard.
	LoadRepo(repo string) (rec *RepoRecord, ok bool, err error)
	// SaveRepo writes one repo review shard (via core.MarshalRepo), atomically
	// and only when its bytes changed — the repos/ twin of a task Save.
	SaveRepo(rec *RepoRecord) error
	// ListRepos returns every repo review record, sorted by Repo. A store that
	// has never recorded a review yields nil, not an error (the repos/ dir may
	// not exist), so the staleness nudge works on a board that never reviewed.
	ListRepos() ([]RepoRecord, error)

	// LoadEpic returns one epic by id, or ok=false when no shard exists. The
	// per-epic twin of loading a task shard.
	LoadEpic(id string) (e *Epic, ok bool, err error)
	// LoadEpics returns every epic, sorted by ID. A board with no epics/ dir
	// yields nil, not an error — a board that has never declared a box is a
	// legitimate state, not a broken one.
	LoadEpics() ([]Epic, error)
	// SaveEpic writes one epic shard (via core.MarshalEpic), atomically and only
	// when its bytes changed — the epics/ twin of SaveRepo, and like it, gated on
	// the board's layout version: an outdated board takes no write of any shard
	// kind, or a stale board could still be mutated through its newest entity.
	SaveEpic(e *Epic) error
	// DeleteEpic removes one epic shard (epics/<id>.json). Absent is not an
	// error (mirrors DeleteBody), so a re-run after a partial `furrow epic rm`
	// is idempotent. Gated like every write. It deletes the SHARD only: the
	// box's body and any member's `epic` field are the app's to settle first —
	// a store cannot know what still points at the box.
	DeleteEpic(id string) error
	// ListEpicIDs returns the filename stems of epics/<id>.json — the epics/
	// twin of ListTaskIDs. No lint compares them with the ids the shards carry
	// (shard-misnamed is the task shards' check only).
	ListEpicIDs() ([]string, error)
	// StaleEpicShards and StaleRepoShards name the epics (by id) and the repo
	// records (by owner/repo) whose stored shard is not the bytes MarshalEpic /
	// MarshalRepo writes for the record it decodes to: an older layout's shape
	// (a key that has since become required is absent), or a hand edit. A task
	// shard in that state is rewritten by ANY Save; an epic or repo shard only
	// by a write to that very record, so `furrow upgrade` asks here — once for
	// its preview's count, once for the set its apply re-saves. Read-only and
	// sorted. A shard whose filename and content disagree about its identity is
	// left out: re-saving it would write a second file, and no lint names that
	// state for an epic or repo shard, so it stays as found. A store that keeps
	// records rather than bytes has none.
	StaleEpicShards() ([]string, error)
	StaleRepoShards() ([]string, error)
	// NextEpicID returns a fresh, random, collision-resistant epic id (e.g.
	// "e-k3m9"): the epic prefix plus the same random Crockford-base32 suffix
	// NextID uses. Separate from NextID because the PREFIX is what tells an id's
	// entity kind apart on sight, and a shared generator would have to be told
	// which kind it was making anyway.
	NextEpicID() (string, error)
}

// SessionRegistry is the port over the live-session registry an AI coding
// harness keeps on this machine (implemented by internal/claudecode for Claude
// Code). Sessions returns every registered session whose process is still
// alive. An error means a registry EXISTS but cannot be read — the write guard
// stands down on it and says so; a machine with no registry at all is
// (nil, nil), which is simply "no other sessions".
type SessionRegistry interface {
	Sessions() ([]Session, error)
}

// Clock supplies the current time. Injected so tests get deterministic
// timestamps and the marshaller's UTC/whole-second contract is easy to honor.
type Clock interface {
	Now() time.Time
}

// systemClock is the production Clock. UTC with whole seconds keeps RFC3339
// output stable (no fractional component) for clean git diffs.
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// SystemClock returns the real-time Clock used outside tests.
func SystemClock() Clock { return systemClock{} }
