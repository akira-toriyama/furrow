package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// V13Keys names what ConvertV14 consumes and nothing else: a key the
// conversion leaves parked is not one, or the shard would be reported forever
// by a lint error whose fix changes nothing. v14 has moved no key yet, so no
// parked key is a v13 one — the keys a v12 furrow wrote included, whose
// conversion went when the upgrade floor rose to v13 — and the conversion
// gives back the bytes it was given.
func TestV13KeysNamesOnlyWhatConvertV14Consumes(t *testing.T) {
	const stamps = `"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,`
	const v12 = `"status":"ready","reviewed":null,"body":"bodies/t-0001.md","parent":"t-0002"`

	tk, err := UnmarshalTask([]byte(`{"id":"t-0001","title":"x","lane":"ready","priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],` + stamps + v12 + `}`))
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

	e, err := UnmarshalEpic([]byte(`{"id":"e-0001","title":"x","goal":"","active":false,"labels":[],"repos":[],"meta":{},` + stamps + `"deps":[],"standing":false,"pinned":true,` + v12 + `}`))
	if err != nil {
		t.Fatal(err)
	}
	if before, err = MarshalEpic(e); err != nil {
		t.Fatal(err)
	}
	if got := e.V13Keys(); got != nil {
		t.Errorf("Epic.V13Keys = %v, want none", got)
	}
	if e.ConvertV14() {
		t.Error("Epic.ConvertV14 reports a change, so the upgrade would count and save an epic it did not convert")
	}
	if after, err := MarshalEpic(e); err != nil || string(after) != string(before) || len(e.ExtraKeys()) != 4 {
		t.Errorf("Epic.ConvertV14 changed a v13 epic (%v):\n%s\n%s", err, before, after)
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
