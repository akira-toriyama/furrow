package config

// Template is the canonical .furrow/config.toml shipped by `furrow init` and
// mirrored at the repo root as config.toml. Reads clamp: unknown keys and
// out-of-range values fall back to the defaults with a warning, so a typo can
// never break the tool. The ONE writer is `furrow config set` — a surgical,
// git-config-style edit that preserves every other byte and refuses what a
// read would clamp.
//
// Keep this in sync with the repo-root config.toml (a from-source reference).
const Template = `# furrow — board configuration (.furrow/config.toml).
# https://github.com/akira-toriyama/furrow
#
# Ordinary furrow commands only READ this file; the one writer is
# ` + "`furrow config set <key> <value>`" + `, which edits a single key surgically and
# preserves comments. Unknown keys and out-of-range values are clamped to safe
# defaults on read (a typo can't break the tool); ` + "`furrow lint`" + ` reports what it clamped, unknown keys with their line.
#
# Two top-level keys (bare — TOML requires them ABOVE the [sections]):
#
# The board's MODE: "shared" (a git remote and co-writers — the default) or
# "standalone" (one machine, its own git, no remote, no ` + "`furrow sync`" + `, no CI).
# It changes only wording (` + "`furrow upgrade`" + ` drops the shared-board flag-day
# checklist) — never behavior, the schema gate, or an on-disk byte. The OTHER
# axis, layout (central / repo-local), is not configured: it follows from how
# discovery reached this board. ` + "`furrow board`" + ` prints both.
# mode = "shared"
#
# The repo this board is FOR. ` + "`furrow add`" + ` attaches it and reads filter by it
# whenever discovery supplied no scope of its own — i.e. from inside the board's
# own directory tree, or under FURROW_DIR. A pointer's default_repo and a
# user-level [[board]]'s repo are nearer and still win. A literal "owner/repo"
# only: this file is committed and shared, so "auto" is refused (a derived repo
# would differ per checkout, which is the cwd-dependence this key removes).
# default_repo = "owner/repo"

[lanes]
# The lanes AND their top->bottom sort rank. Mirrors GitHub Projects #5.
# Editing this list is how you rename or reorder lanes. A task whose lane
# is not in this list sorts last and is flagged by ` + "`furrow lint`" + `.
# "waiting" is the GTD Waiting-For lane (delegated / blocked on someone else).
order = ["inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox"]
# Lane assigned by ` + "`furrow add`" + ` when --lane is omitted.
default = "inbox"
# Lane ` + "`furrow done`" + ` moves a task into (and where Closed is stamped).
done = "done"
# Lanes whose tasks are NOT actionable for ` + "`furrow next`" + ` (done, parked,
# and waiting-for — the last two are parked, so they never stamp Closed).
terminal = ["done", "icebox", "waiting"]

[epic]
# How many epics of the active lane may use one repo at a time. A move into that
# lane is refused when it would exceed this. A write to a task never is: it says
# so on stderr, and ` + "`furrow lint`" + ` warns epic-multi-active. 0 = no limit.
max_active_per_repo = 2
# The task lanes (from [lanes].order) whose tasks do not make an epic USE
# their repos. An epic's repos are written nowhere: it uses the repos of its
# tasks, those in the done lane, in THESE lanes and in dropped_task_lanes left
# out. So an epic stops counting against a repo's limit once its work there is
# finished, shelved or dropped.
# "waiting" is left out on purpose: a waiting task is work in progress. Unset:
# icebox.
# ignore_task_lanes = ["icebox"]
# The task lanes that hold what will not be done. An epic does not count these
# tasks: they are out of its progress (N/M), and it is all done once the others
# are. Parked lanes only: listed in [lanes].terminal, and not the done lane.
# "icebox" is left out on purpose: a shelved task may come back, so an epic
# that holds one is not all done. Unset: bin, on a board that has it parked.
# dropped_task_lanes = ["bin"]

[epic.lanes]
# The lanes of EPICS, a set of their own: the names, their number and their
# order are yours. furrow reads only the ROLES the keys below give them, never
# a name. ` + "`furrow board`" + ` prints both. A lane with no role is fine ("shortlist"
# here): it is open, and nothing more.
# One mistake (a role whose lane is not in order, one lane in two open roles, a
# closed lane in an open role, a value of the wrong type) makes a read ignore
# this whole table and use these defaults; ` + "`furrow lint`" + ` names the key.
# The order a listing shows them in.
order = ["active", "shortlist", "someday", "standing", "achieved", "dropped"]
# Where a new epic goes.
default = "someday"
# The epics being worked.
active = "active"
# The permanent epics (an inbox, a parking lot). Optional: "" means the board
# has no such lane.
standing = "standing"
# Where a finished epic goes. Always a closed lane, listed below or not.
done = "achieved"
# The closed lanes, as many as you like. default, active and standing are three
# different lanes, and none of them is closed.
closed = ["achieved", "dropped"]

[next]
# Lanes ` + "`furrow next`" + ` considers "ready to work" (besides the deps-done
# check). Intake/planning lanes are excluded so next stays focused. Set to all
# non-terminal lanes if you want next to show everything actionable.
lanes = ["ready", "in-progress"]

[priority]
# Sparse integer step so reordering edits one field instead of renumbering.
step = 10
default = 100

[ids]
# Random id format: prefix + a random Crockford-base32 suffix (e.g. t-k3m9p).
# Ids are frozen (never reused); randomness avoids collisions when several
# operators add tasks concurrently. width = number of random suffix chars.
prefix = "t-"
width = 5 # t-k3m9p
# Epics get their OWN prefix so an id names its entity kind on sight
# (e.g. e-k3m9p). Letters, digits and dashes, starting with a letter or digit
# (a prefix is a filename stem). Must differ from prefix (furrow falls back to
# a prefix that does differ if not).
epic_prefix = "e-"

[archive]
# Default window for ` + "`furrow archive --older-than`" + ` (days; done tasks only).
older_than_days = 30

[lint]
# ` + "`furrow lint`" + ` warns when at least this many done tasks are older than
# [archive].older_than_days and ready to archive — a nudge to run ` + "`furrow archive`" + `.
# 0 (the default) disables the nudge.
# archive_done = 0
# Lint codes to suppress on every run (a permanently-dead check that keeps firing).
# An entry naming no real code only warns on read. Filtering drives the
# exit code, so ignoring the last error makes lint exit 0. CLI twins: ` + "`--code`" + ` /
# ` + "`--exclude-code`" + ` / ` + "`--severity error`" + ` (those reject an unknown code with exit 2).
# ignore_codes = ["reconcile-gap", "epic-no-active"]
# When > 0, ` + "`furrow lint`" + ` warns ` + "`stale-inbox`" + ` on every open task sitting in the
# default (intake) lane for at least this many days without an update — the
# inbox-zero pressure (intake is for triage; backlog is where waiting is fine).
# Shorter and lane-bound, unlike [revisit].stale_days. 0 (the default) = off.
# stale_inbox_days = 0
# When true, ` + "`furrow lint`" + ` errors ` + "`epic-required`" + ` on every open task filed under
# no epic, once the board has an epic. Off by default: furrow itself works with
# an unfiled task (` + "`next`" + ` hands it out beside the active epic's), so requiring
# an epic is this board's choice.
# epic_required = false

# [lint.severity] re-levels one code for THIS board: code = "error" | "warn".
# For the code whose shipped level fits one operation and not another —
# ` + "`due-overdue`" + ` is a warn because a date passes with no write, so a board whose
# scheduled CI run should go red on it promotes it to an error in one committed
# line; demoting an error works the same way. Unlike ignore_codes the
# finding stays VISIBLE — only its level (and with it lint's exit code and the
# sync ride-along's error count) changes. A level other than error/warn is
# clamped away with a warning; a code naming no real check warns via ` + "`furrow lint`" + `.
# [lint.severity]
# due-overdue = "error"

[due]
# Lanes where a due date raises NOTHING — no lint finding, no ` + "`furrow brief`" + `
# section entry. The done lane is always exempt on top of this (a closed task's
# promise is settled). Terminal lanes are deliberately NOT exempt as a class:
# "waiting" is terminal here, and a task parked on somebody else still has its
# deadline.
# ignore_lanes = ["icebox"]

# The calendar this board keeps. An IANA zone name; unset means the zone of
# whatever process runs the command. Declared here because config.toml is
# committed and shared: a bare --due date binds the END of that day, and "that
# day" has to mean one thing whether the operator's machine or a UTC CI runner
# writes it. A name that will not load falls back to the process zone with a
# warning that furrow lint surfaces, and so does "Local" — it names the running
# machine, which is the absence of a calendar, not one. A board that carries a REPEATING
# task needs one (on every mode — the mode changes wording only): its series is expanded, and the day a close settles is
# chosen, in the zone of whichever machine closes it, so a UTC CI runner lands
# a weekly/monthly occurrence a day off for anyone bound in another zone —
# furrow lint errors repeat-no-timezone until the calendar is declared. It is
# also the zone every calendar-bound value is PRINTED in — a due, a repeat
# anchor — so a row carries the date the board promised wherever it is read;
# event stamps (created/updated/closed) stay in the reader's own zone.
# Declaring or changing it rewrites no task: the stored instants are read in
# the new zone, and furrow config set lists the series whose dates that moves,
# as the calendar it replaces read them. On a board that declared none that is
# the zone of the machine running the command, so a series bound from a machine
# in another zone is not among them.
# timezone = "Asia/Tokyo"

[start]
# Lanes where a start date says NOTHING: one still ahead does not keep a task out
# of ` + "`furrow next`" + `, and one that has passed raises no lint finding and no
# ` + "`furrow brief`" + ` entry.
# "in-progress" is here because work begun early goes on; the parked lanes,
# because nobody is to begin a task from one. The done lane is always exempt on
# top of this. The date itself is read in [due].timezone, the board's calendar.
# ignore_lanes = ["in-progress", "icebox", "bin"]

[revisit]
# Days a task may go without an update before ` + "`furrow revisit`" + ` flags it
# stale. 0 disables the stale signal (the other revisit signals still fire).
stale_days = 30

# Parked lanes (terminal, not the done lane) revisit keeps watching; unset, it
# skips every terminal lane. A task in a lane named here raises the two signals
# that say its wait may be over: dep-done when a dependency closes, and stale
# once nobody has touched it for stale_days — unless the wait has a clock of
# its own (a start or a due still ahead in a lane [start] or [due] reads, or a
# dependency revisit still reads). Answer a stale one with
# ` + "`furrow note <id> \"still waiting\"`" + `: it advances ` + "`updated`" + `, so stale stays
# off until the next window and the body keeps the record. ` + "`furrow lint`" + `'s
# reconcile-gap reads the same lanes.
# watch_lanes = ["waiting"]
`
