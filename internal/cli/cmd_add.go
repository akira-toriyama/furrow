package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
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
		batch      string
		epicRef    string
		start      string
		due        string
		repeatSpec string
		followsRef string
		unfiled    bool
		assignee   string
		meta       []string
	)
	cmd := &cobra.Command{
		Use:   "add <title>...",
		Short: "Add a task (or many with --batch)",
		Long: "Add a task, or with --batch one for each line of a file.\n" +
			"\n" +
			"  furrow add \"<title>\" --lane ready -e <epic>\n" +
			"  furrow add \"Fix the flaky sync test\" -l bug --value 4 --effort 2\n" +
			"  furrow add \"Design the cache\" --body-file notes.md\n" +
			"  furrow add \"File the report\" --due 2026-08-04T10:30\n" +
			"  furrow add \"Water the plants\" --due 2026-08-03 --repeat 'weekly on mon,thu'\n" +
			"  furrow add \"Expose the exit code\" -r owner/lib --assignee-repo owner/lib\n" +
			"  furrow add --batch plan.ndjson --json   # many tasks in one write\n" +
			"\n" +
			"--json is the created task, or with --batch an array of them. A value that is\n" +
			"refused is exit 2, and nothing is created.\n" +
			"\n" +
			"Repo: with no -r the task belongs to the board repo (the `scope` of `furrow\n" +
			"board`), and with no board repo it is a draft, which belongs to none. -r names\n" +
			"where it belongs INSTEAD. When that leaves the board repo out, the task is\n" +
			"delegated to it: `assignee_repo` is set to the board repo, so `furrow next`\n" +
			"here still lists the task. --assignee-repo names another repo to work it.\n" +
			"`-r <repo> --assignee-repo <repo>` files a wish for another repo to act on, in\n" +
			"that repo's `next` and not in this one's.\n" +
			"\n" +
			"Epic: with no -e the task goes to the one active epic that uses the board\n" +
			"repo, or else to the board's only active epic, while that uses no repo or when\n" +
			"there is no board repo. stderr names the epic. With none or several, the task\n" +
			"is in no epic, as with --unfiled, and stderr names the several.\n" +
			"\n" +
			"Dates: --due is the deadline. --start is the date before which `furrow next`\n" +
			"leaves the task out; for work that another task holds back, use --dep. A bare\n" +
			"date is a whole day: a due is its last instant, and a start its first. A date\n" +
			"without a zone is read in the board's [due].timezone.\n" +
			"\n" +
			"Repeat: closing the task writes its next occurrence (`furrow done --help`). The\n" +
			"rule is a raw RFC 5545 RRULE line without a DTSTART, or one of these, which may\n" +
			"end in `until <date>` or `for <n> times`:\n" +
			"  daily, every <n> days\n" +
			"  weekly, weekly on <days>, every <n> weeks on <days>\n" +
			"  monthly, monthly on <day-of-month>, monthly on last,\n" +
			"  monthly on <nth> <weekday>, monthly on last <weekday>,\n" +
			"  every <n> months on <day-of-month>\n" +
			"  yearly, every <n> years\n" +
			"The series counts from the due, or from the start when there is no due, so give\n" +
			"the date of the first occurrence. A date that the rule does not land on is one\n" +
			"occurrence more, ahead of the series. A note on stderr, also in\n" +
			"`repeat_warnings`, says so, and so does one when the rule skips months or years.\n" +
			"\n" +
			"--batch <file|-> reads NDJSON, one JSON object a line, and creates all the tasks\n" +
			"in one write or none. A line has per-task fields: title (required), lane,\n" +
			"priority, value, effort, labels, repos, draft, assignee_repo, epic, unfiled\n" +
			"(true = no epic), deps, refs, body, checklist, start, due, repeat, follows, meta\n" +
			"(an object) and key. An unknown field is exit 2.\n" +
			"- The flags beside --batch are the defaults. A field on the line replaces the\n" +
			"  flag's value, but a list (labels, repos, deps, refs, checklist) and meta add\n" +
			"  to it.\n" +
			"- A checklist entry is a string, or {\"text\": \"...\", \"done\": true} for a ticked\n" +
			"  item.\n" +
			"- `key` names the line inside the batch: deps may cite the key of any other\n" +
			"  line, and a [[key]] in a title, a body or a checklist item becomes [[id]].\n" +
			"  --json has each task's `key` beside its id, null for none.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// The board lock is taken once stdin is read to its end — the body
			// here, or the NDJSON in addFromBatch.
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			// `--body -` / `--body-file -` read the initial body from stdin (the
			// shared `-`=stdin convention; `note`/`done --note` honor it too).
			// `--batch -` also consumes stdin, so no two of them can read it.
			bodyStdin := body.stdinFlag()
			if batch == "-" && bodyStdin != "" {
				return core.Validationf("", "cannot combine --batch - with %s - (stdin has a single stream)", bodyStdin)
			}
			// Every argument-shape refusal comes BEFORE the body is resolved:
			// resolving may read stdin to EOF, and a call that was never going to
			// run must fail without waiting on a stream that may not close.
			switch {
			case batch != "" && len(args) > 0:
				return core.Validationf("", "cannot combine --batch with title arguments")
			case batch == "" && len(args) == 0:
				return core.Validationf("", "provide a title, or --batch <file|-> for NDJSON")
			}
			m, err := parseMetaPairs(meta)
			if err != nil {
				return err
			}
			// Resolved ONCE, for every add path: the body is a shared flag, so the
			// bulk paths must get the file's or stdin's text too, never the flag's
			// raw spelling. The conflict checks above left stdin free whenever this
			// reads it.
			bodyText, err := body.text(cmd, batch != "-")
			if err != nil {
				return err
			}
			opts := app.AddOpts{
				Meta: m,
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
			warnDrafted(a, opts.Draft, draftCount([]core.Task{*t}))
			noteInheritedEpic(cmd, []core.Task{*t})
			noteClosedEpics(a, []core.Task{*t})
			noteDelegatedHere(opts, []core.Task{*t})
			warns := noteRepeatBinds(a, []core.Task{*t})
			printOK("added", newAddedTaskView(*t, "", warns[0]))
			return nil
		},
	}
	cmd.Flags().StringVar(&lane, "lane", "", "lane (default: config lanes.default)")
	cmd.Flags().IntVarP(&priority, "priority", "p", 0, "place in the lane, -1000000000..1000000000 (default: the end)")
	cmd.Flags().IntVar(&value, "value", 0, "coarse 1..5 value estimate")
	cmd.Flags().IntVar(&effort, "effort", 0, "coarse 1..5 effort estimate")
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "label (repeatable; comma-separated)")
	cmd.Flags().StringSliceVarP(&repos, "repo", "r", nil, "repo the task belongs to (owner/repo or a unique short name; repeatable; comma-separated; default: the board repo)")
	cmd.Flags().BoolVar(&draft, "draft", false, "create as a draft, in no repo; conflicts with -r")
	cmd.Flags().StringVar(&assignee, "assignee-repo", "", "name the one repo that works the task (owner/repo or a unique short name; it need not be one of the task's repos)")
	cmd.Flags().StringVarP(&epicRef, "epic", "e", "", "epic to file the task under (id, unique id prefix, title, or unique title substring; default: the active epic)")
	cmd.Flags().BoolVar(&unfiled, "unfiled", false, "create in no epic; conflicts with -e")
	cmd.MarkFlagsMutuallyExclusive("epic", "unfiled")
	cmd.Flags().StringVar(&start, "start", "", "the date before which the task is not to be started, spelled as --due is")
	cmd.Flags().StringVar(&due, "due", "", "the deadline: 2026-08-04 (that whole day), 2026-08-04T10:30, an RFC3339 instant, or an offset like +1d")
	cmd.Flags().StringVar(&repeatSpec, "repeat", "", "recur when closed: daily | every 2 weeks on mon,thu | monthly on last fri | ... (needs --due or --start)")
	cmd.Flags().StringVar(&followsRef, "follows", "", "make the task's dates move with this epic's day (needs --due or --start; conflicts with --repeat)")
	cmd.MarkFlagsMutuallyExclusive("follows", "repeat")
	cmd.Flags().StringSliceVar(&deps, "dep", nil, "dependency task id (repeatable; comma-separated)")
	cmd.Flags().StringArrayVar(&refs, "ref", nil, "reference (file:line or URL; verbatim; repeatable)")
	body.register(cmd, "initial body markdown itself, never a path ('-' reads stdin; default: a heading from the title)")
	cmd.Flags().StringArrayVar(&checks, "check", nil, "seed an unchecked checklist item (repeatable; text verbatim)")
	cmd.Flags().StringArrayVar(&meta, "meta", nil, metaFlagUsage)
	cmd.Flags().StringVar(&batch, "batch", "", "read NDJSON, one task object per line ('-' reads stdin), and create them all in one write")
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		// --batch brings the titles itself, so beside it an unknown flag is
		// never one.
		if batch == "" && isDashText(c, err, 0) {
			return dashTextErr(err, "a title starting with '-' needs a `--` separator: furrow add -- \"<title>\"")
		}
		return err
	})
	return cmd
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

// noteClosedEpics says on stderr that an add filed open tasks under a closed
// epic (app.ClosedEpicNotes), which only a named epic can do: the one that a bare
// add inherits is active.
func noteClosedEpics(a *app.App, created []core.Task) {
	tasks := make([]*core.Task, len(created))
	for i := range created {
		tasks[i] = &created[i]
	}
	noteOnce(a.ClosedEpicNotes(app.WriteResult{Tasks: tasks}))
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
// blocked, it just stops being silent. An "auto" that failed inside a checkout
// has spoken at open.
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

// isDashText reports whether a flag-parse error is the one a positional TEXT
// starting with '-' produces — pflag reads `furrow add "- x"`'s title as a
// flag group — and not a mistyped flag. `at` is how many positionals precede
// the text (0 for `add <title>`, 1 for `note <id> <text>`).
//
// The offending token must sit in the text's slot, and it must be unable to
// be a flag beside a text: it holds whitespace, which no flag name does, or
// it is the last argument, so the command line has no other text. A typo
// with the text after it (`add --lable x "title"`) is therefore not one, and
// a caller told to add `--` would file the typo as the text. Nor is a last
// `--name` that reads as a flag name (flagShaped): `add --stdin` is a flag
// furrow does not have, and `add -- --stdin` would file it as the title.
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
	return strings.ContainsAny(name, " \t\n") || last == "--"+name && !flagShaped(name)
}

// flagShaped reports whether name is spelled as a flag's name is: a letter,
// then letters, digits, '-' and '_'.
func flagShaped(name string) bool {
	for i, r := range name {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z':
		case i > 0 && ('0' <= r && r <= '9' || r == '-' || r == '_'):
		default:
			return false
		}
	}
	return name != ""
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
