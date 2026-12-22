package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// V13Keys names what ConvertV14 consumes and nothing else: a key the
// conversion leaves parked is not one, or the shard would be reported forever
// by a lint error whose fix changes nothing. No task key has moved in v14, so
// a task has no v13 key — the keys a v12 furrow wrote included, whose
// conversion went when the upgrade floor rose to v13 — and the conversion
// gives back the bytes it was given.
func TestV13KeysNamesOnlyWhatConvertV14Consumes(t *testing.T) {
	tk, err := UnmarshalTask([]byte(`{"id":"t-0001","title":"x","lane":"ready","priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],` + v13Stamps + v12Keys + `}`))
	if err != nil {
		t.Fatal(err)
	}
	before, err := MarshalTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	if got := tk.V13Keys(); got != nil {
		t.Errorf("Task.V13Keys = %v, want none", got)
	}
	tk.ConvertV14()
	if after, err := MarshalTask(tk); err != nil || string(after) != string(before) || len(tk.ExtraKeys()) != 4 {
		t.Errorf("Task.ConvertV14 changed a v13 task (%v):\n%s\n%s", err, before, after)
	}
}

const (
	v13Stamps = `"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,`
	v12Keys   = `"status":"ready","reviewed":null,"body":"bodies/t-0001.md","parent":"t-0002"`
)

// An epic's `pinned` goes whatever it holds, in any case encoding/json folds
// onto the key (a v13 furrow read those too), and only a true one was a pin. A
// shard without the key was not pinned. The keys v14 does not know stay
// parked, and a second run finds nothing.
func TestEpicConvertV14DropsPinned(t *testing.T) {
	for _, c := range []struct {
		name, key string
		keys      []string
		pinned    bool
	}{
		{"true", `"pinned":true,`, []string{"pinned"}, true},
		{"false", `"pinned":false,`, []string{"pinned"}, false},
		{"null", `"pinned":null,`, []string{"pinned"}, false},
		{"another case", `"Pinned":true,`, []string{"Pinned"}, true},
		{"absent", ``, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"","active":false,"labels":[],"repos":[],"meta":{},` + v13Stamps + `"deps":[],"standing":false,` + c.key + v12Keys + `}`))
			if err != nil {
				t.Fatal(err)
			}
			if got := e.V13Keys(); !slices.Equal(got, c.keys) {
				t.Errorf("Epic.V13Keys = %v, want %v", got, c.keys)
			}
			if changed, pinned := e.ConvertV14(); changed != (c.keys != nil) || pinned != c.pinned {
				t.Errorf("Epic.ConvertV14 = changed %v, pinned %v; want %v, %v", changed, pinned, c.keys != nil, c.pinned)
			}
			if got, want := e.ExtraKeys(), []string{"body", "parent", "reviewed", "status"}; !slices.Equal(got, want) {
				t.Errorf("parked after the conversion = %v, want the unknown keys %v", got, want)
			}
			if changed, pinned := e.ConvertV14(); changed || pinned || e.V13Keys() != nil {
				t.Errorf("a second conversion = changed %v, pinned %v, V13Keys %v; want a no-op", changed, pinned, e.V13Keys())
			}
		})
	}
}

// consumedKeys is how V13Keys reads a conversion's answer off the parked keys:
// the ones that went, sorted, and nil when none did.
func TestConsumedKeysNamesTheKeysThatWent(t *testing.T) {
	parked := func(keys ...string) extras {
		x := extras{}
		for _, k := range keys {
			x[k] = json.RawMessage(`1`)
		}
		return x
	}
	for _, c := range []struct {
		name          string
		before, after extras
		want          []string
	}{
		{"some went", parked("c", "a", "b"), parked("b"), []string{"a", "c"}},
		{"all went", parked("b", "a"), nil, []string{"a", "b"}},
		{"none went", parked("a"), parked("a"), nil},
	} {
		if got := consumedKeys(c.before, c.after); !slices.Equal(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("%s: consumedKeys = %v, want %s", c.name, got, strings.Join(c.want, ","))
		}
	}
}
