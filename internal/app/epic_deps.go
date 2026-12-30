package app

import (
	"slices"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// EpicRef is one epic dep edge resolved for legibility: id plus title and
// state, the epic twin of TaskRef. State is "open" or "closed", read off the
// epic's lane by the board's roles. A dangling edge (an id naming no epic —
// lint's epic-dep-missing) resolves to the id with an empty Title and State,
// so a broken edge is still reported rather than vanishing.
type EpicRef struct {
	ID    string
	Title string
	State string
}

// findEpic is the one exact-id lookup over a loaded epic set — nil when no epic
// carries id. Every caller that holds the set as a slice and needs ONE epic goes
// through here (a map build is for callers that look up many). On a duplicate
// id (lint's duplicate-id; two shards, one id) it is the copy core.EpicsByID
// hands out — the one read from the shard named for the id, else the later
// (core.Shards.Misfiled, the rule of a task's lookup too) — so `epic show` and
// `epic move` never act on different copies. The eight loops this replaced
// split four-and-four between first and last (t-bt89's refutation pass caught
// the split).
func findEpic(epics []core.Epic, id string) *core.Epic {
	var pick *core.Epic
	for i := len(epics) - 1; i >= 0; i-- {
		if epics[i].ID != id {
			continue
		}
		if named := !core.EpicShards.Misfiled(&epics[i]); pick == nil || named {
			if pick = &epics[i]; named {
				break
			}
		}
	}
	return pick
}

// epicRefOf renders e as an edge endpoint (id+title+state). e is nil for a
// dangling id, which yields the id alone, so the edge is still reported
// (faithful to the shard) and lint's epic-dep-missing is the place that flags it.
func epicRefOf(id string, e *core.Epic, lanes core.EpicLanes) EpicRef {
	if e == nil {
		return EpicRef{ID: id}
	}
	state := "open"
	if !e.IsOpen(lanes) {
		state = "closed"
	}
	return EpicRef{ID: e.ID, Title: e.Title, State: state}
}

// AnchorRef is EpicRef plus the epic's day — what `show` needs to render a
// follower's date as D-N: the epic it follows, and the day it counts from ("" when
// the epic has no anchor, which lint's anchor-unset owns calling a defect).
type AnchorRef struct {
	EpicRef
	Date string
}

// anchorRefFor resolves a task's Follows pointer against the loaded epic set —
// epicRefFor's twin for the second pointer a task can carry. Nil when the id
// names no epic, so the renderer falls back to the bare id.
func anchorRefFor(epics []core.Epic, id string, lanes core.EpicLanes) *AnchorRef {
	e := findEpic(epics, id)
	if e == nil {
		return nil
	}
	return &AnchorRef{EpicRef: epicRefOf(id, e, lanes), Date: e.Anchor}
}

// epicRefFor resolves a MEMBERSHIP id (a task's Epic) against the loaded epic
// set (findEpic, then epicRefOf) for the one caller that holds epics as a
// slice and needs exactly one lookup. A membership naming no epic yields
// nil rather than a blank-titled ref: `show` falls back to printing the bare id,
// and lint's epic-missing owns calling that a defect.
func epicRefFor(epics []core.Epic, id string, lanes core.EpicLanes) *EpicRef {
	e := findEpic(epics, id)
	if e == nil {
		return nil
	}
	r := epicRefOf(id, e, lanes)
	return &r
}

// openEpicDeps returns the deps of e that exist and are still OPEN — the
// unsatisfied edges, sorted; a dep in any closed lane is satisfied. What a move
// into the active lane warns with, `epic ls` surfaces as waits, and epic-dep-done
// requires to be empty. A dangling dep is deliberately NOT listed (it is
// neither open nor closed — lint's epic-dep-missing owns it).
func openEpicDeps(e *core.Epic, epics []core.Epic, lanes core.EpicLanes) []string {
	var out []string
	for _, d := range e.Deps {
		if dep := findEpic(epics, d); dep != nil && dep.IsOpen(lanes) {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}
