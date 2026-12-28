package cli

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// The stale-read guard (--expect-updated) is `edit`'s alone. The board lock
// makes two writes take turns, but nothing spans a session's READ and its later
// write, and one write can lose what another made in between: the replacement
// of a body, or of one section of it (`edit --body` / `--body-file`), whose
// text was built from the read. Every other write is an increment — a note
// appends, `edit --replace` changes the strings it names, set the fields, a lane
// move moves — and leaves the other writer's change in place however old the
// read behind it is, so no other command takes the flag.
// The caller declares "I replaced the body I read at updated=<ts>": pass the
// stamp that read emitted, and when the entity was written since, the
// replacement is refused (kind stale-read, exit 2) and nothing is written —
// the app compares the stamp inside the write (app.SetBody and its twins).
const expectUpdatedFlag = "expect-updated"

// addExpectUpdatedFlag registers --expect-updated (on `edit`, the one command
// whose write replaces what another writer made).
func addExpectUpdatedFlag(cmd *cobra.Command) {
	cmd.Flags().String(expectUpdatedFlag, "",
		"refuse the replacement (stale-read) unless the task or epic still has this updated stamp, the one you read")
}

// expectUpdatedArg reads --expect-updated off cmd: nil when the caller didn't
// pass it. A malformed timestamp is exit 2 — an explicit argument is never
// quietly dropped, and an empty one is malformed, not "no guard": a script
// whose variable came up empty asked for the guard.
func expectUpdatedArg(cmd *cobra.Command, subject string) (*time.Time, error) {
	if !cmd.Flags().Changed(expectUpdatedFlag) {
		return nil, nil
	}
	raw, _ := cmd.Flags().GetString(expectUpdatedFlag)
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, core.Validationf(subject,
			"--expect-updated %q is not an RFC3339 timestamp (pass the `updated` of `furrow show %s --json` as it is, e.g. 2026-08-09T12:00:00Z)", raw, core.ShellQuote(subject))
	}
	return &ts, nil
}

// printNotes drains the app's queued stderr notes (the write-time notes), one
// `note:` line each. Draining clears them, so the success path (each
// emitter, then the root post-run hook) and classifyFailure can all call
// this and a note is printed exactly once.
func printNotes(a *app.App) {
	for _, n := range a.TakeNotes() {
		fmt.Fprintln(errOut, "note:", n)
	}
}

// mergeExtra folds add into extra, allocating only when there is something to
// merge — so the envelope stays key-free on the common clean path.
func mergeExtra(extra, add map[string]any) map[string]any {
	if len(add) == 0 {
		return extra
	}
	if extra == nil {
		extra = map[string]any{}
	}
	for k, v := range add {
		extra[k] = v
	}
	return extra
}

// emitMutation runs a single-task edit on id and reports it. In machine mode
// (--json or --ndjson) it snapshots the task before the change and prints
// {before, after, changed}, so an agent sees the effect inline without a
// follow-up `show`. The pre-fetch is skipped (and harmless) in human mode;
// the mutate closure is the authoritative source of any not-found /
// validation error.
func emitMutation(a *app.App, verb, id string, mutate func() (*core.Task, error)) error {
	return emitMutationWith(a, verb, id, mutate, nil)
}

// emitMutationWith is emitMutation plus an optional `annotate`: given the
// resulting task it returns extra top-level fields to merge into the --json
// {before,after,changed} envelope (and may write a human note to stderr).
func emitMutationWith(a *app.App, verb, id string, mutate func() (*core.Task, error), annotate func(after *core.Task) map[string]any) error {
	return emitMutationVerb(a, func() string { return verb }, id, mutate, annotate)
}

// emitMutationVerb is emitMutationWith with the human line's verb read AFTER
// mutate, for a write that can turn out to be a no-op it must name (`edit
// --body` of the stored body says "unchanged").
func emitMutationVerb(a *app.App, verb func() string, id string, mutate func() (*core.Task, error), annotate func(after *core.Task) map[string]any) error {
	var before *core.Task
	if jsonMode() {
		if b, _, err := a.Get(id); err == nil {
			before = b
		}
	}
	after, err := mutate()
	if err != nil {
		return err
	}
	var extra map[string]any
	if annotate != nil {
		extra = annotate(after)
	}
	printNotes(a)
	printMutation(verb(), before, after, extra)
	return nil
}

// emitMutationManyWith is emitMutation for a batch mutator: one {before,after,
// changed} envelope per task, in the batch's (deduped) input order — --json
// ALWAYS an array (a single id is a one-element array: a command whose Use
// says `<id>...` has array cardinality by SIGNATURE, and the runtime argv
// length must not fork the shape — the always-array rule), --ndjson one
// envelope per line, human mode one verb line per task. Befores come from one
// batch read; a miss there is harmless because the mutate closure is the
// authority and fails the whole batch before anything is printed. The optional
// annotate: given a resulting task it returns extra top-level fields merged
// into THAT task's envelope — the batch twin of emitMutationWith's annotate (done --note
// surfaces `appended` on each, a single-id set its `renumbered`).
func emitMutationManyWith(a *app.App, verb string, ids []string, mutate func() ([]*core.Task, error), annotate func(after *core.Task) map[string]any) error {
	return emitMutationManyTagged(a, verb, ids, nil, mutate, annotate, nil)
}

// readBefores is the selection as it stood before a write, keyed by task id.
// Best effort: a read that fails leaves the map empty, and the write reports
// the failure in its own order. Its load is the App's first, so it is also the
// board snapshot the write's lint delta and autocommit compare against (see
// app.load).
func readBefores(a *app.App, ids []string) map[string]*core.Task {
	befores := map[string]*core.Task{}
	if items, _, err := a.GetBatch(ids, false); err == nil {
		for i := range items {
			t := items[i].Task
			befores[t.ID] = &t
		}
	}
	return befores
}

// laneVerb is the word of a lane write's line: verb, or `noted` for a task that
// was in the lane already and got the --note alone. The line said "moved" there
// too, so two sessions that start one task with a note both read it.
func laneVerb(a *app.App, verb string) func(*core.Task) string {
	return func(t *core.Task) string {
		if a.OnlyNoted(t) {
			return "noted"
		}
		return verb
	}
}

// emitMutationManyTagged is emitMutationManyWith with a per-task row tag on the
// HUMAN line: what the write just made of a field the reader asked to change,
// so a `set --due`/`--due-shift` echoes the instant it bound (in the board's
// calendar, the form every row renders a due in) instead of leaving the caller
// to `show` it back — seven drill runs computed the resulting dates by hand
// because nothing echoed them. nil tags nothing; JSON is untouched, its
// envelopes already carry before/after. befores is a pre-write read the caller
// already made (readBefores) for its own use; nil reads one here when the
// envelope needs it.
func emitMutationManyTagged(a *app.App, verb string, ids []string, befores map[string]*core.Task, mutate func() ([]*core.Task, error), annotate func(after *core.Task) map[string]any, tag func(*core.Task) string) error {
	return emitMutationMany(a, func(*core.Task) string { return verb }, ids, befores, mutate, annotate, tag)
}

// emitMutationMany is the one implementation of the batch report. verb words the
// human line of a task the write changed.
func emitMutationMany(a *app.App, verb func(*core.Task) string, ids []string, befores map[string]*core.Task, mutate func() ([]*core.Task, error), annotate func(after *core.Task) map[string]any, tag func(*core.Task) string) error {
	if befores == nil {
		befores = map[string]*core.Task{}
		if jsonMode() {
			befores = readBefores(a, ids)
		}
	}
	after, err := mutate()
	if err != nil {
		return err
	}
	printNotes(a)
	// annotate runs for every task in EVERY mode: its stderr side — the respace
	// note — is the human reader's only disclosure, and gating it on jsonMode
	// was how a human `set --before` came to respace a lane without a word
	// (t-hs4a).
	extras := make([]map[string]any, len(after))
	if annotate != nil {
		for i, t := range after {
			extras[i] = annotate(t)
		}
	}
	if jsonMode() {
		envs := make([]any, 0, len(after))
		for i, t := range after {
			envs = append(envs, mutationEnvelope(befores[t.ID], t, extras[i]))
		}
		if flagNDJSON {
			for _, e := range envs {
				printNDJSONValue(e)
			}
			return nil
		}
		printJSON(envs)
		return nil
	}
	for _, t := range after {
		did := verb(t)
		if a.Unchanged(t) {
			// JSON says it with an empty `changed`. The line has to as well: two
			// sessions that start one task both read "moved" (t-x193).
			did = "unchanged"
		}
		line := fmt.Sprintf("%s %s  %s", did, t.ID, t.Title)
		if tag != nil {
			line = withTags(line, tag(t))
		}
		fmt.Fprintln(out, line)
	}
	return nil
}

// readTextArg resolves a free-text argument that may be "-" — the shared
// `-`=stdin convention across `add --body`, `note <text>`, and `done --note`,
// so `-` never means one thing in one command and a literal dash in another.
// A value other than "-" is returned verbatim (including ""); "-" reads ALL of
// stdin and returns it unmodified (callers trim for display as needed).
func readTextArg(cmd *cobra.Command, s string) (string, error) {
	if s != "-" {
		return s, nil
	}
	data, err := readStdin(cmd)
	return string(data), err
}

// readStdin is the command's stdin, and the only way a command reads it: the
// text is remembered (stdinRead), so a failure that comes after the read can
// keep it. It reads to the end even for a caller that takes stdin line by line
// and may refuse the first one: a text cut short there could not be kept whole.
func readStdin(cmd *cobra.Command) ([]byte, error) {
	data, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return nil, core.Internalf("", "read stdin: %v", err)
	}
	stdinRead = data
	return data, nil
}

// addNoteFlag registers --note: the word a transition carries into the body
// it moves (a close, a lane move, an epic's switch). ONE name for it — the
// epic switch once called it --reason (t-dv7h) — and one input rule,
// noteFlagText's.
// usage says what the note records on this command.
func addNoteFlag(cmd *cobra.Command, p *string, usage string) {
	cmd.Flags().StringVar(p, "note", "", usage+" ('-' reads stdin; for a file, --note - < <path>: a path as the text is exit 2)")
}

// readNoteFlag is the note a command was given, nil when --note was not
// passed: `-` reads stdin (readTextArg), and an empty note is exit 2 — the
// caller asked for a note, and a plain transition would drop it in silence.
// So is a note that names an existing file (textSource.refusePath).
// Refused here, before any row is read, so the answer does not depend on
// what a selection matched (an empty note over an empty selection was exit 0).
func readNoteFlag(cmd *cobra.Command, raw string) (*string, error) {
	if !cmd.Flags().Changed("note") {
		return nil, nil
	}
	if err := (textSource{takes: "--note takes the text", noun: "note", stdin: "--note -"}).refusePath(raw); err != nil {
		return nil, err
	}
	text, err := readTextArg(cmd, raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, core.Validationf("", "note text is empty")
	}
	return &text, nil
}

// noteFlagText is readNoteFlag for a caller that takes "" as "no note".
func noteFlagText(cmd *cobra.Command, raw string) (string, error) {
	p, err := readNoteFlag(cmd, raw)
	if err != nil || p == nil {
		return "", err
	}
	return *p, nil
}

// emitLanePreview is emitSelectionPreview for a write to lane. When the write
// carries a note, the count line says which of the tasks get that alone: the ones
// --yes reports as `noted` (laneVerb).
func emitLanePreview(a *app.App, action, lane string, tasks []core.Task, w app.Write, note bool) error {
	there := 0
	for i := range tasks {
		if tasks[i].Lane == lane {
			there++
		}
	}
	if !note || there == 0 {
		return emitSelectionPreview(a, action, tasks, w)
	}
	pv, err := a.PreviewWrite(w, taskIDs(tasks))
	if err != nil {
		return err
	}
	switch {
	case len(pv.Refusals) > 0: // nothing is written, a note included
	case there == len(tasks):
		action = "note"
	default:
		action += fmt.Sprintf(", and only note the %d in %s already:", there, lane)
	}
	emitWritePreview(a, action, tasks, pv)
	return nil
}

func newDoneCmd() *cobra.Command {
	var note string
	var sel writeSelector
	cmd := &cobra.Command{
		Use:   "done [<id>...]",
		Short: "Move tasks into the done lane (stamps closed)",
		Long: "Close tasks: move them into the done lane, which stamps `closed`.\n\n" +
			"  furrow done t-k3m9p\n" +
			"  furrow done t-k3m9p --note \"→ continued in t-x7q2m\"\n" +
			"  furrow done t-k3m9p --note - < result.md         # the note from a file\n" +
			"  furrow done t-k3m9p t-x7q2m t-9d4nk              # one write\n" +
			"  furrow done -q 'label:spike lane:waiting'        # a preview\n" +
			"  furrow done -q 'label:spike lane:waiting' --yes  # closes them\n\n" +
			"The write is all-or-nothing: an unknown id closes nothing (exit 1,\n" +
			"details.missing). A task that was closed already reads `unchanged <id>`, or\n" +
			"`noted <id>` with --note. `furrow move <id> <lane>` reopens a task, which clears\n" +
			"`closed`.\n\n" +
			"furrow does not judge whether the work is done: an unticked checklist item\n" +
			"neither blocks nor warns. Read the completion condition in the body first\n" +
			"(`furrow show <id>`). Work that was called off closes the same way, so say so\n" +
			"in --note. Or park the task: in the icebox when it may come back, in a lane of\n" +
			"[epic].dropped_task_lanes (bin) to take it out of its epic's N/M.\n\n" +
			"The tasks that this leaves with no open dep are listed under `unblocked: <n>`,\n" +
			"with the `furrow move` that queues the ones `furrow next` does not read yet.\n" +
			"furrow moves none of them itself. A task in a terminal lane is not listed: one\n" +
			"in `waiting` is in `furrow revisit`, as dep-done.\n\n" +
			"--json is an array of {before, after, changed}, one per task, also for one id.\n" +
			"Beside those keys, each only when there is one: `appended` (the note),\n" +
			"`unblocked` [{id, title, lane}] and `repeat_report`.\n\n" +
			selectionHelp + "\n\n" +
			"A refused preview adds `refused` [id] and `refusals` [{ids, kind, message}].\n" +
			"Any other may have `moves` [{id, title, lane, start_move, due_move}], the\n" +
			"dates the write would change as {from, to} or null, but none that it sets anew\n" +
			"or clears. It may also have `series`, one {id, will_repeat: true} or\n" +
			"{id, will_complete: true} for each repeating task it would close, as the tag on\n" +
			"its row says.\n\n" +
			"A repeating task: its close writes the next occurrence in the same write and\n" +
			"hands the rule on to it, so closing the old task again creates nothing. The\n" +
			"occurrence starts in the default lane with a copy of the body, the checklist\n" +
			"(unticked) and every field but the deps and the priority. Its date is the\n" +
			"first one the rule gives after what the close settles:\n" +
			"- bare dates: the whole day of the close, or of the task's date when that is\n" +
			"  later, in the board's [due].timezone. A close just past midnight settles the\n" +
			"  new day.\n" +
			"- timed dates: the instant of the close, or the task's date when that is later.\n\n" +
			"So an early close advances one step, and a late one skips the dates that went\n" +
			"by and says how many. With both a start and a due, the rule dates the due, and\n" +
			"the start moves by as many days. `repeat_report` is {occurrence, start, due,\n" +
			"lapsed, completed, settled}: `occurrence` is the new id, null when the rule is\n" +
			"spent, `lapsed` counts the skipped dates, and `settled` is the end of the day\n" +
			"settled when that is later than the task's own, else null.",
		Args: sel.args,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			if err := sel.guard(cmd, args); err != nil {
				return err
			}
			rs, after := newWriteReports(), []*core.Task(nil)
			var notePtr *string
			annotate := rs.annotate
			// Read before the preview, so the note the write would carry — an
			// empty one included, which it refuses — is the one the preview runs.
			notePtr, err = readNoteFlag(cmd, note)
			if err != nil {
				return err
			}
			if notePtr != nil {
				// `changed` tracks metadata only, so surface the note's effect the
				// way the note command does.
				trimmed := strings.TrimRight(*notePtr, "\n")
				annotate = func(t *core.Task) map[string]any {
					return mergeExtra(map[string]any{"appended": trimmed}, rs.annotate(t))
				}
			}
			if err := lock(); err != nil { // after stdin, before the first store read
				return err
			}
			if sel.active(cmd) {
				tasks, err := sel.resolve(cmd, a)
				if err != nil {
					return err
				}
				if !sel.yes {
					return emitLanePreview(a, "close", a.Cfg.DoneLane, tasks, app.DoneWrite(notePtr), notePtr != nil)
				}
				if len(tasks) == 0 {
					emitEmptySelection()
					return nil
				}
				args = taskIDs(tasks)
			}
			if err := emitMutationMany(a, laneVerb(a, "done"), args, nil, func() ([]*core.Task, error) {
				res, err := a.Do(app.DoneWrite(notePtr), args)
				rs.collect(res)
				after = res.Tasks
				return res.Tasks, err
			}, annotate, nil); err != nil {
				return err
			}
			rs.print(a, after)
			return nil
		},
	}
	addNoteFlag(cmd, &note, "append this closing note to each task's body")
	addSelectorFlags(cmd, &sel)
	return cmd
}

func newMoveCmd() *cobra.Command {
	var note string
	var sel writeSelector
	cmd := &cobra.Command{
		Use:   "move [<id>...] <lane>",
		Short: "Move tasks to a lane",
		Long: "Move tasks to <lane>, the last argument.\n\n" +
			"  furrow move t-k3m9p in-progress\n" +
			"  furrow move t-k3m9p waiting --note \"waits for the vendor's reply (2026-12-20)\"\n" +
			"  furrow move t-k3m9p t-x7q2m backlog                # one write\n" +
			"  furrow move -q 'lane:inbox no:value' icebox        # a preview\n" +
			"  furrow move -q 'lane:inbox no:value' icebox --yes  # moves them\n\n" +
			"The write is all-or-nothing: an unknown id moves nothing (exit 1,\n" +
			"details.missing), and an unknown lane is exit 2, the lanes in candidates. A\n" +
			"task that is in <lane> already reads `unchanged <id>`, or `noted <id>` with\n" +
			"--note: when you meant to start it, another session may have.\n\n" +
			"Into the done lane a move is a close: `furrow done --help` says what that\n" +
			"does. Out of it, a reopen, it clears `closed`.\n\n" +
			"A task that waits on an open dep does not go to a lane `furrow next` reads\n" +
			"(ready and in-progress by default): exit 2, kind ready-blocked, the tasks in\n" +
			"details.blocked. Nor does a dep leave the done lane while a task in such a\n" +
			"lane waits on it. A board turns this off with [lint.severity] or\n" +
			"[lint].ignore_codes.\n\n" +
			"--json is an array of {before, after, changed}, one per task, also for one id.\n\n" +
			selectionHelp + "\n\n" +
			"`furrow done --help` has the other keys of a preview.",
		Args: func(cmd *cobra.Command, args []string) error {
			if sel.named(cmd) {
				return cobra.MinimumNArgs(1)(cmd, args) // <lane> only; extra ids get guard's message
			}
			if len(args) < 2 {
				// Not cobra's count: "at least 2" beside a usage line whose
				// ids are optional reads as a contradiction.
				return core.Validationf("", "`move` takes the tasks and then the lane: ids before <lane>, or a -q '<query>' selection (a preview until --yes) — usage: `%s`", cmd.UseLine())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			ids, lane := args[:len(args)-1], args[len(args)-1]
			if err := sel.guard(cmd, ids); err != nil {
				return err
			}
			rs, after := newWriteReports(), []*core.Task(nil)
			var notePtr *string
			annotate := rs.annotate
			// `done --note`'s reading, for any lane: read before the preview, so
			// the note the write would carry — an empty one included, which it
			// refuses — is the one the preview runs.
			notePtr, err = readNoteFlag(cmd, note)
			if err != nil {
				return err
			}
			if notePtr != nil {
				trimmed := strings.TrimRight(*notePtr, "\n")
				annotate = func(t *core.Task) map[string]any {
					return mergeExtra(map[string]any{"appended": trimmed}, rs.annotate(t))
				}
			}
			if err := lock(); err != nil { // after stdin, before the first store read
				return err
			}
			if sel.active(cmd) {
				// Vet the lane BEFORE resolving: `move -q … typo-lane` must exit 2
				// with candidates whether or not anything matches, and a preview
				// against a lane the apply would refuse is a lie.
				if err := a.CheckLane(lane); err != nil {
					return err
				}
				tasks, err := sel.resolve(cmd, a)
				if err != nil {
					return err
				}
				if !sel.yes {
					return emitLanePreview(a, "move to "+lane, lane, tasks, app.MoveWrite(lane, notePtr), notePtr != nil)
				}
				if len(tasks) == 0 {
					emitEmptySelection()
					return nil
				}
				ids = taskIDs(tasks)
			}
			if err := emitMutationMany(a, laneVerb(a, "moved"), ids, nil, func() ([]*core.Task, error) {
				res, err := a.Do(app.MoveWrite(lane, notePtr), ids)
				rs.collect(res)
				after = res.Tasks
				return res.Tasks, err
			}, annotate, nil); err != nil {
				return err
			}
			rs.print(a, after)
			return nil
		},
	}
	addNoteFlag(cmd, &note, "append this note — why the task moves — to each task's body")
	addSelectorFlags(cmd, &sel)
	return cmd
}

func newNoteCmd() *cobra.Command {
	var prepend bool
	var file string
	var section sectionWrite
	cmd := &cobra.Command{
		Use:   "note <id> [<text>]",
		Short: "Append a paragraph to the body of a task or an epic",
		Long: "Append a paragraph to the body of a task or an epic, and advance `updated`.\n\n" +
			"  furrow note t-k3m9p \"検証完了。次: アダプタ選定。\"\n" +
			"  furrow note e-k3m9p \"方針: v7 の standing に寄せる。\"\n" +
			"  git log -1 --format=%B | furrow note t-k3m9p -\n" +
			"  furrow note t-k3m9p --file notes.md\n" +
			"  furrow note t-k3m9p --section Findings --file findings.md\n" +
			"  furrow note t-k3m9p --prepend \"2026-10-13 判断: B 案で進める\"\n\n" +
			"Record progress here, not by a hand edit of the body: a hand edit leaves\n" +
			"`updated` as it was, and lint's reconcile-gap reads it.\n\n" +
			"The text lands as it was given, with its headings, lists and code fences, as\n" +
			"one block set off by a blank line. Only the newlines at its end are trimmed,\n" +
			"and furrow adds no date and no heading. A --note on `done`, `move` or\n" +
			"`set --lane` lands the same way.\n\n" +
			"--section <heading> puts it at the end of that section, below its subsections.\n" +
			"Name the heading as `furrow show --section` takes it: its text, or `## text`\n" +
			"for that level alone. The start of a heading will do, so read which one it\n" +
			"reached: `noted <id> in ## <heading>`, or `section` in JSON. A heading that the\n" +
			"body does not have (kind section-not-found) or has twice (section-ambiguous) is\n" +
			"exit 2, with the headings in candidates. --section never makes a section: start\n" +
			"the note with the heading for that.\n\n" +
			"--prepend puts it first, below the body's `# title` line.\n\n" +
			"A code fence or an HTML comment that nothing closes takes in what follows it. A\n" +
			"note that leaves one open ahead of later text, or adds a heading after one, is\n" +
			"exit 2, and the error says how to close it.\n\n" +
			"--json is {before, after, changed} with the text in `appended`, or in\n" +
			"`prepended` for --prepend.",
		Args: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("file") {
				if len(args) == 1 {
					return core.Validationf("", "note needs the text: `furrow note <id> <text>`, `-` for stdin, or --file <path>")
				}
				if len(args) > 2 {
					// An unquoted sentence arrives as its words, and so does a
					// second id; the count says neither, so the refusal names
					// what the two slots are.
					return core.Validationf("", "note takes one id and the text as one argument, received %d arguments — quote a text that has spaces: `furrow note <id> \"<text>\"` (or `-` for stdin, or --file <path>)", len(args))
				}
				return cobra.ExactArgs(2)(cmd, args)
			}
			if len(args) > 1 {
				return core.Validationf("", "--file and <text> both name the note; pass one")
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			in := section.heading
			if prepend && in != "" {
				// Where in a section is not a choice yet: "first" there could
				// be under the heading or above it.
				return core.Validationf(args[0], "--prepend and --section each say where the paragraph goes — pass one. In a section it goes last")
			}
			var text string
			var terr error
			switch {
			case cmd.Flags().Changed("file") && file == "-":
				// `-` is stdin on every file flag (--body-file, --text-file).
				text, terr = readTextArg(cmd, "-")
			case cmd.Flags().Changed("file"):
				text, terr = readFileArg("--file", file)
			default:
				src := textSource{takes: "`note` takes the text", noun: "note", file: "--file", stdin: "-"}
				if terr = src.refusePath(args[1]); terr == nil {
					text, terr = readTextArg(cmd, args[1])
				}
			}
			if terr != nil {
				return terr
			}
			if err := lock(); err != nil { // after stdin, before the first store read
				return err
			}
			// `changed` tracks metadata fields only, so a note (body + updated)
			// would show changed:[] — surface the effect instead. Both entities
			// carry the same key, so a caller reads one shape either way; the
			// key names the placement, so a reader of the envelope knows where
			// the paragraph went, and a note to a section adds which one.
			key := "appended"
			if prepend {
				key = "prepended"
			}
			var sec core.Section
			effect := func() map[string]any {
				return sectionEffect(map[string]any{key: strings.TrimRight(text, "\n")}, sec)
			}
			epic, rerr := a.RefTargetsEpic(args[0])
			if rerr != nil {
				return rerr
			}
			if epic {
				var before, after *core.Epic
				var nerr error
				switch {
				case in != "":
					before, after, sec, nerr = a.EpicNoteToSection(args[0], in, text)
				case prepend:
					before, after, nerr = a.EpicPrependNote(args[0], text)
				default:
					before, after, nerr = a.EpicNote(args[0], text)
				}
				if nerr != nil {
					return nerr
				}
				printEpicMutation(a, "noted", before, after, effect())
				return nil
			}
			return emitMutationWith(a, "noted", args[0],
				func() (after *core.Task, err error) {
					switch {
					case in != "":
						after, sec, err = a.AddNoteToSection(args[0], in, text)
					case prepend:
						after, err = a.PrependNote(args[0], text)
					default:
						after, err = a.AddNote(args[0], text)
					}
					return after, err
				},
				func(*core.Task) map[string]any { return effect() })
		},
	}
	cmd.Flags().BoolVar(&prepend, "prepend", false, "put the paragraph first (right after the # title line, else at the top) instead of last")
	cmd.Flags().StringVar(&file, "file", "", "read the note from this file instead of <text> ('-' reads stdin)")
	section.register(cmd, "put the paragraph at the end of the section under this heading, or the one that begins so (none or several = exit 2 + candidates, nothing written)")
	hintDashText(cmd, 1, "a text starting with '-' needs a `--` separator, or stdin: furrow note <id> -- \"<text>\", or pipe the text to furrow note <id> -")
	return cmd
}

// respaceExtra reports a relative move's lane respace: a stderr note plus the
// envelope's `renumbered` key. Nil when nothing else moved — the key must not
// appear on a plain midpoint insert.
func respaceExtra(changes []core.PriorityChange, lane string) map[string]any {
	if len(changes) == 0 {
		return nil
	}
	fmt.Fprintf(errOut, "note: no priority was free there — respaced %d other task(s) in lane %q\n", len(changes), lane)
	return map[string]any{"renumbered": changes}
}

func newCheckCmd() *cobra.Command {
	var (
		adds   []string
		off    bool
		rm     bool
		reword string
	)
	cmd := &cobra.Command{
		Use:   "check <id> [item-index]",
		Short: "Check, uncheck, add, remove, or reword a checklist item",
		Long: "Edit a task's checklist. With no flag, tick the item at the index.\n\n" +
			"  furrow check t-k3m9p 0            # tick item 0\n" +
			"  furrow check t-k3m9p 0 --off      # untick it\n" +
			"  furrow check t-k3m9p --add \"write tests\" --add \"update docs\"\n" +
			"  furrow check t-k3m9p 1 --reword \"revised step\"\n" +
			"  furrow check t-k3m9p 1 --rm\n\n" +
			"The index counts from 0, as `furrow show` prints it. Read the item that check\n" +
			"prints back: an index counted from 1 is in range on most lists, and lands on\n" +
			"the next item. --rm moves every item below up by one, so remove from the\n" +
			"highest index down. A second tick changes nothing: it is not a toggle. --reword\n" +
			"keeps the tick. An index out of range is exit 2.",
		Args: checkArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			// index parses the required zero-based item index for the modes that
			// target an existing item (toggle / --off / --rm / --reword).
			index := func() (int, error) {
				if len(args) != 2 {
					return 0, core.Validationf(args[0], "provide a checklist item index")
				}
				return atoiArg("item-index", args[1])
			}
			// rows picks, from the task as the write left it, the items to echo
			// under the verb line (see printCheckRows).
			verb := "checked"
			var (
				mutate func() (*core.Task, error)
				rows   func(after *core.Task) []checkRow
			)
			at := func(i int) func(*core.Task) []checkRow {
				return func(after *core.Task) []checkRow { return []checkRow{{i, after.Checklist[i], ""}} }
			}
			switch {
			case len(adds) > 0:
				// --add appends; an index beside it was dropped in silence
				// (`check <id> 5 --add x` appended and said nothing about the 5).
				if len(args) == 2 {
					return core.Validationf(args[0], "--add appends a new item and takes no index (an index selects an existing item: toggle, --off, --rm, --reword) — drop the %q", args[1])
				}
				verb = "checklist+"
				mutate = func() (*core.Task, error) { return a.AddChecks(args[0], adds) }
				rows = func(after *core.Task) []checkRow {
					var out []checkRow
					for i := max(len(after.Checklist)-len(adds), 0); i < len(after.Checklist); i++ {
						out = append(out, checkRow{i, after.Checklist[i], ""})
					}
					return out
				}
			case rm:
				verb = "checklist-"
				mutate = func() (*core.Task, error) {
					i, err := index()
					if err != nil {
						return nil, err
					}
					// The row is gone from the task the write returns, so it
					// is read first — a delete is the mode where "which item
					// was that" matters most.
					if before, _, err := a.Get(args[0]); err == nil && i >= 0 && i < len(before.Checklist) {
						gone := checkRow{i, before.Checklist[i], "  (removed)"}
						rows = func(*core.Task) []checkRow { return []checkRow{gone} }
					}
					return a.RemoveCheck(args[0], i)
				}
			case cmd.Flags().Changed("reword"):
				verb = "checklist~"
				mutate = func() (*core.Task, error) {
					i, err := index()
					if err != nil {
						return nil, err
					}
					rows = at(i)
					return a.RewordCheck(args[0], i, reword)
				}
			default:
				if off {
					verb = "unchecked"
				}
				mutate = func() (*core.Task, error) {
					i, err := index()
					if err != nil {
						return nil, err
					}
					rows = at(i)
					return a.Check(args[0], i, !off)
				}
			}
			var after *core.Task
			if err := emitMutation(a, verb, args[0], func() (*core.Task, error) {
				t, err := mutate()
				after = t
				return t, err
			}); err != nil {
				return err
			}
			if rows != nil {
				printCheckRows(rows(after))
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&adds, "add", nil, "append a checklist item with this text (repeatable)")
	cmd.Flags().BoolVar(&off, "off", false, "uncheck instead of check")
	cmd.Flags().BoolVar(&rm, "rm", false, "delete the checklist item at the index")
	cmd.Flags().StringVar(&reword, "reword", "", "replace the text of the item at the index")
	cmd.MarkFlagsMutuallyExclusive("add", "rm", "reword", "off")
	return cmd
}

// checkModes are the flags of `check` that say what to do to the checklist.
var checkModes = []string{"add", "rm", "reword", "off"}

// checkArgs answers the two ways `check` is typed without those flags: the mode
// as a word (`check <id> add <text>`, `check <id> 2 rm`), and the text of a new
// item where the index goes.
func checkArgs(cmd *cobra.Command, args []string) error {
	if slices.ContainsFunc(checkModes, cmd.Flags().Changed) || len(args) < 2 || strings.TrimSpace(args[1]) == "" {
		return cobra.RangeArgs(1, 2)(cmd, args)
	}
	refuse := func(why string, rest ...string) error {
		line := append([]string{"check", args[0]}, rest...)
		for _, name := range []string{"json", "ndjson"} {
			if cmd.Flags().Changed(name) {
				line = append(line, "--"+name)
			}
		}
		said := core.Validationf(args[0], "%s: `%s`", why, furrowLine(line))
		said.Candidates = []string{furrowLine(line)}
		return said
	}
	words := args[1:]
	at := slices.IndexFunc(words[:min(2, len(words))], func(w string) bool { return slices.Contains(checkModes, w) })
	if at < 0 {
		if _, err := strconv.Atoi(words[0]); err == nil {
			return cobra.RangeArgs(1, 2)(cmd, args)
		}
		return refuse(fmt.Sprintf("item-index must be an integer, got %q; the text of a new item goes with --add", words[0]), "--add", strings.Join(words, " "))
	}
	mode := words[at]
	why := "--" + mode + " is a flag of `check`"
	if mode == "add" {
		return refuse(why, "--add", cmp.Or(strings.Join(words[at+1:], " "), "<text>"))
	}
	words = slices.Concat(words[:at], words[at+1:])
	if len(words) == 0 {
		words = []string{"<item-index>"}
	}
	if mode == "reword" {
		return refuse(why, words[0], "--reword", cmp.Or(strings.Join(words[1:], " "), "<text>"))
	}
	return refuse(why, words[0], "--"+mode)
}

// checkRow is one checklist item as `check` echoes it: its index, the item as
// the write left it, and a tail for the one mode whose item no longer exists.
type checkRow struct {
	index int
	item  core.ChecklistItem
	tail  string
}

// printCheckRows echoes, under `check`'s verb line, the items the write
// touched, each drawn as `show` draws it — index, box, text. The verb line
// named the task and nothing else, so `check <id> 1` meant as "the first item"
// marked the second and read as a success; nothing short of a `show` said
// which item it was (t-25cv). Human mode only: the JSON envelope's before and
// after carry the whole checklist.
func printCheckRows(rows []checkRow) {
	if jsonMode() {
		return
	}
	for _, r := range rows {
		box := "[ ]"
		if r.item.Done {
			box = "[x]"
		}
		fmt.Fprintf(out, "  %d  %s %s%s\n", r.index, box, r.item.Text, r.tail)
	}
}

// writeReports carries what a write did beyond the tasks it was given — the
// series reports a close made, the notes the write owes about a series it
// touched, and the tasks a close unblocked — from the mutate closure out to
// where they render: each task's JSON envelope (annotate), the human summary
// (print) and the stderr notes (noteWarned).
type writeReports struct {
	byID      map[string]*app.RepeatReport
	warns     map[string][]string
	unblocked map[string][]app.TaskRef
}

func newWriteReports() *writeReports {
	return &writeReports{byID: map[string]*app.RepeatReport{}, warns: map[string][]string{}}
}

// warn records what this write did to a series that was almost certainly not
// asked for — a rule it bound that skips a month or stands off its own anchor,
// a date it moved to where the series never lands or past occurrences that are
// then never created, a start or a due it moved apart from the other — keyed by
// the RETURNED task's id, as befores (the tasks as they stood before the write;
// nil when not read) is. Call it after collect. WHICH writes owe a note is the app's to say
// (SetRepeatWarnings reads the edit): re-printing one on every unrelated edit
// of a repeating task taught the reader to ignore it.
func (s *writeReports) warn(a *app.App, tasks []*core.Task, o app.SetOpts, befores map[string]*core.Task) {
	for _, t := range tasks {
		subject := t
		// A write that BINDS a rule and CLOSES in one go hands the rule straight
		// to the occurrence, so the returned task carries none — follow it, or the
		// note is silent exactly when a rule was just bound. The occurrence has no
		// envelope of its own in this write's output, so its notes ride the
		// closed task's, beside the `repeat_report` that names it. Only a bind
		// is followed: a close that merely re-dated (`--lane done --due <date>`)
		// moved the occurrence it settled, and the one it minted was dated by
		// the rule — there is nothing about that one for this write to say.
		if subject.Repeat == "" && o.Repeat != nil {
			if r := s.byID[t.ID]; r != nil && r.Created != nil {
				if succ, _, err := a.Get(*r.Created); err == nil {
					subject = succ
				}
			}
		}
		if ws := a.SetRepeatWarnings(subject, o, befores[t.ID]); len(ws) > 0 {
			s.warns[t.ID] = ws
		}
	}
}

// noteWarned says each task's series notes on stderr, once per distinct note.
func (s *writeReports) noteWarned(tasks []*core.Task) {
	lists := make([][]string, 0, len(tasks))
	for _, t := range tasks {
		lists = append(lists, s.warns[t.ID])
	}
	noteOnce(lists...)
}

// collect takes over what the write returned. The series reports come
// positionally, so a length mismatch means a contract change, not a data
// condition — it is simply ignored rather than guessed at.
func (s *writeReports) collect(res app.WriteResult) {
	s.unblocked = res.Unblocked
	if len(res.Tasks) != len(res.Reports) {
		return
	}
	for i, t := range res.Tasks {
		if res.Reports[i] != nil {
			s.byID[t.ID] = res.Reports[i]
		}
	}
}

func (s *writeReports) annotate(t *core.Task) map[string]any {
	var m map[string]any
	if r := s.byID[t.ID]; r != nil {
		m = mergeExtra(m, map[string]any{"repeat_report": r})
	}
	if ws := s.warns[t.ID]; len(ws) > 0 {
		m = mergeExtra(m, map[string]any{"repeat_warnings": ws})
	}
	if freed := s.unblocked[t.ID]; len(freed) > 0 {
		rows := make([]mentionRef, len(freed))
		for i, b := range freed {
			rows[i] = mentionRef{ID: b.ID, Title: b.Title, Lane: b.Lane}
		}
		m = mergeExtra(m, map[string]any{"unblocked": rows})
	}
	return m
}

// print writes, after the mutation summary, one line per advanced series and
// then the tasks the write unblocked (printUnblocked). Each series line
// is prefixed with the CLOSED task's id, in apply's `%s  %s` shape: a
// batch prints one verb line per task but only as many receipts as there were
// series, so position maps a receipt to the wrong task in any mixed batch, and
// two spent series render byte-identical lines. The prefix is unconditional —
// the same rule the batch envelopes follow, that the runtime argv length must
// not fork the output shape. The JSON path already carries the same facts on
// each envelope.
func (s *writeReports) print(a *app.App, tasks []*core.Task) {
	if jsonMode() {
		return
	}
	for _, t := range tasks {
		r := s.byID[t.ID]
		if r == nil {
			continue
		}
		fmt.Fprintf(out, "%s  %s\n", t.ID, seriesLine(a, r))
	}
	s.printUnblocked(a, tasks)
}

// printUnblocked names the tasks that the write left with no open dep, in the
// row `show` prints them in, under the command that queues the ones `next` does
// not read yet. Nothing else tells the closer: they wait in a lane like
// backlog, since furrow refuses a task with an open dep in the queue
// (ready-blocked).
func (s *writeReports) printUnblocked(a *app.App, closed []*core.Task) {
	var rows []app.TaskRef
	var queue []string
	for _, t := range closed {
		for _, b := range s.unblocked[t.ID] {
			if slices.ContainsFunc(rows, func(r app.TaskRef) bool { return r.ID == b.ID }) {
				continue // it waited on two of the closed tasks
			}
			rows = append(rows, b)
			if !a.Cfg.IsNextLane(b.Lane) {
				queue = append(queue, b.ID)
			}
		}
	}
	if len(rows) == 0 {
		return
	}
	line := fmt.Sprintf("unblocked: %d", len(rows))
	if lane := a.QueueLane(); len(queue) > 0 && lane != "" {
		line += fmt.Sprintf(" — `furrow move %s %s`", strings.Join(queue, " "), core.ShellQuote(lane))
	}
	fmt.Fprintln(out, line)
	printTaskRefs(rows)
}

// seriesLine is the one human line a close's series report renders — shared
// with `apply`, so the two closes that mint an occurrence say the same thing.
// The occurrence is named by the dates it carries, in the order they come. A
// spent series still names what lapsed: a late close is exactly what runs a
// bounded one out. The settled day closes the line exactly when the report
// carries one (RepeatReport.Settled has the rule), as a date in the board's
// calendar: the day it stands for, where the instant read in the viewer's zone
// can print the next one.
func seriesLine(a *app.App, r *app.RepeatReport) string {
	line := "repeat: series complete — no further occurrences"
	if !r.Completed {
		var dates []string
		if r.Start != nil {
			dates = append(dates, "start "+calendarTime(a, *r.Start))
		}
		if r.Due != nil {
			dates = append(dates, "due "+calendarTime(a, *r.Due))
		}
		line = fmt.Sprintf("repeat: next %s (%s)", strings.Join(dates, ", "), *r.Created)
	}
	if r.Skipped > 0 {
		line += fmt.Sprintf(" — %d occurrence(s) skipped", r.Skipped)
	}
	if r.Settled != nil {
		line += " — settled through " + r.Settled.In(a.Calendar()).Format("2006-01-02")
	}
	return line
}
