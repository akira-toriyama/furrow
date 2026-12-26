package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// bad is text with a byte that is not UTF-8, as a `--ref` typed in a legacy
// encoding brings it; mended is what a shard holds for it.
const (
	bad    = "a\xffb"
	mended = "a\uFFFDb"
)

// Every string a record carries reaches the encoder as valid UTF-8, for both
// kinds, whatever field it is in. The test fills every string it finds by
// reflection, so a string field added later is mended too or fails here; a
// field of a kind the walk does not know fails here as well, to be taught.
// What it guards is the shard's bytes: encoding/json writes the U+FFFD that
// replaces a bad byte escaped on Go 1.26 and raw on Go 1.27 (t-s6qr), and
// writes valid text the same on both.
func TestEveryStringReachesTheEncoderAsValidUTF8(t *testing.T) {
	task, epic := &Task{}, &Epic{}
	for kind, rec := range map[string]struct {
		v     reflect.Value
		meta  *MetaValues
		canon func()
	}{
		"task": {reflect.ValueOf(task).Elem(), &task.Meta, func() { canonicalizeTask(task) }},
		"epic": {reflect.ValueOf(epic).Elem(), &epic.Meta, func() { canonicalizeEpic(epic) }},
	} {
		t.Run(kind, func(t *testing.T) {
			fillBad(t, rec.v, kind)
			*rec.meta = MetaValues{"k": json.RawMessage(`"` + bad + `"`)}
			rec.canon()
			checkMended(t, rec.v, kind)
			if got := (*rec.meta)["k"]; string(got) != `"`+mended+`"` {
				t.Errorf("meta value %q, want %q", got, `"`+mended+`"`)
			}
		})
	}
}

// fillBad puts bad into every exported string of v, a struct: a string field,
// each element of a list of strings, and the strings of a list of structs.
func fillBad(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	for i := range v.NumField() {
		f, sf := v.Field(i), v.Type().Field(i)
		if !sf.IsExported() {
			continue
		}
		at := path + "." + sf.Name
		switch {
		case f.Kind() == reflect.String:
			f.SetString(bad)
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String:
			f.Set(reflect.ValueOf([]string{bad, "ok"}).Convert(f.Type()))
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Struct:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
			fillBad(t, f.Index(0), at)
		case f.Type() == reflect.TypeFor[MetaValues]():
			// filled by the caller: its values are JSON, mended by re-encoding
		case notText(f.Type()):
		default:
			t.Fatalf("%s is a %s: teach the canonicalizer (validUTF8) and this walk about it", at, f.Type())
		}
	}
}

// checkMended says where fillBad's bad text is left in v.
func checkMended(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	for i := range v.NumField() {
		f, sf := v.Field(i), v.Type().Field(i)
		if !sf.IsExported() {
			continue
		}
		at := path + "." + sf.Name
		switch {
		case f.Kind() == reflect.String:
			if f.String() != mended {
				t.Errorf("%s = %q, want %q", at, f.String(), mended)
			}
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String:
			// a set comes back sorted: "a…" before "ok"
			if got := f.Convert(reflect.TypeFor[[]string]()).Interface().([]string); !reflect.DeepEqual(got, []string{mended, "ok"}) {
				t.Errorf("%s = %q, want %q", at, got, []string{mended, "ok"})
			}
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Struct:
			for j := range f.Len() {
				checkMended(t, f.Index(j), at)
			}
		}
	}
}

// notText is a field type that holds no text.
func notText(ty reflect.Type) bool {
	switch ty {
	case reflect.TypeFor[time.Time](), reflect.TypeFor[*time.Time](), reflect.TypeFor[*int]():
		return true
	}
	switch ty.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int64:
		return true
	}
	return false
}

// A bad byte in a ref, a checklist text or a label is filed as a raw U+FFFD
// per byte — the bytes Go 1.27's encoder writes, and Go 1.26's did not — and a
// later write leaves the line as it is. The record the encoder was handed holds
// only valid UTF-8, which is what makes the bytes the same from either
// encoder. Run it on the other one too: GOEXPERIMENT=nojsonv2 go test
// ./internal/core -run BadByte (the old encoder, while Go still ships it).
func TestABadByteIsFiledTheSameByEveryEncoder(t *testing.T) {
	task := &Task{
		ID: "t-a", Title: "x", Lane: "inbox",
		Refs:      []string{"r\xffef", "two\xff\xfebad"},
		Checklist: []ChecklistItem{{Text: "c\xffheck"}},
		Labels:    []string{"l\xffab", "l\xfeab"},
	}
	epic := &Epic{ID: "e-a", Title: "x", Lane: "open", Labels: []string{"l\xffab"}}
	taskBytes, err := MarshalTask(task)
	if err != nil {
		t.Fatal(err)
	}
	epicBytes, err := MarshalEpic(epic)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\"r\uFFFDef\",\n", "\"two\uFFFD\uFFFDbad\"\n", `"text": "c` + "\uFFFD" + `heck"`, "\"labels\": [\n    \"l\uFFFDab\"\n  ]"} {
		if !strings.Contains(string(taskBytes), want) {
			t.Errorf("the task shard lacks %q:\n%s", want, taskBytes)
		}
	}
	if !strings.Contains(string(epicBytes), "\"labels\": [\n    \"l\uFFFDab\"\n  ]") {
		t.Errorf("the epic shard lacks the mended label:\n%s", epicBytes)
	}
	for kind, data := range map[string][]byte{"task": taskBytes, "epic": epicBytes} {
		if strings.Contains(string(data), `\ufffd`) || !utf8.Valid(data) {
			t.Errorf("the %s shard is not valid UTF-8 with raw U+FFFD:\n%s", kind, data)
		}
	}
	for _, s := range append(append([]string{}, task.Refs...), task.Checklist[0].Text, task.Labels[0], epic.Labels[0]) {
		if !utf8.ValidString(s) {
			t.Errorf("the encoder was handed %q", s)
		}
	}

	// A later write of the shard as read changes nothing.
	again, err := UnmarshalTask(taskBytes)
	if err != nil {
		t.Fatal(err)
	}
	rewritten, err := MarshalTask(again)
	if err != nil {
		t.Fatal(err)
	}
	if string(rewritten) != string(taskBytes) {
		t.Errorf("a rewrite changed the shard:\n%s\nto\n%s", taskBytes, rewritten)
	}
}

// validUTF8s leaves the caller's list as it is: canonicalizeTask runs on
// records whose lists the caller may still hold.
func TestMendingAListDoesNotWriteThroughTheCallersSlice(t *testing.T) {
	in := []string{"ok", bad}
	out := validUTF8s(in)
	if in[1] != bad || out[1] != mended || out[0] != "ok" {
		t.Errorf("in %q, out %q", in, out)
	}
	items := []ChecklistItem{{Text: bad}}
	if got := validChecklist(items); items[0].Text != bad || got[0].Text != mended {
		t.Errorf("in %+v, out %+v", items, got)
	}
}
