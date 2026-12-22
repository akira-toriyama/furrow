package app

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The epic entity's app layer: the single mutation funnel for epics, shaped like
// repo.go. Every edit to an existing epic goes through
// mutateEpicStamping (via mutateEpic / mutateEpicProse) so the `updated` stamp
// and the store call live in one place.

// EpicItem is one `epic ls` row: the epic plus its derived member roll-up.
type EpicItem struct {
	Epic     core.Epic
	Progress Progress
	Stuck    bool
	// NoneActionable is open members with none actionable, whatever the epic
	// declares (epicStats.noneActionable). Not rendered as a flag; `next`'s
	// focus note reads it.
	NoneActionable bool
	// OpenDeps are the epic's deps still open (openEpicDeps) — the unsatisfied
	// "open after" edges, resolved here so a row can say what it waits on
	// without a second read. Empty for an epic whose deps are all closed.
	OpenDeps []string
	// Waiting is the epic's "parked until" state (epicWaiting): nil unless every
	// non-terminal member is done and a parked member's due is still ahead.
	Waiting *EpicWait
}

// EpicDetail is `epic show`: the epic, its roll-up, its members in canonical
// order (lane -> priority -> id, the same order `ls` prints), and its body —
// the prose record (goal context, why it was opened and closed) a task's `show` would
// print, folded in for the same reason: the follow-up read is the read.
type EpicDetail struct {
	Epic     core.Epic
	Progress Progress
	Stuck    bool
	// Open counts the members in a non-terminal lane. It tells stuck's two
	// shapes apart for the text render; no JSON view carries it.
	Open    int
	Waiting *EpicWait
	// Deps are the epic's dep edges resolved to id+title+state (EpicRef), so
	// `epic show` can print what this epic waits on without a second read; the
	// raw id set rides in Epic.Deps.
	Deps []EpicRef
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
	Repos  []string
	Body   string // initial body markdown; "" seeds a heading from the title
	// Anchor is the epic's calendar day (core.AnchorLayout); "" declares none.
	// Validated like `epic set --anchor`, and with no members yet nothing can
	// move, so it is a plain field write.
	Anchor string
}

// EpicSetOpts are the edits `furrow epic set` applies. A nil pointer leaves the
// field alone; SetMeta/RmMeta are applied in that order so `--meta k=v --rm-meta k`
// is a delete, not an ordering puzzle.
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
	AddRepos  []string
	RmRepos   []string
	// AddDeps/RmDeps add and drop the epics this one waits on. Each resolves
	// like any epic reference; a removal that exactly names a stored edge is
	// taken verbatim first, so a dangling edge (lint's epic-dep-missing) can
	// still be dropped. An added dep must not be the epic itself, close a
	// cycle, or be the epic declared to open after this one; one already held,
	// and a removed one not held, are no-ops.
	AddDeps []string
	RmDeps  []string
	// Standing moves the epic into the board's standing lane (true) or, when
	// it is there, out of it to the default lane (false) — applyStanding has the
	// cases. A nil pointer leaves the lane alone, so `--standing=false` is an
	// explicit request, never a default.
	Standing *bool
	// Anchor sets or MOVES the epic's day (core.AnchorLayout). A move — the epic
	// already had a different day — shifts every open follower's due by the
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
// listed the flags by hand forgot --standing when v7 added it.
func (o EpicSetOpts) requested() []optFlag {
	return []optFlag{
		{"--title", o.Title != nil},
		{"--goal", o.Goal != nil},
		{"--clear-goal", o.ClearGoal},
		{"--meta", len(o.SetMeta) > 0},
		{"--rm-meta", len(o.RmMeta) > 0},
		{"--add-label", len(o.AddLabels) > 0},
		{"--rm-label", len(o.RmLabels) > 0},
		{"--add-repo", len(o.AddRepos) > 0},
		{"--rm-repo", len(o.RmRepos) > 0},
		{"--add-dep", len(o.AddDeps) > 0},
		{"--rm-dep", len(o.RmDeps) > 0},
		{"--standing", o.Standing != nil},
		{"--anchor", o.Anchor != nil},
		{"--clear-anchor", o.ClearAnchor},
		{"--successor", o.Successor != nil},
		{"--clear-successor", o.ClearSuccessor},
		{"--splice", o.Splice},
	}
}

func (o EpicSetOpts) empty() bool { return !anyRequested(o.requested()) }

// EpicAdd creates an epic in the board's default lane — never the active one:
// opening an epic is a separate, deliberate act (`furrow epic activate`), so
// creating one can never silently change what `furrow next` hands out.
func (a *App) EpicAdd(title string, o EpicAddOpts) (*core.Epic, error) {
	if err := a.epicLanesWritable(""); err != nil {
		return nil, err
	}
	title = core.NormalizeTitle(title)
	if strings.TrimSpace(title) == "" {
		return nil, core.Validationf("", "epic title must not be empty")
	}
	if err := requireNonBlank("", "--label", o.Labels); err != nil {
		return nil, err
	}
	for k := range o.Meta {
		if strings.TrimSpace(k) == "" {
			return nil, core.Validationf("", "--meta key must not be empty")
		}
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
	if err := requireNonBlank("", "-r/--repo", o.Repos); err != nil {
		return nil, err
	}
	repos, err := a.resolveEpicRepos(o.Repos)
	if err != nil {
		return nil, err
	}
	// FALLBACK to the board-scope repo when no -r was given: a repo-less epic
	// on a scoped board was invisible to the scoped `epic ls` (and to brief's
	// epic header) the moment it was made — the state a task only reaches by
	// asking for --draft. As on a task's add (placeAdd), an explicit `epic add
	// -r other/repo` names the epic's realm on purpose (a requests/cross-repo
	// epic is a normal shape), so the scope repo is not glued on top. Shed a
	// wrong fallback with `epic set --rm-repo`.
	if len(repos) == 0 && a.DefaultRepo != "" {
		repos = []string{a.DefaultRepo}
	}

	id, err := a.uniqueEpicID(epics)
	if err != nil {
		return nil, err
	}
	now := a.Clock.Now()
	e := core.Epic{
		ID: id, Title: title, Goal: strings.TrimSpace(o.Goal),
		Labels: o.Labels, Repos: repos, Meta: o.Meta, Anchor: anchor,
		Created: now, Updated: now, Lane: a.EpicLanes().Default,
	}

	body := o.Body
	if body == "" {
		body = "# " + title + "\n"
	}
	// Body first, then the shard: an interrupted create leaves at worst an orphan
	// body file (which lint reports), never a shard pointing at nothing.
	if err := a.saveBody(id, body); err != nil {
		return nil, err
	}
	if err := a.saveEpic(&e); err != nil {
		return nil, err
	}
	return &e, nil
}

// EpicQueryOpts filters `epic ls`.
type EpicQueryOpts struct {
	All   bool   // include closed epics (default: open only)
	Label string // tag filter — the task reads' -l semantics (comma = OR, exact match)
	Repo  string // owner/repo filter, already resolved
}

// EpicList returns the epics matching o, sorted by epicRank then id — the order
// attention should go in.
func (a *App) EpicList(o EpicQueryOpts) ([]EpicItem, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.epicListIn(epics, idx, o), nil
}

// epicListIn is EpicList over a snapshot the caller already holds.
func (a *App) epicListIn(epics []core.Epic, idx *core.Index, o EpicQueryOpts) []EpicItem {
	stats := a.epicMemberStats(idx, a.doneSet(idx), a.Clock.Now())
	lanes := a.EpicLanes()

	out := make([]EpicItem, 0, len(epics))
	for i := range epics {
		e := epics[i]
		if !o.All && !e.IsOpen(lanes) {
			continue
		}
		// matchAnyLabel is the task reads' -l matcher (comma = OR, exact), so an
		// epic filter can never mean something different from `ls -l` — the old
		// single-token containsFold silently dropped every value after a comma.
		if !matchAnyLabel(o.Label, e.Labels) {
			continue
		}
		if o.Repo != "" && !anyRepoMatch(e.Repos, []string{o.Repo}) {
			continue
		}
		st := stats[e.ID]
		out = append(out, EpicItem{Epic: e, Progress: st.progress(), Stuck: st.stuck(&e, lanes),
			NoneActionable: st.noneActionable(),
			OpenDeps:       openEpicDeps(&e, epics, lanes), Waiting: st.waiting()})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := epicRank(out[i].Epic, lanes), epicRank(out[j].Epic, lanes)
		if ri != rj {
			return ri < rj
		}
		return out[i].Epic.ID < out[j].Epic.ID
	})
	return out
}

// epicRank orders `epic ls`: the epics in the active lane first (the focus),
// then the other open ones, then the closed.
func epicRank(e core.Epic, lanes core.EpicLanes) int {
	switch {
	case e.IsActive(lanes):
		return 0
	case e.IsOpen(lanes):
		return 1
	default:
		return 2
	}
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
		return nil, a.epicSubjectMiss(ref, err)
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
	successor := successorSuggestIn(epics, id, lanes)
	tasks, err := a.matchIn(idx, QueryOpts{Epic: id})
	if err != nil {
		return nil, err
	}
	doneIDs := a.doneSet(idx)
	body := ""
	if withBody {
		if body, err = a.Store.LoadBody(id); err != nil {
			return nil, err
		}
	}
	st := a.epicMemberStats(idx, doneIDs, a.Clock.Now())[id]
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
		Progress:    st.progress(),
		Stuck:       st.stuck(e, lanes),
		Open:        st.Open,
		Waiting:     st.waiting(),
		Deps:        deps,
		Blocks:      blocks,
		Successor:   successor,
		Tasks:       a.listItemsIn(idx, tasks, doneIDs),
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
func (a *App) EpicSetSpliced(ref string, o EpicSetOpts) (*core.Epic, *core.Epic, *AnchorPlan, *EpicSplice, error) {
	if o.empty() {
		return nil, nil, nil, nil, core.Validationf(ref, "epic set needs at least one change (%s)", flagNames(o.requested()))
	}
	if o.Goal != nil {
		switch {
		case o.ClearGoal:
			return nil, nil, nil, nil, core.Validationf(ref, "--goal and --clear-goal say two different things about the epic's closing condition; pass one")
		case strings.TrimSpace(*o.Goal) == "":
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
	if o.Standing != nil {
		if err := a.epicLanesWritable(ref); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	for _, l := range []struct {
		flag string
		vals []string
	}{{"--add-label", o.AddLabels}, {"--rm-label", o.RmLabels}, {"--add-repo", o.AddRepos}, {"--rm-repo", o.RmRepos}, {"--add-dep", o.AddDeps}, {"--rm-dep", o.RmDeps}} {
		if err := requireNonBlank(ref, l.flag, l.vals); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	var universe []string
	if len(o.AddRepos) > 0 || len(o.RmRepos) > 0 {
		var err error
		if universe, err = a.epicRepoUniverse(); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	addRepos, err := resolveRepoArgs(o.AddRepos, "", universe)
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
	successor := ""
	depEdit := len(o.AddDeps) > 0 || len(o.RmDeps) > 0
	if o.Successor != nil || depEdit {
		if epics, err = a.Store.LoadEpics(); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if o.Successor != nil {
		if successor, err = a.resolveEpicIn(*o.Successor, epics); err != nil {
			return nil, nil, nil, nil, err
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
	before, after, err := a.mutateEpicStamping(ref, false, func(e *core.Epic) error {
		boxID, titleWas = e.ID, e.Title
		handOver := e.Successor
		refs := epicFieldRefs{successor: successor, epics: epics, universe: universe, addRepos: addRepos, lanes: a.EpicLanes()}
		if o.Standing != nil {
			refs.now = a.Clock.Now()
		}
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
			if err := addEpicDeps(e, refs.addDeps, epics); err != nil {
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
// epic set and the board's repo universe, which the single-shard mutate never
// loads — for applyEpicFields to apply.
type epicFieldRefs struct {
	successor string      // the resolved --successor ("" when not passed)
	epics     []core.Epic // the loaded set, only when --successor or a dep flag was passed
	universe  []string    // the repo universe, only when a repo flag was passed
	addRepos  []string    // the resolved --add-repo
	addDeps   []string    // the resolved --add-dep
	rmDeps    []string    // the resolved --rm-dep
	// lanes is the board's roles; now is the instant a lane move is stamped
	// with, read only when the write asks for one (--standing).
	lanes core.EpicLanes
	now   time.Time
}

// applyEpicFields is the field half of EpicSet's mutate: title, goal, standing,
// successor, the dep removals, meta, labels and repos, judged on the epic alone
// (plus the refs the caller resolved). The anchor is applyEpicAnchor's — it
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
		e.Goal = strings.TrimSpace(*o.Goal)
	}
	if o.Standing != nil {
		if err := applyStanding(e, *o.Standing, refs.lanes, refs.now); err != nil {
			return err
		}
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
	// Judged AFTER both flags landed, so `--standing --clear-successor`
	// is one coherent write and `--standing --successor` one refusal — and
	// only when one of them was passed: a shard a merge left in this state
	// is lint's (epic-successor-standing), not every later edit's.
	if (o.Standing != nil || o.Successor != nil) && e.IsStanding(refs.lanes) && e.Successor != "" {
		return core.Validationf(e.ID, "epic %s is standing — a standing epic never closes, so nothing can be declared to open after it; clear the declaration (`--clear-successor`) or move the epic out of the standing lane (`--standing=false`)", e.ID)
	}
	if len(o.SetMeta) > 0 && e.Meta == nil {
		e.Meta = map[string]string{}
	}
	for k, v := range o.SetMeta {
		if strings.TrimSpace(k) == "" {
			return core.Validationf(e.ID, "--meta key must not be empty")
		}
		e.Meta[k] = v
	}
	for _, k := range o.RmMeta {
		delete(e.Meta, k)
	}
	// A removal resolves like an addition (the task side's --rm-repo resolves
	// both; this one took --rm-repo raw, so `--rm-repo widget` shed nothing
	// and `--rm-repo nope` said nothing, exit 0 — t-8sgn), against the
	// board's universe PLUS the epic's own repos: the repo being shed may be
	// one no task carries — a cross-repo epic's extra, or the wrong scope
	// fallback CLAUDE.md sends here to shed — and the board universe alone
	// would call its short name unknown.
	rmRepos, err := resolveRepoArgs(o.RmRepos, e.ID, sortedUnion(refs.universe, e.Repos))
	if err != nil {
		return err
	}
	// labelDelta is the task-side set editor; reusing it keeps add/remove
	// semantics (and their edge cases) identical across the two entities.
	e.Labels = labelDelta(e.Labels, o.AddLabels, o.RmLabels)
	e.Repos = labelDelta(e.Repos, refs.addRepos, rmRepos)
	return nil
}

// applyStanding is `epic set --standing[=false]` as the lane move it is in v14.
// --standing puts the epic in the board's standing lane, from the active lane
// too (how a permanent epic that was being worked goes back); on a board with
// no such lane, and on a closed epic — which a lane move would reopen, a
// deliberate act of its own — it is refused. --standing=false moves an epic
// that is in the standing lane to the default lane, and leaves any other
// where it is: it was not standing.
func applyStanding(e *core.Epic, on bool, lanes core.EpicLanes, at time.Time) error {
	switch {
	case !on:
		if e.IsStanding(lanes) {
			e.EnterLane(lanes, lanes.Default, at)
		}
	case lanes.Standing == "":
		return core.Validationf(e.ID, "this board has no standing lane ([epic.lanes].standing is empty), so --standing has no lane to move %s to — name one first (`furrow config set epic.lanes.standing <lane>`)", e.ID)
	case !e.IsOpen(lanes):
		return core.Validationf(e.ID, "epic %s is closed — run `furrow epic reopen %s` first", e.ID, e.ID)
	default:
		e.EnterLane(lanes, lanes.Standing, at)
	}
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
				return nil, nil, err
			}
		}
		rm = append(rm, dep)
	}
	for _, r := range o.AddDeps {
		dep, err := a.resolveEpicIn(r, epics)
		if err != nil {
			return nil, nil, err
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
func addEpicDeps(e *core.Epic, deps []string, epics []core.Epic) error {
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
func checkSuccessor(e *core.Epic, successor string, epics []core.Epic, lanes core.EpicLanes) error {
	if successor == e.ID {
		return core.Validationf(e.ID, "an epic cannot be its own successor")
	}
	target := core.EpicsByID(epics)[successor]
	if target == nil {
		return core.NotFound(successor)
	}
	if !target.IsOpen(lanes) {
		return core.Validationf(e.ID, "epic %s is closed — a closed epic cannot be opened after this one; reopen it first (`furrow epic reopen %s`) or name another", successor, successor)
	}
	if core.EpicSuccessorReaches(epics, successor, e.ID) {
		return core.Validationf(e.ID, "declaring %s as the successor would close a loop: its own chain already leads back to %s", successor, e.ID)
	}
	if core.EpicDependsOn(epics, e.ID, successor) {
		return core.Validationf(e.ID, "epic %s waits on %s (`furrow epic show %s`) — an epic cannot open after one that opens after it; drop the dep that leads there (`%s`) or name another successor", e.ID, successor, e.ID, core.EpicRmDepsRemedy(epics, e.ID, successor))
	}
	return nil
}

// EpicActivate opens an epic for work: it moves it into the board's active
// lane. This is where the per-repo single-active invariant is enforced.
//
// The constraint is per REPO, not per board: reads are repo-scoped by default, so
// a board-wide limit would force a deactivate/activate every time you changed
// repo — friction that outweighs what it buys. An epic naming several repos
// consumes a slot in EVERY one of them, because a cross-repo epic really is "the
// current core" on both sides; the check stays a count per repo.
//
// A repo-LESS epic cannot be activated at all: with no repo to consume, it would
// slip past the per-repo count, and you could hold arbitrarily many "current"
// epics at once.
//
// furrow does NOT police WHO calls this — a CLI has no caller identity, and a
// prohibition would get in the way the one time the switch is legitimate. It
// RECORDS instead: the epic's Activated takes the instant (and its body a line
// with the reason), and `furrow sync` surfaces the session's switches. The risk worth catching is not "the agent
// switched on purpose" but "the agent read an instruction AS a switch", and a
// record makes that visible in the same session rather than weeks later.
//
// openDeps names the target's deps still open (openEpicDeps) — the "this epic
// was meant to open after those" edges being crossed. Deliberately a WARNING
// payload, never a gate: the dep is information (see Epic.Deps), the ordering
// is advice, and the day it must be crossed the tool must not stand in the
// way. The CLI prints it to stderr and puts it in the --json envelope; lint's
// epic-dep-open keeps the state visible afterwards.
func (a *App) EpicActivate(ref, reason string) (before, after *core.Epic, openDeps []string, err error) {
	if err := a.epicLanesWritable(ref); err != nil {
		return nil, nil, nil, err
	}
	// One read of the epics: the ref resolves, the slot check judges, and the
	// write lands on the same snapshot (three loads used to put the judgment
	// and the write on different ones).
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, nil, nil, err
	}
	id, err := a.resolveEpicIn(ref, epics)
	if err != nil {
		return nil, nil, nil, a.epicSubjectMiss(ref, err)
	}
	target := findEpic(epics, id)
	if target == nil {
		return nil, nil, nil, core.NotFound(id)
	}
	if openDeps, err = a.activationCheck(target, epics); err != nil {
		return nil, nil, nil, err
	}
	if target.IsActive(a.EpicLanes()) {
		// Idempotent: re-activating the open epic is a no-op, not an error.
		b := *target
		return &b, target, openDeps, nil
	}
	before, after, err = a.mutateEpicLoaded(target, true, a.activateFn(a.Clock.Now(), reason), nil)
	if err != nil {
		return nil, nil, nil, err
	}
	return before, after, openDeps, nil
}

// activationCheck is the one judgment of whether target may be activated
// against epics: EpicActivate's on the board as loaded, EpicDoneActivate's on
// the board as it will stand after its close — so the two refuse exactly
// alike. openDeps is the warning payload, never a refusal. An already-active
// target skips the slot check, as the idempotent no-op it is.
func (a *App) activationCheck(target *core.Epic, epics []core.Epic) (openDeps []string, err error) {
	id := target.ID
	lanes := a.EpicLanes()
	if !target.IsOpen(lanes) {
		return nil, core.Validationf(id, "epic %s is closed — run `furrow epic reopen %s` first", id, id)
	}
	if len(target.Repos) == 0 {
		return nil, core.Validationf(id, "epic %s names no repo — attach one first (`furrow epic set %s --add-repo <owner/repo>`); a repo-less epic would bypass the one-active-per-repo rule", id, id)
	}
	openDeps = openEpicDeps(target, epics, lanes)
	if target.IsActive(lanes) {
		return openDeps, nil
	}
	return openDeps, a.checkRepoSlots(target, epics)
}

// activateFn is the activation's mutation: the move into the active lane,
// which stamps Activated — the record PreviousActiveSuggest and sync's
// publishedSwitches read — in the one shard write (core.Epic.EnterLane). The body line is written INSIDE it, before the shard lands —
// EpicNote's shape: a failed append then refuses the activation whole, where
// written after it the epic was open with its --note lost (t-5n2x).
func (a *App) activateFn(at time.Time, reason string) func(*core.Epic) error {
	return func(e *core.Epic) error {
		if err := a.recordSwitch(e.ID, reason, at); err != nil {
			return err
		}
		lanes := a.EpicLanes()
		e.EnterLane(lanes, lanes.Active, at)
		return nil
	}
}

// checkRepoSlots refuses an activation that would give a repo two active epics,
// naming the repo AND the incumbent so the fix is one command away.
func (a *App) checkRepoSlots(target *core.Epic, epics []core.Epic) error {
	held := heldSlots(target, epics, a.EpicLanes())
	if len(held) == 0 {
		return nil
	}
	var clashes []string
	details := map[string]any{}
	for r, other := range held {
		clashes = append(clashes, fmt.Sprintf("%s (held by %s)", r, other))
		details[r] = other
	}
	sort.Strings(clashes)
	return &core.Error{
		Code:    core.CodeValidation,
		Kind:    core.KindEpicActiveClash,
		Subject: target.ID,
		Msg:     fmt.Sprintf("another epic is already active for %s — deactivate it first (`furrow epic deactivate <id>`)", strings.Join(clashes, ", ")),
		Details: map[string]any{"held": details},
	}
}

// heldSlots maps each of target's repos (as target spells it) to the OTHER
// epic in the active lane holding that repo's slot — empty when target could be
// activated now. Keyed by the folded name: repos compare case-insensitively
// everywhere else (anyRepoMatch), and `O/R` beside `o/r` used to hold two
// slots. The one slot judgment, read by the activate refusal and by the
// successor proposal (slot-held).
func heldSlots(target *core.Epic, epics []core.Epic, lanes core.EpicLanes) map[string]string {
	holder := map[string]string{} // repo (folded) -> the epic already holding its slot
	for i := range epics {
		e := &epics[i]
		if e.ID == target.ID || !e.IsActive(lanes) {
			continue
		}
		for _, r := range e.Repos {
			holder[strings.ToLower(r)] = e.ID
		}
	}
	held := map[string]string{}
	for _, r := range target.Repos {
		if other, ok := holder[strings.ToLower(r)]; ok {
			held[r] = other
		}
	}
	return held
}

// recordSwitch appends the activation to the epic's body: a line for the
// human reading the epic, in the git history a reviewer already reads, with
// the --note when one was given. It lands with or without one, so the body
// lists every time the epic was opened. No code reads it back — the record
// furrow computes from is the shard's `activated` (activateFn), which is why
// a body can be rewritten freely and a line typed by hand decides nothing.
func (a *App) recordSwitch(id, reason string, at time.Time) error {
	return a.appendBody(id, stampedLine(at, "activated", reason))
}

// recordReason appends "<stamp> <event> — <reason>" to an epic's body when
// reason is not blank: the `closed` line of a close and the `deactivated`
// line of a deactivation. Unlike recordSwitch's line these exist only to say
// why, so no reason means no line. No code reads them back either.
func (a *App) recordReason(id, event, reason string, at time.Time) error {
	if strings.TrimSpace(reason) == "" {
		return nil
	}
	return a.appendBody(id, stampedLine(at, event, reason))
}

// lineBreakRun is a run of the characters that end a line in a reason.
var lineBreakRun = regexp.MustCompile(`[\r\n]+`)

// bodyStampLayout is the stamp of a body record: minute precision, in UTC,
// with no zone suffix (each command's --help names the zone).
const bodyStampLayout = "2006-01-02 15:04"

// stampedLine is the body record's one shape, "<stamp> <event>[ — <reason>]"
// in bodyStampLayout: recordSwitch's `activated`, and recordReason's `closed`
// and `deactivated`. Each run of line breaks in the reason becomes one space,
// and every other character is kept as written (a reason in Japanese keeps
// its full-width spaces), so a record is always one line of the body.
func stampedLine(at time.Time, event, reason string) string {
	line := at.UTC().Format(bodyStampLayout) + " " + event
	if r := strings.TrimSpace(lineBreakRun.ReplaceAllString(reason, " ")); r != "" {
		line += " — " + r
	}
	return line
}

// EpicNote appends text as a new paragraph to an EPIC's body AND stamps the
// epic's Updated — AddNote's epic twin, and deliberately the SAME operation
// rather than a second one wearing an epic's name: epic bodies live in the
// task bodies/ directory (see core.BodyPath), appendBody is shared, and the
// only thing that differs is which shard's `updated` moves. That is why
// `furrow note` routes to it (RefTargetsEpic) instead of growing an `epic
// note` verb — an epic's progress record is not a different kind of writing.
//
// The write ORDER matches AddNote's for the same reason: the body lands inside
// the mutate closure, i.e. before mutateEpic stamps Updated and saves the
// shard, so a partial failure costs a timestamp, never content, and a re-run
// re-appends and fixes Updated.
//
// ref resolves like every other epic reference (exact id, unique id prefix,
// unique title substring) — so an unknown epic is exit 2 with candidates, not
// the task path's exit 1. An empty/whitespace-only note is exit 2, checked
// BEFORE resolution exactly as AddNote checks it before the index load.
func (a *App) EpicNote(ref, text string) (*core.Epic, *core.Epic, error) {
	text, err := normalizeNote(ref, text)
	if err != nil {
		return nil, nil, err
	}
	return a.mutateEpicProse(ref, func(e *core.Epic) error { return a.appendBody(e.ID, text) })
}

// EpicPrependNote is PrependNote's epic twin, exactly as EpicNote is AddNote's:
// the same placement rule on the same bodies/ file, and only the shard whose
// `updated` moves differs. `furrow note --prepend` routes here by membership.
func (a *App) EpicPrependNote(ref, text string) (*core.Epic, *core.Epic, error) {
	text, err := normalizeNote(ref, text)
	if err != nil {
		return nil, nil, err
	}
	return a.mutateEpicProse(ref, func(e *core.Epic) error { return a.prependBody(e.ID, text) })
}

// EpicSetBody replaces an EPIC's entire body AND stamps the epic's Updated —
// SetBody's epic twin, routed to by `furrow edit --body` exactly as EpicNote is
// by `furrow note` (membership decides, never the id's prefix), and the same
// operation rather than a second one wearing an epic's name: the bodies/
// directory is shared and only the shard whose `updated` moves differs. The
// empty-replacement check runs BEFORE resolution, matching EpicNote's order.
//
// replaced is SetBody's: a body already equal to the normalized text is left
// alone and the epic keeps its clock. That is why this goes through mutateEpic
// with the stamp set in fn rather than mutateEpicProse, whose stamp is
// unconditional. expectUpdated is SetBody's too: the epic's own `updated` is
// what it is compared with (staleRead).
func (a *App) EpicSetBody(ref, text string, expectUpdated *time.Time) (*core.Epic, *core.Epic, bool, error) {
	text, err := normalizeBody(ref, text)
	if err != nil {
		return nil, nil, false, err
	}
	replaced := false
	before, after, err := a.mutateEpic(ref, func(e *core.Epic) error {
		if err := staleRead(e.ID, e.Updated, expectUpdated); err != nil {
			return err
		}
		wrote, err := a.replaceBody(e.ID, text)
		if err != nil || !wrote {
			return err
		}
		replaced = true
		e.Updated = a.Clock.Now()
		return nil
	})
	return before, after, replaced, err
}

// RefTargetsEpic reports whether an id-keyed command's ref belongs to the EPIC
// store rather than the task index — the one routing decision behind `furrow
// note` / `edit` / `show` taking either entity.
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
// the task path's exit 1), never where a write lands. It therefore returns an
// error only when the store cannot be read: an unresolvable ref is a routing
// answer, not a failure, which is what keeps the write paths' own validation
// order intact (an empty note is still exit 2 before any lookup).
func (a *App) RefTargetsEpic(ref string) (bool, error) {
	epic, miss, err := a.routeRef(ref)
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
	_, miss, err := a.routeRef(ref)
	return miss, err
}

// routeRef is the one reading of a ref that may name either entity, shared by
// the read (`show`) and the writes (`note`, `edit`) so they cannot answer the
// same ref with different kinds. epic is true for a ref that names no task
// and resolves to one epic. miss is the epic resolver's error for a ref that
// reads as an epic and names none: several epics match it, or it is shaped
// like an epic id. A task, and a ref that reads as neither, have both zero.
func (a *App) routeRef(ref string) (epic bool, miss *core.Error, err error) {
	idx, err := a.load()
	if err != nil {
		return false, nil, err
	}
	if idx.Has(ref) {
		return false, nil, nil
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return false, nil, err
	}
	if _, err = a.resolveEpicIn(ref, epics); err == nil {
		return true, nil, nil
	}
	if ce := core.AsError(err); ce.Kind == core.KindEpicAmbiguous || a.isEpicIDShape(ref) {
		return false, ce, nil
	}
	return false, nil, nil
}

// isTaskIDShape reports whether ref LOOKS like a task id ([ids].prefix +
// base32) in any letter case. Like isEpicIDShape it never picks where a write
// lands: it only keeps resolveEpicIn from reading ref against the titles.
func (a *App) isTaskIDShape(ref string) bool {
	suffix, ok := strings.CutPrefix(strings.ToLower(ref), strings.ToLower(a.Cfg.IDPrefix))
	return ok && a.Cfg.IDPattern().MatchString(a.Cfg.IDPrefix+suffix)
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

// EpicDeactivate steps away from an epic without closing it: it moves it out
// of the active lane, to the board's default lane. reason is recorded as
// recordReason's `deactivated` line. An epic that was not active is left as it
// was, with no line: no switch, so no record, as EpicActivate writes none for
// an epic already active. The blank check comes before the clock read, so a
// deactivation without a reason reads the clock once, for the shard's stamp,
// as it did before it took a reason.
func (a *App) EpicDeactivate(ref, reason string) (*core.Epic, *core.Epic, error) {
	if err := a.epicLanesWritable(ref); err != nil {
		return nil, nil, err
	}
	lanes := a.EpicLanes()
	return a.mutateEpic(ref, func(e *core.Epic) error {
		if !e.IsActive(lanes) {
			return nil
		}
		if strings.TrimSpace(reason) != "" {
			if err := a.recordReason(e.ID, "deactivated", reason, a.Clock.Now()); err != nil {
				return err
			}
		}
		// The default lane is open and is not the active one, so this move
		// stamps nothing and is given no instant.
		e.EnterLane(lanes, lanes.Default, time.Time{})
		return nil
	})
}

// EpicDone closes an epic: it moves it into the board's done lane, which takes
// it out of the active lane in the same write — one field says both, so no
// closed epic can go on holding its repos' slots.
//
// It deliberately does NOT pick the next epic. Choosing what to work on is the
// one judgement here that is genuinely the human's; furrow does the bookkeeping,
// PROPOSES (SuccessorSuggest for the declared plan, PreviousActiveSuggest for
// the computed return), and then `furrow lint`'s epic-no-active nags until a
// person decides. A person who has already decided names the epic:
// EpicDoneActivate.
//
// reason is recorded with the close's instant (recordReason's `closed` line),
// after the already-closed refusal, so a refused close writes nothing.
func (a *App) EpicDone(ref, reason string) (*core.Epic, *core.Epic, error) {
	if err := a.epicLanesWritable(ref); err != nil {
		return nil, nil, err
	}
	lanes := a.EpicLanes()
	return a.mutateEpic(ref, func(e *core.Epic) error {
		if !e.IsOpen(lanes) {
			return core.Validationf(e.ID, "epic %s is already closed", e.ID)
		}
		now := a.Clock.Now()
		if err := a.recordReason(e.ID, "closed", reason, now); err != nil {
			return err
		}
		closeFn(lanes, now)(e)
		return nil
	})
}

// closeFn is the one definition of a close: the move into the done lane, which
// stamps Closed (core.Epic.EnterLane). EpicDoneActivate judges its activation
// on a board closed with it and then writes the close with it, so the board it
// judged is the board the close leaves.
func closeFn(lanes core.EpicLanes, at time.Time) func(*core.Epic) {
	return func(e *core.Epic) { e.EnterLane(lanes, lanes.Done, at) }
}

// DoneActivate is EpicDoneActivate's result: each epic as it stood before its
// write and after it, and the deps the opened epic still waits on — the
// warning EpicActivate returns, computed after the close.
type DoneActivate struct {
	ClosedBefore, Closed *core.Epic
	OpenedBefore, Opened *core.Epic
	OpenDeps             []string
}

// EpicDoneActivate is `epic done <ref> --activate <next>`: the close and the
// switch one human decision made together, as one command — any open epic,
// the declared successor or not.
//
// Every refusal either half can meet is judged BEFORE the first byte lands,
// on one snapshot: the close's (already closed), naming the closing epic as
// its own next, the activation's (activationCheck) on the board as it will
// stand after the close — so an epic sharing the closed one's repo can take the
// slot it frees, and a dep on the closed epic no longer counts as open. A
// refused switch
// therefore leaves both epics as they were, never one closed with nothing
// opened. The close lands first, so no instant holds two active epics for one
// repo; an already-active next epic is activate's idempotent no-op — no write,
// no record.
//
// reason is stamped with the close's instant: EpicDone's `closed` line on the
// closed epic, and recordSwitch's line on the opened one unless it was already
// active (no switch, so no record).
func (a *App) EpicDoneActivate(ref, next, reason string) (*DoneActivate, error) {
	if err := a.epicLanesWritable(ref); err != nil {
		return nil, err
	}
	lanes := a.EpicLanes()
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	closeID, err := a.resolveEpicIn(ref, epics)
	if err != nil {
		return nil, a.epicSubjectMiss(ref, err)
	}
	if strings.TrimSpace(next) == "" {
		return nil, core.Validationf(closeID, "--activate needs the epic to open next")
	}
	openID, err := a.resolveEpicIn(next, epics)
	if err != nil {
		return nil, err
	}
	closing, target := findEpic(epics, closeID), findEpic(epics, openID)
	if closing == nil {
		return nil, core.NotFound(closeID)
	}
	if target == nil {
		return nil, core.NotFound(openID)
	}
	if openID == closeID {
		return nil, core.Validationf(closeID, "--activate names %s, the epic being closed — name the epic to open next", closeID)
	}
	if !closing.IsOpen(lanes) {
		// The hint names `epic activate` only when the next epic passes that
		// command's own checks on this board, which the closed epic no longer
		// changes.
		msg := fmt.Sprintf("epic %s is already closed", closeID)
		if _, err := a.activationCheck(target, epics); err == nil {
			if target.IsActive(lanes) {
				msg += fmt.Sprintf(", and %s is already active — there is no switch to make", openID)
			} else {
				msg += fmt.Sprintf(" — `furrow epic activate %s` opens %s on its own", openID, openID)
			}
		}
		return nil, core.Validationf(closeID, "%s", msg)
	}
	now := a.Clock.Now()
	afterClose := slices.Clone(epics)
	for i := range afterClose {
		if afterClose[i].ID == closeID {
			closeFn(lanes, now)(&afterClose[i])
		}
	}
	openDeps, err := a.activationCheck(findEpic(afterClose, openID), afterClose)
	if err != nil {
		return nil, err
	}

	res := &DoneActivate{OpenDeps: openDeps}
	res.ClosedBefore, res.Closed, err = a.mutateEpicLoaded(closing, false, func(e *core.Epic) error {
		if err := a.recordReason(e.ID, "closed", reason, now); err != nil {
			return err
		}
		closeFn(lanes, now)(e)
		return nil
	}, nil)
	if err != nil {
		return nil, err
	}
	if target.IsActive(lanes) {
		b := *target
		res.OpenedBefore, res.Opened = &b, target
		return res, nil
	}
	res.OpenedBefore, res.Opened, err = a.mutateEpicLoaded(target, true, a.activateFn(now, reason), nil)
	if err != nil {
		// Every refusal was judged above, so this is a failed write: name the
		// state it left and the command that finishes the switch.
		prefix := fmt.Sprintf("%s closed, but opening %s failed — `furrow epic activate %s` finishes the switch: ", closeID, openID, openID)
		if ce := core.AsError(err); ce != nil {
			return nil, ce.WithPrefixf("%s", prefix)
		}
		return nil, fmt.Errorf("%s%w", prefix, err)
	}
	return res, nil
}

// EpicReopen moves a closed epic back to the board's default lane, which
// clears its Closed stamp — the inverse of EpicDone, for the epic closed by
// mistake (recovery used to be a hand-edit of the shard, which the store
// contract forbids, or a git revert on the board repo). It never re-activates:
// the epic comes back OPEN and INACTIVE, and choosing it again stays the
// human's own `epic activate` — reopening is a deliberate act, activating is
// another. An already-open epic is exit 2, mirroring done's already-closed
// refusal.
func (a *App) EpicReopen(ref string) (*core.Epic, *core.Epic, error) {
	if err := a.epicLanesWritable(ref); err != nil {
		return nil, nil, err
	}
	lanes := a.EpicLanes()
	return a.mutateEpic(ref, func(e *core.Epic) error {
		if e.IsOpen(lanes) {
			return core.Validationf(e.ID, "epic %s is already open", e.ID)
		}
		e.EnterLane(lanes, lanes.Default, a.Clock.Now())
		return nil
	})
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
	// Active is the ids of the epics in the active lane for the read's repo
	// scope (o.Repo, else o.ScopeRepo, else board-wide). Empty while Engaged means
	// "a participating board with no epic open": Next matches nothing but the
	// tasks assigned to the read's repo.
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

// NextScope computes the active-epic scope Next will apply to o. One epic is
// active per repo, so a repo-scoped read sees at most one id; a board-wide read
// (`-r ”`) sees every repo's active epic — their union, not an error, since a
// cross-repo listing has no single focus to pick.
func (a *App) NextScope(o QueryOpts) (EpicScope, error) {
	if o.Epic != "" || o.AllEpics {
		return EpicScope{}, nil
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return EpicScope{}, err
	}
	return a.nextScopeIn(epics, o), nil
}

// nextScopeIn is NextScope over epics the caller already holds.
func (a *App) nextScopeIn(epics []core.Epic, o QueryOpts) EpicScope {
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
		if repo != "" && !anyRepoMatch(e.Repos, []string{repo}) {
			continue
		}
		s.Active[e.ID] = true
	}
	return s
}

// ResolveEpic turns a user-supplied reference into an epic id, shaped exactly
// like ResolveRepo so `-e` is as typo-safe as `-r`: an exact id, else a unique id
// prefix, else a unique title substring, each case-folded. Anything ambiguous or
// absent is exit 2 with the candidates: every epic an ambiguous ref matches, or
// the few nearest to one that matches none (epicNotFound).
//
// A ref shaped like a task id is not matched against the titles. A title may
// quote a task's id, and that id handed to an epic command or a `-e` resolved to
// the epic quoting it: `epic rm` deleted that epic at exit 0. The shape decides,
// not whether the board holds the task: it may be archived or removed, or its id
// typed in another case.
//
// The id steps fold case because the title step does: a title may quote another
// epic's id, so an id typed in upper case that only the titles were read for
// resolved to the epic quoting it, and `add -e` filed the task there.
func (a *App) ResolveEpic(ref string) (string, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return "", err
	}
	return a.resolveEpicIn(ref, epics)
}

func (a *App) resolveEpicIn(ref string, epics []core.Epic) (string, error) {
	if ref == "" {
		return "", core.Validationf("", "epic reference must not be empty")
	}
	var byPrefix, byTitle []string
	lower := strings.ToLower(ref)
	readTitles := !a.isTaskIDShape(ref)
	for i := range epics {
		e := &epics[i]
		if strings.HasPrefix(strings.ToLower(e.ID), lower) {
			byPrefix = append(byPrefix, e.ID)
		}
		if readTitles && strings.Contains(strings.ToLower(e.Title), lower) {
			byTitle = append(byTitle, e.ID)
		}
	}
	for _, hits := range [][]string{epicsByWholeID(ref, epics), byPrefix, byTitle} {
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
			continue
		default:
			sort.Strings(hits)
			return "", &core.Error{
				Code:       core.CodeValidation,
				Kind:       core.KindEpicAmbiguous,
				Msg:        fmt.Sprintf("epic %q is ambiguous (%s)", ref, strings.Join(hits, ", ")),
				Candidates: hits,
			}
		}
	}
	return "", epicNotFound(ref, epics, a.EpicLanes())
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

// mutateEpic is the single write funnel: load, apply, stamp `updated` when the
// edit changed the epic's shard, save.
func (a *App) mutateEpic(ref string, fn func(*core.Epic) error) (*core.Epic, *core.Epic, error) {
	return a.mutateEpicStamping(ref, false, fn, nil)
}

// mutateEpicProse is mutateEpic for the paths that ALWAYS write an epic's PROSE
// (a note). The body is the epic's content but lives outside the shard, so the
// shard comparison structurally cannot see it and the stamp must be
// unconditional — the task side draws exactly the same line (see
// App.stampIfChanged).
func (a *App) mutateEpicProse(ref string, fn func(*core.Epic) error) (*core.Epic, *core.Epic, error) {
	return a.mutateEpicStamping(ref, true, fn, nil)
}

// mutateEpicStamping is the one epic write skeleton. beforeSave, when given,
// runs after fn and the guards and BEFORE the epic is written: the place for a
// write the epic's edit entails on another store (the followers an anchor move
// re-dates) — its refusal must leave the epic untouched, or a re-run computes
// a delta of zero against a day that already landed and the followers never
// catch up (t-r6vt).
func (a *App) mutateEpicStamping(ref string, alwaysStamp bool, fn func(*core.Epic) error, beforeSave func() error) (*core.Epic, *core.Epic, error) {
	id, err := a.ResolveEpic(ref)
	if err != nil {
		return nil, nil, a.epicSubjectMiss(ref, err)
	}
	e, ok, err := a.Store.LoadEpic(id)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, core.NotFound(id)
	}
	return a.mutateEpicLoaded(e, alwaysStamp, fn, beforeSave)
}

// mutateEpicLoaded is mutateEpicStamping on an epic the caller already holds —
// the write half, for a verb that resolved and judged the epic on its own
// snapshot (EpicActivate's slot check) and must write that same epic.
func (a *App) mutateEpicLoaded(e *core.Epic, alwaysStamp bool, fn func(*core.Epic) error, beforeSave func() error) (*core.Epic, *core.Epic, error) {
	// A value copy shares the epic's maps and slices with the edit fn is about
	// to make, so `before` would already show the new meta (t-r6vt): clone
	// every reference field.
	before := *e
	before.Labels = slices.Clone(e.Labels)
	before.Repos = slices.Clone(e.Repos)
	before.Meta = maps.Clone(e.Meta)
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

// resolveEpicRepos runs an epic's repo arguments through the SAME strict resolver
// tasks use, so `-r furrow` means the same thing on both entities.
func (a *App) resolveEpicRepos(repos []string) ([]string, error) {
	if len(repos) == 0 {
		return nil, nil
	}
	universe, err := a.epicRepoUniverse()
	if err != nil {
		return nil, err
	}
	return resolveRepoArgs(repos, "", universe)
}

// epicRepoUniverse is what an epic's repo args resolve against: every task's
// repos and assignee repo plus the board's (repoUniverse), read in one load.
func (a *App) epicRepoUniverse() ([]string, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return repoUniverse(idx, a.BoardRepos), nil
}

// sortedUnion is the union of two repo lists in the sorted, deduped shape a
// resolver's candidates are published in.
func sortedUnion(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range append(append([]string(nil), a...), b...) {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}
