package cli

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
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
	n := 1
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	typ := reflect.TypeOf(core.Task{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || key == "" || key == "-" || key == "id" || key == "created" || key == "updated" {
			continue
		}
		before, after := &core.Task{}, &core.Task{}
		v := reflect.ValueOf(after).Elem().Field(i)
		switch v.Interface().(type) {
		case string:
			v.SetString("x")
		case int:
			v.SetInt(7)
		case *int:
			v.Set(reflect.ValueOf(&n))
		case []string:
			v.Set(reflect.ValueOf([]string{"x"}))
		case []core.ChecklistItem:
			v.Set(reflect.ValueOf([]core.ChecklistItem{{Text: "x"}}))
		case *time.Time:
			v.Set(reflect.ValueOf(&when))
		case *core.Claim:
			v.Set(reflect.ValueOf(&core.Claim{By: "x", Until: when}))
		default:
			t.Errorf("core.Task.%s has type %s, which this test cannot set — teach it, and changedFields, the new type", f.Name, f.Type)
			continue
		}
		if got := changedFields(before, after); !slices.Equal(got, []string{key}) {
			t.Errorf("only %s differs, changed = %v; want [%s] — add the field to changedFields", key, got, key)
		}
	}
}

// A flag that WAS passed but carried nothing pflag kept — a bare `--add ""` on
// a StringSlice, or `--before ""` — used to fall through to the command's
// "provide at least one …" guard, telling the caller to pass a flag they just
// passed. The exit code was already 2; only the message was wrong, and a wrong
// message is what sends an agent round the loop again.
func TestEmptyFlagValueNamesTheFlag(t *testing.T) {
	initStore(t)
	id := addTask(t, "probe")

	for _, tc := range []struct{ cmd, flag string }{
		{"label", "--add"},
		{"label", "--rm"},
		{"ref", "--add"},
		{"ref", "--rm"},
		{"repo", "--add"},
		{"repo", "--rm"},
		{"set", "--before"},
		{"set", "--after"},
		{"set", "--add-label"},
		{"set", "--rm-label"},
	} {
		t.Run(tc.cmd+tc.flag, func(t *testing.T) {
			fe, _ := runErr(t, tc.cmd, id, tc.flag, "")
			if fe == nil || fe.Code != core.CodeValidation {
				t.Fatalf("%s %s '' should exit 2, got %+v", tc.cmd, tc.flag, fe)
			}
			if !strings.Contains(fe.Msg, tc.flag) {
				t.Errorf("the message must name %s, got %q", tc.flag, fe.Msg)
			}
			if strings.Contains(fe.Msg, "provide at least one") {
				t.Errorf("%s %s '' must not ask for a flag that WAS passed: %q", tc.cmd, tc.flag, fe.Msg)
			}
		})
	}
}
