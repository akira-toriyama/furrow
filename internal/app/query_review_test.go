package app

import (
	"slices"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// Comma is OR on EVERY qualifier — the rule README and the glossary state
// unconditionally. The ordinals parsed only the FIRST value, so `value:2,4`
// silently answered with the value-2 tasks alone at exit 0: a filter quietly
// returning a subset, which is the failure shape the read contract exists to
// prevent. Labels/ids/lanes/dates always looped; these did not.
func TestQueryOrdinalCommaIsOR(t *testing.T) {
	a := newApp()
	mustAdd := func(title string, value, effort int) {
		t.Helper()
		if _, err := a.Add(title, AddOpts{Value: &value, Effort: &effort}); err != nil {
			t.Fatal(err)
		}
	}
	mustAdd("v2", 2, 1)
	mustAdd("v4", 4, 2)
	mustAdd("v5", 5, 3)

	for q, want := range map[string][]string{
		"value:2,4":    {"v2", "v4"},
		"value:4,5":    {"v4", "v5"},
		"effort:1,2":   {"v2", "v4"},
		"value:2":      {"v2"},
		"-value:2,4":   {"v5"},
		"priority:100": {"v2"},
	} {
		if got := qTitles(t, a, q); !slices.Equal(got, want) {
			t.Errorf("-q %q = %v, want %v", q, got, want)
		}
	}
}

// `is:unfiled` selects the tasks with no epic — the epic-required lint state,
// made queryable so a backfill sweep is one read rather than diffing two lists.
// It replaces v5's is:stuck/is:container, which described an epic; an epic is no
// longer a task, so a TASK-level flag about it cannot exist.
func TestQueryIsUnfiled(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "an epic", EpicAddOpts{})
	if _, err := a.Add("filed", AddOpts{Epic: box}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Add("unfiled", AddOpts{}); err != nil {
		t.Fatal(err)
	}

	if got := qTitles(t, a, "is:unfiled"); !slices.Equal(got, []string{"unfiled"}) {
		t.Errorf("is:unfiled = %v, want [unfiled]", got)
	}
	if got := qTitles(t, a, "-is:unfiled"); !slices.Equal(got, []string{"filed"}) {
		t.Errorf("-is:unfiled = %v, want [filed]", got)
	}
	// has:epic / no:epic are the presence spelling of the same fact; they must
	// agree with is:unfiled or a reader gets two answers to one question.
	if got := qTitles(t, a, "no:epic"); !slices.Equal(got, []string{"unfiled"}) {
		t.Errorf("no:epic = %v, want [unfiled]", got)
	}
	if got := qTitles(t, a, "has:epic"); !slices.Equal(got, []string{"filed"}) {
		t.Errorf("has:epic = %v, want [filed]", got)
	}
}

// unlanedFixture is a board whose [lanes] moved under its shards: "waiting" is
// dropped and "icebox" renamed to "someday", so two tasks keep a lane the
// config no longer names while "ready" stays laned.
func unlanedFixture(t *testing.T) *App {
	t.Helper()
	a := newApp()
	for title, lane := range map[string]string{"laned": "ready", "dropped": "waiting", "renamed": "icebox"} {
		if _, err := a.Add(title, AddOpts{Lane: lane}); err != nil {
			t.Fatal(err)
		}
	}
	lanes := slices.DeleteFunc(slices.Clone(a.Cfg.Lanes), func(l string) bool { return l == "waiting" })
	lanes[slices.Index(lanes, "icebox")] = "someday"
	a.Cfg.Lanes = lanes
	return a
}

// `is:unlaned` names the tasks a [lanes] edit orphaned — the one query that can,
// since lane:<old lane> refuses a lane outside the vocabulary.
func TestQueryIsUnlaned(t *testing.T) {
	a := unlanedFixture(t)
	if got := qTitles(t, a, "is:unlaned"); !slices.Equal(got, []string{"dropped", "renamed"}) {
		t.Errorf("is:unlaned = %v, want [dropped renamed]", got)
	}
	if got := qTitles(t, a, "-is:unlaned"); !slices.Equal(got, []string{"laned"}) {
		t.Errorf("-is:unlaned = %v, want [laned]", got)
	}
}

// is:unlaned and lint's unknown-lane are one test: on the same board they name
// the same ids, or a front-end trusting the query misses what lint reports.
func TestQueryIsUnlanedMatchesLintUnknownLane(t *testing.T) {
	a := unlanedFixture(t)
	tasks, err := a.List(QueryOpts{Query: "is:unlaned"})
	if err != nil {
		t.Fatal(err)
	}
	var queried []string
	for i := range tasks {
		queried = append(queried, tasks[i].ID)
	}
	probs, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	var linted []string
	for _, p := range probs {
		if p.Code == "unknown-lane" {
			linted = append(linted, p.ID)
		}
	}
	slices.Sort(queried)
	slices.Sort(linted)
	if len(queried) != 2 || !slices.Equal(queried, linted) {
		t.Errorf("is:unlaned = %v, lint unknown-lane = %v: want the same two ids", queried, linted)
	}
}

// epic:<ref> selects an epic's members, the ref resolved exactly as -e resolves
// it (t-5mcm): an unknown epic is exit 2 epic-not-found with the epic ids as
// candidates, never 0 rows — the dangling pointer a SHARD may carry stays
// lint's (epic-missing) to report, a ref a QUERY names must resolve.
func TestQueryEpicQualifier(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "an epic", EpicAddOpts{})
	if _, err := a.Add("filed", AddOpts{Epic: box}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Add("elsewhere", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := qTitles(t, a, "epic:"+box); !slices.Equal(got, []string{"filed"}) {
		t.Errorf("epic:%s = %v, want [filed]", box, got)
	}
	if got := qTitles(t, a, "epic:'an epic'"); !slices.Equal(got, []string{"filed"}) {
		t.Errorf("epic:'an epic' (title substring, as -e) = %v, want [filed]", got)
	}
	if e := qErr(t, a, "epic:e-ghost"); e.Code != core.CodeValidation || e.Kind != core.KindEpicNotFound || !slices.Contains(e.Candidates, box) {
		t.Errorf("epic:e-ghost = exit %d kind %q candidates %v, want exit 2 epic-not-found naming %s", e.Code, e.Kind, e.Candidates, box)
	}
}

// A misspelled qualifier that happens to carry an OPERATOR must still be
// diagnosed as an unknown field. The ordered-field gate ran first, so
// `updatd:>=-2w` was answered with query-type and NO candidates, in a message
// that asserts the field exists — and dates are documented only with >= and ..
// idioms, so that is the likeliest place to typo one.
func TestQueryUnknownFieldWithOperator(t *testing.T) {
	a := newApp()
	for _, q := range []string{"updatd:>=-2w", "valu:>3", "creatd:2026-01-01..2026-02-01", "zzz:1"} {
		e := qErr(t, a, q)
		if e.Kind != "query-unknown-field" {
			t.Errorf("-q %q: id = %q, want query-unknown-field", q, e.Kind)
		}
		if len(e.Candidates) == 0 {
			t.Errorf("-q %q: an unknown qualifier must carry candidates", q)
		}
	}
}

// `-q repo:` resolves through the SAME strict path `-r` uses, so the two cannot
// disagree: an ambiguous short name is exit 2 with candidates (it used to union
// across BOTH owners at exit 0 — a scoped read quietly crossing a repo
// boundary), and casing folds (`repo:Tool` used to answer [] where `-r Tool`
// resolved).
func TestQueryRepoResolvesLikeDashR(t *testing.T) {
	a := newApp()
	if _, err := a.Add("alice work", AddOpts{Repos: []string{"alice/tool"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Add("bob work", AddOpts{Repos: []string{"bob/tool"}}); err != nil {
		t.Fatal(err)
	}

	e := qErr(t, a, "repo:tool")
	if len(e.Candidates) != 2 {
		t.Errorf("an ambiguous short name must exit 2 with both candidates, got %+v", e)
	}
	if got := qTitles(t, a, "repo:alice/TOOL"); !slices.Equal(got, []string{"alice work"}) {
		t.Errorf("repo: must fold case like -r, got %v", got)
	}
	if got := qTitles(t, a, "repo:alice/tool"); !slices.Equal(got, []string{"alice work"}) {
		t.Errorf("a full owner/repo must match exactly one repo, got %v", got)
	}
	if e := qErr(t, a, "repo:nosuch"); e.Code == 0 {
		t.Error("an unresolvable repo must be an error, not []")
	}
}

// A relative offset of ~292 years or more overflows int64 nanoseconds and wraps
// NEGATIVE, which the sign flip then turns into +292 years — inverting the
// comparison at exit 0. It must be refused, landing on the ordinary query-type
// error instead.
func TestQueryRelativeOffsetOverflowIsRefused(t *testing.T) {
	a := newApp()
	if _, err := a.Add("recent", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	// Just under the ceiling still works and matches everything.
	if got := qTitles(t, a, "updated:>=-106751d"); !slices.Equal(got, []string{"recent"}) {
		t.Errorf("a large but representable offset should still match: %v", got)
	}
	for _, q := range []string{"updated:>=-106752d", "updated:>=-15251w", "updated:<-1000000d"} {
		if e := qErr(t, a, q); e.Kind != "query-type" {
			t.Errorf("-q %q: id = %q, want query-type (never a silently inverted result)", q, e.Kind)
		}
	}
}

// The whole-day interval a bare YYYY-MM-DD binds to is only pinned at its
// edges. Every other date fixture sits at 12:00, half a day from any bound, so
// shrinking the interval to 13h left the suite green — the whole afternoon was
// untested, not merely the last second.
func TestQueryBareDateCoversTheWholeDay(t *testing.T) {
	a, clk := revisitApp()
	day := clk.t.UTC().Truncate(24 * time.Hour)
	for _, at := range []time.Duration{0, 13 * time.Hour, 24*time.Hour - time.Second} {
		clk.t = day.Add(at)
		if _, err := a.Add(at.String(), AddOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	// One instant past the day, which must fall OUTSIDE it.
	clk.t = day.Add(24 * time.Hour)
	if _, err := a.Add("next day", AddOpts{}); err != nil {
		t.Fatal(err)
	}

	stamp := day.Format("2006-01-02")
	got := qTitles(t, a, "created:"+stamp)
	want := []string{"0s", "13h0m0s", "23h59m59s"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("created:%s = %v, want the whole day %v", stamp, got, want)
	}
	if got := qTitles(t, a, "created:>"+stamp); !slices.Equal(got, []string{"next day"}) {
		t.Errorf("created:>%s must mean AFTER the whole day, got %v", stamp, got)
	}
}
