package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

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
	cmd.Flags().StringVarP(&epicRef, "epic", "e", "", "epic to file the task under (id, unique id prefix, or unique title substring; default: the active epic)")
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

func newEditCmd() *cobra.Command {
	var body bodyFlags
	var section sectionWrite
	var replace string
	cmd := &cobra.Command{
		Use:   "edit <id>",
		Short: "Edit a task's or an epic's body: all, one section, or some strings",
		Long: "Edit the body of a task or an epic: the whole, one section, or some strings.\n" +
			"\n" +
			"  furrow edit t-k3m9p --body-file plan.md         # replace the whole body\n" +
			"  furrow show t-k3m9p --section Plan > plan.md    # read one section, edit it,\n" +
			"  furrow edit t-k3m9p --section Plan --body-file plan.md   # and write it back\n" +
			"  furrow edit t-k3m9p                             # open it in an editor\n" +
			"  furrow edit t-k3m9p --replace - <<'EOF'    # quote EOF, else $ and ` expand\n" +
			"  {\"old\": \"| port | open |\", \"new\": \"| port | closed |\"}\n" +
			"  {\"old\": \"Next: measure.\\n\", \"new\": \"Next: write it up.\\n\\nMeasured twice.\\n\"}\n" +
			"  EOF\n" +
			"\n" +
			"To add a paragraph, use `furrow note <id>`, which leaves the rest as it is.\n" +
			"\n" +
			"--body is the markdown itself, --body-file is a file that holds it, and `-`\n" +
			"reads stdin for either. The write advances `updated`. A body that reads so\n" +
			"already is not written: the line says `unchanged <id>`, and --json leaves out\n" +
			"`replaced_bytes`, the bytes written.\n" +
			"\n" +
			"--section <heading> replaces one section, with the ones below it: what\n" +
			"`furrow show <id> --section <heading>` prints. The new text may open with the\n" +
			"section's heading, reworded or not. Without one, the heading stays. A heading\n" +
			"that the body does not have (kind section-not-found) or has several times\n" +
			"(section-ambiguous) is exit 2, with the headings in candidates. The start of a\n" +
			"heading will do, so read which one it reached: `edited <id> in ## <heading>`, or\n" +
			"`section` in JSON.\n" +
			"\n" +
			"--replace <file|-> leaves every other byte of the body. It reads NDJSON, one\n" +
			"{\"old\": \"<text>\", \"new\": \"<text>\"} a line, with a line break as \\n and a\n" +
			"backslash as \\\\. An empty `new` takes the text out. The replacements are made\n" +
			"in line order, and each `old` has to be in exactly one place of the body as it\n" +
			"then stands. When one cannot be made, none is: exit 2, and the message says\n" +
			"which and why. One that is in the body already is refused as a rule, but not\n" +
			"always: after a lost answer, read the body before you run it again. --json has\n" +
			"`replacements`, how many were made.\n" +
			"\n" +
			"--expect-updated: a new body or section takes out what others wrote there after\n" +
			"you read it. Pass the `updated` that `furrow show <id> --json` gave with the\n" +
			"body, and a task or epic written since is refused: exit 2, kind `stale-read`,\n" +
			"nothing written. It does not see a hand edit of the body file, or a write in the\n" +
			"same second. --replace reads the body as it writes, so it does not need the\n" +
			"flag. No other command undoes what another writer made, so none takes it.\n" +
			"\n" +
			"Another clone's write is not seen until `furrow sync` brings it here. The sync\n" +
			"where the two writes meet merges the body line by line and keeps both sides'\n" +
			"lines, so a section that both rewrote then holds both versions. Run `furrow\n" +
			"sync` before the read, and read the body again after the sync that follows the\n" +
			"write.\n" +
			"\n" +
			"With no flag, the body opens in $FURROW_EDITOR, else $VISUAL, $EDITOR or vi.\n" +
			"Without a terminal, the command prints the path of bodies/<id>.md for you to\n" +
			"edit. Both are hand edits, which leave `updated` as it was.\n" +
			"\n" +
			"An unknown id is exit 1 (kind not-found), and an unknown epic id is exit 2\n" +
			"(epic-not-found).",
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
			in := section.heading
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
			sayCopyWarning() // before the editor has the terminal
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
	body.register(cmd, "the new body, or the new --section, as the markdown itself ('-' reads stdin)")
	section.register(cmd, "replace only the section under this heading, or the one that begins so, with --body or --body-file")
	cmd.Flags().StringVar(&replace, "replace", "", "change strings in the body: an NDJSON file, one {\"old\", \"new\"} object a line ('-' reads stdin)")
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
// (as `renumbered` is when no lane was respaced), never 0; the section is named
// either way.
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
