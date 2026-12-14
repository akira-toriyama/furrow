package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/spf13/cobra"
)

// Write-side selection. set/done/move can target tasks by the SAME filters the
// reads use — the -q typed query, the -l tag filter, the -r repo scope —
// instead of enumerating ids, so a bulk triage no longer needs
// `ls -q … --json | jq -r '.[].id' | xargs furrow …` (which ARG_MAX can split
// into partial applies, breaking the batch mutators' all-or-nothing contract).
// The predicate is the read side's own (scopedQuery + app.List): no new
// grammar, and `furrow ls --all <same flags>` previews exactly what a write
// would touch, board scope included (--all-repos lifts it, as everywhere). The
// --all is because a selection has no open-only default: that is `ls`'s own.
//
// The contract, shared by all three commands:
//   - a selection and an id list are DIFFERENT ways of naming the targets, so
//     they refuse to combine (ids enumerate; filters describe);
//   - a selection previews unless --yes (archive/tidy's destructive-op guard:
//     the whole point of a filter is that you did not count the matches);
//     --yes without a selection is refused, never silently ignored;
//   - matching NOTHING is exit 0 (the read side's "an empty listing is a valid
//     result"), disclosed with one stderr note;
//   - --expect-updated is refused beside a selection (one stamp = one read of
//     ONE task, and a selection is however many the filters matched).
type writeSelector struct {
	filterFlags
	query []string
	yes   bool
}

// addSelectorFlags registers the selection flags on a write command. The -q
// registrar is the read side's (addQueryFlag) and -l/-r go through the shared
// filter registrar, so the help text and grammar pointer can never fork from
// ls/next's — the usage lines are overridden because here the flags SELECT
// the targets of a write rather than filter a listing.
func addSelectorFlags(cmd *cobra.Command, s *writeSelector) {
	addQueryFlag(cmd, &s.query)
	addFilterFlags(cmd, &s.filterFlags,
		wantUsage("label", "select by label instead of ids (OR; comma-separated or repeated -l); ANDs with -q/-r and the board scope"),
		wantUsage("repo", "select within this repo instead of the board scope (owner/repo or a unique short name)"))
	addYesFlag(cmd, &s.yes)
}

// addYesFlag is the ONE registrar of --yes, and its one wording: every
// destructive or selecting command previews without it (ten registrations
// carried six wordings of that).
func addYesFlag(cmd *cobra.Command, p *bool) {
	cmd.Flags().BoolVar(p, "yes", false, "apply the previewed write (without --yes the command only previews and writes nothing)")
}

// active reports whether the caller selected by filter — any of -q/-l/-r or
// --all-repos was passed (an explicitly-empty value still counts: `-q ""`
// deliberately matches the whole scope, as --all-repos alone matches the whole
// board, and the preview guard is what makes that survivable).
func (s *writeSelector) active(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("query") || cmd.Flags().Changed("label") || repoFlagGiven(cmd)
}

// args is the positional rule the id-list selector commands share: a
// selection (or a --yes, whose clash with ids guard words itself) takes any
// argv, an id list needs at least one id. `move` binds its own, since its first
// positional is the lane.
func (s *writeSelector) args(cmd *cobra.Command, args []string) error {
	if s.active(cmd) || cmd.Flags().Changed("yes") {
		return cobra.ArbitraryArgs(cmd, args) // the id/selector clash gets its own message in guard
	}
	return cobra.MinimumNArgs(1)(cmd, args)
}

// guard enforces the parts of the contract every command shares, before any
// resolution: no ids beside a selection, no --expect-updated beside one, and
// no --yes without one.
func (s *writeSelector) guard(cmd *cobra.Command, ids []string) error {
	if !s.active(cmd) {
		if s.yes {
			return core.Validationf("", "--yes confirms a -q/-l/-r selection; explicit ids apply directly, with no preview to confirm — drop --yes")
		}
		return nil
	}
	if len(ids) > 0 {
		return core.Validationf("", "ids and -q/-l/-r name the targets two different ways — enumerate ids OR select by filter, not both")
	}
	if cmd.Flags().Changed(expectUpdatedFlag) {
		return core.Validationf("", "--expect-updated describes one read of one task; it cannot ride a -q/-l/-r selection")
	}
	return nil
}

// resolve runs the selection through the read path: the board scope and -r/-l
// resolve exactly as in ls (scopedQuery), -q compiles through the same typed
// grammar, and the read-side honesty hooks fire too — a -l that matched
// nothing but names a repo exits 2 with candidates, and a scope that hides
// drafts says so on stderr. Returns the matched tasks in canonical order.
func (s *writeSelector) resolve(cmd *cobra.Command, a *app.App) ([]core.Task, error) {
	o, err := scopedQuery(cmd, a, joinOrFilter(s.label), s.repoValue(), "")
	if err != nil {
		return nil, err
	}
	o.Query = joinQuery(s.query)
	tasks, err := a.List(o)
	if err != nil {
		return nil, err
	}
	if err := labelDidYouMean(cmd, a, o, len(tasks)); err != nil {
		return nil, err
	}
	hintHiddenDrafts(o, a.List, "--all-repos lifts the board scope")
	return tasks, nil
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
// says what the result holds: a row whose due the write moves (`moves`, the
// arrow) and what each close does to its series (`series`, the sentence).
func emitWritePreview(a *app.App, action string, tasks []core.Task, pv *app.WritePreview) {
	if tasks == nil {
		tasks = []core.Task{} // array shape, never null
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
		obj := map[string]any{"dry_run": true, "tasks": tasks}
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
			dueTag(a, &t), extra, repeatTag(&t)))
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

// previewOutcome reads an accepted preview's result against the selection:
// the human tag per row (the due it would land on, then the series sentence),
// `moves` (a row whose due the write changes, both sides dated) and `series`
// (each close of a repeating row, in selection order). Empty for a refused or
// absent preview.
func previewOutcome(a *app.App, tasks []core.Task, pv *app.WritePreview) (map[string]string, []map[string]string, []app.SeriesPreview) {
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
	var moves []map[string]string
	for i := range tasks {
		t := &tasks[i]
		var parts []string
		if rt := after[t.ID]; rt != nil && t.Due != nil && rt.Due != nil && !t.Due.Equal(*rt.Due) {
			moves = append(moves, map[string]string{"id": t.ID, "from": t.Due.UTC().Format(time.RFC3339), "to": rt.Due.UTC().Format(time.RFC3339)})
			parts = append(parts, "→ "+rt.Due.In(a.Calendar()).Format("2006-01-02 15:04"))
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
