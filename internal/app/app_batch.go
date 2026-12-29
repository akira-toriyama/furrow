// The batch mutators — moveMany (move/done over several ids), Set/SetMany and
// applySet — and their shared id resolution and result assembly. One
// all-or-nothing index write per call.

package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// moveMany is the batch move: an optional note appended to every moved task's
// body (skipped when empty). Bodies are written only after every id has
// resolved, so a failed batch touches neither lanes nor prose.
func (a *App) moveMany(ids []string, lane, note string) ([]*core.Task, []*RepeatReport, error) {
	reports := map[string]*RepeatReport{}
	var occurrences []*pendingOccurrence
	reservedIDs := map[string]bool{}
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	ids = idx.ResolveIDs(ids)
	// Before the lane: an epic's lanes are not the tasks', so `move <epic>
	// active` was refused as a mistyped lane and never told of `epic move`.
	if err := a.epicMovedErr(idx, ids, lane, "moved"); err != nil {
		return nil, nil, err
	}
	if err := a.laneWritable("", lane); err != nil {
		return nil, nil, err
	}
	order, err := a.resolveBatch(idx, ids, "moved")
	if err != nil {
		return nil, nil, err
	}
	now := a.Clock.Now()
	// A PRE-PASS: a `--note` lands on each body as the mutating loop goes, so a
	// refusal on the third id must not leave the first two annotated. Planning
	// writes nothing, so it can all happen before anything does.
	for _, id := range order {
		t, _ := idx.Find(id)
		// The occurrence copies the body as it stood, and a completion note
		// belongs to the occurrence that earned it — so this reads before the
		// loop below appends one.
		rep, succ, rerr := a.planRepeat(idx, t, t.Lane, lane, now, reservedIDs)
		if rerr != nil {
			return nil, nil, rerr
		}
		reports[id] = rep
		occurrences = append(occurrences, succ)
	}
	// Every body this close writes — the generated occurrences' and the note on
	// each closed task — is composed first and lands in ONE store write: a note
	// is not idempotent, so a per-id loop that failed on the third body left the
	// first two annotated, closed nothing, and duplicated them on the retry
	// (t-5n2x). That write and the index's are one (saveProseAndIndex), for the
	// same reason: a close that stopped between the two left every note on a
	// task still open, and the retry added it again (t-0b42).
	bodies := occurrenceBodies(occurrences)
	if note != "" {
		for _, id := range order {
			body, err := a.Store.LoadBody(id)
			if err != nil {
				return nil, nil, err
			}
			next, err := core.AppendNote(id, body, note)
			if err != nil {
				return nil, nil, err
			}
			bodies[id] = next
			a.noteRepeated(idx, id, core.RepeatedHeadings(body, next))
		}
	}
	for _, id := range order {
		t, _ := idx.Find(id)
		before, err := core.MarshalTask(t)
		if err != nil {
			return nil, nil, err
		}
		if reports[id] != nil {
			consumeRepeat(t)
		}
		a.applyLane(idx, t, lane, now)
		// A note is prose: it changed the task's content without touching the
		// shard, so a close that carries one always stamps (stampIfChanged's
		// comparison structurally cannot see a body). Without one, a move to the
		// lane the task is already in must leave the clock alone.
		if note != "" {
			t.Updated = now
			continue
		}
		changed, err := shardChanged(t, before)
		if err != nil {
			return nil, nil, err
		}
		if changed {
			t.Updated = now
		}
	}
	// After the loop: every *core.Task above is dead, so inserting cannot
	// invalidate a pointer still in use (core.Index holds tasks by value).
	a.insertOccurrences(idx, occurrences)
	if err := a.saveProseAndIndex(idx, bodies); err != nil {
		return nil, nil, err
	}
	out, reps := collectBatch(idx, order, reports)
	return out, reps, nil
}

// MoveMany is the batch lane write plus the series reports a close
// produces — one entry per id, in the same order as the tasks, nil where the
// task carried no recurrence rule. It is the ONE move entry point: the
// single-id and report-less variants that once wrapped it were called by
// tests alone and are gone (t-3gz4).
// note is a POINTER so "no note asked for" and "an empty note asked for" stay
// distinct: an empty `--note ""` is bad usage (exit 2), never a silent plain
// close, and a `note != ""` test would have quietly turned it into one.
func (a *App) MoveMany(ids []string, lane string, note *string) ([]*core.Task, []*RepeatReport, error) {
	text := ""
	if note != nil {
		var err error
		if text, err = normalizeNote("", *note); err != nil {
			return nil, nil, err
		}
	}
	return a.moveMany(ids, lane, text)
}

// OnlyNoted reports whether this process's write gave t, one of the tasks it
// returned, a note and nothing else: of its shard, only the stamp a note advances
// differs. Unchanged's other half: a lane write with a note on a task that was in
// the lane already moved nothing, and another session may be why.
func (a *App) OnlyNoted(t *core.Task) bool {
	if a.preWrite == nil || !a.bodiesTouched[t.ID] {
		return false
	}
	was, i := a.preWrite.Find(t.ID)
	if i < 0 {
		return false
	}
	before := *was
	before.Updated = t.Updated
	same, err := sameShard(before, *t)
	return err == nil && same
}

// DoneMany is MoveMany fixed to the done lane — the close path the CLI
// renders series reports from; a `--note` rides in as note.
func (a *App) DoneMany(ids []string, note *string) ([]*core.Task, []*RepeatReport, error) {
	return a.MoveMany(ids, a.Cfg.DoneLane, note)
}

// SetOpts is the combined-edit payload for Set — the routine triage edits in
// one write. A nil pointer / empty slice / false flag means "leave that facet
// alone"; ClearValue/ClearEffort explicitly unset an estimate (distinct from
// "leave alone"). Priority sets the sparse integer directly; Before/After
// compute it relative to a lane-mate in the DESTINATION lane (so a cross-column
// drop — lane plus position — is one write: `--lane <lane> --before <ref>`); the
// three are mutually exclusive. Deps keep their own command.
type SetOpts struct {
	// Title renames the task and keeps the title's two homes in step: the
	// shard's title field (the source of truth) and the body's leading `# `
	// heading (retitleHeading). A title names ONE task, so it never rides a
	// write over several ids.
	Title       *string
	Lane        *string  // move to this lane (validated like Move)
	Priority    *int     // set the sparse priority directly
	Before      string   // place immediately before this task (in the destination lane)
	After       string   // place immediately after this task (in the destination lane)
	Value       *int     // set the value estimate
	ClearValue  bool     // unset the value estimate (wins over Value)
	Effort      *int     // set the effort estimate
	ClearEffort bool     // unset the effort estimate (wins over Effort)
	AddLabels   []string // labels to union on
	RmLabels    []string // labels to drop
	// Note is the word a lane move carries (`set --lane <lane> --note`): the
	// text appended to the body as a new paragraph in the same write, MoveMany's
	// note. It rides only with Lane — a note alone is `furrow note` — and a
	// non-nil pointer to an empty text is refused, never a silent plain move.
	Note *string
	// AddRepos/RmRepos attach and detach repos — the repos-field mirror of the
	// label pair, with strict resolution (full owner/repo, or a short
	// name naming exactly one known repo). Removing the last repo leaves a
	// DRAFT (repos == [] is first-class).
	AddRepos []string
	RmRepos  []string
	// AddRefs/RmRefs append and drop refs (file:line or URL pointers), the
	// after-the-fact edit for what `add --ref` sets at creation. Unlike labels,
	// refs are a user-ordered SEQUENCE the marshaller does not sort: survivors
	// keep their order and adds append at the end. Each value is verbatim.
	AddRefs []string
	RmRefs  []string
	// AddDeps/RmDeps add and drop dependency edges: the task waits on each
	// id added. An added dep must name a task on the board, must not be the
	// task itself and must not close a cycle (judged against the graph as
	// the write grows it, so an earlier row's new edge counts); one already
	// held, and a removed one not held, are no-ops — the rule of every list
	// here. Removals land first, so a dep in both lists ends held.
	AddDeps []string
	RmDeps  []string
	// Epic re-files the task into an epic: an epic REFERENCE, resolved by Set
	// through ResolveEpic exactly as Add resolves its own — storing a raw ref
	// would file the task under an epic that does not exist. nil leaves
	// membership untouched, and a blank reference is refused: ClearEpic is the
	// one spelling that unfiles (the deliberate escape, still a lint error
	// where the board requires an epic). The two together are refused.
	Epic      *string
	ClearEpic bool
	// Due is the raw `--due` spelling (see parseDueAt) — a non-nil pointer sets or
	// re-dates the promise, which is also the snooze (`--due +1d`). nil leaves it
	// untouched; ClearDue removes it and wins, exactly like ClearValue over Value.
	Due      *string
	ClearDue bool
	// DueShift is the raw `--due-shift` spelling (see ShiftDue): a signed offset
	// applied to the due each task ALREADY carries, so a bulk shift keeps the
	// selection's shape — the counterpart of Due's one-instant-for-all. It never
	// rides with Due or ClearDue (three ways to say where the date goes), and a
	// task with no due is refused rather than dated from now (that would be the
	// snooze under the other flag's name). On a repeating task it moves THIS
	// occurrence only, exactly as Due does; `--due-shift <off> --repeat <rule>`
	// is the re-anchor, since the rule binds to the due as this write leaves it.
	DueShift *string
	// Start is the raw `--start` spelling (dateField.parse), Due's twin: the
	// instant before which the task is not to be started. nil leaves it
	// untouched; ClearStart removes it and wins. A write that touches either date
	// and would leave the start after the due is refused (applySetDates).
	Start      *string
	ClearStart bool
	// Repeat is the raw `--repeat` spelling (see recur.Compile). A non-nil
	// pointer binds or rebinds the rule, anchoring it to the date the series
	// counts from (seriesDate) AFTER this same call's dates are applied — so
	// `set --due <d> --repeat <r>` is one coherent write. ClearRepeat removes
	// rule and anchor and wins.
	Repeat      *string
	ClearRepeat bool
	// Follows is the raw `--follows` reference: the epic whose day this task's
	// start and due follow (resolveAnchorRef — the epic must exist and carry a
	// day, the day judged after every refusal of the task's own, right before
	// the write). It needs one of the two on the task as the write leaves it and
	// refuses a repeat rule; ClearFollows drops the pointer. So does a ClearStart
	// or a ClearDue that takes the task's last date: nothing is left to follow
	// with.
	Follows      *string
	ClearFollows bool
	// AssigneeRepo is the raw `--assignee-repo` value: the one repo that works
	// the task, resolved as --add-repo resolves (a full owner/repo, or a short
	// name naming exactly one known repo). It may name a repo the task does
	// not belong to — that is a delegation — or one of its own. nil leaves
	// the field untouched; ClearAssigneeRepo removes it, and the two together
	// are refused.
	AssigneeRepo      *string
	ClearAssigneeRepo bool
	// SetMeta is the raw `--meta key=value` flags (AddOpts.Meta), and RmMeta
	// the keys `--rm-meta` removes. The removals land first, so a key in both
	// ends with the value it was given. A removal is not checked against the
	// board's definitions: a key no longer defined must still come off.
	SetMeta map[string]string
	RmMeta  []string
}

// optFlag pairs a flag as the operator spells it with whether the options
// requested it. An options struct lists its fields as these ONCE, and both
// "is there anything to do?" and the refusal that names every flag read that
// list — the hand-written message forgot --repeat/--clear-repeat (v10), a field
// added to the struct and to empty() but not to the prose (t-8sgn). TestSetOptsVocabulary pins the
// table's length to the struct's field count.
type optFlag struct {
	name string
	set  bool
}

func anyRequested(fs []optFlag) bool {
	for _, f := range fs {
		if f.set {
			return true
		}
	}
	return false
}

// givenFlags names the ones of fs a write was given.
func givenFlags(fs []optFlag) []string {
	var names []string
	for _, f := range fs {
		if f.set {
			names = append(names, f.name)
		}
	}
	return names
}

// flagNames renders the vocabulary for a refusal message: `a / b / c`.
func flagNames(fs []optFlag) string {
	names := make([]string, 0, len(fs))
	for _, f := range fs {
		names = append(names, f.name)
	}
	return strings.Join(names, " / ")
}

// requested is SetOpts' optFlag table, one entry per field, in flag order.
func (o SetOpts) requested() []optFlag {
	return []optFlag{
		{"--title", o.Title != nil},
		{"--lane", o.Lane != nil},
		{"--note", o.Note != nil},
		{"--priority", o.Priority != nil},
		{"--before", o.Before != ""},
		{"--after", o.After != ""},
		{"--value", o.Value != nil},
		{"--clear-value", o.ClearValue},
		{"--effort", o.Effort != nil},
		{"--clear-effort", o.ClearEffort},
		{"--add-label", len(o.AddLabels) > 0},
		{"--rm-label", len(o.RmLabels) > 0},
		{"--add-repo", len(o.AddRepos) > 0},
		{"--rm-repo", len(o.RmRepos) > 0},
		{"--add-ref", len(o.AddRefs) > 0},
		{"--rm-ref", len(o.RmRefs) > 0},
		{"--add-dep", len(o.AddDeps) > 0},
		{"--rm-dep", len(o.RmDeps) > 0},
		{"-e", o.Epic != nil},
		{"--clear-epic", o.ClearEpic},
		{"--due", o.Due != nil},
		{"--clear-due", o.ClearDue},
		{"--due-shift", o.DueShift != nil},
		{"--start", o.Start != nil},
		{"--clear-start", o.ClearStart},
		{"--repeat", o.Repeat != nil},
		{"--clear-repeat", o.ClearRepeat},
		{"--follows", o.Follows != nil},
		{"--clear-follows", o.ClearFollows},
		{"--assignee-repo", o.AssigneeRepo != nil},
		{"--clear-assignee-repo", o.ClearAssigneeRepo},
		{"--meta", len(o.SetMeta) > 0},
		{"--rm-meta", len(o.RmMeta) > 0},
	}
}

// empty reports whether o requests no change at all — Set rejects that rather
// than silently touching only the `updated` stamp.
func (o SetOpts) empty() bool { return !anyRequested(o.requested()) }

// movesSeries reports whether the write names a field the series invariants
// read: the lane, the due, the rule or the pointer. Only such a write is
// judged on its end state (applySetSeries, closedRuleErr). A task a hand-edit
// or an older binary left in a state lint flags — closed with a rule, a rule
// with no date — must still take the edits that have nothing to do with it:
// `set` is the only field editor, and lint's own remedies are `set` lines.
// The start is not in the list, though two of the invariants read it: a series'
// own date, which applySetSeries judges on movesDates too, and a follower's need
// for a date, which a write that clears the last one settles by dropping the
// pointer (applySetDates).
func (o SetOpts) movesSeries() bool {
	return o.Lane != nil || o.Due != nil || o.ClearDue || o.DueShift != nil ||
		o.Repeat != nil || o.ClearRepeat || o.Follows != nil || o.ClearFollows
}

// movesDates reports whether the write names a start or a due. Only such a
// write is judged on the order of the two (movesSeries' rule): a merge can leave
// a task whose start is after its due, and its title and its lane must still
// take an edit.
func (o SetOpts) movesDates() bool {
	return o.Start != nil || o.ClearStart || o.Due != nil || o.ClearDue || o.DueShift != nil
}

// Set applies the edits to one task and returns the series report a
// `set --lane done` produces when the task carries a recurrence rule (nil for
// every other edit).
func (a *App) Set(id string, o SetOpts) (*core.Task, []core.PriorityChange, *RepeatReport, error) {
	if err := a.vetSet(id, []string{id}, o); err != nil {
		return nil, nil, nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, nil, nil, err
	}
	id, o = idx.ResolveID(id), resolveSetRefs(idx, o)
	if err := a.epicSetLaneErr(idx, []string{id}, o); err != nil {
		return nil, nil, nil, err
	}
	if !idx.Has(id) && len(a.otherKind([]string{id}, true)) > 0 {
		// The miss mutateInPostAt would return, naming `epic set` with the
		// flags given: an epic's id is no typo.
		return nil, nil, nil, a.notFoundTaskAs(id, o.asEpicUse())
	}
	dates, err := a.resolveDates(o)
	if err != nil {
		return nil, nil, nil, err
	}
	anchor, dated, err := a.resolveAnchor(o)
	if err != nil {
		return nil, nil, nil, err
	}
	epic, err := a.resolveEpicOpt(o)
	if err != nil {
		return nil, nil, nil, err
	}
	var (
		renumbered []core.PriorityChange
		occurrence *pendingOccurrence
		report     *RepeatReport
	)
	now := a.Clock.Now()
	forks := a.forkGuardFor(idx, o, []string{id})
	prose := map[string]string{}
	// applySet does the whole edit against the task mutateInPostAt hands it (the
	// stamp is the skeleton's); the occurrence
	// a `--lane done` mints goes in through the post hook — inserting moves the
	// index's backing array, so it must wait until every task pointer is dead.
	// The anchor epic's missing day is refused there too, first: after
	// not-found and every refusal of the task's own, the
	// way SetMany refuses it after its loop (resolveAnchorRef).
	saved, err := a.mutateInPostAt(idx, id, now, func(*core.Task) error {
		renumbered, occurrence, report, err = a.applySet(idx, id, o, dates, anchor, epic, now, nil, forks, prose)
		return err
	}, func(idx *core.Index) (map[string]string, error) {
		if anchor != "" && !dated {
			return nil, undatedBoxErr(anchor)
		}
		return a.stageSetProse(idx, []*pendingOccurrence{occurrence}, prose)
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return saved, renumbered, report, nil
}

// validateSetOpts checks everything about the OPTIONS that does not need the
// index — so Set and SetMany reject a bad request identically, before either
// touches the store.
func (a *App) validateSetOpts(id string, o SetOpts) error {
	if o.Title != nil {
		title := core.NormalizeTitle(*o.Title)
		if title == "" {
			return core.Validationf(id, "title must not be empty")
		}
		if why := core.TitleTooLong(title); why != "" {
			return core.Validationf(id, "%s", why)
		}
	}
	if o.Lane != nil {
		if err := a.laneWritable(id, *o.Lane); err != nil {
			return err
		}
	}
	if err := checkRanges(id, o.Priority, o.Value, o.Effort, "--clear-%s removes the estimate"); err != nil {
		return err
	}
	if o.Note != nil {
		if o.Lane == nil {
			return core.Validationf(id, "--note says why a task changes lane, so it rides with --lane; a note on its own is `furrow note <id> <text>`")
		}
		if _, err := normalizeNote(id, *o.Note); err != nil {
			return err
		}
	}
	if o.Epic != nil {
		switch {
		case o.ClearEpic:
			return core.Validationf(id, "-e and --clear-epic say two different things about the task's epic; pass one")
		case strings.TrimSpace(*o.Epic) == "":
			return core.Validationf(id, "-e needs an epic (id, unique id prefix, title, or unique title substring); use --clear-epic to unfile the task")
		}
		if _, err := a.ResolveEpic(*o.Epic); err != nil {
			return err
		}
	}
	// Bind the date spellings here, not only in applySet: a bulk SetMany must
	// reject a malformed date before it writes ANY of its tasks (the
	// all-or-nothing contract), and a single Set must fail before it loads.
	if _, err := a.resolveDates(o); err != nil {
		return err
	}
	if o.DueShift != nil {
		if o.Due != nil || o.ClearDue {
			return core.Validationf(id, "--due-shift moves the due the task already carries; it cannot ride with --due or --clear-due, which replace it")
		}
		// Same reason as --due above: the spelling is refused before any write.
		if err := checkDueShift(*o.DueShift); err != nil {
			return err
		}
	}
	if o.Follows != nil {
		switch {
		case o.ClearFollows:
			return core.Validationf(id, "--follows and --clear-follows say two different things about what the task's dates follow; pass one")
		case o.ClearStart && o.ClearDue:
			return core.Validationf(id, "--follows names what the task's dates follow; it cannot ride with --clear-start and --clear-due together, which leave none")
		case o.Repeat != nil:
			return core.Validationf(id, "a repeating task follows its own repeat_anchor, not an epic's day; --follows and --repeat cannot ride together")
		case strings.TrimSpace(*o.Follows) == "":
			return core.Validationf(id, "--follows needs an epic (the epic whose day this task's dates follow); use --clear-follows to remove one")
		}
	}
	if o.AssigneeRepo != nil {
		switch {
		case o.ClearAssigneeRepo:
			return core.Validationf(id, "--assignee-repo and --clear-assignee-repo say two different things about who works the task; pass one")
		case strings.TrimSpace(*o.AssigneeRepo) == "":
			return core.Validationf(id, "--assignee-repo needs a repo (owner/repo or a unique short name); use --clear-assignee-repo to remove one")
		}
	}
	if o.empty() {
		return core.Validationf(id, "set needs at least one change (%s)", flagNames(o.requested()))
	}
	if _, err := a.metaFromFlags(id, o.SetMeta); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--add-label", o.AddLabels); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--rm-label", o.RmLabels); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--add-repo", o.AddRepos); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--rm-repo", o.RmRepos); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--add-ref", o.AddRefs); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--rm-ref", o.RmRefs); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--add-dep", o.AddDeps); err != nil {
		return err
	}
	if err := requireNonBlank(id, "--rm-dep", o.RmDeps); err != nil {
		return err
	}
	if (o.Priority != nil && (o.Before != "" || o.After != "")) || (o.Before != "" && o.After != "") {
		return core.Validationf(id, "--priority, --before, and --after are mutually exclusive")
	}
	return nil
}

// VetSet judges what a SetOpts says apart from any row — the lane, the epic
// and anchor refs, the start, due and shift spellings, the repeat rule, the flag
// combinations, and the --add-repo/--rm-repo pair and --assignee-repo, which
// resolve against the board's repo universe (so it loads the index), not
// against a row — so a selection's preview refuses up front, whatever the selection's size, what
// --yes would refuse for the flags alone (SetWrite's vet). The row-bound
// refusals (an undated row under --due-shift, a row whose start the write would
// leave after its due, a repeating row under --follows,
// a follower or a row whose series another task holds under --repeat) are the
// previewed write's own, named per row by PreviewWrite. The anchor epic's
// missing day is neither: the apply judges it after every row (Set's post
// hook, SetMany after its loop), so a preview over rows gets it from the
// write, and an empty selection asks VetAnchorDay.
func (a *App) VetSet(o SetOpts) error {
	if err := a.validateSetOpts("", o); err != nil {
		return err
	}
	if len(o.AddRepos) > 0 || len(o.RmRepos) > 0 || o.AssigneeRepo != nil {
		idx, err := a.load()
		if err != nil {
			return err
		}
		universe := repoUniverse(idx, a.BoardRepos)
		for _, args := range [][]string{o.AddRepos, o.RmRepos} {
			if _, err := resolveRepoArgs(args, "", universe); err != nil {
				return err
			}
		}
		if o.AssigneeRepo != nil {
			if _, err := resolveRepoIn(*o.AssigneeRepo, "", universe); err != nil {
				return err
			}
		}
	}
	if _, _, err := a.resolveAnchor(o); err != nil {
		return err
	}
	if o.Repeat != nil {
		if _, err := a.compileRepeat(byFlag, "", *o.Repeat); err != nil {
			return err
		}
	}
	return nil
}

// VetAnchorDay is the refusal VetSet leaves out: `--follows` naming an epic with
// no day (undatedBoxErr). Only an empty selection, preview or --yes, asks it,
// since it reaches no apply; over rows the preview runs the write and --yes
// applies it, and both leave the epic to Set and SetMany, after every row.
func (a *App) VetAnchorDay(o SetOpts) error {
	id, dated, err := a.resolveAnchor(o)
	if err != nil {
		return err
	}
	if id != "" && !dated {
		return undatedBoxErr(id)
	}
	return nil
}

// SetMany applies the same edits to every id in one write and returns the
// per-id series reports, one entry per id in the same order — the batch twin
// of Set, so a bulk `set --lane done` owes the same receipt a single one does. A
// close is a close whatever the arity.
func (a *App) SetMany(ids []string, o SetOpts) ([]*core.Task, []*RepeatReport, error) {
	if err := a.vetSet("", ids, o); err != nil {
		return nil, nil, err
	}
	if len(ids) > 1 && (o.Priority != nil || o.Before != "" || o.After != "") {
		return nil, nil, core.Validationf("", "--priority/--before/--after position ONE task; set them in a separate single-id call")
	}
	if len(ids) > 1 && o.Title != nil {
		return nil, nil, core.Validationf("", "--title names ONE task; set it in a separate single-id call")
	}
	// One instant for the whole batch (see resolveDates): a bulk snooze promises
	// every id for the same moment.
	dates, err := a.resolveDates(o)
	if err != nil {
		return nil, nil, err
	}
	anchor, dated, err := a.resolveAnchor(o)
	if err != nil {
		return nil, nil, err
	}
	epic, err := a.resolveEpicOpt(o)
	if err != nil {
		return nil, nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	ids, o = idx.ResolveIDs(ids), resolveSetRefs(idx, o)
	if err := a.epicSetLaneErr(idx, ids, o); err != nil {
		return nil, nil, err
	}
	if err := a.epicSetFieldsErr(idx, ids, o); err != nil {
		return nil, nil, err
	}
	order, err := a.resolveBatch(idx, ids, "set")
	if err != nil {
		return nil, nil, err
	}
	if o.DueShift != nil {
		// All-or-nothing, like a miss: every undated id is named up front so a
		// selection can be narrowed in one edit, instead of the first one
		// aborting the write and the second surfacing on the retry.
		var undated []string
		for _, id := range order {
			if t, _ := idx.Find(id); t.Due == nil {
				undated = append(undated, id)
			}
		}
		if len(undated) > 0 {
			return nil, nil, undatedShiftErr(undated, len(order))
		}
	}
	if o.movesDates() && len(order) > 1 {
		// The same up-front scan for the rows the write would leave to begin
		// after their deadline, read off a copy: the write itself is the loop's.
		// A row the dates cannot be applied to at all is the loop's to refuse.
		var inverted []string
		for _, id := range order {
			t, _ := idx.Find(id)
			c := core.CloneTask(*t)
			if a.applySetDates(&c, o, dates) == nil && c.StartAfterDue() {
				inverted = append(inverted, id)
			}
		}
		if len(inverted) > 0 {
			return nil, nil, startAfterDueBatchErr(inverted, len(order))
		}
	}
	if anchor != "" {
		// The same up-front, all-or-nothing scan for the two states a follower
		// cannot be in: no date, read off a copy as this write leaves it, and a
		// repeat rule (unless this write drops it). A row the dates cannot be
		// applied to at all is the loop's to refuse.
		var undated, repeating []string
		for _, id := range order {
			t, _ := idx.Find(id)
			c := core.CloneTask(*t)
			if a.applySetDates(&c, o, dates) == nil && c.Undated() {
				undated = append(undated, id)
			}
			if t.Repeat != "" && !o.ClearRepeat {
				repeating = append(repeating, id)
			}
		}
		if len(undated) > 0 {
			return nil, nil, undatedAnchorErr(undated, len(order))
		}
		if len(repeating) > 0 {
			return nil, nil, repeatingAnchorErr(repeating, len(order))
		}
	}
	if o.Repeat != nil && !o.ClearFollows {
		// The mirror scan: a rule bound onto a follower. The per-task check
		// below would name --clear-repeat (the rule the caller just asked for)
		// as the remedy; the pointer is what has to go.
		var followers []string
		for _, id := range order {
			if t, _ := idx.Find(id); t.Follows != "" {
				followers = append(followers, id)
			}
		}
		if len(followers) > 0 {
			return nil, nil, anchoredRepeatErr(followers, len(order))
		}
	}
	now := a.Clock.Now() // the batch's one instant: the lane stamps and the updated stamps
	var occurrences []*pendingOccurrence
	reports := map[string]*RepeatReport{}
	reservedIDs := map[string]bool{}
	forks := a.forkGuardFor(idx, o, order) // before the first row closes anything
	prose := map[string]string{}
	for _, id := range order {
		_, succ, rep, serr := a.applySet(idx, id, o, dates, anchor, epic, now, reservedIDs, forks, prose)
		if serr != nil {
			return nil, nil, serr
		}
		occurrences = append(occurrences, succ)
		reports[id] = rep
	}
	// After the loop: every refusal of a task's own comes first, the epic's
	// day being another object's write (resolveAnchorRef).
	// Nothing has been saved yet.
	if anchor != "" && !dated {
		return nil, nil, undatedBoxErr(anchor)
	}
	// Held to the end: inserting moves core.Index's backing array, and the loop
	// above is holding task pointers into it.
	bodies, err := a.stageSetProse(idx, occurrences, prose)
	if err != nil {
		return nil, nil, err
	}
	if err := a.saveProseAndIndex(idx, bodies); err != nil {
		return nil, nil, err
	}
	out, reps := collectBatch(idx, order, reports)
	return out, reps, nil
}

// applySet mutates one task in an ALREADY-LOADED index and returns any respace
// the relative placement caused. It saves nothing: the caller owns the write, so
// a batch is one Save. id must already resolve. anchor is the resolved epic id
// a `--follows` names ("" when the write does not set one; the caller refuses
// an undated epic after this returns) and epic the resolved `-e` (nil =
// untouched, "" = unfile), both resolved once by the caller (resolveAnchor,
// resolveEpicOpt) so a batch cannot fan out into N epic reads; now is the
// write's one instant (the lane's closed stamp, the `created` of the
// occurrence a close mints and the caller's updated stamp carry it alike).
// forks is the caller's forkGuardFor over every row of the write, built before
// any row is applied. prose collects the one body this edit rewrites — the
// heading a `--title` moves — keyed by id; the caller writes it with the
// generated occurrences' bodies (flushSetProse), after every refusal, so a
// refused set leaves the heading where the title still is.
func (a *App) applySet(idx *core.Index, id string, o SetOpts, dates setDates, anchor string, epic *string, now time.Time, reserved map[string]bool, forks *forkGuard, prose map[string]string) ([]core.PriorityChange, *pendingOccurrence, *RepeatReport, error) {
	t, _ := idx.Find(id)
	before, err := core.MarshalTask(t)
	if err != nil {
		return nil, nil, nil, err
	}
	retitled := false
	if o.Title != nil {
		// The heading is planned here and written by the caller: the shard is
		// the source of truth, and a body with no leading heading is left
		// untouched (retitleHeading).
		title := core.NormalizeTitle(*o.Title)
		body, err := a.Store.LoadBody(id)
		if err != nil {
			return nil, nil, nil, err
		}
		if next, changed := retitleHeading(body, title); changed {
			prose[id], retitled = next, true
		}
		t.Title = title
	}
	// Pre-flight the relative placement against the DESTINATION lane before any
	// mutation, so a bad target aborts with nothing half-applied (the plan
	// itself re-checks after the lane move, when id and ref must already
	// agree).
	if err := a.checkRelativeTarget(idx, t, o); err != nil {
		return nil, nil, nil, err
	}
	nextLabels := t.Labels
	if len(o.AddLabels) > 0 || len(o.RmLabels) > 0 {
		nextLabels = labelDelta(t.Labels, o.AddLabels, namedLabels(t.Labels, o.RmLabels))
	}
	// The repos pair is labelDelta's add and remove, compared as repos are
	// (dropRepos, joinRepos), behind strict resolution — a bare name resolves against the board's
	// repo universe or fails, never a silent new repo. Removing every repo
	// leaves a first-class DRAFT.
	nextRepos := t.Repos
	if len(o.AddRepos) > 0 || len(o.RmRepos) > 0 {
		universe := repoUniverse(idx, a.BoardRepos)
		addR, err := resolveRepoArgs(o.AddRepos, id, universe)
		if err != nil {
			return nil, nil, nil, err
		}
		rmR, err := resolveRepoArgs(o.RmRepos, id, universe)
		if err != nil {
			return nil, nil, nil, err
		}
		nextRepos = joinRepos(dropRepos(t.Repos, o.RmRepos, rmR), addR)
	}
	if len(o.AddRefs) > 0 || len(o.RmRefs) > 0 {
		t.Refs = labelDelta(t.Refs, o.AddRefs, o.RmRefs)
	}
	if len(o.SetMeta) > 0 || len(o.RmMeta) > 0 {
		meta, err := a.metaFromFlags(id, o.SetMeta)
		if err != nil {
			return nil, nil, nil, err
		}
		t.Meta = applyMeta(t.Meta, meta, o.RmMeta)
	}
	if err := a.applySetDeps(idx, t, o); err != nil {
		return nil, nil, nil, err
	}
	// The assignee resolves as a repo does and against the same universe, read
	// before this write's own --add-repo lands: a repo's first mention on the
	// board is its full owner/repo, in either flag.
	nextAssignee := ""
	if o.AssigneeRepo != nil {
		if nextAssignee, err = resolveRepoIn(*o.AssigneeRepo, id, repoUniverse(idx, a.BoardRepos)); err != nil {
			return nil, nil, nil, err
		}
	}
	laneBefore := t.Lane
	if o.Lane != nil {
		// The lane lands HERE, before the position block: `--before/--after`
		// resolve against the DESTINATION lane, which is what a cross-column
		// drop means. Only the series advance waits until the end.
		if relRef, _ := relativeRef(o); o.Priority != nil || relRef != "" {
			a.enterLane(t, *o.Lane, now)
		} else {
			a.applyLane(idx, t, *o.Lane, now)
		}
	}
	renumbered, err := a.applySetPosition(idx, t, o)
	if err != nil {
		return nil, nil, nil, err
	}
	switch {
	case o.ClearValue:
		t.Value = nil
	case o.Value != nil:
		t.Value = cloneIntp(o.Value)
	}
	switch {
	case o.ClearEffort:
		t.Effort = nil
	case o.Effort != nil:
		t.Effort = cloneIntp(o.Effort)
	}
	if err := a.applySetSchedule(t, o, dates, anchor); err != nil {
		return nil, nil, nil, err
	}
	if epic != nil {
		// Resolved ONCE by the caller (resolveEpicOpt) — a batch used to read
		// the epic store for every id it touched.
		t.Epic = *epic
	}
	t.Labels = nextLabels
	t.Repos = nextRepos
	switch {
	case o.ClearAssigneeRepo:
		t.AssigneeRepo = ""
	case nextAssignee != "":
		t.AssigneeRepo = nextAssignee
	}
	// The close runs LAST, so the occurrence is copied from the task as THIS
	// write leaves it: `set --lane done --clear-repeat` ends the series instead of
	// handing it on, `set --lane done --repeat <rule>` carries the NEW rule forward
	// instead of binding it onto the task it just closed, and an occurrence born
	// beside `--add-label`/`-e` inherits the edited values rather than a
	// pre-edit snapshot (which could leave it violating `epic-required`).
	//
	// At `now`, the instant applyLane stamped `closed` with above, never a
	// second clock read: the occurrence's `created` equalling its predecessor's
	// `closed` is what handedOnTo finds the occurrence by, and a second read
	// broke it whenever a second boundary fell between the two.
	var occurrence *pendingOccurrence
	var report *RepeatReport
	if o.Lane != nil {
		r, succ, rerr := a.planRepeat(idx, t, laneBefore, *o.Lane, now, reserved)
		if rerr != nil {
			return renumbered, nil, nil, rerr
		}
		if r != nil {
			consumeRepeat(t)
		}
		if next, ok := prose[id]; ok && succ != nil {
			// planRepeat copied the body as the store holds it; the occurrence
			// carries the title this write gives, so it carries its heading too.
			succ.body = occurrenceBody(next, t.ID)
		}
		report, occurrence = r, succ
	}
	if o.Repeat != nil {
		// Here and nowhere earlier or later. AFTER every refusal about this
		// task alone — no date to count from, a pointer beside the rule, a rule
		// its date cannot begin, a close that cannot advance: the write itself
		// can cure those or they deny the request outright, while this one is
		// cured by writing ANOTHER task (the order undatedBoxErr keeps for the
		// epic's day). BEFORE closedRuleErr, whose "reopen it first" is the
		// very step that forks a series whose occurrence is still open.
		if err := a.seriesForkErr(forks, t, *o.Repeat); err != nil {
			return renumbered, nil, nil, err
		}
	}
	if o.movesSeries() {
		if err := a.closedRuleErr(t); err != nil {
			return renumbered, nil, nil, err
		}
	}
	if err := a.stampIfChanged(t, before); err != nil {
		return renumbered, nil, nil, err
	}
	if o.Note != nil {
		// The lane move's word, composed here and written by the caller with
		// the rest of the prose. After the occurrence above copied the body:
		// a closing note belongs to the occurrence that earned it (moveMany's
		// order). A note is prose, so it always stamps.
		note, err := normalizeNote(id, *o.Note)
		if err != nil {
			return renumbered, nil, nil, err
		}
		body, ok := prose[id]
		if !ok {
			if body, err = a.Store.LoadBody(id); err != nil {
				return renumbered, nil, nil, err
			}
		}
		next, err := core.AppendNote(id, body, note)
		if err != nil {
			return renumbered, nil, nil, err
		}
		prose[id] = next
		a.noteRepeated(idx, id, core.RepeatedHeadings(body, next))
		t.Updated = now
	}
	if retitled {
		// A heading rewrite is PROSE and stamps unconditionally, like every
		// other body write: the shard's own bytes cannot see it, so a title the
		// shard already holds — the case after a hand-edited heading drifted —
		// would move the body and leave the clock alone, invisible to is:stale,
		// revisit and reconcile-gap (t-wdm8).
		t.Updated = now
	}
	return renumbered, occurrence, report, nil
}

// applySetDeps is the dependency half of applySet. The edges land on the task
// in idx itself, so the cycle check of a later dep — and of a later row of the
// same batch — reads the graph as this write has grown it. A refusal leaves
// nothing behind: the index is saved only after every row passed.
func (a *App) applySetDeps(idx *core.Index, t *core.Task, o SetOpts) error {
	if len(o.RmDeps) > 0 {
		// A dep no task holds any more (resolveSetRefs left it as typed) is
		// named in any letter case too, unless the task holds that spelling.
		rm := func(d string) bool {
			return slices.ContainsFunc(o.RmDeps, func(r string) bool {
				return r == d || !slices.Contains(t.Deps, r) && strings.EqualFold(r, d)
			})
		}
		kept := make([]string, 0, len(t.Deps))
		for _, d := range t.Deps {
			if !rm(d) {
				kept = append(kept, d)
			}
		}
		t.Deps = kept
	}
	for _, dep := range o.AddDeps {
		if dep == t.ID {
			return core.Validationf(t.ID, "a task cannot depend on itself")
		}
		if !idx.Has(dep) {
			return a.depMissErr(t.ID, dep, "does not exist")
		}
		if idx.DependsOn(dep, t.ID) {
			return core.Validationf(t.ID, "adding dep %q would create a cycle (%s already depends on %s)", dep, dep, t.ID)
		}
		if !slices.Contains(t.Deps, dep) {
			t.Deps = append(t.Deps, dep)
		}
	}
	return nil
}

// depMissErr refuses a dep that is no task of the board: none is what a dep that
// exists nowhere is told. An archived task's id and an epic's are real, so the
// refusal says which it is instead: read as a typo, they sent the operator to
// look for another id (batchMissErr's reason, for an id a flag names).
func (a *App) depMissErr(subject, dep, none string) *core.Error {
	if epics := a.otherKind([]string{dep}, true); len(epics) > 0 {
		return core.Validationf(subject, "dependency %q is not a task: it is an epic, and a dep names one task (`furrow epic show %s` lists its tasks)", epics[0], epics[0])
	}
	if arch, unread := a.ArchivedContains([]string{dep}); len(arch) > 0 {
		return core.Validationf(subject, "dependency %q is archived%s", arch[0], archivedWay(unread, fmt.Sprintf(": the task is done, so nothing has to wait for it — leave the dep out, or bring the task back first with `furrow unarchive %s`", arch[0])))
	}
	return core.Validationf(subject, "dependency %q %s", dep, none)
}

// stageSetProse gathers every body a set writes — the generated occurrences'
// and the heading a `--title` rewrote — and inserts the occurrences. It writes
// nothing: the caller lands the bodies with the index (saveProseAndIndex).
func (a *App) stageSetProse(idx *core.Index, pending []*pendingOccurrence, prose map[string]string) (map[string]string, error) {
	bodies := occurrenceBodies(pending)
	for id, body := range prose {
		bodies[id] = body
	}
	if len(bodies) > 0 {
		// The save that follows refuses a board carrying a duplicate id
		// (core.CheckUniqueIDs). Ask first: on a store that undoes nothing, a
		// body written ahead of a refused shard is a heading its title does
		// not match.
		if err := core.CheckUniqueIDs(idx); err != nil {
			return nil, err
		}
	}
	a.insertOccurrences(idx, pending)
	return bodies, nil
}

// relativeRef is the one `--before`/`--after` a set names: the ref and which
// side of it ("" when the write positions nothing).
func relativeRef(o SetOpts) (ref string, before bool) {
	if o.Before != "" {
		return o.Before, true
	}
	return o.After, false
}

// resolveSetRefs is o with each task it names — a dep to add or to drop, the
// task --before/--after positions against — spelled as that task's id
// (Index.ResolveID), so an edge typed in upper case lands as the task's own
// id, and is refused or matched as that id is.
func resolveSetRefs(idx *core.Index, o SetOpts) SetOpts {
	o.AddDeps, o.RmDeps = idx.ResolveIDs(o.AddDeps), idx.ResolveIDs(o.RmDeps)
	if o.Before != "" {
		o.Before = idx.ResolveID(o.Before)
	}
	if o.After != "" {
		o.After = idx.ResolveID(o.After)
	}
	return o
}

// checkRelativeTarget is applySet's pre-flight on `--before/--after`: the
// ref must be another task, present, and in the DESTINATION lane.
func (a *App) checkRelativeTarget(idx *core.Index, t *core.Task, o SetOpts) error {
	relRef, _ := relativeRef(o)
	if relRef == "" {
		return nil
	}
	if relRef == t.ID {
		return core.Validationf(t.ID, "--before/--after must name a different task")
	}
	rt, ri := idx.Find(relRef)
	if ri < 0 {
		return a.notFoundTask(relRef)
	}
	dest := t.Lane
	if o.Lane != nil {
		dest = *o.Lane
	}
	if rt.Lane != dest {
		return core.Validationf(t.ID, "relative target %s is in lane %q, not the destination lane %q — relative order only exists within one lane", relRef, rt.Lane, dest)
	}
	return nil
}

// applySetPosition is the priority half of applySet: an explicit `-p`, or a
// relative placement planned against the lane t now sits in, with the respace
// it caused (nil when the write positions nothing).
func (a *App) applySetPosition(idx *core.Index, t *core.Task, o SetOpts) ([]core.PriorityChange, error) {
	relRef, relBefore := relativeRef(o)
	switch {
	case o.Priority != nil:
		t.Priority = *o.Priority
		a.noteSharedPriority(idx, t)
	case relRef != "":
		target, changes, err := idx.PlanRelativePriority(t.ID, relRef, relBefore, a.Cfg.PriorityDefault, a.Cfg.PriorityStep)
		if err != nil {
			return nil, err
		}
		t.Priority = target
		applyRespace(idx, changes)
		return changes, nil
	}
	return nil, nil
}

// applySetSchedule is everything a set does to what a close reads — the dates,
// then the rule and the pointer bound to it — in the one order the write uses;
// an edit that can change what a close does to a series belongs in here.
func (a *App) applySetSchedule(t *core.Task, o SetOpts, dates setDates, anchor string) error {
	// Which date the series counted from, read before the write moves one.
	_, counted := seriesDate(t)
	if err := a.applySetDates(t, o, dates); err != nil {
		return err
	}
	if o.movesDates() && t.StartAfterDue() {
		return a.startAfterDueErr(byFlag, t)
	}
	return a.applySetSeries(t, o, anchor, counted)
}

// closedRuleErr is a set's end-state invariant, asked where the end state is
// known — after the close, which consumes the rule it hands on: a task that is
// closed cannot carry a live rule. `set --lane done --repeat X` is fine — the
// close consumed it and handed X to the occurrence — but `set <closed-id>
// --repeat X` would arm a rule on a task nothing will ever close again, the
// state `add --lane done --repeat` already refuses. applySet refuses with it.
// Its remedy — reopen — is
// only sound because seriesForkErr has already turned away the task whose
// occurrence is still running: there the reopen is what forks the series.
func (a *App) closedRuleErr(t *core.Task) error {
	if t.Repeat != "" && t.Lane == a.Cfg.DoneLane {
		return core.Validationf(t.ID, "task %s is closed, so a repeat rule on it could never fire — reopen it first (`furrow move %s %s`), or drop the rule", t.ID, t.ID, core.ShellQuote(a.Cfg.DefaultLane))
	}
	return nil
}

// applySetDates is the date half of applySet: clear, the caller's one resolved
// instant, or, for the due, a per-task shift from the task's own stamp. The order
// of the two dates is the caller's to judge, on the task as this leaves it.
func (a *App) applySetDates(t *core.Task, o SetOpts, dates setDates) error {
	switch {
	case o.ClearStart:
		t.Start = nil
	case dates.start != nil:
		d := *dates.start
		t.Start = &d
	}
	switch {
	case o.ClearDue:
		t.Due = nil
	case dates.due != nil:
		// The instant the CALLER resolved (resolveDates), not a fresh parse: a bulk
		// set must stamp every task with the same promise, and `--due +1d` snoozes
		// from now rather than from a stamp that may already be days in the past.
		d := *dates.due
		t.Due = &d
	case o.DueShift != nil:
		// Per task, from ITS stamp — the one place the two due flags part ways.
		if t.Due == nil {
			return undatedShiftErr([]string{t.ID}, 1)
		}
		shifted, err := ShiftDue(*t.Due, *o.DueShift, a.loc())
		if err != nil {
			// ShiftDue judges an instant, not a task, so its refusal names none;
			// the row is named here, where a selection can narrow by it.
			var ce *core.Error
			if errors.As(err, &ce) && ce.Subject == "" {
				named := *ce
				named.Subject = t.ID
				return &named
			}
			return err
		}
		t.Due = &shifted
	}
	if (o.ClearStart || o.ClearDue) && t.Undated() {
		// A task whose last date is gone has nothing left to follow with: the
		// pointer goes too rather than lingering as an anchor-undated warn.
		t.Follows = ""
	}
	return nil
}

// applySetSeries is the repeat-and-anchor half of applySet: the rule and the
// pointer land, then the END state is judged, so every ordering of the flags
// in one write is refused or accepted the same way. counted is the field the
// task's series counted from before this write moved a date (seriesDate).
func (a *App) applySetSeries(t *core.Task, o SetOpts, anchor string, counted dateField) error {
	if !o.movesSeries() && !o.movesDates() {
		// Nothing here moves, so there is no end state of this write's to
		// judge (movesSeries).
		return nil
	}
	id := t.ID
	switch {
	case o.ClearRepeat:
		t.Repeat = ""
		t.RepeatAnchor = nil
	case o.Repeat != nil:
		if err := a.bindRepeat(id, t, *o.Repeat); err != nil {
			return err
		}
	}
	if t.Repeat != "" {
		// A series counts from a date of its task: dropping the last one would
		// leave the rule with nothing to expand from, so furrow refuses rather
		// than silently ending the series or inventing a date. The check reads
		// the END state, so the remedy is one write — "drop the rule first" sent
		// the operator to two.
		date, field := seriesDate(t)
		if date == nil {
			clears := ""
			if o.ClearStart {
				clears += " --clear-start"
			}
			if o.ClearDue || !o.ClearStart {
				clears += " --clear-due"
			}
			return core.Validationf(id, "task %s repeats, so it must keep the date its series counts from, a due or a start — to end the series, drop the rule in the same write: `furrow set %s --clear-repeat%s`", id, id, clears)
		}
		// The series may move to the task's other date only with its rule bound
		// again, which this write did not do.
		if o.Repeat == nil && field.edge != counted.edge {
			return a.seriesDateErr(t, o, counted)
		}
	}
	if !o.movesSeries() {
		// A start cannot leave a follower without a date (movesSeries).
		return nil
	}
	switch {
	case o.ClearFollows:
		t.Follows = ""
	case anchor != "":
		t.Follows = anchor
	}
	// The follower invariants, checked on the END state so every ordering of
	// the flags in one write is judged the same: a pointer needs a start or a due
	// to move and cannot sit beside a rule (a series follows its own
	// repeat_anchor).
	// The batch path names every offender up front (SetMany); this is the
	// single-id refusal and the batch's per-task backstop.
	if t.Follows != "" && t.Undated() {
		return undatedAnchorErr([]string{id}, 1)
	}
	if t.Follows != "" && t.Repeat != "" {
		if o.Repeat != nil && o.Follows == nil {
			// This write bound the rule onto an existing follower: the pointer
			// is the thing to drop, not the rule just asked for.
			return anchoredRepeatErr([]string{id}, 1)
		}
		return repeatingAnchorErr([]string{id}, 1)
	}
	return nil
}

// resolveEpicOpt resolves a `-e` once for a whole write: nil when the write
// does not touch the epic, a pointer to "" for `--clear-epic` (unfile), else the
// resolved id. validateSetOpts already refused a ref that does not resolve.
func (a *App) resolveEpicOpt(o SetOpts) (*string, error) {
	if o.ClearEpic {
		empty := ""
		return &empty, nil
	}
	if o.Epic == nil {
		return nil, nil
	}
	id, err := a.ResolveEpic(*o.Epic)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// resolveAnchor binds a set's `--follows` reference to the epic id it names,
// once per call, and reports whether that epic carries a day
// (resolveAnchorRef's rules: the caller refuses an undated epic after the
// task's own refusals). "" when the call sets none.
func (a *App) resolveAnchor(o SetOpts) (id string, dated bool, err error) {
	if o.Follows == nil {
		return "", false, nil
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return "", false, err
	}
	id, dated, err = a.resolveAnchorRef(*o.Follows, epics)
	return id, dated, a.epicRefMiss(*o.Follows, err)
}

// resolveBatch is the batch mutators' id resolution: the ids deduped to their
// first occurrence, in input order, every one present — or the all-or-nothing
// miss (batchMissingErr, verb-worded) with nothing resolved. moveMany and
// SetMany carried it twice, 15 of 16 lines the same (t-gq4v).
func (a *App) resolveBatch(idx *core.Index, ids []string, verb string) ([]string, error) {
	order, missing := []string{}, []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		id = idx.ResolveID(id)
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, i := idx.Find(id); i < 0 {
			missing = append(missing, id)
			continue
		}
		order = append(order, id)
	}
	if len(missing) > 0 {
		return nil, a.batchMissingErr(missing, len(order)+len(missing), verb)
	}
	return order, nil
}

// undatedShiftErr is `--due-shift` on a task that carries no due: there is no
// stamp to move, and dating it from now would be the snooze wearing the other
// flag's name. Refused all-or-nothing like a batch miss, with every undated id
// in details.undated; subject is the task when there is exactly one.
func undatedShiftErr(undated []string, total int) *core.Error {
	return refusedBatchErr(undated, total, "undated", "carry no due to shift — nothing was set; narrow the selection to dated tasks (-q has:due) or promise one first (--due <date>)")
}

// refusedBatchErr is the shape every all-or-nothing state refusal takes
// (undatedShiftErr, undatedAnchorErr, repeatingAnchorErr, anchoredRepeatErr):
// "N of M task(s) <what>", the offending ids under details.<key>, and the task
// as subject when the batch is exactly one.
func refusedBatchErr(ids []string, total int, key, what string) *core.Error {
	subject := ""
	if total == 1 {
		subject = ids[0]
	}
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation, Subject: subject,
		Msg:     fmt.Sprintf("%d of %d task(s) %s", len(ids), total, what),
		Details: map[string]any{key: ids},
	}
}

// collectBatch is the batch mutators' result: the saved tasks and their series
// reports, one per id in order.
func collectBatch(idx *core.Index, order []string, reports map[string]*RepeatReport) ([]*core.Task, []*RepeatReport) {
	out := make([]*core.Task, 0, len(order))
	reps := make([]*RepeatReport, 0, len(order))
	for _, id := range order {
		saved, _ := idx.Find(id)
		out = append(out, saved)
		reps = append(reps, reports[id])
	}
	return out, reps
}
