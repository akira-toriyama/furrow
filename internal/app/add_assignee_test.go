package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// An add may name the repo that works the task. The named repo replaces what
// placeAdd would derive from the checkout, resolves as every repo argument
// does, and leaves where the task belongs to -r and the checkout as before.
func TestAddNamesTheAssigneeRepo(t *testing.T) {
	newHere := func() *App {
		a := newApp()
		a.DefaultRepo = "me/here"
		return a
	}

	t.Run("a wish for another repo is that repo's to work", func(t *testing.T) {
		a := newHere()
		wish := mustAdd(t, a, "wish", AddOpts{Lane: "ready", Repos: []string{"o/other"}, AssigneeRepo: "o/other"})
		if !slices.Equal(wish.Repos, []string{"o/other"}) || wish.AssigneeRepo != "o/other" {
			t.Fatalf("repos = %v, assignee = %q; want [o/other] worked by o/other, not by the checkout", wish.Repos, wish.AssigneeRepo)
		}
		if got := assigneeOf(t, a, wish.ID); got != "o/other" {
			t.Errorf("saved assignee = %q, want o/other", got)
		}
		theirs, err := a.Next(QueryOpts{ScopeRepo: "o/other"})
		if err != nil || !slices.Equal(idsOf(theirs), []string{wish.ID}) {
			t.Errorf("next in o/other = %v (%v), want the wish", idsOf(theirs), err)
		}
		mine, err := a.Next(QueryOpts{ScopeRepo: "me/here"})
		if err != nil || len(mine) != 0 {
			t.Errorf("next in me/here = %v (%v), want nothing: the wish was handed on", idsOf(mine), err)
		}
	})

	t.Run("with no -r the task belongs here and the named repo works it", func(t *testing.T) {
		a := newHere()
		got := mustAdd(t, a, "handed out", AddOpts{AssigneeRepo: "o/worker"})
		if !slices.Equal(got.Repos, []string{"me/here"}) || got.AssigneeRepo != "o/worker" {
			t.Errorf("repos = %v, assignee = %q; want [me/here] worked by o/worker", got.Repos, got.AssigneeRepo)
		}
	})

	t.Run("a short name resolves, the task's own new repo included", func(t *testing.T) {
		a := newHere()
		mustAdd(t, a, "known", AddOpts{Repos: []string{"o/known"}})
		byBoard := mustAdd(t, a, "x", AddOpts{AssigneeRepo: "KNOWN"})
		if byBoard.AssigneeRepo != "o/known" {
			t.Errorf("--assignee-repo KNOWN stored %q, want the board's o/known", byBoard.AssigneeRepo)
		}
		// o/fresh is on no task yet: this add's own -r is its first mention.
		byOwn := mustAdd(t, a, "y", AddOpts{Repos: []string{"o/fresh"}, AssigneeRepo: "fresh"})
		if byOwn.AssigneeRepo != "o/fresh" {
			t.Errorf("--assignee-repo fresh beside -r o/fresh stored %q, want o/fresh", byOwn.AssigneeRepo)
		}
	})

	t.Run("a name that names no repo, or two, is refused as set refuses it", func(t *testing.T) {
		a := newHere()
		mustAdd(t, a, "known", AddOpts{Repos: []string{"o/lib"}})
		// The task's own repos join the candidates once each, in order — the
		// list `set --assignee-repo nowhere` gives on the same board.
		_, err := a.Add("z", AddOpts{Repos: []string{"o/lib"}, AssigneeRepo: "nowhere"})
		var fe *core.Error
		if !errors.As(err, &fe) || fe.Kind != core.KindRepoUnknown {
			t.Fatalf("add --assignee-repo nowhere = %v, want kind %s", err, core.KindRepoUnknown)
		}
		if want := []string{"me/here", "o/lib"}; !slices.Equal(fe.Candidates, want) {
			t.Errorf("candidates = %v, want %v (sorted, each repo once)", fe.Candidates, want)
		}
		// A short name the board and the task's own -r both answer to.
		_, err = a.Add("z", AddOpts{Repos: []string{"p/lib"}, AssigneeRepo: "lib"})
		if !errors.As(err, &fe) || fe.Kind != core.KindRepoAmbiguous {
			t.Fatalf("add -r p/lib --assignee-repo lib = %v, want kind %s", err, core.KindRepoAmbiguous)
		}
		if want := []string{"o/lib", "p/lib"}; !slices.Equal(fe.Candidates, want) {
			t.Errorf("candidates = %v, want %v", fe.Candidates, want)
		}
		if all, _ := a.List(QueryOpts{}); len(all) != 1 {
			t.Errorf("a refused add wrote a task: %v", idsOf(all))
		}
	})

	t.Run("a draft can be handed to a repo", func(t *testing.T) {
		a := newHere()
		got := mustAdd(t, a, "draft", AddOpts{Draft: true, AssigneeRepo: "o/worker"})
		if len(got.Repos) != 0 || got.AssigneeRepo != "o/worker" {
			t.Errorf("repos = %v, assignee = %q; want a draft worked by o/worker", got.Repos, got.AssigneeRepo)
		}
	})

	t.Run("the bulk paths read it per spec", func(t *testing.T) {
		a := newHere()
		many, err := a.AddMany([]AddSpec{
			{Title: "named", AddOpts: AddOpts{Repos: []string{"o/other"}, AssigneeRepo: "o/other"}},
			{Title: "derived", AddOpts: AddOpts{Repos: []string{"o/other"}}},
			{Title: "plain"},
		}, "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"o/other", "me/here", ""}
		for i, w := range want {
			if many[i].AssigneeRepo != w {
				t.Errorf("AddMany[%d] (%s) assignee = %q, want %q", i, many[i].Title, many[i].AssigneeRepo, w)
			}
		}
		batch, _, err := a.AddBatch([]BatchSpec{
			{Key: "a", AddSpec: AddSpec{Title: "named", AddOpts: AddOpts{Repos: []string{"o/other"}, AssigneeRepo: "other"}}},
			{Key: "b", AddSpec: AddSpec{Title: "derived", AddOpts: AddOpts{Repos: []string{"o/other"}}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if batch[0].AssigneeRepo != "o/other" || batch[1].AssigneeRepo != "me/here" {
			t.Errorf("AddBatch assignees = %q, %q; want o/other and me/here", batch[0].AssigneeRepo, batch[1].AssigneeRepo)
		}
	})
}
