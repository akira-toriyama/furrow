package core

import (
	"fmt"
	"slices"
	"strings"
)

// The epic dep graph (v7): pure helpers over an epic set's Deps edges. They
// mirror the task graph's split of duties — a cheap transitive walk for the
// WRITE path (EpicDependsOn, what `epic set --add-dep` refuses a cycle with) and the
// SCC-based lint backstop for what git merges let through (epicDepProblems).

// EpicDependsOn reports whether epic `from` transitively waits on epic `to`
// through Deps edges — the epic twin of Index.DependsOn, and the write-path
// cycle guard: adding `dep` to `id` is refused when EpicDependsOn(dep, id).
// Unknown ids contribute no edges, so a dangling dep never fabricates a path.
func EpicDependsOn(epics []Epic, from, to string) bool {
	byID := EpicsByID(epics)
	seen := map[string]bool{}
	var walk func(id string) bool
	walk = func(id string) bool {
		if id == to {
			return true
		}
		if seen[id] {
			return false
		}
		seen[id] = true
		e, ok := byID[id]
		if !ok {
			return false
		}
		return slices.ContainsFunc(e.Deps, walk)
	}
	return walk(from)
}

// EpicDepsReaching names the DIRECT deps of epic id through which it waits on
// `to` — `to` itself when the edge is direct, else each dep that transitively
// waits on it. They are the edges a remedy has to name: dropping `to` from an
// epic that only reaches it through another changes nothing.
func EpicDepsReaching(epics []Epic, id, to string) []string {
	e := EpicsByID(epics)[id]
	if e == nil {
		return nil
	}
	var out []string
	for _, d := range e.Deps {
		if d == to || EpicDependsOn(epics, d, to) {
			out = append(out, d)
		}
	}
	return out
}

// EpicRmDepsRemedy is the command that drops those edges, as a remedy prints
// it: `furrow epic set <id> --rm-dep <a> --rm-dep <b>`.
func EpicRmDepsRemedy(epics []Epic, id, to string) string {
	var cmd strings.Builder
	cmd.WriteString("furrow epic set " + id)
	for _, d := range EpicDepsReaching(epics, id, to) {
		cmd.WriteString(" --rm-dep " + d)
	}
	return cmd.String()
}

// epicDepProblems runs the consistency rules over the epic dep graph alone.
// Called from EpicProblems so every lint caller gets them for free.
//
//   - epic-dep-missing (error) a dep naming no epic — the epic twin of
//     dep-missing. An epic id is never reused, so a dangling edge is a typo or
//     a half-merged hand edit, not history.
//   - epic-dep-cycle   (error) epics waiting on each other. Prevented at
//     mutation time (`epic set --add-dep` refuses the closing edge), so like dep-cycle
//     this is the git-merge backstop; a cycle makes epic-dep-done unreachable
//     for every epic in it — silent starvation, hence an error.
//   - epic-dep-open    (warn)  an epic in the active lane still waiting on an
//     open epic (a dep in any closed lane is satisfied).
//     Deliberately a warning, never a gate: the move there already said this
//     out loud and proceeded (the ordering is advice, and furrow never chooses
//     — or refuses — which epic a human opens), so lint's job is only to keep
//     the out-of-order state visible after the fact.
func epicDepProblems(epics []Epic, lanes EpicLanes) []Problem {
	var out []Problem

	byID := EpicsByID(epics)

	// A dep on an epic that does not exist is reported (a task's dangling dep
	// has its own rule); the graph itself is limited to known ids.
	for i := range epics {
		e := &epics[i]
		for _, d := range e.Deps {
			if _, ok := byID[d]; !ok {
				out = append(out, Problem{SevError, "epic-dep-missing", e.ID,
					fmt.Sprintf("dep epic %q does not exist", d)})
			}
		}
	}
	order, adj := buildIDGraph(byID, func(e *Epic) []string { return e.Deps })
	out = append(out, cycleProblemsGraph(order, adj, "epic-dep-cycle", "epic dependency cycle", "mutually waiting")...)

	for i := range epics {
		e := &epics[i]
		if !e.IsActive(lanes) {
			continue
		}
		var open []string
		for _, d := range e.Deps {
			if dep, ok := byID[d]; ok && dep.IsOpen(lanes) {
				open = append(open, dep.LaneTagged())
			}
		}
		if len(open) > 0 {
			out = append(out, Problem{SevWarn, "epic-dep-open", e.ID, fmt.Sprintf(
				"active but still waiting on open epic(s) %s — close or detach them (`furrow epic set %s --rm-dep <dep-id>`), or carry on knowingly",
				strings.Join(open, ", "), e.ID)})
		}
	}
	return out
}
