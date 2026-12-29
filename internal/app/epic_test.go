package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The per-repo single-active invariant, from both sides. This is the rule the
// whole feature rests on — if two epics can be active for one repo, `next` has no
// answer to "which one" and the scoping means nothing.
//
// It went untested in the first draft of this change, which is exactly how
// `next --containers` shipped with zero coverage. Mutation-testing it (deleting
// the check and watching nothing fail) is what surfaced the gap.
func TestEpicActivateEnforcesOnePerRepo(t *testing.T) {
	a := newExclusiveApp()
	first := mustEpicIn(t, a, "first epic", "o/r")
	second := mustEpicIn(t, a, "second epic", "o/r")
	elsewhere := mustEpicIn(t, a, "other repo epic", "o/other")

	mustActivate(t, a, first)

	// A second epic for the SAME repo is refused, and says which epic holds the slot
	// — an agent has to be able to act on the answer without parsing prose.
	_, _, _, err := epicActivate(a, second, "")
	if err == nil {
		t.Fatal("a second active epic for the same repo must be refused")
	}
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Code != core.CodeValidation {
		t.Fatalf("want a validation error, got %v", err)
	}
	d, _ := fe.Details.(map[string]any)
	held, _ := d["held"].(map[string][]string)
	if !slices.Equal(held["o/r"], []string{first}) {
		t.Errorf("details must name the incumbent per repo, got %v", fe.Details)
	}

	// An epic for a DIFFERENT repo is unaffected: the limit is per repo, not per
	// board, because reads are repo-scoped by default.
	if _, _, _, err := epicActivate(a, elsewhere, ""); err != nil {
		t.Errorf("an epic for another repo must still be activatable: %v", err)
	}
}

// An epic whose tasks name several repos consumes a slot in EVERY one of them: a
// cross-repo epic really is "the current core" on both sides, and holding only one
// slot would let a second epic open behind it.
func TestEpicActivateConsumesEveryNamedRepo(t *testing.T) {
	a := newExclusiveApp()
	fleet := mustEpicIn(t, a, "fleet epic", "o/a", "o/b")
	justB := mustEpicIn(t, a, "b epic", "o/b")

	mustActivate(t, a, fleet)
	if _, _, _, err := epicActivate(a, justB, ""); err == nil {
		t.Error("a multi-repo active epic must hold the slot in each of its repos")
	}
}

// Re-activating the epic that is already active is a no-op, not an error: an
// idempotent verb is safe to run from a script that cannot see current state.
func TestEpicActivateIsIdempotent(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	mustActivate(t, a, box)
	if _, _, _, err := epicActivate(a, box, ""); err != nil {
		t.Errorf("re-activating the active epic must be a no-op, got %v", err)
	}
}

// `epic done` takes the epic out of the active lane in the SAME write. Without
// that a closed epic keeps its repos' slots forever and nothing can ever be
// opened after it — the board wedges, and the only symptom is a confusing
// refusal on an unrelated command.
func TestEpicDoneClearsActiveAndFreesTheSlot(t *testing.T) {
	a := newExclusiveApp()
	first := mustEpic(t, a, "first epic", EpicAddOpts{})
	next := mustEpic(t, a, "next epic", EpicAddOpts{})
	mustActivate(t, a, first)

	_, after, err := epicDone(a, first, "")
	if err != nil {
		t.Fatal(err)
	}
	if after.IsActive(a.EpicLanes()) {
		t.Error("closing an epic must take it out of the active lane in the same write")
	}
	if after.IsOpen(a.EpicLanes()) {
		t.Error("closing an epic must stamp closed")
	}
	if _, _, _, err := epicActivate(a, next, ""); err != nil {
		t.Errorf("the closed epic must have released its repo's slot: %v", err)
	}
	// furrow does NOT open the next epic itself — that act is the human's.
	// Between the close and the human's choice the repo has no active epic, which is
	// what epic-no-active exists to nag about.
}

// Activating records the switch in the epic's body. furrow cannot police WHO
// switches — a CLI has no caller identity — so the record is what makes a
// misread instruction visible in the same session instead of weeks later.
func TestEpicActivateRecordsTheSwitch(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	if _, _, _, err := epicActivate(a, box, "asked for by the human at standup"); err != nil {
		t.Fatal(err)
	}
	body, err := a.Store.LoadBody(box)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, " someday → active — ") {
		t.Errorf("the switch must be recorded in the body, got:\n%s", body)
	}
	if !strings.Contains(body, "asked for by the human at standup") {
		t.Errorf("the reason must be recorded verbatim, got:\n%s", body)
	}
}

// ResolveEpic accepts the same spellings ResolveRepo does, and fails LOUDLY with
// candidates rather than silently matching nothing — `-e` has to be as typo-safe
// as `-r` or a mis-typed epic files work into the void.
func TestResolveEpicSpellingsAndAmbiguity(t *testing.T) {
	a := newApp()
	travel := mustEpic(t, a, "travel prep", EpicAddOpts{})
	curry := mustEpic(t, a, "make curry", EpicAddOpts{})

	if got, err := a.ResolveEpic(travel); err != nil || got != travel {
		t.Errorf("exact id: got %q, %v", got, err)
	}
	// Ids are random, so a fixed travel[:4] keeps only 2 suffix chars (1024
	// draws) and curry collides with it about once in a thousand runs — extend
	// the prefix until it is unique by construction, never by luck.
	prefix := travel[:4]
	for strings.HasPrefix(curry, prefix) {
		prefix = travel[:len(prefix)+1]
	}
	if got, err := a.ResolveEpic(prefix); err != nil || got != travel {
		t.Errorf("id prefix: got %q, %v", got, err)
	}
	if got, err := a.ResolveEpic("curry"); err != nil || got != curry {
		t.Errorf("title substring: got %q, %v", got, err)
	}
	if got, err := a.ResolveEpic("PREP"); err != nil || got != travel {
		t.Errorf("title match must fold case: got %q, %v", got, err)
	}

	mustEpic(t, a, "travel booking", EpicAddOpts{})
	_, err := a.ResolveEpic("travel")
	var fe *core.Error
	if !errors.As(err, &fe) || len(fe.Candidates) != 2 {
		t.Errorf("an ambiguous reference must list both candidates, got %v", err)
	}

	// A miss lists the board's epics, so the caller can pick one.
	_, err = a.ResolveEpic("no-such-epic")
	if !errors.As(err, &fe) || len(fe.Candidates) == 0 {
		t.Errorf("an unknown reference must carry candidates, got %v", err)
	}
}

// An id typed in upper case resolved to the epic whose TITLE quotes it: the id
// steps compared case and the title step folded it, so `add -e` filed the task
// under another epic at exit 0. Every id step folds now, ahead of the title,
// and the quoted qualifier, which never calls the resolver, agrees with it.
func TestEpicRefFoldsTheCaseOfAnID(t *testing.T) {
	a := newApp()
	saveEpics(t, a,
		core.Epic{ID: "e-d75q", Title: "move the shared parts out"},
		core.Epic{ID: "e-d7zz", Title: "release notes"},
		core.Epic{ID: "e-yc0k", Title: "what e-d75q left behind"},
	)
	mustAdd(t, a, "member", AddOpts{Epic: "e-d75q"})
	mustAdd(t, a, "bystander", AddOpts{Epic: "e-yc0k"})

	for _, c := range []struct{ name, ref, want string }{
		{"as written", "e-d75q", "e-d75q"},
		{"upper case", "E-D75Q", "e-d75q"},
		{"mixed case", "e-D75q", "e-d75q"},
		{"a prefix in upper case", "E-D75", "e-d75q"},
		{"a title that quotes an id", "WHAT E-D75Q", "e-yc0k"},
	} {
		if got, err := a.ResolveEpic(c.ref); err != nil || got != c.want {
			t.Errorf("%s: ResolveEpic(%q) = %q, %v; want %s", c.name, c.ref, got, err, c.want)
		}
	}
	_, err := a.ResolveEpic("E-D7")
	if ce := core.AsError(err); ce == nil || ce.Kind != core.KindEpicAmbiguous || !slices.Equal(ce.Candidates, []string{"e-d75q", "e-d7zz"}) {
		t.Errorf("ResolveEpic(E-D7) = %+v, want epic-ambiguous between the two ids", ce)
	}

	if task := mustAdd(t, a, "probe", AddOpts{Epic: "E-D75Q"}); task.Epic != "e-d75q" {
		t.Errorf("add -e E-D75Q filed the task under %s, want e-d75q", task.Epic)
	}
	for _, q := range []string{"epic:E-D75Q", "epic:'E-D75Q'"} {
		if got := qTitles(t, a, q); !slices.Equal(got, []string{"member", "probe"}) {
			t.Errorf("-q %s = %v, want e-d75q's members", q, got)
		}
	}
}

// `-e inbox` was ambiguous on a board with an epic of that very title: every
// other title that mentions an inbox was a match too, a closed epic's included.
// The whole title is read first, and a closed epic counts only where no open one
// fits. -q's epic: gives the same answer, and its quoted form reads the ids and
// the whole titles alone.
func TestEpicRefTakesTheWholeTitleThenTheOpenEpics(t *testing.T) {
	a := newApp()
	lanes := a.EpicLanes()
	saveEpics(t, a,
		core.Epic{ID: "e-nb01", Title: "Inbox", Lane: lanes.Default},
		core.Epic{ID: "e-nb02", Title: "alpha inbox", Lane: lanes.Done},
		core.Epic{ID: "e-nb03", Title: "beta inbox", Lane: lanes.Default},
		core.Epic{ID: "e-wh01", Title: "wharf", Lane: lanes.Done},
		core.Epic{ID: "e-wh02", Title: "wharf repairs", Lane: lanes.Default},
		core.Epic{ID: "e-pr01", Title: "upstream", Lane: lanes.Done},
		core.Epic{ID: "e-pr02", Title: "upstream", Lane: lanes.Default},
		core.Epic{ID: "e-qy01", Title: "quay north", Lane: lanes.Done},
		core.Epic{ID: "e-qy02", Title: "quay south", Lane: lanes.Active},
		core.Epic{ID: "e-tw01", Title: "twin", Lane: lanes.Default},
		core.Epic{ID: "e-tw02", Title: "twin", Lane: lanes.Active},
		core.Epic{ID: "e-tw03", Title: "twin", Lane: lanes.Done},
		core.Epic{ID: "e-ol01", Title: "old one", Lane: lanes.Done},
		core.Epic{ID: "e-ol02", Title: "old two", Lane: lanes.Done},
		core.Epic{ID: "e-id01", Title: "e-id02x", Lane: lanes.Default},
		core.Epic{ID: "e-id02x9", Title: "an id starts as that title", Lane: lanes.Done},
	)
	epics, err := a.Store.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range epics {
		mustAdd(t, a, "in "+e.ID, AddOpts{Epic: e.ID})
	}

	miss := []string(nil)
	for _, c := range []struct {
		name, ref    string
		want, quoted []string // the epic, or the candidates of an ambiguous ref; none = no epic
	}{
		{"a whole title before the titles that hold it", "inbox", []string{"e-nb01"}, []string{"e-nb01"}},
		{"in any letter case", "INBOX", []string{"e-nb01"}, []string{"e-nb01"}},
		{"a closed epic's whole title before a part of an open one's", "wharf", []string{"e-wh01"}, []string{"e-wh01"}},
		{"an open epic before a closed one of the same title", "upstream", []string{"e-pr02"}, []string{"e-pr02"}},
		{"an open epic before a closed one by a part of the title", "quay", []string{"e-qy02"}, miss},
		{"a closed epic where no open one fits", "alpha", []string{"e-nb02"}, miss},
		{"two open whole titles, the closed one no candidate", "twin", []string{"e-tw01", "e-tw02"}, []string{"e-tw01", "e-tw02"}},
		{"two open epics by a part of the title", "box", []string{"e-nb01", "e-nb03"}, miss},
		{"two closed epics and no open one", "old", []string{"e-ol01", "e-ol02"}, miss},
		{"the start of a closed epic's id before a whole title", "e-id02x", []string{"e-id02x9"}, []string{"e-id01"}},
	} {
		check := func(how string, want, got []string, ce *core.Error) {
			t.Helper()
			switch {
			case len(want) == 1:
				if ce != nil || !slices.Equal(got, want) {
					t.Errorf("%s: %s = %v, %v; want %s", c.name, how, got, ce, want[0])
				}
			case len(want) == 0:
				if ce == nil || ce.Kind != core.KindEpicNotFound {
					t.Errorf("%s: %s = %v, %+v; want epic-not-found", c.name, how, got, ce)
				}
			case ce == nil || ce.Kind != core.KindEpicAmbiguous || !slices.Equal(ce.Candidates, want):
				t.Errorf("%s: %s = %v, %+v; want epic-ambiguous between %v", c.name, how, got, ce, want)
			}
		}
		id, err := a.ResolveEpic(c.ref)
		check("-e "+c.ref, c.want, []string{id}, core.AsError(err))
		for q, want := range map[string][]string{"epic:" + c.ref: c.want, "epic:'" + c.ref + "'": c.quoted} {
			tasks, err := a.List(QueryOpts{Query: q})
			var got []string
			for i := range tasks {
				got = append(got, tasks[i].Epic)
			}
			check("-q "+q, want, got, core.AsError(err))
		}
	}
}

// Two ids that differ only in case are each named by the ref written exactly
// so, and a ref written like neither is ambiguous rather than a guess.
func TestEpicIDsThatDifferOnlyInCaseStayApart(t *testing.T) {
	a := newApp()
	saveEpics(t, a, core.Epic{ID: "e-ab12", Title: "lower"}, core.Epic{ID: "E-AB12", Title: "upper"})
	mustAdd(t, a, "in lower", AddOpts{Epic: "e-ab12"})
	mustAdd(t, a, "in upper", AddOpts{Epic: "E-AB12"})
	for id, member := range map[string]string{"e-ab12": "in lower", "E-AB12": "in upper"} {
		if got, err := a.ResolveEpic(id); err != nil || got != id {
			t.Errorf("ResolveEpic(%s) = %q, %v; want itself", id, got, err)
		}
		if got := qTitles(t, a, "epic:'"+id+"'"); !slices.Equal(got, []string{member}) {
			t.Errorf("epic:'%s' = %v, want [%s]", id, got, member)
		}
	}
	both := []string{"E-AB12", "e-ab12"}
	_, err := a.ResolveEpic("E-ab12")
	for _, ce := range []*core.Error{core.AsError(err), qErr(t, a, "epic:'E-ab12'")} {
		if ce == nil || ce.Kind != core.KindEpicAmbiguous || !slices.Equal(ce.Candidates, both) {
			t.Errorf("E-ab12 = %+v, want epic-ambiguous between %v", ce, both)
		}
	}
}

// EpicSet edits metadata and refuses a no-op, so a caller never gets a silent
// `updated` bump it did not ask for.
func TestEpicSetEditsAndRefusesNoOp(t *testing.T) {
	a, _ := newAppWith(metaKeys("place", "span"))
	box := mustEpic(t, a, "epic", EpicAddOpts{Meta: map[string]string{"place": "here"}})

	goal := "done when the pamphlet is printed"
	_, after, _, err := a.EpicSet(box, EpicSetOpts{
		Goal:    &goal,
		SetMeta: map[string]string{"span": "aug"},
		RmMeta:  []string{"place"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if after.Goal != goal {
		t.Errorf("goal = %q", after.Goal)
	}
	if string(after.Meta["span"]) != `"aug"` {
		t.Errorf("meta not set: %v", after.Meta)
	}
	if _, ok := after.Meta["place"]; ok {
		t.Errorf("meta key not removed: %v", after.Meta)
	}
	if _, _, _, err := a.EpicSet(box, EpicSetOpts{}); err == nil {
		t.Error("an empty set must be refused, not a silent updated bump")
	}
}

// `epic add` never opens the epic. Creating one must not change what `next` hands
// out — opening is a separate, deliberate act.
func TestEpicAddNeverActivates(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{})
	e, ok, err := a.Store.LoadEpic(box)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if e.IsActive(a.EpicLanes()) {
		t.Error("a freshly created epic must not be active")
	}
}

// A bare Add on a board with exactly ONE active epic files the task under it —
// the epic mirror of placeAdd's scope repo (t-mzek: plain captures used to land
// unfiled, each one a fresh epic-required lint error the pre-push gate then
// rejects). Zero or two actives, an explicit -e, and an explicit "unfiled"
// (NoEpic, the CLI's `--unfiled`) all inherit nothing.
func TestAddInheritsSingleActiveEpic(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "focus epic", EpicAddOpts{})

	t0, err := a.Add("before activate", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if t0.Epic != "" {
		t.Errorf("no active epic, task must stay unfiled, got %q", t0.Epic)
	}

	if _, _, _, err := epicActivate(a, box, ""); err != nil {
		t.Fatal(err)
	}
	t1, err := a.Add("during focus", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if t1.Epic != box {
		t.Errorf("bare add must inherit the single active epic %s, got %q", box, t1.Epic)
	}

	// Explicit unfiled (--unfiled) wins over inheritance.
	t2, err := a.Add("deliberately unfiled", AddOpts{NoEpic: true})
	if err != nil {
		t.Fatal(err)
	}
	if t2.Epic != "" {
		t.Errorf("NoEpic must suppress inheritance, got %q", t2.Epic)
	}

	other := mustEpic(t, a, "other epic", EpicAddOpts{})
	t3, err := a.Add("explicitly filed", AddOpts{Epic: other})
	if err != nil {
		t.Fatal(err)
	}
	if t3.Epic != other {
		t.Errorf("explicit epic must win, got %q", t3.Epic)
	}

	// Two active epics: furrow never guesses between focuses.
	box2 := mustEpic(t, a, "second focus", EpicAddOpts{})
	if _, _, _, err := epicActivate(a, box2, ""); err != nil {
		t.Fatal(err)
	}
	t4, err := a.Add("ambiguous focus", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if t4.Epic != "" {
		t.Errorf("two actives must inherit nothing, got %q", t4.Epic)
	}
}

// t-3z2k: moving a mis-closed epic to an open lane is the way back — before there
// was one, the only recovery was a forbidden hand-edit or a git revert.
func TestEpicReopen(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "oops epic", EpicAddOpts{})
	mustActivate(t, a, box)
	if _, _, err := epicDone(a, box, ""); err != nil {
		t.Fatal(err)
	}

	before, after, err := epicReopen(a, box)
	if err != nil {
		t.Fatal(err)
	}
	if before.Closed == nil || after.Closed != nil {
		t.Errorf("reopen must clear closed: before=%v after=%v", before.Closed, after.Closed)
	}
	if after.IsActive(a.EpicLanes()) {
		t.Error("a reopen to the default lane must not activate")
	}
	// And the epic is activatable again (the message that used to dead-end).
	if _, _, _, err := epicActivate(a, box, ""); err != nil {
		t.Errorf("a reopened epic must be activatable: %v", err)
	}
}
