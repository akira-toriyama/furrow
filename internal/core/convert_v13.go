package core

// ConvertV13 rewrites a task a v12 furrow wrote into the v13 shape, in place.
// It is the task half of `furrow upgrade`'s v12 -> v13 conversion (the app's
// convertV13 walks the index and calls it), and the only reader of a v12
// spelling this binary has: a key v13 dropped or renamed arrives parked in
// extras, and is consumed here by name (extras.takeString, beside the
// passthrough that parked it). On a task already in the v13 shape every step
// is a no-op.
//
//   - `status` -> `lane`: the value moves to Lane and the old key goes. A
//     shard that somehow carries both keeps its `lane`, and a `status` that
//     is not a string stays parked.
//   - `anchor` -> `follows`: the same move, into Follows. Only the task's key
//     is renamed; an epic's `anchor` is the day itself and keeps its name.
func (t *Task) ConvertV13() {
	if lane, ok := t.extras.takeString("status"); ok && t.Lane == "" {
		t.Lane = lane
	}
	if box, ok := t.extras.takeString("anchor"); ok && t.Follows == "" {
		t.Follows = box
	}
}
