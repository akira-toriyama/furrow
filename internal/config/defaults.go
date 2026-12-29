// Package config loads .furrow/config.toml — the one human-edited file in the
// store. Ordinary commands only read it; the ONE writer is `furrow config set`,
// which is strict where reads are lenient. Reads follow a clamp-don't-reject
// policy: unknown keys are ignored and
// out-of-range values fall back to a safe default — each WITH a warning, so a
// typo can never break the tool and never hides either. `furrow lint` surfaces
// the warnings (there is no `furrow validate` command — the name this comment
// used to claim).
package config

import (
	"regexp"
	"slices"
	"time"
)

// Defaults mirror config.toml's shipped template, except [revisit].watch_lanes,
// which has none (Config.RevisitWatchLanes). Editing the template changes a
// user's config; editing these changes the fallback when a key is absent or
// invalid. A default lane the board does not have is dropped without a word: the
// file never named it.
var (
	defaultLanes    = []string{"inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox", "bin"}
	defaultLane     = "inbox" // lane assigned by `furrow add`
	defaultDoneLane = "done"  // lane `furrow done` moves a task into
	// defaultTerminal lanes are excluded from `furrow next`. "waiting" is the GTD
	// Waiting-For lane (delegated / blocked on someone else): parked like icebox
	// and bin, not finished — so it never stamps `closed` and is never archived.
	defaultTerminal = []string{"done", "icebox", "waiting", "bin"}

	// defaultDueIgnoreLanes are the lanes where a due date raises no due-today /
	// due-overdue finding, ON TOP of the done lane (which is skipped structurally
	// — a closed task's promise is settled): the shelved and the dropped.
	// `waiting` is terminal too, but a task parked on somebody else still has its
	// deadline, so skipping the terminal class as a whole would silence it.
	defaultDueIgnoreLanes = []string{"icebox", "bin"}

	// defaultStartIgnoreLanes are the lanes where a start date is not read, on top
	// of the done lane: work already begun, and the parked lanes nobody is to
	// begin from.
	defaultStartIgnoreLanes = []string{"in-progress", "icebox", "bin"}

	// defaultEpicMaxActivePerRepo is how many epics of the active lane may use one
	// repo on a board that does not say. The template writes the same number, so a
	// board from before the key and a new one agree.
	defaultEpicMaxActivePerRepo = 2

	// defaultEpicIgnoreTaskLanes are the lanes whose tasks take no repo slot for
	// their epic, ON TOP of the done lane and the dropped ones: the shelved.
	// `waiting` is absent on purpose: a waiting task is work in progress, and
	// its repo is still in use.
	defaultEpicIgnoreTaskLanes = []string{"icebox"}

	// defaultEpicDroppedTaskLanes are the lanes whose tasks an epic does not
	// count. `icebox` is absent on purpose: a shelved task may come back, so the
	// epic holding it is not finished.
	defaultEpicDroppedTaskLanes = []string{"bin"}

	// defaultNextLanes is the "actionable now" set `furrow next` considers (in
	// addition to the deps-satisfied check). Intake/planning lanes are excluded
	// so next stays focused on what's ready to work. Falls back to all
	// non-terminal lanes for a custom lane scheme that has neither of these.
	defaultNextLanes = []string{"ready", "in-progress"}

	defaultPriorityStep    = 10
	defaultPriorityDefault = 100

	// MaxPriority is the largest [priority].step and [priority].default a board
	// may set. It is core.PriorityMax, spelled again because this package
	// imports nothing of furrow's; a test in internal/app holds the two equal.
	MaxPriority = 1_000_000_000

	defaultIDPrefix = "t-"
	defaultIDWidth  = 5 // number of random suffix chars in a new id (e.g. t-k3m9p)
	// defaultEpicIDPrefix is the [ids].epic_prefix: epics get their OWN prefix so
	// an id names its entity kind on sight (e-k3m9 is an epic, t-k3m9p is work).
	// That is what lets epics share the task bodies/ directory — and therefore
	// `furrow edit`, `furrow sync --include-body`, the bodies/*.md union-merge rule, and the
	// orphan-body lint — instead of duplicating all four for a second dir.
	defaultEpicIDPrefix = "e-"

	defaultArchiveOlderThanDays = 30

	// defaultRevisitStaleDays is how long a task may go without an update before
	// `furrow revisit` flags it stale. A config stale_days of 0 disables the
	// stale signal (the other revisit signals still fire).
	defaultRevisitStaleDays = 30
)

// Config is the effective, validated configuration the rest of furrow reads.
// Construct it only via Load (or Default); never hand-build one, so the
// invariants (DefaultLane is in Lanes, etc.) always hold.
type Config struct {
	Lanes       []string
	DefaultLane string
	DoneLane    string
	Terminal    map[string]bool // membership set built from the terminal lane list
	NextLanes   []string        // lanes `furrow next` considers (besides deps-done)

	// DoneLaneMissing is the lanes.done when lanes.order does not have it, ""
	// otherwise. When the file names no lane there and it is the default
	// "done", DoneLaneUnnamed says how: "unset", "empty" or "of the wrong
	// type", the words a message puts after "lanes.done is"; "" when the file
	// names it. DoneLane is then another lane of the board, a stand-in for
	// reads: a write that closes or archives a task must refuse, or the task
	// lands in that lane (the init template's last lane is bin), or that lane's
	// tasks leave as done ones.
	DoneLaneMissing string
	DoneLaneUnnamed string

	// EpicLanes is [epic.lanes]. EpicLanesBroken names the keys (dotted) of a
	// table that could not be read; EpicLanes is then the defaults and NOT what
	// the board declared. Reads carry on with them, and a command that writes an
	// epic's lane must refuse: the lane name it would store is one the repaired
	// table may not have.
	EpicLanes       EpicLanes
	EpicLanesBroken []string

	// Errors are the warnings of LoadBytes that lint reports as errors, each
	// exactly as it is among them: a lane that has no done lane behind it
	// (DoneLaneMissing), or a lane name that a lane argument cannot spell.
	Errors []string

	// EpicMaxActivePerRepo is the [epic].max_active_per_repo: how many epics of
	// the active lane may use one repo. 0 = no limit.
	EpicMaxActivePerRepo int

	// EpicIgnoreTaskLanes are the [epic].ignore_task_lanes: the lanes whose TASKS
	// take no repo slot for their epic (core.EpicRepos.Slot). The done lane and
	// EpicDroppedTaskLanes are passed over on top of these.
	EpicIgnoreTaskLanes map[string]bool

	// EpicDroppedTaskLanes are the [epic].dropped_task_lanes: the parked lanes
	// (terminal, not the done lane) whose TASKS will not be done. They are out of
	// their epic's progress and of its all-done and stuck tests, and take no repo
	// slot. Empty = every member counts.
	EpicDroppedTaskLanes map[string]bool

	// DueIgnoreLanes are the [due].ignore_lanes: lanes where a due date raises no
	// lint finding and no brief section entry (the done lane is skipped on top of
	// these, structurally). Empty = signal in every lane but done.
	DueIgnoreLanes map[string]bool

	// StartIgnoreLanes are the [start].ignore_lanes: lanes where a start date
	// neither keeps a task out of `next` while it is ahead nor raises start-passed
	// once it has come (the done lane is skipped on top of these, structurally).
	// Empty = the date counts in every lane but done.
	StartIgnoreLanes map[string]bool

	// DueTimezone is the [due].timezone: the calendar a wall-clock `--due` or
	// `--start` spelling is read in and the "today" boundary is drawn at. nil = unset,
	// which keeps the process zone (time.Local).
	//
	// It is declared on the BOARD, not derived from the process, for the reason
	// `default_repo = "auto"` is refused: config.toml is committed and shared, so
	// a process-derived value means a different thing in every checkout — and CI
	// closes tasks through the identical write path on a UTC runner, which made
	// `--due 2026-08-04` bind 23:59:59Z there and 23:59:59+09:00 on the operator's
	// machine. One board, one calendar.
	DueTimezone *time.Location
	// DueTimezoneName is the IANA name exactly as written ("" = unset). Kept
	// beside the location because a *time.Location renders as its own name, not
	// the spelling the operator committed.
	DueTimezoneName string

	PriorityStep    int
	PriorityDefault int

	IDPrefix     string
	EpicIDPrefix string
	IDWidth      int

	ArchiveOlderThanDays int

	RevisitStaleDays int // days without update before `revisit` flags stale; 0 disables

	// RevisitWatchLanes are the [revisit].watch_lanes: parked lanes (terminal,
	// not the done lane) whose tasks revisit keeps watching for the two signals
	// that say a wait may be over — stale and dep-done — and that lint's
	// reconcile-gap keeps reading with them. Empty (the default) = every
	// terminal lane is out of revisit's sight, which is what every board had
	// before the key existed.
	//
	// It is a list of lanes, not a rule about the lane named "waiting": furrow
	// never binds a lane name to a meaning, and a board that parks into both a
	// waiting-for lane and a deep freeze wants the first watched and the second
	// left alone.
	RevisitWatchLanes map[string]bool

	// LintArchiveDone is the [lint].archive_done nudge threshold: `furrow lint`
	// warns when at least this many done tasks are older than ArchiveOlderThanDays
	// and ready to archive. 0 (default) disables the nudge.
	LintArchiveDone int

	// LintIgnoreCodes are the [lint].ignore_codes: lint codes suppressed on every
	// `furrow lint`. Trimmed + deduped, stored verbatim (config is core-free and
	// cannot know the code vocabulary); an entry naming no real code is a no-op the
	// app-layer lint warns about (clamp-don't-reject). Empty = suppress nothing.
	LintIgnoreCodes []string

	// LintStaleInboxDays is the [lint].stale_inbox_days: when > 0, `furrow
	// lint` warns `stale-inbox` on every open task that has sat in the DEFAULT
	// (intake) lane without an update for at least this many days — the
	// inbox-zero pressure: intake is for triage, not storage (backlog is where
	// waiting is fine). Distinct from [revisit].stale_days, which is
	// lane-blind, longer, and a revisit signal rather than a lint finding.
	// 0 (the default) keeps the check off.
	LintStaleInboxDays int

	// LintEpicRequired is the [lint].epic_required switch: when true, `furrow
	// lint` errors `epic-required` on every open task filed under no epic, once
	// the board has an epic. Off by default: an unfiled task is a state furrow
	// itself handles (next hands it out beside the active epic's), so requiring
	// an epic is a board's choice, never an integrity rule.
	LintEpicRequired bool

	// LintSeverity is the [lint.severity] table: lint code -> "error" | "warn",
	// the board's own override of a code's shipped level. It exists for the code
	// whose DEFAULT level fits one operation and not another — due-overdue ships
	// as a warn, and a board whose scheduled CI run should go red on a passed
	// date promotes it to error in one committed line (severity keeps a demoted
	// finding VISIBLE; ignore_codes erases it). Levels are validated on load (error |
	// warn — anything else clamps away with a warning, which is what lets `config
	// set` refuse a typo'd level before writing it); whether the code names a
	// real check is core's vocabulary, so app.Lint warns about a dead entry
	// exactly as it does for ignore_codes. The filter still drives the exit code,
	// so demoting the last error makes `furrow lint` exit 0. Empty (default) =
	// every code keeps its shipped level.
	LintSeverity map[string]string

	// Mode is the board's MODE axis: ModeShared (a git remote and co-writers) or
	// ModeStandalone (one machine, no remote). It changes USER-FACING GUIDANCE
	// and one behavior — never the schema gate or the on-disk format:
	// `furrow upgrade` drops the shared-board flag-day / pinned-CI checklist and
	// the `furrow sync` publish line that misdirect a standalone operator (the
	// write-block error itself is CI-agnostic for every board; it just points at
	// `furrow upgrade`), and the behavior is `furrow sync` on a branch that
	// tracks no upstream: a standalone board's commits the board there and
	// exits 0, a shared board's is sync-no-upstream (t-jetx — the same
	// `furrow sync --include-body <id>` now serves both modes, where a
	// standalone board's bodies were committed by hand). Absent = defaultMode.
	// Declared in config.toml (not meta.json), so it needs no schema bump.
	// Orthogonal to the LAYOUT axis
	// (central / repo-local), which is not configured at all — it is derived from
	// how discovery reached the board.
	Mode string

	// DefaultRepo is the board's own repo scope, declared in its committed
	// config.toml: the owner/repo `add` attaches and reads filter by when
	// DISCOVERY supplied none — a local `.furrow` (the board's own checkout) or
	// FURROW_DIR. A pointer's or a user-config `[[board]]`'s repo is nearer and
	// wins; this is the fallback that stops the same board from showing a
	// different view depending on which directory reached it. Stored verbatim
	// (empty = undeclared); app.applyBoardScope decides whether it is usable.
	DefaultRepo string

	// MetaKeys is the [meta.<key>] tables: the keys a task or an epic may hold
	// in its meta, each with the JSON type of its value. A write of a key not
	// here, or of a value of another type, is refused; furrow reads nothing
	// else into a value. nil (default) = none, so every --meta is refused.
	MetaKeys map[string]MetaKey

	idPattern     *regexp.Regexp  // compiled from IDPrefix, cached
	epicIDPattern *regexp.Regexp  // compiled from EpicIDPrefix, cached
	nextSet       map[string]bool // membership set built from NextLanes
}

// Default returns the built-in configuration used when .furrow/config.toml is
// absent. It is what `furrow init` writes as a template, too.
func Default() *Config {
	c := &Config{
		Lanes:                append([]string(nil), defaultLanes...),
		DefaultLane:          defaultLane,
		DoneLane:             defaultDoneLane,
		Terminal:             setOf(defaultTerminal),
		EpicLanes:            defaultEpicLanes(),
		EpicMaxActivePerRepo: defaultEpicMaxActivePerRepo,
		PriorityStep:         defaultPriorityStep,
		PriorityDefault:      defaultPriorityDefault,
		IDPrefix:             defaultIDPrefix,
		EpicIDPrefix:         defaultEpicIDPrefix,
		IDWidth:              defaultIDWidth,
		ArchiveOlderThanDays: defaultArchiveOlderThanDays,
		RevisitStaleDays:     defaultRevisitStaleDays,
		Mode:                 defaultMode,
	}
	c.EpicIgnoreTaskLanes = laneSet(nil, defaultEpicIgnoreTaskLanes, c.Lanes, "", nil)
	c.StartIgnoreLanes = laneSet(nil, defaultStartIgnoreLanes, c.Lanes, "", nil)
	c.DueIgnoreLanes = laneSet(nil, defaultDueIgnoreLanes, c.Lanes, "", nil)
	c.EpicDroppedTaskLanes = defaultDroppedTaskLanes(c)
	c.NextLanes = fallbackNextLanes(c.Lanes, c.Terminal)
	c.compile()
	return c
}

// defaultDroppedTaskLanes is defaultEpicDroppedTaskLanes on c's lanes. An entry
// the board has no parked lane for is passed over without a warning: the file
// never named it.
func defaultDroppedTaskLanes(c *Config) map[string]bool {
	var unnamed []string
	return parkedLaneSet(defaultEpicDroppedTaskLanes, c, "", "", "", &unnamed)
}

// fallbackNextLanes falls back to every non-terminal lane when the board's lane
// scheme names none of defaultNextLanes: a custom scheme must not leave `next`
// permanently empty.
func fallbackNextLanes(lanes []string, terminal map[string]bool) []string {
	var out []string
	for _, l := range defaultNextLanes {
		if slices.Contains(lanes, l) {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		for _, l := range lanes {
			if !terminal[l] {
				out = append(out, l)
			}
		}
	}
	return out
}

// IsNextLane reports whether tasks in lane are considered by `furrow next`.
func (c *Config) IsNextLane(lane string) bool { return c.nextSet[lane] }

// LaneRank returns a lane's position in the order, or false if it is unknown.
func (c *Config) LaneRank(lane string) (int, bool) {
	for i, l := range c.Lanes {
		if l == lane {
			return i, true
		}
	}
	return 0, false
}

// IsLane reports whether lane is a configured lane.
func (c *Config) IsLane(lane string) bool {
	_, ok := c.LaneRank(lane)
	return ok
}

// IsTerminal reports whether tasks in lane are excluded from `next`.
func (c *Config) IsTerminal(lane string) bool { return c.Terminal[lane] }

// IsRevisitWatched reports whether lane is a parked lane revisit keeps
// watching ([revisit].watch_lanes) — terminal by construction (Load keeps the
// list to parked lanes).
func (c *Config) IsRevisitWatched(lane string) bool { return c.RevisitWatchLanes[lane] }

// IDPattern is the regexp a frozen id must match: the configured prefix
// followed by one or more lowercase base32 chars. It is intentionally permissive
// so legacy zero-padded numeric ids (t-0042) and new random ids (t-k3m9p) both
// validate.
func (c *Config) IDPattern() *regexp.Regexp { return c.idPattern }

// EpicIDPattern is IDPattern's twin for epic ids ([ids].epic_prefix + base32).
// Separate rather than one pattern over both prefixes: a task id that landed in
// an epic shard (or the reverse) is exactly the mix-up worth catching, and one
// permissive pattern would call it fine.
func (c *Config) EpicIDPattern() *regexp.Regexp { return c.epicIDPattern }

func (c *Config) compile() {
	c.idPattern = regexp.MustCompile("^" + regexp.QuoteMeta(c.IDPrefix) + `[0-9a-z]+$`)
	c.epicIDPattern = regexp.MustCompile("^" + regexp.QuoteMeta(c.EpicIDPrefix) + `[0-9a-z]+$`)
	c.nextSet = setOf(c.NextLanes)
}

func setOf(ss []string) map[string]bool {
	m := make(map[string]bool, len(ss))
	for _, s := range ss {
		m[s] = true
	}
	return m
}

// Board modes — the MODE axis: does this board have a remote and co-writers?
// A closed enum rather than the old `standalone` bool on purpose. A bool names
// only ONE pole, so the shared side was nameless, and a nameless axis grows
// synonyms: by 2026-09 the docs carried five spellings for "shared board" and
// none of them greppable together. Adding a third mode later is a member here,
// not another switch.
const (
	ModeShared     = "shared"     // a git remote and more than one writer (the default)
	ModeStandalone = "standalone" // one machine, its own git, no remote
)

// defaultMode is what a board declares by omission. Shared is the default
// because it is the setup every fleet-facing guarantee assumes (sync, the
// flag day, the SetLane-task footer).
const defaultMode = ModeShared

// Modes returns the mode vocabulary in declaration order — the machine source
// behind `furrow vocab modes` and the candidates list a rejected value shows.
func Modes() []string { return []string{ModeShared, ModeStandalone} }

// MetaKey is one key the board defines for a task's or an epic's meta: the
// JSON type of its value (one of MetaTypes) and, for whoever reads the board,
// what it holds ("" when the table says nothing).
type MetaKey struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

// MetaString is the type of a key whose table names none.
const MetaString = "string"

// MetaTypes is the vocabulary of a [meta.<key>] table's type: the JSON types
// but null (a key that is not there says that there is no value).
func MetaTypes() []string { return []string{MetaString, "number", "boolean", "array", "object"} }
