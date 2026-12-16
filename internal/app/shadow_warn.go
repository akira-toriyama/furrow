package app

import "path/filepath"

// ShadowedDraftWarning explains a bare `add` that just DRAFTED because it ran
// from inside a configured board's own tree: there, plain local discovery
// (source=local) wins over the `[[board]]` entry and carries none of its repo
// scope, so the task lands with `repos: []` and no error — the operator finds
// out at `ls -q is:draft --all-repos`, sessions later. `furrow doctor` already detects the
// layout (code `scope-shadowed`); this is the same finding raised at the
// moment it actually bites. Returns "" whenever the situation does not apply.
//
// The check is deliberately the cheap inverse of doctor's scanShadows: instead
// of walking the filesystem it compares the RESOLVED store (a.Dir) against the
// configured board paths, and only for a mutation that really produced a
// draft — so the common paths pay one user-config read at most, and only on
// the failure being warned about. Everything is best-effort: a config that
// cannot be read must not fail an `add` that already succeeded.
//
// A `[[board]]` entry that declares no repo (repo = "") is skipped: reaching
// that board through the user-config arm would have attached nothing either,
// so local resolution lost nothing. A board whose own config.toml names a
// default_repo never gets here at all — applyBoardScope attaches the repo and
// the task is not a draft.
func (a *App) ShadowedDraftWarning(cwd string) string {
	if a.Source != SourceLocal {
		return ""
	}
	boards, cfgDir, _, err := loadGlobalBoards()
	if err != nil || len(boards) == 0 {
		return ""
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	cdir := canonicalPath(abs)
	canonStore := canonicalPath(a.Dir)
	for i := range boards {
		b := &boards[i]
		if b.Repo == "" {
			continue
		}
		board, err := resolvePathRelTo(cfgDir, b.Path)
		if err != nil {
			continue
		}
		if canonicalPath(board) != canonStore {
			// A DIFFERENT nearer store shadowing the board is nearest-wins
			// working as documented (a deliberate opt-out, or a leftover doctor
			// reports); only the board's own tree loses its own scope silently.
			continue
		}
		for _, s := range boardScopes(b, board) {
			if _, ok, scopeErr := canonicalScopeUnder(cdir, cfgDir, s); scopeErr == nil && ok {
				return "warning: drafted — this directory is inside the board's own tree, so discovery ran source=local WITHOUT the [[board]] repo scope; run from the scope root, pass -r <repo>, or give the board a default_repo (`furrow doctor`: scope-shadowed)"
			}
		}
	}
	return ""
}

// HiddenBoard returns the configured central board that this App's
// repo-local board hides from cwd ("" = none): discovery found a local
// .furrow first (nearest wins), and with it gone, a `[[board]]` scope — or
// FURROW_BOARD's — would have resolved cwd to that other store. A writing
// command says so every time (t-n2sj): the layout is either a deliberate
// opt-out or a leftover from before the central board was configured, the
// write is exit 0 either way, and in the second case it lands on a board
// nobody reads. `furrow doctor` reports the same layout as scope-shadowed.
//
// The board's own checkout is not this case — the store is the same one, and
// only its repo scope is lost (ShadowedDraftWarning) — and neither is a
// worktree copy, whose writes are refused outright. Best-effort like its
// sibling: a user config that cannot be read hides nothing it can name.
func (a *App) HiddenBoard(cwd string) string {
	if a.Source != SourceLocal || a.CopyOf != "" {
		return ""
	}
	boards, cfgDir, _, err := loadGlobalBoards()
	if err != nil || len(boards) == 0 {
		return ""
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	winner, store, _ := pickBoard(boards, cfgDir, canonicalPath(abs))
	if winner == nil || canonicalPath(store) == canonicalPath(a.Dir) {
		return ""
	}
	return store
}
