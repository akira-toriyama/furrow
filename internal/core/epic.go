package core

import (
	"fmt"
	"slices"
	"time"
)

// Epic is one body of work: the object in a single .furrow/epics/<id>.json shard.
// It is NOT a task and deliberately does not reuse Task — an epic is not a work
// item, and the fields a work item needs (priority, value/effort) are
// exactly the ones an epic must not have, because furrow would then have to
// answer "what is the ROI of a container?" for every query it owns. Deps is
// the one deliberate exception (v7): an epic-to-epic edge is about the order
// epics OPEN in, not about a work item's readiness, so it carries none of the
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
// Its state is its Lane, and nothing else: which lanes exist and what each one
// means is the board's ([epic.lanes], EpicLanes), so every question about an
// epic's state takes the board's roles (IsOpen, IsActive, IsStanding). An
// epic's PROGRESS and its REPOS (EpicRepos) are derived from its members and
// never stored.
type Epic struct {
	// ID is frozen and never reused, like a task's. It carries its own prefix
	// ([ids].epic_prefix, default "e-") so task and epic ids stay disjoint, which
	// is what makes the shared bodies/ dir below unambiguous. The prefix is a
	// HINT, never a route: it is configurable and may even EXTEND the task prefix,
	// so the id-keyed commands decide by store membership (see BodyPath) and the shape
	// only picks whose error an unresolvable ref gets.
	ID string `json:"id"`
	// Title is the one-line name of the epic.
	Title string `json:"title"`
	// Goal is the closing condition in one line: what has to be true for this epic
	// to be done. OPTIONAL — an epic whose title already says it ("make curry")
	// gains nothing from restating it, so furrow neither requires it nor lints its
	// absence. Its value is that `epic ls` can show it, which is what you read when
	// deciding which epic to open next.
	Goal string `json:"goal"`
	// Labels are pure free-form tags, exactly as on a task.
	Labels []string `json:"labels"`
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

	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	// Closed is WHEN the epic entered a closed lane, and only that: whether it is
	// closed is its Lane's to say (IsOpen). EnterLane keeps it: stamped on the
	// way into a closed lane, kept across a move between two closed lanes,
	// cleared on the way out. null for an open epic — and for a closed one that
	// nothing stamped (a lane the board's config closed afterwards, a hand
	// edit), so a reader of the instant must take nil.
	Closed *time.Time `json:"closed"`

	// The long-form prose lives at BodyPath(ID), e.g. "bodies/e-k3m9.md" — no
	// field holds the path. It shares the TASK body directory on purpose: ids
	// are prefix-disjoint, so the id-keyed commands (`furrow note`/`edit`/`show`,
	// which route by store MEMBERSHIP — never by the prefix — and address THIS
	// shard), `furrow sync --include-body <id>`, the bodies/*.md union-merge .gitattributes
	// rule, and the orphan-body lint all work on an epic unchanged. A separate
	// epics/bodies/ dir would have duplicated every one of them.

	// Deps are the epic ids this epic waits on: "open this one after those close"
	// (schema v7). Same set semantics as a task's Deps — sorted+deduped, [] not
	// null, acyclic (enforced on the write path, with lint's epic-dep-cycle as
	// the git-merge backstop).
	//
	// The edge is INFORMATION, not enforcement — deliberately weaker than a task
	// dep, which gates `furrow next`. Nothing here is ever gated: a move
	// into the active lane WARNS about a still-open dependency and proceeds
	// (furrow never chooses, and never refuses, which epic a human opens), a dep on an epic in ANY closed
	// lane is simply a satisfied one, and revisit's epic-dep-done says "every
	// epic this one waited on is closed — its turn" without acting on it. Parallelism needs no
	// feature: two epics with the same dep are two branches of the graph.
	Deps []string `json:"deps"`

	// Anchor is the epic's own calendar day (schema v11) — the event, the
	// release, the deadline every derived date counts back from — as a bare
	// YYYY-MM-DD, or "" for an epic that has none. A DAY, not an instant: the
	// derived dates are the instants, and "D-14" is a count of days. Its readers
	// are `epic set --anchor <new day>`, which moves every task whose Follows
	// names this epic by the day delta, `show`, which renders a follower's date as
	// D-N against it, and the epic rows of `epic ls`/`brief`, so a session sees
	// the one date the epic hangs from at its first read. An epic carries at most
	// one; a project with several dates is several epics. Meta was where this
	// lived before v11 (`event_date`), and Meta's contract is that furrow never
	// interprets it — which is exactly why the reschedule could not. omitempty,
	// so a board that anchors no epic keeps its exact pre-v11 bytes.
	Anchor string `json:"anchor,omitempty"`

	// Successor is the epic declared to open after THIS one closes (schema
	// v12): an epics/<id>.json id, or "" for no plan. It is the human's
	// SCHEDULE where Deps are the WAIT: a dep sits on the epic that waits ("B
	// opens after A closes" is B's edge, and B may have many), a successor
	// sits on the epic that closes ("after A, open B" is A's declaration, and
	// A has at most one) — a chain A→B→C is a queue. Nothing is ever opened by
	// it: `epic done` PROPOSES the declared epic, resolved at the close (a
	// closed target is walked past along its own chain; an active, all-done
	// or slot-held one is reported as such), and falls back to the computed
	// previous only for a freed slot no declaration covers. An epic in the
	// standing lane never closes, so it carries none (the write path refuses
	// both directions). lint keeps an OPEN declarer honest afterwards
	// (epic-successor-missing / -closed / -dep / -standing); a closed declarer keeps
	// the pointer as history. omitempty, so a board that plans nothing keeps
	// its exact pre-v12 bytes.
	Successor string `json:"successor,omitempty"`

	// Activated is when this epic was last activated (schema v13): the instant
	// it last entered the active lane (`epic move`, `epic done --activate`),
	// and nil for an epic that never did. It is the activation record furrow
	// READS: a move out of the active lane names as `previous` the open epic
	// with the newest one, and `furrow sync` reports as a switch each epic whose
	// stamp the commits it publishes moved. It stays through every later move —
	// it says when the epic was last opened for work, not whether it is being
	// worked now (Lane says that). Until v13 the record was a
	// `YYYY-MM-DD HH:MM activated` line in the epic's BODY, read back by a
	// regular expression — prose the body's contract ("yours, edit freely")
	// lets anyone rewrite, so replacing a body erased the record and a line
	// typed by hand counted as one. The body still gets that line, for the
	// human reading it; nothing reads it back. omitempty, so an epic never
	// activated keeps its exact pre-v13 bytes.
	Activated *time.Time `json:"activated,omitempty"`

	// Lane is the epic's state (board layout v14): one of the board's
	// [epic.lanes].order. It replaces the `active` and `standing` flags and the
	// open/closed reading of `closed` that every layout before v14 carried —
	// three values that could contradict each other (closed and active at once,
	// from two machines) where one cannot.
	//
	// furrow reads it by ROLE, never by name (EpicLanes): the active lane is the
	// epics being worked, which `furrow next` scopes to. The board limits how
	// many of them may use one repo ([epic].max_active_per_repo), counted by the
	// repos an epic is using (EpicRepos.Slot), an epic using several holding a
	// slot in each. A move INTO the lane is refused for it; a write to a task is
	// not, and lint's epic-multi-active reports what one reaches. The standing
	// lane is the permanent epics (an inbox, a parking lot), exempt from the nags
	// that assume an epic is meant to finish; a closed lane is a finished or
	// dropped epic. A lane with no role is open and nothing more.
	//
	// A lane the board's config does not name — "" included, and every lane of a
	// board whose [epic.lanes] could not be read — is read as open and as no
	// role: the epic stays visible, `next` does not scope to it, and it holds no
	// slot. Nothing is guessed from the name.
	//
	// furrow does NOT police WHO moves an epic — it cannot; a CLI has no caller
	// identity. That rule lives in the operator's own docs, and if it must be
	// enforced, in the agent harness's permission layer.
	Lane string `json:"lane"`

	// extras: the unknown-key passthrough's carrier — passthrough.go states
	// the contract once; Task's comment carries the MarshalJSON rule.
	extras extras
}

// EpicLanes is the board's epic lane vocabulary and the roles furrow reads the
// lanes by. Which lanes exist, how many, their names and their order are the
// board's ([epic.lanes]); furrow owns the roles alone, so code asks which role a
// lane has and never compares it with a literal name. A lane with no role is
// legal: open, and in none of the places a role puts an epic.
//
// internal/config resolves the table and guarantees the shape (config.EpicLanes,
// the same fields): every role names a lane of Order, and Default, Active and
// Standing are three different lanes outside Closed.
type EpicLanes struct {
	Order    []string        // every lane, in the order a listing shows them
	Default  string          // where a new epic goes
	Active   string          // the epics being worked
	Standing string          // the permanent epics; "" = the board has no such lane
	Done     string          // where a finished epic goes
	Closed   map[string]bool // the closed lanes, Done always included
}

// EpicPath returns the canonical relative shard path for an epic: epics/<id>.json.
// The store owns this path; callers never assemble it.
func EpicPath(id string) string { return "epics/" + id + ".json" }

// EpicsByID maps each id to its epic, the epic twin of Index.TasksByID: the
// pointers are into epics, and on a duplicate id the later epic wins.
func EpicsByID(epics []Epic) map[string]*Epic {
	byID := make(map[string]*Epic, len(epics))
	for i := range epics {
		byID[epics[i].ID] = &epics[i]
	}
	return byID
}

// IsClosed reports whether lane is one of the board's closed lanes.
func (l EpicLanes) IsClosed(lane string) bool { return l.Closed[lane] }

// OtherCloses is the printed commands that move epic id to each closed lane but
// Done, for a message about an epic that may not be finished work: which of the
// lanes means "dropped" is the board's to say.
func (l EpicLanes) OtherCloses(id string) []string {
	var out []string
	for _, lane := range l.Order {
		if l.IsClosed(lane) && lane != l.Done {
			out = append(out, fmt.Sprintf("`furrow epic move %s %s`", id, ShellQuote(lane)))
		}
	}
	return out
}

// Rank is lane's place in the board's order, the order every listing of epics
// goes in. A lane the board does not name ranks after all of them, as an
// unknown lane does among tasks.
func (l EpicLanes) Rank(lane string) int {
	if i := slices.Index(l.Order, lane); i >= 0 {
		return i
	}
	return len(l.Order)
}

// IsOpen reports whether the epic sits outside the board's closed lanes. The
// single predicate for "open": a lane the board does not name is open (see
// Epic.Lane), and `closed` is never consulted — it is a record of when.
func (e *Epic) IsOpen(l EpicLanes) bool { return !l.IsClosed(e.Lane) }

// IsActive reports whether the epic is in the board's active lane: one of the
// epics being worked, which `furrow next` scopes to and which holds its repos'
// slots.
func (e *Epic) IsActive(l EpicLanes) bool { return l.Active != "" && e.Lane == l.Active }

// IsStanding reports whether the epic is in the board's standing lane. Always
// false on a board that has none.
func (e *Epic) IsStanding(l EpicLanes) bool { return l.Standing != "" && e.Lane == l.Standing }

// LaneTagged is the epic's id with its lane, as a message names an epic whose
// lane matters: `e-k3m9p [someday]`.
func (e *Epic) LaneTagged() string { return e.ID + " [" + e.Lane + "]" }

// EnterLane moves the epic to lane and keeps the two stamps a move owns in
// step with it — the one definition of a lane change, so no caller sets Lane
// and forgets a stamp:
//
//   - Closed: stamped with at on the way into a closed lane when the epic
//     carries none — so it is left alone between two closed lanes (renaming a
//     closed lane must not rewrite when its epics closed) — and cleared on the
//     way into an open one.
//   - Activated: stamped with at on the way INTO the active lane from any
//     other.
//
// Moving to the lane the epic is already in changes nothing.
func (e *Epic) EnterLane(l EpicLanes, lane string, at time.Time) {
	if e.Lane == lane {
		return
	}
	switch {
	case !l.IsClosed(lane):
		e.Closed = nil
	case e.Closed == nil:
		e.Closed = &at
	}
	if lane == l.Active && l.Active != "" {
		e.Activated = &at
	}
	e.Lane = lane
}
