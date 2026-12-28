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
	if _, err := a.Add("rated", AddOpts{Lane: "ready", Value: ptr(3)}); err != nil {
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
	if d, _ := qErr(t, a, "is:open value>3").Details.(map[string]any); d["offset"] != len("is:open ") {
		t.Errorf("details = %+v, want the offset of the second term", d)
	}
}

// What names no qualifier stays free text, and so does anything in quotes.
func TestQueryWordWithAnOperatorIsFreeText(t *testing.T) {
	a := newApp()
	for _, title := range []string{"set foo=bar here", "lane=ready was typed", "a>b", "x != y", "metadata=1", "meta.pr=5 to come"} {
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
	} {
		if got := qTitles(t, a, q); !slices.Equal(got, []string{want}) {
			t.Errorf("-q %q lists %q, want %q", q, got, want)
		}
	}
	if got := qTitles(t, a, `-"lane=ready"`); len(got) != 5 {
		t.Errorf("a quoted word negates as any other: %q", got)
	}
}

// No query reads meta, so a key the board defines has no term to offer: the
// refusal names the help that shows the jq filter.
func TestQueryOnAMetaKeyIsRefused(t *testing.T) {
	a, _ := newAppWith(metaKeys("pr"))
	for _, q := range []string{"meta.pr=5", "meta.pr>5", "-meta.pr!=5", "META.Pr=5"} {
		if e := qErr(t, a, q); e.Kind != "query-parse" || e.Candidates != nil || !strings.Contains(e.Msg, "no query reads meta") || !strings.Contains(e.Msg, "`furrow set --help`") {
			t.Errorf("-q %q: %s %q %q; want query-parse naming furrow set --help", q, e.Kind, e.Msg, e.Candidates)
		}
	}
	if _, err := a.List(QueryOpts{Query: `"meta.pr=5" meta.other=5`}); err != nil {
		t.Errorf("a quoted word and a key the board does not define are free text: %v", err)
	}
}
