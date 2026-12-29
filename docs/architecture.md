# furrow — architecture

furrow is a clonable, git-native, plain-text task tracker — an alternative to
GitHub Projects/Issues — written in Go (module
`github.com/akira-toriyama/furrow/v12`, Go 1.27+). One board can live outside the
repos it backs and be reached by configuration (a central board — each task
carries its repos as first-class `owner/repo` identifiers, so one board can back
many) or sit repo-local in a single repo's `.furrow/`. This document describes
how the code is organized, why the layers are shaped the way they are, and which
invariants hold the design together. It is the canonical reference for the
package layout; the storage *rationale* lives in [`non-goals.md`](non-goals.md).

For terms, see [`glossary.md`](glossary.md); for explicit non-goals, see
[`non-goals.md`](non-goals.md).

---

## Dependency layers

furrow follows a hexagonal (ports-and-adapters) layout. Dependencies point
**inward**: presentation depends on the coordinator, which depends on adapters,
which depend on the pure domain. The domain depends on nothing but the standard
library.

```
                         cmd/furrow/main.go
                     os.Exit(cli.Execute())
                                 |
                                 v
     internal/cli (cobra) — the ONLY presentation layer in-repo
     command/flag parsing, human/JSON rendering
                                 |
                                 |  (every mutation & query)
                                 v
                          internal/app
                  the ONE mutation funnel
              (Store + Config + Clock coordinator)
                                 |
              +------------------+------------------+----------------------+
              |                  |                  |                      |
              v                  v                  v                      v
     internal/config   internal/store/fsstore  internal/store/memstore  internal/gitrepo
     read config.toml  the store's FS adapter   in-memory fake           git subprocess
     (clamp, no write) (atomic write,           (tests)                  adapter (git ops;
                         lazy body load,                                 implements no
                         random ids)                                     core port)
                                 |                  |
                                 +------------------+
                                 |  (implement core ports)
                                 v
                          internal/core
                  PURE domain: Index/Task structs,
                  the core.MarshalTask/MarshalMeta paths,
                  ports (Store, Clock), validate, index ops
                  imports: stdlib only

   leaves: internal/schema (JSON Schema source), internal/version (ldflags),
     internal/query (`-q` parser -> AST),
     internal/recur (`--repeat` -> RRULE; a stored rule -> next occurrence)
```

A dependency arrow means "imports". Note what is **absent**: `internal/core`
imports no other furrow package and no third-party library; `internal/cli` never
imports a store adapter for mutation — it goes through `internal/app`. furrow is
**CLI-only**: the front-end (ridge, a TUI) is a separate repo consuming the
same `--json`/`--ndjson` contract an agent does.

### Package responsibilities

| Package | Role |
|---|---|
| `cmd/furrow/main.go` | Entry point. Just `os.Exit(cli.Execute())` — no logic. |
| `internal/cli` | cobra adapter and the **only** in-repo presentation layer: parse flags, call `app`, render (human table or `--json`/`--ndjson`), map errors to exit codes. Holds no task logic. |
| `internal/app` | Coordinator. Wires a `Store` + `Config` + `Clock`; exposes every mutation/query as a method. The **only** place that mutates state. |
| `internal/config` | Loads `.furrow/config.toml` (clamp-don't-reject). Produces an effective `Config`. Also owns the surgical single-key editor behind `furrow config set`, the one config writer. |
| `internal/store/fsstore` | The filesystem adapter behind `core.Store`: atomic writes, lazy body load, random id generation. |
| `internal/store/memstore` | In-memory `core.Store` twin for tests (a normal package, not a test helper). |
| `internal/gitrepo` | git subprocess adapter behind `sync`, `doctor`'s freshness probe and autocommit (command assembly + error classification). Driven only through `internal/app`. |
| `internal/core` | Pure domain: the entity structs, the `Marshal*`/`Unmarshal*` single path (incl. the unknown-key passthrough), the `Store`/`Clock` ports, `Validate`, the two-sided version gate, and in-memory index ops. |
| `internal/schema` | The stored files' JSON Schemas; `Of` derives the commands' from Go types. |
| `internal/recur` | Recurrence, a leaf beside `query`: the short `--repeat` spelling to one RFC 5545 RRULE line, a stored rule to its next occurrence. The only importer of the RRULE library and only package that knows the grammar; `internal/app` owns WHEN a rule advances (a close). The library traps it contains are the doc comments on `Next`, `Skips`, `ruleParts`, `refuseDtstart`, `refuseOutOfReach`, `OffLattice` and `naked`. |
| `internal/query` | Pure parser (stdlib only) for the `-q` typed-query DSL, producing an AST. It knows the GRAMMAR, not furrow's fields; `internal/app`'s `compileQuery` binds it to the one task predicate every filtering read uses. |
| `internal/gittest` | Test-only: isolates real-git tests from ambient git config at the process-env level, from `TestMain`. Imported only by `_test.go` files. |
| `internal/testutil` | Test-only, like `gittest`: the user-level config fixture under an isolated config home. Imports nothing of furrow's own, so any package's `_test.go` files may use it. |
| `internal/version` | Build identity: the `-ldflags` values, else what Go embedded in the binary. A checkout build's version is `"dev"`; a `go install <package>@<version>` build reports its module version. |

---

## The purity rule

`internal/core` is the spine, and it is **pure**: it imports only the Go
standard library. It must **not** import:

- `cobra` (a presentation concern), or
- `os` or `path/filepath` (filesystem access is an adapter concern).

The domain reaches the outside world only through interfaces it declares itself;
the doc comment atop `internal/core/task.go` states the rule in-code.

### Ports live IN core

The seams between the pure core and the outside world are interfaces declared in
[`internal/core/ports.go`](../internal/core/ports.go):

- **`Store`** — persists the shards and bodies, owning *all* path construction
  and *all* atomicity. The method set and each method's invariant (`Save`
  canonicalizing the caller's index in place, the ungated `BoardVersion`, the
  one raiser `SetBoardVersion`) are the doc comments in
  [`internal/core/ports.go`](../internal/core/ports.go) — read them there.
  `fsstore` reaches every file through an `os.Root` on the store's directory, so
  a symbolic link out of the board is refused (`symlink-escape`), never followed
  ([`root.go`](../internal/store/fsstore/root.go)).
- **`Clock`** — supplies `Now()`; injected so tests are deterministic
  (`core.SystemClock()` in production).

Both adapters carry `var _ core.Store = (*Store)(nil)`; `cli` never imports a store
adapter; `app` also imports `fsstore` to build its stores and for `WriteFileAtomic` and the `WriteFileIn` family. `internal/app` widens it slightly as
`app.Store` (`DeleteBody`, `BodyFile` for the `$EDITOR` shell-out).

### "Crossing a layer means a missing port"

If a layer wants to reach across to something it should not import, the answer
is **not** the import — it is a new (or wider) port: the core never grows an
`os` import to "just read a file"; it grows a `Store` method the adapter
implements.

---

## The single-marshaller invariant

The serializers in
[`internal/core/marshal.go`](../internal/core/marshal.go) are the **one and only**
paths that serialize a persisted value to bytes: `core.MarshalTask` writes one
`tasks/<id>.json` (likewise `MarshalEpic`), and
`core.MarshalMeta` writes `meta.json` — only from `Store.SetBoardVersion` (i.e.
`furrow upgrade`), the fresh-store stamp and `Store.PruneMetaExtras`
(`furrow tidy --unknown-keys`), never on the ordinary write path (see the
version gate). The index has no serialized form (its normal form is what
`core.Canonicalize` enforces in memory). No other code calls `json.Marshal` on a
persisted type.

Why one path: **bytes written by `furrow` equal bytes a human or Claude would
hand-edit**, so re-saving an untouched task produces zero git churn.

### The determinism contract

`MarshalTask` and `MarshalEpic` normalize (`canonicalizeTask` and
friends), and every `Marshal*` encodes via the one encoder,
`encodeCanonicalWithExtras`. The byte recipe is the
`MarshalTask` doc comment, the set-vs-sequence slices are `canonicalizeTask`'s,
and the lane → priority → id order is `core.TaskOrder`'s; the per-shard goldens
under [`internal/core/testdata/`](../internal/core/testdata/) exercise it.
Reordering struct fields changes every diff: a schema bump and a golden update,
never casually. A parse failure in `Unmarshal*` is a *validation* error, not an
internal fault.

### Unknown-key passthrough (the other half of the version gate)

[`internal/core/passthrough.go`](../internal/core/passthrough.go) makes the
round-trip **lossless**: the `Unmarshal*` decoders park every **top-level** key
the binary does not know in an unexported `extras` field, and the matching
`Marshal*` re-emit them sorted, after the known keys. The file's header says
why a field added without a bump needs it, and its doc comments keep the two
rules behind reproduced corruptions: "known?" is `strings.EqualFold`
(`isKnown`), and **`Task` must never grow a `MarshalJSON` method**
(`encodeCanonicalWithExtras`). **The gate stops a bumped schema from being
misread; the passthrough stops an unbumped one from being destroyed.**
Preserved is not honoured, so `lint` warns `unknown-shard-key` over all four
written file kinds — in `archive/` as in the board, the same set
`tidy --unknown-keys` prunes — and "bump on a shape change" still stands
(`TestShardFieldsGolden`, below). Limits: top-level only
(`$defs.checklistItem` stays `additionalProperties: false`); not retroactive
(a shared board is safe only once EVERY writer, pinned CI callers included, has
passthrough); new shard fields go at the END of the struct, or key order churns
against an old binary's re-emitted extras.

### How the invariant is guarded

- **Golden round-trip tests.** `internal/core`'s shard goldens freeze each shard
  marshaller's bytes, and write → read → write must stay byte-identical.
- **Schema drift test.** [`docs/schema/`](schema/) holds a copy of every schema
  `furrow schema` prints, the commands' (`read/`) on `furrow init`'s lanes; CI
  diffs all.
- **Struct-fingerprint golden.** `TestShardFieldsGolden`
  (`internal/core/schema_fields_test.go`) fails on any change to a persisted
  type's json keys or their order, naming the version to bump; its doc comment
  says why the default answer is BUMP. Accept a deliberate shape with
  `-update-fields`.
- **Frozen board.** `TestFrozenBoardRoundTripsByteIdentical`
  (`internal/store/fsstore/frozen_board_test.go`) round-trips a committed board
  **the code under test did not write** through each file kind's writer: same
  file set, every byte and mtime untouched. Its header lists what only it
  catches; `-update-board` rewrites the board, putting the flag-day decision in
  the diff.
- **Single-path grep guard.** `scripts/check-marshal-singlepath.sh` fails on a
  `json` encode or decode call outside the files its header sanctions —
  **decoders too**, since a raw `json.Unmarshal` into a `Task` skips the passthrough.
- **Schema write guard.** `scripts/check-schema-write-guard.sh` confines
  `core.SchemaVersion` to the files its header lists. The regression it guards
  fails **silently** — see the outage below.

---

## The `repos` field and the two-sided version gate

A task carries a **first-class `repos` set** (`owner/repo`, 0..N, the same set
semantics as labels; a repo is **not** a label; an empty set is a **draft**).
Promoting it to a schema field is what motivated the **version gate**, whose
governing idea is: `core.SchemaVersion` is the schema **this binary writes**;
`meta.json`'s `schema_version` is what **the board declares**. They are two
different numbers, and the board's is an **INPUT to every read and write, never
an output**. A binary reads and writes only a board declaring *exactly* its own
schema:

- **A *newer* board** is refused (`core.CheckSchemaVersion`, kind
  **`schema-too-new`**, exit 3 — fix the binary): preserving (the passthrough)
  is not understanding.
- **An *older* board** is refused too (kind
  **`schema-upgrade-required`**, exit 2 — run `furrow upgrade`): no code here
  reads a schema this binary does not write. `core.CheckReadable` is the READ
  gate, `core.CheckWritable` the WRITE gate.

Their doc comments (`internal/core/task.go`) carry the reasoning and the
`details`. Both adapters gate every load of a shard and every write;
`Store.ForUpgrade` is the one view that reads an older board, for
`App.Upgrade`. `furrow sync` still syncs a stale board (upgrades arrive
that way), but sends nothing half-upgraded, nothing to a newer upstream, and no
board its reads refuse (repairs still arrive).
**No ordinary write raises `meta.json`'s version**:
only a fresh, empty store is stamped; beside shards, a garbled `meta.json` is
an error and a missing one **`meta-missing`** (exit 2), never a fallback to the binary's version (`fsstore.Store.LoadMeta` /
`BoardVersion` say why). This is the fix for the 2026-07-13 outage recorded in
[`non-goals.md`](non-goals.md#no-automatic-schema-migration), and
`scripts/check-schema-write-guard.sh` makes the regression un-writable. The
half the gate cannot see — a field added WITHOUT a bump — is the
passthrough's (above).

### `furrow upgrade` — the one raiser, and a flag day

`App.Upgrade` ([`internal/app/upgrade.go`](../internal/app/upgrade.go)) is the
only caller of `SetBoardVersion`; its comments, `UpgradeReport` and
`furrow upgrade --help` carry the contract (preview unless `--yes`, both
stores, every task and epic shard re-serialized, idempotent, no downgrade).
It starts from `core.UpgradeFloor`, the schema the previous major
wrote; a board below it is refused whole (`core.CheckUpgradable`, kind
**`schema-too-old`**, exit 2), and a hop's one conversion is `convertV14`.
`TestUpgradeTurnsTheV13BoardIntoTheFrozenBoard` holds it to committed bytes: a
v13 board, upgraded, must be the frozen board. It raises the version last, so
a killed run leaves v13 declared. Git can bring v13-shaped shards onto a board
that declares v14, so `App.Upgrade` asks the shards too: a record
`Task.V13Keys` / `Epic.V13Keys` names is converted by the same steps.
Until then `lint` errors `shard-outdated`. It is a **flag day** whose order furrow
cannot enforce, because it cannot see the fleet's pins; README's
[Raise a board's schema](../README.md#raise-a-boards-schema-furrow-upgrade)
states that order. `sync-task-lane.yml` pre-flights
`furrow board --json` and fails with one annotated error when
`.writable != true`.

### `board` reports; it never fails

`App.Board` reads the version **ungated** (`Store.BoardVersion`) and
**reports** the schema fields (`SchemaTriple`, `internal/app/board.go`)
instead of raising: `board` is the last command that works when board and
binary disagree, which makes it the CI pre-flight. A stale board
refuses every read, a stale `archive/` only what opens it (`furrow lint`),
and `writable` stays true. A worktree copy (`copy_of`) or a symbolic link out of
the store that halts writes (`App.haltingLink`) makes it false; `schema_state`
stays the schema's.
The same contract makes its `git` key a **state, never an error** — `BoardGit`
and `boardGit` (same file) give the closed vocabulary and the probes.

---

## The store

`internal/store/fsstore` is the only package that touches the filesystem for the
store; it takes the few config values it needs (lane order, id prefixes/width) as
arguments so it never imports `internal/config`.

A `.furrow/` store directory contains:

```
.furrow/
  tasks/<id>.json      one shard per task — written ONLY via core.MarshalTask
  epics/<id>.json      one shard per epic (e- ids) — core.MarshalEpic
  bodies/<id>.md       prose, one file per task OR epic (hand/agent editable;
                         ids are prefix-disjoint, so one directory is unambiguous)
  bodies/assets/       <id>-<sanitized-name>, written ONLY via Store.SaveAsset / SaveAssetRaw
  meta.json            {"schema_version": 14} — MarshalMeta; stamped only on a
                         fresh store (`init`) or by `furrow upgrade`; an ordinary
                         Save READS it (the write gate) and leaves it alone
  config.toml          human config (written by `init`, then only by `furrow config set`)
  archive/             a sibling sharded store for aged done tasks
  .gitattributes       bodies/*.md + archive/bodies/*.md merge=union (init)
```

### Load and Save (shard fold / split)

`fsstore.Load` folds every `tasks/*.json` shard into one `core.Index` and
records the bytes it read; `fsstore.Save` is the inverse and touches **only what
this index changed**, so a no-op save touches no files and a shard this index
never met is left as found — the store takes no lock, and the
old sweep deleted a concurrent writer's new shards (t-msqv). `Save` *reads* `meta.json`
as the write gate's input and stamps only an empty store; the index
carries no version. The rules and their history are `fsstore.Save`'s doc
comment (`memstore.Save` answers the same two questions per entry). An epic
shard is read, written and refused by the same code: `core.Shards` describes
each kind once, and where the two differ, the difference is a field of it. The
same-task race it leaves — the later `Save` wins — is closed one layer up, by
[the board lock](#the-board-lock).

### Atomic writes (tmp + rename)

Every write is a temp file in the **destination directory**, `fsync`, then
rename over the target (`atomicWrite`): a crash never leaves a half-written
file. A write of several files is recorded in `.local/unfinished-write` while
it runs, a pull's rebase in `.local/unfinished-pull`, and the next holder of
the board lock undoes one that stopped part-way (`fsstore/unfinished.go`,
`app/sync_unfinished.go`), and is refused while `.local/stranded-stash` names
an entry still in `git stash` (`app/stranded.go`). Bodies are all staged, then
all renamed (`SaveBodies`).

### Lazy body load

The `Index` holds only metadata. The prose is at `bodies/<id>.md` — a path the
id decides, so no shard stores it — and `LoadBody` reads it on demand. Metadata diffs per field, prose per
task, and long markdown never collapses into an escaped JSON string.

### Frozen, collision-free random ids

`NextID` returns a **random** id (prefix + Crockford-base32 suffix,
`[ids].width` chars) from **no shared counter**, so separate worktrees never
mint the same id, and the mint skips an id retired to `archive/`
(`App.uniqueIDExcluding`). Both stores **refuse to `Save`** an index carrying
an id that is duplicated, empty or a path, and an epic likewise
(`core.Shards.CheckSave`, whose doc says why reads stay open). Archive and unarchive refuse an id the board and
`archive/` hold as two tasks, and finish the move when it is one task an
interruption left in both (`core.SameTask`), refusing instead where that would drop a line of
`archive/`'s body, its title heading aside; while an id sits in both, any move
carrying an asset it owns refuses where the two copies differ beyond what git
makes of one file — line endings, and the git-lfs pointer a checkout leaves;
`sameAsset` names the cases it recognizes. Ids are **frozen** (never reused or
renumbered); legacy numeric ids coexist. The clash handling is
`fsstore.NextID`'s doc comment.

### memstore

`internal/store/memstore` is the in-memory `core.Store` (a normal package, not
a test helper; its `BodyFile` returns `""`, so `$EDITOR` is unavailable).

**It may never promise LESS than fsstore**: every divergence lands as a test
that is green against a shape no real board can hold. How it canonicalizes and
isolates is `memstore.Save`'s and `memstore.Load`'s doc;
`internal/store/memstore/parity_test.go` pins the divergences that shipped,
against a real `fsstore`.

---

## The coordinator and the CLI contract

`internal/app` is the **only mutation funnel**: the CLI (and any front-end,
through the CLI/JSON contract) calls `App` methods, one per verb; the
authoritative list is the exported method set of [`internal/app`](../internal/app).
One place for every edit is what keeps the invariants from being re-implemented. `App.load()` canonicalizes on
every read, so reads see lane→priority→id order regardless of any hand-edit.

**Every verb reads the board once** — writes through `App.mutate`/`mutateIn`
(a verb that validates first applies against the index it already holds), and
the reads through their own single snapshot (`listMatched`, `epicDetailIn`,
`epicMemberStats`; a search and the counts its notes print share one
`SearchRun`). A second load is a second snapshot: `check` once range-checked
on one and indexed on another, a panic when a co-writer shortened the list.

**A write that changes nothing leaves `updated` alone.** Every write path
re-marshals the shard after the edit and compares bytes (`App.stampIfChanged`;
`shardChanged` for the batch paths): equal bytes, no stamp — the `Save` still
runs, since `Store.Save` writes only changed shards and a path that moved a
NEIGHBOR (a placement's respace) must persist it. `updated` is the clock `is:stale`,
`revisit`, `lint`'s reconcile-gap and `-q updated:` read, so an idempotent retry
must not reset it. Epics obey the same rule (`mutateEpic`); PROSE is the
exception — `note`, `done --note`, a body replacement stamp whenever they
write the body, which lives outside the shard where the comparison cannot see
it; a replacement equal to the stored body writes nothing.

The invariants the funnel keeps, beyond what each verb's `--help` promises:

- **`Move` / `Done`**: moving INTO the done lane stamps `Closed`, moving OUT
  clears it; the parked lanes leave it alone.
- **Actionable has one definition** (`App.readiness`: in a `[next].lanes` lane,
  every dep done, no start ahead — NOT epic-aware), shared by `-q
  is:actionable`, `ls`'s ★ and `next`, which narrows it further
  with the active-epic scope (`App.nextScopeIn`) and by who works a task
  (`QueryOpts.ByAssignee`), so across the board ★ is a superset of what `next`
  hands out. Lane semantics live in config, never in core.
- **An epic's state is its lane**, read by role (`core.EpicLanes`), never by name.
- **Epic roll-ups and an epic's repos are derived, never stored**: ONE pass
  over the full index (`App.membersIn`), so a read filter cannot under-count an
  epic, plus the archive for an epic that ran and has no task left; `epic` is
  the GROUPING and `deps` the GATE (a DAG across epics), so they never nest.
- **Assets move by one rule** (`asset_hold.go`, shared by archive / unarchive /
  rm): a store loses a file only when nothing remaining there holds it — no
  remaining body shows it, no remaining entity owns it — and a move never
  writes the git-lfs pointer a checkout leaves over the file it names, in the
  cases `pointerOf` recognizes. Planned before any write, applied after both
  indexes are durable, so a run stopped between the two saves is finished by
  its re-run; the move docs name the leftovers of the other stops, some of
  which nothing clears.
- **`[[id]]` links have one definition** (`internal/core/links.go`), read by
  both `show --backlinks` and `lint`'s dangling-link check, so the two can never
  drift; a bare id is not a link and a `[[id]]` inside code is inert.

### The board lock

A write is read, change, write back, so two writers on one task each wrote
from a stale read and the later `Save` undid the earlier at exit 0 (t-fvk0:
20 concurrent `note`s kept 2 to 8). `App.LockBoard`
(`internal/app/boardlock.go`) makes one machine's writers take turns:

- **What it is**: `flock(2)` on the store directory (`internal/dirlock`) — no
  lock file, nothing in `git status`, and the operating system drops it with
  the process, so a killed writer leaves nothing to clear.
- **Who takes it**: every writing command, when it opens the board
  (`lockingCommand` in `internal/cli/root.go`), until the process ends — the
  autocommit and the body journal are inside it. An arm that reads stdin reads
  it first (`openAppLockLater`); `edit` lets go before the editor opens. Reads
  never take it.
- **A read and a pull**: git rewrites the checkout's files one by one, and a
  read between two of them answered "not found" or "corrupt" at random. `sync`
  marks its pull in `.local/pulling`; a read waits while the mark is up and
  the lock is held, and the CLI holds its output and runs the command again
  when the mark changed under it (`app/steady.go`, `cli/steadyread.go`).
- **`sync`** holds it from its pre-flight until the pull has rebased: a write
  landing under the rebase was lost, and one between the commit and the
  rebase could leave conflict markers in a shard. The fetch comes before and
  the push after, so no write waits for the network. Both name commits, as
  another sync moves the refs meanwhile: the pull rebases onto the upstream
  commit it read when its turn began, and the push sends the commit that turn
  ended on. The fetches of one checkout take turns on `.local/`: a running
  fetch empties `FETCH_HEAD`. A wait that lasts says on stderr what it waits
  for, and the fetch and the push stop at a limit (`sync --help`).
- **A wait that runs out** (30s) is retryable: `board-busy`, nothing done
  that turn, stdin kept. So is a write under a rebase — `git rebase --abort`
  would take it; a killed `sync`'s is `sync-op-in-progress` — and a read no
  pull left alone.

It spans one process, not a session's read and its later write — across that
gap only a body or section replacement loses another writer's change, and
`edit --expect-updated` refuses it (`stale-read`) — and not two machines,
which meet in `sync`.

### CLI commands

Registered in [`internal/cli/root.go`](../internal/cli/root.go); each command's
contract — flags, `--json` shape, exit codes — is its `--help`, never a copy here
or in the README, whose table is generated from this tree:

`init`, `add`, `ls`, `show`, `next`, `brief`, `revisit`, `search`, `stats`,
`board`, `doctor`, `edit`, `note`, `reconcile`, `attach`, `done`,
`move`, `set`,
`check`, `epic`,
`apply`, `sync`, `archive`, `unarchive`, `rm`, `tidy`, `upgrade`, `lint`, `config`, `schema`, `version`, `vocab`
(the hidden `commands` is the README table generator's own).

### Output, errors, and exit codes

- `--json` writes to **stdout only**, logs and errors to stderr. `--json`
  and `--ndjson` are honored **wherever furrow emits JSON**: `jsonMode()`
  (`internal/cli/output.go`) is the single predicate, `emitObject`/`emitList`
  the single emitters (indented, or compact one-per-line). Which command emits
  an array and which one object is read off its signature (`furrow --help`).
  CLI JSON uses the shards' encoding, null for each key they omit.
- **Read filters resolve through one path.** Every filtering read (`ls`, `next`,
  `revisit`, `stats`, `search`) takes the same `-l`/`-r`/`-q`/`-e` (`--lane` all but
  `next`, `-n` all but `stats`), and the
  batch mutators (`set`/`done`/`move`) take `-q` (with `--all-repos`) as a
  write-side selector resolved through that very path, so `ls --all -q …`
  previews exactly what the write would touch. `-r` is the scope control (`--all-repos` lifts the
  scope), `-l` a pure tag filter;
  within `--lane` or `-l` a comma is OR and repeats union (`StringArray`,
  never double-split), while `-r` and `-e` take one value each (an OR over
  several is `-q 'repo:a,b'` / `-q 'epic:a,b'`). An unknown `--lane` value fails fast (exit 2 + `candidates`, a
  closed vocabulary); an unknown `-l` tag matches nothing (open) — unless it
  uniquely names a repo, the did-you-mean guard. `TestRepeatableFlagNotationFrozen`
  freezes which repeatable flags split on comma (identifiers) and which take
  values verbatim (free text, paths, URLs). `furrow board [--json]` is the
  introspection read: store path, discovery source, mode/layout, scope, the
  lane vocabulary and the schema fields, without provoking an error.
- **Non-interactive by default**: no prompts; `furrow edit` on a non-TTY prints
  the body path instead of launching an editor. **Destructive ops preview unless
  `--yes`** — the one list is `furrow --help`'s.
- **Exit codes and the error envelope** are `core.Code` and `core.Error`
  (`internal/core/errors.go`), and `furrow --help` prints both. A non-zero exit
  writes one `{"error":{...}}` envelope to stderr, on one line unless stderr is
  a terminal, and callers branch on its `kind` (`furrow vocab error-kinds`) and
  `retryable`, never on the message. `cmd/furrow/main.go` is literally
  `os.Exit(cli.Execute())`.

---

## Configuration

`internal/config` reads `.furrow/config.toml` into an effective `Config` for
every command; **the one writer is `furrow config set`** (a surgical,
git-config-style edit; `furrow init` writes the template once), landed with the
store's tmp+rename. The policy is **clamp-don't-reject**: unknown keys are
ignored, out-of-range values fall back with a warning `furrow lint` surfaces, a
missing file is the defaults; only malformed TOML is an error, a table
defined twice included. One mistake in `[epic.lanes]` drops the whole table
(`config.resolveEpicLanes` says why).

Sections and their defaults:
`[lanes]`, `[epic]`, `[epic.lanes]`, `[next]`, `[priority]`, `[ids]`, `[archive]`, `[lint]`,
`[due]`, `[start]`, `[revisit]`, one `[meta.<key>]` table per key of the board's
own items on a task or an epic, and the top-level `mode` and `default_repo`. The keys and per-key reasoning live in the repo-root
[`config.toml`](../config.toml), which `furrow init` writes with the machine's
`[due].timezone` added and check.sh diffs; `scripts/check-docs-vocab.sh` holds
this list to `config.BoardKeys()`.

`lane` is just a name from `[lanes].order` — the lane enum and the sort
rank at once. `mode` is presentation-only (no schema gate, no byte), so it lives
in `config.toml`, not `meta.json`.

### User-level config: central boards

The user-level `${XDG_CONFIG_HOME:-~/.config}/furrow/config.toml` declares
central boards as `[[board]]` entries (`path`, `scopes`, `repo`,
`auto_filter`, `autocommit`; `config.LoadGlobal` returns them as one
`config.Global`, clamped per entry);
its shape and setup are README's ([Central
board](../README.md#user-level-config-no-per-repo-file)), its per-key reasoning
the repo-root [`config.global.toml`](../config.global.toml). What lives here is
the resolution, split to honour the purity rule:

- **`internal/config`** parses and **clamps per entry** (the cases are
  `config.LoadGlobal`'s doc comment). It never touches cwd and reads only the
  files it is handed.
- **`internal/app`** (the fs/cwd-aware side) is the last arm of `discover`
  after `FURROW_DIR`, a local `.furrow`, and `.furrow-pointer.toml`
  (`resolveGlobalBoard`): the board whose scope is the **longest canonical
  prefix** of cwd wins, and only the winner is `stat`-ed, so a broken path in
  another scope never breaks this directory (`pickBoard`; `FURROW_BOARD` is one
  synthetic entry, `loadGlobalBoards`). Every configured path must pass
  `isStoreDir`, whose doc comment is the rule: furrow's own data makes a store
  whatever sits beside it, and a repo root holding a marked `.furrow` is
  refused, naming it. The walk's own `.furrow` needs no marker, but a removed
  board's remains (`boardRemoved`) are passed by. The order is README's
  [Discovery precedence](../README.md#discovery-precedence).

**Scope vs store.** A `[[board]]` injects a scope repo like a pointer does;
`auto_filter` decides whether reads filter by it (`add` reads it regardless:
the repo a task belongs to, or with an explicit `-r` elsewhere its assignee
repo).
The board's own **`default_repo`** is the FALLBACK, applied only when discovery
ran an arm that declares no scope at all (`FURROW_DIR`, a local `.furrow`) —
the gate is the ARM, not an empty repo; `app.applyBoardScope`'s doc comment
holds why, and why `"auto"` is refused there. `furrow doctor` runs the same
function, so its `scope_repo` can never disagree with the real commands.

**Worktree copy.** `app.applyWorktreeCopy` marks a store the walk finds in a
linked git worktree when a `[[board]]` or `FURROW_BOARD` names the same path
under the main worktree. What a marked store refuses is README's
[Discovery precedence](../README.md#discovery-precedence); the rule and its
limits are `internal/app/worktree_copy.go`'s head comment.

**`autocommit`** is per-machine on purpose (the board config syncs to every
clone and CI) and keyed by the **store**, not the arm; it commits by `furrow
sync`'s rule, is best-effort and never fetches or pushes. The contract is
`App.AutoCommitFlush`'s doc comment, which entry applies is
`app.applyStoreAutoCommit`'s.

**Repo derivation (`repo = "auto"`)** is **file reads only — no git
subprocess**, and its invariant is that **a bare directory name is never
written into `repos`**; the chain (origin URL, ghq-style path, unscoped) and its
worktree handling are [`internal/app/gitorigin.go`](../internal/app/gitorigin.go)'s.
`furrow config init` / `config set --user` are the file's two writers, through
`internal/app`; discovery stays silent on its inert path, so `lint` and
`doctor` are what report a half-written file.

---

## What's NOT in scope

This document covers the *built* architecture. What furrow deliberately does
**not** do — no MCP server or plugin, no GitHub Issues coupling, no binary
store, no sync daemon, no in-repo UI — is catalogued with its rationale in
[`non-goals.md`](non-goals.md). Two facts those choices rest on live above: the
CLI *is* the agent interface, and furrow is non-interactive by default.

---


