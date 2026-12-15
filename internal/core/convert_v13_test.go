package core

import (
	"strings"
	"testing"
	"time"
)

// ConvertV13's `status` step, on the shapes a shard can arrive in: a v12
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

// The `anchor` step: a v12 follower's pointer moves to `follows` with its
// value, and the same four shapes hold. The epic's `anchor` is another key on
// another shard and is not this function's business.
func TestConvertV13MovesATasksAnchorToFollows(t *testing.T) {
	shard := func(keys string) []byte {
		return []byte(`{"id":"t-0001","title":"x","lane":"ready","priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,"reviewed":null,"body":"bodies/t-0001.md","due":"2026-11-07T00:00:00Z"` + keys + `}`)
	}
	for _, c := range []struct {
		name, keys, follows string
		parked              []string
	}{
		{"a v12 follower", `,"anchor":"e-fest"`, "e-fest", nil},
		{"the key in another case, as json read it", `,"Anchor":"e-fest"`, "e-fest", nil},
		{"already v13", `,"follows":"e-fest"`, "e-fest", nil},
		{"a task that follows nothing", ``, "", nil},
		{"both keys: follows wins and anchor goes", `,"follows":"e-fest","anchor":"e-old"`, "e-fest", nil},
		{"an anchor that is not a string stays parked", `,"anchor":7`, "", []string{"anchor"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tk, err := UnmarshalTask(shard(c.keys))
			if err != nil {
				t.Fatal(err)
			}
			tk.ConvertV13()
			if tk.Follows != c.follows {
				t.Errorf("Follows = %q, want %q", tk.Follows, c.follows)
			}
			if tk.Lane != "ready" {
				t.Errorf("Lane = %q: the anchor step touched another field", tk.Lane)
			}
			if got := tk.ExtraKeys(); strings.Join(got, ",") != strings.Join(c.parked, ",") {
				t.Errorf("parked keys = %v, want %v", got, c.parked)
			}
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
			if c.parked == nil && strings.Contains(string(after), `"anchor"`) {
				t.Errorf("the converted shard still says `anchor`:\n%s", after)
			}
		})
	}
}

// The epic step: a v12 epic's activation record was the newest line of its
// body in the one shape `epic activate` wrote, and that stamp becomes
// `activated`. The lines are read exactly as the v12 furrow read them, so the
// epic that furrow named as previous is the one this furrow names.
func TestEpicConvertV13CarriesTheNewestBodyRecord(t *testing.T) {
	at := func(s string) *time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	for _, c := range []struct {
		name, body string
		had, want  *time.Time
	}{
		{"one bare line", "# epic\n\n2026-11-05 14:21 activated\n", nil, at("2026-11-05T14:21:00Z")},
		{"a line with a reason", "2026-11-05 14:21 activated — user: start here\n", nil, at("2026-11-05T14:21:00Z")},
		{"the newest stamp, not the last line (bodies are union-merged)",
			"2026-12-13 03:54 activated — c\n\nprose\n\n2026-11-05 14:21 activated — a\n\n2026-11-09 04:07 activated\n", nil, at("2026-12-13T03:54:00Z")},
		{"no body", "", nil, nil},
		{"prose that mentions the word", "we activated it on 2026-11-05 14:21\nnote: 2026-11-05 14:21 activated\n", nil, nil},
		{"the other records are not activations", "2026-11-05 14:21 closed — done\n2026-11-06 10:00 deactivated — later\n", nil, nil},
		{"a line that only starts like one", "2026-11-05 14:21 activated, then left\n", nil, nil},
		{"digits that are no real time are passed over", "2026-13-01 25:00 activated\n2026-11-05 14:21 activated\n", nil, at("2026-11-05T14:21:00Z")},
		{"only digits that are no real time", "2026-13-01 25:00 activated\n", nil, nil},
		{"an epic that has the key keeps it", "2026-12-13 03:54 activated\n", at("2026-12-14T01:02:03Z"), at("2026-12-14T01:02:03Z")},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := &Epic{ID: "e-0001", Title: "epic", Activated: c.had}
			changed, _ := e.ConvertV13(c.body)
			switch {
			case c.want == nil && e.Activated != nil:
				t.Fatalf("activated = %s, want the key absent", e.Activated)
			case c.want != nil && (e.Activated == nil || !e.Activated.Equal(*c.want)):
				t.Fatalf("activated = %v, want %s", e.Activated, c.want)
			}
			if wantChanged := c.had == nil && c.want != nil; changed != wantChanged {
				t.Errorf("changed = %v, want %v", changed, wantChanged)
			}
			// Idempotent: a converted epic is left alone, whatever its body says.
			before, err := MarshalEpic(e)
			if err != nil {
				t.Fatal(err)
			}
			if again, _ := e.ConvertV13(c.body + "\n2031-01-01 00:00 activated\n"); again != (c.want == nil) {
				t.Errorf("a second pass must change only an epic that still has no activated")
			}
			if c.want != nil {
				if after, _ := MarshalEpic(e); string(after) != string(before) {
					t.Errorf("a second ConvertV13 changed the epic:\n%s\n%s", before, after)
				}
			}
		})
	}
}

// The `reviewed` step: v13 has no review record, so the key goes from a task
// and from an epic, null or stamped, and the step reports the shards that held
// a stamp — what `furrow upgrade` counts as dropped. A task's null (every
// v12 task shard carries one) is not a stamp.
//
// The `body` step rides the same shards: every v12 shard carries the path
// bodies/<id>.md, v13 stores none, and the checks below that nothing stays
// parked are what hold it — a kept `body` would be an unknown key.
func TestConvertV13DropsTheReviewStamp(t *testing.T) {
	task := func(reviewed string) []byte {
		return []byte(`{"id":"t-0001","title":"x","status":"ready","priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,` + reviewed + `"body":"bodies/t-0001.md"}`)
	}
	for _, c := range []struct {
		name, reviewed string
		dropped        bool
	}{
		{"a v12 task never reviewed", `"reviewed":null,`, false},
		{"a v12 task with a stamp", `"reviewed":"2026-07-16T03:04:05Z",`, true},
		{"the key in another case, as encoding/json read it", `"Reviewed":"2026-07-16T03:04:05Z",`, true},
		{"a task already in the v13 shape", ``, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tk, err := UnmarshalTask(task(c.reviewed))
			if err != nil {
				t.Fatal(err)
			}
			if got := tk.ConvertV13(); got != c.dropped {
				t.Errorf("reviewDropped = %v, want %v", got, c.dropped)
			}
			out, err := MarshalTask(tk)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(strings.ToLower(string(out)), "reviewed") || len(tk.ExtraKeys()) != 0 {
				t.Errorf("the converted task still carries the key (parked: %v):\n%s", tk.ExtraKeys(), out)
			}
			if tk.ConvertV13() {
				t.Error("a second pass found a stamp to drop")
			}
		})
	}

	box := func(reviewed string) []byte {
		return []byte(`{"id":"e-0001","title":"epic","goal":"","active":false,"labels":[],"repos":[],"meta":{},"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,"body":"bodies/e-0001.md","deps":[],"standing":true,"pinned":false` + reviewed + `}`)
	}
	// Every v12 epic carries `body`, the path v13 no longer stores, so every
	// one is changed; an epic already in the v13 shape is left alone.
	v13 := []byte(`{"id":"e-0001","title":"epic","goal":"","active":false,"labels":[],"repos":[],"meta":{},"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,"deps":[],"standing":true,"pinned":false,"activated":"2026-06-02T10:00:00Z"}`)
	for _, c := range []struct {
		name             string
		shard            []byte
		changed, dropped bool
	}{
		{"a v12 epic never reviewed loses its body path alone", box(``), true, false},
		{"a v12 epic with a stamp", box(`,"reviewed":"2026-10-20T01:02:03Z"`), true, true},
		{"an epic already in the v13 shape", v13, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, err := UnmarshalEpic(c.shard)
			if err != nil {
				t.Fatal(err)
			}
			changed, dropped := e.ConvertV13("")
			if changed != c.changed || dropped != c.dropped {
				t.Errorf("changed, reviewDropped = %v, %v; want %v, %v", changed, dropped, c.changed, c.dropped)
			}
			out, err := MarshalEpic(e)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(out), "reviewed") || strings.Contains(string(out), `"body"`) || len(e.ExtraKeys()) != 0 {
				t.Errorf("the converted epic still carries a v12 key (parked: %v):\n%s", e.ExtraKeys(), out)
			}
		})
	}
}

// `activated` is written like every other instant in a shard — whole seconds,
// UTC, RFC3339 — and an epic never activated has no key at all, so its bytes
// are the ones a v12 furrow wrote.
func TestMarshalEpicActivated(t *testing.T) {
	never, err := MarshalEpic(&Epic{ID: "e-0001", Title: "epic"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(never), "activated") {
		t.Errorf("an epic never activated must carry no `activated` key:\n%s", never)
	}
	when := time.Date(2026, 12, 14, 22, 50, 7, 999, time.FixedZone("JST", 9*3600))
	data, err := MarshalEpic(&Epic{ID: "e-0001", Title: "epic", Activated: &when})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"activated": "2026-12-14T13:50:07Z"`) {
		t.Errorf("activated must be whole-second UTC RFC3339:\n%s", data)
	}
	back, err := UnmarshalEpic(data)
	if err != nil || back.Activated == nil || !back.Activated.Equal(when.Truncate(time.Second)) || len(back.ExtraKeys()) != 0 {
		t.Errorf("round trip: activated = %v, parked = %v (%v)", back.Activated, back.ExtraKeys(), err)
	}
}

// V12Keys is the test for a v12-shaped record on a board that declares v13,
// and it must name exactly what ConvertV13 consumes: a key the conversion
// leaves parked is not one (the shard would be reported forever, by a lint
// error whose fix changes nothing), and a converted record has none.
func TestV12KeysNamesWhatConvertV13Consumes(t *testing.T) {
	task := func(keys string) []byte {
		return []byte(`{"id":"t-0001","title":"x",` + keys + `"priority":100,"labels":[],"repos":[],"deps":[],"refs":[],"checklist":[],"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null}`)
	}
	for _, c := range []struct {
		name, keys string
		want       []string
	}{
		{"a v12 task", `"status":"ready","anchor":"e-0001","reviewed":null,"body":"bodies/t-0001.md",`, []string{"anchor", "body", "reviewed", "status"}},
		{"a v13 task", `"lane":"ready","follows":"e-0001",`, nil},
		{"a v13 write beside the parked status", `"lane":"","status":"ready",`, []string{"status"}},
		{"a lane beside the parked status", `"lane":"backlog","status":"ready",`, []string{"status"}},
		{"a status the conversion cannot read", `"lane":"","status":7,`, nil},
		{"a key from somewhere else", `"lane":"ready","parent":"t-0002",`, nil},
		{"a v12 key beside one from somewhere else", `"status":"ready","parent":"t-0002",`, []string{"status"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tk, err := UnmarshalTask(task(c.keys))
			if err != nil {
				t.Fatal(err)
			}
			parked, lane := strings.Join(tk.ExtraKeys(), ","), tk.Lane
			if got := tk.V12Keys(); strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("V12Keys = %v, want %v", got, c.want)
			}
			if after := strings.Join(tk.ExtraKeys(), ","); after != parked || tk.Lane != lane {
				t.Errorf("V12Keys must only read: parked keys %q -> %q, lane %q -> %q", parked, after, lane, tk.Lane)
			}
			tk.ConvertV13()
			if got := tk.V12Keys(); got != nil {
				t.Errorf("after ConvertV13 the task still names %v", got)
			}
		})
	}

	epic := func(keys string) []byte {
		return []byte(`{"id":"e-0001","title":"x","goal":"","active":false,"labels":[],"repos":[],"created":"2026-06-01T10:00:00Z","updated":"2026-06-01T10:00:00Z","closed":null,` + keys + `"deps":[],"standing":false,"pinned":false}`)
	}
	for _, c := range []struct {
		name, keys string
		want       []string
	}{
		{"a v12 epic", `"body":"bodies/e-0001.md","reviewed":"2026-07-20T06:30:00Z",`, []string{"body", "reviewed"}},
		{"a v13 epic that was never activated", ``, nil},
		{"a v13 epic with an unknown key", `"colour":"red",`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, err := UnmarshalEpic(epic(c.keys))
			if err != nil {
				t.Fatal(err)
			}
			if got := e.V12Keys(); strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("V12Keys = %v, want %v", got, c.want)
			}
			if e.Activated != nil {
				t.Errorf("V12Keys must only read, and it set activated to %s", e.Activated)
			}
			e.ConvertV13("2026-11-05 14:21 activated\n")
			if got := e.V12Keys(); got != nil {
				t.Errorf("after ConvertV13 the epic still names %v", got)
			}
		})
	}
}
