package config

// Template is the canonical .furrow/config.toml, mirrored at the repo root as
// config.toml. `furrow init` writes it with one line more: the machine's zone,
// in [due].timezone. Reads clamp: unknown keys and out-of-range values fall back
// to the defaults with a warning, so a typo can never break the tool. The ONE
// writer is `furrow config set` — a surgical, git-config-style edit that
// preserves every other byte and refuses what a read would clamp.
//
// Keep this in sync with the repo-root config.toml (a from-source reference).
const Template = `# furrow — board configuration (.furrow/config.toml).
# https://github.com/akira-toriyama/furrow
#
# The values here are the ones furrow recommends, and a new board works with
# them as they are. None is a rule: rename the lanes, drop some, add your own.
#
# Edit this file by hand, or one key at a time with
# ` + "`furrow config set <key> <value>`" + `, which keeps the comments and refuses a
# value furrow cannot use. No other command writes it. A file that is not valid
# TOML stops every command on this board. A key or value furrow cannot use does
# not: ` + "`furrow lint`" + ` names it, and says what applies instead. ([epic.lanes] is
# stricter, and says how.) So run ` + "`furrow lint`" + ` after an edit by hand.
#
# "# key = value" is a key that is not set. Two keys belong to no section, and
# TOML wants them here, above the first one.
#
# The repo this board is for. A command run inside the directory that holds the
# board, or through FURROW_DIR, takes its repo from here: ` + "`furrow add`" + ` files the
# new task under it, and reads keep to it. Unset, that ` + "`add`" + ` makes a task with no
# repo. A repo named by .furrow-pointer.toml or by this machine's own config wins
# over it. Write the repo out: "auto" is refused, because this file is shared and
# every checkout would read another repo in it.
# default_repo = "owner/repo"
#
# "shared" is a board with a git remote and other writers. "standalone" is a
# board on one machine, with no remote: there ` + "`furrow sync`" + ` only commits the
# board, where a shared board with no upstream is refused, and ` + "`furrow upgrade`" + `
# leaves out the steps for the other writers. Unset: shared.
# mode = "shared"

[lanes]
# The lanes of TASKS, in the order a listing shows them. The epics have lanes of
# their own, in [epic.lanes].
#   inbox        new, and not sorted yet
#   backlog      to do, but not now
#   ready        can start
#   in-progress  being worked on
#   waiting      held up by something outside the work
#   done         finished
#   icebox       shelved: it may come back
#   bin          will not be done
# The names are yours, without a comma: furrow reads a lane by the keys that
# name it.
#
# To rename a lane, in this order:
#   1. Add the new name to ` + "`order`" + `, and to ` + "`terminal`" + ` if the old one is there.
#   2. Put the new name in place of the old one in every other key that has it:
#      ` + "`default`" + ` and ` + "`done`" + ` here, ` + "`lanes`" + ` in [next], ` + "`ignore_lanes`" + ` in [start]
#      and in [due], ` + "`watch_lanes`" + ` in [revisit], and ` + "`ignore_task_lanes`" + ` and
#      ` + "`dropped_task_lanes`" + ` in [epic].
#   3. Move its tasks:
#      furrow move -q 'lane:"<old>"' "<new>" --all-repos --yes
#   4. Take the old name out of ` + "`terminal`" + ` and ` + "`order`" + `, and run ` + "`furrow lint`" + `.
# Step 2 comes before step 3 for the done lane. While ` + "`done`" + ` still has the old
# name, a finished task that leaves that lane is reopened, and the time it was
# closed is lost. Archived tasks are in the done lane too, and step 3 does not
# reach them. So before you rename that lane, bring them back to the board:
#      furrow ls --archived --all-repos --ndjson | jq -r .id | xargs -r furrow unarchive
# and after step 4, archive again the ones that are old enough ([archive]):
#      furrow archive --all-repos --yes
order = ["inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox", "bin"]
# Where ` + "`furrow add`" + ` puts a task when --lane is left out.
default = "inbox"
# Where ` + "`furrow done`" + ` puts a task; "done" when left out. No other lane
# closes one, and while this one is not in ` + "`order`" + `, no task is closed or
# archived.
done = "done"
# The lanes ` + "`furrow next`" + ` never hands a task out of: the done lane, and the
# parked ones. A parked task is still open.
terminal = ["done", "icebox", "waiting", "bin"]

[next]
# The lanes ` + "`furrow next`" + ` takes tasks from. It hands one out once its deps are
# done and its start date, if it has one, has come. Which epics it keeps to is
# in ` + "`furrow next --help`" + `.
lanes = ["ready", "in-progress"]

[start]
# The task lanes where a start date says NOTHING: one still ahead does not keep
# a task out of ` + "`furrow next`" + `, and one that has passed raises no ` + "`furrow lint`" + `
# finding and no ` + "`furrow brief`" + ` entry. "in-progress" is here because work begun
# early goes on, and the other two because nobody is to begin a task from there.
# The done lane is always one of them. [due].timezone says when the day begins.
ignore_lanes = ["in-progress", "icebox", "bin"]

[due]
# The task lanes where a due date says NOTHING: no ` + "`furrow lint`" + ` finding and no
# ` + "`furrow brief`" + ` entry. The done lane is always one of them. "waiting" is left
# out on purpose: a task held up by somebody else still has its deadline.
ignore_lanes = ["icebox", "bin"]
# The calendar of this board, an IANA zone name. A date is a day in this zone,
# whichever machine writes or reads it: ` + "`--due 2026-08-04`" + ` is the end of that
# day here. Unset, it is a day in the zone of the machine that runs the command,
# so a CI runner in UTC can take it for another day. That is why a repeating
# task needs this key, and ` + "`furrow lint`" + ` reports an error (repeat-no-timezone)
# without it. "Local" is no answer: it names the machine again.
# Start dates, due dates and repeats are shown in this zone, and the times a
# task was created, updated and closed in the reader's own.
# A new value changes no task, but its dates are read in the new zone from then
# on. ` + "`furrow config set due.timezone <zone>`" + ` lists the repeating tasks whose
# dates that moves.
# ` + "`furrow init`" + ` sets it below to the zone of the machine it runs on, if it can
# tell the zone's name. Change it if the board keeps another calendar.
# timezone = "Asia/Tokyo"

[revisit]
# ` + "`furrow revisit`" + ` lists the tasks to look at again. An open one is stale after
# this many days without an update. 0 turns stale off, and no other signal.
stale_days = 30
# The parked lanes (in [lanes].terminal, and not the done lane) that revisit
# watches too, for a wait that may be over. It lists a task there when all its
# deps are done (dep-done), and when it is stale. Stale stays quiet while a start
# or due date that counts in that lane is still ahead, or while the task waits
# for a dep that revisit reads. If the wait goes on, say so with
# ` + "`furrow note <id> \"still waiting\"`" + `: that is an update, so stale is quiet for
# stale_days more. ` + "`furrow lint`" + ` reads the same lanes for reconcile-gap.
# Unset: no parked lane is watched.
watch_lanes = ["waiting"]

[epic]
# How many epics in the active lane may use the same repo. ` + "`furrow epic move`" + `
# refuses the move that would pass it. A write to a task is never refused: it
# prints a note, and ` + "`furrow lint`" + ` warns (epic-multi-active). 0 = no limit.
# Raise it to work on more epics of one repo at a time. furrow does not look at
# the files they change, so whether two of them touch the same ones is yours to
# watch. While two active epics use a repo, ` + "`furrow add`" + ` without -e picks
# neither, and the task is in no epic.
# A task with no repo is not counted. Where ` + "`furrow add`" + ` gives a task none (see
# default_repo at the top), the limit never applies.
max_active_per_repo = 2

# The next two keys name lanes of TASKS, from [lanes].order. The lanes of epics
# are in [epic.lanes], below.
#
# An epic uses the repos of its tasks, except the tasks in the done lane, in
# these lanes and in dropped_task_lanes. So it stops counting against the limit
# of a repo once its work there is finished, shelved or dropped. "waiting" is
# left out on purpose: a waiting task is work in progress.
ignore_task_lanes = ["icebox"]
# The task lanes for what will not be done. An epic leaves these tasks out of
# its progress (N/M), and is all done once the others are. Parked lanes only: in
# [lanes].terminal, and not the done lane. "icebox" is left out on purpose: a
# shelved task may come back, so its epic is not finished.
dropped_task_lanes = ["bin"]

[epic.lanes]
# The lanes of EPICS. Their names (without a comma), their number and their
# order are yours: furrow reads only the five roles that the keys below give to
# a lane.
#   default   where ` + "`furrow epic add`" + ` puts a new epic
#   active    the epics being worked on. ` + "`furrow next`" + ` keeps to their tasks
#   standing  the permanent epics (an inbox, a parking lot), which nothing
#             reports as finished or stuck. "" = this board has none
#   done      where ` + "`furrow epic done`" + ` puts an epic. Always a closed lane
#   closed    the lanes of the epics that are over, finished or given up: as
#             many as you like
# default, active and standing are three different lanes, and none is closed. A
# lane may have no role, as "shortlist" here: an epic in it is open, and nothing
# more. One mistake makes furrow read none of this table: it goes by its own
# defaults, and refuses to add or move an epic until you correct the key that
# ` + "`furrow lint`" + ` names.
#
# To rename a lane, in this order (steps 2 and 3 are the other way round from
# those of a task lane):
#   1. Add the new name to ` + "`order`" + `, and to ` + "`closed`" + ` if the old one is there.
#   2. Move its epics. ` + "`furrow epic ls --lane <old> --all-repos`" + ` lists them:
#      furrow epic move <id>... <new>
#   3. Put the new name in place of the old one in ` + "`default`" + `, ` + "`active`" + `,
#      ` + "`standing`" + ` or ` + "`done`" + `.
#   4. Take the old name out of ` + "`closed`" + ` and ` + "`order`" + `, and run ` + "`furrow lint`" + `.
# Step 2 comes before step 3 for the active lane. A move into the lane that
# ` + "`active`" + ` names is held to max_active_per_repo, and can be refused.
order = ["active", "shortlist", "someday", "standing", "achieved", "dropped"]
default = "someday"
active = "active"
standing = "standing"
done = "achieved"
closed = ["achieved", "dropped"]

[archive]
# ` + "`furrow archive`" + ` moves the tasks closed more than this many days ago to
# .furrow/archive/ (--older-than gives one run another number).
older_than_days = 30

[lint]
# Warn (archive-backlog) when at least this many tasks are ready for
# ` + "`furrow archive`" + `. 0 = never. Unset: 0.
# archive_done = 0
# Warn (stale-inbox) about an open task that has been in the default lane this
# many days without an update. 0 = never. Unset: 0.
# stale_inbox_days = 0
# Report an error (epic-required) for an open task in no epic, once the board
# has an epic. Unset: false. furrow itself needs no epic: ` + "`furrow next`" + ` hands
# such a task out beside those of the active epics.
# epic_required = false
# Codes ` + "`furrow lint`" + ` leaves out on every run. A left-out error does not count
# in the exit code either. For one run there are --code, --exclude-code and
# --severity.
# ignore_codes = ["reconcile-gap", "epic-no-active"]

# The level of one code on this board, "error" or "warn". The finding is still
# shown, but only an error makes ` + "`furrow lint`" + ` exit 1. due-overdue is a warning,
# because a date passes without any write. Make it an error where a scheduled CI
# run should fail on it.
# [lint.severity]
# due-overdue = "error"

[priority]
# The step between the priorities of two tasks in a lane. The gaps let a task
# move between two others without a write to them.
step = 10
# The priority of the first task in a lane.
default = 100

[ids]
# An id is a prefix and ` + "`width`" + ` random characters, such as t-k3m9p. It is never
# reused, and because it is random, two writers can add tasks at the same time.
# A prefix has letters, digits and dashes, and starts with a letter or a digit.
prefix = "t-"
width = 5
# The prefix of an epic's id. It must differ from the prefix of a task's.
epic_prefix = "e-"

# Items of your own on a task or an epic, such as the weather. A key works once
# it has a table here, so a typo is refused:
#      furrow config set meta.weather.type string
#      furrow set <id> --meta weather=rain
# ` + "`type`" + ` is string, number, boolean, array or object; unset, string. Every type
# but string is written as JSON:
#      furrow set <id> --meta 'paths=["internal/app","docs"]'
# ` + "`description`" + ` says what the key holds, for whoever reads the board. furrow
# checks the type and reads nothing else into a value: no query and no order.
# Read it with jq:
#      furrow ls --json | jq '.[] | select(.meta.weather == "rain")'
# To rename a key, define the new name, move the values (--rm-meta <old> and
# --meta <new>=<value> in one ` + "`furrow set`" + `), then delete the old table here.
# ` + "`furrow lint`" + ` names a key that is still in use and no longer defined.
# [meta.weather]
# type = "string"
# description = "the weather that day, one word"
`
