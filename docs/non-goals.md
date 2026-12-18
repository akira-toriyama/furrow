# furrow — Non-goals

> What furrow deliberately does **not** do, and why. A non-goal is a choice, not
> an oversight: every line below is something we considered and rejected on
> purpose. Recording them saves the next reader from re-discovering a road we
> chose not to take.
>
> See also [`architecture.md`](architecture.md) and [`glossary.md`](glossary.md).

---

## Integration

### No MCP server
furrow ships no Model Context Protocol server. — *The plain CLI is already the
agent interface: `--json`/`--ndjson` on every read and write,
machine-actionable error envelopes, and a plain-text store the agent can read — and, for
bodies, write — directly. That holds for a shared central board backing many
repos too: the board is a git repo, so "remote access" is `git clone`, not a
protocol. An MCP server would add a daemon to run and a second interface to
keep in lockstep with the CLI, for zero new capability.*

### No Claude Code plugin
furrow is not packaged as a Claude Code plugin. — *The integration contract is
a short `CLAUDE.md` block that lives in the tracked repo itself — versioned,
cloned, and reviewed with everything else, on every machine and for every
operator at once. A plugin would move that contract into a per-machine install
that can go stale against the board it drives, and (as with MCP) it would add
no capability the CLI does not already expose.*

The actual integration layer is deliberate and CLI-shaped: a `CLAUDE.md`
contract plus the `--json` flag. Its rules (shards are furrow's to
write, bodies are yours) are README's
[Claude Code / agent integration](../README.md#claude-code--agent-integration).

### No session guard
furrow does not look at other sessions on the machine before a write (it did
until v11, under Claude Code). — *Two writers undoing each other is what
[the board lock](architecture.md#the-board-lock) prevents, for every writer.*

### No review record
furrow's shards keep no record that someone looked at a task, an epic or a repo
(`furrow review` did until v11). — *Its stamps all dated from its first month
and only a filter read them; what went quiet is **stale**, read from
`updated`.*

### No GitHub Issue sync
furrow does not sync to, mirror, or import from GitHub Issues. furrow is an
**alternative** to Issues, not a mirror of them. — *Issues are **public**, mix
with other people's issues, and lag behind the local plain text; a clonable
plain-text store is the whole point.* GitHub-friendly here means "non-binary,
commits to the repo and diffs cleanly as plain text" — not "talks to the GitHub
API."

The boundary, stated once: the two GitHub touchpoints that **do** exist are
deliberately not API integrations. `furrow sync` is a **thin git wrapper**
(git is the transport — see *No sync daemon* below), and the task-lane
GitHub Actions workflow is **PR-event → tracker-board reflection**: it runs
`furrow apply` over the PR's own text to update the board *in the tracker repo it checks out*,
calling no Issues/Projects API and mirroring no external state.

---

## What the tracker does not do

### No sync daemon / server
Multi-machine use is `furrow sync` — a **thin git wrapper** (scoped
auto-commit, fetch + rebase, push; steps and failure modes:
`furrow sync --help` and README's
[Multi-machine: `furrow sync`](../README.md#multi-machine-furrow-sync)) that the
user or agent runs explicitly. There is no background process, no file
watcher, no hosted relay, and there will be none: git is already the
synchronization layer, and per-task shards already make concurrent writes
merge cleanly. — *A daemon would add an always-on failure mode to a tool whose
whole premise is "plain files in your repo".* To run furrow **on a schedule**, the
trigger lives outside furrow in your OS scheduler — see [scheduling.md](scheduling.md) for launchd recipes.

### No reminders or alarms
A task can be **promised** for an instant (`due`), but nothing fires at it.
furrow rings no bell and sends no notification: the date is state, surfaced by
the reads you already run — `furrow brief` leads with what has come due, and
`furrow lint` warns `due-overdue` board-wide. — *A notifier needs an
always-on process, which is the daemon non-goal above wearing a different hat.*
Pushing the pull-read to a schedule is the OS's job — see
[scheduling.md](scheduling.md), Recipe 5.

### No recurrence on a CLOCK
A task **can** recur (`--repeat`, layout v10), but only a `furrow done`
ever makes it happen: the close that settles one occurrence writes the next and
hands the rule on with it. Nothing
generates a task while furrow is not running.

That is the whole of the design, and it is what keeps recurrence inside the
non-goals above rather than against them. *A time-driven rule would need
something awake at midnight — the daemon non-goal again — and would have to
decide, alone, whether a month you never closed anything in still owes you a
task. The on-done rule cannot drift: the series only advances when a human or
an agent says this one is finished, and a late close says how many cycles it
skipped rather than quietly minting one task per lapsed month.*

The consequence is deliberate, not a gap: a repeating task you never close
NEVER piles up (there is only ever one open occurrence). The next-due rule is
`furrow done --help` and README's `done` [command note](../README.md#command-notes).

### No stored offset, no cascade
An epic can carry a calendar day (`epic set --anchor`, layout v11) and a task's
due can **follow** it (`set --follows <epic>`); the reschedule is README's `epic`
[command note](../README.md#command-notes). That is the whole of the schedule model. A due stays one absolute instant; no
task stores "D-14" and no read recomputes a date from an offset; nothing
propagates along a dependency edge; an epic's day is never rolled up from its
members' dates.

*The reschedule that asked for this (a one-day event, ~90 tasks, the day
slipping a week) needed exactly one thing the board lacked: a way to say which
dues follow the day and which the other side or the calendar fixed — 76 of 91
dated tasks moved, 15 stayed, and the line between them lived in prose a session
had to grep. A pointer on the moving side answers that. A stored offset would
answer it too, at the cost of making every reader of `due` compute — an old
binary, `lint`, `brief`, a shard read by `jq` would each show a different date
until they all learned the arithmetic — for a derivation `show` can print from
the two stamps it already has. Cascade through deps is the MS Project / Smartsheet
/ Asana "auto-shift" family, and each of the three had a mode to turn it off
when this was written, because a dependency says what waits on what, not that the waiter's date is
derived from the blocker's: on this board the fixed dates sit downstream of the
derived ones as often as upstream, and `due-inversion` is the warn that says a
derived date crossed a fixed one — the state the operator then resolves with the
other side, not one furrow should paper over by moving the fixed date. Roll-up is
Jira Plans' answer and it does not persist there either.*

What would reopen this is a measured case, not a preference: a board whose
followers hang from several days at once (a task at D-14 of one epic and D+3 of
another), or a reschedule where the delta genuinely differs per task. The shape
then is a per-task offset beside the pointer — never a due computed on read.

### No cancelled close
Entering the done lane is the only way a task stops being open, and it stamps the one
`closed` whether the completion condition was met or the premise behind the task
went away. There is no cancelled lane that closes, no resolution or close-reason
field, no second glyph in `ls`, and an epic's `N/M` counts every done member:
why a task closed is prose, written by `done --note "<why>"` in the same
command and found by `search` or `-q`.

*Every close does the same three things — it settles the task for `next` and for
whatever waits on it, ages it into `archive`, and lands in `stats`'s throughput
window — and a cancellation wants all three. The one bit a cancelled close would
add (achieved, or not) has no reader here: furrow keeps no velocity, burn-down
or cycle-time figure for it to feed; `N/M` is how much of an epic is settled
rather than how much was achieved, and the epic's own "all N members done" signal
fires once every member is in the done lane, whatever each close meant; the epic itself is
two-valued, since `epic done` stores no close-reason field either. The bit's one
behavioural question — whether a cancelled dependency releases what waits on it
— is one we found no documented answer to: Jira, Linear, GitHub Issues and
Azure Boards all carry the bit, and none of their docs said what it does to a
blocked dependent when this was written (GitHub's docs were re-read in 2026-12); Asana's task is a single `completed` boolean, as
this one is. Carrying it would cost a shard field, and with it a flag day for
every pinned binary — or a `closed` stamp on a second lane, which an older
binary (its config reader drops the key it does not know) would neither archive
nor clear on the way out, with no lint to say so.*

The other two ways a task leaves the working set stay separate verbs on purpose:
the **icebox** lane parks it (still open, never archived, its dates silent) and
**rm** withdraws a filing that should not have been made. What would reopen this
is a measured case, not a preference: a session acting on a cancelled dependency
as if it had landed. The shape then is GitHub's — a close reason the done task
carries, read by `revisit`'s `dep-done` and by `N/M` — never a lane.

### No free-form meta on a task
An epic takes `--meta key=value` that furrow never interprets; a task does not,
and the asymmetry is deliberate. An epic's meta labels the epic for whoever reads
it: nothing ranks or filters epics by it, and `epic search` reads it only as
text. A task shard is the other kind of record: each field on it
is something `next`, `ls`, a `-q` qualifier or `lint` reads — which is why a new
one is a schema bump — and a key/value bag furrow never reads would be a second
body with a key syntax. The case that asked for one does not need it: two tasks
quoting different budget splits stay exactly as invisible to `lint` as meta
values as they are as prose, because nothing interprets either. An owner, an
amount or a time actual goes in the body. What would reopen this is a reader,
not a writer — a query, sort or lint rule that needs a value no field carries —
and that value then gets a field of its own, with the bump. A per-person
**assignee** is that kind of field; it does not exist today (see *Built and not
built* below).

### No nested epics, no subtasks

Epics do not nest and a task has no child task: the breakdown inside a task is
its checklist, and anything bigger is its own task in the same epic. `-q` has
a ceiling of its own ([README](../README.md#typed-query---q)).

### No semantic search
`search` and `epic search` match the term they are given, as a case-insensitive
substring or an RE2 pattern, and nothing else: no embeddings, no search index,
no synonym dictionary, and no automatic widening of a term. — *A body is edited
by hand without passing through furrow, so stored embeddings or a stored index
would fall out of date. Building embeddings or an index needs a model or a call
to an outside service. Storing either is a binary store, which
[No SQLite](#no-sqlite-or-any-binary-store) rules out. Widening a term is the
caller's job: the caller knows the spellings and synonyms it means and writes
them as one OR, `furrow search --regex '引き継|handover'`. A synonym dictionary
would fall out of date as an index would.*

### No board conventions in lint
`furrow lint` checks furrow's own concepts. One board's rule (a title idiom, a
required section) is never added, even off by default: that board lints it over
`furrow ls --json`. The test: `lintCodes` (`internal/core/lint_filter.go`).


## Storage format

The storage model is a hybrid — machine-written JSON shards for structured
metadata, a hand/agent-editable Markdown body per task for prose — laid out in
README's [The store](../README.md#the-store). `bodies/assets/` (`furrow attach`)
is the explicit binary exception, delegated to git(-lfs); the non-binary,
clean-git-diff arguments below concern the structured store. The rejected
alternatives below are *not* shortcuts we skipped — they are formats we
evaluated and ruled out.

### No single-file `tasks.json`
We do not keep everything in one JSON file. — *Long-form prose collapses into a
single `\n`-escaped string, so any body edit churns the entire file in git
(reproducing the `Task.md` pain in JSON), and an agent editing a 300-line
escaped string tends to break it.*

### No JSONL / single-line-per-task store
One physical line per task is also rejected. — *The prose problem is unchanged:
a body still has to live on one physical line, so the escape/churn issue is
identical to single-file JSON.*

### No YAML config
`.furrow/config.toml` is TOML, not YAML. — *YAML is whitespace-fragile, which
makes it easy for an agent to break on edit; TOML survives mechanical edits.*

### No SQLite (or any binary store)
furrow does not use SQLite or any binary database. — *A binary file is not
git-diffable, which violates the core "non-binary, clean git-diff" requirement*
(Taskwarrior v3's binary SQLite is named as a reason it was passed over).

### Not pure markdown-with-frontmatter
A pure "one markdown file per task with YAML frontmatter" store was also
rejected, because cross-cutting queries ("open tasks by
priority") would require scanning every file and cross-cutting updates would
rewrite many files. The hybrid keeps small structured metadata in per-task
JSON shards (fast `jq`/Go queries, field-level diffs) and prose in per-task
markdown (no escaping, task-level diffs).

### No automatic schema migration
furrow never raises a board's layout version on its own. An ordinary write to a
board older than the binary is **refused** (`schema-upgrade-required`; so is a
read) rather than silently upgraded; only the explicit `furrow upgrade`
moves the number. —
*A board is shared by default: one clone, many machines, and — through each repo's
pinned `sync-task-lane.yml@vX.Y.Z` — many binaries that are deliberately NOT the
newest. Raising the layout is therefore a **flag day** for every one of them, and
a flag day cannot be a side effect. It was one, once: on 2026-07-13 a routine
`furrow sync` from an unreleased source build migrated the shared central board
3 → 4 because `Save` stamped `meta.json` with the binary's version on every
write, and every pinned release in the fleet lost the board within the hour
(v0.6.1, every repo's pinned footer CI, reported "task not found" for
every id; v0.7.0 exited 3).
"Helpfully" auto-migrating is exactly the convenience that broke it.* The
ordering the tool cannot enforce (it cannot see other repos' pins) is stated by
the `upgrade` preview itself: release furrow → bump every caller's pin → then
upgrade.

### No downgrade path
There is no `furrow downgrade`, and `upgrade` refuses a board newer than the
binary (`schema-too-new`, exit 3) rather than rewriting it downwards. — *A
downgrade would have to drop the fields the older layout has no place for —
which is the precise damage the version gate exists to prevent, performed on
purpose. And it is unnecessary: the board is a git repo, so the honest undo of a
flag day is the one git already provides — `git revert` the upgrade commit on the
board repo (every machine then wants the matching older binary again).*

---

## Backend & UI

### No cloud / hosted / web-app backend
furrow has no server, no account, no hosted state. — *The store lives under
`.furrow/` in a git repo the user owns — a code repo, or a tracker repo of its
own (a **central board**); multi-machine and multi-repo use is git (clone +
`furrow sync`), not a service. Cloud-/Issue-/account-backed candidates (Linear,
Notion, GitHub Projects, CCPM, Spec Kit) were explicitly dropped for assuming a
remote backend.*

### Any UI is a separate front-end, not part of this repo
furrow is **CLI-only**. The one presentation layer in-repo is `internal/cli`;
any interactive TUI or GUI lives in its own front-end repo and drives furrow
through the **CLI/JSON contract** (it does not import furrow's Go packages). —
*The front-end: **ridge** (a charm-v2 TUI). A rich hosted
web or React UI remains out of scope.*

If web does happen, the first step is a *read-only* static viewer — Go
`net/http` + `embed.FS` over the `tasks/*.json` shards, single binary, no Node
toolchain; `templ+htmx`, `Wails` and React + Electron are out of scope for it
(React's *component shape* may be borrowed later; the host stays open). That a
viewer only has to read the JSON shards is itself an argument for keeping them
plain JSON.

---

## Built and not built

- **Built and real today** — what the binary says: `furrow --help` and
  README's generated [command reference](../README.md#command-reference).
- **Not built here** — any UI (see *Backend & UI* above).
- **Not there today, and not a non-goal** — a *person*-directed `@mention` (the
  task→task `[[id]]` **link** is a different thing, and ships) and a per-person
  task **assignee**: neither is refused on principle, and both get decided when
  a second writer shows up.

---

When a non-goal changes, update this file and the relevant `docs/` so the scope
stays honest.
