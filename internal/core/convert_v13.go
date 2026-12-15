package core

import (
	"maps"
	"regexp"
	"strings"
	"time"
)

// ConvertV13 rewrites a task a v12 furrow wrote into the v13 shape, in place.
// It is the task half of `furrow upgrade`'s v12 -> v13 conversion (the app's
// convertV13 walks the index and calls it; Epic.ConvertV13 below is the epic
// half), and the only reader of a v12 task spelling this binary has: a key
// v13 dropped or renamed arrives parked in extras, and is consumed here by
// name (extras.takeString, beside the passthrough that parked it). On a task
// already in the v13 shape every step is a no-op. reviewDropped reports that
// the task carried a review stamp, which v13 has nowhere to keep — the one
// thing this conversion loses, so `furrow upgrade` counts it.
//
//   - `status` -> `lane`: the value moves to Lane and the old key goes. A
//     shard that somehow carries both keeps its `lane`, and a `status` that
//     is not a string stays parked.
//   - `anchor` -> `follows`: the same move, into Follows. Only the task's key
//     is renamed; an epic's `anchor` is the day itself and keeps its name.
//   - `reviewed` goes, null or stamped: v13 has no review record.
//   - `body` goes: it held the path the id decides (BodyPath).
func (t *Task) ConvertV13() (reviewDropped bool) {
	if lane, ok := t.extras.takeString("status"); ok && t.Lane == "" {
		t.Lane = lane
	}
	if box, ok := t.extras.takeString("anchor"); ok && t.Follows == "" {
		t.Follows = box
	}
	reviewDropped, _ = t.extras.drop("reviewed")
	t.extras.drop("body")
	return reviewDropped
}

// V12Keys names the keys this task still carries in the v12 spelling: the
// ones ConvertV13 would consume, sorted, and nil for a task in the v13 shape.
// It is the test for a v12-shaped shard on a board that already declares v13
// (an unpushed write that arrived after the upgrade, a branch merged later, an
// upgrade killed part-way), asked by `furrow upgrade`, `furrow lint` and
// `furrow tidy`. The answer is ConvertV13's own, run on a copy of the parked
// keys, so the two cannot disagree: a key the conversion leaves parked (a
// `status` that is not a string) is not named, and a task is never reported
// as unconverted after the conversion ran.
func (t *Task) V12Keys() []string {
	if len(t.extras) == 0 {
		return nil
	}
	probe := Task{extras: maps.Clone(t.extras)}
	probe.ConvertV13()
	return consumedKeys(t.extras, probe.extras)
}

// V12Keys is Task.V12Keys for an epic: the keys Epic.ConvertV13 would consume.
// `activated` is not among them — it is a key the conversion adds, and only to
// an epic it finds in the v12 shape.
func (e *Epic) V12Keys() []string {
	if len(e.extras) == 0 {
		return nil
	}
	probe := Epic{extras: maps.Clone(e.extras)}
	probe.ConvertV13("")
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
// the v12 shape (V12Keys): schema-upgrade-required, since the way out is the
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

// v12ActivationLine is the body line a v12 `epic activate` wrote and a v12
// furrow read back as the epic's activation record: "YYYY-MM-DD HH:MM
// activated", optionally " — <reason>", the stamp in UTC. It is that furrow's
// own expression, kept only here: v13 reads no body.
var v12ActivationLine = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}) activated(?: — .*)?$`)

// ConvertV13 is the epic half of the v12 -> v13 conversion: it rewrites an epic
// a v12 furrow wrote into the v13 shape, in place. changed reports whether it
// changed anything (the epic needs saving), reviewDropped that the epic carried
// a review stamp (Task.ConvertV13's count). body is the epic's prose, which
// v12 kept one record in. On an epic already in the v13 shape it is a no-op.
//
//   - `reviewed` goes: v13 has no review record.
//   - `body` goes: it held the path the id decides (BodyPath).
//   - `activated`: v12 had no such key. The record was the newest
//     v12ActivationLine in the body, so that stamp becomes Activated — the
//     epic `epic done` named as previous on the v12 board is the one it names
//     after the upgrade. A body with no such line leaves the key absent
//     (never activated, or its record already written over), and so does a
//     line whose digits are no real time. An epic that already has the key
//     keeps it. The body is left as it is.
func (e *Epic) ConvertV13(body string) (changed, reviewDropped bool) {
	reviewDropped, changed = e.extras.drop("reviewed")
	if _, found := e.extras.drop("body"); found {
		changed = true
	}
	if e.Activated != nil {
		return changed, reviewDropped
	}
	var latest time.Time
	for _, line := range strings.Split(body, "\n") {
		m := v12ActivationLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", m[1], time.UTC)
		if err != nil || !at.After(latest) {
			continue
		}
		latest = at
	}
	if latest.IsZero() {
		return changed, reviewDropped
	}
	e.Activated = &latest
	return true, reviewDropped
}
