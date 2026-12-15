package config

import (
	"fmt"
	"os"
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

// LoadPointer parses a .furrow-pointer.toml. Unlike config.Load it does NOT
// clamp the essentials: a pointer with no board is useless and a malformed
// pointer must fail loudly rather than silently send writes to the wrong
// store. The warnings are stderr-bound notes: any unknown key (strict decode,
// named with its line, same as Load — a typo'd optional key must not vanish
// silently even here).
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
	warn, err := decodeStrict(data, &r, path)
	if err != nil {
		return nil, nil, fmt.Errorf("malformed pointer TOML: %w", err)
	}
	if r.Board == "" {
		return nil, nil, fmt.Errorf("pointer is missing required key `board`")
	}
	return &Pointer{Board: r.Board, DefaultRepo: r.DefaultRepo}, warn, nil
}
