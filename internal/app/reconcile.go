// `furrow reconcile` — the write that answers lint's reconcile-gap when the
// re-read changed nothing.

package app

import (
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// Reconciliation is what one reconcile recorded on a task: the deps it was
// re-read against and the paragraph appended to its body.
type Reconciliation struct {
	Deps     []ReconciledDep
	Appended string
}

// ReconciledDep is one dep a reconcile names: its id and when it closed.
type ReconciledDep struct {
	ID     string    `json:"id"`
	Closed time.Time `json:"closed"`
}

// Reconcile records, on each task in ids, that it was re-read against the deps
// that closed since its last write and is unchanged: one paragraph appended to
// the body (reconcileLine) and Updated advanced, which is what closes the gap.
// It is AddNote with the sentence composed from what the board already knows —
// which dep, closed when — so no field records the re-read: the body is the
// one place that remembers it, as it is for a note written by hand.
//
// It writes ONLY against a gap. The deps come from core.StaleDeps, the rule
// lint's reconcile-gap warns by, and a task without one is refused: a command
// that stamped any task would reset the clock `stale` reads with nothing
// behind it. All-or-nothing like the other batch writes — an unknown id (exit
// 1, details.missing) or a task with no gap (exit 2, details.no_gap) writes
// nothing — with the bodies landing first, in one store write, then the index
// (moveMany's order, for moveMany's reason).
//
// The result is one Reconciliation per returned task, keyed by id.
func (a *App) Reconcile(ids []string) ([]*core.Task, map[string]Reconciliation, error) {
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	order, err := a.resolveBatch(idx, ids, "reconciled")
	if err != nil {
		return nil, nil, err
	}
	gaps := core.StaleDeps(idx, a.revisitBlindLanes(), a.doneSet(idx))
	var noGap []string
	for _, id := range order {
		if len(gaps[id]) == 0 {
			noGap = append(noGap, id)
		}
	}
	if len(noGap) > 0 {
		return nil, nil, refusedBatchErr(noGap, len(order), "no_gap", "have no dep that closed after their last update, so there is nothing to reconcile — nothing was written; `furrow lint` lists the tasks that have one (reconcile-gap), and `furrow note <id> <text>` records anything else")
	}

	now := a.Clock.Now()
	recs := make(map[string]Reconciliation, len(order))
	bodies := make(map[string]string, len(order))
	for _, id := range order {
		rec := Reconciliation{Appended: reconcileLine(now, gaps[id], a.loc())}
		for _, d := range gaps[id] {
			rec.Deps = append(rec.Deps, ReconciledDep{ID: d.ID, Closed: d.Closed})
		}
		next, err := a.appendedBody(id, rec.Appended)
		if err != nil {
			return nil, nil, err
		}
		bodies[id], recs[id] = next, rec
	}
	if err := a.saveBodies(bodies); err != nil {
		return nil, nil, err
	}
	for _, id := range order {
		t, _ := idx.Find(id)
		t.Updated = now // prose: the shard cannot see a body, so the stamp is unconditional
	}
	if err := a.saveIndex(idx); err != nil {
		return nil, nil, err
	}
	out, _ := collectBatch(idx, order, nil)
	return out, recs, nil
}

// reconcileLine is the paragraph a reconcile appends:
//
//	2026-12-18 reconcile: [[t-k3m9p]] closed 2026-12-15 — this task is unchanged.
//
// one `[[id]] closed <day>` per dep, comma-separated, in the task's Deps
// order. It opens the way the lines written by hand did (`<day> reconcile:`),
// so one search finds both. The days are the board's calendar's — a body is
// read on every machine, and the viewer's zone would date the same close
// differently on two of them.
func reconcileLine(now time.Time, deps []core.StaleDep, loc *time.Location) string {
	parts := make([]string, len(deps))
	for i, d := range deps {
		parts[i] = "[[" + d.ID + "]] closed " + d.Closed.In(loc).Format(dueDateLayout)
	}
	return now.In(loc).Format(dueDateLayout) + " reconcile: " + strings.Join(parts, ", ") + " — this task is unchanged."
}
