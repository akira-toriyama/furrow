package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

func newLsCmd() *cobra.Command {
	var (
		f          filterFlags
		all        bool
		drafts     bool
		sortBy     string
		reverse    bool
		tree       bool
		actionable bool
		blocked    bool
		queryStr   []string
	)
	cmd := &cobra.Command{
		Use:     "ls [<epic>]",
		Aliases: []string{"list"},
		Short:   "List tasks (open only by default; canonical lane->priority->id order), or group them by epic with --tree",
		Long: "List tasks in canonical lane->priority->id order (or reordered with\n" +
			"--sort). --since/--until window by the updated timestamp (a bare\n" +
			"YYYY-MM-DD, or a full RFC3339 instant; a bare --until includes the whole\n" +
			"day). --sort reorders by updated|created|value|effort (newest/highest\n" +
			"first; --reverse flips it, and an unset value/effort stays last either\n" +
			"way); with --sort, -n takes the top N of the sorted set. With no --lane, the\n" +
			"open tasks of every lane are listed, the parked lanes included, and the\n" +
			"default -n is every row. A task is open until it is closed, and it is\n" +
			"closed exactly while it sits in the done lane.\n\n" +
			"--all adds the closed tasks (`furrow epic ls` has the same default and the\n" +
			"same flag). Without it, a closed task is listed only when the read names\n" +
			"it: --archived, the done lane in --lane or in -q lane:, a -q term on the\n" +
			"closed state (is:closed, is:open, closed:, has:closed, no:closed), or -q\n" +
			"id:. When the default hides rows, stderr counts them (`note: N closed\n" +
			"task(s) hidden`).\n\n" +
			"The board's repo scope applies: in a checkout the board scopes to a repo, a\n" +
			"bare `ls` lists that repo's tasks, -r reads another repo instead, and\n" +
			"--all-repos reads the whole board. Stderr counts what the scope or -r hid:\n" +
			"the drafts (`note: N draft(s) hidden`), then the tasks of other repos\n" +
			"(`note: N task(s) outside <repo> hidden`). Each of the three notes counts\n" +
			"what its own flag adds to this read, under the read's other filters, so a\n" +
			"listing with none of them is all the board holds under those filters.\n\n" +
			"Every row carries a one-character state glyph: ★ actionable (a next lane,\n" +
			"every dep done — ready to pick up; `furrow next` additionally scopes to the\n" +
			"active epic, so ★ is a superset of what next hands you), ✓ done, ~ parked\n" +
			"(a terminal lane that is not done), · open but not available. Filter on it\n" +
			"with --actionable (only ★) or --blocked (only rows with an unsatisfied\n" +
			"dependency); both AND with --lane/-l/-r — e.g. `--lane ready --blocked` is the\n" +
			"ready rows that are actually stuck. -e <epic> keeps only that box's members\n" +
			"(strict: the unfiled pile needs `-q no:epic`, not a box name).\n" +
			"--json/--ndjson add actionable and blocked_by to each row. A dated row\n" +
			"carries `due <when>` (or `overdue …`) in its title cell, and a repeating\n" +
			"row a bare `repeats` beside it — every human view that renders a task as a\n" +
			"task carries that tag, since closing such a row writes another task.\n\n" +
			"--tree groups the rows by epic instead of a flat table, in `epic ls`'s\n" +
			"order: the active epic first, then pinned open epics, then open epics by\n" +
			"id, then closed ones, then the unfiled group — or a single box's group\n" +
			"when an <epic> argument is given. Every filter\n" +
			"still applies, and the grouping is built over what matched, so --tree\n" +
			"never shows fewer tasks than the same flags without it. With --tree, -n\n" +
			"caps the number of GROUPS (never the tasks: truncating mid-group would\n" +
			"amputate members from a box it did show). Each group carries the epic's\n" +
			"member progress ({done,total}, counted over the FULL board so a filter\n" +
			"can't under-count the box) and a stuck flag (the box is one `next` reads,\n" +
			"holds unfinished members and hands out none — `furrow revisit --help`\n" +
			"has the rule). --json nests tasks under their group and adds\n" +
			"`actionable` + `blocked_by` to each node; --ndjson streams one whole\n" +
			"group per line.\n\n" +
			"--archived lists the archive store INSTEAD of the hot board, and either\n" +
			"store is ONE snapshot to -q's graph refs. A task ref must be a task the\n" +
			"snapshot holds or a dep its tasks carry (blocks: and ancestor-of: read\n" +
			"the named task's own deps, so only the former; else details.outside);\n" +
			"anything else is exit 2 with details.missing, and where the other store\n" +
			"knows the id, details.archived / details.live / details.carried_elsewhere\n" +
			"and the read that sees it. An edge into the other store dangles: on the\n" +
			"live board it is lint's dep-missing, the dependent's blocked_by still\n" +
			"lists it and next withholds it, and the walks stop there — blocks:<a task\n" +
			"whose only dep is archived> is empty, descendant-of:/ancestor-of: never\n" +
			"cross, as `show --archived` renders such a dep [?]. Reach the far end\n" +
			"with `show <id> --archived`, and the archived tasks that wait on a live\n" +
			"id with `ls --archived -q 'depends-on:<id>'`. The one read over both\n" +
			"snapshots is `stats --since/--until`'s window: it resolves refs against\n" +
			"both and walks the union's edges, while its distributions stay the hot\n" +
			"board's and refuse what ls refuses.",
		Example: "  furrow ls                 # this repo's board, canonical order\n" +
			"  furrow ls --lane ready --json\n" +
			"  furrow ls --lane inbox,backlog     # comma = OR within a field\n" +
			"  furrow ls -l bug -r furrow\n" +
			"  furrow ls --all-repos     # the whole board, not just this repo\n" +
			"  furrow ls --since 2026-07-08   # touched on/after a date\n" +
			"  furrow ls --sort value -n5     # top 5 by value\n" +
			"  furrow ls --drafts        # only repo-less draft tasks\n" +
			"  furrow ls --actionable    # only ★ — board-wide, unlike `furrow next`'s focus\n" +
			"  furrow ls --lane ready --blocked   # ready rows that are actually stuck\n" +
			"  furrow ls -q 'is:actionable value:>=4'   # typed query (see -q below)\n" +
			"  furrow ls -q 'label:cli,dx updated:>=-2w'\n" +
			"  furrow ls --all           # closed tasks too\n" +
			"  furrow ls --lane done --sort updated -n5   # the five most recently closed\n" +
			"  furrow ls -e travel       # only that box's members\n" +
			"  furrow ls --tree          # the board grouped by epic, ★ = ready now\n" +
			"  furrow ls --tree e-k3m9p   # just that box's group",
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("tree") {
				return cobra.MaximumNArgs(1)(cmd, args)
			}
			if len(args) > 0 {
				// A bare `ls <epic>` read as an unknown subcommand, naming
				// neither flag that takes a box.
				return core.Validationf("", "`ls` takes a box only with --tree: `ls --tree %s` prints that box's group, `ls -e %s` lists its members", args[0], args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// --all-repos beside --drafts changes nothing (--drafts already
			// bypasses the scope), so only -r is refused.
			if drafts && cmd.Flags().Changed("repo") {
				return core.Validationf("", "--drafts cannot be combined with -r/--repo (a draft has no repo)")
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Lane, o.Limit, o.Drafts = joinOrFilter(f.lane), f.limit, drafts
			o.Sort, o.Reverse, o.Archived = sortBy, reverse, f.archived
			o.Actionable, o.Blocked = actionable, blocked
			o.Query = joinQuery(queryStr)
			if err := f.window(cmd, &o); err != nil {
				return err
			}
			// Open only, unless the read asks for closed tasks: --all, or a
			// filter that names them.
			o.OpenOnly = !all && !a.NamesClosed(o)
			if tree {
				root := ""
				if len(args) == 1 {
					root = args[0]
				}
				groups, err := a.Tree(o, root)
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
				hintLsHidden(o, a.List)
				hintCapped(len(groups), f.limit, "groups", func() (int, error) {
					u := o
					u.Limit = 0
					all, err := a.Tree(u, root)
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
		want("epic"), want("archived"), want("since"), want("until"))
	cmd.Flags().BoolVar(&all, "all", false, "include closed tasks")
	cmd.Flags().BoolVar(&drafts, "drafts", false, "list only drafts (tasks with no repo); bypasses the board scope")
	cmd.Flags().StringVar(&sortBy, "sort", "", "reorder by updated|created|value|effort (default: canonical lane->priority->id)")
	cmd.Flags().BoolVar(&reverse, "reverse", false, "reverse the --sort direction (oldest/lowest first; unset value/effort stay last)")
	cmd.Flags().BoolVar(&tree, "tree", false, "group the rows by epic (★ = actionable now); with an <epic> argument, just that box's group")
	cmd.Flags().BoolVar(&actionable, "actionable", false, "only ★ rows (a next lane, every dep done) — board-wide, so a superset of 'furrow next', which also scopes to the active epic; ANDs with --lane/-l/-r")
	cmd.Flags().BoolVar(&blocked, "blocked", false, "only tasks with an unsatisfied dependency (a non-empty blocked_by); ANDs with --lane/-l/-r")
	addQueryFlag(cmd, &queryStr)
	// A task cannot be both actionable (all deps done) and blocked (a dep undone),
	// so combining them would always be empty — refuse it rather than mislead.
	cmd.MarkFlagsMutuallyExclusive("actionable", "blocked")
	return cmd
}

// addQueryFlag registers the -q/--query typed-query flag — the ONE registrar
// for it, so no command can drift on what the query language is. The evaluator
// is equally shared (app.queryPred), so wiring a new command is exactly this
// call plus setting QueryOpts.Query.
func addQueryFlag(cmd *cobra.Command, p *[]string) {
	cmd.Flags().StringArrayVarP(p, "query", "q", nil,
		"typed query (GH-Projects style): field:value, comma=OR, -=NOT, has:/no:, "+
			"is:actionable|blocked|stale|open|closed|draft|unfiled|unlaned|overdue, "+
			"ordinals+dates with >=,<,.. (updated:>=-2w), graph epic:/follows:/depends-on:/blocks:/descendant-of:/ancestor-of:, "+
			"free text over title, checklist, refs and body; quote a value as '…' or \"…\" to keep spaces, commas and colons "+
			"(the other quote char may sit inside; there is no escape); ANDs with the other filters; repeated -q ANDs the queries")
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
	var backlinks, noBody bool
	var f filterFlags
	cmd := &cobra.Command{
		Use:   "show <id>...",
		Short: "Show tasks or epics with metadata and markdown body (batch-friendly)",
		Long: "Show one or more tasks' metadata and Markdown body in a single read, in\n" +
			"input order. --json is ALWAYS an array, one element per found id (a single\n" +
			"id is a one-element array); --ndjson emits one task per line at any arity;\n" +
			"the human output separates tasks with a --- line. --no-body omits the body\n" +
			"(the body_text key in JSON) — the lean metadata-only read for agents. When\n" +
			"some ids are missing, the found tasks are still emitted (a total miss is\n" +
			"[]) and the not-found error (exit 1) carries details.missing, plus\n" +
			"details.archived for the ids the archive holds, so a partial read is never\n" +
			"wasted.\n" +
			"A checklist prints its tally (checklist: N/M) and then one row per item,\n" +
			"each led by its zero-based index — the position `furrow check` takes, so\n" +
			"the number beside a row is the argument that ticks it (--json carries no\n" +
			"index: the array position is the index).\n" +
			"deps and epic NAME what they point at rather than repeating a bare id.\n" +
			"The deps line leads with an N/M tally counting the deps in the board's\n" +
			"done lane, which it names (so a board that renamed the lane reads\n" +
			"\"1/2 shipped\") — all of them there is what lets the task move — and then\n" +
			"one row per dep in `furrow dep --list`'s own shape:\n" +
			"id  [lane]  title, or [?] for an id this store cannot resolve (lint's\n" +
			"dep-missing). The epic line carries the box's title, annotated (closed)\n" +
			"when it is one. Under --archived both answer from the ARCHIVE SNAPSHOT\n" +
			"alone, so they agree with `furrow ls --archived`: a dep still in the live\n" +
			"store is outside that snapshot and reads [?]. The box title resolves on\n" +
			"both reads, since boxes are never archived.\n" +
			"The two surfaces divide it this way: the HUMAN output resolves edges\n" +
			"for legibility, while JSON keeps the ids plus the one CONCLUSION a\n" +
			"caller cannot compute from a single read. So --json adds actionable and\n" +
			"blocked_by — the two derived keys `furrow ls --json` has always carried,\n" +
			"computed by the same helper, which makes --no-body --json key-for-key an\n" +
			"ls row — and NOT a resolved dep array: `furrow dep --list --json` is that\n" +
			"shape, and a dep's title and lane are one `show <deps...> --no-body\n" +
			"--json` away. --no-body trims the PROSE and, with it, handed_on_to\n" +
			"(below), never the facts the index holds.\n" +
			"A CLOSED occurrence of a repeating series names the one its close handed\n" +
			"the rule on to: `repeat:   handed on to <id>  [lane]  title`, and --json's\n" +
			"handed_on_to {id, title, lane} — always present beside body_text, null\n" +
			"when nothing took over. Nothing stores it: the close creates the next\n" +
			"occurrence at the instant it stamps `closed` and opens its body with\n" +
			"`previous: [[id]]`, and show reads that back from the tasks created at\n" +
			"that instant, one body each. --no-body omits the line and the key along\n" +
			"with body_text, in every form of it; and there is no pointer once\n" +
			"the closed task is reopened (or closed again: a re-close creates\n" +
			"nothing), the successor is removed or loses its first line, or for a\n" +
			"close an older furrow wrote across a second boundary — --backlinks still\n" +
			"lists a successor whose body links here. --archived looks in the archive\n" +
			"and then in the live store, where a series' open occurrence always is;\n" +
			"the plain read never opens the archive, so a successor archived ahead of\n" +
			"its predecessor is not named.\n" +
			"An id may name an EPIC: store membership routes each one (never the id's\n" +
			"prefix), and a box is rendered as the box view `furrow epic show` prints —\n" +
			"goal, member roll-up, body — so a mixed batch's --json array carries one\n" +
			"shape per entity. --archived reads the task archive only (boxes are never\n" +
			"archived), and --backlinks names the tasks whose [[id]] links point at a\n" +
			"TASK, so a box carries no mentioned_by.\n" +
			"With --backlinks, also list the tasks whose body mentions each one via the\n" +
			"[[id]] notation (the local, rate-limit-free twin of GitHub's \"mentioned\n" +
			"in\"); --json adds a mentioned_by array. The scan is opt-in, so a plain\n" +
			"`show` never pays for it.",
		Example: "  furrow show t-4fq1v\n" +
			"  furrow show t-4fq1v t-x2x9r --no-body --ndjson   # lean batch read\n" +
			"  furrow show t-4fq1v --backlinks\n" +
			"  furrow show t-4fq1v --archived                    # read a retired task",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			var (
				entries []app.ShowEntry
				missing []string
			)
			if f.archived {
				// The archive holds tasks only, so this read never routes to a box.
				var items []app.ShowItem
				items, missing, err = a.GetBatchArchived(args, !noBody)
				for i := range items {
					entries = append(entries, app.ShowEntry{Task: &items[i]})
				}
			} else {
				entries, missing, err = a.ShowBatch(args, !noBody)
			}
			if err != nil {
				return err
			}
			// A hot-store miss might be an archived task: name that subset so the
			// agent knows to retry with --archived (the archive read already
			// looked there, so it never re-hints itself).
			var inArchive []string
			if !f.archived && len(missing) > 0 {
				inArchive = a.ArchivedContains(missing)
			}
			var mentions [][]core.Task
			if backlinks {
				// Boxes are skipped: [[id]] links name tasks (core.LinkPattern is
				// built from [ids].prefix), so a box has no backlinks by construction.
				ids := make([]string, 0, len(entries))
				for i := range entries {
					if entries[i].Task != nil {
						ids = append(ids, entries[i].Task.Task.ID)
					}
				}
				// One board pass for the whole batch (O(board), not O(ids×board)).
				bl, err := a.BacklinksBatch(ids)
				if err != nil {
					return err
				}
				mentions = make([][]core.Task, len(entries))
				for i := range entries {
					if entries[i].Task != nil {
						mentions[i] = bl[entries[i].Task.Task.ID]
					}
				}
			}
			// The found entries are ALWAYS emitted first — a total miss prints []
			// under --json — so the success shape never depends on how many ids
			// resolved; only the error report below varies with the misses. (The
			// single-id read used to error before emission with a classic bare
			// object as its success shape — the arity fork the always-array rule
			// removed.)
			emitShow(a, entries, mentions, noBody, backlinks)
			if len(missing) > 0 {
				fe := &core.Error{
					Code: core.CodeNotFound,
					Kind: core.KindNotFound,
					Msg:  fmt.Sprintf("%d of %d ids not found", len(missing), len(entries)+len(missing)),
				}
				// A lone miss whose ref reads as a box says so: "ids not found"
				// for an `e-` id would send the reader looking in the wrong
				// store. Under --archived the box may well EXIST — the archive
				// simply holds tasks — so that reading gets its own sentence
				// (and a bad-usage kind: a consumer branching on not-found would
				// conclude the box is gone).
				if len(missing) == 1 {
					fe.Subject = missing[0]
					if f.archived {
						if epic, rerr := a.RefTargetsEpic(missing[0]); rerr == nil && epic {
							fe.Kind = core.KindValidation
							fe.Code = core.CodeValidation
							fe.Msg = fmt.Sprintf("%s is an epic — --archived reads the task archive, and boxes are never archived (drop the flag to read it)", missing[0])
						}
					} else if ce, rerr := a.EpicRefMiss(missing[0]); rerr == nil && ce != nil {
						// The box resolution's own verdict, exit code and
						// candidates included: epic-not-found is exit 2 on every
						// other reader, and an ambiguous title names its
						// candidates here as `epic show` does.
						ce.Details = missDetails(missing, inArchive)
						return ce
					}
				}
				fe.Msg += archivedSuffix(inArchive)
				fe.Details = missDetails(missing, inArchive)
				return fe
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&backlinks, "backlinks", false, "also list tasks whose body mentions this one via [[id]]")
	cmd.Flags().BoolVar(&noBody, "no-body", false, "omit the body (body_text in JSON): the lean metadata-only read")
	addFilterFlags(cmd, &f, want("archived"))
	cmd.MarkFlagsMutuallyExclusive("archived", "backlinks")
	return cmd
}

// missDetails builds a show/not-found error's details: always the missing ids,
// plus the subset found in the archive (so an agent can retry with --archived).
// Kept as map[string][]string so a plain miss stays the historical
// {"missing":[...]} shape and only gains an "archived" key when relevant.
func missDetails(missing, inArchive []string) map[string][]string {
	d := map[string][]string{"missing": missing}
	if len(inArchive) > 0 {
		d["archived"] = inArchive
	}
	return d
}

// archivedSuffix is the human hint appended to a not-found message when some of
// the missing ids are actually archived — empty otherwise, so a genuine miss
// keeps its classic wording.
func archivedSuffix(inArchive []string) string {
	if len(inArchive) == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d archived — retry with --archived)", len(inArchive))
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
		Short: "Show actionable tasks (in the next-lanes, all deps done, in the active epic)",
		Long: "List the tasks ready to pick up: lane in the configured next-lanes\n" +
			"([next].lanes in config.toml, default ready + in-progress) and with every\n" +
			"dependency already in the done lane, in canonical order.\n\n" +
			"On a board that has declared at least one epic, the result is ALSO scoped\n" +
			"to the ACTIVE epic for the repo, plus tasks filed under no epic — a\n" +
			"PINNED box's actionable tasks first (the always-visible channel, whatever\n" +
			"the scope), then the active box's, then the unfiled pile. With no active\n" +
			"epic the result is deliberately EMPTY apart from the pinned band (exit 0,\n" +
			"a stderr hint): pick a box with `furrow epic activate <id>`. The scope is\n" +
			"next's definition, not a silent filter: when it leaves actionable tasks\n" +
			"out (members of other boxes), one stderr line counts them (`note: N\n" +
			"actionable task(s) in other box(es) hidden …`) and names --all-epics as\n" +
			"the escape, so a scoped read is never mistaken for the whole board. A due date\n" +
			"that has arrived is noted on stderr (`note: N due (M OVERDUE)`), never\n" +
			"folded into the rows. -e <epic> reads one box explicitly (strict —\n" +
			"no unfiled carve-out) and --all-epics ignores the scope entirely; a board\n" +
			"with no epics at all is not participating and behaves classically. Use\n" +
			"--repo to restrict to a repo (a unique short name works) and --label to\n" +
			"AND a tag filter on top. An empty result is healthy (nothing to pick up\n" +
			"right now) and exits 0 — the same contract as ls/revisit.\n\n" +
			"--lanes <csv> overrides which lanes count as \"now\" for THIS call only,\n" +
			"leaving [next].lanes in config untouched (non-destructive): `next --lanes\n" +
			"backlog,ready` surfaces a no-dependency backlog task you could start now\n" +
			"without first promoting it. The deps-done half is unchanged, so --lanes\n" +
			"REPLACES which lanes qualify for this call (not adds to them), never what\n" +
			"\"ready\" means; an unknown lane is exit\n" +
			"2 with the configured lanes in candidates (like --lane). --json's reason.in_next_lane\n" +
			"names the lane each task matched, so a --lanes-included one is distinguishable.\n\n" +
			"-q ANDs a typed query onto the actionable set — the same language as `ls -q`\n" +
			"(qualifiers, dates, has:/no:, is:, graph edges, free text over a task's text) —\n" +
			"so `next -q 'value:>=4'` is \"what can I pick up now that is worth a lot\".",
		Example: "  furrow next               # what to pick up now (active epic + unfiled)\n" +
			"  furrow next -n1 --json    # just the top task, with a reason\n" +
			"  furrow next -e travel     # one box explicitly, active or not\n" +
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
			o.Query = joinQuery(queryStr)
			// --lanes is a one-shot override of [next].lanes: the same comma-OR /
			// repeated union as --lane (a StringArray split on ",", trimmed, empties
			// dropped). Next validates the tokens against the configured lanes, so a
			// typo is exit 2 + candidates (never a silent empty result).
			if cmd.Flags().Changed("lanes") {
				o.Lanes = append(o.Lanes, splitCSV(lanes)...)
			}
			tasks, err := a.Next(o)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, a, o, len(tasks)); err != nil {
				return err
			}
			hintHiddenDrafts(o, a.Next, "furrow ls --drafts")
			hintCapped(len(tasks), f.limit, "", func() (int, error) {
				u := o
				u.Limit = 0
				all, err := a.Next(u)
				return len(all), err
			})
			hintEpicScope(a, o, tasks)
			hintDue(a, o)
			// "nothing actionable" is a healthy empty result -> exit 0 (same as
			// ls/revisit). --json/--ndjson attach a reason per task.
			return emitActionable(a, tasks)
		},
	}
	addFilterFlags(cmd, &f,
		want("label"), want("repo"),
		// next's -e MEANS something different: it does not filter the listing,
		// it swaps the active-epic scope for the named box (active or not) —
		// so the canonical "only that epic's members" line would understate it.
		wantUsage("epic", "read one box explicitly, active or not (id, unique id prefix, or unique title substring; strict — no unfiled carve-out)"),
		want("limit"))
	cmd.Flags().BoolVar(&allEpics, "all-epics", false, "ignore the active-epic scope and consider the whole board")
	cmd.Flags().StringArrayVar(&lanes, "lanes", nil, "override [next].lanes for THIS call (OR; comma-separated or repeated; unknown lane = exit 2 + candidates); config untouched")
	addQueryFlag(cmd, &queryStr)
	return cmd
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
		Short: "One-shot session-orient read: due band, active/pinned epics, next picks with bodies, blocked, revisit, drafts",
		Long: "Answer \"where am I?\" in ONE process at session start — the next → show\n" +
			"read folded into a single process (brief never touches git: run\n" +
			"`furrow sync` first on a shared board). Each section keeps the\n" +
			"contract of the command it summarizes: `due` LEADS the read —\n" +
			"{overdue, today}, longest-overdue first, board-wide as to epics and\n" +
			"lane-filter-free (dated work is usually parked outside the focus; a date\n" +
			"is the one thing on the board that EXPIRES), omitted when nothing has\n" +
			"arrived, and on a board with boxes its human header says so (`due (N,\n" +
			"every epic):`) because the next band below IS scoped — a row next cannot\n" +
			"hand out under this read's scope says which scope keeps it out: `outside\n" +
			"next: repo <owner/repo>` or `draft` (the band ignores the board's repo\n" +
			"scope; next does not), else `box <id>` or `unfiled` (nothing active);\n" +
			"`active` = the open+active epic(s)\n" +
			"next scopes to, with their member roll-up (epics_declared tells a\n" +
			"non-participating board apart from \"nothing active, so next is\n" +
			"deliberately empty\"); `pinned` = the open pinned channel(s) whose\n" +
			"actionable tasks lead next regardless of the active scope (shown even\n" +
			"with nothing active; pinned_quiet counts the ones with no open work);\n" +
			"`next` = the top -n actionable tasks\n" +
			"(next's predicate) WITH their bodies (show's body_text — the follow-up read\n" +
			"folded in), plus next_total, the uncapped count, so the cap never hides the\n" +
			"queue size, and next_hidden, what the cap dropped per lane WITH the ids\n" +
			"(omitted when nothing was; the human band prints them as one … row per\n" +
			"lane under the picks): canonical order lists in-progress after ready, so\n" +
			"with -n or more ready tasks the cap drops the work already in flight\n" +
			"FIRST — \"1 in-progress hidden\" is the line that stops a session from\n" +
			"starting a second task beside the one it left open, and the ids are what\n" +
			"tell a hidden row from the one the due band flagged without re-reading\n" +
			"(`furrow next` lists them all);\n" +
			"`blocked` = next-lane tasks with an unsatisfied dep and their\n" +
			"blocked_by (started or queued work that plain `next` deliberately hides),\n" +
			"beside blocked_total, the same count over every OPEN lane, so the band's\n" +
			"own lane filter never reads as \"nothing on this board is stuck\";\n" +
			"`revisit` = the summary sync reports ({dep_done, stale, …} id arrays; the\n" +
			"human line counts stale only);\n" +
			"`drafts` = the repo-less count, board-wide by definition (a draft has no\n" +
			"repo, so no scope can own it); `lint` = sync's error-count ride-along\n" +
			"(omitted when clean). Scope with -r/-l like every read; human mode\n" +
			"is a compact dashboard without bodies (prose is --json's payload). Read-only:\n" +
			"it never touches git — run `furrow sync && furrow brief` to orient on a\n" +
			"shared board.",
		Example: "  furrow sync && furrow brief   # session start, one orientation read\n" +
			"  furrow brief --json -n1       # just the top pick, with its body\n" +
			"  furrow brief -r furrow",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), "")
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
			printBrief(a, b, scope)
			return nil
		},
	}
	addFilterFlags(cmd, &f,
		want("label"), want("repo"),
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
		boxes     bool
	)
	cmd := &cobra.Command{
		Use:   "revisit",
		Short: "List tasks (or, with --boxes, epics) needing re-evaluation (agent re-weighing signal)",
		Long: "List the tasks worth a fresh judgment, the read-only counterpart to\n" +
			"`next`. An open task surfaces when it is a draft (no repo), an estimate is unset\n" +
			"(value/effort), it has gone stale (no update within [revisit].stale_days),\n" +
			"or a dependency is already done. Every row ends `← code: detail` (several\n" +
			"signals joined by `; `) — `dep_done: dep t-xxxx is done` names the ONE dep\n" +
			"that closed, not all of them; the task may still be blocked. --json/--ndjson\n" +
			"attach the same reasons per task as a `revisit` array so an agent can fix\n" +
			"them with the setters (repo/value/effort/dep); this command never mutates.\n" +
			"Drafts surface regardless of the board scope. An empty result is healthy\n" +
			"and exits 0. Use --repo to restrict to a repo and --stale-days to override\n" +
			"the staleness window (0 disables it).\n\n" +
			"A terminal lane is out of this read: finished or parked work has nothing\n" +
			"to re-weigh. A parked lane the board names in [revisit].watch_lanes is\n" +
			"the exception, watched for the two signals that say a wait may be over:\n" +
			"dep_done, and stale unless the wait has a clock of its own — a due still\n" +
			"ahead in a lane [due] tracks, or a dependency this read still reads (one\n" +
			"frozen in a lane it does not watch never reports back, so it holds\n" +
			"nothing back). Answer a stale one with `furrow note <id> \"still\n" +
			"waiting\"`: `updated` advances, stale stays off until the next window,\n" +
			"and the body keeps the record. dep_done stays, as on an open task, until\n" +
			"the task leaves the lane or the edge is pruned (`furrow tidy\n" +
			"--done-deps`). `furrow lint`'s reconcile-gap reads the same lanes.\n\n" +
			"--boxes lists the EPICS with a signal instead — the five box codes\n" +
			"(epic_all_done, epic_stuck, epic_stale, epic_dep_done, epic_review_due)\n" +
			"that `sync` and `brief` count — one row per box ending the same\n" +
			"`← code: detail`, and in --json/--ndjson the epic record plus the same\n" +
			"`revisit` array (an array of boxes, never mixed with task rows: the two\n" +
			"are different entities). It honors -r, -n and --stale-days (epic_stale)\n" +
			"and refuses the task-shaped filters -q/-l/-e (exit 2).\n\n" +
			"The two member signals name a state someone can act on. epic_all_done:\n" +
			"every member is in the done lane, whether or not the box is active — ask\n" +
			"for the close. epic_stuck: a box `next` reads (open, and active or pinned)\n" +
			"holds unfinished members and hands out none — open members with none\n" +
			"actionable, or no open member while some sit parked outside the done lane.\n" +
			"It is the `stuck` flag epic ls / epic show / ls --tree / brief print. A box\n" +
			"that is neither stays quiet: one waiting its turn (open, not active, not\n" +
			"pinned) is supposed to hold unstarted work, and for the same reason its\n" +
			"open members are left out of the stale count `sync` and `brief` report\n" +
			"(this read and `-q is:stale` still list them; a member in a\n" +
			"[revisit].watch_lanes lane is counted whatever its box is doing — it\n" +
			"waits on something outside the box). A standing box raises neither\n" +
			"signal, nor does a box whose remaining members are parked with a due\n" +
			"still ahead (`furrow epic show --help`).\n\n" +
			"-q ANDs a typed query onto the surfaced set — the same language as `ls -q`\n" +
			"— narrowing WHICH flagged tasks come back (`revisit -q 'label:cli'`); a\n" +
			"task still needs at least one revisit signal to appear. Within -q,\n" +
			"is:stale uses this call's staleness window (--stale-days included), so the\n" +
			"flag and the query share one threshold. is:stale is the age test alone: a\n" +
			"watched parked task whose wait has its own clock matches it without\n" +
			"carrying the stale signal.",
		Example: "  furrow revisit                 # everything worth a fresh look\n" +
			"  furrow revisit --json -n5\n" +
			"  furrow revisit --boxes         # the epics with a signal (stuck, all done, …)\n" +
			"  furrow revisit -q 'label:cli'  # only the flagged tasks tagged cli\n" +
			"  furrow revisit --stale-days 7  # tighter staleness window",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			days := staleDaysOr(cmd, a, staleDays)
			// Presence, not value: `-e ''` is as meaningless on a box row as
			// `-e e-x`, so the flag being given at all is the refusal.
			if boxes && (cmd.Flags().Changed("query") || cmd.Flags().Changed("label") || cmd.Flags().Changed("epic")) {
				return core.Validationf("", "cannot combine --boxes with -q/-l/-e (those filter tasks; a box row is an epic)")
			}
			o, err := scopedQuery(cmd, a, joinOrFilter(f.label), f.repoValue(), f.epicValue())
			if err != nil {
				return err
			}
			o.Limit = f.limit
			o.Query = joinQuery(queryStr)
			if boxes {
				all, err := a.RevisitEpics(o, days)
				if err != nil {
					return err
				}
				shown := all
				if o.Limit > 0 && len(all) > o.Limit {
					shown = all[:o.Limit]
				}
				hintCapped(len(shown), o.Limit, "", func() (int, error) { return len(all), nil })
				return emitRevisitBoxes(shown)
			}
			items, err := a.Revisit(o, days)
			if err != nil {
				return err
			}
			if err := labelDidYouMean(cmd, a, o, len(items)); err != nil {
				return err
			}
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
	addFilterFlags(cmd, &f, want("label"), want("repo"), want("limit"), want("epic"))
	addStaleDaysFlag(cmd, &staleDays)
	cmd.Flags().BoolVar(&boxes, "boxes", false, "list the epics with a signal instead of tasks (the epic_* codes sync and brief count)")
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
		Long: "Aggregate the tasks in scope into distributions — total, drafts, and counts\n" +
			"by lane (a complete histogram in configured lane order), by repo, and by\n" +
			"label (the used vocabulary, most-used first). It honors the same --lane/-l/-r\n" +
			"scope as `ls`, so a bare `stats` describes THIS repo's slice; `stats\n" +
			"--all-repos` describes the whole board — the call that learns the label/repo\n" +
			"vocabulary before guessing a -l/-r value. --json/--ndjson emit one object; an all-zero\n" +
			"board is a clean result (exit 0).\n\n" +
			"-q ANDs a typed query onto the scope — the same language as `ls -q` — so\n" +
			"the distributions describe the QUERIED slice: `stats -q is:stale` is the\n" +
			"shape of the stale board, `stats -q 'no:effort'` where the unestimated\n" +
			"work sits.\n\n" +
			"--since/--until window by the updated timestamp exactly like `ls` (a bare\n" +
			"YYYY-MM-DD, or a full RFC3339 instant; a bare --until includes the whole\n" +
			"day) AND add a `window` section reporting the FLOW inside those bounds:\n" +
			"the ids created there and the ids closed there (counts are the lengths).\n" +
			"Flow membership is decided by `created`/`closed` alone — a task closed in\n" +
			"the window and touched after it still counts — and the scan unions the\n" +
			"archive store, so an archive sweep cannot deflate `closed`. That section\n" +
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
			o.Query = joinQuery(queryStr)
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
			return emitStats(s)
		},
	}
	addFilterFlags(cmd, &f,
		want("lane"), want("label"), want("repo"), want("epic"),
		// stats' window MEANS more than ls's: besides filtering by updated it
		// adds the created/closed flow section, which the canonical line
		// cannot claim.
		wantUsage("since", "window on/after this date (YYYY-MM-DD or RFC3339): filters by updated like 'ls' and adds the created/closed flow section"),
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
			"listed. A `#` line inside a code fence is not a heading. A hit prints its\n" +
			"id and title, then its matches, under one `field › path` line for each run\n" +
			"of matches that share both; --json/--ndjson add a matches array of {field,\n" +
			"headings, snippet}, headings always an array. The body is read even for a\n" +
			"title hit. -n still counts tasks, not matches.\n\n" +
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
			o.Query = joinQuery(queryStr)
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
	return cmd
}

// usageRegex is --regex's line on both searches: one needle, one wording.
const usageRegex = "read the term as an RE2 pattern (case-insensitive unless (?-i)) instead of a substring"

// usageAllMatches is --all-matches's line on both searches.
const usageAllMatches = "list each hit's matches, not only the first, each body line under its heading path"
