package core

import (
	"slices"
	"sort"
	"strings"
)

// IsRepoShaped reports whether s has the owner/repo shape a Task.Repos entry
// must carry (the single shape gate — repoShapeRe; strict writers reuse this
// instead of growing a second, divergent regexp).
func IsRepoShaped(s string) bool { return repoShapeRe.MatchString(s) }

// RepoMatches resolves q against a universe of owner/repo identifiers and
// returns every entry it names: an exact match, or a short-name suffix match
// at a "/" boundary ("furrow" matches "akira-toriyama/furrow" but never
// "org/my-furrow"). Matching is case-insensitive, and so is counting: names
// that differ only in case are one repo, never an ambiguity no fuller name
// could end. The returned entry keeps the universe's casing — q's own when the
// universe spells it so, else the smallest spelling (DeriveEpicRepos' choice).
// Sorted, so ambiguity is deterministic. An empty q matches nothing. Pure — the
// caller supplies the universe (all tasks' repos and assignee repos plus the
// board-derived repos).
func RepoMatches(q string, universe []string) []string {
	if q == "" {
		return nil
	}
	lq := strings.ToLower(q)
	spelling := map[string]string{} // fold(repo) -> the spelling to return
	for _, c := range universe {
		lc := strings.ToLower(c)
		if lc != lq && !strings.HasSuffix(lc, "/"+lq) {
			continue
		}
		if cur, ok := spelling[lc]; !ok || c == q || (cur != q && c < cur) {
			spelling[lc] = c
		}
	}
	var out []string
	for _, c := range spelling {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// HasRepo reports whether repos names repo, in any letter case: the one
// membership test, since two spellings are one repo everywhere.
func HasRepo(repos []string, repo string) bool {
	return slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, repo) })
}
