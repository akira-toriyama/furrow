// `search`'s and `epic search`'s hits: the views whose row is a snippet, not
// a title cell — which is why a task hit does not carry the repeat tag the
// other task rows do.

package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// searchHitView is one `search` result: the task plus which field carried the
// match and a one-line snippet with the term in context (JSON/NDJSON only).
type searchHitView struct {
	taskRow
	MatchedField string `json:"matched_field"`
	Snippet      string `json:"snippet"`
}

// searchHitMatchesView is a `search --all-matches` result: the hit plus every
// match. It is a type of its own rather than an omitempty field, so matches
// is there whenever the flag is and absent whenever it is not.
type searchHitMatchesView struct {
	searchHitView
	Matches []matchView `json:"matches"`
}

// matchView is one entry of a hit's matches; headings is [] off the body and
// above a body's first heading, never null.
type matchView struct {
	Field    string   `json:"field"`
	Headings []string `json:"headings"`
	Snippet  string   `json:"snippet"`
}

func toMatchViews(ms []core.Match) []matchView {
	out := make([]matchView, len(ms))
	for i, m := range ms {
		out[i] = matchView{Field: m.Field, Headings: m.Headings, Snippet: m.Snippet}
		if out[i].Headings == nil {
			out[i].Headings = []string{}
		}
	}
	return out
}

// emitSearch renders `search` results in canonical order. --json is an array
// (empty -> [], never null), --ndjson one hit per line, human a plain table
// with the snippet — or, with all, each hit's matches. A zero-match result is
// a healthy empty result (exit 0), never a miss — the same contract as
// ls/next/revisit.
func emitSearch(hits []app.SearchHit, all bool) error {
	views := make([]searchHitView, 0, len(hits))
	rows := make([]searchRow, 0, len(hits))
	for _, h := range hits {
		views = append(views, searchHitView{taskRow: newTaskRow(h.Task), MatchedField: h.MatchedField, Snippet: h.Snippet})
		rows = append(rows, searchRow{id: h.Task.ID, title: h.Task.Title, field: h.MatchedField, snippet: h.Snippet, matches: h.Matches})
	}
	if all {
		withMatches := make([]searchHitMatchesView, len(views))
		for i := range views {
			withMatches[i] = searchHitMatchesView{searchHitView: views[i], Matches: toMatchViews(hits[i].Matches)}
		}
		emitList(withMatches, func() { printSearchMatches(rows) })
		return nil
	}
	emitList(views, func() { printSearchTable(rows) })
	return nil
}

// epicSearchHitView is one `epic search` result: the `epic ls --json` row plus
// matched_field and snippet, as searchHitView is the task plus those two.
type epicSearchHitView struct {
	epicView
	MatchedField string `json:"matched_field"`
	Snippet      string `json:"snippet"`
}

// epicSearchHitMatchesView is searchHitMatchesView for `epic search`.
type epicSearchHitMatchesView struct {
	epicSearchHitView
	Matches []matchView `json:"matches"`
}

// emitEpicSearch renders `epic search` results in `epic ls --all` order, in
// emitSearch's three shapes and with its table or, with all, its matches.
func emitEpicSearch(hits []app.EpicSearchHit, all bool) error {
	views := make([]epicSearchHitView, 0, len(hits))
	rows := make([]searchRow, 0, len(hits))
	for _, h := range hits {
		views = append(views, epicSearchHitView{epicView: toEpicView(h.Item), MatchedField: h.MatchedField, Snippet: h.Snippet})
		rows = append(rows, searchRow{id: h.Item.Epic.ID, title: h.Item.Epic.Title, field: h.MatchedField, snippet: h.Snippet, matches: h.Matches})
	}
	if all {
		withMatches := make([]epicSearchHitMatchesView, len(views))
		for i := range views {
			withMatches[i] = epicSearchHitMatchesView{epicSearchHitView: views[i], Matches: toMatchViews(hits[i].Matches)}
		}
		emitList(withMatches, func() { printSearchMatches(rows) })
		return nil
	}
	emitList(views, func() { printSearchTable(rows) })
	return nil
}

// searchRow is one hit of either search — a task's or an epic's — as the text
// views print it.
type searchRow struct {
	id, title, field, snippet string
	matches                   []core.Match
}

// printSearchMatches renders --all-matches hits: per hit its id and title on
// one line, then its matches, each run that shares a field and a heading path
// under one indented `field › ## heading › ### heading` line, every excerpt
// indented one step further.
func printSearchMatches(rows []searchRow) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "(no matches)")
		return
	}
	for _, r := range rows {
		fmt.Fprintf(out, "%s  %s\n", r.id, r.title)
		prev := ""
		for _, m := range r.matches {
			if head := strings.Join(append([]string{m.Field}, m.Headings...), " › "); head != prev {
				fmt.Fprintf(out, "  %s\n", head)
				prev = head
			}
			fmt.Fprintf(out, "    %s\n", m.Snippet)
		}
	}
}

// printSearchTable renders search hits as a plain aligned table: id, matched
// field, and the match text. For any hit outside the title, the title is shown
// before the snippet (so the id is never the only clue to which task or epic
// matched); a title hit shows the title alone. Deliberately plain (no epic
// drawing) so it greps and copies cleanly, like printTaskTable.
func printSearchTable(rows []searchRow) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "(no matches)")
		return
	}
	wID := max(len("ID"), maxWidth(column(rows, func(r searchRow) string { return r.id })))
	wField := max(len("FIELD"), maxWidth(column(rows, func(r searchRow) string { return r.field })))
	fmt.Fprintf(out, "%s  %s  %s\n", pad("ID", wID), pad("FIELD", wField), "MATCH")
	for _, r := range rows {
		match := r.snippet
		if r.field != core.FieldTitle {
			match = r.title + "  ·  " + r.snippet
		}
		fmt.Fprintf(out, "%s  %s  %s\n", pad(r.id, wID), pad(r.field, wField), match)
	}
}
