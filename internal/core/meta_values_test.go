package core

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// strMeta is a meta of string values, the form every meta had before v14.
func strMeta(m map[string]string) MetaValues {
	out := make(MetaValues, len(m))
	for k, v := range m {
		raw, err := StringMetaValue(v)
		if err != nil {
			panic(err)
		}
		out[k] = raw
	}
	return out
}

// A value's canonical form: compact, keys sorted at every depth, every number
// spelled as written, < > & as they are. Anything that is not one JSON value
// is an error.
func TestCanonicalMetaValue(t *testing.T) {
	for in, want := range map[string]string{
		`{ "b": 1, "a": [1.10, 1e3, {"z": true, "y": null}] }`: `{"a":[1.10,1e3,{"y":null,"z":true}],"b":1}`,
		`1234567890123456789`:           `1234567890123456789`,
		`"a, b <c> & d"`:                `"a, b <c> & d"`,
		` [ "internal/app" , "docs" ] `: `["internal/app","docs"]`,
		`"\u00e9"`:                      `"é"`,
	} {
		got, err := CanonicalMetaValue([]byte(in))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %s (%v), want %s", in, got, err, want)
		}
	}
	for _, bad := range []string{``, `1 2`, `{`, `rain`, `"a" "b"`} {
		if got, err := CanonicalMetaValue([]byte(bad)); err == nil {
			t.Errorf("%q: got %s, want an error", bad, got)
		}
	}
}

func TestMetaTypeAndText(t *testing.T) {
	for in, want := range map[string][2]string{
		`"rain"`:          {JSONString, "rain"},
		`1.10`:            {JSONNumber, "1.10"},
		`-3`:              {JSONNumber, "-3"},
		`true`:            {JSONBoolean, "true"},
		`["a","b"]`:       {JSONArray, `["a","b"]`},
		`{"a":1}`:         {JSONObject, `{"a":1}`},
		`null`:            {JSONNull, "null"},
		"[\n  \"a\"\n  ]": {JSONArray, `["a"]`},
	} {
		if typ, text := MetaType(json.RawMessage(in)), MetaText(json.RawMessage(in)); typ != want[0] || text != want[1] {
			t.Errorf("%s: got (%s, %s), want %v", in, typ, text, want)
		}
	}
}

// A task's meta is the last key of its shard, {} when there is none, and a
// value reads and writes back byte for byte: a number keeps its spelling, an
// object its keys in order, and a hand edit's spacing is gone after a write.
func TestTaskMetaRoundTripsAsWritten(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 1, 2, 3, 0, time.UTC)
	plain, err := MarshalTask(&Task{ID: "t-a", Title: "a", Lane: "inbox", Created: t0, Updated: t0})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(plain, []byte("\"meta\": {}\n}\n")) {
		t.Fatalf("a task with no meta must end with \"meta\": {}:\n%s", plain)
	}
	tk := &Task{ID: "t-a", Title: "a", Lane: "inbox", Created: t0, Updated: t0, Meta: MetaValues{
		"estimate": json.RawMessage(`1.10`),
		"big":      json.RawMessage(`1234567890123456789`),
		"exp":      json.RawMessage(`1e3`),
		"paths":    json.RawMessage(`[ "internal/app", "docs" ]`),
		"obj":      json.RawMessage(`{"z": 1, "a": 2}`),
		"weather":  json.RawMessage(`"a, b <c>"`),
	}}
	first, err := MarshalTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	read, err := UnmarshalTask(first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := MarshalTask(read)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("a read and a write changed the bytes:\n%s\n---\n%s", first, second)
	}
	for k, want := range map[string]string{
		"estimate": `1.10`, "big": `1234567890123456789`, "exp": `1e3`,
		"paths": `["internal/app","docs"]`, "obj": `{"a":2,"z":1}`, "weather": `"a, b <c>"`,
	} {
		if got := string(compactValue(read.Meta[k])); got != want {
			t.Errorf("%s = %s, want %s", k, got, want)
		}
	}
}

// metaShard is a task shard carrying meta m on top of the merge fixture's
// base task.
func metaShard(t *testing.T, m map[string]string) []byte {
	t.Helper()
	t0 := time.Date(2026, 10, 5, 4, 47, 0, 0, time.UTC)
	tk := &Task{ID: "t-kbjr", Title: "shared", Lane: "ready", Priority: 10, Created: t0, Updated: t0, Meta: MetaValues{}}
	for k, v := range m {
		tk.Meta[k] = json.RawMessage(v)
	}
	data, err := MarshalTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sync merges a meta key by key: two keys set on two clones both land, a key
// one side removed goes, and only one key set to two values is a conflict,
// named meta.<key>. An array is one value: two lists that differ conflict,
// and their elements are not merged.
func TestMergeShardMergesMetaKeyByKey(t *testing.T) {
	base := metaShard(t, map[string]string{"gone": `"x"`, "paths": `["a"]`})
	ours := metaShard(t, map[string]string{"gone": `"x"`, "paths": `["a"]`, "weather": `"rain"`})
	theirs := metaShard(t, map[string]string{"paths": `["a"]`, "estimate": `1.10`})
	merged, conflicts, err := MergeShard(ShardTask, base, ours, theirs)
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("err=%v conflicts=%v", err, conflicts)
	}
	want := metaShard(t, map[string]string{"paths": `["a"]`, "weather": `"rain"`, "estimate": `1.10`})
	if !bytes.Equal(merged, want) {
		t.Fatalf("merged:\n%s\nwant:\n%s", merged, want)
	}

	ours = metaShard(t, map[string]string{"gone": `"x"`, "paths": `["a","b"]`, "weather": `"rain"`})
	theirs = metaShard(t, map[string]string{"gone": `"x"`, "paths": `["a","c"]`, "weather": `"sun"`})
	if _, conflicts, err = MergeShard(ShardTask, base, ours, theirs); err != nil || !slices.Equal(conflicts, []string{"meta.paths", "meta.weather"}) {
		t.Fatalf("conflicts = %v (err %v), want meta.paths and meta.weather", conflicts, err)
	}

	// Both sides created the shard, one with a meta: it lands.
	created, conflicts, err := MergeShard(ShardTask, nil, metaShard(t, nil), metaShard(t, map[string]string{"weather": `"rain"`}))
	if err != nil || len(conflicts) > 0 || !strings.Contains(string(created), `"weather": "rain"`) {
		t.Fatalf("err=%v conflicts=%v\n%s", err, conflicts, created)
	}
}

// An epic's meta merges the same way.
func TestMergeShardMergesAnEpicsMetaKeyByKey(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 4, 47, 0, 0, time.UTC)
	epic := func(m map[string]string) []byte {
		e := &Epic{ID: "e-kbjr", Title: "shared", Lane: "active", Created: t0, Updated: t0, Meta: MetaValues{}}
		for k, v := range m {
			e.Meta[k] = json.RawMessage(v)
		}
		data, err := MarshalEpic(e)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	merged, conflicts, err := MergeShard(ShardEpic, epic(nil), epic(map[string]string{"weather": `"rain"`}), epic(map[string]string{"paths": `["docs"]`}))
	if err != nil || len(conflicts) > 0 || !bytes.Equal(merged, epic(map[string]string{"weather": `"rain"`, "paths": `["docs"]`})) {
		t.Fatalf("err=%v conflicts=%v\n%s", err, conflicts, merged)
	}
	if _, conflicts, err = MergeShard(ShardEpic, epic(nil), epic(map[string]string{"weather": `"rain"`}), epic(map[string]string{"weather": `"sun"`})); err != nil || !slices.Equal(conflicts, []string{"meta.weather"}) {
		t.Fatalf("conflicts = %v (err %v), want meta.weather", conflicts, err)
	}
}

// The other three readers of a shard's fields take a meta key as their unit
// too: what replacing a shard whole takes with it, the value a refusal
// prints, and the settling of a key the operator set to the other side's
// value.
func TestShardFieldReadersNameAMetaKey(t *testing.T) {
	from := metaShard(t, map[string]string{"paths": `["a"]`})
	to := metaShard(t, map[string]string{"paths": `["a"]`, "weather": `"rain"`})
	changed, err := ChangedShardFields(from, to)
	if err != nil || !slices.Equal(changed, []string{"meta.weather"}) {
		t.Errorf("ChangedShardFields = %v (%v), want [meta.weather]", changed, err)
	}
	vals, err := ShardFieldValues(to, []string{"meta.weather", "meta.none"})
	if err != nil || len(vals) != 1 || vals["meta.weather"] != `"rain"` {
		t.Errorf("ShardFieldValues = %v (%v)", vals, err)
	}

	ours := metaShard(t, map[string]string{"weather": `"sun"`, "paths": `["a"]`})
	theirs := metaShard(t, map[string]string{"weather": `"rain"`, "paths": `["b"]`})
	settled, ok, err := SettleFromTip(ours, theirs, ours, []string{"meta.weather"})
	if err != nil || !ok {
		t.Fatalf("SettleFromTip: ok=%v err=%v", ok, err)
	}
	var obj struct {
		Meta map[string]json.RawMessage `json:"meta"`
	}
	if err := json.Unmarshal(settled, &obj); err != nil {
		t.Fatal(err)
	}
	if string(obj.Meta["weather"]) != `"sun"` || string(compactValue(obj.Meta["paths"])) != `["b"]` {
		t.Errorf("settled theirs: %s", settled)
	}
}

// A meta that is not an object (a hand edit) is one field to the merge, as
// before: it is not opened, and two different ones conflict as `meta`.
func TestMergeShardKeepsANonObjectMetaWhole(t *testing.T) {
	base := metaShard(t, nil)
	odd := bytes.Replace(base, []byte(`"meta": {}`), []byte(`"meta": "odd"`), 1)
	other := bytes.Replace(base, []byte(`"meta": {}`), []byte(`"meta": "other"`), 1)
	if _, conflicts, err := MergeShard(ShardTask, base, odd, other); err != nil || !slices.Equal(conflicts, []string{"meta"}) {
		t.Fatalf("conflicts = %v (err %v), want [meta]", conflicts, err)
	}
}
