package app

import (
	"slices"
	"strings"
	"testing"
)

// strconv.ParseFloat reads "nan" and "inf" as numbers. NaN compares false with
// everything, so `-value:nan` selected every task, and a write selected by it
// moved the whole board (t-sgar).
func TestQueryNumberMustBeFinite(t *testing.T) {
	a := newApp()
	if _, err := a.Add("rated", AddOpts{Value: ptr(3)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"value:nan", "-value:nan", "value:NaN", "value:>=nan", "value:1..nan", "value:nan..3", "value:3,nan",
		"value:inf", "value:<inf", "effort:-Inf", "priority:>=infinity", "roi:*..+inf",
	} {
		e := qErr(t, a, q)
		if e.Kind != "query-type" || !strings.Contains(e.Msg, "needs a number") {
			t.Errorf("-q %q: kind = %q, msg = %q; want query-type, needs a number", q, e.Kind, e.Msg)
		}
		if d, _ := e.Details.(map[string]any); d["term"] != q {
			t.Errorf("-q %q: details = %+v, want the term", q, e.Details)
		}
	}
}

// `2...3` split at its first two dots, so the end read as the number .3 and
// the range was empty at exit 0.
func TestQueryRangeOfThreeDotsIsRefused(t *testing.T) {
	a := newApp()
	for _, q := range []string{"value:2...3", "value:0...5", "roi:*...5", "due:2026-12-24...2026-12-26"} {
		e := qErr(t, a, q)
		if e.Kind != "query-type" || !strings.Contains(e.Msg, "two dots") {
			t.Errorf("-q %q: kind = %q, msg = %q; want query-type saying a range has two dots", q, e.Kind, e.Msg)
		}
	}
	if _, err := a.Add("half", AddOpts{Value: ptr(1), Effort: ptr(2)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"roi:.5", "roi:>=.5", "roi:.5..1", "roi:0..0.5"} {
		if got := qTitles(t, a, q); !slices.Equal(got, []string{"half"}) {
			t.Errorf("-q %q = %v, want [half]: a decimal needs no leading zero except after a range's dots", q, got)
		}
	}
}

// A range written backwards holds nothing whatever the board holds, so it was
// an empty list at exit 0 (and, negated, every task). The refusal carries the
// spelling with the ends swapped.
func TestQueryBackwardRangeIsRefused(t *testing.T) {
	a := newApp()
	if _, err := a.Add("task", AddOpts{Value: ptr(2), Due: "2026-12-25"}); err != nil {
		t.Fatal(err)
	}
	for q, swapped := range map[string]string{
		"value:3..1":                     "value:1..3",
		"-value:3..1":                    "-value:1..3",
		"value:'3'..1":                   "value:1..3",
		"priority:-10..-20":              "priority:-20..-10",
		"roi:1.5..0.5":                   "roi:0.5..1.5",
		"due:2026-12-26..2026-12-24":     "due:2026-12-24..2026-12-26",
		"created:2026-07-02..2026-07-01": "created:2026-07-01..2026-07-02",
		"updated:-1d..-2w":               "updated:-2w..-1d",
		"closed:2026-07-01T12:00:00Z..2026-07-01T11:59:59Z": "closed:2026-07-01T11:59:59Z..2026-07-01T12:00:00Z",
		"start:2026-12-26..2026-12-24T00:00:00Z":            "start:2026-12-24T00:00:00Z..2026-12-26",
	} {
		e := qErr(t, a, q)
		if e.Kind != "query-type" || !strings.HasSuffix(e.Msg, " "+swapped) {
			t.Errorf("-q %q: kind = %q, msg = %q; want query-type ending in %q", q, e.Kind, e.Msg, swapped)
			continue
		}
		if d, _ := e.Details.(map[string]any); d["term"] != q {
			t.Errorf("-q %q: details = %+v, want the term", q, e.Details)
		}
		qTitles(t, a, swapped) // the spelling it names compiles
	}
	for _, q := range []string{
		"value:2..2", "value:*..3", "value:1..*", "due:2026-12-25..2026-12-25", "due:*..2026-12-25",
		// One day, an instant inside it at either end: the two overlap.
		"due:2026-12-25T01:00:00Z..2026-12-25", "due:2026-12-25..2026-12-25T23:59:59Z",
	} {
		if got := qTitles(t, a, q); !slices.Equal(got, []string{"task"}) {
			t.Errorf("-q %q = %v, want [task]", q, got)
		}
	}
	// Which of a date and an offset comes first depends on the day the query
	// runs: one that is empty today is not a mistake in the query.
	for _, q := range []string{"closed:2099-01-01..-1d", "due:+1d..2001-01-01"} {
		if got := qTitles(t, a, q); len(got) != 0 {
			t.Errorf("-q %q = %v, want an empty list", q, got)
		}
	}
}

// An offset past what -q counts to was refused as "not a date", beside a hint
// to use the very spelling it was.
func TestQueryFarOffsetSaysItIsTooFar(t *testing.T) {
	a := newApp()
	for _, q := range []string{"due:<=+200000d", "updated:>=-106752d", "start:+99999999999999999999w..*"} {
		e := qErr(t, a, q)
		if e.Kind != "query-type" || strings.Contains(e.Msg, "needs a date") || !strings.Contains(e.Msg, "106751 days") {
			t.Errorf("-q %q: kind = %q, msg = %q; want query-type naming the 106751 days an offset reaches", q, e.Kind, e.Msg)
		}
	}
}
