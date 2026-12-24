package cli

import (
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// newSetCmd is the one field editor: every edit to a task's shard fields is a
// flag here (the title, the lane and position, the estimates, the label, repo
// and ref lists, the epic, the start, the due and its rule), and several ride one write.
func newSetCmd() *cobra.Command {
	var f setFlags
	cmd := &cobra.Command{
		Use:   "set [<id>...]",
		Short: "Edit a task's fields, several in one write (title, lane, priority, value, effort, labels, repos, refs, deps, assignee repo, epic, start, due, repeat, follows)",
		Long: "Edit a task's fields — `set` is the one command that does, and several edits\n" +
			"ride a single write. At least one change is required. It takes one id, several\n" +
			"ids, or a -q selection:\n" +
			"\n" +
			"  furrow set <id> --lane ready --value 4 --add-label bug\n" +
			"  furrow set <id> <id> --lane backlog      # the same edits to each, one write\n" +
			"  furrow set -q '<query>' --add-label seen # a selection: previews until --yes\n" +
			"\n" +
			"The flags follow one grammar: a single-valued field is --<field> <value> and\n" +
			"--clear-<field>, a list is --add-<field> and --rm-<field> (repeatable; adding\n" +
			"a member already present or removing one already absent is a no-op), and an\n" +
			"empty value is exit 2, never a clear.\n" +
			"\n" +
			"The fields come first, one paragraph each — read the one you are setting.\n" +
			"After them: several ids, a -q selection and its preview.\n" +
			"\n" +
			"Lane (--lane): move the task to a lane. --note \"<text>\" beside it appends why\n" +
			"to the body in the same write — `furrow move --note`'s contract, exit 2\n" +
			"without --lane or when empty. An unknown lane is exit 2 with the configured\n" +
			"lanes in candidates (like move/add).\n" +
			"\n" +
			"Title (--title): rename the task. The shard's title and the body's leading\n" +
			"`# ` heading move together, so they never drift; a body with no leading\n" +
			"heading is left untouched, and a title names ONE task.\n" +
			"\n" +
			"Position (--priority, --before, --after): --priority sets the sparse integer\n" +
			"as given, lower = higher up, and a value another task in the lane already\n" +
			"holds is disclosed in a stderr note; --before/--after slot the task beside a\n" +
			"task in the destination lane — so a cross-lane drop is lane + position in ONE\n" +
			"write. A relative target outside the destination lane is exit 2. A relative\n" +
			"placement that has to respace the lane does so in the same write\n" +
			"(all-or-nothing) and reports the neighbors' {id, from_priority, to_priority}\n" +
			"moves in `renumbered`, with a stderr note naming the count; the respaced\n" +
			"neighbors' `updated` stays put, since a respace is positional bookkeeping, not\n" +
			"progress.\n" +
			"\n" +
			"Estimates (--value, --effort, --clear-value, --clear-effort): set or clear the\n" +
			"1..5 value/effort estimates. An out-of-range score is clamped into 1..5 and\n" +
			"SIGNALED, so an explicit score is never silently rounded: a stderr note plus\n" +
			"`clamped: [{field, requested, stored}]` in the --json envelope. The two derive\n" +
			"ROI = value/effort, which `furrow show <id>` prints and `-q 'roi:>=2'` selects\n" +
			"on, while `ls --sort value` orders by value alone.\n" +
			"\n" +
			"Labels (--add-label, --rm-label): add/remove labels.\n" +
			"\n" +
			"Dependencies (--add-dep, --rm-dep <id>): the task waits on each id added — it\n" +
			"must name a task on the board, never the task itself, and never close a cycle,\n" +
			"judged against the graph as the write grows it; the write is all-or-nothing.\n" +
			"`furrow show <id>` reads the edges both ways, `deps` and `blocks`, and\n" +
			"`furrow ls --all -q depends-on:<id>` lists the dependents as rows.\n" +
			"\n" +
			"Epic (-e, --clear-epic): file the task under an epic; --clear-epic unfiles it.\n" +
			"An -e that names no epic exits 2 with the nearest few in candidates; a task's\n" +
			"id names none, also when an epic's title quotes it.\n" +
			"\n" +
			"Repos (--add-repo, --rm-repo): attach/detach repos. Strict resolution: a full\n" +
			"owner/repo, or a short name that must match exactly one known repo, else exit\n" +
			"2 with candidates; removing the last repo leaves a first-class DRAFT. Names\n" +
			"that differ only in case are one repo. A task that already holds both gives\n" +
			"up only the one --rm-repo spells exactly.\n" +
			"\n" +
			"Assignee repo (--assignee-repo, --clear-assignee-repo): name the one repo that\n" +
			"WORKS the task, resolved the same way; `repos` says where the change lands,\n" +
			"this says which checkout carries it out. It may be a repo the task does not\n" +
			"belong to — the task is then delegated, `-q is:delegated` — or one of its own,\n" +
			"which narrows a task of several repos to the one that works it. One repo at\n" +
			"most; --clear-assignee-repo removes it, and `-q assignee-repo:<repo>` /\n" +
			"`has:assignee-repo` select by it.\n" +
			"\n" +
			"Refs (--add-ref, --rm-ref): a file:line or URL, stored verbatim and never\n" +
			"checked for existence; refs keep the order they were given, so an add appends.\n" +
			"\n" +
			"Start (--start, --clear-start): set or clear the start date, the instant\n" +
			"before which the task is not to be started. It takes --due's spellings, a bare\n" +
			"date binding the FIRST instant of that day in the board's calendar. Until then\n" +
			"`next` leaves the task out and it is not is:actionable, except in a lane\n" +
			"[start].ignore_lanes names (in-progress among them, so work begun early stays\n" +
			"in `next`); moving the task and working it are never refused. From that day\n" +
			"`lint` (start-passed) and `brief` name the task while it stays in a lane that\n" +
			"reads the date. It is a date you set, not a record of when work began. A write\n" +
			"that touches either date and would leave the start after the due is exit 2,\n" +
			"--due-shift included (the same instant is legal; of several ids, every such\n" +
			"one is in details.start_after_due): move both in one write, `--start <date>\n" +
			"--due <date>`. An empty --start '' is exit 2, never a clear.\n" +
			"\n" +
			"Due (--due, --clear-due): set or clear the due date, the deadline: the instant\n" +
			"to finish by. --due +1d is the snooze, measured from now, and a bare date or\n" +
			"datetime is read in the board's [due].timezone (a clock the day skips lands\n" +
			"later, as under Due shift) — an RFC3339 instant carries its own zone, and\n" +
			"`ls --json` prints stored dues as UTC instants. On a repeating task --due moves\n" +
			"THIS occurrence only — the series anchor never moves. An empty --due '' is exit\n" +
			"2, never a silent clear (--clear-due is the clear). A `set` that wrote a start\n" +
			"or a due echoes it on the human line, in the board's calendar. A due is a\n" +
			"promise, so a task wanted only if time allows (a release's stretch work) gets\n" +
			"none: leave it undated, placed after the promised tasks (--after <id>) —\n" +
			"nothing then turns overdue, and what is still open when the day passes carries\n" +
			"over as it is.\n" +
			"\n" +
			"Due shift (--due-shift +7d): moves the due each task ALREADY carries by that\n" +
			"offset — the reschedule, when the date the promises were derived from moved:\n" +
			"every selected due keeps its distance to its neighbours, where one shared\n" +
			"--due would flatten them onto a single instant. Units m/h/d/w: days and weeks\n" +
			"are calendar days in the board's zone, so the wall clock survives a DST\n" +
			"boundary (a clock the target day skips lands the gap's width later, never\n" +
			"earlier; a bare date keeps its day); minutes and hours are exact. A task with\n" +
			"no due is refused, every undated id named in details.undated and nothing\n" +
			"written, and it never rides with --due/--clear-due; on a repeating task it,\n" +
			"too, moves this occurrence only.\n" +
			"\n" +
			"Repeat (--repeat <rule>, --clear-repeat): bind or drop a recurrence rule. The\n" +
			"spellings are `furrow add --help`'s — `weekly on mon,thu`, `monthly on last\n" +
			"fri`, a raw RRULE line — with the same endings, `until <date>` or `for <n>\n" +
			"times`. A series counts from the task's due, or from its start when the task\n" +
			"has no due, and the rule is anchored to that date as the same write leaves it\n" +
			"— so `--due <date> --repeat <rule>` in ONE write is how a series is\n" +
			"re-anchored, --due alone never is (nor --start alone, on a series of start\n" +
			"dates: it moves this occurrence only), and --repeat alone re-anchors the rule\n" +
			"to the date the task already carries. A repeating task keeps a date: a write\n" +
			"that would leave it with neither is exit 2. So is one that changes which date\n" +
			"the series counts from — --clear-due with a start left, --due on a series of\n" +
			"start dates — unless --repeat rides with it, and the error prints that write\n" +
			"with the rule the task carries (a COUNT starts over there). A rule is refused,\n" +
			"exit 2, where the task's series would then run on two tasks — a close hands\n" +
			"the rule to the occurrence it mints, so a series is a chain of `previous:`\n" +
			"links with the rule on ONE open task of it: an open task already holding the\n" +
			"rule above or below this one in its chain refuses the bind, and so do two\n" +
			"tasks of one chain in one write. That refusal comes after the task's own (no\n" +
			"date, a pointer, a rule its date cannot begin), names the holder, and prints\n" +
			"`furrow set <it> --repeat <rule>` when the rule can be bound from the holder's\n" +
			"date. What the write does not see, lint's `repeat-fork` reports — on a lint\n" +
			"run, never as a note on the write: two occurrences of one predecessor, and a\n" +
			"chain that passes through the archive. Neither sees a chain `rm --force` cut\n" +
			"(it de-links it), and both believe a hand-written `previous:` line.\n" +
			"\n" +
			"Repeat, what the write says: a --repeat bind whose rule skips the months (or\n" +
			"years) lacking its day, or whose anchor is not a date the rule lands on, says\n" +
			"so: a stderr note, and the same messages in the envelope's `repeat_warnings`\n" +
			"(absent when there are none) — on the CLOSED task's when the write also closes\n" +
			"it, since the rule passes to the occurrence its `repeat` names. An absolute\n" +
			"--due (--start, on a series of start dates) that leaves the date a series\n" +
			"counts from where the series never lands (another clock, a day the rule does\n" +
			"not name), or carries it past other occurrences, says so the same way: only\n" +
			"this occurrence moved, the occurrences between its old date and the new one\n" +
			"are never created — so a deadline that has to outlast occurrences belongs on\n" +
			"another task's due — and what a close now hands back. An offset (+1d,\n" +
			"--due-shift) stays silent — a delta can only mean this occurrence — and so\n" +
			"does a date the series lands on with none between. One more note is for a\n" +
			"repeating task with both a start and a due, when a write moves either, an\n" +
			"offset included: the two dates the next occurrence would get, since the days\n" +
			"between them go on to it as a close finds them.\n" +
			"\n" +
			"Follows (--follows <epic>, --clear-follows): mark the task's dates, its start\n" +
			"and its due, as FOLLOWING an epic's day. The epic must already carry one,\n" +
			"`furrow epic set --anchor YYYY-MM-DD`; when that day moves, both move with it\n" +
			"by the same calendar-day delta — the reschedule, one command instead of a\n" +
			"--due-shift per guess. The pointer needs a start or a due (a task this write\n" +
			"leaves with neither is refused, every undated id in details.undated, nothing\n" +
			"written — give it one in the same write with --start or --due) and never sits\n" +
			"beside a repeat rule (a series follows its own repeat_anchor;\n" +
			"details.repeating). --clear-start and --clear-due drop it only with the task's\n" +
			"last date: while the other one stays, it goes on following. --clear-follows\n" +
			"drops it alone, the dates stay. `show` prints the due as D-N against the\n" +
			"epic's day, or the start of a task with no due; `-q follows:<epic>` /\n" +
			"`has:follows` select the followers, `has:due no:follows` and `has:start\n" +
			"no:follows` the dates the other side or the calendar fixed.\n" +
			"\n" +
			"Several ids apply the SAME edits to all of them in ONE all-or-nothing write\n" +
			"(bulk triage): a miss sets NOTHING and exits 1 with every miss in\n" +
			"details.missing, and --json is ALWAYS an array of envelopes, one per id (a\n" +
			"single id is a one-element array; the preview of a -q selection is one\n" +
			"{dry_run, tasks} object instead). The position flags\n" +
			"(--priority/--before/--after) apply to ONE task and are exit 2 for two or more\n" +
			"ids, and so is --title.\n" +
			"\n" +
			"A selection: instead of enumerating ids, SELECT the targets with -q, the read\n" +
			"side's typed query, under the board scope exactly as in ls (--all-repos lifts\n" +
			"it). -q is the one flag that selects: every field flag here WRITES, so a label\n" +
			"is selected with `-q label:<label>` and added with --add-label. The selection\n" +
			"previews until --yes by running the write where nothing lands, applies as the\n" +
			"same single all-or-nothing write, matches-nothing is exit 0 with a stderr\n" +
			"note, and it refuses to combine with ids, the position flags (a position\n" +
			"places ONE task) or --title — the full contract is spelled out in\n" +
			"`furrow done --help`.\n" +
			"\n" +
			"The preview of a selection: `refused`, `refusals`, `moves` and `series` are\n" +
			"`furrow done --help`'s preview contract; a flag the apply would refuse on its\n" +
			"own, like an epic or rule that does not resolve, is exit 2 before any preview\n" +
			"— except a --follows epic with no day yet, which the apply judges after every\n" +
			"row, so a row the preview marks refused shows first. The human preview prints\n" +
			"each dated row the write would re-date with the start or the due it would get\n" +
			"(`start →`, `due →`); with --due-shift a row with no due is one --yes refuses.\n" +
			"With --lane naming the done lane the preview also says what each close would\n" +
			"do to its series (the row tag and JSON `series` of `furrow done --help`),\n" +
			"answered from the task as THIS write would leave it: --clear-repeat ends the\n" +
			"series and mints nothing (no tag, no entry), --repeat hands the new rule on —\n" +
			"from a row that carried none, too — and a --due, --due-shift or --start moves\n" +
			"the date the next occurrence is counted from. An explicit id list gets that\n" +
			"preview through `-q 'id:<a>,<b>'` — under the board scope, so add --all-repos\n" +
			"to see every id the id form would write; there is no dry-run flag on the id\n" +
			"form.",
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
			"  furrow set t-k3m9p --start 2026-12-30   # not before that day: next leaves it out until then\n" +
			"  furrow set t-k3m9p --due 2026-08-04     # to finish by the end of that day\n" +
			"  furrow set t-k3m9p --due +1d            # snooze a day from now\n" +
			"  furrow set t-k3m9p --due-shift +7d      # a week later than it is now promised for\n" +
			"  furrow set -q 'id:t-k3m9p,t-x1y2z' --all-repos --due-shift -1d   # ids, previewed via -q id: over the whole board\n" +
			"  furrow set t-k3m9p --due 2026-11-07 --follows e-v0zdq   # promised for D-14 of the epic's day, and follows it\n" +
			"  furrow set -q 'epic:e-v0zdq has:due no:repeat' --follows e-v0zdq   # preview: mark the dates that follow the epic's day\n" +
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
	cmd.Flags().StringVar(&f.start, "start", "", "set the start date, before which the task is not to be started: 2026-12-30 (from the first instant of that day), 2026-12-30T10:30, an RFC3339 instant, or an offset like +1d")
	cmd.Flags().BoolVar(&f.clearStart, "clear-start", false, "clear the start date")
	cmd.Flags().StringVar(&f.due, "due", "", "set the due date: 2026-08-04 (that whole day), 2026-08-04T10:30, an RFC3339 instant, or an offset like +1d (the snooze)")
	cmd.Flags().BoolVar(&f.clearDue, "clear-due", false, "clear the due date")
	cmd.Flags().StringVar(&f.dueShift, "due-shift", "", "move the due each task already carries by a signed offset: +7d, -1w, +2h (m/h/d/w; days and weeks are calendar days in the board's zone, hours and minutes exact); refused on a task with no due")
	cmd.Flags().StringVar(&f.repeatSpec, "repeat", "", "recur when closed: daily | every 2 weeks on mon,thu | monthly on last fri | ... (the task must carry a due or a start; a raw RRULE line also works, minus a DTSTART)")
	cmd.Flags().BoolVar(&f.clearRepeat, "clear-repeat", false, "stop this task recurring (drops the rule and its anchor)")
	cmd.Flags().StringVar(&f.followsRef, "follows", "", "make the task's dates follow this epic's day (id, unique prefix, or unique title substring; the epic must carry one): when the day moves, so do they; needs a start or a due, refused beside --repeat")
	cmd.Flags().BoolVar(&f.clearFollows, "clear-follows", false, "stop the task's dates following an epic's day (the dates stay)")
	// Without this the rebind is silently discarded: applySetSeries's switch puts
	// --clear-repeat first, so `--repeat X --clear-repeat` looked like it took.
	cmd.MarkFlagsMutuallyExclusive("repeat", "clear-repeat")
	cmd.MarkFlagsMutuallyExclusive("follows", "clear-follows")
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
	cmd.MarkFlagsMutuallyExclusive("start", "clear-start")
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
	start        string
	clearStart   bool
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
		ClearStart:   f.clearStart,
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
	if changed("start") {
		o.Start = &f.start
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
		o.Start != nil || o.ClearStart || o.DueShift != nil || o.Follows != nil || o.ClearFollows ||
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
		flagRemedy{"start", "pass a date, or use --clear-start to remove it"},
		flagRemedy{"due", "pass a date, or use --clear-due to remove it"},
		flagRemedy{"due-shift", "pass a signed offset like +7d"},
		flagRemedy{"follows", "pass the epic whose day the task's dates follow, or use --clear-follows to remove it"},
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
	// no stderr note and no clamped key — an explicit arg rounded in
	// silence. The note prints once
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
	// The dates a write bound are echoed on the human line: the one kind of
	// field whose stored value the caller could not have typed (an offset is
	// from now, a shift from a stamp they may not have read).
	var dateEcho func(*core.Task) string
	if o.Start != nil || o.Due != nil || o.DueShift != nil {
		dateEcho = func(t *core.Task) string {
			var said []string
			if o.Start != nil {
				said = append(said, startTag(a, t))
			}
			if o.Due != nil || o.DueShift != nil {
				said = append(said, dueTag(a, t))
			}
			return strings.Join(said, "  ")
		}
	}
	var renumbered []core.PriorityChange
	rs, closed := newSeriesReports(), []*core.Task(nil)
	// The re-date note counts the occurrences passed from the date each task
	// carried BEFORE the write, which the shard no longer holds after it — so a
	// write that can owe that note (app.SetRepeatWarnings's gate: it names a
	// start or a due and binds no rule) reads the selection first, and the
	// emitter's own pre-read reuses it.
	var befores map[string]*core.Task
	if (o.Due != nil && !o.ClearDue || o.Start != nil && !o.ClearStart) && o.Repeat == nil {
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
	if err := emitMutationManyTagged(a, "set", ids, befores, mutate, annotate, dateEcho); err != nil {
		return err
	}
	// `set --lane done` closes like `done` does, so it owes the same receipt:
	// without it the occurrence it just minted is invisible until a later
	// read, and a machine could not tell it from a task that never repeated.
	rs.noteWarned(closed)
	rs.print(a, closed)
	return nil
}
