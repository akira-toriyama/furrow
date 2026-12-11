// `search`'s and `epic search`'s hits: the views whose row is a snippet, not
// a title cell — which is why a task hit does not carry the repeat tag the
// other task rows do.

package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// searchHitView is one `search` result: the task plus which field carried the
// match and a one-line snippet with the term in context (JSON/NDJSON only).
type searchHitView struct {
	core.Task
	MatchedField string `json:"matched_field"`
	Snippet      string `json:"snippet"`
}

// emitSearch renders `search` results in canonical order. --json is an array
// (empty -> [], never null), --ndjson one hit per line, human a plain table
// with the snippet. A zero-match result is a healthy empty result (exit 0),
// never a miss — the same contract as ls/next/revisit.
func emitSearch(hits []app.SearchHit) error {
	views := make([]searchHitView, 0, len(hits))
	rows := make([]searchRow, 0, len(hits))
	for _, h := range hits {
		views = append(views, searchHitView{Task: h.Task, MatchedField: h.MatchedField, Snippet: h.Snippet})
		rows = append(rows, searchRow{id: h.Task.ID, title: h.Task.Title, field: h.MatchedField, snippet: h.Snippet})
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

// emitEpicSearch renders `epic search` results in `epic ls --all` order, in
// emitSearch's three shapes and with its table.
func emitEpicSearch(hits []app.EpicSearchHit) error {
	views := make([]epicSearchHitView, 0, len(hits))
	rows := make([]searchRow, 0, len(hits))
	for _, h := range hits {
		views = append(views, epicSearchHitView{epicView: toEpicView(h.Item), MatchedField: h.MatchedField, Snippet: h.Snippet})
		rows = append(rows, searchRow{id: h.Item.Epic.ID, title: h.Item.Epic.Title, field: h.MatchedField, snippet: h.Snippet})
	}
	emitList(views, func() { printSearchTable(rows) })
	return nil
}

// searchRow is one line of the search table — a task's or an epic's hit.
type searchRow struct {
	id, title, field, snippet string
}

// printSearchTable renders search hits as a plain aligned table: id, matched
// field, and the match text. For any hit outside the title, the title is shown
// before the snippet (so the id is never the only clue to which task or epic
// matched); a title hit shows the title alone. Deliberately plain (no box
// drawing) so it greps and copies cleanly, like printTaskTable.
func printSearchTable(rows []searchRow) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "(no matches)")
		return
	}
	wID, wField := len("ID"), len("FIELD")
	for _, r := range rows {
		if len(r.id) > wID {
			wID = len(r.id)
		}
		if len(r.field) > wField {
			wField = len(r.field)
		}
	}
	fmt.Fprintf(out, "%-*s  %-*s  %s\n", wID, "ID", wField, "FIELD", "MATCH")
	for _, r := range rows {
		match := r.snippet
		if r.field != core.FieldTitle {
			match = r.title + "  ·  " + r.snippet
		}
		fmt.Fprintf(out, "%-*s  %-*s  %s\n", wID, r.id, wField, r.field, match)
	}
}
