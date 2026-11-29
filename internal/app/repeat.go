package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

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
// more on top of it every cycle. Its group is the id the link names: the line
// is the only record of which task a close handed the series on FROM, so
// handedOnTo reads it back through the pattern occurrenceBody writes it by.
var bodyLinkLine = regexp.MustCompile(`^previous: \[\[([^\]\s]+)\]\]\s*$`)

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
// when ANY task makes the write refuse — in the schedule step, in the close's
// own decision, or by ending closed with a live rule (closedRuleErr) — --yes
// writes nothing, so no task has an entry. Nor has any when the flags
// themselves do not resolve. With --anchor none can: the pointer never sits
// beside a rule.
//
// What is NOT judged is every refusal outside those three — a required label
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
	now := a.Clock.Now()
	var out []SeriesPreview
	for i := range tasks {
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
	head, rest, _ := strings.Cut(body, "\n")
	if bodyLinkLine.MatchString(head) {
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
		head, _, _ := strings.Cut(body, "\n")
		if m := bodyLinkLine.FindStringSubmatch(head); m != nil {
			prev = m[1]
		}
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
	// A zoneless datetime may be spelled with a space; nothing else an absolute
	// due can carry needs quoting.
	due := spelling
	if strings.ContainsAny(due, " \t") {
		due = "'" + due + "'"
	}
	if _, off := recur.OffLattice(t.Repeat, *t.Due, loc); off {
		return note + fmt.Sprintf("; to move the series, bind a rule that lands on this date in the same write (`furrow set %s --due %s --repeat <rule>`) — the one it carries, %s, does not",
			t.ID, due, t.Repeat)
	}
	if recur.Bindable(t.Repeat, *t.Due, loc) != nil {
		return note
	}
	note += fmt.Sprintf("; to move the series here instead, bind the rule again in the same write: `furrow set %s --due %s --repeat '%s'`",
		t.ID, due, t.Repeat)
	if _, ok := recur.Count(t.Repeat); ok {
		note += " (its COUNT starts over from that date)"
	}
	return note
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
