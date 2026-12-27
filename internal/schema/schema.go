// Package schema is the single source of the JSON Schema for furrow's on-disk
// store. `furrow schema [task|meta|epic]` prints TaskV2 / MetaV2 / EpicV2;
// docs/schema/*.json are committed copies of the same bytes, and CI diffs them
// so they can never drift. Of (of.go) derives a schema from a Go type, for what
// the reads print; internal/cli, which has those types, writes the documents.
//
// The store is per-task shards (tasks/<id>.json, described by TaskV2), per-epic
// shards (epics/<id>.json, described by EpicV2), plus one
// board-wide meta.json (described by MetaV2). Versioning: the version here
// numbers each schema document; the board LAYOUT version lives in meta.json's
// schema_version and advances independently — core.SchemaVersion is the number
// this binary writes, and its doc comment is the one statement of the layout
// history (MetaV2's description only points there).
package schema

// TaskV2 is the JSON Schema (draft 2020-12) for one task shard: the object in a
// single .furrow/tasks/<id>.json file. Keep the required list and field set in
// lockstep with internal/core.Task's json tags. A shard carries NO
// schema_version — that lives in meta.json (see MetaV2). v2 adds the required
// "repos" set (repositories as a first-class concept); v1 is retired, not
// dual-supported — the published v1 document is deleted rather than silently
// rewritten.
const TaskV2 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://raw.githubusercontent.com/akira-toriyama/furrow/main/docs/schema/furrow.task.v2.json",
  "title": "furrow task shard v2",
  "description": "Schema for one .furrow/tasks/<id>.json shard (a single task's metadata). The board-wide schema_version lives in .furrow/meta.json, never in a shard. v2 adds the required repos set (owner/repo identifiers; [] = draft, attached to no repo). Board schema v6 removed parent and type and added epic (the epic a task belongs to); v8 added the optional due stamp (the instant a task is promised for); v10 added the optional repeat rule and its series anchor (a task that regenerates itself when closed); v11 added the optional anchor (the epic whose calendar day this task's due follows); v13 renamed it follows and added the optional assignee_repo (the one repo that works the task); v14 added the optional start (the instant before which the task is not to be started; it follows the epic's day as the due does). Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the schema version) and re-emits them on write, so a shard furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (naming the task) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys. NOTE $defs/checklistItem below keeps additionalProperties:false, because passthrough is TOP-LEVEL ONLY — an unknown key inside a checklist item really is still dropped, and this schema must not promise what the marshaller does not do.",
  "required": ["id", "title", "lane", "priority", "labels", "repos", "deps", "refs", "checklist", "created", "updated", "closed", "meta"],
  "properties": {
    "id": { "type": "string", "description": "frozen id; == the shard filename stem and bodies/<id>.md stem" },
    "title": { "type": "string" },
    "lane": { "type": "string", "description": "a lane from config.toml [lanes].order" },
    "priority": { "type": "integer", "description": "sparse 10-step ordering key; furrow writes -1000000000..1000000000, and reads a number outside it that a hand edit or a git merge left" },
    "value": { "type": "integer", "minimum": 1, "maximum": 5, "description": "optional coarse 1..5 value (importance) estimate; absent = unset" },
    "effort": { "type": "integer", "minimum": 1, "maximum": 5, "description": "optional coarse 1..5 effort (cost) estimate; absent = unset" },
    "labels": { "type": "array", "items": { "type": "string" }, "description": "free-form tags (labels are NOT repos; see repos)" },
    "repos": { "type": "array", "items": { "type": "string", "pattern": "^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$" }, "description": "repositories this task relates to, owner/repo form, sorted+deduped; [] = draft (no repo yet)" },
    "deps": { "type": "array", "items": { "type": "string" } },
    "refs": { "type": "array", "items": { "type": "string" } },
    "checklist": { "type": "array", "items": { "$ref": "#/$defs/checklistItem" } },
    "created": { "type": "string", "format": "date-time" },
    "updated": { "type": "string", "format": "date-time" },
    "closed": { "type": ["string", "null"], "format": "date-time" },
    "epic": { "type": "string", "description": "the epic this task belongs to, 0..1 — an epics/<id>.json id. Absent = unfiled, which is legal; a board that sets [lint].epic_required has furrow lint error epic-required on an open unfiled task. furrow next scopes to the ACTIVE epic, which is why this is a schema field and not a label." },
    "repeat": { "type": "string", "description": "the recurrence rule this task runs on: ONE RFC 5545 RRULE line, with no DTSTART line (repeat_anchor is the date it is expanded from); absent = not repeating. A repeating task carries a due, a start, or both, and its series counts from the due, or from the start when it has no due. Closing a repeating task generates its next occurrence and MOVES this field (and repeat_anchor) to it, so the rule is held by exactly one task at a time — re-closing therefore cannot mint a second occurrence." },
    "repeat_anchor": { "type": "string", "format": "date-time", "description": "the date the rule is expanded from: the date the FIRST occurrence's series counted from, which is its due, or its start when it carried no due. Immutable for the life of the series and inherited unchanged by each occurrence, which is what lets COUNT terminate and keeps a snooze (set --due, or set --start on a series of start dates) from re-latticing later occurrences. Present iff repeat is." },
    "due": { "type": "string", "format": "date-time", "description": "the deadline: the instant this task is to be finished by; absent = no date (which is why it is not in required). When it may begin is start. An INSTANT, not a day: a date-only input (--due 2026-08-04) is bound to the END of that day in the board's [due].timezone (undeclared: the zone of the machine that writes it), so the day itself never starts out overdue. furrow lint warns due-overdue and due-today, and furrow brief leads with the arrived ones — board-wide, not scoped to the active epic." },
    "follows": { "type": "string", "description": "the epic whose day (its anchor) this task's dates FOLLOW: an epics/<id>.json id; absent = they follow nothing. When that epic's anchor moves (furrow epic set --anchor), start and due move by the same calendar-day delta (start since board schema v14); the derivation (D-N) is never stored — each stays the absolute instant, and the offset is the date minus the epic's anchor. Invariants the write path enforces and furrow lint backstops (anchor-missing, anchor-unset, anchor-undated, anchor-on-repeat): the epic exists and has an anchor, the task carries a start or a due, and it does not repeat (a series follows its own repeat_anchor). A done task keeps the pointer as history and is never moved." },
    "assignee_repo": { "type": "string", "pattern": "^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$", "description": "the one repository that WORKS this task (board schema v13), owner/repo form; absent = none is named. repos says where the change lands, this says which checkout carries it out. A value that names none of repos makes the task delegated (-q is:delegated); one that names a member of repos narrows a task of several repos to the one that works it. At most one: it names THE worker. furrow next hands the task out in this repository's scope alone, and furrow brief lists there the delegated tasks in an open lane; every other read's repo scope keeps asking repos. furrow set --assignee-repo writes it and --clear-assignee-repo removes it, and furrow add writes it too: --assignee-repo names it, and without that flag a task an explicit -r files outside the scope repo gets the scope repo; -q assignee-repo:<repo> and has:assignee-repo select by it; furrow lint warns repo-shape on a value that is not owner/repo." },
    "start": { "type": "string", "format": "date-time", "description": "the instant before which this task is not to be started (board schema v14); absent = any time. A date somebody set, never a record of when the work began. A date-only input (--start 2026-12-30) is bound to the FIRST instant of that day in the board's [due].timezone, the calendar due is read in. While it is ahead, furrow next leaves the task out and is:actionable is false, except in the done lane and the lanes [start].ignore_lanes names; nothing refuses starting the task by hand. A write that sets or moves start or due is refused when it would leave start after due (the same instant is legal), but a merge can still produce the pair. furrow add --start and furrow set --start write it, --clear-start removes it, and -q start:<date>, has:start and ls --sort start read it." },
    "meta": { "type": "object", "additionalProperties": { "type": ["string", "number", "boolean", "array", "object"] }, "description": "the board's own items on this task (board schema v14): key -> one JSON value, of the type the board's config.toml defines for the key in a [meta.<key>] table (furrow board --json prints them as meta_keys); {} for none. furrow add --meta and furrow set --meta / --rm-meta write it, and a write of a key the board does not define, or of a value of another type, is refused; furrow lint warns unknown-meta-key and meta-type about one already on the board. A number keeps its spelling, and an object its keys in order. furrow reads nothing else into a value — no query word, no sort: read it with jq, .meta.<key>. furrow sync merges it key by key." }
  },
  "$defs": {
    "checklistItem": {
      "type": "object",
      "additionalProperties": false,
      "required": ["text", "done"],
      "properties": {
        "text": { "type": "string" },
        "done": { "type": "boolean" }
      }
    }
  }
}
`

// MetaV2 is the JSON Schema (draft 2020-12) for .furrow/meta.json: the one
// board-wide schema version, kept in its own file so a version bump touches one
// file and no shard becomes a merge point. Keep the const in lockstep with
// internal/core.Meta and core.SchemaVersion. The schema DOCUMENT stays v2 (its
// filename never changes) while the pinned layout version advances — the const
// below is the only statement of which layout is pinned, since a prose copy
// here already drifted a version behind it once. v1 (which pinned layout 2) is
// retired, not dual-supported.
const MetaV2 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://raw.githubusercontent.com/akira-toriyama/furrow/main/docs/schema/furrow.meta.v2.json",
  "title": "furrow meta v2",
  "description": "Schema for .furrow/meta.json — the one board-wide schema version. Its history (what each schema_version introduced) is documented on core.SchemaVersion in internal/core/task.go. Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the schema version) and re-emits them on write, so a meta.json furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (blamed on the id \"meta\", or \"archive\" for archive/meta.json, since meta.json belongs to no task) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys. This document has no nested objects, so the top-level-only limit of the passthrough has nothing to qualify here; the task shard's schema explains it.",
  "required": ["schema_version"],
  "properties": {
    "schema_version": { "const": 14 }
  }
}
`

// EpicV2 is the JSON Schema (draft 2020-12) for one epic shard: the object in a
// single .furrow/epics/<id>.json. Like the other shard kinds it carries no
// schema_version — that lives in meta.json (see MetaV2). v2 began as the
// board-layout v7 shape (the required deps set: the epic ids this epic waits
// on) and has followed every layout since; in v14 the required lane replaced
// the active and standing booleans, and repos went. v1 is retired, not
// dual-supported — the published v1 document is deleted rather than silently
// rewritten.
const EpicV2 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://raw.githubusercontent.com/akira-toriyama/furrow/main/docs/schema/furrow.epic.v2.json",
  "title": "furrow epic shard v2",
  "description": "Schema for one .furrow/epics/<id>.json shard (a single epic: a body of work with member tasks). The board-wide schema_version lives in .furrow/meta.json, never in a shard. The required deps set is the epic ids this epic waits on — information, not enforcement: moving it into the active lane warns about an open dep and proceeds. From board schema v14 an epic's state is its lane, which replaced the active and standing booleans. A shard names no repo: the repos an epic belongs to, and those it takes a slot in, are computed from its tasks on every read (repos and slot_repos in the JSON of furrow epic ls and show). Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the schema version) and re-emits them on write, so a shard furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (naming the epic) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys.",
  "required": ["id", "title", "goal", "labels", "meta", "created", "updated", "closed", "deps", "lane"],
  "properties": {
    "id": { "type": "string", "description": "frozen id, e- prefixed; == the shard filename stem and bodies/<id>.md stem" },
    "title": { "type": "string" },
    "goal": { "type": "string", "description": "the closing condition in one line. OPTIONAL in practice (\"\" is valid and never linted): an epic whose title already says it gains nothing from restating it. Its value is that epic ls can show it." },
    "labels": { "type": "array", "items": { "type": "string" }, "description": "free-form tags, same semantics as a task's" },
    "meta": { "type": "object", "additionalProperties": { "type": ["string", "number", "boolean", "array", "object"] }, "description": "the board's own items on this epic, exactly as on a task (board schema v14; before it, any key and a string value): key -> one JSON value, of the type the board's config.toml defines for the key in a [meta.<key>] table. furrow epic add --meta and furrow epic set --meta / --rm-meta write it, and a key the board does not define, or a value of another type, is refused. furrow reads nothing else into a value — no query word, no sort: read it with jq; epic search reads each entry as its key=value line. furrow sync merges it key by key." },
    "created": { "type": "string", "format": "date-time" },
    "updated": { "type": "string", "format": "date-time" },
    "closed": { "type": ["string", "null"], "format": "date-time", "description": "WHEN the epic entered a closed lane; null while it is in an open one. A record only: whether an epic is closed is read from its lane. Stamped on the way into a closed lane, kept across a move between two closed lanes, cleared on the way into an open one." },
    "deps": { "type": "array", "items": { "type": "string" }, "description": "epic ids this epic waits on (open after those close), sorted+deduped, acyclic. Information, not enforcement: moving the epic into the active lane warns about a still-open dep and proceeds, a dep on an epic in any closed lane is satisfied, and revisit raises epic-dep-done when every dep is closed. furrow lint backstops the graph (epic-dep-cycle, epic-dep-missing, epic-dep-open)." },
    "anchor": { "type": "string", "format": "date", "description": "the epic's own calendar day (board schema v11) as YYYY-MM-DD — the event, release or deadline its followers' dates are derived from; absent = none (which is why it is not in required). A DAY, not an instant: the dates are the instants, and a follower's D-N is a count of days. furrow epic set --anchor <new day> moves every task whose follows names this epic by the day delta (previewed until --yes); show renders a follower's due, or the start of one with no due, as D-N against it; epic ls and brief print it on the epic's row. At most one per epic — a project with several dates is several epics. furrow lint errors anchor-invalid on a value that is not a day." },
    "successor": { "type": "string", "description": "the epic declared to open after this one closes (board schema v12): an epics/<id>.json id; absent = no plan (which is why it is not in required). The human's SCHEDULE where deps are the WAIT: a dep sits on the epic that waits, a successor on the epic that closes, at most one per epic, and a chain is a queue. Never acts: furrow epic done PROPOSES the declared epic (walking past a closed one along its own chain; an active, all-done or slot-held one is reported with a reason) and names the computed previous only for a freed slot no declaration covers. The write path refuses it on an epic in the standing lane (one never closes), on a closed target, on a cycle, and against a dep in the other direction; furrow lint errors epic-successor-missing and epic-successor-dep and warns epic-successor-closed and epic-successor-standing on an OPEN declarer, while a closed declarer keeps it as history." },
    "activated": { "type": "string", "format": "date-time", "description": "when this epic last entered the active lane (board schema v13): the instant furrow epic move, or an --activate, last moved it there; absent = never (which is why it is not in required). It stays through every later move: it says when the epic was last opened for work, and lane says whether it is being worked now. Read by furrow epic done and furrow epic move, which name as previous the open epic with the newest one when an epic leaves the active lane, and by furrow sync, which reports as a switch each epic whose activated the commits it publishes moved. Before v13 the record was a line in the epic's body: furrow v11's upgrade carried the newest one into this field, and this furrow reads no body for it." },
    "lane": { "type": "string", "description": "the epic's state (board schema v14): one of the board's [epic.lanes].order. furrow reads a lane by its ROLE, never its name — the board's config.toml says which lane new epics enter (default), which is being worked (active: furrow next scopes to it, and [epic].max_active_per_repo limits how many of its epics may use one repo, counted by the repos of each epic's unfinished tasks, an epic using several repos holding a slot in each), which holds the permanent epics (standing, a role a board may leave out: exempt from the revisit nags epic-all-done, epic-dep-done and epic-stuck), which a finished epic enters (done) and which are closed. A lane the config does not name, the empty string included, reads as open with no role. furrow upgrade wrote it from the active and standing booleans and the closed stamp, the keys an epic carried up to board schema v13." }
  }
}
`
