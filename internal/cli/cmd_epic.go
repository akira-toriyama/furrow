package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// newEpicCmd is the epic command tree. Epics are a separate entity from tasks —
// their own shard, their own id prefix — so they get their own subtree rather
// than more flags on `add`/`set`: `furrow epic <verb>` reads as "operate on an
// epic", and the two entities' verbs never collide.
func newEpicCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "epic",
		Short: "Manage epics: add, ls, show, search, set, move, done, rm",
		Long: "An epic is a body of work: a goal, and the tasks filed under it.\n\n" +
			"  furrow epic ls                                # this repo's open epics\n" +
			"  furrow epic add \"make curry\"\n" +
			"  furrow add \"buy onions\" -e e-k3m9p            # a task of the epic\n" +
			"  furrow epic move e-k3m9p active               # open it for work\n" +
			"  furrow epic done e-k3m9p --activate e-a1b2c   # close it and open another\n\n" +
			"Name an epic, here and in a flag of any command (-e, --follows), by its id, a\n" +
			"unique start of the id, its title or a unique part of the title, in any letter\n" +
			"case. They are tried in that order, and each way to give the title is tried on\n" +
			"the open epics before the closed ones. A name that fits none or several is\n" +
			"exit 2 with candidates (epic-not-found, epic-ambiguous). A name in the form of\n" +
			"an id (t-k3m9p, e-mail) never means a title.\n\n" +
			"Lanes: the state of an epic is its lane. The names are the board's own (`furrow\n" +
			"board` lists them), and furrow goes by the role of each. The examples use the\n" +
			"recommended names.\n\n" +
			"  active    the epics being worked on: `furrow next` keeps to their tasks\n" +
			"  standing  the permanent ones, which nothing reports as finished or stuck\n" +
			"  closed    the ones that are over: achieved, dropped\n" +
			"  no role   open, and nothing more: a new epic (someday), a parked one\n\n" +
			"Filing an open task under a closed epic prints a note.\n\n" +
			"Repos: an epic has the repos of its tasks, computed on every read. With no task\n" +
			"it has none: a list kept to a repo leaves it out, and --all-repos has it.\n\n" +
			"  repos       those of all its tasks: where it belongs. -r and the repo scope\n" +
			"              go by these.\n" +
			"  slot_repos  those of its tasks that are not done, shelved or dropped\n" +
			"              ([epic].ignore_task_lanes, dropped_task_lanes): where it is at\n" +
			"              work. `furrow next` and a plain `furrow add` go by these.\n\n" +
			"The limit: an active epic holds a slot in each of its slot_repos, and a repo has\n" +
			"[epic].max_active_per_repo slots (0 = no limit). A move into the active lane\n" +
			"that needs one more is refused (epic-active-clash). A write to a task never is:\n" +
			"past the limit it prints a note.\n\n" +
			"furrow opens no epic on its own. `furrow epic done` proposes the next one: the\n" +
			"successor that the epic declared (`furrow epic set --successor`), or else the\n" +
			"epic that was active there before.",
		// `furrow epic` alone prints help; an unknown subcommand is exit 2 naming
		// the known ones, the root's and `config`'s contract.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return unknownSubcommandErr(cmd, args)
		},
	}
	cmd.AddCommand(newEpicAddCmd(), newEpicLsCmd(), newEpicShowCmd(), newEpicSearchCmd(), newEpicSetCmd(),
		newEpicMoveCmd(), newEpicDoneCmd(), newEpicRmCmd())
	return cmd
}

func newEpicAddCmd() *cobra.Command {
	var (
		goal   string
		meta   []string
		labels []string
		body   bodyFlags
		anchor string
		lane   string
	)
	cmd := &cobra.Command{
		Use:   "add <title>",
		Short: "Create an epic (never active — open it with `epic move`)",
		Long: "Create an epic. It is not active: `furrow epic move` opens it for work.\n\n" +
			"  furrow epic add \"make curry\"\n" +
			"  furrow epic add \"make curry\" --goal \"it is on the table\" --lane shortlist\n" +
			"  furrow epic add \"the show\" --anchor 2026-11-21 --body - < plan.md\n\n" +
			"It starts in the lane that new epics enter, or in the one --lane names. The\n" +
			"active lane and a closed one take it only by a move.\n\n" +
			"It has no repo until it has a task, and a list kept to a repo leaves it out. A\n" +
			"task joins it with `furrow add \"<title>\" -e <epic>` or `furrow set <task> -e\n" +
			"<epic>`.\n\n" +
			"--goal is the condition that closes the epic. Leave it out when the title says\n" +
			"as much. --anchor is the epic's own day, such as an event or a deadline, which\n" +
			"the dates of its tasks can follow (`furrow epic set --help`).",
		Args: epicAddArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			m, err := parseMetaPairs(meta)
			if err != nil {
				return err
			}
			bodyText, err := body.text(cmd, true)
			if err != nil {
				return err
			}
			if err := lock(); err != nil { // after stdin, before the first store read
				return err
			}
			e, err := a.EpicAdd(args[0], app.EpicAddOpts{
				Goal: goal, Meta: m, Labels: labels, Body: bodyText, Anchor: anchor, Lane: lane,
			})
			if err != nil {
				return err
			}
			// A bare `epic ls` in this checkout would leave the new epic out.
			if a.AutoFilter && a.DefaultRepo != "" {
				stderrNote(fmt.Sprintf("no list narrowed to a repo shows %s until it has a task: file its first with `furrow add \"<title>\" -e %s`; `furrow epic ls --all-repos` lists it now", e.ID, e.ID))
			}
			if jsonMode() {
				emitObject(newEpicRow(*e))
				return nil
			}
			fmt.Fprintf(out, "%s  %s\n", e.ID, e.Title)
			return nil
		},
	}
	cmd.Flags().StringVar(&goal, "goal", "", "the closing condition, in one line (optional)")
	cmd.Flags().StringArrayVar(&meta, "meta", nil, metaFlagUsage)
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "label (repeatable; comma-separated)")
	body.register(cmd, "initial body markdown itself, never a path ('-' reads stdin; default: a heading from the title)")
	cmd.Flags().StringVar(&anchor, "anchor", "", "the epic's own day (YYYY-MM-DD)")
	cmd.Flags().StringVar(&lane, "lane", "", "the lane it starts in, not the active lane or a closed one (default: the lane new epics enter)")
	hintDashText(cmd, 0, "a title starting with '-' needs a `--` separator: furrow epic add -- \"<title>\"")
	return cmd
}

// epicAddArgs is `epic add`'s arity check with the two first-time mistakes
// spelled out (t-5r9g): an unquoted multi-word title, and `epic add <epic>
// <task>` meant as "put this task into that epic" — which is `set -e`, named as
// the exact call in candidates when one argument is a task on the board and
// another resolves to an epic, in either order (the shape-only guess used to
// propose `set <epic> -e <task>` for the reversed spelling, and a call for ids
// that did not exist).
func epicAddArgs(_ *cobra.Command, args []string) error {
	if len(args) == 1 {
		return nil
	}
	e := core.Validationf("", "`epic add` takes exactly one argument, the new epic's title (quote a title with spaces), received %d; a task joins an epic with `furrow set <task> -e <epic>`, not with `epic add`", len(args))
	if len(args) >= 2 {
		if task, epic, ok := epicAddRedirect(args); ok {
			e.Candidates = []string{"furrow set " + task + " -e " + epic}
		}
	}
	return e
}

// epicAddRedirect finds the one task id and the one epic ref among args, both
// resolved against the board; ok is false when the board cannot be opened or
// the pair is not there.
func epicAddRedirect(args []string) (task, epic string, ok bool) {
	a, err := openApp()
	if err != nil {
		return "", "", false
	}
	var tasks, epics []string
	for _, arg := range args {
		if _, _, err := a.Get(arg); err == nil {
			tasks = append(tasks, arg)
			continue
		}
		if id, err := a.ResolveEpic(arg); err == nil {
			epics = append(epics, id)
		}
	}
	if len(tasks) != 1 || len(epics) != 1 {
		return "", "", false
	}
	return tasks[0], epics[0], true
}

// hintEpicsOutsideScope counts on stderr the epics the repo scope hid from read.
// An epic none of whose tasks names a repo is in no repo's list, so it is counted
// apart from the ones in another's.
// line is the read that lists them, the running one with its scope lifted.
func hintEpicsOutsideScope(line, repo string, outside, noRepo int) {
	if outside > 0 {
		fmt.Fprintf(errOut, "note: %d epic(s) outside %s hidden — %s\n", outside, repo, line)
	}
	if noRepo > 0 {
		fmt.Fprintf(errOut, "note: %d epic(s) with no repo hidden, none of their tasks naming one — %s\n", noRepo, line)
	}
}

func newEpicLsCmd() *cobra.Command {
	var (
		all bool
		f   filterFlags
	)
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List epics (open only by default), in the board's epic lane order",
		Long: "List the epics, the open ones by default, lane by lane.\n\n" +
			"  furrow epic ls                           # this repo's open epics\n" +
			"  furrow epic ls --all-repos --json\n" +
			"  furrow epic ls --lane active\n" +
			"  furrow epic ls --lane achieved,dropped   # closed lanes, without --all\n\n" +
			readScope + "\n" +
			"An epic is in a repo when one of its tasks is, done or not. So an epic with no\n" +
			"task is in none; --all-repos lists it. Stderr counts the epics that the scope\n" +
			"or the open-only default hid.\n\n" +
			readRows("epic ls") + "\n\n" +
			"An epic's [lane] follows its title, and ▶ marks the active ones. The order is\n" +
			"[epic.lanes].order, then the id. A --lane that the board does not have is exit 2\n" +
			"(unknown-lane), with the board's lanes in candidates.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// The task reads' scope rule, applied to epics: EpicList takes one
			// repo filter, so the board scope and an explicit -r collapse into it.
			scope, repo, err := repoScope(cmd, a, f.repoValue())
			if err != nil {
				return err
			}
			if repo == "" {
				repo = scope
			}
			o := app.EpicQueryOpts{All: all, Lane: joinOrFilter(f.lane), Label: joinOrFilter(f.label), Repo: repo}
			// One uncapped read, closed epics included: the ones the open-only
			// default hides are dropped here and counted. -n is a slice of it,
			// so the cap note needs no second query.
			every := o
			every.All = true
			matched, err := a.EpicList(every)
			if err != nil {
				return err
			}
			lanes, found := a.EpicLanes(), len(matched)
			matched = slices.DeleteFunc(matched, func(it app.EpicItem) bool { return o.Hides(&it.Epic, lanes) })
			closed := found - len(matched)
			items := matched
			if f.limit > 0 && len(items) > f.limit {
				items = items[:f.limit]
			}
			// Disclose what the repo scope hid: a read never narrows silently
			// (the drafts-hint rule, applied to epics).
			if repo != "" {
				u := o
				u.Repo = ""
				if board, err := a.EpicList(u); err == nil {
					noRepo := 0
					for i := range board {
						if len(board[i].Repos.Member) == 0 {
							noRepo++
						}
					}
					hintEpicsOutsideScope(sameFilters(cmd, "epic ls", "lane", "label", "all")+" --"+allReposFlag, repo, len(board)-len(matched)-noRepo, noRepo)
				}
			}
			// And what the open-only default hid, as `ls` does (t-vzd3): the
			// closed epics --all adds to this read. Both notes keep the read's
			// other filters: a bare `epic ls --all` put the repo scope back, so
			// from --all-repos the two sent the reader to and fro.
			if closed > 0 {
				fmt.Fprintf(errOut, "note: %d closed epic(s) hidden — %s --all\n", closed, sameFilters(cmd, "epic ls", "lane", "label", "repo", allReposFlag))
			}
			hintCapped(len(items), f.limit, "", func() (int, error) { return len(matched), nil })
			return emitEpicList(a, items)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "include closed epics")
	addFilterFlags(cmd, &f,
		// A closed lane named here is listed without --all, which the canonical
		// line (its example names task lanes) does not say.
		wantUsage("lane", usageEpicLane),
		want("label"), want("repo"), want("limit"))
	return cmd
}

func newEpicShowCmd() *cobra.Command {
	var read bodyRead
	cmd := &cobra.Command{
		Use:   "show <epic>",
		Short: "Show one epic: goal, meta, progress, tasks by dep stage, and body",
		Long: "Show one epic: its goal, progress, repos, deps, member tasks and body.\n\n" +
			"  furrow epic show e-k3m9p\n" +
			"  furrow epic show e-k3m9p --no-body            # the metadata alone\n" +
			"  furrow epic show e-k3m9p --outline            # the headings of a long body\n" +
			"  furrow epic show e-k3m9p --section Findings   # only that section\n" +
			"  furrow epic show e-k3m9p --json | jq '.tasks[] | select(.stage == 0) | .id'\n\n" +
			"--json is one object, the epic's `epic ls` row and more: `furrow schema epic\n" +
			"show` has the keys. `furrow show --help` says how --section finds a heading.\n\n" +
			"`progress:` is done/members, without the members in [epic].dropped_task_lanes.\n" +
			"`furrow epic --help` tells `repos:` from `slot repos:`. `deps:` lists the epics\n" +
			"that this one waits on, and `blocks:` the ones that wait on it.\n\n" +
			"The members are listed by stage. Those in `stage 0` wait on no unfinished dep,\n" +
			"those in `stage N` on one in stage N-1. The lane does not count, and the glyph\n" +
			"says what is actionable (`furrow ls --help`). Parked and done members come last,\n" +
			"with no stage (`stage` is null in --json).\n\n" +
			"A dep that is in no stage is named on the row, `← waits on <id> (outside this\n" +
			"epic)`, and counts as one stage. So a list that begins at stage 1 has nothing\n" +
			"that can start.\n\n" +
			"`⏳ waiting until <date> (<task>)`: nothing left in the epic can start before\n" +
			"then, and the epic is not stuck. Every member left is parked, has a start date\n" +
			"ahead, or waits on such a task. The date is the earliest start ahead, or due of\n" +
			"a parked member. To hold an epic until a day, give its first task the start date\n" +
			"and make the others wait on it. A date does not count in a lane that ignores it\n" +
			"([start].ignore_lanes, [due].ignore_lanes).\n\n" +
			"`successor:` is what the close will propose (`furrow epic done --help`).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			d, err := a.EpicShow(args[0])
			if err != nil {
				return err
			}
			return emitEpicDetail(a, d, read)
		},
	}
	addBodyReadFlags(cmd, &read)
	return cmd
}

// newEpicSearchCmd is `search` for epics, a command of its own rather than
// rows mixed into `search`: tasks and epics are different entities (revisit
// --epics' rule), search's -q and --archived mean nothing for an epic, its
// --lane names task lanes, and its -e filters an epic's members, not the epics
// this read returns.
func newEpicSearchCmd() *cobra.Command {
	var (
		f          filterFlags
		regex      bool
		allMatches bool
	)
	cmd := &cobra.Command{
		Use:   "search <term>",
		Short: "Full-text search over every epic's title, goal, meta and body",
		Long: "Search the text of every epic: its title, goal, meta and body.\n\n" +
			"  furrow epic search handover\n" +
			"  furrow epic search \"make curry\" --all-repos          # one phrase, every repo\n" +
			"  furrow epic search origin= --json                    # a meta key: key=value\n" +
			"  furrow epic search sync --lane active\n" +
			"  furrow epic search sync -e e-k3m9p --all-matches     # every match in one epic\n\n" +
			readScope + "\n\n" +
			readRows("epic search") + "\n\n" +
			"The term is a substring in any letter case, and closed epics are searched too. A\n" +
			"hit shows its first match: `matched_field` and `snippet`. `furrow search --help`\n" +
			"has --all-matches and --regex.\n\n" +
			"Stderr counts the hits in other repos, and the tasks that hold the term, which\n" +
			"`furrow search` lists. Under --lane or -e it does not count the tasks.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// epic ls's scope rule: the board scope and an explicit -r
			// collapse into the one repo filter.
			scope, repo, err := repoScope(cmd, a, f.repoValue())
			if err != nil {
				return err
			}
			if repo == "" {
				repo = scope
			}
			term := strings.Join(args, " ")
			o := app.EpicSearchOpts{Lane: joinOrFilter(f.lane), Label: joinOrFilter(f.label), Repo: repo, Epics: f.epics, AllMatches: allMatches}
			// One run answers the read and every note's count, so they load
			// each store once and read each body once (t-rc81). Resolving -r
			// before the run is a load of its own.
			run, err := a.NewSearchRun(term, regex)
			if err != nil {
				return err
			}
			var tasks *count
			if len(f.epics) == 0 && len(f.lane) == 0 { // they name the epics the reader asks about
				tasks = startEpicSearchTasks(run, o.Label)
				defer tasks.wait()
			}
			// One uncapped read; -n is a slice of it, so the cap note needs no
			// second search.
			matched, err := run.Epics(o)
			if err != nil {
				return severalEpicsMiss(a, f.epics, err)
			}
			hits := matched
			if f.limit > 0 && len(hits) > f.limit {
				hits = hits[:f.limit]
			}
			// epic ls's scope note, counting hidden hits.
			if repo != "" {
				if outside, noRepo, err := run.CountHiddenEpics(o); err == nil {
					line := sameFilters(cmd, "epic search", "lane", "label", "epic", "regex") + " --" + allReposFlag
					hintEpicsOutsideScope(searchLine(line, term), repo, outside, noRepo)
				}
			}
			hintCapped(len(hits), f.limit, "", func() (int, error) { return len(matched), nil })
			if tasks != nil {
				hintEpicSearchTasks(cmd, term, tasks)
			}
			return emitEpicSearch(hits, allMatches)
		},
	}
	addFilterFlags(cmd, &f,
		wantUsage("lane", usageEpicLane), // an epic lane, as on epic ls
		want("label"), want("repo"), want("limit"), want("epics"))
	cmd.Flags().BoolVar(&regex, "regex", false, usageRegex)
	cmd.Flags().BoolVar(&allMatches, "all-matches", false, usageAllMatches)
	hintDashText(cmd, 0, "a term starting with '-' needs a `--` separator: furrow epic search -- \"<term>\"")
	return cmd
}

// severalEpicsMiss is severalMiss for epic search's -e, which repeats: err, the
// miss of one of refs, says so when that ref is a comma list.
func severalEpicsMiss(a *app.App, refs []string, err error) error {
	miss := core.AsError(err)
	if miss == nil || miss.Kind != core.KindEpicNotFound {
		return err
	}
	for _, ref := range refs {
		vals := splitCSV([]string{ref})
		if len(vals) < 2 {
			continue
		}
		if _, rerr := a.ResolveEpic(ref); rerr == nil || rerr.Error() != err.Error() {
			continue // a title that holds a comma, or another ref's miss
		}
		worded := *miss
		worded.Msg += " — repeat -e to read several:"
		for _, v := range vals {
			worded.Msg += " -e " + core.ShellQuote(v)
		}
		return &worded
	}
	return err
}

func newEpicSetCmd() *cobra.Command {
	var (
		anchor         string
		clearAnchor    bool
		successor      string
		clearSuccessor bool
		splice         bool
		yes            bool
	)
	var (
		title     string
		goal      string
		clearGoal bool
		meta      []string
		rmMeta    []string
		addLabels []string
		rmLabels  []string
		addDeps   []string
		rmDeps    []string
	)
	cmd := &cobra.Command{
		Use:   "set <epic>",
		Short: "Edit an epic's title, goal, meta, labels, deps, successor, anchor",
		Long: "Edit an epic: its title, goal, meta, labels, deps, successor or anchor day.\n\n" +
			"  furrow epic set e-k3m9p --title \"make curry\" --goal \"it is on the table\"\n" +
			"  furrow epic set e-k3m9p --add-dep e-a1b2c,e-d4e5f     # opens after both close\n" +
			"  furrow epic set e-k3m9p --successor e-a1b2c           # that one opens next\n" +
			"  furrow epic set e-k3m9p --successor e-x7y8z --splice  # one between those two\n" +
			"  furrow epic set e-v0zdq --anchor 2026-11-28           # another day: a preview\n" +
			"  furrow epic set e-v0zdq --anchor 2026-11-28 --yes     # moves the dates too\n\n" +
			"The edits of one command are one write: a refusal changes nothing. An epic that\n" +
			"has the values already reads `unchanged <id>`. `furrow epic move` changes the\n" +
			"lane.\n\n" +
			"Title: the first heading of the body follows while it still reads the old title.\n" +
			"Any other heading stays as it is (`furrow edit <epic>` changes it).\n\n" +
			"Meta: the same as a task's (`furrow set --help`).\n\n" +
			"Deps: this epic is to open after the ones it waits on. A dep is advice: opening\n" +
			"the epic too early prints a note and is not refused. `furrow brief` and `furrow\n" +
			"revisit --epics` report epic-dep-done once every dep is closed. The deps of\n" +
			"tasks are not checked against it.\n\n" +
			"Successor: the epic to open after this one closes, one per epic, so A→B→C is a\n" +
			"queue. It is a plan: `furrow epic done` proposes it, and opens it only when\n" +
			"--activate names it. Refused are a closed epic, a loop, an epic that this one\n" +
			"waits on, and any successor of an epic in the standing lane, which never closes.\n" +
			"A dep that would make an epic wait on its own successor is refused too.\n\n" +
			"--splice: when this epic has a successor S already, the epic you name takes S as\n" +
			"its own successor. It is refused when that epic has another one. The second edit\n" +
			"is `spliced` in --json.\n\n" +
			"Anchor: the epic's own day, such as an event or a deadline. The tasks that\n" +
			"follow it (`furrow set --follows <epic>`) keep their distance from it:\n" +
			"- the first --anchor moves no date.\n" +
			"- another day moves the start and the due of every open follower by as many\n" +
			"  days, and the time of day stays. Done tasks keep their dates.\n" +
			"- such a move is a preview until --yes, with the other edits of the command.\n" +
			"- one follower that has no date, or that repeats, refuses the whole move\n" +
			"  (details.undated, details.repeating).\n" +
			"- --clear-anchor drops the day, and names the tasks that still follow it.\n\n" +
			"--json is one {before, after, changed} object. --anchor and --clear-anchor add\n" +
			"`anchor_move`: {epic, from, to, days, moves, kept, followers}. A row of `moves`\n" +
			"is {id, title, lane, start_move, due_move}, the last two {from, to} or null. A\n" +
			"preview is {dry_run: true, anchor_move}, with `pending_flags` when other edits\n" +
			"wait for --yes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			m, err := parseMetaPairs(meta)
			if err != nil {
				return err
			}
			yesGiven := cmd.Flags().Changed("yes")
			if yesGiven && !cmd.Flags().Changed("anchor") {
				return core.Validationf(args[0], "--yes confirms the follower dates an --anchor move shifts; without --anchor there is nothing to preview")
			}
			o := app.EpicSetOpts{
				SetMeta: m, RmMeta: rmMeta,
				AddLabels: addLabels, RmLabels: rmLabels,
				AddDeps: addDeps, RmDeps: rmDeps,
				ClearGoal: clearGoal, ClearAnchor: clearAnchor, ClearSuccessor: clearSuccessor,
				Splice: splice,
			}
			if cmd.Flags().Changed("anchor") {
				o.Anchor = &anchor
			}
			if cmd.Flags().Changed("successor") {
				o.Successor = &successor
			}
			if cmd.Flags().Changed("title") {
				o.Title = &title
			}
			if cmd.Flags().Changed("goal") {
				o.Goal = &goal
			}
			// A move is a write to every follower, so it previews like a `set -q`
			// selection until --yes: the plan is computed the way the write
			// computes it (PlanAnchor), and a plan that moves nothing — a first
			// set, the same day — needs no confirmation.
			if o.Anchor != nil && !yes {
				plan, err := a.PlanAnchor(args[0], anchor)
				if err != nil {
					return err
				}
				if len(plan.Moves) > 0 {
					// The other edits on the line ride the same --yes; a preview
					// that showed only the move hid them (t-r6vt).
					var pending []string
					for _, f := range []string{"title", "goal", "clear-goal", "successor", "splice", "clear-successor", "add-label", "rm-label", "add-dep", "rm-dep", "meta", "rm-meta"} {
						if cmd.Flags().Changed(f) {
							pending = append(pending, f)
						}
					}
					emitAnchorPreview(a, plan, pending)
					return nil
				}
				if yesGiven {
					return core.Validationf(args[0], "--yes=false asks for a preview, and this --anchor has none: it re-dates no task, so it is written at once — drop --yes to write")
				}
			}
			before, after, plan, spliced, err := a.EpicSetSpliced(args[0], o)
			if err != nil {
				return err
			}
			var extra map[string]any
			if plan != nil {
				extra = map[string]any{"anchor_move": plan}
			}
			if spliced != nil {
				extra = mergeExtra(extra, map[string]any{"spliced": epicMutationEnvelope(spliced.Before, spliced.After, nil)})
			}
			if err := emitEpicMutationResult(a, before, after, extra); err != nil {
				return err
			}
			if spliced != nil && !jsonMode() {
				fmt.Fprintf(out, "spliced: %s %q → then %s\n", spliced.After.ID, spliced.After.Title, spliced.After.Successor)
			}
			if plan != nil {
				printAnchorReport(a, plan)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "rename the epic")
	cmd.Flags().StringVar(&goal, "goal", "", "set the closing condition, in one line")
	cmd.Flags().BoolVar(&clearGoal, "clear-goal", false, "remove the closing condition")
	cmd.Flags().StringArrayVar(&meta, "meta", nil, metaFlagUsage)
	cmd.Flags().StringArrayVar(&rmMeta, "rm-meta", nil, rmMetaFlagUsage)
	cmd.Flags().StringSliceVar(&addLabels, "add-label", nil, "add a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&rmLabels, "rm-label", nil, "remove a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&addDeps, "add-dep", nil, "wait on this epic (repeatable; comma-separated, so give an id when its title has a comma or a quote)")
	cmd.Flags().StringSliceVar(&rmDeps, "rm-dep", nil, "stop waiting on this epic, by its id when the epic is gone (repeatable; comma-separated)")
	cmd.Flags().StringVar(&anchor, "anchor", "", "set or move the epic's own day (YYYY-MM-DD)")
	cmd.Flags().BoolVar(&clearAnchor, "clear-anchor", false, "drop the epic's day")
	cmd.Flags().StringVar(&successor, "successor", "", "declare the epic to open after this one closes")
	cmd.Flags().BoolVar(&clearSuccessor, "clear-successor", false, "drop the declared successor")
	cmd.Flags().BoolVar(&splice, "splice", false, "with --successor: hand this epic's present successor on to the named one (A→S becomes A→B→S)")
	addYesFlag(cmd, &yes)
	// Only an --anchor move previews here, so the shared usage line ("the
	// previewed write") left --yes reading as a confirmation for any edit.
	cmd.Flags().Lookup("yes").Usage = "apply a previewed --anchor move, the one edit that previews"
	cmd.MarkFlagsMutuallyExclusive("goal", "clear-goal")
	cmd.MarkFlagsMutuallyExclusive("anchor", "clear-anchor")
	cmd.MarkFlagsMutuallyExclusive("successor", "clear-successor")
	return cmd
}

// metaFlagUsage and rmMetaFlagUsage are the usage lines of --meta and
// --rm-meta, the same on every command that takes them: a task's and an
// epic's meta are one thing (TestASharedFlagNameHasOneMeaning).
const (
	metaFlagUsage   = "set one of the board's own items, key=value: a key config.toml defines in [meta.<key>], a value of its type, JSON for any but a string (repeatable)"
	rmMetaFlagUsage = "remove one of the board's own items by its key, defined or not (repeatable)"
)

// parseMetaPairs turns repeated --meta k=v flags into a map. A pair with no "="
// is bad usage, never a key with an empty value: silently storing `--meta place`
// as place="" would look like it worked.
func parseMetaPairs(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	m := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			return nil, core.Validationf("", "--meta %q is not key=value", p)
		}
		if strings.TrimSpace(k) == "" {
			return nil, core.Validationf("", "--meta %q has an empty key", p)
		}
		m[k] = v
	}
	return m, nil
}
