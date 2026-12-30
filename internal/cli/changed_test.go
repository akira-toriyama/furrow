package cli

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// TestChangedFieldsTracksEpic pins the `set --json` envelope's `changed` array:
// it must include "epic" when membership actually changes. Otherwise a headless
// agent that branches on `changed` (per the integration contract) reads a
// `set -e <epic>` as a no-op and thinks the filing never took, even though the
// shard was written.
func TestChangedFieldsTracksEpic(t *testing.T) {
	before := &core.Task{ID: "t-1"}
	after := &core.Task{ID: "t-1", Epic: "e-k3m9"}

	changed := changedFields(before, after)
	found := false
	for _, c := range changed {
		if c == "epic" {
			found = true
		}
	}
	if !found {
		t.Errorf(`changedFields must report "epic" when it changes; got %v`, changed)
	}

	if got := changedFields(after, after); len(got) != 0 {
		t.Errorf("an all-equal pair must report no changes; got %v", got)
	}
}

// `changed` is a hand-written comparison, field by field, in a file no golden
// reads — so a field added to core.Task was reported by nothing until someone
// noticed a write whose `changed` was [] (assignee_repo, on the day it was
// added). This walks the struct instead: every persisted key but the three a
// write never reports (the frozen id, the immutable created, the derived
// updated) must be named when it alone differs.
func TestChangedNamesEveryPersistedField(t *testing.T) {
	typ := reflect.TypeFor[core.Task]()
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || key == "" || key == "-" || key == "id" || key == "created" || key == "updated" {
			continue
		}
		before, after := &core.Task{}, &core.Task{}
		setField(t, "core.Task."+f.Name, reflect.ValueOf(after).Elem().Field(i))
		if got := changedFields(before, after); !slices.Equal(got, []string{key}) {
			t.Errorf("only %s differs, changed = %v; want [%s] — add the field to changedFields", key, got, key)
		}
	}
}

// setField gives one field of a stored record a value that is not its zero.
func setField(t *testing.T, name string, v reflect.Value) {
	t.Helper()
	n := 1
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	switch v.Interface().(type) {
	case string:
		v.SetString("x")
	case int:
		v.SetInt(7)
	case *int:
		v.Set(reflect.ValueOf(&n))
	case []string:
		v.Set(reflect.ValueOf([]string{"x"}))
	case core.MetaValues:
		v.Set(reflect.ValueOf(core.MetaValues{"x": json.RawMessage(`"y"`)}))
	case []core.ChecklistItem:
		v.Set(reflect.ValueOf([]core.ChecklistItem{{Text: "x"}}))
	case time.Time:
		v.Set(reflect.ValueOf(when))
	case *time.Time:
		v.Set(reflect.ValueOf(&when))
	default:
		t.Fatalf("%s has type %s, which setField cannot set — teach it, and what it is testing, the new type", name, v.Type())
	}
}
