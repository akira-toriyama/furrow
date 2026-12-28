package app

import (
	"fmt"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// A WORKTREE COPY is the `.furrow` a linked git worktree checks out of a repo
// whose main worktree holds a configured board (a `[[board]]` path, or
// FURROW_BOARD). The walk finds the copy first (nearest wins), so every command
// run in that worktree reads the copy as of its branch and, before this guard,
// wrote it: the write landed on the topic branch, `furrow sync` rebased that
// branch onto its upstream and pushed it, and the board saw none of it until
// the branch merged — by plain git merge, where a shard both sides wrote is a
// conflict (measured 2026-12-13 on a scratch board; no command said a word).
//
// The guard is narrower than "any linked worktree" on purpose. A repo-local
// board with no `[[board]]` naming it is carried by its branches — a task
// written on a worktree's branch and merged with it is that layout working —
// so it is left alone. Only where the machine's own config says "the board is
// THAT store" is a second checkout of it a copy.
//
// Contract: reads answer from the copy, behind a stderr warning; every store
// write, `sync` and `config set` are refused (kind worktree-copy, the board's
// path in candidates). FURROW_DIR is the way out in both directions — at the
// board to reach it, at the copy to write the copy on purpose — because an
// explicit FURROW_DIR is not the walk and is never judged here.

// worktreeCopyOf returns the configured board that store is a worktree copy
// of. It runs no git and never fails: anything it cannot read (a bare repo, a
// separate git dir, an unreadable user config) is "not a copy", since refusing
// writes on a guess would break a board that works.
func worktreeCopyOf(store string) (board string, ok bool) {
	top, found := nearestGitDir(filepath.Dir(store))
	if !found {
		return "", false
	}
	_, common, found := gitDirs(top)
	if !found || common == "" || filepath.Base(common) != ".git" {
		return "", false // not a linked worktree, or one of a repo with no main worktree
	}
	rel, err := filepath.Rel(top, store)
	if err != nil {
		return "", false
	}
	boards, cfgDir, _, err := loadGlobalBoards()
	if err != nil {
		return "", false
	}
	canonStore := canonicalPath(store)
	canonMain := canonicalPath(filepath.Join(filepath.Dir(common), rel))
	for i := range boards {
		p, err := resolvePathRelTo(cfgDir, boards[i].Path)
		if err != nil {
			continue
		}
		switch canonicalPath(p) {
		case canonStore:
			return "", false // this checkout is itself the configured board
		case canonMain:
			board = p
		}
	}
	return board, board != ""
}

// applyWorktreeCopy marks a store the walk found as a worktree copy. Only the
// local arm is judged: every other arm was pointed at its store by
// configuration.
func applyWorktreeCopy(res *resolution) {
	if res.Source != SourceLocal {
		return
	}
	board, ok := worktreeCopyOf(res.Dir)
	if !ok {
		return
	}
	res.CopyOf = board
}

// CopyWarning is what a read says of a worktree copy, "" outside one. It is
// not among ScopeWarnings, which every command prints as it opens the board: a
// refused write says the same thing in its error, and said it twice.
func (a *App) CopyWarning() string {
	if a.CopyOf == "" {
		return ""
	}
	return fmt.Sprintf(
		"%s is a git worktree's copy of the board %s: reads here show the copy as of this branch, and writes and sync are refused — set FURROW_DIR=%s to reach the board",
		a.Dir, a.CopyOf, a.CopyOf)
}

// worktreeCopyErr is the refusal a write, a sync or a config edit gets in a
// worktree copy. action names what was refused ("write", "sync", …).
func worktreeCopyErr(action, store, board string) *core.Error {
	return &core.Error{
		Code: core.CodeValidation,
		Kind: core.KindWorktreeCopy,
		Msg: fmt.Sprintf(
			"%s refused: %s is a git worktree's copy of the board %s, so it would land on this worktree's branch and not on the board; nothing was changed — set FURROW_DIR=%s to reach the board (FURROW_DIR=%s writes the copy on purpose)",
			action, store, board, board, store),
		Details:    map[string]any{"store": store, "board": board},
		Candidates: []string{board},
	}
}

// refuseInCopy is the gate for what reaches no store write that would refuse:
// the writes outside the store (sync's git ritual, config.toml) and the previews
// (refuseUnwritable). nil outside a worktree copy.
func (a *App) refuseInCopy(action string) error {
	if a.CopyOf == "" {
		return nil
	}
	return worktreeCopyErr(action, a.Dir, a.CopyOf)
}
