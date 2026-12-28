package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func epicSearchIDs(t *testing.T, a *App, o EpicSearchOpts, term string, regex bool) []string {
	t.Helper()
	hits, err := a.EpicSearch(o, term, regex)
	if err != nil {
		t.Fatalf("epic search %q: %v", term, err)
	}
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.Item.Epic.ID)
	}
	return ids
}

// Each field is reached and reported, a closed epic included (an epic is never
// archived). TestSearchesWindowABodyHitOnly pins the snippet shapes.
func TestEpicSearchFields(t *testing.T) {
	a, _ := newAppWith(metaKeys("origin"))
	title := mustEpic(t, a, "ship the otter", EpicAddOpts{})
	goal := mustEpic(t, a, "epic b", EpicAddOpts{Goal: "every otter is home"})
	meta := mustEpic(t, a, "epic c", EpicAddOpts{Meta: map[string]string{"origin": "otter-triage"}})
	body := mustEpic(t, a, "epic d", EpicAddOpts{Body: "# epic d\n\nthe river otter returns\n"})
	closed := mustEpic(t, a, "the otter was shipped", EpicAddOpts{})
	if _, _, err := epicDone(a, closed, ""); err != nil {
		t.Fatal(err)
	}
	mustEpic(t, a, "unrelated", EpicAddOpts{Body: "# unrelated\n\nbeaver\n"})

	hits, err := a.EpicSearch(EpicSearchOpts{}, "OTTER", false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, h := range hits {
		got[h.Item.Epic.ID] = [2]string{h.MatchedField, h.Snippet}
	}
	want := map[string][2]string{
		title:  {core.FieldTitle, "ship the otter"},
		goal:   {core.FieldGoal, "every otter is home"},
		meta:   {core.FieldMeta, "origin=otter-triage"},
		body:   {core.FieldBody, "# epic d the river otter returns"},
		closed: {core.FieldTitle, "the otter was shipped"},
	}
	if len(got) != len(want) {
		t.Fatalf("want %d hits, got %d: %+v", len(want), len(got), hits)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: got %q, want %q", id, got[id], w)
		}
	}
}

// The order is `epic ls --all`'s: active, open, closed, each by id —
// the row data the JSON view is built from.
func TestEpicSearchOrderIsEpicLsAll(t *testing.T) {
	a := newApp()
	var ids []string
	for _, title := range []string{"otter one", "otter two", "otter three"} {
		ids = append(ids, mustEpic(t, a, title, EpicAddOpts{}))
	}
	if _, _, err := epicDone(a, ids[0], ""); err != nil {
		t.Fatal(err)
	}
	mustActivate(t, a, ids[2])

	got := epicSearchIDs(t, a, EpicSearchOpts{}, "otter", false)
	items, err := a.EpicList(EpicQueryOpts{All: true})
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, it := range items {
		want = append(want, it.Epic.ID)
	}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want epic ls --all's %v", got, want)
	}
	if got[0] != ids[2] || got[len(got)-1] != ids[0] {
		t.Errorf("the active epic leads and the closed one trails, got %v", got)
	}
}

// -l and -r filter as on `epic ls`; the labels and repos themselves are never
// searched.
func TestEpicSearchLabelAndRepoFilter(t *testing.T) {
	a := newApp()
	tagged := mustEpic(t, a, "otter tagged", EpicAddOpts{Labels: []string{"river"}})
	mustMember(t, a, tagged, "backlog", "me/a")
	mustEpicIn(t, a, "otter plain", "me/b")

	if got := epicSearchIDs(t, a, EpicSearchOpts{Label: "river"}, "otter", false); !slices.Equal(got, []string{tagged}) {
		t.Errorf("-l river = %v, want [%s]", got, tagged)
	}
	if got := epicSearchIDs(t, a, EpicSearchOpts{Repo: "me/a"}, "otter", false); !slices.Equal(got, []string{tagged}) {
		t.Errorf("-r me/a = %v, want [%s]", got, tagged)
	}
	if got := epicSearchIDs(t, a, EpicSearchOpts{}, "river", false); len(got) != 0 {
		t.Errorf("a label is not searched, got %v", got)
	}
	if got := epicSearchIDs(t, a, EpicSearchOpts{}, "me/a", false); len(got) != 0 {
		t.Errorf("a repo is not searched, got %v", got)
	}
}

// -e reads only the epics it names — each resolved as `epic show` resolves
// one, repeats allowed, a duplicate read once — and an unresolvable name is an
// error, never an empty result.
func TestEpicSearchNamedEpics(t *testing.T) {
	a := newApp()
	one := mustEpic(t, a, "otter one", EpicAddOpts{})
	two := mustEpic(t, a, "otter two", EpicAddOpts{})
	mustEpic(t, a, "otter three", EpicAddOpts{})

	if got := epicSearchIDs(t, a, EpicSearchOpts{Epics: []string{one}}, "otter", false); !slices.Equal(got, []string{one}) {
		t.Errorf("-e %s = %v, want only it", one, got)
	}
	got := epicSearchIDs(t, a, EpicSearchOpts{Epics: []string{"otter two", one, one}}, "otter", false)
	want := []string{one, two}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("-e by title and id, one repeated = %v, want %v", got, want)
	}

	_, err := a.EpicSearch(EpicSearchOpts{Epics: []string{"no such epic"}}, "otter", false)
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Kind != core.KindEpicNotFound || len(ce.Candidates) == 0 {
		t.Errorf("an unknown -e must be epic-not-found with candidates, got %v", err)
	}
	_, err = a.EpicSearch(EpicSearchOpts{Epics: []string{"otter"}}, "otter", false)
	if !errors.As(err, &ce) || ce.Kind != core.KindEpicAmbiguous {
		t.Errorf("an ambiguous -e must be epic-ambiguous, got %v", err)
	}
}

// --regex is the task search's needle: case-insensitive, `|` an OR, and the
// empty term and an empty-matching pattern are refused as on `search`.
func TestEpicSearchRegexAndRefusals(t *testing.T) {
	a := newApp()
	hand := mustEpic(t, a, "the Handover", EpicAddOpts{})
	off := mustEpic(t, a, "epic b", EpicAddOpts{Body: "# epic b\n\nhand-off notes\n"})
	mustEpic(t, a, "epic c", EpicAddOpts{})

	got := epicSearchIDs(t, a, EpicSearchOpts{}, "handover|hand-off", true)
	want := []string{hand, off}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("--regex OR = %v, want %v", got, want)
	}
	for _, c := range []struct {
		term  string
		regex bool
	}{{"", false}, {"   ", false}, {"a*", true}, {"(", true}} {
		if _, err := a.EpicSearch(EpicSearchOpts{}, c.term, c.regex); core.AsError(err) == nil || core.AsError(err).Code != core.CodeValidation {
			t.Errorf("term %q regex=%v: want a validation error, got %v", c.term, c.regex, err)
		}
	}
	hits, err := a.EpicSearch(EpicSearchOpts{}, "nothing like it", false)
	if err != nil || len(hits) != 0 {
		t.Errorf("a zero-match search is a clean empty result, got %v, %v", hits, err)
	}
}

// A body hit is windowed around the match on both searches — they share
// hitSnippet — while a goal comes back whole however long it is.
func TestSearchesWindowABodyHitOnly(t *testing.T) {
	a := newApp()
	filler := strings.Repeat("lorem ipsum ", 12) // 144 runes, over the 60-rune radius
	body := "# b\n\n" + filler + "the otter returns " + filler + "\n"
	longGoal := filler + "otter " + filler
	mustEpic(t, a, "epic b", EpicAddOpts{Body: body})
	mustEpic(t, a, "epic g", EpicAddOpts{Goal: longGoal})
	a.Add("task b", AddOpts{Body: body})

	epicHits, err := a.EpicSearch(EpicSearchOpts{}, "otter", false)
	if err != nil {
		t.Fatal(err)
	}
	taskHits, err := a.Search(QueryOpts{}, "otter", false)
	if err != nil || len(taskHits) != 1 {
		t.Fatalf("task search: %v, %v", taskHits, err)
	}
	snippets := map[string]string{"task body": taskHits[0].Snippet}
	for _, h := range epicHits {
		snippets["epic "+h.MatchedField] = h.Snippet
	}
	for _, k := range []string{"task body", "epic body"} {
		s := snippets[k]
		if !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || !strings.Contains(s, "otter") || len([]rune(s)) >= len([]rune(body)) {
			t.Errorf("%s: want a window around the match with an ellipsis at each cut end, got %q", k, s)
		}
	}
	if got, want := snippets["epic goal"], strings.Join(strings.Fields(longGoal), " "); got != want {
		t.Errorf("a goal hit must come back whole on one line:\n got  %q\n want %q", got, want)
	}
}

// AllMatches on epics: each field in FindAllEpicText's order, each meta line on
// its own; the scope re-read and -n count epics, not matches.
func TestEpicSearchAllMatches(t *testing.T) {
	a, _ := newAppWith(metaKeys("origin", "kind"))
	id := mustEpic(t, a, "otter epic", EpicAddOpts{
		Goal: "every otter is home",
		Meta: map[string]string{"origin": "otter-triage", "kind": "otter"},
		Body: "# otter epic\n## Log\nan otter came\n```\n## otter in code\n```\n",
	})
	mustEpic(t, a, "unrelated", EpicAddOpts{Body: "# unrelated\n\nbeaver\n"})

	hits, err := a.EpicSearch(EpicSearchOpts{AllMatches: true}, "otter", false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"title||otter epic",
		"goal||every otter is home",
		"meta||kind=otter",
		"meta||origin=otter-triage",
		"body|## Log|an otter came",
		"body|## Log|## otter in code",
	}
	if len(hits) != 1 || hits[0].Item.Epic.ID != id {
		t.Fatalf("want one hit on %s, got %+v", id, hits)
	}
	if got := matchLines(hits[0].Matches); !slices.Equal(got, want) {
		t.Errorf("matches = %q, want %q", got, want)
	}
	plain, err := a.EpicSearch(EpicSearchOpts{}, "otter", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != 1 || plain[0].Matches != nil {
		t.Errorf("without AllMatches no matches are listed, got %+v", plain)
	}
}
