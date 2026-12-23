package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// repoScope resolves the ONE scope control every read shares — task reads
// through scopedQuery, `epic ls` directly (it used to carry its own copy, and
// before that read the raw flag alone: the one read whose population ignored
// the board scope, so brief's epic header disagreed with it). The board scope
// (a pointer's or central board's DefaultRepo, honored when AutoFilter is on)
// comes back as scope; an explicit -r X replaces it with repo (X resolved
// strictly — a full owner/repo, or a short name matching exactly one repo
// known to the board), and --all-repos lifts it: the whole board, both empty.
// At most one of the two is set. (An empty -r and -r beside --all-repos never
// reach here: repoFlagsErr refuses them.)
func repoScope(cmd *cobra.Command, a *app.App, flagRepo string) (scope, repo string, err error) {
	if allRepos(cmd) {
		return "", "", nil
	}
	if cmd.Flags().Changed("repo") {
		if repo, err = a.ResolveRepo(flagRepo); err != nil {
			return "", "", err
		}
		return "", repo, nil
	}
	if a.DefaultRepo != "" && a.AutoFilter {
		scope = a.DefaultRepo
	}
	return scope, "", nil
}

// scopedQuery resolves the board scope and the repo/epic filters for a read;
// the batch mutators' write selector resolves through this same path, so a
// selector matches exactly what the equivalent read lists. The scope lands in
// ScopeRepo and an explicit -r in Repo (repoScope); the explicit -l value is a
// pure tag filter (Label) that ANDs with the scope and never clears it. -e
// resolves through the same strict path `epic show` uses (exact id, unique id
// prefix, unique title substring; a miss/ambiguity is exit 2 + candidates), so
// a typo never silently returns []; a command without the flag passes "". The
// filtering stays silent (stderr quiet, stdout pure data).
func scopedQuery(cmd *cobra.Command, a *app.App, flagLabel, flagRepo, flagEpic string) (app.QueryOpts, error) {
	o := app.QueryOpts{Label: flagLabel}
	var err error
	if o.ScopeRepo, o.Repo, err = repoScope(cmd, a, flagRepo); err != nil {
		return o, err
	}
	if flagEpic != "" {
		id, err := a.ResolveEpic(flagEpic)
		if err != nil {
			return o, err
		}
		o.Epic = id
	}
	return o, nil
}

// labelDidYouMean applies the -l did-you-mean guard after an empty result: an
// explicit tag filter that matched nothing, where the tag uniquely names a
// repo that has tasks, exits 2 with the repo in candidates (the caller almost
// certainly wanted -r). It never fires alongside an explicit -r (under
// --all-repos it does: the caller named no repo), and a tag with >0
// matches is unaffected. g is the App, or the SearchRun of
// a search, whose run may still be loading on another goroutine.
func labelDidYouMean(cmd *cobra.Command, g repoGuard, o app.QueryOpts, n int) error {
	if n > 0 || o.Label == "" || cmd.Flags().Changed("repo") {
		return nil
	}
	return g.DidYouMeanRepo(o.Label)
}

// repoGuard is the board labelDidYouMean reads: *app.App or *app.SearchRun.
type repoGuard interface{ DidYouMeanRepo(label string) error }

// fixEpicLanes is the way out of a mistake in [epic.lanes], for the reads that
// have to say what they cannot answer (app.EpicLanesMistake).
const fixEpicLanes = "fix the table first: `furrow lint` says what is wrong, `furrow config set <key> <value>` corrects it"

// hintEpicScope explains `furrow next`'s active-epic scope on stderr, in the three
// states where the data alone misleads:
//
//   - scope engaged, nothing active: the empty result is deliberate ("no epic
//     open"), not "nothing to do" — name the fix, since this is the one state
//     where next's contract differs from the classic board. While [epic.lanes]
//     has a mistake the note names that instead: an epic may well be active, in
//     a lane furrow cannot read, and the move that picks one is refused. And
//     when an active epic of the repo has a member signal, the note says what
//     `revisit --epics` says of it: all done, the fix is to close it or file
//     under it, not to open another; stuck, it is not to be closed, and this
//     repo's slot is free, so the fix is still to pick one.
//   - an active epic has open members and none actionable: next structurally
//     cannot show why it skipped the focus (it just returns rescue tasks or
//     nothing), so it says so — unblocking the epic is the day's move.
//   - the scope left actionable tasks out: one line with the count and the
//     escape (--all-epics). The focus is next's definition, not a filter, but
//     the root contract — a read never narrows silently — holds for it too:
//     on a 100-task board the scope hid a value-5/effort-1 task and two
//     independent sessions read `next`'s four rows as the whole actionable set
//     (t-ga1k, 2026-09-15).
//
// The count says what it counted (focusHidden): members of other epics, and —
// with nothing active, where the unfiled pile is out too — unfiled tasks.
//
// It is quiet whenever the scope did not engage (-e, --all-epics, an epic-less
// board), so the classic read stays byte-identical.
func hintEpicScope(a *app.App, o app.QueryOpts, tasks []core.Task) {
	scope, err := a.NextScope(o)
	if err != nil || !scope.Engaged {
		return
	}
	hidden := hiddenByFocus(a, o)
	if len(scope.Active) == 0 {
		where := o.Repo
		if where == "" {
			where = o.ScopeRepo
		}
		if where == "" {
			where = "this board"
		}
		if mistake := a.EpicLanesMistake(); mistake != "" {
			listed := "next is deliberately empty"
			if len(tasks) > 0 {
				listed = "these are only the tasks assigned to the repo"
			}
			fmt.Fprintf(errOut, "note: %s, so furrow cannot tell which epic is active for %s, and %s (%s) — %s (--all-epics reads the whole board)\n", mistake, where, listed, hidden, fixEpicLanes)
			return
		}
		pick := fmt.Sprintf("with `furrow epic ls` + `furrow epic move <id> %s`", a.EpicLanes().Active)
		none, fixRows, fixEmpty := "no active epic for "+where, "pick a focus "+pick, "pick one "+pick
		// An epic can be active and belong to the repo while it uses none of
		// it: every task it holds there is done, shelved or dropped.
		if belongs, signaled := activeWithoutWork(a, o); belongs {
			none = "no active epic has open work in " + where
			if says, closable := sayEpicSignals(signaled); closable {
				fixRows, fixEmpty = says, says
			} else if says != "" {
				fixRows = says + ", or pick another epic " + pick
				fixEmpty = fixRows
			}
		}
		// A task assigned to the repo can populate the result even with nothing
		// active, so the wording must not call a non-empty listing "empty".
		if len(tasks) > 0 {
			fmt.Fprintf(errOut, "note: %s — these are only the tasks assigned to the repo (%s); %s\n", none, hidden, fixRows)
		} else {
			fmt.Fprintf(errOut, "note: %s, so next is deliberately empty (%s) — %s (--all-epics reads the whole board)\n", none, hidden, fixEmpty)
		}
		return
	}
	if hidden.total() > 0 {
		fmt.Fprintf(errOut, "note: %s by the active-epic scope — furrow next --all-epics\n", hidden.tasks())
	}
	items, err := a.EpicList(app.EpicQueryOpts{})
	if err != nil {
		return
	}
	for _, it := range items {
		if !scope.Active[it.Epic.ID] || !it.NoneActionable {
			continue
		}
		fmt.Fprintf(errOut, "note: focus %s %q is stuck — it has open tasks but none are actionable; `furrow ls -e %s --tree --all-repos` shows what is in the way\n",
			it.Epic.ID, it.Epic.Title, it.Epic.ID)
	}
}

// activeWithoutWork looks at the active epics that belong to the read's repo
// while next's scope for it is empty: none of them uses the repo, because
// every task they hold there is done, shelved ([epic].ignore_task_lanes) or
// dropped ([epic].dropped_task_lanes). belongs is whether there is one.
// signaled is those `revisit --epics` has a member signal for. Whether an epic
// is ready to close is that read's answer, never a count made here: the two
// once disagreed about an epic with only shelved members (t-3x8f). A read of
// the whole board has neither: its scope takes every active epic.
func activeWithoutWork(a *app.App, o app.QueryOpts) (belongs bool, signaled []app.EpicRevisitItem) {
	repo := o.Repo
	if repo == "" {
		repo = o.ScopeRepo
	}
	if repo == "" {
		return false, nil
	}
	items, err := a.EpicList(app.EpicQueryOpts{Repo: repo, Lane: a.EpicLanes().Active})
	if err != nil || len(items) == 0 {
		return false, nil
	}
	// A window of 0 leaves epic-stale out: an epic's age is not next's question.
	signaled, err = a.RevisitEpics(app.QueryOpts{Repo: repo}, 0)
	if err != nil {
		return true, nil
	}
	lanes := a.EpicLanes()
	return true, slices.DeleteFunc(signaled, func(it app.EpicRevisitItem) bool { return !it.Epic.IsActive(lanes) })
}

// sayEpicSignals words the active epics' signals for next's note, each in
// revisit's own detail. closable is whether one of them is all done.
func sayEpicSignals(signaled []app.EpicRevisitItem) (says string, closable bool) {
	var each []string
	for _, it := range signaled {
		id := it.Epic.ID
		for _, r := range it.Reasons {
			say := fmt.Sprintf("%s is active: %s", id, r.Detail)
			if r.Code == core.RevisitEpicAllDone {
				closable = true
				say += fmt.Sprintf("; or file its next task (`furrow add -e %s`)", id)
			} else {
				say += fmt.Sprintf("; unstick it (`furrow epic show %s` lists its members)", id)
			}
			each = append(each, say)
		}
	}
	return strings.Join(each, "; "), closable
}

// hintOutsideNextLanes is next's note for an EMPTY result that the lanes
// explain: tasks that would be listed if they sat in one of [next].lanes.
// `(nothing actionable)` over an inbox of ready work read as "nothing to do",
// and nothing said that inbox is not a lane next reads or which write moves a
// task into one (t-gwqf). It speaks only when next printed no row — beside
// rows the lanes are the listing's plain meaning — and names the read that
// lists exactly the tasks it counted.
func hintOutsideNextLanes(a *app.App, o app.QueryOpts, tasks []core.Task) {
	if len(tasks) > 0 {
		return
	}
	lanes, err := a.NextOutsideLanes(o)
	if err != nil || len(lanes) == 0 {
		return
	}
	total := 0
	names := make([]string, len(lanes))
	counts := make([]string, len(lanes))
	for i, l := range lanes {
		total += l.N
		names[i] = l.Lane
		counts[i] = fmt.Sprintf("%s %d", l.Lane, l.N)
	}
	stderrNote(fmt.Sprintf("next reads only the lanes %s: %d task(s) with every dep done wait outside them (%s) — `furrow move <id> %s` makes one actionable; `furrow next --lanes %s` lists them",
		strings.Join(a.Cfg.NextLanes, ", "), total, strings.Join(counts, ", "), queueLane(a), strings.Join(names, ",")))
}

// queueLane is the lane the note above tells the reader to move a task into.
// It names ONE lane so the command can be typed as printed: `ready` wherever
// next reads it — the queue of a default board, whatever order [next].lanes
// lists it in (the worked example's is "in-progress, ready", and "move it to
// in-progress" is not the advice) — and a board that named its lanes
// otherwise gets the first one next reads.
func queueLane(a *app.App) string {
	const queue = "ready"
	if a.Cfg.IsNextLane(queue) {
		return queue
	}
	return a.Cfg.NextLanes[0]
}

// hintWorkedElsewhere is next's note for its other scope rule: a task that
// belongs to the read's repo and names another repo as its assignee is left
// to that repo's next. Counted like the focus note — what this read would
// have listed without the rule — so the owner's checkout is never shown a
// shorter next without being told (a read never narrows silently), and the
// focus being quiet because its actionable members were handed on has a
// stated reason. The remedy is the read that lists them where they belong.
func hintWorkedElsewhere(a *app.App, o app.QueryOpts) {
	n, err := a.NextWorkedElsewhere(o)
	if err != nil || n == 0 {
		return
	}
	repo := o.Repo
	if repo == "" {
		repo = o.ScopeRepo
	}
	fmt.Fprintf(errOut, "note: %d actionable task(s) of %s left to another repo's next (their assignee repo) — furrow ls -q 'is:actionable has:assignee-repo'\n", n, repo)
}

// focusHidden is what the active-epic scope keeps out of a `next` read, by
// where the task is filed. The two were one number worded "in other epic(s)",
// which a board whose only hidden task was unfiled read as a task filed
// somewhere it was not (t-gwqf).
type focusHidden struct{ other, unfiled int }

func (h focusHidden) total() int { return h.other + h.unfiled }

// tasks is the count as a clause of the scoped read's note: "N actionable
// task(s) in other epic(s) hidden".
func (h focusHidden) tasks() string {
	switch {
	case h.other > 0 && h.unfiled > 0:
		return fmt.Sprintf("%d actionable task(s) hidden: %d in other epic(s), %d unfiled", h.total(), h.other, h.unfiled)
	case h.unfiled > 0:
		return fmt.Sprintf("%d actionable unfiled task(s) hidden", h.unfiled)
	default:
		return fmt.Sprintf("%d actionable task(s) in other epic(s) hidden", h.other)
	}
}

// String is the count as the parenthesis of the no-active-epic notes.
func (h focusHidden) String() string {
	switch {
	case h.total() == 0:
		return "nothing actionable hidden"
	case h.other > 0 && h.unfiled > 0:
		return fmt.Sprintf("%d actionable hidden: %d in other epic(s), %d unfiled", h.total(), h.other, h.unfiled)
	case h.unfiled > 0:
		return fmt.Sprintf("%d actionable unfiled hidden", h.unfiled)
	default:
		return fmt.Sprintf("%d actionable in other epic(s) hidden", h.other)
	}
}

// hiddenByFocus counts the actionable tasks the active-epic scope keeps out of
// a `next` read: the same query with the scope lifted (--all-epics) minus the
// scoped population, both uncapped so -n cannot skew the difference. Every
// other filter (-r, -l, -q, --lanes) rides along, so the count is exactly what
// `furrow next --all-epics` would add. A load error counts as nothing hidden —
// the note is advisory and the read already succeeded.
func hiddenByFocus(a *app.App, o app.QueryOpts) focusHidden {
	scoped := o
	scoped.Limit = 0
	whole := scoped
	whole.AllEpics = true
	in, err := a.Next(scoped)
	if err != nil {
		return focusHidden{}
	}
	all, err := a.Next(whole)
	if err != nil {
		return focusHidden{}
	}
	shown := make(map[string]bool, len(in))
	for i := range in {
		shown[in[i].ID] = true
	}
	var h focusHidden
	for i := range all {
		switch {
		case shown[all[i].ID]:
		case all[i].Epic == "":
			h.unfiled++
		default:
			h.other++
		}
	}
	return h
}

// hintHiddenDrafts prints the single stderr hint line when a repo-scoped read
// hid drafts (a draft has no repo, so any repo filter excludes it) — whether
// the filter came from an explicit -r or from the board's auto scope. count
// re-runs the same query with the repo filters swapped for drafts-only;
// stdout stays pure data. remedy names the command-appropriate escape hatch
// (lsDraftsRemedy, the read that lists the drafts, or --all-repos on a command
// whose own flag lifts the scope), so the hint never advertises a flag the
// command would reject.
func hintHiddenDrafts(o app.QueryOpts, count func(app.QueryOpts) ([]core.Task, error), remedy string) {
	if o.Repo == "" && o.ScopeRepo == "" {
		return // an unscoped read hides no draft
	}
	d := o
	d.Repo, d.ScopeRepo, d.Drafts, d.Limit = "", "", true, 0
	if hidden, err := count(d); err == nil && len(hidden) > 0 {
		fmt.Fprintf(errOut, "note: %d draft(s) hidden — %s%s\n", len(hidden), remedy, draftRepoRemedy)
	}
}

// lsDraftsRemedy is the read that lists the board's drafts, as the notes on
// hidden drafts name it. A draft has no repo, so the repo scope hides it from
// `-q is:draft` alone; --all-repos lifts the scope.
const lsDraftsRemedy = "furrow ls -q is:draft --all-repos"

// draftRepoRemedy ends every hidden-drafts note with the write that makes a
// draft a scoped task. The read alone left the reader holding an id and no
// way to bring it back into `ls` (t-368k: a draft made before the board got
// its default_repo vanishes from the listing the moment the key is set).
const draftRepoRemedy = " (to give one a repo: furrow set <id> --add-repo <owner/repo>)"

// hintLsHidden prints `ls`'s notes on the rows it hid, so that a listing is
// not read as everything the board holds (t-kr1g; a session read a scoped
// `ls -q` zero as "the board has no record", and found the task by grepping
// .furrow/bodies). The repo scope hides the drafts, noted in
// hintHiddenDrafts's words, and the tasks that belong to other repos, noted in
// the search note's words; the open-only default hides the closed tasks
// (t-vzd3). Each note counts what its remedy adds to this read: the scope
// notes count open rows while the default is on, and the closed note counts
// rows inside the scope. The three counts come from one read of the same query
// with the scope and the default lifted, so every other filter rides along and
// -n does not skew them. A read that hid nothing reads nothing more, and a
// failed count prints nothing: the notes are advisory, and the read already
// succeeded.
func hintLsHidden(o app.QueryOpts, list func(app.QueryOpts) ([]core.Task, error)) {
	repo := o.Repo
	if repo == "" {
		repo = o.ScopeRepo
	}
	if repo == "" && !o.OpenOnly {
		return
	}
	w := o
	w.Repo, w.ScopeRepo, w.OpenOnly, w.Limit = "", "", false, 0
	whole, err := list(w)
	if err != nil {
		return
	}
	drafts, outside, closed := 0, 0, 0
	for i := range whole {
		t := &whole[i]
		isClosed := o.OpenOnly && t.Closed != nil
		switch {
		case repo != "" && len(t.Repos) == 0:
			if !isClosed {
				drafts++
			}
		case repo != "" && !slices.Contains(t.Repos, repo):
			if !isClosed {
				outside++
			}
		case isClosed:
			closed++
		}
	}
	if drafts > 0 {
		fmt.Fprintf(errOut, "note: %d draft(s) hidden — %s%s\n", drafts, lsDraftsRemedy, draftRepoRemedy)
	}
	if outside > 0 {
		what := "task(s)"
		if o.Archived {
			what = "archived task(s)"
		}
		fmt.Fprintf(errOut, "note: %d %s outside %s hidden — furrow ls ... --all-repos\n", outside, what, repo)
	}
	if closed > 0 {
		fmt.Fprintf(errOut, "note: %d closed task(s) hidden — furrow ls ... --all\n", closed)
	}
}

// hintCapped discloses a -n truncation on stderr: when the cap bit (the read
// returned exactly the limit), re-count the same query uncapped and say
// "showing N of M". total runs only in that case, and the hint stays silent
// when the totals agree — so an uncapped read, or a -n larger than the result,
// is byte-identical to before. This is the one place the "a cap never hides
// the queue" rule (brief's next_total) reaches every listing read; the JSON
// shape deliberately does NOT change (a bare array is the frozen contract —
// the count is a stderr note, never a payload key).
// noun names what was counted when it is not "tasks" (e.g. "groups" for
// `ls --tree`, where -n caps groups); empty keeps the plain wording.
func hintCapped(shown, limit int, noun string, total func() (int, error)) {
	if limit <= 0 || shown < limit {
		return
	}
	n, err := total()
	if err != nil || n <= shown {
		return
	}
	if noun != "" {
		noun = " " + noun
	}
	fmt.Fprintf(errOut, "note: showing %d of %d%s (-n)\n", shown, n, noun)
}

// uncappedCount is a read's uncapped hit count, for the notes that need it:
// shown itself when the -n cap did not bite, else one recount, run at most
// once however many notes ask.
func uncappedCount(shown, limit int, recount func() (int, error)) func() (int, error) {
	var (
		n    int
		err  error
		done bool
	)
	return func() (int, error) {
		if !done {
			n, done = shown, true
			if limit > 0 && shown >= limit {
				n, err = recount()
			}
		}
		return n, err
	}
}

// The search notes count, on stderr, the hits a search left in the places it
// did not read, so that an empty result with no note means the term is nowhere
// on the board under the same filters (t-dn3g; a session read a scoped zero as
// "the board has no record"). Each count lifts the repo scope, so it is the
// whole board's, the count the note's remedy prints. A failed count prints
// nothing: the notes are advisory, and the read already succeeded. Every count
// is a read of the command's own app.SearchRun, so the notes cost no second
// load of a store and no second read of a body (t-rc81).

// hintSearchOutsideScope counts the tasks the repo scope hid from a search,
// drafts excepted: a draft has no repo, and hintHiddenDrafts counts it. Every
// other filter rides along, so the count is what --all-repos adds beyond the
// drafts.
// scoped is the read's uncapped hit count.
func hintSearchOutsideScope(run *app.SearchRun, o app.QueryOpts, scoped func() (int, error)) {
	repo := o.Repo
	if repo == "" {
		repo = o.ScopeRepo
	}
	if repo == "" {
		return
	}
	w := o
	w.Repo, w.ScopeRepo, w.Limit, w.AllMatches = "", "", 0, false
	board, err := run.Count(w)
	if err != nil {
		return
	}
	d := w
	d.Drafts = true // the board's hits with no repo
	drafts, err := run.Count(d)
	if err != nil {
		return
	}
	in, err := scoped()
	if err != nil {
		return
	}
	n := board - drafts - in // every scoped hit has the repo, so is no draft
	if n <= 0 {
		return
	}
	what := "task(s)"
	if o.Archived {
		what = "archived task(s)"
	}
	fmt.Fprintf(errOut, "note: %d %s outside %s hidden — furrow search ... --all-repos\n", n, what, repo)
}

// otherStores is a search's count of its hits in the other task store (the
// archive, or the hot board under --archived), with every filter but the repo
// scope, and in the epics, with -l alone. A search narrowed by a task-only
// filter (--lane, -e, -q) gets no epic count: its question is about tasks. Both
// counts start before the search's own read and run beside it, sharing the
// run's loads with it; hintSearchOtherStores prints them, last and in order.
type otherStores struct {
	archived bool
	tasks    *count
	epics    *count // nil: the read asks about tasks
}

func startOtherStores(run *app.SearchRun, o app.QueryOpts) *otherStores {
	w := o
	w.Repo, w.ScopeRepo, w.Limit, w.AllMatches = "", "", 0, false
	w.Archived = !o.Archived
	s := &otherStores{archived: o.Archived, tasks: later(func() (int, error) { return run.Count(w) })}
	if o.Lane == "" && o.Epic == "" && o.Query == "" {
		s.epics = later(func() (int, error) { return run.CountEpics(app.EpicSearchOpts{Label: o.Label}) })
	}
	return s
}

// wait returns when both counts are done, so neither outlives the command,
// even one that fails before its notes.
func (s *otherStores) wait() {
	s.tasks.wait()
	if s.epics != nil {
		s.epics.wait()
	}
}

func hintSearchOtherStores(s *otherStores) {
	if n, err := s.tasks.get(); err == nil && n > 0 {
		if s.archived {
			fmt.Fprintf(errOut, "note: %d task(s) on the hot board also match — furrow search ... --all-repos without --archived\n", n)
		} else {
			fmt.Fprintf(errOut, "note: %d archived task(s) also match — furrow search ... --all-repos --archived\n", n)
		}
	}
	if s.epics == nil {
		return
	}
	if n, err := s.epics.get(); err == nil && n > 0 {
		without := ""
		if s.archived {
			without = " without --archived" // epic search has no such flag
		}
		fmt.Fprintf(errOut, "note: %d epic(s) also match — furrow epic search ... --all-repos%s\n", n, without)
	}
}

// startEpicSearchTasks counts the hot board's tasks that hold an `epic search`
// term, under the read's -l alone. It starts before the epic read and runs
// beside it; hintEpicSearchTasks prints it.
func startEpicSearchTasks(run *app.SearchRun, label string) *count {
	return later(func() (int, error) { return run.Count(app.QueryOpts{Label: label}) })
}

func hintEpicSearchTasks(tasks *count) {
	if n, err := tasks.get(); err == nil && n > 0 {
		fmt.Fprintf(errOut, "note: %d task(s) also match — furrow search ... --all-repos\n", n)
	}
}

// count is a count running in its own goroutine, started by later.
type count struct {
	done chan struct{}
	n    int
	err  error
}

// later starts f in its own goroutine and returns its count, to read when it is
// needed.
func later(f func() (int, error)) *count {
	c := &count{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.n, c.err = f()
	}()
	return c
}

// get waits for the count and returns it.
func (c *count) get() (int, error) {
	<-c.done
	return c.n, c.err
}

// wait waits for the count.
func (c *count) wait() { <-c.done }

// noteHeldByStart is the note `next` and `brief` print for the tasks a start
// date still ahead keeps out of next (App.NextAndHeld), naming the read that
// lists the tasks with such a date, whatever their lane.
func noteHeldByStart(n int) {
	if n > 0 {
		fmt.Fprintf(errOut, "note: %d task(s) held back by a start date still ahead — furrow ls -q 'start:>+0d'\n", n)
	}
}

// hintDue notes on STDERR what has come due, so a `furrow next` — the command a
// session runs when it is deciding what to do — cannot silently skip a promise
// whose day has arrived. It is a note, never a row: `next` hands out what is
// ACTIONABLE, and the tasks that carry dates are usually parked in a lane next
// deliberately excludes, so folding them into the list would change what the
// command means. stdout stays a clean array for `next --json`.
//
// Scope: the due read drops the caller's lane filter here and the board's repo
// scope inside App.Due (no AUTOMATIC narrowing may hide a date), so the count
// still matches `furrow brief`'s section. An explicit -r/-l applies to both.
func hintDue(a *app.App, o app.QueryOpts) {
	o.Query, o.Lanes, o.AllEpics = "", nil, false
	o.Epic, o.Lane = "", ""
	sum, err := a.Due(o)
	if err != nil || sum.Empty() {
		return
	}
	if n := len(sum.Overdue); n > 0 {
		fmt.Fprintf(errOut, "note: %d due (%d OVERDUE) — `furrow brief` lists them\n", sum.Total(), n)
		return
	}
	fmt.Fprintf(errOut, "note: %d due today — `furrow brief` lists them\n", sum.Total())
}
