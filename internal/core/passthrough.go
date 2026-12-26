package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Unknown-key passthrough — the other half of the version gate.
//
// #112 made the board's layout version an INPUT to every write, so a binary can
// only write a board that declares its exact layout. That closes the 2026-07-13
// outage: a routine write can no longer migrate a shared board behind its owner's
// back. But every bit of that protection is keyed on the version being BUMPED.
//
// If a future furrow adds a shard field and does NOT bump SchemaVersion — because
// the change looks "additive" — then meta.json still declares the layout the old
// binary already knows, no gate fires anywhere, and an older binary reads the
// shard, drops the key it doesn't know
// (encoding/json's lenient unmarshal), and writes the loss back on its next save.
// One ordinary write, one destroyed field, no error. 2026-07-13 was only visible
// because someone did the right thing and bumped; this is its silent twin.
//
// The fix is not another rule to remember. It is to make the round-trip lossless:
// PRESERVE what you do not understand. A shard's unknown keys are parked in an
// extras map and re-emitted on the way out, so an old binary hands a future field
// back exactly as it found it.
//
// It lives beside the marshaller, on the STORE's write path, because that is
// where the data is: core.UnmarshalTask parks the unknown keys, core.MarshalTask
// puts them back. The byte recipe (2-space indent, no HTML escaping, trailing
// newline) is not duplicated — the object is composed COMPACTLY here and indented
// once, as a finished document.

// extras carries the keys a shard had that this binary does not know. nil when
// there are none — which is the overwhelmingly common case, and keeps a shard
// written by a current binary byte-identical to what it has always written.
type extras map[string]json.RawMessage

// dropFlag removes the parked key named key, whatever its value, and reports
// whether it held true (set) and whether it was there at all (found). It is
// how a layout conversion discards a bool the new layout no longer has (see
// Epic.ConvertV14's `pinned`). The match is encoding/json's own (a simple case
// fold), since that is how the older furrow read the key into its field.
func (x *extras) dropFlag(key string) (set, found bool) {
	vals := x.dropKey(key)
	return slices.Contains(vals, "true"), len(vals) > 0
}

// dropKey is dropFlag for a value of any shape: it removes the parked key and
// returns what it held as raw JSON, nil when it was not there. Two spellings
// of one key can both be parked, so there can be two.
func (x *extras) dropKey(key string) []string {
	var vals []string
	for k, raw := range *x {
		if !strings.EqualFold(k, key) {
			continue
		}
		vals = append(vals, strings.TrimSpace(string(raw)))
		delete(*x, k)
	}
	if len(*x) == 0 {
		*x = nil
	}
	return vals
}

// dropStrings is dropFlag for a list of strings: it removes the parked key
// and returns what it held. A value that is no such list stays parked and is
// not found: no older furrow could read a shard that held it, so what it was
// meant to say is unknown, and lint names it as an unknown key instead.
func (x *extras) dropStrings(key string) (vals []string, found bool) {
	for k, raw := range *x {
		if !strings.EqualFold(k, key) {
			continue
		}
		var list []string
		if err := json.Unmarshal(raw, &list); err != nil {
			continue
		}
		found = true
		vals = append(vals, list...)
		delete(*x, k)
	}
	if !found {
		return nil, false
	}
	if len(*x) == 0 {
		*x = nil
	}
	return sortDedup(vals), true
}

// knownNames returns the json key names a struct type declares, so unmarshalling
// can tell "a field I know" from "a field from the future". Derived by reflection
// rather than hand-listed: a hand-list would drift the moment someone adds a
// field, and drifting is the exact failure this file exists to prevent.
func knownNames(v any) []string {
	rt := reflect.TypeOf(v)
	names := make([]string, 0, rt.NumField())
	for i := 0; i < rt.NumField(); i++ {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue // the unexported extras carrier is not on disk
		}
		names = append(names, name)
	}
	return names
}

// isKnown reports whether encoding/json already consumed this shard key into a
// struct field. It MUST agree with encoding/json EXACTLY, in BOTH directions —
// each disagreement is its own corruption bug, and both were reproduced
// end-to-end against the real binary before this was fixed:
//
//   - A key json takes but we call unknown is parked AND re-emitted, so the shard
//     ends up carrying it twice.
//   - A key json ignores but we call known is deleted — the silent data loss this
//     whole file exists to prevent, reintroduced by the guard against it.
//
// encoding/json matches an object key to a field by preferring an exact match and
// otherwise accepting a UNICODE SIMPLE CASE-FOLD match (its internal foldName).
// strings.EqualFold is that same relation, which is why it is used here instead of
// the obvious strings.ToLower over a set: lowercasing and case-FOLDING are not the
// same function, and they disagree in both directions.
//
//   - json folds it, ToLower does not — "depſ" (U+017F LATIN SMALL LETTER LONG S)
//     is fed to Task.Deps by json, while ToLower leaves it unequal to "deps". A
//     ToLower set parks it, the shard then carries BOTH "deps" and "depſ", and
//     extras are re-emitted LAST — so the stale copy wins on the next read and
//     a removed dep comes back. The task waits on that edge forever.
//   - ToLower folds it, json does not — "İd" (U+0130 LATIN CAPITAL LETTER I WITH
//     DOT ABOVE) lowercases to "id", but its SimpleFold orbit is empty, so json
//     never matches it. A ToLower set calls it known and DROPS it while Task.ID
//     stays empty — destroying the key and the task's identity, silently.
//
// EqualFold agrees with json on both, so a key is parked if and only if json
// ignored it. It subsumes the exact match too, so one comparison covers both of
// json's cases; the scan is linear over one struct's field names, once per shard
// key, which is why no index is built.
func isKnown(names []string, key string) bool {
	for _, n := range names {
		if strings.EqualFold(n, key) {
			return true
		}
	}
	return false
}

// rawObject decodes one shard's bytes to its top-level keys with every value
// left verbatim (json.RawMessage). It is the ONE generic decoder of shard bytes
// — splitExtras parks unknown keys through it and MergeShard (merge.go) reads
// the three sides of a conflicted shard through it — and it lives here because
// decoding a shard's bytes is this file's monopoly (check-marshal-singlepath.sh
// guards every other file against encoding/json). nil data is an empty object:
// the "no base" side of a both-added merge.
func rawObject(data []byte) (map[string]json.RawMessage, error) {
	if len(data) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	if all == nil {
		return nil, errors.New("not a JSON object")
	}
	return all, nil
}

// splitExtras separates a raw object's keys into the ones the struct declares and
// the ones it does not. The unknown ones are returned verbatim (json.RawMessage),
// never parsed into a Go shape we would then have to re-derive — preserving is
// the point, and a value we do not understand is a value we must not rewrite.
func splitExtras(data []byte, known []string) (extras, error) {
	all, err := rawObject(data)
	if err != nil {
		return nil, err
	}
	for k := range all {
		if isKnown(known, k) { // encoding/json already took it
			delete(all, k)
		}
	}
	if len(all) == 0 {
		return nil, nil // the common case: no allocation, and extras stays nil
	}
	return all, nil
}

// encodeCompactNoHTML serializes v with the recipe's escaping rule but WITHOUT
// indentation — the indentation is applied once, to the finished document, by
// encodeCanonicalWithExtras. Doing it here too would mean two places knew the
// indent rules.
//
// The escaping matters even in the compact form: json.Marshal would turn `<`
// into `\u003c`, and the outer encoder's SetEscapeHTML(false) cannot undo an
// escape that already happened — it can only decline to add one. So a plain
// json.Marshal here would silently break the "CJK and < > & survive verbatim"
// property that makes an app-write equal a hand-edit.
func encodeCompactNoHTML(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// CanonicalMetaValue gives one JSON value in the form a shard holds it:
// compact, an object's keys sorted, at every depth, and every number spelled
// as it was written. It is an error for data that is not exactly one JSON
// value. It decodes here, with the other decoders of shard bytes
// (check-marshal-singlepath.sh): a meta value is persisted as it reads.
func CanonicalMetaValue(data []byte) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return encodeCompactNoHTML(v)
}

// spliceExtras appends the unknown keys to a compact JSON object, sorted by key.
//
// Sorted, and always after the known keys: a map's iteration order is random, and
// a random key order would rewrite every shard on every save — destroying the
// zero-git-churn property that fsstore.Save's byte-comparison rests on.
func spliceExtras(obj []byte, extras extras) ([]byte, error) {
	if len(extras) == 0 {
		return obj, nil
	}
	if !bytes.HasSuffix(obj, []byte("}")) {
		return nil, Internalf("", "cannot splice unknown keys into a non-object: %s", obj)
	}
	keys := slices.Sorted(maps.Keys(extras))

	out := bytes.NewBuffer(obj[:len(obj)-1])
	empty := out.Len() == 1 // the object was "{}" — no comma before the first key
	for _, k := range keys {
		if !empty {
			out.WriteByte(',')
		}
		empty = false
		kb, err := encodeCompactNoHTML(k)
		if err != nil {
			return nil, err
		}
		out.Write(kb)
		out.WriteByte(':')
		// Compact the value: it came off disk and may carry any whitespace. The
		// outer encoder re-indents the whole document uniformly, so a value that
		// arrived pretty-printed and one that arrived compact end up identical —
		// which is what makes the round-trip a fixed point.
		var vb bytes.Buffer
		if err := json.Compact(&vb, extras[k]); err != nil {
			return nil, err
		}
		out.Write(vb.Bytes())
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

var (
	taskKnownKeys = knownNames(Task{})
	epicKnownKeys = knownNames(Epic{})
	metaKnownKeys = knownNames(Meta{})
)

// THE CONTRACT the three carriers (Task, Epic, Meta) point at:
// `extras` holds the top-level keys this binary does not know — a field
// written by a NEWER furrow that did not bump SchemaVersion, so no version
// gate fired; without the carrier one ordinary write would silently destroy
// that field. It is UNEXPORTED, and structurally so: encoding/json cannot see
// it, so it never surfaces as a literal "extras" key and never leaks into the
// cli's --json views. nil when there were none, the normal case.
//
// encodeCanonicalWithExtras is the encoder every Marshal* runs: a value's known
// fields plus the unknown keys it arrived with. It indents the finished document
// in ONE pass so the byte recipe's indent rules live in exactly one place.
//
// NOTE ON WHY THIS IS NOT A MarshalJSON METHOD: a MarshalJSON on Task would be
// PROMOTED to every struct that embeds it — and internal/cli's --json views embed
// core.Task to add body / snippet / reason / mentioned_by beside it. Go would
// then use the promoted method for the OUTER struct and silently drop every
// sibling field. So the splice happens here, on the store's write path, where the
// data actually lives. A consequence, deliberately accepted: the CLI's --json view
// projects the keys this binary KNOWS; the unknown ones are preserved on disk but
// not surfaced there. Preserving beats displaying — losing them is the bug.
func encodeCanonicalWithExtras(v any, extras extras) ([]byte, error) {
	compact, err := encodeCompactNoHTML(v)
	if err != nil {
		return nil, err
	}
	compact, err = spliceExtras(compact, extras)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, compact, "", "  "); err != nil {
		return nil, err
	}
	b.WriteByte('\n') // the recipe's trailing newline (Encode would have added it)
	return b.Bytes(), nil
}

// rawString decodes one raw value as a JSON string; ok is false for null or
// any non-string value. The one string decoder for shard values, used by the
// merge's timestamp reads (merge.go).
func rawString(raw json.RawMessage) (s string, ok bool) {
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

// extraKeys names the unknown keys a record arrived with, sorted; nil when there
// are none. There is deliberately no way INTO an extras map other than
// unmarshalling a shard — furrow must never be able to invent an unknown key —
// and exactly two ways out: reading the names (here), and the explicit,
// human-invoked prune (ClearExtras, the engine of `furrow tidy
// --unknown-keys`). Nothing else may drop one: auto-deleting a key we do not
// understand is the bug this file exists to prevent.
func extraKeys(e extras) []string {
	return slices.Sorted(maps.Keys(e))
}

// ExtraKeys reports the keys this record carried that furrow does not know.
//
// EVERY persisted type exposes it, and that is not symmetry for its own sake:
// all of them are machine-written, and all declare additionalProperties: true
// in their published schema — so `furrow lint` (internal/app.Lint) is the only
// thing left that can say "this key is preserved, but IGNORED". A type that
// parked unknown keys without an accessor would hide a typo in meta.json or
// an epic from every tool furrow has — where "forever" ends
// only at the operator's own `furrow tidy --unknown-keys`.
func (t *Task) ExtraKeys() []string { return extraKeys(t.extras) }

// ExtraKeys reports the keys meta.json carried that furrow does not know.
func (m *Meta) ExtraKeys() []string { return extraKeys(m.extras) }

// ExtraKeys reports the keys this epic shard carried that furrow does not know.
func (e *Epic) ExtraKeys() []string { return extraKeys(e.extras) }

func clearExtras(e *extras) []string {
	keys := extraKeys(*e)
	*e = nil
	return keys
}

// ClearExtras drops every unknown key this record carries and returns their
// names, sorted (nil when it carried none). It is the ONE deliberate exit from
// the passthrough — the engine of `furrow tidy --unknown-keys` — and it exists
// because "kept for a human" (upgrade's wording) was a promise with no tool
// behind it: the human it kept the keys for had no way to drop them short of
// hand-editing a machine-written shard, which the store contract forbids. The
// decision stays the human's: nothing calls this on an ordinary write path,
// the CLI previews the exact (record, keys) list first, and dropping a key a
// NEWER binary wrote is the caller's stated risk, not an accident.
func (t *Task) ClearExtras() []string { return clearExtras(&t.extras) }

// ClearExtras drops meta.json's unknown keys — see Task.ClearExtras.
func (m *Meta) ClearExtras() []string { return clearExtras(&m.extras) }

// ClearExtras drops this epic shard's unknown keys — see Task.ClearExtras.
func (e *Epic) ClearExtras() []string { return clearExtras(&e.extras) }

// cloneExtras copies the passthrough carrier (nil stays nil).
func cloneExtras(e extras) extras {
	if e == nil {
		return nil
	}
	out := make(extras, len(e))
	for k, v := range e {
		out[k] = append([]byte(nil), v...)
	}
	return out
}
