# furrow

> An alternative to GitHub Projects / Issues — a clonable, git-native, plain-text task tracker you and your coding agent can both edit cleanly.

**furrow** keeps your tasks as plain text *in a git repo*: structured metadata in one deterministic JSON shard per task, long-form prose in per-task Markdown files. The case against Issues is simple. An issue can't be cloned — plain text can, so the tracker works offline and greps with your code. An agent can *read and write* it with ordinary file and CLI operations, no API client. And because the tracker lives in git next to the work, a task's lane never drifts from reality — the same push that changes the code can change the task. Writes are byte-stable, so `git diff` only ever shows what actually changed.

**When to reach for which.** GitHub Issues are the right tool for *intake from anyone* — a public inbox where a stranger can file a bug without write access to your repo. furrow is the opposite tool for the opposite job: *private, in-group* tasks for you and your agent. Its "you must be able to push to create a task" is **access control, not a defect** — the same permission boundary that guards your code guards your backlog.

**Local and instant, not a round-trip.** Much of this GitHub *can* do — but through the API: online-only, rate-limited, a network round-trip per call. furrow does it against plain files on disk: milliseconds, offline, no quota. Backlinks are the concrete example — `show --backlinks` answers "which tasks mention this one?" (the `[[id]]` links in their bodies) by scanning local files, where the GitHub equivalent is an online "mentioned in" panel behind an API call.

**Multi-person, honestly.** furrow is single-operator-first today, and that is the polished path. Several people *can* work one board — it is a git repo, so they clone, push, and `furrow sync` (per-task shards make concurrent edits a clean union). A person-directed `@mention` and a per-person task **assignee** do not exist today; they get decided when a second writer shows up ([built and not built](docs/non-goals.md#built-and-not-built)).

Written in Go (module `github.com/akira-toriyama/furrow/v11`, Go 1.26+). No database, no daemon, no cloud.

> **Status:** **CLI-only** and shipping; the front-end ridge (a TUI) is a
> separate repo — see [Status](#status), and the
> [Releases page](https://github.com/akira-toriyama/furrow/releases) for downloads.

---

## How furrow is used

### How it is meant to be used

One CLI serves a person and a coding agent: the same commands, the same output, no entry only one of them has. A session on a board goes:

```sh
furrow sync && furrow brief     # pull, then read what has come due and what is next
furrow show <id>                # one task, with its body
FURROW_AS=<name> furrow claim <id>   # only when several sessions write one board
furrow move <id> in-progress
# ... the work; `furrow note <id> -` appends a result to the body from stdin
furrow done <id>                # or the PR's `SetLane-task:` footer closes it on merge
furrow sync                     # push what was written
```

- **Lanes.** A new task lands in `inbox`. `backlog` is for later, `ready` can start, `in-progress` is being worked, `waiting` is parked on something outside the work, `done` is finished, `icebox` may come back. `next` hands out the `ready` and `in-progress` tasks whose deps are all done; a `ready` task with an open dep is the lint error `ready-blocked`.
- **Branch on the envelope.** A failure is one JSON object on stderr. Read its `kind` and `retryable`, never the message or the exit code: `retryable` true (`board-busy`, a rejected push) means the same command again can succeed.
- **`--json` puts data on stdout and nothing else.** Notes go to stderr.
- **Bodies are yours, every other file is furrow's.** `bodies/<id>.md` is free to edit by hand; `note` and `edit --body` write it too and advance the task's `updated`, which a hand edit does not.
- **Zero rows does not mean none.** Reads narrow to the board's repo scope and `ls` to the open tasks; `ls` counts on stderr what it left out, and `--all-repos` and `--all` lift the two.
- **In doubt, `furrow --help`.** It is the contract; `furrow <command> --help` is each command's.

### What it supports

The [Command reference](#command-reference): a table generated from the binary, and the notes under it.

### What it does not do

[docs/non-goals.md](docs/non-goals.md), each entry with its reason.

---

## Install

> Releases are cut with GoReleaser and distributed via the Homebrew tap and the nix flake ([Releases page](https://github.com/akira-toriyama/furrow/releases)). Each release artifact carries a GitHub build-provenance attestation — verify a download with `gh attestation verify <file> --repo akira-toriyama/furrow` — and each archive an SPDX 2.3 SBOM (`<archive>.spdx.sbom.json`) with its own attestation, verified by adding `--predicate-type https://spdx.dev/Document/v2.3`.

```sh
# Homebrew (tap)
brew install akira-toriyama/tap/furrow

# Go toolchain (from source)
go install github.com/akira-toriyama/furrow/v11/cmd/furrow@latest

# Nix
nix run github:akira-toriyama/furrow
```

A `go install` build reports its version as `dev`; `furrow version --json` adds the commit and date when the build carries a Go VCS stamp.

---

## Two questions, four shapes

Setting furrow up is two *independent* choices; ask them in this order and the
four shapes name themselves.

- **Mode — what does the board's config declare?** A **shared board** is the
  default, declared by omission: a board with a git remote and more than one
  writer (your other checkouts, a co-located session, every repo's pinned CI
  caller), kept converged by [`furrow sync`](#multi-machine-furrow-sync). A
  **standalone** board says `mode = "standalone"`: one machine, no remote, no
  sync, no CI. furrow does not look for a remote — a board without one still
  reads `mode: shared` until its config says otherwise — see
  [Standalone](#standalone-a-local-board-with-no-remote).
- **Layout — where does the store sit?** A **central board** lives *outside*
  the repos it backs and is reached by configuration, so one tracker repo backs
  them all: each task carries its repos (the `repos` field) and each checkout is
  auto-scoped to its own — see [Central board](#central-board). A
  **repo-local board** sits *inside* the repo it serves (`furrow init`, name its repo, and go,
  as in the Quickstart below); only the board scoping differs.

The shapes stack mode first — *shared central* (one tracker for a fleet),
*shared repo-local*, *standalone central* (the work-machine recipe below),
*standalone repo-local* — with the same schema and on-disk bytes in all four.

---

## Quickstart

```sh
# create a .furrow store in the current repo, and name the repo its tasks belong to
# (without it every `add` files a draft: a task with no repo)
furrow init
furrow config set default_repo me/app

# add a task; its id is random (like t-k3m9p), so capture it
id=$(furrow add "Wire up the config loader" --label core --label config --json | jq -r .id)

# list tasks in canonical lane -> priority -> id order
furrow ls

# move it out of intake (add defaults to inbox)
furrow move "$id" ready

# show what's actionable now
furrow next

# open the task's Markdown body in $EDITOR
furrow edit "$id"

# inspect a single task with its body
furrow show "$id"

# mark it done
furrow done "$id"
```

On a board whose scope has exactly **one active epic**, a bare `add` files the task under it and says so on stderr (`--unfiled` creates it in none). `furrow add --help` lists every field `add` can set up front; [Command notes](#command-notes) carry the rest.

### Typed query — `-q`

Every filtering read — `ls`, `next`, `revisit`, `stats`, `search` — takes `-q "<query>"`, a GitHub-Projects-style query folded into one string (a repeated `-q` ANDs its queries; `-r` and `-e` take one value each, an OR over several being `-q 'repo:a,b'` / `-q 'epic:a,b'`) and compiled by ONE shared evaluator, so it means the same thing everywhere (`brief` is deliberately excluded — a fixed session-orient read). It is a **flat AND-list**: whitespace between terms is AND, a comma inside one value is OR, a leading `-` is NOT, and it ANDs with the other filters (`--lane`, `-l`, `-r`, `--sort`, …) so a query never widens a scoped board. No cross-field OR, no grouping, no in-query sort — GitHub's own ceiling; `--json | jq` owns the long tail.

The same query drives the WRITE side: `set`, `done` and `move` take `-q` as a
**selector** instead of an id list — one all-or-nothing write that **previews
until `--yes`**, under the board scope exactly as in `ls` (`--all-repos` lifts
it), so `furrow ls --all -q '<query>'` lists precisely what `furrow done -q
'<query>'` matches (a selection has no open-only default). `-q` is the one flag
that selects there: `-l` and `-r` are read filters, written `-q 'label:…'` and
`--all-repos -q 'repo:…'` on a write. The
preview's shape, its refusals and an empty match: `furrow done --help` and `furrow set --help`.

```sh
furrow ls -q 'is:actionable label:cli,dx -lane:icebox'   # workable now, (cli OR dx), not iced
furrow next -q 'value:>=4 -label:chore'                     # ready AND worth it
furrow ls -q 'is:open updated:<-30d'                        # open but untouched for a month
furrow ls -q 'closed:2026-07-01..2026-07-15'                # closed inside a window
furrow ls -q 'depends-on:t-k3m9p is:blocked'                # what waits on t-k3m9p, still stuck
furrow stats -q is:stale                                    # the stale board's shape
furrow ls -q 'roi:>2 "typed query"'                         # ROI>2 with a text phrase
```

- **qualifiers** (`field:value`, comma = OR, repeat = AND): `lane`, `epic` and `follows` (an epic ref, resolved as `-e` does), `label` (a `*` is a wildcard — `label:area/*`), `repo` and `assignee-repo` (resolved as `-r` does), `claim` (the name holding the task now, compared as written), `id` (prefix), `title`, `body`, and the graph fields `depends-on`/`blocks`/`descendant-of`/`ancestor-of` (task ids the read can place — see **graph**). A bad query is **exit 2**, never a silent empty result: an unknown qualifier or `is:` flag is kind `query-unknown-field`/`query-unknown-flag` with `candidates`, an operator on a non-ordered field is `query-type` with `allowed_operators`, a ref that resolves to nothing is the sibling flag's own fault (`epic-not-found`/`epic-ambiguous` with `candidates`, `repo-unknown`/`repo-ambiguous`, a task-id miss `validation` with the misses in `details.missing`), and every fault carries the offending `term` and its byte `offset` in `details`.
- **ordinal** (`value`, `effort`, `priority`, `roi`): comparison `>`, `>=`, `<`, `<=` and range `2..4` / `*..3` / `3..*`. An unset estimate (and an undefined `roi`) never satisfies a comparison.
- **dates** (`created`, `updated`, `closed`, `due`): absolute `YYYY-MM-DD` or RFC3339, plus signed **relative offsets** from now (`updated:>=-2w`; units `m/h/d/w`, `m` = minutes; an offset needs a comparison or range). Ranges are inclusive with `*` open ends; a `null` stamp satisfies no comparison (existence is `has:`/`no:`'s job). A bare day on the machine stamps is a **UTC** day, on **`due`** the **board's calendar day** (`[due].timezone`) — the one date a human types, so `-q due:2026-08-04` finds what `--due 2026-08-04` wrote.
- **graph** (refs, never silent): `epic:X` selects an epic's members, X resolving exactly as `-e` does — an exact id, else a unique id prefix, else a unique case-folded title substring — so a miss or an ambiguity is exit 2 with `candidates` rather than 0 rows, and a quoted value (`epic:'会場'`) is exact only — the id, else a pointer, else the whole title, and a pointer that is also a whole title is the same ambiguity — as `title:'…'` is; `follows:X` selects the tasks whose due FOLLOWS epic X's day, X resolved the same way. `depends-on:X` and `blocks:X` are the two directions of the dep edge (the tasks waiting on X, and the tasks X waits on); `descendant-of:X` and `ancestor-of:X` are their **transitive** twins over the deps DAG (start ids excluded from their own closure, cycles terminate). A task ref is an exact id the snapshot being read holds as a task or carries as a dep; anything else is exit 2 with the misses in `details.missing`. Epics do not nest — epic membership is `epic:`. The archive boundary is `furrow ls --help`'s, under `--archived`.
- **presence**: `has:FIELD` / `no:FIELD` over `label`, `repo` (`no:repo` = a draft), `assignee-repo` (a named worker), `claim` (`has:claim` = someone holds it now), `epic` (`no:epic` = unfiled), `value`, `effort`, `deps`, `refs`, `checklist`, `closed`, `due`, `repeat` (`has:repeat` = the live occurrence of a series — the rule sits on exactly one task at a time), `follows` (`has:follows` = a due that follows an epic's day; `has:due no:follows` = the dates the other side or the calendar fixed), `body` (non-whitespace content — note `add` seeds every body with a heading).
- **computed flags** (furrow's own, no GitHub equivalent): `is:actionable`, `is:blocked`, `is:stale`, `is:unfiled` (no epic), `is:unlaned`, `is:overdue`, `is:delegated` and `is:open`/`is:closed`/`is:draft`. `is:actionable` is a next lane with every dep done — across the board a SUPERSET of what `furrow next` hands you, since next also scopes to the active epic and to the repo that works a task. `is:stale` is no update within `[revisit].stale_days` — revisit's own threshold, a pure age test that implies neither open nor revisit's `stale` signal. `is:unlaned` is a lane outside `[lanes].order`, left by a dropped or renamed lane — `lint`'s `unknown-lane` as a filter, through the same test; `lane:` refuses such a lane, so this is how to name them. `is:overdue` is a promised instant that has passed — `lint`'s `due-overdue` as a filter, minus every lane exemption, the done lane included: `-q` returns what you asked for, and which lanes stay QUIET is a lint/brief policy, not a fact about the date. `is:delegated` is an assignee repo outside the task's `repos`.
- **free text**: a bare word or `"quoted phrase"` is a case-insensitive substring over the task's text — **title, each checklist item, each ref, body** — `furrow search`'s walk, so `ls -q foo` finds what `search foo` finds (free text never takes a pattern; that is `search --regex`). On `title:` a quoted value means whole-field equality; `body:` stays a substring match.
- **quoting**: wrap a value in `'…'` or `"…"` to keep spaces, commas, colons and `..` inside it (`title:'a, b: c'`); the other quote char may sit inside (`title:"it's"`), and a space outside quotes always starts the next term. There is no escape — a value holding BOTH quote chars cannot be written, and a lone quote is exit 2 (`query-parse`, never a silent empty result). Spelled out so a front-end composes `-q` from a stated rule rather than a measured one.

---

## The store

furrow uses a **hybrid** layout: one machine-written JSON shard per task for structured metadata, and one hand-editable Markdown file per task for prose, so both halves stay diffable and two operators adding or editing tasks on separate worktrees touch distinct files — a git merge is a conflict-free union. The formats this rules out, and why, are [docs/non-goals.md](docs/non-goals.md#storage-format)'s.

```text
.furrow/
├── .gitattributes       # bodies/*.md merge=union
├── config.toml          # human config (furrow only READS this, except `furrow config set`'s surgical edit)
├── meta.json            # board-wide layout version {"schema_version": 13} — written ONLY by furrow, raised ONLY by `furrow upgrade`
├── tasks/
│   ├── t-k3m9p.json     # one metadata shard per task — written ONLY by furrow's one deterministic marshaller
│   └── t-p4q2r.json
├── epics/               # one shard per epic — goal/active/meta + deps (the epics it waits on)
│   └── e-k3m9p.json
├── bodies/
│   ├── t-k3m9p.md       # long-form prose for t-k3m9p (hand/agent editable)
│   ├── t-p4q2r.md
│   ├── e-k3m9p.md
│   └── assets/          # `furrow attach`'s copies
└── archive/             # aged done tasks (its own tasks/, meta.json + bodies/)
    ├── meta.json
    ├── tasks/
    └── bodies/
```

A minimal `tasks/t-k3m9p.json` shard:

```json
{
  "id": "t-k3m9p",
  "title": "Wire up the config loader",
  "lane": "in-progress",
  "priority": 100,
  "labels": [
    "config",
    "core"
  ],
  "repos": [
    "akira-toriyama/furrow"
  ],
  "deps": [],
  "refs": [],
  "checklist": [],
  "created": "2026-06-25T00:00:00Z",
  "updated": "2026-06-25T00:00:00Z",
  "closed": null,
  "due": "2026-08-04T14:59:59Z"
}
```

The layout version lives only in `meta.json`, never inside a shard, so a bump touches one file and no shard becomes a merge point.

### The layout version gates reads and writes (and only `furrow upgrade` raises it)

That number is the **board's**, not the binary's — an **input** to every read and write, never an output. The gate has two sides, and the kind says which to fix:

- **The board is newer than your furrow** → `schema-too-new`, exit 3. Update the binary (in CI: bump the `sync-task-lane.yml@vX.Y.Z` pin).
- **The board is older than your furrow** → `schema-upgrade-required`, exit 2, on reads and writes alike: a furrow carries no reader for a layout it does not write, so a session learns at `furrow brief`. `furrow sync` still pulls and pushes (another machine's upgrade arrives that way), and `board`, `doctor` and `upgrade` answer.

No ordinary command migrates a board. `furrow upgrade` is the one raiser, and a **flag day**: afterwards no older furrow can use the board — pinned CI included. furrow cannot see those pins, so you keep the order:

```sh
furrow board                # schema:   vN (board) / vM (binary) — OUTDATED: nothing reads or writes it until `furrow upgrade`
# 1. release a furrow that ships the new layout
# 2. bump every caller's sync-task-lane.yml@vX.Y.Z pin to it
furrow upgrade              # 3. preview: which stores change, and how many shards
furrow upgrade --yes && furrow sync
```

`upgrade` starts from layout v12, what every furrow v10 writes: an older board is `schema-too-old`, exit 2, until a v10 release has upgraded it. On a [standalone board](#standalone-a-local-board-with-no-remote) `upgrade` drops the checklist and the `sync` step; the gate is unchanged. `furrow board` reports `writable`/`schema_state` and **never fails on a mismatch**, which makes it the CI pre-flight. The error details and the reasoning are `furrow --help`'s and [docs/architecture.md](docs/architecture.md#the-repos-field-and-the-two-sided-version-gate)'s; the 2026-07-13 outage the gate answers is in [docs/non-goals.md](docs/non-goals.md#no-automatic-schema-migration).

### A key furrow doesn't know is preserved, not dropped

A field added *without* a bump fires no gate, so furrow **parks every top-level key it does not know and re-emits it** on the next write: *the gate stops a bumped layout from being misread; the passthrough stops an unbumped one from being destroyed.* Preserved is not honoured (`furrow lint` warns `unknown-shard-key`; `furrow tidy --unknown-keys` prunes), and releases ≤ `v0.9.0` still drop such keys. Mechanism and limits: [docs/architecture.md](docs/architecture.md#unknown-key-passthrough-the-other-half-of-the-version-gate).

### Fields, estimates and revisit

Every term is defined in [docs/glossary.md](docs/glossary.md) and every field typed by the JSON Schemas under [`docs/schema/`](docs/schema/) (`furrow schema [task|meta|epic]`). Two surprises: `repos` is a first-class set (`owner/repo`, empty = a **draft**; a repo is *not* a label), and `due` is an **instant** — `--due 2026-08-04` binds the end of that day in `[due].timezone`, so the 4th is not overdue at 00:01.

`value` and `effort` (1..5, unset by default) let the next task be picked from recorded data. **ROI = value / effort is derived, never stored**, and `next` ignores it — `furrow ls -q 'roi:>=2'` selects on it, and ranking by it is the caller's choice:

```sh
# highest value-per-effort first, among tasks that carry both estimates
furrow ls --json | jq 'map(select(.value and .effort)) | sort_by(-(.value / .effort))'
```

`furrow revisit` is the **read-only** companion: the tasks whose metadata may be out of date, each row naming the signal to fix with the existing setters — see its [command note](#command-notes) and `furrow revisit --help`.

### Attaching files

A task body is plain Markdown, so a screenshot, a diagram or a received document is attached by committing the file beside the bodies and linking it by **relative path** — `furrow attach <id> <file>` does both, for any kind of file (`furrow attach --help`):

```markdown
![repro](assets/t-k3m9p-bug.png)
[quote](assets/t-k3m9p-quote.pdf)
```

It renders wherever Markdown does, not in the terminal. Keep screenshots small and scrub secrets (git history is permanent); track large files with **Git LFS** before the first commit; `furrow lint` warns on a missing, orphan or ≥5 MiB asset.

---

## Command reference

furrow is CLI-only; the front-end (ridge, a TUI) is a separate repo that drives it through the CLI/JSON contract (see [Status](#status)).

The table is **generated from the binary**: the cobra tree's `Use`/`Short`/aliases/flags are the single source of truth — `scripts/gen-command-table.sh` splices it in, and check.sh/CI fail when the block and the binary disagree — so no command or flag ships without appearing here, bar cobra's own `help`, `completion` and `-v/--version`. `furrow <cmd> --help` says the same one-liners; the [command notes](#command-notes) below carry the behavior contracts a one-liner can't.

<!-- commands:begin — generated by scripts/gen-command-table.sh from internal/cli (Use/Short/flags). Edit those, rerun the script, commit both. Hand edits inside this block are overwritten. -->
| Command | What it does | Flags |
|---|---|---|
| `init [dir]` | Create a .furrow store (at FURROW_DIR/FURROW_BOARD if set, else in dir or the current directory) | — |
| `add <title>...` | Add a task (or many with --stdin / --batch) | `--assignee-repo`, `--batch`, `--body`, `--body-file`, `--check`, `--dep`, `--draft`, `--due`, `--effort`, `-e/--epic`, `--follows`, `-l/--label`, `--lane`, `-p/--priority`, `--ref`, `--repeat`, `-r/--repo`, `--stdin`, `--unfiled`, `--value` |
| `ls` | List tasks (open only by default; canonical lane->priority->id order), or group them by epic with --tree | `--all`, `--all-repos`, `--archived`, `-e/--epic`, `-l/--label`, `--lane`, `-n/--limit`, `-q/--query`, `-r/--repo`, `--reverse`, `--sort`, `--tree` |
| `show <id>` | Show one task or epic with metadata and markdown body | `--archived`, `--backlinks`, `--no-body` |
| `next` | Show actionable tasks (in the next-lanes, all deps done, in the active epic) | `--all-epics`, `--all-repos`, `-e/--epic`, `-l/--label`, `--lanes`, `-n/--limit`, `-q/--query`, `-r/--repo` |
| `brief` | One-shot session-orient read: due band, active/pinned epics, next picks (bodies with --json), blocked, revisit, drafts | `--all-repos`, `-l/--label`, `-n/--limit`, `-r/--repo`, `--stale-days` |
| `revisit` | List tasks (or, with --epics, epics) due a second look, each with the signal that says why | `--all-repos`, `-e/--epic`, `--epics`, `-l/--label`, `-n/--limit`, `-q/--query`, `-r/--repo`, `--stale-days` |
| `search <term>` | Full-text search over every task's title, checklist, refs and body | `--all-matches`, `--all-repos`, `--archived`, `-e/--epic`, `-l/--label`, `--lane`, `-n/--limit`, `-q/--query`, `--regex`, `-r/--repo` |
| `stats` | Summarize the board: counts by lane, repo, and label | `--all-repos`, `-e/--epic`, `-l/--label`, `--lane`, `-q/--query`, `-r/--repo`, `--since`, `--until` |
| `board` | Print the active board: store path, mode/layout, scope, lane vocabulary, and schema state | — |
| `boards` | List the configured boards (user-level config), independent of cwd | — |
| `doctor [dir...]` | Diagnose this machine's board setup: config, boards, scopes, git freshness | — |
| `claim <id>` | Say you are working a task: hold it under your name for 24 hours | — |
| `release <id>` | End the claim on a task, whoever holds it | — |
| `edit <id>` | Edit a task's or epic's markdown body in $EDITOR, or replace it with --body | `--body`, `--body-file`, `--expect-updated` |
| `note <id> [<text>]` | Append (or --prepend) a paragraph to a task's or epic's body and advance its updated time | `--file`, `--prepend` |
| `reconcile <id>...` | Record that a task was re-read after a dep closed and is unchanged | — |
| `attach <id> <file>` | Attach a file of any kind to a task (copies into bodies/assets/, links it from the body) | — |
| `done [<id>...]` | Move tasks into the done lane (stamps closed) | `--all-repos`, `--note`, `-q/--query`, `--yes` |
| `move [<id>...] <lane>` | Move tasks to a lane | `--all-repos`, `--note`, `-q/--query`, `--yes` |
| `set [<id>...]` | Edit a task's fields, several in one write (title, lane, priority, value, effort, labels, repos, refs, deps, assignee repo, epic, due, repeat, follows) | `--add-dep`, `--add-label`, `--add-ref`, `--add-repo`, `--after`, `--all-repos`, `--assignee-repo`, `--before`, `--clear-assignee-repo`, `--clear-due`, `--clear-effort`, `--clear-epic`, `--clear-follows`, `--clear-repeat`, `--clear-value`, `--due`, `--due-shift`, `--effort`, `-e/--epic`, `--follows`, `--lane`, `--note`, `-p/--priority`, `-q/--query`, `--repeat`, `--rm-dep`, `--rm-label`, `--rm-ref`, `--rm-repo`, `--title`, `--value`, `--yes` |
| `check <id> [item-index]` | Check, uncheck, add, remove, or reword a checklist item | `--add`, `--off`, `--reword`, `--rm` |
| `epic add <title>` | Create an epic (never active — open it with `epic activate`) | `--anchor`, `--body`, `--body-file`, `--goal`, `-l/--label`, `--meta`, `-r/--repo` |
| `epic ls` | List epics (open only by default), active first | `--all`, `--all-repos`, `-l/--label`, `-n/--limit`, `-r/--repo` |
| `epic show <epic>` | Show one epic: goal, meta, progress, member tasks by dep stage, and its body | `--no-body` |
| `epic search <term>` | Full-text search over every epic's title, goal, meta and body | `--all-matches`, `--all-repos`, `-e/--epic`, `-l/--label`, `-n/--limit`, `--regex`, `-r/--repo` |
| `epic set <epic>` | Edit an epic's title, goal, meta, labels, repos, deps, anchor day, successor, or its standing/pinned declarations | `--add-dep`, `--add-label`, `--add-repo`, `--anchor`, `--clear-anchor`, `--clear-goal`, `--clear-successor`, `--goal`, `--meta`, `--pinned`, `--rm-dep`, `--rm-label`, `--rm-meta`, `--rm-repo`, `--splice`, `--standing`, `--successor`, `--title`, `--yes` |
| `epic activate <epic>` | Make this the active epic for its repos (at most one each) | `--note` |
| `epic deactivate <epic>` | Clear the active flag without closing the epic (suggests where to return) | `--note` |
| `epic done <epic>` | Close an epic (clears active; proposes the declared successor, else the previous active; --activate opens the epic you name) | `--activate`, `--note` |
| `epic reopen <epic>` | Reopen a closed epic (clears closed; never re-activates) | — |
| `epic rm <epic>` | Delete an epic outright — withdraw an epic, never close one (preview unless --yes) | `--force`, `--yes` |
| `apply --on <open\|merge> [--source <src>] [--text-file <path>] [--dry-run]` | Apply SetLane-task directives parsed from PR/commit text | `--dry-run`, `--on`, `--open-lane`, `--source`, `--text-file` |
| `sync` | Commit the board, pull --rebase, push (thin git wrapper) | `--all-bodies`, `--include-body`, `-m/--message`, `--pull-only` |
| `archive [<id>...]` | Retire done tasks to .furrow/archive/ — by id, or the aged sweep (preview unless --yes) | `--all-repos`, `--older-than`, `-r/--repo`, `--yes` |
| `unarchive <id>...` | Restore archived tasks to the hot board (archive's inverse) | — |
| `rm <id>...` | Delete tasks outright — withdraw a filing, never retire done work (preview unless --yes) | `--force`, `--yes` |
| `tidy` | Prune dead bookkeeping: satisfied done-lane dep edges, parked unknown shard keys (preview unless --yes) | `--done-deps`, `--unknown-keys`, `--yes` |
| `upgrade` | Raise the board's on-disk layout to this furrow's schema (flag day; preview unless --yes) | `--yes` |
| `lint` | Check index<->body consistency, lanes, deps, links, assets, and config | `--code`, `--exclude-code`, `--severity` |
| `config init` | Write the user-level furrow config (central-board template) | `--path`, `--scope` |
| `config path` | Print the resolved path to the user-level furrow config | — |
| `config set <key> <value>` | Set one config key — the board's config.toml, or --user for the user-level file | `--board`, `--user` |
| `schema [task\|meta\|epic]` | Print the JSON Schema for a task shard, meta.json, or an epic shard | — |
| `version` | Print the furrow version (with build commit/date when stamped) | — |
| `vocab [name]` | Print a closed vocabulary (error kinds, lint codes, …), one member per line | — |
<!-- commands:end -->

On the read commands, `-r/--repo` is the scope control: a full `owner/repo` or a short name resolving to exactly one (ambiguity is exit 2 with `candidates`); an explicit `-r` overrides the board scope, `--all-repos` shows the whole board (an empty `-r` is exit 2). `-l/--label` is a pure tag filter that ANDs with the scope. Within `--lane` or `-l` a comma is OR and repeats union; the flags AND across fields. An unknown `--lane` value **exits 2 with the configured lanes in `candidates`** (a closed vocabulary), an unknown `-l` tag matches nothing — unless it uniquely names a repo and no `-r` was typed, which is exit 2 pointing at `-r` (the did-you-mean guard, on every filtering read). **A read never narrows or truncates silently**: a scope that hides drafts, epics or (on `ls`, `search` and `epic search`) the rows of other repos prints one stderr note that counts them, `ls` and `epic ls` count the closed rows their open-only default hid, `search` and `epic search` also count some of the hits they left elsewhere (the `search` entry below says where), and a `-n` cap that bites prints `note: showing N of M (-n)`; the JSON stays a bare array. `furrow board` shows the lanes and the active scope without provoking an error.

Global flags: `--json` and `--ndjson` are honored **wherever furrow emits JSON** — `--ndjson` is the same payload, compact, one value per line. A command that takes one id (`show`, `epic show`) emits **an object**; a command whose `Use` says `<id>...` (`done`, `move`, `set`, `unarchive`) is **always an array**; a one-id mutation emits `{before, after, changed}` (a lane respace adds `renumbered`); the report-shaped commands (`rm`, `archive`, `tidy`, `upgrade`, `apply`) emit one object. **A key is the same JSON type in every command's output** (`epic` is always an id, so the epics `brief` lists are `active_epics`); a test holds that. **A write that changes nothing leaves `updated` alone** — an idempotent retry resets no staleness clock and writes no shard; the prose writes (`note`, `done --note`, a body replacement, `attach`, `apply`'s annotation) advance it whenever they write — a replacement equal to the stored body, or an annotation already present, writes nothing. `edit` prefers `$FURROW_EDITOR`, then `$VISUAL`, then `$EDITOR`, falling back to `vi`.

### Command notes

The generated table is the machine-guaranteed surface; these are the behavior contracts that don't fit a one-liner. (Commands whose whole story fits their table row — `init`, `schema`, `version`, `vocab` — have no entry, and `attach`, `sync`, `upgrade`, and `config` have their own sections: [attachments](#attaching-files), [multi-machine sync](#multi-machine-furrow-sync), [the layout gate](#the-layout-version-gates-reads-and-writes-and-only-furrow-upgrade-raises-it), [the central board](#central-board).)

- **`add`** — `--stdin` (one title per line) and `--batch` (NDJSON with per-task fields and batch-local keys, so an epic's dependency graph is one file) create every task in one write, and **`--repeat`** makes a task recur from its required `--due`: a short spelling — `daily`, `every <n> days`, `weekly`, `weekly on <days>`, `every <n> weeks on <days>`, `monthly`, `monthly on <day-of-month>`, `monthly on last`, `monthly on <nth> <weekday>`, `monthly on last <weekday>`, `every <n> months on <day-of-month>`, `yearly`, `every <n> years` — or a raw RRULE line, and only a close advances the series. A rule that skips months or sits off its own dates says so at bind time, on stderr and in `repeat_warnings` on `add`'s and `set`'s `--json`. The contract is `furrow add --help`.
- **`ls`** — the open tasks, in canonical `lane -> priority -> id` order unless `--sort`; `--all` adds the closed ones, a read that names them lists them without it (`--lane done`, `-q is:closed`, …), and a stderr note counts the closed rows the default hid; every flat row carries a state glyph (★ actionable, ✓ done, ~ parked, · open but not available), and `--tree` groups the same rows by epic without ever showing fewer tasks (`--tree -e <epic>`: that epic's group). `furrow ls --help`.
- **`show`** — one id (a task or an epic), `--json` **an object**: `furrow show <id> --json | jq -r .body` is the markdown (the key is absent under `--no-body`, and on every `ls` row). An epic id answers exactly as `epic show` does. To read several tasks at once, `furrow ls --all-repos -q 'id:a,b,c' --json` returns their rows. It reads a task's dependency edges **both ways**: `deps` (what it waits on) and `blocks` (what waits on it, each row saying what this task's close does to it), so `show --no-body --json` is an `ls` row, key for key, plus `blocks`: `furrow show --help`.
- **`next`** — actionable = lane in `[next].lanes` **and** every dep done; on a board with epics it is scoped to the pinned epics, then the active epic, then the tasks assigned to the repo, then the unfiled pile, and what the scope leaves out is counted on stderr. Its repo scope asks who **works** a task: one with an assignee repo is in that repo's `next` alone. `furrow next --help`.
- **`brief`** — the session-orient read, `furrow sync && furrow brief`: **what has come due leads (`due_now`) and no automatic scope narrows it**, then the epic header, `next`'s top picks (with bodies in `--json`), `delegated` (the tasks another repo handed to this one, in any open lane), `blocked`, the `revisit` summary, drafts, and `sync`'s lint ride-along. Read-only and git-free: `furrow brief --help`.
- **`revisit`** — read-only; every row ends `← code: detail` and `--json` carries the same as a `signals` array of `{code, detail}`, so an agent knows what to fix (the codes: `furrow vocab revisit-codes`, explained in `furrow revisit --help`); `--epics` lists the epics with a signal instead — the ones `sync`/`brief` count on their `epics:` line — as an array of epics carrying the same `signals` array, never mixed into the task rows. The contract is `furrow revisit --help`.
- **`search`** — a case-insensitive substring, or with `--regex` an RE2 pattern, over each task's title, checklist items, refs, then body, under `ls`'s scope and `-q`; each hit names its `matched_field` and a `snippet`, and `--all-matches` lists every match, a body match under its Markdown heading path. **`epic search`** reads each epic's title, goal, meta, then body, closed epics too. `search` counts on stderr the hits it left outside its repo scope, in the archive and in the epics, so an empty `search` with no note means no task holds the term in a searched field. The exact reading of each count, and what neither search reads: `furrow search --help`, `furrow epic search --help`.
- **`stats`** — the board's shape: `total`, `by_lane`, `by_repo`, `by_label`, `unlabeled` (the tasks in no `by_label` row) and `drafts` (the tasks with no repo, whatever the repo scope); `--all-repos` for the whole board. Read counts per label or repo here: a jq `group_by` over `ls --json` leaves out the tasks with none. With `--since`/`--until`, a `window` of the ids created and closed inside the bounds, archive included; `furrow stats --help`.
- **`board`** — the introspection snapshot (store, discovery source, mode/layout, scope, lanes, schema state) that **never fails on a version mismatch — it reports one**; `furrow board --help`.
- **`boards`** — every user-level `[[board]]`, **without resolving against cwd** (exit 0, possibly empty — the diagnosis for a machine whose scopes were never configured); `furrow boards --help`.
- **`doctor`** — the machine-wide board-setup **health check**, read-only and network-free, with a stable `code` per finding; exit 1 (`doctor-unhealthy`) means problems, so `furrow doctor --json | jq -e '.healthy'` is a pre-flight; `furrow doctor --help`.
- **`edit`** — opens a task's or an epic's `bodies/<id>.md` in the editor (no TTY: prints the path); `--body`/`--body-file` **replace the whole body and advance `updated`** in one write, and `note` is how to *append*. **`--expect-updated <updated>`** names the stamp of the read the replacement was written from, and a task or epic written since is refused (exit 2, kind `stale-read`) with nothing written; `furrow edit --help`.
- **`note`** — appends (or `--prepend`s) a paragraph **and** advances `updated` in one write, on a task or an epic — **membership routes the id, never its prefix**; `furrow note --help`.
- **`done`** — **this is what advances a recurring task**: the next occurrence is written in the same all-or-nothing write, so exactly one live task carries a series (lint's `repeat-fork` reports a second carrier; `furrow set --help`); `--note` folds the closing word into every closed body; `furrow done --help`.
- **Writes take turns** — two furrow writes to one board on one machine run one after the other (a per-board lock the operating system releases with the process: no lock file, nothing to clear after a crash), so neither undoes the other; reads never wait. A turn not reached in 30s is exit 3, kind `board-busy`, `retryable` — nothing was written, re-run. Contract: root `furrow --help` and [docs/architecture.md](docs/architecture.md#the-board-lock).
- **`claim`** / **`release`** — who is working a task, on a board several sessions write: a 24-hour claim under the name in `FURROW_AS`, exclusive only against another name's claim (`claim-held`); every other write goes through and names the holder, and the reads show who holds it. Contract: `furrow claim --help`.
- **`move`** — stamps `closed` entering the done lane and clears it leaving; a task keeps its priority across lanes, landing at the destination's tail (with a stderr note) when that lane already holds the value; `--note` appends why to each body in the same write, as on `done`; `furrow move --help`.
- **`set`** — the one command that edits a task's fields (title, lane, priority, value, effort, labels, repos, refs, deps, assignee repo, epic, due, repeat, follows), several in **one** all-or-nothing write over one id, several, or a `-q` selection that previews until `--yes`. One grammar: `--<field> <value>` and `--clear-<field>` for a single value, `--add-<field>` and `--rm-<field>` for a list, and an empty value is exit 2, never a clear. A write reports what it adjusted: a respaced lane (`renumbered`), a `--value`/`--effort` clamped to 1..5 (`clamped`), and a short repo name that resolves to no single repo is exit 2 with `candidates`. `--due` is the snooze, `--due-shift` the reschedule of the dues tasks already carry, `--follows <epic>` makes a due follow an epic's day. Each field's rules: `furrow set --help`.
- **`check`** — zero-based indexes, the number `show` prints beside each row; marking done is an idempotent set, not a toggle (`--off` unchecks), beside `--add`/`--rm`/`--reword`; `furrow check --help`.
- **`epic`** — the epic's subcommands, each with its own `--help` as its contract (`furrow epic --help` lists them). At most one active epic per repo, and `epic done` activates an epic only when `--activate <epic>` names it. `epic done` **proposes** the **successor** declared by the epic it closes (`epic set --successor <epic>`, the plan written ahead — one per epic, and a chain is a queue) and, for a freed slot no declaration covers, the previous active epic; `furrow brief` names a closed epic's proposed successor while nothing is active. `epic show` lists the members by dep **stage** (what can start now first) and prints the **waiting** state, and moving an epic's day with `epic set --anchor` is the **reschedule** — every open follower's due shifts with it, previewed until `--yes` (no stored offset, no cascade: [docs/non-goals.md](docs/non-goals.md)). A task joins an epic with `add -e` / `set -e` (`set --clear-epic` unfiles); `epic add` only creates one.
- **`apply`** — parses `SetLane-task: <body-link> [<lane>]` directives from PR/commit text, the CI hook behind [auto lane updates](#ci-auto-update-a-tracker-from-prs); validation is non-blocking (the valid directives apply, and a run with a failed one exits 1, `apply-failed`), a line shaped like a directive that is not one fails too, and `--dry-run` is the local footer check before `gh pr create`. Contract: `furrow apply --help`.
- **`archive`** — retires done tasks into `archive/` (named ids, or an aged sweep under the board scope) and previews unless `--yes`; a done task a hot task still depends on is held, never archived. `unarchive` is the way back. Contract: `furrow archive --help`.
- **`unarchive`** — restores archived tasks all-or-nothing, exactly as archived (finishing a move an interruption left on both sides keeps the board's copy); reopening stays `move`'s job. Contract: `furrow unarchive --help`.
- **`rm`** — deletes tasks outright (git history is the only way back): the withdrawal of a filing, not a retirement. Previews unless `--yes`; a target something still points at is refused (kind `referenced`) unless `--force` severs the references; **`epic rm`** is the epic twin. Contract: `furrow rm --help`.
- **`tidy`** — prunes dead bookkeeping, per-run opt-in: `--done-deps` and `--unknown-keys` (the operator's tool for parked unknown keys, since hand-editing a shard is off the table). Previews unless `--yes`. Contract: `furrow tidy --help`.
- **`lint`** — every finding carries a stable kebab-case `code` (`dep-cycle`, `ready-blocked`, `due-overdue`, `unknown-shard-key`, …; the whole set is `vocab`'s lint-codes); branch on the code, not the message. A write that raises an error the board did not have says so on stderr in the same command, and never refuses. `--code` / `--exclude-code` / `--severity` and the `[lint]` config narrow the run, and **the filter drives the exit code**: an error the filter keeps is exit 1, and exit 2 is a lint that did not run. Contract: `furrow lint --help`.

---

## Claude Code / agent integration

furrow needs no MCP server and no plugin — the plain CLI **is** the agent interface: `--json`/`--ndjson` on every read and write, machine-actionable error envelopes, and a clonable plain-text store the agent can read (and, for bodies, write) directly. Why no second protocol: [docs/non-goals.md](docs/non-goals.md). The integration is a `CLAUDE.md` contract plus the `--json` flag, and furrow never prompts.

**The contract is `furrow --help`**, printed by the binary rather than kept here; [How it is meant to be used](#how-it-is-meant-to-be-used) is its short form. It also holds the exit codes, the closed vocabulary of error kinds (`furrow vocab error-kinds`; `candidates` when an input almost resolved), the JSON shapes, the one list of destructive operations that preview unless `--yes`, and the schema-gate kinds. Each command's `--help` carries the rest — `furrow board --json` as the write pre-flight (`writable` / `schema_state`), `show <id> --no-body` for the lean metadata read.

A repo that uses furrow needs two lines in its `CLAUDE.md`, and no restatement of the help:

```markdown
- Tasks live on a furrow board: <this repo's `.furrow/`, or the central board's repo>.
- How furrow works is `furrow --help` and `furrow <command> --help`.
```

**Read a board at working scale before writing one: [furrow-usage-example](https://github.com/akira-toriyama/furrow-usage-example).** A hundred tasks in five epics with 181 dependency edges, plus the logs of fresh sessions acting on it read-only (its `docs/drills.md`) — where a real board trips an agent, and what removed each trip.

### CI: auto-update a tracker from PRs

`furrow apply` turns a PR into a lane move — the `Closes #N` idea, for a
furrow tracker. Add a footer to the PR body pointing at a task's body file:

```
SetLane-task: https://github.com/<owner>/<tracker>/blob/main/.furrow/bodies/<id>.md done
```

The footer's lane is the task's **merge target**: the **merge** applies it unless that would reopen a terminal task, and a PR **open** nudges the task to in-progress only when that target says the PR is the task's work — a `backlog` footer on a spin-off PR leaves the task where it is (`furrow apply --help` has the rules). Several PRs may name one task and merge seconds apart: each is applied to the board as it then stands, so a terminal target among them is the task's lane whichever merges first. `SetLane-task` is the only keyword: a line that starts with another `Set…-task…:` word is not read, and fails the apply as an unknown id does. The CI apply is non-blocking, so check a footer locally first: `furrow apply --on merge --dry-run --text-file <pr-body>` validates every directive and writes nothing.

The GitHub wiring **ships with furrow** as a reusable workflow,
[`.github/workflows/sync-task-lane.yml`](.github/workflows/sync-task-lane.yml).
A code repo needs only a ~10-line caller, pinned to a **concrete furrow release
tag** (never a moving ref):

```yaml
# .github/workflows/task-lane.yml
name: task-lane
on:
  pull_request:
    types: [opened, edited, reopened, ready_for_review, closed]
permissions:
  contents: read
  pull-requests: write
jobs:
  sync:
    uses: akira-toriyama/furrow/.github/workflows/sync-task-lane.yml@v11.0.0
    secrets:
      PROJECTS_WRITE_PAT: ${{ secrets.PROJECTS_WRITE_PAT }}
```

The workflow's header comment and `inputs` carry the rest: the tracker it writes (default `akira-toriyama/projects`), the release binary it downloads to match its own tag, the one `PROJECTS_WRITE_PAT` secret (the job skips cleanly until it exists), and the `furrow board --json` pre-flight that fails a stale pin with one error instead of "task not found" for every id. That pin is why a board upgrade keeps [the flag-day order](#the-layout-version-gates-reads-and-writes-and-only-furrow-upgrade-raises-it): release furrow → bump every caller's pin → *then* `furrow upgrade`.

---

## Central board

A **central board** is a `.furrow` that lives *outside* the repos it backs and
is reached by configuration rather than by sitting in the checkout, so one
tracker repo can back many repos, each checkout scoped to its own `owner/repo`.
The count is a consequence, not the definition: the
[work-machine recipe](#standalone-a-local-board-with-no-remote) below is a
central board backing exactly one repo. To make one, run `furrow init` in the
tracker repo; the board's path is that repo's `.furrow`. Wire it up for whole
trees of repos (user-level config), or per repo (a pointer file).

### User-level config (no per-repo file)

`~/.config/furrow/config.toml` (or `$XDG_CONFIG_HOME/furrow/config.toml`;
`furrow config path` prints which) points whole trees of repos at central
boards with **zero per-repo setup**. `furrow config init` scaffolds it,
`furrow config set --user` edits one key, and the repo-root
[`config.global.toml`](config.global.toml) is the annotated copy of every key.

A board activates **only when the cwd is under one of its `scopes`** (the most
specific wins); everywhere else furrow behaves exactly as without it. A
half-written entry is dropped rather than guessed, and `furrow lint` and
`furrow config path` report what was clamped
([docs/architecture.md](docs/architecture.md#user-level-config-central-boards)). `repo = "auto"` derives `owner/repo` by file reads alone and never
writes a bare directory name into `repos`; when it cannot, `add` creates drafts.
`FURROW_BOARD=<path>`
is the one-off env form ([Discovery precedence](#discovery-precedence)); a job
with no meaningful cwd wants `FURROW_DIR` ([docs/scheduling.md](docs/scheduling.md)).

One setting belongs here rather than in the board's committed `config.toml`,
because it is this machine's choice: **`autocommit = true`** git-commits the board's
`.furrow/` after every mutating command — best-effort, never pushing, keyed by
the **store** rather than the scope (`furrow board` reports `autocommit: on`;
[docs/architecture.md](docs/architecture.md#user-level-config-central-boards)).

### Per-repo pointer

A single repo can instead redirect with a `.furrow-pointer.toml` at its root
(this **wins over** the user-level central boards):

```toml
board = "../projects/.furrow"   # the central .furrow (relative to this file, ~, or absolute)
default_repo = "me/chord"       # optional: scope to one owner/repo ("auto" derives it; "" = redirect only)
```

### Discovery precedence

`FURROW_DIR` (explicit, no scope injection) → the nearest ancestor directory
holding a `.furrow` or a `.furrow-pointer.toml` (at the same level the real
local store wins) → a **central board** whose scope encloses the cwd:
`FURROW_BOARD` (one synthetic board, scoped two levels above its store) if set,
otherwise the user-level config file's `[[board]]` entries → else nothing
resolves (exit 2). So `FURROW_BOARD` replaces only the config-file boards, never
a nearer `FURROW_DIR` / local `.furrow` / pointer. A configured path must name
the store itself or a store-to-be (empty, or only dot-entries other than
`.furrow`, which the first write stamps). A git work tree's root is neither,
as for `furrow init`: it is exit 2 with its `.furrow` as the did-you-mean.

A repo-local `.furrow` inside a central board's scope still wins there, and
every write names on stderr the board it hides (`scope-shadowed`). To move
over, close its open tasks or re-file them on the central board
(`FURROW_DIR=<its .furrow> furrow add …`), then delete the repo's `.furrow`.

That order picks the **store**; the **scope** is a second question. A pointer or
a `[[board]]` answers it (including with "none"); `FURROW_DIR` and a local
`.furrow` declare nothing and fall back to the board's own
[`default_repo`](#configuration). With a scope in effect, `add` files a
task under the scope repo (`--draft` suppresses exactly that; an explicit `-r`
names the repos instead, and the scope repo then works the task as its
assignee repo unless it is among them or `--assignee-repo` names another),
`epic add` falls back to it, and
the reads that list tasks or epics (`ls`/`next`/`revisit`/`search`/`stats`/`brief`, `epic ls`/`epic search`)
filter to it — never silently *hiding*: a hidden draft or epic gets one stderr
hint, and `ls` counts the tasks of other repos. `auto_filter = false` shows the
whole board while `add` still attaches; `--all-repos` is the per-command escape.

When a `[[board]]` entry or `FURROW_BOARD` names the `.furrow` of a git repo, a
linked worktree of that repo checks out its own `.furrow`, and local discovery
finds that **worktree copy** first. Reads there answer from the copy and print a warning on stderr. Every write, `sync`
and `config set` is refused (exit 2, kind `worktree-copy`, the board's path in
`candidates`), because it would land on the worktree's branch and not on the
board. `furrow board --json` reports the copy without a refusal: `copy_of` is
the board's path and `writable` is false. `FURROW_DIR=<board>` reaches the board from the worktree, and
`FURROW_DIR=<copy>` writes the copy on purpose. A worktree of a repo-local
board that no `[[board]]` or `FURROW_BOARD` names is not a worktree copy: it
writes its own checkout, and its branch carries the change.

---

## Multi-machine: `furrow sync`

A **shared board** — one with a remote — needs only one ritual: pull before you
read, push after you write. `furrow sync` is that ritual as one
non-interactive command — auto-commit **scoped to `.furrow/`**, `git fetch` +
`git rebase --autostash @{u}`, `git push` — a thin git wrapper, not a sync
daemon or server (see [docs/non-goals.md](docs/non-goals.md)). **`furrow sync
--help` is its contract**: which files the commit takes, the field-wise shard
merge, every key of the progress object and the `incoming` classes. What to
rely on:

- **It never publishes someone else's prose.** Machine-written files and
  brand-new bodies always commit; a merely-modified `bodies/<id>.md` commits
  only when furrow itself wrote it or you name it (`--include-body`, or `--all-bodies` on a
  checkout that is yours alone) — otherwise it is left for its author and
  reported in `pending_bodies`, so a **co-located checkout** never commits
  another operator's draft under the wrong author. A file furrow does not own
  is never committed.
- **Concurrent writes merge.** Per-task shards make true conflicts rare — only
  both sides editing the *same* task can collide. `furrow init` scaffolds
  `.furrow/.gitattributes` with `bodies/*.md merge=union` (and the
  `archive/bodies/` twin), so two appends to one body fold together instead of
  stopping the sync (`furrow doctor` warns `no-body-union-merge` on a board
  that lacks the line). **Shards are merged by furrow itself**, field by field
  (union on JSON would corrupt it).
- **`complete` — not `pushed` — is the "fully published" flag.** It is a key
  of the progress object, which `--json` prints to stdout on success and
  failure alike; a failed sync published nothing, whatever its lists say.
  Without `--json`, stdout is one summary line with no `complete`: it counts
  what is left instead (`pending_bodies=N`). The task changes the pull brought
  in print as one `incoming:` line, so the CI that closed your in-progress task
  surfaces in the sync that pulled it.

## Sync failure modes

Every failure is an error envelope: branch on its `kind`, and re-run only when
`retryable` says so (`furrow vocab error-kinds` prints the vocabulary;
`furrow sync --help` gives the pre-flights' exit codes and each way out):

- **A pre-flight refuses before anything is committed** — `git-missing`,
  `no-git-repo`, `sync-op-in-progress` (the message names the exact way out),
  `sync-detached-head`, `sync-no-upstream` (`git push -u` once, after a first commit on a branch that has none),
  `sync-unmerged`, `body-conflict-marker`, and `validation` for an `--include-body` naming
  no task or epic.
- **A stranded autostash fails the sync.** When git's re-apply of your other
  dirty files conflicts, it keeps them in the stash and still exits 0; sync
  probes for that and fails with `sync-stash-stranded` (exit 3, nothing
  pushed — `git stash pop`, then re-run), re-reporting the leftover in
  `pending_stash` until it is popped.
- **A concurrent writer is waited out, then retried.** A foreign rebase or
  `git am` that outlasts the backoff, or that begins while sync pulls, is
  `sync-busy` (exit 3) and is left as it stopped, a push race lost again is
  `sync-push-rejected`, an interrupted run is `sync-interrupted` — all
  retryable, and `sync-task-lane.yml` retries exactly those; a lock still
  held past the budget is the terminal `sync-lock-stale`, naming the lock.
  furrow's own writes in the checkout take turns with the sync (it holds the
  board lock until its pull has rebased); a turn not reached in 30s is the
  retryable `board-busy`.
- **A real conflict aborts the rebase** (`sync-conflict`, exit 3): a field
  both sides set differently, a `closed` change on a repeating task,
  `meta.json`, or a shard one side deleted. The board is never left with
  markers and your local sync commit survives; `details.paths` and
  `details.fields` name what needs a decision (`sync-task-lane.yml` makes
  it itself: it drops its commit and applies the PR's directives again on
  upstream's board, up to three rounds). No command sets `closed`, so
  for a task both sides closed the message prints the way out, runnable as it
  stands: take upstream's whole shard (when the closes differ), `furrow rm`
  the occurrences your own close minted (`details.occurrences`), sync, redo
  the work on upstream's task.
- **A forked series stops the sync before the rebase.** When this checkout
  and upstream each minted a different occurrence from one task — two closes
  of a repeating task, even in the same second, where nothing conflicts — a
  read-only check between the fetch and the rebase refuses with the same
  `sync-conflict` and steps, leaving no rebase in progress and nothing
  stashed; `details.fields` names every field the two sides dispute on that
  task. The steps settle the fork — a field disputed on another task stops
  the next sync with its own message — and a sync with them half done stops
  again. What the check cannot see: `furrow sync --help`.

A **successful** sync also prints the repo-scoped `revisit` summary — the
`stale` task count (`furrow revisit` lists them), the epic signals on an
`epics:` line (`furrow revisit --epics` lists them, see [`revisit`](#command-notes));
`--json` gains a `revisit` key
carrying the same lists,
each list omitted when empty and the whole key when clean — plus a lint error
count by code and the epic activations it published: ride-alongs that
never change sync's exit code.

## Board git hooks (optional)

The design lens: **remote automation is GitHub Actions; local automation is git
hooks.** furrow ships three POSIX-sh hooks in
[`scripts/board-hooks/`](scripts/board-hooks/) that put `furrow lint` at git's
extension points, so a board that goes inconsistent (a dep on an archived task,
an orphaned body, a duplicate shard from a merge) is caught before it reaches
the remote.

| hook | fires after | action | blocking |
|---|---|---|---|
| `post-merge`   | `git merge` / plain `git pull` | `furrow lint` | no (nudge) |
| `post-rewrite` | `git rebase` / `--amend` / `git pull --rebase` | `furrow lint` | no (nudge) |
| `pre-push`     | before a push | `furrow lint` | **yes, on errors** |

Only `pre-push` blocks, only on lint **errors**, and never on `due-overdue`,
even on a board that raised it to an error (a gate fails on what THIS push did;
the hook's header says why). `furrow sync`
rebases and pushes internally, so it trips these hooks too, and relays a
blocking hook's stderr verbatim (on stderr, and as `details.stderr`).

Enable them once per machine — git does not turn on hooks at clone time, by
design:

```sh
# copy post-merge, post-rewrite and pre-push from furrow's scripts/board-hooks/
# into a directory of the board repo (here scripts/hooks), then:
git config core.hooksPath scripts/hooks
```

`core.hooksPath` **replaces** `.git/hooks`, so compose any same-name hook you
already keep there rather than replacing it. Each hook skips cleanly without
`furrow` on `PATH` or without a `.furrow/`.

## Standalone: a local board with no remote

For a work machine with no remote you can push to: a board on **one machine, under its own git, never pushed** — no `furrow sync`, no CI. Everything in [The store](#the-store) works identically; two pieces of config make it seamless for you and a coding agent.

1. **Give the board its own git repo, ignored by the code repo** — a workspace dir beside the code, with its own `git init` and no remote:

   ```
   <code-repo>/                     # has its own remote (e.g. github.com/acme/app)
   ├── .git/info/exclude    →  claude_workspace/     # keep the board out of the code repo
   └── claude_workspace/            # its own `git init`, no remote, never pushed
       └── .furrow/
           ├── config.toml          # mode = "standalone", default_repo = "acme/app"
           └── meta.json, tasks/, bodies/
   ```

2. **Register it in your user-level config.** Walking up from the code finds the *code* repo's git, not a board in a subdirectory, so scope it with a [`[[board]]` entry](#user-level-config-no-per-repo-file) — this is a *standalone central board*:

   ```toml
   # ~/.config/furrow/config.toml
   [[board]]
   path       = "/abs/path/to/<code-repo>/claude_workspace/.furrow"
   scopes     = ["/abs/path/to/<code-repo>"]   # `furrow` run anywhere under here uses this board
   repo       = "auto"                          # auto-tag new tasks with the checkout's owner/repo
   autocommit = true                            # commit the board after each change — the backup habit, automated
   ```

Then set **`mode = "standalone"`** (wording only) and **`default_repo = "<owner>/<repo>"`** in the board's `config.toml` ([Configuration](#configuration)): a command run from *inside* `claude_workspace/` reaches the board by local discovery, which carries no scope, so `default_repo` is its fallback ([Discovery precedence](#discovery-precedence)). `autocommit` needs no fallback — it follows the store, not the scope — and with no remote its commits are the only undo.

A board outside the code repo (e.g. `~/furrow-boards/app/.furrow`) works the same; only `path`/`scopes` differ.

### What a standalone board can't use

- **`furrow sync`** refuses on a branch with no upstream (exit 2, kind `sync-no-upstream` — see [Sync failure modes](#sync-failure-modes)); backup here is `autocommit`, not sync.
- **PR→lane automation** (`furrow apply`, the `SetLane-task:` footer, the reusable workflow): the footer points CI at a body-file **URL** a never-pushed board does not have, so lane moves are manual.

---

## Configuration

`.furrow/config.toml` is the one human-edited file in the store. Reads are **clamp-don't-reject** — unknown keys are ignored and out-of-range values fall back to a default with a warning `furrow lint` surfaces, so a typo never breaks the tool. The one writer, **`furrow config set <key> <value>`**, is a surgical edit that is strict where reads are lenient; its key grammar, `--user`/`--board` targets and refusals are in `furrow config set --help`.

The full annotated reference is the repo-root [`config.toml`](config.toml) — the
**canonical copy**, byte-for-byte what `furrow init` writes (check.sh and CI
diff the two). The sections: `[lanes]`, `[next]`, `[priority]`, `[ids]`,
`[archive]`, `[lint]`, `[due]`, `[revisit]`, plus the top-level
`mode` and `default_repo`.

`mode` (`"shared"`, the default, or `"standalone"`) changes **wording only** — see [Two questions, four shapes](#two-questions-four-shapes). `default_repo` is the board's *fallback* scope ([Discovery precedence](#discovery-precedence)). `config.toml` annotates both.

`done` stamps `closed` and leaving the done lane clears it; parked lanes (`icebox`, `waiting`) never stamp it, so they are never archived.

---

## Determinism

Every shard and `meta.json` is written by its kind's one marshaller, with a fixed byte recipe, so furrow's bytes equal a hand-edit, an untouched store is **zero git churn**, `git diff` shows only the field you changed, and an ordinary write never rewrites `meta.json` ([the layout version gate](#the-layout-version-gates-reads-and-writes-and-only-furrow-upgrade-raises-it)). The recipe and its guards: [docs/architecture.md](docs/architecture.md#the-single-marshaller-invariant).

---

## Status

- **Working:** furrow is **CLI-only** and everything in this README ships, at
  board layout v13. `sh scripts/check.sh` is the full local
  verification.
- **Released:** with GoReleaser, to the Homebrew tap and the nix flake — see
  [Install](#install).
- **Separate front-end:** [ridge](https://github.com/akira-toriyama/ridge) (a TUI) drives furrow through
  its CLI/JSON contract
  ([non-goals](docs/non-goals.md#any-ui-is-a-separate-front-end-not-part-of-this-repo)).

Design notes: [`docs/architecture.md`](docs/architecture.md),
[`docs/glossary.md`](docs/glossary.md),
[`docs/scheduling.md`](docs/scheduling.md) (due dates, launchd recipes) and
what furrow deliberately doesn't do, with rationale, in
[`docs/non-goals.md`](docs/non-goals.md).

---

## License

MIT © akira-toriyama
