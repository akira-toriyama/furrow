package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newAddCmd() *cobra.Command {
	var (
		lane       string
		priority   int
		value      int
		effort     int
		labels     []string
		repos      []string
		draft      bool
		deps       []string
		refs       []string
		body       bodyFlags
		checks     []string
		stdin      bool
		batch      string
		epicRef    string
		start      string
		due        string
		repeatSpec string
		followsRef string
		unfiled    bool
		assignee   string
	)
	cmd := &cobra.Command{
		Use:   "add <title>...",
		Short: "Add a task (or many with --stdin / --batch)",
		Long: "Add a task. The id is assigned automatically (frozen, never reused) and a\n" +
			"bodies/<id>.md file is created, seeded with the title as a heading. It takes\n" +
			"one title, a list of titles, or a file of task objects:\n" +
			"\n" +
			"  furrow add \"<title>\" --lane ready -e <epic>\n" +
			"  furrow add --stdin -l chore              # one title per line, one write\n" +
			"  furrow add --batch plan.ndjson --json    # one JSON object per task\n" +
			"\n" +
			"The paragraphs go in the order one add meets them — where the task belongs,\n" +
			"its epic, its body, its estimates, its start, due and repeat — then the two\n" +
			"bulk forms, --stdin and --batch.\n" +
			"\n" +
			"Where a task belongs: with no -r it belongs to the board repo (the repo of the\n" +
			"checkout the add runs in; `furrow board` prints it as the scope), and with no\n" +
			"board repo it is a draft, which stderr says when neither --draft nor a scope\n" +
			"declared as `repo = \"\"` asked for one. -r names where it belongs INSTEAD: the\n" +
			"board repo is not added to the repos -r names. A task filed for another repo\n" +
			"this way is delegated to the board repo — `assignee_repo` is set to it, a\n" +
			"stderr note says so — so a `next` scoped to this checkout's repo still lists\n" +
			"what was filed here, whichever repo it belongs to. Name the board repo among\n" +
			"the -r values and the task belongs to it too, with no assignee repo.\n" +
			"--assignee-repo <repo> names the repo that works the task yourself (resolved\n" +
			"as -r is; it need not be one of the task's repos) and replaces that\n" +
			"derivation: `-r <repo> --assignee-repo <repo>` files a wish for another repo\n" +
			"to act on, in that repo's `next` and not in this one's.\n" +
			"`furrow set <id> --clear-assignee-repo` removes an assignee repo afterwards.\n" +
			"\n" +
			"Epic: an -e/--epic miss is exit 2 (epic-not-found, with the nearest few\n" +
			"epics in candidates when the board has any), and a task's id is a miss also\n" +
			"when an epic's title quotes it. A bare add (no -e) files under the active\n" +
			"epic that is using the scope's repo (its `repos`, `furrow epic --help`), and\n" +
			"says so on stderr. When none is, it files under the board's only active\n" +
			"epic while that one uses no repo: a new epic's first task, whatever its\n" +
			"repo, and the next task of a finished epic when they share a repo (its\n" +
			"`member_repos`). With two candidates, or none, the task is unfiled.\n" +
			"--unfiled creates the task in no epic, also where a bare add would\n" +
			"inherit one; an empty -e '' is exit 2, never that. Leaving a task\n" +
			"unfiled is legal; a board that sets [lint].epic_required gets lint's\n" +
			"epic-required error for an open one.\n" +
			"\n" +
			"Body: --body is the markdown ITSELF (`-` reads stdin); --body-file <path>\n" +
			"reads it from a file, and an empty body is exit 2 from either. A one-line\n" +
			"--body naming an existing file is exit 2 with the spellings that work in\n" +
			"candidates — never a task whose body is the path.\n" +
			"\n" +
			"Estimates: an out-of-range --value/--effort clamps to 1..5 with a stderr note.\n" +
			"\n" +
			"Due: --due is the deadline, the instant to finish by: `2026-08-04` (that WHOLE\n" +
			"day — it binds 23:59:59 in the board's calendar, so the day never starts out\n" +
			"overdue), `2026-08-04T10:30` in that calendar (a clock a DST change skips\n" +
			"lands the gap's width later), an RFC3339 instant, or a signed offset such as\n" +
			"`+1d`.\n" +
			"\n" +
			"Start: --start is the instant before which the task is not to be started — a\n" +
			"date you set, never a record of when work began — in the same spellings, a\n" +
			"bare day binding the FIRST instant of that day. Until then `next` leaves the\n" +
			"task out and it is not is:actionable, except in a lane [start].ignore_lanes\n" +
			"names; nothing stops you starting it by hand. A --start later than --due is\n" +
			"exit 2, the same instant for both is not. Use it for work a calendar day\n" +
			"holds back; for work another task holds back use --dep, which needs no\n" +
			"re-dating when that one ends early or late.\n" +
			"\n" +
			"Repeat: --repeat makes the task RECUR: a short spelling (daily, every <n>\n" +
			"days, weekly, weekly on <days>, every <n> weeks on <days>, monthly, monthly on\n" +
			"<day-of-month>, monthly on last, monthly on <nth> <weekday>, monthly on last\n" +
			"<weekday>, every <n> months on <day-of-month>, yearly, every <n> years),\n" +
			"optionally ending in `until <date>` or `for <n> times` (never both), or a raw\n" +
			"RFC 5545 RRULE line — minus a DTSTART, which is exit 2 in either spelling: the\n" +
			"series counts from --due, or from --start when the task has no due, so\n" +
			"--repeat requires one of them, and that first date becomes the immovable\n" +
			"series anchor. In a raw line an UNTIL that is a bare date (`UNTIL=20270108`)\n" +
			"takes in that whole day, as `until 2027-01-08` does; one with a clock is UTC,\n" +
			"Z or not; and a part written twice is exit 2. With a due and a start both,\n" +
			"each next occurrence keeps the days between the two (`furrow done --help`).\n" +
			"The anchor need not land on the rule: an off-lattice one is a live occurrence\n" +
			"OUTSIDE the series (`--due <a Friday> --repeat 'weekly on mon for 3 times'` is\n" +
			"four tasks), and a stderr note names the rule's own first date. A day past 28\n" +
			"SKIPS the months that lack it (`monthly on last` always lands), as does a 5th\n" +
			"weekday (`monthly on last fri` always lands), and February 29 skips the years\n" +
			"that lack one, as day 366 and week 53 do in a raw line. Each, counted from\n" +
			"either end, says so at bind time, and --json carries the same messages in\n" +
			"`repeat_warnings` beside the created task ([] when there are none). Only a\n" +
			"close advances a series — see `furrow done --help`.\n" +
			"\n" +
			"With --stdin, read one title per line from stdin and create them all in a\n" +
			"single write (blank lines skipped); the shared flags apply to every task.\n" +
			"\n" +
			"With --batch <file|->, read NDJSON — one JSON object per line, one task each —\n" +
			"and create them all in a single write with per-task fields: title (required),\n" +
			"lane, priority, value, effort, labels, repos, draft, assignee_repo, epic,\n" +
			"unfiled (true = no epic, on purpose), deps, refs, body, checklist, start, due,\n" +
			"repeat, follows (the epic whose day start and due follow) and key. An unknown\n" +
			"field is exit 2 with the vocabulary in candidates; a field written twice on a\n" +
			"line, one of the wrong type and an empty string are exit 2 too. The shared\n" +
			"flags are the defaults: a scalar field on the line replaces the flag's value,\n" +
			"a list field (labels, repos, deps, refs, checklist) unions with it. A\n" +
			"checklist entry is a string (an unticked item) or the shard's own item object\n" +
			"{\"text\": \"...\", \"done\": true}, so a board exported with its ticks reads\n" +
			"back with them; a key the object does not have is exit 2, like an unknown\n" +
			"field.\n" +
			"\n" +
			"Keys in a batch: `key` names the line INSIDE the batch only: a dep may cite\n" +
			"another line's key instead of an id, and a [[key]] in a title, body, or\n" +
			"checklist item becomes [[id]] once ids are minted — so an epic with a\n" +
			"dependency graph is written in one file, in any order, with no id known in\n" +
			"advance. Keys never reach the board; --json echoes each task's key beside it\n" +
			"(null for none), which is how a caller learns the ids. A duplicate key, a key\n" +
			"that is an existing id, a dep naming neither an id nor a key, or a dep cycle\n" +
			"inside the batch is exit 2 and writes nothing.",
		Example: "  furrow add \"Wire up the config loader\"\n" +
			"  furrow add \"Fix flaky sync test\" --lane ready -l bug --value 4 --effort 2\n" +
			"  furrow add \"Cross-repo epic\" -r akira-toriyama/furrow -r akira-toriyama/cifail\n" +
			"  furrow add \"Expose the exit code\" -r owner/lib --assignee-repo owner/lib   # owner/lib works it\n" +
			"  furrow add \"File the report\" --due 2026-08-04T10:30\n" +
			"  furrow add \"Post the New Year cards\" --lane ready --start 2026-12-30 --due 2026-12-31\n" +
			"  furrow add \"Design the cache\" --body-file notes.md\n" +
			"  git grep -l TODO | furrow add --stdin -l chore   # one task per line\n" +
			"  furrow add --batch plan.ndjson -e travel --json   # per-task fields, keys for deps and [[links]]",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// The board lock is taken once stdin is read to its end — the body
			// here, the titles or the NDJSON in addFromStdin / addFromBatch.
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			// `--body -` / `--body-file -` read the initial body from stdin (the
			// shared `-`=stdin convention; `note`/`done --note` honor it too).
			// `--stdin` (one title per line) and `--batch -` also consume stdin, so
			// no two of them can read it.
			bodyStdin := body.stdinFlag()
			if bodyStdin != "" && stdin {
				return core.Validationf("", "cannot combine --stdin with %s - (stdin has a single stream)", bodyStdin)
			}
			if batch != "" && stdin {
				return core.Validationf("", "cannot combine --batch with --stdin (one bulk input per call)")
			}
			if batch == "-" && bodyStdin != "" {
				return core.Validationf("", "cannot combine --batch - with %s - (stdin has a single stream)", bodyStdin)
			}
			// An empty --due is exit 2 here for the same reason it is on `set`: a
			// caller interpolating an unset variable (`--due "$WHEN"`) means a bug,
			// and silently creating a DATELESS task would drop the promise where
			// nothing — not brief, not lint — could ever report it again.
			if err := emptyFlagRemedyErr(cmd, "",
				flagRemedy{"epic", "pass the epic to file the task under, or use --unfiled to create it in none"},
				flagRemedy{"repo", "pass a repo (owner/repo or a unique short name), or use --draft to create the task with none"},
				flagRemedy{"assignee-repo", "pass the repo that works the task, or drop the flag"},
				flagRemedy{"lane", "pass a lane, or drop the flag for the default lane"},
				flagRemedy{"label", "pass a label, or drop the flag"},
				flagRemedy{"dep", "pass the id of a task this one waits on, or drop the flag"},
				flagRemedy{"start", "pass a date, or drop the flag to create the task without one"},
				flagRemedy{"due", "pass a date, or drop the flag to create the task without one"},
				flagRemedy{"repeat", "pass a rule, or drop the flag to create the task without one"},
				flagRemedy{"follows", "pass the epic whose day the task's dates follow, or drop the flag"},
			); err != nil {
				return err
			}
			// Every argument-shape refusal comes BEFORE the body is resolved:
			// resolving may read stdin to EOF, and a call that was never going to
			// run must fail without waiting on a stream that may not close.
			switch {
			case stdin && len(args) > 0:
				return core.Validationf("", "cannot combine --stdin with title arguments")
			case batch != "" && len(args) > 0:
				return core.Validationf("", "cannot combine --batch with title arguments")
			case !stdin && batch == "" && len(args) == 0:
				return core.Validationf("", "provide a title, --stdin to read titles from stdin, or --batch <file|-> for NDJSON")
			}
			// Resolved ONCE, for every add path: the body is a shared flag, so the
			// bulk paths must get the file's or stdin's text too, never the flag's
			// raw spelling. The conflict checks above left stdin free whenever this
			// reads it.
			bodyText, err := body.text(cmd, !stdin && batch != "-")
			if err != nil {
				return err
			}
			opts := app.AddOpts{
				Lane: lane, Labels: labels, Repos: repos, Draft: draft, AssigneeRepo: assignee,
				Deps: deps, Refs: refs, Body: bodyText, Checklist: app.UncheckedItems(checks),
				Epic: epicRef, Start: start, Due: due, Repeat: repeatSpec, Follows: followsRef,
				// --unfiled means "no epic, on purpose" — it suppresses the
				// active-epic inheritance a bare add gets.
				NoEpic: unfiled,
			}
			if cmd.Flags().Changed("priority") {
				p := priority
				opts.Priority = &p
			}
			if cmd.Flags().Changed("value") {
				v := value
				opts.Value = &v
			}
			if cmd.Flags().Changed("effort") {
				e := effort
				opts.Effort = &e
			}

			if stdin {
				return addFromStdin(cmd, a, lock, opts)
			}
			if batch != "" {
				return addFromBatch(cmd, a, lock, batch, opts)
			}
			if err := lock(); err != nil {
				return err
			}
			t, err := a.Add(strings.Join(args, " "), opts)
			if err != nil {
				return err
			}
			// Signal a clamped estimate on stderr (an explicit --value/--effort
			// silently rounded to 1..5), matching value/effort/set. stdout stays
			// the created task.
			warnClamp("value", opts.Value, t.Value)
			warnClamp("effort", opts.Effort, t.Effort)
			warnDrafted(a, opts.Draft, draftCount([]core.Task{*t}))
			noteInheritedEpic(cmd, []core.Task{*t})
			noteDelegatedHere(opts, []core.Task{*t})
			warns := noteRepeatBinds(a, []core.Task{*t})
			printOK("added", newAddedTaskView(*t, "", warns[0]))
			return nil
		},
	}
	cmd.Flags().StringVar(&lane, "lane", "", "lane (default: config lanes.default)")
	cmd.Flags().IntVarP(&priority, "priority", "p", 0, "explicit priority (default: append in lane; a value already held in the lane is disclosed in a note)")
	cmd.Flags().IntVar(&value, "value", 0, "coarse 1..5 value estimate (clamped; omit to leave unset)")
	cmd.Flags().IntVar(&effort, "effort", 0, "coarse 1..5 effort estimate (clamped; omit to leave unset)")
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVarP(&repos, "repo", "r", nil, "repo the task belongs to (owner/repo, or a unique short name; repeatable; comma-separated; default: the board repo, which -r replaces)")
	cmd.Flags().BoolVar(&draft, "draft", false, "create as a draft (no repo attached; suppresses the board repo); conflicts with -r")
	cmd.Flags().StringVar(&assignee, "assignee-repo", "", "name the one repo that works the task (owner/repo or a unique short name; it need not be one of the task's repos)")
	cmd.Flags().StringVarP(&epicRef, "epic", "e", "", "epic to file this task under (id, unique id prefix, or unique title substring; default: the scope's single active epic)")
	cmd.Flags().BoolVar(&unfiled, "unfiled", false, "create in no epic (suppresses the active-epic inheritance); conflicts with -e")
	cmd.MarkFlagsMutuallyExclusive("epic", "unfiled")
	cmd.Flags().StringVar(&start, "start", "", "do not start this before a date: 2026-12-30 (from the first instant of that day), 2026-12-30T10:30, an RFC3339 instant, or an offset like +1d; next leaves the task out until then")
	cmd.Flags().StringVar(&due, "due", "", "the deadline, to finish this by: 2026-08-04 (that whole day), 2026-08-04T10:30, an RFC3339 instant, or an offset like +1d")
	cmd.Flags().StringVar(&repeatSpec, "repeat", "", "recur when closed: daily | every 2 weeks on mon,thu | monthly on last fri | ... (needs --due or --start; a raw RRULE line also works, minus a DTSTART — the series counts from --due, or from --start when there is no due)")
	cmd.Flags().StringVar(&followsRef, "follows", "", "make the task's dates follow this epic's day (the epic must carry one; needs --due or --start, refused beside --repeat): when the day moves, so do they")
	cmd.MarkFlagsMutuallyExclusive("follows", "repeat")
	cmd.Flags().StringSliceVar(&deps, "dep", nil, "dependency task id (repeatable; comma-separated)")
	cmd.Flags().StringArrayVar(&refs, "ref", nil, "reference (file:line or URL; verbatim; repeatable)")
	body.register(cmd, "initial body markdown itself, never a path ('-' reads stdin; default: a heading from the title)")
	cmd.Flags().StringArrayVar(&checks, "check", nil, "seed an unchecked checklist item (repeatable; text verbatim)")
	cmd.Flags().BoolVar(&stdin, "stdin", false, "read one task title per line from stdin; create all in one write")
	cmd.Flags().StringVar(&batch, "batch", "", "read NDJSON (one task object per line; '-' = stdin) with per-task fields and batch-local keys for deps and [[links]]; create all in one write")
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		// --stdin and --batch bring the titles themselves, so beside them an
		// unknown flag is never one.
		if !stdin && batch == "" && isDashText(c, err, 0) {
			return dashTextErr(err, "a title starting with '-' needs a `--` separator: furrow add -- \"<title>\"")
		}
		return err
	})
	return cmd
}

// addFromStdin bulk-creates one task per non-blank stdin line via a single
// atomic write (app.AddMany). The command's shared flags apply to every task.
func addFromStdin(cmd *cobra.Command, a *app.App, lock func() error, opts app.AddOpts) error {
	data, err := readStdin(cmd)
	if err != nil {
		return err
	}
	var specs []app.AddSpec
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024) // tolerate long title lines
	// Physical lines, blank ones counted: the line a validation error names.
	lineNo := 0
	for sc.Scan() {
		lineNo++
		title := strings.TrimSpace(sc.Text())
		if title == "" {
			continue
		}
		specs = append(specs, app.AddSpec{Title: title, AddOpts: opts, Line: lineNo})
	}
	if err := sc.Err(); err != nil {
		return core.Internalf("", "reading stdin: %v", err)
	}
	if len(specs) == 0 {
		return core.Validationf("", "no task titles on stdin")
	}
	if err := lock(); err != nil { // stdin is read: take the board lock for the write
		return err
	}
	created, err := a.AddMany(specs, "--stdin")
	if err != nil {
		return err
	}
	// Every line carries the flags' estimate, so one task answers for all.
	warnClamp("value", opts.Value, created[0].Value)
	warnClamp("effort", opts.Effort, created[0].Effort)
	warnDrafted(a, opts.Draft, draftCount(created))
	noteInheritedEpic(cmd, created)
	noteDelegatedHere(opts, created)
	warns := noteRepeatBinds(a, created)
	views := make([]addedTaskView, 0, len(created))
	for i := range created {
		views = append(views, newAddedTaskView(created[i], "", warns[i]))
	}
	emitList(views, func() { printTaskTable(a, created) })
	return nil
}

// addedTaskView is a created task plus what only the add knows: the batch key
// it was declared under (shards never carry it) and the bind-time notes of the
// rule it bound — the machine twin of noteRepeatBinds's stderr lines, since a
// front-end reads only stdout on exit 0. Both keys are on every row, null and []
// when there is nothing to say. The row is embedded, so listItemView's rule about
// MarshalJSON applies.
type addedTaskView struct {
	taskRow
	Key            *string  `json:"key"`
	RepeatWarnings []string `json:"repeat_warnings"`
}

func newAddedTaskView(t core.Task, key string, warnings []string) addedTaskView {
	return addedTaskView{taskRow: newTaskRow(t), Key: orNull(key), RepeatWarnings: append([]string{}, warnings...)}
}

// noteRepeatBinds says, once per distinct note, what a rule this add bound will
// do that the operator almost certainly did not ask for — a day some months
// lack, an anchor the rule does not land on — and returns each task's notes,
// positionally, for its JSON view. Said at BIND time because the alternative is
// finding out in March, or at the close that hands out one occurrence more than
// the count.
func noteRepeatBinds(a *app.App, created []core.Task) [][]string {
	warns := make([][]string, len(created))
	for i := range created {
		warns[i] = a.RepeatWarnings(&created[i])
	}
	noteOnce(warns...)
	return warns
}

// noteInheritedEpic discloses on stderr that a bare add (no -e) filed the
// created task(s) under the scope's single active epic — the inheritance must
// never be silent, and the escape (`--unfiled` now, `set <id> --clear-epic`
// after) rides in the same line. One note per command, whatever the arity.
func noteInheritedEpic(cmd *cobra.Command, created []core.Task) {
	if cmd.Flags().Changed("epic") {
		return // explicit -e: nothing was inherited
	}
	n, epic := 0, ""
	for _, t := range created {
		if t.Epic != "" {
			n++
			epic = t.Epic
		}
	}
	if n == 0 {
		return
	}
	fmt.Fprintf(errOut, "note: filed under active epic %s (inherited; --unfiled creates unfiled, `furrow set <id> --clear-epic` unfiles)\n", epic)
}

// noteDelegatedHere discloses on stderr that an add made this checkout's repo
// the assignee repo of what it created: -r named where the task belongs, that
// left this repo out, and the task is handed to this checkout so that it stays
// in its next (app's placeAdd). Never silent — it is a field nobody typed —
// and the line carries both ways out. shared is the opts every created task
// was made with: an add that named its own assignee repo derived nothing, so
// it has nothing to disclose (--batch passes only the lines that named none).
// One note per command, whatever the arity: an add runs in one checkout, so
// every delegated task names the same repo.
func noteDelegatedHere(shared app.AddOpts, created []core.Task) {
	if shared.AssigneeRepo != "" {
		return
	}
	n, repo := 0, ""
	for _, t := range created {
		if t.AssigneeRepo != "" {
			n++
			repo = t.AssigneeRepo
		}
	}
	if n == 0 {
		return
	}
	fmt.Fprintf(errOut, "note: %d task(s) delegated to %s — -r names where a task belongs, and this checkout works it (assignee repo; `--assignee-repo <repo>` on add names another, `furrow set <id> --clear-assignee-repo` hands it to the repos it belongs to)\n", n, repo)
}

// warnDrafted says on stderr that an add drafted — n tasks landed repo-less,
// NOT because --draft asked for it. Inside a configured board's own tree that
// is doctor's scope-shadowed finding, raised at the moment it bites; on a
// board no scope declaration reaches it is the note naming default_repo
// (app.UnscopedDraftNote). One line, exit unchanged — the write is never
// blocked, it just stops being silent. A failed "auto" has spoken at open.
func warnDrafted(a *app.App, draftFlag bool, n int) {
	if draftFlag || n == 0 {
		return
	}
	if w := a.ShadowedDraftWarning("."); w != "" {
		stderrWarn(w)
		return
	}
	if note := a.UnscopedDraftNote(n); note != "" {
		stderrNote(note)
	}
}

// draftCount counts the created tasks that carry no repo.
func draftCount(created []core.Task) int {
	n := 0
	for i := range created {
		if len(created[i].Repos) == 0 {
			n++
		}
	}
	return n
}

func newEditCmd() *cobra.Command {
	var body bodyFlags
	var section sectionWrite
	var replace string
	cmd := &cobra.Command{
		Use:   "edit <id>",
		Short: "Edit a task's or epic's markdown body in $EDITOR, or replace it, or one --section of it, with --body, or strings in it with --replace",
		Long: "Open bodies/<id>.md in an editor: $FURROW_EDITOR, else $VISUAL, else $EDITOR,\n" +
			"else vi. In a non-interactive context (no TTY) it prints the absolute body\n" +
			"path instead of launching an editor, so an agent can edit the file directly.\n" +
			"Either way that is a hand edit: `updated` does not advance.\n\n" +
			"--body \"<markdown>\" skips the editor entirely: it REPLACES the whole body\n" +
			"AND stamps the entity's `updated`, in one command — the non-interactive\n" +
			"edit. Pass `-` to read the new body from stdin (the shared `-`=stdin\n" +
			"convention; `add --body`, `note`, and `done --note` honor it too), or\n" +
			"--body-file <path> to read it from a file. --body is never a path: a\n" +
			"one-line value naming an existing file is exit 2 with both spellings in\n" +
			"candidates, not a body that says only the path. An\n" +
			"empty replacement is exit 2, never a silent clear. A replacement equal to\n" +
			"the stored body (after trailing newlines collapse to one) writes nothing\n" +
			"and leaves `updated` alone — writing back an unchanged editor buffer\n" +
			"resets no staleness clock; the line reads `unchanged <id>`, and --json\n" +
			"omits `replaced_bytes` (when present, the bytes written). Unlike a\n" +
			"direct file edit, which leaves `updated` stale, --body keeps the\n" +
			"staleness signals (revisit, lint's reconcile-gap) honest — prefer\n" +
			"`furrow note <id>` when you mean to APPEND a progress paragraph rather\n" +
			"than rewrite.\n\n" +
			"--section <heading> makes the replacement one section's instead of the\n" +
			"whole body's: the section `furrow show <id> --section <heading>` prints,\n" +
			"named as that flag takes it (the heading's text, or `## text` for that\n" +
			"level alone; the heading that says exactly that, else the one that begins\n" +
			"so). The replacement is that one section, with or without its heading. When\n" +
			"its first line is a heading of the section's level, the heading is replaced\n" +
			"too: what `show --section` printed goes back as it came, and a heading can\n" +
			"be reworded. Any other first line keeps the heading and replaces what is\n" +
			"under it, the sections below it included. The other lines are written as\n" +
			"they are, except that a heading at or above the section's level is exit 2,\n" +
			"as is a first line above it and a code fence left open ahead of a later\n" +
			"heading: the section written would not end where the replacement does. To\n" +
			"add a section after this one, `furrow note <id> --section <heading>` with\n" +
			"the new heading as the first line. Nothing outside the section changes by a\n" +
			"byte; inside it, one blank line sets the replacement off from a kept heading\n" +
			"and from the heading that follows. A section is never made by naming it: a\n" +
			"heading the body does not have (kind section-not-found) or has several of\n" +
			"(section-ambiguous) is exit 2 with the headings in candidates, and nothing\n" +
			"is written. The line reads `edited <id> in ## <heading>`, and --json carries\n" +
			"`section`, the heading as the body now holds it — read it, since a text that\n" +
			"only begins a heading may reach another than you meant — beside\n" +
			"`replaced_bytes`, which then counts the section's bytes as `show --outline`\n" +
			"does. A section that already reads so writes nothing, as a whole body does.\n\n" +
			"--replace <file|-> changes strings in the body and leaves every other byte of\n" +
			"it: the edit for one sentence, or one row of a table. The input is NDJSON,\n" +
			"{\"old\": \"<text>\", \"new\": \"<text>\"} a line, read as strictly as `add --batch`\n" +
			"reads its own. In a text a line break is written \\n, a double quote \\\" and a\n" +
			"backslash \\\\, as JSON has it; an empty `new` takes the text out. The\n" +
			"replacements are made in line order, each in the body the ones before it\n" +
			"left, and `old` must be there in exactly one place, white space included.\n" +
			"When one of them cannot be made none is: exit 2, nothing is written, and\n" +
			"`details` {replacement, old_matches, new_matches} says which one it was,\n" +
			"counted from 1, and in how many places its two texts are. With `old` in\n" +
			"several places, add the text around the one you mean to both. A replacement\n" +
			"that is in the body already is refused too, so a command whose answer was\n" +
			"lost can be run again. Read the body before that when a line changes what an\n" +
			"earlier line wrote, or takes out one of two equal texts side by side: such a\n" +
			"replacement may be made twice. The body is read and written in one turn: what\n" +
			"others wrote to it stays, and --expect-updated is not needed. A task's\n" +
			"`# title` line is not changed this way but by `furrow set <id> --title`, and\n" +
			"an epic's, while it reads the title, by `furrow epic set <id> --title`.\n" +
			"--json carries `replacements`, how many were made, unless the body reads\n" +
			"as it did.\n\n" +
			"A new body or section carries only what its author read, so whatever anyone\n" +
			"wrote there after that read is gone once it lands. --expect-updated\n" +
			"<updated> stops that: pass the `updated` that `furrow show <id> --json`\n" +
			"gave with the body you rewrote, and a task or epic written since then is\n" +
			"refused — exit 2, kind `stale-read`, `details` {expected, actual}, and\n" +
			"nothing is written, neither the body nor `updated`. The way on is to read\n" +
			"it again (`furrow show <id> --json`), redo the edit on that body, and pass\n" +
			"its `updated`. An edit that would change nothing is not refused, so one that\n" +
			"landed can be sent again as it was. Instants are compared, so any zone's\n" +
			"spelling of the stamp matches. The flag sees what moves `updated` and\n" +
			"nothing else: a write in the same second as the stamp (it has one-second\n" +
			"resolution), a hand edit of the body file, and the [[id]] links `rm --force`\n" +
			"rewrites in a body are not seen. Without the flag the replacement lands whatever\n" +
			"happened in between. Only this write takes the flag: no other write\n" +
			"undoes what another writer made.\n\n" +
			"The flag compares with this checkout's copy of the board. What another\n" +
			"clone wrote and this one has not pulled is not seen: the replacement\n" +
			"lands here, and the `furrow sync` where the two writes meet merges the\n" +
			"bodies line by line and keeps both sides' lines (the `merge=union` that\n" +
			"`furrow init` sets for bodies). Nothing is lost, and a section both\n" +
			"rewrote then holds both versions. So run `furrow sync` before the read,\n" +
			"and read the body again after the sync that follows the write.\n\n" +
			"<id> may name a TASK or an EPIC — both entities' prose lives in the one\n" +
			"bodies/ directory, so this is the same file either way; store membership\n" +
			"routes it, never the id's prefix. A task id the board does not hold is exit 1\n" +
			"(kind not-found), also when an epic's title quotes it.",
		Example: "  furrow edit t-k3m9p\n" +
			"  furrow edit t-k3m9p --body-file plan.md    # replace the body from a file\n" +
			"  ridge-editor-save | furrow edit t-k3m9p --body -   # replace from stdin\n" +
			"  furrow edit t-k3m9p --body-file plan.md --expect-updated 2026-12-15T07:02:09Z   # refused if written since that read\n" +
			"  furrow show t-k3m9p --section Plan > plan.md    # one section: read it, edit the file,\n" +
			"  furrow edit t-k3m9p --section Plan --body-file plan.md   # and write it back\n" +
			"  furrow edit t-k3m9p --replace - <<'EOF'    # quote EOF, or the shell reads $ and ` in the text\n" +
			"  {\"old\": \"| port | open |\", \"new\": \"| port | closed |\"}\n" +
			"  {\"old\": \"Next: measure.\\n\", \"new\": \"Next: write it up.\\n\\nMeasured twice.\\n\"}\n" +
			"  EOF",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				// `-` after the id is note's way to say stdin, and an unquoted
				// heading or markdown arrives as its words.
				return core.Validationf("", "edit takes one id, received %d arguments — what it writes comes in by a flag: `--body -` reads the markdown on stdin and `--replace -` the replacements; quote a flag's value that has spaces", len(args))
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			in, err := section.arg(cmd, args[0]) // before stdin is read
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("replace") {
				if body.given(cmd) || in != "" {
					return core.Validationf(args[0], "--replace changes the strings it names wherever they are in the body, so it goes with none of --body, --body-file and --section; pass it alone")
				}
				return editReplace(cmd, a, lock, args[0], replace)
			}
			if body.given(cmd) {
				return editSetBody(cmd, a, lock, args[0], &body, in)
			}
			if err := lock(); err != nil { // EditPath may mint an empty body
				return err
			}
			// From here on nothing is written in-process (the editor is a
			// child process; the no-TTY arm only prints the path), so the
			// post-run autocommit must not fire for this invocation.
			disarmAutoCommit()
			// The guard describes a write; the editor path never writes the
			// shard, so a set flag there would be silently meaningless.
			if cmd.Flags().Changed(expectUpdatedFlag) {
				return core.Validationf(args[0], "--expect-updated only applies to a write: --body, --body-file or --replace")
			}
			if in != "" {
				return core.Validationf(args[0], "--section names the section a --body / --body-file replacement writes; pass the replacement with it (`furrow show %s --section %s` reads that section)", core.ShellQuote(args[0]), core.ShellQuote(in))
			}
			path, err := a.EditPath(args[0])
			if err != nil {
				return err
			}
			// furrow's own part is over: the editor may stay open for an hour,
			// and a body is free prose that needs no lock.
			releaseBoardLock()
			if jsonMode() {
				emitObject(map[string]any{"path": path})
				return nil
			}
			// Non-interactive: emit the path; the caller (or Claude) edits it.
			if !isTTY() {
				fmt.Fprintln(out, path)
				return nil
			}
			editor := firstNonEmpty(os.Getenv("FURROW_EDITOR"), os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
			parts := strings.Fields(editor)
			parts = append(parts, path)
			// #nosec G204 -- the command is the operator's own $EDITOR
			// (FURROW_EDITOR/VISUAL/EDITOR), same trust model as git commit.
			ed := exec.Command(parts[0], parts[1:]...)
			ed.Stdin, ed.Stdout, ed.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := ed.Run(); err != nil {
				return core.Internalf(args[0], "editor %q failed: %v", editor, err)
			}
			return nil
		},
	}
	body.register(cmd, "replace the WHOLE body, or the one --section, with this markdown itself, never a path, and advance updated unless it equals what is stored ('-' reads stdin); empty is exit 2")
	section.register(cmd, "replace only the section under this heading, or the one that begins so, with --body / --body-file (none or several = exit 2 + candidates, nothing written)")
	cmd.Flags().StringVar(&replace, "replace", "", "make the replacements this NDJSON file holds, one {\"old\", \"new\"} object a line ('-' reads stdin); the body must hold each old text in exactly one place, or nothing is written (exit 2)")
	addExpectUpdatedFlag(cmd)
	return cmd
}

// editReplace is the `edit --replace` arm: read the replacements, make them
// all or none (app.ReplaceInBody), and report how many as `replacements`.
func editReplace(cmd *cobra.Command, a *app.App, lock func() error, ref, src string) error {
	var data []byte
	var err error
	if src == "-" {
		data, err = readStdin(cmd)
	} else if strings.HasPrefix(strings.TrimSpace(src), "{") {
		return core.Validationf("", "--replace takes a file, or `-` for stdin, and was given the replacements themselves; pipe them to `furrow edit %s --replace -`", core.ShellQuote(ref))
	} else {
		var text string
		text, err = readFileArg("--replace", src)
		data = []byte(text)
	}
	if err != nil {
		return err
	}
	reps, err := parseReplacements(data)
	if err != nil {
		return err
	}
	return emitBodyEdit(cmd, a, lock, ref, bodyEdit{
		task: func(expect *time.Time) (t *core.Task, sec core.Section, wrote bool, err error) {
			t, wrote, err = a.ReplaceInBody(ref, reps, expect)
			return t, sec, wrote, err
		},
		epic: func(expect *time.Time) (before, after *core.Epic, sec core.Section, wrote bool, err error) {
			before, after, wrote, err = a.EpicReplaceInBody(ref, reps, expect)
			return before, after, sec, wrote, err
		},
		wrote: func(core.Section) map[string]any { return map[string]any{"replacements": len(reps)} },
	})
}

// editSetBody is the `edit --body` / `--body-file` arm: resolve the flag pair,
// replace the body, or the one section when section is not "", and report.
// `changed` tracks metadata only, so the envelope surfaces the effect as
// `replaced_bytes` — the byte count written, of the section when it is one,
// not the text echoed back: unlike a note, a body is unbounded and the caller
// just supplied it.
func editSetBody(cmd *cobra.Command, a *app.App, lock func() error, ref string, body *bodyFlags, section string) error {
	text, err := body.text(cmd, true)
	if err != nil {
		return err
	}
	if section != "" {
		return emitBodyEdit(cmd, a, lock, ref, bodyEdit{
			task: func(expect *time.Time) (*core.Task, core.Section, bool, error) {
				return a.SetSection(ref, section, text, expect)
			},
			epic: func(expect *time.Time) (*core.Epic, *core.Epic, core.Section, bool, error) {
				return a.EpicSetSection(ref, section, text, expect)
			},
			wrote: func(sec core.Section) map[string]any {
				return map[string]any{"replaced_bytes": sec.End - sec.Start}
			},
		})
	}
	// The count must match the file: the write appends the trailing newline
	// the normalizer guarantees (a test pins this against the disk).
	written := len(strings.TrimRight(text, "\n")) + 1
	return emitBodyEdit(cmd, a, lock, ref, bodyEdit{
		task: func(expect *time.Time) (t *core.Task, sec core.Section, wrote bool, err error) {
			t, wrote, err = a.SetBody(ref, text, expect)
			return t, sec, wrote, err
		},
		epic: func(expect *time.Time) (before, after *core.Epic, sec core.Section, wrote bool, err error) {
			before, after, wrote, err = a.EpicSetBody(ref, text, expect)
			return before, after, sec, wrote, err
		},
		wrote: func(core.Section) map[string]any { return map[string]any{"replaced_bytes": written} },
	})
}

// bodyEdit is one write of `edit` to a body: the write itself for a task and
// for an epic, and the envelope key that says what it did. sec is the section
// the write was for, as the body holds it afterwards, the zero one when it named
// none; changed is false when the body read so already.
type bodyEdit struct {
	task  func(expect *time.Time) (t *core.Task, sec core.Section, changed bool, err error)
	epic  func(expect *time.Time) (before, after *core.Epic, sec core.Section, changed bool, err error)
	wrote func(sec core.Section) map[string]any
}

// emitBodyEdit runs e on what ref names, a task or an epic by store membership
// (note's contract), and reports it. --expect-updated is parsed before the lock
// and judged inside the write, so a stale read is refused with nothing written.
// A write that changed nothing reads "unchanged", and its own key is OMITTED
// (as `clamped`/`renumbered` are when their event did not happen), never 0; the
// section is named either way.
func emitBodyEdit(cmd *cobra.Command, a *app.App, lock func() error, ref string, e bodyEdit) error {
	expect, err := expectUpdatedArg(cmd, ref)
	if err != nil {
		return err
	}
	if err := lock(); err != nil { // after stdin, before the first store read
		return err
	}
	var sec core.Section
	verb := "unchanged"
	effect := func() map[string]any {
		if verb == "unchanged" {
			return sectionEffect(nil, sec)
		}
		return sectionEffect(e.wrote(sec), sec)
	}
	epic, err := a.RefTargetsEpic(ref)
	if err != nil {
		return err
	}
	if epic {
		before, after, s, changed, err := e.epic(expect)
		if err != nil {
			return err
		}
		if sec = s; changed {
			verb = "edited"
		}
		printEpicMutation(a, verb, before, after, effect())
		return nil
	}
	return emitMutationVerb(a, func() string { return verb }, ref,
		func() (*core.Task, error) {
			t, s, changed, err := e.task(expect)
			if sec = s; changed {
				verb = "edited"
			}
			return t, err
		},
		func(*core.Task) map[string]any { return effect() })
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// isDashText reports whether a flag-parse error is the one a positional TEXT
// starting with '-' produces — pflag reads `furrow add "- x"`'s title as a
// flag group — and not a mistyped flag. `at` is how many positionals precede
// the text (0 for `add <title>`, 1 for `note <id> <text>`).
//
// The offending token must sit in the text's slot, and it must be unable to
// be a flag beside a text: it holds whitespace, which no flag name does, or
// it is the last argument, so the command line has no other text. A typo
// with the text after it (`add --lable x "title"`) is therefore not one, and
// a caller told to add `--` would file the typo as the text.
func isDashText(c *cobra.Command, err error, at int) bool {
	var unknown *pflag.NotExistError
	if !errors.As(err, &unknown) || len(c.Flags().Args()) != at || len(commandLine) == 0 {
		return false
	}
	last := commandLine[len(commandLine)-1]
	if group := unknown.GetSpecifiedShortnames(); group != "" {
		// A shorthand group is reported from its first unknown letter on.
		return strings.ContainsAny(group, " \t\n") ||
			(strings.HasPrefix(last, "-") && !strings.HasPrefix(last, "--") && strings.HasSuffix(last, group))
	}
	name := unknown.GetSpecifiedName()
	return strings.ContainsAny(name, " \t\n") || last == "--"+name
}

// dashTextErr is the refusal isDashText's case gets: pflag's own sentence,
// then the spelling that passes the text.
func dashTextErr(err error, advice string) error {
	return core.Validationf("", "%s — %s", err.Error(), advice)
}

// hintDashText gives a command whose positional `at` is free text the
// isDashText refusal; every other flag error stays the bare usage error.
func hintDashText(cmd *cobra.Command, at int, advice string) {
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		if isDashText(c, err, at) {
			return dashTextErr(err, advice)
		}
		return err
	})
}
