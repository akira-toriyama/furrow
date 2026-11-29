package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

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

	due := step.next.UTC()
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
	return &RepeatReport{Created: &id, Due: &due, Skipped: step.skipped, Settled: step.settled},
		&pendingOccurrence{task: occurrence, body: occurrenceBody(body, t.ID)}, nil
}

// seriesStep is the DECISION a close makes about the series its task carries,
// with nothing minted and nothing read from the store: whether an occurrence
// follows and for when, and what lapsed on the way.
type seriesStep struct {
	more    bool       // an occurrence follows; false = the rule is spent and the close completes the series
	next    time.Time  // that occurrence's promised instant; zero when !more
	skipped int        // RepeatReport.Skipped
	settled *time.Time // RepeatReport.Settled
}

// planSeriesStep decides what moving t from was into lane does to its series:
// (nil, nil) when the write is not the close of a repeating task, an error
// when the close is REFUSED. It is the ONE decision — planRepeat mints from it
// and every preview reads it (repeatPreview for `apply --dry-run`,
// ClosePreview and SetClosePreview for a selection) — so a preview and the
// write it previews cannot disagree, a refusal included. A check added to the
// close goes here, never beside a caller.
func (a *App) planSeriesStep(t *core.Task, was, lane string, now time.Time) (*seriesStep, error) {
	// A TRANSITION into the done lane, not the mere fact of ending there. A task
	// that is ALREADY closed cannot be closed again, and `set <closed-id> -s done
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
	if t.Due == nil {
		// Without a due there is nothing to advance FROM: the search would fall
		// back to the wall clock and hand back the occurrence just closed, which
		// is defect #1's failure mode with no signal at all. Only a shard furrow
		// did not write can reach this; `lint` names it as repeat-invalid.
		return nil, core.Validationf(t.ID, "task %s carries a repeat rule with no due, so the occurrence being closed has no date to advance from — rebind it with `furrow set %s --repeat <rule> --due <date>`, or drop it with `furrow set %s --clear-repeat`", t.ID, t.ID, t.ID)
	}
	if t.RepeatAnchor == nil {
		// Only reachable from a shard furrow did not write: every write path
		// binds the two together. Refusing beats inventing an anchor, which
		// would silently re-lattice the whole series on a guess.
		return nil, core.Validationf(t.ID, "task %s carries a repeat rule with no repeat_anchor, so the series has no start to expand from — rebind it with `furrow set %s --repeat <rule> --due <date>`, or drop it with `furrow set %s --clear-repeat`", t.ID, t.ID, t.ID)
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
		return nil, unexpandableRule(t.ID, err)
	}
	next, ok, err := recur.Next(rule, anchorUTC, after, a.loc())
	if err != nil {
		return nil, unexpandableRule(t.ID, err)
	}
	return &seriesStep{more: ok, next: next, skipped: skipped, settled: settled}, nil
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

// repeatPreview is what a DRY RUN can say about the series a move of t from
// was into lane would advance: whether an occurrence follows, or whether the
// series would end there. Both false means there is nothing to say — the move
// is not a close, the task does not repeat, or the close would be REFUSED, and
// a preview promises nothing the write will not do.
//
// It is the close's own decision (planSeriesStep), never a reading of the
// fields: a bounded rule's LAST occurrence carries `repeat` exactly like every
// other, so a preview that tested the field announced an occurrence the apply
// then did not create.
func (a *App) repeatPreview(t *core.Task, was, lane string, now time.Time) (creates, completes bool) {
	step, err := a.planSeriesStep(t, was, lane, now)
	if step == nil || err != nil {
		return false, false
	}
	return step.more, !step.more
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

// ClosePreview is what moving tasks into lane (`done`, `move`) would do to the
// series they carry: one entry per task whose series the write would advance
// or end, in the order given. A lane that is not the done lane, a task already
// in it and a task with no rule say nothing.
//
// The answers follow the write's all-or-nothing rule. When the close of ANY
// task would be refused (planSeriesStep's error) --yes writes nothing, so no
// task has an entry: a write that will not happen makes nothing.
func (a *App) ClosePreview(tasks []core.Task, lane string) []SeriesPreview {
	now := a.Clock.Now()
	var out []SeriesPreview
	for i := range tasks {
		step, err := a.planSeriesStep(&tasks[i], tasks[i].Status, lane, now)
		if err != nil {
			return nil
		}
		out = appendSeriesStep(out, tasks[i].ID, step)
	}
	return out
}

// SetClosePreview is ClosePreview for a `set`, whose close can ride edits that
// change the answer in the SAME write: --clear-repeat ends the series with
// nothing minted, --repeat hands the NEW rule on (from a task that carried
// none, too), and --due / --due-shift move the due the next occurrence is
// counted from. So each task is answered AS THE WRITE WOULD LEAVE IT: a copy
// goes through applySetSchedule — the step applySet itself runs before its
// close — and then through the close's own decision.
//
// The answers follow the write's all-or-nothing rule, as ClosePreview's do:
// when ANY task makes the write refuse — a rule bound above a live carrier
// (seriesForkErr), in the schedule step, in the close's own decision, or by
// ending closed with a live rule (closedRuleErr) — --yes writes nothing, so no
// task has an entry. Nor has any when the flags themselves do not resolve.
// With --anchor none can: the pointer never sits beside a rule.
//
// What is NOT judged is every refusal outside those four — a required label
// stripped, a repo that does not resolve, a session guard. No selection
// preview models them; they refuse the whole write, series included.
func (a *App) SetClosePreview(tasks []core.Task, o SetOpts) []SeriesPreview {
	if o.Status == nil {
		return nil
	}
	due, err := a.resolveDue(o)
	if err != nil {
		return nil
	}
	anchor, _, err := a.resolveAnchor(o)
	if err != nil {
		return nil
	}
	var forks *forkGuard
	if o.Repeat != nil {
		idx, err := a.load()
		if err != nil {
			return nil
		}
		forks = a.forkGuardFor(idx, o)
	}
	now := a.Clock.Now()
	var out []SeriesPreview
	for i := range tasks {
		if len(forks.downstream(&tasks[i])) > 0 {
			return nil
		}
		// The caller's row must come back untouched, and the two instants are
		// the only fields the schedule step could reach through the copy.
		t := tasks[i]
		t.Due, t.RepeatAnchor = cloneTimep(t.Due), cloneTimep(t.RepeatAnchor)
		// What applySet does that a close reads, in its order: the lane lands,
		// the schedule is edited, the close consumes the rule it hands on, and
		// the end state is judged.
		t.Status = *o.Status
		if a.applySetSchedule(&t, o, due, anchor) != nil {
			return nil
		}
		step, err := a.planSeriesStep(&t, tasks[i].Status, *o.Status, now)
		if err != nil {
			return nil
		}
		if step != nil {
			consumeRepeat(&t)
		}
		if a.closedRuleErr(&t) != nil {
			return nil
		}
		out = appendSeriesStep(out, t.ID, step)
	}
	return out
}

// appendSeriesStep adds id's entry when its close decided something about a
// series; step is nil for a write that is not the close of a repeating task.
func appendSeriesStep(out []SeriesPreview, id string, step *seriesStep) []SeriesPreview {
	if step == nil {
		return out
	}
	return append(out, SeriesPreview{ID: id, WillRepeat: step.more, WillComplete: !step.more})
}

// cloneTimep copies an optional instant, so a scratch task shares no pointer
// with the one it was copied from.
func cloneTimep(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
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
//     every close path before v10.0.0, `set -s done` until t-ss27 — whenever a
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

// forkGuard is what a write that binds a rule asks before it binds: does the
// series of the task it binds onto already run on a task DOWNSTREAM of it — a
// live occurrence (liveSeries) whose `previous:` back-links lead up to it?
// Binding there leaves two carriers, each minting its own next occurrence on
// its close, and nothing joins them again (t-08ee: close, reopen, `set
// --repeat`, close — exit 0 at every step and a clean lint).
//
// It walks UP from each live carrier, never down from the task. handedOnTo's
// walk down starts from `closed`, and a reopen clears that stamp (applyLane) —
// the reopened predecessor is the very task the fork is made on. A step up is
// one body read (seriesPool.previous), and only carriers created at or after
// the task are walked, as far up as links created at or after it: an
// occurrence is created at its predecessor's close, so nothing older descends
// from it. That keeps the common binds — a rule changed on the live
// occurrence, a first rule on a new task — to a read or two per other series.
//
// carriers is taken when the guard is built, before the write's first row. A
// batch row that closes consumes its rule into an occurrence the index does
// not hold until the flush, so a later row asking the index as that row left
// it would find no carrier and fork the series in one write.
//
// What it cannot see is lint's to report (repeat-fork reads archive/ and
// applies no clock test):
//   - a chain that passes through an archived task — the write reads the hot
//     store alone, handedOnTo's limit, so the bind goes through;
//   - a link whose `created` runs behind its predecessor's (two machines'
//     clocks, a hand-edited stamp).
//
// And a hand-written `previous: [[<id>]]` first line is BELIEVED, here and in
// lint: a consumed rule leaves no trace on the predecessor's shard to check
// the claim against (handedOnTo's last limit).
type forkGuard struct {
	pool     *seriesPool
	carriers []core.Task
}

// forkGuardFor builds the guard for a set that binds a rule; nil for one that
// does not, which downstream answers with nothing.
func (a *App) forkGuardFor(idx *core.Index, o SetOpts) *forkGuard {
	if o.Repeat == nil {
		return nil
	}
	return a.newForkGuard(idx)
}

func (a *App) newForkGuard(idx *core.Index) *forkGuard {
	g := &forkGuard{pool: &seriesPool{idx: idx, loadBody: a.Store.LoadBody}}
	for i := range idx.Tasks {
		if liveSeries(&idx.Tasks[i]) {
			g.carriers = append(g.carriers, idx.Tasks[i])
		}
	}
	return g
}

// downstream returns the live carriers whose back-links lead up to t, in the
// index's order. Only t's id and `created` are read, so a listing's copy of
// the task asks as well as the index's own.
func (g *forkGuard) downstream(t *core.Task) []string {
	if g == nil {
		return nil
	}
	var out []string
	for i := range g.carriers {
		c := &g.carriers[i]
		if c.ID == t.ID || c.Created.Before(t.Created) {
			continue
		}
		seen := map[string]bool{c.ID: true}
		for x := c.ID; ; {
			prev := g.pool.previousOf(x)
			if prev == t.ID {
				out = append(out, c.ID)
				break
			}
			p, at := g.pool.idx.Find(prev)
			if at < 0 || seen[prev] || p.Created.Before(t.Created) {
				break
			}
			seen[prev] = true
			x = prev
		}
	}
	return out
}

// seriesForkErr refuses a rule (spec, as typed and already compiled) bound
// onto t while a live carrier runs downstream of it, naming the carrier and
// the write that changes the series where it lives. Removing the carrier is
// offered only when it is t's own occurrence: further down, the tasks between
// link to each other, `rm` refuses a task another body links to, and --force
// leaves that link dangling.
func (a *App) seriesForkErr(g *forkGuard, t *core.Task, spec string) error {
	carriers := g.downstream(t)
	switch len(carriers) {
	case 0:
		return nil
	case 1:
	default:
		return core.Validationf(t.ID, "task %s's series already runs on %d open tasks further down it (%s), each holding a repeat rule — a fork, and a rule here would add to it; `furrow lint --code repeat-fork` names the ways out",
			t.ID, len(carriers), strings.Join(carriers, ", "))
	}
	c := carriers[0]
	msg := fmt.Sprintf("task %s's series already runs on %s, an open occurrence further down it that holds the repeat rule, so a rule here would fork the series — two tasks, each minting its own next occurrence; change the rule where the series lives: `furrow set %s --repeat %s`",
		t.ID, c, c, shellWord(spec))
	if g.pool.previousOf(c) == t.ID {
		msg += fmt.Sprintf(" — or, if the series should run from %s again, remove that occurrence first: `furrow rm %s --yes`", t.ID, c)
	}
	return core.Validationf(t.ID, "%s", msg)
}

// LiveCarrierBelow returns the question a `set --repeat` selection preview
// asks of each row — the first live carrier downstream of it, "" when the
// apply's fork refusal (seriesForkErr) would let the row through — so the
// preview marks the row instead of promising the write. The index is loaded
// on the first ask and the answers kept per id; a board that cannot be loaded
// answers "" and leaves the failure to the apply.
func (a *App) LiveCarrierBelow() func(*core.Task) string {
	var g *forkGuard
	asked := map[string]string{}
	return func(t *core.Task) string {
		if c, ok := asked[t.ID]; ok {
			return c
		}
		if g == nil {
			g = &forkGuard{}
			if idx, err := a.load(); err == nil {
				g = a.newForkGuard(idx)
			}
		}
		c := ""
		if carriers := g.downstream(t); len(carriers) > 0 {
			c = carriers[0]
		}
		asked[t.ID] = c
		return c
	}
}

// shellWord spells a value as one shell word for a command a message prints:
// bare when it is plainly one already, double-quoted otherwise.
func shellWord(s string) string {
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_,.:+", r)
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !plain(r) }) {
		return s
	}
	return strconv.Quote(s)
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
// occurrence's (reDatedNote) and a series whose anchor a calendar change moved
// (calendarChangeNote) — so the two cannot disagree about which rule a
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

// calendarChange is one change of the board's calendar as a note words it: the
// two zones, how each is named (an undeclared side is this machine's), and
// whether this binary may write the tasks a note would offer a fix for.
type calendarChange struct {
	was, now         *time.Location
	wasName, nowName string
	readOnly         bool
}

// calendarChangeWarnings is what a config write that changes the board's
// calendar owes about the series whose dates it moved: one message per series,
// then at most one line about what this machine cannot tell, and nothing when
// there is nothing to say. next is the config as the write leaves it; this App
// still holds the one the board was read under.
//
// The write changes config.toml and no shard, so every anchor and due is the
// same stored instant read in another zone. What an operator reads off a
// series is its BARE DATES — an anchor or a due that is a day's end in the
// board's calendar — and a series is listed when one of them moves
// (bareDateMoved). The two are tested apart because they fail apart. A moved
// anchor re-classifies the series: a timed one, or one counted from another
// day. A moved due leaves the series alone and still loses a day, because
// repeatWindow settles the day the due READS: UTC's end of 2027-07-10 is 00:59
// on the 11th in London, and its on-time close minted the 12th. A timed
// instant the new zone happens to read as a day's end is not reported: it
// takes a clock given to the second.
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
	// Every fix a note offers is a write to a task, which a layout older than
	// this binary's refuses (core.CheckWritable) though this write went through.
	c.readOnly = a.Store.Writable() != nil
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

// bareDateMoved reports whether x, a bare date in was, reads as anything else
// in now: not a day's end there, or the end of another date (zones a day apart
// keep the clock and change the day). recur.DayEnd on both sides, never the
// clock 23:59:59 — a zone can end a day at another second.
func bareDateMoved(x time.Time, was, now *time.Location) bool {
	if !recur.DayEnd(x, was) {
		return false
	}
	return !recur.DayEnd(x, now) || x.In(was).Format(dueDateLayout) != x.In(now).Format(dueDateLayout)
}

// calendarChangeNote is one series' message, "" when neither of its bare
// dates moved: which moved, what each reads now, what that does to a close,
// and the write that puts it back.
//
// The write depends on what moved. Only the due: `--due <day>` alone — the
// series stands where it was, and binding it again would re-anchor it and
// start a COUNT over for nothing. That holds off the series' own days too (a
// due the operator had moved there), which the note then says; a rebind there
// would turn a timed series into a bare-date one. The anchor: the rule bound
// again from the day the DUE stood on — the occurrence the operator is looking
// at, not the anchor's day, which on a series that has advanced is long
// settled — judged by offerRebind in the NEW calendar, the one the printed
// command runs in. No command at all where this binary may not write the task.
func (a *App) calendarChangeNote(t *core.Task, c calendarChange) string {
	if t.RepeatAnchor == nil {
		return ""
	}
	anchor := *t.RepeatAnchor
	anchorMoved := bareDateMoved(anchor, c.was, c.now)
	dueMoved := t.Due != nil && bareDateMoved(*t.Due, c.was, c.now)
	if !anchorMoved && !dueMoved {
		return ""
	}
	day := func(x time.Time) string { return x.In(c.was).Format(dueDateLayout) }
	reads := func(x time.Time) string {
		if recur.DayEnd(x, c.now) {
			return "the end of " + x.In(c.now).Format(dueDateLayout)
		}
		return x.In(c.now).Format(core.TimeLayout)
	}
	series := "so the series is a timed one now and a close settles an instant instead of a day"
	if recur.DayEnd(anchor, c.now) {
		series = "so the series now counts from that day"
	}
	note := t.ID + ": "
	switch {
	case anchorMoved && dueMoved && t.Due.Equal(anchor):
		note += fmt.Sprintf("its anchor and its due were read in %s as the end of %s and are %s in %s, %s",
			c.wasName, day(anchor), reads(anchor), c.nowName, series)
	case anchorMoved && dueMoved:
		note += fmt.Sprintf("its anchor was read in %s as the end of %s and is %s in %s, %s; its due was read as the end of %s and is %s",
			c.wasName, day(anchor), reads(anchor), c.nowName, series, day(*t.Due), reads(*t.Due))
	case anchorMoved:
		note += fmt.Sprintf("its anchor was read in %s as the end of %s and is %s in %s, %s",
			c.wasName, day(anchor), reads(anchor), c.nowName, series)
		if t.Due != nil {
			note += "; its due reads " + reads(*t.Due)
		}
	default:
		note += fmt.Sprintf("its due was read in %s as the end of %s and is %s in %s",
			c.wasName, day(*t.Due), reads(*t.Due), c.nowName)
		// A bare-date series settles the day its due reads (repeatWindow).
		if now := t.Due.In(c.now).Format(dueDateLayout); recur.DayEnd(anchor, c.now) && now != day(*t.Due) {
			note += fmt.Sprintf(", so a close would settle %s instead", now)
		}
		note += " (its anchor did not move)"
	}
	if t.Due == nil {
		return note
	}
	dueDay := day(*t.Due)
	if c.readOnly {
		return note + "; putting it back is a write to the task, and this board's layout is older than this furrow writes — run `furrow upgrade` first"
	}
	due, err := parseDueAt(dueDay, a.Clock.Now(), c.now)
	if anchorMoved {
		offer := rebindOffer{refused: err}
		if err == nil {
			offer = offerRebind(t, due, dueDay, c.now)
		}
		switch {
		case offer.offLattice:
			return note + fmt.Sprintf("; its due stood on %s, which the rule it carries (%s) does not land on, so the write that binds a bare date there needs a rule that does: `%s`",
				dueDay, t.Repeat, offer.command)
		case offer.refused != nil:
			return note + fmt.Sprintf("; no rebind from the day its due stood on (%s) is offered: %v", dueDay, offer.refused)
		}
		return note + fmt.Sprintf("; to bind it from the day its due stood on: `%s`", offer.command) + offer.count
	}
	if err != nil {
		return note + fmt.Sprintf("; no re-date to %s is offered: %v", dueDay, err)
	}
	command := fmt.Sprintf("furrow set %s --due %s", t.ID, dueDay)
	// reDatedNote's test for a due that stands on its series: the anchor, or a
	// date the rule hands out.
	if lands, err := recur.Lands(t.Repeat, anchor, due, c.now); due.Equal(anchor) || (err == nil && lands) {
		return note + fmt.Sprintf("; to put the due back on its day: `%s`", command)
	}
	return note + fmt.Sprintf("; `%s` puts the due back on that day, which is not one the series lands on, as before", command)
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
