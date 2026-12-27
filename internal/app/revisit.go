package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// EpicRevisitItem pairs an epic with the signals it triggered. Epics are
// reported SEPARATELY from tasks rather than smuggled into RevisitItem: the two
// are different entities with different ids, and a single list whose rows were
// sometimes one and sometimes the other would force every consumer to type-switch
// before it could read a field.
type EpicRevisitItem struct {
	Epic core.Epic
	// Repos is EpicItem.Repos.
	Repos   core.EpicRepos
	Reasons []core.RevisitReason
}

// epicReasons computes the epic-level signals for an OPEN epic.
//
// An epic with NO members yields no MEMBER signal (all-done/stuck): declaring
// the epic before filling it is a legitimate first step, and nagging about it
// would teach the reader to ignore the signal. dep-done can still fire for it —
// the nudge is about opening order, and an empty epic whose turn has come is
// exactly the one you open and then fill.
//
// The member signals name a state the reader can act on, and nothing else:
// all-done is every member in the done lane, the dropped ones left out (ask for
// the close — whether the epic is active or not), stuck is an epic `next` reads
// handing out nothing (ask for a switch). An epic that is neither says nothing:
// members parked outside the done lane are not "done", and an epic waiting its
// turn is not blocked. The two were once read off "no open member" and "open
// members, none actionable" alone, so a parked epic nagged in every session with
// no move to make.
//
// all-done and stuck are mutually exclusive by construction (all-done short
// circuits), but stale is orthogonal and can accompany either — an active epic can
// be both blocked and forgotten, and that is worth saying twice. An epic in the
// STANDING lane is exempt from all-done, dep-done AND stuck — the nags that
// assume an epic is meant to finish, open, and drain: its healthy resting states
// are open 0 (a drained inbox) and open N with none actionable (deposits awaiting
// triage), and a board with a dozen standing channels would otherwise report a
// dozen permanent stucks that drown the real one. The exemption is the LANE's:
// a permanent epic moved to the active lane to be worked is read like every
// other active epic until it is moved back. dep-done is
// dep-done's epic twin and needs the EPIC set (the edges point at epics, not
// members), which is why epics rides in: it fires only for an open epic in
// neither the active nor the standing lane, not all done, with >=1 dep, every one
// of them existing and in a closed lane — never on a broken graph (a dangling dep is
// lint's epic-dep-missing) and never for an active epic (already open, nothing
// to nudge).
//
// While [epic.lanes] has a mistake, all-done and dep-done stay quiet: furrow
// then reads its default lanes, so on a board that renamed them every epic it
// ever finished reads as open and all done, and the move either signal asks for
// is refused until the table is fixed.
func (a *App) epicReasons(e *core.Epic, st epicStats, epics []core.Epic, now time.Time, staleDays int) []core.RevisitReason {
	lanes := a.EpicLanes()
	if !e.IsOpen(lanes) {
		return nil
	}
	var out []core.RevisitReason
	lanesRead := a.EpicLanesMistake() == ""

	switch {
	case st.Total+st.Dropped == 0:
		// A freshly declared epic. Nothing to say.
	case st.allDone(e, lanes):
		// Also an epic whose members were ALL dropped: work that will not be done
		// leaves it as little to do as work that was.
		//
		if lanesRead {
			out = append(out, core.RevisitReason{Code: core.RevisitEpicAllDone, Detail: allDoneDetail(e, st, lanes)})
		}
	case st.stuck(e, lanes):
		// epicStats.stuck carries every exemption (not read by next, waiting),
		// so this signal and the `stuck` flag the reads print can never
		// disagree about an epic.
		out = append(out, core.RevisitReason{Code: core.RevisitEpicStuck, Detail: st.stuckDetail()})
	}

	// A standing epic also has no "turn to open" — it is always on — so the
	// dep-done nudge below skips it too, and so does a finished one: the two
	// signals side by side asked for the close and for the opening of one epic.
	if lanesRead && !e.IsActive(lanes) && !e.IsStanding(lanes) && !st.finished() && len(e.Deps) > 0 {
		// Each dep is named with its lane: a board can have several closed
		// lanes, and what comes next depends on whether the work this epic
		// waited for was finished or dropped.
		var closed []string
		for _, d := range e.Deps {
			if dep := findEpic(epics, d); dep != nil && !dep.IsOpen(lanes) {
				closed = append(closed, dep.LaneTagged())
			}
		}
		if len(closed) == len(e.Deps) {
			out = append(out, core.RevisitReason{Code: core.RevisitEpicDepDone,
				Detail: fmt.Sprintf("all %d dep epic(s) closed (%s) — this epic's turn to open", len(e.Deps), strings.Join(closed, ", "))})
		}
	}

	// Staleness applies only to the ACTIVE epic: a parked epic is SUPPOSED to sit
	// untouched, so flagging it would make the signal meaningless. The active one
	// going quiet is exactly the failure this whole feature exists to catch.
	if e.IsActive(lanes) && staleDays > 0 && !e.Updated.IsZero() {
		if days := int(now.Sub(e.Updated).Hours() / 24); days >= staleDays {
			out = append(out, core.RevisitReason{Code: core.RevisitEpicStale,
				Detail: fmt.Sprintf("active but not updated for %d days", days)})
		}
	}

	return out
}

// allDoneDetail words the close and, for an epic in the active lane of a board
// with a standing one, the move back there: a permanent epic opened for work
// carries no mark of it, so to furrow a drained inbox and a finished epic look
// the same, and naming the close alone would have the inbox closed. An epic
// that declares a successor gets the close only — it is planned to end, and
// the standing lane refuses it (checkEntry).
//
// The members the count leaves out are named beside it, or "all 2 members done"
// would stand over a longer list. When they are ALL there is, `epic done` alone
// would file the epic as finished, so the other closed lanes are named too:
// which of them means "dropped" is the board's to say.
func allDoneDetail(e *core.Epic, st epicStats, lanes core.EpicLanes) string {
	what := fmt.Sprintf("all %d members done", st.Total)
	if st.Total == 1 {
		what = "its one member is done"
	}
	if st.Archived > 0 {
		what += " and archived" // no list of the board shows them
	}
	closing := []string{fmt.Sprintf("`furrow epic done %s`", e.ID)}
	switch {
	case st.Total == 0:
		what = fmt.Sprintf("no member done and none left to do (%d dropped)", st.Dropped)
		closing = append(closing, lanes.OtherCloses(e.ID)...)
	case st.Dropped > 0:
		what += fmt.Sprintf(" (%d more dropped)", st.Dropped)
	}
	detail := fmt.Sprintf("%s — consider closing it (%s)", what, strings.Join(closing, " or "))
	if e.IsActive(lanes) && lanes.Standing != "" && e.Successor == "" {
		detail += fmt.Sprintf(", or, if it is a permanent epic, moving it back (`furrow epic move %s %s`)", e.ID, core.ShellQuote(lanes.Standing))
	}
	return detail
}

// stuckDetail words which of stuck's two shapes the epic is in. The open shape
// also names the members only their lane holds, because moving one of those is
// what unsticks the epic; with none, every open member waits on a dep or on its
// start date and there is no such id to name.
func (s epicStats) stuckDetail() string {
	if s.Open == 0 {
		return fmt.Sprintf("no open members, and %d of %d parked rather than done", s.Total-s.Done, s.Total)
	}
	noun := "members"
	if s.Open == 1 {
		noun = "member"
	}
	detail := fmt.Sprintf("%d open %s but none actionable", s.Open, noun)
	if n, more := CapNames(len(s.laneHeld)); n > 0 {
		detail += " — only the lane holds " + strings.Join(s.laneHeld[:n], ", ") + more
	}
	return detail
}

// CapNames is the "name a few, count the rest" rule the human lines share:
// the first maxNamed of n items are named and the remainder is a count. It
// returns how many to name and the ", +N more" suffix ("" when none). The cli
// renderers and stuckDetail read it from here, so the cap is one number.
func CapNames(n int) (named int, more string) {
	const maxNamed = 3
	if n <= maxNamed {
		return n, ""
	}
	return maxNamed, fmt.Sprintf(", +%d more", n-maxNamed)
}

// RevisitEpics lists the epics with at least one signal, in EpicList's order —
// the read behind `furrow revisit --epics`, and the source of
// RevisitSummary's epic keys. Read-only.
func (a *App) RevisitEpics(o QueryOpts, staleDays int) ([]EpicRevisitItem, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.revisitEpicsIn(idx, o, staleDays)
}

// revisitEpicsIn is RevisitEpics over the caller's index snapshot — what
// RevisitSummary uses so the summary reads the board once.
func (a *App) revisitEpicsIn(idx *core.Index, o QueryOpts, staleDays int) ([]EpicRevisitItem, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	return a.revisitEpicsFrom(epics, a.membersIn(idx, epics, a.Clock.Now()), o, staleDays), nil
}

// revisitEpicsFrom is revisitEpicsIn over epics, and their members, the caller
// already holds.
func (a *App) revisitEpicsFrom(epics []core.Epic, members epicMembers, o QueryOpts, staleDays int) []EpicRevisitItem {
	if o.Epic != "" { // brief -e names its epic, whatever repo it belongs to, as brief's header does
		o.Repo, o.ScopeRepo = "", ""
	}
	now := a.Clock.Now()
	var out []EpicRevisitItem
	for i := range epics {
		e := &epics[i]
		if o.Epic != "" && e.ID != o.Epic {
			continue
		}
		// The scope asks which epics BELONG to the repo (core.EpicRepos.Member),
		// as `epic ls -r` does: epic-all-done is about an epic whose every
		// member is done, and such an epic uses no repo.
		member := members.repos[e.ID].Member
		if o.Repo != "" && !anyRepoMatch(member, []string{o.Repo}) {
			continue
		}
		if o.ScopeRepo != "" && o.Repo == "" && !anyRepoMatch(member, []string{o.ScopeRepo}) {
			continue
		}
		if rs := a.epicReasons(e, members.stats[e.ID], epics, now, staleDays); len(rs) > 0 {
			out = append(out, EpicRevisitItem{Epic: *e, Repos: members.repos[e.ID], Reasons: rs})
		}
	}
	lanes := a.EpicLanes()
	slices.SortStableFunc(out, func(x, y EpicRevisitItem) int { return compareEpics(&x.Epic, &y.Epic, lanes) })
	return out
}

// RevisitItem pairs a task with the re-evaluation signals it triggered. It is the
// read-only counterpart to an actionable `next` row: the cli layer renders it
// (attaching the reasons in --json), the agent acts on it via the setters.
type RevisitItem struct {
	Task    core.Task
	Reasons []core.RevisitReason
}

// Revisit lists the tasks that may need a fresh judgment, in canonical order.
// It is purely read-only. A task surfaces when it has at least one signal —
// no-repo, value-unset, effort-unset, stale, or dep-done. The four EPIC signals
// (epic-all-done, epic-stuck, epic-stale, epic-dep-done) are
// about an epic rather than a task and are reported separately by RevisitEpics. Terminal-lane tasks
// (done/icebox/waiting/bin) are skipped — there is nothing to re-evaluate about
// parked or finished work — except in a parked lane the board named in
// [revisit].watch_lanes, whose tasks keep the two signals that say a wait may
// be over (revisitReads, core.ParkedRevisitReasons). The query's filters restrict the result like
// List/Next, with one carve-out: a draft (repos == []) bypasses the board
// scope and any repo filter, so open drafts surface (as no-repo) regardless of
// scope. staleDays of 0 disables the stale signal (the rest still fire).
func (a *App) Revisit(o QueryOpts, staleDays int) ([]RevisitItem, error) {
	if err := a.validateRevisitLanes(o.Lane); err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	doneIDs := a.doneSet(idx)
	now := a.Clock.Now()
	// Compile -q once. It receives THIS call's staleDays (which --stale-days
	// may have overridden), so `revisit -q is:stale` and revisit's own stale
	// signal use one threshold within one call.
	qpred, err := a.queryPred(o.Query, idx, queryRead{staleDays: staleDays})
	if err != nil {
		return nil, err
	}
	env := a.revisitEnvFor(idx, now, staleDays, doneIDs)
	var out []RevisitItem
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		read, parked := a.revisitReads(t)
		if !read {
			continue
		}
		if !o.matchRevisit(t) {
			continue
		}
		reasons := env.reasons(t, parked)
		if len(reasons) == 0 {
			continue
		}
		if qpred != nil {
			ok, err := qpred(t)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		out = append(out, RevisitItem{Task: *t, Reasons: reasons})
		if o.Limit > 0 && len(out) >= o.Limit {
			break
		}
	}
	return out, nil
}

// revisitReads reports whether revisit reads t at all, and whether it reads it
// as PARKED. An open (non-terminal) task is read in full. A task in a terminal
// lane is out of sight unless the board named that lane in
// [revisit].watch_lanes — then it is watched for the wait signals only. The ONE
// eligibility test: the list, the summary `sync` and `brief` print, and lint's
// reconcile-gap (revisitBlindLanes) all draw the line here.
func (a *App) revisitReads(t *core.Task) (read, parked bool) {
	if !a.Cfg.IsTerminal(t.Lane) {
		return true, false
	}
	return a.Cfg.IsRevisitWatched(t.Lane), true
}

// revisitBlindLanes is the lanes revisitReads turns away, as the set
// core.StaleDepProblems skips: every terminal lane the board did not name in
// [revisit].watch_lanes.
func (a *App) revisitBlindLanes() map[string]bool {
	blind := make(map[string]bool, len(a.Cfg.Terminal))
	for l, on := range a.Cfg.Terminal {
		if on && !a.Cfg.IsRevisitWatched(l) {
			blind[l] = true
		}
	}
	return blind
}

// validateRevisitLanes is validateLaneFilter for `revisit --lane`. It refuses a
// lane this read turns away too, as `next --lanes` refuses a terminal one: the
// empty list at exit 0 would say that nothing in that lane is worth a look.
func (a *App) validateRevisitLanes(filter string) error {
	if err := a.validateLaneFilter(filter); err != nil {
		return err
	}
	var unread, reads []string
	blind := a.revisitBlindLanes()
	for _, l := range a.Cfg.Lanes {
		switch {
		case !blind[l]:
			reads = append(reads, l)
		case namesLane(filter, l):
			unread = append(unread, l)
		}
	}
	if len(unread) == 0 {
		return nil
	}
	named := strings.Join(unread, ",")
	err := core.Validationf("", "--lane names a lane revisit does not read (%s): it reads the open lanes, and the parked ones in [revisit].watch_lanes; list what it holds with `furrow ls --lane %s`", named, core.ShellQuote(named))
	err.Candidates = reads
	return err
}

// revisitEnv is what one revisit pass knows about the board around a task.
type revisitEnv struct {
	now       time.Time
	staleDays int
	doneIDs   map[string]bool // tasks in the done lane
	readIDs   map[string]bool // tasks revisitReads lets through; nil when no lane is watched
	dueSkip   map[string]bool // dueSkipLanes: lanes where an arriving due raises nothing
	startSkip map[string]bool // startSkipLanes: lanes where a start says nothing
}

// revisitEnvFor builds the pass's view once. readIDs is only ever consulted
// for a parked task, and none is read on a board with no watched lane — so
// that board, every board before the key existed, pays for no extra pass.
func (a *App) revisitEnvFor(idx *core.Index, now time.Time, staleDays int, doneIDs map[string]bool) revisitEnv {
	env := revisitEnv{now: now, staleDays: staleDays, doneIDs: doneIDs, dueSkip: a.dueSkipLanes(), startSkip: a.startSkipLanes()}
	if len(a.Cfg.RevisitWatchLanes) > 0 {
		env.readIDs = make(map[string]bool, len(idx.Tasks))
		for i := range idx.Tasks {
			if read, _ := a.revisitReads(&idx.Tasks[i]); read {
				env.readIDs[idx.Tasks[i].ID] = true
			}
		}
	}
	return env
}

// reasons is the signals for a task revisitReads let through: an open task's
// full set, or a parked task's two. A date only counts as the task's own clock in
// a lane where its arrival raises something (startSkip, dueSkip), and a parked
// task's dep only while revisit reads it (readIDs).
func (e revisitEnv) reasons(t *core.Task, parked bool) []core.RevisitReason {
	startHolds := t.StartAhead(e.now) && !e.startSkip[t.Lane]
	if parked {
		return core.ParkedRevisitReasons(*t, e.now, e.staleDays, e.doneIDs, e.readIDs, startHolds, !e.dueSkip[t.Lane])
	}
	return core.RevisitReasons(*t, e.now, e.staleDays, e.doneIDs, startHolds)
}

// RevisitSummary is the "silent staleness" signals the session loop must not
// miss, within a scope: task ids past the stale threshold, with the epics'
// signals beside them. Ids are in canonical order. A task's dep-done is not
// here: it holds until the task closes, so it is an answer `furrow revisit`
// gives when asked, not a nudge.
type RevisitSummary struct {
	Stale []string `json:"stale,omitempty"` // task ids not updated within staleDays, a parked epic's open members and tasks waiting for a date left out
	// The epic keys carry EPIC ids, not task ids — the entities are distinct
	// and so are their id spaces. omitempty because sync reports only the
	// signals that fired; brief prints every list (cli's briefRevisitView).
	EpicAllDone []string `json:"epic-all-done,omitempty"` // open epic ids whose members are all in the done lane
	EpicStuck   []string `json:"epic-stuck,omitempty"`    // epic ids `next` reads that hold unfinished members and hand out none
	EpicStale   []string `json:"epic-stale,omitempty"`    // ACTIVE epic ids untouched for [revisit].stale_days
	EpicDepDone []string `json:"epic-dep-done,omitempty"` // parked epic ids whose deps are all closed — their turn to open
	// StaleWaiting counts the stale tasks Stale leaves out: open members of an
	// epic waiting its turn (parkedBox). `furrow revisit` lists them, so the
	// nudge's count and that read's differ by exactly this number, and brief's
	// line says it — the two were compared and did not add up (t-fy67).
	// Not in the JSON: Stale already carries the ids the nudge is about.
	StaleWaiting int `json:"-"`
}

// Empty reports whether nothing is worth surfacing (a clean board).
func (s RevisitSummary) Empty() bool {
	return len(s.Stale) == 0 &&
		len(s.EpicAllDone) == 0 && len(s.EpicStuck) == 0 && len(s.EpicStale) == 0 &&
		len(s.EpicDepDone) == 0
}

// RevisitSummary tallies the loop-visible signals over the tasks revisit reads
// (revisitReads: the open ones, plus those in a [revisit].watch_lanes lane)
// passing o.match — dep-done and stale — plus the four epic signals
// (epic-all-done, epic-stuck, epic-stale, epic-dep-done). With a scope set
// (ScopeRepo/Repo),
// repo-less drafts are excluded — the difference from Revisit, which always
// surfaces drafts as no-repo; a board-wide o (no scope) counts them.
// staleDays <= 0 disables the stale half (matching core.RevisitReasons).
// The stale half skips a parked epic's OPEN members (parkedBox), which Revisit
// still lists: the summary is a nudge, Revisit the read that answers when
// asked. It is purely read-only; it is the "revisit" key of `furrow sync --json`.
func (a *App) RevisitSummary(o QueryOpts, staleDays int) (RevisitSummary, error) {
	idx, err := a.load()
	if err != nil {
		return RevisitSummary{}, err
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return RevisitSummary{}, err
	}
	return a.revisitSummaryIn(idx, epics, a.membersIn(idx, epics, a.Clock.Now()), o, staleDays)
}

// revisitSummaryIn is RevisitSummary over a snapshot the caller already holds.
func (a *App) revisitSummaryIn(idx *core.Index, epics []core.Epic, members epicMembers, o QueryOpts, staleDays int) (RevisitSummary, error) {
	doneIDs := a.doneSet(idx)
	now := a.Clock.Now()
	byID := core.EpicsByID(epics)
	lanes := a.EpicLanes()
	sum := RevisitSummary{}
	env := a.revisitEnvFor(idx, now, staleDays, doneIDs)
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		read, parked := a.revisitReads(t)
		if !read || !o.match(t) {
			continue
		}
		// A parked epic's members are meant to sit untouched until the epic
		// opens, the same reason epic-stale reads active epics only. Revisit
		// and is:stale still list them: core.IsStale stays the one definition.
		// That is unstarted work waiting for the epic's turn. A member in a
		// parked LANE revisit reads waits on something outside the epic, and the
		// epic's turn says nothing about it — it is counted whatever its epic is
		// doing, or the last waiting member of an epic nobody reopens is exactly
		// the task this read would lose.
		box := byID[t.Epic]
		boxWaitsItsTurn := !parked && box != nil && parkedBox(box, lanes)
		stale := false
		for _, r := range env.reasons(t, parked) {
			if r.Code == core.RevisitStale {
				stale = true
			}
		}
		switch {
		case stale && boxWaitsItsTurn:
			sum.StaleWaiting++
		case stale:
			sum.Stale = append(sum.Stale, t.ID)
		}
	}
	// The epic signals ride the same pass so `sync` reports epics and tasks from
	// one read. RevisitEpics owns the scope rules for epics (an epic's repos, not a
	// task's), so it is called rather than re-implemented here.
	eps := a.revisitEpicsFrom(epics, members, o, staleDays)
	for _, it := range eps {
		for _, r := range it.Reasons {
			switch r.Code {
			case core.RevisitEpicAllDone:
				sum.EpicAllDone = append(sum.EpicAllDone, it.Epic.ID)
			case core.RevisitEpicStuck:
				sum.EpicStuck = append(sum.EpicStuck, it.Epic.ID)
			case core.RevisitEpicStale:
				sum.EpicStale = append(sum.EpicStale, it.Epic.ID)
			case core.RevisitEpicDepDone:
				sum.EpicDepDone = append(sum.EpicDepDone, it.Epic.ID)
			}
		}
	}
	return sum, nil
}
