// Package app is the coordinator layer: it wires a Store and Config together
// and exposes every task mutation as a method. It is the ONLY mutation funnel —
// the CLI calls App, never the store directly. That keeps invariants
// (frozen ids, canonical order, closed-timestamp rules, body<->index pairing)
// in one place instead of scattered across the presentation layer.
package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/dirlock"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// DirName is the per-repo store directory.
const DirName = ".furrow"

// EnvDir overrides discovery with an explicit .furrow path.
const EnvDir = "FURROW_DIR"

// EnvBoard overrides the user-level central boards with one explicit board path
// (the central .furrow). Like EnvDir it is a single-value env override; the
// scope is derived from the board and the repo mode is "auto".
const EnvBoard = "FURROW_BOARD"

// PointerName is a repo-local file that redirects furrow at a central board
// (and optionally scopes it to a repo) instead of holding its own .furrow.
const PointerName = ".furrow-pointer.toml"

// Discovery sources — how Open reached the store, reported by `furrow board`'s
// `source`. A closed vocabulary because the LAYOUT axis is derived from it:
// SourceLocal is the only arm that sits INSIDE the tree it serves (repo-local);
// every other arm was reached by configuration, which is what central means.
const (
	SourceEnv        = "env"         // FURROW_DIR or FURROW_BOARD
	SourceLocal      = "local"       // an ancestor .furrow
	SourcePointer    = "pointer"     // a .furrow-pointer.toml
	SourceUserConfig = "user-config" // a user-level [[board]] entry
)

// Store is what App needs from a store: the core port plus the few extras the
// coordinator uses. Both fsstore and memstore satisfy it.
type Store interface {
	core.Store
	DeleteBody(id string) error
	BodyFile(id string) string // absolute path for $EDITOR; "" if not file-backed
}

// App holds the resolved store, config, clock, and any config warnings (so lint
// can surface them).
type App struct {
	Store    Store
	Cfg      *config.Config
	Clock    core.Clock
	Dir      string   // the .furrow directory
	Warnings []string // config clamp warnings

	// Loc is the OPERATOR's zone: the one furrow reads a wall-clock `--due`
	// spelling in and draws the "today" boundary at. Open sets it to the board's
	// [due].timezone (config.DueTimezone); nil — a board that declares none —
	// means time.Local (loc()), the zone the CLI already renders timestamps in.
	// It is a field, not a call to time.Local, because the Clock is UTC by
	// contract (core.SystemClock) and a test that pinned only the clock would
	// silently assert UTC days.
	Loc *time.Location

	// DefaultRepo is the board-scope repo from a pointer, a central board, or —
	// when neither supplied one — the board's own config.toml `default_repo`
	// ("" = none): `add` files a task under it, or makes it the assignee repo
	// of a task an explicit -r files elsewhere (placeAdd; --draft suppresses
	// both), and reads filter by it when AutoFilter is on. See applyBoardScope
	// for the precedence.
	DefaultRepo string

	// AutoFilter reports whether read commands (ls/next/revisit) auto-filter by
	// DefaultRepo. A pointer always scopes (true), as does a board's own
	// `default_repo`; a central board honors its per-board auto_filter (default
	// true). Meaningless when DefaultRepo is "".
	AutoFilter bool

	// AutoCommit reports whether this board opted into post-mutation git commits
	// (the user-config [[board]] `autocommit` key of the entry naming THIS store,
	// whichever discovery arm reached it — see applyStoreAutoCommit; default
	// false). When on, the CLI runs AutoCommitFlush after a successful mutating
	// command, and after a failed one that changed a body.
	AutoCommit bool

	// ScopeWarnings are discovery-time notes bound for stderr (e.g. a checkout
	// with no usable origin URL, from which "auto" derives no repo).
	ScopeWarnings []string

	// ScopeDeclared reports that discovery consulted an operator-authored
	// scope declaration — a pointer's default_repo, a [[board]]'s repo,
	// FURROW_BOARD's "auto" — whatever it resolved to (resolution.ScopeDeclared).
	ScopeDeclared bool

	// DraftExits is set when `repo = "auto"` found no enclosing git repo: that
	// fact and the ways to give an add a repo, for UnscopedDraftNote.
	DraftExits string

	// CopyOf is the configured board this store is a git worktree's copy of
	// ("" = it is not one). Non-empty means every write, sync and config edit
	// is refused (worktree_copy.go).
	CopyOf string

	// BoardRepos is the repo set the board scopes to (derived from the enclosing
	// checkout — the owner/repo parsed from the git origin URL — or declared by
	// the board itself). Open populates it from DefaultRepo; it participates in
	// the short-name resolution universe, so a derived repo resolves short names
	// even before its first task exists.
	BoardRepos []string

	// As is the name this process runs under: the value of EnvAs, "" when
	// unset. `sync` signs its commit with it, and nothing else reads it.
	As string

	// Source records how the store was discovered — one of the Source* constants.
	// `furrow board` surfaces it so an agent sees why this store/scope is active,
	// and it is what the LAYOUT axis is derived from (see layoutOf): SourceLocal
	// is the only arm that sits inside the tree it serves.
	Source string

	// sleep is the backoff sleeper used by Sync's transient-rebase retry. nil
	// means the real cancellable timer (see ctxSleep); tests set a no-op to run
	// the retry budget instantly.
	sleep func(time.Duration)

	// notes are the one-line disclosures bound for stderr that are not
	// errors. Drained by TakeNotes.
	notes []string

	// Waiting, when set, is told in one line what a sync waits for, once it
	// has waited WaitNoteAfter (waitNote). A note is printed after the
	// command; this is said while the wait goes on, from another goroutine,
	// and never after the wait has ended. The CLI sets it for `sync` alone.
	Waiting func(note string)

	// writeNotes are the notes that say what a write DID (a priority relocated
	// on a lane change, an explicit priority that landed on a tie). Each waits
	// here, with the index it describes, until saveIndex writes that index:
	// only then does it join notes. A write that is refused therefore reports
	// no result — before this, a refused `set --lane` printed "placed at the lane's
	// tail" ahead of its error (t-4pvs).
	writeNotes []writeNote

	// bodiesTouched is the set of ids (tasks' and epics') whose bodies/<id>.md
	// THIS process created, modified, or deleted (see saveBody/deleteBody).
	// AutoCommitFlush passes it as SyncOpts.Bodies so autocommit commits the
	// command's OWN body edits (e.g. `furrow note`'s prose) even when the file
	// is already tracked, while partitionSync still leaves a co-located
	// operator's untouched tracked-dirty body alone. nil until the first body
	// write. bodyBefore is each body as it stood before this process's first
	// write to it: a write that puts a body back takes it out of the set.
	bodiesTouched map[string]bool
	bodyBefore    map[string]bodyState

	// preWrite is the task index as it stood on disk before this process's
	// first index write, postWrite the index it last wrote (see saveIndex);
	// both nil until a write. WriteFindings compares the two.
	preWrite, postWrite *core.Index
	// preEpics / postEpics are the epic twins (see saveEpic): the epics as they
	// stood before this process's first epic write, and as it last left them.
	// epicsFound is the read that write starts from, where its verb kept one
	// (epicToWrite); nil where saveEpic reads them itself.
	preEpics, postEpics []core.Epic
	epicsWritten        bool
	epicsFound          []core.Epic

	// boardLock is the board lock while this process holds it (LockBoard);
	// nil otherwise. stdinKept is StdinKept.
	boardLock *dirlock.Lock
	stdinKept bool
	// syncing is true while Sync runs: its pre-flight deals with a rebase in
	// progress itself, where every other holder of the lock refuses to write
	// into one that a sync left (settlePullOf).
	syncing bool
	// reading and readMark are the read BeginRead opened, and the pull mark
	// as it found it (steady.go).
	reading  bool
	readMark string
	// askingLock, when set, runs just before a read asks whether anybody holds
	// the board lock (lockHeldNow): how the tests have a pull or a write end
	// between that and what the read had seen of it. Production never sets it.
	askingLock func()
}

// ctxSleep waits d during Sync's transient-retry backoff, returning early with
// ctx.Err() if the context is cancelled mid-wait (a Ctrl-C / SIGTERM) — so the
// retry loops bail promptly instead of riding out the remaining budget. The real
// wait is a cancellable timer; tests inject a.sleep to run the budget instantly
// (it still honours an already-cancelled context).
func (a *App) ctxSleep(ctx context.Context, d time.Duration) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if a.sleep != nil {
		a.sleep(d)
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Open discovers the store (FURROW_DIR; else the nearest ancestor of startDir
// holding a .furrow or a .furrow-pointer.toml redirecting to a central board;
// else the user-level [[board]] whose scope encloses startDir), loads config,
// and builds an fsstore. Outside all of these it is a validation error whose
// remedy depends on the machine (discoveryUnresolvedErr): `furrow init` only
// where no board is configured.
func Open(startDir string) (*App, error) {
	res, err := discover(startDir)
	if err != nil {
		return nil, err
	}
	a, err := openAt(res.Dir)
	if err != nil {
		return nil, err
	}
	// discover() reads no config file, so the board's own scope declaration can
	// only be applied here, once openAt has loaded it. It is a fallback: a
	// pointer's / a [[board]]'s repo is nearer and already in res.
	if warn := applyBoardScope(&res, a.Cfg); len(warn) > 0 {
		// On the line of the key, as config.toml's own warnings are: read again,
		// as only a mistake gets here.
		path := filepath.Join(a.Dir, "config.toml")
		// #nosec G304 -- the board's own config, which openAt has just read.
		data, _ := os.ReadFile(path)
		for _, w := range warn {
			a.Warnings = append(a.Warnings, config.Located(data, path, w))
		}
	}
	// Likewise autocommit: it is the store's per-machine property, read off
	// the user-config entry naming the store, whatever arm reached it.
	applyStoreAutoCommit(&res)
	applyWorktreeCopy(&res)
	if res.CopyOf != "" {
		a.CopyOf = res.CopyOf
		// openAt always builds the fsstore; the assertion only keeps the
		// refusal off the port, which no other store needs.
		a.Store.(*fsstore.Store).RefuseWrites(worktreeCopyErr("write", a.Dir, a.CopyOf))
	}
	a.DefaultRepo = res.DefaultRepo
	a.AutoFilter = res.AutoFilter
	a.AutoCommit = res.AutoCommit
	a.ScopeWarnings = res.ScopeWarn
	a.ScopeDeclared = res.ScopeDeclared
	a.DraftExits = res.DraftExits
	a.Source = res.Source
	a.As = os.Getenv(EnvAs)
	if res.DefaultRepo != "" {
		a.BoardRepos = []string{res.DefaultRepo}
	}
	return a, nil
}

// OpenOrDefault is Open where there is a board to open. Where there is none, it
// returns an App on the default config with no store, and found is false: enough
// for a read that asks about the config alone (`furrow schema`).
func OpenOrDefault(startDir string) (a *App, found bool, err error) {
	if _, found, err := findStore(startDir); err != nil || !found {
		return NewWithStore(nil, config.Default(), core.SystemClock()), false, err
	}
	a, err = Open(startDir)
	return a, true, err
}

func openAt(dir string) (*App, error) {
	cfg, warn, err := loadBoardConfig(dir)
	if fe := core.AsError(err); fe != nil {
		return nil, fe // a config.toml that leads out of the board
	}
	if err != nil {
		return nil, core.Validationf("config", "%v", err)
	}
	st := fsstore.New(dir, cfg.Lanes, cfg.IDPrefix, cfg.EpicIDPrefix, cfg.IDWidth)
	st.AskWayOut(func() string { return midRebaseWayOut(dir) })
	return &App{Store: st, Cfg: cfg, Clock: core.SystemClock(), Dir: dir, Warnings: warn, Loc: cfg.DueTimezone}, nil
}

// boardConfigFile is the board's config.toml, by its name in the board.
const boardConfigFile = "config.toml"

// loadBoardConfig is config.LoadBytes of the config.toml of the board at dir, and
// config.Default() on a board that has none. It is read through a root on dir
// like every other file of the board: config.toml is in the board's repo, so a
// pull brings in whatever a commit holds there, a link included, and one that
// leads out of the board is refused (symlink-escape) and not read, as a body or
// a shard behind such a link is (t-nn87). The user-level config is not a
// board's, and config.LoadGlobal reads it through a link (dotfiles manage it as
// one).
func loadBoardConfig(dir string) (*config.Config, []string, error) {
	data, err := fsstore.ReadFileIn(dir, boardConfigFile)
	if os.IsNotExist(err) {
		return config.Default(), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return config.LoadBytes(data, filepath.Join(dir, boardConfigFile))
}

// NewWithStore builds an App over an arbitrary Store (for tests / dry-runs).
func NewWithStore(st Store, cfg *config.Config, clk core.Clock) *App {
	return &App{Store: st, Cfg: cfg, Clock: clk, Loc: cfg.DueTimezone}
}

// load reads the index and canonicalizes it, so every read path sees tasks in
// the same lane->priority->id order regardless of any hand-edit. The FIRST
// load in this App's life is also kept as a copy (preWrite): it is the board
// as it stood before any write this process makes, which WriteFindings
// compares against — taken here, every write reads the board once, where
// saveIndex used to read it a second time for the same snapshot.
func (a *App) load() (*core.Index, error) {
	idx, err := a.Store.Load()
	if err != nil {
		return nil, err
	}
	core.Canonicalize(idx, a.Cfg.Lanes)
	if a.preWrite == nil {
		a.preWrite = core.CloneIndex(idx)
	}
	return idx, nil
}

// requireNonBlank rejects a blank entry in a value list taken by a mutating
// flag. It is ONE rule for every such flag, enforced in the mutation funnel
// rather than per-command, because the per-command version is what drifted:
// `check --add ""` was already exit 2 (t-fr3e) while `set --add-label ""` wrote
// `"labels": [""]` into the shard at exit 0, and a CSV empty field
// (`set --add-label "bug,"`, `add -l "a,"`) put a blank entry in EVERY list flag
// that splits on commas. A blank sorts first, so it also led every rendered
// label list. Nothing dropped a value silently and nothing caught it later —
// which is why this refuses at the door instead of filtering.
//
// The refusal gives the empty entry as its reason only where the flag stores
// what it is given. An --rm-* flag and sync's --include-body name what is there
// already, and a blank names nothing.
func requireNonBlank(id, flag string, vals []string) error {
	if !hasBlank(vals) {
		return nil
	}
	reason := " (it would be stored as an empty entry)"
	if strings.HasPrefix(flag, "--rm-") || flag == "--include-body" {
		reason = ""
	}
	return core.Validationf(id, "%s: a blank value is not allowed%s; drop the flag or pass a real value", flag, reason)
}

// cloneIntp returns a copy of an optional int so callers and the store never
// alias the same *int (Canonicalize clamps in place).
func cloneIntp(p *int) *int {
	if p == nil {
		return nil
	}
	n := *p
	return &n
}

// matchAnyLane reports whether lane satisfies the --lane filter. A comma splits the
// filter into an OR-set: an empty filter (or one that trims to no tokens) is no
// constraint; otherwise lane must equal one of the trimmed, non-empty tokens.
// Unknown tokens are rejected upstream (validateLaneFilter, called by
// List/Stats/Search/Revisit), so
// this membership pass never has to distinguish "unknown" from "no match".
// Re-splitting per task is negligible at furrow's board scale.
func matchAnyLane(filter, lane string) bool {
	return matchAnyToken(filter, func(tok string) bool { return lane == tok })
}

// namesLane reports whether lane is one of a --lane filter's tokens. It is not
// matchAnyLane: a filter with no token lets every lane through and names none.
func namesLane(filter, lane string) bool {
	return lane != "" && slices.ContainsFunc(strings.Split(filter, ","), func(tok string) bool { return strings.TrimSpace(tok) == lane })
}

// matchAnyToken is the comma-OR filter walk matchAnyLane and matchAnyLabel
// share: no non-empty token = no constraint, else any token hit passes.
func matchAnyToken(filter string, hit func(tok string) bool) bool {
	matched := false
	any := false
	for _, tok := range strings.Split(filter, ",") {
		if tok = strings.TrimSpace(tok); tok == "" {
			continue
		}
		any = true
		if hit(tok) {
			matched = true
		}
	}
	return !any || matched
}

// unknownLaneErr is the shared "unknown lane" validation error. Every lane gate
// (add --lane, move, ls --lane) returns it, so the message is identical and the
// configured lanes ride along in Candidates, the ones the word can have meant
// first — an agent branches on the array instead of regexing the prose, the
// same did-you-mean contract the repo path already honors. id tags the
// offending task ("" when the lane came from a filter, not a task).
func (a *App) unknownLaneErr(id, lane string) *core.Error {
	return laneMissErr(id, "lane", lane, a.Cfg.Lanes, nearLanes(lane, a.Cfg.Lanes, a.taskLaneRoles()))
}

// laneWritable is the gate of every write that puts a task in lane: the lane
// must be the board's, and it must not be the done lane while the board has
// none (noDoneLane).
func (a *App) laneWritable(id, lane string) error {
	if !a.Cfg.IsLane(lane) {
		return a.unknownLaneErr(id, lane)
	}
	if lane == a.Cfg.DoneLane {
		return a.noDoneLane(id)
	}
	return nil
}

// noDoneLane refuses a write that needs the board's done lane while lanes.done,
// written or the default "done", names a lane the order does not have
// (config.Config.DoneLaneMissing); nil otherwise. The done lane in force is
// then a stand-in, another of the board's lanes (the init template's last one
// is bin): a close would leave the task there, and an archive would take that
// lane's tasks for done ones.
func (a *App) noDoneLane(id string) error {
	missing := a.Cfg.DoneLaneMissing
	if missing == "" {
		return nil
	}
	said := fmt.Sprintf("lanes.done %q in the board's config.toml is", missing)
	if why := a.Cfg.DoneLaneUnnamed; why != "" {
		said = fmt.Sprintf("lanes.done is %s in the board's config.toml, and its default %q is", why, missing)
	}
	return core.Validationf(id, "%s not in lanes.order, so %q only stands in for the done lane: no task is closed there or archived from it. Nothing was written: name the done lane (`furrow config set lanes.done <lane>`), or add %q to lanes.order", said, a.Cfg.DoneLane, missing)
}

// validateLaneFilter checks each comma token of a --lane filter against the
// configured lanes, returning unknownLaneErr on the first unknown token.
// Empty/whitespace tokens are dropped (no constraint). Every read that exposes
// --lane (ls, stats, search, revisit) calls this first, so
// this is its fail-fast guard: a lane is a closed vocabulary, so a typo'd --lane
// must not silently return [] (clamp-don't-reject is a config-file policy, not
// for an explicit CLI argument — that is symmetric with move/add). Labels stay
// lenient by design (an open vocabulary), so matchAnyLabel is untouched.
func (a *App) validateLaneFilter(filter string) error {
	for _, tok := range strings.Split(filter, ",") {
		if tok = strings.TrimSpace(tok); tok == "" {
			continue
		}
		if !a.Cfg.IsLane(tok) {
			return a.unknownLaneErr("", tok)
		}
	}
	return nil
}

// matchAnyLabel is matchAnyLane for tags: comma = OR, and a task passes when it
// carries at least one of the tokens. Empty/whitespace filter = no constraint.
func matchAnyLabel(filter string, labels []string) bool {
	return matchAnyToken(filter, func(tok string) bool { return slices.Contains(labels, tok) })
}
