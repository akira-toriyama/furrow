package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

//go:fix inline
func strp(s string) *string { return new(s) }

// assigneeOf reads the stored assignee back through a fresh load, so a test
// judges what was saved and not the pointer the write returned.
func assigneeOf(t *testing.T, a *App, id string) string {
	t.Helper()
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	tk, i := idx.Find(id)
	if i < 0 {
		t.Fatalf("task %s is gone", id)
	}
	return tk.AssigneeRepo
}

// `set --assignee-repo` names the one repo that works a task, and resolves
// it as every repo argument resolves: a full owner/repo lands verbatim (a
// repo's first mention on the board), a short name must name one known repo.
// The task's own repos do not move.
func TestSetAssigneeRepo(t *testing.T) {
	a := newApp()
	home := mustAdd(t, a, "home", AddOpts{Repos: []string{"o/home"}})
	both := mustAdd(t, a, "both", AddOpts{Repos: []string{"o/home", "o/lib"}})

	got, _, _, err := a.Set(home.ID, SetOpts{AssigneeRepo: new("o/worker")})
	if err != nil {
		t.Fatalf("a full owner/repo no task carries yet must be accepted: %v", err)
	}
	if got.AssigneeRepo != "o/worker" || !slices.Equal(got.Repos, []string{"o/home"}) {
		t.Errorf("after --assignee-repo o/worker: assignee %q, repos %v; want o/worker and the repos untouched", got.AssigneeRepo, got.Repos)
	}
	if assigneeOf(t, a, home.ID) != "o/worker" {
		t.Error("the assignee was not saved")
	}

	// A short name: one of the task's own repos (a narrowing), then the repo
	// only an assignee carries — the universe holds it once it is written.
	if _, _, _, err := a.Set(both.ID, SetOpts{AssigneeRepo: new("LIB")}); err != nil {
		t.Fatalf("a short name of a known repo: %v", err)
	}
	if got := assigneeOf(t, a, both.ID); got != "o/lib" {
		t.Errorf("--assignee-repo LIB stored %q, want the universe's o/lib", got)
	}
	if _, _, _, err := a.Set(both.ID, SetOpts{AssigneeRepo: new("worker")}); err != nil {
		t.Fatalf("a short name of a repo only an assignee carries: %v", err)
	}
	if got := assigneeOf(t, a, both.ID); got != "o/worker" {
		t.Errorf("--assignee-repo worker stored %q, want o/worker", got)
	}
	if r, err := a.ResolveRepo("worker"); err != nil || r != "o/worker" {
		t.Errorf("ResolveRepo(worker) = %q, %v; a repo an assignee names is a known repo", r, err)
	}

	// --clear-assignee-repo removes it, and is a change of its own.
	if _, _, _, err := a.Set(both.ID, SetOpts{ClearAssigneeRepo: true}); err != nil {
		t.Fatal(err)
	}
	if got := assigneeOf(t, a, both.ID); got != "" {
		t.Errorf("after --clear-assignee-repo the assignee is %q", got)
	}
}

// What the flag refuses, and that a refusal writes nothing.
func TestSetAssigneeRepoRefusals(t *testing.T) {
	a := newApp()
	tk := mustAdd(t, a, "home", AddOpts{Repos: []string{"o/home"}})
	if _, _, _, err := a.Set(tk.ID, SetOpts{AssigneeRepo: new("o/worker")}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		o    SetOpts
		kind string
		say  string
	}{
		{"both flags", SetOpts{AssigneeRepo: new("o/x"), ClearAssigneeRepo: true}, core.KindValidation, "--clear-assignee-repo"},
		{"a blank value", SetOpts{AssigneeRepo: new("  ")}, core.KindValidation, "--clear-assignee-repo"},
		{"a short name no repo answers to", SetOpts{AssigneeRepo: new("nosuch")}, core.KindRepoUnknown, "nosuch"},
		{"a value that is not a repo", SetOpts{AssigneeRepo: new("https://github.com/o/x")}, core.KindRepoUnknown, "owner/repo"},
	} {
		for _, call := range []struct {
			via string
			run func() error
		}{
			{"Set", func() error { _, _, _, err := a.Set(tk.ID, c.o); return err }},
			{"SetMany", func() error { _, _, err := a.SetMany([]string{tk.ID}, c.o); return err }},
			{"VetSet", func() error { return a.VetSet(c.o) }},
		} {
			err := call.run()
			var ce *core.Error
			if !errors.As(err, &ce) || ce.Kind != c.kind || !strings.Contains(ce.Msg, c.say) {
				t.Errorf("%s via %s: err = %v, want kind %s naming %q", c.name, call.via, err, c.kind, c.say)
			}
		}
		if got := assigneeOf(t, a, tk.ID); got != "o/worker" {
			t.Fatalf("%s: a refused write changed the assignee to %q", c.name, got)
		}
	}
	two := mustAdd(t, a, "alice", AddOpts{Repos: []string{"alice/tool"}})
	mustAdd(t, a, "bob", AddOpts{Repos: []string{"bob/tool"}})
	_, _, _, err := a.Set(two.ID, SetOpts{AssigneeRepo: new("tool")})
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Kind != core.KindRepoAmbiguous || len(ce.Candidates) != 2 {
		t.Errorf("an ambiguous short name: err = %v, want repo-ambiguous with both candidates", err)
	}
}

// One batch write names the same worker on every id, and a selection can
// take it away again.
func TestSetManyAssigneeRepo(t *testing.T) {
	a := newApp()
	x := mustAdd(t, a, "x", AddOpts{Repos: []string{"o/home"}})
	y := mustAdd(t, a, "y", AddOpts{Repos: []string{"o/lib"}})
	ts, _, err := a.SetMany([]string{x.ID, y.ID}, SetOpts{AssigneeRepo: new("o/worker")})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range ts {
		if tk.AssigneeRepo != "o/worker" {
			t.Errorf("%s: assignee %q after the batch, want o/worker", tk.ID, tk.AssigneeRepo)
		}
	}
	if _, _, err := a.SetMany([]string{x.ID, y.ID}, SetOpts{ClearAssigneeRepo: true}); err != nil {
		t.Fatal(err)
	}
	if got := qTitles(t, a, "has:assignee-repo"); len(got) != 0 {
		t.Errorf("after the batch clear %v still carry an assignee", got)
	}
}

// The three query words. `assignee-repo:` resolves its value as `repo:` does;
// `has:assignee-repo` is any named worker; `is:delegated` is the narrower one,
// a worker outside the task's own repos.
func TestQueryAssigneeRepo(t *testing.T) {
	a := newApp()
	set := func(title string, repos []string, assignee string) {
		t.Helper()
		tk := mustAdd(t, a, title, AddOpts{Repos: repos, Draft: len(repos) == 0})
		if assignee == "" {
			return
		}
		if _, _, _, err := a.Set(tk.ID, SetOpts{AssigneeRepo: &assignee}); err != nil {
			t.Fatalf("%s: %v", title, err)
		}
	}
	set("delegated", []string{"o/home"}, "o/worker")
	set("narrowed", []string{"o/home", "o/lib"}, "o/lib")
	set("draft", nil, "o/worker")
	set("plain", []string{"o/home"}, "")

	for _, c := range []struct {
		q    string
		want []string
	}{
		{"assignee-repo:o/worker", []string{"delegated", "draft"}},
		{"assignee-repo:worker", []string{"delegated", "draft"}},
		{"assignee-repo:O/WORKER", []string{"delegated", "draft"}},
		{"assignee-repo:lib", []string{"narrowed"}},
		{"assignee-repo:worker,lib", []string{"delegated", "draft", "narrowed"}},
		{"assignee-repo:home", nil}, // a repo three tasks belong to and none is worked by
		{"-assignee-repo:worker", []string{"narrowed", "plain"}},
		{"has:assignee-repo", []string{"delegated", "draft", "narrowed"}},
		{"no:assignee-repo", []string{"plain"}},
		{"is:delegated", []string{"delegated", "draft"}},
		{"-is:delegated", []string{"narrowed", "plain"}},
		{"has:assignee-repo -is:delegated", []string{"narrowed"}},
		{"repo:home is:delegated", []string{"delegated"}},
	} {
		if got := qTitles(t, a, c.q); !slices.Equal(got, c.want) {
			t.Errorf("-q %q = %v, want %v", c.q, got, c.want)
		}
	}

	if e := qErr(t, a, "assignee-repo:nosuch"); e.Kind != core.KindRepoUnknown || !slices.Contains(e.Candidates, "o/worker") {
		t.Errorf("an unknown assignee must be repo-unknown with the known repos (o/worker among them), got %+v", e)
	}
	if e := qErr(t, a, "assignee-repo:>o/worker"); e.Kind != core.KindQueryType {
		t.Errorf("a comparison on assignee-repo must be query-type, got %+v", e)
	}
	for vocab, word := range map[string]string{"query-qualifiers": "assignee-repo", "query-presence": "assignee-repo", "query-is": "delegated"} {
		if !slices.Contains(Vocabularies()[vocab], word) {
			t.Errorf("furrow vocab %s does not list %q", vocab, word)
		}
	}
}

// A series keeps its worker: the occurrence a close mints is the same chore,
// done by the same checkout. The occurrence is copied from the task as the
// closing write LEAVES it, so a close that also names or removes the worker
// hands on the new answer.
func TestOccurrenceInheritsTheAssigneeRepo(t *testing.T) {
	for _, c := range []struct {
		name string
		o    SetOpts
		want string
	}{
		{"named in the closing write", SetOpts{AssigneeRepo: new("o/worker")}, "o/worker"},
		{"removed in the closing write", SetOpts{ClearAssigneeRepo: true}, ""},
	} {
		a := newRepeatApp(time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC))
		pred := mustAddRepeating(t, a, "chore", "2026-03-01", "monthly", AddOpts{Repos: []string{"o/home"}})
		if _, _, _, err := a.Set(pred.ID, SetOpts{AssigneeRepo: new("o/first")}); err != nil {
			t.Fatal(err)
		}
		c.o.Lane = &a.Cfg.DoneLane
		closed, _, rep, err := a.Set(pred.ID, c.o)
		if err != nil || rep == nil || rep.Created == nil {
			t.Fatalf("%s: close: %v, report %+v", c.name, err, rep)
		}
		if succ := other(t, a, closed.ID); succ.AssigneeRepo != c.want {
			t.Errorf("%s: the occurrence's assignee is %q, want %q", c.name, succ.AssigneeRepo, c.want)
		}
	}

	a := newRepeatApp(time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC))
	pred := mustAddRepeating(t, a, "chore", "2026-03-01", "monthly", AddOpts{Repos: []string{"o/home"}})
	if _, _, _, err := a.Set(pred.ID, SetOpts{AssigneeRepo: new("o/worker")}); err != nil {
		t.Fatal(err)
	}
	closed, rep, err := a.moveOne(pred.ID, a.Cfg.DoneLane)
	if err != nil || rep == nil || rep.Created == nil {
		t.Fatalf("close: %v, report %+v", err, rep)
	}
	if succ := other(t, a, closed.ID); succ.AssigneeRepo != "o/worker" || !succ.Delegated() {
		t.Errorf("the occurrence's assignee is %q, want the predecessor's o/worker", succ.AssigneeRepo)
	}
	if closed.AssigneeRepo != "o/worker" {
		t.Errorf("the closed task lost its assignee (%q): it is the record of who did it", closed.AssigneeRepo)
	}
}
