package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The anchor move — the one write where an epic's field changes a task's. A
// reschedule used to be the operator's arithmetic over every dated task (76
// dues, a body grep for the ones the other side had fixed, and one `--due-shift`
// per guess); here it is the epic's day moving and every follower's dates, its
// start and its due, moving with it, in one previewed write. core owns the day
// arithmetic (core/anchor.go); this file owns which tasks move, which are
// refused, and which are kept.

// DateMove is one date before and after a write, both in UTC.
type DateMove struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// TaskMove is one task whose dates a write moves: the row of `moves`, in an
// anchor move's preview and envelope and in the preview of a selection. A side
// is nil where that date stays (or the task has none). The keys are not `start`
// and `due`, which are a task's own dates and strings everywhere else. Title
// and Lane are the task's before the write, so the row can be read without a
// second lookup.
type TaskMove struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Lane      string    `json:"lane"`
	StartMove *DateMove `json:"start_move"`
	DueMove   *DateMove `json:"due_move"`
}

// MoveOf reads what a write did to the dates of one task off its two states,
// nil when it moved neither. A date only one of them carries was set or
// cleared, not moved.
func MoveOf(before, after *core.Task) *TaskMove {
	m := &TaskMove{
		ID: before.ID, Title: before.Title, Lane: before.Lane,
		StartMove: dateMove(before.Start, after.Start),
		DueMove:   dateMove(before.Due, after.Due),
	}
	if m.StartMove == nil && m.DueMove == nil {
		return nil
	}
	return m
}

func dateMove(from, to *time.Time) *DateMove {
	if from == nil || to == nil || from.Equal(*to) {
		return nil
	}
	// UTC on both sides: a plan is emitted as JSON before any Save normalizes
	// it, and a row whose `to` carried the board zone beside a UTC `from` read
	// as two calendars.
	return &DateMove{From: from.UTC(), To: to.UTC()}
}

// AnchorPlan is what an `epic set --anchor` / `--clear-anchor` would do
// (PlanAnchor) or did (EpicSet's report): the day before and after, the delta
// in calendar days, the followers whose dates move, and the ones deliberately
// left alone. Every slice is [] not null.
type AnchorPlan struct {
	Epic string `json:"epic"`
	From string `json:"from"` // "" on a first set
	To   string `json:"to"`   // "" on a clear
	Days int    `json:"days"` // 0 on a first set, a clear, or the same day
	// Moves are the open followers, each with the dates that shift by Days.
	Moves []TaskMove `json:"moves"`
	// Kept are the followers in the done lane: their dates are history and stay
	// where the close left them, whatever the epic's day does.
	Kept []string `json:"kept"`
	// Followers are the open followers a CLEAR leaves pointing at an epic with
	// no anchor — disclosed here and by lint's anchor-unset, never silently
	// unmarked (the pointer is theirs to drop). Empty on a set.
	Followers []string `json:"followers"`
}

func newAnchorPlan(epic string) *AnchorPlan {
	return &AnchorPlan{Epic: epic, Moves: []TaskMove{}, Kept: []string{}, Followers: []string{}}
}

// PlanAnchor is the read behind `epic set --anchor`'s preview: the plan the
// write would apply, computed the same way EpicSet computes it, so what the
// preview shows is what --yes writes, and a board that write is refused on
// refuses the preview. ref resolves like every epic reference.
func (a *App) PlanAnchor(ref, date string) (*AnchorPlan, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	id, err := a.resolveEpicIn(ref, epics)
	if err != nil {
		return nil, a.epicSubjectMiss(ref, taskUse{cmd: "set", flags: []string{"--anchor"}}, err)
	}
	e := findEpic(epics, id)
	if e == nil {
		return nil, core.NotFound(id)
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	plan, err := a.planAnchorIn(idx, e, date)
	if err != nil || len(plan.Moves) == 0 { // with nothing to move, the write saves no task
		return plan, err
	}
	if err := a.checkEpicIDs(); err != nil {
		return nil, err
	}
	return plan, a.refuseUnwritable(idx, nil, nil)
}

// planAnchorIn computes the move for setting e's anchor to date against the
// loaded index. A first set (the epic had no day) and a same-day set move
// nothing: the dates the followers already carry ARE their offsets from the day
// being declared. Otherwise every open follower shifts by the day delta
// (moveFollower), a done follower is kept, and a follower the write could not
// move — neither a start nor a due, or a repeat rule — refuses the whole plan
// up front, naming every such id, so the operator fixes them in one pass rather
// than one per retry.
func (a *App) planAnchorIn(idx *core.Index, e *core.Epic, date string) (*AnchorPlan, error) {
	day, err := core.ParseAnchor(date)
	if err != nil {
		return nil, core.Validationf(e.ID, "--anchor %s", strings.TrimPrefix(err.Error(), "anchor "))
	}
	plan := newAnchorPlan(e.ID)
	plan.From, plan.To = e.Anchor, day.Format(core.AnchorLayout)
	if e.Anchor == "" || e.Anchor == plan.To {
		return plan, nil
	}
	days, err := core.AnchorDays(e.Anchor, plan.To)
	if err != nil {
		// The STORED day is what failed to parse — a hand-edit lint already
		// names (anchor-invalid). No delta exists to move the followers by.
		return nil, core.Validationf(e.ID, "epic %s carries anchor %q, which is not a calendar day (%s), so there is no delta to move its followers by — clear it first (`furrow epic set %s --clear-anchor`), then set the day", e.ID, e.Anchor, core.AnchorSpelling, e.ID)
	}
	plan.Days = days
	var undated, repeating []string
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Follows != e.ID {
			continue
		}
		switch {
		case t.Lane == a.Cfg.DoneLane:
			plan.Kept = append(plan.Kept, t.ID)
		case t.Undated():
			undated = append(undated, t.ID)
		case t.Repeat != "":
			repeating = append(repeating, t.ID)
		default:
			m, err := a.moveFollower(t, days)
			if err != nil {
				return nil, err
			}
			if m != nil {
				plan.Moves = append(plan.Moves, *m)
			}
		}
	}
	if len(undated)+len(repeating) > 0 {
		return nil, followerRefusalErr(e.ID, undated, repeating)
	}
	return plan, nil
}

// moveFollower is one follower's row: each date it carries, moved by days
// calendar days on its own wall clock (dateField.shiftDays), so a 13:20 stays
// 13:20 across a DST boundary. It writes nothing.
//
// The two dates can cross on the way: a clock the target day skips lands later
// and the clock after it does not, and of an hour that happens twice only one
// is left. The start then takes the due's instant, as an occurrence's does
// (occurrenceDates): the move must not be refused, nor leave a start after its
// due, for an order nobody wrote. A pair that had crossed before the move (a
// merge can land one) keeps its distance.
func (a *App) moveFollower(t *core.Task, days int) (*TaskMove, error) {
	after := core.CloneTask(*t)
	for _, f := range []dateField{startField, dueField} {
		x := f.of(t)
		if x == nil {
			continue
		}
		moved := f.shiftDays(*x, days, a.loc())
		if err := f.storable(moved, t.ID, fmt.Sprintf("moving %s's %s by %+dd", t.ID, f.name, days)); err != nil {
			return nil, err
		}
		f.put(&after, &moved)
	}
	if after.StartAfterDue() && !t.StartAfterDue() {
		due := *after.Due
		after.Start = &due
	}
	return MoveOf(t, &after), nil
}

// followerRefusalErr is the all-or-nothing refusal of an anchor move: a
// follower with no date, or one that repeats, cannot be moved, and moving the
// rest around it would leave the epic's followers on two different days. Only
// a hand-edit or a merge can produce either state (the task write paths refuse
// both), and lint names them (anchor-undated, anchor-on-repeat) before this
// does; details carries each list so the fix is one selection.
func followerRefusalErr(epic string, undated, repeating []string) *core.Error {
	sort.Strings(undated)
	sort.Strings(repeating)
	var parts []string
	details := map[string]any{}
	if len(undated) > 0 {
		parts = append(parts, fmt.Sprintf("%d with no start and no due (%s)", len(undated), strings.Join(undated, ", ")))
		details["undated"] = undated
	}
	if len(repeating) > 0 {
		parts = append(parts, fmt.Sprintf("%d repeating (%s)", len(repeating), strings.Join(repeating, ", ")))
		details["repeating"] = repeating
	}
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation, Subject: epic,
		Msg: fmt.Sprintf("%d follower(s) of %s cannot be moved — %s — and the move is all-or-nothing; give them a date, or drop the pointer or the rule, first (`furrow lint --code anchor-undated --code anchor-on-repeat` lists them)",
			len(undated)+len(repeating), epic, strings.Join(parts, "; ")),
		Details: details,
	}
}

// anchorFollowers lists the open tasks whose Follows names epic, in index
// order — the disclosure a clear owes.
func (a *App) anchorFollowers(idx *core.Index, epic string) []string {
	ids := []string{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Follows == epic && t.Lane != a.Cfg.DoneLane {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// applyAnchorMoves writes the plan's moves into the loaded index: each
// follower takes its shifted dates and the batch's one `updated` instant. It
// saves nothing; the caller owns the store write.
func applyAnchorMoves(idx *core.Index, plan *AnchorPlan, now time.Time) {
	for _, m := range plan.Moves {
		t, i := idx.Find(m.ID)
		if i < 0 {
			continue
		}
		if m.StartMove != nil {
			to := m.StartMove.To
			t.Start = &to
		}
		if m.DueMove != nil {
			to := m.DueMove.To
			t.Due = &to
		}
		t.Updated = now
	}
}

// revertAnchorMoves puts every moved date back — the best-effort undo of
// applyAnchorMoves when the epic's own save failed after the followers landed.
func revertAnchorMoves(idx *core.Index, plan *AnchorPlan) {
	for _, m := range plan.Moves {
		t, i := idx.Find(m.ID)
		if i < 0 {
			continue
		}
		if m.StartMove != nil {
			from := m.StartMove.From
			t.Start = &from
		}
		if m.DueMove != nil {
			from := m.DueMove.From
			t.Due = &from
		}
	}
}

// resolveAnchorRef resolves a task-side `--follows` value: the epic it names,
// which must exist, and whether it already carries a day (dated). A value
// that parses as a calendar day is the likeliest slip (the day is what the
// epic's own `epic set --anchor` takes), so that miss says where the day goes.
//
// An undated epic is NOT refused here: its remedy is a write to another object
// (the epic), so the callers refuse it (undatedBoxErr) after the refusals of
// the task's own — a set after every one of them, right
// before the write (Set's post hook, SetMany after its loop, which a
// selection's preview runs too); an empty selection, which reaches no write,
// in VetAnchorDay; an add after the
// spec's missing date and repeat rule (validateAddSpec). Refused first, it sent
// the operator to date the epic only for the retry to refuse on the task.
func (a *App) resolveAnchorRef(ref string, epics []core.Epic) (id string, dated bool, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false, core.Validationf("", "--follows needs an epic (the epic whose day this task's dates follow); use --clear-follows to remove one")
	}
	id, err = a.resolveEpicIn(ref, epics)
	if err != nil {
		if _, perr := core.ParseAnchor(ref); perr == nil {
			return "", false, core.Validationf("", "--follows on a task names the EPIC whose day the task's dates follow (an epic id or ref), not the day itself — the day lives on the epic: `furrow epic set <epic> --anchor %s`, then `--follows <epic>` here", ref)
		}
		return "", false, err
	}
	e := findEpic(epics, id)
	if e == nil {
		return "", false, core.NotFound(id)
	}
	return id, e.Anchor != "", nil
}

// undatedBoxErr is `--follows` naming an epic that has no day yet: a task cannot
// follow a day the epic has not declared, and declaring it is one command.
// Judged after the task's own refusals (see resolveAnchorRef).
func undatedBoxErr(id string) *core.Error {
	return core.Validationf("", "epic %s has no anchor yet — give the epic its day first: `furrow epic set %s --anchor <%s>`", id, id, core.AnchorSpelling)
}

// undatedAnchorErr is `--follows` on a task the write leaves with neither a
// start nor a due: a pointer with nothing to move. Refused all-or-nothing like
// a batch miss, every undated id in details.undated; subject is the task when
// there is exactly one.
func undatedAnchorErr(undated []string, total int) *core.Error {
	return refusedBatchErr(undated, total, "undated", "would have no start and no due to follow the anchor with — nothing was set; narrow the selection to dated tasks (-q has:due, or -q has:start) or give them a date in the same write (--start <date>, --due <date>)")
}

// anchoredRepeatErr is `--repeat` on a task that FOLLOWS an epic's day: the
// same invariant seen from the other side, so the remedy names the pointer
// (--clear-follows), not the rule the caller just asked for. Ids in
// details.followers.
func anchoredRepeatErr(anchored []string, total int) *core.Error {
	return refusedBatchErr(anchored, total, "followers", "follow an epic's day, and a series follows its own repeat_anchor, not an epic's — nothing was set; narrow the selection (-q no:follows) or drop the pointer in the same write (--clear-follows)")
}

// repeatingAnchorErr is `--follows` on a task that repeats: a series follows
// its own repeat_anchor, and an epic's day moving would shift this occurrence
// alone. Same all-or-nothing shape, ids in details.repeating.
func repeatingAnchorErr(repeating []string, total int) *core.Error {
	return refusedBatchErr(repeating, total, "repeating", "repeat, and a series follows its own repeat_anchor, not an epic's day — nothing was set; narrow the selection (-q no:repeat) or drop the rule in the same write (--clear-repeat)")
}
