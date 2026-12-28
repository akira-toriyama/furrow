package core

import (
	"bytes"
	"encoding/json"
	"maps"
)

// MetaValues are a board's own items on a task or an epic: key -> one JSON
// value, of the type the board's config.toml defines for the key
// ([meta.<key>]). The write path checks the key and the type; nothing in
// furrow reads anything else into a value — no query word, no sort, no lint of
// its content. jq reads it: `furrow ls --json | jq '.[] |
// select(.meta.weather == "rain")'`.
//
// A value is kept as the JSON it was written as, in its canonical form
// (CanonicalMetaValue), and is never decoded into a Go value: a number keeps
// its spelling (1.10, a 19-digit integer and 1e3 read and write back as they
// were — a float64 would round two of them), so the same value written twice
// gives the same shard bytes. The keys need no sorting: encoding/json writes
// a map's keys in order.
type MetaValues map[string]json.RawMessage

// Clone copies the map, so a caller's edit does not reach the record it was
// read from. nil stays nil.
func (m MetaValues) Clone() MetaValues {
	if m == nil {
		return nil
	}
	out := make(MetaValues, len(m))
	for k, v := range m {
		out[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

// Equal reports whether the two hold the same keys and the same values. A nil
// map and an empty one are equal.
func (m MetaValues) Equal(o MetaValues) bool {
	return maps.EqualFunc(m, o, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
}

// canonical puts every value in its canonical form, in place. A value that is
// not JSON (only a caller that built the map by hand can hand one in: a shard
// that parsed holds JSON) is left as it is, and the encoder refuses it.
func (m MetaValues) canonical() {
	for k, v := range m {
		if c, err := CanonicalMetaValue(v); err == nil {
			m[k] = c
		}
	}
}

// StringMetaValue is a string's value, as CanonicalMetaValue gives it: the
// text as it is, < > & included.
func StringMetaValue(s string) (json.RawMessage, error) { return encodeCompactNoHTML(s) }

// JSON type names, as a definition's `type` spells them and MetaType answers.
const (
	JSONString  = "string"
	JSONNumber  = "number"
	JSONBoolean = "boolean"
	JSONArray   = "array"
	JSONObject  = "object"
	JSONNull    = "null"
)

// MetaType names the JSON type of a value: one of the six JSON* names, ""
// for data that is not JSON.
func MetaType(v json.RawMessage) string {
	b := bytes.TrimLeft(v, " \t\r\n")
	if len(b) == 0 {
		return ""
	}
	switch b[0] {
	case '"':
		return JSONString
	case '[':
		return JSONArray
	case '{':
		return JSONObject
	case 't', 'f':
		return JSONBoolean
	case 'n':
		return JSONNull
	}
	return JSONNumber
}

// MetaText is a value as a line of text: a string as itself, any other value
// as its compact JSON. It is what `show` prints after `key = `, and what `epic
// search` matches.
func MetaText(v json.RawMessage) string {
	if MetaType(v) == JSONString {
		if s, ok := rawString(v); ok {
			return s
		}
	}
	return string(compactValue(v))
}
