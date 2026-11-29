package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/config"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/recur"
)

// RepeatReport is what a close says about the series it advanced.
//
// The shape is the SAME whether an occurrence was generated or the series
// ended, because the alternative — omitting the key at the end — would leave a
// machine unable to tell "this task does not repeat" (no key at all) from "this
// was the last occurrence". Created and Due are null exactly when Completed;
// Skipped is reported either way, since a late close is what runs a bounded
// series out.
//
// Settled is set ONLY when a bare-date series settled a day later than the
// due's day, as that day's 23:59:59 in RFC 3339 UTC, and is null otherwise: a
// close on or before the due's own day, and every timed series. That later
// day is the day of the close (repeatWindow owns the rule; this only reports
// it), so an occurrence on it is neither created nor counted in Skipped —
// without the field a late close consumed it in silence (t-z2qt). The human
// receipt ends `— settled through <day>` on the same condition.
type RepeatReport struct {
	Created   *string    `json:"created"` // the occurrence's id; null when the series ended
	Due       *time.Time `json:"due"`     // the occurrence's promised instant; null when the series ended
	Skipped   int        `json:"skipped"` // occurrences that lapsed between the one this close settled and the close
	Completed bool       `json:"completed"`
	Settled   *time.Time `json:"settled"` // the later day a bare-date close settled, at its 23:59:59; null otherwise
}

// bodyLinkLine matches a body's leading `[[t-xxxx]]` back-link and nothing else,
// so an occurrence replaces the previous occurrence's link instead of stacking one
// more on top of it every cycle.
var bodyLinkLine = regexp.MustCompile(`^previous: \[\[[^\]\s]+\]\]\s*$`)

// repeatOnClose advances the series when a task carrying a recurrence rule is
// about to enter the done lane, and reports what it did. It returns (nil, nil)
// for every other write, which is almost all of them.
//
// It must be called BEFORE the note of this close is appended to the body (the
// occurrence copies the body as it stood, and a completion note belongs to the
// occurrence that earned it) and before applyLane stamps Closed.
//
// The rule is CONSUMED: the predecessor loses Repeat and RepeatAnchor whatever
// the outcome, and the occurrence — if there is one — carries them. That is what
// makes closing idempotent. furrow's no-op detection compares a task's own
// shard bytes, so it structurally cannot see that a close already minted a
// occurrence in another file; a predecessor that kept its rule would mint a
// second one on every reopen-then-close. With the rule held by exactly one task
// at a time, a re-close has nothing to act on.
// It writes NOTHING — not the index, not a body file. core.Index holds tasks BY
// VALUE, so appending the occurrence can move the backing array and invalidate
// every *core.Task the caller is holding, including the one being closed; and a
// body written here would outlive a later refusal, leaving a file on disk for a
// task that never existed, which only a human could find and remove. The
// occurrence and its prose therefore come back PENDING, for the caller to flush
// once the whole write is known to succeed.
func (a *App) planRepeat(idx *core.Index, t *core.Task, was, lane string, now time.Time, reserved map[string]bool) (*RepeatReport, *pendingOccurrence, error) {
	// A TRANSITION into the done lane, not the mere fact of ending there. A task
	// that is ALREADY closed cannot be closed again, and `set <closed-id> -s done
	// --repeat X` would otherwise arm a rule and immediately spend it — minting a
	// fresh occurrence on every invocation, from a task nothing is working on.
	if lane != a.Cfg.DoneLane || was == a.Cfg.DoneLane || t.Repeat == "" {
		return nil, nil, nil
	}
	if a.Cfg.DefaultLane == a.Cfg.DoneLane {
		// bindRepeat refuses this at bind time, but the board's config can change
		// afterwards — and an occurrence born in the done lane is closed at birth
		// holding a live rule, which kills the series in silence.
		return nil, nil, core.Validationf(t.ID, "this board's default lane (%q) is its done lane, so the next occurrence would be closed at birth — fix [lanes].default, or drop the rule with `furrow set %s --clear-repeat`", a.Cfg.DefaultLane, t.ID)
	}
	if t.Due == nil {
		// Without a due there is nothing to advance FROM: the search would fall
		// back to the wall clock and hand back the occurrence just closed, which
		// is defect #1's failure mode with no signal at all. Only a shard furrow
		// did not write can reach this; `lint` names it as repeat-invalid.
		return nil, nil, core.Validationf(t.ID, "task %s carries a repeat rule with no due, so the occurrence being closed has no date to advance from — rebind it with `furrow set %s --repeat <rule> --due <date>`, or drop it with `furrow set %s --clear-repeat`", t.ID, t.ID, t.ID)
	}
	if t.RepeatAnchor == nil {
		// Only reachable from a shard furrow did not write: every write path
		// binds the two together. Refusing beats inventing an anchor, which
		// would silently re-lattice the whole series on a guess.
		return nil, nil, core.Validationf(t.ID, "task %s carries a repeat rule with no repeat_anchor, so the series has no start to expand from — rebind it with `furrow set %s --repeat <rule> --due <date>`, or drop it with `furrow set %s --clear-repeat`", t.ID, t.ID, t.ID)
	}

	rule := t.Repeat
	anchorUTC := *t.RepeatAnchor

	after, lo, hi, settled := a.repeatWindow(t, now)
	// What lapsed while the task sat open: the occurrences strictly between the
	// one this close settles and the day (or instant) of the close — never the
	// settled day's own point, never one still ahead. Reported on completion
	// too, since a late close is exactly what runs a bounded series out.
	skipped, err := recur.CountBetween(rule, anchorUTC, lo, hi, a.loc())
	if err != nil {
		return nil, nil, unexpandableRule(t.ID, err)
	}
	next, ok, err := recur.Next(rule, anchorUTC, after, a.loc())
	if err != nil {
		return nil, nil, unexpandableRule(t.ID, err)
	}
	if !ok {
		return &RepeatReport{Completed: true, Skipped: skipped, Settled: settled}, nil, nil
	}

	// `reserved` carries the ids the SAME batch already handed out. The draw
	// (uniqueIDExcluding) consults only stored ids — the index and archive/ — and
	// a pre-pass plans every occurrence before any of them is inserted, so
	// without this, two occurrences in one batch could draw the same id, which
	// Save then refuses (core.CheckUniqueIDs).
	id, err := a.uniqueIDExcluding(idx, reserved)
	if err != nil {
		return nil, nil, err
	}
	if reserved != nil {
		reserved[id] = true
	}
	body, err := a.Store.LoadBody(t.ID)
	if err != nil {
		return nil, nil, err
	}

	due := next.UTC()
	// Everything carries over except what the close settles (closed, reviewed),
	// what the rule computes (due), what belonged to THIS occurrence's run
	// (deps — a satisfied edge is not a promise about the next cycle), and its
	// POSITION: priority is relative to a lane, and the occurrence is born in a
	// different one, so insertOccurrences appends it there exactly as `add` would
	// — a copied number tied an existing task in the default lane and sorted
	// ahead of it.
	occurrence := core.Task{
		ID: id, Title: t.Title, Status: a.Cfg.DefaultLane,
		Value: cloneIntp(t.Value), Effort: cloneIntp(t.Effort),
		Labels:    append([]string(nil), t.Labels...),
		Repos:     append([]string(nil), t.Repos...),
		Deps:      nil,
		Refs:      append([]string(nil), t.Refs...),
		Checklist: resetChecklist(t.Checklist),
		Created:   now, Updated: now, Body: core.BodyPath(id),
		Epic: t.Epic, Due: &due,
		Repeat: rule, RepeatAnchor: &anchorUTC,
	}
	// The copied prose keeps pointing at the PREDECESSOR's attachments. Copying
	// them per cycle was the obvious answer and the wrong one: it duplicates
	// every blob into the shared board's git history once per occurrence,
	// forever. `archive` leaves behind any asset a live body still references
	// instead, so one copy serves the whole series.
	return &RepeatReport{Created: &id, Due: &due, Skipped: skipped, Settled: settled},
		&pendingOccurrence{task: occurrence, body: occurrenceBody(body, t.ID)}, nil
}

// unexpandableRule is the close's refusal of a stored rule the expander turns
// away (recur.Valid's whole class, which lint reports as repeat-invalid). It
// carries the remedy the no-due and no-anchor refusals carry: the task keeps
// its due, so a rebind needs only the rule.
func unexpandableRule(id string, err error) error {
	return core.Validationf(id, "%v; rebind it with `furrow set %s --repeat <rule>`, or drop it with `furrow set %s --clear-repeat`", err, id, id)
}

// repeatWindow is what a close settles and what it jumped: the instant the
// search for the next occurrence starts from, the open interval (lo, hi)
// whose occurrences lapsed while the task sat open, and settled — the later
// day a bare-date close settled, nil whenever RepeatReport.Settled is null. It
// EXPANDS nothing and writes nothing, so a dry run can ask the same question a
// close does.
//
// Search from the occurrence being SETTLED, not from the wall clock. A bare
// `--due 2026-09-11` binds 23:59:59 local, so a close at 14:32 that asked for
// "the first occurrence after now" was handed back TODAY — the very instant
// just completed — and the series advanced only when the operator was late.
// A daily chore could never be cleared for the day, and a COUNT-bounded one
// could never spend its count.
//
// What a close settles depends on what the operator promised. A bare-date
// series (its anchor is the end of a day in the board's calendar) promises
// DAYS, so the close settles the whole board-calendar day of the later of
// now and the due: the day the work was done, or the day it was promised
// for while that is still ahead. Two failure modes of an instant rule fall out of
// that. A snooze (`set --due +1d`, the remedy `due-overdue` itself prints)
// lands the due off-lattice at 17:20, and "the first occurrence after
// 17:20" was that day's own 23:59:59 point. And a chore closed one
// afternoon late got an occurrence due that same night, which the next
// afternoon's close was late for again — every close late, forever, with a
// due-overdue ERROR on the board's gate each day. Settling the day heals
// the chain after one late close. Its cost is deliberate and documented: a
// close just past midnight settles the NEW day, so closing yesterday's
// daily at 00:10 consumes today's (re-date the occurrence with `set <id>
// --due <today>` when that is not what was meant).
//
// A timed series (`--due …T21:00`) promises INSTANTS and is settled as
// written: a close at 17:00 must not consume tonight's 21:00, so now stays
// an instant there.
//
// Day boundaries are the board's calendar. On a board that declares none,
// WHICH day a close settles depends on the closing machine's zone — the
// reason `lint` errors repeat-no-timezone on a shared board.
func (a *App) repeatWindow(t *core.Task, now time.Time) (after, lo, hi time.Time, settled *time.Time) {
	// A bare-date series is one whose anchor is the END of its day in the
	// board's calendar (recur.DayEnd): 23:59:59, or the earlier second a zone
	// leaves the day whose last one it skips. Read off the clock 23:59:59 alone,
	// a series bound on such a day ran as a timed one — no day settled, and a
	// late close counting the settled day's own occurrence as skipped.
	if recur.DayEnd(*t.RepeatAnchor, a.loc()) {
		loc := a.loc()
		dueDay, settledDay := t.Due.In(loc), t.Due.In(loc)
		if now.After(*t.Due) {
			settledDay = now.In(loc)
		}
		// The wall-clock construction parseDueAt binds with — never next-midnight
		// minus a nanosecond or due+24h-1s, both of which misbehave on the days
		// a zone skips or repeats an hour. recur.Wall, as there: the end of a day
		// has to be the instant that day's occurrence is read at, or the close
		// hands the settled day back or steps over the next one.
		after = recur.Wall(settledDay.Year(), settledDay.Month(), settledDay.Day(), 23, 59, 59, 0, loc)
		lo = recur.Wall(dueDay.Year(), dueDay.Month(), dueDay.Day(), 23, 59, 59, 0, loc)
		// dayStart rather than a midnight, for the reason the comment just above
		// gives: on a day whose local midnight the zone skips, time.Date lands on
		// 23:00 the day BEFORE, and the lapse window then stops an hour early —
		// dropping the occurrence that fell at 23:59:59 the previous evening and
		// under-reporting `skipped` by one.
		hi = dayStart(settledDay.Year(), settledDay.Month(), settledDay.Day(), loc)
		// after and lo are the same recur.Wall of their own days, so they differ
		// exactly when the close settled a later day than the due's.
		if after.After(lo) {
			end := after.UTC()
			settled = &end
		}
	} else {
		after = now
		if t.Due.After(after) {
			after = *t.Due
		}
		lo, hi = *t.Due, after
	}
	return after, lo, hi, settled
}

// repeatPreview is what a DRY RUN can say about the series a close would
// advance: whether an occurrence follows, or whether the series would end
// there. Both false means there is nothing to say — the task does not repeat,
// or its rule is one the close would REFUSE, and a preview promises nothing it
// cannot expand.
//
// The presence of a rule is not the question, though it reads like one: a
// bounded rule's LAST occurrence carries `repeat` exactly like every other, so
// a preview that tested the field announced an occurrence the apply then did not
// create. Expanding is free — recur.Next is pure, and the close runs the same
// call over the same window.
func (a *App) repeatPreview(t *core.Task, now time.Time) (creates, completes bool) {
	if t.Repeat == "" || t.Due == nil || t.RepeatAnchor == nil {
		return false, false
	}
	after, _, _, _ := a.repeatWindow(t, now)
	_, ok, err := recur.Next(t.Repeat, *t.RepeatAnchor, after, a.loc())
	if err != nil {
		return false, false
	}
	return ok, !ok
}

// pendingOccurrence is a generated occurrence that has not been committed yet:
// the task to insert and the prose to write, both held until the caller knows
// the whole write succeeds.
type pendingOccurrence struct {
	task core.Task
	body string
}

// flushOccurrences inserts the generated occurrences and writes their bodies. It
// must run after the LAST thing that can refuse and immediately before the index
// is saved: every *core.Task pointer the caller held is dead by then (the insert
// can move the index's backing array), and nothing is left on disk if an earlier
// step refused.
func (a *App) flushOccurrences(idx *core.Index, pending []*pendingOccurrence) error {
	if err := a.writeOccurrenceFiles(pending); err != nil {
		return err
	}
	a.insertOccurrences(idx, pending)
	return nil
}

// writeOccurrenceFiles puts the generated prose on disk, all of it in one store
// write. It is the only half that can FAIL; a caller that also appends a
// closing note composes the note into the same batch instead (moveMany's note
// argument), since a note is not idempotent and a failure after one had landed
// would leave it on the body and duplicate it on every retry.
func (a *App) writeOccurrenceFiles(pending []*pendingOccurrence) error {
	return a.saveBodies(occurrenceBodies(pending))
}

// occurrenceBodies is the id -> body map of the generated occurrences, the
// shape a batch prose write takes; nil entries (a task that does not repeat)
// contribute nothing.
func occurrenceBodies(pending []*pendingOccurrence) map[string]string {
	bodies := map[string]string{}
	for _, p := range pending {
		if p != nil {
			bodies[p.task.ID] = p.body
		}
	}
	return bodies
}

// insertOccurrences adds the generated occurrences to the index. In-memory and
// infallible by construction, so it can run at the last possible moment — after
// every *core.Task pointer the caller held is dead, since inserting can move
// core.Index's backing array.
//
// The priority is assigned HERE, one insert at a time, not in planRepeat: a
// batch plans every occurrence before any is inserted, so a number computed
// there would be the same for all of them — the tie this exists to avoid.
func (a *App) insertOccurrences(idx *core.Index, pending []*pendingOccurrence) {
	for _, p := range pending {
		if p != nil {
			p.task.Priority = idx.NextPriority(p.task.Status, a.Cfg.PriorityDefault, a.Cfg.PriorityStep)
			idx.Add(p.task)
		}
	}
}

// consumeRepeat strips the rule from the task the close is settling. Always
// paired with planRepeat: whether the series continues or ended, the closed
// occurrence stops carrying it, and that is what makes a re-close inert.
func consumeRepeat(t *core.Task) {
	t.Repeat = ""
	t.RepeatAnchor = nil
}

// occurrenceBody is the predecessor's prose with a back-link on top. A leading
// link from the PREVIOUS occurrence is replaced rather than pushed down, so a
// body that has recurred a hundred times still opens with exactly one link.
//
// The line carries a literal `previous: ` marker, and ONLY that shape is
// replaced. A bare leading `[[t-…]]` is something an operator may well have
// written — a pointer to the task this one came out of — and overwriting it
// destroyed their link while leaving the prose that referred to it.
func occurrenceBody(body, prevID string) string {
	link := "previous: [[" + prevID + "]]"
	head, rest, _ := strings.Cut(body, "\n")
	if bodyLinkLine.MatchString(head) {
		return link + "\n" + rest
	}
	if strings.TrimSpace(body) == "" {
		return link + "\n"
	}
	return link + "\n\n" + body
}

// resetChecklist copies the items with every box unchecked: the steps are the
// chore's, the ticks were this occurrence's.
func resetChecklist(items []core.ChecklistItem) []core.ChecklistItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]core.ChecklistItem, len(items))
	for i, it := range items {
		out[i] = core.ChecklistItem{Text: it.Text, Done: false}
	}
	return out
}

// bindRepeat compiles an operator spelling onto a task and anchors it.
//
// The anchor is the task's CURRENT due, which is why every caller applies the
// `--due` of the same write first: `add --due <d> --repeat <r>` and `set --due
// <d> --repeat <r>` must mean the same thing as doing the two in either order.
// A rule with no due is refused rather than anchored on now — a shard whose
// stored anchor was invented is a shard that lies about what the operator asked
// for, and the series would silently re-lattice the first time it was touched.
//
// subject tags a refusal: the task's id on `set` (it exists), "" on `add` and
// an import — the id is minted before the rule is checked, and a refusal that
// named it handed a tool an id no shard or body would ever carry (t-qps2).
func (a *App) bindRepeat(subject string, t *core.Task, spec string) error {
	line, err := a.compileRepeat(subject, spec)
	if err != nil {
		return err
	}
	if t.Due == nil {
		return core.Validationf(subject, "--repeat needs a --due: the date of the FIRST occurrence is what the rule counts from")
	}
	if err := recur.Bindable(line, *t.Due, a.loc()); err != nil {
		// An UNTIL on a day before the due's ends the series before it starts,
		// and "no occurrence after the first one" reads exactly like a series of
		// one, so the cause is named (t-ny6w). It is judged by DAY in the board
		// calendar, not by instant: an until on the due's own day — at any clock
		// that day has, or the very stamp furrow prints for the due — is a series
		// of one, and an instant compare there named an until "before" a due
		// printed at the same minute. The day is the one the expander reads: a raw
		// DATE or floating UNTIL parses as UTC midnight (rrule-go), which west of
		// UTC is the previous evening, and the stamp says so. Any other refusal
		// keeps its own text.
		loc := a.loc()
		day := func(x time.Time) time.Time {
			y, m, d := x.In(loc).Date()
			return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		}
		if until, ok := recur.Until(line); ok && errors.Is(err, recur.ErrNothingLeft) && day(until).Before(day(*t.Due)) {
			return core.Validationf(subject, "the rule ends (until %s) before the series starts (its due, %s), so it has nothing to repeat — the until has to fall after the due",
				until.In(loc).Format(core.TimeLayout), t.Due.In(loc).Format(core.TimeLayout))
		}
		return core.Validationf(subject, "%v", err)
	}
	t.Repeat = line
	anchor := *t.Due
	t.RepeatAnchor = &anchor
	return nil
}

// compileRepeat is bindRepeat's task-free half: the spelling and the board's
// lane shape, judged without a task — so a selection's preview can refuse a
// rule the apply would refuse (VetSet), and the single-id path reports the
// same error.
func (a *App) compileRepeat(subject, spec string) (string, error) {
	if strings.TrimSpace(spec) == "" {
		return "", core.Validationf(subject, "--repeat needs a rule (e.g. `monthly on 15`, `every 2 weeks on mon,thu`); use --clear-repeat to remove one")
	}
	if a.Cfg.DefaultLane == a.Cfg.DoneLane {
		// The occurrence is born in the default lane. If that IS the done lane it
		// would be closed at birth holding a live rule — the state `add -s done
		// --repeat` refuses — and nothing would ever fire it.
		return "", core.Validationf(subject, "this board's default lane (%q) is its done lane, so a generated occurrence would be closed at birth — recurrence needs a board whose [lanes].default is open", a.Cfg.DefaultLane)
	}
	line, err := recur.Compile(spec, func(text string) (time.Time, error) {
		return parseDueAt(text, a.Clock.Now(), a.loc())
	})
	if err != nil {
		return "", core.Validationf(subject, "%v", err)
	}
	return line, nil
}

// RepeatWarnings returns what is worth saying at bind time, and nothing when
// there is nothing to say.
//
// Both notes describe a rule that is legal, RFC-correct, and almost never what
// the operator meant — so neither is an error, and neither is silent:
//
//   - A day of the month past 28 is answered by RFC 5545 with a SKIP of the
//     period that lacks it: `monthly on 31` lands 7 times a year, and a rule
//     landing on February 29 lands once in four. The leap-day one needs the
//     note most — its feedback loop is four years long. A 5th weekday is the
//     same skip: `monthly on 5th fri` lands 4 or 5 times a year.
//   - An anchor the rule does not land on stands OUTSIDE the series
//     (recur.OffLattice), so a `for n times` rule hands out n occurrences AFTER
//     it — one task more than the count reads like.
//
// Both can fire on one bind (`monthly on 31` anchored on the 15th), which is
// why this is a slice: they are independent facts about the same rule, and
// picking one would leave the other to be discovered by a close.
//
// Each string is the bare message: the stderr `note: ` is the CLI's framing,
// and --json's `repeat_warnings` carries the message alone.
func (a *App) RepeatWarnings(t *core.Task) []string {
	if t.Repeat == "" || t.RepeatAnchor == nil {
		return nil
	}
	// The anchor is stored UTC but the series is expanded in the BOARD's
	// calendar, so the day these ask about has to be read there too — otherwise
	// the notes are inverted on any board whose offset crosses a date boundary.
	// Every recur entry point takes the calendar itself; the local anchor here
	// is only for the wording.
	anchor := t.RepeatAnchor.In(a.loc())
	var out []string
	if skip, ok := recur.Skips(t.Repeat, *t.RepeatAnchor, a.loc()); ok {
		out = append(out, skipNote(t.Repeat, anchor, skip, a.loc()))
	}
	if first, ok := recur.OffLattice(t.Repeat, anchor, a.loc()); ok {
		at, own := anchor.Format(core.TimeLayout), first.Format(core.TimeLayout)
		if n, counted := recur.Count(t.Repeat); counted {
			out = append(out, fmt.Sprintf("the anchor %s is not a date this rule lands on, so it is one occurrence OUTSIDE the series and the rule's count of %d hands out %d MORE after it; the rule's own first date is %s, and anchoring there folds it in",
				at, n, n, own))
		} else {
			out = append(out, fmt.Sprintf("the anchor %s is not a date this rule lands on, so it is one occurrence OUTSIDE the series; the rule's own first date is %s, and anchoring there folds it in",
				at, own))
		}
	}
	return out
}

// SetRepeatWarnings is what a `set` owes about the series it touched, and
// nothing when there is nothing to say — which is nearly every write. t is the
// task as the write LEFT it, so a write that also closed it (the rule handed
// on) or dropped the rule has no series left to speak about; was is the due it
// carried BEFORE the write (nil when unknown), the one fact the shard no longer
// holds.
//
// A write that BOUND a rule owes the bind-time notes (RepeatWarnings). A write
// that only re-dated a repeating task owes one more, when the `--due` was an
// absolute date and either the series does not land on it or it carried this
// occurrence past others.
//
// `--due` alone moves THIS occurrence and never the series — the snooze must
// not re-lattice every occurrence after it — so such a write does exactly what
// the help says. It is also misread two ways. A clock typed onto a whole-day
// chore reads as though the series now runs at that clock: the row says
// `due … 11:00  repeats`, the next close hands back 23:59, and by then it
// looks like a defect (t-6n5v was nearly filed as one). And a date further on
// reads as a deadline the series keeps: the occurrences between are never
// created, a close hands back the one after the new date, and the date is gone
// with it (t-fq40). The moment to say so is the write.
//
// The offsets stay silent. `+1d` and `--due-shift` are deltas, and nobody
// defines a series or a deadline with a delta; a note on every snooze would be
// noise on the one remedy `due-overdue` prints. So does a date the series
// lands on with nothing between: moving to the next slot leaves nothing to
// misread.
func (a *App) SetRepeatWarnings(t *core.Task, o SetOpts, was *time.Time) []string {
	if o.Repeat != nil {
		return a.RepeatWarnings(t)
	}
	if o.Due == nil || o.ClearDue {
		return nil
	}
	if w := a.reDatedNote(t, *o.Due, was); w != "" {
		return []string{w}
	}
	return nil
}

// reDatedNote is the one sentence a re-dated occurrence owes: that only this
// occurrence moved, the occurrences it was carried past (none are created),
// what a close will hand back, and — when the series never lands on the new
// date — the write that moves the series instead. "" when there is nothing to
// say (see SetRepeatWarnings for the cases).
//
// The date it names is what a close NOW would mint — the same window a close
// and a dry run ask about (repeatWindow) — because that is the fact the
// operator has to see to disbelieve: the clock they typed is not on it, and
// the occurrences before it are not coming.
//
// The occurrences passed over are counted from the old due — the slot it
// stood for — not from where a close now would start: the sentence says what
// lies between the two dates, and an overdue task moved ahead also loses the
// lapse a late close would have reported as `skipped`. A deadline is answered
// by where it belongs, since no write to this task can keep one across
// occurrences.
//
// The remedy is spelled out in full, stored rule included. The shard keeps the
// compiled RRULE and not the spelling the operator typed, so "bind it again"
// without the line sends them to `show` to copy one; and `--repeat` alone is
// not the same write — it anchors on the due the task carries, which after a
// snooze is not a date anyone chose. Two cases cannot be handed a ready-made
// command and are told why instead: a rule that names its own days and does
// not land on this one (binding it here would leave this date outside it, the
// off-lattice case), and — as a clause on the command — a COUNT, which starts
// over from the new anchor. A rule the bind door would refuse from this date
// (recur.Bindable) gets no command: the one printed here was an exit 2.
func (a *App) reDatedNote(t *core.Task, spelling string, was *time.Time) string {
	if t.Repeat == "" || t.RepeatAnchor == nil || t.Due == nil {
		return ""
	}
	spelling = strings.TrimSpace(spelling)
	if _, relative := parseRelativeOffset(spelling); relative {
		return ""
	}
	// The anchor is where a bind starts the series, on the rule's lattice or
	// off it: a due still standing there has not been moved off anything.
	if t.Due.Equal(*t.RepeatAnchor) {
		return ""
	}
	loc := a.loc()
	// An unreadable rule is `lint`'s finding (repeat-invalid), not this note's.
	lands, err := recur.Lands(t.Repeat, *t.RepeatAnchor, *t.Due, loc)
	if err != nil {
		return ""
	}
	now := a.Clock.Now()
	passed := 0
	if was != nil {
		// From the lower edge of the old due's close window — the end of its day
		// on a whole-day series, where a clocked occurrence still stands for that
		// day's slot — and strictly between: the slot the moved occurrence stood
		// for is not one it passed, and a date moved EARLIER passes nothing.
		before := *t
		before.Due = was
		_, from, _, _ := a.repeatWindow(&before, now)
		if passed, err = recur.CountBetween(t.Repeat, *t.RepeatAnchor, from, *t.Due, loc); err != nil {
			return ""
		}
	}
	if lands && passed == 0 {
		return ""
	}
	after, _, _, _ := a.repeatWindow(t, now)
	next, more, err := recur.Next(t.Repeat, *t.RepeatAnchor, after, loc)
	if err != nil {
		return ""
	}
	note := t.ID + " repeats, and --due alone moves THIS occurrence only — "
	if passed > 0 {
		between := fmt.Sprintf("the %d occurrences between its old date and this one are", passed)
		if passed == 1 {
			between = "the occurrence between its old date and this one is"
		}
		note += between + " never created, so a deadline that has to outlast occurrences belongs on another task's due; "
	}
	follows := "a close now completes it (the rule has no later occurrence)"
	if more {
		follows = "a close now mints the next one for " + next.In(loc).Format(core.TimeLayout)
	}
	note += "the series stands where it was: " + follows
	if lands {
		return note
	}
	offer := offerRebind(t, *t.Due, spelling, loc)
	switch {
	case offer.offLattice:
		return note + fmt.Sprintf("; to move the series, bind a rule that lands on this date in the same write (`%s`) — the one it carries, %s, does not",
			offer.command, t.Repeat)
	case offer.refused != nil:
		return note
	}
	return note + fmt.Sprintf("; to move the series here instead, bind the rule again in the same write: `%s`", offer.command) + offer.count
}

// rebindOffer is the write that binds a task's rule again from a date, as a
// note may print it. Exactly one of three: command alone (the rule lands on
// the date; count is the clause a COUNT owes, since it starts over from the
// new anchor), command with offLattice (the rule names its own days and does
// not land there — binding it would leave that date outside the series, so
// the command carries `<rule>` where a rule that lands has to go), or refused
// (recur.Bindable's error — the command would be an exit 2, so there is none).
type rebindOffer struct {
	command    string
	count      string
	offLattice bool
	refused    error
}

// offerRebind is the one judgment behind every printed rebind — a re-dated
// occurrence's (reDatedNote) and a series a calendar change turned timed
// (calendarChangeWarnings) — so the two cannot disagree about which rule a
// date takes. due is the instant the write would bind and spelling the `--due`
// that binds it, both in loc, the calendar the write will run in.
func offerRebind(t *core.Task, due time.Time, spelling string, loc *time.Location) rebindOffer {
	// A zoneless datetime may be spelled with a space; nothing else an absolute
	// due can carry needs quoting.
	if strings.ContainsAny(spelling, " \t") {
		spelling = "'" + spelling + "'"
	}
	if _, off := recur.OffLattice(t.Repeat, due, loc); off {
		return rebindOffer{offLattice: true, command: fmt.Sprintf("furrow set %s --due %s --repeat <rule>", t.ID, spelling)}
	}
	if err := recur.Bindable(t.Repeat, due, loc); err != nil {
		return rebindOffer{refused: err}
	}
	offer := rebindOffer{command: fmt.Sprintf("furrow set %s --due %s --repeat '%s'", t.ID, spelling, t.Repeat)}
	if _, ok := recur.Count(t.Repeat); ok {
		offer.count = " (its COUNT starts over from that date)"
	}
	return offer
}

// calendarChangeWarnings is what a config write that changes the board's
// calendar owes about the series it reclassified: one message per series, and
// nothing when it reclassified none. next is the config as the write leaves it;
// this App still holds the one the board was read under.
//
// The write changes config.toml and no shard, so every anchor is the same
// stored instant read in another zone. A series is bare-date when its anchor
// is a day's end in the board's calendar (recur.DayEnd — the test repeatWindow
// settles by, and not the clock 23:59:59, which a zone can skip). One that was
// a day's end and is not one in the new calendar became a timed series with no
// write to it: a close settles an instant where it settled a day, `show`
// prints a clock nobody typed, and lint has nothing to say, because a timed
// series is legal. The reverse is not reported: a timed anchor reads as a
// day's end elsewhere only when its clock was given to the second.
//
// An undeclared board is read in each machine's own zone, so on either side of
// the change that reading is this machine's alone, and the message says so.
//
// The rebind names the day the task's DUE stood on in the old calendar — the
// occurrence the operator is looking at — not the anchor's, which on a series
// that has advanced is a date long settled. offerRebind judges it in the NEW
// calendar, the one the printed command will run in.
//
// A board whose tasks cannot be read (a layout newer than this binary, a
// shard that does not parse) still takes the write — `config set` is the one
// write that works there — and is told the list could not be made.
func (a *App) calendarChangeWarnings(next *config.Config) []string {
	if next.DueTimezoneName == a.Cfg.DueTimezoneName {
		return nil
	}
	was, now := a.loc(), next.DueTimezone
	if now == nil {
		now = time.Local
	}
	idx, err := a.load()
	if err != nil {
		return []string{fmt.Sprintf("the board's tasks could not be read (%v), so the bare-date series this calendar change turns into timed ones are not listed — `furrow show <id>` prints a series' anchor in the new calendar", err)}
	}
	var out []string
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !liveSeries(t) || t.RepeatAnchor == nil {
			continue
		}
		if !recur.DayEnd(*t.RepeatAnchor, was) || recur.DayEnd(*t.RepeatAnchor, now) {
			continue
		}
		read := fmt.Sprintf("%s read as the end of %s", a.Cfg.DueTimezoneName, t.RepeatAnchor.In(was).Format(dueDateLayout))
		if a.Cfg.DueTimezone == nil {
			read = fmt.Sprintf("this machine's zone read as the end of %s (the board declared no [due].timezone, so another machine may have read it differently)",
				t.RepeatAnchor.In(was).Format(dueDateLayout))
		}
		reads := fmt.Sprintf("%s reads as %s", next.DueTimezoneName, t.RepeatAnchor.In(now).Format(core.TimeLayout))
		if next.DueTimezone == nil {
			reads = fmt.Sprintf("this machine's zone reads as %s (the board declares no [due].timezone now, so another machine may read it differently)",
				t.RepeatAnchor.In(now).Format(core.TimeLayout))
		}
		note := fmt.Sprintf("%s was bound on a bare date and is now a timed series: its anchor is a stored instant, which %s and %s, so a close settles that instant instead of a day",
			t.ID, read, reads)
		if t.Due == nil {
			out = append(out, note)
			continue
		}
		day := t.Due.In(was).Format(dueDateLayout)
		offer := rebindOffer{}
		if due, err := parseDueAt(day, a.Clock.Now(), now); err != nil {
			offer.refused = err
		} else {
			offer = offerRebind(t, due, day, now)
		}
		switch {
		case offer.offLattice:
			note += fmt.Sprintf("; its due stood on %s, which the rule it carries (%s) does not land on, so the write that binds a bare date there needs a rule that does: `%s`",
				day, t.Repeat, offer.command)
		case offer.refused != nil:
			note += fmt.Sprintf("; no rebind from the day its due stood on (%s) is offered: %v", day, offer.refused)
		default:
			note += fmt.Sprintf("; to bind it on a bare date again, from the day its due stood on: `%s`", offer.command) + offer.count
		}
		out = append(out, note)
	}
	return out
}

// skipNote words the skip by the PERIOD that lacks the day, because the remedy
// differs: a month that lacks day 31 is answered by `on last`, a year that
// lacks February 29 is not — `on last` is a monthly spelling, and the rule that
// lands every year is February's last day, which any frequency can name.
func skipNote(line string, anchor time.Time, skip recur.Skip, loc *time.Location) string {
	if skip.Nth != 0 {
		return weekdaySkipNote(line, anchor, skip, loc)
	}
	if skip.Period == recur.Years {
		return fmt.Sprintf("February 29 exists only in leap years, so the rule skips the years without one (RFC 5545)%s; anchoring on February 28, or naming February's last day (`BYMONTH=2;BYMONTHDAY=-1`), lands every year", nextOccurrenceClause(line, anchor, loc))
	}
	// The remedy is `on last`, spelled against whatever rule they typed — naming
	// a full `monthly on last` prescribed a different FREQUENCY to anyone who
	// wrote `every 3 months`.
	return fmt.Sprintf("day %d does not exist in every month, so the rule skips those months (RFC 5545); anchoring on the last day instead (`… on last`) always lands", skip.Day)
}

// weekdaySkipNote is skipNote for a ±5th weekday. The remedy is the weekday
// every month has at the same end: the last one for a 5th, and the first for a
// fifth-to-last, which in a month that has five IS the first.
func weekdaySkipNote(line string, anchor time.Time, skip recur.Skip, loc *time.Location) string {
	day := skip.Weekday.String()
	// The short grammar's weekday names (`fri`) and RRULE's codes (`FR`) are the
	// English name's first three and first two letters.
	short, code := strings.ToLower(day[:3]), strings.ToUpper(day[:2])
	if skip.Period == recur.Years {
		month := skip.Month.String()
		if skip.Nth > 0 {
			return fmt.Sprintf("%s has a 5th %s only in some years, so the rule skips the years without one (RFC 5545)%s; naming its last %s instead (`… on last %s`, or `BYDAY=-1%s` in a raw line) always lands",
				month, day, nextOccurrenceClause(line, anchor, loc), day, short, code)
		}
		return fmt.Sprintf("%s has a fifth-to-last %s only in some years (it is the first %s of a %s that has five), so the rule skips the years without one (RFC 5545)%s; naming its first %s instead (`… on 1st %s`, or `BYDAY=+1%s` in a raw line) always lands",
			month, day, day, month, nextOccurrenceClause(line, anchor, loc), day, short, code)
	}
	if skip.Nth > 0 {
		return fmt.Sprintf("a 5th %s exists in only 4 or 5 months a year, so the rule skips the months without one (RFC 5545); naming the last %s instead (`… on last %s`) always lands",
			day, day, short)
	}
	return fmt.Sprintf("a fifth-to-last %s exists in only 4 or 5 months a year (it is the first %s of a month that has five), so the rule skips the months without one (RFC 5545); naming the first %s instead (`… on 1st %s`) always lands",
		day, day, day, short)
}

// nextOccurrenceClause names the date a skipped-years note is about, because a
// four-year gap is the kind of thing an operator has to SEE to disbelieve —
// `every 3 years` from 2028-02-29 next lands in 2040. Empty when the rule
// cannot say (a stored rule the expander refuses): a note missing its date
// still beats no note.
func nextOccurrenceClause(line string, anchor time.Time, loc *time.Location) string {
	next, ok, err := recur.Next(line, anchor, anchor, loc)
	if err != nil || !ok {
		return ""
	}
	return " — the next occurrence is " + next.Format(dueDateLayout)
}
