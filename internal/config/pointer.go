package config

import (
	"fmt"
	"os"
	"strings"
)

// Pointer is a repo-local .furrow-pointer.toml: it redirects furrow at a central
// board and optionally scopes every command to one repo. It is the central-board
// counterpart to a repo-local .furrow.
type Pointer struct {
	Board string // path to the central .furrow (relative to the pointer file, ~, or absolute)
	// DefaultRepo scopes the repo to one owner/repo: where `add` files a task
	// (or, beside an explicit -r elsewhere, who works it) and auto-filtered on
	// reads. "auto" derives it from the
	// pointer's checkout (git origin URL); "" = redirect only.
	DefaultRepo string
}

type rawPointer struct {
	Board       string `toml:"board"`
	DefaultRepo string `toml:"default_repo"`
}

// pointerHolds ends every error about a pointer's text. A pointer has two keys,
// so an error has room for both.
const pointerHolds = "a pointer holds board = \"<path to the central .furrow>\" and, optionally, default_repo = \"<owner/repo>\""

// LoadPointer parses a .furrow-pointer.toml. Unlike LoadBytes it does NOT
// clamp the essentials: a pointer with no board is useless and a malformed
// pointer must fail loudly rather than silently send writes to the wrong
// store. Every error names the file, so a caller adds no path of its own. The
// warnings are stderr-bound notes: any unknown key (strict decode, named with
// its line, same as LoadBytes — a typo'd optional key must not vanish silently
// even here).
// Resolving the board path (relative/~/abs) and checking it exists is the
// caller's job — only the caller knows the pointer file's directory.
func LoadPointer(path string) (*Pointer, []string, error) {
	// #nosec G304 -- path is a furrow .furrow-pointer.toml discovered by the
	// app layer walking up from cwd, not attacker-supplied.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var r rawPointer
	warn, err := decodeWhole(withoutBOM(data), &r, path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w — %s", err, pointerHolds)
	}
	if r.Board == "" {
		err := fmt.Errorf("%s: pointer is missing required key `board` — %s", path, pointerHolds)
		if len(warn) > 0 { // the key may be there, misspelled
			err = fmt.Errorf("%w; %s", err, strings.Join(warn, "; "))
		}
		return nil, nil, err
	}
	return &Pointer{Board: r.Board, DefaultRepo: r.DefaultRepo}, warn, nil
}
