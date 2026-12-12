package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

// repoScope resolves the ONE scope control every read shares — task reads
// through scopedQuery, `epic ls` directly (it used to carry its own copy, and
// before that read the raw flag alone: the one read whose population ignored
// the board scope, so brief's epic header disagreed with it). The board scope
// (a pointer's or central board's DefaultRepo, honored when AutoFilter is on)
// comes back as scope; an explicit -r X replaces it with repo (X resolved
// strictly — a full owner/repo, or a short name matching exactly one repo
// known to the board), and -r "" means the whole board. At most one of the
// two is set.
func repoScope(cmd *cobra.Command, a *app.App, flagRepo string) (scope, repo string, err error) {
	if a.DefaultRepo != "" && a.AutoFilter {
		scope = a.DefaultRepo
	}
	if cmd.Flags().Changed("repo") {
		scope = ""
		if flagRepo != "" {
			if repo, err = a.ResolveRepo(flagRepo); err != nil {
				return "", "", err
			}
		}
	}
	return scope, repo, nil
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
// certainly wanted -r). It never fires alongside an explicit -r or --drafts,
// and a tag with >0 matches is unaffected. g is the App, or the SearchRun of
// a search, whose run may still be loading on another goroutine.
func labelDidYouMean(cmd *cobra.Command, g repoGuard, o app.QueryOpts, n int) error {
	if n > 0 || o.Label == "" || o.Drafts || cmd.Flags().Changed("repo") {
		return nil
	}
	return g.DidYouMeanRepo(o.Label)
}

// repoGuard is the board labelDidYouMean reads: *app.App or *app.SearchRun.
type repoGuard interface{ DidYouMeanRepo(label string) error }

// hintEpicScope explains `furrow next`'s active-epic scope on stderr, in the three
// states where the data alone misleads:
//
//   - scope engaged, nothing active: the empty result is deliberate ("no box
//     open"), not "nothing to do" — name the fix, since this is the one state
//     where next's contract differs from the classic board.
//   - an active epic has open members and none actionable: next structurally
//     cannot show why it skipped the focus (it just returns rescue tasks or
//     nothing), so it says so — unblocking the box is the day's move. A
//     standing focus gets the note too, minus the word "stuck" its flag never
//     carries.
//   - the scope left actionable tasks out (members of other boxes): one line
//     with the count and the escape (--all-epics). The focus is next's
//     definition, not a filter, but the root contract — a read never narrows
//     silently — holds for it too: on a 100-task board the scope hid a
//     value-5/effort-1 task and two independent sessions read `next`'s four
//     rows as the whole actionable set (t-ga1k, 2026-09-15).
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
		// A pinned channel can populate the result even with nothing active, so
		// the wording must not call a non-empty listing "empty".
		if len(tasks) > 0 {
			fmt.Fprintf(errOut, "note: no active epic for %s — these are the PINNED box(es)' tasks only (%d actionable in other box(es) hidden); pick a focus with `furrow epic ls` + `furrow epic activate <id>`\n", where, hidden)
		} else {
			fmt.Fprintf(errOut, "note: no active epic for %s, so next is deliberately empty (%d actionable in other box(es) hidden) — pick a box with `furrow epic ls` + `furrow epic activate <id>` (--all-epics reads the whole board)\n", where, hidden)
		}
		return
	}
	if hidden > 0 {
		fmt.Fprintf(errOut, "note: %d actionable task(s) in other box(es) hidden by the active-epic scope — furrow next --all-epics\n", hidden)
	}
	items, err := a.EpicList(app.EpicQueryOpts{})
	if err != nil {
		return
	}
	for _, it := range items {
		if !scope.Active[it.Epic.ID] || !it.NoneActionable {
			continue
		}
		state := "is stuck — it has"
		if !it.Stuck {
			state = "has"
		}
		fmt.Fprintf(errOut, "note: focus %s %q %s open tasks but none are actionable; `furrow ls -e %s --blocked` shows what is in the way\n",
			it.Epic.ID, it.Epic.Title, state, it.Epic.ID)
	}
}

// hiddenByFocus counts the actionable tasks the active-epic scope keeps out of
// a `next` read: the same query with the scope lifted (--all-epics) minus the
// scoped population, both uncapped so -n cannot skew the difference. Every
// other filter (-r, -l, -q, --lanes) rides along, so the count is exactly what
// `furrow next --all-epics` would add. A load error counts as nothing hidden —
// the note is advisory and the read already succeeded.
func hiddenByFocus(a *app.App, o app.QueryOpts) int {
	scoped := o
	scoped.Limit = 0
	whole := scoped
	whole.AllEpics = true
	in, err := a.Next(scoped)
	if err != nil {
		return 0
	}
	all, err := a.Next(whole)
	if err != nil || len(all) <= len(in) {
		return 0
	}
	return len(all) - len(in)
}

// hintHiddenDrafts prints the single stderr hint line when a repo-scoped read
// hid drafts (a draft has no repo, so any repo filter excludes it) — whether
// the filter came from an explicit -r or from the board's auto scope. count
// re-runs the same query with the repo filters swapped for drafts-only;
// stdout stays pure data. remedy names the command-appropriate escape hatch
// (`furrow ls --drafts` where the flag exists, `-r ""` where it does not), so
// the hint never advertises a flag the command would reject.
func hintHiddenDrafts(o app.QueryOpts, count func(app.QueryOpts) ([]core.Task, error), remedy string) {
	if o.Drafts || (o.Repo == "" && o.ScopeRepo == "") {
		return // a drafts listing hides nothing; nor does an unscoped read
	}
	d := o
	d.Repo, d.ScopeRepo, d.Drafts, d.Limit = "", "", true, 0
	if hidden, err := count(d); err == nil && len(hidden) > 0 {
		fmt.Fprintf(errOut, "note: %d draft(s) hidden — %s\n", len(hidden), remedy)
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
// other filter rides along, so the count is what -r "" adds beyond the drafts.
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
	fmt.Fprintf(errOut, "note: %d %s outside %s hidden — furrow search ... -r ''\n", n, what, repo)
}

// otherStores is a search's count of its hits in the other task store (the
// archive, or the hot board under --archived), with every filter but the repo
// scope, and in the epics, with -l alone. A search narrowed by a task-only
// filter (-s, -e, -q) gets no epic count: its question is about tasks. Both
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
	if o.Status == "" && o.Epic == "" && o.Query == "" {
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
			fmt.Fprintf(errOut, "note: %d task(s) on the hot board also match — furrow search ... -r '' without --archived\n", n)
		} else {
			fmt.Fprintf(errOut, "note: %d archived task(s) also match — furrow search ... -r '' --archived\n", n)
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
		fmt.Fprintf(errOut, "note: %d epic(s) also match — furrow epic search ... -r ''%s\n", n, without)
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
		fmt.Fprintf(errOut, "note: %d task(s) also match — furrow search ... -r ''\n", n)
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

// warnReadOnly is the read-side disclosure of a board this binary cannot
// write. Reads deliberately keep answering on an OUTDATED board (that is the
// gate's design), so before t-cx64 NOTHING said the board was read-only until
// a write failed — twice in one night, each discovered only by a hunch
// `furrow board`. One stderr line on the orient and listing reads (brief is
// the load-bearing one — the session-start read); stdout stays pure data.
// `board` and `doctor` are deliberately NOT wired: reporting the mismatch IS
// their output. Writes need no line — they fail loudly on their own, and so
// does a TOO-NEW board's read (exit 3 before any rows), which is why that
// state gets no note: one claiming "reads answer" in front of the refusal
// was measured false (2026-08-27), and the refusal already names the fix.
// The note names BOTH ways out of the outdated state: `furrow upgrade` alone
// misled once (2026-08-12) — on a shared board the right move is usually
// running a furrow at the board's layer, not flag-daying the board from a
// source build that ran ahead of it.
func warnReadOnly(a *app.App) {
	err := a.Writable()
	if err == nil {
		return
	}
	// Only the OUTDATED board earns the note: a too-new one refuses its own
	// reads (that refusal names the fix), and a board whose meta.json cannot
	// be read is about to fail this very read — a note promising "reads
	// answer" in front of an exit 3 was a lie, and one with no versions in
	// it (t-rns9).
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSchemaUpgradeRequired {
		return
	}
	versions := ""
	if d, ok := fe.Details.(map[string]any); ok {
		if b, ok := d["board_schema"]; ok {
			versions = fmt.Sprintf(" (board layout v%v, binary v%v)", b, d["binary_schema"])
		}
	}
	fmt.Fprintf(errOut, "note: this board is READ-ONLY for this binary%s — reads answer, writes will fail; `furrow board` explains. Fix: run a furrow at the board's layer (a released binary or an older checkout), or `furrow upgrade` to raise the board (a flag day — see its --help)\n", versions)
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
	o.Epic, o.Status = "", ""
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
