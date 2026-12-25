// The commit side's rules: which of the store's dirty files are furrow's to
// commit unnamed (machineSyncPath), how a dirty set splits into commit /
// pending bodies / foreign files (partitionSync, shared with autocommit), and
// the body-marker guard that refuses to commit a half-merged body.

package app

import (
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// partitionSync splits the dirty .furrow paths into what the auto-commit should
// stage. Machine-written files — the ALLOWLIST of shapes furrow itself writes,
// defined by machineSyncPath — are always committed: they are deterministic and
// complete by construction. A hand-edited bodies/<id>.md is committed only when
// it is brand-new (an add or `set --title` seed, still untracked) or explicitly opted in
// (opts.Bodies or opts.AllBodies); an otherwise-modified body is left
// uncommitted and returned in pendingBodies, so a shared checkout never sweeps a
// co-located operator's in-progress prose under the wrong author. Everything
// else — an editor swap file, a backup ~ — is FOREIGN: never committed (a push
// cannot be un-published), returned in foreign so the caller can disclose the
// skip instead of silently publishing junk (the old rule was "everything that
// is not a body", which pushed vim swaps). A crashed write's staging file is
// neither: it is furrow's own, and clearStaging's to remove.
// commitPaths are the pathspecs to stage; committedBodies/pendingBodies are
// affected ids and foreign is repo-relative paths, all sorted (nil when empty,
// so SyncProgress omits them).
func partitionSync(spec string, changes []gitrepo.Change, opts SyncOpts) (commitPaths, committedBodies, pendingBodies, foreign []string) {
	bodiesPrefix := specJoin(spec, "bodies/")
	named := make(map[string]bool, len(opts.Bodies))
	for _, id := range opts.Bodies {
		named[id] = true
	}
	for _, ch := range changes {
		if ch.Untracked && stagingPath(spec, ch.Path) {
			continue // furrow's own, never published and never foreign (clearStaging)
		}
		if body, isBody := strings.CutPrefix(ch.Path, bodiesPrefix); isBody && strings.HasSuffix(body, ".md") && !strings.Contains(body, "/") {
			id := strings.TrimSuffix(body, ".md")
			// A deleted body is never an operator's WIP: only rm / archive /
			// an emptied store removes one, so it rides with its shard.
			if ch.Untracked || ch.Deleted || opts.AllBodies || named[id] {
				commitPaths = append(commitPaths, ch.Path)
				committedBodies = append(committedBodies, id)
			} else {
				pendingBodies = append(pendingBodies, id)
			}
			continue
		}
		if machineSyncPath(spec, ch.Path) {
			commitPaths = append(commitPaths, ch.Path)
			continue
		}
		foreign = append(foreign, ch.Path)
	}
	sort.Strings(committedBodies)
	sort.Strings(pendingBodies)
	sort.Strings(foreign)
	return commitPaths, committedBodies, pendingBodies, foreign
}

// machineSyncPath says whether a dirty repo-relative path under the board dir
// (spec) is a file furrow itself writes, and so is always safe to auto-commit.
// The shapes are exactly what fsstore owns: the two shard kinds
// (tasks|epics/*.json), meta.json, config.toml, the board-level git
// dotfiles (.gitattributes is scaffolded by init; a hand-added .gitignore is
// the same board-level class), and attach's bodies/assets/ blobs. The archive/
// store nests the same shapes one level down — plus its bodies/*.md, which only
// `furrow archive` moves, so they are machine-written there. Top-level
// bodies/*.md is deliberately NOT here: that is the hand-editable class
// partitionSync routes through the body opt-in rules.
func machineSyncPath(spec, path string) bool {
	rel, ok := underSpec(spec, path)
	if !ok {
		return false
	}
	if arel, isArchive := strings.CutPrefix(rel, "archive/"); isArchive {
		if body, isBody := strings.CutPrefix(arel, "bodies/"); isBody && strings.HasSuffix(body, ".md") && !strings.Contains(body, "/") {
			return true // an archived body moves only by `furrow archive`
		}
		return machineSyncRel(arel)
	}
	return machineSyncRel(rel)
}

// specJoin joins a store-relative path onto the board's repo-relative pathspec
// (spec, from Repo.DirSpec). spec is "." when the store IS the git toplevel —
// a board repo cloned as a repo's .furrow, the layout `furrow init` accepts
// there — and git prints such a store's paths bare ("bodies/t-x.md"), which
// "./bodies/" never prefixes: sync and autocommit then called every shard
// foreign and committed nothing. underSpec is the CutPrefix twin.
func specJoin(spec, rel string) string {
	if spec == "." || spec == "" {
		return rel
	}
	return spec + "/" + rel
}

func underSpec(spec, path string) (string, bool) {
	if spec == "." || spec == "" {
		return path, true
	}
	return strings.CutPrefix(path, spec+"/")
}

// stagingPath says whether a dirty path under the board is a staging file of
// furrow's own atomic write: os.CreateTemp's ".tmp-<digits>" (fsstore's
// tempPrefix) in a directory the store writes into — its root, tasks/,
// epics/, bodies/ or bodies/assets/, or the same under archive/. One is left
// only by a writer killed between writing it and renaming it over its target
// (4 of 210 syncs killed with -9, t-v565), and the write it staged is one the
// next holder of the board lock undoes or never saw begin.
func stagingPath(spec, path string) bool {
	rel, ok := underSpec(spec, path)
	if !ok {
		return false
	}
	dir, file := pathpkg.Split(strings.TrimPrefix(rel, "archive/"))
	switch dir {
	case "", "tasks/", "epics/", "bodies/", "bodies/assets/":
	default:
		return false
	}
	n, ok := strings.CutPrefix(file, ".tmp-")
	return ok && n != "" && strings.Trim(n, "0123456789") == ""
}

// clearStaging removes the staging files in changes (stagingPath), and only
// while this process holds the board lock: every furrow writer stages under
// it, so none is midway and the file is no one's. Without the lock (a
// filesystem that cannot lock) one may be a live writer's, and it is left.
// partitionSync never calls one foreign: they were, and every sync after a
// killed one told the operator to delete them.
func (a *App) clearStaging(top, spec string, changes []gitrepo.Change) {
	if a.boardLock == nil {
		return
	}
	for _, ch := range changes {
		if ch.Untracked && stagingPath(spec, ch.Path) {
			_ = os.Remove(filepath.Join(top, filepath.FromSlash(ch.Path)))
		}
	}
}

// machineSyncRel is machineSyncPath's per-store rule, on a path relative to one
// store root (the board dir or its archive/).
func machineSyncRel(rel string) bool {
	switch rel {
	case "meta.json", "config.toml", ".gitattributes", ".gitignore":
		return true
	}
	dir, file, found := strings.Cut(rel, "/")
	if !found {
		return false
	}
	switch dir {
	case "tasks", "epics":
		return strings.HasSuffix(file, ".json") && !strings.Contains(file, "/")
	case "bodies":
		// attach's blobs; bodies/*.md is the caller's hand-editable class. A
		// `.tmp-*` under assets/ is a crashed write's staging file, never a
		// blob to publish (t-rns9).
		asset, isAsset := strings.CutPrefix(file, "assets/")
		return isAsset && !strings.Contains(asset, "/") && !strings.HasPrefix(asset, ".tmp-")
	}
	return false
}

// guardBodyMarkers refuses to auto-commit a body that still carries git conflict
// markers. It is the PREVENTION half of the conflict-marker rule; `furrow lint`'s
// conflict-marker finding is the DETECTION half, for a board that already has one.
//
// The two halves are not redundant: a failed autostash re-apply leaves markers in
// the working tree (git merges the stash in and keeps what conflicts), and the very
// next sync would sweep that body into a commit — at which point the corruption is
// on every other machine and in git history, which cannot be un-published. Lint
// tells you afterwards; this refuses beforehand.
//
// Validation (exit 2, do-not-retry): the fix is an edit, not a re-run. marked
// lists the refused ids (sorted) beside the error, so the caller can report
// them as the pending bodies they are.
func (a *App) guardBodyMarkers(ids []string) (marked []string, err error) {
	type markedBody struct {
		ID    string `json:"id"`
		Path  string `json:"path"`
		Lines []int  `json:"lines"`
	}
	bad := []markedBody{}
	for _, id := range ids {
		body, err := a.Store.LoadBody(id)
		if err != nil {
			return nil, err
		}
		if lines := core.ConflictMarkerLines(body); len(lines) > 0 {
			bad = append(bad, markedBody{ID: id, Path: core.BodyPath(id), Lines: lines})
			marked = append(marked, id)
		}
	}
	if len(bad) == 0 {
		return nil, nil
	}
	sort.Strings(marked)
	named := make([]string, len(bad))
	for i, b := range bad {
		named[i] = fmt.Sprintf("%s (line %s)", b.Path, joinInts(b.Lines))
	}
	return marked, &core.Error{
		Code: core.CodeValidation,
		Kind: core.KindBodyConflictMarker,
		Msg: fmt.Sprintf("refusing to commit %d body file(s) still carrying git conflict markers: %s — "+
			"a half-merged body is half a progress record, and a commit cannot be un-published. Resolve the "+
			"markers (the other half is often still in `git stash`), then re-run furrow sync",
			len(bad), strings.Join(named, ", ")),
		Details: map[string]any{"bodies": bad},
	}
}
