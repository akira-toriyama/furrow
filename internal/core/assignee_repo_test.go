package core

import (
	"bytes"
	"strings"
	"testing"
)

// The assignee repo is one optional key at the end of a task shard: absent
// while no repo is named (so no shard on any board grows a line), and read
// back into the field, never parked as an unknown key.
func TestAssigneeRepoIsAnOptionalLastKey(t *testing.T) {
	plain := &Task{ID: "t-a", Title: "x", Lane: "ready", Repos: []string{"o/home"}, Follows: "e-epic"}
	got, err := MarshalTask(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte("assignee_repo")) {
		t.Fatalf("a task with no assignee repo must not store the key:\n%s", got)
	}

	plain.AssigneeRepo = "o/worker"
	got, err = MarshalTask(plain)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(got), "  \"follows\": \"e-epic\",\n  \"assignee_repo\": \"o/worker\",\n  \"meta\": {}\n}\n") {
		t.Fatalf("assignee_repo must come after follows, and only meta after it:\n%s", got)
	}
	back, err := UnmarshalTask(got)
	if err != nil {
		t.Fatal(err)
	}
	if back.AssigneeRepo != "o/worker" {
		t.Errorf("AssigneeRepo read back as %q, want o/worker", back.AssigneeRepo)
	}
	if keys := back.ExtraKeys(); len(keys) != 0 {
		t.Errorf("assignee_repo was parked as an unknown key: %v", keys)
	}
	again, err := MarshalTask(back)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, again) {
		t.Errorf("the shard does not round-trip:\n--- first\n%s--- second\n%s", got, again)
	}
}

// Delegated is "worked by a repo the task does not belong to". An assignee
// that is one of the task's own repos narrows it and delegates nothing; a
// draft with an assignee belongs nowhere, so whoever works it is an outsider.
func TestDelegated(t *testing.T) {
	for _, c := range []struct {
		name     string
		repos    []string
		assignee string
		want     bool
	}{
		{"no assignee", []string{"o/home"}, "", false},
		{"an outside repo", []string{"o/home"}, "o/worker", true},
		{"one of its own repos", []string{"o/home", "o/lib"}, "o/lib", false},
		{"its own repo in another casing", []string{"o/Home"}, "O/home", false},
		{"a draft with an assignee", nil, "o/worker", true},
		{"a draft with none", nil, "", false},
	} {
		tk := &Task{ID: "t-a", Repos: c.repos, AssigneeRepo: c.assignee}
		if got := tk.Delegated(); got != c.want {
			t.Errorf("%s: Delegated() = %v, want %v", c.name, got, c.want)
		}
	}
}

// A hand-written assignee that is not owner/repo names no checkout. lint says
// so under the code a malformed repos entry already has.
func TestValidateWarnsOnAMalformedAssigneeRepo(t *testing.T) {
	idx := &Index{Tasks: []Task{
		{ID: "t-ok", Lane: "ready", AssigneeRepo: "akira-toriyama/furrow"},
		{ID: "t-bare", Lane: "ready", AssigneeRepo: "furrow"},
		{ID: "t-none", Lane: "ready"},
	}}
	var got []Problem
	for _, p := range Validate(idx, testLanes, nil) {
		if p.Code == "repo-shape" {
			got = append(got, p)
		}
	}
	if len(got) != 1 || got[0].ID != "t-bare" || got[0].Severity != SevWarn ||
		got[0].Msg != `assignee_repo "furrow" is not owner/repo-shaped` {
		t.Errorf("repo-shape findings = %+v, want one warn on t-bare naming assignee_repo", got)
	}
}
