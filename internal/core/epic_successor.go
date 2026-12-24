package core

import "fmt"

// The declared-successor rules (schema v12). The write path (app.EpicSet)
// refuses a self-reference, a closed target, a cycle, a declaration that
// contradicts a dep, and a declarer in the standing lane; lint is the
// git-merge backstop for what the write path cannot see land.

// EpicSuccessorReaches reports whether following successor declarations from
// `from` arrives at `to` — the cycle test `epic set --successor` runs before
// declaring to→from. Unknown ids end the walk; a visited set ends a cycle
// already on disk.
func EpicSuccessorReaches(epics []Epic, from, to string) bool {
	byID := EpicsByID(epics)
	seen := map[string]bool{}
	for id := from; id != "" && !seen[id]; {
		if id == to {
			return true
		}
		seen[id] = true
		e, ok := byID[id]
		if !ok {
			return false
		}
		id = e.Successor
	}
	return false
}

// EpicsWaitingOnSuccessor is the open epics that wait (epic dep, through any
// chain) on the epic they declare to open after them: what lint's
// epic-successor-dep reports, and what `epic set --add-dep` refuses to add an
// epic to. A successor that does not exist is epic-successor-missing's.
func EpicsWaitingOnSuccessor(epics []Epic, lanes EpicLanes) map[string]bool {
	out := map[string]bool{}
	byID := EpicsByID(epics)
	for i := range epics {
		e := &epics[i]
		if byID[e.Successor] != nil && e.IsOpen(lanes) && EpicDependsOn(epics, e.ID, e.Successor) {
			out[e.ID] = true
		}
	}
	return out
}

// epicSuccessorProblems runs the rules over the declarations alone. Called
// from EpicProblems so every lint caller gets them for free.
//
//   - epic-successor-missing (error) an OPEN epic naming a successor that does
//     not exist — the epic twin of epic-dep-missing: ids are never reused, so
//     this is a typo or a half-merged hand edit, and the plan it stands for
//     cannot be proposed when the epic closes.
//   - epic-successor-closed  (warn)  an OPEN epic whose declared successor has
//     already closed. `epic done` would walk past it along its own chain, but
//     the plan as written is stale, and prose that named an epic which closed
//     first is exactly what this field replaced — so the declarer is nudged to
//     re-point or clear it while it can still be judged.
//   - epic-successor-dep     (error) an OPEN epic that waits (epic dep, through
//     any chain) on the epic it declares to open after it — the contradiction
//     both flags refuse (`epic set --successor`, `--add-dep`), whichever epic
//     of the chain is edited; landed by a merge of two consistent halves.
//   - epic-successor-standing (warn) an epic in the standing lane carrying a
//     declaration: it never closes, so the plan never fires. `epic set
//     --successor` and `epic move` each refuse the write that would make one.
//
// Only OPEN declarers are judged: a closed epic's pointer is history, and a
// target that closes after its declarer did is the ordinary order of events.
// No cycle rule: the write path refuses the closing edge, and a cycle landing
// through a merge is walked with a visited set everywhere it is read.
func epicSuccessorProblems(epics []Epic, lanes EpicLanes) []Problem {
	var out []Problem
	byID, waiting := EpicsByID(epics), EpicsWaitingOnSuccessor(epics, lanes)
	for i := range epics {
		e := &epics[i]
		if e.Successor == "" || !e.IsOpen(lanes) {
			continue
		}
		s, ok := byID[e.Successor]
		switch {
		case !ok:
			out = append(out, Problem{SevError, "epic-successor-missing", e.ID, fmt.Sprintf(
				"declared successor %q does not exist — re-point it (`furrow epic set %s --successor <epic>`) or clear it (`--clear-successor`)", e.Successor, e.ID)})
			continue
		case !s.IsOpen(lanes):
			out = append(out, Problem{SevWarn, "epic-successor-closed", e.ID, fmt.Sprintf(
				"declared successor %s is already closed — `epic done %s` would walk past it; re-point it (`furrow epic set %s --successor <epic>`) or clear it (`--clear-successor`)", e.Successor, e.ID, e.ID)})
		}
		if waiting[e.ID] {
			out = append(out, Problem{SevError, "epic-successor-dep", e.ID, fmt.Sprintf(
				"waits on %s and declares it as the successor — an epic cannot open after one that opens after it; drop the dep that leads there (`%s`) or the declaration (`furrow epic set %s --clear-successor`)", e.Successor, EpicRmDepsRemedy(epics, e.ID, e.Successor), e.ID)})
		}
		if e.IsStanding(lanes) {
			out = append(out, Problem{SevWarn, "epic-successor-standing", e.ID, fmt.Sprintf(
				"is standing (never closes) but declares successor %s — the plan never fires; clear it (`furrow epic set %s --clear-successor`) or move the epic out of the standing lane (`furrow epic move %s %s`)", e.Successor, e.ID, e.ID, ShellQuote(lanes.Default))})
		}
	}
	return out
}
