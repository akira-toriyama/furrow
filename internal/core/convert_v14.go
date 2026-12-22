package core

import "maps"

// ConvertV14 rewrites a task a v13 furrow wrote into the v14 shape, in place.
// It is the task half of `furrow upgrade`'s v13 -> v14 conversion (the app's
// convertV14 walks the index and calls it; Epic.ConvertV14 below is the epic
// half), and the only reader of a v13 task spelling this binary has: a key
// v14 drops or renames arrives parked in extras, and is consumed here by
// name. No task key has moved yet, so today it changes nothing. A step added
// here must be a no-op on a task already in the v14 shape.
func (t *Task) ConvertV14() {}

// V13Keys names the keys this task still carries in the v13 spelling: the
// ones ConvertV14 would consume, sorted, and nil for a task in the v14 shape
// (every task, while ConvertV14 has no step). It is the test for a v13-shaped
// shard on a board that already declares v14 (an unpushed write that arrived
// after the upgrade, a branch merged later, an upgrade killed part-way),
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

// ConvertV14 is the epic half of the v13 -> v14 conversion: it rewrites an
// epic a v13 furrow wrote into the v14 shape, in place. changed reports whether
// it changed anything (the epic needs saving), pinnedDropped that the epic was
// pinned — the one thing this conversion loses, so `furrow upgrade` counts it.
// On an epic already in the v14 shape it is a no-op.
//
//   - `pinned` goes, true or false: v14 has no epic whose tasks `next` hands
//     out while another epic is active. A shard without the key was not pinned.
func (e *Epic) ConvertV14() (changed, pinnedDropped bool) {
	pinnedDropped, changed = e.extras.dropFlag("pinned")
	return changed, pinnedDropped
}

// V13Keys is Task.V13Keys for an epic: the keys Epic.ConvertV14 would consume.
func (e *Epic) V13Keys() []string {
	if len(e.extras) == 0 {
		return nil
	}
	probe := Epic{extras: maps.Clone(e.extras)}
	probe.ConvertV14()
	return consumedKeys(e.extras, probe.extras)
}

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
