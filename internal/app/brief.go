package app

import (
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// BriefData is the one-shot session-orient read (`furrow brief`): what to pick
// up (next, WITH bodies — the show follow-up folded in), what is in flight but
// stuck (blocked: next-lane tasks with an unsatisfied dep, which plain `next`
// deliberately hides), what deserves a fresh look (the revisit summary), and
// how many loose balls sit repo-less (drafts). It is a pure COMPOSITION of the
// existing reads' inner halves over ONE snapshot, so its answers can never
// diverge from the commands it summarizes, nor from each other.
type BriefData struct {
	// Active is the open+active epic(s) for the scope — the focus Next scopes to,
	// with the member roll-up. EpicsDeclared distinguishes the two empty cases a
	// reader must tell apart: false = the board never declared an epic (the scope
	// discipline is off, Next is board-wide), true+empty = participating board
	// with nothing active, so Next is DELIBERATELY empty until someone runs
	// `furrow epic activate`.
	Active        []EpicItem
	EpicsDeclared bool
	// Successor is the plan a closed epic left for the scope when nothing is
	// active (plannedSuccessorIn): the declared successor that can simply be
	// activated. nil when an epic is active (the plan was taken, or the human
	// chose otherwise) or when no declaration resolves to an open, inactive
	// epic with a free slot. The one line that lets a fresh session read "B
	// opens after A" off the board after A closed, since `epic done`'s
	// proposal is printed once and the closed epic leaves the default
	// `epic ls`. SuccessorPlanned is when its declarer closed.
	Successor        *ResolvedSuccessor
	SuccessorPlanned time.Time
	// Pinned is the open pinned epic(s) NOT already listed in Active — the
	// always-visible channels whose tasks lead Next regardless of the active
	// scope (v7). Board-wide like NextScope's pinned band (pinning is not
	// repo-slotted; the tasks repo-filter themselves), and deduped against
	// Active so an epic both active and pinned appears once, as the focus.
	// Only channels with an OPEN member appear: an empty standing epic is its
	// healthy state (a mandate inbox sits empty most sessions), so a fleet of
	// them would put a band of inert header lines on every brief. The rest
	// collapse to PinnedQuiet — hidden, never silently.
	Pinned []EpicItem
	// PinnedQuiet counts the open pinned epics Pinned omitted because every
	// member is closed (or none exist) — the next_total pattern: a filter must
	// keep the size of what it hid readable.
	PinnedQuiet int
	// Due is what has come DUE — overdue first, then today. It LEADS the read
	// because a date is the one thing on this board that expires: everything else
	// brief reports waits for you, a date passes without you. Deliberately not
	// epic-scoped (promised work is usually parked outside the active focus),
	// and blind to the board's automatic repo scope too (App.Due) — only an
	// explicit -r/-l narrows it. `lint`'s
	// due-overdue/due-today are its twin — this is the surface a session cannot
	// miss, that one is the check a sweep goes looking for.
	Due       DueSummary
	Next      []ShowItem
	NextTotal int // actionable count BEFORE the display cap — a cap must never hide the size of the queue
	// NextHidden is what the cap dropped, grouped per lane in [lanes].order
	// with the ids — the total alone once misled: the picks follow canonical
	// order, whose lane order puts in-progress after ready, so a board with -n
	// or more ready tasks ALWAYS drops its in-flight work off the band, and a
	// session that stopped at brief started a second task beside the one
	// already open (t-xzxm, furrow-usage-example 2026-09-15). Naming the lane
	// is what tells "3 more like these" from "your own started work is below
	// the fold"; naming the ids is what tells whether the row the due band
	// flagged is one of them — a lane-and-count note sent four drills in one
	// run back to `next` to find out (t-fsvt, furrow-usage-example 2026-09-25).
	NextHidden []HiddenLane
	// Delegated is every task delegated to the read's repo (worked here,
	// belonging to another repo) in an open lane — any lane that is not
	// terminal, BlockedTotal's set — in canonical order whatever its epic: the
	// hand-offs a session cannot lose under next's cap, a full focus or a lane
	// next does not read. A parked one is revisit's to raise, like any other. Each row names the epic it is filed under, since
	// that epic is another repo's and appears nowhere else in this read. nil
	// for a read of the whole board (no repo to be delegated to).
	Delegated []DelegatedItem
	Blocked   []ListItem
	// BlockedTotal is the same count across every OPEN lane in this scope. The
	// band above is deliberately next-lane only — a dep blocking nothing in
	// flight is not this session's problem — but a lane filter must not hide the
	// size of what it skipped (the NextTotal/PinnedQuiet rule). Terminal lanes
	// stay out: a closed or parked row's unmet dep is nobody's work to unblock.
	BlockedTotal int
	Revisit      RevisitSummary
	Drafts       int // repo-less tasks, board-wide by definition (a draft has no repo, so no scope can own it)
	// Lint is the error-count ride-along sync also prints (LintErrorCounts —
	// errors only, by code). Best-effort: a lint failure zeroes it rather than
	// failing the orientation read.
	Lint LintErrorSummary
	// OutsideNext names, per due task id, why next cannot hand that task out
	// under this read's scope (see outsideNext); a task next can reach has no
	// entry. The due band is scoped by neither the epic focus nor the automatic
	// repo scope, so a due row can be one next never lists, and the band says
	// which scope keeps it out.
	OutsideNext map[string]string
}

// DelegatedItem is one row of brief's delegated band: the list row plus the
// title of the epic the task is filed under ("" when unfiled).
type DelegatedItem struct {
	ListItem
	EpicTitle string
}

// Brief assembles BriefData under the query's scope (repo/label). nextLimit
// caps how many next picks carry a body (0 = uncapped); NextTotal always
// reports the uncapped count. staleDays feeds the revisit summary (0 disables
// the stale signal, Revisit's contract).
//
// One snapshot: the index and the epics are read ONCE and handed to each
// band's inner read (nextIn, dueIn, epicListIn, …), so every band describes
// the same board. Composed from the public reads it used to load ten times,
// and between two of those loads a task could vanish — counted in NextTotal,
// absent from the picks, with no note (a read must never narrow silently).
// On one snapshot the picks ARE the next rows.
func (a *App) Brief(o QueryOpts, nextLimit, staleDays int) (*BriefData, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	all, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}

	no := o
	no.ByAssignee = true
	no.Limit = 0
	scope := a.nextScopeIn(all, no)
	nextTasks, err := a.nextIn(idx, scope, no)
	if err != nil {
		return nil, err
	}
	total := len(nextTasks)
	var hidden []HiddenLane
	if nextLimit > 0 && len(nextTasks) > nextLimit {
		hidden = hiddenByLane(nextTasks[nextLimit:], a.Cfg.Lanes)
		nextTasks = nextTasks[:nextLimit]
	}
	ids := make([]string, 0, len(nextTasks))
	for _, t := range nextTasks {
		ids = append(ids, t.ID)
	}
	picks, _, err := a.getBatchFrom(idx, nil, a.Store.LoadBody, ids, true)
	if err != nil {
		return nil, err
	}

	// The blocked band is next's other half (in a next lane, a dep open), so
	// it reads the repo scope as next does: by who works the task.
	doneIDs := a.doneSet(idx)
	bo := o
	bo.ByAssignee = true
	bo.Limit = 0
	bo.Lane = strings.Join(a.Cfg.NextLanes, ",")
	bo.Blocked = true
	blockedTasks, err := a.matchIn(idx, bo)
	if err != nil {
		return nil, err
	}
	blocked := a.listItemsIn(idx, blockedTasks, doneIDs)

	// The same read with the lane filter widened to every open lane, so the
	// band can print what its own scope left out instead of a bare 0.
	to := o
	to.ByAssignee = true
	to.Limit = 0
	to.Lane = strings.Join(openLanes(a.Cfg.Lanes, a.Cfg.IsTerminal), ",")
	to.Blocked = true
	blockedAll, err := a.matchIn(idx, to)
	if err != nil {
		return nil, err
	}

	// The delegated band: every task in an open lane that was handed to this
	// repo, under the read's other filters. Not capped and not scoped to the focus — it is
	// where a hand-off stays visible while next is full of the plan.
	var delegated []DelegatedItem
	if o.here() != "" {
		do := o
		do.ByAssignee = true
		do.Limit = 0
		do.Lane = to.Lane
		worked, err := a.matchIn(idx, do)
		if err != nil {
			return nil, err
		}
		titles := make(map[string]string, len(all))
		for i := range all {
			titles[all[i].ID] = all[i].Title
		}
		for _, it := range a.listItemsIn(idx, worked, doneIDs) {
			if do.delegatedHere(&it.Task) {
				delegated = append(delegated, DelegatedItem{ListItem: it, EpicTitle: titles[it.Task.Epic]})
			}
		}
	}

	ro := o
	ro.Limit = 0
	sum, err := a.revisitSummaryIn(idx, all, ro, staleDays)
	if err != nil {
		return nil, err
	}

	drafts, err := a.matchIn(idx, QueryOpts{Drafts: true})
	if err != nil {
		return nil, err
	}

	// The due section under this read's scope, minus any lane filter: a promised
	// task is typically parked in `waiting` or still in an intake lane, so
	// inheriting a caller's --lane would hide precisely the rows this section exists
	// to show. The board's repo scope is dropped by dueIn itself (no AUTOMATIC
	// narrowing may hide a date — a promise does not stop expiring because this
	// session happens to sit in another repo), and the epic scope was never
	// applied here to begin with. An explicit -r/-l survives all three.
	dueOpts := o
	dueOpts.Lane = ""
	due := a.dueIn(idx, dueOpts)

	// The epic header: EpicsDeclared is board-wide (participation is a board
	// property), Active is scoped like Next's own scope (o.Repo, else the
	// board's ScopeRepo) so the line names the focus THIS session's next obeys.
	repoScope := o.Repo
	if repoScope == "" {
		repoScope = o.ScopeRepo
	}
	var active []EpicItem
	for _, it := range a.epicListIn(all, idx, EpicQueryOpts{Repo: repoScope}) {
		if it.Epic.Active {
			active = append(active, it)
		}
	}
	var successor *ResolvedSuccessor
	var planned time.Time
	if len(active) == 0 {
		successor, planned = plannedSuccessorIn(all, repoScope)
	}
	// The pinned channels, board-wide (no repo filter): a pinned epic outside
	// this repo can still lead Next when its tasks match the scope.
	var pinned []EpicItem
	quiet := 0
	for _, it := range a.epicListIn(all, idx, EpicQueryOpts{}) {
		if !it.Epic.Pinned || it.Epic.Active {
			continue
		}
		if it.Progress.Total-it.Progress.Done == 0 {
			quiet++
			continue
		}
		pinned = append(pinned, it)
	}

	// Best-effort, exactly like sync's ride-along: orientation must not fail
	// because a lint sweep hit an IO error.
	lint, err := a.lintErrorCountsIn(idx, all)
	if err != nil {
		lint = LintErrorSummary{}
	}

	outside := map[string]string{}
	for _, band := range [][]ListItem{due.Overdue, due.Today} {
		for i := range band {
			if why := outsideNext(no, scope, &band[i].Task); why != "" {
				outside[band[i].Task.ID] = why
			}
		}
	}
	return &BriefData{
		OutsideNext:      outside,
		Active:           active,
		EpicsDeclared:    len(all) > 0,
		Successor:        successor,
		SuccessorPlanned: planned,
		Pinned:           pinned,
		PinnedQuiet:      quiet,
		Due:              due,
		Next:             picks,
		NextTotal:        total,
		NextHidden:       hidden,
		Delegated:        delegated,
		Blocked:          blocked,
		BlockedTotal:     len(blockedAll),
		Revisit:          sum,
		Drafts:           len(drafts),
		Lint:             lint,
	}, nil
}

// openLanes is the configured lane order minus the terminal ones, in order.
func openLanes(lanes []string, isTerminal func(string) bool) []string {
	open := make([]string, 0, len(lanes))
	for _, l := range lanes {
		if !isTerminal(l) {
			open = append(open, l)
		}
	}
	return open
}

// HiddenLane is one lane's share of what brief's cap dropped: the lane and
// the ids that fell below the fold, in canonical order (the first id is the
// first row `next` would print past the fold). The count is len(IDs) — the
// stats window's rule that a count on this board is verifiable one id at a
// time, applied to the cap.
type HiddenLane struct {
	Lane string
	IDs  []string
}

// hiddenByLane groups the rows a cap dropped by lane, in [lanes].order then
// any unconfigured lane alphabetically (stats' laneHistogram), minus the
// lanes that lost nothing: a tally of what was hidden has no use for them.
func hiddenByLane(dropped []core.Task, lanes []string) []HiddenLane {
	byLane := map[string][]string{}
	for i := range dropped {
		byLane[dropped[i].Lane] = append(byLane[dropped[i].Lane], dropped[i].ID)
	}
	counts := make(map[string]int, len(byLane))
	for lane, ids := range byLane {
		counts[lane] = len(ids)
	}
	var out []HiddenLane
	for _, row := range laneHistogram(lanes, counts) {
		if row.Count > 0 {
			out = append(out, HiddenLane{Lane: row.Key, IDs: byLane[row.Key]})
		}
	}
	return out
}

// outsideNext says which of next's scopes keeps t out of a next read with o and
// scope, or "" when neither does (its lane or an open dep may still). The repo
// scope is named first — activating an epic would not bring that task in — as
// `assignee-repo <owner/repo>` for a task another repo's checkout works (its
// assignee repo decides, whatever its repos say), `repo <owner/repo,…>`, or
// `draft` for a task with no repo; then the epic scope, as `epic <id>`, or
// `unfiled` when no epic is active. It asks next's own predicates
// (QueryOpts.match under ByAssignee with the lane filter dropped,
// AssignedHere, EpicScope.admits), so the answer cannot drift from what next
// lists.
func outsideNext(o QueryOpts, scope EpicScope, t *core.Task) string {
	o.Lane = ""
	o.ByAssignee = true
	if !o.match(t) {
		if t.AssigneeRepo != "" {
			return "assignee-repo " + t.AssigneeRepo
		}
		if len(t.Repos) == 0 {
			return "draft"
		}
		return "repo " + strings.Join(t.Repos, ",")
	}
	if o.AssignedHere(t) {
		return ""
	}
	if !scope.admits(t.Epic) {
		if t.Epic == "" {
			return "unfiled"
		}
		return "epic " + t.Epic
	}
	return ""
}
