// A stored record as --json carries it: taskRow and epicRow, which every view
// of a task or an epic is built on. successorRow is the one computed object
// that holds to their rule: a key for every field, null for no value.

package cli

import (
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// taskRow is a task in --json: every key, on every row. A shard leaves out a
// field that holds nothing (`omitempty`), so that a new field changes no byte of
// the shards without it. A row must not: over rows none of which had a due, a
// query for `due` found no such key — the answer a misspelled key gets.
//
// So each field core.Task omits is declared again here without `omitempty`.
// encoding/json takes the shallower of two fields with one name, so this one
// is written and the embedded one never is. A string is a pointer because ""
// is how the struct holds "none", and none is null.
//
// A view embeds this, never core.Task: TestJSONKeysHaveOneBaseType holds that,
// and TestRowsCarryEveryShardKey that no field core.Task omits is missing here.
type taskRow struct {
	core.Task
	Value        *int        `json:"value"`
	Effort       *int        `json:"effort"`
	Epic         *string     `json:"epic"`
	Due          *time.Time  `json:"due"`
	Repeat       *string     `json:"repeat"`
	RepeatAnchor *time.Time  `json:"repeat_anchor"`
	Follows      *string     `json:"follows"`
	AssigneeRepo *string     `json:"assignee_repo"`
	Claim        *core.Claim `json:"claim"`
	Start        *time.Time  `json:"start"`
}

func newTaskRow(t core.Task) taskRow {
	return taskRow{
		Task:         t,
		Value:        t.Value,
		Effort:       t.Effort,
		Epic:         orNull(t.Epic),
		Due:          t.Due,
		Repeat:       orNull(t.Repeat),
		RepeatAnchor: t.RepeatAnchor,
		Follows:      orNull(t.Follows),
		AssigneeRepo: orNull(t.AssigneeRepo),
		Claim:        t.Claim,
		Start:        t.Start,
	}
}

// taskRows is newTaskRow over a list: [] for none, never null.
func taskRows(ts []core.Task) []taskRow {
	rows := make([]taskRow, 0, len(ts))
	for _, t := range ts {
		rows = append(rows, newTaskRow(t))
	}
	return rows
}

// epicRow is taskRow's twin for an epic.
type epicRow struct {
	core.Epic
	Anchor    *string    `json:"anchor"`
	Successor *string    `json:"successor"`
	Activated *time.Time `json:"activated"`
}

func newEpicRow(e core.Epic) epicRow {
	return epicRow{Epic: e, Anchor: orNull(e.Anchor), Successor: orNull(e.Successor), Activated: e.Activated}
}

// successorRow is `successor_resolved`, in `epic show`, `epic done`, `epic
// move` and `brief`. Its reason is null when the epic can be opened as it is,
// and its held when no slot is in the way.
type successorRow struct {
	app.ResolvedSuccessor
	Reason *string              `json:"reason"`
	Held   *map[string][]string `json:"held"`
}

func newSuccessorRow(s app.ResolvedSuccessor) successorRow {
	row := successorRow{ResolvedSuccessor: s, Reason: orNull(s.Reason)}
	if len(s.Held) > 0 {
		row.Held = &s.Held
	}
	return row
}

// rowOrNull is row over a record that may not be there: the `before` of a task
// the hot board did not hold is null.
func rowOrNull[S, R any](record *S, row func(S) R) *R {
	if record == nil {
		return nil
	}
	r := row(*record)
	return &r
}

// orNull is a string as a row carries it: null for the "" that means none.
func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
