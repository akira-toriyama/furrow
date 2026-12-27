package core

import (
	"maps"
	"slices"
)

// TaskV14Step is what Task.ConvertV14 did to one task.
type TaskV14Step struct {
	// Claimed reports that the task held a `claim`, which this conversion
	// loses, so `furrow upgrade` counts it. A null one named nobody.
	Claimed bool
}

// ConvertV14 rewrites a task a v13 furrow wrote into the v14 shape, in place.
// It is the task half of `furrow upgrade`'s v13 -> v14 conversion (the app's
// convertV14 walks the index and calls it; Epic.ConvertV14 below is the epic
// half), and the only reader of a v13 task spelling this binary has: a key
// v14 drops or renames arrives parked in extras, and is consumed here by
// name. A step added here must be a no-op on a task already in the v14 shape.
//
//   - `claim` goes, whether it still ran or not: v14 records no holder, and
//     nothing of it is carried over. The task's lane says that it is worked.
func (t *Task) ConvertV14() TaskV14Step {
	held := func(v string) bool { return v != "null" }
	return TaskV14Step{Claimed: slices.ContainsFunc(t.extras.dropKey("claim"), held)}
}

// V13Keys names the keys this task still carries in the v13 spelling: the
// ones ConvertV14 would consume, sorted, and nil for a task in the v14 shape.
// It is the test for a v13-shaped shard on a board that already declares v14
// (an unpushed write that arrived after the upgrade, a branch merged later),
// asked by `furrow upgrade`, `furrow lint` and `furrow tidy`. The answer is
// ConvertV14's own, run on a copy of the parked keys, so the two cannot
// disagree: a key the conversion leaves parked is not named, and a task is
// never reported as unconverted after the conversion ran.
func (t *Task) V13Keys() []string {
	if len(t.extras) == 0 {
		return nil
	}
	probe := Task{extras: maps.Clone(t.extras)}
	probe.ConvertV14()
	return consumedKeys(t.extras, probe.extras)
}

// V14Shape reports that the shard this task was read from is one a v14 furrow
// wrote: it has the `meta` key, which v13 had for no task. It is V13Keys asked
// the other way round, for a v13-shaped task that holds no v13 key is not
// thereby a v14 one: it looks for a v14 shard on a board that still declares
// v13, an upgrade that stopped part-way (sync's refuseHalfUpgraded).
func (t *Task) V14Shape() bool { return !t.ShardLacksMeta() }

// EpicV14Step is what Epic.ConvertV14 did to one epic.
type EpicV14Step struct {
	// Changed reports that the epic differs from the shard it was read from, so
	// it needs saving.
	Changed bool
	// Pinned reports that the epic held `pinned: true`, a declaration this
	// conversion loses, so `furrow upgrade` counts it.
	Pinned bool
	// Repos is the repo list the epic declared, sorted, nil when it declared
	// none. It is lost too, except where a task of the epic names the same
	// repo — which the epic alone cannot tell, so `furrow upgrade` compares.
	Repos []string
	// Lane is the lane the conversion put the epic in, "" when it left the lane
	// alone (the epic already had one).
	Lane string
}

// ConvertV14 is the epic half of the v13 -> v14 conversion: it rewrites an
// epic a v13 furrow wrote into the v14 shape, in place. On an epic already in
// the v14 shape it is a no-op.
//
//   - `pinned` goes, true or false: v14 has no epic whose tasks `next` hands
//     out while another epic is active. A shard without the key was not pinned.
//   - `repos` goes: an epic's repos are computed from its tasks (EpicRepos).
//   - `active` and `standing` go, and with the open/closed reading of `closed`
//     they become the epic's Lane (v14LaneFor has the table). A shard without
//     one of the keys said false: epics written before a key existed never
//     gained it. `closed` itself stays, as the record of when.
//
// lanes is the board's [epic.lanes] — the conversion writes ROLES, so a board
// that named its lanes before upgrading is converted into those names — and
// hasDone whether at least one task in the board's done lane is filed under
// this epic, counted over the archive too: it is all a v13 board says about
// WHY a closed epic closed.
//
// An epic that already has a lane keeps it, whatever v13 keys ride beside it
// (a merge can leave both): the lane is the statement a v14 furrow wrote, the
// keys are what an older one left behind, and only they are dropped.
func (e *Epic) ConvertV14(lanes EpicLanes, hasDone bool) EpicV14Step {
	var step EpicV14Step
	pinned, hadPinned := e.extras.dropFlag("pinned")
	active, hadActive := e.extras.dropFlag("active")
	standing, hadStanding := e.extras.dropFlag("standing")
	repos, hadRepos := e.extras.dropStrings("repos")
	step.Pinned = pinned
	step.Repos = repos
	step.Changed = hadPinned || hadActive || hadStanding || hadRepos
	if e.Lane == "" {
		e.Lane = v14LaneFor(lanes, e.Closed != nil, active, standing, hasDone)
		step.Lane = e.Lane
		step.Changed = true
	}
	return step
}

// v14LaneFor is the lane a v13 epic's state becomes, by role:
//
//	closed, with a done task    the done lane
//	closed, with none           the first closed lane of the order that is not
//	                            the done lane; the done lane on a board with
//	                            no other
//	open and active             the active lane (standing or not: the epic is
//	                            being worked, and the active lane is what
//	                            keeps `next` handing out its tasks)
//	open and standing           the standing lane; the default lane on a board
//	                            that has none
//	open, neither               the default lane
//
// A closed epic's flags are not read: v13 let a closed epic keep them, and
// they said nothing once it had closed. Telling a finished epic from a dropped
// one by its done tasks is a heuristic — v13 recorded no reason for a close.
// Nothing lands in a lane without a role: which epic is "next" is a judgment
// no v13 field holds.
func v14LaneFor(lanes EpicLanes, closed, active, standing, hasDone bool) string {
	switch {
	case closed && hasDone:
		return lanes.Done
	case closed:
		for _, l := range lanes.Order {
			if lanes.Closed[l] && l != lanes.Done {
				return l
			}
		}
		return lanes.Done
	case active:
		return lanes.Active
	case standing && lanes.Standing != "":
		return lanes.Standing
	}
	return lanes.Default
}

// V13Keys is Task.V13Keys for an epic: the keys Epic.ConvertV14 would consume.
// An epic with no lane and none of them is not named: it is a v14 epic in a
// lane the board does not have, which is lint's to report, not a conversion
// left undone.
func (e *Epic) V13Keys() []string {
	if len(e.extras) == 0 {
		return nil
	}
	probe := Epic{extras: maps.Clone(e.extras)}
	probe.ConvertV14(EpicLanes{}, false)
	return consumedKeys(e.extras, probe.extras)
}

// V14Shape is Task.V14Shape for an epic: it has a `lane`, which v13 had for no
// epic.
func (e *Epic) V14Shape() bool { return e.Lane != "" }

// consumedKeys names the keys of before that after no longer holds, sorted.
func consumedKeys(before, after extras) []string {
	var keys []string
	for _, k := range extraKeys(before) {
		if _, kept := after[k]; !kept {
			keys = append(keys, k)
		}
	}
	return keys
}

// UpgradeUnfinished is the refusal of a command that cannot run while the
// board, though it declares this binary's layout, still holds a record in
// the v13 shape (V13Keys): schema-upgrade-required, since the way out is the
// same command, with the gate's own details — here both numbers are this
// layout, which is what tells this refusal from an older board's. msg is the
// caller's, and names `furrow upgrade --yes`.
func UpgradeUnfinished(msg string) *Error {
	return &Error{
		Code:    CodeValidation,
		Kind:    KindSchemaUpgradeRequired,
		Msg:     msg,
		Details: map[string]any{"board_schema": SchemaVersion, "binary_schema": SchemaVersion},
	}
}
