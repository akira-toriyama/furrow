package cli

import (
	"strings"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

// newSetCmd is the one field editor: every edit to a task's shard fields is a
// flag here (the title, the lane and position, the estimates, the label, repo
// and ref lists, the epic, the due and its rule), and several ride one write.
func newSetCmd() *cobra.Command {
	var f setFlags
	cmd := &cobra.Command{
		Use:   "set [<id>...]",
		Short: "Edit a task's fields, several in one write (title, lane, priority, value, effort, labels, repos, refs, deps, assignee repo, epic, due, repeat, follows)",
		Long: "Edit a task's fields — `set` is the one command that does, and several\n" +
			"edits ride a single write. The flags follow one grammar: a single-valued\n" +
			"field is --<field> <value> and --clear-<field>, a list is --add-<field>\n" +
			"and --rm-<field> (repeatable; adding a member already present or removing\n" +
			"one already absent is a no-op), and an empty value is exit 2, never a\n" +
			"clear. Rename the task (--title: the shard's title and the body's leading\n" +
			"`# ` heading move together, so they never drift; a body with no leading\n" +
			"heading is left untouched, and a title names ONE task), move a lane (--lane;\n" +
			"--note \"<text>\" beside it appends why to the body in the same write —\n" +
			"`furrow move --note`'s contract, exit 2 without --lane or when empty),\n" +
			"position the task (--priority sets the sparse integer as given, lower =\n" +
			"higher up, and a value another task in the lane already holds is disclosed\n" +
			"in a stderr note; --before/--after slot it beside a task in the destination\n" +
			"lane — so a cross-lane drop is lane + position in ONE write), set or clear\n" +
			"the 1..5 value/effort estimates (an out-of-range score is clamped into\n" +
			"1..5 and SIGNALED, so an explicit score is never silently rounded: a\n" +
			"stderr note plus `clamped: [{field, requested, stored}]` in the --json\n" +
			"envelope; the two derive ROI = value/effort, which `furrow show <id>` prints\n" +
			"and `-q 'roi:>=2'` selects on, while `ls --sort value` orders by value\n" +
			"alone), add/remove labels, attach/detach repos\n" +
			"(--add-repo/--rm-repo — strict resolution: a full owner/repo, or a short name that must\n" +
			"match exactly one known repo, else exit 2 with candidates; removing the last repo leaves a first-class\n" +
			"DRAFT), add/remove refs (--add-ref/--rm-ref: a file:line or URL, stored\n" +
			"verbatim and never checked for existence; refs keep the order they were\n" +
			"given, so an add appends), add/remove dependencies (--add-dep/--rm-dep\n" +
			"<id>: the task waits on each id added — it must name a task on the\n" +
			"board, never the task itself, and never close a cycle, judged against\n" +
			"the graph as the write grows it; the write is all-or-nothing. `furrow\n" +
			"show <id>` reads the edges both ways, `deps` and `blocks`, and `furrow ls\n" +
			"--all -q depends-on:<id>` lists the dependents as rows), name the one repo that WORKS the task (--assignee-repo, resolved\n" +
			"the same way; `repos` says where the change lands, this says which\n" +
			"checkout carries it out. It may be a repo the task does not belong to —\n" +
			"the task is then delegated, `-q is:delegated` — or one of its own, which\n" +
			"narrows a task of several repos to the one that works it. One repo at\n" +
			"most; --clear-assignee-repo removes it, and `-q assignee-repo:<repo>` /\n" +
			"`has:assignee-repo` select by it), and file the task under\n" +
			"an epic (-e; --clear-epic unfiles it), and set or clear the due date (--due/--clear-due, where\n" +
			"--due +1d is the snooze, measured from now, and a bare date or datetime is\n" +
			"read in the board's [due].timezone — an RFC3339 instant carries its own\n" +
			"zone, and `ls --json` prints stored dues as UTC instants; on a repeating\n" +
			"task it moves THIS occurrence only — the series anchor never moves — and\n" +
			"--clear-due there is exit 2; --due-shift +7d instead moves the due each\n" +
			"task ALREADY carries by that offset — the reschedule, when the date the\n" +
			"promises were derived from moved: every selected due keeps its distance\n" +
			"to its neighbours, where one shared --due would flatten them onto a\n" +
			"single instant. Units m/h/d/w: days and weeks are calendar days in the\n" +
			"board's zone, so the wall clock survives a DST boundary (a clock the\n" +
			"target day skips lands the gap's width later, never earlier; a bare\n" +
			"date keeps its day); minutes\n" +
			"and hours are exact. A task with no due is refused, every undated id\n" +
			"named in details.undated and nothing written, and it never rides with\n" +
			"--due/--clear-due; on a repeating task it, too, moves this occurrence\n" +
			"only), and bind or drop a recurrence rule (--repeat <rule>: the\n" +
			"spellings of `furrow add --help` — `weekly on mon,thu`, `monthly on last\n" +
			"fri`, a raw RRULE line — with the same endings, `until <date>` or `for <n>\n" +
			"times`;\n" +
			"anchored to the due of the same write — so `--due <date> --repeat <rule>`\n" +
			"in ONE write is how a series is re-anchored, --due alone never is, and\n" +
			"--repeat alone re-anchors the rule to the due the task already carries;\n" +
			"a rule is refused, exit 2, where the task's series would then run on two\n" +
			"tasks — a close hands the rule to the occurrence it mints, so a series is\n" +
			"a chain of `previous:` links with the rule on ONE open task of it: an open\n" +
			"task already holding the rule above or below this one in its chain refuses\n" +
			"the bind, and so do two tasks of one chain in one write. That refusal\n" +
			"comes after the task's own (no due, a pointer, a rule its due cannot\n" +
			"start), names the holder, and prints `furrow set <it> --repeat <rule>`\n" +
			"when the rule can be bound from the holder's due. What the write does not\n" +
			"see, lint's `repeat-fork` reports — on a lint run, never as a note on the\n" +
			"write: two occurrences of one predecessor, and a chain that passes through\n" +
			"the archive. Neither sees a chain `rm --force` cut (it de-links it), and\n" +
			"both believe a hand-written `previous:` line;\n" +
			"--clear-repeat), and mark the due as FOLLOWING an epic's day (--follows <epic>:\n" +
			"the epic must already carry one, `furrow epic set --anchor YYYY-MM-DD`; when\n" +
			"that day moves, this due moves with it by the same calendar-day delta —\n" +
			"the reschedule, one command instead of a --due-shift per guess. The\n" +
			"pointer needs a due (a task with none is refused, every undated id in\n" +
			"details.undated, nothing written — promise one in the same write with\n" +
			"--due) and never sits beside a repeat rule (a series follows its own\n" +
			"repeat_anchor; details.repeating); --clear-due drops it with the due;\n" +
			"--clear-follows drops it alone, the due stays. `show` prints the due as\n" +
			"D-N against the epic's day; `-q follows:<epic>` / `has:follows` select the\n" +
			"followers, `has:due no:follows` the dates the other side or the calendar\n" +
			"fixed). At least one change is required; an unknown lane is\n" +
			"exit 2 with the configured lanes in candidates (like move/add) and an\n" +
			"unresolvable -e epic exits 2 with the known epics,\n" +
			"and a relative target outside the destination lane is exit 2. A\n" +
			"relative placement that has to respace the lane does so in the same write\n" +
			"(all-or-nothing) and reports the neighbors' {id, from_priority,\n" +
			"to_priority} moves in `renumbered`, with a stderr note naming the count;\n" +
			"the respaced neighbors' `updated` stays put, since a respace is positional\n" +
			"bookkeeping, not progress. A --repeat\n" +
			"bind whose rule skips the months (or years) lacking its day, or whose anchor\n" +
			"is not a date the rule lands on, says so: a stderr note, and the same\n" +
			"messages in the envelope's `repeat_warnings` (absent when there are none) —\n" +
			"on the CLOSED task's when the write also closes it, since the rule passes\n" +
			"to the occurrence its `repeat` names. An absolute --due that leaves a\n" +
			"repeating task's due where its series never lands (another clock, a day\n" +
			"the rule does not name), or carries it past other occurrences, says so\n" +
			"the same way: only this occurrence moved, the occurrences between its old\n" +
			"date and the new one are never created — so a deadline that has to outlast\n" +
			"occurrences belongs on another task's due — and what a close now hands\n" +
			"back. An offset (+1d, --due-shift) stays silent — a delta can only mean\n" +
			"this occurrence — and so does a date the series lands on with none\n" +
			"between. An empty --due '' is exit 2, never a silent clear (--clear-due is\n" +
			"the clear).\n\n" +
			"Several ids apply the SAME edits to all of them in ONE all-or-nothing\n" +
			"write (bulk triage): a miss sets NOTHING and exits 1 with every miss in\n" +
			"details.missing, and --json is ALWAYS an array of envelopes, one per id\n" +
			"(a single id is a one-element array; the preview of a -q selection is\n" +
			"one {dry_run, tasks} object instead). The position flags\n" +
			"(--priority/--before/--after) apply to ONE task and are exit 2 for two or\n" +
			"more ids, and so is --title.\n\n" +
			"Instead of enumerating ids, SELECT the targets with -q, the read side's\n" +
			"typed query, under the board scope exactly as in ls (--all-repos lifts\n" +
			"it). -q is the one flag that selects: every field flag here WRITES, so a\n" +
			"label is selected with `-q label:<label>` and added with --add-label. The\n" +
			"selection previews until --yes by running the write where nothing lands\n" +
			"(`refused`, `refusals`, `moves` and `series` are `furrow done --help`'s\n" +
			"preview contract; a flag the apply would refuse on its own, like an epic or\n" +
			"rule that does not resolve, is exit 2 before any preview — except a\n" +
			"--follows epic with no day yet, which the apply judges after every row, so\n" +
			"a row the preview marks refused shows first), applies as the same single\n" +
			"all-or-nothing write, matches-nothing is exit 0 with a stderr note, and it\n" +
			"refuses to combine with ids, the position flags (a position places ONE\n" +
			"task) or --title — the full contract is spelled out in\n" +
			"`furrow done --help`. The human preview prints each dated row the write\n" +
			"would re-date with the due it would get (→); with --due-shift a row with\n" +
			"no due is one --yes refuses. With --lane naming the done lane the preview\n" +
			"also says what each close would do to its series (the row tag and JSON\n" +
			"`series` of `furrow done --help`), answered from the task as THIS write\n" +
			"would leave it: --clear-repeat ends the series and mints nothing (no tag,\n" +
			"no entry), --repeat hands the new rule on — from a row that carried\n" +
			"none, too — and a --due or --due-shift moves the due the next occurrence\n" +
			"is counted from. An explicit id list gets that preview through\n" +
			"`-q 'id:<a>,<b>'` — under the board scope, so add --all-repos to see every id\n" +
			"the id form would write; there is no dry-run flag on the id form. A\n" +
			"`set` that wrote a due echoes it on the human line, in the board's\n" +
			"calendar.",
		Example: "  furrow set t-k3m9p --lane ready --value 4 --effort 2 --add-label bug\n" +
			"  furrow set t-k3m9p --title \"a clearer, shorter title\"\n" +
			"  furrow set t-k3m9p --lane ready --before t-x1y2z\n" +
			"  furrow set t-k3m9p --priority 90\n" +
			"  furrow set t-k3m9p --add-ref internal/cli/root.go:42 --rm-ref docs/old.md:10\n" +
			"  furrow set t-k3m9p --add-dep t-a1b2c --add-dep t-d4e5f   # wait on both, one write\n" +
			"  furrow set t-k3m9p --rm-dep t-a1b2c\n" +
			"  furrow set t-k3m9p -e e-v0zdq\n" +
			"  furrow set t-k3m9p --clear-epic          # unfile it\n" +
			"  furrow set t-k3m9p t-x1y2z t-9f2qr --lane backlog --add-label triaged\n" +
			"  furrow set t-a1b2c t-b2c3d t-c3d4e --add-repo owner/app   # bulk attach, one write\n" +
			"  furrow set t-k3m9p --assignee-repo owner/tools            # owner/tools works it; its repos stay where the change lands\n" +
			"  furrow set t-k3m9p --due 2026-08-04     # promise it for that whole day\n" +
			"  furrow set t-k3m9p --due +1d            # snooze a day from now\n" +
			"  furrow set t-k3m9p --due-shift +7d      # a week later than it is now promised for\n" +
			"  furrow set -q 'id:t-k3m9p,t-x1y2z' --all-repos --due-shift -1d   # ids, previewed via -q id: over the whole board\n" +
			"  furrow set t-k3m9p --due 2026-11-07 --follows e-v0zdq   # promised for D-14 of the epic's day, and follows it\n" +
			"  furrow set -q 'epic:e-v0zdq has:due no:repeat' --follows e-v0zdq   # preview: mark the dues that follow the epic's day\n" +
			"  furrow ls -q 'has:due no:follows'        # the dates the other side (or the calendar) fixed\n" +
			"  furrow set t-k3m9p --clear-value --rm-label wip\n" +
			"  furrow set -q 'lane:inbox label:bug' -e e-v0zdq        # preview\n" +
			"  furrow set -q 'lane:inbox label:bug' -e e-v0zdq --yes  # one write",
		Args: f.sel.args,
		RunE: func(cmd *cobra.Command, args []string) error { return runSet(cmd, args, &f) },
	}
	cmd.Flags().StringVar(&f.title, "title", "", "rename the task (the shard's title and the body's leading heading; one task per write)")
	cmd.Flags().StringVar(&f.lane, "lane", "", "move to this lane")
	addNoteFlag(cmd, &f.note, "with --lane: append this note — why the task moves — to each task's body")
	cmd.Flags().StringVarP(&f.epicRef, "epic", "e", "", "re-file under this epic (id, unique id prefix, or unique title substring)")
	cmd.Flags().BoolVar(&f.clearEpic, "clear-epic", false, "unfile the task (it then belongs to no epic)")
	cmd.Flags().IntVarP(&f.priority, "priority", "p", 0, "set the sparse priority directly (a value already held in the lane is disclosed in a note)")
	cmd.Flags().StringVar(&f.before, "before", "", "place immediately before this task (in the destination lane)")
	cmd.Flags().StringVar(&f.after, "after", "", "place immediately after this task (in the destination lane)")
	cmd.Flags().IntVar(&f.value, "value", 0, "set the 1..5 value estimate")
	cmd.Flags().IntVar(&f.effort, "effort", 0, "set the 1..5 effort estimate")
	cmd.Flags().BoolVar(&f.clearValue, "clear-value", false, "clear the value estimate")
	cmd.Flags().BoolVar(&f.clearEffort, "clear-effort", false, "clear the effort estimate")
	cmd.Flags().StringVar(&f.due, "due", "", "set the due date: 2026-08-04 (that whole day), 2026-08-04T10:30, an RFC3339 instant, or an offset like +1d (the snooze)")
	cmd.Flags().BoolVar(&f.clearDue, "clear-due", false, "clear the due date")
	cmd.Flags().StringVar(&f.dueShift, "due-shift", "", "move the due each task already carries by a signed offset: +7d, -1w, +2h (m/h/d/w; days and weeks are calendar days in the board's zone, hours and minutes exact); refused on a task with no due")
	cmd.Flags().StringVar(&f.repeatSpec, "repeat", "", "recur when closed: daily | every 2 weeks on mon,thu | monthly on last fri | ... (the task must carry a due; a raw RRULE line also works, minus a DTSTART)")
	cmd.Flags().BoolVar(&f.clearRepeat, "clear-repeat", false, "stop this task recurring (drops the rule and its anchor)")
	cmd.Flags().StringVar(&f.followsRef, "follows", "", "make the due follow this epic's day (id, unique prefix, or unique title substring; the epic must carry one): when the day moves, so does the due; needs a due, refused beside --repeat")
	cmd.Flags().BoolVar(&f.clearFollows, "clear-follows", false, "stop the due following an epic's day (the due stays)")
	// Without this the rebind is silently discarded: applySetSeries's switch puts
	// --clear-repeat first, so `--repeat X --clear-repeat` looked like it took.
	cmd.MarkFlagsMutuallyExclusive("repeat", "clear-repeat")
	cmd.MarkFlagsMutuallyExclusive("follows", "clear-follows")
	cmd.MarkFlagsMutuallyExclusive("follows", "clear-due")
	cmd.MarkFlagsMutuallyExclusive("follows", "repeat")
	// StringSlice, not StringArray: comma is how every label surface splits —
	// `-l a,b` is OR on reads. As StringArray, `set --add-label "a,b"` stored the
	// single label "a,b", which NO read filter can match (`-l "a,b"` means a OR b),
	// so the write produced data unreachable by the tool that wrote it.
	cmd.Flags().StringSliceVar(&f.addLabels, "add-label", nil, "add a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&f.rmLabels, "rm-label", nil, "remove a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&f.addRepos, "add-repo", nil, "attach a repo (owner/repo or a unique short name; repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&f.rmRepos, "rm-repo", nil, "detach a repo (same forms; removing the last one leaves a draft; repeatable; comma-separated)")
	// StringArray, not StringSlice: a ref is free text (a URL keeps its query
	// commas, a path may carry a quote), so each value is stored verbatim.
	cmd.Flags().StringArrayVar(&f.addRefs, "add-ref", nil, "add a ref (file:line or URL; verbatim, never checked for existence; repeatable)")
	cmd.Flags().StringArrayVar(&f.rmRefs, "rm-ref", nil, "remove a ref (exact match; verbatim; repeatable)")
	cmd.Flags().StringSliceVar(&f.addDeps, "add-dep", nil, "add a dependency: the id of a task this one waits on (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&f.rmDeps, "rm-dep", nil, "remove a dependency (repeatable; comma-separated)")
	cmd.Flags().StringVar(&f.assigneeRepo, "assignee-repo", "", "name the one repo that works the task (owner/repo or a unique short name; it need not be one of the task's repos)")
	cmd.Flags().BoolVar(&f.clearAssigneeRepo, "clear-assignee-repo", false, "remove the assignee repo (the task then names no repo that works it)")
	cmd.MarkFlagsMutuallyExclusive("assignee-repo", "clear-assignee-repo")
	cmd.MarkFlagsMutuallyExclusive("epic", "clear-epic")
	cmd.MarkFlagsMutuallyExclusive("value", "clear-value")
	cmd.MarkFlagsMutuallyExclusive("effort", "clear-effort")
	cmd.MarkFlagsMutuallyExclusive("due", "clear-due", "due-shift")
	cmd.MarkFlagsMutuallyExclusive("priority", "before", "after")
	addSelectorFlags(cmd, &f.sel)
	return cmd
}

// setFlags is the storage behind `set`'s flags — one struct, so the command's
// phases (opts, the selection, the apply) are functions with a name and a
// length of their own instead of one closure over twenty locals.
type setFlags struct {
	title        string
	lane         string
	note         string
	value        int
	effort       int
	clearValue   bool
	clearEffort  bool
	addLabels    []string
	rmLabels     []string
	addRepos     []string
	rmRepos      []string
	addRefs      []string
	rmRefs       []string
	addDeps      []string
	rmDeps       []string
	epicRef      string
	clearEpic    bool
	priority     int
	before       string
	after        string
	due          string
	clearDue     bool
	dueShift     string
	repeatSpec   string
	clearRepeat  bool
	followsRef   string
	clearFollows bool
	sel          writeSelector

	assigneeRepo      string
	clearAssigneeRepo bool
}

// opts is the edit the flags describe. A pointer field is set only when its
// flag was passed, so the app can tell "clear" from "untouched".
func (f *setFlags) opts(cmd *cobra.Command) app.SetOpts {
	o := app.SetOpts{
		Before:       f.before,
		After:        f.after,
		AddLabels:    f.addLabels,
		RmLabels:     f.rmLabels,
		AddRepos:     f.addRepos,
		RmRepos:      f.rmRepos,
		AddRefs:      f.addRefs,
		RmRefs:       f.rmRefs,
		AddDeps:      f.addDeps,
		RmDeps:       f.rmDeps,
		ClearEpic:    f.clearEpic,
		ClearValue:   f.clearValue,
		ClearEffort:  f.clearEffort,
		ClearDue:     f.clearDue,
		ClearRepeat:  f.clearRepeat,
		ClearFollows: f.clearFollows,

		ClearAssigneeRepo: f.clearAssigneeRepo,
	}
	changed := cmd.Flags().Changed
	if changed("repeat") {
		// The bind-time note needs the anchor the rule will be bound to, which
		// is the task's due — so it is emitted after the write, off the stored
		// fields, rather than guessed at here.
		o.Repeat = &f.repeatSpec
	}
	if changed("title") {
		o.Title = &f.title
	}
	if changed("lane") {
		o.Lane = &f.lane
	}
	if changed("priority") {
		p := f.priority
		o.Priority = &p
	}
	if changed("value") {
		v := f.value
		o.Value = &v
	}
	if changed("effort") {
		e := f.effort
		o.Effort = &e
	}
	if changed("epic") {
		o.Epic = &f.epicRef
	}
	if changed("due") {
		o.Due = &f.due
	}
	if changed("due-shift") {
		o.DueShift = &f.dueShift
	}
	if changed("follows") {
		o.Follows = &f.followsRef
	}
	if changed("assignee-repo") {
		o.AssigneeRepo = &f.assigneeRepo
	}
	return o
}

// setHasEdit is the app's own at-least-one-change rule, asked before a
// selection is resolved so the preview never shows a write the apply would
// refuse for carrying nothing.
func setHasEdit(o app.SetOpts) bool {
	return o.Lane != nil || o.Value != nil || o.Effort != nil || o.Epic != nil || o.ClearEpic || o.Due != nil ||
		o.DueShift != nil || o.Follows != nil || o.ClearFollows ||
		len(o.AddRefs) > 0 || len(o.RmRefs) > 0 ||
		len(o.AddDeps) > 0 || len(o.RmDeps) > 0 ||
		o.AssigneeRepo != nil || o.ClearAssigneeRepo ||
		o.ClearValue || o.ClearEffort || o.ClearDue || o.ClearRepeat || o.Repeat != nil ||
		len(o.AddLabels) > 0 || len(o.RmLabels) > 0 ||
		len(o.AddRepos) > 0 || len(o.RmRepos) > 0
}

// runSet is `set`'s RunE: vet the flags, turn a selection into ids (or stop
// at its preview), then apply the one edit to every id in a single write.
func runSet(cmd *cobra.Command, args []string, f *setFlags) error {
	// Before the board opens: a note on stdin is read while no lock is held.
	notePtr, err := readNoteFlag(cmd, f.note)
	if err != nil {
		return err
	}
	a, err := openApp()
	if err != nil {
		return err
	}
	o := f.opts(cmd)
	o.Note = notePtr
	// subject names the task in a flag-validation error; a -q
	// selection has no single task to blame, so it stays "".
	subject := ""
	if len(args) > 0 {
		subject = args[0]
	}
	// An empty --due is exit 2, never a silent clear: a caller building
	// `--due "$WHEN"` with an unset $WHEN has a bug, and --clear-due already
	// spells the clear. Checked before the generic guard so the message can
	// name the flag that DOES mean "remove it".
	if err := emptyFlagRemedyErr(cmd, subject,
		flagRemedy{"title", "pass the new title"},
		flagRemedy{"epic", "pass the epic to file the task under, or use --clear-epic to unfile it"},
		flagRemedy{"due", "pass a date, or use --clear-due to remove it"},
		flagRemedy{"due-shift", "pass a signed offset like +7d"},
		flagRemedy{"follows", "pass the epic whose day the due follows, or use --clear-follows to remove it"},
		flagRemedy{"assignee-repo", "pass the repo that works the task, or use --clear-assignee-repo to remove it"},
	); err != nil {
		return err
	}
	if err := emptyFlagErr(cmd, subject, "before", "after", "add-label", "rm-label", "add-repo", "rm-repo", "add-ref", "rm-ref", "add-dep", "rm-dep", "lane"); err != nil {
		return err
	}
	if err := f.sel.guard(cmd, args); err != nil {
		return err
	}
	if f.sel.active(cmd) {
		ids, answered, err := setSelect(cmd, a, &f.sel, o)
		if err != nil || answered {
			return err
		}
		args = ids
	}
	return setApply(a, args, o)
}

// setSelect turns `set`'s -q selection into the ids to write: the
// flag-only refusals first (so the preview never shows a write --yes would
// refuse), then the preview unless --yes. answered is true when the call has
// already said everything there is to say — a preview printed, or an empty
// selection disclosed — and nothing is to be written.
func setSelect(cmd *cobra.Command, a *app.App, sel *writeSelector, o app.SetOpts) (ids []string, answered bool, err error) {
	if cmd.Flags().Changed("priority") || cmd.Flags().Changed("before") || cmd.Flags().Changed("after") {
		return nil, false, core.Validationf("", "the position flags place ONE task; they cannot ride a -q selection")
	}
	if cmd.Flags().Changed("title") {
		return nil, false, core.Validationf("", "--title names ONE task; it cannot ride a -q selection")
	}
	// Vet what CAN be vetted before resolving, so the preview never
	// shows a write the apply would refuse: an edit must exist (the
	// app's own at-least-one-change rule), and a --lane lane must be real.
	if o.Note != nil && o.Lane == nil {
		return nil, false, a.VetSet(o) // the app's own "rides with --lane"
	}
	if !setHasEdit(o) {
		return nil, false, core.Validationf("", "a selection needs at least one edit flag (--lane, --value, --add-label, -e, --due, …) to apply")
	}
	// Everything the apply judges apart from any row — the lane, the
	// epic and anchor refs, the due/shift/repeat spellings, the repo
	// pair, the flag combinations — is judged here, so the preview
	// never shows a write that --yes would refuse for its flags alone
	// (a `-e nosuchbox` used to preview "would set N" at exit 0).
	if err := a.VetSet(o); err != nil {
		return nil, false, err
	}
	tasks, err := sel.resolve(cmd, a)
	if err != nil {
		return nil, false, err
	}
	if len(tasks) == 0 {
		// A selection of nothing reaches no apply, so the one refusal the
		// apply judges after every row — the anchor epic's missing day — is
		// asked here, preview or --yes alike.
		if err := a.VetAnchorDay(o); err != nil {
			return nil, false, err
		}
		if !sel.yes {
			emitWritePreview(a, "set", tasks, nil)
		} else {
			emitEmptySelection()
		}
		return nil, true, nil
	}
	if !sel.yes {
		// The preview is the write itself, run where nothing lands: every
		// refusal --yes would raise is the preview's, in the apply's words.
		return nil, true, emitSelectionPreview(a, "set", tasks, app.SetWrite(o))
	}
	return taskIDs(tasks), false, nil
}

// setApply writes o to every id in one all-or-nothing write and renders the
// envelopes. One path whatever the arity: a single id still emits a
// one-element ARRAY (the always-array rule — `set <id>...` has array
// cardinality by signature). Only the respace receipt is arity-specific,
// because App.Set alone reports one (a several-id set carries no position).
func setApply(a *app.App, ids []string, o app.SetOpts) error {
	// The clamped disclosure is per ENVELOPE, whatever the arity: the
	// batch arm used to route through the annotation-free
	// emitMutationMany, so `set <id> <id> --value 9` wrote 5 twice with
	// no stderr note and no clamped key — breaking the README's "an
	// explicit arg is never silently rounded". The note prints once
	// (the clamp is the same for every id); the envelopes each carry it.
	warnedClamp := false
	clampExtra := func(after *core.Task) map[string]any {
		if !warnedClamp {
			warnClamp("value", o.Value, after.Value)
			warnClamp("effort", o.Effort, after.Effort)
			warnedClamp = true
		}
		var clamped []clampedView
		if e := clampEntry("value", o.Value, after.Value); e != nil {
			clamped = append(clamped, *e)
		}
		if e := clampEntry("effort", o.Effort, after.Effort); e != nil {
			clamped = append(clamped, *e)
		}
		if len(clamped) == 0 {
			return nil
		}
		return map[string]any{"clamped": clamped}
	}
	// The due a write bound is echoed on the human line: the one field
	// whose stored value the caller could not have typed (a snooze is
	// from now, a shift from a stamp they may not have read).
	var dueEcho func(*core.Task) string
	if o.Due != nil || o.DueShift != nil {
		dueEcho = func(t *core.Task) string { return dueTag(a, t) }
	}
	var renumbered []core.PriorityChange
	rs, closed := newSeriesReports(), []*core.Task(nil)
	// The re-date note counts the occurrences passed from the due each task
	// carried BEFORE the write, which the shard no longer holds after it — so a
	// write that can owe that note (app.SetRepeatWarnings's gate) reads the
	// selection first, and the emitter's own pre-read reuses it.
	var befores map[string]*core.Task
	if o.Due != nil && !o.ClearDue && o.Repeat == nil {
		befores = readBefores(a, ids)
	}
	mutate := func() ([]*core.Task, error) {
		res, err := a.Do(app.SetWrite(o), ids)
		if err != nil {
			return nil, err
		}
		ts := res.Tasks
		renumbered = res.Renumbered
		rs.collect(ts, res.Reports)
		rs.warn(a, ts, o, befores)
		closed = ts
		return ts, nil
	}
	annotate := func(after *core.Task) map[string]any {
		extra := mergeExtra(clampExtra(after), respaceExtra(renumbered, after.Lane))
		if o.Note != nil {
			// `changed` tracks the shard, so the note's effect is surfaced the
			// way `done --note` surfaces it.
			extra = mergeExtra(map[string]any{"appended": strings.TrimRight(*o.Note, "\n")}, extra)
		}
		return mergeExtra(extra, rs.annotate(after))
	}
	if err := emitMutationManyTagged(a, "set", ids, befores, mutate, annotate, dueEcho); err != nil {
		return err
	}
	// `set --lane done` closes like `done` does, so it owes the same receipt:
	// without it the occurrence it just minted is invisible until a later
	// read, and a machine could not tell it from a task that never repeated.
	rs.noteWarned(closed)
	rs.print(a, closed)
	return nil
}
