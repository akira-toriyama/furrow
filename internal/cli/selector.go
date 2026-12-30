package cli

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// Write-side selection. set/done/move name their targets one of two ways: an
// id list, or a -q typed query — the read side's own grammar — instead of
// `ls -q … --json | jq -r '.[].id' | xargs furrow …` (which ARG_MAX can split
// into partial applies, breaking the batch mutators' all-or-nothing contract).
// The predicate is the read side's own (scopedQuery + app.List): no new
// grammar, and `furrow ls --all -q <same query>` previews exactly what a write
// would touch, board scope included (--all-repos lifts it, as everywhere). The
// --all is because a selection has no open-only default: that is `ls`'s own.
//
// -q is the ONE selecting flag (t-d5pq). The reads' -l and -r list what
// `-q label:` and `-q repo:` do (one difference: a `*` in a -q label value is
// a wildcard), and on a write they read as the field they name: `add -l bug` attaches the label, so `set -l bug` selecting by it was
// the same letter meaning the opposite. A write's field flags now all write.
//
// The contract, shared by all three commands:
//   - a selection and an id list are DIFFERENT ways of naming the targets, so
//     they refuse to combine (ids enumerate; a query describes);
//   - a selection previews unless --yes (archive/tidy's destructive-op guard:
//     the whole point of a query is that you did not count the matches);
//     --yes without a selection is refused, never silently ignored, and so is
//     --yes=false beside ids: it reads as "write nothing", and an id list has
//     no preview, so it wrote (t-8xf3);
//   - --all-repos widens a selection and nothing else: beside ids, or alone,
//     it is refused (an id names its task wherever it lives);
//   - matching NOTHING is exit 0 (the read side's "an empty listing is a valid
//     result"), disclosed with one stderr note.
type writeSelector struct {
	query []string
	yes   bool
}

// selectionHelp is the paragraph on -q that each command taking a selection
// carries in its Long, in one wording.
const selectionHelp = "A selection: -q '<query>' names the tasks instead of ids. It takes what\n" +
	"`furrow ls --all -q '<query>'` lists, closed tasks too, under the board scope,\n" +
	"which --all-repos lifts. Without --yes it is a preview: the write runs where\n" +
	"nothing lands, and each row that --yes would refuse is tagged `refused`, with\n" +
	"the reason below. One refused row refuses the whole write. A selection that\n" +
	"matches nothing is exit 0. In JSON a preview is one object, {dry_run: true,\n" +
	"tasks} and more."

// addSelectorFlags registers the selection flags on a write command. The usage
// of -q names no part of the grammar, only the help that holds it, as the
// reads' own does (addQueryFlag).
func addSelectorFlags(cmd *cobra.Command, s *writeSelector) {
	cmd.Flags().StringArrayVarP(&s.query, "query", "q", nil,
		"select the tasks with a typed query instead of ids, e.g. 'label:bug lane:inbox' (repeated -q ANDs the queries; the grammar: furrow ls --help)")
	// Worded for a write: here the flag widens a selection, and alone it
	// names no target (guard).
	addAllReposFlag(cmd, "widen a -q selection from the board's repo scope to the whole board (needs -q)")
	addYesFlag(cmd, &s.yes)
	hintSelectorFlags(cmd)
}

// hintSelectorFlags answers the reads' -l and -r typed on a write. They are
// unknown flags here, and the usage error alone leaves two guesses: the
// caller meant to SELECT by the field (the reads' meaning) or to WRITE it
// (`add`'s). The refusal names both spellings the command has. A -r beside an id
// selects nothing: it is the scope that an id does not need, as on `show`
// (repoOnIDErr), or on `set` the repo to write.
func hintSelectorFlags(cmd *cobra.Command) {
	writes := cmd.Name() == "set"
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		msg := err.Error()
		// cobra's two wordings; the long one is matched whole, so a --labels
		// or a --reporter is not taken for the flag the reads carry, nor is a
		// -lane, a --lane with one dash.
		named := func(short, long string) bool {
			return strings.HasPrefix(msg, "unknown shorthand flag: '"+short+"' in ") && !strings.Contains(msg, "in -lane") || msg == "unknown flag: --"+long
		}
		switch {
		case named("l", "label"):
			if writes {
				return core.Validationf("", "%s — `set` has no -l: add a label with --add-label <label> (remove: --rm-label), or select tasks by label with -q 'label:<label>'", msg)
			}
			return core.Validationf("", "%s — `%s` has no -l: select tasks by label with -q 'label:<label>'", msg, c.Name())
		case named("r", "repo"):
			if said := repoBesideIDs(c, msg); said != nil {
				return said
			}
			if writes {
				return core.Validationf("", "%s — `set` has no -r: attach a repo with --add-repo <repo> (detach: --rm-repo), or select another repo's tasks with --all-repos -q 'repo:<repo>'", msg)
			}
			return core.Validationf("", "%s — `%s` has no -r: select another repo's tasks with --all-repos -q 'repo:<repo>'", msg, c.Name())
		}
		return err
	})
}

// repoBesideIDs answers the -r of a done, move or set that names its tasks by
// id, with the line to type; a `set` may have meant to write the repo instead.
// nil when the line names no id.
func repoBesideIDs(c *cobra.Command, msg string) error {
	_, query := lineWithout("query", "q", false)
	rest := lineWithoutRepo(c)
	args := len(typedArgs(c, rest))
	if c.Name() == "move" {
		args-- // the lane
	}
	if query != "" || args < 1 {
		return nil
	}
	drop, attach := dropRepoFlag+": `"+furrowLine(rest)+"`", "attach a repo with --add-repo <repo> (detach: --rm-repo)"
	said := core.Validationf("", "%s — `%s` has no -r: %s", msg, c.Name(), drop)
	said.Candidates = []string{furrowLine(rest)}
	if c.Name() != "set" {
		return said
	}
	for i := range ownWords(c, rest) {
		if w := rest[i]; strings.HasPrefix(w, "-") && w != "--json" && w != "--ndjson" {
			said.Msg += ", or " + attach
			return said
		}
	}
	// Without the flag this one would edit nothing.
	return core.Validationf("", "%s — `set` has no -r: %s; an id needs no repo scope", msg, attach)
}

// addYesFlag is the ONE registrar of --yes, and its one wording: every
// destructive or selecting command previews without it (ten registrations
// carried six wordings of that).
func addYesFlag(cmd *cobra.Command, p *bool) {
	cmd.Flags().BoolVar(p, "yes", false, "apply the previewed write (without --yes the command only previews and writes nothing)")
}

// active reports whether the caller selected with -q.
func (s *writeSelector) active(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("query")
}

// args is the positional rule the id-list selector commands share: a
// selection (or a --yes or --all-repos, whose clash with ids guard words
// itself) takes any argv, an id list needs at least one id. `move` binds its
// own, since its first positional is the lane.
func (s *writeSelector) args(cmd *cobra.Command, args []string) error {
	if s.named(cmd) {
		return cobra.ArbitraryArgs(cmd, args) // the id/selector clash gets its own message in guard
	}
	if len(args) == 0 {
		return s.noTask(cmd)
	}
	return nil
}

// noTask refuses a call that names no task. cobra's count ("requires at least
// 1 arg(s)") would sit beside a usage line whose ids are optional — they are,
// beside -q — so the sentence names the two ways to say which tasks.
func (s *writeSelector) noTask(cmd *cobra.Command) error {
	return core.Validationf("", "`%s` names no task: pass ids, or select with -q '<query>' (a preview until --yes) — usage: `%s`", cmd.Name(), cmd.UseLine())
}

// named reports whether any selection flag is on — the selection itself (-q) or
// one of the two that only mean something beside it. `--yes=false` is off: read
// as given, it let `done --yes=false` past the check on the ids with none, and
// the write of no task exited 0 in silence (t-yp8r).
func (s *writeSelector) named(cmd *cobra.Command) bool {
	return s.active(cmd) || s.yes || allRepos(cmd)
}

// guard enforces the parts of the contract every command shares, before any
// resolution: no ids beside a selection, and no --yes or --all-repos without
// one.
func (s *writeSelector) guard(cmd *cobra.Command, ids []string) error {
	if !s.active(cmd) {
		if allRepos(cmd) {
			if len(ids) > 0 {
				return core.Validationf("", "--all-repos widens a -q selection; an id names its task wherever it lives — drop --all-repos")
			}
			return core.Validationf("", "--all-repos widens a -q selection and selects nothing alone — add -q '<query>' (every task: -q '"+everyTaskQuery+"')")
		}
		if s.yes {
			if len(ids) == 0 {
				// No ids either: the call names no task, --yes or not. "explicit
				// ids apply directly" answered ids that were never given.
				return s.noTask(cmd)
			}
			return core.Validationf("", "--yes confirms a -q selection; explicit ids apply directly, with no preview to confirm — drop --yes")
		}
		if cmd.Flags().Changed("yes") {
			return core.Validationf("", "--yes=false asks for a preview, and explicit ids have none: they apply directly — drop --yes to write, or select the task with -q 'id:<id>' to preview")
		}
		return nil
	}
	if len(ids) > 0 {
		return core.Validationf("", "ids and -q name the targets two different ways — enumerate ids OR select with -q, not both")
	}
	return nil
}

// selectIn runs the selection through the read path: the board scope resolves
// exactly as in ls (scopedQueryIn), -q compiles through the same typed grammar,
// and the read-side honesty hooks fire too — a scope that hides drafts, or
// tasks of other repos the query matches, says so on stderr. Returns the
// matched tasks in canonical order.
//
// run is the command's one read of the board: the rows, what the notes count
// and the write itself (app.Selection) all come from it.
func (s *writeSelector) selectIn(cmd *cobra.Command, a *app.App, run *app.ReadRun) (*app.Selection, error) {
	o, err := scopedQueryIn(cmd, a, run, "", "", "")
	if err != nil {
		return nil, err
	}
	if o.Query, err = app.JoinQueries(s.query); err != nil {
		return nil, err
	}
	chosen, err := run.Select(o)
	if err != nil {
		return nil, err
	}
	hintUnmatchedIDs(run, o)
	hintHiddenDrafts(o, run.List, "--all-repos lifts the board scope")
	hintOutsideScope(o, run.List)
	return chosen, nil
}

// resolve is selectIn for a command that takes the rows alone.
func (s *writeSelector) resolve(cmd *cobra.Command, a *app.App) ([]core.Task, error) {
	chosen, err := s.selectIn(cmd, a, a.NewReadRun())
	if err != nil {
		return nil, err
	}
	return chosen.Tasks, nil
}

// hintOutsideScope counts on stderr the tasks of OTHER repos a scoped
// selection's query matches and the scope left out — `ls`'s own note
// (hintLsHidden), for the same reason: `done -q repo:<another>` under the
// board scope selects nothing, and -q is the one spelling a write has of
// "that repo's tasks" (t-d5pq), so a zero the scope made must not read as
// "no such task". Drafts keep their own note. A failed count prints nothing.
func hintOutsideScope(o app.QueryOpts, list func(app.QueryOpts) ([]core.Task, error)) {
	if o.ScopeRepo == "" {
		return
	}
	w := o
	w.ScopeRepo, w.Limit = "", 0
	whole, err := list(w)
	if err != nil {
		return
	}
	outside := 0
	for i := range whole {
		if r := whole[i].Repos; len(r) > 0 && !core.HasRepo(r, o.ScopeRepo) {
			outside++
		}
	}
	if outside > 0 {
		fmt.Fprintf(errOut, "note: %d task(s) outside %s not selected — --all-repos lifts the board scope\n", outside, o.ScopeRepo)
	}
}

// taskIDs projects the matched tasks to the id list the batch mutators take.
func taskIDs(tasks []core.Task) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}

// The two answers a preview gives about a series: `apply --dry-run`'s
// will_repeat / will_complete, worded for a row tag.
const (
	tagWillRepeat   = "would also create the next occurrence"
	tagWillComplete = "would complete the series"
)

// emitWritePreview renders a selection's would-be write from the write itself
// (app.PreviewWrite ran it on a fork) — archive's preview contract: JSON/NDJSON
// emit an OBJECT {dry_run: true, tasks}, distinguishable by dry_run from the
// apply's envelope array, and human mode lists the matches. action is the
// whole verb phrase ("close", "move to ready", "set"); pv nil is an empty
// selection, which ran nothing.
//
// A refused write promises nothing: the count line says 0, each refusal is
// the write's own message with the rows it names, and the JSON object carries
// `refused` and `refusals` instead of `moves` and `series`. An accepted one
// says what the result holds: a row whose start or due the write moves
// (`moves`, the arrow) and what each close does to its series (`series`, the
// sentence).
func emitWritePreview(a *app.App, action string, tasks []core.Task, pv *app.WritePreview) {
	if len(tasks) > 0 {
		notePreviewStdin(a)
	}
	var refusals []app.Refusal
	if pv != nil {
		refusals = pv.Refusals
	}
	refused := map[string]bool{}
	for _, r := range refusals {
		for _, id := range r.IDs {
			refused[id] = true
		}
	}
	var refusedIDs []string
	for _, t := range tasks {
		if refused[t.ID] {
			refusedIDs = append(refusedIDs, t.ID)
		}
	}
	tags, moves, series := previewOutcome(a, tasks, pv)
	if jsonMode() {
		obj := map[string]any{"dry_run": true, "tasks": taskRows(tasks)}
		if len(refusals) > 0 {
			obj["refused"] = append([]string{}, refusedIDs...)
			rs := make([]map[string]any, 0, len(refusals))
			for _, r := range refusals {
				rs = append(rs, map[string]any{"ids": append([]string{}, r.IDs...), "kind": r.Err.Kind, "message": r.Err.Msg})
			}
			obj["refusals"] = rs
		} else {
			if len(moves) > 0 {
				obj["moves"] = moves
			}
			if len(series) > 0 {
				obj["series"] = series
			}
		}
		emitObject(obj)
		return
	}
	if len(refusals) > 0 {
		fmt.Fprintf(out, "would %s 0 of %d task(s): %d refused, and the write is all-or-nothing\n", action, len(tasks), len(refusedIDs))
	} else {
		fmt.Fprintf(out, "would %s %d task(s)\n", action, len(tasks))
	}
	for _, t := range tasks {
		// The shared row tags, because this row IS a task rendered as a task —
		// and it is the row a close is launched from, which is the case
		// repeatTag exists for. Untagged, the gate on a write that MINTS tasks
		// showed a repeating match and a one-off match as the same line.
		extra := tags[t.ID]
		if len(refusals) > 0 {
			extra = ""
			if refused[t.ID] {
				extra = "refused"
			}
		}
		fmt.Fprintf(out, "  %s\n", withTags(
			fmt.Sprintf("%s  [%s] %s", t.ID, t.Lane, t.Title),
			startTag(a, &t), dueTag(a, &t), extra, repeatTag(&t)))
	}
	switch {
	case len(refusals) > 0:
		for _, r := range refusals {
			who := "(the whole write)"
			if len(r.IDs) > 0 {
				who = strings.Join(r.IDs, ", ")
			}
			fmt.Fprintf(out, "refused %s: %s\n", who, r.Err.Msg)
		}
		fmt.Fprintln(out, "narrow the selection to the rows not refused — --yes would exit 2")
	case len(tasks) > 0:
		fmt.Fprintln(out, "re-run with --yes to apply")
	}
}

// notePreviewStdin keeps what a preview read on stdin (a `--note -`) and says
// where, on stderr: the run with --yes needs the text again, and a pipe or a
// heredoc is gone once read. The preview used to exit 0 with the note spent
// (t-tfs0's review).
func notePreviewStdin(a *app.App) {
	if len(bytes.TrimSpace(stdinRead)) == 0 {
		return
	}
	path, err := a.KeepStdin(stdinRead)
	if err != nil {
		stderrNote(fmt.Sprintf("what this preview read on stdin could not be kept (%v) — pass it again to the run with --yes", err))
		return
	}
	stderrNote(fmt.Sprintf("what this preview read on stdin is kept — pass it to the run with --yes: `< %s`", core.ShellQuote(path)))
}

// previewOutcome reads an accepted preview's result against the selection:
// the human tag per row (each date it would land on, then the series sentence),
// `moves` (a row the write moves a date of, app.MoveOf) and `series` (each close
// of a repeating row, in selection order). Empty for a refused or absent
// preview.
func previewOutcome(a *app.App, tasks []core.Task, pv *app.WritePreview) (map[string]string, []app.TaskMove, []app.SeriesPreview) {
	tags := map[string]string{}
	if pv == nil || pv.Result == nil {
		return tags, nil, nil
	}
	after := map[string]*core.Task{}
	said := map[string]string{}
	var series []app.SeriesPreview
	for i, t := range pv.Result.Tasks {
		after[t.ID] = t
		if i >= len(pv.Result.Reports) || pv.Result.Reports[i] == nil {
			continue
		}
		switch r := pv.Result.Reports[i]; {
		case r.Created != nil:
			series = append(series, app.SeriesPreview{ID: t.ID, WillRepeat: true})
			said[t.ID] = tagWillRepeat
		case r.Completed:
			series = append(series, app.SeriesPreview{ID: t.ID, WillComplete: true})
			said[t.ID] = tagWillComplete
		}
	}
	var moves []app.TaskMove
	for i := range tasks {
		t := &tasks[i]
		var parts []string
		if rt := after[t.ID]; rt != nil {
			if m := app.MoveOf(t, rt); m != nil {
				moves = append(moves, *m)
				if m.StartMove != nil {
					parts = append(parts, "start → "+calendarMinute(a, m.StartMove.To))
				}
				if m.DueMove != nil {
					parts = append(parts, "due → "+calendarMinute(a, m.DueMove.To))
				}
			}
		}
		if s := said[t.ID]; s != "" {
			parts = append(parts, s)
		}
		tags[t.ID] = strings.Join(parts, "  ")
	}
	return tags, moves, series
}

// emitEmptySelection reports an applied selection that matched nothing: exit 0
// with the read side's empty shape (--json prints [], --ndjson nothing) and
// one stderr note — never a silent no-op, never an error.
func emitEmptySelection() {
	fmt.Fprintln(errOut, "note: the selection matched 0 task(s) — nothing to do")
	if jsonMode() && !flagNDJSON {
		printJSON([]any{})
	}
}

// emitSelectionPreview previews w over a resolved selection: an empty one
// runs nothing, any other runs the write on a fork (app.PreviewWrite). An
// error that names no row is the write's own, returned as it would be by
// --yes.
func emitSelectionPreview(a *app.App, action string, tasks []core.Task, w app.Write) error {
	var pv *app.WritePreview
	if len(tasks) > 0 {
		var err error
		if pv, err = a.PreviewWrite(w, taskIDs(tasks)); err != nil {
			return err
		}
	}
	emitWritePreview(a, action, tasks, pv)
	return nil
}
