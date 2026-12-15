package app

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// Repo resolution. A repo argument (-r/--repo, repo --add/--rm) is either a
// full owner/repo or a short name; short names resolve against the board's
// repo universe — the union of every task's repos and assignee repo and the
// board-derived repos (App.BoardRepos). Resolution is strict: an ambiguous or
// unresolvable short name is a validation error carrying the candidates, never
// a silent guess.

// repoUniverse is the short-name resolution universe for an index: every repo
// any task carries — in its repos or as its assignee repo, which may be a repo
// no task belongs to — unioned with the board-derived repos, sorted+deduped.
func repoUniverse(idx *core.Index, boardRepos []string) []string {
	set := map[string]bool{}
	for i := range idx.Tasks {
		for _, r := range idx.Tasks[i].Repos {
			set[r] = true
		}
		if r := idx.Tasks[i].AssigneeRepo; r != "" {
			set[r] = true
		}
	}
	for _, r := range boardRepos {
		set[r] = true
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// resolveRepoIn resolves one repo argument against the universe: a unique
// match (full or short form; case-insensitive, at a "/" boundary) resolves to
// the universe's canonical casing; an unmatched full owner/repo shape passes
// through verbatim (that is how a repo's first task gets attached); an
// ambiguous short name is a validation error carrying the candidates, and an
// unresolvable one is a plain validation error. id tags the error's task.
func resolveRepoIn(arg, id string, universe []string) (string, error) {
	m := core.RepoMatches(arg, universe)
	switch {
	case len(m) == 1:
		return m[0], nil
	case len(m) > 1:
		return "", &core.Error{
			Code:       core.CodeValidation,
			Kind:       core.KindRepoAmbiguous,
			Subject:    id,
			Msg:        fmt.Sprintf("repo %q is ambiguous (matches %s); use the full owner/repo form", arg, strings.Join(m, ", ")),
			Candidates: m,
		}
	case core.IsRepoShaped(arg):
		return arg, nil
	default:
		// The known universe rides along as candidates — the same machine-
		// readable did-you-mean an unknown --lane lane gets (the configured lanes),
		// so a consumer picks from the envelope instead of regexing the prose.
		return "", &core.Error{
			Code:       core.CodeValidation,
			Kind:       core.KindRepoUnknown,
			Subject:    id,
			Msg:        fmt.Sprintf("repo %q matches no known repo; use the full owner/repo form", arg),
			Candidates: append([]string(nil), universe...),
		}
	}
}

// resolveRepoArgs maps resolveRepoIn over a flag's values.
func resolveRepoArgs(args []string, id string, universe []string) ([]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(args))
	for _, a := range args {
		r, err := resolveRepoIn(a, id, universe)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// ResolveRepo resolves a single -r/--repo argument against the board's repo
// universe: full owner/repo passes (canonicalized against the universe's
// casing when known), a short name must match exactly one known repo. See
// resolveRepoIn for the error contract.
func (a *App) ResolveRepo(arg string) (string, error) {
	idx, err := a.load()
	if err != nil {
		return "", err
	}
	return resolveRepoIn(arg, "", repoUniverse(idx, a.BoardRepos))
}

// ResolveRepos resolves a repeatable -r/--repo flag against the board's repo
// universe in a single load (each arg follows ResolveRepo's contract). It backs
// the archive command's repo scope; an empty args yields nil (no scope).
func (a *App) ResolveRepos(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return resolveRepoArgs(args, "", repoUniverse(idx, a.BoardRepos))
}

// Rerepo attaches and/or detaches repos on a task — the repos-field mirror of
// Relabel. Both --add and --rm values go through strict resolution (full
// owner/repo, or a short name naming exactly one known repo); attaching a repo
// already present, or detaching one already absent, is a no-op so re-runs
// don't churn the diff. A call with neither is a bad-usage error. The
// marshaller keeps the stored set sorted and deduped.
func (a *App) Rerepo(id string, add, remove []string) (*core.Task, error) {
	if len(add) == 0 && len(remove) == 0 {
		return nil, core.Validationf(id, "provide at least one --add or --rm repo")
	}
	if err := requireNonBlank(id, "--add", add); err != nil {
		return nil, err
	}
	if err := requireNonBlank(id, "--rm", remove); err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	t, i := idx.Find(id)
	if i < 0 {
		return nil, a.notFoundTask(id)
	}
	universe := repoUniverse(idx, a.BoardRepos)
	addR, err := resolveRepoArgs(add, id, universe)
	if err != nil {
		return nil, err
	}
	rmR, err := resolveRepoArgs(remove, id, universe)
	if err != nil {
		return nil, err
	}
	// Same set algebra labels and refs use, so the three cannot drift apart. It
	// was written out by hand here, a second implementation of one rule.
	next := labelDelta(t.Repos, addR, rmR)
	return a.mutateIn(idx, id, func(t *core.Task) { t.Repos = next })
}

// DidYouMeanRepo is the -l did-you-mean guard: when an explicit label filter
// came back empty, the label matches no task on the whole board, and it
// uniquely names a repo (short form) that does have tasks, it returns a
// validation error steering the caller to -r — with the repo in Candidates so
// an agent acts on the envelope, never the prose. It returns nil whenever the
// guard does not apply (the empty result then stands on its own); a pure tag
// that matches any task is never second-guessed.
func (a *App) DidYouMeanRepo(label string) error {
	idx, err := a.load()
	if err != nil {
		return nil // the primary query already surfaced any load error
	}
	return a.didYouMeanRepoIn(idx, label)
}

// didYouMeanRepoIn is DidYouMeanRepo's guard over an index already loaded.
func (a *App) didYouMeanRepoIn(idx *core.Index, label string) error {
	for i := range idx.Tasks {
		if slices.Contains(idx.Tasks[i].Labels, label) {
			return nil // the label exists as a tag; the empty result is genuine
		}
	}
	m := core.RepoMatches(label, repoUniverse(idx, a.BoardRepos))
	if len(m) != 1 {
		return nil
	}
	n := 0
	for i := range idx.Tasks {
		if slices.Contains(idx.Tasks[i].Repos, m[0]) {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindValidation,
		Msg:        fmt.Sprintf("label %q matches no tasks; repo %s has %d task(s) — use -r %s", label, m[0], n, label),
		Candidates: []string{m[0]},
	}
}
