package app

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// SevInfo is the doctor-only third severity: a fact worth SEEING that is not a
// problem to FIX — e.g. the board's own checkout shadowing the user-config arm,
// which is how hosting a board in a repo under its own scope always works. Info
// findings never make doctor exit non-zero; lint keeps its two-level error/warn
// vocabulary (core.SevError / core.SevWarn) untouched.
const SevInfo = "info"

// doctorCodes is the authoritative registry of every stable kebab-case finding
// `code` that `furrow doctor` can emit — the same discipline as core's
// lintCodes: this list, NOT the scattered emission sites in this file, is the
// single source of truth, and `furrow vocab doctor-codes` prints it so the
// docs drift guard can hold prose to it. Doctor's codes are a SEPARATE closed
// vocabulary from lint's (they never flow through lint's --code filters —
// see TestLintCodeRegistryCoversEmitted's carve-out), which is exactly why
// they need their own registry: a vocabulary only lint's registry covered
// would leave these unclaimable. EVERY new finding code MUST be registered
// here; TestDoctorCodeRegistryCoversEmitted greps this file and fails if an
// emitted code is missing.
var doctorCodes = map[string]bool{
	"board-ahead":              true,
	"board-behind":             true,
	"board-mid-operation":      true,
	"board-missing":            true,
	"board-duplicate-path":     true,
	"board-unreadable":         true,
	"dir-unresolved":           true,
	"env-override":             true,
	"env-override-broken":      true,
	"global-config-clamp":      true,
	"global-config-unreadable": true,
	"no-boards":                true,
	"no-body-union-merge":      true,
	"schema-outdated":          true,
	"schema-too-new":           true,
	"scope-missing":            true,
	"scope-shadowed":           true,
	"symlink-escape":           true,
}

// doctorCodeList returns the known doctor finding codes, sorted — the machine
// source behind `furrow vocab doctor-codes`.
func doctorCodeList() []string {
	out := make([]string, 0, len(doctorCodes))
	for c := range doctorCodes {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// DoctorReport is what `furrow doctor` prints: the machine-wide board-setup
// health check. Boards lists the configured boards (resolveBoardEntry's
// probe) plus a git freshness column; Resolutions simulates discovery at cwd
// and at every asserted dir; Problems is the finding list that drives the exit
// code.
// Healthy == no error- or warn-severity finding (info never reddens a machine).
type DoctorReport struct {
	Config      string             `json:"config"`           // the user-level config path furrow reads
	EnvDir      string             `json:"env_furrow_dir"`   // FURROW_DIR as set ("" = unset)
	EnvBoard    string             `json:"env_furrow_board"` // FURROW_BOARD as set ("" = unset)
	Boards      []DoctorBoard      `json:"boards"`
	Resolutions []DoctorResolution `json:"resolutions"`
	Problems    []core.Problem     `json:"problems"`
	Healthy     bool               `json:"healthy"`
}

// DoctorBoard is one board as doctor sees it: the BoardEntry probe
// (store/scopes/repo/exists + vocabulary + schema triple) plus the
// git-freshness answer sync would care about. Repo is the [[board]] entry's
// declared one; for a board no entry names, it is the board's own default_repo.
type DoctorBoard struct {
	BoardEntry
	Git DoctorGit `json:"git"`
}

// DoctorGit is a board's git freshness from LOCAL knowledge only — doctor
// never fetches, so ahead/behind are as current as the last fetch. State is a
// closed vocabulary: "ok" (upstream compared), "not-a-repo" (a board in a
// plain, un-git-ed directory — legitimate, never a problem), "no-upstream" (a
// repo with no tracking ref — what a STANDALONE board reports: `mode =
// "standalone"` means git-with-no-remote, not git-less), "unavailable" (the probe itself failed — no git binary, or a git call
// errored), and "unprobed" (the board is not on disk, or not a furrow store, so
// there was nothing to ask).
//
// UncommittedBodies is how many bodies/<id>.md are not as the last commit has
// them: new, edited or removed. It is a fact and no finding: whether a body may
// stay uncommitted is the reader's to say, by the board's mode and autocommit.
type DoctorGit struct {
	State             string `json:"state"`
	Ahead             int    `json:"ahead"`
	Behind            int    `json:"behind"`
	UncommittedBodies int    `json:"uncommitted_bodies"`
}

// Git-probe states (DoctorGit.State).
const (
	GitOK          = "ok"
	GitNotARepo    = "not-a-repo"
	GitNoUpstream  = "no-upstream"
	GitUnavailable = "unavailable"
	GitUnprobed    = "unprobed"
)

// DoctorResolution is one discovery simulation: which arm
// (env|local|pointer|user-config) wins at Dir, or that none does. The cwd
// probe is informational (Asserted=false — cwd may legitimately be outside
// every scope); a dir passed as an argument is an assertion (Asserted=true),
// so its failure to resolve IS a problem (dir-unresolved). So is a pointer that
// leads to no board, asserted or not: the directory is not outside, it is
// broken.
type DoctorResolution struct {
	Dir       string `json:"dir"`
	Asserted  bool   `json:"asserted"`
	Resolved  bool   `json:"resolved"`
	Store     string `json:"store"`      // "" when unresolved
	Source    string `json:"source"`     // env|local|pointer|user-config; "" when unresolved
	ScopeRepo string `json:"scope_repo"` // the derived board-scope repo ("" = none)
}

// Doctor is the machine-wide board-setup health check — the diagnosis `furrow
// board` cannot give (it answers for one cwd and exits 2 outside every scope),
// grown from the 2026-07-16 hole: a machine with furrow AND the board on disk,
// but no [[board]] scope in the user config, fails only as "exit 2 at the
// moment of use", naming nothing. Doctor reads the config, probes every
// configured board (existence, schema state, scopes, git freshness), simulates
// discovery at cwd and at each asserted dir, and returns findings with
// concrete fixes. It is read-only and network-free (no fetch): the one
// non-reporting side effect class it could have, it doesn't.
//
// It never fails on an unhealthy machine — that is the report, not an error.
// The returned error is reserved for the environment being too broken to even
// report (e.g. no resolvable home directory).
func Doctor(ctx context.Context, cwd string, assertDirs []string) (*DoctorReport, error) {
	path, err := globalConfigPath()
	if err != nil {
		return nil, err
	}
	r := &DoctorReport{
		Config:      path,
		EnvDir:      os.Getenv(EnvDir),
		EnvBoard:    os.Getenv(EnvBoard),
		Boards:      []DoctorBoard{},
		Resolutions: []DoctorResolution{},
		Problems:    []core.Problem{},
	}

	r.Problems = append(r.Problems, envOverrideProblems(r.EnvDir, r.EnvBoard)...)
	// Resolutions first: the board cwd (or an asserted dir) actually resolves
	// to is the one the operator is asking about, and it is probed FIRST —
	// whether or not a [[board]] entry names it (doctorResolvedBoards).
	r.Problems = append(r.Problems, doctorResolutions(r, cwd, assertDirs)...)
	global, warn, gerr := config.LoadGlobal(path)
	r.Problems = append(r.Problems, doctorBoards(ctx, r, path, global, warn, gerr)...)

	sortDoctorProblems(r.Problems)
	r.Problems = slices.Compact(r.Problems)
	r.Healthy = true
	for _, p := range r.Problems {
		if p.Severity != SevInfo {
			r.Healthy = false
			break
		}
	}
	return r, nil
}

// envOverrideProblems reports the two env overrides. A set override is INFO —
// deliberate machine setup that shadows every configured board, so doctor must
// say it or the rest of the report misleads; a BROKEN one is an error. The two
// differ in reach, and each sentence must match it (t-xr78): FURROW_DIR answers
// every invocation, so a broken one fails every command; FURROW_BOARD answers
// only what falls through to it — no FURROW_DIR, no nearer .furrow or pointer,
// inside its one derived scope — and is judged by envBoardScope, the gate's own
// resolver (a raw stat called a working "~/…" value broken).
func envOverrideProblems(envDir, envBoard string) []core.Problem {
	var ps []core.Problem
	if envDir != "" {
		if fi, err := os.Stat(envDir); err != nil || !fi.IsDir() {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "env-override-broken", ID: EnvDir,
				Msg: fmt.Sprintf("%s=%q is not an existing directory — every furrow command fails until it is unset or fixed", EnvDir, envDir)})
		} else if e := notStoreFinding(fmt.Sprintf("%s=%q", EnvDir, envDir), envDir); e != nil {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "env-override-broken", ID: EnvDir,
				Msg: e.Msg + " — every furrow command fails until it is unset or fixed"})
		} else {
			ps = append(ps, core.Problem{Severity: SevInfo, Code: "env-override", ID: EnvDir,
				Msg: fmt.Sprintf("%s=%q is set — every invocation resolves there, shadowing the configured boards", EnvDir, envDir)})
		}
	}
	_, scope, set, err := envBoardScope()
	switch {
	case !set:
	case envDir != "":
		ps = append(ps, core.Problem{Severity: SevInfo, Code: "env-override", ID: EnvBoard,
			Msg: fmt.Sprintf("%s=%q has no effect: %s is also set and outranks it everywhere", EnvBoard, envBoard, EnvDir)})
	case err != nil:
		ps = append(ps, core.Problem{Severity: core.SevError, Code: "env-override-broken", ID: EnvBoard,
			Msg: fmt.Sprintf("%v — every command that falls through to it (no nearer .furrow or pointer) fails until it is unset or fixed", err)})
	default:
		ps = append(ps, core.Problem{Severity: SevInfo, Code: "env-override", ID: EnvBoard,
			Msg: fmt.Sprintf("%s=%q is set — it replaces the configured boards with one synthetic board scoped to %q (two levels above its store); outside that scope only a local .furrow or a pointer resolves", EnvBoard, envBoard, scope)})
	}
	return ps
}

// doctorBoards takes the user config as Doctor loaded it, probes every
// [[board]] into r.Boards, and returns the config- and board-level findings.
func doctorBoards(ctx context.Context, r *DoctorReport, cfgPath string, global *config.Global, warn []string, err error) []core.Problem {
	var ps []core.Problem
	if err != nil {
		return append(ps, core.Problem{Severity: core.SevError, Code: "global-config-unreadable", ID: "config",
			Msg: fmt.Sprintf("cannot read the user config: %v — no central board resolves anywhere until it parses", err)})
	}
	entries := global.Boards
	for _, w := range append(warn, userRepoWarnings(global, cfgPath)...) {
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "global-config-clamp", ID: "config", Msg: w})
	}

	cfgDir := filepath.Dir(cfgPath)
	// A configured path must name a store — except one discovery already
	// opened (a markerless local .furrow the walk accepts): presence decides
	// there, or doctor would call missing the board its own resolution used.
	present := func(store string) bool {
		for _, res := range r.Resolutions {
			if res.Resolved && canonicalPath(res.Store) == canonicalPath(store) {
				return isDir(store)
			}
		}
		return isStoreDir(store)
	}
	// Two entries declaring one store: the first wins at discovery and
	// `config set --board <path>` cannot tell them apart — say so once.
	seenPath := map[string][]int{}
	for _, b := range entries {
		if p, err := resolvePathRelTo(cfgDir, b.Path); err == nil {
			seenPath[canonicalPath(p)] = append(seenPath[canonicalPath(p)], b.Entry)
		}
	}
	for _, store := range slices.Sorted(maps.Keys(seenPath)) {
		if ns := seenPath[store]; len(ns) > 1 {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "board-duplicate-path", ID: "config",
				Msg: fmt.Sprintf("[[board]] entries %s all declare the store %q — the first wins at discovery and `furrow config set --user --board` cannot pick between them; merge them into one entry (its scopes can list every directory) in %s", joinEntryNumbers(ns), store, cfgPath)})
		}
	}
	var configured []DoctorBoard
	for _, b := range entries {
		// resolveBoardEntry's warnings, rendered into doctor's sink. These are
		// already surfaced by LoadGlobal's clamp warnings via discovery;
		// naming them here too keeps each finding self-contained.
		entry, w, ok := resolveBoardEntry(cfgDir, b, present)
		for _, msg := range w {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "global-config-clamp", ID: "config", Msg: msg})
		}
		if !ok {
			continue
		}
		db := DoctorBoard{BoardEntry: entry, Git: DoctorGit{State: GitUnprobed}}
		ps = append(ps, doctorBoardProblems(ctx, &db, cfgPath)...)
		configured = append(configured, db)
	}
	ps = append(ps, doctorOrderBoards(ctx, r, cfgPath, configured)...)

	// The 2026-07-16 hole itself: a machine with furrow installed but no usable
	// [[board]] — every checkout without its own .furrow/pointer is bare exit 2,
	// and nothing on the machine says why. FURROW_BOARD substitutes for it, but
	// for nothing while FURROW_DIR is set (it has no effect at all).
	//
	// It is a warn only where it can be the cause of something. Under a
	// FURROW_DIR that names a board every invocation resolves, and a cwd that
	// its own .furrow or a pointer resolves needs no [[board]] either: there the
	// same fact is INFO. As a warn it failed doctor in CI, where FURROW_DIR is
	// all the setup there is (t-ayjw), and on the README's Quickstart board, with
	// a fix that — followed inside that repo — turned its board into the central
	// board of every sibling checkout (t-nkeh).
	if len(configured) == 0 && (r.EnvBoard == "" || r.EnvDir != "") {
		detail := ""
		if _, err := os.Stat(cfgPath); err != nil {
			detail = " (the config file does not exist)"
		}
		p := core.Problem{Severity: core.SevWarn, Code: "no-boards", ID: "config",
			Msg: fmt.Sprintf("no usable [[board]] is configured%s — checkouts without a local .furrow/pointer resolve to no board (bare exit 2); run `furrow config init`, then add a [[board]] with path (the central .furrow), repo = \"auto\", and scopes covering your checkouts", detail)}
		if envDirAnswers(r) {
			p.Severity = SevInfo
			p.Msg = fmt.Sprintf("no [[board]] is configured%s, and none is needed while %s is set. Without it, a checkout with no .furrow or pointer of its own needs one — a central board, declared as a [[board]] entry in %s", detail, EnvDir, cfgPath)
		} else if res, ok := cwdResolvedNearby(r); ok {
			p.Severity = SevInfo
			p.Msg = fmt.Sprintf("no [[board]] is configured%s, and this directory needs none: it resolves to %s (%s). Only a checkout with no .furrow or pointer of its own needs one — a central board, declared as a [[board]] entry in %s", detail, res.Store, res.Source, cfgPath)
		}
		ps = append(ps, p)
	}
	return ps
}

// envDirAnswers reports whether FURROW_DIR is set and names a board, which
// every invocation then resolves to: envOverrideProblems' own finding, so the
// two cannot disagree about the value.
func envDirAnswers(r *DoctorReport) bool {
	return slices.ContainsFunc(r.Problems, func(p core.Problem) bool { return p.Code == "env-override" && p.ID == EnvDir })
}

// cwdResolvedNearby returns the cwd's resolution when the walk answered it — a
// local .furrow or a pointer, the two arms that need no user config. Not while a
// dir the caller asserted resolves to nothing: there the missing [[board]] is
// the cause of the error beside it.
func cwdResolvedNearby(r *DoctorReport) (DoctorResolution, bool) {
	var cwd DoctorResolution
	ok := false
	for _, res := range r.Resolutions {
		switch {
		case res.Asserted && !res.Resolved:
			return DoctorResolution{}, false
		case !res.Asserted && res.Resolved && (res.Source == SourceLocal || res.Source == SourcePointer):
			cwd, ok = res, true
		}
	}
	return cwd, ok
}

// doctorOrderBoards fills r.Boards: the stores the invocation RESOLVES to
// come first — FURROW_DIR, then cwd's and each asserted dir's resolution —
// and the remaining [[board]] entries follow. A resolved store a [[board]]
// entry also names keeps that entry's probe (its scopes drive the shadow
// scan); one no entry names has no scopes, and its repo is the board's own
// default_repo. Doctor used to enumerate the user config's entries ONLY, so a
// FURROW_DIR board or a repo-local .furrow was never diagnosed: the findings
// that came back were another board's, unnamed, and "board is schema v9" read
// as the operator's own board being read-only (t-b3dq).
func doctorOrderBoards(ctx context.Context, r *DoctorReport, cfgPath string, configured []DoctorBoard) []core.Problem {
	var ps []core.Problem
	var resolved []string
	if r.EnvDir != "" {
		// Only a store is a board to list: a FURROW_DIR naming anything else is
		// env-override-broken already, and a board-missing beside it would send
		// the operator to a [[board]] path no entry declares (t-tsds).
		if abs, err := filepath.Abs(r.EnvDir); err == nil && isStoreDir(abs) {
			resolved = append(resolved, abs)
		}
	}
	// The stores the walk reached that are worktree copies: `furrow board`
	// answers writable false there, and the probe below must not say true.
	copies := map[string]bool{}
	for _, res := range r.Resolutions {
		if res.Resolved {
			resolved = append(resolved, res.Store)
			if _, isCopy := worktreeCopyOf(res.Store); isCopy && res.Source == SourceLocal {
				copies[canonicalPath(res.Store)] = true
			}
		}
	}
	for _, store := range resolved {
		if doctorHasBoard(r, store) {
			continue
		}
		placed := false
		for _, db := range configured {
			if canonicalPath(db.Store) == canonicalPath(store) {
				r.Boards = append(r.Boards, db)
				placed = true
				break
			}
		}
		if placed {
			continue
		}
		entry := probeBoardEntry(store, []string{}, config.GlobalBoard{Repo: boardOwnScope(store)}, isDir) // discovery opened it
		if copies[canonicalPath(store)] {
			entry.Writable = false
		}
		db := DoctorBoard{BoardEntry: entry, Git: DoctorGit{State: GitUnprobed}}
		ps = append(ps, doctorBoardProblems(ctx, &db, cfgPath)...)
		r.Boards = append(r.Boards, db)
	}
	for _, db := range configured {
		if !doctorHasBoard(r, db.Store) {
			r.Boards = append(r.Boards, db)
		}
	}
	return ps
}

func joinEntryNumbers(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprintf("#%d", n)
	}
	return strings.Join(parts, ", ")
}

// doctorHasBoard reports whether r.Boards already carries the store — by
// canonical path, so a FURROW_DIR spelled through a symlink and the
// [[board]] entry naming the same store are one board, not two rows.
func doctorHasBoard(r *DoctorReport, store string) bool {
	cs := canonicalPath(store)
	for _, b := range r.Boards {
		if canonicalPath(b.Store) == cs {
			return true
		}
	}
	return false
}

// doctorBoardProblems checks one probed board: on-disk existence, schema
// state, shards that load, scope existence, git freshness, and scope shadowing.
// It also fills db.Git as a side effect of the probe.
func doctorBoardProblems(ctx context.Context, db *DoctorBoard, cfgPath string) []core.Problem {
	var ps []core.Problem
	if !db.Exists {
		msg := fmt.Sprintf("board %q is not on disk — clone the board repo so its store lands here (a path ending in %s is the store inside the repo, so the clone goes one level up), or fix the [[board]] path in %s", db.Store, DirName, cfgPath)
		if e := notStoreFinding(fmt.Sprintf("board %q", db.Store), db.Store); e != nil {
			msg = fmt.Sprintf("%s — fix the [[board]] path in %s", e.Msg, cfgPath)
			if len(e.Candidates) == 0 && boardRemoved(db.Store) {
				msg += ", " + removedBoardExits(db.Store)
			}
		} else if remedy, _ := boardNeverCreated(db.Store); remedy != "" {
			msg = fmt.Sprintf("board %q is not on disk — %s, or fix the [[board]] path in %s", db.Store, remedy, cfgPath)
		}
		return append(ps, core.Problem{Severity: core.SevError, Code: "board-missing", ID: db.Store, Msg: msg})
	}
	ps = append(ps, schemaProblems(db)...)
	ps = append(ps, shardProblems(db)...)
	for _, s := range db.Scopes {
		if fi, err := os.Stat(s); err != nil || !fi.IsDir() {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "scope-missing", ID: s,
				Msg: fmt.Sprintf("scope %q of board %q does not exist on disk — fix the path or remove it", s, db.Store)})
		}
	}
	// A worktree copy's git state is its topic branch's, and the fix the
	// freshness findings name (`furrow sync`) is refused there: fill db.Git,
	// drop the findings. The shadow finding says what to do instead.
	gitPs := doctorGitProblems(ctx, db)
	if _, isCopy := worktreeCopyOf(db.Store); !isCopy {
		ps = append(ps, gitPs...)
	}
	ps = append(ps, scanShadows(db.Store, db.Scopes)...)
	return ps
}

// schemaProblems says why the board's layout, or its archive's, is refused: the
// sentence every refused command ends with (SchemaErr), then what still works
// meanwhile — for a board, the commands `furrow upgrade --help` lists.
func schemaProblems(db *DoctorBoard) []core.Problem {
	var p core.Problem
	switch db.SchemaState {
	case SchemaUnreadable:
		p = core.Problem{Severity: core.SevError, Code: "board-unreadable", ID: db.Store,
			Msg: fmt.Sprintf("board %q exists but cannot be read — %v", db.Store, db.SchemaErr)}
	case SchemaOutdated:
		p = core.Problem{Severity: core.SevWarn, Code: "schema-outdated", ID: db.Store,
			Msg: fmt.Sprintf("%v. Until then only `furrow board`, `furrow doctor`, `furrow sync` and `furrow config set` answer on it (a flag day: bump every pinned caller FIRST)", db.SchemaErr)}
	case SchemaTooNew:
		p = core.Problem{Severity: core.SevError, Code: "schema-too-new", ID: db.Store,
			Msg: fmt.Sprintf("%v (or bump the pinned release)", db.SchemaErr)}
	default:
		return nil
	}
	if db.ArchiveOnly {
		p.Msg = fmt.Sprintf("%v. Until then what opens archive/ (`furrow ls --archived`, `furrow lint`, `furrow archive`, `furrow rm`) is refused; the board itself reads and writes", db.SchemaErr)
	}
	return []core.Problem{p}
}

// shardProblems loads what the board's reads load — the task shards and the
// epic shards, of the board and of its archive/ — and names the first file of
// each that stops them. The layout says nothing about it: one shard with a
// conflict marker in it fails every read, and doctor called that board healthy
// (t-mh2d). A store whose layout is refused is schemaProblems' to report.
//
// Before the loads it names every link that leads out of the store. A load stops
// at the first, and none of them opens a body or .local/, so doctor called a
// board healthy that refused every write (t-ayjw).
func shardProblems(db *DoctorBoard) []core.Problem {
	if db.app == nil || (db.SchemaState != SchemaCurrent && !db.ArchiveOnly) {
		return nil
	}
	var ps []core.Problem
	for _, s := range db.app.boardStores() {
		if s.Archive && db.ArchiveOnly {
			continue
		}
		links := db.app.linksOut(s)
		for _, link := range links {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "symlink-escape", ID: db.Store,
				Msg: fmt.Sprintf("board %q holds a link that leads out of it, and every command that meets the link is refused — %v", db.Store, link)})
		}
		_, taskErr := s.Store.Load()
		_, epicErr := s.Store.LoadEpics()
		for _, err := range []error{taskErr, epicErr} {
			if err == nil {
				continue
			}
			if ce := core.AsError(err); len(links) > 0 && ce != nil && ce.Kind == core.KindSymlinkEscape {
				continue // named above, with every other link
			}
			if s.Archive {
				err = inArchive(err)
			}
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "board-unreadable", ID: db.Store,
				Msg: fmt.Sprintf("board %q holds a shard that cannot be read, and every command that loads it fails — %v", db.Store, err)})
		}
	}
	return ps
}

// doctorGitProblems probes the board's enclosing git repo and fills db.Git.
// A git-less board (not-a-repo) and a repo with no upstream (every standalone
// board — git, no remote) are states, never problems; being behind (a stale read is coming) or ahead (unpushed writes)
// warns toward `furrow sync`, and an in-progress rebase/merge warns because
// sync's pre-flight will refuse to run on top of it.
func doctorGitProblems(ctx context.Context, db *DoctorBoard) []core.Problem {
	repo, err := gitrepo.Open(ctx, db.Store)
	if err != nil {
		if fe := core.AsError(err); fe != nil && fe.Code == core.CodeValidation {
			db.Git.State = GitNotARepo // a plain-directory board — legitimate
		} else {
			db.Git.State = GitUnavailable // no git binary; the probe, not the board
		}
		return nil
	}
	var ps []core.Problem
	if op, mid := repo.MidOperation(ctx); mid {
		msg := fmt.Sprintf("the board's repo has a %s in progress — finish or abort it (`furrow sync` refuses to start on top of one)", op)
		if _, dead := repo.RebaseLeftover(ctx); dead {
			msg = "the board's repo has a rebase that is just starting, or that died before it began and can be neither finished " +
				"nor aborted — run `furrow sync`: it clears a dead one, or says why it cannot tell"
		}
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "board-mid-operation", ID: db.Store, Msg: msg})
	}
	ps = append(ps, unionAttrProblems(db.Store)...)
	ahead, behind, hasUpstream, err := repo.AheadBehind(ctx)
	switch {
	case err != nil:
		db.Git.State = GitUnavailable
	case !hasUpstream:
		db.Git.State = GitNoUpstream
	default:
		db.Git.State = GitOK
		db.Git.Ahead, db.Git.Behind = ahead, behind
		if behind > 0 {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "board-behind", ID: db.Store,
				Msg: fmt.Sprintf("board is %d commit(s) behind its upstream (as of the last fetch) — run `furrow sync` before reading it", behind)})
		}
		if ahead > 0 {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "board-ahead", ID: db.Store,
				Msg: fmt.Sprintf("board is %d commit(s) ahead of its upstream — unpushed writes; run `furrow sync`", ahead)})
		}
	}
	// Last, so that what the comparison found stands when git cannot answer this
	// one. The state must say so then: a 0 beside `ok` reads as "all committed".
	if n, err := uncommittedBodies(ctx, repo); err != nil {
		db.Git = DoctorGit{State: GitUnavailable}
	} else {
		db.Git.UncommittedBodies = n
	}
	return ps
}

// uncommittedBodies counts the board's bodies that differ from the last commit.
// partitionSync says which files are bodies, as it does for a sync.
//
// The ignored files are asked for too, which git status does not list: a
// standalone board in a directory that the code repo ignores, with no `git init`
// of its own, is in no commit at all.
func uncommittedBodies(ctx context.Context, repo *gitrepo.Repo) (int, error) {
	changes, err := repo.DirtyChanges(ctx, repo.DirSpec())
	if err != nil {
		return 0, err
	}
	ignored, err := repo.Ignored(ctx, repo.DirSpec())
	if err != nil {
		return 0, err
	}
	_, committed, pending, _ := partitionSync(repo.DirSpec(), append(changes, ignored...), SyncOpts{})
	return len(slices.Compact(committed)) + len(pending), nil // a body out of the index but still on disk is two changes
}

// unionAttrProblems warns when a GIT-BACKED board lacks the union merge rule
// for bodies (a board initialized before the scaffold existed): without it,
// two EOF-adjacent body appends — the task-lane marker × a local note, the
// commonest write collision on a shared board — textually conflict on every
// pull --rebase, and sync hands a human a conflict that has no meaning. Only
// the hot bodies/ rule is checked (the archive line matters less: archived
// bodies stop being appended to); a git-less board never reaches this (the
// caller returns before it for a non-repo).
func unionAttrProblems(store string) []core.Problem {
	if b, err := fsstore.ReadFileIn(store, ".gitattributes"); err == nil {
		for line := range strings.SplitSeq(string(b), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasPrefix(line, "bodies/*.md") && strings.Contains(line, "merge=union") {
				return nil
			}
		}
	}
	return []core.Problem{{Severity: core.SevWarn, Code: "no-body-union-merge", ID: store,
		Msg: "the board lacks `bodies/*.md merge=union` in .furrow/.gitattributes — concurrent body appends (a task-lane marker × a local note) will conflict on every sync; add the line and commit it (`furrow init` scaffolds it on new boards)"}}
}

// scanShadows reports where discovery would NOT reach this board from inside
// its own scopes: a local .furrow or a .furrow-pointer.toml is nearer than the
// user-config arm, so it wins. Both cases are INFO, not problems — a repo-local
// board is a documented opt-out, and the board's own checkout (its .furrow IS
// the store) is how hosting a board inside its scope always looks — but each
// changes behavior an operator should know about (the own-checkout case runs
// source=local, WITHOUT the board's repo scope). The scan is the scope root
// plus its immediate children only: the house layout is scope = the owner
// directory with checkouts as its children, and a deeper walk would stat the
// world for no additional signal.
func scanShadows(store string, scopes []string) []core.Problem {
	canonStore := canonicalPath(store)
	var ps []core.Problem
	for _, scope := range scopes {
		dirs := []string{scope}
		if entries, err := os.ReadDir(scope); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					dirs = append(dirs, filepath.Join(scope, e.Name()))
				}
			}
		}
		for _, d := range dirs {
			if p, ok := shadowProblem(d, store, canonStore); ok {
				ps = append(ps, p)
			}
		}
	}
	return ps
}

// shadowProblem inspects one directory for a discovery arm that beats the
// user-config board: a local .furrow (reported — the board's own checkout gets
// the scope-less-reads phrasing, any other store the opt-out phrasing) or a
// pointer (reported only when it redirects AWAY from this board; a pointer TO
// the board reproduces the scope, so there is nothing to know). A pointer that
// leads to no board redirects nowhere: every command there fails, which is the
// same finding cwd gets (dirUnresolved) — but not while FURROW_DIR answers for
// every directory.
func shadowProblem(d, store, canonStore string) (core.Problem, bool) {
	local := filepath.Join(d, DirName)
	if holdsBoard(d) {
		if canonicalPath(local) == canonStore {
			if boardOwnScope(store) != "" {
				return core.Problem{}, false // the board's own default_repo reproduces the scope
			}
			return core.Problem{Severity: SevInfo, Code: "scope-shadowed", ID: d,
				Msg: fmt.Sprintf("%s holds the board's own .furrow — commands there run source=local, WITHOUT the board's repo scope (use -r to scope reads, or give the board a default_repo)", d)}, true
		}
		if board, ok := worktreeCopyOf(local); ok && canonicalPath(board) == canonStore {
			return worktreeCopyProblem(d, board), true
		}
		return core.Problem{Severity: SevInfo, Code: "scope-shadowed", ID: d,
			Msg: fmt.Sprintf("%s holds its own .furrow, which wins over the configured board there (nearest wins) — a deliberate opt-out, or a leftover", d)}, true
	}
	ptr := filepath.Join(d, PointerName)
	if fi, err := os.Stat(ptr); err != nil || fi.IsDir() {
		return core.Problem{}, false
	}
	res, err := resolvePointer(d, ptr)
	if err != nil {
		return dirUnresolved(d, err), os.Getenv(EnvDir) == ""
	}
	if canonicalPath(res.Dir) == canonStore {
		return core.Problem{}, false // a pointer TO this board reproduces the scope
	}
	return core.Problem{Severity: SevInfo, Code: "scope-shadowed", ID: d,
		Msg: fmt.Sprintf("%s holds a %s redirecting elsewhere, which wins over the configured board there (nearest wins)", d, PointerName)}, true
}

// worktreeCopyProblem is the shadow finding for a directory whose .furrow is a
// worktree copy of board. One builder, because the scope scan and the
// resolution probe can both meet the same directory and Doctor folds the two
// by equality.
func worktreeCopyProblem(d, board string) core.Problem {
	return core.Problem{Severity: SevInfo, Code: "scope-shadowed", ID: d,
		Msg: fmt.Sprintf("%s is a git worktree holding a copy of the board %s, which wins over the board there (nearest wins) — reads show the copy, writes and sync are refused (kind worktree-copy); set FURROW_DIR=%s there to reach the board", d, board, board)}
}

// dirUnresolved is the finding for a directory whose discovery fails with err.
// One builder, for the reason worktreeCopyProblem is one.
func dirUnresolved(dir string, err error) core.Problem {
	return core.Problem{Severity: core.SevError, Code: "dir-unresolved", ID: dir,
		Msg: fmt.Sprintf("no board resolves at %q: %v", dir, err)}
}

// boardOwnScope is the usable `default_repo` the board at store declares in its
// own config.toml, "" when it declares none. When there is one, reaching that
// board by local discovery keeps the repo scope, so the shadow finding has
// nothing to warn about — the same reasoning that already silences a pointer
// redirecting TO this board. It routes through applyBoardScope so the two can
// never disagree about what "usable" means (a bad shape, or "auto", scopes
// nothing).
func boardOwnScope(store string) string {
	cfg, _, err := loadBoardConfig(store)
	if err != nil {
		return ""
	}
	var res resolution
	applyBoardScope(&res, cfg)
	return res.DefaultRepo
}

// doctorResolutions simulates discovery at cwd (informational — cwd may
// legitimately be outside every scope, though not behind a pointer that leads
// nowhere) and at each asserted dir (an argument is an assertion: failing to
// resolve IS the problem). An asserted dir that does not exist was validated
// away by the CLI before this runs.
func doctorResolutions(r *DoctorReport, cwd string, assertDirs []string) []core.Problem {
	var ps []core.Problem
	probe := func(dir string, asserted bool) {
		res, err := discover(dir)
		dr := DoctorResolution{Dir: dir, Asserted: asserted}
		if err == nil {
			// discover() reads no config, so ask the board itself for the scope
			// it declares — otherwise doctor reports a scope the real commands
			// do not use. A config that fails to parse simply supplies nothing
			// (openAt is where a broken config is an error, not this probe).
			if cfg, _, cerr := loadBoardConfig(res.Dir); cerr == nil {
				applyBoardScope(&res, cfg)
			}
			dr.Resolved = true
			dr.Store, dr.Source, dr.ScopeRepo = res.Dir, res.Source, res.DefaultRepo
			if applyWorktreeCopy(&res); res.CopyOf != "" {
				ps = append(ps, worktreeCopyProblem(filepath.Dir(res.Dir), res.CopyOf))
			}
		} else if asserted {
			// "add it to a board's scopes" fits only the walk's plain give-up
			// with no override set. Otherwise the cause that decided speaks
			// (t-xr78, t-tsds): a FURROW_DIR, a .furrow/pointer the walk met (a
			// broken pointer is not "no pointer"), or a configured scope that
			// does enclose the dir (its board missing or no store) names itself in
			// discover's error; under FURROW_BOARD it is the give-up, minus "cd
			// into that scope" — an asserted dir does not move.
			p := dirUnresolved(dir, err)
			switch {
			case r.EnvDir != "" || walkFindsBoard(dir) || (r.EnvBoard == "" && configScopeEncloses(dir)):
			case r.EnvBoard != "":
				p = dirUnresolved(dir, envBoardGiveUp(dir, false))
			default:
				p.Msg = fmt.Sprintf("no board resolves at %q (no local .furrow, no pointer, no [[board]] scope encloses it) — add it to a board's scopes in %s", dir, r.Config)
			}
			ps = append(ps, p)
		} else if r.EnvDir == "" && walkFindsBoard(dir) {
			// The walk met a pointer that leads to no board. The other ways a
			// board can be named and not be there (an override, a [[board]]) are
			// findings of their own already.
			ps = append(ps, dirUnresolved(dir, err))
		}
		r.Resolutions = append(r.Resolutions, dr)
	}
	if cwd != "" {
		probe(cwd, false)
	}
	for _, d := range assertDirs {
		probe(d, true)
	}
	return ps
}

// sortDoctorProblems orders findings by severity (error, warn, info), then id,
// then message — lint's determinism rule with doctor's third level ranked last.
func sortDoctorProblems(ps []core.Problem) {
	rank := map[string]int{core.SevError: 0, core.SevWarn: 1, SevInfo: 2}
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Severity != ps[j].Severity {
			return rank[ps[i].Severity] < rank[ps[j].Severity]
		}
		if ps[i].ID != ps[j].ID {
			return ps[i].ID < ps[j].ID
		}
		return ps[i].Msg < ps[j].Msg
	})
}
