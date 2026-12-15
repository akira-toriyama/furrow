package app

import (
	"strings"
	"testing"
	"time"
)

// briefBoard builds the session-orient fixture. Every task carries a repo
// except the one draft, so the drafts count stays honest (a task with no repo
// IS a draft).
func briefBoard(t *testing.T) (*App, map[string]string) {
	t.Helper()
	a, _ := newAppWith(at(time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)))
	ids := map[string]string{}
	add := func(key, title string, o AddOpts) string {
		t.Helper()
		tk, err := a.Add(title, o)
		if err != nil {
			t.Fatalf("add %s: %v", key, err)
		}
		ids[key] = tk.ID
		return tk.ID
	}
	readyA := add("ready-a", "ready a", AddOpts{Lane: "ready", Repos: []string{"o/r"}})
	add("wip", "in progress", AddOpts{Lane: "in-progress", Repos: []string{"o/r"}})
	add("blocked", "blocked b", AddOpts{Lane: "ready", Repos: []string{"o/r"}, Deps: []string{readyA}})
	add("inbox", "inbox idea", AddOpts{Lane: "inbox", Repos: []string{"o/r"}})
	add("draft", "a draft", AddOpts{})
	doneDep := add("done-dep", "finished", AddOpts{Lane: "ready", Repos: []string{"o/r"}})
	if _, err := a.Done(doneDep); err != nil {
		t.Fatal(err)
	}
	add("revisit-me", "waiting on finished", AddOpts{Lane: "backlog", Repos: []string{"o/r"}, Deps: []string{doneDep}})
	return a, ids
}

func TestBriefComposesTheSessionOrientRead(t *testing.T) {
	a, ids := briefBoard(t)

	b, err := a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}

	if b.NextTotal != 2 || len(b.Next) != 2 {
		t.Fatalf("next = %d shown / %d total, want 2/2", len(b.Next), b.NextTotal)
	}
	if b.Next[0].Task.ID != ids["ready-a"] || b.Next[1].Task.ID != ids["wip"] {
		t.Errorf("next order = %s,%s; want ready-a then wip (canonical)", b.Next[0].Task.ID, b.Next[1].Task.ID)
	}
	if !strings.Contains(b.Next[0].Body, "# ready a") {
		t.Errorf("next[0] must carry its body, got %q", b.Next[0].Body)
	}

	if len(b.Blocked) != 1 || b.Blocked[0].Task.ID != ids["blocked"] {
		t.Fatalf("blocked = %+v; want just the dep-blocked ready task", b.Blocked)
	}
	if strings.Join(b.Blocked[0].BlockedBy, ",") != ids["ready-a"] {
		t.Errorf("blocked_by = %v, want [%s]", b.Blocked[0].BlockedBy, ids["ready-a"])
	}

	// A done dep is no nudge (it holds until the task closes): the summary
	// leaves it to `furrow revisit`.
	if !b.Revisit.Empty() {
		t.Errorf("revisit = %+v, want empty: %s only has a done dep", b.Revisit, ids["revisit-me"])
	}

	if b.Drafts != 1 {
		t.Errorf("drafts = %d, want 1", b.Drafts)
	}
}

func TestBriefCapsNextWithoutHidingTheTotal(t *testing.T) {
	a, ids := briefBoard(t)

	b, err := a.Brief(QueryOpts{}, 1, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if len(b.Next) != 1 || b.Next[0].Task.ID != ids["ready-a"] {
		t.Fatalf("capped next = %+v, want just ready-a", b.Next)
	}
	if b.NextTotal != 2 {
		t.Errorf("next_total = %d, want 2 (the cap must not hide the count)", b.NextTotal)
	}
}

func TestBriefHonorsTheRepoScope(t *testing.T) {
	a, ids := briefBoard(t)
	other, err := a.Add("other repo ready", AddOpts{Lane: "ready", Repos: []string{"x/y"}})
	if err != nil {
		t.Fatal(err)
	}

	b, err := a.Brief(QueryOpts{ScopeRepo: "x/y"}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if b.NextTotal != 1 || b.Next[0].Task.ID != other.ID {
		t.Fatalf("scoped next = %+v, want just the x/y task", b.Next)
	}
	if len(b.Blocked) != 0 {
		t.Errorf("scoped blocked = %+v, want none (o/r tasks out of scope)", b.Blocked)
	}
	// A draft has no repo, so the count survives any scope (the rule the drafts notes follow).
	if b.Drafts != 1 {
		t.Errorf("drafts = %d, want 1 under a scope too", b.Drafts)
	}
	_ = ids
}

// The epic header: EpicsDeclared distinguishes a non-participating board from
// one where nothing is active, Active carries the scoped focus with its
// roll-up, and the lint ride-along surfaces the epic-required errors a board
// that requires an epic ([lint].epic_required) now has.
func TestBriefCarriesTheEpicHeaderAndLintRideAlong(t *testing.T) {
	a, ids := briefBoard(t)
	a.Cfg.LintEpicRequired = true

	b, err := a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if b.EpicsDeclared || len(b.Active) != 0 {
		t.Fatalf("a board with no epics must report EpicsDeclared=false and no Active, got %v/%d", b.EpicsDeclared, len(b.Active))
	}
	// The fixture deliberately parks one dep-blocked task in ready (brief's
	// blocked band feeds on it) — the exact state lint errors as ready-blocked,
	// so the ride-along carries exactly that one error pre-epic.
	if b.Lint.Errors != 1 || b.Lint.Codes["ready-blocked"] != 1 {
		t.Fatalf("the fixture's dep-blocked ready task must ride along as ready-blocked, got %+v", b.Lint)
	}

	e, err := a.EpicAdd("the focus", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.EpicActivate(e.ID, ""); err != nil {
		t.Fatal(err)
	}
	eid := e.ID
	if _, _, _, err := a.Set(ids["ready-a"], SetOpts{Epic: &eid}); err != nil {
		t.Fatal(err)
	}

	b, err = a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if !b.EpicsDeclared {
		t.Error("EpicsDeclared must be true once an epic exists")
	}
	if len(b.Active) != 1 || b.Active[0].Epic.ID != e.ID {
		t.Fatalf("Active = %+v, want the one activated epic", b.Active)
	}
	if b.Active[0].Progress.Total != 1 {
		t.Errorf("active epic progress total = %d, want the 1 filed member", b.Active[0].Progress.Total)
	}
	if b.Lint.Errors == 0 || b.Lint.Codes["epic-required"] == 0 {
		t.Errorf("lint ride-along must count the unfiled open tasks as epic-required, got %+v", b.Lint)
	}
}

// TestBriefCollapsesQuietPinnedChannels: the pinned band lists only channels
// with an OPEN member; the empty ones — a mandate inbox's healthy state —
// collapse to PinnedQuiet, so a fleet of standing epics is one count line, not
// a band of inert headers, and nothing is hidden silently.
func TestBriefCollapsesQuietPinnedChannels(t *testing.T) {
	a, ids := briefBoard(t)
	tr := func(b bool) *bool { return &b }

	quiet, err := a.EpicAdd("quiet mandate", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	live, err := a.EpicAdd("live mandate", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{quiet.ID, live.ID} {
		if _, _, _, err := a.EpicSet(id, EpicSetOpts{Standing: tr(true), Pinned: tr(true)}); err != nil {
			t.Fatal(err)
		}
	}
	// One open member makes `live` a speaking channel; `quiet` stays empty.
	eid := live.ID
	if _, _, _, err := a.Set(ids["ready-a"], SetOpts{Epic: &eid}); err != nil {
		t.Fatal(err)
	}

	b, err := a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if len(b.Pinned) != 1 || b.Pinned[0].Epic.ID != live.ID {
		t.Fatalf("Pinned = %+v, want only the channel with an open member", b.Pinned)
	}
	if b.PinnedQuiet != 1 {
		t.Errorf("PinnedQuiet = %d, want 1 (the empty epic, counted not listed)", b.PinnedQuiet)
	}

	if _, err := a.Done(ids["ready-a"]); err != nil {
		t.Fatal(err)
	}
	b, err = a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if len(b.Pinned) != 0 || b.PinnedQuiet != 2 {
		t.Errorf("after closing the member: Pinned = %+v, PinnedQuiet = %d, want 0 listed / 2 quiet", b.Pinned, b.PinnedQuiet)
	}
}

// TestBriefBlockedTotalSpansEveryOpenLane pins the asymmetry the band once had:
// `blocked` is next-lane only by design, so the count beside it has to cover
// every OPEN lane or a board whose stuck work sits in backlog reports zero.
// Terminal lanes stay out — a parked or closed row's unmet dep is nobody's work.
func TestBriefBlockedTotalSpansEveryOpenLane(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)))
	add := func(title string, o AddOpts) string {
		t.Helper()
		tk, err := a.Add(title, o)
		if err != nil {
			t.Fatalf("add %s: %v", title, err)
		}
		return tk.ID
	}
	gate := add("the gate", AddOpts{Lane: "ready", Repos: []string{"o/r"}})
	inBand := add("blocked in a next lane", AddOpts{Lane: "ready", Repos: []string{"o/r"}, Deps: []string{gate}})
	add("blocked in backlog", AddOpts{Lane: "backlog", Repos: []string{"o/r"}, Deps: []string{gate}})
	add("blocked but parked", AddOpts{Lane: "icebox", Repos: []string{"o/r"}, Deps: []string{gate}})

	b, err := a.Brief(QueryOpts{}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if len(b.Blocked) != 1 || b.Blocked[0].Task.ID != inBand {
		t.Fatalf("blocked band = %+v; want only the next-lane row %s", b.Blocked, inBand)
	}
	if b.BlockedTotal != 2 {
		t.Errorf("BlockedTotal = %d, want 2 (the ready and the backlog row; the icebox one is terminal)", b.BlockedTotal)
	}
}

// TestBriefBlockedTotalKeepsTheReadScope: the count widens the LANE filter and
// nothing else. Widening the repo scope too would quote work this session
// cannot act on, and `brief` prints its scope on the first line.
func TestBriefBlockedTotalKeepsTheReadScope(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)))
	add := func(title string, o AddOpts) string {
		t.Helper()
		tk, err := a.Add(title, o)
		if err != nil {
			t.Fatalf("add %s: %v", title, err)
		}
		return tk.ID
	}
	gate := add("the gate", AddOpts{Lane: "ready", Repos: []string{"o/r"}})
	add("blocked here", AddOpts{Lane: "backlog", Repos: []string{"o/r"}, Deps: []string{gate}})
	other := add("gate elsewhere", AddOpts{Lane: "ready", Repos: []string{"o/other"}})
	add("blocked elsewhere", AddOpts{Lane: "backlog", Repos: []string{"o/other"}, Deps: []string{other}})

	b, err := a.Brief(QueryOpts{Repo: "o/r"}, 3, 0)
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if b.BlockedTotal != 1 {
		t.Errorf("BlockedTotal under -r o/r = %d, want 1 (the other repo's stuck row is out of scope)", b.BlockedTotal)
	}
}
