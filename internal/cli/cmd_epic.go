package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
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
		Long: "An epic is a body of work: a first-class entity with a goal, the board's\n" +
			"own items in its meta (as a task has), and member tasks.\n\n" +
			"An ACTIVE epic is a declaration: \"this epic is changing these repos now\".\n" +
			"How many epics may declare that for one repo at the same time is the\n" +
			"board's [epic].max_active_per_repo (1 gives the repo to one epic alone; 0 =\n" +
			"no limit). `furrow next` scopes to the active epics, which is what keeps a\n" +
			"session from picking the cheapest task on the whole board every time. The\n" +
			"declaration locks nothing: the tasks of an epic that is not active are\n" +
			"added and updated like any other.\n\n" +
			"An epic's repos are written nowhere: every read computes them from its\n" +
			"tasks, and its --json carries both sets on each epic ([] when empty).\n" +
			"  repos       the repos the epic BELONGS to: those of all its tasks,\n" +
			"              whatever their lane. -r, the scope of `brief` and `revisit`,\n" +
			"              and the proposals of `epic done` read these.\n" +
			"  slot_repos  the repos the epic is USING, one slot in each: those of its\n" +
			"              tasks that are not done, shelved ([epic].ignore_task_lanes)\n" +
			"              or dropped ([epic].dropped_task_lanes). `next` scopes by\n" +
			"              these, and a plain `add` files under the one active epic\n" +
			"              that has the checkout's repo among them. A repo leaves the\n" +
			"              set as the work in it ends.\n" +
			"A slot is an active epic's place in the limit of active epics per repo\n" +
			"([epic].max_active_per_repo). Only an epic in the active lane holds one: on\n" +
			"any other, slot_repos names the slots it would take once opened.\n" +
			"An epic with no task has neither: no repo-scoped read lists it\n" +
			"(--all-repos does), and it enters the active lane without a slot.\n" +
			"`furrow lint` warns epic-empty while one is open and not standing.\n" +
			"Archived tasks count, in `repos` and in the progress, once an open\n" +
			"epic that is or was active (and is not standing) has no other task left,\n" +
			"the dropped ones aside: it is all done, and stays its repos' to close.\n\n" +
			"An epic reference, as an argument here or in a flag of any command (-e,\n" +
			"--follows, --activate, …), is an epic's id, else a unique id prefix, else a\n" +
			"unique title substring, in any letter case. A task's id is never one, also\n" +
			"when a title quotes it: a ref of that shape ([ids].prefix) is not matched\n" +
			"against the titles. What names no epic, or several, is exit 2 with\n" +
			"candidates (epic-not-found, epic-ambiguous).\n\n" +
			"An epic's state is its LANE, one of the board's [epic.lanes] (`furrow\n" +
			"board` prints them; `lane` in --json). furrow reads a lane by its role,\n" +
			"never by its name: the active lane is the epics being worked, the standing\n" +
			"lane the permanent ones, a closed lane the finished and the dropped ones.\n" +
			"`epic add` puts an epic in the lane new epics enter or the one --lane\n" +
			"names, `epic move` moves it to any lane, and `epic done` moves it to the\n" +
			"done lane. The help's examples use the recommended names (active, someday,\n" +
			"standing, achieved, dropped); a board may have others. An epic in a lane\n" +
			"the config does not name reads as open, in no role. While [epic.lanes] has\n" +
			"a mistake (`furrow lint --code config-clamp` says which), each of these\n" +
			"writes is refused (validation, exit 2): the lanes in force are then\n" +
			"furrow's defaults, and one written into an epic would outlast the fix.\n\n" +
			"furrow never opens an epic on its own: `epic done` takes the epic out of\n" +
			"the active lane and activates nothing unless --activate names an epic, and\n" +
			"`furrow lint` warns (epic-no-active) while a repo has work to do and no\n" +
			"active epic is using it. It does\n" +
			"PROPOSE — `epic done` names the successor the epic DECLARED\n" +
			"(`epic set --successor`, the plan written ahead), and for what no\n" +
			"declaration covers, done/move name the previous active epic in the\n" +
			"same repo (computed from each epic's `activated`, the instant it was last\n" +
			"activated; `unknown` when no epic there has one) — but activating it\n" +
			"stays your call.",
		// `furrow epic` alone prints help; an unknown subcommand is exit 2 with
		// the known names in candidates, the root's and `config`'s contract.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return unknownSubcommandErr(cmd, args[0])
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
		Long: "Create an epic. It is never active on creation: opening one is a separate,\n" +
			"deliberate act, so `epic add` can never silently change what `next` hands\n" +
			"out.\n\n" +
			"It starts in the lane new epics enter (`furrow board` prints it). --lane\n" +
			"names another that is neither the active lane nor a closed one (a shortlist,\n" +
			"the standing lane); those two take it with `epic move`, once it exists.\n\n" +
			"It names no repo: an epic's repos are those of its tasks (`furrow epic\n" +
			"--help`), so until it has a task no list narrowed to a repo shows it, a\n" +
			"scoped checkout's bare `epic ls` included. stderr says so there.\n\n" +
			"--goal is the closing condition in one line, and is OPTIONAL: an epic whose\n" +
			"title already says it (\"make curry\") gains nothing from restating it, so\n" +
			"furrow neither requires a goal nor lints its absence.\n\n" +
			"--meta key=value writes one of the board's own items: a key config.toml\n" +
			"defines in a [meta.<key>] table, a value of its type (`furrow set --help`).\n" +
			"furrow reads nothing else into it. Read it back with `epic show --json | jq`.\n\n" +
			"--anchor YYYY-MM-DD is the epic's own calendar day — the event, the\n" +
			"release, the deadline its members' dates count back from. Tasks whose\n" +
			"dates follow it are marked with `set --follows <this epic>`; when the day\n" +
			"moves (`epic set --anchor <new day>`) every follower's start and due move\n" +
			"with it. See `furrow epic set --help`.\n\n" +
			"`epic add` only CREATES an epic. A task joins one with `furrow set <task>\n" +
			"-e <epic>` (or `add -e` at creation); an `epic add <epic> <task>` is exit 2\n" +
			"naming that call in candidates when both resolve on the board.",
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
	cmd.Flags().StringVar(&anchor, "anchor", "", "the epic's calendar day (YYYY-MM-DD) that its followers' dates are derived from")
	cmd.Flags().StringVar(&lane, "lane", "", "the lane it starts in, neither the active lane nor a closed one (default: the lane new epics enter)")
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
func hintEpicsOutsideScope(read, repo string, outside, noRepo int) {
	if outside > 0 {
		fmt.Fprintf(errOut, "note: %d epic(s) outside %s hidden — %s --all-repos\n", outside, repo, read)
	}
	if noRepo > 0 {
		fmt.Fprintf(errOut, "note: %d epic(s) with no repo hidden, none of their tasks naming one — %s --all-repos\n", noRepo, read)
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
		Long: "List the epics lane by lane, in the order of the board's [epic.lanes].order\n" +
			"(`furrow board` prints it), and by id inside a lane. An epic in a lane the\n" +
			"config does not name comes last. Each row ends its title with the epic's\n" +
			"[lane], and ▶ marks the epics in the active lane.\n\n" +
			"The closed lanes are left out: --all adds them, and without it stderr counts\n" +
			"the closed epics the default hid. --lane keeps only the lanes it names, a\n" +
			"closed one too, with or without --all; a lane the board does not have is\n" +
			"exit 2 (unknown-lane) with the board's lanes in candidates.\n\n" +
			"The board's repo scope applies exactly as on the task reads: inside a scoped\n" +
			"checkout a bare `epic ls` lists this repo's epics (the population `furrow\n" +
			"brief`'s epic header draws from), an explicit -r overrides it, and\n" +
			"--all-repos reads the whole board — with a stderr note whenever the scope hid\n" +
			"epics. A repo's epics are those with a task in it, done or not: `repos` in\n" +
			"--json, where `slot_repos` is the repos of the unfinished tasks alone\n" +
			"(`furrow epic --help`). So an epic with no task shows under --all-repos\n" +
			"alone, and a note of its own counts those. -l is the task reads' tag filter\n" +
			"(comma = OR, repeatable unions).",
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
					hintEpicsOutsideScope("furrow epic ls", repo, len(board)-len(matched)-noRepo, noRepo)
				}
			}
			// And what the open-only default hid, as `ls` does (t-vzd3): the
			// closed epics --all adds to this read.
			if closed > 0 {
				fmt.Fprintf(errOut, "note: %d closed epic(s) hidden — furrow epic ls --all\n", closed)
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
		Short: "Show one epic: goal, meta, progress, member tasks by dep stage, and its body",
		Long: "Show one epic: goal, meta, progress, member tasks by dep stage, and its body.\n\n" +
			"--no-body omits the body (`body` under --json) — the lean metadata read,\n" +
			"the same switch `furrow show <epic-id> --no-body` honors. --outline prints\n" +
			"the body's headings with the size of each section, and --section <heading>\n" +
			"prints one section, both without the metadata: `furrow show --help`.\n\n" +
			"`repos:` is every repo the epic belongs to and `slot repos:` the ones it is\n" +
			"using, both computed from its tasks (`furrow epic --help`). The second line\n" +
			"is printed only when it differs from the first.\n\n" +
			"`progress:` is <done>/<members>. A member in one of the board's\n" +
			"[epic].dropped_task_lanes is in neither number; the list still shows it.\n\n" +
			"The members are listed by dep STAGE: `stage 0` holds the members with no\n" +
			"unfinished dep (what can start now), `stage N` the ones whose latest\n" +
			"unfinished dep is in stage N-1. A stage is counted from the deps alone,\n" +
			"never from the lane: a backlog member with no unfinished dep is in stage 0,\n" +
			"and the row's glyph still says whether it is actionable (`furrow ls --help`\n" +
			"has the glyphs). Done and parked members have no stage. They come after\n" +
			"the stages: the parked ones under their lane, then the done ones as one\n" +
			"line, their number and the `furrow ls` that lists them.\n\n" +
			"An unfinished dep the stages do not show counts as ONE stage, however long\n" +
			"its own chain is, and the row names it: a task outside the epic (`← waits\n" +
			"on <id> (outside this epic)`), a parked member (`<id> (<lane>)`) or an id\n" +
			"the board does not hold (`<id> (missing)`). So the list can begin at\n" +
			"stage 1: nothing in the epic can start yet.\n\n" +
			"Under --json `tasks` keeps the canonical order and each row carries `stage`\n" +
			"(an integer; null for a done or parked member). When the deps among the\n" +
			"staged members form a cycle there are no stages: the rows are listed flat,\n" +
			"`stage` is null on every row, and a note on stderr (under --json too) says\n" +
			"so; `furrow lint --code dep-cycle` names the cycle.\n\n" +
			"The epic's own dep edges are read both ways: `deps:` lists the epics this\n" +
			"epic waits on and `blocks:` the epics that wait on it, each with its state\n" +
			"(`open`, `closed`, or `missing` for a dep the board does not hold); a line\n" +
			"is absent when it would be empty. Under --json `deps` and `blocks` are\n" +
			"always arrays of epic ids, `open_deps` is the deps still open, and\n" +
			"`deps_resolved` carries each dep as `{id, title, state}`. `furrow epic set\n" +
			"--add-dep/--rm-dep` writes them. --json has every key of an `epic ls` row.\n\n" +
			"An epic is WAITING when nothing left in it can start before a date still\n" +
			"ahead: it prints `⏳ waiting until <date> (<task>)` for the earliest such date\n" +
			"(`waiting: {until, task}` in --json, null when it is not), and it is not\n" +
			"stuck while it waits (`furrow revisit --help` has the stuck rule). Every\n" +
			"unfinished member has to be parked, or held by its own start date, or\n" +
			"waiting through its deps on a task that is one of the two, in this epic or\n" +
			"another. The dates are those tasks' starts and the parked ones' dues, in\n" +
			"lanes that read them ([start].ignore_lanes, [due].ignore_lanes). So to hold\n" +
			"an epic until a day, give its first task the start and make the others wait\n" +
			"on it (`furrow set <id> --add-dep <first>`).",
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
		Long: "Search every epic's text — its title, its goal, each meta entry as one\n" +
			"key=value line (in key order), then its Markdown body — for a\n" +
			"case-insensitive substring, in `epic ls --all` order. Closed epics are\n" +
			"read too: an epic is never archived. Tasks are searched by `furrow\n" +
			"search`. Each hit reports the first field that matched (title, goal, meta\n" +
			"or body) and a one-line snippet: a title, goal or meta line whole, a body\n" +
			"as an excerpt with the term in context; --json/--ndjson emit the\n" +
			"`epic ls --json` row plus matched_field and snippet. Without\n" +
			"--all-matches, a title, goal or meta hit never reads the body. Several\n" +
			"words are one literal phrase. An empty result is healthy (exit 0), not a\n" +
			"miss.\n\n" +
			"--all-matches lists each hit's matches, as on `furrow search`: the title,\n" +
			"the goal and each meta line that holds the term, then each body line a\n" +
			"match starts on, under the Markdown heading path in force there. A match\n" +
			"on the body's own title heading is left out when the heading reads\n" +
			"`# <title>` and the title holds the term (`furrow search --help` has the\n" +
			"rule). --json/--ndjson add the matches array. -n still counts epics.\n\n" +
			"--regex reads the term as an RE2 pattern over the same fields, as on\n" +
			"`furrow search`: case-insensitive unless the pattern clears it with (?-i),\n" +
			"`.` stops at a newline, and a pattern that matches the empty string is\n" +
			"exit 2, as an empty term is. `|` is an OR: `handover|hand-off` finds both\n" +
			"spellings in one read.\n\n" +
			"Labels and repos are not searched: -l and -r filter on them, and the\n" +
			"board's repo scope applies as on `epic ls` — a bare `epic search` reads\n" +
			"this repo's epics, --all-repos reads the whole board, and a stderr note\n" +
			"counts the hits the scope hid. -e reads only the epic it names, resolved as\n" +
			"`epic show` resolves one; repeat it to read several. --lane reads only the\n" +
			"epics in the epic lanes it names, as on `epic ls`.\n\n" +
			"A second note counts the tasks that also hold the term, over the whole\n" +
			"hot board under -l alone (`furrow search ... --all-repos`). -e and --lane,\n" +
			"which name the epics the reader asks about, leave it out. Neither `search`\n" +
			"nor `epic search` reads an asset (a file `furrow attach` copied into\n" +
			".furrow/bodies/assets/), even a text file, and no note counts one.",
		Example: "  furrow epic search handover\n" +
			"  furrow epic search --regex 'handover|hand-off' --all-repos   # both spellings, whole board\n" +
			"  furrow epic search origin= --json                             # a meta key, as key=value\n" +
			"  furrow epic search handover --all-matches                     # each hit's matches, under their headings\n" +
			"  furrow epic search sync -e e-k3m9p                            # only that epic\n" +
			"  furrow epic search sync --lane active                         # only the epics being worked",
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
			o := app.EpicSearchOpts{Lane: joinOrFilter(f.lane), Label: joinOrFilter(f.label), Repo: repo, Epics: f.epics, AllMatches: allMatches}
			// One run answers the read and every note's count, so they load
			// each store once and read each body once (t-rc81). Resolving -r
			// before the run is a load of its own.
			run, err := a.NewSearchRun(strings.Join(args, " "), regex)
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
					hintEpicsOutsideScope("furrow epic search ...", repo, outside, noRepo)
				}
			}
			hintCapped(len(hits), f.limit, "", func() (int, error) { return len(matched), nil })
			if tasks != nil {
				hintEpicSearchTasks(tasks)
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
		Short: "Edit an epic's title, goal, meta, labels, deps, anchor day or successor",
		Long: "Edit an epic's metadata. Its lane is `furrow epic move`'s.\n\n" +
			"--title renames the epic, and the body's leading `# ` heading follows\n" +
			"while it still reads the old title (the line `epic add` seeds). Any other\n" +
			"heading is left alone — hand-written, or a title an older rename left\n" +
			"behind; furrow cannot tell them apart, so fix a stale one in the body\n" +
			"(`furrow edit <epic>`) — as is a body with no leading heading. A task's\n" +
			"`set --title` differs: it rewrites the heading whatever it says.\n\n" +
			"--goal sets the closing condition, kept on one line (a newline becomes a\n" +
			"space), and --clear-goal removes it. --meta and --rm-meta are a task's\n" +
			"(`furrow set --help`): a key config.toml defines, a value of its type, and a\n" +
			"key in both ends with the new value.\n\n" +
			"--add-dep <epic> makes the epic wait on another: \"open this epic after that\n" +
			"one closes\". --rm-dep drops the edge. Both take several, comma-separated or\n" +
			"repeated, so an epic with a comma or a quote in its title is named by id. The\n" +
			"write is all-or-nothing, and each value resolves like any epic reference\n" +
			"(`furrow epic --help` says in what order; --rm-dep also takes\n" +
			"a dangling edge's literal id). An added dep must not be the epic itself,\n" +
			"close a cycle, or leave an open epic, this one or any other, waiting on the\n" +
			"epic it declares to open after it; one already held, and a removed one not\n" +
			"held, are no-ops. The edge is INFORMATION, not\n" +
			"enforcement — deliberately weaker than a task dep: opening the epic warns\n" +
			"about a still-open dep and proceeds, a dep on a closed epic is simply\n" +
			"satisfied, and `furrow brief`/`sync` raise epic-dep-done when every epic\n" +
			"this one waited on is closed — its turn to open. Parallel branches need\n" +
			"no feature: two epics sharing a dep are two branches. Task deps are never\n" +
			"checked against it: a task edge may run either way across epics (an epic's\n" +
			"dep says when the epic opens, not what its members may wait on), and\n" +
			"`furrow lint` has no finding for the crossing. `furrow epic show` reads\n" +
			"the edges both ways (`deps` and `blocks`); lint backstops the graph:\n" +
			"epic-dep-cycle and epic-dep-missing (errors), epic-dep-open (warn: an\n" +
			"active epic still waiting on an open dep).\n\n" +
			"--anchor YYYY-MM-DD sets or MOVES the epic's calendar day — the one date\n" +
			"its derived dates count back from (an event, a release, a deadline).\n" +
			"Tasks whose dates follow it carry `follows: <this epic>` (`furrow set\n" +
			"--follows <epic>`; `-q follows:<epic>` lists them, `-q has:due no:follows`\n" +
			"and `-q has:start no:follows` the dates the other side or the calendar\n" +
			"fixed). A FIRST set moves nothing: the dates the followers already carry\n" +
			"are their distances from the day being declared. A later set that changes\n" +
			"the day is the reschedule: every open follower's start and due, whichever\n" +
			"it carries, shift by the calendar-day delta (--due-shift's rule, so a\n" +
			"13:20 stays 13:20 across a DST boundary; a start that boundary would leave\n" +
			"after its due takes the due's instant), a done follower keeps its dates\n" +
			"(history) and is listed as kept, and the write is all-or-nothing — a\n" +
			"follower with neither date or with a repeat rule refuses the whole move,\n" +
			"every such id in details.undated / details.repeating (lint names them\n" +
			"first: anchor-undated, anchor-on-repeat). A move PREVIEWS until --yes, one\n" +
			"row per follower with its dates before and after ({dry_run: true,\n" +
			"anchor_move: {epic, from, to, days, moves, kept}} in JSON, each of `moves`\n" +
			"{id, title, lane, start_move, due_move}, the last two {from, to} or null\n" +
			"where the task has no such date); with --yes, or when nothing moves, the\n" +
			"write lands and the envelope carries the same object under `anchor_move`.\n" +
			"The same day again is a no-op. --clear-anchor drops the day; followers keep\n" +
			"their pointer, are named in the envelope's anchor_move.followers and warned by lint\n" +
			"(anchor-unset) until they are re-pointed or cleared (`furrow set -q\n" +
			"'follows:<epic>' --all-repos --clear-follows --yes`). The derivation itself is\n" +
			"never stored: a start or a due stays one absolute instant, and `show`\n" +
			"prints a follower's D-N against the epic's day.\n\n" +
			"--successor <epic> declares the epic to open AFTER this one closes — the\n" +
			"plan written ahead, where --add-dep is the wait: a dep sits on the epic\n" +
			"that waits (B opens after A closes is B's edge, and B may hold many), a\n" +
			"successor sits on the epic that closes (after A, open B is A's\n" +
			"declaration, one per epic), and a chain A→B→C is a queue. It is stored as\n" +
			"the id (`successor` in the shard and in --json) and resolved like every\n" +
			"epic reference. Nothing is opened by it: `epic done` PROPOSES the\n" +
			"declared epic, walking past one that already closed along its own chain,\n" +
			"and says why when it cannot simply be activated (already active, its\n" +
			"slot held, its members all done); `furrow brief` names it while\n" +
			"nothing is active (under a repo scope, once it has a task of that repo),\n" +
			"and `epic show` gives the same answer ahead of the close — all three\n" +
			"as one object, `successor_resolved` (`furrow epic done --help`).\n" +
			"Refused (exit 2): the epic itself, a closed target (reopen it or\n" +
			"name another), a loop through the chain, a target this epic already waits\n" +
			"on (and --add-dep refuses the reverse: waiting on the declared successor),\n" +
			"and a declaration on an epic in the standing lane, which never closes and\n" +
			"so has no \"after\" (`epic move` refuses the reverse). Allowed on purpose:\n" +
			"an active target (resolved at the\n" +
			"close), several epics declaring the same successor (the first to close\n" +
			"proposes it; a real join is B's --add-dep A1,A2), and a standing target\n" +
			"(a permanent epic can be what opens next). --clear-successor drops the plan.\n" +
			"--splice with --successor puts the named epic INTO the chain: when this\n" +
			"epic already declares a successor S, the same write declares S on the\n" +
			"named epic, so A→S becomes A→B→S and S is never left undeclared (the\n" +
			"second epic rides the envelope as `spliced`: {before, after, changed}).\n" +
			"An epic that declares nothing takes --splice as a plain --successor. It\n" +
			"refuses (exit 2) a named epic that already declares another successor —\n" +
			"replacing a plan is that epic's own --successor — and whatever a plain\n" +
			"declaration of S on the named epic would refuse.\n" +
			"`furrow lint` backstops what a merge lands on an OPEN declarer:\n" +
			"epic-successor-missing and epic-successor-dep (errors),\n" +
			"epic-successor-closed and epic-successor-standing (warns); a closed\n" +
			"declarer keeps the pointer as history. `epic rm` counts a declaration as\n" +
			"a reference.",
		Example: "  furrow epic add \"会場\" --anchor 2026-11-21             # the event day\n" +
			"  furrow set -q 'epic:e-v0zdq has:due' --follows e-v0zdq --yes  # mark the dues that follow it\n" +
			"  furrow epic set e-v0zdq --anchor 2026-11-28              # the day moved: preview every follower's old → new dates\n" +
			"  furrow epic set e-v0zdq --anchor 2026-11-28 --yes        # apply, one write\n" +
			"  furrow epic set e-v0zdq --clear-anchor                   # drop the day (followers keep their pointer, disclosed)\n" +
			"  furrow epic set e-k3m9p --add-dep e-a1b2c,e-d4e5f        # open after both close, one write\n" +
			"  furrow epic set e-k3m9p --rm-dep e-a1b2c\n" +
			"  furrow epic set e-k3m9p --successor e-a1b2c             # after this epic closes, propose that one\n" +
			"  furrow epic set e-k3m9p --successor e-x7y8z --splice    # put an epic between this one and its successor, one write\n" +
			"  furrow epic set e-k3m9p --clear-successor               # drop the plan",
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
	cmd.Flags().StringVar(&title, "title", "", "rename the epic (the body's leading heading follows while it still reads the old title)")
	cmd.Flags().StringVar(&goal, "goal", "", "set the closing condition, in one line")
	cmd.Flags().BoolVar(&clearGoal, "clear-goal", false, "remove the closing condition")
	cmd.Flags().StringArrayVar(&meta, "meta", nil, metaFlagUsage)
	cmd.Flags().StringArrayVar(&rmMeta, "rm-meta", nil, rmMetaFlagUsage)
	cmd.Flags().StringSliceVar(&addLabels, "add-label", nil, "add a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&rmLabels, "rm-label", nil, "remove a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&addDeps, "add-dep", nil, "wait on this epic: open after it closes (an epic reference, by id when the title holds a comma or a quote; repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&rmDeps, "rm-dep", nil, "stop waiting on this epic (as --add-dep, or a stored edge's literal id; repeatable; comma-separated)")
	cmd.Flags().StringVar(&anchor, "anchor", "", "set or move the epic's calendar day (YYYY-MM-DD); a move shifts every follower's start and due by the day delta, previewed until --yes")
	cmd.Flags().BoolVar(&clearAnchor, "clear-anchor", false, "drop the epic's day (followers keep their pointer and are disclosed)")
	cmd.Flags().StringVar(&successor, "successor", "", "declare the epic to open after this one closes (an epic reference; epic done proposes it, and opens it only when --activate names it)")
	cmd.Flags().BoolVar(&clearSuccessor, "clear-successor", false, "drop the declared successor")
	cmd.Flags().BoolVar(&splice, "splice", false, "with --successor: also declare this epic's current successor on the named epic, in the same write (A→S becomes A→B→S)")
	addYesFlag(cmd, &yes)
	// Only an --anchor move previews here, so the shared usage line ("the
	// previewed write") left --yes reading as a confirmation for any edit.
	cmd.Flags().Lookup("yes").Usage = "apply a previewed --anchor move (only for an --anchor move: no other edit previews, and --yes without --anchor is refused)"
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
