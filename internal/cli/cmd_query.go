package cli

import (
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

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
		Short: "List tasks (open only by default; canonical lane->priority->id order), or group them by epic with --tree",
		Long: "List tasks: by default the open tasks under the board's repo scope, in\n" +
			"canonical lane->priority->id order. The flags widen or narrow that:\n" +
			"\n" +
			"  furrow ls                 # this repo's open tasks\n" +
			"  furrow ls --all           # closed tasks too\n" +
			"  furrow ls --all-repos     # the whole board, drafts included\n" +
			"  furrow ls --lane ready -q 'label:bug value:>=4'\n" +
			"\n" +
			"Open and closed: with no --lane, the open tasks of every lane are listed, the\n" +
			"parked lanes included, and the default -n is every row. A task is open until\n" +
			"it is closed, and it is closed exactly while it sits in the done lane. --all\n" +
			"adds the closed tasks (`furrow epic ls` has the same default and the same\n" +
			"flag). Without it, a closed task is listed only when the read names it:\n" +
			"--archived, the done lane in --lane or in -q lane:, a -q term on the closed\n" +
			"state (is:closed, is:open, closed:, has:closed, no:closed), or -q id: (matched\n" +
			"as an id prefix). When the default hides rows, stderr counts them\n" +
			"(`note: N closed task(s) hidden`).\n" +
			"\n" +
			"Scope: the board's repo scope applies: in a checkout the board scopes to a\n" +
			"repo, a bare `ls` lists that repo's tasks, -r reads another repo instead, and\n" +
			"--all-repos reads the whole board. Stderr counts what the scope or -r hid: the\n" +
			"drafts (`note: N draft(s) hidden`), then the tasks of other repos\n" +
			"(`note: N task(s) outside <repo> hidden`). Each of the three notes counts what\n" +
			"its own flag adds to this read, under the read's other filters, so a listing\n" +
			"with none of them is all the board holds under those filters.\n" +
			"\n" +
			"Filters: -e <epic> keeps only that epic's members (strict: the unfiled pile\n" +
			"needs `-q no:epic`, not an epic name). A derived state or a date window is a\n" +
			"-q term, ANDed with the flags: is:actionable (only ★), is:blocked (only rows\n" +
			"with an unsatisfied dependency — `--lane ready -q is:blocked` is the ready\n" +
			"rows that are actually stuck), is:draft (tasks with no repo; the repo scope\n" +
			"hides them, so add --all-repos), is:overdue (a due that has passed, in any\n" +
			"lane: under --all a closed task matches too), `updated:>=2026-07-08` (touched\n" +
			"on or after a day; `updated:<=-2w`, not touched in two weeks).\n" +
			"\n" +
			"Order: canonical lane->priority->id, or reordered with --sort. --sort reorders\n" +
			"by updated|created|closed|start|due|value|effort (newest/latest/highest first;\n" +
			"--reverse flips it, and is exit 2 without --sort). An unset value/effort stays\n" +
			"last either way, as does a task with no `start` or `due`, or with no `closed`\n" +
			"(an open one, or one parked outside the done lane). With --sort, -n takes the\n" +
			"top N of the sorted set. --sort only orders: `--sort closed` on its own still\n" +
			"lists the open tasks, so name the closed ones with it (`--lane done`, or\n" +
			"--all).\n" +
			"\n" +
			"Rows: every row carries a one-character state glyph: ★ actionable (a next\n" +
			"lane, every dep done, no start date ahead — ready to pick up; `furrow next`\n" +
			"additionally scopes to the active epic and to the repo that works a task, so\n" +
			"across the board ★ is a superset of what next hands you), ✓ done, ~ parked (a\n" +
			"terminal lane that is not done), · open but not available. A dated row carries\n" +
			"`start <when>` and `due <when>` (or `overdue …`) in its title cell, and a\n" +
			"repeating row a bare `repeats` beside it — every human view that renders a task\n" +
			"as a task carries that tag, since closing such a row writes another task.\n" +
			"--json/--ndjson add actionable and blocked_by to each row.\n" +
			"\n" +
			"--tree groups the rows by epic instead of a flat table, in `epic ls`'s order:\n" +
			"the board's epic lanes in order, by id inside a lane, then the unfiled\n" +
			"group — or that one epic's group when -e names one. Every filter still\n" +
			"applies, and the grouping is built over what matched, so --tree never shows\n" +
			"fewer tasks than the same flags without it, and an epic none of whose tasks\n" +
			"match has no group (`furrow epic ls` lists it; -e keeps the group of the\n" +
			"epic it names, empty or not). With --tree, -n caps the number of GROUPS\n" +
			"printed (never the tasks: truncating mid-group would amputate members from\n" +
			"an epic it did show). Each group carries the epic's [lane], its\n" +
			"member progress ({finished,total}, counted over the FULL board so a filter\n" +
			"can't under-count the epic; a member in [epic].dropped_task_lanes is in\n" +
			"neither number) and a stuck flag (the epic is one `next` reads, holds\n" +
			"unfinished members and hands out none — `furrow revisit --help` has the\n" +
			"rule). In --json a group is the epic's `epic ls` row with its `tasks` beside\n" +
			"it — each an `ls` row, with `actionable` + `blocked_by` — and the unfiled\n" +
			"group has the same keys with nothing in them but `tasks` (`id` is null);\n" +
			"--ndjson streams one whole group per line. A task whose epic does not exist\n" +
			"(lint's epic-missing) is in the unfiled group.\n" +
			"\n" +
			"The query (-q) is one string of terms, and every command that takes it reads\n" +
			"it the same way: ls, next, revisit, stats and search filter by it, and done,\n" +
			"move and set select by it the tasks they write. A space between terms is AND,\n" +
			"a comma inside one value is OR, a leading `-` is NOT, and a repeated -q ANDs\n" +
			"its queries. There is no OR across fields, no grouping and no sort in it; pipe\n" +
			"--json to jq for those. It ANDs with the other filters and with the repo\n" +
			"scope, so it never widens a read. The terms:\n" +
			"\n" +
			"  lane: label: repo: assignee-repo: id: title: body:\n" +
			"      repo and assignee-repo resolve as -r does, and take the comma that -r\n" +
			"      does not (repo:a,b). label takes `*` as a wildcard (label:area/*), and\n" +
			"      an unknown label matches nothing. id is a prefix, in any letter case,\n" +
			"      and a stderr note names each value that begins no task's id. title and\n" +
			"      body are case-insensitive substrings.\n" +
			"  epic: follows:\n" +
			"      an epic's members, and the tasks whose dates follow its day. The epic\n" +
			"      resolves as -e does.\n" +
			"  value: effort: priority: roi:\n" +
			"      a number, a comparison (>=4, <2) or a range (2..4, *..3, 3..*). roi is\n" +
			"      value / effort. An unset estimate satisfies no comparison. A range\n" +
			"      written backwards (4..2), of numbers or of dates, is exit 2.\n" +
			"  created: updated: closed: start: due:\n" +
			"      YYYY-MM-DD, an RFC3339 instant, or, inside a comparison or a range, an\n" +
			"      offset from this moment (updated:>=-2w; m is minutes, then h, d, w). A\n" +
			"      range includes both ends, and `*` leaves one open. A bare day is a UTC\n" +
			"      day, except on start and due, where it is the board's calendar day\n" +
			"      ([due].timezone), as --start and --due read it. A task without the stamp\n" +
			"      satisfies no comparison: has: and no: ask whether it is there.\n" +
			"  depends-on: blocks: descendant-of: ancestor-of:\n" +
			"      the tasks that wait on <id>, the tasks <id> waits on, and those two\n" +
			"      followed through every further dep, <id> itself left out.\n" +
			"  has:<field> no:<field>\n" +
			"      label, repo (no:repo is a draft), assignee-repo, epic, value, effort,\n" +
			"      deps, refs, checklist, closed, body (more than white space; `add` seeds a\n" +
			"      heading), start, due, repeat (the one open task of a series), follows.\n" +
			"  is:<state>\n" +
			"      open, closed, draft (no repo), unfiled (no epic), actionable (★ above),\n" +
			"      blocked (an open dep), delegated (the assignee repo is not one of the\n" +
			"      task's repos), overdue (the due has passed, in every lane, the ones lint\n" +
			"      and brief keep quiet included), stale (no update in\n" +
			"      [revisit].stale_days, by age alone: revisit asks more),\n" +
			"      unlaned (in a lane [lanes].order does not list, which lane: refuses).\n" +
			"  a word, or \"a phrase\"\n" +
			"      a case-insensitive substring of the title, a checklist item, a ref or\n" +
			"      the body.\n" +
			"\n" +
			"Quotes, '…' or \"…\", keep spaces, commas, colons and `..` inside a value. A\n" +
			"quoted title: value matches the whole title, and a quoted epic: or follows:\n" +
			"value is an id, else what the task's field holds, else a whole epic title. One\n" +
			"quote character may sit inside the other (title:\"it's\"); there is no escape,\n" +
			"so a value holding both cannot be written.\n" +
			"\n" +
			"A query furrow cannot read is exit 2, never an empty list: query-parse,\n" +
			"query-type (details.allowed_operators), query-unknown-field and\n" +
			"query-unknown-flag (candidates), and for a value that names nothing the kind\n" +
			"its flag raises (unknown-lane, repo-unknown, repo-ambiguous, epic-not-found,\n" +
			"epic-ambiguous; a task id is validation, with details.missing). details.term\n" +
			"and details.offset say where.\n" +
			"\n" +
			"--archived lists the archive store INSTEAD of the hot board, and either store\n" +
			"is ONE snapshot to -q's graph refs. A task ref must be a task the snapshot\n" +
			"holds or a dep its tasks carry (blocks: and ancestor-of: read the named task's\n" +
			"own deps, so only the former; else details.outside); anything else is exit 2\n" +
			"with details.missing, and where the other store knows the id, details.archived\n" +
			"/ details.live / details.carried_elsewhere and the read that sees it. An edge\n" +
			"from the board into the archive dangles: it is lint's dep-missing, the\n" +
			"dependent's blocked_by still lists it and next withholds it. An archived\n" +
			"task's dep still on the board is ordinary, and blocked_by lists it only while\n" +
			"it is not done. The walks stop at either edge — blocks:<a task whose only dep\n" +
			"is archived> is empty, descendant-of:/ancestor-of: never cross.\n" +
			"Reach the far end with `show <id> --archived`, and the archived tasks\n" +
			"that wait on a live id with `ls --archived -q 'depends-on:<id>'`. The one read\n" +
			"over both snapshots is `stats --since/--until`'s window: it resolves refs\n" +
			"against both and walks the union's edges, while its distributions stay the hot\n" +
			"board's and refuse what ls refuses.",
		Example: "  furrow ls                 # this repo's board, canonical order\n" +
			"  furrow ls --lane ready --json\n" +
			"  furrow ls --lane inbox,backlog     # comma = OR within a field\n" +
			"  furrow ls -l bug -r furrow\n" +
			"  furrow ls --all-repos     # the whole board, not just this repo\n" +
			"  furrow ls --sort value -n5     # top 5 by value\n" +
			"  furrow ls -q 'has:value has:effort' --json | jq 'sort_by(-(.value / .effort))'   # by ROI: --sort has none\n" +
			"  furrow ls -q is:actionable   # only ★ — board-wide, unlike `furrow next`'s focus\n" +
			"  furrow ls --lane ready -q is:blocked   # ready rows that are actually stuck\n" +
			"  furrow ls -q is:draft --all-repos   # only repo-less draft tasks\n" +
			"  furrow ls -q 'updated:>=2026-07-08'   # touched on/after a date\n" +
			"  furrow ls -q 'is:actionable value:>=4'   # typed query (above)\n" +
			"  furrow ls -q 'label:cli,dx updated:>=-2w'\n" +
			"  furrow ls -q 'start:>+0d' --sort start --reverse   # not to be started yet, the soonest first\n" +
			"  furrow ls --sort due --reverse   # by due date, the soonest first\n" +
			"  furrow ls --all           # closed tasks too\n" +
			"  furrow ls --lane done --sort closed -n5   # the five most recently closed\n" +
			"  furrow ls -e travel       # only that epic's members\n" +
			"  furrow ls --tree          # the board grouped by epic, ★ = ready now\n" +
			"  furrow ls --tree -e e-k3m9p   # just that epic's group",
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
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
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
				groups, err := a.Tree(o)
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
				if err := labelDidYouMean(cmd, a, o, matched); err != nil {
					return err
				}
				hintUnmatchedIDs(a, o)
				hintLsHidden(o, a.List)
				hintCapped(len(groups), f.limit, "groups", func() (int, error) {
					u := o
					u.Limit = 0
					all, err := a.Tree(u)
					return len(all), err
				})
				return emitTree(a, groups)
			}
			items, err := a.ListItems(o)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, a, o, len(items)); err != nil {
				return err
			}
			hintUnmatchedIDs(a, o)
			hintLsHidden(o, a.List)
			hintCapped(len(items), f.limit, "", func() (int, error) {
				u := o
				u.Limit = 0
				all, err := a.List(u)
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
	cmd.Flags().StringVar(&sortBy, "sort", "", "reorder by updated|created|closed|start|due|value|effort (default: canonical lane->priority->id)")
	cmd.Flags().BoolVar(&reverse, "reverse", false, "reverse the --sort direction, and exit 2 without --sort (oldest/lowest first; an unset value/effort and a task with no start, due or closed stay last)")
	cmd.Flags().BoolVar(&tree, "tree", false, "group the rows by epic (★ = actionable now); with -e, just that epic's group")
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
	addQueryFlagAs(cmd, p, "ANDs with the other filters")
}

// addQueryFlagAs is addQueryFlag for a command where the query does something
// else than narrow a read: role says what, and the grammar stays the one text.
func addQueryFlagAs(cmd *cobra.Command, p *[]string, role string) {
	cmd.Flags().StringArrayVarP(p, "query", "q", nil,
		"typed query (GH-Projects style): field:value, comma=OR, -=NOT, has:/no:, "+
			"is:actionable|blocked|stale|open|closed|draft|unfiled|unlaned|overdue|delegated, "+
			"ordinals+dates with >=,<,.. (updated:>=-2w), graph epic:/follows:/depends-on:/blocks:/descendant-of:/ancestor-of:, "+
			"free text over title, checklist, refs and body; quote a value as '…' or \"…\" to keep spaces, commas and colons "+
			"(the other quote char may sit inside; there is no escape; a quoted title:, epic: or follows: value is exact, not a substring); "+role+"; repeated -q ANDs the queries; the whole grammar: furrow ls --help")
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
		Short: "Show one task or epic with metadata and markdown body",
		Long: "Show ONE task's metadata and Markdown body:\n" +
			"\n" +
			"  furrow show <id>\n" +
			"  furrow show <id> --json       # one OBJECT, the body under `body`\n" +
			"  furrow show <id> --no-body    # the lean metadata-only read\n" +
			"  furrow show <id> --outline    # the headings of a long body, with their sizes\n" +
			"  furrow show <id> --section \"<heading>\"    # one section of it\n" +
			"\n" +
			"The paragraphs go in the order a read meets them: one id and a miss, what the\n" +
			"human output prints (checklist, deps, blocks, epic), what --json carries,\n" +
			"--no-body, --section and --outline — then an epic's id, --backlinks, a closed\n" +
			"occurrence of a repeating series, and --archived.\n" +
			"\n" +
			"One id: --json is an OBJECT and --ndjson the same object on one line: a\n" +
			"command that handles one thing answers with one thing. A second id is bad\n" +
			"usage (exit 2); to read several tasks at once, `furrow ls --all-repos -q\n" +
			"'id:a,b,c' --json` returns their rows (no body), and `furrow brief` the next\n" +
			"picks with their bodies. A task's id names it in any letter case, as an\n" +
			"epic's does, here and in every command. An id that names no task is exit 1\n" +
			"(kind not-found), with nothing on stdout; when the archive holds it the\n" +
			"message says so and details.archived names it.\n" +
			"\n" +
			"Checklist: a checklist prints its tally (checklist: N/M) and then one row per\n" +
			"item, each led by its zero-based index — the position `furrow check` takes, so\n" +
			"the number beside a row is the argument that ticks it (--json carries no\n" +
			"index: the array position is the index).\n" +
			"\n" +
			"Deps, blocks and epic: deps and epic NAME what they point at rather than\n" +
			"repeating a bare id. The deps line leads with an N/M tally counting the deps\n" +
			"in the board's done lane, which it names (so a board that renamed the lane\n" +
			"reads \"1/2 shipped\") — all of them there is what lets the task move — and then\n" +
			"one row per dep: id [lane] title, or [?] for an id this store cannot resolve\n" +
			"(lint's dep-missing). A `blocks:` block follows when other tasks wait on this\n" +
			"one — the reverse edge, headed by their count and in the same row shape — and\n" +
			"each row ends with what THIS task's close does to it:\n" +
			"`← unblocks on this close` when this is its last open dep,\n" +
			"`← N other open deps` when not; a parked or closed dependent carries no note\n" +
			"(nothing moves it), and once this task is done the same rows read\n" +
			"`← unblocked` / `← N open deps`. The epic line carries the epic's title,\n" +
			"annotated (closed) when it is one.\n" +
			"\n" +
			"JSON: the two surfaces divide it this way: the HUMAN output resolves edges for\n" +
			"legibility, while JSON keeps the ids plus the one CONCLUSION a caller cannot\n" +
			"compute from a single read. So --json adds actionable and blocked_by — the two\n" +
			"derived keys `furrow ls --json` has always carried, computed by the same\n" +
			"helper — and `blocks`, the ids of the tasks that name this one in their deps\n" +
			"([] when none), which makes --no-body --json an ls row, key for key, plus\n" +
			"`blocks`. It is NOT a resolved array either way: the deps' titles and lanes\n" +
			"are one `ls --all-repos -q 'id:<dep>,<dep>' --json` away, and the dependents\n" +
			"are the rows of `ls --all --all-repos -q depends-on:<id> --json` (--all: a\n" +
			"closed dependent is in `blocks` too), each with its own blocked_by.\n" +
			"\n" +
			"--no-body omits the body (the `body` key in JSON) — the lean metadata-only\n" +
			"read. --no-body trims the PROSE and, with it, handed_on_to (below), never the\n" +
			"facts the index holds.\n" +
			"\n" +
			"--section <heading> prints one section of the body and nothing else: from the\n" +
			"heading's line to the next heading of its level or above, so the sections\n" +
			"below it are included. Write the heading's text, or `## text` for a heading of\n" +
			"that level alone. A heading that says exactly that is the one read; when there\n" +
			"is none, the text may be how just one heading begins. Both are compared in\n" +
			"NFC, so text typed precomposed names a heading saved decomposed (NFD). No\n" +
			"such heading (kind section-not-found), or several (section-ambiguous), is\n" +
			"exit 2 with nothing on stdout and the headings in candidates. `furrow note\n" +
			"--section` and `furrow edit --section` write to a section named the same way.\n" +
			"Repeat the flag to read several sections, printed in the order you wrote them\n" +
			"with a blank line between two. Under --json the object is the usual one and\n" +
			"`body` holds the sections.\n" +
			"\n" +
			"--outline prints the headings to choose from, one per line, and nothing else:\n" +
			"the bytes of the heading's section, then the heading as `## text`. --json\n" +
			"leaves out what --no-body leaves out and adds `outline`, an array of {level,\n" +
			"heading, bytes} ([] for a body with no heading). For both flags a `## ` line\n" +
			"in a code fence or an HTML comment is not a heading, and neither is the\n" +
			"body's title, the `# ` line it opens with; text above the first heading is in\n" +
			"no section. --no-body, --section and --outline exclude each other (exit 2).\n" +
			"Each works with --archived, and with --backlinks, whose list then follows\n" +
			"what they print.\n" +
			"\n" +
			"An epic's id: the id may name an EPIC: store membership routes it (never the\n" +
			"id's prefix), and the answer is `furrow epic show`'s own, byte for byte — the\n" +
			"same view, the same --json object, and on a miss the same error: an id shaped\n" +
			"like an epic's that names none is epic-not-found, and a title several epics\n" +
			"match is epic-ambiguous (both exit 2, with candidates), where a task's miss is\n" +
			"exit 1, also when an epic's title quotes the id. --archived reads the task\n" +
			"archive only (epics are never archived), and --backlinks names the tasks whose\n" +
			"[[id]] links point at a TASK, so an epic carries no mentioned_by.\n" +
			"\n" +
			"With --backlinks, also list the tasks whose body mentions this one via the\n" +
			"[[id]] notation (the local, rate-limit-free twin of GitHub's \"mentioned in\");\n" +
			"--json adds a mentioned_by array. The scan is opt-in, so a plain `show` never\n" +
			"pays for it.\n" +
			"\n" +
			"A CLOSED occurrence of a repeating series names the one its close handed the\n" +
			"rule on to: `repeat: handed on to <id> [lane] title`, and --json's\n" +
			"handed_on_to {id, title, lane} — always present beside `body`, null when\n" +
			"nothing took over. Nothing stores it: the close creates the next occurrence at\n" +
			"the instant it stamps `closed` and opens its body with `previous: [[id]]`, and\n" +
			"show reads that back from the tasks created at that instant, one body each.\n" +
			"--no-body and --outline omit the line and the key along with `body`;\n" +
			"and there is no pointer once the closed task is reopened (or closed again: a\n" +
			"re-close creates nothing), the successor is removed or loses its first line,\n" +
			"or for a close an older furrow wrote across a second boundary — --backlinks\n" +
			"still lists a successor whose body links here. --archived looks in the archive\n" +
			"and then in the live store, where a series' open occurrence always is; the\n" +
			"plain read never opens the archive, so a successor archived ahead of its\n" +
			"predecessor is not named.\n" +
			"\n" +
			"Under --archived a dep still on the board is named, with its lane there, and\n" +
			"counts as done when it is done there, as in `furrow ls --archived`; `[?]` is\n" +
			"an id neither store holds. `blocks` lists archived tasks alone.",
		Example: "  furrow show t-4fq1v\n" +
			"  furrow show t-4fq1v --json | jq -r .title        # one id, one object\n" +
			"  furrow show t-4fq1v --no-body --json              # the lean metadata read\n" +
			"  furrow show t-4fq1v --outline                     # what is in a long body\n" +
			"  furrow show t-4fq1v --section Findings --section Result   # two sections of it\n" +
			"  furrow ls --all-repos -q 'id:t-4fq1v,t-x2x9r' --json   # several at once (rows)\n" +
			"  furrow show t-4fq1v --backlinks\n" +
			"  furrow show t-4fq1v --archived                    # read a retired task",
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
	cmd.Flags().BoolVar(&backlinks, "backlinks", false, "also list tasks whose body mentions this one via [[id]]")
	addBodyReadFlags(cmd, &read)
	addFilterFlags(cmd, &f, want("archived"))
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
// caller's own ids in it.
func showOneID(cmd *cobra.Command, args []string) error {
	switch len(args) {
	case 1:
		return nil
	case 0:
		return core.Validationf("", "show takes one id — `furrow show <id>`")
	}
	return core.Validationf("", "show takes one id, got %d — read several tasks with `%s` (rows, no body), or run show once per id",
		len(args), showManyHint(args))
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
		Short: "Show actionable tasks (in the next-lanes, all deps done, in an active epic)",
		Long: "List the tasks ready to pick up: lane in the configured next-lanes\n" +
			"([next].lanes in config.toml, default ready + in-progress), with every\n" +
			"dependency already in the done lane and no start date still ahead, in\n" +
			"canonical order.\n\n" +
			"A task whose `start` has not come is left out until it does (`furrow set\n" +
			"--start`), and one stderr line counts those the read would list otherwise\n" +
			"(`note: N task(s) held back by a start date …`). The date is not read in the\n" +
			"lanes [start].ignore_lanes names, in-progress by default, so a task begun\n" +
			"early stays here.\n\n" +
			"On a board that has declared at least one epic, the result is ALSO scoped to\n" +
			"the repo's ACTIVE epics, plus tasks filed under no epic — the active epics'\n" +
			"first, then the tasks ASSIGNED to the repo (below; whatever epic they\n" +
			"are filed under), then the unfiled pile. An active epic is the repo's while\n" +
			"it has unfinished work there (its `slot_repos`, `furrow epic --help`). With no\n" +
			"such epic the result is deliberately EMPTY apart from the assigned tasks\n" +
			"(exit 0, and a stderr note that counts the actionable tasks it left out,\n" +
			"unfiled ones apart from other epics' members). The note says what changes\n" +
			"that, as lint's epic-no-active does: an epic to move into the active lane\n" +
			"(`furrow epic move`), an active one that is all done, to close or to give its\n" +
			"next task, tasks no open epic holds, to file under one, or, with no work left,\n" +
			"a task to add — and first an epic to add, where none is open. While an active\n" +
			"epic hands out nothing, a note says why in the words of `furrow revisit\n" +
			"--epics`: it is stuck, waits for a date, or is all done; or it is empty, with\n" +
			"no task filed under it. The scope\n" +
			"is next's definition, not a silent filter: when it leaves actionable tasks\n" +
			"out (members of other epics), one stderr line counts them (`note: N\n" +
			"actionable task(s) in other epic(s) hidden …`) and names --all-epics as the\n" +
			"escape, so a scoped read is never mistaken for the whole board. A due date\n" +
			"that has arrived, and a start date that has passed, are noted on stderr\n" +
			"(`note: N due (M OVERDUE), K past the start date`), never folded into the\n" +
			"rows. -e <epic> reads one epic explicitly (strict — no\n" +
			"unfiled carve-out), with ls's stderr notes on the open members the repo\n" +
			"scope hides, and --all-epics ignores the scope entirely; a board with\n" +
			"no epics at all is not participating and behaves classically. Use --repo to\n" +
			"restrict to a repo (a unique short name works) and --label to AND a tag\n" +
			"filter on top. An empty result is healthy (nothing to pick up right now) and\n" +
			"exits 0 — the same contract as ls/revisit. When it is empty while tasks with\n" +
			"every dep done wait in an open lane next does not read (inbox, backlog), one\n" +
			"stderr line counts them by lane and names `furrow move <id> ready`. A terminal\n" +
			"lane in [next].lanes is never read, and that line never names it.\n\n" +
			"The repo scope of next asks which checkout WORKS a task, not where it\n" +
			"belongs. A task with an assignee repo (`assignee_repo`; `furrow set\n" +
			"--assignee-repo`) is in that repo's next and in no other, whatever its\n" +
			"`repos` say, so two checkouts never pick up the same task; a task with\n" +
			"none is in the next of every repo it belongs to. In its assignee repo\n" +
			"the task passes the active-epic scope — the hand-off names the checkout,\n" +
			"whatever epic the task is filed under — and is listed after the active\n" +
			"epics' tasks, so a hand-off never outranks the plan. `ls -r` and every\n" +
			"other read keep asking where a task belongs, and when this rule leaves a\n" +
			"task of the read's repo out, one stderr line counts them (`note: N\n" +
			"actionable task(s) of <repo> left to another repo's next …`). `furrow\n" +
			"brief` lists the tasks DELEGATED to the repo (assigned to it, belonging to\n" +
			"another); `-q is:delegated` selects delegated tasks in any read.\n\n" +
			"--lanes <csv> overrides which lanes count as \"now\" for THIS call only,\n" +
			"leaving [next].lanes in config untouched (non-destructive): `next --lanes\n" +
			"backlog,ready` surfaces a no-dependency backlog task you could start now\n" +
			"without first promoting it. The rest of the test is unchanged, so --lanes\n" +
			"REPLACES which lanes qualify for this call (not adds to them), never what\n" +
			"\"ready\" means; an unknown lane is exit\n" +
			"2 with the configured lanes in candidates (like --lane), and so is a terminal\n" +
			"one, which next never reads (`furrow ls --lane <lane>` lists it). --json's\n" +
			"why.in_next_lane names the lane each task matched, so a --lanes-included one is\n" +
			"distinguishable.\n\n" +
			"-q ANDs a typed query onto the actionable set — the same language as `ls -q`\n" +
			"(qualifiers, dates, has:/no:, is:, graph edges, free text over a task's text) —\n" +
			"so `next -q 'value:>=4'` is \"what can I pick up now that is worth a lot\".",
		Example: "  furrow next               # what to pick up now (active epic + unfiled)\n" +
			"  furrow next -n1 --json    # just the top task, with a reason\n" +
			"  furrow next -e travel     # one epic explicitly, active or not\n" +
			"  furrow next --all-epics   # ignore the active-epic scope\n" +
			"  furrow next --lanes backlog,ready   # replace the lanes considered, for this call\n" +
			"  furrow next -q 'value:>=4 -label:chore'   # ready AND worth it\n" +
			"  furrow next -r furrow -l bug",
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
			tasks, held, err := a.NextAndHeld(o)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, a, o, len(tasks)); err != nil {
				return err
			}
			hintUnmatchedIDs(a, o)
			if o.Epic != "" {
				hintHiddenByRepo(cmd, a, o)
			} else {
				// A draft handed to this read's repo (an assignee repo and no
				// repos) is in the read, not hidden by its scope.
				hintHiddenDrafts(o, func(d app.QueryOpts) ([]core.Task, error) {
					drafts, err := a.Next(d)
					return slices.DeleteFunc(drafts, func(t core.Task) bool { return o.AssignedHere(&t) }), err
				}, lsDraftsRemedy)
			}
			hintCapped(len(tasks), f.limit, "", func() (int, error) {
				u := o
				u.Limit = 0
				all, err := a.Next(u)
				return len(all), err
			})
			hintEpicScope(cmd, a, o, tasks)
			hintOutsideNextLanes(cmd, a, o, tasks)
			noteHeldByStart(cmd, held)
			hintWorkedElsewhere(cmd, a, o)
			hintDue(a, o)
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
	cmd.Flags().BoolVar(&allEpics, "all-epics", false, "ignore the active-epic scope and consider the whole board")
	cmd.Flags().StringArrayVar(&lanes, "lanes", nil, "override [next].lanes for THIS call (OR; comma-separated or repeated; an unknown or a terminal lane = exit 2 + candidates); config untouched")
	addQueryFlag(cmd, &queryStr)
	return cmd
}

// terminalNextLanes refuses a --lanes that names a terminal lane. `next` hands
// out nothing from one whatever [next].lanes says, so the read would be empty
// about a lane that may hold tasks. An unknown lane is left to app.Next, whose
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
// two usages and the fallback rule (staleDaysOr) cannot drift apart.
func addStaleDaysFlag(cmd *cobra.Command, p *int) {
	cmd.Flags().IntVar(p, "stale-days", 0, "days without update before stale (default: config [revisit].stale_days; 0 disables)")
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
		Short: "One-shot session-orient read: due and start-passed bands, active epics, next picks (bodies with --json), blocked, revisit, drafts",
		Long: "Answer \"where am I?\" in ONE process at session start — the next → show read\n" +
			"folded into a single process (brief never touches git: run `furrow sync` first\n" +
			"on a shared board):\n" +
			"\n" +
			"  furrow sync && furrow brief    # orient on a shared board\n" +
			"  furrow brief --json            # the same sections, the picks with bodies\n" +
			"\n" +
			"Scope with -r/-l like every read; human mode is a compact dashboard without\n" +
			"bodies (prose is --json's payload). Read-only: it never touches git — run\n" +
			"`furrow sync && furrow brief` to orient on a shared board.\n" +
			"\n" +
			"-e <epic> orients on one epic, active or not: next reads it as `next -e` does,\n" +
			"every section of tasks holds its members alone, `active_epics` is that epic\n" +
			"whatever its lane, and `revisit` counts that epic alone. `drafts` and `lint`\n" +
			"stay the board's. stderr counts the open members the repo scope hides, as\n" +
			"`ls -e` does.\n" +
			"\n" +
			"Each section keeps the contract of the command it summarizes. They follow, one\n" +
			"paragraph per --json key, in the order the read prints them.\n" +
			"\n" +
			"`due_now` LEADS the read — {overdue, today}, longest-overdue first, board-wide\n" +
			"as to epics and lane-filter-free (dated work is usually parked outside the\n" +
			"focus; a date is the one thing on the board that EXPIRES), omitted when\n" +
			"nothing has arrived, and on a board with epics its human header says so\n" +
			"(`due (N, every epic):`) because the next band below IS scoped — a row next\n" +
			"cannot hand out under this read's scope says which scope keeps it out:\n" +
			"`outside next: assignee-repo <owner/repo>` (another repo's checkout works it),\n" +
			"`repo <owner/repo>` or `draft` (the band ignores the board's repo scope; next\n" +
			"does not), else `epic <id>` or `unfiled` (nothing active).\n" +
			"\n" +
			"`start_passed` = the tasks whose start date has passed and that still sit in\n" +
			"a lane that reads one (not the done lane or [start].ignore_lanes): the rows,\n" +
			"the scope and the header of due_now, longest-passed first ([] when none). A\n" +
			"task due_now holds is not repeated here. `furrow lint --code start-passed`\n" +
			"says what each can do next.\n" +
			"\n" +
			"`active_epics` = the epic(s) in the active lane, which next scopes to, with their member\n" +
			"roll-up (epics_declared tells a non-participating board apart from \"nothing\n" +
			"active, so next is deliberately empty\").\n" +
			"\n" +
			"`next` = the top -n actionable tasks WITH their bodies (show's `body` — the\n" +
			"follow-up read folded in). next's predicate decides which, and stderr counts, as\n" +
			"next does, the tasks it leaves out for a start date or for another repo's\n" +
			"checkout, and, when nothing is actionable, the ones the active-epic scope hides\n" +
			"and the ones waiting in a lane next does not read. Beside it: next_total, the\n" +
			"uncapped count, so the cap never hides the queue size, and next_hidden, what\n" +
			"the cap dropped per lane WITH the ids (omitted when nothing was; the human band\n" +
			"prints them as one … row per lane under the picks): canonical order lists\n" +
			"in-progress after ready, so with -n or more ready tasks the cap drops the work\n" +
			"already in flight FIRST — \"1 in-progress hidden\" is the line that stops a\n" +
			"session from starting a second task beside the one it left open, and the ids are\n" +
			"what tell a hidden row from the one the due band flagged without re-reading\n" +
			"(`furrow next` lists them all).\n" +
			"\n" +
			"`delegated` = every task delegated to this read's repo (its assignee repo is\n" +
			"this repo and it belongs to another; `furrow next --help`) in any OPEN lane,\n" +
			"whatever its epic, each an ls row plus epic_title — next hands out the\n" +
			"actionable ones after the focus, and this list is what neither -n nor a lane\n" +
			"next does not read hides ([] when none; the human band is printed only when\n" +
			"there is one, ★ on a row next can hand out, each row ending with where the\n" +
			"task belongs and its epic: `(<repos>) epic <epic id> <title>`, or `unfiled`).\n" +
			"\n" +
			"`blocked` = next-lane tasks with an unsatisfied dep and their blocked_by\n" +
			"(started or queued work that plain `next` deliberately hides; its repo scope\n" +
			"is next's, so a task another repo works is not here), beside blocked_total,\n" +
			"the same count over every OPEN lane, so the band's own lane filter never reads\n" +
			"as \"nothing on this board is stuck\".\n" +
			"\n" +
			"`revisit` = the summary sync reports ({stale, epic-stuck, …} id arrays, what\n" +
			"the human line counts), with every array there ([] when none).\n" +
			"\n" +
			"`drafts` = the repo-less count, board-wide by definition (a draft has no repo,\n" +
			"so no scope can own it).\n" +
			"\n" +
			"`lint` = sync's error-count ride-along (omitted when clean).",
		Example: "  furrow sync && furrow brief   # session start, one orientation read\n" +
			"  furrow brief --json -n1       # just the top pick, with its body\n" +
			"  furrow brief -r furrow\n" +
			"  furrow brief -e travel        # one epic, active or not",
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
			noteHiddenByRepo(cmd, o, b.HiddenByRepo)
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
		wantUsage("limit", "how many next picks to include, bodies attached (0 = all; next_total is never capped)"))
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
		Short: "List tasks (or, with --epics, epics) due a second look, each with the signal that says why",
		Long: "List the tasks worth a fresh judgment, the read-only counterpart to\n" +
			"`next`. An open task surfaces when it is a draft (no repo), an estimate is unset\n" +
			"(value/effort), it has gone stale (no update within [revisit].stale_days,\n" +
			"and no start date still ahead in a lane [start] reads),\n" +
			"or a dependency is already done. Every row ends `← code: detail` (several\n" +
			"signals joined by `; `) — `dep-done: dep t-xxxx is done` names the ONE dep\n" +
			"that closed, not all of them; the task may still be blocked. --json/--ndjson\n" +
			"attach the same reasons per task as a `signals` array so an agent can fix\n" +
			"them with the setters (repo/value/effort/dep); this command never mutates.\n" +
			"Drafts surface regardless of the board scope. An empty result is healthy\n" +
			"and exits 0. Use --repo to restrict to a repo, --lane to the tasks of some\n" +
			"lanes, and --stale-days to override the staleness window (0 disables it).\n\n" +
			"A terminal lane is out of this read: finished or parked work has nothing to\n" +
			"re-weigh, and --lane with one is exit 2. A parked lane the board names in\n" +
			"[revisit].watch_lanes is the exception, watched for the two signals that say a\n" +
			"wait may be over: dep-done, and stale unless the wait has a clock of its own —\n" +
			"a start or a due still ahead in a lane [start] or [due] reads, or a dependency\n" +
			"this read still reads (one frozen in a lane it does not watch never reports\n" +
			"back, so it holds nothing back). Answer a stale one with `furrow note <id>\n" +
			"\"still waiting\"`: `updated` advances, stale stays off until the next window,\n" +
			"and the body keeps the record. dep-done stays, as on an open task, until the\n" +
			"task leaves the lane or the edge is pruned (`furrow tidy --done-deps`).\n" +
			"`furrow lint`'s reconcile-gap reads the same lanes.\n\n" +
			"--epics lists the EPICS with a signal instead — the four epic codes\n" +
			"(epic-all-done, epic-stuck, epic-stale, epic-dep-done)\n" +
			"that `sync` and `brief` count — one row per epic ending the same\n" +
			"`← code: detail`, and in --json/--ndjson the epic record plus the same\n" +
			"`signals` array (an array of epics, never mixed with task rows: the two\n" +
			"are different entities). It honors -r, -n and --stale-days (epic-stale)\n" +
			"and refuses the task-shaped filters -q/-l/-e/--lane (exit 2; --lane names\n" +
			"task lanes).\n\n" +
			"The two member signals name a state someone can act on. epic-all-done:\n" +
			"every member is in the done lane, whether or not the epic is active — ask\n" +
			"for the close, or, for a permanent epic that was opened for work, move it\n" +
			"back to the standing lane (the detail prints the commands). A member in\n" +
			"[epic].dropped_task_lanes does not count, in either signal, and an epic\n" +
			"whose members were all dropped is all done too: its detail names every\n" +
			"closed lane, since `epic done` files an epic as finished. Archived tasks\n" +
			"count as members where `furrow epic --help` says. epic-stuck: an\n" +
			"epic `next` reads (one in the active lane) holds unfinished members and\n" +
			"hands out none — open members with none actionable, or no open member while\n" +
			"some sit parked outside the done lane. It is the `stuck` flag epic ls /\n" +
			"epic show / ls --tree / brief print. With open\n" +
			"members, epic-stuck's detail names the first three that wait on neither a\n" +
			"dep nor a start date, and counts the rest (`only the lane holds t-a, t-b,\n" +
			"t-c, +2 more`): `furrow move <id> ready` makes one actionable. A detail that\n" +
			"names none means every open member waits on a dep or on its start date.\n" +
			"An epic that is neither all-done nor stuck\n" +
			"stays quiet: one waiting its turn (open, not active) is supposed to hold\n" +
			"unstarted work, and for the same reason its open members are left out of\n" +
			"the stale count `brief` reports and `sync --json` carries\n" +
			"(brief's line says how many it left out — `N more in epics waiting their\n" +
			"turn`; this read and `-q is:stale` still list them; a member in a\n" +
			"[revisit].watch_lanes lane is counted whatever its epic is doing — it\n" +
			"waits on something outside the epic). An epic in the standing lane raises neither\n" +
			"signal, nor does an epic that waits for a date (`furrow epic show --help`).\n" +
			"epic-dep-done, which an all-done epic never has, names each dep with\n" +
			"its lane (`e-a [achieved], e-b [dropped]`): what comes next depends on\n" +
			"whether that work was finished or dropped. While [epic.lanes] has a mistake,\n" +
			"epic-all-done and epic-dep-done are left out, here and in the counts, and a\n" +
			"stderr note names the keys at fault.\n\n" +
			"-q ANDs a typed query onto the surfaced set — the same language as `ls -q`\n" +
			"— narrowing WHICH flagged tasks come back (`revisit -q 'label:cli'`); a\n" +
			"task still needs at least one revisit signal to appear. Within -q,\n" +
			"is:stale uses this call's staleness window (--stale-days included), so the\n" +
			"flag and the query share one threshold. is:stale is the age test alone: a\n" +
			"task whose start is still ahead, or a watched parked task whose wait has its\n" +
			"own clock, matches it without carrying the stale signal.",
		Example: "  furrow revisit                 # everything worth a fresh look\n" +
			"  furrow revisit --json -n5\n" +
			"  furrow revisit --epics         # the epics with a signal (stuck, all done, …)\n" +
			"  furrow revisit -q 'label:cli'  # only the flagged tasks tagged cli\n" +
			"  furrow revisit --stale-days 7  # tighter staleness window",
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
	cmd.Flags().BoolVar(&epics, "epics", false, "list the epics with a signal instead of tasks (the epic-* codes sync and brief count)")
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
		Short: "Summarize the board: counts by lane, repo, and label",
		Long: "Aggregate the tasks in scope into distributions — total, drafts, unlabeled,\n" +
			"and counts by lane (a complete histogram in configured lane order), by repo,\n" +
			"and by label (the used vocabulary, most-used first). It honors the same\n" +
			"--lane/-l/-r scope as `ls`, so a bare `stats` describes THIS repo's slice;\n" +
			"`stats --all-repos` describes the whole board — the call that learns the\n" +
			"label/repo vocabulary before guessing a -l/-r value. --json/--ndjson emit one\n" +
			"object; an all-zero board is a clean result (exit 0).\n\n" +
			"The counts by label need not add up to the total, nor do the counts by repo:\n" +
			"a task with two labels is in two rows, and a task with none is in no row.\n" +
			"`unlabeled` counts the tasks with no label, under every filter the counts by\n" +
			"label follow. `drafts` counts the tasks with no repo; a draft is in no repo\n" +
			"scope, so `drafts` ignores the board's scope and -r and follows the other\n" +
			"filters. Read the counts per label and per repo here, not from\n" +
			"`ls --json | jq`: `.labels[]` and `.repos[]` yield nothing for an empty array,\n" +
			"so a jq group_by leaves those tasks out and still exits 0.\n\n" +
			"-q ANDs a typed query onto the scope — the same language as `ls -q` — so\n" +
			"the distributions describe the QUERIED slice: `stats -q is:stale` is the\n" +
			"shape of the stale board, `stats -q 'no:effort'` where the unestimated\n" +
			"work sits.\n\n" +
			"--since/--until window by the updated timestamp (a bare\n" +
			"YYYY-MM-DD, or a full RFC3339 instant; a bare --until includes the whole\n" +
			"day) AND add a `window` section reporting the FLOW inside those bounds:\n" +
			"the ids created there and the ids closed there (counts are the lengths).\n" +
			"Flow membership is decided by `created`/`closed` alone — a task closed in\n" +
			"the window and touched after it still counts — and the scan unions the\n" +
			"archive store, so an archive sweep cannot deflate `closed_ids`. That section\n" +
			"answers \"what did this window create and close\" with ids, so a count\n" +
			"claimed in prose is checked against `stats --all-repos --since <t0>`.",
		Example: "  furrow stats               # this repo's board at a glance\n" +
			"  furrow stats --all-repos --json  # whole-board counts + full label/repo vocab\n" +
			"  furrow stats -q is:stale   # where the stale work sits\n" +
			"  furrow stats --all-repos --since 2026-08-02 --json   # today's created/closed flow\n" +
			"  furrow stats --lane inbox,backlog",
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
		// stats' window MEANS more than ls's: besides filtering by updated it
		// adds the created/closed flow section, which the canonical line
		// cannot claim.
		wantUsage("since", "window on/after this date (YYYY-MM-DD or RFC3339): filters by updated and adds the created/closed flow section"),
		wantUsage("until", "window on/before this date (YYYY-MM-DD includes the whole day, or RFC3339): the flow window's other bound"))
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
		Short: "Full-text search over every task's title, checklist, refs and body",
		Long: "Search every task's text — its title, each checklist item, each ref, then\n" +
			"its Markdown body — for a case-insensitive substring, in canonical order,\n" +
			"honoring the same --lane/-l/-r scope and -n limit as `ls` (so a bare `search`\n" +
			"stays within this repo's board; --all-repos searches the whole board). Epics are\n" +
			"searched by `furrow epic search`. Each hit reports the first field that\n" +
			"matched (title, checklist, refs or body) and a one-line snippet: a title,\n" +
			"checklist item or ref whole, a body as an excerpt with the term in context;\n" +
			"--json/--ndjson emit the full task plus matched_field and snippet, so an\n" +
			"agent skips the `grep .furrow` dance. Without --all-matches, a title,\n" +
			"checklist or ref hit never reads the body. Several words are one literal\n" +
			"phrase. An empty result is healthy (exit 0), not a miss — the same\n" +
			"contract as ls/next/revisit.\n\n" +
			"--all-matches lists each hit's matches, not only the first: the\n" +
			"title, each checklist item and each ref that holds the term, then each\n" +
			"body line a match starts on, under the Markdown heading path in force\n" +
			"there (`## Plan B › ### Measured`; a match on a heading line ends the path\n" +
			"with that heading). The body's own title heading is left out of every\n" +
			"path. When that heading reads `# <title>` and the title holds the term, a\n" +
			"match on the heading line is not listed, because the title's match shows\n" +
			"the same text; a match whose text runs on into the next line is still\n" +
			"listed. A `#` line inside a code fence or an HTML comment is not a\n" +
			"heading. A hit prints its id and title, then its matches, under one\n" +
			"`field › path` line for each run of matches that share both;\n" +
			"--json/--ndjson add a matches array of {field, headings, snippet},\n" +
			"headings always an array. The body is read even for a title hit. -n still\n" +
			"counts tasks, not matches.\n\n" +
			"--regex reads the term as an RE2 pattern over the same fields, still\n" +
			"case-insensitive unless the pattern clears it with (?-i): `\\bB\\b` finds B\n" +
			"standing alone rather than inside BGM (\\b is ASCII — beside kana, kanji or a\n" +
			"space is a boundary, beside a letter, digit or _ is not), and\n" +
			"`2026-11-21|11/21` finds both spellings of a date in one read. `.` stops at\n" +
			"a newline; (?m) makes ^ and $ line anchors. A pattern that matches the\n" +
			"empty string would match every task and is exit 2, as an empty term is.\n\n" +
			"-q ANDs a typed query onto the hits — the same language as `ls -q` — so\n" +
			"`search sync -q 'is:open label:cli'` greps only the open cli-tagged tasks.\n" +
			"(A bare `-q` free-text term IS this search without --regex: `ls -q foo`\n" +
			"finds what `furrow search foo` finds. `-q` never takes a pattern; `search`\n" +
			"remains the command that reports match field + snippet, and the term\n" +
			"argument stays required.)\n\n" +
			"--archived searches the sibling archive store INSTEAD of the hot board —\n" +
			"the same meaning it has on ls/show, so digging up why something was done\n" +
			"stops falling back to grepping .furrow/archive/bodies by hand. -q's graph\n" +
			"refs then bind against the archive snapshot alone — the boundary\n" +
			"`furrow ls --help` spells out under --archived.\n\n" +
			"A search counts on stderr the hits it left in three places it did not\n" +
			"read, one note per place, each over the whole board: the tasks the repo\n" +
			"scope hid (a draft keeps its own note), the other task store (the\n" +
			"archive, or under --archived the hot board) and the epics (`furrow epic\n" +
			"search`). Each count keeps the read's other filters, but the epic count\n" +
			"keeps only -l, and --lane, -e or -q, which ask about tasks, leave it out. An\n" +
			"empty result with no note therefore means that, under the read's other\n" +
			"filters, no task on the board, hot or archived, holds the term in a\n" +
			"searched field, and that no epic does either unless --lane, -e or -q left the\n" +
			"epics out. Neither `search` nor `epic search` reads an asset (a file `furrow\n" +
			"attach` copied into .furrow/bodies/assets/), even a text file, and no\n" +
			"note counts one.",
		Example: "  furrow search teatest\n" +
			"  furrow search \"single marshaller\" --json\n" +
			"  furrow search sync --lane backlog -n5\n" +
			"  furrow search sync -q 'is:open label:cli'   # only open cli-tagged hits\n" +
			"  furrow search --regex '\\bB\\b'               # B standing alone, not inside BGM\n" +
			"  furrow search --regex '2026-11-21|11/21'    # one date, two spellings\n" +
			"  furrow search handover --all-matches       # each hit's matches, under their headings\n" +
			"  furrow search attach --all-repos  # whole board, not just this repo\n" +
			"  furrow search reslice --archived  # the retired tasks, not the hot board",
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
			run, err := a.NewSearchRun(strings.Join(args, " "), regex)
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
			// The same hidden-drafts disclosure as ls/next. Search has no --drafts
			// flag, so the adapter re-runs the search drafts-only and the remedy
			// names the escape hatch search does have (--all-repos).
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
			}, "furrow search ... --all-repos includes them")
			total := uncappedCount(len(hits), f.limit, func() (int, error) {
				u := o
				u.Limit, u.AllMatches = 0, false
				return run.Count(u)
			})
			hintSearchOutsideScope(run, o, total)
			hintCapped(len(hits), f.limit, "", total)
			hintSearchOtherStores(others)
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
