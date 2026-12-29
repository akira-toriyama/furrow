package app

import (
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// BriefData is the one-shot session-orient read (`furrow brief`): what to pick
// up (next, WITH bodies — the show follow-up folded in), what is in flight but
// stuck (blocked: next-lane tasks with an unsatisfied dep, which plain `next`
// deliberately hides), what deserves a fresh look (the revisit summary), and
// how many loose balls sit repo-less (drafts). It is a pure COMPOSITION of the
// existing reads' inner halves over ONE snapshot, so its answers can never
// diverge from the commands it summarizes, nor from each other.
type BriefData struct {
	// Epic is the id of the one epic the read is of (-e), "" without the flag.
	// Active then holds that epic alone, in whatever lane it is, because Next
	// reads it whatever its lane.
	Epic string
	// Active is the epic(s) in the active lane for the scope — the focus Next scopes to,
	// with the member roll-up. EpicsDeclared distinguishes the two empty cases a
	// reader must tell apart: false = the board never declared an epic (the scope
	// discipline is off, Next is board-wide), true+empty = participating board
	// with nothing active, so Next is DELIBERATELY empty until someone moves an
	// epic into the active lane.
	Active        []EpicItem
	EpicsDeclared bool
	// Unheld is what makes the first focus of a scope no open epic has work in,
	// in `next`'s words (idleAdvice), "" when there is an epic to pick.
	Unheld string
	// Successor is the plan a closed epic left for the scope when nothing is
	// active (plannedSuccessor): the declared successor that can simply be
	// activated, or, where there is none, one that is all done and waits for its
	// close (Reason, SuccessorAllDone). nil when an epic is active (the plan was
	// taken, or the human chose otherwise), when the read names its epic (-e), or
	// when no declaration resolves to an
	// open, inactive epic with a free slot. The one line that lets a fresh session read "B
	// opens after A" off the board after A closed, since `epic done`'s
	// proposal is printed once and the closed epic leaves the default
	// `epic ls`. SuccessorPlanned is when its declarer closed, the zero time
	// when it carries no stamp (core.Epic.Closed). SuccessorWork is what gives it
	// its work, in `next`'s words (planWork), where it is in no repo yet and
	// opening it alone changes nothing; "" otherwise.
	Successor        *ResolvedSuccessor
	SuccessorPlanned time.Time
	SuccessorWork    string
	// Due is what has come DUE — overdue first, then today — and, after it, what
	// is past its start date. It LEADS the read because a date is the one thing on
	// this board that expires: everything else brief reports waits for you, a date
	// passes without you. Deliberately not
	// epic-scoped (promised work is usually parked outside the active focus),
	// and blind to the board's automatic repo scope too (ReadRun.Due) — only an
	// explicit -r/-l narrows it. `lint`'s due-overdue, due-today and
	// start-passed are its twin — this is the surface a session cannot
	// miss, that one is the check a sweep goes looking for.
	Due       DueSummary
	Next      []ShowItem
	NextTotal int // actionable count BEFORE the display cap — a cap must never hide the size of the queue
	// NextHeldByStart counts the tasks Next leaves out for a start date still
	// ahead and nothing else (ReadRun.NextAndHeld's count, on this read's snapshot).
	NextHeldByStart int
	// NextHiddenByFocus, NextOutside and NextElsewhere are why Next is as short as
	// it is, where no section says it: the counts behind `next`'s own notes
	// (NextHiddenByFocus, NextOutsideLanes, NextWorkedElsewhere), on this read's
	// snapshot. The first two are counted for an empty Next alone. next's note on
	// the lanes is held to that as well; its note on the focus is not, but here
	// Active names the epics that narrowed the rows, and the count beside rows
	// would be one more line at every session start. NextOutsideStartAhead is
	// NextOutsideLanes' startAhead. The rest of next's notes have a section here: a
	// focus that is stuck, waiting or finished is on its row in Active, and the
	// cap, the drafts and the dates have their bands.
	NextHiddenByFocus     FocusHidden
	NextOutside           []LaneCount
	NextOutsideStartAhead int
	NextElsewhere         int
	// HiddenByRepo is what the repo scope keeps out of every section of a read of
	// one epic (NextHiddenByRepo).
	HiddenByRepo RepoHidden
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
	// size of what it skipped (the NextTotal rule). Terminal lanes stay out: a
	// closed or parked row's unmet dep is nobody's work to unblock.
	BlockedTotal int
	Revisit      RevisitSummary
	Drafts       int // repo-less tasks, board-wide by definition (a draft has no repo, so no scope can own it)
	// Lint is the error-count ride-along sync also prints (LintErrorCounts —
	// errors only, by code). Best-effort: a lint failure zeroes it rather than
	// failing the orientation read.
	Lint LintErrorSummary
	// OutsideNext names, per task id of the date bands, why next cannot hand that
	// task out under this read's scope (see outsideNext); a task next can reach has no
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

// Brief assembles BriefData under the query's scope (repo/label/epic; an Epic
// narrows every task band to its members, as `ls -e` does). nextLimit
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
	members := a.membersIn(idx, all, a.Clock.Now())
	repos := members.repos
	scope := a.nextScopeIn(all, repos, no)
	nextTasks, held, err := a.nextIn(idx, scope, no)
	if err != nil {
		return nil, err
	}
	total := len(nextTasks)
	elsewhere, err := a.workedElsewhereIn(idx, scope, no)
	if err != nil {
		return nil, err
	}
	byRepo, err := a.hiddenByRepoIn(idx, no)
	if err != nil {
		return nil, err
	}
	var byFocus FocusHidden
	var outsideLanes []LaneCount
	startAhead := 0
	if total == 0 {
		if byFocus, err = a.hiddenByFocusIn(idx, scope, no); err != nil {
			return nil, err
		}
		if outsideLanes, startAhead, err = a.nextOutsideLanesIn(idx, scope, no); err != nil {
			return nil, err
		}
	}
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
	doneIDs, now := a.doneSet(idx), a.Clock.Now()
	bo := o
	bo.ByAssignee = true
	bo.Limit = 0
	bo.Lane = strings.Join(a.Cfg.NextLanes, ",")
	bo.Blocked = true
	blockedTasks, err := a.matchIn(idx, bo)
	if err != nil {
		return nil, err
	}
	blocked := a.listItemsIn(idx, blockedTasks, doneIDs, now)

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
		for _, it := range a.listItemsIn(idx, worked, doneIDs, now) {
			if do.delegatedHere(&it.Task) {
				delegated = append(delegated, DelegatedItem{ListItem: it, EpicTitle: titles[it.Task.Epic]})
			}
		}
	}

	ro := o
	ro.Limit = 0
	sum, err := a.revisitSummaryIn(idx, all, members, ro, staleDays)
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
	// property), Active is the active epics that BELONG to the read's repo
	// (o.Repo, else the board's ScopeRepo; epicListIn's -r). That is wider than
	// Next's own scope, which takes the epics USING the repo: an active epic
	// whose every member is done uses none, and it is the one this header must
	// keep showing, because closing it is the session's next move.
	repoScope := o.Repo
	if repoScope == "" {
		repoScope = o.ScopeRepo
	}
	lanes := a.EpicLanes()
	var active []EpicItem
	header := EpicQueryOpts{Repo: repoScope}
	if o.Epic != "" {
		header = EpicQueryOpts{All: true}
	}
	for _, it := range a.epicListIn(all, members, header) {
		if it.Epic.ID == o.Epic || (o.Epic == "" && it.Epic.IsActive(lanes)) {
			active = append(active, it)
		}
	}
	var successor *ResolvedSuccessor
	var planned time.Time
	unheld, work := "", ""
	if len(active) == 0 && o.Epic == "" {
		idle, _ := core.IdleRepoOf(repoScope, idx.Tasks, all, repos, a.Cfg.Terminal, a.noSlotLanes(), lanes)
		if len(idle.Openable) == 0 {
			_, unheld = a.idleAdvice(idle, nil)
		}
		successor, planned = a.plannedSuccessor(all, members, repoScope)
		if successor != nil && successor.Reason == "" && successor.followsDeclarer(repos) {
			work = planWork(idle, successor.ID)
		}
	}

	// Best-effort, exactly like sync's ride-along: orientation must not fail
	// because a lint sweep hit an IO error.
	lint, err := a.lintErrorCountsIn(idx, all)
	if err != nil {
		lint = LintErrorSummary{}
	}

	outside := map[string]string{}
	for _, band := range [][]ListItem{due.Overdue, due.Today, due.StartPassed} {
		for i := range band {
			if why := outsideNext(no, scope, &band[i].Task); why != "" {
				outside[band[i].Task.ID] = why
			}
		}
	}
	return &BriefData{
		OutsideNext:      outside,
		Epic:             o.Epic,
		Active:           active,
		EpicsDeclared:    len(all) > 0,
		Unheld:           unheld,
		Successor:        successor,
		SuccessorPlanned: planned,
		SuccessorWork:    work,
		Due:              due,
		Next:             picks,
		NextTotal:        total,
		NextHeldByStart:  held,

		NextHiddenByFocus:     byFocus,
		NextOutside:           outsideLanes,
		NextOutsideStartAhead: startAhead,
		NextElsewhere:         elsewhere,
		HiddenByRepo:          byRepo,

		NextHidden:   hidden,
		Delegated:    delegated,
		Blocked:      blocked,
		BlockedTotal: len(blockedAll),
		Revisit:      sum,
		Drafts:       len(drafts),
		Lint:         lint,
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
