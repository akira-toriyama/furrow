package cli

import (
	"fmt"
	"io"
	"slices"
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
		"the updated stamp from the read this body was written from (RFC3339); when the task or epic was written since, the replacement is refused (stale-read, exit 2) and nothing is written")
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
		did := verb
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

func newDoneCmd() *cobra.Command {
	var note string
	var sel writeSelector
	cmd := &cobra.Command{
		Use:   "done [<id>...]",
		Short: "Move tasks into the done lane (stamps closed)",
		Long: "Close one or more tasks: move them into the done lane, which stamps `closed`.\n" +
			"It takes ids or a -q selection:\n" +
			"\n" +
			"  furrow done <id>\n" +
			"  furrow done <id> <id> --note \"<why>\"   # one write, the note on each\n" +
			"  furrow done -q '<query>'               # a selection: previews until --yes\n" +
			"\n" +
			"The close is a single index write, all-or-nothing: a batch with an unknown id\n" +
			"closes NOTHING and exits 1 with every miss in details.missing. Entering the\n" +
			"done lane stamps `closed`; leaving it (a reopen) clears it, and\n" +
			"`furrow move <id> <lane>` is the command that reopens a closed task.\n" +
			"A task that was closed already reads `unchanged <id>`, unless --note added to\n" +
			"its body.\n" +
			"\n" +
			"What a close unblocks: the tasks that waited on it and now have no open dep\n" +
			"are listed below it — id, lane, title — under `unblocked: <n>`, with the\n" +
			"`furrow move <ids> <lane>` that queues the ones `furrow next` does not read\n" +
			"yet. Whether to queue one is yours to decide: furrow moves nothing. JSON has\n" +
			"them as `unblocked` [{id, title, lane}] on the envelope of the closed task\n" +
			"(on both, when a task waited on two closed together), and no such key when\n" +
			"the close unblocked none. A task parked in a terminal lane is not listed.\n" +
			"`furrow move <id> <done lane>` and `furrow set --lane` say the same.\n" +
			"\n" +
			"The note: --note \"<text>\" records the closing word in the same command: the\n" +
			"text is appended to EVERY closed task's body as a new paragraph (the note\n" +
			"command's contract — updated advances, nothing is deduped) and the envelope\n" +
			"gains the same `appended` key. Pass `-` to read the note from stdin; an empty\n" +
			"note is exit 2, never a silent plain close.\n" +
			"\n" +
			"What a close asserts: a close settles the TASK, not its checklist: unticked\n" +
			"items neither block nor warn (the checklist is the task's own breakdown, and\n" +
			"what a close asserts is the body's completion condition), so read\n" +
			"`furrow show <id>` — its `checklist: N/M` line is the tally — before deciding\n" +
			"a task is done. That condition can be MET or GONE: a task whose premise died\n" +
			"closes the same way and stamps the same `closed` — furrow has no cancelled\n" +
			"close and no close-reason field (docs/non-goals.md). Say which in --note; park\n" +
			"it instead in the icebox when it may still come back, or in a lane of\n" +
			"[epic].dropped_task_lanes (bin) to take it out of its epic's N/M.\n" +
			"\n" +
			"JSON: --json is ALWAYS an array of {before,after,changed} envelopes, one per\n" +
			"id (a single id is a one-element array; the preview of a -q selection is one\n" +
			"{dry_run, tasks} object instead); --ndjson streams one envelope per line.\n" +
			"\n" +
			"A selection: instead of enumerating ids, SELECT the targets with -q, the\n" +
			"ls/next typed query (same grammar: `-q 'label:bug lane:inbox'`). It reads\n" +
			"under the board scope exactly as in ls, and --all-repos lifts that scope\n" +
			"(another repo's tasks: `--all-repos -q 'repo:<repo>'`). -q is the one\n" +
			"selecting flag on done, move and set — there is no -l or -r here. A selection\n" +
			"has no open-only default, so `furrow ls --all -q '<query>'` lists precisely\n" +
			"what `furrow done -q '<query>'` matches. A selection and an id list refuse to\n" +
			"combine (exit 2), and so does --all-repos with no -q. A selection only\n" +
			"PREVIEWS the matched tasks until --yes (the archive/tidy destructive-op guard;\n" +
			"the next paragraph), the close itself is the same single all-or-nothing write\n" +
			"as the id form — no jq, no xargs, no ARG_MAX split — and a selection matching\n" +
			"nothing is exit 0, like every empty read (the preview says\n" +
			"`would close 0 task(s)`, --yes a stderr note). When the board scope left out\n" +
			"tasks of other repos the query matches, a stderr note counts them\n" +
			"(`N task(s) outside <repo> not selected`): a zero the scope made is not \"no\n" +
			"such task\". A label holding a space is quoted (`-q 'label:\"needs review\"'`),\n" +
			"and a `*` in a label value is a wildcard.\n" +
			"\n" +
			"The preview of a selection — here, and on `set` and `move` — runs the write\n" +
			"itself where nothing lands, so it refuses what --yes would. Every row --yes\n" +
			"would refuse is tagged `refused`, one `refused <ids>: <the write's own\n" +
			"message>` line follows per refusal, and the count line reads `would <verb> 0\n" +
			"of N task(s): K refused, and the write is all-or-nothing`. JSON is {dry_run:\n" +
			"true, tasks}, plus on a refusal `refused` [ids] and `refusals` [{ids, kind,\n" +
			"message}] and then no `moves` and no `series`; otherwise `moves` [{id, title,\n" +
			"lane, start_move, due_move}] holds every row whose start or due the write would\n" +
			"move, each side {from, to} or null where that date stays, and `series` is the\n" +
			"last paragraph's. A refusal that names no row — a bad option, an empty --note,\n" +
			"a board that needs `furrow upgrade` — ends the preview with the write's own\n" +
			"error envelope and exit code when the write raises it first; raised once the\n" +
			"refused rows are set aside, it is one more line,\n" +
			"`refused (the whole write): <message>`, at exit 0. The verdict is as of the\n" +
			"preview — whether a bounded rule repeats or completes can change before --yes\n" +
			"— and an I/O failure while the real write lands (exit 3) is not previewed. A\n" +
			"preview that read its --note on stdin keeps the text in a file and names it\n" +
			"on stderr, for the run with --yes to take with `< <file>`.\n" +
			"\n" +
			"A repeating task: closing a REPEATING task is what advances its series: the\n" +
			"next occurrence is written in the same all-or-nothing write and the rule\n" +
			"handed on to it, so exactly one live task carries a series and re-closing (or\n" +
			"reopen then close) mints nothing; `furrow show <closed-id>` names the\n" +
			"occurrence it was handed on to. The occurrence is born in the default lane\n" +
			"with the body and checklist copied (items unticked, the body as it stood\n" +
			"before this close's --note) under a `previous: [[id]]` line, inheriting\n" +
			"everything but what the close settled (closed), what the rule computes (its\n" +
			"dates), this run's deps and its position — the epic included, whatever state\n" +
			"that epic is in. A series counts from the task's due, or from its start when\n" +
			"the task has no due, and that date of the occurrence is the first one the rule\n" +
			"hands out after what the close SETTLES: for a bare-date series the whole\n" +
			"board-calendar day of the later of now and the date, for a timed one the later\n" +
			"of the two as instants — so an on-time or early close advances one step, a\n" +
			"snoozed one never hands the same day back, and a late one jumps the lapsed\n" +
			"cycles and says so: `<closed-id> repeat: next due <when> (<new-id>) — N\n" +
			"occurrence(s) skipped`, or `repeat: series complete` when the rule is spent. A\n" +
			"series of start dates prints `next start <when>`. A task with both dates hands\n" +
			"on both, `next start <when>, due <when>`: the start moves by as many calendar\n" +
			"days as the due did, at its own clock, so the days between the two are the\n" +
			"ones the closed task had — a due pushed on for one occurrence widens them for\n" +
			"the rest — and a start that would land after the due takes the due's instant.\n" +
			"A bare-date close on a later day than its date's settles that day too, so an\n" +
			"occurrence on it is neither created nor counted, and the line then ends `—\n" +
			"settled through <day>`. A close just past midnight settles the NEW day. --json\n" +
			"carries `repeat_report` {occurrence, start, due, lapsed, completed, settled}\n" +
			"on the envelope — `occurrence` the id it created (null when the series ended),\n" +
			"`start` and `due` its dates (null for one it does not carry), `lapsed` the\n" +
			"count it skipped: `settled` is set ONLY when a bare-date series settled a day\n" +
			"later than its date's day, as that day's 23:59:59 in RFC 3339 UTC, and is null\n" +
			"otherwise. The calendar is the board's [due].timezone — undeclared, the zone\n" +
			"of the machine that closes, which `furrow lint` errors on, whatever the\n" +
			"board's mode (repeat-no-timezone).\n" +
			"\n" +
			"A repeating task in a selection: the preview says which of the two a close\n" +
			"would be, before anything is written: the row is tagged\n" +
			"`would also create the next occurrence` or `would complete the series` (the\n" +
			"answer apply --dry-run gives as will_repeat / will_complete), and the JSON\n" +
			"preview carries `series` — one {id, will_repeat: true} or {id, will_complete:\n" +
			"true} per such row, in selection order, the key absent when no row has one.\n" +
			"Only a real close counts: a row already in the done lane says nothing. With\n" +
			"any refusal no row carries either tag and `series` is absent — a write that\n" +
			"will not happen makes nothing. The `move` and `set` previews answer the same\n" +
			"way when their lane is the done lane.",
		Example: "  furrow done t-k3m9p\n" +
			"  furrow done t-k3m9p --note \"→ continued in t-x7q2m\"\n" +
			"  furrow done t-k3m9p t-x7q2m t-9d4nk   # triage sweep, one write\n" +
			"  furrow done -q 'label:spike lane:waiting'        # preview the selection\n" +
			"  furrow done -q 'label:spike lane:waiting' --yes  # close it, one write",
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
					return emitSelectionPreview(a, "close", tasks, app.DoneWrite(notePtr))
				}
				if len(tasks) == 0 {
					emitEmptySelection()
					return nil
				}
				args = taskIDs(tasks)
			}
			if err := emitMutationManyWith(a, "done", args, func() ([]*core.Task, error) {
				res, err := a.Do(app.DoneWrite(notePtr), args)
				rs.collect(res)
				after = res.Tasks
				return res.Tasks, err
			}, annotate); err != nil {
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
		Long: "Move one or more tasks to <lane> (the LAST argument) in a single index\n" +
			"write, all-or-nothing: a batch with an unknown id moves NOTHING and exits 1\n" +
			"with every miss in details.missing (an epic among them is named as one:\n" +
			"`furrow epic move` takes it); an unknown lane is exit 2 with the\n" +
			"configured lanes in candidates. --json is ALWAYS an array of\n" +
			"{before,after,changed} envelopes, one per id (a single id is a one-element\n" +
			"array; the preview of a -q selection is one {dry_run, tasks} object\n" +
			"instead); --ndjson streams one envelope per line. Entering the done lane\n" +
			"stamps `closed`, and names the tasks the close unblocked (`furrow done\n" +
			"--help`); leaving it (a reopen) clears it. A task that is in <lane> already\n" +
			"reads `unchanged <id>`, with an empty `changed` in JSON: when you meant to\n" +
			"start it, another session may have. With --note it reads `moved`.\n\n" +
			"A task that waits on a dep that is not done does not go to a lane `furrow\n" +
			"next` reads (ready and in-progress on a default board): the move is exit 2,\n" +
			"kind ready-blocked, with nothing written. So is taking a dep out of the done\n" +
			"lane while a task in such a lane waits on it. details.blocked holds each\n" +
			"task it is about as {id, lane, deps: [{id, lane}]}, `lane` being where the\n" +
			"write would have left it, and the message says what to run. `set` and\n" +
			"`apply` refuse the same; `add` still files such a task, with a stderr\n" +
			"note. lint reports the state as the error ready-blocked, and a board that\n" +
			"makes it a warning ([lint.severity]) or ignores it ([lint].ignore_codes)\n" +
			"has none of these refusals.\n\n" +
			"A close settles the TASK, not its checklist: unticked items neither block\n" +
			"nor warn (the checklist is the task's own breakdown, and what a close asserts\n" +
			"is the body's completion condition), so read `furrow show <id>` — its\n" +
			"`checklist: N/M` line is the tally — before deciding a task is done.\n\n" +
			"A task keeps its priority across lanes (parked and brought back, it keeps\n" +
			"its place), but priority only orders WITHIN a lane and each lane respaces on\n" +
			"its own, so the destination may already hold that value: the mover then\n" +
			"lands at the destination's tail instead of on the tie, disclosed in a stderr\n" +
			"note (`furrow set <id> --before <ref>` positions it). Set --lane does the same.\n\n" +
			"--note \"<text>\" says why, in the same write: the text is appended to\n" +
			"EVERY moved task's body as a new paragraph and the envelope gains\n" +
			"`appended` — `furrow done --note`'s contract, for any lane (a park in\n" +
			"waiting or icebox keeps its reason beside the move). `-` reads the note\n" +
			"from stdin; an empty note is exit 2, never a silent plain move.\n\n" +
			"Instead of enumerating ids, SELECT the targets with -q, the read side's\n" +
			"typed query, under the board scope exactly as in ls (then `move -q\n" +
			"'<query>' <lane>` takes just the lane; --all-repos lifts the scope). The\n" +
			"selection previews until --yes by running the write where nothing lands\n" +
			"(`furrow done --help`'s preview contract: `refused` rows and `refusals`,\n" +
			"and, when <lane> is the done lane, the row tag and `series` of each\n" +
			"close), applies as the same single all-or-nothing write, matches-nothing\n" +
			"is exit 0 with a stderr note, and it refuses to combine with ids (exit\n" +
			"2) — the full contract is spelled out in `furrow done --help`.",
		Example: "  furrow move t-k3m9p in-progress\n" +
			"  furrow move t-k3m9p waiting --note \"waits for the vendor's reply (2026-12-20)\"\n" +
			"  furrow move t-k3m9p t-x7q2m backlog     # triage sweep, one write\n" +
			"  furrow move -q 'lane:inbox no:value' icebox        # preview\n" +
			"  furrow move -q 'lane:inbox no:value' icebox --yes  # one write",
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
					return emitSelectionPreview(a, "move to "+lane, tasks, app.MoveWrite(lane, notePtr))
				}
				if len(tasks) == 0 {
					emitEmptySelection()
					return nil
				}
				ids = taskIDs(tasks)
			}
			if err := emitMutationManyWith(a, "moved", ids, func() ([]*core.Task, error) {
				res, err := a.Do(app.MoveWrite(lane, notePtr), ids)
				rs.collect(res)
				after = res.Tasks
				return res.Tasks, err
			}, annotate); err != nil {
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
		Short: "Append a paragraph to a task's or epic's body (--prepend: first; --section: to one section) and advance its updated time",
		Long: "Append <text> as a new paragraph to bodies/<id>.md AND stamp the entity's\n" +
			"`updated` time, in one command — the in-band way to record progress, stop-points,\n" +
			"and next steps across sessions. Unlike hand-editing the file (what `furrow\n" +
			"edit` hands an agent), it keeps `updated` honest, so `furrow lint`'s\n" +
			"reconcile-gap check does not misfire on a task whose progress lives only in\n" +
			"its body. The note comes one of three ways: <text> itself, `-` as <text>\n" +
			"to read stdin, or --file <path> to read a file (then <text> is left out;\n" +
			"the two together are exit 2, and `--file -` is stdin too, as on every file\n" +
			"flag). An empty note is exit 2 whichever way it came. A one-line <text>\n" +
			"naming an existing file is exit 2 with the spellings that read the file in\n" +
			"candidates, never a note that says only the path.\n\n" +
			"The text lands as it was given: one line or many, with its headings, lists\n" +
			"and code fences, as one block set off from the rest of the body by a blank\n" +
			"line. Only the newlines at its end are trimmed, and furrow adds no date and\n" +
			"no heading of its own. A --note on `done`, `move` or `set --lane` lands the\n" +
			"same way, and is refused the same way (the open fence below).\n\n" +
			"--prepend places the paragraph FIRST instead: right after the body's `# title`\n" +
			"line when it has one (an occurrence's `previous: [[id]]` back-link stays above\n" +
			"it), else at the very top — for the \"latest decision at the top\" habit on a\n" +
			"long record, without replacing the whole body through `edit --body`. The\n" +
			"rest of the body is kept byte-for-byte; `--json` then carries `prepended`\n" +
			"instead of `appended`. A note that leaves a code fence or an HTML comment\n" +
			"open would take the rest of the body into it: exit 2, nothing written.\n\n" +
			"--section <heading> places the paragraph at the END of one section instead:\n" +
			"before the next heading of that section's level or above, so after the\n" +
			"sections below it. Name the heading as `furrow show --section` takes it: its\n" +
			"text, or `## text` for a heading of that level alone; the heading that says\n" +
			"exactly that, else the one heading that begins so. The line then reads\n" +
			"`noted <id> in ## <heading>` and `--json` carries `section`, that heading,\n" +
			"beside `appended`: read it, since a text that only begins a heading may reach\n" +
			"another than you meant. No byte of the body is removed and none outside the\n" +
			"section changes. A note never makes the section it names: a heading the body\n" +
			"does not have (kind section-not-found) or has several of (section-ambiguous)\n" +
			"is exit 2 with the headings in candidates, and nothing is written. A new\n" +
			"section goes in with its heading as the note's first line, at the end of the\n" +
			"body (`furrow note <id> -`) or where a section ends (--section). A text that\n" +
			"leaves a code fence or an HTML comment open ahead of a later heading is\n" +
			"exit 2, and so is --section with --prepend. So is a --section note that\n" +
			"leaves the body a heading it already holds a second time: section-ambiguous,\n" +
			"that heading in candidates, as no --section could name either one after it.\n" +
			"A note with a heading, added to a body that ends in a code fence or an HTML\n" +
			"comment nothing closes, is exit 2 and says how to start the note to close\n" +
			"it: there the heading would not be read as one. The body is not closed for\n" +
			"you. A note without --section that leaves the body a heading more than\n" +
			"once is written, and a stderr `note:` names the heading no --section can\n" +
			"name now.\n\n" +
			"<id> may name a TASK or an EPIC — the two share the bodies/ directory, so an\n" +
			"epic's progress record is the same operation on the same file, and only the\n" +
			"shard that stamps `updated` differs. MEMBERSHIP routes it, not the id's\n" +
			"prefix: a ref naming a real task is always the task, else a ref that resolves\n" +
			"as every epic reference does (`furrow epic --help`) is that epic. One that\n" +
			"resolves to neither fails on the side its prefix suggests: an unknown `e-` id\n" +
			"is exit 2 with candidates, an unknown task id exit 1, also when an epic's\n" +
			"title quotes it.",
		Example: "  furrow note t-k3m9p \"検証完了。次: アダプタ選定。\"\n" +
			"  furrow note e-k3m9p \"方針: v7 の standing に寄せる。\"\n" +
			"  git log -1 --format=%B | furrow note t-k3m9p -\n" +
			"  furrow note t-k3m9p --file notes.md\n" +
			"  furrow note t-k3m9p --prepend \"2026-10-13 判断: B 案で進める（詳細は末尾）\"\n" +
			"  furrow note t-k3m9p --section Findings --file findings.md   # at the end of that section",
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
		Long: "Edit a task's checklist. With no mode flag, mark the item at the given\n" +
			"zero-based index done — an idempotent set, not a toggle (--off unchecks).\n" +
			"The index is the number `show` prints beside each row, and check prints the\n" +
			"item it touched back the same way, under its result line — read it: a\n" +
			"one-based index on a longer list is in range and lands on the next item. An\n" +
			"index is a position in the CURRENT list, so after --rm every item below it\n" +
			"moves up by one — remove from the highest index down. --add appends one or\n" +
			"more items (repeatable, text verbatim). --rm deletes the item at the index.\n" +
			"--reword replaces the text of the item at the index (keeping its done\n" +
			"state). The mode flags are mutually exclusive; an out-of-range index is\n" +
			"exit 2.",
		Example: "  furrow check t-k3m9p 0            # mark item 0 done\n" +
			"  furrow check t-k3m9p 0 --off     # uncheck item 0\n" +
			"  furrow check t-k3m9p --add \"write tests\" --add \"update docs\"\n" +
			"  furrow check t-k3m9p 1 --rm      # delete item 1\n" +
			"  furrow check t-k3m9p 1 --reword \"revised step\"",
		Args: cobra.RangeArgs(1, 2),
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
