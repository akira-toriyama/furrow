package app

import "github.com/akira-toriyama/furrow/v11/internal/core"

// TaskRef is an EDGE resolved for legibility: the referenced task's id plus its
// title and lane, so a reader (agent or human) sees what an edge points at without
// a second lookup. A dangling ref (an id naming no task — lint's dep-missing)
// resolves to the id with an empty Title and Lane, so a broken edge is still
// reported rather than vanishing.
//
// BlockedBy is the referenced task's OWN not-yet-done deps (blockedDeps — the
// same fact every ls/show row carries), always non-nil. It is what lets a
// `show` blocks row answer "what moves if I close this" without a second
// read per row: the subject is that row's last open dep exactly when BlockedBy
// is [subject] (t-wwk2 — seven drill runs retyped `show` per row for this).
// A dangling ref has no deps to report: [].
type TaskRef struct {
	ID        string
	Title     string
	Lane      string
	BlockedBy []string
}

// blocksOf is the reverse edge of id: the tasks that name it in their deps,
// each resolved like a dep (core.Dependents is the one place the relation is
// computed). Always non-nil.
func blocksOf(idx *core.Index, id string, doneIDs map[string]bool) []TaskRef {
	out := []TaskRef{}
	for _, dt := range idx.Dependents(id) {
		out = append(out, TaskRef{ID: dt.ID, Title: dt.Title, Lane: dt.Lane, BlockedBy: blockedDeps(&dt, doneIDs)})
	}
	return out
}

// unblocked is, for each of the written tasks that this process's write closed,
// the tasks that waited on it and now wait on nothing: what `show` marks
// "unblocks on this close" before the close. A dependent in a parked or closed
// lane is left out, as there. One that waited on two tasks closed together is
// under both. nil when the write unblocked none.
func (a *App) unblocked(written []*core.Task) map[string][]TaskRef {
	if a.preWrite == nil || a.postWrite == nil {
		return nil
	}
	was, done := a.doneSet(a.preWrite), a.doneSet(a.postWrite)
	var out map[string][]TaskRef
	for _, t := range written {
		if was[t.ID] || !done[t.ID] {
			continue
		}
		for _, b := range blocksOf(a.postWrite, t.ID, done) {
			if len(b.BlockedBy) > 0 || done[b.ID] || a.Cfg.IsTerminal(b.Lane) {
				continue
			}
			if out == nil {
				out = map[string][]TaskRef{}
			}
			out[t.ID] = append(out[t.ID], b)
		}
	}
	return out
}

// resolveTaskRef yields the id alone, with an empty title/lane and no
// BlockedBy, for a dangling id: the edge is still reported (faithful to the
// shard) and lint's dep-missing finding is the place that flags it as a problem.
func resolveTaskRef(idx *core.Index, id string, doneIDs map[string]bool) TaskRef {
	if t, i := idx.Find(id); i >= 0 {
		return TaskRef{ID: t.ID, Title: t.Title, Lane: t.Lane, BlockedBy: blockedDeps(t, doneIDs)}
	}
	return TaskRef{ID: id, BlockedBy: []string{}}
}
