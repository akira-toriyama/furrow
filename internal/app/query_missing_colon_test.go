package app

import (
	"slices"
	"strings"
	"testing"
)

// `lane=ready` was read as free text and answered "(no tasks)" at exit 0, where
// `status:ready` is refused. A qualifier written with an operator in place of its
// colon is refused with the term to write, which -q then takes, and with the
// quotes that search for the text.
func TestQueryQualifierWithoutItsColonIsRefused(t *testing.T) {
	a := newApp()
	if _, err := a.Add("rated", AddOpts{Lane: "ready", Value: new(3)}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ q, fixed, quoted string }{
		{"lane=ready", "lane:ready", `"lane=ready"`},
		{"lane==ready", "lane:ready", `"lane==ready"`},
		{"Lane=ready", "lane:ready", `"Lane=ready"`},
		{"-lane=ready", "-lane:ready", `-"lane=ready"`},
		{"lane!=ready", "-lane:ready", `"lane!=ready"`},
		{"-lane!=ready", "lane:ready", `-"lane!=ready"`},
		{"lane<>ready", "-lane:ready", `"lane<>ready"`},
		{"--lane=ready,backlog", "lane:ready,backlog", `"lane=ready,backlog"`},
		{"value=3", "value:3", `"value=3"`},
		{"value>=3", "value:>=3", `"value>=3"`},
		{"value=>3", "value:>3", `"value=>3"`},
		{"value!=3", "-value:3", `"value!=3"`},
		{"value<>3", "-value:3", `"value<>3"`},
		{"value=2..4", "value:2..4", `"value=2..4"`},
		{"due<2027-01-01", "due:<2027-01-01", `"due<2027-01-01"`},
		{"updated>=-2w", "updated:>=-2w", `"updated>=-2w"`},
		{"title=a=b", "title:a=b", `"title=a=b"`},
		{"is=draft", "is:draft", `"is=draft"`},
		{"has=due", "has:due", `"has=due"`},
		{"-no=epic", "-no:epic", `-"no=epic"`},
		// A field that takes no comparison is named without one.
		{"lane>ready", "lane:ready", `"lane>ready"`},
		{"is>=draft", "is:draft", `"is>=draft"`},
		// Spaces around the operator (t-9frn): three words, each found nowhere.
		{"value >= 3", "value:>=3", `"value >= 3"`},
		{"value >=3", "value:>=3", `"value >=3"`},
		{"-lane = ready,backlog", "-lane:ready,backlog", `-"lane = ready,backlog"`},
		{"lane != ready", "-lane:ready", `"lane != ready"`},
		{"updated >= -2w", "updated:>=-2w", `"updated >= -2w"`},
		// Parentheses, which -q does not have.
		{"(lane=ready)", "lane:ready", `"(lane=ready)"`},
		{"((value >= 3))", "value:>=3", `"((value >= 3))"`},
		{"-(lane=ready)", "-lane:ready", `-"(lane=ready)"`},
		{"(-lane=ready)", "-lane:ready", `"(-lane=ready)"`},
		{"(title=a(b))", "title:a(b)", `"(title=a(b))"`},
		// A clock's colon, which read as the qualifier's.
		{"due<2027-01-01T00:00:00Z", "due:<2027-01-01T00:00:00Z", `"due<2027-01-01T00:00:00Z"`},
		{"due < 2027-01-01T00:00:00+09:00", "due:<2027-01-01T00:00:00+09:00", `"due < 2027-01-01T00:00:00+09:00"`},
		{"(closed>=2027-01-01T00:00:00Z)", "closed:>=2027-01-01T00:00:00Z", `"(closed>=2027-01-01T00:00:00Z)"`},
	} {
		e := qErr(t, a, c.q)
		if e.Kind != "query-parse" || !slices.Equal(e.Candidates, []string{c.fixed}) ||
			!strings.Contains(e.Msg, "write "+c.fixed+", or quote the word ("+c.quoted+")") {
			t.Errorf("-q %q: %s %q, candidates %q; want query-parse naming %s and %s", c.q, e.Kind, e.Msg, e.Candidates, c.fixed, c.quoted)
		}
		if d, _ := e.Details.(map[string]any); d["term"] != c.q || d["offset"] != 0 {
			t.Errorf("-q %q: details = %+v, want the term and its offset", c.q, e.Details)
		}
		for _, q := range []string{c.fixed, c.quoted} {
			if _, err := a.List(QueryOpts{Query: q}); err != nil {
				t.Errorf("-q %q names %q, which -q refuses: %v", c.q, q, err)
			}
		}
	}
	// Every qualifier is covered, and no value is made up where none was typed.
	for _, f := range slices.Concat(qualifierVocab, []string{"is", "has", "no"}) {
		if e := qErr(t, a, f+"="); e.Candidates != nil || !strings.Contains(e.Msg, "write "+f+":<value>, or") {
			t.Errorf("-q %s=: %q, candidates %q; want %s:<value> and no candidate", f, e.Msg, e.Candidates, f)
		}
	}
	for _, q := range []string{"is:open value>3", "is:open value > 3"} {
		if d, _ := qErr(t, a, q).Details.(map[string]any); d["offset"] != len("is:open ") {
			t.Errorf("-q %q: details = %+v, want the offset of the second term", q, d)
		}
	}
	// What follows a spaced operator and is a term of its own is not its value.
	for _, q := range []string{"value >=", "value >= lane:ready", "value >= is:open", `value >= "3"`} {
		if e := qErr(t, a, q); e.Candidates != nil || !strings.Contains(e.Msg, `write value:<value>, or quote the word ("value >=")`) {
			t.Errorf("-q %s: %q, candidates %q; want value:<value> and no candidate", q, e.Msg, e.Candidates)
		}
	}
	// The minute alone is the form in the report; it is named as typed.
	if e := qErr(t, a, "due<2027-01-01T00:00Z"); e.Kind != "query-parse" || !slices.Equal(e.Candidates, []string{"due:<2027-01-01T00:00Z"}) {
		t.Errorf("-q due<2027-01-01T00:00Z: %s %q, candidates %q; want due:<… named", e.Kind, e.Msg, e.Candidates)
	}
	// A field no query has is still answered with the vocabulary.
	for _, q := range []string{"foo<2027-01-01T00:00:00Z", "(lane:ready)", "labl:a=b"} {
		if e := qErr(t, a, q); e.Kind != "query-unknown-field" || len(e.Candidates) == 0 {
			t.Errorf("-q %q: %s %q; want query-unknown-field with the vocabulary", q, e.Kind, e.Msg)
		}
	}
}

// What names no qualifier stays free text, and so does anything in quotes.
func TestQueryWordWithAnOperatorIsFreeText(t *testing.T) {
	a := newApp()
	for _, title := range []string{"set foo=bar here", "lane=ready was typed", "a>b", "x != y", "metadata=1", "meta.pr=5 to come", "p = q (r=s)", "furrow epic set <id>"} {
		if _, err := a.Add(title, AddOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string]string{
		"foo=bar":        "set foo=bar here",
		`"lane=ready"`:   "lane=ready was typed",
		"'lane=ready'":   "lane=ready was typed",
		"a>b":            "a>b",
		"!=":             "x != y",
		"metadata=1":     "metadata=1",
		"meta.pr=5":      "meta.pr=5 to come", // the board defines no such key
		`"meta.pr=5"`:    "meta.pr=5 to come",
		"title:lane=rea": "lane=ready was typed",
		"p = q":          "p = q (r=s)",
		"(r=s)":          "p = q (r=s)",
		"q p =":          "p = q (r=s)",
		"epic <id>":      "furrow epic set <id>",
	} {
		if got := qTitles(t, a, q); !slices.Equal(got, []string{want}) {
			t.Errorf("-q %q lists %q, want %q", q, got, want)
		}
	}
	if got := qTitles(t, a, `-"lane=ready"`); len(got) != 7 {
		t.Errorf("a quoted word negates as any other: %q", got)
	}
}

// No query reads meta, so a key the board defines has no term to offer: the
// refusal names the help that shows the jq filter.
func TestQueryOnAMetaKeyIsRefused(t *testing.T) {
	a, _ := newAppWith(metaKeys("pr"))
	for _, q := range []string{"meta.pr=5", "meta.pr>5", "-meta.pr!=5", "META.Pr=5", "meta.pr = 5", "(meta.pr=5)"} {
		if e := qErr(t, a, q); e.Kind != "query-parse" || e.Candidates != nil || !strings.Contains(e.Msg, "no query reads meta") || !strings.Contains(e.Msg, "`furrow set --help`") {
			t.Errorf("-q %q: %s %q %q; want query-parse naming furrow set --help", q, e.Kind, e.Msg, e.Candidates)
		}
	}
	if _, err := a.List(QueryOpts{Query: `"meta.pr=5" meta.other=5`}); err != nil {
		t.Errorf("a quoted word and a key the board does not define are free text: %v", err)
	}
}
