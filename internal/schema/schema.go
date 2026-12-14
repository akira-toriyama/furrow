// Package schema is the single source of the JSON Schema for furrow's on-disk
// store. `furrow schema [task|meta|repo|epic]` prints TaskV2 / MetaV2 / RepoV1 /
// EpicV2;
// docs/schema/*.json are committed copies of the same bytes, and CI diffs them
// so they can never drift.
//
// The store is per-task shards (tasks/<id>.json, described by TaskV2), per-repo
// review shards (repos/<owner>__<repo>.json, described by RepoV1), per-epic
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
  "description": "Schema for one .furrow/tasks/<id>.json shard (a single task's metadata). The board-wide schema_version lives in .furrow/meta.json, never in a shard. v2 adds the required repos set (owner/repo identifiers; [] = draft, attached to no repo). Board layout v6 removed parent and type and added epic (the box a task belongs to); v8 added the optional due stamp (the instant a task is promised for); v10 added the optional repeat rule and its series anchor (a task that regenerates itself when closed); v11 added the optional anchor (the epic whose calendar day this task's due follows). Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the layout version) and re-emits them on write, so a shard furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (naming the task) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys. NOTE $defs/checklistItem below keeps additionalProperties:false, because passthrough is TOP-LEVEL ONLY — an unknown key inside a checklist item really is still dropped, and this schema must not promise what the marshaller does not do.",
  "required": ["id", "title", "lane", "priority", "labels", "repos", "deps", "refs", "checklist", "created", "updated", "closed", "reviewed", "body"],
  "properties": {
    "id": { "type": "string", "description": "frozen id; == the shard filename stem and bodies/<id>.md stem" },
    "title": { "type": "string" },
    "lane": { "type": "string", "description": "a lane from config.toml [lanes].order" },
    "priority": { "type": "integer", "description": "sparse 10-step ordering key" },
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
    "reviewed": { "type": ["string", "null"], "format": "date-time", "description": "when a human last reviewed this task (furrow review <id>); null = never. Tracked separately from updated." },
    "body": { "type": "string", "description": "relative path, e.g. bodies/t-0042.md" },
    "epic": { "type": "string", "description": "the epic (box) this task belongs to, 0..1 — an epics/<id>.json id. REQUIRED for an open task, enforced by furrow lint (epic-required) rather than at add time, so capture stays frictionless; absent is therefore legal on disk but flagged. furrow next scopes to the ACTIVE epic, which is why this is a schema field and not a label." },
    "repeat": { "type": "string", "description": "the recurrence rule this task runs on: ONE RFC 5545 RRULE line, with no DTSTART line (repeat_anchor carries the series start); absent = not repeating. Closing a repeating task generates its next occurrence and MOVES this field (and repeat_anchor) to it, so the rule is held by exactly one task at a time — re-closing therefore cannot mint a second occurrence." },
    "repeat_anchor": { "type": "string", "format": "date-time", "description": "the series start the rule is expanded from: the FIRST occurrence's due. Immutable for the life of the series and inherited unchanged by each occurrence, which is what lets COUNT terminate and keeps a snooze (set --due) from re-latticing later occurrences. Present iff repeat is." },
    "due": { "type": "string", "format": "date-time", "description": "the instant this task is promised for; absent = no date (which is why it is not in required). An INSTANT, not a day: a date-only input (--due 2026-08-04) is bound to the END of that day in the operator's zone, so the day itself never starts out overdue. furrow lint ERRORS due-overdue and warns due-today, and furrow brief leads with the arrived ones — board-wide, not scoped to the active epic." },
    "follows": { "type": "string", "description": "the epic whose anchor day this task's due FOLLOWS (named anchor before board layout v13): an epics/<id>.json id; absent = the due follows nothing. When that box's anchor moves (furrow epic set --anchor), the due moves by the same calendar-day delta; the derivation (D-N) is never stored — due stays the absolute instant, and the offset is due minus anchor. Invariants the write path enforces and furrow lint backstops (anchor-missing, anchor-unset, anchor-undated, anchor-on-repeat): the box exists and has an anchor, the task carries a due, and it does not repeat (a series follows its own repeat_anchor). A done task keeps the pointer as history and is never moved." }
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
  "description": "Schema for .furrow/meta.json — the one board-wide layout version. Its history (what each schema_version introduced) is documented on core.SchemaVersion in internal/core/task.go. Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the layout version) and re-emits them on write, so a meta.json furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (blamed on the id \"meta\", or \"archive\" for archive/meta.json, since meta.json belongs to no task) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys. This document has no nested objects, so the top-level-only limit of the passthrough has nothing to qualify here; the task shard's schema explains it.",
  "required": ["schema_version"],
  "properties": {
    "schema_version": { "const": 13 }
  }
}
`

// EpicV2 is the JSON Schema (draft 2020-12) for one epic shard: the object in a
// single .furrow/epics/<id>.json. Like the other shard kinds it carries no
// schema_version — that lives in meta.json (see MetaV2). v2 is the board-layout
// v7 shape: the required deps set (the epic ids this box waits on) plus the
// required standing/pinned declarations. v1 is retired,
// not dual-supported — the published v1 document is deleted rather than
// silently rewritten.
const EpicV2 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://raw.githubusercontent.com/akira-toriyama/furrow/main/docs/schema/furrow.epic.v2.json",
  "title": "furrow epic shard v2",
  "description": "Schema for one .furrow/epics/<id>.json shard (a single epic: a box of work with member tasks). The board-wide schema_version lives in .furrow/meta.json, never in a shard. v2 is the board-layout v7 shape: the required deps set (the epic ids this box waits on — information, not enforcement; epic activate warns about an open dep and proceeds) plus the required standing/pinned declarations. Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the layout version) and re-emits them on write, so a shard furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (naming the epic) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys.",
  "required": ["id", "title", "goal", "active", "labels", "repos", "meta", "created", "updated", "closed", "body", "deps", "standing", "pinned"],
  "properties": {
    "id": { "type": "string", "description": "frozen id, e- prefixed; == the shard filename stem and bodies/<id>.md stem" },
    "title": { "type": "string" },
    "goal": { "type": "string", "description": "the closing condition in one line. OPTIONAL in practice (\"\" is valid and never linted): a box whose title already says it gains nothing from restating it. Its value is that epic ls can show it." },
    "active": { "type": "boolean", "description": "this is the box currently being worked. At most one active epic per repo, and an epic naming several repos consumes a slot in each. furrow next scopes to it." },
    "labels": { "type": "array", "items": { "type": "string" }, "description": "free-form tags, same semantics as a task's" },
    "repos": { "type": "array", "items": { "type": "string", "pattern": "^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$" }, "description": "repositories this box spans, owner/repo form, sorted+deduped. A repo-less epic cannot be activated (it would bypass the one-active-per-repo rule)." },
    "meta": { "type": "object", "additionalProperties": { "type": "string" }, "description": "free-form key/value furrow stores, round-trips and NEVER interprets. Flat (string values only) so the deterministic byte recipe holds: encoding/json sorts a map's keys, and a string cannot reintroduce float-precision churn. Not queryable by design — read it with jq." },
    "created": { "type": "string", "format": "date-time" },
    "updated": { "type": "string", "format": "date-time" },
    "closed": { "type": ["string", "null"], "format": "date-time", "description": "null while open; an epic has no lane — open/closed is its whole state model" },
    "body": { "type": "string", "description": "relative path, e.g. bodies/e-k3m9.md — the SAME directory task bodies live in (ids are prefix-disjoint)" },
    "deps": { "type": "array", "items": { "type": "string" }, "description": "epic ids this box waits on (open after those close), sorted+deduped, acyclic. Information, not enforcement: epic activate warns about a still-open dep and proceeds, a dep on a closed epic is satisfied, and revisit raises epic_dep_done when every dep is closed. furrow lint backstops the graph (epic-dep-cycle, epic-dep-missing, epic-dep-open)." },
    "standing": { "type": "boolean", "description": "declares a PERMANENT box (an inbox-like channel, a parking lot): exempt from the lifecycle revisit nags epic_all_done, epic_dep_done, and epic_stuck (its replacement signal is the review cadence, epic_review_due). furrow never interprets which boxes deserve it — that binding is the operator's convention." },
    "pinned": { "type": "boolean", "description": "the box's actionable tasks surface in next/brief REGARDLESS of the active-epic scope, at the top — an always-visible channel. Orthogonal to active and standing (a mandate box is standing+pinned; a parking lot standing only); needs no repo slot, the read's own repo filter scopes the tasks." },
    "reviewed": { "type": "string", "format": "date-time", "description": "when a human last re-assessed this box's contents (furrow review <epic-ref>, board layout v9); absent = never (which is why it is not in required). Tracked separately from updated (a review changes no content). Read by revisit's epic_review_due: a STANDING box whose last review is past [review].stale_after_days — the same clock as the per-repo review nudge — is due; a never-reviewed box stays quiet (the first review opts it in)." },
    "anchor": { "type": "string", "format": "date", "description": "the box's own calendar day (board layout v11) as YYYY-MM-DD — the event, release or deadline its followers' dues are derived from; absent = none (which is why it is not in required). A DAY, not an instant: the dues are the instants, and a follower's D-N is a count of days. furrow epic set --anchor <new day> moves every task whose follows names this box by the day delta (previewed until --yes); show renders a follower's due as D-N against it; epic ls and brief print it on the box's row. At most one per box — a project with several dates is several boxes. furrow lint errors anchor-invalid on a value that is not a day." },
    "successor": { "type": "string", "description": "the box declared to open after this one closes (board layout v12): an epics/<id>.json id; absent = no plan (which is why it is not in required). The human's SCHEDULE where deps are the WAIT: a dep sits on the box that waits, a successor on the box that closes, at most one per box, and a chain is a queue. Never acts: furrow epic done PROPOSES the declared box (walking past a closed one along its own chain; an active, slot-held or repo-less one is reported with a reason) and names the computed previous only for a freed slot no declaration covers. The write path refuses it on a standing box (one never closes), on a closed target, on a cycle, and against a dep in the other direction; furrow lint errors epic-successor-missing and warns epic-successor-closed on an OPEN declarer, while a closed declarer keeps it as history." },
    "activated": { "type": "string", "format": "date-time", "description": "when this box was last activated (board layout v13): the instant furrow epic activate, or furrow epic done --activate, last set active on it; absent = never (which is why it is not in required). It stays through a deactivate, a close and a reopen: it says when the box was last opened for work, and active says whether it is open now. Read by furrow epic done and furrow epic deactivate, which name as previous the open box with the newest one, and by furrow sync, which reports as a switch each box whose activated the commits it publishes moved. Until v13 the record was a line in the box's body; furrow upgrade carries the newest such line into this field, and no body is read after it." }
  }
}
`

// RepoV1 is the JSON Schema (draft 2020-12) for one per-repo review shard: the
// object in a single .furrow/repos/<owner>__<repo>.json file. Like a task shard
// it is one entity per file and carries NO schema_version (meta.json owns the
// board-wide version). Keep it in lockstep with internal/core.RepoRecord's json
// tags. Both timestamps are nullable (null = never reviewed by that actor);
// last_reviewed is the human review clock the staleness nudge reads,
// last_agent_reviewed logs an agent sweep without advancing it.
const RepoV1 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://raw.githubusercontent.com/akira-toriyama/furrow/main/docs/schema/furrow.repo.v1.json",
  "title": "furrow repo review shard v1",
  "description": "Schema for one .furrow/repos/<owner>__<repo>.json shard (a single repo's review record). The board-wide schema_version lives in .furrow/meta.json, never in a shard. Pin to a tagged URL or vendor this file.",
  "type": "object",
  "additionalProperties": true,
  "$comment": "true, deliberately: furrow PRESERVES top-level keys it does not know (a field written by a newer furrow that did not bump the layout version) and re-emits them on write, so a shard furrow itself produces may legitimately carry extras. Declaring them invalid here would make this artifact call furrow's own output non-conforming. Typo detection therefore lives in furrow lint, which warns unknown-shard-key (naming the owner/repo) — nothing else can, since no write drops an extra implicitly: it stays until the operator prunes it with furrow tidy --unknown-keys. This document has no nested objects, so the top-level-only limit of the passthrough has nothing to qualify here; the task shard's schema explains it.",
  "required": ["repo", "last_reviewed", "last_agent_reviewed"],
  "properties": {
    "repo": { "type": "string", "pattern": "^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$", "description": "the owner/repo this record reviews" },
    "last_reviewed": { "type": ["string", "null"], "format": "date-time", "description": "when a human last reviewed this repo's backlog (the staleness-nudge clock); null = never" },
    "last_agent_reviewed": { "type": ["string", "null"], "format": "date-time", "description": "when an agent last swept this repo; recorded but does not advance the human nudge clock; null = never" }
  }
}
`
