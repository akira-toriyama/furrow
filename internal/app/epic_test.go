package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The per-repo single-active invariant, from both sides. This is the rule the
// whole feature rests on — if two epics can be active for one repo, `next` has no
// answer to "which one" and the scoping means nothing.
//
// It went untested in the first draft of this change, which is exactly how
// `next --containers` shipped with zero coverage. Mutation-testing it (deleting
// the check and watching nothing fail) is what surfaced the gap.
func TestEpicActivateEnforcesOnePerRepo(t *testing.T) {
	a := newApp()
	first := mustEpic(t, a, "first epic", EpicAddOpts{Repos: []string{"o/r"}})
	second := mustEpic(t, a, "second epic", EpicAddOpts{Repos: []string{"o/r"}})
	elsewhere := mustEpic(t, a, "other repo epic", EpicAddOpts{Repos: []string{"o/other"}})

	mustActivate(t, a, first)

	// A second epic for the SAME repo is refused, and says which epic holds the slot
	// — an agent has to be able to act on the answer without parsing prose.
	_, _, _, err := a.EpicActivate(second, "")
	if err == nil {
		t.Fatal("a second active epic for the same repo must be refused")
	}
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Code != core.CodeValidation {
		t.Fatalf("want a validation error, got %v", err)
	}
	d, _ := fe.Details.(map[string]any)
	held, _ := d["held"].(map[string]any)
	if held["o/r"] != first {
		t.Errorf("details must name the incumbent per repo, got %v", fe.Details)
	}

	// An epic for a DIFFERENT repo is unaffected: the limit is per repo, not per
	// board, because reads are repo-scoped by default.
	if _, _, _, err := a.EpicActivate(elsewhere, ""); err != nil {
		t.Errorf("an epic for another repo must still be activatable: %v", err)
	}
}

// An epic naming several repos consumes a slot in EVERY one of them: a cross-repo
// epic really is "the current core" on both sides, and holding only one slot would
// let a second epic open behind it.
func TestEpicActivateConsumesEveryNamedRepo(t *testing.T) {
	a := newApp()
	fleet := mustEpic(t, a, "fleet epic", EpicAddOpts{Repos: []string{"o/a", "o/b"}})
	justB := mustEpic(t, a, "b epic", EpicAddOpts{Repos: []string{"o/b"}})

	mustActivate(t, a, fleet)
	if _, _, _, err := a.EpicActivate(justB, ""); err == nil {
		t.Error("a multi-repo active epic must hold the slot in each of its repos")
	}
}

// A repo-less epic cannot be activated: with no slot to consume it would slip
// past the per-repo count entirely, and you could hold arbitrarily many "current"
// epics at once.
func TestEpicActivateRefusesARepolessBox(t *testing.T) {
	a := newApp()
	draft := mustEpic(t, a, "draft epic", EpicAddOpts{})
	if _, _, _, err := a.EpicActivate(draft, ""); err == nil {
		t.Error("an epic naming no repo must not be activatable")
	}
}

// Re-activating the epic that is already active is a no-op, not an error: an
// idempotent verb is safe to run from a script that cannot see current state.
func TestEpicActivateIsIdempotent(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)
	if _, _, _, err := a.EpicActivate(box, ""); err != nil {
		t.Errorf("re-activating the active epic must be a no-op, got %v", err)
	}
}

// `epic done` takes the epic out of the active lane in the SAME write. Without
// that a closed epic keeps its repos' slots forever and nothing can ever be
// opened after it — the board wedges, and the only symptom is a confusing
// refusal on an unrelated command.
func TestEpicDoneClearsActiveAndFreesTheSlot(t *testing.T) {
	a := newApp()
	first := mustEpic(t, a, "first epic", EpicAddOpts{Repos: []string{"o/r"}})
	next := mustEpic(t, a, "next epic", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, first)

	_, after, err := a.EpicDone(first, "")
	if err != nil {
		t.Fatal(err)
	}
	if after.IsActive(a.EpicLanes()) {
		t.Error("closing an epic must take it out of the active lane in the same write")
	}
	if after.IsOpen(a.EpicLanes()) {
		t.Error("closing an epic must stamp closed")
	}
	if _, _, _, err := a.EpicActivate(next, ""); err != nil {
		t.Errorf("the closed epic must have released its repo's slot: %v", err)
	}
	// furrow does NOT open the next epic itself — that act is the human's.
	// Between the close and the human's choice the repo has no active epic, which is
	// what epic-no-active exists to nag about.
}

// A closed epic is not activatable: reopening is a deliberate act, and silently
// re-opening one from `activate` would lose the record that it was ever finished.
func TestEpicActivateRefusesAClosedBox(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, err := a.EpicDone(box, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.EpicActivate(box, ""); err == nil {
		t.Error("a closed epic must not be activatable")
	}
}

// Activating records the switch in the epic's body. furrow cannot police WHO
// switches — a CLI has no caller identity — so the record is what makes a
// misread instruction visible in the same session instead of weeks later.
func TestEpicActivateRecordsTheSwitch(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, _, err := a.EpicActivate(box, "asked for by the human at standup"); err != nil {
		t.Fatal(err)
	}
	body, err := a.Store.LoadBody(box)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "activated") {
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
	a := newApp()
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
	if after.Meta["span"] != "aug" {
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
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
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
	box := mustEpic(t, a, "focus epic", EpicAddOpts{Repos: []string{"o/r"}})

	t0, err := a.Add("before activate", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if t0.Epic != "" {
		t.Errorf("no active epic, task must stay unfiled, got %q", t0.Epic)
	}

	if _, _, _, err := a.EpicActivate(box, ""); err != nil {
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
	box2 := mustEpic(t, a, "second focus", EpicAddOpts{Repos: []string{"o/r2"}})
	if _, _, _, err := a.EpicActivate(box2, ""); err != nil {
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

// t-2z4t: `epic add` falls back to the board-scope repo when no -r is given
// — without it, an epic created on a scoped board carried no repo
// and was invisible to the scoped `epic ls` (and brief's epic header) from
// birth: the state a task reaches only by asking for --draft.
func TestEpicAddFallsBackToBoardScopeRepo(t *testing.T) {
	a := newApp()
	a.DefaultRepo = "o/scope"

	find := func(id string) core.Epic {
		t.Helper()
		epics, err := a.Store.LoadEpics()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range epics {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("epic %s not found", id)
		return core.Epic{}
	}

	plain := mustEpic(t, a, "scoped epic", EpicAddOpts{})
	if got := find(plain).Repos; len(got) != 1 || got[0] != "o/scope" {
		t.Errorf("plain epic add must union the scope repo, got %v", got)
	}
	// Deliberately weaker than the task-side union: an explicit -r names the
	// epic's realm on purpose (a cross-repo requests epic), so the scope repo is
	// NOT glued on top.
	explicit := mustEpic(t, a, "explicit epic", EpicAddOpts{Repos: []string{"o/other"}})
	if got := find(explicit).Repos; len(got) != 1 || got[0] != "o/other" {
		t.Errorf("an explicit -r must stand alone: got %v", got)
	}
}

// t-3z2k: `epic reopen` is the CLI way back for a mis-closed epic — before it,
// two furrow messages instructed "reopen" while no such verb existed and the
// only recovery was a forbidden hand-edit or a git revert.
func TestEpicReopen(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "oops epic", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, box)
	if _, _, err := a.EpicDone(box, ""); err != nil {
		t.Fatal(err)
	}

	before, after, err := a.EpicReopen(box)
	if err != nil {
		t.Fatal(err)
	}
	if before.Closed == nil || after.Closed != nil {
		t.Errorf("reopen must clear closed: before=%v after=%v", before.Closed, after.Closed)
	}
	if after.IsActive(a.EpicLanes()) {
		t.Error("reopen must NOT re-activate — choosing again is the human's own activate")
	}
	// And the epic is activatable again (the message that used to dead-end).
	if _, _, _, err := a.EpicActivate(box, ""); err != nil {
		t.Errorf("a reopened epic must be activatable: %v", err)
	}

	// Reopening an open epic is exit 2, mirroring done's already-closed.
	_, _, err = a.EpicReopen(box)
	if err == nil || core.ExitCode(err) != int(core.CodeValidation) {
		t.Errorf("reopen on an open epic must be exit 2, got %v", err)
	}
}

// `epic set --rm-repo` resolves its argument exactly as --add-repo and the task
// side do (t-8sgn: it took the raw string, so a short name shed nothing and an
// unknown name said nothing, both exit 0) — against the board's universe plus
// the epic's OWN repos, since the repo being shed may be one no task carries.
func TestEpicSetRmRepoResolvesLikeAddRepo(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"acme/widget", "acme/gadget"}})

	_, after, _, err := a.EpicSet(box, EpicSetOpts{RmRepos: []string{"widget"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Repos) != 1 || after.Repos[0] != "acme/gadget" {
		t.Errorf("a short --rm-repo must shed the epic's own repo, got %v", after.Repos)
	}

	_, _, _, err = a.EpicSet(box, EpicSetOpts{RmRepos: []string{"nope"}})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindRepoUnknown || fe.Code != core.CodeValidation {
		t.Fatalf("an unknown --rm-repo must be exit 2 repo-unknown, got %v", err)
	}
	if len(fe.Candidates) == 0 || fe.Candidates[0] != "acme/gadget" {
		t.Errorf("candidates must carry the epic's repos, got %v", fe.Candidates)
	}
}
