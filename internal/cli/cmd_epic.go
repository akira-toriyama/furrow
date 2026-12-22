package cli

import (
	"fmt"
	"sort"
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
		Short: "Manage epics: add, ls, show, search, set, activate, deactivate, done, reopen, rm",
		Long: "An epic is a body of work: a first-class entity with a goal, free-form\n" +
			"meta, and member tasks. At most ONE epic may be active per repo, and\n" +
			"`furrow next` scopes to it — that is what keeps a session from picking the\n" +
			"cheapest task on the whole board every time.\n\n" +
			"An epic reference, as an argument here or in a flag of any command (-e,\n" +
			"--follows, --activate, …), is an epic's id, else a unique id prefix, else a\n" +
			"unique title substring, in any letter case. A task's id is never one, also\n" +
			"when a title quotes it: a ref of that shape ([ids].prefix) is not matched\n" +
			"against the titles. What names no epic, or several, is exit 2 with\n" +
			"candidates (epic-not-found, epic-ambiguous).\n\n" +
			"An epic's state is its LANE, one of the board's [epic.lanes] (`furrow\n" +
			"board` prints them; `lane` in --json). furrow reads a lane by its role,\n" +
			"never by its name, and these commands move an epic between the roles:\n" +
			"`epic add` puts it in the lane new epics enter, `epic activate` in the\n" +
			"active lane, `epic deactivate` and `epic reopen` back in the lane new\n" +
			"epics enter, `epic done` in the done lane, and `epic set --standing` in\n" +
			"the standing lane. `closed` is when the epic entered a closed lane and\n" +
			"`activated` when it last entered the active one. An epic in a lane the\n" +
			"config does not name reads as open, in no role. While [epic.lanes] has a\n" +
			"mistake (`furrow lint --code config-clamp` says which), each of these\n" +
			"writes is refused (validation, exit 2): the lanes in force are then\n" +
			"furrow's defaults, and one written into an epic would outlast the fix.\n\n" +
			"furrow never opens an epic on its own: `epic done` takes the epic out of\n" +
			"the active lane and activates nothing unless --activate names an epic, and\n" +
			"`furrow lint` warns (epic-no-active) until one is activated. It does\n" +
			"PROPOSE — `epic done` names the successor the epic DECLARED\n" +
			"(`epic set --successor`, the plan written ahead), and for what no\n" +
			"declaration covers, done/deactivate name the previous active epic in the\n" +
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
		newEpicActivateCmd(), newEpicDeactivateCmd(), newEpicDoneCmd(), newEpicReopenCmd(), newEpicRmCmd())
	return cmd
}

func newEpicAddCmd() *cobra.Command {
	var (
		goal   string
		meta   []string
		labels []string
		repos  []string
		body   bodyFlags
		anchor string
	)
	cmd := &cobra.Command{
		Use:   "add <title>",
		Short: "Create an epic (never active — open it with `epic activate`)",
		Long: "Create an epic. It is never active on creation: opening one is a separate,\n" +
			"deliberate act, so `epic add` can never silently change what `next` hands\n" +
			"out.\n\n" +
			"--goal is the closing condition in one line, and is OPTIONAL: an epic whose\n" +
			"title already says it (\"make curry\") gains nothing from restating it, so\n" +
			"furrow neither requires a goal nor lints its absence.\n\n" +
			"--meta k=v is free-form: furrow stores it, round-trips it, and never\n" +
			"interprets or indexes it. Read it back with `epic show --json | jq`.\n\n" +
			"--anchor YYYY-MM-DD is the epic's own calendar day — the event, the\n" +
			"release, the deadline its members' dates count back from. Tasks whose\n" +
			"due follows it are marked with `set --follows <this epic>`; when the day\n" +
			"moves (`epic set --anchor <new day>`) every follower's due moves with\n" +
			"it. See `furrow epic set --help`.\n\n" +
			"`epic add` only CREATES an epic. A task joins one with `furrow set <task>\n" +
			"-e <epic>` (or `add -e` at creation); an `epic add <epic> <task>` is exit 2\n" +
			"naming that call in candidates when both resolve on the board.",
		Args: epicAddArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := emptyFlagErr(cmd, "", "repo", "label", "meta"); err != nil {
				return err
			}
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			m, err := parseMetaPairs(meta)
			if err != nil {
				return err
			}
			if err := emptyFlagRemedyErr(cmd, "",
				flagRemedy{"anchor", "pass a calendar day (2026-11-21), or drop the flag to create the epic without one"},
				flagRemedy{"goal", "pass the closing condition, or drop the flag to create the epic without one"},
			); err != nil {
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
				Goal: goal, Meta: m, Labels: labels, Repos: repos, Body: bodyText, Anchor: anchor,
			})
			if err != nil {
				return err
			}
			if jsonMode() {
				emitObject(e)
				return nil
			}
			fmt.Fprintf(out, "%s  %s\n", e.ID, e.Title)
			return nil
		},
	}
	cmd.Flags().StringVar(&goal, "goal", "", "the closing condition, in one line (optional)")
	cmd.Flags().StringArrayVar(&meta, "meta", nil, "free-form key=value furrow never interprets (repeatable)")
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVarP(&repos, "repo", "r", nil, "repo this epic spans (owner/repo, or a unique short name; repeatable; comma-separated)")
	body.register(cmd, "initial body markdown itself, never a path ('-' reads stdin; default: a heading from the title)")
	cmd.Flags().StringVar(&anchor, "anchor", "", "the epic's calendar day (YYYY-MM-DD) that its followers' dues are derived from")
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

func newEpicLsCmd() *cobra.Command {
	var (
		all bool
		f   filterFlags
	)
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List epics (open only by default), active first",
		Long: "List the epics: the active one first, then the other open ones by id,\n" +
			"then closed (with --all; without it stderr counts the closed epics the\n" +
			"default hid). The board's repo scope applies exactly as on the\n" +
			"task reads: inside a scoped checkout a bare `epic ls` lists this repo's\n" +
			"epics (the population `furrow brief`'s epic header draws from), an explicit\n" +
			"-r overrides it, and --all-repos reads the whole board — with a stderr note\n" +
			"whenever the scope hid epics. -l is the task reads' tag filter (comma = OR,\n" +
			"repeatable unions).",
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
			o := app.EpicQueryOpts{All: all, Label: joinOrFilter(f.label), Repo: repo}
			// One uncapped read, closed epics included: without --all the open
			// ones are listed and the closed ones only counted (the closed
			// epics sort last, so dropping them keeps the order). -n is a
			// slice of it, so the cap note needs no second query.
			every := o
			every.All = true
			matched, err := a.EpicList(every)
			if err != nil {
				return err
			}
			closed := 0
			if !all {
				lanes := a.EpicLanes()
				open := matched[:0:0]
				for _, it := range matched {
					if it.Epic.IsOpen(lanes) {
						open = append(open, it)
					}
				}
				closed, matched = len(matched)-len(open), open
			}
			items := matched
			if f.limit > 0 && len(items) > f.limit {
				items = items[:f.limit]
			}
			// Disclose what the repo scope hid: a read never narrows silently
			// (the drafts-hint rule, applied to epics).
			if repo != "" {
				u := o
				u.Repo = ""
				if board, err := a.EpicList(u); err == nil && len(board) > len(matched) {
					fmt.Fprintf(errOut, "note: %d epic(s) outside %s hidden — furrow epic ls --all-repos\n", len(board)-len(matched), repo)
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
	addFilterFlags(cmd, &f, want("label"), want("repo"), want("limit"))
	return cmd
}

func newEpicShowCmd() *cobra.Command {
	var noBody bool
	cmd := &cobra.Command{
		Use:   "show <epic>",
		Short: "Show one epic: goal, meta, progress, member tasks by dep stage, and its body",
		Long: "Show one epic: goal, meta, progress, member tasks by dep stage, and its body.\n\n" +
			"--no-body omits the body (`body` under --json) — the lean metadata read,\n" +
			"the same switch `furrow show <epic-id> --no-body` honors.\n\n" +
			"The members are listed by dep STAGE: `stage 0` holds the members with no\n" +
			"unfinished dep (what can start now), `stage N` the ones whose latest\n" +
			"unfinished dep is in stage N-1. A stage is counted from the deps alone,\n" +
			"never from the lane: a backlog member with no unfinished dep is in stage 0,\n" +
			"and the row's glyph still says whether it is actionable (`furrow ls --help`\n" +
			"has the glyphs). Done and parked members have no stage. They come after\n" +
			"the stages, the parked ones under their lane and the done ones last.\n\n" +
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
			"always arrays of epic ids, and `deps_resolved` carries each dep as\n" +
			"`{id, title, state}`. `furrow epic set --add-dep/--rm-dep` writes them.\n\n" +
			"An epic with no non-terminal member left and a parked member whose due is\n" +
			"still ahead is WAITING: it prints `⏳ waiting until <due> (<task>)` for the\n" +
			"earliest such due (`waiting: {until, task}` in --json), and it is not\n" +
			"stuck while it waits (`furrow revisit --help` has the stuck rule).",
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
			return emitEpicDetail(a, d, noBody)
		},
	}
	cmd.Flags().BoolVar(&noBody, "no-body", false, "omit the body (the body key under --json)")
	return cmd
}

// newEpicSearchCmd is `search` for epics, a command of its own rather than
// rows mixed into `search`: tasks and epics are different entities (revisit
// --epics' rule), search's --lane, -q and --archived mean nothing for an epic, and
// its -e filters an epic's members, not the epics this read returns.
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
			"`epic show` resolves one; repeat it to read several.\n\n" +
			"A second note counts the tasks that also hold the term, over the whole\n" +
			"hot board under -l alone (`furrow search ... --all-repos`). -e, which names\n" +
			"the epics the reader asks about, leaves it out. Neither `search` nor `epic\n" +
			"search` reads an asset (a file `furrow attach` copied into\n" +
			".furrow/bodies/assets/), even a text file, and no note counts one.",
		Example: "  furrow epic search handover\n" +
			"  furrow epic search --regex 'handover|hand-off' --all-repos   # both spellings, whole board\n" +
			"  furrow epic search origin= --json                             # a meta key, as key=value\n" +
			"  furrow epic search handover --all-matches                     # each hit's matches, under their headings\n" +
			"  furrow epic search sync -e e-k3m9p                            # only that epic",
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
			o := app.EpicSearchOpts{Label: joinOrFilter(f.label), Repo: repo, Epics: f.epics, AllMatches: allMatches}
			// One run answers the read and every note's count, so they load
			// each store once and read each body once (t-rc81). Resolving -r
			// before the run is a load of its own.
			run, err := a.NewSearchRun(strings.Join(args, " "), regex)
			if err != nil {
				return err
			}
			var tasks *count
			if len(f.epics) == 0 { // -e names the epics the reader asks about
				tasks = startEpicSearchTasks(run, o.Label)
				defer tasks.wait()
			}
			// One uncapped read; -n is a slice of it, so the cap note needs no
			// second search.
			matched, err := run.Epics(o)
			if err != nil {
				return err
			}
			hits := matched
			if f.limit > 0 && len(hits) > f.limit {
				hits = hits[:f.limit]
			}
			// epic ls's scope note, counting hidden hits.
			if repo != "" {
				u := o
				u.Repo, u.AllMatches = "", false
				if board, err := run.CountEpics(u); err == nil && board > len(matched) {
					fmt.Fprintf(errOut, "note: %d epic(s) outside %s hidden — furrow epic search ... --all-repos\n", board-len(matched), repo)
				}
			}
			hintCapped(len(hits), f.limit, "", func() (int, error) { return len(matched), nil })
			if tasks != nil {
				hintEpicSearchTasks(tasks)
			}
			return emitEpicSearch(hits, allMatches)
		},
	}
	addFilterFlags(cmd, &f, want("label"), want("repo"), want("limit"), want("epics"))
	cmd.Flags().BoolVar(&regex, "regex", false, usageRegex)
	cmd.Flags().BoolVar(&allMatches, "all-matches", false, usageAllMatches)
	hintDashText(cmd, 0, "a term starting with '-' needs a `--` separator: furrow epic search -- \"<term>\"")
	return cmd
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
		addRepos  []string
		rmRepos   []string
		addDeps   []string
		rmDeps    []string
		standing  bool
	)
	cmd := &cobra.Command{
		Use:   "set <epic>",
		Short: "Edit an epic's title, goal, meta, labels, repos, deps, anchor day or successor, or move it to the standing lane",
		Long: "Edit an epic's metadata.\n\n" +
			"--title renames the epic, and the body's leading `# ` heading follows\n" +
			"while it still reads the old title (the line `epic add` seeds). Any other\n" +
			"heading is left alone — hand-written, or a title an older rename left\n" +
			"behind; furrow cannot tell them apart, so fix a stale one in the body\n" +
			"(`furrow edit <epic>`) — as is a body with no leading heading. A task's\n" +
			"`set --title` differs: it rewrites the heading whatever it says.\n\n" +
			"--goal sets the closing condition and --clear-goal removes it; an empty\n" +
			"--goal '' is exit 2, never a clear.\n\n" +
			"--add-dep <epic> makes the epic wait on another: \"open this epic after that\n" +
			"one closes\". --rm-dep drops the edge. Both repeat, the write is\n" +
			"all-or-nothing, and each argument resolves like any epic reference\n" +
			"(`furrow epic --help` says in what order; --rm-dep also takes\n" +
			"a dangling edge's literal id). An added dep must not be the epic itself,\n" +
			"close a cycle, or be the epic declared to open after this one; one already\n" +
			"held, and a removed one not held, are no-ops. The edge is INFORMATION, not\n" +
			"enforcement — deliberately weaker than a task dep: `epic activate` warns\n" +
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
			"Tasks whose due follows it carry `follows: <this epic>` (`furrow set\n" +
			"--follows <epic>`; `-q follows:<epic>` lists them, `-q has:due no:follows`\n" +
			"the dates the other side or the calendar fixed). A FIRST set moves\n" +
			"nothing: the dues the followers already carry are their distances from\n" +
			"the day being declared. A later set that changes the day is the\n" +
			"reschedule: every open follower's due shifts by the calendar-day delta\n" +
			"(--due-shift's rule, so a 13:20 stays 13:20 across a DST boundary), a\n" +
			"done follower keeps its due (history) and is listed as kept, and the\n" +
			"write is all-or-nothing — a follower with no due or with a repeat rule\n" +
			"refuses the whole move, every such id in details.undated /\n" +
			"details.repeating (lint names them first: anchor-undated,\n" +
			"anchor-on-repeat). A move PREVIEWS until --yes, one row per follower\n" +
			"with its due before and after ({dry_run: true, anchor_move: {epic, from,\n" +
			"to, days, moves, kept}} in JSON); with --yes, or when no due moves, the\n" +
			"write lands and the envelope carries the same object under `anchor_move`.\n" +
			"The same day again is a no-op. --clear-anchor drops the day; followers keep\n" +
			"their pointer, are named in the envelope's anchor_move.followers and warned by lint\n" +
			"(anchor-unset) until they are re-pointed or cleared (`furrow set -q\n" +
			"'follows:<epic>' --all-repos --clear-follows --yes`). The derivation itself is\n" +
			"never stored: a due stays one absolute instant, and `show` prints a\n" +
			"follower's D-N against the epic's day.\n\n" +
			"--successor <epic> declares the epic to open AFTER this one closes — the\n" +
			"plan written ahead, where --add-dep is the wait: a dep sits on the epic\n" +
			"that waits (B opens after A closes is B's edge, and B may hold many), a\n" +
			"successor sits on the epic that closes (after A, open B is A's\n" +
			"declaration, one per epic), and a chain A→B→C is a queue. It is stored as\n" +
			"the id (`successor` in the shard and in --json) and resolved like every\n" +
			"epic reference. Nothing is opened by it: `epic done` PROPOSES the\n" +
			"declared epic, walking past one that already closed along its own chain,\n" +
			"and says why when it cannot simply be activated (already active, its\n" +
			"slot held, no repo); `furrow brief` names it while nothing is active,\n" +
			"and `epic show` gives the same answer ahead of the close — all three\n" +
			"as one object, `successor_resolved` (`furrow epic done --help`).\n" +
			"Refused (exit 2): the epic itself, a closed target (`epic reopen` it or\n" +
			"name another), a loop through the chain, a target this epic already waits\n" +
			"on (and --add-dep refuses the reverse: waiting on the declared successor),\n" +
			"and a declaration on a standing epic — or --standing on an epic that holds\n" +
			"one — since an epic that never closes has no \"after\". Allowed on purpose:\n" +
			"an active target (resolved at the\n" +
			"close), several epics declaring the same successor (the first to close\n" +
			"proposes it; a real join is B's --add-dep A1 --add-dep A2), and a standing target\n" +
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
			"a reference.\n\n" +
			"--standing moves the epic into the board's standing lane, the PERMANENT\n" +
			"epics (a parking lot, an inbox). An epic there is exempt from the\n" +
			"lifecycle nags: revisit's epic-all-done / epic-dep-done / epic-stuck, and\n" +
			"the `stuck` flag epic ls / epic show / ls --tree print. The exemption is\n" +
			"the lane's. `epic activate` moves the epic to the active lane, where\n" +
			"`next` and every nag read it like any other, and --standing moves it back\n" +
			"(`epic deactivate` leaves it in the lane new epics enter). --standing=false\n" +
			"moves an epic that is in the standing lane to the lane new epics enter,\n" +
			"and leaves any other epic where it is; an omitted flag never moves one.\n" +
			"Refused (exit 2): a closed epic (`epic reopen` it first), and a board with\n" +
			"no standing lane (`furrow board` prints which lane it is). Which epics\n" +
			"belong there is an operating convention, not furrow's: furrow stays\n" +
			"name-independent.",
		Example: "  furrow epic add \"会場\" --anchor 2026-11-21             # the event day\n" +
			"  furrow set -q 'epic:e-v0zdq has:due' --follows e-v0zdq --yes  # mark the dues that follow it\n" +
			"  furrow epic set e-v0zdq --anchor 2026-11-28              # the day moved: preview every follower's old → new due\n" +
			"  furrow epic set e-v0zdq --anchor 2026-11-28 --yes        # apply, one write\n" +
			"  furrow epic set e-v0zdq --clear-anchor                   # drop the day (followers keep their pointer, disclosed)\n" +
			"  furrow epic set e-k3m9p --add-dep e-a1b2c --add-dep e-d4e5f   # open after both close, one write\n" +
			"  furrow epic set e-k3m9p --rm-dep e-a1b2c\n" +
			"  furrow epic set e-k3m9p --successor e-a1b2c             # after this epic closes, propose that one\n" +
			"  furrow epic set e-k3m9p --successor e-x7y8z --splice    # put an epic between this one and its successor, one write\n" +
			"  furrow epic set e-k3m9p --clear-successor               # drop the plan",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := emptyFlagErr(cmd, args[0], "add-label", "rm-label", "add-repo", "rm-repo", "meta", "rm-meta"); err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			m, err := parseMetaPairs(meta)
			if err != nil {
				return err
			}
			if err := emptyFlagRemedyErr(cmd, args[0],
				flagRemedy{"goal", "pass the closing condition, or use --clear-goal to remove it"},
				flagRemedy{"anchor", "pass a calendar day (2026-11-21), or use --clear-anchor to remove it"},
				flagRemedy{"successor", "pass the epic to open after this one, or use --clear-successor to drop the plan"},
			); err != nil {
				return err
			}
			if yes && !cmd.Flags().Changed("anchor") {
				return core.Validationf(args[0], "--yes confirms the follower dues an --anchor move shifts; without --anchor there is nothing to preview")
			}
			o := app.EpicSetOpts{
				SetMeta: m, RmMeta: rmMeta,
				AddLabels: addLabels, RmLabels: rmLabels,
				AddRepos: addRepos, RmRepos: rmRepos,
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
			if cmd.Flags().Changed("standing") {
				o.Standing = &standing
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
					for _, f := range []string{"title", "goal", "clear-goal", "standing", "successor", "splice", "clear-successor", "add-label", "rm-label", "add-repo", "rm-repo", "add-dep", "rm-dep", "meta", "rm-meta"} {
						if cmd.Flags().Changed(f) {
							pending = append(pending, f)
						}
					}
					emitAnchorPreview(a, plan, pending)
					return nil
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
	cmd.Flags().StringArrayVar(&meta, "meta", nil, "set a free-form key=value (repeatable)")
	cmd.Flags().StringArrayVar(&rmMeta, "rm-meta", nil, "remove a meta key (repeatable)")
	cmd.Flags().StringSliceVar(&addLabels, "add-label", nil, "add a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&rmLabels, "rm-label", nil, "remove a label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&addRepos, "add-repo", nil, "attach a repo (owner/repo or a unique short name; repeatable; comma-separated)")
	cmd.Flags().StringSliceVar(&rmRepos, "rm-repo", nil, "detach a repo (same forms; repeatable; comma-separated)")
	// StringArray: an epic reference may be a title substring, and a title may
	// carry a comma.
	cmd.Flags().StringArrayVar(&addDeps, "add-dep", nil, "wait on this epic: open after it closes (an epic reference; repeatable)")
	cmd.Flags().StringArrayVar(&rmDeps, "rm-dep", nil, "stop waiting on this epic (an epic reference, or a stored edge's literal id; repeatable)")
	cmd.Flags().BoolVar(&standing, "standing", false, "move the epic to the standing lane, the permanent epics (exempt from epic-all-done/epic-dep-done/epic-stuck); --standing=false moves it out, to the lane new epics enter")
	cmd.Flags().StringVar(&anchor, "anchor", "", "set or move the epic's calendar day (YYYY-MM-DD); a move shifts every follower's due by the day delta, previewed until --yes")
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

func newEpicActivateCmd() *cobra.Command {
	var note string
	cmd := &cobra.Command{
		Use:   "activate <epic>",
		Short: "Make this the active epic for its repos (at most one each)",
		Long: "Open an epic for work: it moves to the board's active lane, and `furrow\n" +
			"next` then scopes to it.\n\n" +
			"At most ONE epic may be active per repo, and an epic naming several repos\n" +
			"consumes a slot in every one of them — a cross-repo epic really is the\n" +
			"current core on both sides. Activating a second one for a repo is exit 2,\n" +
			"naming the incumbent.\n\n" +
			"An epic with no repos cannot be activated: with no slot to consume it would\n" +
			"slip past the per-repo count entirely.\n\n" +
			"furrow does not police WHO switches — a CLI has no caller identity. It\n" +
			"RECORDS instead: the epic's `activated` field takes this instant (`epic\n" +
			"show` prints it, every epic --json carries it), and `furrow sync` names\n" +
			"the switch when it publishes it, so a misread instruction shows up in\n" +
			"the same session rather than weeks later. `epic done` and `epic\n" +
			"deactivate` read the field to suggest the epic to return to. An epic\n" +
			"that is already active is left as it is: no write, and `activated`\n" +
			"keeps its instant.\n\n" +
			"The epic's body also gets a `YYYY-MM-DD HH:MM activated[ — note]`\n" +
			"line, the time in UTC: a record for whoever reads the epic, which no\n" +
			"command reads back. Pass --note to say who asked and why (`-` reads\n" +
			"stdin; an empty note is exit 2); each run of line breaks in it becomes\n" +
			"one space, so the record stays one line.\n\n" +
			"An epic still waiting on open deps (`furrow epic show`) activates with a\n" +
			"WARNING, never a refusal — the ordering is advice, and the stderr note\n" +
			"plus the envelope's open_deps (and lint's epic-dep-open afterwards) are\n" +
			"what keep the crossing visible.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			note, err := noteFlagText(cmd, note)
			if err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			before, after, openDeps, err := a.EpicActivate(args[0], note)
			if err != nil {
				return err
			}
			openDepsNote(after.ID, openDeps)
			var extra map[string]any
			if len(openDeps) > 0 {
				extra = map[string]any{"open_deps": openDeps}
			}
			return emitEpicMutationResult(a, before, after, extra)
		},
	}
	addNoteFlag(cmd, &note, "who asked for this switch and why: a line in the epic's body")
	return cmd
}

func newEpicDeactivateCmd() *cobra.Command {
	var note string
	cmd := &cobra.Command{
		Use:   "deactivate <epic>",
		Short: "Move an epic out of the active lane without closing it (suggests where to return)",
		Long: "Step away from an epic without closing it: it moves from the active lane\n" +
			"to the lane new epics enter. The output carries the\n" +
			"previous-active SUGGESTION (see `epic done --help` — same mechanism, same\n" +
			"contract: computed from each epic's `activated`, never auto-activated,\n" +
			"`unknown` when no epic there has one). A declared successor is not\n" +
			"consulted: the epic has not closed, so its \"after\" has not come.\n\n" +
			"--note says who asked and why: the epic's body gets a\n" +
			"`YYYY-MM-DD HH:MM deactivated — <note>` line, the time in UTC. An epic\n" +
			"that was not active is left as it was, with no line — no switch, so no\n" +
			"record, as `epic activate` writes none for an epic already active. No\n" +
			"command reads the line back. The epic keeps its `activated` field: that\n" +
			"is when it was last opened, and what makes it an epic to return to\n" +
			"later. As on `epic activate`, each run of line breaks in the note\n" +
			"becomes one space, `-` reads stdin and an empty note is exit 2.",
		Example: "  furrow epic deactivate e-k3m9p\n" +
			"  furrow epic deactivate e-k3m9p --note \"user: k3m9p waits for the release\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			note, err := noteFlagText(cmd, note)
			if err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			before, after, err := a.EpicDeactivate(args[0], note)
			if err != nil {
				return err
			}
			return emitWithPreviousSuggest(a, before, after, nil)
		},
	}
	addNoteFlag(cmd, &note, "who asked for this and why: a line in the epic's body (none when the epic was not active)")
	return cmd
}

func newEpicDoneCmd() *cobra.Command {
	var next, note string
	cmd := &cobra.Command{
		Use:   "done <epic>",
		Short: "Close an epic (it leaves the active lane; proposes the declared successor, else the previous active; --activate opens the epic you name)",
		Long: "Close the epic — it moves to the board's done lane — and free its repos'\n" +
			"slots. furrow does NOT pick the next\n" +
			"epic — whoever runs the command chooses — so without --activate the repo is\n" +
			"left with no active epic and `furrow lint` warns epic-no-active until\n" +
			"someone activates one. It PROPOSES, in this order:\n\n" +
			"The DECLARED successor first (`epic set --successor`, the plan written\n" +
			"ahead): the output names it (`successor: <id> … — furrow epic activate\n" +
			"<id>`; `successor_resolved` in --json, null when the epic declared none,\n" +
			"else {id, title, state, declared, declared_by, reason, skipped, open_deps,\n" +
			"held} — the object `epic show` and `brief` carry under the same key, where\n" +
			"`successor` stays the declared id). A declared\n" +
			"epic that already closed is walked past along its own chain (`skipped`) to\n" +
			"the first open one; `reason` is absent when the epic can simply be\n" +
			"activated and otherwise says why not: `active` (no switch to make),\n" +
			"`slot-held` (another epic holds a repo it needs, named in `held`), `no-repo`\n" +
			"(attach one first), `closed` (the whole chain is closed) or `missing` (the\n" +
			"id names no epic). `open_deps` lists the deps it would still cross,\n" +
			"computed after this close — and `epic show` on an epic still open answers\n" +
			"as of its close, so the epic is never its own successor's holder or open\n" +
			"dep. Branch on the fields, never on the line.\n\n" +
			"The PREVIOUS active epic speaks for what the declaration does not cover:\n" +
			"with no declaration at all, exactly as before; with one, only for a freed\n" +
			"repo slot the proposed epic does not span, and never when the epic being\n" +
			"closed was not active (nothing was freed). The `previous` key in --json is\n" +
			"always computed over every repo, as deactivate's is.\n\n" +
			"Closing an epic ahead of its tail is untidy, not broken, so members still\n" +
			"open never REFUSE the close — they are DISCLOSED: a stderr note names them\n" +
			"and --json carries open_members (an array of {id, title, lane, repeat};\n" +
			"[] = none, null = the board could not be read). `furrow lint` then warns\n" +
			"epic-closed for each until it closes, moves to a terminal lane, is re-filed\n" +
			"(`furrow set <id> -e <epic>`), or the epic is reopened.\n\n" +
			"A REPEATING member is called out separately, because its warn does not\n" +
			"clear itself: closing an occurrence mints the next one, which inherits the\n" +
			"epic, so the same warn comes back under this closed epic every cycle. The\n" +
			"fix is one-shot — re-file the live occurrence (`furrow set <id> -e\n" +
			"<open-epic>`) and every later occurrence inherits the new epic.\n\n" +
			"The previous suggestion: among the open epics sharing a repo of\n" +
			"this one that no other active epic holds, the output names the one\n" +
			"activated last (`previous: <id> … — furrow epic activate <id>`, its\n" +
			"time in local time with the offset; a `previous` key in --json, {id,\n" +
			"title, at} with at that epic's `activated` in RFC3339, null = no\n" +
			"suggestion). Another repo's epic is never suggested. An epic with no repo\n" +
			"gets unknown, and one whose repos all still have an active epic gets\n" +
			"none: that focus never left.\n" +
			"An epic that spans a second repo another active epic holds cannot be\n" +
			"activated, so it is passed over for the next-newest one that can: a\n" +
			"non-null `previous` is always an epic `epic activate` accepts. When every\n" +
			"such epic is held that way, the line names the newest and its holders\n" +
			"(`previous: none can open yet (…)`), and `previous` is null.\n" +
			"The answer is COMPUTED fresh from each epic's `activated` field, the\n" +
			"instant `epic activate` last opened it — furrow stores no \"previous\"\n" +
			"pointer that could go stale, and when no epic there was ever activated,\n" +
			"it says `unknown` and leaves the judgement to you. No body is read, so\n" +
			"rewriting one changes nothing here. The suggestion is never executed:\n" +
			"activating remains your call.\n\n" +
			"--activate <epic> is that call made in the same command, when the close\n" +
			"and the switch are one decision: the epic it names — any open epic, the\n" +
			"declared successor or not — is activated right after the close. It is\n" +
			"judged before anything is written, with `epic activate`'s refusals, on\n" +
			"the board as it stands after the close (the slot this epic frees is free;\n" +
			"a dep on this epic no longer waits), so a refused switch closes nothing.\n" +
			"--json keeps every key above and adds `opened`: the opened epic's\n" +
			"before, after and changed, and open_deps when it crosses any. The human\n" +
			"output adds an `opened:` line, and its successor and previous lines\n" +
			"answer, by the rules above, only for the freed repos the opened epic does\n" +
			"not span: for the repos it spans, the next epic was named, and a plan gets\n" +
			"no successor line, whatever its state, when the epic that line would name\n" +
			"spans none of the rest.\n\n" +
			"--note says who asked and why, stamped with the close's instant: the\n" +
			"closed epic's body gets a `YYYY-MM-DD HH:MM closed — <note>` line, the\n" +
			"time in UTC, and beside --activate the opened epic gets the line `epic\n" +
			"activate` writes, with the note — none when it was already active, as\n" +
			"`epic activate` writes none then. A refused close writes neither. As on `epic\n" +
			"activate`, each run of line breaks in the note becomes one space, `-`\n" +
			"reads stdin and an empty note is exit 2.",
		Example: "  furrow epic done e-k3m9p\n" +
			"  furrow epic done e-k3m9p --note \"user: k3m9p is finished\"\n" +
			"  furrow epic done e-k3m9p --activate e-a1b2c --note \"user: k3m9p is finished; a1b2c next\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			note, err := noteFlagText(cmd, note)
			if err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("activate") {
				res, err := a.EpicDoneActivate(args[0], next, note)
				if err != nil {
					return err
				}
				members := a.EpicOpenMembers(res.Closed.ID)
				for _, line := range openMembersNotes(res.Closed.ID, members) {
					stderrNote(line)
				}
				openDepsNote(res.Opened.ID, res.OpenDeps)
				return emitEpicDoneActivateResult(a, res, members)
			}
			before, after, err := a.EpicDone(args[0], note)
			if err != nil {
				return err
			}
			// Disclosure only, and computed AFTER the write: closing an epic ahead of
			// its tail is a warn-level condition (core.EpicProblems' epic-closed),
			// so nothing here may refuse or alter the close.
			members := a.EpicOpenMembers(after.ID)
			for _, line := range openMembersNotes(after.ID, members) {
				stderrNote(line)
			}
			return emitEpicDoneResult(a, before, after, members)
		},
	}
	cmd.Flags().StringVar(&next, "activate", "", "the epic to open right after the close (an epic reference): the close and the switch in one command")
	_ = cmd.Flags().SetAnnotation("activate", operandAnnotation, []string{"true"})
	addNoteFlag(cmd, &note, "who asked for this close and why: a line in the closed epic's body (with --activate, in the opened epic's too unless it was already active)")
	return cmd
}

// emitEpicDoneActivateResult is `epic done --activate`'s tail: done's
// envelope — its previous, successor and open_members computed after BOTH
// writes — plus `opened`, the opened epic's before/after/changed and
// open_deps. Then the human
// lines: the opened epic, then done's own successor and previous lines, which
// answer only for the freed repos the opened epic does not span — for the
// repos it spans, the human named the epic, and the JSON keeps the plan's
// answer for a consumer that wants it.
func emitEpicDoneActivateResult(a *app.App, res *app.DoneActivate, members []app.EpicOpenMember) error {
	var opened map[string]any
	if len(res.OpenDeps) > 0 {
		opened = map[string]any{"open_deps": res.OpenDeps}
	}
	succ := a.SuccessorSuggest(res.Closed.ID)
	prevAll, _ := a.PreviousActiveSuggest(res.Closed.ID)
	if err := emitEpicMutationResult(a, res.ClosedBefore, res.Closed, map[string]any{
		"previous": prevAll, "successor_resolved": succ, "open_members": members,
		"opened": epicMutationEnvelope(res.OpenedBefore, res.Opened, opened),
	}); err != nil {
		return err
	}
	if jsonMode() {
		return nil
	}
	lanes := a.EpicLanes()
	if res.OpenedBefore.IsActive(lanes) {
		fmt.Fprintf(out, "opened: %s %q was already active — no switch to make\n", res.Opened.ID, res.Opened.Title)
	} else {
		fmt.Fprintf(out, "opened: %s %q\n", res.Opened.ID, res.Opened.Title)
	}
	if !res.ClosedBefore.IsActive(lanes) {
		return nil
	}
	left := app.ReposOutside(res.ClosedBefore.Repos, res.Opened)
	if len(left) == 0 {
		return nil
	}
	// A plan spanning none of the left repos speaks for no slot still to
	// fill, so it gets no line.
	if a.SuccessorSpans(succ, left) {
		printSuccessorLines(succ)
		if left = a.UncoveredRepos(succ, left); len(left) == 0 {
			return nil
		}
	}
	prev, held := a.PreviousActiveAmong(res.Closed.ID, left)
	printPreviousLine(prev, held, a.PreviousWaitingAmong(res.Closed.ID, left), left)
	return nil
}

// openDepsNote is the stderr form of an activation's open_deps key: the open
// deps it crossed, which warn and never refuse.
func openDepsNote(id string, deps []string) {
	if len(deps) > 0 {
		fmt.Fprintf(errOut, "note: %s still waits on open epic(s) %s — activating anyway; `furrow epic show %s` shows the edges\n",
			id, strings.Join(deps, ", "), id)
	}
}

// emitEpicDoneResult is `epic done`'s tail: the mutation envelope with the
// declared-successor proposal, the previous-active suggestion and the open
// members, then the human lines — the successor's, and the previous line only
// for the freed slots the proposal leaves uncovered (every slot when nothing
// was declared; none when the closed epic was not active, since nothing was
// freed). Both suggestions are display data computed AFTER the close.
func emitEpicDoneResult(a *app.App, before, after *core.Epic, members []app.EpicOpenMember) error {
	succ := a.SuccessorSuggest(after.ID)
	prev, held := a.PreviousActiveSuggest(after.ID)
	if err := emitEpicMutationResult(a, before, after, map[string]any{
		"previous": prev, "successor_resolved": succ, "open_members": members,
	}); err != nil {
		return err
	}
	if jsonMode() {
		return nil
	}
	if succ == nil {
		printPreviousLine(prev, held, a.PreviousWaitingAmong(after.ID, nil), after.Repos)
		return nil
	}
	printSuccessorLines(succ)
	if !before.IsActive(a.EpicLanes()) {
		return nil
	}
	// A spent or unusable plan leaves every freed slot to the previous line —
	// printed even for a repo-less epic, whose answer is the "unknown" reason.
	if uncovered := a.UncoveredRepos(succ, before.Repos); len(uncovered) > 0 || !succ.Proposed() {
		prev, held := a.PreviousActiveAmong(after.ID, uncovered)
		printPreviousLine(prev, held, a.PreviousWaitingAmong(after.ID, uncovered), uncovered)
	}
	return nil
}

// printSuccessorLines renders the proposal, one line per fact a human acts on:
// the epic and the command, or the reason it cannot simply be activated.
func printSuccessorLines(s *app.ResolvedSuccessor) {
	switch s.Reason {
	case "":
		fmt.Fprintf(out, "successor: %s %q — open with `furrow epic activate %s`\n", s.ID, s.Title, s.ID)
	case app.SuccessorActive:
		fmt.Fprintf(out, "successor: %s %q is already active — no switch to make\n", s.ID, s.Title)
	case app.SuccessorSlotHeld:
		fmt.Fprintf(out, "successor: %s %q cannot open yet — its slot is held (%s); the declaration stays\n", s.ID, s.Title, heldList(s.Held))
	case app.SuccessorNoRepo:
		fmt.Fprintf(out, "successor: %s %q names no repo — attach one (`furrow epic set %s --add-repo <owner/repo>`), then activate it\n", s.ID, s.Title, s.ID)
	case app.SuccessorClosed:
		fmt.Fprintf(out, "successor: %s %q is closed, and its own chain reaches no open epic — the plan is spent\n", s.ID, s.Title)
	case app.SuccessorMissing:
		fmt.Fprintf(out, "successor: %s does not exist — the declaration was dangling (lint: epic-successor-missing)\n", s.ID)
	}
	if len(s.Skipped) > 0 && s.Reason != app.SuccessorClosed {
		fmt.Fprintf(out, "           reached by walking past closed %s\n", strings.Join(s.Skipped, ", "))
	}
	if len(s.OpenDeps) > 0 && s.Reason == "" {
		fmt.Fprintf(out, "           it still waits on open epic(s) %s — activate warns and proceeds\n", strings.Join(s.OpenDeps, ", "))
	}
}

// openMembersNotes renders `epic done`'s stderr disclosure: one line naming the
// members the close left open, and — only when some of them recur — a second
// line calling those out, since a repeating member's epic-closed comes back
// every cycle instead of clearing when the task closes. Nothing open, nothing
// printed; nil members (the board could not be read) says so rather than
// printing a false all-clear.
func openMembersNotes(epicID string, members []app.EpicOpenMember) []string {
	if members == nil {
		return []string{"note: " + epicID + " closed, but the board could not be read to report the members it leaves open — check with `furrow epic show " + epicID + "`"}
	}
	if len(members) == 0 {
		return nil
	}
	lines := []string{fmt.Sprintf(
		"note: %s closed with %d open member(s): %s — `furrow lint` warns epic-closed for each until it closes, moves to a terminal lane, is re-filed (`furrow set <id> -e <epic>`), or the epic is reopened",
		epicID, len(members), namedMemberIDs(members))}
	if rep := app.RepeatingMembers(members); len(rep) > 0 {
		verb := "repeats"
		if len(rep) > 1 {
			verb = "repeat"
		}
		lines = append(lines, fmt.Sprintf(
			"note: %d of them %s: %s — closing an occurrence mints the next one under this CLOSED epic, so the warn returns every cycle; re-file the live occurrence once (`furrow set %s -e <open-epic>`) and the whole series follows",
			len(rep), verb, namedMemberIDs(rep), rep[0].ID))
	}
	return lines
}

// namedMemberIDs names at most three ids, "+N more" for the rest — incomingLine's
// cap, for its reason: the count is exact, the line stays legible, and the full
// list is the JSON open_members key.
func namedMemberIDs(members []app.EpicOpenMember) string {
	n, more := app.CapNames(len(members))
	ids := make([]string, n)
	for i, m := range members[:n] {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ") + more
}

// emitWithPreviousSuggest is deactivate's tail (done's is emitEpicDoneResult,
// which adds the declared successor): the usual epic mutation envelope plus
// the previous-active suggestion — a `previous` key in JSON (always present
// on both verbs; null = no suggestion, so a consumer can tell "computed, no
// answer" apart from an older binary that lacks the key) and one human line
// after the mutation line. The suggestion is display data: it is computed
// AFTER the mutation succeeded and can never affect it.
func emitWithPreviousSuggest(a *app.App, before, after *core.Epic, extra map[string]any) error {
	prev, held := a.PreviousActiveSuggest(after.ID)
	keys := map[string]any{"previous": prev}
	for k, v := range extra {
		keys[k] = v
	}
	if err := emitEpicMutationResult(a, before, after, keys); err != nil {
		return err
	}
	if jsonMode() {
		return nil
	}
	printPreviousLine(prev, held, a.PreviousWaitingAmong(after.ID, nil), after.Repos)
	return nil
}

// heldList renders a held map (repo -> the epic holding its slot) the one way
// the successor and previous lines print it: `<repo> by <id>`, sorted.
func heldList(held map[string]string) string {
	parts := make([]string, 0, len(held))
	for repo, id := range held {
		parts = append(parts, repo+" by "+id)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// printPreviousLine is the one human line of the previous-active suggestion,
// which alone says WHY there is none: the repos' focus never left, every
// epic activated before waits on a held slot (waiting names the newest), no
// repo, or no epic there was ever activated. repos are the ones the answer was computed over.
func printPreviousLine(prev *app.PreviousActive, held map[string]string, waiting *app.PreviousWaiting, repos []string) {
	switch {
	case prev != nil:
		fmt.Fprintf(out, "previous: %s %q (activated %s) — return with `furrow epic activate %s`\n", prev.ID, prev.Title, humanTime(prev.At), prev.ID)
	case len(held) > 0:
		fmt.Fprintf(out, "previous: none (still held: %s — nothing to return to)\n", heldList(held))
	case waiting != nil:
		fmt.Fprintf(out, "previous: none can open yet (the one activated last is %s %q, which waits on a held slot: %s) — pick one with `furrow epic ls`\n", waiting.ID, waiting.Title, heldList(waiting.Held))
	case len(repos) == 0:
		fmt.Fprintln(out, "previous: unknown (this epic has no repo, so no epic shares one — pick one with `furrow epic ls`)")
	default:
		fmt.Fprintln(out, "previous: unknown (no open epic in its repos was ever activated — pick one with `furrow epic ls`)")
	}
}

func newEpicReopenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reopen <epic>",
		Short: "Reopen a closed epic (clears closed; never re-activates)",
		Long: "Move a closed epic back to the lane new epics enter, which clears its\n" +
			"closed stamp — the CLI way back for an epic closed by\n" +
			"mistake (before this verb, recovery meant hand-editing the shard, which\n" +
			"the store contract forbids, or a git revert on the board repo). The epic\n" +
			"comes back OPEN and INACTIVE: reopening is one deliberate act, choosing\n" +
			"it again (`furrow epic activate`) is another, and furrow never chains\n" +
			"them. Reopening an already-open epic is exit 2 (mirroring `epic done`'s\n" +
			"already-closed refusal).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			before, after, err := a.EpicReopen(args[0])
			if err != nil {
				return err
			}
			return emitEpicMutationResult(a, before, after, nil)
		},
	}
}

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
