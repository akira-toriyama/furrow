package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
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
	return repoScopeIn(cmd, a, a, flagRepo)
}

// scopeRefs resolves the -r and the -e of a read against the board: *app.App,
// or the app.ReadRun of a command whose reads share one load of it.
type scopeRefs interface {
	ResolveRepo(arg string) (string, error)
	ResolveEpic(ref string) (string, error)
}

// repoScopeIn is repoScope with the board its -r is resolved against.
func repoScopeIn(cmd *cobra.Command, a *app.App, board scopeRefs, flagRepo string) (scope, repo string, err error) {
	if allRepos(cmd) {
		return "", "", nil
	}
	if cmd.Flags().Changed("repo") {
		if repo, err = board.ResolveRepo(flagRepo); err != nil {
			return "", "", severalMiss(cmd, "repo", flagRepo, err)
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
// resolves through the same strict path `epic show` uses (app.ResolveEpic; a
// miss/ambiguity is exit 2 + candidates), so a typo never silently returns []; a
// command without the flag passes "". The filtering stays silent (stderr quiet,
// stdout pure data).
func scopedQuery(cmd *cobra.Command, a *app.App, flagLabel, flagRepo, flagEpic string) (app.QueryOpts, error) {
	return scopedQueryIn(cmd, a, a, flagLabel, flagRepo, flagEpic)
}

// scopedQueryIn is scopedQuery with the board its -r and -e are resolved
// against: the run of a command that reads it again for its rows.
func scopedQueryIn(cmd *cobra.Command, a *app.App, board scopeRefs, flagLabel, flagRepo, flagEpic string) (app.QueryOpts, error) {
	o := app.QueryOpts{Label: flagLabel}
	var err error
	if o.ScopeRepo, o.Repo, err = repoScopeIn(cmd, a, board, flagRepo); err != nil {
		return o, err
	}
	if flagEpic != "" {
		id, err := board.ResolveEpic(flagEpic)
		if err != nil {
			return o, severalMiss(cmd, "epic", flagEpic, err)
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
// matches is unaffected. g is the App, the ReadRun of a read that shares its
// load with its notes, or the SearchRun of a search, whose run may still be
// loading on another goroutine.
func labelDidYouMean(cmd *cobra.Command, g repoGuard, o app.QueryOpts, n int) error {
	if n > 0 || o.Label == "" || cmd.Flags().Changed("repo") {
		return nil
	}
	return g.DidYouMeanRepo(o.Label)
}

// repoGuard is the board labelDidYouMean reads: *app.App, *app.ReadRun or
// *app.SearchRun.
type repoGuard interface{ DidYouMeanRepo(label string) error }

// hintUnmatchedIDs names the id: values of -q that no task of the store the read
// is of answers to, and says which of them the other store holds, with the read
// that lists those. The read stays exit 0: an id: value is a prefix, and a
// filter that matches nothing is a valid result. A failed look prints nothing.
func hintUnmatchedIDs(g idStore, o app.QueryOpts) {
	ids, elsewhere, err := g.UnmatchedIDs(o)
	if err != nil || len(ids) == 0 {
		return
	}
	none, other, read := "no task on the board", "archived", "furrow ls --archived --all-repos -q "
	switch {
	case o.Archived:
		none, other, read = "no archived task", "on the board", "furrow ls --all-repos -q "
	case o.Since != nil || o.Until != nil:
		none = "no task, on the board or archived,"
	}
	note := fmt.Sprintf("%s has an id that begins with %s (-q id:)", none, strings.Join(ids, " or "))
	if len(elsewhere) > 0 {
		is := "is"
		if len(elsewhere) > 1 {
			is = "are"
		}
		note += fmt.Sprintf("; %s %s %s — `%s%s` lists what is there", strings.Join(elsewhere, ", "), is, other, read, core.ShellQuote("id:"+strings.Join(elsewhere, ",")))
	}
	stderrNote(note)
}

// idStore is what hintUnmatchedIDs looks ids up in: *app.App, *app.ReadRun or
// *app.SearchRun.
type idStore interface {
	UnmatchedIDs(o app.QueryOpts) (ids, elsewhere []string, err error)
}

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
//     a lane furrow cannot read, and the move that picks one is refused. The fix
//     is lint's too (app.NextFocus): an epic to pick or to add, an active one
//     that is all done, or tasks no epic holds.
//   - an active epic hands out nothing: next structurally cannot show why it
//     skipped the focus (it just returns rescue tasks or nothing), so it says
//     what `epic ls` and `revisit --epics` say of the epic, whatever lane its
//     unfinished members sit in — unblocking it, closing it, or filing its first
//     task is the day's move.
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
//
// run is next's own: each of next's notes reads the board its tasks came from,
// and loads nothing again.
func hintEpicScope(cmd *cobra.Command, a *app.App, run *app.ReadRun, o app.QueryOpts, tasks []core.Task) {
	focus, err := run.NextFocus(o)
	if err != nil || !focus.Scope.Engaged {
		return
	}
	// An error counts as nothing hidden: the note is advisory and the read
	// already succeeded.
	counts, _ := run.NextHiddenByFocus(o)
	hidden := focusHidden(counts)
	if len(focus.Scope.Active) == 0 {
		if mistake := a.EpicLanesMistake(); mistake != "" {
			where := focus.Repo
			if where == "" {
				where = "this board"
			}
			listed := "next is deliberately empty"
			if len(tasks) > 0 {
				listed = "these are only the tasks assigned to the repo"
			}
			fmt.Fprintf(errOut, "note: %s, so furrow cannot tell which epic is active for %s, and %s (%s) — %s (--all-epics reads the whole board)\n", mistake, where, listed, hidden, fixEpicLanes)
			return
		}
		// A task assigned to the repo can populate the result even with nothing
		// active, so the wording must not call a non-empty listing "empty".
		if len(tasks) > 0 {
			fmt.Fprintf(errOut, "note: %s — these are only the tasks assigned to the repo (%s); %s\n", focus.Subject, hidden, focus.Advice)
		} else {
			fmt.Fprintf(errOut, "note: %s, so next is deliberately empty (%s) — %s (--all-epics reads the whole board)\n", focus.Subject, hidden, focus.Advice)
		}
		return
	}
	noteHiddenByFocus(cmd, hidden)
	for _, h := range focus.Halted {
		is := h.Says
		if h.Waiting != nil {
			is = waitingUntil(a, h.Waiting) + " — nothing in it can start before that date"
		}
		stderrNote(fmt.Sprintf("focus %s %q is %s", h.Epic.ID, h.Epic.Title, is))
	}
}

// hintOutsideNextLanes is next's note for an EMPTY result that the lanes
// explain: tasks that would be listed if they sat in one of [next].lanes.
// `(nothing actionable)` over an inbox of ready work read as "nothing to do",
// and nothing said that inbox is not a lane next reads or which write moves a
// task into one (t-gwqf). A terminal lane in [next].lanes is no lane next reads,
// so it is neither named as one nor offered for the move. It speaks only when next printed no row — beside
// rows the lanes are the listing's plain meaning — and names the read that
// lists exactly the tasks it counted.
func hintOutsideNextLanes(cmd *cobra.Command, a *app.App, run *app.ReadRun, o app.QueryOpts, tasks []core.Task) {
	if len(tasks) > 0 {
		return
	}
	lanes, startAhead, err := run.NextOutsideLanes(o)
	if err != nil {
		return
	}
	noteOutsideNextLanes(cmd, a, lanes, startAhead)
}

// noteOutsideNextLanes prints app.NextOutsideLanes' count, for next and brief.
func noteOutsideNextLanes(cmd *cobra.Command, a *app.App, lanes []app.LaneCount, startAhead int) {
	if len(lanes) == 0 {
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
	list := sameFilters(cmd, "next", nextFilters...) + " --lanes " + core.ShellQuote(strings.Join(names, ","))
	if startAhead > 0 {
		list += " -q '-start:>+0d'"
	}
	reads := "next reads only the lanes " + strings.Join(a.ReadNextLanes(), ", ")
	makes := fmt.Sprintf("`furrow move <id> %s` makes one actionable; ", core.ShellQuote(a.QueueLane()))
	if a.QueueLane() == "" {
		reads, makes = "next reads no lane, since [next].lanes names only terminal ones ("+strings.Join(a.Cfg.NextLanes, ", ")+")", ""
	}
	stderrNote(fmt.Sprintf("%s: %d task(s) with every dep done wait outside them (%s) — %s`%s` lists them",
		reads, total, strings.Join(counts, ", "), makes, list))
}

// hintWorkedElsewhere is next's note for its other scope rule: a task that
// belongs to the read's repo and names another repo as its assignee is left
// to that repo's next. Counted like the focus note — what this read would
// have listed without the rule — so the owner's checkout is never shown a
// shorter next without being told (a read never narrows silently), and the
// focus being quiet because its actionable members were handed on has a
// stated reason.
func hintWorkedElsewhere(cmd *cobra.Command, run *app.ReadRun, o app.QueryOpts) {
	n, err := run.NextWorkedElsewhere(o)
	if err != nil {
		return
	}
	noteWorkedElsewhere(cmd, o, n)
}

// noteWorkedElsewhere prints app.NextWorkedElsewhere's count, for next and brief.
// The line it names is next's own, over the whole board, where the assignee rule
// takes nothing out. `ls` would list the tasks of the epics next leaves out too,
// and not those of a --lanes.
func noteWorkedElsewhere(cmd *cobra.Command, o app.QueryOpts, n int) {
	if n == 0 {
		return
	}
	repo := readRepo(o)
	fmt.Fprintf(errOut, "note: %d actionable task(s) of %s left to another repo's next (their assignee repo) — %s --all-repos -q 'repo:%s has:assignee-repo -assignee-repo:%s'\n",
		n, repo, sameFilters(cmd, "next", nextRowFilters...), repo, repo)
}

// focusHidden words app.FocusHidden. The two counts were one number worded "in
// other epic(s)", which a board whose only hidden task was unfiled read as a
// task filed somewhere it was not (t-gwqf).
type focusHidden app.FocusHidden

func (h focusHidden) total() int { return h.Other + h.Unfiled }

// tasks is the count as a clause of the scoped read's note: "N actionable
// task(s) in other epic(s) hidden".
func (h focusHidden) tasks() string {
	switch {
	case h.Other > 0 && h.Unfiled > 0:
		return fmt.Sprintf("%d actionable task(s) (%d in other epic(s), %d unfiled) hidden", h.total(), h.Other, h.Unfiled)
	case h.Unfiled > 0:
		return fmt.Sprintf("%d actionable unfiled task(s) hidden", h.Unfiled)
	default:
		return fmt.Sprintf("%d actionable task(s) in other epic(s) hidden", h.Other)
	}
}

// noteHiddenByFocus says how many actionable tasks next leaves out for the
// active-epic scope, for next and brief.
func noteHiddenByFocus(cmd *cobra.Command, h focusHidden) {
	if h.total() > 0 {
		fmt.Fprintf(errOut, "note: %s by the active-epic scope — %s --all-epics\n", h.tasks(), sameFilters(cmd, "next", nextFilters...))
	}
}

// nextFilters is every flag of `next` that decides which tasks it lists. -n and
// the output flags are left out: the line a note names lists what it counted.
var nextFilters = []string{"epic", "label", "repo", allReposFlag, "all-epics", "lanes", "query"}

// nextRowFilters is nextFilters without the repo scope, for a line that reads the
// whole board, and lsRowFilters is ls's.
var (
	nextRowFilters = []string{"epic", "label", "all-epics", "lanes", "query"}
	lsRowFilters   = []string{"archived", "all", "lane", "epic", "label", "query"}
)

// searchRowFilters is lsRowFilters for `search`, searchInStore the same without
// the task store it reads, and searchBoth the ones `epic search` has too, with
// the same meaning.
var (
	searchRowFilters = []string{"archived", "lane", "epic", "label", "query", "regex"}
	searchInStore    = []string{"lane", "epic", "label", "query", "regex"}
	searchBoth       = []string{"label", "regex"}
)

// lsFilters is the ones of them that `ls` has too, with the same meaning.
var lsFilters = []string{"epic", "label", "repo", allReposFlag, "query"}

// sameFilters is `furrow <read>` with those of the named flags that the running
// read (next or brief) was given, their values as typed. A note counts under the
// read's filters, so the line it names keeps them: a bare `furrow next --lanes
// inbox` listed more tasks than the note of a `next -e` had counted (t-dwnn).
func sameFilters(cmd *cobra.Command, read string, names ...string) string {
	var line strings.Builder
	line.WriteString("furrow " + read)
	for _, name := range names {
		f := cmd.Flags().Lookup(name)
		if f == nil || !f.Changed {
			continue
		}
		flag := "--" + name
		if f.Shorthand != "" {
			flag = "-" + f.Shorthand
		}
		switch vals, err := cmd.Flags().GetStringArray(name); {
		case err == nil:
			for _, v := range vals {
				line.WriteString(" " + flag + " " + core.ShellQuote(v))
			}
		case f.Value.String() == "true":
			line.WriteString(" " + flag)
		}
	}
	return line.String()
}

// searchLine is line, a `search` or an `epic search` with its flags, with the
// term behind them as one word: the note on a search's hits elsewhere names a
// line that finds them, and a `...` for the term searched for three dots.
func searchLine(line, term string) string {
	if strings.HasPrefix(term, "-") {
		line += " --"
	}
	return line + " " + core.ShellQuote(term)
}

// String is the count as the parenthesis of the no-active-epic notes.
func (h focusHidden) String() string {
	switch {
	case h.total() == 0:
		return "nothing actionable hidden"
	case h.Other > 0 && h.Unfiled > 0:
		return fmt.Sprintf("%d actionable hidden: %d in other epic(s), %d unfiled", h.total(), h.Other, h.Unfiled)
	case h.Unfiled > 0:
		return fmt.Sprintf("%d actionable unfiled hidden", h.Unfiled)
	default:
		return fmt.Sprintf("%d actionable in other epic(s) hidden", h.Other)
	}
}

// hintHiddenDrafts prints the single stderr hint line when a repo-scoped read
// hid drafts (a draft has no repo, so any repo filter excludes it) — whether
// the filter came from an explicit -r or from the board's auto scope. count
// re-runs the same query with the repo filters swapped for drafts-only;
// stdout stays pure data. remedy names the command-appropriate escape hatch
// (--all-repos on a command whose own flag lifts the scope), so the hint never
// advertises a flag the command would reject.
func hintHiddenDrafts(o app.QueryOpts, count func(app.QueryOpts) ([]core.Task, error), remedy string) {
	if readRepo(o) == "" {
		return // an unscoped read hides no draft
	}
	if hidden, err := count(draftsOnly(o)); err == nil {
		noteHiddenDrafts(len(hidden), o, remedy)
	}
}

// draftsOnly is o over the drafts of the whole board, uncapped.
func draftsOnly(o app.QueryOpts) app.QueryOpts {
	o.Repo, o.ScopeRepo, o.Drafts, o.Limit = "", "", true, 0
	return o
}

// hintNextDrafts is hintHiddenDrafts for `next`, whose read already holds a draft
// that was handed to its repo (an assignee repo and no repos).
func hintNextDrafts(cmd *cobra.Command, run *app.ReadRun, o app.QueryOpts) {
	if readRepo(o) == "" {
		return
	}
	drafts, err := run.Next(draftsOnly(o))
	if err != nil {
		return
	}
	n := 0
	for i := range drafts {
		if !o.AssignedHere(&drafts[i]) {
			n++
		}
	}
	noteHiddenDrafts(n, o, draftsLine(cmd, o, sameFilters(cmd, "next", nextRowFilters...), n < len(drafts)))
}

// draftsLine is line, a read with its own filters, over the drafts of the whole
// board: a draft has no repo, so the scope would hide it from is:draft alone.
// handed says that one handed to the read's repo passes those filters. The read
// lists that one itself and its note did not count it, so the line leaves it out.
func draftsLine(cmd *cobra.Command, o app.QueryOpts, line string, handed bool) string {
	const draft = "is:draft"
	typed, _ := cmd.Flags().GetStringArray("query")
	switch {
	case handed:
		line += " -q '" + draft + " -assignee-repo:" + readRepo(o) + "'"
	case !slices.Contains(typed, draft):
		line += " -q " + draft
	}
	return line + " --all-repos"
}

// hintHiddenByRepo is `ls -e`'s note on what the repo scope hides, for `next -e`.
func hintHiddenByRepo(cmd *cobra.Command, run *app.ReadRun, o app.QueryOpts) {
	h, err := run.NextHiddenByRepo(o)
	if err != nil {
		return
	}
	noteHiddenByRepo(cmd, run.List, o, h)
}

// noteHiddenByRepo prints app.NextHiddenByRepo's counts, for next and brief. The
// read it names is ls, which lists what it counted: next would leave out the ones
// that are not actionable. ls is the caller's List: the App's, or its run's.
func noteHiddenByRepo(cmd *cobra.Command, ls func(app.QueryOpts) ([]core.Task, error), o app.QueryOpts, h app.RepoHidden) {
	list, lanes := sameFilters(cmd, "ls", "epic", "label", "query"), strings.Join(o.Lanes, ",")
	if lanes != "" {
		list += " --lane " + core.ShellQuote(lanes)
	}
	if h.Drafts > 0 {
		d := draftsOnly(o)
		d.Lane, d.OpenOnly = lanes, true
		all, err := ls(d)
		noteHiddenDrafts(h.Drafts, o, draftsLine(cmd, o, list, err == nil && len(all) > h.Drafts))
	}
	if h.Outside > 0 {
		noteOutsideRepo(h.Outside, "task(s)", o, list+" --all-repos")
	}
}

// noteHiddenDrafts and noteOutsideRepo are the two notes on what a repo scope
// hides: the drafts, and the tasks of other repos.
func noteHiddenDrafts(n int, o app.QueryOpts, remedy string) {
	if n == 0 {
		return
	}
	if !o.Archived { // `set` refuses an archived task
		remedy += draftRepoRemedy
	}
	fmt.Fprintf(errOut, "note: %d draft(s) hidden — %s\n", n, remedy)
}

func noteOutsideRepo(n int, what string, o app.QueryOpts, remedy string) {
	fmt.Fprintf(errOut, "note: %d %s outside %s hidden — %s\n", n, what, readRepo(o), remedy)
}

// readRepo is the one repo a read covers: its -r, else the board's scope, else ""
// for the whole board.
func readRepo(o app.QueryOpts) string {
	if o.Repo != "" {
		return o.Repo
	}
	return o.ScopeRepo
}

// draftRepoRemedy ends a hidden-drafts note with the write that makes a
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
func hintLsHidden(cmd *cobra.Command, o app.QueryOpts, list func(app.QueryOpts) ([]core.Task, error)) {
	if readRepo(o) == "" && !o.OpenOnly {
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
		isClosed, hidden := o.OpenOnly && t.Closed != nil, o.HidesByRepo(t)
		switch {
		case hidden && isClosed:
		case hidden && len(t.Repos) == 0:
			drafts++
		case hidden:
			outside++
		case isClosed:
			closed++
		}
	}
	noteHiddenDrafts(drafts, o, draftsLine(cmd, o, sameFilters(cmd, "ls", lsRowFilters...), false))
	if outside > 0 {
		what := "task(s)"
		if o.Archived {
			what = "archived task(s)"
		}
		noteOutsideRepo(outside, what, o, sameFilters(cmd, "ls", lsRowFilters...)+" --"+allReposFlag)
	}
	if closed > 0 {
		line := sameFilters(cmd, "ls", "lane", "epic", "label", "query", "repo", allReposFlag)
		fmt.Fprintf(errOut, "note: %d closed task(s) hidden — %s --all\n", closed, line)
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
func hintSearchOutsideScope(cmd *cobra.Command, run *app.SearchRun, term string, o app.QueryOpts, scoped func() (int, error)) {
	if readRepo(o) == "" {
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
	noteOutsideRepo(n, what, o, searchLine(sameFilters(cmd, "search", searchRowFilters...)+" --"+allReposFlag, term))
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

func hintSearchOtherStores(cmd *cobra.Command, term string, s *otherStores) {
	if n, err := s.tasks.get(); err == nil && n > 0 {
		what, line := "task(s) on the board", sameFilters(cmd, "search", searchInStore...)
		if !s.archived {
			what, line = "archived task(s)", line+" --archived"
		}
		fmt.Fprintf(errOut, "note: %d %s also match — %s\n", n, what, searchLine(line+" --"+allReposFlag, term))
	}
	if s.epics == nil {
		return
	}
	if n, err := s.epics.get(); err == nil && n > 0 {
		line := sameFilters(cmd, "epic search", searchBoth...) + " --" + allReposFlag
		fmt.Fprintf(errOut, "note: %d epic(s) also match — %s\n", n, searchLine(line, term))
	}
}

// startEpicSearchTasks counts the hot board's tasks that hold an `epic search`
// term, under the read's -l alone. It starts before the epic read and runs
// beside it; hintEpicSearchTasks prints it.
func startEpicSearchTasks(run *app.SearchRun, label string) *count {
	return later(func() (int, error) { return run.Count(app.QueryOpts{Label: label}) })
}

func hintEpicSearchTasks(cmd *cobra.Command, term string, tasks *count) {
	if n, err := tasks.get(); err == nil && n > 0 {
		line := sameFilters(cmd, "search", searchBoth...) + " --" + allReposFlag
		fmt.Fprintf(errOut, "note: %d task(s) also match — %s\n", n, searchLine(line, term))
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
// date still ahead keeps out of next (ReadRun.NextAndHeld), naming the read that
// lists the tasks with such a date, whatever their lane.
func noteHeldByStart(cmd *cobra.Command, n int) {
	if n > 0 {
		fmt.Fprintf(errOut, "note: %d task(s) held back by a start date still ahead — %s -q 'start:>+0d'\n", n, sameFilters(cmd, "ls", lsFilters...))
	}
}

// hintDue notes on STDERR what has come due and what is past its start date, so a
// `furrow next` — the command a session runs when it is deciding what to do —
// cannot silently skip a date that has arrived. It is a note, never a row: `next`
// hands out what is ACTIONABLE, and the tasks that carry dates are usually parked
// in a lane next deliberately excludes, so folding them into the list would change
// what the command means. stdout stays a clean array for `next --json`.
//
// Scope: the due read drops the caller's lane filter here and the board's repo
// scope inside ReadRun.Due (no AUTOMATIC narrowing may hide a date), so the count
// still matches `furrow brief`'s sections. An explicit -r/-l applies to both.
func hintDue(run *app.ReadRun, o app.QueryOpts) {
	o.Query, o.Lanes, o.AllEpics = "", nil, false
	o.Epic, o.Lane = "", ""
	sum, err := run.Due(o)
	if err != nil {
		return
	}
	var arrived []string
	switch n := len(sum.Overdue); {
	case n > 0:
		arrived = append(arrived, fmt.Sprintf("%d due (%d OVERDUE)", sum.Total(), n))
	case !sum.NoDue():
		arrived = append(arrived, fmt.Sprintf("%d due today", sum.Total()))
	}
	if n := len(sum.StartPassed); n > 0 {
		arrived = append(arrived, fmt.Sprintf("%d past the start date", n))
	}
	if len(arrived) > 0 {
		fmt.Fprintf(errOut, "note: %s — `furrow brief` lists them\n", strings.Join(arrived, ", "))
	}
}
