package core

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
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
// Anything else that both sides set to different values is a real conflict
// (but for the priority of a shard both closed, closedOrderField) — and so is
// ANY `closed` difference on a shard any side of which carries a
// `repeat` rule (see repeatCloseConflict).
var mergeTimestamps = map[string]func(a, b time.Time) time.Time{
	"updated":   latestStamp,
	"closed":    earliestStamp,
	"activated": latestStamp,
}

// closedOrderField is the key whose both-sides-changed case is no dispute
// where both sides CLOSED the shard into one lane: a close keeps the task's
// priority, or gives it the lane's tail when that number is taken there, and
// each side counted the tail among the tasks it had closed — the second close
// of one task stopped the sync on two free numbers nobody chose (t-rbvq). No
// one orders a closed lane either: `done` says nothing of the number it took,
// and lint leaves closed tasks out of priority-duplicate. The merge takes the
// first close's number with its `closed` (firstClose).
const closedOrderField = "priority"

// firstClose is the side whose close came first, of two that both closed the
// shard into one lane — ours (upstream) when the two stamps agree — and nil
// when either side is open or the two lanes differ (that difference is the
// dispute, and lane names it).
func firstClose(ours, theirs map[string]json.RawMessage) map[string]json.RawMessage {
	ot, oOK := timestampValue(ours["closed"])
	tt, tOK := timestampValue(theirs["closed"])
	lane := compactValue(ours["lane"])
	if !oOK || !tOK || lane == nil || !bytes.Equal(lane, compactValue(theirs["lane"])) {
		return nil
	}
	if tt.Before(ot) {
		return theirs
	}
	return ours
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
// names and the priority of a shard both sides closed (closedOrderField).
// conflicts lists those keys, sorted; when it is non-empty merged is nil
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
// rebase, on the occurrences they minted — one from each, or one from the
// local close alone where upstream's ended the series (app's seriesForks) —
// and the steps that stop and the removed-against-written one print end in
// this merge: a conflict here would be a stop after the last step, on a stamp
// no command sets. What is left is a series the local close ended and
// upstream's carries on, which the app says (noteSeriesGoingOn). A rule on
// either side keeps the conflict.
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
	expandMeta(b, o, t)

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
		default:
			if k == closedOrderField {
				if first := firstClose(o, t); first != nil {
					v = compactValue(first[k])
					break
				}
				conflicts = append(conflicts, k)
				continue
			}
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
	if err := foldMeta(out); err != nil {
		return nil, nil, Internalf("", "merge: compose: %v", err)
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
		return TaskShards.Marshal(&Task{})
	case ShardEpic:
		return EpicShards.Marshal(&Epic{})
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
	expandMeta(o, t, p)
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
	if err := foldMeta(t); err != nil {
		return nil, false, err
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
	expandMeta(o)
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
	expandMeta(f, t)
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

// metaField is the key of a record's meta (Task.Meta, Epic.Meta), and
// metaItem the prefix of one item of it opened by expandMeta.
const (
	metaField = "meta"
	metaItem  = metaField + "."
)

// expandMeta opens the `meta` object of each of sides, in place, into one key
// per item, meta.<key>, so that the four readers of a shard's fields above
// take an item as their unit, as they take a field: two clones that set two
// different keys both land, and only one key set to two values is a conflict,
// named meta.<key>. The unit is still the whole value: an array is one value,
// and its elements are not merged. foldMeta closes the object again.
//
// It opens none when a side's meta is not an object (a hand edit), or when a
// side carries a top-level key that already reads meta.<...>: there the
// object stays one field, as before.
func expandMeta(sides ...map[string]json.RawMessage) {
	items := make([]map[string]json.RawMessage, len(sides))
	for i, m := range sides {
		for k := range m {
			if strings.HasPrefix(k, metaItem) {
				return
			}
		}
		v, ok := m[metaField]
		if !ok {
			continue
		}
		obj, err := rawObject(v)
		if MetaType(v) != JSONObject || err != nil {
			return
		}
		items[i] = obj
	}
	for i, m := range sides {
		if _, ok := m[metaField]; !ok {
			continue
		}
		delete(m, metaField)
		for k, v := range items[i] {
			m[metaItem+k] = v
		}
	}
}

// foldMeta is expandMeta undone: the meta.<key> entries of m become one
// `meta` object again. With none left, m has no `meta`, and the decoder reads
// the record's as {}.
func foldMeta(m map[string]json.RawMessage) error {
	items := map[string]json.RawMessage{}
	for k, v := range m {
		if name, ok := strings.CutPrefix(k, metaItem); ok {
			items[name] = v
			delete(m, k)
		}
	}
	if len(items) == 0 {
		return nil
	}
	obj, err := composeObject(items)
	if err != nil {
		return err
	}
	m[metaField] = obj
	return nil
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
		return canonical(TaskShards, data)
	case ShardEpic:
		return canonical(EpicShards, data)
	}
	return nil, Internalf("", "merge: unknown shard kind %d", kind)
}

func canonical[T any](k Shards[T], data []byte) ([]byte, error) {
	rec, err := k.Unmarshal(data)
	if err != nil {
		return nil, err
	}
	if k.ID(rec) == "" {
		return nil, Validationf("", "merge: result has no id")
	}
	return k.Marshal(rec)
}
