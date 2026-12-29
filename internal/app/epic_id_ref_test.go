package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The id of an epic that is gone resolved to the epic whose title quotes it, as a
// task's id once did: `epic rm e-0hwnw --yes` typed twice removed the epic titled
// "after e-0hwnw", and `add -e e-0hwnw` filed the task there, at exit 0. The start
// of an id did the same.
func TestTheIDOfARemovedEpicNamesNoOtherEpic(t *testing.T) {
	const gone, quoting = "e-0hwnw", "e-m3m3m"
	for _, ref := range []string{gone, strings.ToUpper(gone), "e-0", "E-0hw"} {
		t.Run(ref, func(t *testing.T) {
			a := newApp()
			saveEpics(t, a,
				core.Epic{ID: gone, Title: "the first cut"},
				core.Epic{ID: quoting, Title: "after " + gone, Anchor: "2027-01-05"},
			)
			task := mustAdd(t, a, "a bystander", AddOpts{Due: "2027-01-05"})

			remove := func() error {
				_, err := a.RemoveEpic(ref, RemoveOpts{Apply: true})
				return err
			}
			if err := remove(); err != nil {
				t.Fatalf("the first removal by %q: %v", ref, err)
			}
			for name, use := range map[string]func() error{
				"epic rm, a second time": remove,
				"epic set": func() error {
					_, _, _, err := a.EpicSet(ref, EpicSetOpts{Goal: ptr("x")})
					return err
				},
				"add -e":        func() error { _, err := a.Add("probe", AddOpts{Epic: ref}); return err },
				"set -e":        func() error { _, err := edit(a, task.ID, SetOpts{Epic: &ref}); return err },
				"set --follows": func() error { _, err := edit(a, task.ID, SetOpts{Follows: &ref}); return err },
				"-q epic:":      func() error { _, err := a.List(QueryOpts{Query: "epic:" + ref}); return err },
			} {
				if ce := core.AsError(use()); ce == nil || ce.Kind != core.KindEpicNotFound || ce.Code != core.CodeValidation {
					t.Errorf("%s %s = %+v, want epic-not-found exit 2", name, ref, ce)
				}
			}
			epics, err := a.Store.LoadEpics()
			if err != nil {
				t.Fatal(err)
			}
			if len(epics) != 1 || epics[0].ID != quoting || epics[0].Goal != "" {
				t.Errorf("the epics left are %+v, want %s as it was", epics, quoting)
			}
		})
	}
}

// A ref with a character that no id has is no id, whatever it starts with: a title
// that opens with a word like e-mail is still named by it and what follows.
func TestARefWithAnIDsPrefixAndMoreIsATitle(t *testing.T) {
	a := newApp()
	saveEpics(t, a,
		core.Epic{ID: "e-m4vz", Title: "e-mail digest"},
		core.Epic{ID: "e-m5vz", Title: "after e-0hwnw"},
	)
	for ref, want := range map[string]string{
		"e-mail digest": "e-m4vz",
		"E-Mail d":      "e-m4vz",
		"mail":          "e-m4vz",
		"after e-0hwnw": "e-m5vz",
		"0hwnw":         "e-m5vz",
		"e-mail":        "", // the shape of an id: the miss offers the epic
	} {
		got, err := a.ResolveEpic(ref)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("ResolveEpic(%q) = %q, %v; want %q", ref, got, err, want)
		}
		if ce := core.AsError(err); ce != nil && (ce.Kind != core.KindEpicNotFound || !slices.Contains(ce.Candidates, "e-m4vz")) {
			t.Errorf("ResolveEpic(%q) = %+v, want epic-not-found with e-m4vz among the candidates", ref, ce)
		}
	}
}

// `sync` prints `furrow epic rm <id> --yes` for an epic that upstream removed.
// Run a second time, the printed line removed the epic whose title quotes the id,
// and the next sync published that.
func TestTheEpicRmThatSyncPrintsRemovesOneEpic(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	a := openBoard(t, cloneA)
	gone := mustEpic(t, a, "the first cut", EpicAddOpts{})
	quoting := mustEpic(t, a, "after "+gone, EpicAddOpts{})
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)

	if _, err := openBoard(t, cloneA).RemoveEpic(gone, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	b := openBoard(t, cloneB)
	if _, _, err := b.EpicNote(gone, "written on B"); err != nil {
		t.Fatal(err)
	}
	b.JournalTouchedBodies(context.Background())

	fe := syncStops(t, git, cloneB)
	_, rest, found := strings.Cut(fe.Msg, "`furrow epic rm ")
	ref, _, ok := strings.Cut(rest, " --yes`")
	if !found || !ok || ref != gone {
		t.Fatalf("the message lacks `furrow epic rm %s --yes`:\n%s", gone, fe.Msg)
	}
	if _, err := openBoard(t, cloneB).RemoveEpic(ref, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	_, err := openBoard(t, cloneB).RemoveEpic(ref, RemoveOpts{Apply: true})
	if ce := core.AsError(err); ce == nil || ce.Kind != core.KindEpicNotFound {
		t.Errorf("the printed command, a second time = %v, want epic-not-found", err)
	}
	syncGoesOn(t, git, cloneB)
	if _, err := syncGoesOn(t, git, cloneA).ResolveEpic(quoting); err != nil {
		t.Errorf("A lost the epic whose title quotes the id: %v", err)
	}
}
