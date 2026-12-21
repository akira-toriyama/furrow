package app

import (
	"sort"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// StatCount is one (key, count) row of a distribution — a lane, a repo, or a
// label and how many scoped tasks carry it.
type StatCount struct {
	Key   string
	Count int
}

// Stats is the board's shape within a query scope: the total task count, how
// many are drafts (repo-less), how many carry no label, and the distribution
// across lanes, repos, and labels. Drafts spans the repo dimension (a draft has
// no repo, so no repo scope can own one — brief's rule) while still honoring the
// non-repo filters (--lane/-l/-e/-q and the date window); on a bare read it
// equals brief's Drafts. Unlabeled is counted over the tasks ByLabel is counted
// over, so it honors every filter. ByLane is in configured lane order (every
// lane, 0 included, so it is a complete histogram); ByRepo and ByLabel are the
// used vocabulary with counts, most-used first. It answers "what
// lanes/labels/repos exist and how big" before an agent guesses a --lane/-l/-r
// value.
type Stats struct {
	Total     int
	Drafts    int
	Unlabeled int
	ByLane    []StatCount
	ByRepo    []StatCount
	ByLabel   []StatCount
	// Window is the activity FLOW within --since/--until (nil without a
	// window): which scoped tasks were CREATED and which were CLOSED there,
	// ids included so every count is verifiable one `furrow show` away.
	Window *StatsWindow
}

// StatsWindow reports the board's flow inside a time window. It is the machine
// side of the session budget check (created ≤ closed − 1, the Stop hook's
// arithmetic): the close declares counts in prose, this read supplies the
// board's actuals to compare against. Created holds the ids whose `created`
// falls in [Since, Until] (same inclusive bounds as the `ls` window), Closed
// those whose `closed` does; a task created AND closed inside the window is in
// both. The scan deliberately ignores the UPDATED-window filter the same flags
// apply to the distributions — a task closed inside the window and touched
// after it must still count as closed — and it unions the archive store, so an
// archive sweep inside the window cannot deflate Closed.
type StatsWindow struct {
	Since   *time.Time
	Until   *time.Time
	Created []string
	Closed  []string
}

// Stats aggregates the tasks passing the query's scope (the same --lane/-l/-r
// semantics as List) into lane/repo/label distributions. It respects the board
// scope, so a bare `stats` describes this repo's slice; `-r ”` describes the
// whole board (the vocabulary-discovery call). A --lane naming an unknown lane fails
// fast (validateLaneFilter), symmetric with List/Search.
func (a *App) Stats(o QueryOpts) (Stats, error) {
	if err := a.validateLaneFilter(o.Lane); err != nil {
		return Stats{}, err
	}
	idx, err := a.load()
	if err != nil {
		return Stats{}, err
	}
	// Compile -q once; the distributions then describe the QUERIED slice, the
	// same AND semantics as List (`stats -q is:stale` = the stale board's
	// shape) — a snapshot read of the hot board, so a ref it cannot place is
	// refused exactly as `ls` refuses it. Only the --since/--until window
	// scans the archive too (statsWindow), and only it loads it.
	qpred, err := a.queryPred(o.Query, idx, queryRead{staleDays: a.Cfg.RevisitStaleDays})
	if err != nil {
		return Stats{}, err
	}
	laneCounts := map[string]int{}
	repoCounts := map[string]int{}
	labelCounts := map[string]int{}
	total, drafts, unlabeled := 0, 0, 0
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		// Drafts are counted through matchRevisit — o.match with ONLY the repo
		// dimension stripped (a draft has no repo, so any repo scope excludes
		// it), while --lane/-l/-e/--since/--until/-q still apply. Counting inside
		// o.match made Drafts structurally 0 on every scoped read, so the same
		// key meant "the board's repo-less count" in brief and "the empty set"
		// here; counting before the --lane/-l filters instead would silently ignore
		// them (brief gets away with that only because it has no --lane/-l).
		inScope := o.match(t)
		countsDraft := len(t.Repos) == 0 && o.matchRevisit(t)
		if !inScope && !countsDraft {
			continue
		}
		if qpred != nil {
			ok, err := qpred(t)
			if err != nil {
				return Stats{}, err
			}
			if !ok {
				continue
			}
		}
		if countsDraft {
			drafts++
		}
		if !inScope {
			continue
		}
		total++
		laneCounts[t.Lane]++
		for _, r := range t.Repos {
			repoCounts[r]++
		}
		if len(t.Labels) == 0 {
			unlabeled++
		}
		for _, l := range t.Labels {
			labelCounts[l]++
		}
	}
	s := Stats{
		Total:     total,
		Drafts:    drafts,
		Unlabeled: unlabeled,
		ByLane:    laneHistogram(a.Cfg.Lanes, laneCounts),
		ByRepo:    sortedCounts(repoCounts),
		ByLabel:   sortedCounts(labelCounts),
	}
	if o.Since != nil || o.Until != nil {
		arcIdx, arcBody, err := a.archiveSnapshot()
		if err != nil {
			return Stats{}, err
		}
		w, err := a.statsWindow(o, idx, arcIdx, arcBody)
		if err != nil {
			return Stats{}, err
		}
		s.Window = w
	}
	return s, nil
}

// statsWindow computes the created/closed flow for Stats.Window. The scope
// filters (--lane/-l/-r/-e/-q) apply, but the updated-window itself is stripped —
// membership is decided by `created`/`closed` alone (see StatsWindow). Hot
// tasks are scanned from the already-loaded index; the archive store is
// unioned when one can exist (file-backed), with the query recompiled against
// the archive's own index and body loader so `-q` terms read the right bodies.
// An id in both stores — an interrupted move, or two tasks under one id — is
// lint's duplicate-id error; the window then lists it once per store.
func (a *App) statsWindow(o QueryOpts, idx, arcIdx *core.Index, arcBody func(string) (string, error)) (*StatsWindow, error) {
	scope := o
	scope.Since, scope.Until = nil, nil

	w := &StatsWindow{Since: o.Since, Until: o.Until, Created: []string{}, Closed: []string{}}
	type stamp struct {
		id string
		at time.Time
	}
	var created, closed []stamp

	scan := func(src *core.Index, r queryRead) error {
		qpred, err := a.queryPred(scope.Query, src, r)
		if err != nil {
			return err
		}
		for i := range src.Tasks {
			t := &src.Tasks[i]
			if !scope.match(t) {
				continue
			}
			if qpred != nil {
				ok, err := qpred(t)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if inWindow(t.Created, o.Since, o.Until) {
				created = append(created, stamp{t.ID, t.Created})
			}
			if t.Closed != nil && inWindow(*t.Closed, o.Since, o.Until) {
				closed = append(closed, stamp{t.ID, *t.Closed})
			}
		}
		return nil
	}

	// The window unions the two snapshots, so each pass is compiled knowing
	// the other (queryRead.wider): a ref only the archive holds must not fail
	// the hot pass, and a live id must not fail the archive pass — either
	// pass alone would refuse what the union answers. arcIdx is nil on a
	// store that cannot have an archive (not file-backed).
	if err := scan(idx, queryRead{staleDays: a.Cfg.RevisitStaleDays, wider: arcIdx}); err != nil {
		return nil, err
	}
	if arcIdx != nil {
		if err := scan(arcIdx, queryRead{staleDays: a.Cfg.RevisitStaleDays, loadBody: arcBody, archived: true, wider: idx}); err != nil {
			return nil, err
		}
	}

	chrono := func(ss []stamp) []string {
		sort.Slice(ss, func(i, j int) bool {
			if !ss[i].at.Equal(ss[j].at) {
				return ss[i].at.Before(ss[j].at)
			}
			return ss[i].id < ss[j].id
		})
		out := make([]string, len(ss))
		for i, s := range ss {
			out[i] = s.id
		}
		return out
	}
	w.Created = chrono(created)
	w.Closed = chrono(closed)
	return w, nil
}

// inWindow reports whether ts falls inside the inclusive [since, until]
// bounds; a nil bound is unbounded on that side (matching QueryOpts.match's
// updated-window semantics, so the two windows never disagree on an edge).
func inWindow(ts time.Time, since, until *time.Time) bool {
	if since != nil && ts.Before(*since) {
		return false
	}
	if until != nil && ts.After(*until) {
		return false
	}
	return true
}

// laneHistogram emits the configured lanes in order (each with its count, 0
// included) followed by any off-vocabulary lane still present (sorted), so the
// rows are a stable, complete histogram whose counts sum to Total even if a task
// carries a lane no longer in the config.
func laneHistogram(lanes []string, counts map[string]int) []StatCount {
	out := make([]StatCount, 0, len(counts))
	seen := map[string]bool{}
	for _, lane := range lanes {
		out = append(out, StatCount{Key: lane, Count: counts[lane]})
		seen[lane] = true
	}
	extra := []string{}
	for k := range counts {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		out = append(out, StatCount{Key: k, Count: counts[k]})
	}
	return out
}

// sortedCounts turns a count map into rows ordered by count (descending) then
// key (ascending) — the used vocabulary, most-used first, deterministic on ties.
func sortedCounts(m map[string]int) []StatCount {
	out := make([]StatCount, 0, len(m))
	for k, v := range m {
		out = append(out, StatCount{Key: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}
