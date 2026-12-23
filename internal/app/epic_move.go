package app

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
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
// (checkEntry) are judged before the first byte lands, once, on the epics as
// they will stand AFTER the whole command — so an epic can take the slot
// another one frees, and a dep on an epic this command closes no longer counts
// as open. A refused command leaves every epic as it was.
//
// An epic already in the lane is left alone (exit 0, as a task's move): no
// write, no stamp. With a Note its body still gets the line, because a note
// asked for must not vanish. That is also what makes a command that failed
// half-way finish when it is run again.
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
		return nil, a.unknownEpicLaneErr(subject, lane)
	}
	// One read of the epics: the references resolve, the rules judge, and the
	// writes land on the same snapshot. The tasks are read beside them, because
	// which repos an epic uses is theirs to say; no move writes one.
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	repos := a.epicRepos(idx)
	var ids []string
	for _, ref := range refs {
		id, err := a.resolveEpicIn(ref, epics)
		if err != nil {
			return nil, a.epicSubjectMiss(ref, err)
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
	// instant holds two active epics for one repo.
	order := ids
	if next != "" {
		order = append(slices.Clone(ids), next)
	}
	openDeps := map[string][]string{}
	for _, id := range order {
		if findEpic(epics, id).Lane == to[id] {
			continue // already there: this command puts it nowhere
		}
		target := findEpic(after, id)
		if err := checkEntry(target, after, repos, lanes, to); err != nil {
			return nil, err
		}
		if target.IsActive(lanes) {
			openDeps[id] = openEpicDeps(target, after, lanes)
		}
	}

	res := &EpicMoveResult{}
	for i, id := range order {
		m, err := a.moveEpic(findEpic(epics, id), to[id], o.Note, now)
		if err != nil {
			return nil, unfinishedMove(err, id, order[:i])
		}
		m.OpenDeps, m.MemberRepos = openDeps[id], repos[id].Member
		if id == next {
			res.Opened = &m
		} else {
			res.Moved = append(res.Moved, m)
		}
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
		return "", core.Validationf("", "--activate opens the epic that takes the place of ONE other, and this command moves %d — move them first, then open the next one on its own (`furrow epic move <epic> %s`)", len(ids), a.EpicLanes().Active)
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
		return "", err
	}
	if next == id {
		return "", core.Validationf(id, "--activate names %s, the epic being moved to %s — name the epic to open next", id, lane)
	}
	return next, nil
}

// checkEntry judges the lane an epic is entering against the epics as they
// will stand after the command. Two roles have rules; every other lane takes
// any epic, from any lane.
//
// The active lane is where the per-repo single-active invariant is enforced.
// The constraint is per REPO, not per board: reads are repo-scoped by default,
// so a board-wide limit would force a switch every time you changed repo —
// friction that outweighs what it buys. An epic takes a slot in EVERY repo its
// unfinished members name (core.EpicRepos.Slot, from repos), because a
// cross-repo epic really is "the current core" on both sides. An epic that
// uses no repo — no task yet, drafts alone, every member done, shelved or dropped —
// enters freely: it takes no slot, and the task that gives it a repo later is
// a task write, which nothing here judges (lint's epic-multi-active reports
// the clash it can cause).
//
// The standing lane takes no epic that declares a successor: a standing epic
// never closes, so nothing can open after it.
//
// moving is every epic the command moves and its lane, which only words the
// refusal: an incumbent the same command brings in is not one to move out.
func checkEntry(target *core.Epic, after []core.Epic, repos map[string]core.EpicRepos, lanes core.EpicLanes, moving map[string]string) error {
	id := target.ID
	switch {
	case target.IsStanding(lanes) && target.Successor != "":
		return core.Validationf(id, "epic %s declares %s to open after it, and an epic in %q, the standing lane, never closes — clear the declaration first (`furrow epic set %s --clear-successor`)", id, target.Successor, target.Lane, id)
	case !target.IsActive(lanes):
		return nil
	}
	held := heldSlots(target, after, repos, lanes)
	if len(held) == 0 {
		return nil
	}
	var clashes, holders []string
	details := map[string]any{}
	together := false
	for r, other := range held {
		clashes = append(clashes, fmt.Sprintf("%s (held by %s)", r, other))
		details[r] = other
		if !slices.Contains(holders, other) {
			holders = append(holders, other)
		}
		together = together || moving[other] == lanes.Active
	}
	sort.Strings(clashes)
	sort.Strings(holders)
	msg := fmt.Sprintf("another epic is already active for %s — move it out of the active lane first (`furrow epic move %s %s`)",
		strings.Join(clashes, ", "), strings.Join(holders, " "), lanes.Default)
	if together {
		msg = fmt.Sprintf("a repo has at most one active epic, and this command would also put %s in %q for %s — name one epic per repo",
			strings.Join(holders, ", "), lanes.Active, strings.Join(clashes, ", "))
	}
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindEpicActiveClash, Subject: id,
		Msg: msg, Details: map[string]any{"held": details},
	}
}

// heldSlots maps each repo target would use (as its members spell it) to the
// OTHER epic in the active lane using it — empty when target could be
// activated now. Both sides are the slot (core.EpicRepos.Slot), never the
// members' repos at large: a repo where either epic's work is over is not in
// contention. Keyed by the folded name: repos compare case-insensitively
// everywhere else (anyRepoMatch), and `O/R` beside `o/r` used to hold two
// slots. The one slot judgment, read by the move's refusal and by the
// successor proposal (slot-held).
func heldSlots(target *core.Epic, epics []core.Epic, repos map[string]core.EpicRepos, lanes core.EpicLanes) map[string]string {
	holder := map[string]string{} // repo (folded) -> the epic already holding its slot
	for i := range epics {
		e := &epics[i]
		if e.ID == target.ID || !e.IsActive(lanes) {
			continue
		}
		for _, r := range repos[e.ID].Slot {
			holder[strings.ToLower(r)] = e.ID
		}
	}
	held := map[string]string{}
	for _, r := range repos[target.ID].Slot {
		if other, ok := holder[strings.ToLower(r)]; ok {
			held[r] = other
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

// unfinishedMove names the state a failed write left. Every refusal was judged
// before the first write, so this is an I/O failure; written epics stay
// written, and the same command run again passes over them (a note lands in
// their bodies a second time).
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
