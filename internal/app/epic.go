package app

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The epic entity's app layer: the single mutation funnel for epics, shaped like
// repo.go. Every edit to an existing epic goes through
// mutateEpicStamping (via mutateEpic / editEpicProse) so the `updated` stamp
// and the store call live in one place.

// EpicItem is one `epic ls` row: the epic plus its derived member roll-up.
type EpicItem struct {
	Epic core.Epic
	// Repos is the epic's repos, computed from its members (core.EpicRepos):
	// --json's `repos` and `slot_repos`. The shard holds neither.
	Repos    core.EpicRepos
	Progress Progress
	Stuck    bool
	// OpenDeps are the epic's deps still open (openEpicDeps) — the unsatisfied
	// "open after" edges, resolved here so a row can say what it waits on
	// without a second read. Empty for an epic whose deps are all closed.
	OpenDeps []string
	// Waiting is what the epic waits for (EpicWait), nil unless nothing left in
	// it can move before a date still ahead.
	Waiting *EpicWait
	// Successor is EpicDetail.Successor, for the text row: --json's row holds the
	// declared id alone.
	Successor *ResolvedSuccessor
}

// EpicDetail is `epic show`: the epic, its roll-up, its members in canonical
// order (lane -> priority -> id, the same order `ls` prints), and its body —
// the prose record (goal context, why it was opened and closed) a task's `show` would
// print, folded in for the same reason: the follow-up read is the read.
type EpicDetail struct {
	Epic core.Epic
	// Repos is EpicItem.Repos.
	Repos    core.EpicRepos
	Progress Progress
	Stuck    bool
	// Open counts the members in a non-terminal lane. It tells stuck's two
	// shapes apart for the text render; no JSON view carries it.
	Open int
	// Archived is how many of Progress's members are archived tasks, which Tasks
	// does not hold (archivedMembers). For the text render, as Open is.
	Archived int
	Waiting  *EpicWait
	// Deps are the epic's dep edges resolved to id+title+state (EpicRef), so
	// `epic show` can print what this epic waits on without a second read; the
	// raw id set rides in Epic.Deps.
	Deps []EpicRef
	// OpenDeps is EpicItem.OpenDeps.
	OpenDeps []string
	// Blocks is the reverse edge: the epics that name this one in THEIR deps,
	// resolved the same way, by id. Always non-nil.
	Blocks []EpicRef
	// Successor is what the epic's declaration resolves to (nil when it
	// declares none) — the answer `epic done` will give, see
	// ResolvedSuccessor; the raw id rides in Epic.Successor.
	Successor *ResolvedSuccessor
	Tasks     []ListItem
	// Stages is each staged member's dep stage (core.DepStages): the round in
	// which it can start, counted from the deps among the staged members —
	// the ones in a lane LaneIsStaged accepts. A done or parked member has no
	// entry. It is nil when those members' own edges hold a dep cycle
	// (StageCycle) — the views then list them unstaged.
	Stages     map[string]int
	StageCycle bool
	// MissingDeps are the unfinished deps of members that name no task on the
	// board (lint: dep-missing), so a view can say so instead of calling the
	// id a task outside the epic.
	MissingDeps map[string]bool
	Body        string
}

// EpicAddOpts are the creation options for `furrow epic add`.
type EpicAddOpts struct {
	Goal   string
	Meta   map[string]string
	Labels []string
	Body   string // initial body markdown; "" seeds a heading from the title
	// Anchor is the epic's calendar day (core.AnchorLayout); "" declares none.
	// Validated like `epic set --anchor`, and with no members yet nothing can
	// move, so it is a plain field write.
	Anchor string
	// Lane is where the epic starts; "" is the board's default lane. An epic is
	// created open and not active, so the active lane and the closed ones are
	// refused (newEpicLane).
	Lane string
}

// EpicSetOpts are the edits `furrow epic set` applies. A nil pointer leaves the
// field alone; the removals of a pair land before its additions (labelDelta), so
// a key in both SetMeta and RmMeta ends with the value it was given.
type EpicSetOpts struct {
	Title *string
	// Goal sets the closing condition; a blank one is refused, since
	// ClearGoal is the one spelling that removes it. The two together are
	// refused.
	Goal      *string
	ClearGoal bool
	SetMeta   map[string]string
	RmMeta    []string
	AddLabels []string
	RmLabels  []string
	// AddDeps/RmDeps add and drop the epics this one waits on. Each resolves
	// like any epic reference; a removal that exactly names a stored edge is
	// taken verbatim first, so a dangling edge (lint's epic-dep-missing) can
	// still be dropped. An added dep must not be the epic itself, close a
	// cycle, or leave an epic (this one or another) waiting on the epic it
	// declares to open after it; one already held, and a removed one not held,
	// are no-ops.
	AddDeps []string
	RmDeps  []string
	// Anchor sets or MOVES the epic's day (core.AnchorLayout). A move — the epic
	// already had a different day — shifts every open follower's start and due by the
	// calendar-day delta in the same call (planAnchorIn), which is the one
	// write where an epic's field changes a task's; the CLI previews it until
	// --yes. ClearAnchor drops the day and wins, leaving the followers'
	// pointers in place and disclosed (AnchorPlan.Followers).
	Anchor      *string
	ClearAnchor bool
	// Successor declares the epic to open after this one closes (core.Epic
	// .Successor): any epic reference, stored as the id. The write refuses a
	// self-reference, a closed target, a cycle through the chain, a target
	// this epic already waits on (--add-dep), and a declarer in the standing
	// lane — the judgments only the write path can make before a merge lands
	// them.
	// ClearSuccessor drops the plan and is exclusive with Successor.
	Successor      *string
	ClearSuccessor bool
	// Splice puts the Successor epic INTO the chain instead of replacing what
	// followed this one: when this epic already declared another successor S,
	// the same call declares S on the new successor, so A→S becomes A→B→S
	// with no moment where S is nobody's successor. It needs Successor; on an
	// epic that declares nothing it changes nothing (EpicSetSpliced).
	Splice bool
}

// requested is the one table EpicSet's no-op refusal reads, in flag order —
// the epic twin of SetOpts.requested, and the same reason: the message that
// listed the flags by hand forgot one the next time a field was added.
func (o EpicSetOpts) requested() []optFlag {
	return []optFlag{
		{"--title", o.Title != nil},
		{"--goal", o.Goal != nil},
		{"--clear-goal", o.ClearGoal},
		{"--meta", len(o.SetMeta) > 0},
		{"--rm-meta", len(o.RmMeta) > 0},
		{"--add-label", len(o.AddLabels) > 0},
		{"--rm-label", len(o.RmLabels) > 0},
		{"--add-dep", len(o.AddDeps) > 0},
		{"--rm-dep", len(o.RmDeps) > 0},
		{"--anchor", o.Anchor != nil},
		{"--clear-anchor", o.ClearAnchor},
		{"--successor", o.Successor != nil},
		{"--clear-successor", o.ClearSuccessor},
		{"--splice", o.Splice},
	}
}

func (o EpicSetOpts) empty() bool { return !anyRequested(o.requested()) }

// EpicAdd creates an epic, in the board's default lane or in EpicAddOpts.Lane —
// never the active one: opening an epic is a separate, deliberate act (`furrow
// epic move`), so creating one can never silently change what `furrow next`
// hands out.
func (a *App) EpicAdd(title string, o EpicAddOpts) (*core.Epic, error) {
	if err := a.epicLanesWritable(""); err != nil {
		return nil, err
	}
	if err := a.checkEpicIDs(); err != nil {
		return nil, err
	}
	lane, err := a.newEpicLane(o.Lane)
	if err != nil {
		return nil, err
	}
	title = core.NormalizeTitle(title)
	if strings.TrimSpace(title) == "" {
		return nil, core.Validationf("", "epic title must not be empty")
	}
	if err := requireNonBlank("", "--label", o.Labels); err != nil {
		return nil, err
	}
	meta, err := a.metaFromFlags("", o.Meta)
	if err != nil {
		return nil, err
	}
	anchor := ""
	if o.Anchor != "" {
		day, err := core.ParseAnchor(o.Anchor)
		if err != nil {
			return nil, core.Validationf("", "--anchor %s", strings.TrimPrefix(err.Error(), "anchor "))
		}
		anchor = day.Format(core.AnchorLayout)
	}

	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	id, err := a.uniqueEpicID(epics)
	if err != nil {
		return nil, err
	}
	now := a.Clock.Now()
	e := core.Epic{
		ID: id, Title: title, Goal: core.NormalizeTitle(o.Goal),
		Labels: o.Labels, Meta: meta, Anchor: anchor,
		Created: now, Updated: now, Lane: lane,
	}

	body := o.Body
	if body == "" {
		body = "# " + title + "\n"
	}
	if err := a.makeBoard(); err != nil {
		return nil, err
	}
	// One write. Body first, then the shard: where nothing undoes a create
	// that stops between the two (an unguarded store), it leaves an orphan
	// body file (which lint reports), never a shard pointing at nothing.
	err = a.whole(func() error {
		if err := a.saveBody(id, body); err != nil {
			return err
		}
		return a.saveEpic(&e)
	})
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// EpicQueryOpts filters `epic ls`.
type EpicQueryOpts struct {
	All   bool   // include closed epics (default: open only)
	Lane  string // lane filter — the task reads' --lane semantics (comma = OR; an unknown lane is refused)
	Label string // tag filter — the task reads' -l semantics (comma = OR, exact match)
	Repo  string // owner/repo filter, already resolved
}

// Hides reports whether the open-only default is what keeps e out of the read:
// a closed epic, without All, in a lane the read does not name. NamesClosed is
// the task twin.
func (o EpicQueryOpts) Hides(e *core.Epic, lanes core.EpicLanes) bool {
	return !o.All && !e.IsOpen(lanes) && !namesLane(o.Lane, e.Lane)
}

// EpicList returns the epics matching o, in compareEpics' order.
func (a *App) EpicList(o EpicQueryOpts) ([]EpicItem, error) {
	if err := a.validateEpicLaneFilter(o.Lane); err != nil {
		return nil, err
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.epicListIn(epics, a.membersIn(idx, epics, a.Clock.Now()), o), nil
}

// epicListIn is EpicList over a snapshot the caller already holds, its Lane
// filter already validated.
func (a *App) epicListIn(epics []core.Epic, members epicMembers, o EpicQueryOpts) []EpicItem {
	stats, repos := members.stats, members.repos
	lanes := a.EpicLanes()

	out := make([]EpicItem, 0, len(epics))
	for i := range epics {
		e := epics[i]
		if o.Hides(&e, lanes) || !matchAnyLane(o.Lane, e.Lane) {
			continue
		}
		// matchAnyLabel is the task reads' -l matcher (comma = OR, exact), so an
		// epic filter can never mean something different from `ls -l` — the old
		// single-token containsFold silently dropped every value after a comma.
		if !matchAnyLabel(o.Label, e.Labels) {
			continue
		}
		// -r asks which epics BELONG to the repo, so it reads the members'
		// repos whatever their lane: an epic whose work there is all done is
		// still that repo's, and is the one waiting to be closed.
		if o.Repo != "" && !anyRepoMatch(repos[e.ID].Member, []string{o.Repo}) {
			continue
		}
		st := stats[e.ID]
		out = append(out, EpicItem{Epic: e, Repos: repos[e.ID], Progress: st.progress(), Stuck: st.stuck(&e, lanes),
			OpenDeps: openEpicDeps(&e, epics, lanes), Waiting: st.waiting(),
			Successor: successorSuggestIn(epics, e.ID, members, lanes, a.Cfg.EpicMaxActivePerRepo)})
	}
	slices.SortStableFunc(out, func(x, y EpicItem) int { return compareEpics(&x.Epic, &y.Epic, lanes) })
	return out
}

// compareEpics is the one order epics are listed in — `epic ls`, `epic search`,
// `ls --tree` and `revisit --epics`: the board's lane order, then id.
func compareEpics(x, y *core.Epic, lanes core.EpicLanes) int {
	return cmp.Or(cmp.Compare(lanes.Rank(x.Lane), lanes.Rank(y.Lane)), cmp.Compare(x.ID, y.ID))
}

// EpicShow resolves ref and returns the epic with its members. It loads the
// whole epic set (not just the one shard) so the dep edges can be resolved to
// titles+states in the same read, and the index once — the members and every
// roll-up come from that one snapshot.
func (a *App) EpicShow(ref string) (*EpicDetail, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	id, err := a.resolveEpicIn(ref, epics)
	if err != nil {
		return nil, a.epicSubjectMiss(ref, taskUse{cmd: "show"}, err)
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.epicDetailIn(idx, epics, id, true)
}

// epicDetailIn builds EpicShow's answer for an already-resolved id from the
// caller's snapshots — EpicShow's engine, and what ShowBatch calls per epic ref
// so a batch of refs is still one index read and one epic read. withBody false
// skips the body file.
func (a *App) epicDetailIn(idx *core.Index, epics []core.Epic, id string, withBody bool) (*EpicDetail, error) {
	byID := core.EpicsByID(epics)
	lanes := a.EpicLanes()
	e := byID[id]
	deps := []EpicRef{}
	for _, d := range e.Deps {
		deps = append(deps, epicRefOf(d, byID[d], lanes))
	}
	blocks := []EpicRef{}
	for i := range epics {
		if epics[i].ID != id && slices.Contains(epics[i].Deps, id) {
			blocks = append(blocks, epicRefOf(epics[i].ID, byID[epics[i].ID], lanes))
		}
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].ID < blocks[j].ID })
	doneIDs, now := a.doneSet(idx), a.Clock.Now()
	members := a.membersIn(idx, epics, now)
	repos := members.repos
	successor := successorSuggestIn(epics, id, members, lanes, a.Cfg.EpicMaxActivePerRepo)
	tasks, err := a.matchIn(idx, QueryOpts{Epic: id})
	if err != nil {
		return nil, err
	}
	body := ""
	if withBody {
		if body, err = a.Store.LoadBody(id); err != nil {
			return nil, err
		}
	}
	st := members.stats[id]
	var staged []core.Task
	var missing map[string]bool
	for i := range tasks {
		if a.LaneIsStaged(tasks[i].Lane) {
			staged = append(staged, tasks[i])
		}
		for _, d := range tasks[i].Deps {
			if !doneIDs[d] && !idx.Has(d) {
				if missing == nil {
					missing = map[string]bool{}
				}
				missing[d] = true
			}
		}
	}
	stages, acyclic := core.DepStages(staged, doneIDs)
	return &EpicDetail{
		Epic:        *e,
		Repos:       repos[id],
		Progress:    st.progress(),
		Stuck:       st.stuck(e, lanes),
		Open:        st.Open,
		Archived:    st.Archived,
		Waiting:     st.waiting(),
		Deps:        deps,
		OpenDeps:    openEpicDeps(e, epics, lanes),
		Blocks:      blocks,
		Successor:   successor,
		Tasks:       a.listItemsIn(idx, tasks, doneIDs, now),
		Stages:      stages,
		StageCycle:  !acyclic,
		MissingDeps: missing,
		Body:        body,
	}, nil
}

// LaneIsStaged reports whether members in lane are listed by dep stage: every
// lane but done and the parked (terminal) ones. A parked member may never
// run, so its place in the order says nothing about when the others start —
// a dep on it counts like a dep outside the epic.
func (a *App) LaneIsStaged(lane string) bool {
	return !a.Cfg.IsTerminal(lane) && lane != a.Cfg.DoneLane
}

// EpicSet applies the metadata edits. A no-op request is exit 2 rather than a
// silent `updated` bump — the same rule Set follows for tasks.
//
// The third result is the anchor report: nil unless --anchor/--clear-anchor
// was requested, else what the day change did to the followers (AnchorPlan).
// A MOVE writes the followers' index and then the epic, and a rename writes the
// body's heading between the two; the order, and what each failure leaves
// behind, are reasoned where the writes are made, below.
func (a *App) EpicSet(ref string, o EpicSetOpts) (*core.Epic, *core.Epic, *AnchorPlan, error) {
	before, after, plan, _, err := a.EpicSetSpliced(ref, o)
	return before, after, plan, err
}

// EpicSplice is the second epic a --splice wrote: the new successor, before and
// after it took over the declaration the edited epic held (After.Successor).
type EpicSplice struct {
	Before, After *core.Epic
}

// EpicSetSpliced is EpicSet plus the epic a --splice wrote: nil unless
// o.Splice handed the edited epic's old successor to the new one.
//
// The new successor is written BEFORE the edited epic. If the second save then
// fails, A→S and B→S both stand — two epics declaring one successor, a state
// EpicSet allows — and the same command re-run finishes the splice (B already
// leading to S is not a refusal). The other order would leave A→B with S
// declared by nobody, the broken chain --splice exists to avoid.
//
// Where the store is guarded, the saves of one set are one write (whole): a
// failure or a stop between two of them is undone, and what the order leaves
// behind is what an unguarded store still gets.
func (a *App) EpicSetSpliced(ref string, o EpicSetOpts) (before, after *core.Epic, plan *AnchorPlan, spliced *EpicSplice, err error) {
	write := func() error {
		before, after, plan, spliced, err = a.epicSetSpliced(ref, o)
		return err
	}
	// More than the epic's own shard: the followers an anchor moves, the
	// heading a rename moves, the epic a splice hands over to.
	if o.Anchor != nil || o.Title != nil || o.Splice {
		err = a.whole(write)
	} else {
		err = write()
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return before, after, plan, spliced, nil
}

func (a *App) epicSetSpliced(ref string, o EpicSetOpts) (*core.Epic, *core.Epic, *AnchorPlan, *EpicSplice, error) {
	if o.empty() {
		return nil, nil, nil, nil, core.Validationf(ref, "epic set needs at least one change (%s)", flagNames(o.requested()))
	}
	if o.Goal != nil {
		switch {
		case o.ClearGoal:
			return nil, nil, nil, nil, core.Validationf(ref, "--goal and --clear-goal say two different things about the epic's closing condition; pass one")
		case core.NormalizeTitle(*o.Goal) == "":
			return nil, nil, nil, nil, core.Validationf(ref, "--goal needs the closing condition, in one line; use --clear-goal to remove it")
		}
	}
	if o.Anchor != nil && o.ClearAnchor {
		return nil, nil, nil, nil, core.Validationf(ref, "--anchor and --clear-anchor say two different things about the epic's day; pass one")
	}
	if o.Successor != nil && o.ClearSuccessor {
		return nil, nil, nil, nil, core.Validationf(ref, "--successor and --clear-successor say two different things about what opens after this epic; pass one")
	}
	if o.Splice && o.Successor == nil {
		return nil, nil, nil, nil, core.Validationf(ref, "--splice puts the --successor epic into the chain; pass --successor with it")
	}
	for _, l := range []struct {
		flag string
		vals []string
	}{{"--add-label", o.AddLabels}, {"--rm-label", o.RmLabels}, {"--add-dep", o.AddDeps}, {"--rm-dep", o.RmDeps}} {
		if err := requireNonBlank(ref, l.flag, l.vals); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	meta, err := a.metaFromFlags(ref, o.SetMeta)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var (
		idx  *core.Index
		plan *AnchorPlan
	)
	if o.Anchor != nil || o.ClearAnchor {
		if idx, err = a.load(); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	// A successor and a dep are judged against the whole epic set (resolution,
	// the chain walk, the dep graph), which the single-shard mutate below
	// never loads.
	var epics []core.Epic
	var waiting map[string]bool // the contradictions the board already had
	successor := ""
	depEdit := len(o.AddDeps) > 0 || len(o.RmDeps) > 0
	if o.Successor != nil || depEdit {
		if epics, err = a.Store.LoadEpics(); err != nil {
			return nil, nil, nil, nil, err
		}
		waiting = core.EpicsWaitingOnSuccessor(epics, a.EpicLanes())
	}
	if o.Successor != nil {
		if successor, err = a.resolveEpicIn(*o.Successor, epics); err != nil {
			return nil, nil, nil, nil, a.epicRefMiss(*o.Successor, err)
		}
	}
	// The followers' index is written BEFORE the epic (mutateEpicStamping's
	// beforeSave): a refused index save then leaves the epic's day where it
	// was, so the same command re-run moves them. An epic save failing after
	// the followers landed is the one window left; the reverse moves are
	// applied best-effort so a re-run does not shift them twice.
	followersSaved := false
	// A rename's heading sync is the last write before the epic: after the
	// followers, so a refused follower save leaves the body's heading where
	// the title still is. The epic save failing after it is the
	// one window left, and the old body is put back best-effort — under
	// renameHeading's rule a heading left ahead of its title would read as
	// hand-written to every later rename.
	var boxID, titleWas, titleNow, bodyWas string
	headingSynced := false
	// --splice: the epic that takes over the old successor, and that successor.
	var (
		spliceInto *core.Epic
		spliceTo   string
		spliced    *EpicSplice
	)
	before, after, err := a.mutateEpicStamping(ref, taskUse{cmd: "set", flags: givenFlags(o.requested())}, false, func(e *core.Epic) error {
		boxID, titleWas = e.ID, e.Title
		handOver := e.Successor
		refs := epicFieldRefs{successor: successor, epics: epics, lanes: a.EpicLanes(), meta: meta}
		if depEdit {
			add, rm, err := a.resolveEpicDepArgs(e, o, epics)
			if err != nil {
				return err
			}
			refs.addDeps, refs.rmDeps = add, rm
		}
		if err := applyEpicFields(e, o, refs); err != nil {
			return err
		}
		if o.Splice {
			n, err := spliceTarget(e.ID, successor, handOver, epics, refs.lanes)
			if err != nil {
				return err
			}
			spliceInto, spliceTo = n, handOver
		}
		if len(refs.addDeps) > 0 {
			// The additions come last and are judged against the chain as
			// this write leaves it: the successor it declares, and the
			// hand-over a --splice is about to write onto that epic.
			if me := findEpic(epics, e.ID); me != nil {
				me.Successor = e.Successor
			}
			if spliceInto != nil {
				if n := findEpic(epics, spliceInto.ID); n != nil {
					n.Successor = spliceTo
				}
			}
			if err := addEpicDeps(e, refs.addDeps, epics, refs.lanes, waiting); err != nil {
				return err
			}
		}
		titleNow = e.Title
		p, err := a.applyEpicAnchor(idx, e, o)
		if err != nil {
			return err
		}
		plan = p
		return nil
	}, inOrder(func() error {
		if plan != nil && len(plan.Moves) > 0 {
			applyAnchorMoves(idx, plan, a.Clock.Now())
			if err := a.saveIndex(idx); err != nil {
				return err
			}
			followersSaved = true
		}
		if titleNow == titleWas {
			return nil
		}
		body, err := a.Store.LoadBody(boxID)
		if err != nil {
			return err
		}
		next, changed := renameHeading(body, titleWas, titleNow)
		if !changed {
			return nil
		}
		if err := a.saveBody(boxID, next); err != nil {
			return err
		}
		bodyWas, headingSynced = body, true
		return nil
	}, func() error {
		// Last before the epic, so a failure here undoes the two writes above
		// (the error path below) and leaves no epic changed.
		if spliceInto == nil {
			return nil
		}
		nb, na, err := a.mutateEpicLoaded(spliceInto, false, func(n *core.Epic) error {
			n.Successor = spliceTo
			return nil
		}, nil)
		if err != nil {
			return err
		}
		spliced = &EpicSplice{Before: nb, After: na}
		return nil
	}))
	if err != nil {
		if headingSynced {
			_ = a.saveBody(boxID, bodyWas)
		}
		if followersSaved {
			revertAnchorMoves(idx, plan)
			_ = a.saveIndex(idx)
		}
		return nil, nil, nil, nil, err
	}
	return before, after, plan, spliced, nil
}

// inOrder runs the steps of one beforeSave in sequence, stopping at the first
// error.
func inOrder(steps ...func() error) func() error {
	return func() error {
		for _, step := range steps {
			if err := step(); err != nil {
				return err
			}
		}
		return nil
	}
}

// spliceTarget judges a --splice on epic id: successor is the epic going into
// the chain, handOver the successor id held until now. It returns the epic to
// write (nil when there is nothing to hand over: id declared nothing, or
// already declared successor, or successor already leads to handOver).
//
// A successor that already declares something else is refused — replacing a
// declaration is what a plain --successor on that epic says. The hand-over
// itself is judged like any declaration (checkSuccessor), so a closed handOver,
// a loop, a wait and a standing epic are refused with the same words.
func spliceTarget(id, successor, handOver string, epics []core.Epic, lanes core.EpicLanes) (*core.Epic, error) {
	if handOver == "" || handOver == successor {
		return nil, nil
	}
	byID := core.EpicsByID(epics)
	n := byID[successor]
	if n == nil {
		return nil, core.NotFound(successor)
	}
	if n.Successor == handOver {
		return nil, nil
	}
	if n.Successor != "" {
		return nil, core.Validationf(id, "--splice would hand %s (this epic's successor until now) to %s, and %s already declares %s — set its plan yourself first (`furrow epic set %s --successor %s`), or drop --splice to leave %s out of the chain", handOver, successor, successor, n.Successor, successor, handOver, handOver)
	}
	if n.IsStanding(lanes) {
		return nil, core.Validationf(id, "--splice would declare %s after %s, and %s is standing — a standing epic never closes, so nothing opens after it; drop --splice", handOver, successor, successor)
	}
	if err := checkSuccessor(n, handOver, epics, lanes); err != nil {
		var fe *core.Error
		if errors.As(err, &fe) && fe.Code == core.CodeValidation {
			return nil, core.Validationf(id, "--splice would declare %s after %s, which is refused: %s", handOver, successor, fe.Msg)
		}
		return nil, err
	}
	cp := *n
	return &cp, nil
}

// renameHeading carries an epic's rename into its body: the leading H1 becomes
// `# <to>` only while it still reads `# <from>`, the line `epic add` seeds.
// Everything else is left as it stands — a heading that says something other
// than the title, a body with no leading H1, an empty one. Such a heading is
// usually hand-written (a short name over a long title is common on a real
// board); it may also be a title that a rename made before this rule left
// behind, and the two cannot be told apart, so neither is touched.
//
// This is deliberately NOT retitleHeading, which rewrites a task's leading H1
// whatever it says. A task's heading is its title's second home; an epic's body
// is a document somebody wrote, and overwriting its heading on every rename
// would cost the hand-written ones. The match is exact (no trimming), on
// LF-delimited markdown like retitleHeading.
//
// from == to changes nothing and says so: reporting a rewrite of the same
// bytes would have the caller save, and so journal, a body it did not edit.
func renameHeading(body, from, to string) (string, bool) {
	if from == to {
		return body, false
	}
	lines := strings.Split(body, "\n")
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		if ln != "# "+from {
			return body, false
		}
		lines[i] = "# " + to
		return strings.Join(lines, "\n"), true
	}
	return body, false
}

// epicFieldRefs is what EpicSet resolved before the mutate — against the whole
// epic set, which the single-shard mutate never loads — for applyEpicFields to
// apply.
type epicFieldRefs struct {
	successor string      // the resolved --successor ("" when not passed)
	epics     []core.Epic // the loaded set, only when --successor or a dep flag was passed
	addDeps   []string    // the resolved --add-dep
	rmDeps    []string    // the resolved --rm-dep
	lanes     core.EpicLanes
	meta      core.MetaValues // the --meta values, of the board's types (metaFromFlags)
}

// applyEpicFields is the field half of EpicSet's mutate: title, goal, successor,
// the dep removals, meta and labels, judged on the epic alone (plus the refs
// the caller resolved). The anchor is applyEpicAnchor's — it
// writes the followers' index too.
func applyEpicFields(e *core.Epic, o EpicSetOpts, refs epicFieldRefs) error {
	if o.Title != nil {
		t := core.NormalizeTitle(*o.Title)
		if strings.TrimSpace(t) == "" {
			return core.Validationf(e.ID, "epic title must not be empty")
		}
		e.Title = t
	}
	switch {
	case o.ClearGoal:
		e.Goal = ""
	case o.Goal != nil:
		e.Goal = core.NormalizeTitle(*o.Goal)
	}
	// The dep removals land before the successor is judged, on the set as
	// this write has left the epic so far: `--rm-dep X --successor X` is one
	// coherent write. The additions are the caller's, after the splice
	// (addEpicDeps), which makes `--successor X --add-dep X` one refusal.
	if len(refs.rmDeps) > 0 {
		me := findEpic(refs.epics, e.ID)
		kept := make([]string, 0, len(e.Deps))
		for _, d := range e.Deps {
			if !slices.Contains(refs.rmDeps, d) {
				kept = append(kept, d)
			}
		}
		e.Deps = kept
		if me != nil {
			me.Deps = slices.Clone(kept)
		}
	}
	if o.ClearSuccessor {
		e.Successor = ""
	}
	if o.Successor != nil {
		if err := checkSuccessor(e, refs.successor, refs.epics, refs.lanes); err != nil {
			return err
		}
		e.Successor = refs.successor
	}
	if len(refs.meta) > 0 || len(o.RmMeta) > 0 {
		e.Meta = applyMeta(e.Meta, refs.meta, o.RmMeta)
	}
	// labelDelta is the task-side set editor; reusing it keeps add/remove
	// semantics (and their edge cases) identical across the two entities.
	e.Labels = labelDelta(e.Labels, o.AddLabels, namedLabels(e.Labels, o.RmLabels))
	return nil
}

// resolveEpicDepArgs resolves a write's --add-dep/--rm-dep against the loaded
// set. A removal that exactly matches a stored edge is taken VERBATIM before
// ref resolution runs: dropping a dangling edge (epic-dep-missing's fix) must
// not require the dep to still exist.
func (a *App) resolveEpicDepArgs(e *core.Epic, o EpicSetOpts, epics []core.Epic) (add, rm []string, err error) {
	for _, r := range o.RmDeps {
		dep := r
		if !slices.Contains(e.Deps, dep) {
			if dep, err = a.resolveEpicIn(r, epics); err != nil {
				return nil, nil, a.epicRefMiss(r, err)
			}
		}
		rm = append(rm, dep)
	}
	for _, r := range o.AddDeps {
		dep, err := a.resolveEpicIn(r, epics)
		if err != nil {
			return nil, nil, a.epicRefMiss(r, err)
		}
		add = append(add, dep)
	}
	return add, rm, nil
}

// addEpicDeps makes e wait on each of deps (resolved ids), judged against the
// loaded set: a dep must not be the epic itself, must not close a cycle, and
// must not be the epic declared to open after this one. A CLOSED dep is legal —
// it is simply a satisfied one (filing "this epic waited on that finished work"
// is a legitimate record). One already held is a no-op.
//
// Nor may a dep leave ANOTHER open epic waiting on its own successor, a step of
// whose wait is the edge added here: that is a lint error (epic-successor-dep)
// on an epic this write does not name, and the board's pre-push lint would stop
// everyone for it. waiting is the epics already in that state before the write,
// which it did not put there.
func addEpicDeps(e *core.Epic, deps []string, epics []core.Epic, lanes core.EpicLanes, waiting map[string]bool) error {
	me := findEpic(epics, e.ID)
	for _, dep := range deps {
		if dep == e.ID {
			return core.Validationf(e.ID, "an epic cannot depend on itself")
		}
		if core.EpicDependsOn(epics, dep, e.ID) {
			return core.Validationf(e.ID, "adding dep %q would create a cycle (%s already waits on %s)", dep, dep, e.ID)
		}
		// The successor side of the same contradiction checkSuccessor refuses:
		// an epic cannot wait on the epic declared to open after it.
		if core.EpicSuccessorReaches(epics, e.ID, dep) {
			return core.Validationf(e.ID, "epic %s is declared to open after %s (`furrow epic show %s`) — an epic cannot wait on its own successor; clear the declaration (`furrow epic set %s --clear-successor`) or name another dep", dep, e.ID, e.ID, e.ID)
		}
		// And through any chain of waits, which is what lint's
		// epic-successor-dep reads: the dep itself waits on the successor.
		if s := e.Successor; s != "" && core.EpicDependsOn(epics, dep, s) {
			return core.Validationf(e.ID, "epic %s waits on %s, the epic declared to open after %s (`furrow epic show %s`) — an epic cannot wait, through any chain, on its own successor; clear the declaration (`furrow epic set %s --clear-successor`) or name another dep", dep, s, e.ID, e.ID, e.ID)
		}
		if !slices.Contains(e.Deps, dep) {
			e.Deps = append(e.Deps, dep)
		}
		if me == nil {
			continue
		}
		me.Deps = slices.Clone(e.Deps)
		now := core.EpicsWaitingOnSuccessor(epics, lanes)
		for i := range epics {
			w := &epics[i]
			if !now[w.ID] || waiting[w.ID] {
				continue
			}
			return core.Validationf(e.ID, "adding dep %s would make %s wait on %s, the epic declared to open after it: %s waits on %s — an epic cannot wait, through any chain, on its own successor; clear that declaration (`furrow epic set %s --clear-successor`), drop the dep that leads here (`%s`), or name another dep",
				dep, w.ID, w.Successor, w.ID, e.ID, w.ID, core.EpicRmDepsRemedy(epics, w.ID, e.ID))
		}
	}
	return nil
}

// applyEpicAnchor is the anchor half of EpicSet's mutate: sets or clears the
// epic's day on e and returns the plan the followers' index write will apply
// (nil when the write touches neither flag). idx is loaded only then.
func (a *App) applyEpicAnchor(idx *core.Index, e *core.Epic, o EpicSetOpts) (*AnchorPlan, error) {
	switch {
	case o.ClearAnchor:
		plan := newAnchorPlan(e.ID)
		plan.From = e.Anchor
		plan.Followers = a.anchorFollowers(idx, e.ID)
		e.Anchor = ""
		return plan, nil
	case o.Anchor != nil:
		p, err := a.planAnchorIn(idx, e, *o.Anchor)
		if err != nil {
			return nil, err
		}
		e.Anchor = p.To
		return p, nil
	}
	return nil, nil
}

// checkSuccessor is the write-time judgment on declaring `successor` after e,
// against the loaded epic set: the cases a merge could still land (lint's
// epic-successor-* rules) and the ones only this moment can refuse — a loop
// through the chain, and a declaration that contradicts the epic's own wait.
//
// Allowed on purpose: an active target (`epic done` answers for it), several
// epics that declare one successor (the first to close proposes it; a real join
// is the target's own deps), and a standing target, which can be what opens next.
func checkSuccessor(e *core.Epic, successor string, epics []core.Epic, lanes core.EpicLanes) error {
	if successor == e.ID {
		return core.Validationf(e.ID, "an epic cannot be its own successor")
	}
	if e.IsStanding(lanes) {
		return core.Validationf(e.ID, "epic %s is in %q, the standing lane, and an epic there never closes, so nothing can be declared to open after it — move it out first (`furrow epic move %s %s`)", e.ID, e.Lane, e.ID, core.ShellQuote(lanes.Default))
	}
	target := core.EpicsByID(epics)[successor]
	if target == nil {
		return core.NotFound(successor)
	}
	if !target.IsOpen(lanes) {
		return core.Validationf(e.ID, "epic %s is closed — a closed epic cannot be opened after this one; reopen it first (`furrow epic move %s %s`) or name another", successor, successor, core.ShellQuote(lanes.Default))
	}
	if core.EpicSuccessorReaches(epics, successor, e.ID) {
		return core.Validationf(e.ID, "declaring %s as the successor would close a loop: its own chain already leads back to %s", successor, e.ID)
	}
	if core.EpicDependsOn(epics, e.ID, successor) {
		return core.Validationf(e.ID, "epic %s waits on %s (`furrow epic show %s`) — an epic cannot open after one that opens after it; drop the dep that leads there (`%s`) or name another successor", e.ID, successor, e.ID, core.EpicRmDepsRemedy(epics, e.ID, successor))
	}
	return nil
}

// EpicNote appends text as a new paragraph to an EPIC's body AND stamps the
// epic's Updated — AddNote's epic twin, and deliberately the SAME operation
// rather than a second one wearing an epic's name: epic bodies live in the
// task bodies/ directory (see core.BodyPath), the placement is shared
// (notePlace), and the only thing that differs is which shard's `updated`
// moves. That is why `furrow note` routes to it (RefTargetsEpic) instead of
// growing an `epic note` verb — an epic's progress record is not a different
// kind of writing.
//
// The write ORDER matches AddNote's: the body lands inside the mutate closure,
// i.e. before the shard that stamps Updated is saved, and the two are one
// write (editEpicProse).
//
// ref resolves like every other epic reference (ResolveEpic) — so an unknown
// epic is exit 2 with candidates, not the task path's exit 1. An
// empty/whitespace-only note is exit 2, checked BEFORE resolution exactly as
// AddNote checks it before the index load.
func (a *App) EpicNote(ref, text string) (*core.Epic, *core.Epic, error) {
	before, after, _, err := a.noteEpicProse(ref, text, noteLast)
	return before, after, err
}

// EpicPrependNote is PrependNote's epic twin, exactly as EpicNote is AddNote's:
// the same placement rule on the same bodies/ file, and only the shard whose
// `updated` moves differs. `furrow note --prepend` routes here by membership.
func (a *App) EpicPrependNote(ref, text string) (*core.Epic, *core.Epic, error) {
	before, after, _, err := a.noteEpicProse(ref, text, noteFirst)
	return before, after, err
}

// EpicNoteToSection is AddNoteToSection's epic twin: the same placement on the
// same bodies/ file, the section returned for the same reason.
func (a *App) EpicNoteToSection(ref, section, text string) (*core.Epic, *core.Epic, core.Section, error) {
	return a.noteEpicProse(ref, text, noteIn(section))
}

// noteEpicProse is noteProse for an epic.
func (a *App) noteEpicProse(ref, text string, place notePlace) (before, after *core.Epic, sec core.Section, err error) {
	if text, err = normalizeNote(ref, text); err != nil {
		return nil, nil, core.Section{}, err
	}
	var repeated []string
	var wrote bool
	before, after, sec, wrote, err = a.editEpicProse(ref, nil, func(id, _, body string) (string, core.Section, error) {
		next, sec, err := place(id, body, text)
		if err == nil {
			repeated = core.RepeatedHeadings(body, next)
		}
		return next, sec, err
	})
	if err == nil && wrote {
		a.noteRepeated(nil, after.ID, repeated)
	}
	return before, after, sec, err
}

// EpicSetBody replaces an EPIC's entire body AND stamps the epic's Updated —
// SetBody's epic twin, routed to by `furrow edit --body` exactly as EpicNote is
// by `furrow note` (membership decides, never the id's prefix), and the same
// operation rather than a second one wearing an epic's name: the bodies/
// directory is shared and only the shard whose `updated` moves differs. The
// empty-replacement check runs BEFORE resolution, matching EpicNote's order.
//
// replaced is SetBody's: a body already equal to the normalized text is left
// alone and the epic keeps its clock. expectUpdated is SetBody's too: the
// epic's own `updated` is what it is compared with (staleRead).
func (a *App) EpicSetBody(ref, text string, expectUpdated *time.Time) (*core.Epic, *core.Epic, bool, error) {
	text, err := normalizeBody(ref, text)
	if err != nil {
		return nil, nil, false, err
	}
	before, after, _, replaced, err := a.editEpicProse(ref, expectUpdated, wholeBody(text))
	return before, after, replaced, err
}

// EpicSetSection is SetSection's epic twin, as EpicSetBody is SetBody's.
func (a *App) EpicSetSection(ref, section, text string, expectUpdated *time.Time) (*core.Epic, *core.Epic, core.Section, bool, error) {
	return a.editEpicProse(ref, expectUpdated, sectionBody(section, text))
}

// EpicReplaceInBody is ReplaceInBody's epic twin. The title line is held only
// while it reads the title, when `furrow epic set --title` changes both: a
// heading of the epic's own words is changed in the body and nowhere else
// (renameHeading).
func (a *App) EpicReplaceInBody(ref string, reps []core.Replacement, expectUpdated *time.Time) (*core.Epic, *core.Epic, bool, error) {
	before, after, _, replaced, err := a.editEpicProse(ref, expectUpdated, func(id, title, body string) (string, core.Section, error) {
		rename := ""
		if _, ln := core.TitleLine(body); ln == "# "+title {
			rename = "furrow epic set " + id + " --title"
		}
		next, err := core.ReplaceText(id, body, rename, reps)
		return next, core.Section{}, err
	})
	return before, after, replaced, err
}

// editEpicProse is editProse for an epic: the one write of an epic's body.
// The body is the epic's content but lives outside the shard, so the shard
// comparison structurally cannot see it: a body that is written stamps
// Updated in fn, unconditionally — the task side draws exactly the same line
// (mutateProse) — and one that edit leaves as it stands stamps nothing.
//
// The body and the shard that stamps it are one write (whole), as a task's
// are: a note is not idempotent, so a stop between the two left it for the
// re-run to write a second time.
func (a *App) editEpicProse(ref string, expectUpdated *time.Time, edit bodyEdit) (before, after *core.Epic, sec core.Section, wrote bool, err error) {
	err = a.whole(func() (err error) {
		before, after, err = a.mutateEpic(ref, func(e *core.Epic) error {
			cur, err := a.Store.LoadBody(e.ID)
			if err != nil {
				return err
			}
			next, s, err := edit(e.ID, e.Title, cur)
			if sec = s; err == nil && next == cur {
				return nil
			}
			if stale := staleRead(e.ID, e.Updated, expectUpdated); stale != nil {
				return stale
			}
			if err != nil {
				return err
			}
			if err := a.saveBody(e.ID, next); err != nil {
				return err
			}
			wrote = true
			e.Updated = a.Clock.Now()
			return nil
		})
		return err
	})
	if err != nil {
		return nil, nil, core.Section{}, false, err
	}
	return before, after, sec, wrote, nil
}

// Route is a ref of an id-keyed command read on the board: whether it belongs
// to the EPIC store rather than the task index — the one routing decision
// behind `furrow note` / `edit` / `show` taking either entity — and the index
// that was loaded to say so.
//
// MEMBERSHIP in the epic store decides, never the id's prefix, so a custom
// [ids] prefix cannot fool the routing — and a prefix guess really does
// misroute here: config accepts an
// [ids].epic_prefix that EXTENDS [ids].prefix (or, through a clamp that is a
// no-op when the colliding value is the default, one equal to it), and ids are
// prefix + random base32 — so under `prefix = "t-"` with `epic_prefix = "t-e"`,
// roughly one TASK id in 32 is shaped like an epic id. A shape test hands those
// to the epic path, and `furrow note` on an ordinary task fails.
//
// So: a ref that names a real task is a task, always; else a ref the epic store
// RESOLVES (ResolveEpic, the contract every other epic reference follows) is
// that epic; else the epic resolver's verdict decides (routeRef) — and only to
// pick whose ERROR the caller gets (a ref several epics match, or an unknown
// `e-` id, deserves the epic resolver's exit 2 + candidates, an unknown task id
// the task path's exit 1), never where a write lands.
//
// The writes of a task's body are asked of the Route (AddNote, SetBody, …),
// and the first one starts from the index the ref was read on: routed by the
// App and then written by id, a note loaded the board twice (t-r7fw). A write
// to an epic resolves the ref itself (EpicNote, EpicSetBody, …).
type Route struct {
	// Epic says the ref goes to the epic path: it resolves to an epic, or the
	// epic resolver's error is the one the caller is owed.
	Epic bool

	a   *App
	ref string
	// idx is the load the ref was read on, until a write takes it (board).
	idx *core.Index
}

// Route reads ref on the board. It returns an error only when the store cannot
// be read: an unresolvable ref is a routing answer, not a failure, which is
// what keeps the write paths' own validation order intact (an empty note is
// still exit 2 before any lookup).
func (a *App) Route(ref string) (*Route, error) {
	idx, epic, miss, err := a.routeRef(ref)
	if err != nil {
		return nil, err
	}
	return &Route{Epic: epic || miss != nil, a: a, ref: ref, idx: idx}, nil
}

// board is the index a write of the route's task starts from: the load the ref
// was read on, handed out once. A write that is refused may leave its edit in
// the index it was given, so a later write of the same Route loads the board
// again.
func (r *Route) board() (*core.Index, error) {
	if idx := r.idx; idx != nil {
		r.idx = nil
		return idx, nil
	}
	return r.a.load()
}

// RefTargetsEpic is Route's answer alone, for a caller that makes no write
// after it.
func (a *App) RefTargetsEpic(ref string) (bool, error) {
	_, epic, miss, err := a.routeRef(ref)
	return epic || miss != nil, err
}

// EpicRefMiss is the epic resolution's own verdict on a ref `show` could not
// find as a task — so a task read that was handed an epic ref fails exactly as
// `epic show` would: an ambiguous title is epic-ambiguous with the candidates
// (it used to fold into "1 of 1 ids not found", exit 1, candidates lost), an
// epic-shaped id that names no epic is epic-not-found (exit 2, as every other
// reader of the kind). nil for a ref that is a task, resolves to an epic (which
// the batch read handles itself), or reads as neither.
func (a *App) EpicRefMiss(ref string) (*core.Error, error) {
	_, _, miss, err := a.routeRef(ref)
	return miss, err
}

// routeRef is the one reading of a ref that may name either entity, shared by
// the read (`show`) and the writes (`note`, `edit`) so they cannot answer the
// same ref with different kinds. epic is true for a ref that names no task
// and resolves to one epic. miss is the epic resolver's error for a ref that
// reads as an epic and names none: several epics match it, or it is shaped
// like an epic id. A task, and a ref that reads as neither, have both zero.
// idx is the index it loaded to ask.
func (a *App) routeRef(ref string) (idx *core.Index, epic bool, miss *core.Error, err error) {
	idx, err = a.load()
	if err != nil {
		return nil, false, nil, err
	}
	if idx.Has(idx.ResolveID(ref)) {
		return idx, false, nil, nil
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, false, nil, err
	}
	if _, err = a.resolveEpicIn(ref, epics); err == nil {
		return idx, true, nil, nil
	}
	if ce := core.AsError(err); ce.Kind == core.KindEpicAmbiguous || a.isEpicIDShape(ref) {
		return idx, false, ce, nil
	}
	return idx, false, nil, nil
}

// isIDShape reports whether ref LOOKS like a task's id or an epic's, in any
// letter case: the prefix, then letters and digits. The patterns set no length,
// so the start of an id has the shape too; a ref with any other character in it
// can be neither. Like isEpicIDShape it never picks where a write lands: it only
// keeps resolveEpicIn from reading ref against the titles.
func (a *App) isIDShape(ref string) bool {
	shaped := func(prefix string, pattern *regexp.Regexp) bool {
		suffix, ok := strings.CutPrefix(strings.ToLower(ref), strings.ToLower(prefix))
		return ok && pattern.MatchString(prefix+suffix)
	}
	return shaped(a.Cfg.IDPrefix, a.Cfg.IDPattern()) || shaped(a.Cfg.EpicIDPrefix, a.Cfg.EpicIDPattern())
}

// isEpicIDShape reports whether ref LOOKS like an epic id ([ids].epic_prefix +
// base32) — "an id names its entity kind on sight" (core.Epic.ID). It is a
// guess, deliberately confined to choosing the error for a ref that resolved to
// nothing at all: see RefTargetsEpic for why it must never route a write.
func (a *App) isEpicIDShape(ref string) bool {
	if !a.Cfg.EpicIDPattern().MatchString(ref) {
		return false
	}
	if a.Cfg.IDPattern().MatchString(ref) {
		// Both shapes match — one prefix extends the other. The longer prefix is
		// the more specific claim, so it picks the error. Nothing is written on
		// this branch either way.
		return len(a.Cfg.EpicIDPrefix) > len(a.Cfg.IDPrefix)
	}
	return true
}

// EpicScope is how Next scoped (or will scope) a read — exposed so the CLI can
// explain an empty result without re-deriving the rule.
type EpicScope struct {
	// Engaged reports whether the active-epic scope applies at all. It is false
	// when the read carries an explicit -e or --all-epics (both bypass the
	// scope), and — deliberately — on a board with no epics at all: a board that
	// never declared an epic is not participating, and scoping it would make every
	// `furrow next` empty until an epic exists. Declaring the first epic is what
	// switches the discipline on (the same rule epic-no-active follows in
	// lint).
	Engaged bool
	// Active is the ids of the epics in the active lane that are using the
	// read's repo (o.Repo, else o.ScopeRepo) — every active epic for a read of
	// the whole board. Empty while Engaged means "a participating board with no
	// epic at work here": Next matches nothing but the tasks assigned to the
	// read's repo.
	Active map[string]bool
}

// admits reports whether Next may hand out a task filed under epic ("" =
// unfiled): anything when the scope is not engaged; else an active epic's task
// or an unfiled one — the last only while some epic is active, since a
// participating board with nothing active is deliberately empty. (A task
// assigned to the read's repo passes without being asked: AssignedHere.)
// Brief's due band asks the same question of each row, so a row it marks
// outside next is exactly one next leaves out.
func (s EpicScope) admits(epic string) bool {
	if !s.Engaged {
		return true
	}
	if len(s.Active) == 0 {
		return false
	}
	return epic == "" || s.Active[epic]
}

// nextScopeIn computes the active-epic scope Next applies to o, over the epics,
// and their derived repos, the caller already holds. A board-wide read
// (`--all-repos`) sees every repo's active epic — their union, not an error,
// since a cross-repo listing has no single focus to pick.
//
// A repo-scoped read takes the active epics USING the repo — the slot
// (core.EpicRepos.Slot), the same set the active lane's limit counts: as many
// as the board lets in ([epic].max_active_per_repo), or more where a task write
// or a merge went past that (lint's epic-multi-active). An active epic whose
// work in the repo is over is not the repo's focus any more.
func (a *App) nextScopeIn(epics []core.Epic, repos map[string]core.EpicRepos, o QueryOpts) EpicScope {
	if o.Epic != "" || o.AllEpics || len(epics) == 0 {
		return EpicScope{}
	}
	repo := o.Repo
	if repo == "" {
		repo = o.ScopeRepo
	}
	s := EpicScope{Engaged: true, Active: map[string]bool{}}
	lanes := a.EpicLanes()
	for i := range epics {
		e := &epics[i]
		if !e.IsActive(lanes) {
			continue
		}
		if repo != "" && !anyRepoMatch(repos[e.ID].Slot, []string{repo}) {
			continue
		}
		s.Active[e.ID] = true
	}
	return s
}

// ResolveEpic turns a user-supplied reference into an epic id, shaped like
// ResolveRepo so `-e` is as typo-safe as `-r`. It takes the first of these that
// any epic fits, each case-folded: the whole id, a prefix of the id, the whole
// title, a substring of the title. Anything ambiguous or absent is exit 2 with
// the candidates: every epic an ambiguous ref matches, or the few nearest to one
// that matches none (epicNotFound).
//
// The whole title comes before the substring, or an epic whose title is one
// common word could not be named by it: `-e inbox` was ambiguous between the
// epic `inbox` and every title that mentions an inbox. Either way of matching a
// title passes over the closed epics while an open one fits (epicsByTitle).
//
// A ref shaped like an id, a task's or an epic's, is not matched against the
// titles (isIDShape). A title may quote an id, and once the board no longer held
// that id, a command given it resolved to the epic quoting it: the second `epic
// rm <id> --yes` deleted that epic at exit 0, and `add -e <id>` filed the task
// there. The shape decides, not whether the board holds the id: the task may be
// archived, the epic removed, or the id typed in another case. The start of an id
// has the shape too, so a title word that has it (`e-mail`) does not name the
// epic by itself, and a longer part of the title does (`e-mail digest`).
//
// The id steps fold case because the title step does: a title may quote another
// epic's id, so an id typed in upper case that only the titles were read for
// resolved to the epic quoting it, and `add -e` filed the task there.
func (a *App) ResolveEpic(ref string) (string, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return "", err
	}
	id, err := a.resolveEpicIn(ref, epics)
	return id, a.epicRefMiss(ref, err)
}

// epicRefMiss completes the resolver's miss on a ref that a FLAG gave to name an
// epic (-e, --follows, --successor, --activate, an epic's --add-dep, the epic: and
// follows: of a -q), when the ref is a task's id: it says so. It names no command,
// unlike epicSubjectMiss, which has an epic command's own operand: none does what
// the flag asked. Any other err comes back as it is.
func (a *App) epicRefMiss(ref string, err error) error {
	ce := core.AsError(err)
	if ce == nil || ce.Kind != core.KindEpicNotFound {
		return err
	}
	ids, c := []string{strings.TrimSpace(ref)}, *ce
	if len(a.otherKind(ids, false)) > 0 {
		c.Msg += " (it is a task)"
		return &c
	}
	if arch, _ := a.ArchivedContains(ids); len(arch) > 0 {
		c.Msg += " (it is an archived task)"
		return &c
	}
	return err
}

func (a *App) resolveEpicIn(ref string, epics []core.Epic) (string, error) {
	if ref == "" {
		return "", core.Validationf("", "epic reference must not be empty")
	}
	var byPrefix, byWholeTitle, byTitlePart []string
	lower := strings.ToLower(ref)
	for i := range epics {
		if id := epics[i].ID; strings.HasPrefix(strings.ToLower(id), lower) {
			byPrefix = append(byPrefix, id)
		}
	}
	if !a.isIDShape(ref) {
		byWholeTitle = a.epicsByWholeTitle(ref, epics)
		byTitlePart = a.epicsByTitle(epics, func(title string) bool { return strings.Contains(strings.ToLower(title), lower) })
	}
	for _, hits := range [][]string{epicsByWholeID(ref, epics), byPrefix, byWholeTitle, byTitlePart} {
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
			continue
		default:
			return "", epicAmbiguous(ref, hits)
		}
	}
	return "", epicNotFound(ref, epics, a.EpicLanes())
}

// epicAmbiguous is the refusal of a ref that names each of hits.
func epicAmbiguous(ref string, hits []string) *core.Error {
	slices.Sort(hits)
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindEpicAmbiguous,
		Msg:        fmt.Sprintf("epic %q is ambiguous (%s)", ref, strings.Join(hits, ", ")),
		Candidates: hits,
	}
}

// epicsByWholeID is the ids ref spells whole, the one comparison every epic ref
// makes first: the id written exactly so, alone, else every id that differs from
// it only in case.
func epicsByWholeID(ref string, epics []core.Epic) []string {
	var folded []string
	for i := range epics {
		switch id := epics[i].ID; {
		case id == ref:
			return []string{id}
		case strings.EqualFold(id, ref):
			folded = append(folded, id)
		}
	}
	return folded
}

// epicsByWholeTitle is the ids of the epics ref is the whole title of.
func (a *App) epicsByWholeTitle(ref string, epics []core.Epic) []string {
	return a.epicsByTitle(epics, func(title string) bool { return strings.EqualFold(title, ref) })
}

// epicsByTitle is the ids, sorted, of the epics whose title fits: of the open
// ones, or of the closed ones when no open one fits. The closed epics stay on the
// board for good, so counting them made ever more words of a title ambiguous.
func (a *App) epicsByTitle(epics []core.Epic, fits func(title string) bool) []string {
	lanes := a.EpicLanes()
	var open, closed []string
	for i := range epics {
		switch e := &epics[i]; {
		case !fits(e.Title):
		case e.IsOpen(lanes):
			open = append(open, e.ID)
		default:
			closed = append(closed, e.ID)
		}
	}
	hits := open
	if len(hits) == 0 {
		hits = closed
	}
	slices.Sort(hits)
	return hits
}

// mutateEpic is the single write funnel: load, apply, stamp `updated` when the
// edit changed the epic's shard, save.
func (a *App) mutateEpic(ref string, fn func(*core.Epic) error) (*core.Epic, *core.Epic, error) {
	return a.mutateEpicStamping(ref, taskUse{}, false, fn, nil)
}

// mutateEpicStamping is the one epic write skeleton. u is the write, for the
// miss on a ref that is a task's id (epicSubjectMiss). beforeSave, when given,
// runs after fn and the guards and BEFORE the epic is written: the place for a
// write the epic's edit entails on another store (the followers an anchor move
// re-dates) — its refusal must leave the epic untouched, or a re-run computes
// a delta of zero against a day that already landed and the followers never
// catch up (t-r6vt).
func (a *App) mutateEpicStamping(ref string, u taskUse, alwaysStamp bool, fn func(*core.Epic) error, beforeSave func() error) (*core.Epic, *core.Epic, error) {
	e, err := a.resolveEpicRecord(ref)
	if err != nil {
		return nil, nil, a.epicSubjectMiss(ref, u, err)
	}
	if err := a.checkEpicIDs(); err != nil {
		return nil, nil, err
	}
	return a.mutateEpicLoaded(e, alwaysStamp, fn, beforeSave)
}

// mutateEpicLoaded is mutateEpicStamping on an epic the caller already holds —
// the write half, for a verb that resolved and judged the epic on its own
// snapshot (EpicMove's rules) and must write that same epic.
func (a *App) mutateEpicLoaded(e *core.Epic, alwaysStamp bool, fn func(*core.Epic) error, beforeSave func() error) (*core.Epic, *core.Epic, error) {
	// A value copy shares the epic's maps and slices with the edit fn is about
	// to make, so `before` would already show the new meta (t-r6vt): clone
	// every reference field.
	before := *e
	before.Labels = slices.Clone(e.Labels)
	before.Meta = e.Meta.Clone()
	before.Deps = slices.Clone(e.Deps)
	snap, err := core.MarshalEpic(e)
	if err != nil {
		return nil, nil, err
	}
	if err := fn(e); err != nil {
		return nil, nil, err
	}
	// Same rule as tasks (App.stampIfChanged): an epic whose edit changed nothing
	// keeps its clock, so `epic set` re-run with the values it already has is a
	// true no-op instead of a fresh shard and a fresh commit.
	if alwaysStamp {
		e.Updated = a.Clock.Now()
	} else if err := a.stampEpicIfChanged(e, snap); err != nil {
		return nil, nil, err
	}
	if beforeSave != nil {
		if err := beforeSave(); err != nil {
			return nil, nil, err
		}
	}
	if err := a.saveEpic(e); err != nil {
		return nil, nil, err
	}
	return &before, e, nil
}

// uniqueEpicID draws a fresh id and retries on the (astronomically rare) clash
// with one already in the store — the epic twin of uniqueIDExcluding, minus its
// archive/ probe: no command moves an epic between the stores (archive/epics/
// holds only what the v6 upgrade filed there), so no move can lose one.
func (a *App) uniqueEpicID(epics []core.Epic) (string, error) {
	taken := make(map[string]bool, len(epics))
	for i := range epics {
		taken[epics[i].ID] = true
	}
	for attempt := 0; attempt < 8; attempt++ {
		id, err := a.Store.NextEpicID()
		if err != nil {
			return "", err
		}
		if !taken[id] {
			return id, nil
		}
	}
	return "", core.Internalf("", "could not draw a free epic id after 8 attempts")
}
