package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/recur"
)

// RepeatReport is what a close says about the series it advanced.
//
// The shape is the SAME whether an occurrence was generated or the series
// ended, because the alternative — omitting the key at the end — would leave a
// machine unable to tell "this task does not repeat" (no key at all) from "this
// was the last occurrence". Created is null exactly when Completed; Skipped is
// reported either way, since a late close is what runs a bounded series out.
//
// Start and Due are the occurrence's two dates (occurrenceDates), each null
// when it carries none — a series of start dates has no due — and both when the
// series ended. So neither says that a series ended: Created does.
//
// Settled is set ONLY when a bare-date series settled a day later than the day
// of the date it counts from, as that day's 23:59:59 in RFC 3339 UTC, and is
// null otherwise: a close on or before that day, and every timed series. That
// later day is the day of the close (repeatWindow owns the rule; this only
// reports it), so an occurrence on it is neither created nor counted in Skipped
// — without the field a late close consumed it in silence (t-z2qt). The human
// receipt ends `— settled through <day>` on the same condition.
//
// Created and Skipped are `occurrence` and `lapsed` in JSON: `created` is a
// record's timestamp and `skipped` the epics a successor walk passed, and a
// key is one thing wherever it appears.
type RepeatReport struct {
	Created   *string    `json:"occurrence"` // the next occurrence's id; null when the series ended
	Start     *time.Time `json:"start"`      // the occurrence's start; null when it carries none
	Due       *time.Time `json:"due"`        // the occurrence's deadline; null when it carries none
	Skipped   int        `json:"lapsed"`     // occurrences that lapsed between the one this close settled and the close
	Completed bool       `json:"completed"`
	Settled   *time.Time `json:"settled"` // the later day a bare-date close settled, at its 23:59:59; null otherwise
}

// isPreviousLine reports whether ln, ONE line of a body, is an occurrence's
// `previous: [[id]]` back-link — the line the heading rules (retitleHeading,
// prependedBody, holdsProse) allow above an H1. The shape is core.PreviousLink's.
func isPreviousLine(ln string) bool {
	_, ok := core.PreviousLink(ln)
	return ok
}

// planRepeat advances the series when a task carrying a recurrence rule is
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
	step, err := a.planSeriesStep(t, was, lane, now)
	if step == nil || err != nil {
		return nil, nil, err
	}
	if !step.more {
		return &RepeatReport{Completed: true, Skipped: step.skipped, Settled: step.settled}, nil, nil
	}
	rule, anchorUTC := t.Repeat, *t.RepeatAnchor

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

	// Everything carries over except what the close settles (closed), what
	// the rule computes (the two dates, step's), what belonged to THIS
	// occurrence's run (deps — a satisfied edge is not a promise about the next
	// cycle), and its POSITION: priority is relative to a lane, and the
	// occurrence is born in a different one, so insertOccurrences appends it
	// there exactly as `add` would — a copied number tied an existing task in
	// the default lane and sorted ahead of it.
	occurrence := core.Task{
		ID: id, Title: t.Title, Lane: a.Cfg.DefaultLane,
		Value: cloneIntp(t.Value), Effort: cloneIntp(t.Effort),
		Labels:    append([]string(nil), t.Labels...),
		Repos:     append([]string(nil), t.Repos...),
		Deps:      nil,
		Refs:      append([]string(nil), t.Refs...),
		Checklist: resetChecklist(t.Checklist),
		Created:   now, Updated: now,
		Epic: t.Epic, Start: step.start, Due: step.due,
		Repeat: rule, RepeatAnchor: &anchorUTC,
		AssigneeRepo: t.AssigneeRepo,
	}
	// The copied prose keeps pointing at the PREDECESSOR's attachments. Copying
	// them per cycle was the obvious answer and the wrong one: it duplicates
	// every blob into the shared board's git history once per occurrence,
	// forever. `archive` leaves behind any asset a live body still references
	// instead, so one copy serves the whole series.
	return &RepeatReport{Created: &id, Start: step.start, Due: step.due, Skipped: step.skipped, Settled: step.settled},
		&pendingOccurrence{task: occurrence, body: occurrenceBody(body, t.ID)}, nil
}

// seriesStep is the DECISION a close makes about the series its task carries,
// with nothing minted and nothing read from the store: whether an occurrence
// follows and for when, and what lapsed on the way.
type seriesStep struct {
	more       bool       // an occurrence follows; false = the rule is spent and the close completes the series
	start, due *time.Time // that occurrence's dates (occurrenceDates); both nil when !more
	skipped    int        // RepeatReport.Skipped
	settled    *time.Time // RepeatReport.Settled
}

// planSeriesStep decides what moving t from was into lane does to its series:
// (nil, nil) when the write is not the close of a repeating task, an error
// when the close is REFUSED. It is the ONE decision — planRepeat mints from it,
// and every preview runs the write itself on a fork (App.PreviewWrite,
// App.PreviewDirectives) rather than reading it — so a preview and the write
// it previews cannot disagree, a refusal included. A check added to the close
// goes here, never beside a caller.
func (a *App) planSeriesStep(t *core.Task, was, lane string, now time.Time) (*seriesStep, error) {
	// A TRANSITION into the done lane, not the mere fact of ending there. A task
	// that is ALREADY closed cannot be closed again, and `set <closed-id> --lane done
	// --repeat X` would otherwise arm a rule and immediately spend it — minting a
	// fresh occurrence on every invocation, from a task nothing is working on.
	if lane != a.Cfg.DoneLane || was == a.Cfg.DoneLane || t.Repeat == "" {
		return nil, nil
	}
	if a.Cfg.DefaultLane == a.Cfg.DoneLane {
		// bindRepeat refuses this at bind time, but the board's config can change
		// afterwards — and an occurrence born in the done lane is closed at birth
		// holding a live rule, which kills the series in silence.
		return nil, core.Validationf(t.ID, "this board's default lane (%q) is its done lane, so the next occurrence would be closed at birth — fix [lanes].default, or drop the rule with `furrow set %s --clear-repeat`", a.Cfg.DefaultLane, t.ID)
	}
	date, field := seriesDate(t)
	if date == nil {
		// Without a date there is nothing to advance FROM: the search would fall
		// back to the wall clock and hand back the occurrence just closed, which
		// is defect #1's failure mode with no signal at all. Only a shard furrow
		// did not write can reach this; `lint` names it as repeat-invalid.
		return nil, core.Validationf(t.ID, "task %s carries a repeat rule with no due and no start, so the occurrence being closed has no date to advance from — rebind it with `furrow set %s --repeat <rule> --due <date>` (or `--start <date>`, to count from start dates), or drop it with `furrow set %s --clear-repeat`", t.ID, t.ID, t.ID)
	}
	if t.RepeatAnchor == nil {
		// Only reachable from a shard furrow did not write: every write path
		// binds the two together. Refusing beats inventing an anchor, which
		// would silently re-lattice the whole series on a guess.
		return nil, core.Validationf(t.ID, "task %s carries a repeat rule with no repeat_anchor, so the series has no first date to expand from — rebind it with `furrow set %s --repeat <rule>`, or drop it with `furrow set %s --clear-repeat`", t.ID, t.ID, t.ID)
	}

	rule := t.Repeat
	anchorUTC := *t.RepeatAnchor

	after, lo, hi, settled := a.repeatWindow(t, now)
	// What lapsed while the task sat open: the occurrences strictly between the
	// one this close settles and the day (or instant) of the close — never the
	// settled day's own point, never one still ahead. Reported on completion
	// too, since a late close is exactly what runs a bounded series out.
	skipped, err := recur.CountBetween(rule, anchorUTC, field.edge, lo, hi, a.loc())
	if err != nil {
		return nil, unexpandableRule(t.ID, err)
	}
	next, ok, err := recur.Next(rule, anchorUTC, field.edge, after, a.loc())
	if err != nil {
		return nil, unexpandableRule(t.ID, err)
	}
	step := &seriesStep{more: ok, skipped: skipped, settled: settled}
	if ok {
		step.start, step.due = a.occurrenceDates(t, next)
	}
	return step, nil
}

// occurrenceDates is the two dates of the occurrence that follows t, given
// next, the instant the rule hands the date the series counts from
// (seriesDate). A series of start dates has that one date. A series counted
// from a due whose task also carries a start moves the start by as many
// calendar days as the due moved, in the board's calendar and at the start's
// own clock (dateField.shiftDays): the days between the two are what the
// operator set, and the rule knows nothing of them.
//
// The days are counted from the dates the task carries AT the close, not from
// the ones it was bound with: nothing stores the first gap, so an occurrence
// whose due was pushed on hands the wider gap to every occurrence after it
// (SetRepeatWarnings says so at that write).
//
// A start the move would put after the due takes the due's instant instead: a
// due pushed to a later clock on its own day hands back a due at the series'
// clock, and a close must not be refused for an order the operator never
// wrote.
func (a *App) occurrenceDates(t *core.Task, next time.Time) (start, due *time.Time) {
	next = next.UTC()
	date, field := seriesDate(t)
	if field.edge == recur.DayStarts {
		return &next, nil
	}
	if t.Start == nil {
		return nil, &next
	}
	loc := a.loc()
	moved := startField.shiftDays(*t.Start, calendarDays(*date, next, loc), loc).UTC()
	if moved.After(next) {
		moved = next
	}
	return &moved, &next
}

// unexpandableRule is the close's refusal of a stored rule the expander turns
// away (recur.Valid's whole class, which lint reports as repeat-invalid). It
// carries the remedy the no-anchor refusal carries: the task keeps its date,
// so a rebind needs only the rule.
func unexpandableRule(id string, err error) error {
	return core.Validationf(id, "%v; rebind it with `furrow set %s --repeat <rule>`, or drop it with `furrow set %s --clear-repeat`", err, id, id)
}

// repeatWindow is what a close settles and what it jumped: the instant the
// search for the next occurrence starts from, the open interval (lo, hi)
// whose occurrences lapsed while the task sat open, and settled — the later
// day a bare-date close settled, nil whenever RepeatReport.Settled is null. It
// EXPANDS nothing and writes nothing, so a dry run can ask the same question a
// close does. t carries the date its series counts from (seriesDate), called
// the date below, and an anchor.
//
// Search from the occurrence being SETTLED, not from the wall clock. A bare
// `--due 2026-09-11` binds 23:59:59 local, so a close at 14:32 that asked for
// "the first occurrence after now" was handed back TODAY — the very instant
// just completed — and the series advanced only when the operator was late.
// A daily chore could never be cleared for the day, and a COUNT-bounded one
// could never spend its count.
//
// What a close settles depends on what the operator promised. A bare-date
// series (its anchor is a bare date of the field it counts from: the end of a
// day for a due, its first instant for a start) promises DAYS, so the close
// settles the whole board-calendar day of the later of now and the date: the
// day the work was done, or the day it was promised for while that is still
// ahead. Two failure modes of an instant rule fall out of that. A snooze (`set
// --due +1d`, the remedy `due-overdue` itself prints) lands the due
// off-lattice at 17:20, and "the first occurrence after 17:20" was that day's
// own 23:59:59 point. And a chore closed one afternoon late got an occurrence
// due that same night, which the next afternoon's close was late for again —
// every close late, forever, with a due-overdue finding on the board each day.
// Settling the day heals the chain after one late close. Its cost is
// deliberate and documented: a close just past midnight settles the NEW day,
// so closing yesterday's daily at 00:10 consumes today's (re-date the
// occurrence with `set <id> --due <today>` when that is not what was meant).
//
// A timed series (`--due …T21:00`) promises INSTANTS and is settled as
// written: a close at 17:00 must not consume tonight's 21:00, so now stays
// an instant there.
//
// Day boundaries are the board's calendar. On a board that declares none,
// WHICH day a close settles depends on the closing machine's zone — the
// reason `lint` errors repeat-no-timezone on a shared board.
func (a *App) repeatWindow(t *core.Task, now time.Time) (after, lo, hi time.Time, settled *time.Time) {
	date, field := seriesDate(t)
	// A bare-date series is one whose anchor is a bare date in the board's
	// calendar (recur.Edge.Bare): for a due 23:59:59, or the earlier second a
	// zone leaves the day whose last one it skips. Read off the clock 23:59:59
	// alone, a series bound on such a day ran as a timed one — no day settled,
	// and a late close counting the settled day's own occurrence as skipped.
	if loc := a.loc(); field.edge.Bare(*t.RepeatAnchor, loc) {
		dateDay, settledDay := date.In(loc), date.In(loc)
		if now.After(*date) {
			settledDay = now.In(loc)
		}
		// One window serves both edges, since a series has at most one point a
		// day: the occurrences after a day are the ones past its end, and the
		// ones before a day are those ahead of its first instant, whether the
		// point sits at the end of its day or at the start.
		//
		// The wall-clock construction parseDueAt binds with — never next-midnight
		// minus a nanosecond or due+24h-1s, both of which misbehave on the days
		// a zone skips or repeats an hour. recur.Wall, as there: the end of a day
		// has to be the instant that day's due is read at, or the close hands the
		// settled day back or steps over the next one.
		after = dayEnd(settledDay.Year(), settledDay.Month(), settledDay.Day(), loc)
		lo = dayEnd(dateDay.Year(), dateDay.Month(), dateDay.Day(), loc)
		// dayStart rather than a midnight, for the reason the comment just above
		// gives: on a day whose local midnight the zone skips, time.Date lands on
		// 23:00 the day BEFORE, and the lapse window then stops an hour early —
		// dropping the occurrence that fell at 23:59:59 the previous evening and
		// under-reporting `lapsed` by one.
		hi = dayStart(settledDay.Year(), settledDay.Month(), settledDay.Day(), loc)
		// after and lo are the same end of their own days, so they differ
		// exactly when the close settled a later day than the date's.
		if after.After(lo) {
			end := after.UTC()
			settled = &end
		}
	} else {
		after = now
		if date.After(after) {
			after = *date
		}
		lo, hi = *date, after
	}
	return after, lo, hi, settled
}

// SeriesPreview is one entry of a selection preview's `series`: what the
// previewed write would do to the series task ID carries. Exactly one of the
// two is true; a task with nothing to say has no entry. The keys are
// ApplyOutcome's, so `apply --dry-run` and a selection preview answer in one
// vocabulary.
type SeriesPreview struct {
	ID           string `json:"id"`
	WillRepeat   bool   `json:"will_repeat,omitempty"`
	WillComplete bool   `json:"will_complete,omitempty"`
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
			p.task.Priority = idx.NextPriority(p.task.Lane, a.Cfg.PriorityDefault, a.Cfg.PriorityStep)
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
	if _, ok := core.PreviousLink(body); ok {
		_, rest, _ := strings.Cut(body, "\n")
		return link + "\n" + rest
	}
	if strings.TrimSpace(body) == "" {
		return link + "\n"
	}
	return link + "\n\n" + body
}

// seriesPool is one store a successor is looked for in, for the length of ONE
// batch read: its index, how its bodies are read, and its done set
// (TaskRef.BlockedBy is the referenced task's own, so it is computed in the
// store that task lives in).
//
// previous memoizes what each candidate's first line names, so a batch reads a
// candidate body at most once however many of its items nominate it. Series
// closed in one write are each other's candidates, and unmemoized a show of N
// of them read N(N+1)/2 candidate bodies. A pool is built per call and dropped
// with it — never kept on the App, where it would outlive a body edit.
type seriesPool struct {
	idx      *core.Index
	loadBody func(string) (string, error)
	doneIDs  map[string]bool
	previous map[string]string
}

// previousOf is the id the first line of id's body names as its predecessor,
// "" when it names none. A body that cannot be read names none and fails
// nothing: the pointer is a legibility gain on ANOTHER task's read (ShowBatch's
// rule for the epic title), and the unreadable body is its own task's read to
// report.
func (p *seriesPool) previousOf(id string) string {
	if prev, ok := p.previous[id]; ok {
		return prev
	}
	prev := ""
	if body, err := p.loadBody(id); err == nil {
		prev, _ = core.PreviousLink(body)
	}
	if p.previous == nil {
		p.previous = map[string]string{}
	}
	p.previous[id] = prev
	return prev
}

// handedOnTo is the occurrence the close of t handed its series on to, as p
// holds it; nil when p names none.
//
// NOTHING stores that pointer (e-j658's decision D: the rule sits on one task
// at a time and the task it left keeps no field for where it went), so it is
// derived from the two facts a close does leave. It mints the occurrence at
// the instant it stamps `closed` — every close path hands planRepeat and
// applyLane the write's one `now` — and it opens the occurrence's body with
// `previous: [[<t>]]` (occurrenceBody).
//
// The stamp only NOMINATES; the body decides. A batch close mints several
// occurrences in one instant, stamps are second-granular so an unrelated add
// shares one, and a series closed twice within a second has both of its links
// created at it — each a candidate naming another task, or none. A candidate
// costs one body read, once per batch (seriesPool.previous), and nothing else
// is opened: no candidate, no IO.
//
// What that cannot find, or believes wrongly, is the price of storing nothing,
// and none of it is worth a scan of every body (`show --backlinks` is that
// scan, opt-in):
//   - a predecessor that was reopened has no `closed`, and closed AGAIN it
//     carries a new one that no task was created at (a re-close mints nothing);
//   - an occurrence that was removed, or whose first line was edited away — a
//     UTF-8 BOM ahead of the line counts, since the pattern is anchored at the
//     body's first byte;
//   - a close whose `closed` and whose occurrence came from two clock reads —
//     every close path before v10.0.0, `set --lane done` until t-ss27 — whenever a
//     second boundary fell between the two;
//   - the other way round, a body HAND-WRITTEN to open with `previous: [[N]]`
//     on a task created in N's closing second is believed, even when N never
//     repeated: a consumed rule leaves no trace on N's shard to check the
//     claim against.
func (a *App) handedOnTo(t *core.Task, p *seriesPool) *TaskRef {
	if t.Closed == nil {
		return nil
	}
	for i := range p.idx.Tasks {
		c := &p.idx.Tasks[i]
		if c.ID == t.ID || !c.Created.Equal(*t.Closed) {
			continue
		}
		if p.previousOf(c.ID) == t.ID {
			ref := resolveTaskRef(p.idx, c.ID, p.doneIDs)
			return &ref
		}
	}
	return nil
}

// resetChecklist copies the items with every epic unchecked: the steps are the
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
// The anchor is the date the task's series counts from as the task stands NOW
// (seriesDate: its due, or its start when it has no due), which is why every
// caller applies the dates of the same write first: `add --due <d> --repeat
// <r>` and `set --due <d> --repeat <r>` must mean the same thing as doing the
// two in either order. A rule on a task with neither date is refused rather
// than anchored on now — a shard whose stored anchor was invented is a shard
// that lies about what the operator asked for, and the series would silently
// re-lattice the first time it was touched.
//
// subject tags a refusal: the task's id on `set` (it exists), "" on `add` and
// an import — the id is minted before the rule is checked, and a refusal that
// named it handed a tool an id no shard or body would ever carry (t-qps2).
func (a *App) bindRepeat(subject string, t *core.Task, spec string) error {
	line, err := a.compileRepeat(subject, spec)
	if err != nil {
		return err
	}
	date, field := seriesDate(t)
	if date == nil {
		return core.Validationf(subject, "--repeat needs a --due or a --start: the date of the FIRST occurrence is what the rule counts from")
	}
	if err := recur.Bindable(line, *date, field.edge, a.loc()); err != nil {
		// An UNTIL on a day before the date's ends the series before it begins,
		// and "no occurrence after the first one" reads exactly like a series of
		// one, so the cause is named (t-ny6w). It is judged by DAY in the board
		// calendar, not by instant: an until on the date's own day — at any clock
		// that day has, or the very stamp furrow prints for the date — is a series
		// of one, and an instant compare there named an until "before" a due
		// printed at the same minute. The day is the one the expander reads: a raw
		// UNTIL with a clock and no Z parses as UTC (rrule-go), so its midnight is
		// the previous evening west of UTC, and the stamp says so. Any other
		// refusal keeps its own text.
		loc := a.loc()
		day := func(x time.Time) time.Time {
			y, m, d := x.In(loc).Date()
			return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		}
		if until, ok := recur.Until(line, loc); ok && errors.Is(err, recur.ErrNothingLeft) && day(until).Before(day(*date)) {
			return core.Validationf(subject, "the rule ends (until %s) before the series begins (its %s, %s), so it has nothing to repeat — the until has to fall after the %s",
				until.In(loc).Format(core.TimeLayout), field.name, date.In(loc).Format(core.TimeLayout), field.name)
		}
		return core.Validationf(subject, "%v", err)
	}
	t.Repeat = line
	anchor := *date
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
		// would be closed at birth holding a live rule — the state `add --lane done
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
	_, field := seriesDate(t)
	var out []string
	if skip, ok := recur.Skips(t.Repeat, *t.RepeatAnchor, a.loc()); ok {
		out = append(out, skipNote(t.Repeat, anchor, field.edge, skip, a.loc()))
	}
	if first, ok := recur.OffLattice(t.Repeat, anchor, field.edge, a.loc()); ok {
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
// on) or dropped the rule has no series left to speak about; before is the task
// as it stood BEFORE the write (nil when not read), for the dates the shard no
// longer holds.
//
// A write that BOUND a rule owes the bind-time notes (RepeatWarnings). A write
// that only re-dated a repeating task owes at most one more.
//
// The first is about the date the series counts from (seriesDate), when the
// write gave it an absolute date and either the series does not land there or
// the date carried this occurrence past others (reDatedNote). `--due` alone —
// `--start` alone, on a series of start dates — moves THIS occurrence and
// never the series: the snooze must not re-lattice every occurrence after it,
// so such a write does exactly what the help says. It is also misread two
// ways. A clock typed onto a whole-day chore reads as though the series now
// runs at that clock: the row says `due … 11:00  repeats`, the next close
// hands back 23:59, and by then it looks like a defect (t-6n5v was nearly
// filed as one). And a date further on reads as a deadline the series keeps:
// the occurrences between are never created, a close hands back the one after
// the new date, and the date is gone with it (t-fq40). The moment to say so is
// the write.
//
// The offsets stay silent there. `+1d` and `--due-shift` are deltas, and
// nobody defines a series or a deadline with a delta; a note on every snooze
// would be noise on the one remedy `due-overdue` prints. So does a date the
// series lands on with nothing between: moving to the next slot leaves nothing
// to misread.
//
// The second is for a task that carries BOTH dates, when the write moved
// either and the first note did not already name the next occurrence
// (gapNote): the days between the two go on to every later occurrence as the
// close finds them, an offset included, and nothing else on the board says so.
func (a *App) SetRepeatWarnings(t *core.Task, o SetOpts, before *core.Task) []string {
	if o.Repeat != nil {
		return a.RepeatWarnings(t)
	}
	date, field := seriesDate(t)
	if t.Repeat == "" || t.RepeatAnchor == nil || date == nil {
		return nil
	}
	if spelling := field.written(o); spelling != nil {
		var was *time.Time
		if before != nil {
			was = field.of(before)
		}
		if w := a.reDatedNote(t, *spelling, was); w != "" {
			return []string{w}
		}
	}
	if w := a.gapNote(t, o, before); w != "" {
		return []string{w}
	}
	return nil
}

// reDatedNote is the one sentence a re-dated occurrence owes: that only this
// occurrence moved, the occurrences it was carried past (none are created),
// what a close will hand back, and — when the series never lands on the new
// date — the write that moves the series instead. "" when there is nothing to
// say (see SetRepeatWarnings for the cases). spelling is what the write gave
// the date the series counts from, and was that date before the write (nil
// when unknown).
//
// The date it names is what a close NOW would mint — the same window a close
// and a dry run ask about (repeatWindow) — because that is the fact the
// operator has to see to disbelieve: the clock they typed is not on it, and
// the occurrences before it are not coming.
//
// The occurrences passed over are counted from the old date — the slot it
// stood for — not from where a close now would start: the sentence says what
// lies between the two dates, and an overdue task moved ahead also loses the
// lapse a late close would have reported as `lapsed`. A deadline is answered
// by where it belongs, since no write to this task can keep one across
// occurrences.
//
// The remedy is spelled out in full, stored rule included. The shard keeps the
// compiled RRULE and not the spelling the operator typed, so "bind it again"
// without the line sends them to `show` to copy one; and `--repeat` alone is
// not the same write — it anchors on the date the task carries, which after a
// snooze is not a date anyone chose. Two cases cannot be handed a ready-made
// command and are told why instead: a rule that names its own days and does
// not land on this one (binding it here would leave this date outside it, the
// off-lattice case), and — as a clause on the command — a COUNT, which starts
// over from the new anchor. A rule the bind door would refuse from this date
// (recur.Bindable) gets no command: the one printed here was an exit 2.
func (a *App) reDatedNote(t *core.Task, spelling string, was *time.Time) string {
	date, field := seriesDate(t)
	if t.Repeat == "" || t.RepeatAnchor == nil || date == nil {
		return ""
	}
	spelling = strings.TrimSpace(spelling)
	if _, relative := parseRelativeOffset(spelling); relative {
		return ""
	}
	// The anchor is where a bind starts the series, on the rule's lattice or
	// off it: a date still standing there has not been moved off anything.
	if date.Equal(*t.RepeatAnchor) {
		return ""
	}
	loc := a.loc()
	// An unreadable rule is `lint`'s finding (repeat-invalid), not this note's.
	lands, err := recur.Lands(t.Repeat, *t.RepeatAnchor, field.edge, *date, loc)
	if err != nil {
		return ""
	}
	now := a.Clock.Now()
	passed := 0
	if was != nil {
		// From the lower edge of the old date's close window — the end of its day
		// on a whole-day series, where a clocked occurrence still stands for that
		// day's slot — and strictly between: the slot the moved occurrence stood
		// for is not one it passed, and a date moved EARLIER passes nothing.
		before := *t
		field.put(&before, was)
		_, from, _, _ := a.repeatWindow(&before, now)
		to := *date
		if field.edge.Bare(*t.RepeatAnchor, loc) {
			// Up to the new date's own day, whose slot is the one it stands for
			// now: that slot sits ahead of a clock on its day in a series of start
			// dates, and past it in a series of dues.
			d := date.In(loc)
			to = dayStart(d.Year(), d.Month(), d.Day(), loc)
		}
		if passed, err = recur.CountBetween(t.Repeat, *t.RepeatAnchor, field.edge, from, to, loc); err != nil {
			return ""
		}
	}
	if lands && passed == 0 {
		return ""
	}
	follows, err := a.closeNowClause(t, now)
	if err != nil {
		return ""
	}
	note := t.ID + " repeats, and " + field.flag() + " alone moves THIS occurrence only — "
	if passed > 0 {
		between := fmt.Sprintf("the %d occurrences between its old date and this one are", passed)
		if passed == 1 {
			between = "the occurrence between its old date and this one is"
		}
		note += between + " never created"
		if field.edge == recur.DayEnds {
			note += ", so a deadline that has to outlast occurrences belongs on another task's due"
		}
		note += "; "
	}
	note += "the series stands where it was: " + follows
	if lands {
		return note
	}
	offer := offerRebind(t, *date, field.edge, field.arg(spelling), loc)
	switch {
	case offer.offLattice:
		return note + fmt.Sprintf("; to move the series, bind a rule that lands on this date in the same write (`%s`) — the one it carries, %s, does not",
			offer.command, t.Repeat)
	case offer.refused != nil:
		return note
	}
	return note + fmt.Sprintf("; to move the series here instead, bind the rule again in the same write: `%s`", offer.command) + offer.count
}

// gapNote is the sentence a write owes that moved the start or the due of a
// repeating task carrying both: the two dates the next occurrence gets. "" for
// every other write, for one that left both dates where they were (before, when
// it was read), and where a close now would end the series — there is no next
// occurrence to carry anything to.
//
// It is said on an offset too, where reDatedNote keeps silent. A snooze of
// the due alone widens the days between the two dates, and occurrenceDates
// hands that width to every occurrence after this one: a change to the series
// made by the one write whose help says it moves this occurrence only.
func (a *App) gapNote(t *core.Task, o SetOpts, before *core.Task) string {
	if t.Start == nil || t.Due == nil {
		return ""
	}
	if dueField.written(o) == nil && startField.written(o) == nil && o.DueShift == nil {
		return ""
	}
	if before != nil && sameInstant(before.Start, t.Start) && sameInstant(before.Due, t.Due) {
		return ""
	}
	follows, err := a.closeNowClause(t, a.Clock.Now())
	if err != nil || !strings.HasPrefix(follows, mintsPrefix) {
		return ""
	}
	return t.ID + " repeats, and the days between its start and its due go on to the next occurrence as a close finds them: " + follows
}

// mintsPrefix opens closeNowClause's answer when an occurrence follows.
const mintsPrefix = "a close now mints the next one "

// closeNowClause words what closing t at now would do to its series: the dates
// of the occurrence it would mint (occurrenceDates, in the board's calendar),
// or that the rule has none left. An error is a stored rule the expander
// refuses, which is `lint`'s to report.
func (a *App) closeNowClause(t *core.Task, now time.Time) (string, error) {
	_, field := seriesDate(t)
	loc := a.loc()
	after, _, _, _ := a.repeatWindow(t, now)
	next, more, err := recur.Next(t.Repeat, *t.RepeatAnchor, field.edge, after, loc)
	if err != nil {
		return "", err
	}
	if !more {
		return "a close now completes it (the rule has no later occurrence)", nil
	}
	at := func(x *time.Time) string { return x.In(loc).Format(core.TimeLayout) }
	switch start, due := a.occurrenceDates(t, next); {
	case start != nil && due != nil:
		return mintsPrefix + "with start " + at(start) + " and due " + at(due), nil
	case start != nil:
		return mintsPrefix + "for " + at(start), nil
	default:
		return mintsPrefix + "for " + at(due), nil
	}
}

// sameInstant reports whether two optional stamps say the same thing: both
// absent, or the same instant.
func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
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
// occurrence's (reDatedNote), a series whose anchor a calendar change moved
// (calendarChangeNote) and a write that changes the date a series counts from
// (seriesDateErr) — so no two of them can disagree about which rule a date
// takes. at is the instant the write would bind, on edge, and dates the date
// flags that bind it (dateField.arg), all in loc, the calendar the write will
// run in.
func offerRebind(t *core.Task, at time.Time, edge recur.Edge, dates string, loc *time.Location) rebindOffer {
	if _, off := recur.OffLattice(t.Repeat, at, edge, loc); off {
		return rebindOffer{offLattice: true, command: fmt.Sprintf("furrow set %s %s --repeat <rule>", t.ID, dates)}
	}
	if err := recur.Bindable(t.Repeat, at, edge, loc); err != nil {
		return rebindOffer{refused: err}
	}
	offer := rebindOffer{command: fmt.Sprintf("furrow set %s %s --repeat '%s'", t.ID, dates, t.Repeat)}
	if _, ok := recur.Count(t.Repeat); ok {
		offer.count = " (its COUNT starts over from that date)"
	}
	return offer
}

// seriesDateErr refuses a write that changes which date t's series counts from
// — its due cleared with a start left, or a due given to a series of start
// dates — without binding the rule again. was is the field it counted from
// before the write; t is the task as the write would leave it.
//
// The anchor cannot stay: it is a date of the old field, read at the other end
// of its day (a bare due is the END of a day, a bare start its first instant),
// and whether the series promises days or instants is read off it
// (repeatWindow). Nor can furrow move it by the days between the two dates: a
// rule that names its own days (`BYDAY=SA`) does not land on the moved day. So
// the series is moved the one way a series ever is, by `--repeat` in the same
// write, and the refusal prints that write with the rule the task carries
// (offerRebind's three answers).
func (a *App) seriesDateErr(t *core.Task, o SetOpts, was dateField) error {
	date, field := seriesDate(t)
	loc := a.loc()
	var dates []string
	switch {
	case o.ClearStart:
		dates = append(dates, "--clear-start")
	case o.Start != nil:
		dates = append(dates, startField.arg(*o.Start))
	}
	switch {
	case o.ClearDue:
		dates = append(dates, "--clear-due")
	case o.Due != nil:
		dates = append(dates, dueField.arg(*o.Due))
	}
	msg := fmt.Sprintf("task %s repeats and counts from its %s, and this write would leave it counting from its %s (%s) — a series from another date, so the rule has to be bound again in the same write",
		t.ID, was.name, field.name, date.In(loc).Format(core.TimeLayout))
	switch offer := offerRebind(t, *date, field.edge, strings.Join(dates, " "), loc); {
	case offer.offLattice:
		msg += fmt.Sprintf(": `%s`, with a rule that lands on that date — the one it carries, %s, does not", offer.command, t.Repeat)
	case offer.refused != nil:
		msg += fmt.Sprintf("; the one it carries cannot start there (%v), so bind another (`--repeat <rule>`) or drop it (`--clear-repeat`)", offer.refused)
	default:
		msg += fmt.Sprintf(": `%s`%s", offer.command, offer.count)
	}
	return core.Validationf(t.ID, "%s", msg)
}

// calendarChange is one change of the board's calendar as a note words it: the
// two zones, and how each is named (an undeclared side is this machine's).
type calendarChange struct {
	was, now         *time.Location
	wasName, nowName string
}

// calendarChangeWarnings is what a config write that changes the board's
// calendar owes about the series whose dates it moved: one message per series,
// then at most one line about what this machine cannot tell, and nothing when
// there is nothing to say. next is the config as the write leaves it; this App
// still holds the one the board was read under.
//
// The write changes config.toml and no shard, so every anchor and date is the
// same stored instant read in another zone. What an operator reads off a
// series is its BARE DATES — an anchor, or the date the series counts from
// (seriesDate), that is a day's end in the board's calendar, or a day's first
// instant on a series of start dates — and a series is listed when one of them
// moves (bareDateMoved). The two are tested apart because they fail apart. A
// moved anchor re-classifies the series: a timed one, or one counted from
// another day. A moved due leaves the series alone and still loses a day,
// because repeatWindow settles the day the due READS: UTC's end of 2027-07-10
// is 00:59 on the 11th in London, and its on-time close minted the 12th. A
// timed instant the new zone happens to read as a bare date is not reported:
// it takes a clock given to the second. The start a series counted from its
// due also carries is not reported either: it is no date of the series, and a
// task that does not repeat has one too.
//
// An undeclared board is read in each machine's own zone, so on that side the
// reading is this machine's alone. The messages name the zone; a declaration
// that lists nothing says it could not see a series bound from a machine in
// another one, and a dropped declaration says the series are read per machine
// again, whatever this machine's reading listed.
//
// A board whose tasks cannot be read (a layout newer than this binary, a
// shard that does not parse) still takes the write — `config set` is the one
// write that works there — and is told the list could not be made.
func (a *App) calendarChangeWarnings(next *config.Config) []string {
	// The no-op's exit too: a set that changed no byte left the name as it was.
	if next.DueTimezoneName == a.Cfg.DueTimezoneName {
		return nil
	}
	c := calendarChange{was: a.loc(), now: next.DueTimezone, wasName: a.Cfg.DueTimezoneName, nowName: next.DueTimezoneName}
	if c.now == nil {
		c.now = time.Local
	}
	machine := ""
	if a.Cfg.DueTimezone == nil {
		machine = machineZoneName(c.was, a.Clock.Now())
		c.wasName = "this machine's zone, " + machine + ","
	}
	if next.DueTimezone == nil {
		machine = machineZoneName(c.now, a.Clock.Now())
		c.nowName = "this machine's zone, " + machine
	}
	idx, err := a.load()
	if err != nil {
		return []string{fmt.Sprintf("the board's tasks could not be read (%v), so the series whose dates this calendar change moves are not listed — `furrow show <id>` prints what a series reads in the new calendar", err)}
	}
	var out []string
	live := 0
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !liveSeries(t) {
			continue
		}
		live++
		if note := a.calendarChangeNote(t, c); note != "" {
			out = append(out, note)
		}
	}
	switch {
	case live == 0:
	case next.DueTimezone == nil:
		out = append(out, fmt.Sprintf("the board declares no [due].timezone now, so its %d repeating task(s) are read in the zone of whichever machine runs furrow (this one's is %s), and `furrow lint` errors repeat-no-timezone until one is declared",
			live, machine))
	case a.Cfg.DueTimezone == nil && len(out) == 0:
		out = append(out, fmt.Sprintf("no series is listed, which is this machine's reading only: the board declared no [due].timezone, so its %d repeating task(s) were read here in this machine's zone (%s), and a series bound from a machine in another zone cannot be told from here — `furrow show <id>` prints what %s reads",
			live, machine, next.DueTimezoneName))
	}
	return out
}

// bareDateMoved reports whether x, a bare date on edge in was, reads as
// anything else in now: not a bare date there, or one of another day (zones a
// day apart keep the clock and change the day). recur.Edge.Bare on both sides,
// never the clock 23:59:59 — a zone can end a day at another second.
func bareDateMoved(x time.Time, edge recur.Edge, was, now *time.Location) bool {
	if !edge.Bare(x, was) {
		return false
	}
	return !edge.Bare(x, now) || x.In(was).Format(dueDateLayout) != x.In(now).Format(dueDateLayout)
}

// calendarChangeNote is one series' message, "" when neither of its bare
// dates moved: which moved, what each reads now, what that does to a close,
// and the write that puts it back. The date is the one the series counts from
// (seriesDate), named by its field.
//
// The write depends on what moved. Only the date: `--due <day>` alone — the
// series stands where it was, and binding it again would re-anchor it and
// start a COUNT over for nothing. That holds off the series' own days too (a
// date the operator had moved there), which the note then says; a rebind there
// would turn a timed series into a bare-date one. Either way a task that carries
// a start beside that due gets both dates in the command (startBesideDue). The
// anchor: the rule bound
// again from the day the DATE stood on — the occurrence the operator is looking
// at, not the anchor's day, which on a series that has advanced is long
// settled — judged by offerRebind in the NEW calendar, the one the printed
// command runs in. No command at all where this binary may not write the task.
func (a *App) calendarChangeNote(t *core.Task, c calendarChange) string {
	if t.RepeatAnchor == nil {
		return ""
	}
	date, field := seriesDate(t)
	anchor := *t.RepeatAnchor
	anchorMoved := bareDateMoved(anchor, field.edge, c.was, c.now)
	dateMoved := date != nil && bareDateMoved(*date, field.edge, c.was, c.now)
	if !anchorMoved && !dateMoved {
		return ""
	}
	edge := "the end of "
	if field.edge == recur.DayStarts {
		edge = "the start of "
	}
	day := func(x time.Time) string { return x.In(c.was).Format(dueDateLayout) }
	reads := func(x time.Time) string {
		if field.edge.Bare(x, c.now) {
			return edge + x.In(c.now).Format(dueDateLayout)
		}
		return x.In(c.now).Format(core.TimeLayout)
	}
	series := "so the series is a timed one now and a close settles an instant instead of a day"
	if field.edge.Bare(anchor, c.now) {
		series = "so the series now counts from that day"
	}
	note := t.ID + ": "
	switch {
	case anchorMoved && dateMoved && date.Equal(anchor):
		note += fmt.Sprintf("its anchor and its %s were read in %s as %s%s and are %s in %s, %s",
			field.name, c.wasName, edge, day(anchor), reads(anchor), c.nowName, series)
	case anchorMoved && dateMoved:
		note += fmt.Sprintf("its anchor was read in %s as %s%s and is %s in %s, %s; its %s was read as %s%s and is %s",
			c.wasName, edge, day(anchor), reads(anchor), c.nowName, series, field.name, edge, day(*date), reads(*date))
	case anchorMoved:
		note += fmt.Sprintf("its anchor was read in %s as %s%s and is %s in %s, %s",
			c.wasName, edge, day(anchor), reads(anchor), c.nowName, series)
		if date != nil {
			note += "; its " + field.name + " reads " + reads(*date)
		}
	default:
		note += fmt.Sprintf("its %s was read in %s as %s%s and is %s in %s",
			field.name, c.wasName, edge, day(*date), reads(*date), c.nowName)
		// A bare-date series settles the day its date reads (repeatWindow).
		if now := date.In(c.now).Format(dueDateLayout); field.edge.Bare(anchor, c.now) && now != day(*date) {
			note += fmt.Sprintf(", so a close would settle %s instead", now)
		}
		note += " (its anchor did not move)"
	}
	if date == nil {
		return note
	}
	dateDay := day(*date)
	at, err := field.parse(dateDay, a.Clock.Now(), c.now)
	dates := field.arg(dateDay)
	if err == nil && field.edge == recur.DayEnds && t.Start != nil {
		var start string
		if start, err = a.startBesideDue(*t.Start, at, c); err == nil {
			dates = start + " " + dates
		}
	}
	if anchorMoved {
		offer := rebindOffer{refused: err}
		if err == nil {
			offer = offerRebind(t, at, field.edge, dates, c.now)
		}
		switch {
		case offer.offLattice:
			return note + fmt.Sprintf("; its %s stood on %s, which the rule it carries (%s) does not land on, so the write that binds a bare date there needs a rule that does: `%s`",
				field.name, dateDay, t.Repeat, offer.command)
		case offer.refused != nil:
			return note + fmt.Sprintf("; no rebind from the day its %s stood on (%s) is offered: %v", field.name, dateDay, offer.refused)
		}
		return note + fmt.Sprintf("; to bind it from the day its %s stood on: `%s`", field.name, offer.command) + offer.count
	}
	if err != nil {
		return note + fmt.Sprintf("; no re-date to %s is offered: %v", dateDay, err)
	}
	command := fmt.Sprintf("furrow set %s %s", t.ID, dates)
	// reDatedNote's test for a date that stands on its series: the anchor, or a
	// date the rule hands out.
	if lands, err := recur.Lands(t.Repeat, anchor, field.edge, at, c.now); at.Equal(anchor) || (err == nil && lands) {
		return note + fmt.Sprintf("; to put the %s back on its day: `%s`", field.name, command)
	}
	return note + fmt.Sprintf("; `%s` puts the %s back on that day, which is not one the series lands on, as before", command, field.name)
}

// startBesideDue is the `--start` a printed command carries when it puts a due
// back on its day and the task has a start too: the start as the old calendar
// showed it. The due alone can land before the stored start in the new calendar,
// a pair no write may leave (startAfterDueErr), so the command was an exit 2. at
// is where the due lands; a start that would still be after it is an error.
func (a *App) startBesideDue(start, at time.Time, c calendarChange) (string, error) {
	local := start.In(c.was)
	spelling := local.Format("2006-01-02T15:04")
	switch {
	case startField.edge.Bare(start, c.was):
		spelling = local.Format(dueDateLayout)
	case local.Second() != 0:
		spelling = local.Format("2006-01-02T15:04:05")
	}
	moved, err := startField.parse(spelling, a.Clock.Now(), c.now)
	if err != nil {
		return "", err
	}
	if moved.After(at) {
		return "", fmt.Errorf("its start, %s, would be after that day", spelling)
	}
	return startField.arg(spelling), nil
}

// skipNote words the skip by the PERIOD that lacks the day, because the remedy
// differs: a month that lacks day 31 is answered by `on last`, a year that
// lacks February 29 is not — `on last` is a monthly spelling, and the rule that
// lands every year is February's last day, which any frequency can name. A day
// counted from the END is answered at the other end: where -31 exists it is the
// 1st, so its remedy is the first day, not the last.
func skipNote(line string, anchor time.Time, edge recur.Edge, skip recur.Skip, loc *time.Location) string {
	if skip.Nth != 0 {
		return weekdaySkipNote(line, anchor, edge, skip, loc)
	}
	if skip.Period == recur.Years {
		return yearSkipNote(skip, nextOccurrenceClause(line, anchor, edge, loc))
	}
	if skip.Day < 0 {
		return fmt.Sprintf("day %d, counted from the end of the month, does not exist in every month, so the rule skips those months (RFC 5545); naming the first day instead (`… on 1`, or `BYMONTHDAY=1` in a raw line) always lands", skip.Day)
	}
	// The remedy is `on last`, spelled against whatever rule they typed — naming
	// a full `monthly on last` prescribed a different FREQUENCY to anyone who
	// wrote `every 3 months`.
	return fmt.Sprintf("day %d does not exist in every month, so the rule skips those months (RFC 5545); anchoring on the last day instead (`… on last`) always lands", skip.Day)
}

// yearSkipNote is skipNote for a day only some years have: a 29th day of
// February, a 366th day of the year, or week 53. next is the clause naming the
// next occurrence.
func yearSkipNote(skip recur.Skip, next string) string {
	const skips = "so the rule skips the years without one (RFC 5545)"
	switch {
	case skip.YearDay > 0:
		return fmt.Sprintf("day 366 of the year exists only in leap years, %s%s; naming the last day of the year instead (`BYYEARDAY=-1`) lands every year", skips, next)
	case skip.YearDay < 0:
		return fmt.Sprintf("day -366, counted from the end of the year, exists only in leap years, %s%s; naming the first day of the year instead (`BYYEARDAY=1`) lands every year", skips, next)
	case skip.Week > 0:
		return fmt.Sprintf("week 53 exists only in some years, %s%s; naming the last week instead (`BYWEEKNO=-1`) lands every year", skips, next)
	case skip.Week < 0:
		return fmt.Sprintf("week -53, counted from the end of the year, exists only in some years, %s%s; naming the first week instead (`BYWEEKNO=1`) lands every year", skips, next)
	case skip.Day < 0:
		return fmt.Sprintf("day -29 of February, counted from its end, exists only in leap years, %s%s; naming February 1 instead (`BYMONTH=2;BYMONTHDAY=1`) lands every year", skips, next)
	}
	return fmt.Sprintf("February 29 exists only in leap years, %s%s; anchoring on February 28, or naming February's last day (`BYMONTH=2;BYMONTHDAY=-1`), lands every year", skips, next)
}

// weekdaySkipNote is skipNote for a ±5th weekday of the month, or a ±53rd of
// the year. The remedy is the weekday every month has at the same end: the last
// one for a 5th, and the first for a fifth-to-last, which in a month that has
// five IS the first. A year's 53rd is answered the same way.
func weekdaySkipNote(line string, anchor time.Time, edge recur.Edge, skip recur.Skip, loc *time.Location) string {
	day := skip.Weekday.String()
	// The short grammar's weekday names (`fri`) and RRULE's codes (`FR`) are the
	// English name's first three and first two letters.
	short, code := strings.ToLower(day[:3]), strings.ToUpper(day[:2])
	if skip.Nth == 53 || skip.Nth == -53 {
		ordinal, remedy, n := "53rd", "last", "-1"
		if skip.Nth < 0 {
			ordinal, remedy, n = "53rd-to-last", "first", "+1"
		}
		return fmt.Sprintf("a year has a %s %s only in some years, so the rule skips the years without one (RFC 5545)%s; naming its %s %s instead (`BYDAY=%s%s`) lands every year",
			ordinal, day, nextOccurrenceClause(line, anchor, edge, loc), remedy, day, n, code)
	}
	if skip.Period == recur.Years {
		month := skip.Month.String()
		if skip.Nth > 0 {
			return fmt.Sprintf("%s has a 5th %s only in some years, so the rule skips the years without one (RFC 5545)%s; naming its last %s instead (`… on last %s`, or `BYDAY=-1%s` in a raw line) always lands",
				month, day, nextOccurrenceClause(line, anchor, edge, loc), day, short, code)
		}
		return fmt.Sprintf("%s has a fifth-to-last %s only in some years (it is the first %s of a %s that has five), so the rule skips the years without one (RFC 5545)%s; naming its first %s instead (`… on 1st %s`, or `BYDAY=+1%s` in a raw line) always lands",
			month, day, day, month, nextOccurrenceClause(line, anchor, edge, loc), day, short, code)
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
func nextOccurrenceClause(line string, anchor time.Time, edge recur.Edge, loc *time.Location) string {
	next, ok, err := recur.Next(line, anchor, edge, anchor, loc)
	if err != nil || !ok {
		return ""
	}
	return " — the next occurrence is " + next.Format(dueDateLayout)
}
