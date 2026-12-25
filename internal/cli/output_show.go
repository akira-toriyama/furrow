// `show`: one task with its body, the detail block, and the backlinks that
// ride with it. An epic id given to `show` renders through the epic views
// (output_epic.go) — this file decides which, not how.

package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// showFacts are the derived facts every `show` JSON shape carries beside the
// stored ones: the same two keys, computed by the same app helper (factsFor),
// that `ls`, `next`, `--tree` and `brief` have always put on a task row.
//
// The precedent this follows is t-pqme's, read in the other direction. There the
// rule was "machine readers were already served — every --json row carries
// repeat/repeat_anchor — so this is a human-output defect and no JSON contract
// moves". Here they were NOT served: `show --json` named a task's deps as bare
// ids and nothing else, so the one read that gives a WHOLE task was the only one
// from which "can this move?" could not be answered (t-3acv). The human block
// now prints each dep's lane; leaving JSON behind would recreate the divergence
// t-pqme is remembered for.
//
// Deliberately NOT a resolved dep array: `deps` already names the edges, and
// blocked_by is the CONCLUSION, which is what a caller of `show` lacked.
//
// blocks is the reverse edge — the ids of the tasks that name this one in
// their deps — and `show` is the one read that carries it (t-h47w: `dep
// --list` was a second command for the other half of one neighbourhood). Ids,
// as `deps` is: `ls -q depends-on:<id>` lists the same tasks as rows, each
// with its own blocked_by. Always present ([] when nothing waits).
//
// All four view shapes carry the pair, --no-body included: that flag trims the
// PROSE and handed_on_to with it (showTaskView says why), never the facts the
// index holds, and the lean metadata read is precisely the one an agent uses
// to decide what to pick up.
//
// The embed goes LAST in every shape but metaView, so each keeps the key ORDER
// it had and the new keys append — the shard rule's reasoning (a new field goes
// at the end) applied to a view. metaView is the exception on purpose: with no
// view extras to follow, Task-then-facts is listItemView's own order, which is
// what "an ls row, then blocks" means.
type showFacts struct {
	Actionable bool     `json:"actionable"`
	BlockedBy  []string `json:"blocked_by"`
	Blocks     []string `json:"blocks"`
}

func factsOf(it app.ShowItem) showFacts {
	blocks := make([]string, 0, len(it.Blocks))
	for _, b := range it.Blocks {
		blocks = append(blocks, b.ID)
	}
	return showFacts{Actionable: it.Actionable, BlockedBy: it.BlockedBy, Blocks: blocks}
}

// taskView is task + `body` (the prose), and nothing else. `brief --json` embeds it for
// its next[] rows (output_brief.go), so it is SHARED and must stay exactly that
// shape: the facts `show` adds live in showTaskView, not here. Widening this
// type silently added actionable/blocked_by to brief's rows — built without the
// facts, so they read `false` and `null` on picks that are actionable by
// construction. A shape two commands emit is changed on purpose or not at all.
type taskView struct {
	taskRow
	Body string `json:"body"`
}

// showTaskView is `show`'s default shape: taskView's fields plus the derived
// facts. core.Task is EMBEDDED, so it must never grow a MarshalJSON — `body`
// and the showFacts siblings would silently vanish (the listItemView discipline).
//
// handed_on_to is the occurrence this task's close handed its series on to
// (app.ShowItem.HandedOnTo), and it rides exactly where `body` rides — this
// shape and backlinkView:
//   - ALWAYS present there, null when there is no successor. Omitting it would
//     leave a reader unable to tell "nothing took over" from a binary that
//     predates the key (RepeatReport's reasoning, and `closed`'s own null).
//   - ABSENT from every shape that has no `body`: the two of --no-body and the
//     two of --outline. metaView has to stay an `ls` row plus `blocks`, which
//     cannot carry it, and the app derives the pointer only on a read that
//     loads bodies. metaBacklinkView goes without it for that second reason
//     alone: its mentioned_by comes from a separate scan of every body, so
//     "--no-body reads no body" is NOT the rule — the key is absent exactly
//     where `body` is.
//   - Never on taskView: brief's picks are open tasks.
//
// Its value is mentionRef, not a bare id like deps and epic: those repeat an id
// the shard stores, while this one — like mentioned_by, whose links include the
// successor's `previous: [[id]]` line — is a relation read off ANOTHER task's
// body, so the reader has no stored id to resolve and gets what mentioned_by
// gives.
//
// It goes after the showFacts embed, for showFacts' own reason: a new key
// appends, and every key before it keeps its place.
type showTaskView struct {
	taskRow
	Body string `json:"body"`
	showFacts
	HandedOnTo *mentionRef `json:"handed_on_to"`
}

// handedOnRef trims the successor to handed_on_to's value; nil stays nil, which
// is the key's null.
func handedOnRef(r *app.TaskRef) *mentionRef {
	if r == nil {
		return nil
	}
	return &mentionRef{ID: r.ID, Title: r.Title, Lane: r.Lane}
}

// metaBacklinkView is `show --no-body --backlinks`: metadata plus mentioned_by,
// with no `body` key at all (absent, not an empty placeholder).
type metaBacklinkView struct {
	taskRow
	MentionedBy []mentionRef `json:"mentioned_by"`
	showFacts
}

// metaView is `show --no-body`: the bare task plus the derived facts. It is
// deliberately NOT a bare core.Task any more — actionable and blocked_by are
// what `ls --json` puts on the same task, and the lean metadata read is exactly
// the one an agent uses to decide what to pick up. `blocks` follows them: every
// key of an `ls` row, in its order, then the one fact only `show` computes.
type metaView struct {
	taskRow
	showFacts
}

// outlineView is `show --outline`: metaView, then the body's headings. outline
// is there whenever the flag is ([] for a body without one) and absent whenever
// it is not, so it is a type of its own rather than an omitempty key.
type outlineView struct {
	metaView
	Outline []headingView `json:"outline"`
}

// outlineBacklinkView is `show --outline --backlinks`.
type outlineBacklinkView struct {
	metaBacklinkView
	Outline []headingView `json:"outline"`
}

// showView picks the JSON shape for one `show` result; body is what
// bodyRead.of gave for it. Body and backlinks are each opt-in/out; an omitted
// facet means its key is absent, and with both off the shape is the task plus
// its derived facts — every key of a `ls` element (listItemView), then
// `blocks` — which is what makes `show --no-body --json` a drop-in for the row
// an agent would otherwise have re-fetched through `ls`.
func showView(it app.ShowItem, body string, mentions []core.Task, read bodyRead, backlinks bool) any {
	row, facts := newTaskRow(it.Task), factsOf(it)
	switch {
	case (read.none || read.outline) && backlinks:
		meta := metaBacklinkView{taskRow: row, showFacts: facts, MentionedBy: toMentionRefs(mentions)}
		if read.outline {
			return outlineBacklinkView{meta, outlineOf(body)}
		}
		return meta
	case read.none || read.outline:
		meta := metaView{taskRow: row, showFacts: facts}
		if read.outline {
			return outlineView{meta, outlineOf(body)}
		}
		return meta
	case backlinks:
		return backlinkView{taskRow: row, showFacts: facts, Body: body, MentionedBy: toMentionRefs(mentions), HandedOnTo: handedOnRef(it.HandedOnTo)}
	default:
		return showTaskView{taskRow: row, showFacts: facts, Body: body, HandedOnTo: handedOnRef(it.HandedOnTo)}
	}
}

// emitShowTask renders `show`'s one task: an OBJECT under --json, the same
// object on one line under --ndjson, and otherwise the detail block, or the
// part of the body read asks for in its place. `show <id>` handles one thing
// by SIGNATURE, so it answers with one thing — the rule the root help states,
// and the shape `epic show` (which emits a `show <epic>` through
// emitEpicDetail) has always had. mentions is read only when --backlinks ran.
func emitShowTask(a *app.App, it *app.ShowItem, mentions []core.Task, read bodyRead, backlinks bool) error {
	body, err := read.of(it.Task.ID, it.Body)
	if err != nil {
		return err
	}
	if jsonMode() {
		emitObject(showView(*it, body, mentions, read, backlinks))
		return nil
	}
	if read.bodyOnly() {
		printBodyPart(read, body)
	} else {
		printTaskDetail(a, it, body)
	}
	if backlinks {
		printMentions(mentions)
	}
	return nil
}

// repeatAnchorNote names the date the series counts from beside the rule.
// Without it the rule alone cannot be read: FREQ=MONTHLY says nothing about
// WHICH day, which lives in the anchor the rule is expanded from.
func repeatAnchorNote(a *app.App, t *core.Task) string {
	if t.RepeatAnchor == nil {
		return ""
	}
	return " (since " + calendarTime(a, *t.RepeatAnchor) + ")"
}

// dueDetail renders a due stamp for the `show` block: the board-calendar
// timestamp plus the state, so "when" and "is that a problem?" are one line instead of a date
// the reader has to compare against today by hand. Empty when there is no date.
//
// The clock is the process's own (time.Now) — a rendered marker is read by a
// human, now, on this machine; the app layer is where an injected clock matters
// (lint/brief must be reproducible). The ZONE is the board's, because a due is a
// promise the board made in its calendar: reading it in the viewer's zone put
// "(today)" next to tomorrow's date on any board whose calendar sits west of the
// reader.
func dueDetail(a *app.App, t *core.Task) string {
	if t.Due == nil {
		return ""
	}
	s := calendarTime(a, *t.Due)
	switch a.DueDisplayState(t) {
	case core.DueOverdue:
		s += "  (overdue)"
	case core.DueToday:
		s += "  (today)"
	}
	return s
}

// startDetail is dueDetail for the start date: the board-calendar timestamp,
// marked while it is what keeps the task out of `next`. "" when there is none.
func startDetail(a *app.App, t *core.Task) string {
	if t.Start == nil {
		return ""
	}
	s := calendarTime(a, *t.Start)
	if a.HeldByStart(t) {
		s += "  (not yet)"
	}
	return s
}

// epicDetailLine renders the `epic:` value: the membership id followed by the
// epic's title, so reading one task no longer means a second `epic show` to learn
// which epic "e-k3m9" is (t-3acv; six drill runs and an independent refutation
// agent each stopped at the bare id). A CLOSED epic is annotated, an open one is
// not — the dueDetail rule: spend the width on the abnormal state, since an open
// epic is what every filed task is supposed to have. ref is nil when the
// membership names no epic at all; the bare id is then the honest rendering, and
// lint's epic-missing is what calls it a defect.
func epicDetailLine(id string, ref *app.EpicRef) string {
	if ref == nil || ref.Title == "" {
		return id
	}
	line := id + "  " + ref.Title
	if ref.State != "" && ref.State != "open" {
		line += "  (" + ref.State + ")"
	}
	return line
}

// anchorDetailLine renders the `follows:` value: the epic the dates follow, its
// title, its day, and the due as a D-N count against that day, or the start of
// a task with no due — the derivation furrow never stores, computed here from
// the date and the anchor in the board's calendar. ref is nil when the pointer
// names no epic (the bare id, lint's anchor-missing) and Date is "" when the
// epic has no day (anchor-unset).
func anchorDetailLine(a *app.App, t *core.Task, ref *app.AnchorRef) string {
	if ref == nil {
		return t.Follows
	}
	line := epicDetailLine(t.Follows, &ref.EpicRef)
	if ref.Date == "" {
		return line + "  (no day set on the epic)"
	}
	line += "  " + ref.Date
	word, date := "due", t.Due
	if date == nil {
		word, date = "start", t.Start
	}
	if date != nil {
		if days, err := core.AnchorOffsetDays(ref.Date, *date, a.Calendar()); err == nil {
			line += "  (" + word + " at " + core.FormatAnchorOffset(days) + ")"
		}
	}
	return line
}

// printTaskDetail renders a single task's human detail block for `show`. JSON
// and NDJSON are handled one layer up in emitShowTask/showView (which is where
// the bodyRead / --backlinks shape lives), so this is the human path only.
//
// It takes the whole ShowItem, not a bare *core.Task, because the two lines that
// name OTHER entities (epic, deps) must print what those entities ARE, which the
// shard's bare ids cannot say — see epicDetailLine and the deps block.
func printTaskDetail(a *app.App, it *app.ShowItem, body string) {
	t := &it.Task
	fmt.Fprintf(out, "%s  %s\n", t.ID, t.Title)
	fmt.Fprintf(out, "lane:     %s\n", t.Lane)
	if t.Epic != "" {
		fmt.Fprintf(out, "epic:     %s\n", epicDetailLine(t.Epic, it.EpicRef))
	}
	fmt.Fprintf(out, "priority: %d\n", t.Priority)
	if t.Value != nil {
		fmt.Fprintf(out, "value:    %d\n", *t.Value)
	}
	if t.Effort != nil {
		fmt.Fprintf(out, "effort:   %d\n", *t.Effort)
	}
	if t.Value != nil && t.Effort != nil && *t.Effort > 0 {
		fmt.Fprintf(out, "roi:      %.2f\n", t.ROI())
	}
	if len(t.Labels) > 0 {
		fmt.Fprintf(out, "labels:   %s\n", strings.Join(t.Labels, ", "))
	}
	if len(t.Repos) > 0 {
		fmt.Fprintf(out, "repos:    %s\n", strings.Join(t.Repos, ", "))
	}
	if t.AssigneeRepo != "" {
		fmt.Fprintf(out, "assignee-repo: %s\n", t.AssigneeRepo)
	}
	if c := t.Claim; c != nil {
		// The deadline is in the board's calendar, as `claim` printed it when it
		// was taken: several sessions on several machines read this line, and
		// they should read the same one.
		fmt.Fprintf(out, "claim:    %s, %s (until %s)\n", c.By, claimLeft(c.Until.Sub(a.Clock.Now())), calendarTime(a, c.Until))
	}
	if len(t.Deps) > 0 {
		// The tally is the checklist's (t-c7kw): a derived N/M a reader would
		// otherwise compute by eye, and here it IS the question — all deps done
		// is what lets the task move. Its unsatisfied half is blocked_by,
		// computed by the app helper every other view already uses, so `show`
		// cannot disagree with `ls`, `next`, `--tree` or `brief` about what is
		// in the way.
		//
		// The rows go through printTaskRefs and taskRefRow, the blocks block's
		// own row shape: two functions drawing one edge is how the two
		// directions would drift apart; a dangling id keeps its `[?]`.
		// The word is the board's DONE LANE, not the literal "done": a board
		// that renamed it (`[lanes] done = "shipped"`) printed `1/2 done` above
		// a `[shipped]` row — measured. stateGlyph reads Cfg.DoneLane for the
		// same reason, and blocked_by is computed against it, so spelling it
		// twice is how the tally and its own rows come to disagree.
		fmt.Fprintf(out, "deps:     %d/%d %s\n", len(t.Deps)-len(it.BlockedBy), len(t.Deps), a.Cfg.DoneLane)
		printTaskRefs(it.Deps)
	}
	if len(it.Blocks) > 0 {
		// The reverse edge, in the deps block's own row shape: the tasks
		// waiting on this one, each ending with what THIS task's close does
		// to it. Absent when nothing waits, as `deps:` is.
		fmt.Fprintf(out, "blocks:   %d\n", len(it.Blocks))
		printBlocks(t.ID, t.Lane == a.Cfg.DoneLane, it.Blocks, a.Cfg.Terminal, a.Cfg.DoneLane)
	}
	if len(t.Refs) > 0 {
		fmt.Fprintf(out, "refs:     %s\n", strings.Join(t.Refs, ", "))
	}
	// The tally leads the items: "which of twelve epics are ticked" is what a
	// closer asks, and counting epics by eye is where three drill sessions on
	// a hundred-task board stopped (t-c7kw). JSON carries the items; the
	// count is derived, never stored.
	if n := len(t.Checklist); n > 0 {
		done := 0
		for _, c := range t.Checklist {
			if c.Done {
				done++
			}
		}
		fmt.Fprintf(out, "checklist: %d/%d\n", done, n)
		// The index beside each row is the argument `check` takes. Without it
		// every session counted rows by hand and then opened `check --help` to
		// learn the base (every drill run from the fifth on, t-fsvt). The
		// column is as wide as the last index, so a list past ten rows stays
		// aligned. JSON carries no index: the array position IS the index.
		width := len(strconv.Itoa(n - 1))
		for i, c := range t.Checklist {
			box := "[ ]"
			if c.Done {
				box = "[x]"
			}
			fmt.Fprintf(out, "  %*d  %s %s\n", width, i, box, c.Text)
		}
	}
	if t.Repeat != "" {
		fmt.Fprintf(out, "repeat:   %s%s\n", t.Repeat, repeatAnchorNote(a, t))
	}
	if it.HandedOnTo != nil {
		// The `repeat:` line of a task whose close consumed the rule: it says
		// where the series went, in taskRefRow's shape (the deps block's reason —
		// one drawing of a resolved task). Not an else: a closed task still
		// carrying a rule is lint's repeat-on-closed, and both lines are true.
		fmt.Fprintf(out, "repeat:   handed on to %s\n", strings.TrimLeft(taskRefRow(*it.HandedOnTo), " "))
	}
	if s := startDetail(a, t); s != "" {
		fmt.Fprintf(out, "start:    %s\n", s)
	}
	if d := dueDetail(a, t); d != "" {
		fmt.Fprintf(out, "due:      %s\n", d)
	}
	if t.Follows != "" {
		fmt.Fprintf(out, "follows:  %s\n", anchorDetailLine(a, t, it.AnchorRef))
	}
	fmt.Fprintf(out, "created:  %s\n", humanTime(t.Created))
	fmt.Fprintf(out, "updated:  %s\n", humanTime(t.Updated))
	if t.Closed != nil {
		fmt.Fprintf(out, "closed:   %s\n", humanTime(*t.Closed))
	}
	if strings.TrimSpace(body) != "" {
		fmt.Fprintf(out, "\n%s\n", strings.TrimRight(body, "\n"))
	}
}

// mentionRef is a task named by a relation read off bodies — one entry of
// `show --backlinks`' mentioned_by, and handed_on_to's value: the referencing
// task trimmed to what an agent needs to act (id, title, lane) without a
// second lookup.
type mentionRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Lane  string `json:"lane"`
}

// backlinkView is the JSON shape for `show --backlinks`: the task, its body, and
// the tasks that mention it. mentioned_by is always present (never null) so a
// "nobody mentions this" result is [] rather than a missing key.
type backlinkView struct {
	taskRow
	Body        string       `json:"body"`
	MentionedBy []mentionRef `json:"mentioned_by"`
	showFacts
	HandedOnTo *mentionRef `json:"handed_on_to"`
}

// toMentionRefs trims mentioning tasks to the id/title/lane an agent needs
// to act without a second lookup. Always a non-nil slice ([] never null).
func toMentionRefs(mentions []core.Task) []mentionRef {
	refs := make([]mentionRef, 0, len(mentions))
	for _, m := range mentions {
		refs = append(refs, mentionRef{ID: m.ID, Title: m.Title, Lane: m.Lane})
	}
	return refs
}

// printMentions is the block `show --backlinks` ends its text output with.
// JSON/NDJSON go through showView (backlinkView), so this is the human path only.
func printMentions(mentions []core.Task) {
	fmt.Fprintf(out, "\nMentioned in:\n")
	refs := toMentionRefs(mentions)
	if len(refs) == 0 {
		fmt.Fprintln(out, "  (none)")
		return
	}
	for _, m := range refs {
		fmt.Fprintf(out, "  %s  %s\n", m.ID, m.Title)
	}
}
