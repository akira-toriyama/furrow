package cli

import (
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// newSetCmd is the one field editor: every edit to a task's shard fields is a
// flag here (the title, the lane and position, the estimates, the label, repo
// and ref lists, the epic, the start, the due and its rule), and several ride one write.
func newSetCmd() *cobra.Command {
	var f setFlags
	cmd := &cobra.Command{
		Use:   "set [<id>...]",
		Short: "Edit a task's fields, several in one write",
		Long: "Edit a task's fields, several in one write.\n" +
			"\n" +
			"  furrow set t-k3m9p --lane ready --value 4 --add-label bug\n" +
			"  furrow set t-k3m9p --lane ready --before t-x7q2m     # its place in the lane\n" +
			"  furrow set t-k3m9p --add-dep t-x7q2m                 # t-k3m9p waits on it\n" +
			"  furrow set t-k3m9p -e e-v0zdq                        # file it under an epic\n" +
			"  furrow set t-k3m9p --due 2026-08-04                  # by the end of that day\n" +
			"  furrow set t-k3m9p --due +1d                         # snooze: a day from now\n" +
			"  furrow set t-k3m9p t-x7q2m --lane backlog            # the same edits to each\n" +
			"  furrow set -q 'lane:inbox label:bug' -e e-v0zdq        # a preview\n" +
			"  furrow set -q 'lane:inbox label:bug' -e e-v0zdq --yes  # writes it\n" +
			"\n" +
			"--<field> sets a value and --clear-<field> removes it: an empty value is exit 2.\n" +
			"--add-<field> and --rm-<field> edit a list. Adding a member that is there, or\n" +
			"removing one that is not, changes nothing. A value given to both is added.\n" +
			"\n" +
			"The write is all-or-nothing: an unknown id sets nothing (exit 1,\n" +
			"details.missing). A task that has the values already reads `unchanged <id>`.\n" +
			"--title, --priority, --before and --after take one id, and no -q.\n" +
			"\n" +
			"--json is an array of {before, after, changed}, one per task, also for one id.\n" +
			"\n" +
			"Lane: a task that waits on an open dep does not go to a lane `furrow next` reads\n" +
			"(kind ready-blocked, `furrow move --help`). A task in such a lane takes no open\n" +
			"dep, unless --lane takes it out in the same write. Into the done lane the write\n" +
			"is a close (`furrow done --help`).\n" +
			"\n" +
			"Place: --before and --after take a task of the same lane, or of the lane that\n" +
			"--lane names. When no number is free there, the write respaces the lane, and\n" +
			"`renumbered` in JSON lists {id, from_priority, to_priority} for its neighbors.\n" +
			"\n" +
			"Repos: the assignee repo is the one that works the task. When it is not one of\n" +
			"the task's own repos, the task is delegated (`-q is:delegated`).\n" +
			"\n" +
			"Estimates: roi is value / effort (`-q 'roi:>=2'`).\n" +
			"\n" +
			"Dates: a day or a clock with no zone is read in the board's [due].timezone, and\n" +
			"JSON holds the instant in UTC. Until its start, `furrow next` leaves the task\n" +
			"out, except in the lanes of [start].ignore_lanes (in-progress among them).\n" +
			"\n" +
			"--due-shift moves each due from where it is, so the tasks of a selection keep\n" +
			"their distances. A task with no due refuses the write.\n" +
			"\n" +
			"Repeat: `furrow add --help` has the rules. A series counts from the due, or from\n" +
			"the start when the task has no due.\n" +
			"- --due, --due-shift or --start alone moves this occurrence, not the series.\n" +
			"- --due <date> --repeat <rule> in one write moves the series, and a rule's\n" +
			"  count starts over.\n" +
			"- --repeat alone re-anchors the rule to the date the task already carries.\n" +
			"A note, also in `repeat_warnings`, says when the rule skips dates or the series\n" +
			"does not land on the date you name.\n" +
			"\n" +
			"Follows: the start and the due move with the epic's day, by as many days\n" +
			"(`furrow epic set --anchor`). The epic must have a day, and the task a date and\n" +
			"no repeat rule.\n" +
			"\n" +
			"Meta: the board's own items. A key works once config.toml defines it (`furrow\n" +
			"config set meta.weather.type string`). A string is the text after the first =,\n" +
			"and may be empty. Any other type is JSON: --meta 'paths=[\"docs\"]'. The value is\n" +
			"replaced whole. No query reads meta, but jq does:\n" +
			"  furrow ls --json | jq '.[] | select(.meta.weather == \"rain\")'\n" +
			"\n" +
			selectionHelp +
			"\n" +
			"\n" +
			"`furrow done --help` has the other keys of a preview. To preview an id list,\n" +
			"select it: -q 'id:<id>,<id>' --all-repos.",
		Args: f.sel.args,
		RunE: func(cmd *cobra.Command, args []string) error { return runSet(cmd, args, &f) },
	}
	cmd.Flags().StringVar(&f.title, "title", "", "rename the task, and the heading that opens its body, if it has one")
	cmd.Flags().StringVar(&f.lane, "lane", "", "move to this lane")
	addNoteFlag(cmd, &f.note, "with --lane: append why it moves to each task's body")
	cmd.Flags().StringVarP(&f.epicRef, "epic", "e", "", "file under this epic (id, unique id prefix, title, or unique title substring)")
	cmd.Flags().BoolVar(&f.clearEpic, "clear-epic", false, "unfile the task (it then belongs to no epic)")
	cmd.Flags().IntVarP(&f.priority, "priority", "p", 0, "set the place in the lane as a number, -1000000000..1000000000 (lower is higher up)")
	cmd.Flags().StringVar(&f.before, "before", "", "place just before this task")
	cmd.Flags().StringVar(&f.after, "after", "", "place just after this task")
	cmd.Flags().IntVar(&f.value, "value", 0, "set the value estimate, 1..5")
	cmd.Flags().IntVar(&f.effort, "effort", 0, "set the effort estimate, 1..5")
	cmd.Flags().BoolVar(&f.clearValue, "clear-value", false, "clear the value estimate")
	cmd.Flags().BoolVar(&f.clearEffort, "clear-effort", false, "clear the effort estimate")
	cmd.Flags().StringVar(&f.start, "start", "", "not to be started before this, spelled as for --due (a day is its first instant)")
	cmd.Flags().BoolVar(&f.clearStart, "clear-start", false, "clear the start date")
	cmd.Flags().StringVar(&f.due, "due", "", "to finish by this: 2026-08-04 (its last instant), 2026-08-04T10:30, an RFC3339 instant, or an offset from now like +1d")
	cmd.Flags().BoolVar(&f.clearDue, "clear-due", false, "clear the due date")
	cmd.Flags().StringVar(&f.dueShift, "due-shift", "", "move the due each task carries by an offset: +7d, -1w, +2h (d and w are calendar days, m and h exact)")
	cmd.Flags().StringVar(&f.repeatSpec, "repeat", "", "recur when closed: daily | every 2 weeks on mon,thu | monthly on last fri | ... (needs a due or a start)")
	cmd.Flags().BoolVar(&f.clearRepeat, "clear-repeat", false, "end the series: drop the repeat rule")
	cmd.Flags().StringVar(&f.followsRef, "follows", "", "move the task's dates with this epic's day (the epic named as for -e)")
	cmd.Flags().BoolVar(&f.clearFollows, "clear-follows", false, "stop following the epic's day (the dates stay)")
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
	cmd.Flags().StringSliceVar(&f.rmRepos, "rm-repo", nil, "detach a repo (repeatable; comma-separated); a task left with none is a draft")
	// StringArray, not StringSlice: a ref is free text (a URL keeps its query
	// commas, a path may carry a quote), so each value is stored verbatim.
	cmd.Flags().StringArrayVar(&f.addRefs, "add-ref", nil, "add a ref, a file:line or a URL, stored as given (repeatable)")
	cmd.Flags().StringArrayVar(&f.rmRefs, "rm-ref", nil, "remove a ref, spelled as it is stored (repeatable)")
	cmd.Flags().StringSliceVar(&f.addDeps, "add-dep", nil, "wait on this task, named by id (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&f.rmDeps, "rm-dep", nil, "wait on this task no more (repeatable; comma-separated)")
	cmd.Flags().StringVar(&f.assigneeRepo, "assignee-repo", "", "name the one repo that works the task (owner/repo or a unique short name; it need not be one of the task's repos)")
	cmd.Flags().BoolVar(&f.clearAssigneeRepo, "clear-assignee-repo", false, "remove the assignee repo")
	cmd.Flags().StringArrayVar(&f.meta, "meta", nil, metaFlagUsage)
	cmd.Flags().StringArrayVar(&f.rmMeta, "rm-meta", nil, rmMetaFlagUsage)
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
	meta              []string
	rmMeta            []string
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
		RmMeta:            f.rmMeta,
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
		len(o.AddRepos) > 0 || len(o.RmRepos) > 0 ||
		len(o.SetMeta) > 0 || len(o.RmMeta) > 0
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
	if o.SetMeta, err = parseMetaPairs(f.meta); err != nil {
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
	rs, closed := newWriteReports(), []*core.Task(nil)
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
		rs.collect(res)
		rs.warn(a, ts, o, befores)
		closed = ts
		return ts, nil
	}
	annotate := func(after *core.Task) map[string]any {
		extra := respaceExtra(renumbered, after.Lane)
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
