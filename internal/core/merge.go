package core

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"time"
)

// Field-grain three-way merge of one machine-written shard — the resolver
// `furrow sync` runs when a pull --rebase stops on a shard both sides wrote.
//
// Why it exists: every write stamps `updated`, so two writes to the same shard
// conflict TEXTUALLY even when they touch unrelated fields — the task-lane
// bot closing a task (lane / closed / updated) one second before a session
// ticks its checklist (checklist / updated) stalled a whole shared board's
// pushes for a quarter of an hour (t-v1fg). Bodies have git's union driver for
// this; JSON cannot be unioned by lines, so the merge is done here, per key,
// on the parsed object.
//
// Why the key grain and nothing finer: a top-level key is the unit furrow
// writes (one command sets `lane`, `labels`, `checklist` whole), so "did this
// side change the key" is exactly "did this side's command touch the field". A
// deeper merge (per checklist row, per label) would have to guess at the
// semantics of a value; this one only ever compares bytes and defers the rest
// to the canonicalizer.

// ShardKind names which canonical (decode, encode) pair a merged shard is
// normalised through — the single-marshaller contract applies to a merge
// result exactly as to any other write.
type ShardKind int

const (
	ShardTask ShardKind = iota // tasks/<id>.json and archive/tasks/<id>.json
	ShardEpic                  // epics/<id>.json
)

// mergeTimestamps names the keys whose both-sides-changed case is a CLOCK
// disagreement rather than a disagreement about the task, and how it resolves:
// `updated` is advanced by every write, so the later stamp is the truthful
// "last written"; an epic's `activated` is the same kind of clock (a move
// into the active lane can only ever press "now", and the field says when the
// epic was LAST activated, so two activations are one, the later); `closed` set by
// both sides means both closed it, and the first close is when it was closed
// (the double-`done` of a PR footer and a session closing the same task).
// Anything else that both sides set to different values is a real conflict —
// and so is ANY `closed` difference on a shard any side of which carries a
// `repeat` rule (see repeatCloseConflict).
var mergeTimestamps = map[string]func(a, b time.Time) time.Time{
	"updated":   latestStamp,
	"closed":    earliestStamp,
	"activated": latestStamp,
}

func latestStamp(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func earliestStamp(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// MergeShard three-way merges one shard at the top-level-key grain. base is the
// shard as both sides last agreed on it (nil when there is no common ancestor
// — both sides created it), ours and theirs the two divergent versions.
//
// Per key: unchanged on one side takes the other side's value (set, changed,
// or removed); the same change on both sides is kept once; a key both sides
// changed differently is a conflict — except the timestamps mergeTimestamps
// names. conflicts lists those keys, sorted; when it is non-empty merged is nil
// and the caller keeps the shard as it was (the sync aborts its rebase).
//
// A shard both sides created is merged against the kind's EMPTY shard, so a
// field a side left at its zero value (an explicit null, an omitted key) is
// "unchanged" there and the other side's value lands. Against a literally empty
// base every null-vs-value pair read as two different changes, and two clones
// that had each written the same new shard could never sync again.
//
// merged is written through the kind's own decoder and encoder, so the result
// is byte-for-byte what furrow itself would have written: canonical key order,
// the recipe's indentation, unknown keys parked and re-emitted. A merge whose
// result the decoder refuses (a side was not a valid shard) is a validation
// error, and the caller treats it as a conflict.
func MergeShard(kind ShardKind, base, ours, theirs []byte) (merged []byte, conflicts []string, err error) {
	return mergeShard(kind, base, ours, theirs, false)
}

// MergeAddedShard is MergeShard for a shard both sides ADDED at its path, with
// base the shard the two diverged from where one was found elsewhere (nil for
// none): each side moved the task between the board and archive/, or took it
// away and put it back. A repeat rule only base carries does not make `closed`
// a conflict here. Two closes of a repeating task are stopped before the
// rebase, on the occurrences they minted (app's seriesForks), and the steps
// that stop and the removed-against-written one print end in this merge: a
// conflict here would be a stop after the last step, on a stamp no command
// sets. A rule on either side keeps the conflict.
func MergeAddedShard(kind ShardKind, base, ours, theirs []byte) (merged []byte, conflicts []string, err error) {
	return mergeShard(kind, base, ours, theirs, true)
}

func mergeShard(kind ShardKind, base, ours, theirs []byte, added bool) (merged []byte, conflicts []string, err error) {
	if len(base) == 0 {
		if base, err = emptyShard(kind); err != nil {
			return nil, nil, err
		}
	}
	b, err := rawObject(base)
	if err != nil {
		return nil, nil, Validationf("", "merge: base is not a JSON object: %v", err)
	}
	o, err := rawObject(ours)
	if err != nil {
		return nil, nil, Validationf("", "merge: one side is not a JSON object: %v", err)
	}
	t, err := rawObject(theirs)
	if err != nil {
		return nil, nil, Validationf("", "merge: one side is not a JSON object: %v", err)
	}
	repeating := repeatCloseConflict(o, t) || !added && repeatCloseConflict(b)

	keys := map[string]bool{}
	for _, m := range []map[string]json.RawMessage{b, o, t} {
		for k := range m {
			keys[k] = true
		}
	}
	out := make(map[string]json.RawMessage, len(keys))
	for k := range keys {
		bv, ov, tv := compactValue(b[k]), compactValue(o[k]), compactValue(t[k])
		var v json.RawMessage
		switch {
		case bytes.Equal(ov, tv): // same on both sides (both absent included)
			v = ov
		case k == "closed" && repeating:
			conflicts = append(conflicts, k)
			continue
		case bytes.Equal(ov, bv): // only theirs changed
			v = tv
		case bytes.Equal(tv, bv): // only ours changed
			v = ov
		case k == "claim":
			pick, ok := mergeClaim(ov, tv)
			if !ok {
				conflicts = append(conflicts, k)
				continue
			}
			v = pick
		default:
			pick, ok := mergeTimestamps[k]
			if !ok {
				conflicts = append(conflicts, k)
				continue
			}
			ot, oOK := timestampValue(ov)
			tt, tOK := timestampValue(tv)
			if !oOK || !tOK {
				conflicts = append(conflicts, k)
				continue
			}
			if pick(ot, tt).Equal(ot) {
				v = ov
			} else {
				v = tv
			}
		}
		if v != nil { // nil = the key is absent on the winning side
			out[k] = v
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return nil, conflicts, nil
	}
	compact, err := composeObject(out)
	if err != nil {
		return nil, nil, Internalf("", "merge: compose: %v", err)
	}
	merged, err = canonicalShard(kind, compact)
	if err != nil {
		return nil, nil, err
	}
	return merged, nil, nil
}

// mergeClaim settles a task's `claim` when both sides changed it, to
// different values. It never conflicts on two well-formed sides, because a
// claim conflict has no remedy: the operator cannot write the other side's
// claim (`claim` signs with the caller's own name and stamps its own
// deadline), so the sync that hit one could never push again. The answer
// depends on the two values alone, so both machines compute the same one:
//
//   - one side holds a claim and the other holds none (it released, or the
//     base's claim was dropped): the claim stays. A release that crossed a
//     claim it never saw did not release THAT claim.
//   - both hold the same name's claim (it claimed again on both machines):
//     the later deadline — one holder, and the last word on how long.
//   - two names: the claim with the EARLIER deadline. Every claim runs
//     ClaimTTL from when it was taken, so that is the claim taken first — the
//     rule one machine applies when it refuses the second `claim` — unless
//     its holder had claimed again before the two met, which the shard does
//     not record. An exact tie goes to the name that sorts first, only so
//     that it goes the same way on both machines.
//
// The rule reads no clock: the claim it keeps can be one that has run out,
// and then the task is free for the next `claim`. ok is false when a side's
// value is not a claim at all (a hand edit); that one is a conflict like any
// other field. The losing side learns of it from a sync — its own, when that
// is the one merging (MergedClaim's caller), or its next pull
// (app.incomingChanges): the merge is a write nobody typed.
func mergeClaim(ours, theirs json.RawMessage) (json.RawMessage, bool) {
	o, oHeld, ok := rawClaim(ours)
	if !ok {
		return nil, false
	}
	t, tHeld, ok := rawClaim(theirs)
	if !ok {
		return nil, false
	}
	switch {
	case !oHeld:
		return theirs, true
	case !tHeld:
		return ours, true
	case o.By == t.By:
		if t.Until.After(o.Until) {
			return theirs, true
		}
		return ours, true
	case t.Until.Before(o.Until), t.Until.Equal(o.Until) && t.By < o.By:
		return theirs, true
	}
	return ours, true
}

// ClaimOutcome is what a field-grain merge made of a claim one side wrote:
// Kept is the claim the merged shard carries, and Lost the claim that side
// had written in its place (nil when what it wrote was a release).
type ClaimOutcome struct {
	Kept Claim
	Lost *Claim
}

// MergedClaim reports what the merge of one task shard did to the claim that
// local wrote: nil when local did not change the claim from base, or when the
// merged shard carries what local wrote (the same holder — a later deadline
// of its own is not a loss). Otherwise the merge kept another holder's claim
// over local's claim or release, and the caller owes its operator a line.
// Shards that do not parse report nil: MergeShard has refused them already.
func MergedClaim(base, local, merged []byte) *ClaimOutcome {
	value := func(shard []byte) (json.RawMessage, Claim, bool, bool) {
		obj, err := rawObject(shard)
		if err != nil {
			return nil, Claim{}, false, false
		}
		c, held, ok := rawClaim(obj["claim"])
		return compactValue(obj["claim"]), c, held, ok
	}
	bRaw, _, _, ok := value(base)
	if !ok {
		return nil
	}
	lRaw, l, lHeld, ok := value(local)
	if !ok || bytes.Equal(bRaw, lRaw) {
		return nil
	}
	_, m, mHeld, ok := value(merged)
	if !ok || !mHeld || (lHeld && l.By == m.By) {
		return nil
	}
	out := &ClaimOutcome{Kept: m}
	if lHeld {
		out.Lost = &l
	}
	return out
}

// repeatCloseConflict reports whether ANY of the shards it is given (a merge's
// three; MergeAddedShard gives the two sides alone) carries a repeat rule, in
// which case a `closed` that differs between the sides is a conflict
// however it differs — never a clock to resolve, never a one-sided change to
// take. Closing a repeating task MINTS its occurrence from the state the closer
// saw: a double close has minted two live occurrences (two shards with distinct
// random ids, which git merges without a murmur), and an edit racing a close
// lands on the closed predecessor while the occurrence was cut from the base.
// Pre-merge, both stopped the sync for a human; they must still. The base alone
// is not enough to ask: a side that MADE the task repeating while the other
// closed it would otherwise merge key by key into a done task carrying a rule
// — no occurrence, no conflict, and lint's repeat-on-closed as the only sign that
// the series died.
func repeatCloseConflict(shards ...map[string]json.RawMessage) bool {
	for _, m := range shards {
		if rule, ok := rawString(m["repeat"]); ok && rule != "" {
			return true
		}
	}
	return false
}

// emptyShard is the kind's zero value as furrow writes it — the base a shard
// both sides created is merged against.
func emptyShard(kind ShardKind) ([]byte, error) {
	switch kind {
	case ShardTask:
		return MarshalTask(&Task{})
	case ShardEpic:
		return MarshalEpic(&Epic{})
	}
	return nil, Internalf("", "merge: unknown shard kind %d", kind)
}

// SettleFromTip answers the conflict remedy "set the field to the other
// side's value and re-run": a rebase replays the local commits ONE AT A TIME,
// so the pick that first set a conflicting field keeps conflicting however the
// local branch later changed it — the pick in which the operator aligned the
// field is never reached. tip is the shard as the local branch's TIP has it
// (the pre-rebase head); for each field in fields, when tip's value equals
// ours' (the operator took the other side's value), theirs is rewritten to
// carry ours' value so the three-way merge sees agreement. settled reports
// whether EVERY field was settled that way; a field the tip still disputes
// (its value is theirs', or a third one) leaves the conflict standing.
func SettleFromTip(ours, theirs, tip []byte, fields []string) (settledTheirs []byte, settled bool, err error) {
	o, err := rawObject(ours)
	if err != nil {
		return nil, false, Validationf("", "merge: one side is not a JSON object: %v", err)
	}
	t, err := rawObject(theirs)
	if err != nil {
		return nil, false, Validationf("", "merge: one side is not a JSON object: %v", err)
	}
	p, err := rawObject(tip)
	if err != nil {
		return nil, false, Validationf("", "merge: the local tip is not a JSON object: %v", err)
	}
	for _, k := range fields {
		if !bytes.Equal(compactValue(o[k]), compactValue(p[k])) {
			return nil, false, nil
		}
		if v, ok := o[k]; ok {
			t[k] = v
		} else {
			delete(t, k)
		}
	}
	out, err := composeObject(t)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// ShardFieldValues prints the value a shard carries for each of fields, as
// compact JSON ("in-progress" with its quotes, 3, ["a","b"]), for the message
// that names a field two sides set differently: the reader decides between two
// values, and should not have to print a shard to learn them. A key the shard
// does not carry is absent from the result.
func ShardFieldValues(data []byte, fields []string) (map[string]string, error) {
	o, err := rawObject(data)
	if err != nil {
		return nil, Validationf("", "shard is not a JSON object: %v", err)
	}
	out := make(map[string]string, len(fields))
	for _, k := range fields {
		if v, ok := o[k]; ok {
			out[k] = string(compactValue(v))
		}
	}
	return out, nil
}

// ChangedShardFields lists the top-level keys whose value differs between two
// versions of one shard — set, changed or removed — sorted. It is MergeShard's
// own test for "this side changed the key" (compactValue), exposed for the
// caller that must say what replacing a shard WHOLE takes with it. Both
// versions must be given: an empty one reads as an object with no keys, and
// every key of the other would be listed.
func ChangedShardFields(from, to []byte) ([]string, error) {
	f, err := rawObject(from)
	if err != nil {
		return nil, Validationf("", "shard is not a JSON object: %v", err)
	}
	t, err := rawObject(to)
	if err != nil {
		return nil, Validationf("", "shard is not a JSON object: %v", err)
	}
	var changed []string
	for k := range t {
		if !bytes.Equal(compactValue(f[k]), compactValue(t[k])) {
			changed = append(changed, k)
		}
	}
	for k := range f {
		if _, kept := t[k]; !kept {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	return changed, nil
}

// compactValue normalises a raw value for comparison: a hand-edit's whitespace
// must not read as a change. nil (absent) stays nil; a value json cannot
// compact is compared verbatim — it fails the canonicalizer later anyway.
func compactValue(v json.RawMessage) json.RawMessage {
	if v == nil {
		return nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, v); err != nil {
		return v
	}
	return buf.Bytes()
}

// timestampValue reads a raw value as the shard's timestamp form (an RFC 3339
// JSON string); ok is false for null, a non-string, or an unparsable string.
func timestampValue(v json.RawMessage) (time.Time, bool) {
	s, ok := rawString(v)
	if !ok {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

// composeObject writes the merged keys as one compact JSON object, sorted by
// key. The order is immaterial — canonicalShard re-emits the document in the
// struct's key order — sorted only so the intermediate is deterministic.
func composeObject(m map[string]json.RawMessage) ([]byte, error) {
	keys := slices.Sorted(maps.Keys(m))
	var out bytes.Buffer
	out.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			out.WriteByte(',')
		}
		kb, err := encodeCompactNoHTML(k)
		if err != nil {
			return nil, err
		}
		out.Write(kb)
		out.WriteByte(':')
		out.Write(m[k])
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// canonicalShard runs the merged object through the kind's own decoder and
// encoder — the single marshaller path — so a merge result is indistinguishable
// from a shard furrow wrote. The decoders refuse only non-JSON, so the one
// identity field is checked here: a side that was an empty object (a truncated
// blob) would otherwise merge into a nameless zero shard.
func canonicalShard(kind ShardKind, data []byte) ([]byte, error) {
	switch kind {
	case ShardTask:
		t, err := UnmarshalTask(data)
		if err != nil {
			return nil, err
		}
		if t.ID == "" {
			return nil, Validationf("", "merge: result has no id")
		}
		return MarshalTask(t)
	case ShardEpic:
		e, err := UnmarshalEpic(data)
		if err != nil {
			return nil, err
		}
		if e.ID == "" {
			return nil, Validationf("", "merge: result has no id")
		}
		return MarshalEpic(e)
	}
	return nil, Internalf("", "merge: unknown shard kind %d", kind)
}
