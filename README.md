# furrow

furrow is a task tracker kept as plain text in a git repo and driven from the command line. A task is one JSON file of metadata and one Markdown file of prose. A person and a coding agent run the same commands and get the same output; neither has an entry of its own. It never prompts. It needs `git` and nothing else: no database, daemon, account, MCP server or plugin ([why](docs/non-goals.md#integration)).

## Which part to read

| You are about to | Read |
|---|---|
| install furrow, or give a repo or a machine a board | [Install](#install), then [Set up a board](#set-up-a-board) |
| move tasks from pull requests | [CI: auto-update a tracker from PRs](#ci-auto-update-a-tracker-from-prs) |
| work on a board that exists | [Work on a board](#work-on-a-board) |
| get past an error | [When a command fails](#when-a-command-fails) |
| raise a board to a newer schema | [Raise a board's schema](#raise-a-boards-schema-furrow-upgrade) |
| change furrow itself | [Change furrow itself](#change-furrow-itself) |

**`furrow --help` is the contract, and `furrow <command> --help` is each command's.** The binary you run prints them; this page describes the `main` branch. Where the two differ, follow the help. This page holds what you need before there is a binary or a board, and what no single command's help says.

## When furrow fits

- Use furrow when everyone who files a task can push to the repo that holds the board. A push is the only way in.
- Use GitHub Issues to take reports from people who cannot. furrow does not import, mirror or sync Issues.
- furrow has no person assignee, no `@mention`, no reminders and no web UI. [docs/non-goals.md](docs/non-goals.md) says which of these are refused, which are only unbuilt, and why. A terminal UI, [ridge](https://github.com/akira-toriyama/ridge), is a separate repo that drives this CLI.

## Install

```sh
brew install akira-toriyama/tap/furrow                              # Homebrew
go install github.com/akira-toriyama/furrow/v11/cmd/furrow@latest   # Go 1.27 or newer
nix run github:akira-toriyama/furrow -- version                     # Nix, without installing it

furrow version                                                      # confirms that it is on PATH
```

- A `go install` build reports its version as `dev`. That is not a failed install.
- Some examples on this page pipe to `jq`. furrow does not need it.
- To verify an archive from the [Releases page](https://github.com/akira-toriyama/furrow/releases), run `gh attestation verify <file> --repo akira-toriyama/furrow`. Each archive has an SPDX SBOM beside it (`<archive>.spdx.sbom.json`), verified with `--predicate-type https://spdx.dev/Document/v2.3` added.

## Set up a board

A board is a `.furrow` directory inside a git repo. Run `furrow board` first: it prints the board this directory already uses, or fails with `no .furrow or .furrow-pointer.toml found`. Do not run `furrow init` in a repo that already uses a central board, because the new `.furrow` hides that board.

### Choose the layout and the mode

These are two separate choices.

| Choice | Take | When |
|---|---|---|
| **Layout**: where the board sits | **repo-local** | the tasks of one repo, kept inside that repo |
| | **central** | several repos share one board, or the code repo must not hold the tasks. The board sits in a repo of its own, and a config file on each machine points at it |
| **Mode**: who writes it | **shared** (the default) | the board's repo has a git remote, and other clones, sessions or CI write it too. `furrow sync` keeps them together |
| | **standalone** | one machine and no remote. Local commits are the backup, and `furrow sync` only commits |

furrow does not look for a remote: a board without one is `mode: shared` until its config says `mode = "standalone"`. The mode changes wording and what `furrow sync` does on a branch with no upstream, and the files are the same in all four combinations.

### Repo-local board

```sh
cd <repo>
furrow init                                      # writes .furrow/
furrow config set default_repo <owner>/<repo>    # without it, every add is a draft: a task with no repo
furrow add "<title>" --lane ready                # your first task
furrow next                                      # lists the task, ending in (<owner>/<repo>)
furrow sync                                      # commits .furrow/, a new one included, and pushes the branch
```

`furrow sync` needs a branch that tracks a remote branch. In a new repo it stops with the kind `sync-no-upstream`. If the repo has no commit yet, run `git commit --allow-empty -m "first commit"`. Then run `git push -u origin <branch>` once, and sync again.

### Central board

Make the board once, in a repo of its own that has a remote:

```sh
cd <tracker repo>
furrow init
git add .furrow && git commit -m "add a furrow board"
git push -u origin <branch>     # by hand this once: `furrow sync` needs a branch that the remote already has
```

Then connect each machine, in its clone of the tracker repo:

```sh
cd <tracker repo>
furrow config init         # writes ~/.config/furrow/config.toml: this board, for every repo beside it
cd <a code repo beside it>
furrow board               # source: user-config, layout: central, scope: <owner>/<repo>
furrow add "<title>" --lane ready   # your first task
furrow sync                # commits and pushes the tracker repo, not this one
```

- A code repo that has a `.furrow` of its own stays on that board until you [move it over](#move-from-a-repo-local-board-to-a-central-one).
- `config init` takes the directory above the tracker repo as the scope: every repo under it with no board of its own uses this board. `--scope <dir>`, repeatable, names other directories.
- `config init` never overwrites a config file. When the machine already has one, add a second [`[[board]]` entry](#user-level-config-no-per-repo-file) to it by hand.
- The scope repo comes from the code repo's `origin` URL. Without one, `furrow board` and `furrow add` warn that they cannot derive it, and new tasks are drafts. Name the repo with `-r <owner>/<repo>`, or in a [pointer file](#per-repo-pointer).
- Inside the tracker repo, `furrow board` prints `source: local`, `layout: repo-local` and `scope: (whole board)`. That is expected there. Pass `-r <owner>/<repo>` to `add` there, or the task is a draft.

### User-level config (no per-repo file)

`~/.config/furrow/config.toml` (under `$XDG_CONFIG_HOME` when that is set; `furrow doctor` prints it) belongs to one machine and lists its central boards:

```toml
[[board]]
path   = "/abs/path/to/tracker/.furrow"   # the .furrow directory itself
scopes = ["/abs/path/to/workspace"]       # the board is used in these directories and below
repo   = "auto"                           # the scope repo: "auto", "<owner>/<repo>", or "" for none
```

- A board is used only under its `scopes`. When two boards' scopes hold the directory, the longer path wins.
- `auto_filter = false` makes reads show the whole board while `add` still attaches the scope repo.
- `autocommit = true` commits `.furrow/` after every command that writes it. When a command fails after it wrote a task or an epic, that write is in the next such commit. It never pushes, and it applies however the board was found, `FURROW_DIR` included.
- An entry with no usable `path` or `scopes` is dropped. `furrow doctor` and `furrow lint` say so.
- `furrow config set --user <key> <value>` edits one key, and `--board <path or scope>` picks the entry when there are several. [`config.global.toml`](config.global.toml) explains each key.

### Per-repo pointer

A `.furrow-pointer.toml` at a repo's root points that repo alone at a central board, and wins over the user-level config:

```toml
board        = "../tracker/.furrow"   # relative to this file, ~, or absolute
default_repo = "<owner>/<repo>"       # the scope repo; "auto" derives it, "" sets none
```

### Standalone: a local board with no remote

For a machine whose code repo must not hold the tasks and where there is no remote to push a board to. The board gets a git repo of its own, ignored by the code repo:

```sh
cd <code repo>
mkdir board && echo "board/" >> .git/info/exclude
cd board && git init
furrow init
furrow config set mode standalone
furrow config set default_repo <owner>/<repo>                 # the scope for commands run inside board/
furrow config init --path "$PWD/.furrow" --scope "${PWD%/*}"  # the scope for the code repo around it
furrow config set --user autocommit true
cd .. && furrow board     # mode: standalone, layout: central, autocommit: on
```

On a machine that already has a user-level config, replace the `config init` line with an entry added by hand, as for [a central board](#central-board), and add `--board "$PWD/.furrow"` to the `autocommit` line.

`furrow sync` commits the board here, by the rules it has on a shared board, and fetches and pushes nothing: `furrow sync --include-body <id>` commits a body you edited by hand. Its commits and those `autocommit` makes are the backup and the only undo.

The `SetLane-task:` footer in CI needs a remote: it points at a task's URL, which an unpushed board does not have. Move tasks by hand.

### Move from a repo-local board to a central one

While a repo has a `.furrow` of its own, commands there use that board and not the central one, and each command that writes a task says so on stderr. No command moves a task between boards, so finish the open tasks or file them again:

```sh
cd <repo>
furrow ls                                       # the open tasks
FURROW_DIR=<central board>/.furrow furrow add "<title>" -r <owner>/<repo> --body-file .furrow/bodies/<id>.md    # once per task to keep; <id> is its old id, and it gets a new one
furrow sync                                     # so that git holds the old board's last state
git rm -r -q .furrow && rm -rf .furrow          # both: git rm leaves the ignored .furrow/.local behind
git commit -m "move the tasks to the central board" && git push
furrow board                                    # source: user-config, layout: central
furrow sync                                     # publishes the tasks you filed on the central board
```

The `add` line files only the title, the repo and the body. The old task's lane, priority, labels, deps, due date and checklist are not copied: pass the ones you need as flags, such as `--lane ready -l <label> --due <date> --check "<item>"`.

The closed tasks stay in this repo's git history.

### Before the first due date

Check the time zone that a day means. `furrow init` sets `[due].timezone` to the zone of the machine it runs on and names it on stderr; `furrow board` prints it. Change it with `furrow config set due.timezone <IANA name>`. Without the key, which init leaves out when it cannot tell the zone's name, `--due 2026-08-04` ends that day in the zone of whichever machine runs the command, and a repeating task is a lint error. A board without dates needs no zone, and every other setting has a default that works ([Configuration](#configuration)).

### Tell the repo's sessions

The board works without this step. Two lines in the repo's `CLAUDE.md` tell every later session where the tasks are; copy nothing from the help:

```markdown
- Tasks live on a furrow board: <this repo's `.furrow/`, or the central board's repo>.
- How furrow works is `furrow --help` and `furrow <command> --help`.
```

[furrow-usage-example](https://github.com/akira-toriyama/furrow-usage-example) is a board of a hundred tasks to read before you plan one. Its `docs/drills.md` records where fresh sessions went wrong on it.

### Check the setup

- `furrow board` prints the board in use: `store`, `source` (how it was found), `scope` (the repo), and in `schema` whether it is writable.
- `furrow doctor <dir>...` lists every central board this machine knows, from any directory, and checks the machine's config and that each directory reaches a board. It exits 0 when all is well, and 1 (`doctor-unhealthy`) with a code and a fix for each problem. An `info` line is not a problem.

### Discovery precedence

The first of these that applies names the board:

1. `FURROW_DIR=<path to a .furrow>`. A relative path starts from the current directory.
2. The nearest directory, from here upward, that holds a `.furrow` or a `.furrow-pointer.toml`. A `.furrow` beside a pointer wins. A `.furrow` where a removed board left only its `.local/` does not count.
3. A central board whose scope holds this directory: the one in `FURROW_BOARD=<path to a .furrow>` when that is set, else the user-level config. `FURROW_BOARD` has one scope, the directory two levels above its `.furrow`.

When none applies, the command is exit 2.

The scope repo is what `add` attaches to a task and what reads filter by. It depends on how the board was found:

| Found by | Scope repo |
|---|---|
| `[[board]]` | its `repo` |
| `FURROW_BOARD` | derived, as `repo = "auto"` does |
| a pointer | its `default_repo` |
| `FURROW_DIR`, or a `.furrow` in the tree | the `default_repo` in the board's own `config.toml`. When that is unset there is no scope: reads show the whole board and `add` makes drafts |

`-r` replaces the scope for one command, and `--all-repos` lifts it from a read. A job that starts outside every repo, such as cron or launchd, wants `FURROW_DIR` ([docs/scheduling.md](docs/scheduling.md)).

**In a linked git worktree** of the repo that holds a configured board, the `.furrow` checked out there is a copy. Reads answer from the copy and warn; writes and `sync` are refused with the kind `worktree-copy`. Set `FURROW_DIR` to the path the error names. To write the copy on purpose, set `FURROW_DIR` to the copy. A repo-local board that no config names has no such guard: a worktree writes its own `.furrow`, and its branch carries the change.

### Board git hooks

Optional. Three hooks in [`scripts/board-hooks/`](scripts/board-hooks/) run `furrow lint` in the repo that holds the board. `pre-push` stops a push on a lint error, except `due-overdue` and `start-passed`, and on a board that furrow cannot read, except one on another schema than furrow's; `post-merge` and `post-rewrite` only print. Copy the three files into a directory of that repo, then once per clone:

```sh
git config core.hooksPath <that directory>
```

`core.hooksPath` replaces `.git/hooks`, so move any hook you keep there into the same directory. `furrow sync` runs these hooks too, because it rebases and pushes; when `pre-push` stops it, the hook's output is in `details.stderr`.

## CI: auto-update a tracker from PRs

A footer in a pull request's body moves a task when the pull request opens and when it merges. It needs a board in a GitHub repo.

1. In each code repo, add a caller of the [reusable workflow](.github/workflows/sync-task-lane.yml), pinned to a furrow release tag. A branch or a moving tag such as `@v11` fails.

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
       with:
         tracker-owner: <owner>     # default: akira-toriyama
         tracker-repo: <tracker>    # default: projects
         tracker-ref: <branch>      # default: main
       secrets:
         PROJECTS_WRITE_PAT: ${{ secrets.PROJECTS_WRITE_PAT }}
   ```

2. Add the secret `PROJECTS_WRITE_PAT` to that repo: a fine-grained token for the tracker repo alone, with Contents read and write. Until it is there, the job is green and does nothing.

3. End the pull request's body with one line per task, linking the task's body file:

   ```
   SetLane-task: https://github.com/<owner>/<tracker>/blob/main/.furrow/bodies/<id>.md done
   ```

4. Before you open the pull request, check the line: `furrow apply --on merge --dry-run --text-file <file with the body>`. It prints what the merge would do and writes nothing.

The lane in the footer is where the task goes at the merge. When the pull request opens, the task goes to `in-progress` only if that lane says the pull request is the task's work, as `done` does. A footer inside a code block or an HTML comment is an example and moves nothing. `furrow apply --help` has the exact rules.

| What the job shows | What to do |
|---|---|
| green, with a warning and a comment on the pull request | A footer names an unknown task or lane, is misspelled, or is below a code block or an HTML comment that never ends. The valid footers were applied. Fix the pull request's body; the edit runs the job again |
| the same, and the comment says that a task waits on an unfinished dep | Leave the footer as it is: `done` still closes the task at the merge. When the dep is done, run the `furrow move` that the comment names, then `furrow sync` |
| red, `furrow schema mismatch` | The board's schema is newer or older than the pinned furrow; the message says which. When it is newer, raise the `@vX.Y.Z` in the caller to the release that writes the board: on a machine where `furrow board` says `writable`, `furrow version` names it. Move the tasks of a pull request that merged in the meantime by hand, with `furrow move <id> <lane>` and `furrow sync`. When it is older, leave the pin, [raise the board](#raise-a-boards-schema-furrow-upgrade) and run the job again |
| red, `furrow board unreadable` | `.furrow/meta.json` in the tracker is damaged. Restore it from the tracker's git history and run the job again |
| red, `furrow board not writable` | The board cannot be written, and not because of its schema: a symbolic link that leads out of it, for one. Run `furrow doctor` in a clone of the tracker, which names the fix; push the fix and run the job again |
| red, `furrow apply failed` | furrow stopped before it could report on the footers, so the pull request's body is not the cause, and nothing was pushed. The error is in the step's log. Put right what it names and run the job again |
| red, `furrow tracker write lost` | The change was not pushed. Run the job again; a footer already applied is not applied twice |

## Work on a board

```sh
furrow sync && furrow brief          # pull, then read what is due, what is next and what is blocked
furrow show <id>                     # one task, with its body
furrow add "<title>" --body "<text>" # file a task with a body; `--body -` reads stdin
id=$(furrow add "<title>" --json | jq -r .id)   # file a task and keep its id
furrow move <id> in-progress
furrow note <id> "<text>"            # append to the body; `-` reads stdin
furrow done <id>                     # or the pull request's footer does it at the merge
furrow sync                          # publish
```

On a standalone board the same lines run, and `furrow sync` only commits.

### Lanes

| Lane | A task here |
|---|---|
| `inbox` | is not triaged. `add` puts it here unless `--lane` says otherwise |
| `backlog` | is for later |
| `ready` | can start. While a dep of a task is unfinished, moving the task here or to `in-progress` is refused (`ready-blocked`) |
| `in-progress` | is being worked |
| `waiting` | is parked on something outside the work |
| `done` | is closed. Only this lane sets `closed` |
| `icebox` | is parked and may come back |
| `bin` | will not be done. It is parked, not closed, and its epic's progress leaves it out |

These are the defaults; `furrow board` prints the board's own, which may have other names ([Configuration](#configuration)). `furrow next` lists the tasks in `ready` and `in-progress` whose deps are all done and whose `start`, if any, has come. Once the board has an epic, `next` keeps to the tasks of the active epics, those assigned to this repo, and those in no epic. With no epic active, it leaves out the ones in no epic too (`furrow next --help`).

### Read without missing rows

- **An empty list does not mean there are none.** Reads keep to the scope repo, and `ls` to open tasks; `--all-repos` and `--all` lift the two limits. `ls`, `next` and `search` count on stderr what they left out, so do not discard stderr. `stats` and `revisit` do not count it.
- With `--json`, stdout holds the data and nothing else. `furrow --help` says which commands print an object and which an array.
- Every row of a task or an epic has all its keys: `null` where there is no value, `[]` for an empty list.
- Count tasks per label or repo with `furrow stats`, not by grouping `ls --json`, which drops the tasks that have none.

### Typed query: `-q`

`ls`, `next`, `revisit`, `stats` and `search` filter with `-q`, and `done`, `move` and `set` select with it the tasks they write. The grammar is in `furrow ls --help`.

```sh
furrow ls -q 'is:actionable label:cli,dx -lane:icebox'   # space = AND, comma = OR, - = NOT
furrow ls -q 'is:open updated:<-30d'                     # open, untouched for 30 days
furrow ls -q 'closed:2026-07-01..2026-07-15'             # closed in a range of days
furrow ls -q 'depends-on:t-k3m9p'                        # what waits on a task
furrow ls --all-repos -q 'id:t-k3m9p,t-x7q2m' --json     # several tasks in one read
furrow done -q 'label:spike lane:waiting'                # a preview; --yes writes it
```

### Write safely

- **Never edit `tasks/*.json`, `epics/*.json` or `meta.json`.** Change a field with `furrow set`.
- **A body, `bodies/<id>.md`, is yours to edit by hand**, but `sync` leaves such an edit uncommitted until you name it (`furrow sync --include-body <id>`), and the task's `updated` does not advance. `furrow note` and `furrow edit` with `--body-file` or `--replace` write the body without either catch.
- `rm`, `archive`, `tidy`, `upgrade` and any write selected with `-q` only preview until `--yes`. `furrow --help` has the whole list.
- Do not run `furrow init` or `furrow upgrade` to clear an error. The first hides the board you were looking for; the second locks out every older furrow.

### Multi-machine: `furrow sync`

`furrow sync` commits the board, rebases on the remote and pushes. Run it before you read a shared board and after you write to it, from any directory that uses the board.

- It acts on the git repo that holds the board. It commits only `.furrow/`, but it pushes the whole branch: your own unpushed commits there go with it.
- **Exit 0 is not yet "published".** With `--json`, read `complete`: true means that all of your board changes are on the remote. Without it, the summary line ends in a count such as `pending_bodies=N` when something was left behind, and a line with no count is complete. `pushed=true` says only that the remote has the branch's commits, and a change that `sync` left uncommitted is in none of them.
- Two writers who changed different fields of one task are merged. The same field changed on both sides is `sync-conflict`, and so is a task one side removed and the other wrote to.
- `sync` merges `tasks/*.json` and `epics/*.json` itself, field by field, and keeps git from merging them line by line: its first run in a clone writes that rule to the clone's `.git/info/attributes`. A `git merge`, `git rebase`, `git cherry-pick` or `git stash pop` of your own in that clone therefore stops on such a file when both sides changed it. The file then holds one side's text whole, with no conflict markers, and `git add` there drops what the other side wrote to it. Abort the merge or rebase, and let `furrow sync` do the pull.
- A clone that only reads runs the same `furrow sync`. With nothing to send it runs no push, so the clone needs no key that may push. `--pull-only` is for a checkout whose own writes are not to go out yet.

The rest, with every kind of failure, is in `furrow sync --help`. The way out is in the error message.

## When a command fails

A command that fails prints one JSON object as the last line of stderr: `{"error": {"kind", "retryable", "exit", "message", …}}`. At a terminal the object is indented over several lines. Branch on `kind` and `retryable`, never on the message or the exit code. The message names the next command, and `candidates` lists what you may have meant. When `retryable` is true, run the same command again.

These need a decision that the message cannot make for you:

| `kind` | Cause | Next step |
|---|---|---|
| `schema-too-new` | The furrow you run is older than the board. | Update furrow. In CI, raise the `@vX.Y.Z` pin in the caller workflow; the table under [CI](#ci-auto-update-a-tracker-from-prs) says to which release. Leave the board alone. |
| `schema-upgrade-required` | The board is older than the furrow you run. | [Raise the board](#raise-a-boards-schema-furrow-upgrade) only when every other machine and CI pin is ready. Until then, use a furrow release that writes the board's schema. |
| `schema-too-old` | The board is older than the schema `furrow upgrade` starts from. | Upgrade it with the furrow release the message names, then with this one. |
| `validation`, `no .furrow … found` | No board answers for this directory. | Run `furrow doctor .`: a central board may exist without this directory in its scope. Run `furrow init` only for a repo that gets a board of its own. |
| `worktree-copy` | You are in a linked git worktree of the repo that holds the board. | Run the command with the `FURROW_DIR` the message names. |
| `sync-no-upstream` | The branch that holds the board tracks no remote branch. | On a shared board, `git push -u origin <branch>` once. For a board on one machine alone, `furrow config set mode standalone`: its `furrow sync` commits and exits 0. |
| `sync-conflict` | Both sides set one field of a task, or one side removed or archived what the other wrote to. | Your commit is kept and no rebase is left open. The message prints the commands to run, in order. For a field, it prints both values and the command that takes the remote's: run it, then `furrow sync`. To keep your value, do the same, then set yours again and run `furrow sync` once more. Where no furrow command can write the remote's value yet, such as an epic, a dep or a lane that only the remote has, that command is a `git checkout` of the remote's whole shard. It also undoes your other changes to that task or epic: the message names them, so that you can set them again after the sync. |
| `ready-blocked` | The write would leave a task in a lane that `furrow next` reads while a dep of the task is unfinished. | On a shared board, run `furrow sync` first: another clone may have closed the dep. If the dep is still open, leave the task where it is until the dep is done. Drop the dep only when the task no longer needs it. |
| `stale-read` | The body changed after you read it. | Read it again, redo the edit, and pass that read's `updated` as `--expect-updated`. |

`furrow vocab error-kinds` lists every kind. `furrow lint` and `furrow revisit` report a board that is inconsistent or out of date; `furrow vocab lint-codes` lists what `lint` looks for.

## Raise a board's schema: `furrow upgrade`

Each board declares a schema version, `{"schema_version": 14}` in `.furrow/meta.json`. A furrow reads and writes only boards on its own schema (`furrow config set` alone edits the `config.toml` of a board on another), and only `furrow upgrade` raises a board. `furrow board` prints both versions and never fails on a difference, so `furrow board --json | jq -e .writable` is the check to put before a job that writes.

Afterwards no older furrow can use the board, pinned CI included, and there is no downgrade. furrow cannot see those pins, so the order is yours to keep:

1. Release or install a furrow that writes the new schema.
2. Raise the `sync-task-lane.yml@vX.Y.Z` pin in every repo that calls it.
3. Run `furrow upgrade` for the preview, then `furrow upgrade --yes && furrow sync`.
4. In every other clone, run `furrow sync`. If it stops and asks for `furrow upgrade --yes` there, run that, then `furrow sync` again.

On a standalone board only step 3 applies, and its `sync` only commits. What the conversion changes is in `furrow upgrade --help`; why it is never automatic is in [docs/non-goals.md](docs/non-goals.md#no-automatic-schema-migration).

## The store

```text
.furrow/
├── config.toml      # the board's settings. Edit it by hand or with `furrow config set`
├── meta.json        # the schema version
├── tasks/<id>.json  # one task's metadata
├── epics/<id>.json  # one epic's metadata
├── bodies/<id>.md   # the prose of a task or an epic. Edit it freely
├── bodies/assets/   # files added with `furrow attach`
├── archive/         # done tasks moved out by `furrow archive`, in the same shape
├── .gitattributes   # merges two appends to one body instead of stopping the sync
└── .local/          # files of this checkout alone. git ignores it
```

`furrow init` makes the files a new board needs. The other directories appear with their first file.

furrow alone writes `meta.json`, `tasks/` and `epics/`. Two people adding tasks touch different files, so git merges them, and an unchanged task never shows in a diff. The fields are typed by `furrow schema [task|meta|epic]`, the words are defined in [docs/glossary.md](docs/glossary.md), and the formats that were rejected are in [docs/non-goals.md](docs/non-goals.md#storage-format).

## Configuration

| File | Holds | Every key explained in |
|---|---|---|
| `.furrow/config.toml` | the board's rules: the lanes of tasks and of epics, what `next` reads, ids, lint, due dates, and the board's own items (`[meta.<key>]`, written with `--meta`). Committed with the board | [`config.toml`](config.toml), the file `furrow init` writes with one line more: the machine's `[due].timezone` |
| `~/.config/furrow/config.toml` | this machine's central boards | [`config.global.toml`](config.global.toml), the file `furrow config init` writes |

The board's file starts out with the settings furrow recommends, and works unedited. The names of the lanes are the board's to choose; the comments on `[lanes]` and `[epic.lanes]` give the steps to rename one.

A bad key or value never stops a command: it falls back to the default, and `furrow lint` reports it. `furrow config set` is strict instead: it refuses a key or a value that a read would drop, and a value that would make a read drop another key.

## Command reference

`furrow <command> --help` holds each command's contract. The table is generated from the binary.

<!-- commands:begin — generated by scripts/gen-command-table.sh from internal/cli (Use/Short/flags). Edit those, rerun the script, commit both. Hand edits inside this block are overwritten. -->
| Command | What it does | Flags |
|---|---|---|
| `init [dir]` | Create a board: a .furrow store in [dir] or the current directory | — |
| `add <title>...` | Add a task (or many with --batch) | `--assignee-repo`, `--batch`, `--body`, `--body-file`, `--check`, `--dep`, `--draft`, `--due`, `--effort`, `-e/--epic`, `--follows`, `-l/--label`, `--lane`, `--meta`, `-p/--priority`, `--ref`, `--repeat`, `-r/--repo`, `--start`, `--unfiled`, `--value` |
| `ls` | List tasks (open ones by default), or group them by epic (--tree) | `--all`, `--all-repos`, `--archived`, `-e/--epic`, `-l/--label`, `--lane`, `-n/--limit`, `-q/--query`, `-r/--repo`, `--reverse`, `--sort`, `--tree` |
| `show <id>` | Show one task or epic with its metadata and body | `--archived`, `--backlinks`, `--no-body`, `--outline`, `--section` |
| `next` | List the tasks to pick up now | `--all-epics`, `--all-repos`, `-e/--epic`, `-l/--label`, `--lanes`, `-n/--limit`, `-q/--query`, `-r/--repo` |
| `brief` | Show where a session starts: due, active epics, next picks, blocked | `--all-repos`, `-e/--epic`, `-l/--label`, `-n/--limit`, `-r/--repo`, `--stale-days` |
| `revisit` | List the tasks (or, with --epics, epics) that need a second look | `--all-repos`, `-e/--epic`, `--epics`, `-l/--label`, `--lane`, `-n/--limit`, `-q/--query`, `-r/--repo`, `--stale-days` |
| `search <term>` | Search every task's title, checklist, refs and body | `--all-matches`, `--all-repos`, `--archived`, `-e/--epic`, `-l/--label`, `--lane`, `-n/--limit`, `-q/--query`, `--regex`, `-r/--repo` |
| `stats` | Count the tasks by lane, repo and label | `--all-repos`, `-e/--epic`, `-l/--label`, `--lane`, `-q/--query`, `-r/--repo`, `--since`, `--until` |
| `board` | Print the board in use: its store, mode, scope, lanes and schema | — |
| `doctor [dir...]` | Check this machine's setup: config, boards, scopes, git freshness | — |
| `edit <id>` | Edit a task's or an epic's body: all, one section, or some strings | `--body`, `--body-file`, `--expect-updated`, `--replace`, `--section` |
| `note <id> [<text>]` | Append a paragraph to the body of a task or an epic | `--file`, `--prepend`, `--section` |
| `reconcile <id>...` | Record that a task was re-read after a dep closed and is unchanged | — |
| `attach <id> <file>` | Copy a file into the board and link it from a task's body | — |
| `done [<id>...]` | Move tasks into the done lane (stamps closed) | `--all-repos`, `--note`, `-q/--query`, `--yes` |
| `move [<id>...] <lane>` | Move tasks to a lane | `--all-repos`, `--note`, `-q/--query`, `--yes` |
| `set [<id>...]` | Edit a task's fields, several in one write | `--add-dep`, `--add-label`, `--add-ref`, `--add-repo`, `--after`, `--all-repos`, `--assignee-repo`, `--before`, `--clear-assignee-repo`, `--clear-due`, `--clear-effort`, `--clear-epic`, `--clear-follows`, `--clear-repeat`, `--clear-start`, `--clear-value`, `--due`, `--due-shift`, `--effort`, `-e/--epic`, `--follows`, `--lane`, `--meta`, `--note`, `-p/--priority`, `-q/--query`, `--repeat`, `--rm-dep`, `--rm-label`, `--rm-meta`, `--rm-ref`, `--rm-repo`, `--start`, `--title`, `--value`, `--yes` |
| `check <id> [item-index]` | Check, uncheck, add, remove, or reword a checklist item | `--add`, `--off`, `--reword`, `--rm` |
| `epic add <title>` | Create an epic (never active — open it with `epic move`) | `--anchor`, `--body`, `--body-file`, `--goal`, `-l/--label`, `--lane`, `--meta` |
| `epic ls` | List epics (open only by default), in the board's epic lane order | `--all`, `--all-repos`, `-l/--label`, `--lane`, `-n/--limit`, `-r/--repo` |
| `epic show <epic>` | Show one epic: goal, meta, progress, tasks by dep stage, and body | `--no-body`, `--outline`, `--section` |
| `epic search <term>` | Full-text search over every epic's title, goal, meta and body | `--all-matches`, `--all-repos`, `-e/--epic`, `-l/--label`, `--lane`, `-n/--limit`, `--regex`, `-r/--repo` |
| `epic set <epic>` | Edit an epic's title, goal, meta, labels, deps, successor, anchor | `--add-dep`, `--add-label`, `--anchor`, `--clear-anchor`, `--clear-goal`, `--clear-successor`, `--goal`, `--meta`, `--rm-dep`, `--rm-label`, `--rm-meta`, `--splice`, `--successor`, `--title`, `--yes` |
| `epic move <epic>... <lane>` | Move epics to a lane: open one, park it, close it, reopen it | `--activate`, `--note` |
| `epic done <epic>` | Close an epic: move it to the done lane, and propose the next one | `--activate`, `--note` |
| `epic rm <epic>` | Delete an epic filed by mistake (preview unless --yes) | `--force`, `--yes` |
| `apply --on <open\|merge> [--source <src>] [--text-file <path>] [--dry-run]` | Apply SetLane-task directives parsed from PR/commit text | `--dry-run`, `--on`, `--open-lane`, `--source`, `--text-file` |
| `sync` | Commit the board, pull --rebase, push | `--all-bodies`, `--include-body`, `-m/--message`, `--pull-only` |
| `archive [<id>...]` | Move done tasks to .furrow/archive/ (preview unless --yes) | `--all-repos`, `--older-than`, `-r/--repo`, `--yes` |
| `unarchive <id>...` | Bring archived tasks back to the board | — |
| `rm <id>...` | Delete tasks that should not have been filed (preview unless --yes) | `--force`, `--yes` |
| `tidy` | Prune deps on done tasks and unknown keys (preview unless --yes) | `--done-deps`, `--unknown-keys`, `--yes` |
| `upgrade` | Raise the board to this furrow's schema (preview unless --yes) | `--yes` |
| `lint` | Check index<->body consistency, lanes, deps, links, assets, config | `--code`, `--exclude-code`, `--severity` |
| `config init` | Write the user-level furrow config (central-board template) | `--path`, `--scope` |
| `config set <key> <value>` | Set one config key of the board, or (--user) of this machine | `--board`, `--user` |
| `schema [task\|meta\|epic\|<command>\|envelope\|epic envelope]` | Print the JSON Schema of a command's --json, or of a stored file | `--epics`, `--tree` |
| `version` | Print the furrow version, with the commit and date of its build | — |
| `vocab [name]` | List a closed vocabulary (error kinds, lint codes, …), one per line | — |
<!-- commands:end -->

## Change furrow itself

Read [CLAUDE.md](CLAUDE.md) first: it has the rules for a change here. Run `sh scripts/check.sh` before you finish; among other things, it fails when the command table on this page is out of date. furrow is a Go module, `github.com/akira-toriyama/furrow/v11`.

| You changed | Also change |
|---|---|
| a flag, or a command's name or one-line summary | Run `sh scripts/gen-command-table.sh` and commit the table it writes into this file. Edit nothing between its markers by hand. That is the only part of this file a new flag needs |
| what a command or a flag does | Its `--help`, in `internal/cli`. Change this file only when a reader needs the fact before there is a binary or a board |
| a member of a closed vocabulary (a command, a config section, a `-q` term) | The regions that `scripts/check-docs-vocab.sh` names in its claims table |
| a field of a task or an epic | The schema version, by the rules in CLAUDE.md under "Schema" |

- [docs/architecture.md](docs/architecture.md): the layers, the one marshaller, the version gate, and how each is guarded.
- [docs/glossary.md](docs/glossary.md): the word to use for each thing.
- [docs/non-goals.md](docs/non-goals.md): what furrow does not do, with the reasons.
- [docs/scheduling.md](docs/scheduling.md): running furrow from launchd or cron.

## License

MIT © akira-toriyama
