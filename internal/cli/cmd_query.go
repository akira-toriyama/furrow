package cli

import (
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// readScope is what every read's Long says of its scope, in one wording.
const readScope = "The board's repo scope applies: a read covers this checkout's repo, -r another,\n" +
	"--all-repos the whole board. Filters AND."

// readRows is what the Long of a read that lists rows says of its output; read
// is its name in `furrow schema`.
func readRows(read string) string {
	return "--json is an array, --ndjson one row per line; `furrow schema " + read + "`\n" +
		"has the keys. An empty list is exit 0."
}

func newLsCmd() *cobra.Command {
	var (
		f        filterFlags
		all      bool
		sortBy   string
		reverse  bool
		tree     bool
		queryStr []string
	)
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List tasks (open ones by default), or group them by epic (--tree)",
		Long: "List tasks: the open ones in the repo scope, in lane->priority->id order.\n" +
			"\n" +
			"  furrow ls                                   # this repo's open tasks\n" +
			"  furrow ls --lane ready,in-progress --json   # a comma is OR\n" +
			"  furrow ls -q 'is:actionable value:>=4'      # a typed query (below)\n" +
			"  furrow ls --lane ready -q is:blocked        # the ready rows that are stuck\n" +
			"  furrow ls --sort due --reverse -n5          # the five due soonest\n" +
			"  furrow ls --lane done --sort closed -n5     # the five most recently closed\n" +
			"  furrow ls -e travel --all                   # an epic's tasks, closed ones too\n" +
			"  furrow ls -q is:draft --all-repos           # the tasks with no repo\n" +
			"  furrow ls --tree                            # grouped by epic\n" +
			"\n" +
			readScope + "\n" +
			"Stderr counts the rows that the scope or the open-only default hid. With no\n" +
			"such note, the listing is all that the board holds under your filters.\n" +
			"\n" +
			readRows("ls") + "\n" +
			"\n" +
			"Open and closed: a task is closed exactly while it sits in the done lane. The\n" +
			"open tasks of every lane are listed, the parked lanes included, and --all adds\n" +
			"the closed tasks. A read that names closed tasks lists them without --all: the\n" +
			"done lane in --lane or lane:, is:closed, is:open, closed:, has:closed,\n" +
			"no:closed, id: and --archived.\n" +
			"\n" +
			"Rows: ★ is actionable (in a lane `furrow next` reads, every dep done, no start\n" +
			"date ahead), ✓ done, ~ parked (another terminal lane), · any other. `furrow\n" +
			"next` lists fewer, because it keeps to the active epics. `repeats` marks a task\n" +
			"whose close creates the next one. --json adds `actionable` and `blocked_by`,\n" +
			"the ids of the deps that are not done.\n" +
			"\n" +
			"Order: --sort puts the newest or highest first, --reverse the oldest or lowest,\n" +
			"and a row without the field comes last either way. --sort only orders:\n" +
			"`--sort closed` on its own still lists the open tasks.\n" +
			"\n" +
			"--tree groups the rows by epic, in `epic ls` order, the tasks with no epic\n" +
			"last. An epic with no matching task has no group unless -e names it, and -n\n" +
			"caps the groups. A header's progress counts the whole epic, not the rows, and\n" +
			"leaves out the members in [epic].dropped_task_lanes. `furrow revisit --help`\n" +
			"says when an epic is stuck. In --json a group is an `epic ls` row plus `tasks`;\n" +
			"the `id` of the group with no epic is null.\n" +
			"\n" +
			"The query (-q): a space between terms is AND, a comma inside a value is OR, and\n" +
			"a leading `-` is NOT. There is no OR across fields and no grouping: pipe --json\n" +
			"to jq for those.\n" +
			"\n" +
			"  lane: label: repo: assignee-repo: id: title: body:\n" +
			"      label takes `*` as a wildcard (label:area/*), and repo a short name, as\n" +
			"      -r does. id is a prefix, title and body a substring, in any letter case.\n" +
			"  epic: follows:\n" +
			"      an epic's members, and the tasks whose dates follow its day. Name the\n" +
			"      epic as for -e.\n" +
			"  value: effort: priority: roi:\n" +
			"      a number, a comparison (>=4, <2) or a range (2..4, *..3). roi is value /\n" +
			"      effort. An unset estimate satisfies no comparison.\n" +
			"  created: updated: closed: start: due:\n" +
			"      YYYY-MM-DD, an RFC3339 instant or, in a comparison or a range, an offset\n" +
			"      from now in m (minutes), h, d or w (updated:>=-2w). A range includes both\n" +
			"      ends. A bare day is a UTC day, but the board's calendar day\n" +
			"      ([due].timezone) on start and due. A task without the date satisfies no\n" +
			"      comparison.\n" +
			"  depends-on: blocks: descendant-of: ancestor-of:\n" +
			"      the tasks that wait on <id>, the tasks <id> waits on, and the same two\n" +
			"      followed through every further dep.\n" +
			"  has:<field> no:<field>\n" +
			"      label, repo, assignee-repo, epic, value, effort, deps, refs, checklist,\n" +
			"      closed, body (the heading `furrow add` writes counts), start, due,\n" +
			"      repeat, follows.\n" +
			"  is:<state>\n" +
			"      open, closed, actionable (★), blocked (a dep is not done), draft (no\n" +
			"      repo), unfiled (no epic), delegated (the assignee repo is not one of its\n" +
			"      repos), overdue (in any lane), stale (no update in\n" +
			"      [revisit].stale_days), unlaned (in a lane [lanes].order does not list).\n" +
			"  a word, or \"a phrase\"\n" +
			"      a substring of the title, a checklist item, a ref or the body.\n" +
			"\n" +
			"Quote a value that holds a space, a comma, a colon or `..`, with \"…\" or '…';\n" +
			"there is no escape. A quoted title:, epic: or follows: matches the whole title\n" +
			"or id.\n" +
			"\n" +
			"A query furrow cannot read is exit 2 (the query-… kinds), never an empty list,\n" +
			"and so is a value that names no lane, repo, epic or task, and a qualifier\n" +
			"without its colon (lane=ready, value>=3). A label: or an id: that matches\n" +
			"nothing is an empty list.\n" +
			"\n" +
			"--archived lists the archive INSTEAD of the board. A graph term reads the deps\n" +
			"of the store that is read, so a chain ends at a dep in the other store. An id\n" +
			"that this store cannot answer for is exit 2, and the message gives the read\n" +
			"that can. `furrow ls --archived -q 'depends-on:<id>'` lists the archived tasks\n" +
			"that wait on a task of the board.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				// A bare `ls <epic>` read as an unknown subcommand, naming
				// neither spelling that takes an epic.
				return core.Validationf("", "`ls` takes no argument, and an epic is named with -e: `ls -e %s` lists its members, `ls --tree -e %s` prints its group", args[0], args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if reverse && sortBy == "" {
				return core.Validationf("", "--reverse flips the order --sort gives, and there is no --sort; name the field: `%s`", lsWithSort())
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			// One load of the board answers the rows, the -r and -e they are
			// scoped by, and what the notes count.
			run := a.NewReadRun()
			o, err := scopedQueryIn(cmd, a, run, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Lane, o.Limit = joinOrFilter(f.lane), f.limit
			o.Sort, o.Reverse, o.Archived = sortBy, reverse, f.archived
			if o.Query, err = app.JoinQueries(queryStr); err != nil {
				return err
			}
			// Open only, unless the read asks for closed tasks: --all, or a
			// filter that names them.
			o.OpenOnly = !all && !a.NamesClosed(o)
			if tree {
				groups, err := run.Tree(o)
				if err != nil {
					return err
				}
				// The tree is still `ls`: the did-you-mean guard and the
				// hidden-row notes fire under the SAME conditions as the flat
				// listing — this branch used to early-return past both, so
				// `--tree -l <repo-name>` printed an empty tree at exit 0 where
				// the flat read was exit 2 with candidates.
				matched := 0
				for _, g := range groups {
					matched += len(g.Tasks)
				}
				if err := labelDidYouMean(cmd, run, o, matched); err != nil {
					return err
				}
				hintUnmatchedIDs(run, o)
				hintLsHidden(cmd, o, run.List)
				hintCapped(len(groups), f.limit, "groups", func() (int, error) {
					u := o
					u.Limit = 0
					all, err := run.Tree(u)
					return len(all), err
				})
				return emitTree(a, groups)
			}
			items, err := run.ListItems(o)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, run, o, len(items)); err != nil {
				return err
			}
			hintUnmatchedIDs(run, o)
			hintLsHidden(cmd, o, run.List)
			hintCapped(len(items), f.limit, "", func() (int, error) {
				u := o
				u.Limit = 0
				all, err := run.List(u)
				return len(all), err
			})
			// An empty listing is a valid result (exit 0), not a miss.
			return emitListItems(a, items)
		},
	}
	addFilterFlags(cmd, &f,
		want("lane"), want("label"), want("repo"),
		// -n interacts with --sort here (the top N OF THE SORTED SET), a real
		// behavioral difference the canonical line does not carry.
		wantUsage("limit", "max rows (0 = all; with --sort, the top N)"),
		want("epic"), want("archived"))
	cmd.Flags().BoolVar(&all, "all", false, "include closed tasks")
	cmd.Flags().StringVar(&sortBy, "sort", "", "order by updated|created|closed|start|due|value|effort, the newest or highest first")
	cmd.Flags().BoolVar(&reverse, "reverse", false, "reverse the order of --sort (exit 2 without it)")
	cmd.Flags().BoolVar(&tree, "tree", false, "group the rows by epic")
	addQueryFlag(cmd, &queryStr)
	return cmd
}

// lsWithSort is the running `ls --reverse` with the --sort it lacks, every
// other flag kept as it was typed: the line is pasted, and one without the
// --tree or --archived of the first run answers another question.
func lsWithSort() string {
	words := []string{"furrow"}
	for _, arg := range commandLine {
		if arg == "--reverse" || strings.HasPrefix(arg, "--reverse=") {
			words = append(words, "--sort", "updated")
		}
		words = append(words, core.ShellQuote(arg))
	}
	return strings.Join(words, " ")
}

// addQueryFlag registers the -q/--query typed-query flag — the ONE registrar
// for it, so no command can drift on what the query language is. The evaluator
// is equally shared (app.queryPred), so wiring a new command is exactly this
// call plus setting QueryOpts.Query.
func addQueryFlag(cmd *cobra.Command, p *[]string) {
	cmd.Flags().StringArrayVarP(p, "query", "q", nil,
		"typed query, e.g. 'label:bug value:>=4' (repeated -q ANDs the queries; the grammar: furrow ls --help)")
}

// parseDateBound parses a --since/--until value: a bare YYYY-MM-DD (interpreted
// UTC) or a full RFC3339 instant. For a bare date, endOfDay advances it to
// 23:59:59 — the last whole second of the day, since furrow stamps whole-second
// timestamps — so a bare --until includes the entire day.
func parseDateBound(s string, endOfDay bool) (time.Time, error) {
	if d, err := time.Parse("2006-01-02", s); err == nil {
		if endOfDay {
			return d.Add(24*time.Hour - time.Second), nil
		}
		return d, nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC(), nil
	}
	return time.Time{}, core.Validationf("", "invalid date %q (want YYYY-MM-DD or RFC3339)", s)
}

// joinOrFilter flattens a repeatable OR-filter flag (--lane, -l/--label)
// into the single comma-delimited string the app-layer filter parses: --lane by
// matchAnyLane/validateLaneFilter, -l by matchAnyLabel and the DidYouMeanRepo
// guard — each already splits on ",". Every spelling converges on the same
// OR-set: `--lane a,b`, `--lane a --lane b`, and `--lane a,b --lane c` all become "a,b" / "a,b,c".
// Before this both were plain string flags, so a repeated flag silently kept
// only the last value — the "silent last-wins" trap (--lane: t-1bwc, -l: t-k1sr).
// A comma-join keeps the downstream split as the one filter parser (whitespace
// trimming, empty-token dropping, and for -l the single-token DidYouMeanRepo
// guard) rather than duplicating it here; the flag stays a StringArray (not a
// StringSlice), so a comma inside one value is not double-split.
func joinOrFilter(vals []string) string {
	return strings.Join(vals, ",")
}

func newShowCmd() *cobra.Command {
	var backlinks bool
	var read bodyRead
	var f filterFlags
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show one task or epic with its metadata and body",
		Long: "Show one task, or one epic, with its Markdown body.\n" +
			"\n" +
			"  furrow show t-4fq1v\n" +
			"  furrow show t-4fq1v --json        # one object, the body in `body`\n" +
			"  furrow show t-4fq1v --no-body     # the metadata alone\n" +
			"  furrow show t-4fq1v --outline     # the headings of a long body\n" +
			"  furrow show t-4fq1v --section Findings --section Result   # only these two\n" +
			"  furrow show t-4fq1v --backlinks   # also the tasks whose bodies link here\n" +
			"  furrow show t-4fq1v --archived    # a task in the archive\n" +
			"  furrow ls --all-repos -q 'id:t-4fq1v,t-x2x9r' --json   # several, no bodies\n" +
			"\n" +
			"An id that names no task is exit 1 (kind not-found). When the archive holds the\n" +
			"task, details.archived names it.\n" +
			"\n" +
			"Checklist: the number before an item is its index, which `furrow check` takes.\n" +
			"In --json the position in the array is the index.\n" +
			"\n" +
			"Deps: `deps: N/M` counts the deps in the done lane, and `[?]` marks an id that\n" +
			"the store does not hold. `blocks:` lists the tasks that wait on this one, each\n" +
			"with what this task's close does to it: `← unblocks on this close`, `← N other\n" +
			"open deps` or, once this one is done, `← unblocked`. A parked or closed one\n" +
			"has no note.\n" +
			"\n" +
			"--json is the task's `ls` row plus `blocks`, `body` and `handed_on_to`; `furrow\n" +
			"schema show` has the keys. `deps` and `blocks` hold ids, and `furrow ls\n" +
			"--all-repos -q 'id:<dep>,<dep>' --json` gives their titles and lanes.\n" +
			"\n" +
			"handed_on_to, {id, title, lane}, is the task that the close of this one created\n" +
			"in a repeating series. It is null when there is none, once this one is reopened\n" +
			"(closed again too), and when that task was removed, archived before this one or\n" +
			"lost its first line, `previous: [[<id>]]`.\n" +
			"\n" +
			"--no-body and --outline leave out `body` and `handed_on_to`.\n" +
			"\n" +
			"--section prints one section, with the ones below it. Give the heading's text,\n" +
			"or `## text` for that level alone; its beginning is enough when one heading\n" +
			"alone begins so. No such heading (kind section-not-found) or several\n" +
			"(section-ambiguous) is exit 2, with the headings in candidates.\n" +
			"\n" +
			"--outline prints each heading after the bytes in its section. The body's own\n" +
			"title and a `#` line in a code fence or a comment are no headings. In --json\n" +
			"`outline`, an array of {level, heading, bytes}, takes the place of `body`,\n" +
			"while --section leaves its text in `body`. --no-body, --section and --outline\n" +
			"do not go together.\n" +
			"\n" +
			"An epic's id or title prints what `furrow epic show` prints. An epic id that\n" +
			"names none (epic-not-found) and a title of several (epic-ambiguous) are exit 2.\n" +
			"\n" +
			"--archived reads tasks only. A dep still on the board is shown with its lane\n" +
			"there, and `blocks` lists archived tasks alone.",
		Args: showOneID,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			if f.archived {
				// The archive holds tasks only, so this read never routes to an
				// epic; --backlinks is excluded with it (the flag pair below).
				it, err := a.ShowArchived(args[0], !read.none)
				if err != nil {
					return err
				}
				return emitShowTask(a, &it, nil, read, false)
			}
			e, err := a.Show(args[0], !read.none)
			if err != nil {
				return err
			}
			if e.Epic != nil {
				// `epic show`'s own emitter, so the two entrances to an epic
				// cannot drift. --backlinks adds nothing: [[id]] links name
				// tasks (core.LinkPattern is built from [ids].prefix).
				return emitEpicDetail(a, e.Epic, read)
			}
			var mentions []core.Task
			if backlinks {
				bl, err := a.BacklinksBatch([]string{e.Task.Task.ID})
				if err != nil {
					return err
				}
				mentions = bl[e.Task.Task.ID]
			}
			return emitShowTask(a, e.Task, mentions, read, backlinks)
		},
	}
	cmd.Flags().BoolVar(&backlinks, "backlinks", false, "also list the tasks whose bodies link to this one as [[id]] (not with --archived)")
	addBodyReadFlags(cmd, &read)
	addFilterFlags(cmd, &f,
		// Only on show does it exclude another flag.
		wantUsage("archived", usageArchived+" (not with --backlinks)"))
	cmd.MarkFlagsMutuallyExclusive("archived", "backlinks")
	return cmd
}

// showManyHint is the read `show` points a several-id caller at, spelled with
// the caller's ids. --all-repos because an id list is an explicit selection: a
// board's repo scope must not drop a row the caller named.
func showManyHint(ids []string) string {
	return "furrow ls --all-repos -q 'id:" + strings.Join(ids, ",") + "' --json"
}

// showOneID is `show`'s arity check. cobra.ExactArgs would say "accepts 1
// arg(s), received 3" and the usage line; a caller who passed several ids wanted a
// batch read, so the refusal names the read that takes several, with the
// caller's own ids in it. No `ls` lists an epic, so an epic among them is named
// with `epic show`. With no board to ask, every id counts as a task's.
func showOneID(cmd *cobra.Command, args []string) error {
	switch len(args) {
	case 1:
		return nil
	case 0:
		return core.Validationf("", "show takes one id — `furrow show <id>`")
	}
	var tasks, epics, reads []string
	a, err := openApp()
	for _, ref := range args {
		if err == nil {
			if epic, rerr := a.RefTargetsEpic(ref); rerr == nil && epic {
				epics = append(epics, "`furrow epic show "+core.ShellQuote(ref)+"`")
				continue
			}
		}
		tasks = append(tasks, ref)
	}
	if len(tasks) > 0 {
		reads = append(reads, "several tasks with `"+showManyHint(tasks)+"` (rows, no body)")
	}
	if len(epics) > 0 {
		reads = append(reads, "an epic with "+strings.Join(epics, ", "))
	}
	return core.Validationf("", "show takes one id, got %d — read %s, or run show once per id", len(args), strings.Join(reads, ", and "))
}

func newNextCmd() *cobra.Command {
	var (
		f        filterFlags
		allEpics bool
		lanes    []string
		queryStr []string
	)
	cmd := &cobra.Command{
		Use:   "next",
		Short: "List the tasks to pick up now",
		Long: "List the tasks to pick up now: every dep done, in an active epic or in none.\n" +
			"\n" +
			"  furrow next                            # this repo's\n" +
			"  furrow next -n1 --json                 # the first one, with the reason\n" +
			"  furrow next -e travel                  # one epic, active or not\n" +
			"  furrow next --all-epics                # of every epic, active or not\n" +
			"  furrow next --lanes backlog,ready      # read these lanes, for this call\n" +
			"  furrow next -q 'value:>=4 -label:chore'\n" +
			"\n" +
			readScope + "\n" +
			"\n" +
			"Stderr counts what each rule below left out, with the read that lists it. It\n" +
			"counts the tasks in other lanes only when no task is listed. It also counts the\n" +
			"tasks whose due or start date has come.\n" +
			"\n" +
			readRows("next") + "\n" +
			"`why` holds the lane and the deps that let a task in.\n" +
			"\n" +
			"Lanes: next reads the lanes of [next].lanes in config.toml, by default ready\n" +
			"and in-progress. --lanes REPLACES them for one call. A lane that does not exist\n" +
			"or is terminal is exit 2, the lanes in candidates.\n" +
			"\n" +
			"Start dates: a task whose `start` is ahead is left out until it comes, except\n" +
			"in the lanes of [start].ignore_lanes, by default in-progress.\n" +
			"\n" +
			"Epics: once the board has an epic, next lists the tasks of this repo's active\n" +
			"epics, then the tasks assigned to this repo, then the tasks in no epic. An\n" +
			"active epic is this repo's while it has unfinished work here. With none, next\n" +
			"lists only the assigned tasks, and the note says how to get an active epic.\n" +
			"When an active epic hands out nothing, a note says why.\n" +
			"\n" +
			"Assigned tasks: a task with an assignee repo (`furrow set --assignee-repo`) is\n" +
			"in that repo's next and in no other, whatever its repos and its epic. So two\n" +
			"checkouts never pick up the same task. `furrow ls` still lists it under the\n" +
			"repos it belongs to, and `-q has:assignee-repo` finds such tasks in any read.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// One load of the board answers the tasks, the -r and -e they are
			// scoped by, and every note below.
			run := a.NewReadRun()
			o, err := scopedQueryIn(cmd, a, run, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Limit = f.limit
			o.AllEpics = allEpics
			if o.Query, err = app.JoinQueries(queryStr); err != nil {
				return err
			}
			// --lanes is a one-shot override of [next].lanes: the same comma-OR /
			// repeated union as --lane (a StringArray split on ",", trimmed, empties
			// dropped). Next validates the tokens against the configured lanes, so a
			// typo is exit 2 + candidates (never a silent empty result).
			if cmd.Flags().Changed("lanes") {
				o.Lanes = append(o.Lanes, splitCSV(lanes)...)
				if err := terminalNextLanes(a, o.Lanes); err != nil {
					return err
				}
			}
			tasks, held, err := run.NextAndHeld(o)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, run, o, len(tasks)); err != nil {
				return err
			}
			hintUnmatchedIDs(run, o)
			if o.Epic != "" {
				hintHiddenByRepo(cmd, run, o)
			} else {
				hintNextDrafts(cmd, run, o)
			}
			hintCapped(len(tasks), f.limit, "", func() (int, error) {
				u := o
				u.Limit = 0
				all, err := run.Next(u)
				return len(all), err
			})
			hintEpicScope(cmd, a, run, o, tasks)
			hintOutsideNextLanes(cmd, a, run, o, tasks)
			noteHeldByStart(cmd, held)
			hintWorkedElsewhere(cmd, run, o)
			hintDue(run, o)
			// "nothing actionable" is a healthy empty result -> exit 0 (same as
			// ls/revisit). --json/--ndjson attach a reason per task.
			return emitActionable(a, tasks)
		},
	}
	addFilterFlags(cmd, &f,
		want("label"), want("repo"),
		// next's -e MEANS something different: it does not filter the listing,
		// it swaps the active-epic scope for the named epic (active or not) —
		// so the canonical "only that epic's members" line would understate it.
		wantUsage("epic", usageOneEpic),
		want("limit"))
	cmd.Flags().BoolVar(&allEpics, "all-epics", false, "list the tasks of every epic, active or not")
	cmd.Flags().StringArrayVar(&lanes, "lanes", nil, "read these lanes instead of [next].lanes, for this call (comma-separated or repeated)")
	addQueryFlag(cmd, &queryStr)
	return cmd
}

// terminalNextLanes refuses a --lanes that names a terminal lane. `next` hands
// out nothing from one whatever [next].lanes says, so the read would be empty
// about a lane that may hold tasks. An unknown lane is left to ReadRun.Next, whose
// refusal names it.
func terminalNextLanes(a *app.App, lanes []string) error {
	var closed, open []string
	for _, l := range lanes {
		if !a.Cfg.IsLane(l) {
			return nil
		}
		if a.Cfg.IsTerminal(l) && !slices.Contains(closed, l) {
			closed = append(closed, l)
		}
	}
	if len(closed) == 0 {
		return nil
	}
	for _, l := range a.Cfg.Lanes {
		if !a.Cfg.IsTerminal(l) {
			open = append(open, l)
		}
	}
	named := strings.Join(closed, ",")
	err := core.Validationf("", "--lanes names a terminal lane (%s), and next hands out no task from one; list what it holds with `furrow ls --lane %s`", named, core.ShellQuote(named))
	err.Candidates = open
	return err
}

// addStaleDaysFlag registers --stale-days, the per-call override of
// [revisit].stale_days that brief and revisit share — one registrar, so the
// two usages, the fallback rule (staleDaysOr) and the refusal of a negative
// window, which was read as 0, cannot drift apart.
func addStaleDaysFlag(cmd *cobra.Command, p *int) {
	cmd.Flags().IntVar(p, "stale-days", 0, "days without an update before a task is stale (default: [revisit].stale_days; 0 = never)")
	prev := cmd.PreRunE
	cmd.PreRunE = func(c *cobra.Command, args []string) error {
		if prev != nil {
			if err := prev(c, args); err != nil {
				return err
			}
		}
		if *p < 0 {
			return core.Validationf("", "--stale-days %d: a number of days cannot be negative (0 = never)", *p)
		}
		return nil
	}
}

// staleDaysOr is the window --stale-days asked for, else the board's
// [revisit].stale_days. Presence decides, not value: an explicit 0 disables.
func staleDaysOr(cmd *cobra.Command, a *app.App, flag int) int {
	if cmd.Flags().Changed("stale-days") {
		return flag
	}
	return a.Cfg.RevisitStaleDays
}

func newBriefCmd() *cobra.Command {
	var (
		f         filterFlags
		staleDays int
	)
	f.limit = 3 // the registrar takes the field's current value as the default
	cmd := &cobra.Command{
		Use:   "brief",
		Short: "Show where a session starts: due, active epics, next picks, blocked",
		Long: "Answer \"where am I?\" at the start of a session, in one read.\n" +
			"\n" +
			"  furrow sync && furrow brief   # on a shared board: brief never touches git\n" +
			"  furrow brief --json -n1       # the first pick, with its body\n" +
			"  furrow brief -r furrow\n" +
			"  furrow brief -e travel        # one epic, active or not\n" +
			"\n" +
			readScope + "\n" +
			"--json is one object; `furrow schema brief` has the keys. These are the\n" +
			"sections, by key; the text prints them in this order, without the bodies.\n" +
			"\n" +
			"  due_now       the tasks due today or overdue. Only -r, -l and -e narrow this\n" +
			"                section and start_passed: they hold every repo and every epic. A\n" +
			"                row that next cannot hand out says why, such as\n" +
			"                `outside next: assignee-repo <owner/repo>`.\n" +
			"  start_passed  the other tasks past their start date that nobody has begun.\n" +
			"  active_epics  the epics next keeps to. With none, `epics_declared` says\n" +
			"                whether the board has epics at all.\n" +
			"  next          the first -n rows of `furrow next`, with their bodies.\n" +
			"                `next_total` counts all of them, and `next_hidden` has the ids\n" +
			"                left out, by lane. In-progress tasks come after the ready\n" +
			"                ones, so look there before you start a second task.\n" +
			"  delegated     the tasks of other repos that are assigned to this one, in any\n" +
			"                open lane.\n" +
			"  blocked       the tasks in next's lanes that wait on a dep. `blocked_total`\n" +
			"                counts those of every open lane.\n" +
			"  revisit       the ids of the stale tasks and of the epics with a signal\n" +
			"                (`furrow revisit --help`). It leaves out a stale task whose epic\n" +
			"                is waiting its turn, and the other signals of a task.\n" +
			"  drafts        the number of tasks with no repo, on the whole board.\n" +
			"  lint          the errors `furrow lint` finds, when there are any.\n" +
			"\n" +
			"Under -e every section holds that epic alone, but for `drafts` and `lint`.\n" +
			"Stderr counts what next left out, as on `furrow next`, but what the active-epic\n" +
			"scope hid only when next is empty.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			days := staleDaysOr(cmd, a, staleDays)
			b, err := a.Brief(o, f.limit, days)
			if err != nil {
				return err
			}
			// The same -l guard the other filtering reads apply: a tag that
			// matched nothing but names a repo is exit 2 with the repo (brief
			// alone printed an empty dashboard at exit 0).
			if err := labelDidYouMean(cmd, a, o, b.NextTotal+b.BlockedTotal+b.Due.Total()); err != nil {
				return err
			}
			scope := o.Repo
			if scope == "" {
				scope = o.ScopeRepo
			}
			if mistake := a.EpicLanesMistake(); mistake != "" && jsonMode() && b.EpicsDeclared && len(b.Active) == 0 {
				// The text says it in its header; in JSON the empty active_epics reads as "nothing active".
				stderrNote(mistake + ", so furrow cannot tell which epic is active — " + fixEpicLanes)
			}
			printBrief(a, b, scope)
			// next's own notes, in its order, for what no section says.
			noteHiddenByRepo(cmd, a.List, o, b.HiddenByRepo)
			noteHiddenByFocus(cmd, focusHidden(b.NextHiddenByFocus))
			noteOutsideNextLanes(cmd, a, b.NextOutside, b.NextOutsideStartAhead)
			noteHeldByStart(cmd, b.NextHeldByStart)
			noteWorkedElsewhere(cmd, o, b.NextElsewhere)
			return nil
		},
	}
	addFilterFlags(cmd, &f,
		want("label"), want("repo"),
		// next's -e: brief's next band is that read.
		wantUsage("epic", usageOneEpic),
		// brief's -n MEANS something different: it caps the body-attached next
		// PICKS, and next_total stays uncapped — not a row limit.
		wantUsage("limit", "how many next picks to show (0 = all)"))
	addStaleDaysFlag(cmd, &staleDays)
	return cmd
}

func newRevisitCmd() *cobra.Command {
	var (
		f         filterFlags
		staleDays int
		queryStr  []string
		epics     bool
	)
	cmd := &cobra.Command{
		Use:   "revisit",
		Short: "List the tasks (or, with --epics, epics) that need a second look",
		Long: "List the tasks that need a second look, each with the signals that say why.\n" +
			"\n" +
			"  furrow revisit                  # every open task with a signal\n" +
			"  furrow revisit --epics          # the epics with a signal instead\n" +
			"  furrow revisit --lane ready -n5 --json\n" +
			"  furrow revisit -q 'label:cli'   # only the ones with this label\n" +
			"  furrow revisit --stale-days 7   # a shorter window, for this call\n" +
			"\n" +
			readScope + "\n" +
			"A draft is listed whatever the scope.\n" +
			"\n" +
			readRows("revisit") + "\n" +
			"A row ends `← code: detail`; in --json these are `signals`.\n" +
			"\n" +
			"The signals of a task, and what answers each:\n" +
			"\n" +
			"  no-repo       it is a draft: `furrow set <id> --add-repo <repo>`.\n" +
			"  value-unset   `furrow set <id> --value <n>`.\n" +
			"  effort-unset  `furrow set <id> --effort <n>`.\n" +
			"  stale         no update in [revisit].stale_days, and no start date ahead:\n" +
			"                `furrow note <id> \"still waiting\"`.\n" +
			"  dep-done      every dep of it is done, so it can go to ready. It stays until\n" +
			"                `furrow tidy --done-deps` drops the deps.\n" +
			"\n" +
			"Done and parked lanes are not read, except the parked lanes that\n" +
			"[revisit].watch_lanes names. A task there has only dep-done and stale, and it\n" +
			"is not stale while its start or due is ahead, or while a dep of it is in a lane\n" +
			"that revisit reads.\n" +
			"\n" +
			"The signals of an epic (--epics; `furrow schema revisit --epics` has the keys):\n" +
			"\n" +
			"  epic-all-done  every member is done. Close it, or move a permanent epic back\n" +
			"                 to the standing lane: the detail has the commands.\n" +
			"  epic-stuck     it is active and has unfinished members, and next can hand out\n" +
			"                 none of them. The detail names those that only their lane\n" +
			"                 holds: `furrow move <id> ready` frees one. Where it names\n" +
			"                 none, the open ones wait on a dep or a start date.\n" +
			"  epic-stale     it is active and was not updated in the window.\n" +
			"  epic-dep-done  it is not active yet and every dep of it is closed, finished\n" +
			"                 or dropped: its turn has come.\n" +
			"\n" +
			"A member in [epic].dropped_task_lanes does not count. An epic in the standing\n" +
			"lane has no signal, and one that waits for a date is not stuck (`furrow epic\n" +
			"show --help`).\n" +
			"\n" +
			"is:stale in -q is the age alone, under the same --stale-days.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			days := staleDaysOr(cmd, a, staleDays)
			if epics && slices.ContainsFunc([]string{"query", "label", "epic", "lane"}, cmd.Flags().Changed) {
				return core.Validationf("", "cannot combine --epics with -q/-l/-e/--lane (those filter tasks; --epics lists epics)")
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Lane, o.Limit = joinOrFilter(f.lane), f.limit
			if o.Query, err = app.JoinQueries(queryStr); err != nil {
				return err
			}
			if epics {
				all, err := a.RevisitEpics(o, days)
				if err != nil {
					return err
				}
				shown := all
				if o.Limit > 0 && len(all) > o.Limit {
					shown = all[:o.Limit]
				}
				hintCapped(len(shown), o.Limit, "", func() (int, error) { return len(all), nil })
				if mistake := a.EpicLanesMistake(); mistake != "" {
					stderrNote(mistake + ", so epic-all-done and epic-dep-done are left out — " + fixEpicLanes)
				}
				return emitRevisitEpics(a, shown)
			}
			items, err := a.Revisit(o, days)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, a, o, len(items)); err != nil {
				return err
			}
			hintUnmatchedIDs(a, o)
			hintCapped(len(items), f.limit, "", func() (int, error) {
				u := o
				u.Limit = 0
				all, err := a.Revisit(u, days)
				return len(all), err
			})
			// "nothing to revisit" is a valid clean result (exit 0), not a miss.
			return emitRevisit(a, items)
		},
	}
	addFilterFlags(cmd, &f, want("lane"), want("label"), want("repo"), want("limit"), want("epic"))
	addStaleDaysFlag(cmd, &staleDays)
	cmd.Flags().BoolVar(&epics, "epics", false, "list the epics with a signal instead of the tasks")
	addQueryFlag(cmd, &queryStr)
	return cmd
}

func newStatsCmd() *cobra.Command {
	var (
		f        filterFlags
		queryStr []string
	)
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Count the tasks by lane, repo and label",
		Long: "Count the tasks by lane, repo and label.\n" +
			"\n" +
			"  furrow stats\n" +
			"  furrow stats --all-repos --json   # every label and repo in use\n" +
			"  furrow stats -q 'is:stale is:open'   # where the stale work sits\n" +
			"  furrow stats --all-repos --since 2026-08-02 --json   # what was closed since\n" +
			"\n" +
			readScope + "\n" +
			"--json is one object; `furrow schema stats` has the keys.\n" +
			"\n" +
			"Count labels and repos here, not with a jq group_by over `ls --json`, which\n" +
			"drops the tasks that have none. A task with two labels is in two rows, so the\n" +
			"rows need not add up to `total`. `unlabeled` counts the tasks with no label, and\n" +
			"`drafts` those with no repo, whatever the scope and -r.\n" +
			"\n" +
			"--since and --until also add `window`: the ids of the tasks created and of those\n" +
			"closed between the two, archived ones too, whenever they were updated. A bare\n" +
			"day is a UTC day, and --until includes all of it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Lane = joinOrFilter(f.lane)
			if o.Query, err = app.JoinQueries(queryStr); err != nil {
				return err
			}
			if err := f.window(cmd, &o); err != nil {
				return err
			}
			s, err := a.Stats(o)
			if err != nil {
				return err
			}
			// The same -l did-you-mean guard as ls/next/revisit: an explicit tag
			// filter that zeroed EVERYTHING (drafts included — they honor -l too)
			// while uniquely naming a repo is exit 2 + candidates, never a
			// confident all-zero histogram.
			if err := labelDidYouMean(cmd, a, o, s.Total+s.Drafts); err != nil {
				return err
			}
			hintUnmatchedIDs(a, o)
			return emitStats(s)
		},
	}
	addFilterFlags(cmd, &f,
		want("lane"), want("label"), want("repo"), want("epic"),
		want("since"), want("until"))
	addQueryFlag(cmd, &queryStr)
	return cmd
}

func newSearchCmd() *cobra.Command {
	var (
		f          filterFlags
		queryStr   []string
		regex      bool
		allMatches bool
	)
	cmd := &cobra.Command{
		Use:   "search <term>",
		Short: "Search every task's title, checklist, refs and body",
		Long: "Search the text of every task: its title, checklist items, refs and body.\n" +
			"\n" +
			"  furrow search teatest\n" +
			"  furrow search \"single marshaller\" --json   # several words are one phrase\n" +
			"  furrow search sync -q 'is:open label:cli'  # only among these tasks\n" +
			"  furrow search handover --all-matches       # every match, under its headings\n" +
			"  furrow search --regex '2026-11-21|11/21'   # either spelling\n" +
			"  furrow search --regex '\\bB\\b'              # B alone, not the B of BGM\n" +
			"  furrow search attach --all-repos           # the whole board\n" +
			"  furrow search reslice --archived           # the archive INSTEAD of the board\n" +
			"\n" +
			readScope + "\n" +
			"\n" +
			readRows("search") + "\n" +
			"\n" +
			"The term is a substring in any letter case, and closed tasks are searched too.\n" +
			"A hit shows its first match: `matched_field` (title, checklist, refs or body)\n" +
			"and `snippet`, one line of the text.\n" +
			"\n" +
			"Stderr counts the hits that this read did not list: in other repos, in the\n" +
			"archive (under --archived, on the board) and in the epics, which `furrow epic\n" +
			"search` lists. No hit and no note means that nothing holds the term under your\n" +
			"filters. Two things are not counted: epics under --lane, -e or -q, and the\n" +
			"files that `furrow attach` copied, which no search reads.\n" +
			"\n" +
			"--all-matches lists every match, a body's under the headings it is below. In\n" +
			"--json they are `matches`, an array of {field, headings, snippet}. When the\n" +
			"body opens with the task's title as its heading, a match there is listed once,\n" +
			"as the title's. -n still counts tasks.\n" +
			"\n" +
			"--regex reads the term as an RE2 pattern, in any letter case unless it says\n" +
			"(?-i). \\b is ASCII: kana and kanji are not letters to it. `.` stops at a\n" +
			"newline, and (?m) makes ^ and $ match at each line. A pattern that matches the\n" +
			"empty string is exit 2.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Lane, o.Limit = joinOrFilter(f.lane), f.limit
			if o.Query, err = app.JoinQueries(queryStr); err != nil {
				return err
			}
			o.Archived = f.archived
			o.AllMatches = allMatches
			// One run answers the read and every note's count, so they load
			// each store once and read each body once (t-rc81). Resolving -r or
			// -e before the run is a load of its own.
			term := strings.Join(args, " ")
			run, err := a.NewSearchRun(term, regex)
			if err != nil {
				return err
			}
			others := startOtherStores(run, o)
			defer others.wait()
			hits, err := run.Tasks(o)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, run, o, len(hits)); err != nil {
				return err
			}
			hintUnmatchedIDs(run, o)
			// The same hidden-drafts disclosure as ls/next, from a drafts-only run
			// of the search.
			hintHiddenDrafts(o, func(q app.QueryOpts) ([]core.Task, error) {
				q.AllMatches = false // the hints count hits; matches are not read
				hs, err := run.Tasks(q)
				if err != nil {
					return nil, err
				}
				ts := make([]core.Task, len(hs))
				for i := range hs {
					ts[i] = hs[i].Task
				}
				return ts, nil
			}, searchLine(draftsLine(cmd, o, sameFilters(cmd, "search", searchRowFilters...), false), term))
			total := uncappedCount(len(hits), f.limit, func() (int, error) {
				u := o
				u.Limit, u.AllMatches = 0, false
				return run.Count(u)
			})
			hintSearchOutsideScope(cmd, run, term, o, total)
			hintCapped(len(hits), f.limit, "", total)
			hintSearchOtherStores(cmd, term, others)
			// A zero-match search is a valid clean result (exit 0), not a miss.
			return emitSearch(hits, allMatches)
		},
	}
	addFilterFlags(cmd, &f, want("lane"), want("label"), want("repo"), want("limit"), want("epic"), want("archived"))
	addQueryFlag(cmd, &queryStr)
	cmd.Flags().BoolVar(&regex, "regex", false, usageRegex)
	cmd.Flags().BoolVar(&allMatches, "all-matches", false, usageAllMatches)
	hintDashText(cmd, 0, "a term starting with '-' needs a `--` separator: furrow search -- \"<term>\"")
	return cmd
}

// usageRegex is --regex's line on both searches: one needle, one wording.
const usageRegex = "read the term as an RE2 pattern (case-insensitive unless (?-i)) instead of a substring"

// usageAllMatches is --all-matches's line on both searches.
const usageAllMatches = "list each hit's matches, not only the first, each body line under its heading path"
