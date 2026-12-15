package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

// The stale-read guard (--expect-updated): the board lock makes two writes
// take turns, but nothing spans a session's READ and its later write, so when
// two sessions work one board, the later write lands on a task that has moved
// since its author last looked, and that author keeps reasoning about the old
// one. The guard is
// the caller declaring "my picture of this task is its updated=<ts>": pass the
// stamp your last read emitted, and when someone else wrote in between, the
// mutation still goes through but says so — a stderr note plus a `stale_read`
// {expected, actual} envelope key. A WARNING by design, not an optimistic-lock
// refusal: the co-writer being caught is usually right too (they acted on newer
// knowledge), so the fix is to re-read and reconcile, not to lose the second
// edit as well. One timestamp describes one read of ONE entity, so the batch
// mutators refuse it alongside several ids (the position-flag precedent).
const expectUpdatedFlag = "expect-updated"

// addExpectUpdatedFlag registers --expect-updated on a mutating command. The
// funnels look the flag up by name, so a command without the registration
// simply has no guard (never a silent ignore of a set flag: cobra rejects an
// unregistered flag at parse time).
func addExpectUpdatedFlag(cmd *cobra.Command) {
	cmd.Flags().String(expectUpdatedFlag, "",
		"the updated stamp from your last read (RFC3339); warns via stale_read when the entity changed since")
}

// expectUpdatedArg reads --expect-updated off cmd: ok=false when the command
// never registered it or the caller didn't pass it. A malformed timestamp is
// exit 2 — an explicit argument is never quietly dropped.
func expectUpdatedArg(cmd *cobra.Command, subject string) (time.Time, bool, error) {
	if cmd == nil {
		return time.Time{}, false, nil
	}
	f := cmd.Flags().Lookup(expectUpdatedFlag)
	if f == nil || !f.Changed {
		return time.Time{}, false, nil
	}
	ts, err := time.Parse(time.RFC3339, f.Value.String())
	if err != nil {
		return time.Time{}, false, core.Validationf(subject,
			"--expect-updated %q is not an RFC3339 timestamp (pass `updated` exactly as a read emitted it, e.g. 2026-08-09T12:00:00Z)", f.Value.String())
	}
	return ts, true, nil
}

// staleReadExtra compares the pre-mutation `updated` against the caller's
// declared read. Instants are compared (time.Equal), so a +09:00 spelling of
// the same moment matches the stored UTC. On a mismatch it warns on stderr and
// returns the `stale_read` envelope entry; nil when current (the key must not
// appear on a clean write). A nil pre-fetch yields nil too: the mutate closure
// owns not-found errors, and a guard that cannot see the before has nothing
// truthful to say.
func staleReadExtra(id string, actual *time.Time, expected time.Time) map[string]any {
	if actual == nil || actual.Equal(expected) {
		return nil
	}
	a, e := actual.UTC().Format(time.RFC3339), expected.UTC().Format(time.RFC3339)
	fmt.Fprintf(errOut, "note: %s changed since your read (updated %s, you read %s) — the write went through; re-read before editing further\n", id, a, e)
	return map[string]any{"stale_read": map[string]any{"expected": e, "actual": a}}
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
// follow-up `show`. The pre-fetch is skipped (and harmless) in human mode
// unless the stale-read guard needs it; the mutate closure is the
// authoritative source of any not-found / validation error.
func emitMutation(cmd *cobra.Command, a *app.App, verb, id string, mutate func() (*core.Task, error)) error {
	return emitMutationWith(cmd, a, verb, id, mutate, nil)
}

// emitMutationWith is emitMutation plus an optional `annotate`: given the
// resulting task it returns extra top-level fields to merge into the --json
// {before,after,changed} envelope (and may write a human note to stderr).
func emitMutationWith(cmd *cobra.Command, a *app.App, verb, id string, mutate func() (*core.Task, error), annotate func(after *core.Task) map[string]any) error {
	return emitMutationVerb(cmd, a, func() string { return verb }, id, mutate, annotate)
}

// emitMutationVerb is emitMutationWith with the human line's verb read AFTER
// mutate, for a write that can turn out to be a no-op it must name (`edit
// --body` of the stored body says "unchanged").
func emitMutationVerb(cmd *cobra.Command, a *app.App, verb func() string, id string, mutate func() (*core.Task, error), annotate func(after *core.Task) map[string]any) error {
	expected, guard, gerr := expectUpdatedArg(cmd, id)
	if gerr != nil {
		return gerr
	}
	var before *core.Task
	if guard || jsonMode() {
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
	if guard && before != nil {
		extra = mergeExtra(extra, staleReadExtra(before.ID, &before.Updated, expected))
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
// surfaces `appended` on each, a single-id set its `clamped`/`renumbered`).
func emitMutationManyWith(cmd *cobra.Command, a *app.App, verb string, ids []string, mutate func() ([]*core.Task, error), annotate func(after *core.Task) map[string]any) error {
	return emitMutationManyTagged(cmd, a, verb, ids, nil, mutate, annotate, nil)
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
// envelope or the stale-read guard needs it.
func emitMutationManyTagged(cmd *cobra.Command, a *app.App, verb string, ids []string, befores map[string]*core.Task, mutate func() ([]*core.Task, error), annotate func(after *core.Task) map[string]any, tag func(*core.Task) string) error {
	expected, guard, gerr := expectUpdatedArg(cmd, strings.Join(ids, ","))
	if gerr != nil {
		return gerr
	}
	if guard && len(ids) > 1 {
		// Same rule as set's position flags: one --expect-updated describes one
		// read of one task, so it cannot ride a several-id batch.
		return core.Validationf("", "--expect-updated describes one read of one task; it cannot apply to %d ids", len(ids))
	}
	if befores == nil {
		befores = map[string]*core.Task{}
		if guard || jsonMode() {
			befores = readBefores(a, ids)
		}
	}
	after, err := mutate()
	if err != nil {
		return err
	}
	var stale map[string]any
	if guard {
		if b := befores[ids[0]]; b != nil {
			stale = staleReadExtra(b.ID, &b.Updated, expected)
		}
	}
	printNotes(a)
	// annotate runs for every task in EVERY mode: its stderr side — the clamp
	// and respace notes — is the human reader's only disclosure, and gating it
	// on jsonMode was how `set --value 9` came to round silently while `value 9`
	// (through emitMutationWith, which always annotates) said so (t-hs4a).
	extras := make([]map[string]any, len(after))
	if annotate != nil {
		for i, t := range after {
			extras[i] = annotate(t)
		}
	}
	if jsonMode() {
		envs := make([]any, 0, len(after))
		for i, t := range after {
			extra := extras[i]
			if t.ID == ids[0] {
				extra = mergeExtra(extra, stale)
			}
			envs = append(envs, mutationEnvelope(befores[t.ID], t, extra))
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
		line := fmt.Sprintf("%s %s  %s", verb, t.ID, t.Title)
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
	data, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return "", core.Internalf("", "read stdin: %v", err)
	}
	return string(data), nil
}

// addNoteFlag registers --note: the word a transition carries into the body
// it moves (a close, a lane move, a box's switch). ONE name for it — `epic
// activate` called it --reason (t-dv7h) — and one input rule, noteFlagText's.
// usage says what the note records on this command.
func addNoteFlag(cmd *cobra.Command, p *string, usage string) {
	cmd.Flags().StringVar(p, "note", "", usage+" ('-' reads stdin)")
}

// readNoteFlag is the note a command was given, nil when --note was not
// passed: `-` reads stdin (readTextArg), and an empty note is exit 2 — the
// caller asked for a note, and a plain transition would drop it in silence.
// Refused here, before any row is read, so the answer does not depend on
// what a selection matched (an empty note over an empty selection was exit 0).
func readNoteFlag(cmd *cobra.Command, raw string) (*string, error) {
	if !cmd.Flags().Changed("note") {
		return nil, nil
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
		Long: "Close one or more tasks in a single index write, all-or-nothing: a batch\n" +
			"with an unknown id closes NOTHING and exits 1 with every miss in\n" +
			"details.missing. --json is ALWAYS an array of\n" +
			"{before,after,changed} envelopes, one per id (a single id is a one-element\n" +
			"array); --ndjson streams one envelope per line. Entering the done lane\n" +
			"stamps `closed`; leaving it (a reopen) clears it.\n\n" +
			"A close settles the TASK, not its checklist: unticked items neither block\n" +
			"nor warn (the checklist is the task's own breakdown, and what a close asserts\n" +
			"is the body's completion condition), so read `furrow show <id>` — its\n" +
			"`checklist: N/M` line is the tally — before deciding a task is done.\n\n" +
			"That condition can be MET or GONE: a task whose premise died closes the\n" +
			"same way and stamps the same `closed` — furrow has no cancelled close and\n" +
			"no close-reason field (docs/non-goals.md). Say which in --note; park it in\n" +
			"the icebox instead only when it may still come back.\n\n" +
			"Instead of enumerating ids, SELECT the targets with -q, the ls/next typed\n" +
			"query (same grammar: `-q 'label:bug lane:inbox'`). It reads under the\n" +
			"board scope exactly as in ls, and --all-repos lifts that scope (another\n" +
			"repo's tasks: `--all-repos -q 'repo:<repo>'`). -q is the one selecting\n" +
			"flag on done, move and set — there is no -l or -r here. A selection has no\n" +
			"open-only default, so `furrow ls --all -q '<query>'` lists precisely what\n" +
			"`furrow done -q '<query>'` matches. A selection and an id list refuse to\n" +
			"combine (exit 2), and so does --all-repos with no -q. A selection only\n" +
			"PREVIEWS the matched tasks until --yes (the archive/tidy destructive-op\n" +
			"guard; the next paragraph), the close itself is the same single\n" +
			"all-or-nothing write as the id form — no jq, no xargs, no ARG_MAX split —\n" +
			"and a selection matching nothing is exit 0, like every empty read (the\n" +
			"preview says `would close 0 task(s)`, --yes a stderr note). When the\n" +
			"board scope left out tasks of other repos the query matches, a stderr\n" +
			"note counts them (`N task(s) outside <repo> not selected`): a zero the\n" +
			"scope made is not \"no such task\". A label holding a space is quoted\n" +
			"(`-q 'label:\"needs review\"'`), and a `*` in a label value is a wildcard.\n" +
			"--expect-updated cannot ride a selection (one stamp describes one read of\n" +
			"one task).\n\n" +
			"The preview of a selection — here, and on `set` and `move` — runs the\n" +
			"write itself where nothing lands, so it refuses what --yes would. Every\n" +
			"row --yes would refuse is tagged `refused`, one `refused <ids>: <the\n" +
			"write's own message>` line follows per refusal, and the count line reads\n" +
			"`would <verb> 0 of N task(s): K refused, and the write is\n" +
			"all-or-nothing`. JSON is {dry_run: true, tasks}, plus on a refusal\n" +
			"`refused` [ids] and `refusals` [{ids, kind, message}] and then no `moves`\n" +
			"and no `series`; otherwise `moves` [{id, from, to}] holds every dated row\n" +
			"whose due the write would move, and `series` is the last paragraph's. A\n" +
			"refusal that names no row — a bad option, an empty --note, a board that\n" +
			"needs `furrow upgrade` — ends the preview with the write's own error\n" +
			"envelope and exit code when the write raises it first; raised once the\n" +
			"refused rows are set aside, it is one more line, `refused (the whole\n" +
			"write): <message>`, at exit 0. The verdict is as of the preview —\n" +
			"whether a bounded rule repeats or completes can change before --yes —\n" +
			"and an I/O failure while the real write lands (exit 3) is not\n" +
			"previewed.\n\n" +
			"--note \"<text>\" records the closing word in the same command: the text is\n" +
			"appended to EVERY closed task's body as a new paragraph (the note command's\n" +
			"contract — updated advances, nothing is deduped) and the envelope gains the\n" +
			"same `appended` key. Pass `-` to read the note from stdin; an empty note is\n" +
			"exit 2, never a silent plain close.\n\n" +
			"Closing a REPEATING task is what advances its series: the next occurrence\n" +
			"is written in the same all-or-nothing write and the rule handed on to\n" +
			"it, so exactly one live task carries a series and re-closing (or reopen\n" +
			"then close) mints nothing; `furrow show <closed-id>` names the occurrence\n" +
			"it was handed on to. The occurrence is born in the default lane with\n" +
			"the body and checklist copied (boxes unchecked, the body as it stood before\n" +
			"this close's --note) under a `previous: [[id]]` line, inheriting everything\n" +
			"but what the close settled (closed), what the rule computes\n" +
			"(due), this run's deps and its position — the epic included, whatever\n" +
			"state that box is in. Its due is the first occurrence after what the close\n" +
			"SETTLES: for a bare-date series the whole board-calendar day of the later\n" +
			"of now and the due, for a timed one the later of the two as instants — so\n" +
			"an on-time or early close advances one step, a snoozed one never hands the\n" +
			"same day back, and a late one jumps the lapsed cycles and says so:\n" +
			"`<closed-id>  repeat: next due <when> (<new-id>) — N occurrence(s)\n" +
			"skipped`, or `repeat: series complete` when the rule is spent. A bare-date\n" +
			"close on a later day than its due's settles that day too, so an occurrence\n" +
			"on it is neither created nor counted, and the line then ends\n" +
			"`— settled through <day>`. A close just past midnight settles the NEW day.\n" +
			"--json carries `repeat_report` {occurrence, due, lapsed, completed,\n" +
			"settled} on the envelope — `occurrence` the id it created, `lapsed` the\n" +
			"count it skipped: `settled` is set ONLY when a bare-date series settled a day\n" +
			"later than the due's day, as that day's 23:59:59 in RFC 3339 UTC, and is\n" +
			"null otherwise. The calendar is the board's [due].timezone — undeclared,\n" +
			"the zone of the machine that closes, which `furrow lint` errors on,\n" +
			"whatever the board's mode (repeat-no-timezone).\n\n" +
			"A selection's preview says which of the two a close would be, before\n" +
			"anything is written: the row is tagged `would also create the next\n" +
			"occurrence` or `would complete the series` (the answer apply --dry-run\n" +
			"gives as will_repeat / will_complete), and the JSON preview carries\n" +
			"`series` — one {id, will_repeat: true} or {id, will_complete: true} per\n" +
			"such row, in selection order, the key absent when no row has one. Only a\n" +
			"real close counts: a row already in the done lane says nothing. With any\n" +
			"refusal no row carries either tag and `series` is absent — a write that\n" +
			"will not happen makes nothing. The `move` and `set` previews answer the\n" +
			"same way when their lane is the done lane.",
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
			rs, after := newSeriesReports(), []*core.Task(nil)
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
			if err := emitMutationManyWith(cmd, a, "done", args, func() ([]*core.Task, error) {
				res, err := a.Do(app.DoneWrite(notePtr), args)
				rs.collect(res.Tasks, res.Reports)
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
	addExpectUpdatedFlag(cmd)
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
			"with every miss in details.missing; an unknown lane is exit 2 with the\n" +
			"configured lanes in candidates. --json is ALWAYS an array of\n" +
			"{before,after,changed} envelopes, one per id (a single id is a one-element\n" +
			"array); --ndjson streams one envelope per line. Entering the done lane\n" +
			"stamps `closed`; leaving it (a reopen) clears it.\n\n" +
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
			"is exit 0 with a stderr note, and it refuses to combine with ids or\n" +
			"--expect-updated (exit 2) — the full contract is spelled out in `furrow\n" +
			"done --help`.",
		Example: "  furrow move t-k3m9p in-progress\n" +
			"  furrow move t-k3m9p waiting --note \"waits for the vendor's reply (2026-12-20)\"\n" +
			"  furrow move t-k3m9p t-x7q2m backlog     # triage sweep, one write\n" +
			"  furrow move -q 'lane:inbox no:value' icebox        # preview\n" +
			"  furrow move -q 'lane:inbox no:value' icebox --yes  # one write",
		Args: func(cmd *cobra.Command, args []string) error {
			if sel.named(cmd) {
				return cobra.MinimumNArgs(1)(cmd, args) // <lane> only; extra ids get guard's message
			}
			return cobra.MinimumNArgs(2)(cmd, args)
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
			rs, after := newSeriesReports(), []*core.Task(nil)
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
			if err := emitMutationManyWith(cmd, a, "moved", ids, func() ([]*core.Task, error) {
				res, err := a.Do(app.MoveWrite(lane, notePtr), ids)
				rs.collect(res.Tasks, res.Reports)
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
	addExpectUpdatedFlag(cmd)
	return cmd
}

func newNoteCmd() *cobra.Command {
	var prepend bool
	var file string
	cmd := &cobra.Command{
		Use:   "note <id> [<text>]",
		Short: "Append (or --prepend) a paragraph to a task's or epic's body and advance its updated time",
		Long: "Append <text> as a new paragraph to bodies/<id>.md AND stamp the entity's\n" +
			"`updated` time, in one command — the in-band way to record progress, stop-points,\n" +
			"and next steps across sessions. Unlike hand-editing the file (what `furrow\n" +
			"edit` hands an agent), it keeps `updated` honest, so `furrow lint`'s\n" +
			"reconcile-gap check does not misfire on a task whose progress lives only in\n" +
			"its body. The note comes one of three ways: <text> itself, `-` as <text>\n" +
			"to read stdin, or --file <path> to read a file (then <text> is left out;\n" +
			"the two together are exit 2, and `--file -` is stdin too, as on every file\n" +
			"flag). An empty note is exit 2 whichever way it came.\n\n" +
			"--prepend places the paragraph FIRST instead: right after the body's `# title`\n" +
			"line when it has one (an occurrence's `previous: [[id]]` back-link stays above\n" +
			"it), else at the very top — for the \"latest decision at the top\" habit on a\n" +
			"long record, without replacing the whole body through `edit --body`. The\n" +
			"rest of the body is kept byte-for-byte; `--json` then carries `prepended`\n" +
			"instead of `appended`.\n\n" +
			"<id> may name a TASK or an EPIC — the two share the bodies/ directory, so a\n" +
			"box's progress record is the same operation on the same file, and only the\n" +
			"shard that stamps `updated` differs. MEMBERSHIP routes it, not the id's\n" +
			"prefix: a ref naming a real task is always the task, else a ref the epic\n" +
			"store resolves (exact id, unique id prefix, unique title substring — every\n" +
			"other epic reference's contract) is that box. A ref that resolves to neither\n" +
			"fails on the side its prefix suggests: an unknown `e-` id is exit 2 with\n" +
			"candidates, an unknown task id exit 1.",
		Example: "  furrow note t-k3m9p \"検証完了。次: アダプタ選定。\"\n" +
			"  furrow note e-k3m9p \"方針: v7 の pinned に寄せる。\"\n" +
			"  git log -1 --format=%B | furrow note t-k3m9p -\n" +
			"  furrow note t-k3m9p --file notes.md\n" +
			"  furrow note t-k3m9p --prepend \"2026-10-13 判断: B 案で進める（詳細は末尾）\"",
		Args: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("file") {
				if len(args) == 1 {
					return core.Validationf("", "note needs the text: `furrow note <id> <text>`, `-` for stdin, or --file <path>")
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
			var text string
			var terr error
			switch {
			case cmd.Flags().Changed("file") && file == "-":
				// `-` is stdin on every file flag (--body-file, --text-file).
				text, terr = readTextArg(cmd, "-")
			case cmd.Flags().Changed("file"):
				text, terr = readFileArg("--file", file)
			default:
				text, terr = readTextArg(cmd, args[1])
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
			// the paragraph went.
			key := "appended"
			if prepend {
				key = "prepended"
			}
			effect := map[string]any{key: strings.TrimRight(text, "\n")}
			epic, rerr := a.RefTargetsEpic(args[0])
			if rerr != nil {
				return rerr
			}
			if epic {
				// The stale-read guard covers the box side of note's dual contract
				// too: an epic's progress record races between sessions exactly
				// like a task's, and both entities carry `updated`.
				expected, guard, gerr := expectUpdatedArg(cmd, args[0])
				if gerr != nil {
					return gerr
				}
				write := a.EpicNote
				if prepend {
					write = a.EpicPrependNote
				}
				before, after, nerr := write(args[0], text)
				if nerr != nil {
					return nerr
				}
				if guard && before != nil {
					effect = mergeExtra(effect, staleReadExtra(before.ID, &before.Updated, expected))
				}
				printEpicMutation(a, "noted", before, after, effect)
				return nil
			}
			write := a.AddNote
			if prepend {
				write = a.PrependNote
			}
			return emitMutationWith(cmd, a, "noted", args[0],
				func() (*core.Task, error) { return write(args[0], text) },
				func(after *core.Task) map[string]any { return effect })
		},
	}
	cmd.Flags().BoolVar(&prepend, "prepend", false, "put the paragraph first (right after the # title line, else at the top) instead of last")
	cmd.Flags().StringVar(&file, "file", "", "read the note from this file instead of <text> ('-' reads stdin)")
	addExpectUpdatedFlag(cmd)
	return cmd
}

// respaceExtra reports a relative move's lane respace: a stderr note plus the
// envelope's `renumbered` key. Nil when nothing else moved — the key must not
// appear on a plain midpoint insert.
func respaceExtra(changes []core.PriorityChange, lane string) map[string]any {
	if len(changes) == 0 {
		return nil
	}
	fmt.Fprintf(errOut, "note: gap exhausted — respaced %d other task(s) in lane %q\n", len(changes), lane)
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
		Short: "Toggle, add, remove, or reword a checklist item",
		Long: "Edit a task's checklist. With no mode flag, mark the item at the given\n" +
			"zero-based index done — an idempotent set, not a toggle (--off unchecks).\n" +
			"The index is the number `show` prints beside each row; an index is a\n" +
			"position in the CURRENT list, so after --rm every item below it moves up by\n" +
			"one — remove from the highest index down. --add appends one or more items\n" +
			"(repeatable, text verbatim). --rm deletes the item at the index. --reword\n" +
			"replaces the text of the item at the index (keeping its done state). The\n" +
			"mode flags are mutually exclusive; an out-of-range index is exit 2.",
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
			// An explicitly-passed empty value is a validation error, NEVER a silent
			// mode switch: dropping a blank --add (the old behavior) let
			// `check <id> <idx> --add ""` fall through to the toggle path and mark
			// item <idx> done at exit 0 — a value silently switching the command's
			// mode. Same rule as `done --note ""` (exit 2, never a silent plain close).
			if cmd.Flags().Changed("add") {
				for _, s := range adds {
					if strings.TrimSpace(s) == "" {
						return core.Validationf(args[0], "--add needs non-empty text (an empty value is exit 2, never a mode switch)")
					}
				}
			}
			if cmd.Flags().Changed("reword") && strings.TrimSpace(reword) == "" {
				return core.Validationf(args[0], "--reword needs non-empty text")
			}

			// index parses the required zero-based item index for the modes that
			// target an existing item (toggle / --off / --rm / --reword).
			index := func() (int, error) {
				if len(args) != 2 {
					return 0, core.Validationf(args[0], "provide a checklist item index")
				}
				return atoiArg("item-index", args[1])
			}
			verb := "checked"
			var mutate func() (*core.Task, error)
			switch {
			case len(adds) > 0:
				// --add appends; an index beside it was dropped in silence
				// (`check <id> 5 --add x` appended and said nothing about the 5).
				if len(args) == 2 {
					return core.Validationf(args[0], "--add appends a new item and takes no index (an index selects an existing item: toggle, --off, --rm, --reword) — drop the %q", args[1])
				}
				verb = "checklist+"
				mutate = func() (*core.Task, error) { return a.AddChecks(args[0], adds) }
			case rm:
				verb = "checklist-"
				mutate = func() (*core.Task, error) {
					i, err := index()
					if err != nil {
						return nil, err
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
					return a.RewordCheck(args[0], i, reword)
				}
			default:
				mutate = func() (*core.Task, error) {
					i, err := index()
					if err != nil {
						return nil, err
					}
					return a.Check(args[0], i, !off)
				}
			}
			return emitMutation(cmd, a, verb, args[0], mutate)
		},
	}
	cmd.Flags().StringArrayVar(&adds, "add", nil, "append a checklist item with this text (repeatable)")
	cmd.Flags().BoolVar(&off, "off", false, "uncheck instead of check")
	cmd.Flags().BoolVar(&rm, "rm", false, "delete the checklist item at the index")
	cmd.Flags().StringVar(&reword, "reword", "", "replace the text of the item at the index")
	cmd.MarkFlagsMutuallyExclusive("add", "rm", "reword", "off")
	addExpectUpdatedFlag(cmd)
	return cmd
}

// emptyFlagErr names a flag that WAS passed but carried nothing pflag kept — a
// bare `--add ""` on a StringSlice, or `--before ""`. Without it the command
// falls through to its "provide at least one …" guard and tells the caller to
// pass a flag they just passed, which reads as a bug in furrow rather than in
// the invocation. The exit code was already 2; this only stops the message
// from being wrong. (A NON-empty blank like `--add " "` is caught deeper, in
// the app's requireNonBlank, which is where the whole rule lives.)
func emptyFlagErr(cmd *cobra.Command, id string, names ...string) error {
	remedies := make([]flagRemedy, 0, len(names))
	for _, name := range names {
		remedies = append(remedies, flagRemedy{name, "pass a real one or drop the flag"})
	}
	return emptyFlagRemedyErr(cmd, id, remedies...)
}

// flagRemedy pairs a flag with what an empty value should have been instead —
// the half of the refusal that differs per flag (`--clear-due` is the clear,
// `+7d` is an offset), where emptyFlagErr's generic remedy would misdirect.
type flagRemedy struct {
	name, remedy string
}

// emptyFlagRemedyErr is emptyFlagErr with a remedy per flag, checked in the
// order given so the first offending flag is the one named. Empty is "passed
// with nothing in it": no members for a slice flag, only whitespace otherwise.
func emptyFlagRemedyErr(cmd *cobra.Command, id string, remedies ...flagRemedy) error {
	for _, r := range remedies {
		f := cmd.Flags().Lookup(r.name)
		if f == nil || !f.Changed {
			continue
		}
		empty := false
		switch v := f.Value.(type) {
		case interface{ GetSlice() []string }:
			empty = len(v.GetSlice()) == 0
		default:
			empty = strings.TrimSpace(f.Value.String()) == ""
		}
		if empty {
			return core.Validationf(id, "--%s was given an empty value; %s", r.name, r.remedy)
		}
	}
	return nil
}

// seriesReports carries the per-task repeat facts a write produced — the
// reports a close made, and the notes the write owes about a series it touched
// — from the mutate closure out to where they render: each task's JSON
// envelope (annotate), the human summary (print) and the stderr notes
// (noteWarned).
type seriesReports struct {
	byID  map[string]*app.RepeatReport
	warns map[string][]string
}

func newSeriesReports() *seriesReports {
	return &seriesReports{byID: map[string]*app.RepeatReport{}, warns: map[string][]string{}}
}

// warn records what this write did to a series that was almost certainly not
// asked for — a rule it bound that skips a month or stands off its own anchor,
// a due it moved to where the series never lands or past occurrences that are
// then never created — keyed by the RETURNED task's id, as befores (the tasks
// as they stood before the write; nil when not read) is. Call it after
// collect. WHICH writes owe a note is the app's to say
// (SetRepeatWarnings reads the edit): re-printing one on every unrelated edit
// of a repeating task taught the reader to ignore it.
func (s *seriesReports) warn(a *app.App, tasks []*core.Task, o app.SetOpts, befores map[string]*core.Task) {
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
		var was *time.Time
		if b := befores[t.ID]; b != nil {
			was = b.Due
		}
		if ws := a.SetRepeatWarnings(subject, o, was); len(ws) > 0 {
			s.warns[t.ID] = ws
		}
	}
}

// noteWarned says each task's series notes on stderr, once per distinct note.
func (s *seriesReports) noteWarned(tasks []*core.Task) {
	lists := make([][]string, 0, len(tasks))
	for _, t := range tasks {
		lists = append(lists, s.warns[t.ID])
	}
	noteOnce(lists...)
}

// collect zips the reports onto the tasks the write returned. app returns them
// positionally, so a length mismatch means a contract change, not a data
// condition — it is simply ignored rather than guessed at.
func (s *seriesReports) collect(tasks []*core.Task, reps []*app.RepeatReport) {
	if len(tasks) != len(reps) {
		return
	}
	for i, t := range tasks {
		if reps[i] != nil {
			s.byID[t.ID] = reps[i]
		}
	}
}

func (s *seriesReports) annotate(t *core.Task) map[string]any {
	var m map[string]any
	if r := s.byID[t.ID]; r != nil {
		m = mergeExtra(m, map[string]any{"repeat_report": r})
	}
	if ws := s.warns[t.ID]; len(ws) > 0 {
		m = mergeExtra(m, map[string]any{"repeat_warnings": ws})
	}
	return m
}

// print writes one line per advanced series, after the mutation summary. Each
// line is prefixed with the CLOSED task's id, in apply's `%s  %s` shape: a
// batch prints one verb line per task but only as many receipts as there were
// series, so position maps a receipt to the wrong task in any mixed batch, and
// two spent series render byte-identical lines. The prefix is unconditional —
// the same rule the batch envelopes follow, that the runtime argv length must
// not fork the output shape. The JSON path already carries the same facts on
// each envelope.
func (s *seriesReports) print(a *app.App, tasks []*core.Task) {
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
}

// seriesLine is the one human line a close's series report renders — shared
// with `apply`, so the two closes that mint an occurrence say the same thing.
// A spent series still names what lapsed: a late close is exactly what runs a
// bounded one out. The settled day closes the line exactly when the report
// carries one (RepeatReport.Settled has the rule), as a date in the board's
// calendar: the day it stands for, where the instant read in the viewer's zone
// can print the next one.
func seriesLine(a *app.App, r *app.RepeatReport) string {
	line := "repeat: series complete — no further occurrences"
	if !r.Completed {
		line = fmt.Sprintf("repeat: next due %s (%s)", calendarTime(a, *r.Due), *r.Created)
	}
	if r.Skipped > 0 {
		line += fmt.Sprintf(" — %d occurrence(s) skipped", r.Skipped)
	}
	if r.Settled != nil {
		line += " — settled through " + r.Settled.In(a.Calendar()).Format("2006-01-02")
	}
	return line
}
