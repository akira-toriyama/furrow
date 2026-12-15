package core

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// EpicProblems runs the consistency rules that need BOTH the task index and the
// epic set. They are separated from Validate for one reason: Validate's contract
// is "everything derivable from the Index alone", and the epic set is a second
// store read. Smuggling it in as another parameter would make every caller of
// Validate load epics whether or not it cared.
//
// Rules:
//   - epic-required   (error) an OPEN task with no epic, once the board has any
//     — only on a board that asks for it (requireEpic)
//   - epic-missing    (error) a task pointing at an epic that does not exist
//   - epic-closed     (warn)  an open task under a closed epic
//   - epic-multi-active (error) two active epics naming the same repo
//   - epic-no-active  (warn)  a repo with open work but no active epic
//   - epic-id-pattern / epic-duplicate-id (error) the id-shape backstops
//   - epic-dep-missing / epic-dep-cycle (error), epic-dep-open (warn) — the
//     epic dep graph rules (epic_deps.go)
//   - epic-successor-missing / epic-successor-dep (error),
//     epic-successor-closed / epic-successor-standing (warn) — an open epic's
//     declared successor (epic_successor.go)
//
// terminal is the configured terminal-lane set: a done or parked task predating
// the epic it would have belonged to is not a defect, so those are exempt from
// epic-required. epicIDPattern may be nil (skip the shape check). requireEpic is
// the board's [lint].epic_required switch.
func EpicProblems(idx *Index, epics []Epic, terminal map[string]bool, epicIDPattern *regexp.Regexp, requireEpic bool) []Problem {
	var out []Problem

	byID := make(map[string]*Epic, len(epics))
	seen := map[string]int{}
	for i := range epics {
		e := &epics[i]
		byID[e.ID] = e

		seen[e.ID]++
		if seen[e.ID] == 2 {
			out = append(out, Problem{SevError, "epic-duplicate-id", e.ID, fmt.Sprintf("duplicate epic id: %s", e.ID)})
		}
		if epicIDPattern != nil && !epicIDPattern.MatchString(e.ID) {
			out = append(out, Problem{SevError, "epic-id-pattern", e.ID, fmt.Sprintf("epic id %q does not match the configured epic id pattern", e.ID)})
		}
	}

	// epic-required is the board's to switch on ([lint].epic_required), because
	// nothing in furrow breaks on an unfiled task: `next` hands one out beside
	// the active epic's members, and `-q no:epic` lists them. Until v11 it fired
	// on every board with an epic, on the claim that an unfiled task is invisible
	// to next's epic scope — which the scope's own rule (EpicScope.admits in
	// internal/app) contradicts. Switched on, it still waits for the board's
	// first epic: with none there is nothing to file a task under.
	out = append(out, epicMembershipProblems(idx, byID, terminal, requireEpic && len(epics) > 0)...)
	out = append(out, activeEpicProblems(idx, epics, terminal)...)
	out = append(out, epicDepProblems(epics)...)
	out = append(out, epicSuccessorProblems(epics)...)

	sortProblems(out)
	return out
}

// epicMembershipProblems covers the task->epic edge: unfiled, dangling, and
// filed-under-a-closed-epic.
func epicMembershipProblems(idx *Index, byID map[string]*Epic, terminal map[string]bool, requireMembership bool) []Problem {
	var out []Problem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if terminal[t.Lane] {
			continue // a finished task predating its epic is not a defect
		}
		if t.Epic == "" {
			// An ERROR, not a warn, because the board that switched it on did so
			// to gate on it, and deliberately not enforced at `add`: capture
			// stays frictionless.
			if requireMembership {
				out = append(out, Problem{SevError, "epic-required", t.ID,
					"open task has no epic — file it with `furrow set " + t.ID + " -e <epic>`"})
			}
			continue
		}
		e, ok := byID[t.Epic]
		if !ok {
			out = append(out, Problem{SevError, "epic-missing", t.ID, fmt.Sprintf("epic %q does not exist", t.Epic)})
			continue
		}
		if !e.IsOpen() {
			// Warn, not error: closing an epic ahead of its tail is untidy, not broken,
			// and the data is intact. It clears when the task closes, moves to a
			// terminal lane, is re-filed, or the epic is reopened.
			out = append(out, Problem{SevWarn, "epic-closed", t.ID, fmt.Sprintf(
				"epic %s is closed but this task is still open — re-file it (`furrow set %s -e <epic>`) or run `furrow epic reopen %s`",
				t.Epic, t.ID, t.Epic)})
		}
	}
	return out
}

// activeEpicProblems covers the per-repo `active` invariant, in both directions.
//
// The constraint is per REPO, not per board: reads are repo-scoped by default, so
// forcing a deactivate/activate every time you change repo would cost more than it
// buys. An epic naming several repos consumes a slot in EVERY one of them — a
// cross-repo epic really is "the current core" on both sides, and the arithmetic
// stays a count per repo rather than a special case.
func activeEpicProblems(idx *Index, epics []Epic, terminal map[string]bool) []Problem {
	var out []Problem

	// A repo name compares case-insensitively, as every match of one does
	// (anyRepoMatch), so both maps below are keyed by fold(r). #489 folded the
	// slot map alone and the idle lookup joined it by the task's raw spelling,
	// so an epic spelled Foo-Bar/baz covered no open work spelled the same way
	// (t-5h94). A problem names the repo in the smallest spelling the live
	// entities carry, never the fold's: the fold is a key, not a name.
	spelling := map[string]string{} // fold(r) -> the spelling to report
	fold := func(r string) string {
		k := strings.ToLower(r)
		if cur, ok := spelling[k]; !ok || r < cur {
			spelling[k] = r
		}
		return k
	}

	// fold(repo) -> the open+active epics naming it, each once: an epic listing
	// one repo in two spellings holds one slot, not two.
	activeByRepo := map[string][]string{}
	for i := range epics {
		e := &epics[i]
		if !e.Active || !e.IsOpen() {
			continue // a closed epic holds no slot, however its flag was left
		}
		for _, r := range e.Repos {
			k := fold(r)
			if ids := activeByRepo[k]; len(ids) == 0 || ids[len(ids)-1] != e.ID {
				activeByRepo[k] = append(ids, e.ID)
			}
		}
	}
	for k, ids := range activeByRepo {
		if len(ids) < 2 {
			continue
		}
		sort.Strings(ids)
		repo := spelling[k]
		// Only reachable by a merge: EpicActivate refuses the second one — the
		// git-merge backstop against a state the write path cannot produce.
		out = append(out, Problem{SevError, "epic-multi-active", repo, fmt.Sprintf(
			"%d epics are active for %s (%s) — deactivate all but one (`furrow epic deactivate <id>`)",
			len(ids), repo, strings.Join(ids, ", "))})
	}

	// The other direction: a repo carrying open work with no epic open. furrow
	// deliberately does not pick the next epic when one is closed — choosing is the
	// judgement call — so this warning is what does the nagging until a human does.
	//
	// It stays quiet on a board that has declared no epics at all: nagging a
	// board to activate one of the zero epics it has is noise, and a warning
	// that fires on every clean board is one the reader stops reading.
	if len(epics) == 0 {
		return out
	}
	openRepos := map[string]bool{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if terminal[t.Lane] {
			continue
		}
		for _, r := range t.Repos {
			openRepos[fold(r)] = true
		}
	}
	var idle []string
	for k := range openRepos {
		if len(activeByRepo[k]) == 0 {
			idle = append(idle, spelling[k])
		}
	}
	sort.Strings(idle)
	// One idle repo keeps the targeted per-repo line (id = the repo, the fix
	// spelled for it). Several fold into ONE problem: on a board with many
	// dormant repos this warn used to print one line per repo on every
	// lint/sync/hook run, and a wall the reader scrolls past is a warn that
	// no longer warns. The fold keeps every repo NAME in the
	// message — information intact, only the line count collapses — with the
	// synthetic id "board" (the archive-backlog precedent: a finding about no
	// single entity gets a synthetic id). The code stays `epic-no-active`
	// either way, so --code / --exclude-code / ignore_codes are unaffected.
	if len(idle) == 1 {
		out = append(out, Problem{SevWarn, "epic-no-active", idle[0],
			"no active epic for " + idle[0] + " — pick one with `furrow epic ls -r " + idle[0] + "` + `furrow epic activate <id>`"})
	} else if len(idle) > 1 {
		out = append(out, Problem{SevWarn, "epic-no-active", "board", fmt.Sprintf(
			"no active epic for %d repos with open work (%s) — pick one per repo you are working in: `furrow epic ls -r <repo>` + `furrow epic activate <id>`",
			len(idle), strings.Join(idle, ", "))})
	}
	return out
}

// sortProblems is THE order every Problem list leaves core in — severity
// (error before warn), then id, then message — so two runs over the same
// board print identically. One function: four rules
// carried their own copy, and due.go's had dropped the severity key, so its
// error (due-overdue) and warn (due-today) rows came back interleaved by id
// (t-2xqp).
func sortProblems(ps []Problem) {
	sort.SliceStable(ps, func(a, b int) bool {
		if ps[a].Severity != ps[b].Severity {
			return ps[a].Severity < ps[b].Severity // "error" < "warn"
		}
		if ps[a].ID != ps[b].ID {
			return ps[a].ID < ps[b].ID
		}
		return ps[a].Msg < ps[b].Msg
	})
}
