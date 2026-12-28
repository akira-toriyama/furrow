package app

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// EpicMoveOpts is what an epic move may carry beside the lane.
type EpicMoveOpts struct {
	// Note says who asked and why: it ends the line the move writes into the
	// body of every epic the command names (moveLine). Blank means none.
	Note string
	// Activate, when set, names the epic to move into the active lane in the
	// same command: one human decision, "leave this one, open that one". Only a
	// move of ONE epic to a lane other than the active one takes it.
	Activate *string
}

// EpicMoved is one epic a move named, as it stood before and after. The two
// are equal when it was already in the lane.
type EpicMoved struct {
	Before, After *core.Epic
	// MemberRepos is the repos the epic belongs to (core.EpicRepos.Member), as
	// the move found its members: the repos a move out of the active lane
	// speaks for when it proposes what to open next. Not the slots it took —
	// an epic being closed has every member done, and takes none.
	MemberRepos []string
	// OpenDeps names the deps still open when the move put the epic in the
	// active lane: the "this epic was meant to open after those" edges being
	// crossed. Deliberately a WARNING payload, never a gate: the dep is
	// information (core.Epic.Deps), and the day it must be crossed the tool must
	// not stand in the way. lint's epic-dep-open keeps the state visible
	// afterwards. Empty for every other move.
	OpenDeps []string
}

// LeftActive reports whether the move took the epic out of the active lane:
// it uses no repo any more, so there is a previous epic to suggest.
func (m EpicMoved) LeftActive(l core.EpicLanes) bool {
	return m.Before.IsActive(l) && !m.After.IsActive(l)
}

// Closed reports whether the move closed the epic: it was open, and is in a
// closed lane now. A move between two closed lanes closed nothing.
func (m EpicMoved) Closed(l core.EpicLanes) bool {
	return m.Before.IsOpen(l) && !m.After.IsOpen(l)
}

// EpicMoveResult is what a move did: each epic it named, in argument order and
// each once, and the epic --activate opened (nil without one).
type EpicMoveResult struct {
	Moved  []EpicMoved
	Opened *EpicMoved
}

// EpicMove moves epics to a lane: the one write of an epic's state after its
// creation. EpicDone is this move to the done lane.
//
// All or nothing: the references, the lane, and every rule a lane has
// (checkStandingEntry, checkActiveEntry) are judged before the first byte lands, once, on the epics as
// they will stand AFTER the whole command — so an epic can take the slot
// another one frees, and a dep on an epic this command closes no longer counts
// as open. A refused command leaves every epic as it was.
//
// An epic already in the lane is left alone (exit 0, as a task's move): no
// write, no stamp. With a Note its body still gets the line, because a note
// asked for must not vanish. That is also what makes a command that failed
// half-way finish when it is run again, on a store that is not guarded; on a
// guarded one the writes are one write (whole) and none of it stays.
//
// It deliberately does NOT pick the next epic. Choosing what to work on is the
// one judgement here that is genuinely the human's; furrow does the
// bookkeeping, PROPOSES (SuccessorSuggest for the declared plan,
// PreviousActiveSuggest for the computed return), and then `furrow lint`'s
// epic-no-active nags until a person decides. A person who has already decided
// names the epic in Activate.
//
// furrow does NOT police WHO calls this — a CLI has no caller identity, and a
// prohibition would get in the way the one time the switch is legitimate. It
// RECORDS instead: `activated` takes the instant, the body a line with the
// note, and `furrow sync` surfaces the session's switches. The risk worth
// catching is not "the agent switched on purpose" but "the agent read an
// instruction AS a switch", and a record makes that visible in the same session
// rather than weeks later.
func (a *App) EpicMove(refs []string, lane string, o EpicMoveOpts) (*EpicMoveResult, error) {
	subject := ""
	if len(refs) == 1 {
		subject = refs[0]
	}
	if err := a.epicLanesWritable(subject); err != nil {
		return nil, err
	}
	lanes := a.EpicLanes()
	if !slices.Contains(lanes.Order, lane) {
		if err := a.taskMovedErr(refs, lane); err != nil {
			return nil, err
		}
		return nil, a.unknownEpicLaneErr(subject, lane)
	}
	// One read of the epics: the references resolve, the rules judge, and the
	// writes land on the same snapshot. The tasks are read beside them, because
	// which repos an epic uses is theirs to say; no move writes one.
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	// The rules below judge by id and the writes land by id, which is one epic
	// only while no two shards hold one id.
	if err := a.checkEpicIDs(); err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	repos := a.membersIn(idx, epics, a.Clock.Now()).repos
	var ids []string
	for _, ref := range refs {
		id, err := a.resolveEpicIn(ref, epics)
		if err != nil {
			return nil, a.epicSubjectMiss(ref, taskUse{cmd: "move", lane: lane}, err)
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	next, err := a.resolveActivate(ids, lane, o.Activate, epics)
	if err != nil {
		return nil, err
	}

	now := a.Clock.Now()
	after := slices.Clone(epics)
	to := make(map[string]string, len(ids)+1)
	for _, id := range ids {
		to[id] = lane
	}
	if next != "" {
		to[next] = lanes.Active
	}
	for i := range after {
		if l, ok := to[after[i].ID]; ok {
			after[i].EnterLane(lanes, l, now)
		}
	}
	// The epics in the order they are written: the moved ones first, so no
	// instant holds an active epic more than the command leaves.
	order := ids
	if next != "" {
		order = append(slices.Clone(ids), next)
	}
	openDeps := map[string][]string{}
	var entering []*core.Epic // the epics this command puts in the active lane
	for _, id := range order {
		if findEpic(epics, id).Lane == to[id] {
			continue // already there: this command puts it nowhere
		}
		target := findEpic(after, id)
		if err := checkStandingEntry(target, lanes); err != nil {
			return nil, err
		}
		if target.IsActive(lanes) {
			openDeps[id] = openEpicDeps(target, after, lanes)
			entering = append(entering, target)
		}
	}
	still, err := a.checkActiveEntry(entering, to, epics, after, idx, repos)
	if err != nil {
		return nil, err
	}

	res := &EpicMoveResult{}
	// One write where the store is guarded (whole): each epic is a body line
	// and then a shard, and a stop between any two of those files left a
	// re-run to write a line, or a note, a second time.
	err = a.whole(func() error {
		for i, id := range order {
			m, err := a.moveEpic(findEpic(epics, id), to[id], o.Note, now)
			if err != nil {
				if a.landsWhole() {
					return err // whole puts the epics written so far back
				}
				return unfinishedMove(err, id, order[:i])
			}
			m.OpenDeps, m.MemberRepos = openDeps[id], repos[id].Member
			if id == next {
				res.Opened = &m
			} else {
				res.Moved = append(res.Moved, m)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(still) > 0 {
		a.note("still over the limit of %d active epic(s) per repo, as before this move: %s", a.Cfg.EpicMaxActivePerRepo, core.OverLimitList(still))
	}
	return res, nil
}

// EpicDone closes an epic: EpicMove to the board's done lane. An epic closed in
// another lane (a dropped one) moves too, and keeps the instant it closed.
func (a *App) EpicDone(ref string, o EpicMoveOpts) (*EpicMoveResult, error) {
	return a.EpicMove([]string{ref}, a.EpicLanes().Done, o)
}

// resolveActivate resolves the epic an EpicMoveOpts.Activate names, "" when
// there is none, and refuses the commands it says nothing sensible for.
func (a *App) resolveActivate(ids []string, lane string, activate *string, epics []core.Epic) (string, error) {
	if activate == nil {
		return "", nil
	}
	if len(ids) != 1 {
		return "", core.Validationf("", "--activate opens the epic that takes the place of ONE other, and this command moves %d — move them first, then open the next one on its own (`furrow epic move <epic> %s`)", len(ids), core.ShellQuote(a.EpicLanes().Active))
	}
	id := ids[0]
	if lane == a.EpicLanes().Active {
		return "", core.Validationf(id, "--activate opens the epic that takes the place of the one moved, and %q is the active lane itself — drop --activate, or move %s to another lane", lane, id)
	}
	if strings.TrimSpace(*activate) == "" {
		return "", core.Validationf(id, "--activate needs the epic to open next")
	}
	next, err := a.resolveEpicIn(*activate, epics)
	if err != nil {
		return "", a.epicRefMiss(*activate, err)
	}
	if next == id {
		return "", core.Validationf(id, "--activate names %s, the epic being moved to %s — name the epic to open next", id, lane)
	}
	return next, nil
}

// checkStandingEntry refuses the standing lane to an epic that declares a
// successor: a standing epic never closes, so nothing can open after it.
func checkStandingEntry(target *core.Epic, lanes core.EpicLanes) error {
	if !target.IsStanding(lanes) || target.Successor == "" {
		return nil
	}
	return core.Validationf(target.ID, "epic %s declares %s to open after it, and an epic in %q, the standing lane, never closes — clear the declaration first (`furrow epic set %s --clear-successor`)", target.ID, target.Successor, target.Lane, target.ID)
}

// checkActiveEntry is where the active lane's limit is enforced: how many of
// its epics may use one repo ([epic].max_active_per_repo). entering is the
// epics the command puts in the lane, named every epic it names; before and
// after are the epics as they stand around the whole command.
//
// The limit is per REPO, not per board: reads are repo-scoped by default, so a
// board-wide limit would force a switch every time you changed repo — friction
// that outweighs what it buys. An epic takes a slot in EVERY repo its
// unfinished members name (core.EpicRepos.Slot, from repos), because a
// cross-repo epic really is worked on both sides. An epic that uses no repo —
// no task yet, drafts alone, every member done, shelved or dropped — enters
// freely: it takes no slot, and the task that gives it a repo later is a task
// write, which is never refused (WriteFindings tells its writer, and lint's
// epic-multi-active reports what it leaves).
//
// A repo refuses the command only when it ends over the limit AND gains an
// epic. A repo that was over already and gains none does not: a task write and
// a lowered limit reach that state without being asked, and a command that
// swaps one epic for another there would otherwise need the limit raised or a
// second epic closed first. still is those repos, for the caller to disclose:
// only the ones an entering epic uses.
func (a *App) checkActiveEntry(entering []*core.Epic, named map[string]string, before, after []core.Epic, idx *core.Index, repos map[string]core.EpicRepos) (still []core.RepoEpics, err error) {
	if len(entering) == 0 {
		return nil, nil
	}
	lanes := a.EpicLanes()
	grown, kept := core.SplitOverLimit(core.ActiveEpicsByRepo(before, repos, lanes), core.ActiveEpicsByRepo(after, repos, lanes), a.Cfg.EpicMaxActivePerRepo)
	if len(grown) > 0 {
		return nil, a.activeLimitErr(entering, named, grown, idx)
	}
	return slices.DeleteFunc(kept, func(u core.RepoEpics) bool {
		return !slices.ContainsFunc(entering, func(e *core.Epic) bool { return slices.Contains(u.Epics, e.ID) })
	}), nil
}

// activeLimitErr is the refusal of checkActiveEntry: per repo the command would
// take past the limit, the epics already there and the tasks that hold their
// slot — finishing one light task may be all it takes — and the two ways out,
// each as a command that runs as printed.
func (a *App) activeLimitErr(entering []*core.Epic, named map[string]string, grown []core.RepoEpics, idx *core.Index) error {
	limit, noSlot := a.Cfg.EpicMaxActivePerRepo, a.noSlotLanes()
	enters := func(id string) bool {
		return slices.ContainsFunc(entering, func(e *core.Epic) bool { return e.ID == id })
	}
	// The epic the error is about: the first one entering a repo it overfills.
	subject := entering[slices.IndexFunc(entering, func(e *core.Epic) bool {
		return slices.ContainsFunc(grown, func(u core.RepoEpics) bool { return slices.Contains(u.Epics, e.ID) })
	})]
	var (
		clauses []string
		park    []string // the epics whose leaving makes room everywhere
		most    int
		choice  bool // more epics could make the room than have to
		crowded bool // moving epics out cannot make the room: too many enter at once
		held    = map[string][]string{}
		tasks   = map[string]map[string][]string{}
	)
	for _, u := range grown {
		var here, coming, names []string
		tasks[u.Repo] = map[string][]string{}
		for _, id := range u.Epics {
			if enters(id) {
				coming = append(coming, id)
				continue
			}
			here = append(here, id)
			ts := core.SlotTasks(idx.Tasks, noSlot, id, u.Repo)
			tasks[u.Repo][id] = ts
			n, more := CapNames(len(ts))
			noun := "task"
			if len(ts) > 1 {
				noun = "tasks"
			}
			names = append(names, fmt.Sprintf("%s (%s %s%s)", id, noun, strings.Join(ts[:n], ", "), more))
		}
		held[u.Repo] = append([]string{}, here...)
		most = max(most, len(u.Epics))
		clause := fmt.Sprintf("%s would have %d", u.Repo, len(u.Epics))
		if len(here) > 0 {
			clause += " — held by " + strings.Join(names, ", ")
		}
		if len(coming) > 1 {
			clause += ", and this command adds " + strings.Join(coming, ", ")
		}
		clauses = append(clauses, clause)

		need := len(u.Epics) - limit
		// An epic this command names would come straight back when it is run
		// again.
		can := slices.DeleteFunc(here, func(id string) bool { _, back := named[id]; return back })
		choice, crowded = choice || len(can) > need, crowded || len(can) < need
		for _, id := range can {
			if slices.Contains(park, id) {
				need--
			}
		}
		for _, id := range can {
			if need > 0 && !slices.Contains(park, id) {
				park = append(park, id)
				need--
			}
		}
	}
	slices.Sort(park)
	room := fmt.Sprintf("`furrow epic move %s %s`", strings.Join(park, " "), core.ShellQuote(a.EpicLanes().Default))
	switch {
	case crowded:
		room = "name fewer epics in one command"
	case choice:
		room = "make room in the active lane (for example " + room + ")"
	default:
		room = "make room in the active lane (" + room + ")"
	}
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindEpicActiveClash, Subject: subject.ID,
		Msg: fmt.Sprintf("at most %d active epic(s) may use one repo ([epic].max_active_per_repo): %s; %s, or raise the limit (`furrow config set epic.max_active_per_repo %d`)",
			limit, strings.Join(clauses, "; "), room, most),
		Details: map[string]any{"limit": limit, "held": held, "slot_tasks": tasks},
	}
}

// heldSlots maps each repo target would use (as its members spell it) to the
// OTHER epics in the active lane using it, for the repos whose limit those
// fill — empty when target could be activated now, by a command that moves
// nothing else. That is checkActiveEntry's answer for such a command, asked
// ahead of it by the successor proposal (slot-held). limit is
// [epic].max_active_per_repo.
func heldSlots(target *core.Epic, epics []core.Epic, repos map[string]core.EpicRepos, lanes core.EpicLanes, limit int) map[string][]string {
	return heldRepos(repos[target.ID].Slot, fullRepos(epics, repos, lanes, limit, target.ID))
}

// fullRepos is the repos with no room for one more active epic: the folded
// name -> the epics of the active lane using it, except leaving out one epic
// (the one the question is about). A limit of 0 leaves every repo with room.
// Both sides are the slot (core.EpicRepos.Slot), never the members' repos at
// large: a repo where an epic's work is over is not in contention.
func fullRepos(epics []core.Epic, repos map[string]core.EpicRepos, lanes core.EpicLanes, limit int, except string) map[string][]string {
	full := map[string][]string{}
	for _, u := range core.ActiveEpicsByRepo(epics, repos, lanes) {
		ids := slices.DeleteFunc(u.Epics, func(id string) bool { return id == except })
		if limit > 0 && len(ids) >= limit {
			full[strings.ToLower(u.Repo)] = ids
		}
	}
	return full
}

// heldRepos is the part of repos that full names, each in the spelling repos
// has it in. nil when none is full.
func heldRepos(repos []string, full map[string][]string) map[string][]string {
	var held map[string][]string
	for _, r := range repos {
		if ids, ok := full[strings.ToLower(r)]; ok {
			if held == nil {
				held = map[string][]string{}
			}
			held[r] = ids
		}
	}
	return held
}

// moveEpic writes one epic's half of a judged move. The body line is written
// INSIDE the mutation, before the shard lands — EpicNote's shape: a failed
// append then refuses the move whole, where written after it the epic had moved
// with its note lost (t-5n2x).
func (a *App) moveEpic(e *core.Epic, lane, note string, at time.Time) (EpicMoved, error) {
	if e.Lane == lane && strings.TrimSpace(note) == "" {
		b := *e
		return EpicMoved{Before: &b, After: e}, nil
	}
	before, after, err := a.mutateEpicLoaded(e, true, func(e *core.Epic) error {
		if err := a.appendBody(e.ID, moveLine(at, e.Lane, lane, note)); err != nil {
			return err
		}
		e.EnterLane(a.EpicLanes(), lane, at)
		return nil
	}, nil)
	return EpicMoved{Before: before, After: after}, err
}

// unfinishedMove names the state a failed write left on a store that does not
// undo it (landsWhole). Every refusal was judged before the first write, so
// this is an I/O failure; written epics stay written, and the same command
// run again passes over them (a note lands in their bodies a second time).
func unfinishedMove(err error, id string, written []string) error {
	if len(written) == 0 {
		return err
	}
	prefix := fmt.Sprintf("%s written, but writing %s failed — run the same command again to finish it: ", strings.Join(written, ", "), id)
	if ce := core.AsError(err); ce != nil {
		return ce.WithPrefixf("%s", prefix)
	}
	return fmt.Errorf("%s%w", prefix, err)
}

// lineBreakRun is a run of the characters that end a line in a note.
var lineBreakRun = regexp.MustCompile(`[\r\n]+`)

// bodyStampLayout is the stamp of a body record: minute precision, in UTC,
// with no zone suffix (`epic move --help` names the zone).
const bodyStampLayout = "2006-01-02 15:04"

// moveLine is the record a move leaves in the epic's body,
// "<stamp> <from> → <to>[ — <note>]", or "<stamp> <lane> — <note>" when the
// epic was already in the lane. It is for the human reading the epic, in the
// git history a reviewer already reads. No code reads it back — the record
// furrow computes from is the shard's (core.Epic.EnterLane) — which is why a
// body can be rewritten freely and a line typed by hand decides nothing.
//
// Each run of line breaks in the note becomes one space, and every other
// character is kept as written (a note in Japanese keeps its full-width
// spaces), so a record is always one line of the body.
func moveLine(at time.Time, from, to, note string) string {
	if from == "" {
		from = "(no lane)"
	}
	line := at.UTC().Format(bodyStampLayout) + " " + from
	if from != to {
		line += " → " + to
	}
	if n := strings.TrimSpace(lineBreakRun.ReplaceAllString(note, " ")); n != "" {
		line += " — " + n
	}
	return line
}
