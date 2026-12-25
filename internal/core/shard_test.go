package core

import (
	"errors"
	"strings"
	"testing"
)

// The refusals about a shard's name and its id are one function for both
// kinds (Shards.CheckSave), and this is the one table both are run through. A
// row holds what a save is about to file (ids) and what the store holds
// (held), and says whether the save is refused. The kinds part on one row
// alone, and by the one field that says so (Shards.Refiles).
func TestCheckSaveRefusesTheSameForBothKinds(t *testing.T) {
	rows := []struct {
		name string
		ids  []string    // the records the save files
		held []ShardName // the shards the store holds
		// refused: the save is refused for both kinds. unlessRefiled: it is
		// refused for the kind whose save leaves a misnamed shard where it is.
		refused, unlessRefiled bool
		subject                string // the refusal's subject
		names                  string // what the refusal must name; %dir is the kind's directory
	}{
		{name: "every shard is named for its id", ids: []string{"x-a", "x-b"},
			held: []ShardName{{"x-a", "x-a"}, {"x-b", "x-b"}}},
		{name: "a new record, on a store that holds nothing", ids: []string{"x-a"}},
		{name: "a record with no id that no shard holds", ids: []string{"x-a", ""},
			refused: true, subject: "", names: `"titled "`},
		{name: "a record whose id names a path that no shard holds", ids: []string{"../x"},
			refused: true, subject: "../x", names: "../x"},
		{name: "one id on two records", ids: []string{"x-b", "x-a", "x-b"},
			refused: true, subject: "x-b", names: "x-b"},
		{name: "a shard that lost its id", ids: []string{""},
			held:    []ShardName{{"x-a", ""}},
			refused: true, subject: "x-a", names: "%dir/x-a.json"},
		{name: "a shard whose id names a path", ids: []string{"../x"},
			held:    []ShardName{{"x-a", "../x"}},
			refused: true, subject: "x-a", names: "%dir/x-a.json (id ../x)"},
		{name: "a shard under another name, its id unique", ids: []string{"x-b"},
			held:          []ShardName{{"x-b", "x-b"}, {"x-stray", "x-a"}},
			unlessRefiled: true, subject: "x-stray", names: "%dir/x-stray.json (id x-a)"},
		{name: "two shards that hold each other's id", ids: []string{"x-a"},
			held:          []ShardName{{"x-a", "x-b"}, {"x-b", "x-a"}},
			unlessRefiled: true, subject: "x-a", names: "%dir/x-a.json (id x-b), %dir/x-b.json (id x-a)"},
	}
	run(t, TaskShards, func(id string) *Task { return &Task{ID: id, Title: "titled " + id} }, rows)
	run(t, EpicShards, func(id string) *Epic { return &Epic{ID: id, Title: "titled " + id} }, rows)
}

func run[T any](t *testing.T, k Shards[T], mk func(id string) *T, rows []struct {
	name                   string
	ids                    []string
	held                   []ShardName
	refused, unlessRefiled bool
	subject                string
	names                  string
}) {
	t.Helper()
	for _, row := range rows {
		t.Run(k.Dir+"/"+row.name, func(t *testing.T) {
			recs := make([]*T, len(row.ids))
			for i, id := range row.ids {
				recs[i] = mk(id)
			}
			err := k.CheckSave(recs, func() ([]ShardName, error) { return row.held, nil })
			if !row.refused && (!row.unlessRefiled || k.Refiles) {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			var fe *Error
			if !errors.As(err, &fe) || fe.Kind != KindValidation || fe.Code != CodeValidation {
				t.Fatalf("got %v, want a validation refusal", err)
			}
			if fe.Subject != row.subject {
				t.Errorf("subject = %q, want %q", fe.Subject, row.subject)
			}
			for _, want := range []string{strings.ReplaceAll(row.names, "%dir", k.Dir), k.Noun, "nothing was written"} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the refusal does not say %q: %s", want, fe.Msg)
				}
			}
		})
	}
}

// What the store holds is asked only where an answer needs it: a save of
// tasks decodes every shard it met to answer, and has no use for that on a
// board with nothing wrong. A failure to list the shards is the save's.
func TestCheckSaveAsksForTheHeldShardsOnlyWhenItNeedsThem(t *testing.T) {
	asked := 0
	held := func() ([]ShardName, error) { asked++; return nil, nil }
	if err := TaskShards.CheckSave([]*Task{{ID: "t-a"}, {ID: "t-b"}}, held); err != nil || asked != 0 {
		t.Errorf("tasks with nothing wrong: err %v, asked %d times, want 0", err, asked)
	}
	if err := EpicShards.CheckSave([]*Epic{{ID: "e-a"}}, held); err != nil || asked == 0 {
		t.Errorf("an epic: err %v, asked %d times: its save knows no shard but the one it writes, so it must ask", err, asked)
	}
	unreadable := Internalf("epics", "read epics/: no")
	if err := EpicShards.CheckSave([]*Epic{{ID: "e-a"}}, func() ([]ShardName, error) { return nil, unreadable }); !errors.Is(err, unreadable) {
		t.Errorf("a store that cannot list its shards: got %v, want that failure", err)
	}
}

// The decoder returns a record in the form a write gives it — the keys a hand
// edit left out put back — for every kind but the one that says it is read as
// its shard holds it, and the encoder writes that form for both.
func TestBothKindsWriteTheKeysAShardLacks(t *testing.T) {
	const bare = `{"id": "x-a", "title": "bare"}`
	task, err := TaskShards.Unmarshal([]byte(bare))
	if err != nil {
		t.Fatal(err)
	}
	if !TaskShards.ReadsRaw || task.Labels != nil {
		t.Errorf("a task is read as its shard holds it (lint reads its estimates so): ReadsRaw %v, labels %v", TaskShards.ReadsRaw, task.Labels)
	}
	epic, err := EpicShards.Unmarshal([]byte(bare))
	if err != nil {
		t.Fatal(err)
	}
	if EpicShards.ReadsRaw || epic.Labels == nil || epic.Deps == nil || epic.Meta == nil {
		t.Errorf("an epic is read in canonical form: ReadsRaw %v, %+v", EpicShards.ReadsRaw, epic)
	}
	taskBytes, err := TaskShards.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	epicBytes, err := EpicShards.Marshal(epic)
	if err != nil {
		t.Fatal(err)
	}
	for kind, data := range map[string][]byte{"task": taskBytes, "epic": epicBytes} {
		if !strings.Contains(string(data), `"labels": []`) || !strings.Contains(string(data), `"deps": []`) || strings.Contains(string(data), "null,\n  \"labels\"") {
			t.Errorf("the %s shard as written lacks its lists:\n%s", kind, data)
		}
	}
}
