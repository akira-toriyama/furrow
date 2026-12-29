package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// GlobalBoard is one entry of the user-level central-board config: a single
// central .furrow that backs many repos WITHOUT a per-repo .furrow-pointer.toml.
// Several boards may be configured ([[board]] is an array of tables); the app
// layer activates whichever board's scope most specifically encloses the cwd.
// The config is read from ${XDG_CONFIG_HOME:-~/.config}/furrow/config.toml (the
// path is the app layer's job to compute, like Load and LoadPointer take a path).
type GlobalBoard struct {
	Entry  int      // the entry's place in the file, from 1 — what a message calls "[[board]] #N"
	Path   string   // path to the central .furrow (~, relative to the config file, or absolute)
	Scopes []string // activate only when cwd is under one of these dirs (at least one, post-clamp)
	// Repo is the board's scope repo: "auto" (derive owner/repo from the
	// enclosing checkout's git origin URL, worktree-aware, with a ghq-style path
	// fallback) | "" (none) | a literal owner/repo. The app layer derives it —
	// config only carries the mode.
	Repo       string
	AutoFilter bool // auto-filter reads by the board repo; defaults to true when omitted
	// AutoCommit, when true, makes every mutating furrow command git-commit the
	// board's .furrow/ afterwards (best-effort, no push) — the standalone-board
	// backup guarantee turned into a tool behavior. It lives here (per-machine
	// user config), NOT in the board's committed config.toml, so one operator's
	// choice never propagates to every clone or to CI. It is keyed by Path: the
	// app layer applies it whenever it opens that store, not only when this
	// entry's scope resolved the command. Default false.
	AutoCommit bool
}

// boardTable is the user config's one table, and the only array of tables in
// any of furrow's files.
const boardTable = "board"

// Global is the user-level config as read: the [[board]] entries, clamped,
// never rejected — the file is ambient to every repo on the machine.
type Global struct {
	Boards []GlobalBoard
	// Entries are the same entries before the clamp drops any, for a check this
	// package cannot make (repo's shape): a mistake in an entry that is dropped
	// for another one must not surface only once that other one is fixed.
	Entries []UserBoardEntry
}

type rawGlobal struct {
	Boards []rawBoard `toml:"board"`
}

type rawBoard struct {
	Path   string   `toml:"path"`
	Scopes []string `toml:"scopes"`
	Repo   string   `toml:"repo"`
	// AutoFilter is a pointer so an omitted key is distinguishable from an
	// explicit false: nil clamps to the true default, set honors the value.
	AutoFilter *bool `toml:"auto_filter"`
	// AutoCommit defaults FALSE, so a plain bool suffices (the zero value is the
	// default) — unlike AutoFilter, no omitted-vs-explicit-false distinction is
	// needed.
	AutoCommit bool `toml:"autocommit"`
}

// fileBoard is a decoded entry with its place in the file, from 1. The number
// travels with the entry because entries are dropped on the way: counted again
// from what is left, "[[board]] #1" named two different tables (t-mh2d).
type fileBoard struct {
	rawBoard
	entry int
}

// inFileOrder numbers entries nothing has been dropped from.
func inFileOrder(boards []rawBoard) []fileBoard {
	out := make([]fileBoard, 0, len(boards))
	for i, b := range boards {
		out = append(out, fileBoard{rawBoard: b, entry: i + 1})
	}
	return out
}

// LoadGlobal parses the user-level furrow config at path: its [[board]]
// entries (nil when there is no usable default board).
//
// Unlike LoadPointer (which fails loud on a missing board, because a pointer is
// an explicit per-repo redirect), the central board is CLAMP-DON'T-REJECT like
// Load: it is ambient and affects every repo, so a half-written file must never
// break furrow in an unrelated directory. Specifically:
//   - a missing/empty file (no [[board]]) yields no board, with no warning.
//   - TOML that does not PARSE (a syntax error) is an error naming the file and
//     the line — nothing can be salvaged from a file with no readable structure.
//   - an unknown key is ignored with a warning naming the file, line, and key
//     (strict decode, same as Load).
//   - a TYPE error is NOT a file-wide error: the file is re-read leniently and
//     only the [[board]] entries whose keys hold the wrong type are dropped,
//     each with a warning naming the file, entry, and key. A wrong-typed value
//     in one board must not take furrow down for every repo on the machine —
//     that is the policy the paragraph above declares, applied to the failure
//     mode it used to miss.
//   - each surviving [[board]] is clamped on its own: an entry with no path, or
//     no scopes once blank strings are pruned, is dropped with a warning.
//   - if every entry is dropped the result is no board, with the warnings.
//
// Resolving each board path, selecting the most specific scope, and checking
// that the chosen board exists are the caller's job (only the app layer knows
// cwd and the config file's directory).
func LoadGlobal(path string) (*Global, []string, error) {
	// #nosec G304 -- path is furrow's own user-level config location
	// (~/.config/furrow/config.toml), resolved by the app layer, not attacker-supplied.
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &Global{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return LoadGlobalBytes(data, path)
}

// LoadGlobalBytes is LoadGlobal over in-memory content — the validation half
// of `config set --user`.
func LoadGlobalBytes(data []byte, path string) (*Global, []string, error) {
	data = withoutBOM(data)
	var r rawGlobal
	unknown, err := decodeStrict(data, &r, path)
	if err != nil {
		if err := wellFormed(data, path); err != nil {
			return nil, nil, err
		}
		// A type error somewhere in the file. Salvage what still reads: the
		// lenient pass below drops only the broken entries and keys.
		entries, warn, salvageErr := salvageGlobal(data, path)
		if salvageErr != nil {
			return nil, nil, atLine(path, salvageErr)
		}
		boards, clampWarn := clampGlobalBoards(entries, path)
		return &Global{Boards: boards, Entries: userEntries(entries, data)}, append(warn, clampWarn...), nil
	}
	entries := inFileOrder(r.Boards)
	boards, warn := clampGlobalBoards(entries, path)
	return &Global{Boards: boards, Entries: userEntries(entries, data)}, append(unknown, warn...), nil
}

// salvageGlobal is the lenient second pass behind LoadGlobal: it re-reads the
// file as untyped TOML and coerces each [[board]] entry field by field,
// dropping ONLY the entries that hold a wrong-typed value (with a warning
// naming the file, entry, and key) so the healthy boards survive. A top-level
// key that is not `board` warns as unknown, as the strict path warns.
// Positions are gone on this path — go-toml reports them only while decoding
// into the typed struct, which is what just failed — so the warnings name the
// entry by index instead of by line.
func salvageGlobal(data []byte, path string) ([]fileBoard, []string, error) {
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, nil, err
	}
	var warn []string
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		if key != "board" {
			warn = append(warn, fmt.Sprintf("%s: unknown key %q; ignored", path, key))
		}
	}
	entries, w := salvageBoards(doc["board"], path)
	return entries, append(warn, w...), nil
}

// salvageBoards coerces the untyped `board` value of a salvaged document.
func salvageBoards(v any, path string) ([]fileBoard, []string) {
	var items []any
	switch v := v.(type) {
	case nil:
		return nil, nil
	case []any: // [[board]] array of tables
		items = v
	case []map[string]any: // go-toml may type a homogeneous array this way
		for _, m := range v {
			items = append(items, m)
		}
	default:
		return nil, []string{fmt.Sprintf("%s: `board` is not a [[board]] table; ignoring it", path)}
	}
	var entries []fileBoard
	var warn []string
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			warn = append(warn, fmt.Sprintf("%s: [[board]] #%d is not a table; ignoring this board", path, i+1))
			continue
		}
		b, w := coerceBoard(m, path, i+1)
		warn = append(warn, w...)
		if b != nil {
			entries = append(entries, fileBoard{rawBoard: *b, entry: i + 1})
		}
	}
	return entries, warn
}

// coerceBoard converts one untyped [[board]] table into a rawBoard. A key
// holding the wrong type poisons the ENTRY, not the file (nil + a warning
// naming file, entry number, and key); an unknown key only warns, exactly like
// the strict path — just without a line number.
func coerceBoard(m map[string]any, path string, n int) (*rawBoard, []string) {
	var b rawBoard
	var warn []string
	bad := func(key string) (*rawBoard, []string) {
		return nil, append(warn, fmt.Sprintf("%s: [[board]] #%d: key %q has the wrong type; ignoring this board", path, n, key))
	}
	for _, key := range slices.Sorted(maps.Keys(m)) {
		v := m[key]
		switch key {
		case "path":
			s, ok := v.(string)
			if !ok {
				return bad(key)
			}
			b.Path = s
		case "scopes":
			items, ok := v.([]any)
			if !ok {
				return bad(key)
			}
			for _, it := range items {
				s, ok := it.(string)
				if !ok {
					return bad(key)
				}
				b.Scopes = append(b.Scopes, s)
			}
		case "repo":
			s, ok := v.(string)
			if !ok {
				return bad(key)
			}
			b.Repo = s
		case "auto_filter":
			f, ok := v.(bool)
			if !ok {
				return bad(key)
			}
			b.AutoFilter = &f
		case "autocommit":
			c, ok := v.(bool)
			if !ok {
				return bad(key)
			}
			b.AutoCommit = c
		default:
			warn = append(warn, fmt.Sprintf("%s: [[board]] #%d: unknown key %q; ignored", path, n, key))
		}
	}
	return &b, warn
}

// clampGlobalBoards applies the per-entry clamp rules shared by the strict and
// salvage decode paths: no path or no scopes drops the entry with a warning,
// and an omitted auto_filter defaults to true.
func clampGlobalBoards(entries []fileBoard, path string) ([]GlobalBoard, []string) {
	var boards []GlobalBoard
	var warn []string
	for _, b := range entries {
		if b.Path == "" {
			warn = append(warn, fmt.Sprintf("%s: [[board]] #%d has no path; ignoring it", path, b.entry))
			continue
		}
		scopes := nonBlank(b.Scopes)
		if len(scopes) == 0 {
			warn = append(warn, fmt.Sprintf("%s: [[board]] %q has no scopes; ignoring it", path, b.Path))
			continue
		}
		autoFilter := b.AutoFilter == nil || *b.AutoFilter
		boards = append(boards, GlobalBoard{Entry: b.entry, Path: b.Path, Scopes: scopes, Repo: b.Repo, AutoFilter: autoFilter, AutoCommit: b.AutoCommit})
	}
	return boards, warn
}

// nonBlank returns the non-empty elements of ss, or nil when none remain. The
// result is a fresh slice, so callers never alias the decoded TOML.
func nonBlank(ss []string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// UserBoardEntry is a [[board]] entry in FILE ORDER, unclamped — what `config
// set --user` resolves a --board ref against and what maps a ref to the entry
// index the surgical editor targets. Clamping would shift indices off the
// file's own order, so this projection deliberately skips it; a file that does
// not decode STRICTLY (type errors included) is an error here — the writer
// refuses to edit a document it cannot fully read, where the reader would
// salvage.
type UserBoardEntry struct {
	Path   string
	Scopes []string
	Repo   string
	// RepoLine is the line the entry's repo key is on, from 1: 0 where the
	// entry has none, or holds it in an inline table.
	RepoLine int
}

// UserBoardEntries parses the user config's [[board]] entries for the writer:
// strict, file-ordered, unclamped. A missing file is (nil, nil) — nothing to
// edit is the caller's message to give.
func UserBoardEntries(data []byte, path string) ([]UserBoardEntry, error) {
	data = withoutBOM(data)
	var r rawGlobal
	if _, err := decodeWhole(data, &r, path); err != nil {
		return nil, err
	}
	return userEntries(inFileOrder(r.Boards), data), nil
}

// userEntries projects the decoded entries of data.
func userEntries(boards []fileBoard, data []byte) []UserBoardEntry {
	lines := strings.Split(string(data), "\n")
	out := make([]UserBoardEntry, 0, len(boards))
	for _, b := range boards {
		e := UserBoardEntry{Path: b.Path, Scopes: b.Scopes, Repo: b.Repo}
		if start, end, ok := arrayTableSpan(lines, boardTable, b.entry-1); ok {
			if n, ok := findKeyLine(lines, start, end, "repo"); ok {
				e.RepoLine = n + 1
			}
		}
		out = append(out, e)
	}
	return out
}
