package core

import (
	"strings"
	"testing"
)

// ConvertV13's one step so far, on the shapes a shard can arrive in: a v12
// task (`status`), one already converted, one a hand edit left carrying both
// keys, and one whose `status` is not a string. The parked key is consumed
// only when it is used; a value the conversion cannot read stays where the
// passthrough put it, for lint to name.
func TestConvertV13MovesStatusToLane(t *testing.T) {
	shard := func(keys string) []byte {
		return []byte(`{"id":"t-0001","title":"x",` + keys + `"priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,"reviewed":null,"body":"bodies/t-0001.md"}`)
	}
	for _, c := range []struct {
		name, keys, lane string
		parked           []string
	}{
		{"a v12 task", `"status":"ready",`, "ready", nil},
		{"the key in another case, as json read it", `"Status":"ready",`, "ready", nil},
		{"already v13", `"lane":"backlog",`, "backlog", nil},
		{"both keys: lane wins and status goes", `"lane":"backlog","status":"ready",`, "backlog", nil},
		{"a status that is not a string stays parked", `"status":7,`, "", []string{"status"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tk, err := UnmarshalTask(shard(c.keys))
			if err != nil {
				t.Fatal(err)
			}
			tk.ConvertV13()
			if tk.Lane != c.lane {
				t.Errorf("Lane = %q, want %q", tk.Lane, c.lane)
			}
			if got := tk.ExtraKeys(); strings.Join(got, ",") != strings.Join(c.parked, ",") {
				t.Errorf("parked keys = %v, want %v", got, c.parked)
			}
			// Idempotent: a second pass over a converted task changes nothing.
			before, err := MarshalTask(tk)
			if err != nil {
				t.Fatal(err)
			}
			tk.ConvertV13()
			after, err := MarshalTask(tk)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Errorf("a second ConvertV13 changed the task:\n%s\n%s", before, after)
			}
			if c.parked == nil && strings.Contains(string(after), `"status"`) {
				t.Errorf("the converted shard still says `status`:\n%s", after)
			}
		})
	}
}
