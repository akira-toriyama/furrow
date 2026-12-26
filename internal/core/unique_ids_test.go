package core

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// CheckUniqueIDs guards Save's shards-keyed-by-id invariant: a duplicate would
// collapse to one file and the sweep would delete the loser. The contract worth
// pinning is the refusal shape — validation (exit 2, do-not-retry), the subject
// naming a duplicated id, every duplicated id in the message, and the `furrow
// lint` pointer — plus the boundary that a unique board passes untouched.
func TestCheckUniqueIDs(t *testing.T) {
	mk := func(ids ...string) *Index {
		idx := &Index{}
		for _, id := range ids {
			idx.Tasks = append(idx.Tasks, Task{ID: id})
		}
		return idx
	}

	if err := CheckUniqueIDs(mk()); err != nil {
		t.Errorf("empty index: %v", err)
	}
	if err := CheckUniqueIDs(mk("t-a", "t-b", "t-c")); err != nil {
		t.Errorf("unique ids: %v", err)
	}

	err := CheckUniqueIDs(mk("t-b", "t-a", "t-b"))
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != CodeValidation || fe.Kind != KindValidation {
		t.Fatalf("one duplicate: want validation error, got %v", err)
	}
	if fe.Subject != "t-b" {
		t.Errorf("subject = %q, want the duplicated id t-b", fe.Subject)
	}
	for _, want := range []string{"t-b", "furrow lint"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message %q should mention %q", fe.Msg, want)
		}
	}

	err = CheckUniqueIDs(mk("t-z", "t-z", "t-a", "t-a", "t-m"))
	if !errors.As(err, &fe) {
		t.Fatalf("two duplicates: want *Error, got %v", err)
	}
	if fe.Subject != "t-a" {
		t.Errorf("subject = %q, want the smallest duplicated id (deterministic)", fe.Subject)
	}
	if !strings.Contains(fe.Msg, "t-a, t-z") {
		t.Errorf("message %q should name every duplicated id, sorted", fe.Msg)
	}
	if strings.Contains(fe.Msg, "t-m") {
		t.Errorf("message %q must not name the unique id t-m", fe.Msg)
	}
}

// A task with no id is refused too: Save would file it as tasks/.json. The
// refusal names the shards the index read that hold no id — the files to
// repair — and where the index met none, the task by its title.
func TestCheckUniqueIDsRefusesATaskWithNoID(t *testing.T) {
	shard := func(t *testing.T, tk Task) []byte {
		t.Helper()
		b, err := MarshalTask(&tk)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	idx := &Index{Tasks: []Task{{ID: "t-a", Title: "has one"}, {Title: "has none"}, {Title: "nor this"}}}
	idx.MarkSeen("t-a", shard(t, idx.Tasks[0]))
	idx.MarkSeen("t-zz", shard(t, idx.Tasks[2]))
	idx.MarkSeen("t-b", shard(t, idx.Tasks[1]))

	err := CheckUniqueIDs(idx)
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != CodeValidation || fe.Kind != KindValidation {
		t.Fatalf("want validation error, got %v", err)
	}
	if fe.Subject != "t-b" {
		t.Errorf("subject = %q, want the first id-less shard's name t-b", fe.Subject)
	}
	for _, want := range []string{"task shard with no id: tasks/t-b.json, tasks/t-zz.json ", "nothing was written", "(the file's name without .json)"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("message %q should say %q", fe.Msg, want)
		}
	}
	// It names every file, and no lint, which an older board's `upgrade`
	// asks this of and refuses to read (t-knwc).
	if strings.Contains(fe.Msg, "furrow lint") {
		t.Errorf("message %q points at lint", fe.Msg)
	}
	if strings.Contains(fe.Msg, "t-a") {
		t.Errorf("message %q must not name the shard that has its id", fe.Msg)
	}

	// A shard an earlier write already moved to tasks/.json: its name is not
	// the id it lost.
	moved := &Index{Tasks: []Task{{Title: "has none"}}}
	moved.MarkSeen("", shard(t, moved.Tasks[0]))
	if err := CheckUniqueIDs(moved); !errors.As(err, &fe) || !strings.Contains(fe.Msg, "tasks/.json") || strings.Contains(fe.Msg, "the file's name") {
		t.Errorf("tasks/.json: got %v, want it named without the filename hint", err)
	}

	// An index that was never loaded has met no shard.
	err = CheckUniqueIDs(&Index{Tasks: []Task{{Title: "has none"}}})
	if !errors.As(err, &fe) || fe.Kind != KindValidation || !strings.Contains(fe.Msg, `"has none"`) || !strings.Contains(fe.Msg, "nothing was written") {
		t.Errorf("never loaded: got %v, want a validation error naming the task by title", err)
	}
}

// An id that names a path is refused: Save joins the id into the shard's path,
// so `../x` was filed outside tasks/, where no load reads it.
func TestCheckUniqueIDsRefusesAnIDThatNamesAPath(t *testing.T) {
	for _, id := range []string{"../escaped", "a/b", `a\b`} {
		tk := Task{ID: id, Title: "odd"}
		b, err := MarshalTask(&tk)
		if err != nil {
			t.Fatal(err)
		}
		idx := &Index{Tasks: []Task{{ID: "t-a"}, tk}}
		idx.MarkSeen("t-b", b)
		err = CheckUniqueIDs(idx)
		var fe *Error
		if !errors.As(err, &fe) || fe.Code != CodeValidation || fe.Kind != KindValidation || fe.Subject != "t-b" {
			t.Fatalf("%q: want a validation error about the shard t-b, got %v", id, err)
		}
		if strings.Contains(fe.Msg, "furrow lint") {
			t.Errorf("%q: message %q points at lint", id, fe.Msg)
		}
		for _, want := range []string{"tasks/t-b.json (id " + id + ")", "nothing was written"} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("%q: message %q should say %q", id, fe.Msg, want)
			}
		}
		// Never loaded: the id is all there is to name.
		err = CheckUniqueIDs(&Index{Tasks: []Task{tk}})
		if !errors.As(err, &fe) || fe.Subject != id || !strings.Contains(fe.Msg, "nothing was written") {
			t.Errorf("%q, never loaded: got %v", id, err)
		}
	}
	if err := CheckSaveEpics([]*Epic{{ID: "../escaped", Title: "odd"}}, func() error { return nil }, func() ([]ShardName, error) { return nil, nil }); err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("an epic id that names a path: got %v, want a refusal", err)
	}
}

// SameTask is the identity a move and lint use for an id found in both
// stores: the creation instant, whatever else differs (an edit or a reopen
// after an interruption reaches one copy only). A copy without the stamp proves
// nothing, so even two unstamped copies compare different and the move
// refuses rather than guess.
func TestSameTask(t *testing.T) {
	at := time.Date(2026, 9, 27, 1, 48, 31, 0, time.UTC)
	for _, c := range []struct {
		name string
		a, b Task
		want bool
	}{
		{"one task, edited and reopened since",
			Task{ID: "t-ksee", Title: "before", Lane: "done", Priority: 10, Closed: &at, Created: at, Updated: at},
			Task{ID: "t-ksee", Title: "after", Lane: "backlog", Priority: 20, Epic: "e-aaaa", Labels: []string{"bug"}, Repos: []string{"o/r"}, Deps: []string{"t-aaaa"}, Checklist: []ChecklistItem{{Text: "step"}}, Created: at, Updated: at.Add(time.Hour)},
			true},
		{"two tasks under one id", Task{ID: "t-ksee", Created: at}, Task{ID: "t-ksee", Created: at.AddDate(0, -3, 0)}, false},
		{"neither stamped", Task{ID: "t-ksee"}, Task{ID: "t-ksee"}, false},
	} {
		if got := SameTask(&c.a, &c.b); got != c.want {
			t.Errorf("%s: SameTask = %v, want %v", c.name, got, c.want)
		}
	}
}
