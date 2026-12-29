package app

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v12/internal/config"
)

// BoardEntry is one configured board, as `furrow doctor` prints it
// (DoctorBoard). Store and Scopes are resolved to absolute paths (~ expanded,
// relative paths anchored at the config file's directory — mechanical
// normalization, still cwd-independent); Repo stays as DECLARED, because
// "auto" cannot resolve to an owner/repo without a checkout to derive it from.
// The vocabulary and schema keys are `furrow board`'s own (shared embedded
// structs), so one parser reads both views. When Exists is false the
// vocabulary is EMPTY, not defaults — furrow reports what it read, never what
// it guesses — and the schema triple reads unreadable; Exists tells a missing
// board apart from a present-but-corrupt one.
type BoardEntry struct {
	Store  string   `json:"store"`  // absolute .furrow path, as configured
	Scopes []string `json:"scopes"` // directories this board activates under, resolved
	Repo   string   `json:"repo"`   // declared scope repo: "auto" | "" | owner/repo
	Exists bool     `json:"exists"` // a furrow store is present at Store
	// OnDisk: a directory sits at Store, store or not — so a non-store
	// directory reads as such, not as "missing (not on disk)". Emitted, because
	// the human line told "unreadable" from "missing" by it while the JSON
	// reader saw exists:false for both.
	OnDisk bool `json:"on_disk"`
	// Mode is the board's own config.toml, and "" when that was not read.
	Mode string `json:"mode"` // shared|standalone
	// AutoCommit is the user config's, so it is known of a missing board too:
	// the [[board]] entry's key, and false for a board no entry names
	// (applyStoreAutoCommit gives the commands the same answer).
	AutoCommit bool `json:"autocommit"`
	BoardVocab
	SchemaTriple
	app *App // the board as the probe opened it, for doctor to load; nil when it did not open
}

// resolveBoardEntry resolves one [[board]]'s store and scope paths against the
// config file's directory and probes it. A store path that will not resolve
// drops the board (ok=false); a scope that will not resolve drops just that
// scope — clamp-don't-reject either way, never fatal. Doctor wraps the
// warnings as global-config-clamp problems.
func resolveBoardEntry(cfgDir string, b config.GlobalBoard, present func(string) bool) (BoardEntry, []string, bool) {
	store, err := resolvePathRelTo(cfgDir, b.Path)
	if err != nil {
		return BoardEntry{}, []string{fmt.Sprintf("ignoring central board %q: %v", b.Path, err)}, false
	}
	var warn []string
	scopes := []string{}
	for _, s := range b.Scopes {
		sp, serr := resolvePathRelTo(cfgDir, s)
		if serr != nil {
			warn = append(warn, fmt.Sprintf("board %q: ignoring scope %q: %v", b.Path, s, serr))
			continue
		}
		scopes = append(scopes, sp)
	}
	return probeBoardEntry(store, scopes, b, present), warn, true
}

// probeBoardEntry probes one board. A missing directory (or one whose
// config.toml cannot even parse) keeps the empty vocabulary and the unreadable
// triple; a present board is opened exactly like discovery would open it
// (config clamp included) and reports the same vocabulary and the same folded
// hot+archive schema state as `furrow board` on that board. present is the
// arm's own acceptance test, so the probe agrees with discovery: a configured
// path must name a store (isStoreDir — a non-store directory would report a
// fresh, writable, empty board, t-tsds), while a store discovery already
// opened (the walk's local .furrow) only has to be on disk (isDir).
func probeBoardEntry(store string, scopes []string, b config.GlobalBoard, present func(string) bool) BoardEntry {
	e := BoardEntry{
		Store:        store,
		Scopes:       scopes,
		Repo:         b.Repo,
		OnDisk:       isDir(store),
		AutoCommit:   b.AutoCommit,
		BoardVocab:   emptyVocab(),
		SchemaTriple: schemaTriple(0, SchemaUnreadable, nil),
	}
	if !present(store) {
		return e
	}
	e.Exists = true
	a, err := openAt(store)
	if err != nil {
		e.SchemaErr = err
		return e
	}
	e.app = a
	e.Mode = a.Cfg.Mode
	e.BoardVocab = a.boardVocab()
	e.SchemaTriple = a.schemaState()
	return e
}

// emptyVocab is the vocabulary of a board that could not be read: empty
// collections (never null — the deterministic-output rule), zero scalars. NOT
// config defaults: reporting defaults for a board we never opened would be a
// guess dressed as a fact.
func emptyVocab() BoardVocab {
	return BoardVocab{
		Lanes:            []string{},
		NextLanes:        []string{},
		Terminal:         []string{},
		StartIgnoreLanes: []string{},
		DueIgnoreLanes:   []string{},
		EpicLanes:        []string{},
		EpicClosedLanes:  []string{},
		MetaKeys:         map[string]config.MetaKey{},
	}
}
