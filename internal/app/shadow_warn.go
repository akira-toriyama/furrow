package app

import (
	"fmt"
	"path/filepath"
)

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

// UnscopedDraftNote words the stderr line for an `add` that drafted n tasks
// WITHOUT --draft, in two cases: on a board no scope declaration reaches — a
// repo-local board (or FURROW_DIR) whose config.toml sets no usable
// default_repo — and where "auto" found no enclosing git repo (DraftExits),
// which nothing else on the run says. It returns "" for any other declared
// scope: an "auto" that failed inside a checkout has already warned on this run
// that new tasks are drafts, and `repo = ""` is the operator's own --draft.
//
// Before t-368k this path said nothing: the add printed `added <id>`, the
// task carried no repos line, and the first sign was `drafts: N` in `brief` —
// or, once a default_repo arrived, the draft leaving `ls` — while the same
// draft made through a central board's failed "auto" was announced.
func (a *App) UnscopedDraftNote(n int) string {
	if n == 0 || a.ScopeDeclared && a.DraftExits == "" {
		return ""
	}
	what := "added as a draft"
	if n > 1 {
		what = fmt.Sprintf("%d tasks added as drafts", n)
	}
	what += " (no repo attached): "
	if a.DraftExits != "" {
		return what + "no git repo encloses this directory — " + a.DraftExits
	}
	// -r comes first and the config key carries its condition: a clone of a
	// board that backs many repos opens as a repo-local board too (a cloud
	// session's checkout of the central board), and there a default_repo
	// would file every repo's tasks under one.
	return what + "this board sets no default_repo — pass -r <owner/repo>, or where every task on this board belongs to one repo, `furrow config set default_repo <owner/repo>` makes it the default for every add"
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
