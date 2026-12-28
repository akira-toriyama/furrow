package app

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// ONE rule for every mutating flag that takes a value list: a blank entry is
// exit 2, never a stored empty string and never a silent drop. Before t-3gy1
// the rule was applied per command and had drifted three ways — `check --add ""`
// was exit 2, `add --check ""` was silently dropped, and `set --add-label ""`
// wrote `"labels": [""]` into the shard at exit 0. A blank sorts first, so it
// also led every rendered label list. Every row below writes to a DIFFERENT
// funnel; a new list-valued flag belongs here.
//
// The refusal says that the blank would be stored on the flags that store it,
// and not on an --rm-* flag, which said so too and stores nothing.
func TestBlankValuesAreRejectedEverywhere(t *testing.T) {
	cases := []struct {
		name string
		call func(a *App, id string) error
	}{
		{"add -l", func(a *App, _ string) error { _, err := a.Add("x", AddOpts{Labels: []string{"bug", ""}}); return err }},
		{"add --ref", func(a *App, _ string) error { _, err := a.Add("x", AddOpts{Refs: []string{" "}}); return err }},
		{"add --check", func(a *App, _ string) error {
			_, err := a.Add("x", AddOpts{Checklist: UncheckedItems([]string{""})})
			return err
		}},
		{"add --dep", func(a *App, _ string) error { _, err := a.Add("x", AddOpts{Deps: []string{""}}); return err }},
		{"add -r", func(a *App, _ string) error { _, err := a.Add("x", AddOpts{Repos: []string{""}}); return err }},
		{"bulk add -l", func(a *App, _ string) error {
			_, err := a.AddMany([]AddSpec{{Title: "bulk", AddOpts: AddOpts{Labels: []string{""}}}}, "--batch")
			return err
		}},
		{"--add-label", func(a *App, id string) error {
			_, err := edit(a, id, SetOpts{AddLabels: []string{"bug", ""}})
			return err
		}},
		{"--rm-label", func(a *App, id string) error { _, err := edit(a, id, SetOpts{RmLabels: []string{""}}); return err }},
		{"--add-ref", func(a *App, id string) error { _, err := edit(a, id, SetOpts{AddRefs: []string{""}}); return err }},
		{"--rm-ref", func(a *App, id string) error { _, err := edit(a, id, SetOpts{RmRefs: []string{"  "}}); return err }},
		{"--add-repo", func(a *App, id string) error { _, err := edit(a, id, SetOpts{AddRepos: []string{""}}); return err }},
		{"--rm-repo", func(a *App, id string) error { _, err := edit(a, id, SetOpts{RmRepos: []string{""}}); return err }},
		{"--add-dep", func(a *App, id string) error { _, err := a.AddDeps(id, []string{""}); return err }},
		{"--rm-dep", func(a *App, id string) error { _, err := a.RemoveDeps(id, []string{""}); return err }},
		{"set --add-label", func(a *App, id string) error {
			_, _, _, err := a.Set(id, SetOpts{AddLabels: []string{""}})
			return err
		}},
		{"set --rm-label", func(a *App, id string) error {
			_, _, _, err := a.Set(id, SetOpts{RmLabels: []string{" "}})
			return err
		}},
		{"epic set --add-label", func(a *App, _ string) error { return epicSetBlank(a, EpicSetOpts{AddLabels: []string{""}}) }},
		{"epic set --rm-label", func(a *App, _ string) error { return epicSetBlank(a, EpicSetOpts{RmLabels: []string{""}}) }},
		{"epic set --add-dep", func(a *App, _ string) error { return epicSetBlank(a, EpicSetOpts{AddDeps: []string{""}}) }},
		{"epic set --rm-dep", func(a *App, _ string) error { return epicSetBlank(a, EpicSetOpts{RmDeps: []string{""}}) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp()
			seed, err := a.Add("seed", AddOpts{Labels: []string{"keep"}})
			if err != nil {
				t.Fatal(err)
			}
			err = tc.call(a, seed.ID)
			if core.ExitCode(err) != int(core.CodeValidation) {
				t.Fatalf("a blank value must be exit 2, got %v", err)
			}
			stores := !strings.Contains(tc.name, "--rm-")
			if got := strings.Contains(err.Error(), "would be stored"); got != stores {
				t.Errorf("the refusal speaks of storing the blank: %v, want %v: %v", got, stores, err)
			}
			if !strings.Contains(err.Error(), "drop the flag or pass a real value") {
				t.Errorf("the refusal does not say what to do: %v", err)
			}
			// The rejection must be total: nothing may have been written.
			got, _, err := a.Get(seed.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range got.Labels {
				if l == "" {
					t.Errorf("a blank label reached the shard: %+v", got.Labels)
				}
			}
			for _, r := range got.Refs {
				if r == "" {
					t.Errorf("a blank ref reached the shard: %+v", got.Refs)
				}
			}
		})
	}
}

func epicSetBlank(a *App, o EpicSetOpts) error {
	e, err := a.EpicAdd("epic", EpicAddOpts{Goal: "ship it"})
	if err != nil {
		return err
	}
	_, _, _, err = a.EpicSet(e.ID, o)
	return err
}

// lint is the backstop for shards that already carry a blank entry — written by
// an older binary before the rule above, or by hand. Refusing at the door does
// nothing for what is already on disk.
func TestLintFlagsBlankListEntry(t *testing.T) {
	a := newApp()
	idx, _ := a.Store.Load()
	idx.Add(core.Task{
		ID: "t-blank1", Title: "carries blanks", Lane: "inbox", Priority: 100,
		Labels: []string{"", "bug"}, Refs: []string{""},
	})
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveBody("t-blank1", "# carries blanks\n"); err != nil {
		t.Fatal(err)
	}

	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	var got []core.Problem
	for _, p := range ps {
		if p.Code == "blank-entry" && p.ID == "t-blank1" {
			got = append(got, p)
		}
	}
	if len(got) == 0 {
		t.Fatalf("lint must flag a blank list entry, got %+v", ps)
	}
	for _, p := range got {
		if p.Severity != core.SevWarn {
			t.Errorf("blank-entry must be a warning (it is fixable, not corrupting), got %q", p.Severity)
		}
	}
}

// The scalar twin (t-gcj5): an empty value is never the spelling of a clear,
// and a value beside its own clear names two things at once. The CLI refuses
// both before the app is asked; this is the rule where it lives, for the
// front-ends and tests that build the options themselves.
func TestAnEmptyScalarIsNeverAClear(t *testing.T) {
	a := newApp()
	box, err := a.EpicAdd("epic", EpicAddOpts{Goal: "ship it"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.Add("filed", AddOpts{Epic: box.ID})
	if err != nil {
		t.Fatal(err)
	}

	for name, o := range map[string]SetOpts{
		"-e ''":             {Epic: ptr("")},
		"-e ' '":            {Epic: ptr(" ")},
		"-e + --clear-epic": {Epic: ptr(box.ID), ClearEpic: true},
		"--title ''":        {Title: ptr(" ")},
	} {
		if _, err := edit(a, task.ID, o); core.ExitCode(err) != 2 {
			t.Errorf("set %s: want exit 2, got %v", name, err)
		}
	}
	if got, _, _ := a.Get(task.ID); got.Epic != box.ID || got.Title != "filed" {
		t.Errorf("a refused set moved the task: %+v", got)
	}

	for name, o := range map[string]EpicSetOpts{
		"--goal ''":             {Goal: ptr("")},
		"--goal + --clear-goal": {Goal: ptr("other"), ClearGoal: true},
	} {
		if _, _, _, err := a.EpicSet(box.ID, o); core.ExitCode(err) != 2 {
			t.Errorf("epic set %s: want exit 2, got %v", name, err)
		}
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	if got := findEpic(epics, box.ID).Goal; got != "ship it" {
		t.Errorf("a refused epic set moved the goal: %q", got)
	}
}
