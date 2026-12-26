package core

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

// The refusals about a shard's name and its id are one function for both
// kinds (Shards.CheckSave), and this is the one table both are run through. A
// row holds what a save is about to file (ids) and what the store holds
// (held), and says whether the save is refused — for both kinds alike: a
// shard not named for its id is filed under it by either kind's save, not
// refused.
func TestCheckSaveRefusesTheSameForBothKinds(t *testing.T) {
	rows := []struct {
		name    string
		ids     []string    // the records the save files
		held    []ShardName // the shards the store holds
		refused bool
		subject string // the refusal's subject
		names   string // what the refusal must name; %dir is the kind's directory
	}{
		{name: "every shard is named for its id", ids: []string{"x-a", "x-b"},
			held: []ShardName{{"x-a", "x-a"}, {"x-b", "x-b"}}},
		{name: "a new record, on a store that holds nothing", ids: []string{"x-a"}},
		{name: "a record with no id that no shard holds", ids: []string{"x-a", ""},
			refused: true, subject: "", names: `%noun with no id ("titled ")`},
		{name: "a record whose id names a path that no shard holds", ids: []string{"../x"},
			refused: true, subject: "../x", names: "%noun id that names a path: ../x"},
		{name: "one id on two records", ids: []string{"x-b", "x-a", "x-b"},
			refused: true, subject: "x-b", names: "duplicate %noun id x-b"},
		{name: "a shard that lost its id", ids: []string{""},
			held:    []ShardName{{"x-a", ""}},
			refused: true, subject: "x-a", names: "%dir/x-a.json"},
		{name: "a shard whose id names a path", ids: []string{"../x"},
			held:    []ShardName{{"x-a", "../x"}},
			refused: true, subject: "x-a", names: "%dir/x-a.json (id ../x)"},
		{name: "a shard under another name, its id unique", ids: []string{"x-b", "x-a"},
			held: []ShardName{{"x-b", "x-b"}, {"x-stray", "x-a"}}},
		{name: "two shards that hold each other's id", ids: []string{"x-a", "x-b"},
			held: []ShardName{{"x-a", "x-b"}, {"x-b", "x-a"}}},
		// A case-folding disk (macOS's default) files the two as one shard: a
		// save of one wrote over the other, at exit 0 (t-knwc).
		{name: "one id in two letter cases", ids: []string{"x-a", "X-A", "x-c"},
			held:    []ShardName{{"x-a", "x-a"}, {"x-b", "X-A"}, {"x-c", "x-c"}},
			refused: true, subject: "x-a",
			names: "duplicate %noun id x-a in %dir/x-a.json and %dir/x-b.json (id X-A) — an id is the same id in any letter case"},
		{name: "one id in two letter cases, no shard read", ids: []string{"x-a", "X-A"},
			refused: true, subject: "x-a", names: "duplicate %noun id x-a — an id is the same id in any letter case"},
	}
	run(t, TaskShards, func(id string) *Task { return &Task{ID: id, Title: "titled " + id} }, rows)
	run(t, EpicShards, func(id string) *Epic { return &Epic{ID: id, Title: "titled " + id} }, rows)
}

func run[T any](t *testing.T, k Shards[T], mk func(id string) *T, rows []struct {
	name    string
	ids     []string
	held    []ShardName
	refused bool
	subject string
	names   string
}) {
	t.Helper()
	for _, row := range rows {
		t.Run(k.Dir+"/"+row.name, func(t *testing.T) {
			recs := make([]*T, len(row.ids))
			for i, id := range row.ids {
				recs[i] = mk(id)
			}
			err := k.CheckSave(recs, func() ([]ShardName, error) { return row.held, nil })
			if !row.refused {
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
			names := strings.NewReplacer("%dir", k.Dir, "%noun", k.Noun).Replace(row.names)
			for _, want := range []string{names, k.Noun, "nothing was written"} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the refusal does not say %q: %s", want, fe.Msg)
				}
			}
		})
	}
}

// CheckHeld is CheckSave asked of a store's shards as they are, so a command
// can refuse ahead of its first write what every save of the kind will: it
// names the files, and lets a misnamed shard with a unique id through.
func TestCheckHeldRefusesWhatEverySaveRefuses(t *testing.T) {
	for _, row := range []struct {
		held  []ShardName
		names string // "" for no refusal
	}{
		{held: []ShardName{{"x-a", "x-a"}, {"x-stray", "x-b"}}},
		{held: []ShardName{{"x-a", "x-a"}, {"x-copy", "x-a"}}, names: "duplicate %noun id x-a"},
		// The refusal names the copy and the repair a board on an older
		// layout, which lint refuses to read, takes: `upgrade` asks this of
		// one, and its pointer to lint led back to itself (t-knwc).
		{held: []ShardName{{"x-a", "x-a"}, {"x-copy", "x-a"}},
			names: "x-a in %dir/x-a.json and %dir/x-copy.json (id x-a) — a save keeps one shard per id and DELETES the rest, so nothing was written; repair by hand: remove %dir/x-copy.json, or write an id of its own in it"},
		{held: []ShardName{{"x-copy", "x-a"}, {"x-a", "x-a"}, {"x-b", "X-A"}},
			names: "repair by hand: remove each of %dir/x-b.json and %dir/x-copy.json, or"},
		// No file is named for the id: the last, the copy a read hands out,
		// is kept, and the next save files it under the id.
		{held: []ShardName{{"x-copy", "x-a"}, {"x-moved", "x-a"}},
			names: "repair by hand: remove %dir/x-copy.json, or write an id of its own in it"},
		// Last by the file's name, as a store reads: x-old-2.json, then x-old.json.
		{held: []ShardName{{"x-old", "x-a"}, {"x-old-2", "x-a"}},
			names: "repair by hand: remove %dir/x-old-2.json, or write an id of its own in it"},
		{held: []ShardName{{"x-a", ""}}, names: "%noun shard with no id: %dir/x-a.json"},
		{held: []ShardName{{"x-a", "../x"}}, names: "%noun shard whose id names a path: %dir/x-a.json (id ../x)"},
	} {
		for _, k := range []interface {
			CheckHeld([]ShardName) error
		}{TaskShards, EpicShards} {
			dir, noun := "tasks", "task"
			if _, ok := k.(Shards[Epic]); ok {
				dir, noun = "epics", "epic"
			}
			err := k.CheckHeld(row.held)
			if row.names == "" {
				if err != nil {
					t.Errorf("%s %v: refused: %v", dir, row.held, err)
				}
				continue
			}
			want := strings.NewReplacer("%dir", dir, "%noun", noun).Replace(row.names)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s %v: got %v, want a refusal that says %q", dir, row.held, err, want)
			}
		}
	}
}

// What the store holds is asked only where an answer needs it: a save
// decodes every shard it met to answer, and has no use for that on a board
// with nothing wrong. A failure to list the shards is the save's.
func TestCheckSaveAsksForTheHeldShardsOnlyWhenItNeedsThem(t *testing.T) {
	asked := 0
	held := func() ([]ShardName, error) { asked++; return nil, nil }
	if err := TaskShards.CheckSave([]*Task{{ID: "t-a"}, {ID: "t-b"}}, held); err != nil || asked != 0 {
		t.Errorf("tasks with nothing wrong: err %v, asked %d times, want 0", err, asked)
	}
	if err := EpicShards.CheckSave([]*Epic{{ID: "e-a"}}, held); err != nil || asked != 0 {
		t.Errorf("an epic with nothing wrong: err %v, asked %d times, want 0", err, asked)
	}
	unreadable := Internalf("epics", "read epics/: no")
	if err := EpicShards.CheckSave([]*Epic{{ID: ""}}, func() ([]ShardName, error) { return nil, unreadable }); !errors.Is(err, unreadable) {
		t.Errorf("a store that cannot list its shards: got %v, want that failure", err)
	}
}

// lint's findings about the ids are one rule for both kinds, under the same
// codes: a record with no id is empty-id and names its file, and no other
// finding names it by its blank id (DropIDless).
func TestIDProblemsAreTheSameForBothKinds(t *testing.T) {
	pattern := regexp.MustCompile(`^x-[a-z]+$`)
	held := func() []ShardName { return []ShardName{{"x-gone", ""}, {"x-a", "x-a"}} }
	ids := []string{"x-a", "", "X-BAD", "x-a", "x-a", "x-b", "X-B"}
	want := []string{
		"empty-id||%noun has an empty id (%dir/x-gone.json)",
		`id-pattern|X-BAD|%noun id "X-BAD" does not match the configured %noun id pattern`,
		"duplicate-id|x-a|duplicate %noun id: x-a",
		// What a save refuses (CheckSave): one id in two letter cases.
		"duplicate-id|x-b|duplicate %noun id: x-b, also held as X-B (an id is the same id in any letter case)",
	}
	check := func(dir, noun string, ps []Problem) {
		t.Helper()
		var got []string
		for _, p := range ps {
			got = append(got, p.Code+"|"+p.ID+"|"+p.Msg)
		}
		r := strings.NewReplacer("%dir", dir, "%noun", noun)
		var w []string
		for _, s := range want {
			w = append(w, r.Replace(s))
		}
		if strings.Join(got, "\n") != strings.Join(w, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", dir, got, w)
		}
	}
	var tasks []*Task
	var epics []*Epic
	for _, id := range ids {
		tasks = append(tasks, &Task{ID: id})
		epics = append(epics, &Epic{ID: id})
	}
	check("tasks", "task", TaskShards.IDProblems(tasks, pattern, held))
	check("epics", "epic", EpicShards.IDProblems(epics, pattern, held))

	// A file called .json or .md is no record with no id: its finding stays.
	ps := DropIDless([]Problem{{SevError, "empty-id", "", "x"}, {SevError, "epic-required", "", "`furrow set  -e <epic>`"}, {SevError, "epic-required", "x-a", "y"},
		{SevError, "shard-misnamed", "", "tasks/.json"}, {SevWarn, "orphan-body", "", "bodies/.md"}})
	if len(ps) != 4 || ps[0].Code != "empty-id" || ps[1].ID != "x-a" || ps[2].Code != "shard-misnamed" || ps[3].Code != "orphan-body" {
		t.Errorf("DropIDless kept %+v", ps)
	}
}

// The decoder returns a record in the form a write gives it — the keys a hand
// edit left out put back — for both kinds, and the encoder writes that form.
// What the shard held that the form does not show, a task keeps for the
// readers that must see it, until it is written.
func TestBothKindsWriteTheKeysAShardLacks(t *testing.T) {
	const bare = `{"id": "x-a", "title": "bare"}`
	task, err := TaskShards.Unmarshal([]byte(bare))
	if err != nil {
		t.Fatal(err)
	}
	if task.Labels == nil || task.Deps == nil || task.Meta == nil || !task.ShardLacksMeta() {
		t.Errorf("a task is read in canonical form, and keeps that its shard has no meta: %+v, lacks meta %v", task, task.ShardLacksMeta())
	}
	epic, err := EpicShards.Unmarshal([]byte(bare))
	if err != nil {
		t.Fatal(err)
	}
	if epic.Labels == nil || epic.Deps == nil || epic.Meta == nil {
		t.Errorf("an epic is read in canonical form: %+v", epic)
	}
	taskBytes, err := TaskShards.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	if task.ShardLacksMeta() {
		t.Error("a task written still says its shard has no meta")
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

// A task reads with its estimates clamped, and lint still warns of the one
// its shard holds outside the scale: the decoder noted it.
func TestAnEstimateOutsideTheScaleReadsClampedAndIsReported(t *testing.T) {
	task, err := UnmarshalTask([]byte(`{"id": "t-a", "title": "x", "value": 9, "effort": 0, "meta": {}}`))
	if err != nil {
		t.Fatal(err)
	}
	if *task.Value != EstimateMax || *task.Effort != EstimateMin || task.ShardLacksMeta() {
		t.Errorf("read value %d effort %d, lacks meta %v", *task.Value, *task.Effort, task.ShardLacksMeta())
	}
	ps := EstimateProblems(&Index{Tasks: []Task{*task}})
	if len(ps) != 2 || !strings.Contains(ps[0].Msg, "value 9") || !strings.Contains(ps[1].Msg, "effort 0") {
		t.Errorf("findings %+v", ps)
	}
	if _, err := MarshalTask(task); err != nil {
		t.Fatal(err)
	}
	if ps := EstimateProblems(&Index{Tasks: []Task{*task}}); len(ps) != 0 {
		t.Errorf("a written task is clamped on disk too, yet: %+v", ps)
	}
}
