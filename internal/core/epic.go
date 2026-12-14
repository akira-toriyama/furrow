package core

import "time"

// Epic is one box of work: the object in a single .furrow/epics/<id>.json shard.
// It is NOT a task and deliberately does not reuse Task — a box is not a work
// item, and the fields a work item needs (lane, priority, value/effort) are
// exactly the ones a box must not have, because furrow would then have to
// answer "what is the ROI of a container?" for every query it owns. Deps is
// the one deliberate exception (v7): an epic-to-epic edge is about the order
// boxes OPEN in, not about a work item's readiness, so it carries none of the
// ROI arithmetic the other task fields would drag in — see the field comment.
//
// Like a task shard it is one entity per file (concurrent edits to different
// epics touch disjoint files), self-describing, and carries NO schema_version —
// that lives in meta.json.
//
// Field order == JSON key order (see Task); new fields go at the END, or a
// binary that parks them as extras would re-emit them there anyway and the two
// writers would churn a one-line move on every alternating save.
//
// The state model is deliberately two-valued: an epic is open (Closed == nil) or
// closed. It does NOT live in a lane. Lanes describe how work is progressing;
// a box's progress is derived from its members, so giving it a lane would create
// a second, hand-maintained copy of a number furrow can always compute.
type Epic struct {
	// ID is frozen and never reused, like a task's. It carries its own prefix
	// ([ids].epic_prefix, default "e-") so task and epic ids stay disjoint, which
	// is what makes the shared bodies/ dir below unambiguous. The prefix is a
	// HINT, never a route: it is configurable and may even EXTEND the task prefix,
	// so the id-keyed commands decide by store membership (see Body) and the shape
	// only picks whose error an unresolvable ref gets.
	ID string `json:"id"`
	// Title is the one-line name of the box.
	Title string `json:"title"`
	// Goal is the closing condition in one line: what has to be true for this box
	// to be done. OPTIONAL — an epic whose title already says it ("make curry")
	// gains nothing from restating it, so furrow neither requires it nor lints its
	// absence. Its value is that `epic ls` can show it, which is what you read when
	// deciding which box to open next.
	Goal string `json:"goal"`
	// Active marks the ONE box currently being worked. `furrow next` scopes to it,
	// which is the whole point of the entity: without it, every session picks the
	// juiciest single task from the whole board and the work scatters. At most one
	// epic may be active PER REPO (an epic naming several repos holds a slot in
	// every one of them); the app enforces that on the write path (EpicActivate)
	// and `furrow lint` reports a violation merged in from another machine.
	//
	// furrow does NOT police WHO flips it — it cannot; a CLI has no caller
	// identity. That rule lives in the operator's own docs, and if it must be
	// enforced, in the agent harness's permission layer.
	Active bool `json:"active"`
	// Labels are pure free-form tags, exactly as on a task.
	Labels []string `json:"labels"`
	// Repos are the owner/repo identifiers this box spans, same shape and
	// semantics as Task.Repos.
	Repos []string `json:"repos"`
	// Meta is the deliberate escape hatch: free-form key/value that furrow stores,
	// round-trips, and NEVER interprets. It is flat (map[string]string) rather than
	// arbitrary nested JSON so the determinism recipe still holds for free —
	// encoding/json sorts map keys, and a string value cannot reintroduce the
	// float-precision churn an `any` would.
	//
	// It has no query grammar, and that is a scoping decision, not an
	// oversight: a board carries a handful of epics, so
	// `furrow epic ls --json | jq` is the access path to a value, and a query
	// grammar for it would be machinery in service of a dozen rows.
	// `epic search` reads each entry only as text, its key=value line.
	// Promoting a meta key to a first-class field later is a schema bump — so
	// anything load-bearing belongs in a real field from the start.
	Meta map[string]string `json:"meta"`

	Created time.Time  `json:"created"`
	Updated time.Time  `json:"updated"`
	Closed  *time.Time `json:"closed"` // nil (-> null) while open

	// Body is the relative path to the long-form prose, e.g. "bodies/e-k3m9.md".
	// It shares the TASK body directory on purpose: ids are prefix-disjoint, so
	// the id-keyed commands (`furrow note`/`edit`/`show`, which route by store
	// MEMBERSHIP — never by the prefix — and address THIS shard), `furrow sync
	// -b <id>`, the bodies/*.md union-merge .gitattributes rule, and the
	// orphan-body lint all work on a box unchanged. A separate epics/bodies/
	// dir would have duplicated every one of them.
	Body string `json:"body"`

	// Deps are the epic ids this box waits on: "open this one after those close"
	// (schema v7). Same set semantics as a task's Deps — sorted+deduped, [] not
	// null, acyclic (enforced on the write path, with lint's epic-dep-cycle as
	// the git-merge backstop).
	//
	// The edge is INFORMATION, not enforcement — deliberately weaker than a task
	// dep, which gates `furrow next`. Nothing here is ever gated: `epic activate`
	// WARNS about a still-open dependency and proceeds (furrow never chooses, and
	// never refuses, which box a human opens), a dep on a CLOSED epic is simply a
	// satisfied one, and revisit's epic-dep-done says "every box this one waited
	// on is closed — its turn" without acting on it. Parallelism needs no
	// feature: two epics with the same dep are two branches of the graph.
	Deps []string `json:"deps"`

	// Standing declares a PERMANENT box (schema v7): one whose goal is to sit
	// there — an inbox-like channel (a mandate box), a parking lot. Its whole
	// effect is to silence the lifecycle nags that assume a box is meant to
	// finish: revisit's epic-all-done (every deposit consumed is this box's
	// HEALTHY state, not "consider closing"), epic-dep-done (an always-on box
	// has no "turn to open"), and epic-stuck (handing out nothing while
	// deposits await triage or sit parked is an inbox's OTHER resting state). The review
	// cadence (epic-review-due) is its replacement signal, and furrow still
	// never auto-closes anything.
	// Which boxes get the flag is an operating convention (the operator's
	// reserved-epics doc), not furrow's: furrow stays name-independent.
	Standing bool `json:"standing"`
	// Pinned makes the box's actionable tasks surface in `next`/`brief`
	// REGARDLESS of the active-epic scope, at the top (schema v7) — the
	// pass-through channel a mandate box needs: its instructions must be seen
	// without stealing `active` from the box being worked. Orthogonal to both
	// Active (a box can be pinned and active) and Standing (mandate = standing +
	// pinned; a parking lot = standing only). Unlike activation it needs no repo
	// slot and no repo at all — the read's own repo filter already scopes the
	// TASKS it surfaces. It shows and never opens: `furrow next` still hands out
	// work, and which box is "the focus" stays the human's declaration.
	Pinned bool `json:"pinned"`

	// Reviewed is when a human last re-assessed this box's CONTENTS (schema v9)
	// — Task.Reviewed's box-level twin, stamped by `furrow review <epic-ref>`
	// and deliberately separate from Updated (a review changes no content, so
	// bumping Updated would wrongly reset staleness). It exists for the STANDING
	// box: exempted from the finish-shaped nags, such a box is where a task's
	// premise quietly rots (a ready task whose tool was removed weeks ago), so
	// revisit's epic-review-due fires when a standing box's last review is older
	// than [review].stale_after_days — the same single clock the per-repo review
	// nudge reads, never a second one. Like that nudge, nil (never reviewed)
	// stays QUIET: the cadence is opted into by the first review. omitempty, so
	// a board that reviews no boxes rewrites no shards.
	Reviewed *time.Time `json:"reviewed,omitempty"`

	// Anchor is the box's own calendar day (schema v11) — the event, the
	// release, the deadline every derived date counts back from — as a bare
	// YYYY-MM-DD, or "" for a box that has none. A DAY, not an instant: the
	// derived dues are the instants, and "D-14" is a count of days. Its readers
	// are `epic set --anchor <new day>`, which moves every task whose Follows
	// names this box by the day delta, `show`, which renders a follower's due as
	// D-N against it, and the epic rows of `epic ls`/`brief`, so a session sees
	// the one date the box hangs from at its first read. A box carries at most
	// one; a project with several dates is several boxes. Meta was where this
	// lived before v11 (`event_date`), and Meta's contract is that furrow never
	// interprets it — which is exactly why the reschedule could not. omitempty,
	// so a board that anchors no box keeps its exact pre-v11 bytes.
	Anchor string `json:"anchor,omitempty"`

	// Successor is the box declared to open after THIS one closes (schema
	// v12): an epics/<id>.json id, or "" for no plan. It is the human's
	// SCHEDULE where Deps are the WAIT: a dep sits on the box that waits ("B
	// opens after A closes" is B's edge, and B may have many), a successor
	// sits on the box that closes ("after A, open B" is A's declaration, and
	// A has at most one) — a chain A→B→C is a queue. Nothing is ever opened by
	// it: `epic done` PROPOSES the declared box, resolved at the close (a
	// closed target is walked past along its own chain; an active, slot-held
	// or repo-less one is reported as such), and falls back to the computed
	// previous only for a freed slot no declaration covers. A standing box
	// never closes, so it carries none (the write path refuses both
	// directions). lint keeps an OPEN declarer honest afterwards
	// (epic-successor-missing / -closed / -dep / -standing); a closed declarer keeps
	// the pointer as history. omitempty, so a board that plans nothing keeps
	// its exact pre-v12 bytes.
	Successor string `json:"successor,omitempty"`

	// Activated is when this box was last activated (schema v13): the instant
	// `epic activate` (or `epic done --activate`) last set Active on it, and
	// nil for a box that never was. It is the activation record furrow READS:
	// `epic done` / `epic deactivate` name as `previous` the open box with the
	// newest one, and `furrow sync` reports as a switch each box whose stamp
	// the commits it publishes moved. It stays through a deactivate, a close
	// and a reopen — it says when the box was last opened for work, not
	// whether it is open now (Active says that). Until v13 the record was a
	// `YYYY-MM-DD HH:MM activated` line in the box's BODY, read back by a
	// regular expression — prose the body's contract ("yours, edit freely")
	// lets anyone rewrite, so replacing a body erased the record and a line
	// typed by hand counted as one. The body still gets that line, for the
	// human reading it; nothing reads it back. omitempty, so a box never
	// activated keeps its exact pre-v13 bytes.
	Activated *time.Time `json:"activated,omitempty"`

	// extras: the unknown-key passthrough's carrier — passthrough.go states
	// the contract once; Task's comment carries the MarshalJSON rule.
	extras extras
}

// EpicPath returns the canonical relative shard path for an epic: epics/<id>.json.
// The store owns this path; callers never assemble it.
func EpicPath(id string) string { return "epics/" + id + ".json" }

// EpicsByID maps each id to its epic, the epic twin of Index.tasksByID: the
// pointers are into epics, and on a duplicate id the later epic wins.
func EpicsByID(epics []Epic) map[string]*Epic {
	byID := make(map[string]*Epic, len(epics))
	for i := range epics {
		byID[epics[i].ID] = &epics[i]
	}
	return byID
}

// IsOpen reports whether the epic has not been closed. The single predicate for
// "open", so no caller re-derives it as `Closed == nil` and drifts if the state
// model ever grows.
func (e *Epic) IsOpen() bool { return e.Closed == nil }
