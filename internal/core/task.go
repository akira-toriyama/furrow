// Package core is furrow's pure domain. It models the task index and owns the
// single deterministic serialization path for the store's per-task shards.
//
// PURITY RULE (the spine — see docs/architecture.md): this package imports only
// the standard library, and must NOT import cobra, os, or filepath. Filesystem
// access lives in internal/store; presentation lives in internal/cli (furrow is
// CLI-only — any TUI/GUI front-end is a separate repo that drives furrow through
// its CLI/JSON contract). They reach the filesystem through the ports declared
// here (ports.go). Crossing a layer means a port is missing, not that core
// should grow an import.
package core

import (
	"fmt"
	"strings"
	"time"
)

// SchemaVersion is the layout this BINARY writes. The board's own version lives
// in exactly one file, .furrow/meta.json (see Meta) — never in a task shard, so a
// version bump is a single-file change and no shard becomes a cross-write merge
// point. The two are not the same number, and that distinction is the whole
// point: a binary may only write a board that already declares this exact
// version (CheckWritable), and nothing but `furrow upgrade` may raise a board.
//
// Bumping this const is therefore a FLAG DAY, not a code change: this binary
// then refuses every board still on the old layout until `furrow upgrade`
// raises it, and a raised board refuses every older release in turn (the
// fleet's pinned task-lane CI). Order matters — release furrow, bump
// every caller's pin, THEN `furrow upgrade --yes` the board. Bump only on a
// read-breaking layout change, and update docs/schema/ + goldens in the same
// change. The history below is the only copy (the published meta schema's
// description points here), so extend it on every bump.
// v14 = furrow v12's layout, the one bump of that major: every shard change
// v12 makes joins this version, and each appends its own line here in the
// change that makes it (what moved, and what a binary that merely PRESERVED
// the old shape would get wrong).
//   - an epic's `pinned` is gone, with `epic set --pinned` and the band it put
//     at the top of `next` and `brief`. `upgrade` drops the key and reports how
//     many epics held true. A binary that preserved the key would go on handing
//     out an epic's tasks past the active one.
//   - an epic's `active` and `standing` are its `lane`, one of the board's
//     [epic.lanes]. A binary that preserved the two booleans would read every
//     epic as inactive, and hand out no epic's tasks.
//   - an epic's `repos` is gone: its repos are computed from its tasks
//     (EpicRepos). `upgrade` drops the key and lists what no task says. A
//     binary that preserved it would go on judging an epic by a list its tasks
//     have left behind.
//   - a task gains `start` (omitempty): the instant before which it is not to
//     be started, and `due` is left with the deadline alone. `next` and
//     `is:actionable` hold the task back until then, and `-q start:`,
//     `has:start` and `--sort start` read it, and `epic set --anchor` moves a
//     follower's with its due. A binary that preserved the key would refuse
//     those words, hand the task out early, and move the due alone.
//   - a task's `claim` is gone, with `furrow claim`, `furrow release` and the
//     reads that named the holder. `upgrade` drops the key and reports how many
//     tasks held one. A binary that preserved the key would go on naming a
//     holder that no command can replace or release.
//   - a task gains `meta`, the board's own items, and an epic's `meta` holds
//     any JSON value in place of a string. The keys a value may have are the
//     board's [meta.<key>] tables in config.toml, each with the value's type,
//     and `sync` merges the object key by key. A binary that preserved the
//     key would let any key and any type in, and merge two keys set on two
//     clones into a conflict.
//
// v13 = furrow v11's layout. It is also the first layout `furrow upgrade`
// does not reach from every older one — see UpgradeFloor.
//   - a task's `status` is `lane` (the one word the CLI, the config and the
//     docs already used). A binary that preserved `status` would read every
//     task as laneless.
//   - a task's `anchor` is `follows` (the epic whose day its due follows; an
//     epic's `anchor`, the day itself, keeps its name, so the two keys no
//     longer share one word for two things). A binary that preserved `anchor`
//     on a task would move an epic's day and leave every follower's due behind.
//   - an epic gains `activated` (omitempty): the instant it was last
//     activated, which leaving the active lane reads to name the
//     previous epic and `sync` reads to name a switch. It was a line in the
//     epic's body, and v11's `upgrade` carried the newest into the field. A
//     binary that preserved the key would go on reading bodies, and name as
//     previous an epic other than the one this furrow names.
//   - the review record is gone: a task's `reviewed`, an epic's `reviewed`
//     and the repos/ shards (`last_reviewed`, `last_agent_reviewed`), with
//     `furrow review`, `[review]`, revisit's epic_review_due and the
//     `unreviewed` count that read them. `upgrade` drops the keys, removes
//     repos/ and reports how many held a stamp. A binary that preserved the
//     keys would go on writing `"reviewed": null` into every task shard and
//     answering `-q reviewed:` from a clock nothing sets any more.
//   - a shard's `body` is gone, from tasks and epics: it held the path
//     bodies/<id>.md, which the id already decides, under the word every
//     `--body` flag uses for the prose itself. `show`, `epic show` and `brief`
//     now give the prose as `body` (it was `body_text`), and `upgrade` drops
//     the key. A binary that preserved it would print a path where this one
//     prints the prose.
//   - a task gains `assignee_repo` (omitempty): the one repo that works it,
//     apart from the `repos` it belongs to. `set --assignee-repo` writes it,
//     and `-q assignee-repo:` / `has:assignee-repo` / `is:delegated` read it,
//     as does the repo scope of `next`: a task with one is handed out in that
//     repo's scope alone. A binary that preserved the key would refuse those
//     three query words and hand the task out wherever it belongs, so a board
//     could record who works a task and never be asked.
//   - a task gained `claim` (omitempty): {by, until}, the writer working it
//     and the instant that word ran out. v14 dropped it.
//
// v12 = the per-epic `successor` (omitempty): the epic declared to open after
// this one closes. `epic done` proposes it in place of the computed previous,
// lint's epic-successor-* rules read it, and `epic rm` counts it as a
// reference — so a binary that merely PRESERVED it would close an epic and
// point the session back at the previous focus while the human's declared
// plan rode along unread. A board that plans nothing keeps its exact pre-v12
// bytes and no shard rewrites on upgrade.
// v11 = the anchor pair: an epic's `anchor` (the calendar day its
// followers' dues are derived from) and a task's pointer at that epic (spelled
// `anchor` until v13, `follows` since). `epic set --anchor` moves every
// follower's due by the day delta and `-q follows:` / `has:follows` select on
// it, so a binary that merely PRESERVED the pair would leave a moved date
// behind on every task it wrote — and report the board clean. Both are omitempty, so a board that anchors
// nothing keeps its exact pre-v11 bytes and no shard rewrites on upgrade.
// v10 = the per-task `repeat` rule and its `repeat_anchor` (a close writes the
// next occurrence). v9 = the per-epic `reviewed` timestamp (omitempty): `furrow review
// <epic-ref>` stamps it and revisit's epic-review-due reads it — the STANDING
// epic's review cadence on the [review].stale_after_days clock. An older binary
// would PRESERVE the stamp but silently never nag, and a `furrow review` run
// through it would stamp nothing — the review record a human believes they
// wrote, lost — so the bump gates it. Being omitempty, an unreviewed epic keeps
// its exact pre-v9 bytes and no board rewrites on upgrade.
// v8 = the per-task `due` stamp: the instant a task is promised for.
// `lint` ERRORS on an overdue task and `brief` leads with the arrived ones, so a
// binary that merely PRESERVED it would report a clean board and orient a whole
// session past a missed date — the bump rule's central case. It is omitempty, so
// a dateless task keeps its exact pre-v8 bytes and no board rewrites on upgrade.
// v7 = epic-to-epic deps: the epic shard (epics/<id>.json) gains the
// required `deps` set — the order epics open in. The edge is informational
// (activate warns, never refuses), but revisit's epic-dep-done and lint's
// epic-dep-* rules read it, so a binary that merely PRESERVED it would report a
// clean board while silently ignoring the ordering it encodes — and, being a
// non-omitempty set, every epic shard rewrites on its next save, which alone is
// the flag-day case. v6 = the epic pivot: `parent` and `type` are REMOVED and the per-task
// `epic` field added, alongside a new shard kind (epics/<id>.json). An epic is now
// an entity, not a task wearing a type. `next` scopes on `epic` and `lint`
// errors on its absence, so a binary that merely PRESERVED the field would hand
// out work from the wrong epic while reporting a clean board — the bump rule's
// central case. v5 = added the per-task `type` field (the work-item type; empty
// == the config default, normally "task"). `next` read it to skip containers
// (epics), so an older binary that merely PRESERVED it would still hand you an
// epic as work. v4 = adds the per-task `reviewed` timestamp
// AND the per-repo review shards (.furrow/repos/<owner>__<repo>.json); a v3-only
// binary must refuse it, or its lenient unmarshal would strip `reviewed` and
// write the loss back. v3 = shards whose tasks carry the required first-class
// repos set (the repos pivot). v2 = per-task shards (tasks/<id>.json) +
// meta.json (v1 was the monolithic index.json).
const SchemaVersion = 14

// UpgradeFloor is the oldest layout `furrow upgrade` raises a board FROM, and
// UpgradeFloorRelease the furrow major whose every release writes it. A hop's
// conversion is code this binary carries only while a board can still be on
// the far side of it: the v5 -> v6 one had no version condition, so it ran on
// every later hop for six layouts, looking for `type` and `parent` keys. So the
// major that bumps the layout also raises the floor to the layout the previous
// major wrote, and drops every conversion below it. A board under the floor is
// not lost: that previous major takes it to the floor, and this binary takes
// it from there (CheckUpgradable).
const (
	UpgradeFloor        = 13
	UpgradeFloorRelease = "v11"
)

// Index is the in-memory aggregate of every task: the store folds the per-task
// shards (tasks/<id>.json) into one of these on Load, and splits it back into
// shards on Save. It is NOT an on-disk file — .furrow/index.json is abolished,
// and no marshaller serializes an Index at all (t-eb6a removed the one that
// did), so this struct's field order binds nothing: the persisted key order is
// each shard's own.
//
// It carries no version of its own: the board's number lives in meta.json
// and is an input to every write (Store.BoardVersion); an in-memory copy that
// defaulted to the binary's version at Canonicalize time is exactly how a
// routine write once migrated a shared board behind its owner's back, and no
// reader ever consulted it — so the field is gone (t-2xqp).
//
// seen is the index's memory of the store: shard stem -> the bytes the two last
// agreed on (Load read them, Save wrote them). It is what lets Save touch ONLY
// what this index changed — rewrite a shard only when the task moved from those
// bytes, delete a shard only when this index met it and no longer holds it — so
// a shard another process wrote between our Load and our Save is neither
// overwritten nor swept. Unexported on purpose: no marshaller can see it and no
// caller outside the stores has business with it (MarkSeen/Seen/Forget/
// SeenStems). A literal Index has met nothing, so saving one writes its tasks
// and deletes nothing.
type Index struct {
	Tasks []Task

	seen map[string][]byte
}

// Meta is .furrow/meta.json: the one board-wide schema version, deliberately
// held in its own file so a version bump touches a single file and no task shard
// ever carries a schema_version field that separate operators would rewrite at
// once (turning it into a git-conflict point). It lives at meta.json.
type Meta struct {
	SchemaVersion int `json:"schema_version"`

	// extras: the unknown-key passthrough's carrier — see passthrough.go for
	// the contract (what is parked, why it is unexported, why no carrier may
	// grow a MarshalJSON).
	extras extras
}

// CheckSchemaVersion is the NEWER-board half of the version gate: it rejects a
// board whose meta.json declares a layout this binary does not know. It guards
// against MISREADING such a board — a v9-only binary would happily load a v10
// shard and then act as if `repeat` did not exist. (It no longer guards against
// DESTROYING the fields it doesn't know: passthrough.go now preserves those. But
// preserving is not understanding, which is exactly why this gate stays.) The
// CLI surfaces it as exit 3 (internal — the fix is updating the binary, not
// the input). An OLDER board is CheckReadable's and CheckWritable's question.
func CheckSchemaVersion(v int) error {
	if v > SchemaVersion {
		return &Error{
			Code: CodeInternal,
			Kind: KindSchemaTooNew,
			// Message is deliberately CI-agnostic: core is pure and must not name a
			// specific CI workflow. The presentation layer (which can read config)
			// adds any shared-board / pinned-CI guidance.
			Msg: fmt.Sprintf("board is schema v%d; this furrow knows only v%d — update furrow",
				v, SchemaVersion),
			Details: map[string]any{"board_schema": v, "binary_schema": SchemaVersion},
		}
	}
	return nil
}

// CheckReadable is the READ gate, and both stores call it on Load: a binary
// reads ONLY a board that declares exactly its own layout. A newer board is
// CheckSchemaVersion's refusal. An older one is refused too, since v13: this
// binary carries no code that reads a layout it does not write (a v12 task
// says `status`, and read here it would have no lane at all), so the answer
// to an older board is the command that converts it, not a second reader of
// its spelling. The refusal names that command — schema-upgrade-required for a
// board `furrow upgrade` starts from, CheckUpgradable's schema-too-old for one
// below the floor, and undeclaredLayout for shards beside no version (a store
// with no shards is fresh, and the store never asks here about it). `furrow upgrade`
// itself reads through the store's ForUpgrade view, and `furrow board` and
// `furrow doctor` report the state without loading.
func CheckReadable(v int) error {
	if err := CheckSchemaVersion(v); err != nil {
		return err
	}
	if v >= SchemaVersion {
		return nil
	}
	if err := CheckUpgradable(v); err != nil {
		return err
	}
	return &Error{
		Code: CodeValidation,
		Kind: KindSchemaUpgradeRequired,
		Msg: fmt.Sprintf("board is schema v%d but this furrow reads and writes only v%d — run `furrow upgrade`",
			v, SchemaVersion),
		Details: map[string]any{"board_schema": v, "binary_schema": SchemaVersion},
	}
}

// Readable is CheckReadable for the layout THIS meta.json declares — for the
// one caller holding a meta.json that is not the open store's: sync, which
// reads the upstream's copy before it compares shards across the push.
func (m *Meta) Readable() error { return CheckReadable(m.SchemaVersion) }

// TooNew is CheckSchemaVersion for that meta.json, asked by the same caller: an
// upstream on an older layout than this binary's is no reason to stop a pull.
func (m *Meta) TooNew() error { return CheckSchemaVersion(m.SchemaVersion) }

// CheckWritable is the WRITE half of the gate, and the fix for the 2026-07-13
// outage: a binary may write ONLY a board that already declares exactly its own
// layout. Silently REWRITING an older board is how one routine `furrow sync`
// from a source build migrated the shared tracker 3->4 and locked out every
// release the fleet's CI pinned: the shards then carried fields the board never
// promised. A write loads first, so CheckReadable usually answers before this
// does; this is the store's own answer for a write that does not (Save, a
// record write, a move between the hot store and archive/).
//
// So: newer board -> schema-too-new (exit 3, "I am stale"); older board ->
// schema-upgrade-required (exit 2, "the BOARD is stale — an explicit command
// fixes it"); shards beside no version -> undeclaredLayout. The first two are
// told apart by exit code alone, and both carry {board_schema, binary_schema}
// for a machine.
// Raising a board's version is never a side effect: `furrow upgrade` is the only
// caller that may do it, and it is a deliberate flag day.
func CheckWritable(v int) error {
	if err := CheckSchemaVersion(v); err != nil {
		return err
	}
	if v < 1 {
		return undeclaredLayout()
	}
	if v < SchemaVersion {
		return &Error{
			Code: CodeValidation,
			Kind: KindSchemaUpgradeRequired,
			// Message is deliberately CI-agnostic: core is pure and must not name a
			// specific CI workflow. It just points at `furrow upgrade`, which is
			// where the standalone-vs-shared guidance (flag-day checklist vs a plain
			// apply) actually differs — the presentation layer reads config there.
			Msg: fmt.Sprintf("board is schema v%d but this furrow writes v%d; an ordinary write never raises a board's schema — run `furrow upgrade`",
				v, SchemaVersion),
			Details: map[string]any{"board_schema": v, "binary_schema": SchemaVersion},
		}
	}
	return nil
}

// CheckUpgradable is `furrow upgrade`'s own gate, the third answer a board's
// version can get: it is behind this binary AND below UpgradeFloor, so this
// binary has no conversion for it. A kind of its own on purpose —
// schema-upgrade-required's remedy is "run `furrow upgrade`", the very command
// refusing here; this one's is an OLDER furrow, run first.
func CheckUpgradable(v int) error {
	if v >= UpgradeFloor {
		return nil
	}
	if v < 1 {
		return undeclaredLayout()
	}
	return &Error{
		Code: CodeValidation,
		Kind: KindSchemaTooOld,
		Msg: fmt.Sprintf("board is schema v%d; this furrow upgrades a board only from v%d — run `furrow upgrade --yes` with a furrow %s release first, then with this one",
			v, UpgradeFloor, UpgradeFloorRelease),
		Details: map[string]any{"board_schema": v, "binary_schema": SchemaVersion, "upgrade_floor": UpgradeFloor},
	}
}

// undeclaredLayout is every gate's answer to a store that has shards and
// declares no version: meta.json is gone, or carries none. It is the answer to
// a meta.json that does not parse (the store's LoadMeta), and not
// CheckUpgradable's: every release has written the file since the first shard,
// so its absence says that the file was lost and nothing about the layout. Read
// as "older than the floor", it sent the operator down through one old release
// after another, each of which refused the board the same way (t-mh2d).
//
// It is meta-missing, exit 2: the board is not broken in a way a re-run or a
// report fixes, and the way out is the operator's — the file is in git. It was
// internal, exit 3, the class of an unexplained failure.
func undeclaredLayout() *Error {
	return &Error{Code: CodeValidation, Kind: KindMetaMissing, Subject: "meta",
		Msg: "meta.json is missing or declares no schema version, so the schema of this board's shards is unknown — restore it from git"}
}

// Task is one tracked item. Metadata only: the long-form prose lives in
// .furrow/bodies/<id>.md — a path the id alone decides (BodyPath), so the
// shard stores none. This split is the whole point of the hybrid store.
//
// Field order == JSON key order (see Index). `closed` is a pointer so it
// serializes to null while a task is open.
// `epic` is omitempty so an unfiled task's shard carries no empty-string key;
// both states (absent / present) are deterministic.
type Task struct {
	ID       string `json:"id"`       // frozen, == bodies/<id>.md stem; never reused or renumbered
	Title    string `json:"title"`    // one-line summary
	Lane     string `json:"lane"`     // a lane value from config.toml [lanes].order
	Priority int    `json:"priority"` // sparse integer (10-step); reorder = edit this one field
	// Value and Effort are an optional, coarse 1..5 estimate (importance and
	// cost) an agent or human records at triage. Both are pointers so "unset"
	// (nil -> key absent) is distinct from any score, keeping intake friction
	// zero. A write refuses a score outside 1..5, and Canonicalize clamps one a
	// shard already holds (lint warns); ROI = Value/Effort is derived, never
	// stored.
	Value  *int     `json:"value,omitempty"`
	Effort *int     `json:"effort,omitempty"`
	Labels []string `json:"labels"`
	// Repos is the set of repositories (owner/repo form) this task relates to —
	// a first-class concept, not a label convention. 0..N entries; an empty set
	// means the task is a draft (attached to no repo yet), the issue-draft
	// analogue. Same set semantics as Labels: sorted+deduped, [] never null.
	Repos     []string        `json:"repos"`
	Deps      []string        `json:"deps"` // ids this task waits on; `next` treats a task ready when all are done
	Refs      []string        `json:"refs"` // file:line or URL pointers
	Checklist []ChecklistItem `json:"checklist"`
	Created   time.Time       `json:"created"`
	Updated   time.Time       `json:"updated"`
	Closed    *time.Time      `json:"closed"` // nil (-> null) while open; stamped by the DONE lane alone (parked lanes are terminal and leave it nil)

	// Epic is the epic this task belongs to (an Epic id, e.g. "e-k3m9"), 0..1.
	// Membership, not a relationship: a task is worked as part of ONE epic, which
	// is why this is a single id and not a set like Repos — with several, "close
	// this epic" stops having an answer, and `next`'s scoping loses its meaning.
	//
	// It is REQUIRED for an open task, but enforced by `furrow lint` rather than
	// by `add`: the write path must stay frictionless enough that a thought can be
	// captured before it is filed, and hiding an unfiled task from `next` would
	// only make it invisible instead of fixed. Terminal-lane tasks are exempt (a
	// finished task predating the epic it would have belonged to is not a defect).
	//
	// `next` scopes on it, so by the bump rule this is a schema field, not a
	// label: a binary that merely PRESERVED it would keep handing out work from
	// the wrong epic. It lives at the END of the struct per the shard-shape rule —
	// a mid-struct field churns key order against an old binary's extras re-emit
	// (see the extras note below).
	Epic string `json:"epic,omitempty"`

	// Due is this task's DEADLINE: the instant it is to be finished by. "Do not
	// begin before that day" is Start's, below; until v14 the one stamp said
	// both, and a task whose real deadline was two weeks later carried the day to
	// begin as its due and the deadline in its title. An INSTANT, not a day: a
	// deadline may have an hour, and reusing the created/updated/closed
	// representation keeps one date vocabulary.
	// A date-only input is bound to the END of that day by the write path, so the
	// day itself never starts out overdue.
	//
	// A pointer, and omitempty rather than the explicit null Closed writes:
	// a due date is the rare exception, so a dateless task's shard keeps its exact
	// pre-v8 bytes and no board rewrites on upgrade. lint reads it board-wide
	// (due-overdue) and brief leads with it, which is why v8 is a bump
	// and not a preserved-but-ignored field. It lives at the END of the struct per
	// the shard-shape rule.
	Due *time.Time `json:"due,omitempty"`

	// Repeat is the recurrence RULE this task runs on: one RFC 5545 RRULE line
	// (no DTSTART line — RepeatAnchor is what the series counts from), stored
	// exactly as the CLI compiled the operator's spelling, so the shard never
	// disagrees with what was typed.
	//
	// The rule lives on exactly ONE task at a time: closing a repeating task moves
	// it, with RepeatAnchor, to the occurrence the close generates. That invariant
	// is what makes re-closing idempotent — a shard-byte comparison cannot see a
	// side effect in another file, so a predecessor that kept its rule would mint
	// a second occurrence on every reopen-then-close.
	//
	// Empty = not repeating, which is every task on every board that never asks
	// for one. It lives at the END of the struct per the shard-shape rule.
	Repeat string `json:"repeat,omitempty"`

	// RepeatAnchor is the date the series counts from, as the FIRST occurrence
	// carried it — its due, or its start when the series runs on start dates
	// alone — and the DTSTART the rule is expanded from. Immutable for the life
	// of the series: the occurrence inherits it unchanged. Which of the two dates
	// it was is not stored. It is the due while the task carries one, and a
	// write that changes that has to bind the rule again.
	//
	// It is a separate field rather than a reuse of Due because the two answer
	// different questions, and conflating them breaks both: COUNT would restart
	// every cycle (so `for 12 times` could never terminate, and the zero-time stop
	// signal would never fire), and `set --due +1d` — the snooze furrow's own
	// overdue remedy hands the operator — would silently re-lattice every later
	// occurrence. With the anchor held apart, a snooze moves this occurrence only.
	RepeatAnchor *time.Time `json:"repeat_anchor,omitempty"`

	// Follows is the epic whose anchor day this task's dates FOLLOW (schema v11;
	// the due alone until v14): an epic id, or "" for dates that follow nothing —
	// the default, and what every dated task on every board was before v11. It is
	// the reschedule's one bit: when the epic's day moves (`epic set --anchor`),
	// every follower's start and due move by the same calendar-day delta and
	// every other date stays where the other side, or the calendar, put it. The
	// derivation itself (D-14) is NOT stored — Start and Due stay the absolute
	// instants every reader already understands, and the offset is due − anchor
	// whenever a renderer wants it — so a follower reads, sorts and lints exactly
	// as a dated one does.
	//
	// The marker sits on the MOVING side on purpose: a follower forgotten is a
	// stale date that `due-overdue` names, where a "fixed" marker forgotten
	// would be a deadline the other side never set, moved silently. Pointing at
	// an epic rather than being a bool is what lets one day serve several epics
	// (a venue epic's event date, followed by the menu and prep epics' tasks).
	//
	// Write-path invariants (lint's anchor-* rules backstop a hand-edit): a
	// follower carries a start or a due (nothing else can move) and never a
	// repeat rule (a series follows its own repeat_anchor), and the epic it names has an anchor
	// at the time the task is marked. It lives at the END of the struct per the
	// shard-shape rule.
	Follows string `json:"follows,omitempty"`

	// AssigneeRepo is the repo that WORKS the task (schema v13): one owner/repo,
	// or "" when none is named — the default. Repos says where the change
	// lands; this says which checkout carries it out, and the two differ when
	// one repo's session fixes something that belongs to another (the task is
	// then DELEGATED, see Delegated). 0..1 on purpose: it names THE worker, and
	// a set of them would hand one task to several checkouts at once. Naming
	// one of Repos is legal — it narrows a task that belongs to several repos
	// to the one that works it — and is not a delegation. What reads it: the
	// query (`assignee-repo:`, `has:assignee-repo`, `is:delegated`), and the
	// repo scope of `next` and of brief's next-shaped bands, which asks who
	// works a task — one with an assignee repo is handed out in that repo's
	// scope alone. Every other read's repo scope keeps asking Repos.
	AssigneeRepo string `json:"assignee_repo,omitempty"`

	// Start is the instant before which this task is NOT to be started (schema
	// v14), or nil when any time will do — the default. It is a date somebody
	// set, never a record of when the work began. While it is ahead, `next`
	// leaves the task out and `is:actionable` and ★ are false, except in the
	// lanes [start].ignore_lanes names; nothing stops a task being started by
	// hand before it. A date-only input is bound to the FIRST instant of that
	// day, the mirror of Due's last one.
	//
	// The write path refuses a Start after Due, in a write that touches either
	// one. A merge can still leave the two inverted (sync merges key by key), so
	// no reader may assume the order. It lives at the END of the struct per the
	// shard-shape rule.
	Start *time.Time `json:"start,omitempty"`

	// Meta is the board's own items on this task (schema v14): key -> a JSON
	// value of the type the board's [meta.<key>] defines (MetaValues). The
	// write path refuses a key the board does not define and a value of
	// another type; furrow reads nothing else into it. Always present, {} when
	// there is none, as on an epic. It lives at the END of the struct per the
	// shard-shape rule.
	Meta MetaValues `json:"meta"`

	// extras: the unknown-key passthrough's carrier (passthrough.go states the
	// contract once). *** Task must NEVER grow a MarshalJSON method *** — the
	// cli's --json views embed Task, and a promoted MarshalJSON would drop
	// every sibling field with no compile error. Read it back with ExtraKeys().
	extras extras
	// asRead is what the shard this task was read from held that its
	// canonical form does not show (noteTaskShard). Not on disk.
	asRead taskAsRead
	// misfiled is the shard this task was read from (<Dir>/<name>.json),
	// where that is named for another id; "" otherwise (Shards.NoteFile). Not
	// on disk.
	misfiled string
}

// taskAsRead is a task's shard as read, where it differs from the task's
// canonical form in a way a reader must still see. The zero value is a
// shard in canonical form, and a task no shard was read for.
type taskAsRead struct {
	value, effort *int // an estimate outside the scale, as the shard held it
	noMeta        bool // the shard has no `meta`, or a null one
}

// ShardLacksMeta reports that the shard this task was read from has no
// `meta`, the key v14 gives every task shard ({} for a task with none). The
// task reads with an empty Meta all the same.
func (t *Task) ShardLacksMeta() bool { return t.asRead.noMeta }

// ChecklistItem mirrors a GitHub "Sub-issues progress" line: a piece of work
// inside a task that is checkable without spawning a whole task.
type ChecklistItem struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// BodyPath returns the relative body path for an id — the one place the path
// is spelled. No shard stores it: the id decides it.
func BodyPath(id string) string { return "bodies/" + id + ".md" }

// TaskPath returns the canonical relative metadata-shard path for an id — the
// per-task twin of BodyPath. Under the sharded store, one <id>.json under tasks/
// holds a task's metadata, 1:1 with bodies/<id>.md, so the whole record for an
// id is exactly {tasks/<id>.json, bodies/<id>.md} and never a slice of a shared
// file. Callers must not hand-assemble this path.
func TaskPath(id string) string { return TaskShards.Path(id) }

// EstimateMin and EstimateMax bound the coarse value/effort scale. A write
// refuses an estimate outside it; one a shard already holds is clamped by the
// next write (see Canonicalize).
const (
	EstimateMin = 1
	EstimateMax = 5
)

// PriorityMin and PriorityMax bound the priorities a write takes or computes.
// They sit so far inside an int, a 32-bit one included, that the sum of a
// priority and a step cannot wrap: an unbounded one did, and sorted the task
// meant for a lane's tail to its head. A shard may hold a number outside them
// (a hand edit, a git merge); it loads and sorts as written, and a placement
// that would have to count from it respaces the lane instead.
const (
	PriorityMin = -1_000_000_000
	PriorityMax = 1_000_000_000
)

// Delegated reports whether the task is worked by a repo it does not belong
// to: AssigneeRepo is set and names none of Repos. It is `-q is:delegated`'s
// test, and repo names compare as they do everywhere else (case-folded).
func (t *Task) Delegated() bool {
	if t.AssigneeRepo == "" {
		return false
	}
	for _, r := range t.Repos {
		if strings.EqualFold(r, t.AssigneeRepo) {
			return false
		}
	}
	return true
}

// StartAhead reports whether the task's start date is still to come at now. The
// instant itself has arrived: a task that starts at 09:00 is not ahead at 09:00.
// Which lanes the date counts in is the board's to say (app.heldByStart).
func (t *Task) StartAhead(now time.Time) bool { return t.Start != nil && t.Start.After(now) }

// Undated reports whether the task carries neither date: nothing a follower
// could move with its epic's day.
func (t *Task) Undated() bool { return t.Start == nil && t.Due == nil }

// StartAfterDue reports whether the task may only begin once its deadline has
// passed, the pair of dates no write may leave behind. The same instant for
// both is legal, and instants are compared to the second, as a shard holds
// them: a typed `…:00.5Z` lands on disk as `…:00Z`.
func (t *Task) StartAfterDue() bool {
	return t.Start != nil && t.Due != nil && t.Start.Unix() > t.Due.Unix()
}

// ROI is the derived return-on-investment, Value/Effort — the signal an agent
// uses to pick the next task. It is computed, never stored, so editing value or
// effort always yields a current ROI with no stale number to reconcile. ROI is
// undefined (0) when either estimate is unset or Effort is non-positive.
func (t *Task) ROI() float64 {
	if t.Value == nil || t.Effort == nil || *t.Effort <= 0 {
		return 0
	}
	return float64(*t.Value) / float64(*t.Effort)
}

// CloneTask is a deep copy of t: every slice and pointer field is fresh, so a
// caller may edit the copy without the original — or a store's own entry —
// moving under it. The unknown-key carrier is copied too.
func CloneTask(t Task) Task {
	t.Labels = cloneStrings(t.Labels)
	t.Repos = cloneStrings(t.Repos)
	t.Deps = cloneStrings(t.Deps)
	t.Refs = cloneStrings(t.Refs)
	if t.Checklist != nil {
		t.Checklist = append(make([]ChecklistItem, 0, len(t.Checklist)), t.Checklist...)
	}
	t.Value = cloneInt(t.Value)
	t.Effort = cloneInt(t.Effort)
	t.Closed = cloneTime(t.Closed)
	t.Due = cloneTime(t.Due)
	t.Start = cloneTime(t.Start)
	t.RepeatAnchor = cloneTime(t.RepeatAnchor)
	t.Meta = t.Meta.Clone()
	t.extras = cloneExtras(t.extras)
	return t
}

// CloneEpic is CloneTask for an epic.
func CloneEpic(e Epic) Epic {
	e.Labels = cloneStrings(e.Labels)
	e.Deps = cloneStrings(e.Deps)
	e.Meta = e.Meta.Clone()
	e.Closed = cloneTime(e.Closed)
	e.Activated = cloneTime(e.Activated)
	e.extras = cloneExtras(e.extras)
	return e
}

// CloneIndex is CloneTask over a whole index.
func CloneIndex(idx *Index) *Index {
	out := &Index{Tasks: make([]Task, 0, len(idx.Tasks))}
	for i := range idx.Tasks {
		out.Tasks = append(out.Tasks, CloneTask(idx.Tasks[i]))
	}
	return out
}

func cloneStrings(ss []string) []string {
	if ss == nil {
		return nil
	}
	return append(make([]string, 0, len(ss)), ss...)
}

func cloneInt(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTime(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
