package app

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
)

// BoardInfo is the machine-readable snapshot `furrow board` prints: where writes
// land (Store), how the board was discovered (Source), which of the two board
// axes it sits on (Mode / Layout), what scope filters reads
// (ScopeRepo/AutoFilter), and the full lane vocabulary — so an agent learns the
// lanes and the effective scope in one call, without provoking an error (the old
// only-way-to-discover-lanes was to fail a `move` on purpose). Every field is a
// copy or scalar, so a caller can never mutate the live config through it.
//
// The two axes are independent, and both are reported because neither can be
// inferred from the other or from Git.State: Mode is what the board's committed
// config.toml declares, Layout is which discovery arm this invocation came in
// through. Reading the mode off the git state is the trap this pair exists to
// close — `ok` is evidence a board is shared, never proof of the converse (a
// detached CI checkout, an untracked branch, and a board with no commits yet all
// report no-upstream on a fully shared board).
//
// Mode is board-INTRINSIC; Layout is not, and that asymmetry is deliberate —
// see layoutOf.
//
// The scalars up front are the RESOLUTION — what this invocation's cwd
// resolved to. The embedded BoardVocab and SchemaTriple are board-INTRINSIC and
// shared with BoardEntry (`furrow doctor`'s boards), so the two views agree on
// key names structurally (the embed keeps the flat JSON shape byte-compatible
// with what this command has always printed).
type BoardInfo struct {
	Store      string `json:"store"`       // absolute .furrow path (where writes land, unless CopyOf says they are refused)
	CopyOf     string `json:"copy_of"`     // the configured board Store is a git worktree's copy of ("" = not a copy; see Board)
	Source     string `json:"source"`      // env|local|pointer|user-config
	Mode       string `json:"mode"`        // shared|standalone — the board's own config.toml
	Layout     string `json:"layout"`      // central|repo-local — how THIS invocation reached the board (see layoutOf)
	ScopeRepo  string `json:"scope_repo"`  // board-scope repo ("" = whole board)
	AutoFilter bool   `json:"auto_filter"` // reads auto-filter by scope_repo (meaningful only when set)
	AutoCommit bool   `json:"autocommit"`  // git-commit .furrow/ after each mutating command (user-config [[board]] opt-in)
	BoardVocab
	SchemaTriple
	Git BoardGit `json:"git"` // the board repo's local git state (never an error — see BoardGit)
}

// BoardGit is "when did this board last change, and is anything uncommitted" —
// the safe-to-write check before a spot edit on a board several sessions share.
// It answers from LOCAL knowledge only (no fetch), like doctor's probe.
//
// State is the SAME closed vocabulary doctor uses (ok / not-a-repo /
// no-upstream / unavailable), and that is load-bearing rather than tidy:
// `furrow board` is contractually the command that NEVER fails — the last one
// that still answers when board and binary disagree, which is what makes it a
// CI pre-flight. Adding a git call could have broken that, so every way the
// probe can go wrong folds into a state instead:
//
//	ok            HEAD read (and compared to an upstream when there is one)
//	not-a-repo    the board is not in git at all — legitimate, but it forfeits history
//	no-upstream   a repo with no tracking ref: LastCommit still fills in
//	unavailable   the probe itself failed (no git binary, or git errored)
//
// no-upstream, NOT not-a-repo, is what a standalone board reports: standalone
// means git-with-no-remote, so the board is in git and simply has nothing to
// compare against. Read the mode from BoardInfo.Mode, never from this field.
//
// LastCommit is what a standalone board actually needs: with no upstream there
// is nothing for ahead/behind to compare against, so the commit TIME is the only
// signal that another session has written since you read.
type BoardGit struct {
	State      string     `json:"state"`                 // ok|not-a-repo|no-upstream|unavailable
	Commit     string     `json:"commit,omitempty"`      // HEAD's full sha ("" when there are no commits yet)
	CommitTime *time.Time `json:"commit_time,omitempty"` // HEAD's committer time, UTC
	Subject    string     `json:"subject,omitempty"`     // HEAD's message subject
	Dirty      bool       `json:"dirty"`                 // a file of the store is in no commit as it is now (storeDirty)
	Ahead      int        `json:"ahead"`                 // commits not pushed (0 unless state == ok)
	Behind     int        `json:"behind"`                // commits not pulled, as of the last fetch
}

// BoardVocab is the board-intrinsic vocabulary — everything a front-end needs
// to render a board that does NOT depend on where furrow was invoked. Embedded
// by both introspection views (`board`'s BoardInfo, `doctor`'s BoardEntry) so
// the key names are shared structurally and cannot drift.
type BoardVocab struct {
	Lanes       []string `json:"lanes"`        // the closed lane vocabulary, in order
	NextLanes   []string `json:"next_lanes"`   // lanes `furrow next` considers
	DefaultLane string   `json:"default_lane"` // lane `add` assigns
	DoneLane    string   `json:"done_lane"`    // lane `done` moves into
	Terminal    []string `json:"terminal"`     // lanes excluded from `next`, in lane order
	// StartIgnoreLanes and DueIgnoreLanes are the lanes where that date says
	// nothing, in lane order: the config key's, plus the done lane, which every
	// read adds to it (startSkipLanes, dueSkipLanes). A front-end had to infer
	// them from rows whose start was ahead and yet actionable, and guessed wrong
	// in a lane with no such row (t-yp8r).
	StartIgnoreLanes []string `json:"start_ignore_lanes"`
	DueIgnoreLanes   []string `json:"due_ignore_lanes"`
	// The shape of the ids the board draws ([ids]): a prefix, then IDWidth random
	// characters, for a task and an epic alike. An id drawn before the board
	// changed its config keeps the shape it has.
	IDPrefix     string `json:"id_prefix"`      // prefix a new task id gets ([ids].prefix)
	IDWidth      int    `json:"id_width"`       // how many characters follow the prefix ([ids].width)
	EpicIDPrefix string `json:"epic_id_prefix"` // prefix a new epic id gets ([ids].epic_prefix)
	// The epic lanes and their roles ([epic.lanes]). A reader tells an epic's
	// state by these, never by a lane's name: the names are the board's own.
	EpicLanes            []string `json:"epic_lanes"`               // every epic lane, in listing order
	EpicDefaultLane      string   `json:"epic_default_lane"`        // lane a new epic goes to
	EpicActiveLane       string   `json:"epic_active_lane"`         // lane of the epics being worked
	EpicStandingLane     string   `json:"epic_standing_lane"`       // lane of the permanent epics ("" = the board has none)
	EpicDoneLane         string   `json:"epic_done_lane"`           // lane a finished epic goes to
	EpicClosedLanes      []string `json:"epic_closed_lanes"`        // the closed epic lanes, epic_done_lane included, in listing order
	EpicMaxActivePerRepo int      `json:"epic_max_active_per_repo"` // how many active epics may use one repo (0 = no limit)
	StaleDays            int      `json:"stale_days"`               // revisit staleness window (0 disables)
	ArchiveOlderThanDays int      `json:"archive_older_than_days"`
	// Timezone is the calendar a wall-clock date binds in ([due].timezone).
	// Empty = undeclared, i.e. the zone of whatever process runs the command —
	// which is the one thing an operator could not otherwise read anywhere.
	Timezone string `json:"timezone"`
	// MetaKeys is the keys a task's or an epic's meta may hold ([meta.<key>]),
	// each with the JSON type of its value and what it holds: what a reader
	// needs to write one, and to know what one it reads means. {} for none.
	MetaKeys map[string]config.MetaKey `json:"meta_keys"`
}

// SchemaTriple is the write-gate answer: what the BOARD declares, what this
// BINARY writes, and whether a write is allowed. This is the one shape an agent
// reads to ask "can I write here, and if not, which side is stale?" WITHOUT
// provoking an error — `board` answers even on a board no other command can
// open, which is what makes it usable as a CI pre-flight. Embedded by BoardInfo
// and BoardEntry for the same no-drift reason as BoardVocab.
//
// Writable is the pre-flight's one key: false means a write to this store
// from here is refused, whoever retries it. The layout is one reason
// (SchemaState says which side is stale). A symbolic link out of the store that
// halts its writes is another (LinkErr, App.haltingLink). A worktree copy is the
// third: in
// one, `board` (BoardInfo.CopyOf) and `doctor`'s row for the store the walk
// reached answer false on a current layout. A configured entry cannot meet a
// copy — the store it lists is the configured board itself.
//
// The version and the state are the whole board's, archive/ included; Writable
// is the hot store's alone (schema_state.go says why). So true beside a state
// that is not current means that archive/ alone is at fault.
type SchemaTriple struct {
	SchemaVersion       int    `json:"schema_version"`        // the declared layout of the store SchemaState is about (0 = absent or unreadable)
	BinarySchemaVersion int    `json:"binary_schema_version"` // the layout this furrow writes
	SchemaState         string `json:"schema_state"`          // current|outdated|too-new|unreadable
	Writable            bool   `json:"writable"`              // the board's own store is on this layout, no link out of it halts its writes, and it is not a worktree copy

	// For the human lines, which must not word a refusal a second time: the
	// error a command that loads the store at fault ends with (nil when
	// current, or when nothing is on disk), and whether that store is archive/
	// with the board's own in order. LinkErr is the refusal of the link
	// that halts the writes of the board's own store.
	SchemaErr   error `json:"-"`
	ArchiveOnly bool  `json:"-"`
	LinkErr     error `json:"-"`
}

// Board layouts — the LAYOUT axis. It is NOT a config key and must not become
// one: declaring where the store sits could only contradict where discovery
// actually found it. Orthogonal to the MODE axis (config.ModeShared /
// config.ModeStandalone) — every one of the four combinations is a real setup.
const (
	LayoutCentral   = "central"    // the store sits outside the repos it backs, reached by configuration
	LayoutRepoLocal = "repo-local" // the store sits inside the repo it serves, found by walking up from cwd
)

// Layouts returns the layout vocabulary in declaration order — the machine
// source behind `furrow vocab layouts`.
func Layouts() []string { return []string{LayoutCentral, LayoutRepoLocal} }

// layoutOf maps a discovery source onto the layout axis. It answers for THIS
// INVOCATION, not for the board, and that gap is real in both directions:
// FURROW_DIR may well point at a repo-local store (reported central — furrow
// cannot tell, and the caller did reach it by configuration), and a CENTRAL
// board entered from inside its own tree is found by walking up from cwd
// (reported repo-local — the documented standalone-central recipe, and the arm
// applyBoardScope's `default_repo` fallback exists for). Deriving it from the
// board instead would cost `furrow board` its never-fails contract: it would
// need an index load or a repo probe on a board CheckSchemaVersion may refuse to
// open. So it reports the arm, and says so.
func layoutOf(source string) string {
	if source == SourceLocal {
		return LayoutRepoLocal
	}
	return LayoutCentral
}

// Board schema states. Stable kebab-case tokens — branch on these, not on the
// two integers, so the remediation ("upgrade the board" vs "update the binary")
// is never derived by accident.
const (
	SchemaCurrent    = "current"    // board == binary; writes allowed
	SchemaOutdated   = "outdated"   // board < binary; refused, reads and writes, until `furrow upgrade`
	SchemaTooNew     = "too-new"    // board > binary; refused both ways — update furrow
	SchemaUnreadable = "unreadable" // meta.json or config.toml does not load; the error names it
)

// Board returns the active board's introspection snapshot. It reads the config
// (already resolved) plus one small meta.json probe, and it NEVER fails: a
// too-new or corrupt board is REPORTED here, not raised. That contract is
// load-bearing — `furrow board --json` is the last thing that still works when
// the board and the binary disagree, so it is what CI reads to diagnose the
// mismatch instead of watching every task read fail with "task not found".
func (a *App) Board() BoardInfo {
	// The schema state of the WHOLE board — hot store and, when it exists, the
	// sibling archive store, which carries its own meta.json and its own write
	// gate. Folding them is schemaState's job (schema_state.go); doing it here
	// would mean lint and upgrade each re-derive the rule and drift from it.
	info := BoardInfo{
		Store:        a.Dir,
		CopyOf:       a.CopyOf,
		Source:       a.Source,
		Mode:         a.Cfg.Mode,
		Layout:       layoutOf(a.Source),
		ScopeRepo:    a.DefaultRepo,
		AutoFilter:   a.AutoFilter,
		AutoCommit:   a.AutoCommit,
		BoardVocab:   a.boardVocab(),
		SchemaTriple: a.schemaState(),
		Git:          a.boardGit(),
	}
	// A worktree copy refuses every write on a layout that is perfectly
	// current, so the schema answer stays as it is and only the pre-flight's
	// key turns: `writable: true` here sent the caller into a write that could
	// only fail (kind worktree-copy). CopyOf says why, and where the board is.
	if info.CopyOf != "" {
		info.Writable = false
	}
	return info
}

// boardGit probes the board's enclosing repo. It returns a state for EVERY
// outcome and no error — see BoardGit for why that is a contract, not a style
// choice. Each probe is independent, so a failure in one (say the dirty check)
// cannot erase what another already established.
func (a *App) boardGit() BoardGit {
	ctx := context.Background()
	repo, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		if fe := core.AsError(err); fe != nil && fe.Code == core.CodeValidation {
			return BoardGit{State: GitNotARepo}
		}
		return BoardGit{State: GitUnavailable} // no git binary: the probe failed, not the board
	}
	g := BoardGit{State: GitOK}
	// hasHEAD gates the upstream comparison below: on a repo with no commits
	// there is no HEAD to compare, so a board that is merely new is no-upstream
	// without asking. (AheadBehind answers the same for it since t-g0s9; before,
	// git's complaint there was not a wording it classified, and the board
	// would have surfaced as `unavailable`, i.e. "the probe broke".)
	hasHEAD := false
	if c, ok, cerr := repo.LastCommit(ctx); cerr != nil {
		g.State = GitUnavailable
	} else if ok {
		when := c.When.UTC()
		g.Commit, g.CommitTime, g.Subject = c.SHA, &when, c.Subject
		hasHEAD = true
	}
	if dirty, derr := storeDirty(ctx, repo); derr != nil {
		g.State = GitUnavailable
	} else {
		g.Dirty = dirty
	}
	if g.State != GitOK {
		return g
	}
	if !hasHEAD {
		return BoardGit{State: GitNoUpstream, Dirty: g.Dirty} // a fresh board: nothing to compare yet
	}
	ahead, behind, hasUpstream, aerr := repo.AheadBehind(ctx)
	switch {
	case aerr != nil:
		g.State = GitUnavailable
	case !hasUpstream:
		g.State = GitNoUpstream // keep Commit/Dirty: they are exactly what a standalone board has (git, no remote)
	default:
		g.Ahead, g.Behind = ahead, behind
	}
	return g
}

// storeDirty reports whether the store holds anything the last commit does not.
//
// Scoped to the store's own directory deliberately: a co-located operator's
// dirty code file is not the board's business, and on a repo-local board it
// would report dirty for every ordinary edit. The pathspec is the store's
// path RELATIVE to the toplevel (sync's and autocommit's spelling) — a
// constant `.furrow` matched nothing for a nested `sub/.furrow` or a
// FURROW_DIR of any other name, so Dirty was false there forever (t-3t68).
//
// git status is silent about a store in a directory that the code repo ignores,
// with no `git init` of its own, and nothing there is in any commit (t-t1es).
// Of the ignored files only the board's own count, by partitionSync's rule:
// .local/ is always ignored, and so is a .DS_Store wherever the user's global
// excludes name it, which would leave a clean board dirty for good.
func storeDirty(ctx context.Context, repo *gitrepo.Repo) (bool, error) {
	spec := repo.DirSpec()
	changes, err := repo.DirtyChanges(ctx, spec)
	if err != nil || len(changes) > 0 {
		return len(changes) > 0, err
	}
	ignored, err := repo.Ignored(ctx, spec)
	if err != nil {
		return false, err
	}
	own, _, _, _ := partitionSync(spec, ignored, SyncOpts{})
	return len(own) > 0, nil
}

// schemaTriple builds the shared introspection triple, not writable. It is here
// so `doctor` can report the triple of a board it could not open without naming
// the binary's layout version itself, which would widen
// check-schema-write-guard.sh's allowlist — reporting the version is fine,
// stamping a board with it is the 2026-07-13 outage.
func schemaTriple(ver int, state string, cause error) SchemaTriple {
	return SchemaTriple{
		SchemaVersion:       ver,
		BinarySchemaVersion: core.SchemaVersion,
		SchemaState:         state,
		SchemaErr:           cause,
	}
}

// boardVocab snapshots the resolved config's vocabulary. Every field is a copy,
// so a caller can never mutate the live config through it.
func (a *App) boardVocab() BoardVocab {
	epics := a.EpicLanes()
	return BoardVocab{
		Lanes:                append([]string(nil), a.Cfg.Lanes...),
		NextLanes:            append([]string(nil), a.Cfg.NextLanes...),
		DefaultLane:          a.Cfg.DefaultLane,
		DoneLane:             a.Cfg.DoneLane,
		Terminal:             inLaneOrder(a.Cfg.Lanes, a.Cfg.Terminal),
		StartIgnoreLanes:     inLaneOrder(a.Cfg.Lanes, a.startSkipLanes()),
		DueIgnoreLanes:       inLaneOrder(a.Cfg.Lanes, a.dueSkipLanes()),
		IDPrefix:             a.Cfg.IDPrefix,
		IDWidth:              a.Cfg.IDWidth,
		EpicIDPrefix:         a.Cfg.EpicIDPrefix,
		EpicLanes:            slices.Clone(epics.Order),
		EpicDefaultLane:      epics.Default,
		EpicActiveLane:       epics.Active,
		EpicStandingLane:     epics.Standing,
		EpicDoneLane:         epics.Done,
		EpicClosedLanes:      inLaneOrder(epics.Order, epics.Closed),
		EpicMaxActivePerRepo: a.Cfg.EpicMaxActivePerRepo,
		StaleDays:            a.Cfg.RevisitStaleDays,
		ArchiveOlderThanDays: a.Cfg.ArchiveOlderThanDays,
		Timezone:             a.Cfg.DueTimezoneName,
		MetaKeys:             metaKeysView(a.Cfg.MetaKeys),
	}
}

// metaKeysView is the board's meta keys as `board --json` prints them: {} for
// none, never null.
func metaKeysView(keys map[string]config.MetaKey) map[string]config.MetaKey {
	if keys == nil {
		return map[string]config.MetaKey{}
	}
	return maps.Clone(keys)
}

// inLaneOrder lists the lanes of a membership set in canonical (lane-order)
// form, not the map's random iteration order, so the output is deterministic.
func inLaneOrder(order []string, set map[string]bool) []string {
	out := []string{}
	for _, l := range order {
		if set[l] {
			out = append(out, l)
		}
	}
	return out
}
