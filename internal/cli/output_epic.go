// The epic views: `epic ls`, `epic show`, and the epic mutation envelope with
// its own changed-field comparison (an Epic is not a Task; the two lists of
// fields are kept separate on purpose).

package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// epicView is one epic row/record in --json. The row is embedded for the same
// reason taskRow is elsewhere: the derived facts sit BESIDE the stored ones, so
// a reader gets the shard's keys plus progress/stuck.
type epicView struct {
	epicRow
	epicReposView
	Progress app.Progress `json:"progress"`
	Stuck    bool         `json:"stuck"`
	// OpenDeps are the deps still open (the unsatisfied "open after" edges) —
	// derived, so it sits beside the stored deps set rather than replacing it.
	// Always present ([] when it waits on none).
	OpenDeps []string `json:"open_deps"`
	// Waiting is what the epic waits for (app.EpicWait): the earliest date
	// ahead, with nothing left that can move before it, as `{until, task}`;
	// null otherwise. The human rows print it as
	// `⏳ waiting until <date> (<task>)`.
	Waiting *app.EpicWait `json:"waiting"`
}

// epicReposView is the epic's repos, computed from its member tasks
// (core.EpicRepos): every repo it belongs to, as a task's `repos` are, and the
// ones it takes a slot in. Always present ([] when none). The shard holds
// neither, so every view of an epic embeds these two keys.
type epicReposView struct {
	Repos     []string `json:"repos"`
	SlotRepos []string `json:"slot_repos"`
}

func newEpicReposView(r core.EpicRepos) epicReposView {
	return epicReposView{Repos: append([]string{}, r.Member...), SlotRepos: append([]string{}, r.Slot...)}
}

func toEpicView(it app.EpicItem) epicView {
	return newEpicView(&it.Epic, it.Repos, it.Progress, it.Stuck, it.OpenDeps, it.Waiting)
}

// newEpicView is the one assembly of an epic row, for `epic ls` and for the
// `ls --tree` group that is the same row with tasks beside it.
func newEpicView(e *core.Epic, r core.EpicRepos, p app.Progress, stuck bool, openDeps []string, waiting *app.EpicWait) epicView {
	return epicView{epicRow: newEpicRow(*e), epicReposView: newEpicReposView(r), Progress: p, Stuck: stuck,
		OpenDeps: append([]string{}, openDeps...), Waiting: waiting}
}

// epicLaneTag is the lane as every epic row prints it, after the title: the
// name is the board's and can be in any script, so a column of its own would
// push the columns behind it out of line.
func epicLaneTag(e *core.Epic) string { return "  [" + e.Lane + "]" }

// stuckMark is epicStats.stuck on an epic's row, the same on every read.
const stuckMark = "  ⚠ stuck"

func emitEpicList(a *app.App, items []app.EpicItem) error {
	views := make([]epicView, 0, len(items))
	for _, it := range items {
		views = append(views, toEpicView(it))
	}
	lanes := a.EpicLanes()
	emitList(views, func() {
		if len(views) == 0 {
			fmt.Fprintln(out, "(no epics)")
			return
		}
		for i, v := range views {
			mark := " "
			if v.IsActive(lanes) {
				mark = "▶"
			}
			line := fmt.Sprintf("%s %s  %d/%d  %s", mark, v.ID, v.Progress.Done, v.Progress.Total, v.Title)
			line += epicLaneTag(&v.Epic)
			if v.Stuck {
				line += stuckMark
			}
			if len(v.OpenDeps) > 0 {
				line += "  ⏳ waits: " + strings.Join(v.OpenDeps, ", ")
			}
			if v.Waiting != nil {
				line += "  " + waitingUntil(a, v.Waiting)
			}
			line = withTags(line, anchorTag(&v.Epic), successorTag(items[i].Successor))
			if v.Goal != "" {
				line += "\n    goal: " + v.Goal
			}
			fmt.Fprintln(out, line)
		}
	})
	return nil
}

// epicRevisitView is one `revisit --epics` row in --json: the epic record plus
// the signals it triggered — the epic twin of revisitView (task + `signals`),
// and like it the lean shape: no progress/stuck beside the stored keys, the
// reasons' details already say what the row is here for.
type epicRevisitView struct {
	epicRow
	epicReposView
	Signals []core.RevisitReason `json:"signals"`
}

// emitRevisitEpics renders `revisit --epics`: --json an array of epics (empty
// -> [], never null; never mixed with task rows — the two are different
// entities), --ndjson one epic per line, the human form one `epic ls`-style row
// per epic ending `← code: detail` so the row alone says why. Empty is the
// healthy "no epic needs a look" state (exit 0), as for the task read.
func emitRevisitEpics(a *app.App, items []app.EpicRevisitItem) error {
	lanes := a.EpicLanes()
	views := make([]epicRevisitView, 0, len(items))
	for _, it := range items {
		views = append(views, epicRevisitView{epicRow: newEpicRow(it.Epic), epicReposView: newEpicReposView(it.Repos), Signals: it.Reasons})
	}
	emitList(views, func() {
		if len(views) == 0 {
			fmt.Fprintln(out, "(no epics)")
			return
		}
		for _, v := range views {
			mark := " "
			if v.IsActive(lanes) {
				mark = "▶"
			}
			line := fmt.Sprintf("%s %s  %s", mark, v.ID, v.Title) + epicLaneTag(&v.Epic)
			fmt.Fprintf(out, "%s  ← %s\n", line, signalTrailer(v.Signals))
		}
	})
	return nil
}

// epicDetailView is `epic show --json`: the epic plus its members, in the same
// row shape `ls --json` uses so a consumer parses one task type, not two. The
// `epic ls` row is embedded, so every key a listing has is here as well: with a
// field list of its own this view had no `open_deps`, and `jq .open_deps` gave a
// null that read as "waits on nothing" (t-yp8r).
type epicDetailView struct {
	epicView
	// ResolvedDeps is the human `deps:` line's fact — each dep edge with its
	// title and state (open / done / missing) — beside the raw id set the
	// embedded Epic carries as `deps`. Always present ([] when none), so a
	// reader never falls back to the ids and a second read.
	ResolvedDeps []epicRefView `json:"deps_resolved"`
	// Blocks is the reverse edge: the ids of the epics that name this one in
	// their deps — `show`'s key for a task, with an epic's ids. Always present
	// ([] when nothing waits).
	Blocks []string `json:"blocks"`
	// ResolvedSuccessor is the `successor:` line's fact — the epic the
	// declaration resolves to, the object `epic done` and `brief` carry under
	// the same key — beside the raw id the embedded Epic carries as
	// `successor`; null when none is declared.
	ResolvedSuccessor *successorRow    `json:"successor_resolved"`
	Tasks             []epicMemberView `json:"tasks"`
	Body              string           `json:"body"`
}

// epicMemberView is one member row of `epic show --json`: the `ls --json` row
// plus `stage`, the member's dep stage in this epic (app.EpicDetail.Stages).
// The key is always present. It is null for a done or parked member — the
// text puts those under no stage either — and for every member
// when the staged ones form a dep cycle. The array keeps the canonical order
// every read uses; the stage is a key, never the sort.
type epicMemberView struct {
	listItemView
	Stage *int `json:"stage"`
}

// epicMetaView is epicDetailView minus the prose — `show <epic-id> --no-body`.
// A separate struct rather than `omitempty` on Body, so `epic show` keeps
// emitting the key for an epic whose body is genuinely empty: the flag decides
// whether the key exists, never the content.
type epicMetaView struct {
	epicView
	ResolvedDeps      []epicRefView    `json:"deps_resolved"`
	Blocks            []string         `json:"blocks"`
	ResolvedSuccessor *successorRow    `json:"successor_resolved"`
	Tasks             []epicMemberView `json:"tasks"`
}

// epicOutlineView is `epic show --outline`, as outlineView is a task's.
type epicOutlineView struct {
	epicMetaView
	Outline []headingView `json:"outline"`
}

func emitEpicDetail(a *app.App, full *app.EpicDetail, read bodyRead) error {
	body, err := read.of(full.Epic.ID, full.Body)
	if err != nil {
		return err
	}
	if read.bodyOnly() && !jsonMode() {
		printBodyPart(read, body)
		return nil
	}
	d := *full
	d.Body = body
	if read.none {
		d.Body = ""
	}
	stageCycleNote(&d)
	if !jsonMode() {
		printEpicDetail(a, &d)
		return nil
	}
	v := toEpicDetailView(&d)
	switch {
	case read.outline:
		emitObject(epicOutlineView{v.meta(), outlineOf(body)})
	case read.none:
		emitObject(v.meta())
	default:
		emitObject(v)
	}
	return nil
}

// meta is the detail view without its body — what --no-body emits, and what
// --outline adds the headings to, for `epic show` and `show <epic>` alike:
// every resolved fact the full view carries, minus the prose. One projection,
// so the two commands cannot drop different keys (they did: `show` lost
// deps_resolved, both lost successor_resolved).
func (v epicDetailView) meta() epicMetaView {
	return epicMetaView{epicView: v.epicView, ResolvedDeps: v.ResolvedDeps, Blocks: v.Blocks, ResolvedSuccessor: v.ResolvedSuccessor, Tasks: v.Tasks}
}

// toEpicDetailView is the epic detail's JSON value, split out so `furrow show
// <epic-id>` emits the SAME object `epic show` does — one shape per entity, no
// second epic view to keep in step.
func toEpicDetailView(d *app.EpicDetail) epicDetailView {
	v := epicDetailView{epicView: newEpicView(&d.Epic, d.Repos, d.Progress, d.Stuck, d.OpenDeps, d.Waiting), Body: d.Body}
	v.ResolvedDeps = make([]epicRefView, 0, len(d.Deps))
	for _, r := range d.Deps {
		state := r.State
		if state == "" {
			state = "missing"
		}
		v.ResolvedDeps = append(v.ResolvedDeps, epicRefView{ID: r.ID, Title: r.Title, State: state})
	}
	v.Blocks = make([]string, 0, len(d.Blocks))
	for _, r := range d.Blocks {
		v.Blocks = append(v.Blocks, r.ID)
	}
	v.ResolvedSuccessor = rowOrNull(d.Successor, newSuccessorRow)
	v.Tasks = make([]epicMemberView, 0, len(d.Tasks))
	for _, it := range d.Tasks {
		row := epicMemberView{listItemView: toListItemView(it)}
		if s, staged := memberStage(d, &it.Task); staged {
			row.Stage = &s
		}
		v.Tasks = append(v.Tasks, row)
	}
	return v
}

// memberStage is the stage a member is LISTED under: its dep stage. A done or
// parked member has none, and nobody has one when the staged members form a
// dep cycle. The text groups and the JSON key both read it, so they cannot
// disagree.
func memberStage(d *app.EpicDetail, t *core.Task) (int, bool) {
	s, ok := d.Stages[t.ID]
	return s, ok
}

// stageCycleNote says, on stderr and under --json too, why an epic's rows carry
// no stage: without it a null `stage` on every row reads as "all parked".
func stageCycleNote(d *app.EpicDetail) {
	if d.StageCycle {
		stderrNote("this epic's members form a dep cycle, so they are listed without stages; `furrow lint --code dep-cycle` names the cycle")
	}
}

// printEpicDetail is the human half, likewise shared with `show`.
func printEpicDetail(a *app.App, d *app.EpicDetail) {
	fmt.Fprintf(out, "%s  %s\n", d.Epic.ID, d.Epic.Title)
	if d.Epic.Goal != "" {
		fmt.Fprintf(out, "goal:     %s\n", d.Epic.Goal)
	}
	fmt.Fprintf(out, "lane:     %s\n", d.Epic.Lane)
	lanes := a.EpicLanes()
	state := "open"
	if !d.Epic.IsOpen(lanes) {
		state = "closed"
	}
	if d.Epic.IsActive(lanes) {
		state += ", active"
	}
	if d.Epic.IsStanding(lanes) {
		state += ", standing"
	}
	fmt.Fprintf(out, "state:    %s\n", state)
	if d.Epic.Anchor != "" {
		fmt.Fprintf(out, "anchor:   %s\n", d.Epic.Anchor)
	}
	fmt.Fprintf(out, "progress: %d/%d", d.Progress.Done, d.Progress.Total)
	if d.Archived > 0 {
		fmt.Fprint(out, " (every one archived: `furrow ls --archived --all-repos -e "+d.Epic.ID+"`)")
	}
	fmt.Fprintln(out)
	if d.Stuck {
		if d.Open > 0 {
			fmt.Fprintln(out, "          ⚠ stuck — open members but none actionable")
		} else {
			fmt.Fprintln(out, "          ⚠ stuck — no open members, the rest parked rather than done")
		}
	}
	if d.Waiting != nil {
		fmt.Fprintf(out, "          %s — nothing left in it can start before that date\n", waitingUntil(a, d.Waiting))
	}
	if len(d.Epic.Labels) > 0 {
		fmt.Fprintf(out, "labels:   %s\n", strings.Join(d.Epic.Labels, ", "))
	}
	// Every repo it belongs to, then — only when that says more — the ones it
	// takes a slot in: the two differ once the work in a repo is over.
	if len(d.Repos.Member) > 0 {
		fmt.Fprintf(out, "repos:    %s\n", strings.Join(d.Repos.Member, ", "))
	}
	if !slices.Equal(d.Repos.Slot, d.Repos.Member) {
		slots := "(none)"
		if len(d.Repos.Slot) > 0 {
			slots = strings.Join(d.Repos.Slot, ", ")
		}
		fmt.Fprintf(out, "slot repos: %s\n", slots)
	}
	if len(d.Deps) > 0 {
		parts := make([]string, 0, len(d.Deps))
		for _, r := range d.Deps {
			state := r.State
			if state == "" {
				state = "missing" // a dangling edge — lint's epic-dep-missing
			}
			parts = append(parts, fmt.Sprintf("%s (%s)", r.ID, state))
		}
		fmt.Fprintf(out, "deps:     %s\n", strings.Join(parts, ", "))
	}
	if len(d.Blocks) > 0 {
		// The reverse edge in the deps line's own shape: the epics waiting on
		// this one. Absent when nothing waits, as `deps:` is.
		parts := make([]string, 0, len(d.Blocks))
		for _, r := range d.Blocks {
			parts = append(parts, fmt.Sprintf("%s (%s)", r.ID, r.State))
		}
		fmt.Fprintf(out, "blocks:   %s\n", strings.Join(parts, ", "))
	}
	if s := d.Successor; s != nil {
		state := s.State
		if len(s.Skipped) > 0 && s.State == "open" {
			state += ", past closed " + strings.Join(s.Skipped, ", ")
		}
		fmt.Fprintf(out, "successor: %s (%s)\n", s.ID, state)
	}
	for _, k := range slices.Sorted(maps.Keys(d.Epic.Meta)) {
		fmt.Fprintf(out, "meta:     %s = %s\n", k, core.MetaText(d.Epic.Meta[k]))
	}
	if d.Epic.Activated != nil {
		fmt.Fprintf(out, "activated: %s\n", humanTime(*d.Epic.Activated))
	}
	fmt.Fprintf(out, "tasks (%d):\n", len(d.Tasks))
	printEpicMembers(a, d)
	// The body last, exactly as `show` prints a task's: the compact dashboard
	// first, the prose (goal context, why it was opened and closed) after it.
	if strings.TrimSpace(d.Body) != "" {
		fmt.Fprintf(out, "\n%s\n", strings.TrimRight(d.Body, "\n"))
	}
}

// printEpicMembers lists an epic's members by dep stage: `stage 0` holds what
// can start now, `stage N` what can start once the stages before it are done.
// Then the parked members under their lane, in lane order. Inside a group the
// order is the canonical one the rows arrived in.
//
// The done members are one line, last: how many, and the `ls` that lists them.
// They were most of the block on a long epic (62% of the bytes on e-fbe3) for a
// reader picking the next task. The line carries --all-repos because this view
// has no repo scope and `ls -e` has one. --json keeps every row.
//
// A staged member names on its row each unfinished dep the stages above do
// not show: a task OUTSIDE the epic, a member parked in a lane, or an id the
// board does not hold. Each counts as one stage, however deep its own chain,
// and without the id the row would sit in a later stage for a reason the
// listing does not give. A parked row carries no such tag: it is not waiting
// to start.
//
// An epic whose staged members form a dep cycle has no stages; its members that
// are not done are listed flat, and stageCycleNote says why.
func printEpicMembers(a *app.App, d *app.EpicDetail) {
	lane := make(map[string]string, len(d.Tasks))
	for _, it := range d.Tasks {
		lane[it.Task.ID] = it.Task.Lane
	}
	row := func(it app.ListItem) {
		line := fmt.Sprintf("  %s %s  [%s]  %s", stateGlyph(a, it.Actionable, it.Task.Lane), it.Task.ID, it.Task.Lane, it.Task.Title)
		var unseen []string
		if a.LaneIsStaged(it.Task.Lane) {
			for _, dep := range it.BlockedBy {
				switch l, member := lane[dep]; {
				case member && a.LaneIsStaged(l):
				case member:
					unseen = append(unseen, dep+" ("+l+")")
				case d.MissingDeps[dep]:
					unseen = append(unseen, dep+" (missing)")
				default:
					unseen = append(unseen, dep+" (outside this epic)")
				}
			}
		}
		tag := ""
		if len(unseen) > 0 {
			tag = "← waits on " + strings.Join(unseen, ", ")
		}
		fmt.Fprintln(out, withTags(line, repeatTag(&it.Task), tag))
	}
	var rows []app.ListItem
	for _, it := range d.Tasks {
		if it.Task.Lane != a.Cfg.DoneLane {
			rows = append(rows, it)
		}
	}
	if d.StageCycle {
		for _, it := range rows {
			row(it)
		}
	} else {
		byStage := map[int][]app.ListItem{}
		byLane := map[string][]app.ListItem{}
		var lanes []string // the rows arrive lane by lane, so first appearance is lane order
		for _, it := range rows {
			l := it.Task.Lane
			if s, staged := memberStage(d, &it.Task); staged {
				byStage[s] = append(byStage[s], it)
				continue
			}
			if len(byLane[l]) == 0 {
				lanes = append(lanes, l)
			}
			byLane[l] = append(byLane[l], it)
		}
		for _, s := range slices.Sorted(maps.Keys(byStage)) {
			fmt.Fprintf(out, "  stage %d (%d):\n", s, len(byStage[s]))
			for _, it := range byStage[s] {
				row(it)
			}
		}
		for _, l := range lanes {
			fmt.Fprintf(out, "  %s (%d):\n", l, len(byLane[l]))
			for _, it := range byLane[l] {
				row(it)
			}
		}
	}
	if done := len(d.Tasks) - len(rows); done > 0 {
		fmt.Fprintf(out, "  %s (%d) — furrow ls -e %s --lane %s --all-repos\n",
			a.Cfg.DoneLane, done, d.Epic.ID, core.ShellQuote(a.Cfg.DoneLane))
	}
}

// emitEpicMutationResult renders the epic {before,after,changed} envelope —
// emitMutation's epic twin, so a front-end reads one shape whichever entity it
// edited — with any extra top-level keys merged in: note's `appended`, set's
// `anchor_move`.
// Same escape hatch, and same reason, as the task side's mutationEnvelope: an
// envelope key for the fact a stderr note narrates.
func emitEpicMutationResult(a *app.App, before, after *core.Epic, extra map[string]any) error {
	printNotes(a)
	if jsonMode() {
		emitObject(epicMutationEnvelope(before, after, extra))
		return nil
	}
	printEpicWritten(before, after, false)
	return nil
}

// printEpicWritten is the human line of a write by the epic subtree's own verbs:
// a bare `<id>  <title>`, since the verb is already in the command. An epic that
// the write left as it was says so, in the words of the task writes: two sessions
// that open one epic both read the bare line otherwise. noted is that the epic's
// body took a note all the same.
func printEpicWritten(before, after *core.Epic, noted bool) {
	verb := ""
	switch {
	case len(changedEpicFields(before, after)) > 0:
	case noted:
		verb = "noted "
	default:
		verb = "unchanged "
	}
	fmt.Fprintf(out, "%s%s  %s\n", verb, after.ID, after.Title)
}

// printEpicMutation is printMutation's epic twin: the same verb-prefixed human
// line, so a command that takes EITHER entity's id (`furrow note`) reads
// identically whichever one it addressed. The epic subtree's own verbs have
// printEpicWritten's line.
func printEpicMutation(a *app.App, verb string, before, after *core.Epic, extra map[string]any) {
	printNotes(a)
	if jsonMode() {
		emitObject(epicMutationEnvelope(before, after, extra))
		return
	}
	fmt.Fprintf(out, "%s %s%s  %s\n", verb, after.ID, inSection(extra), after.Title)
}

// epicMutationEnvelope builds the epic {before, after, changed} object — the
// single assembly point for the shape, for the reason mutationEnvelope
// documents on the task side: assembled twice, a new key gets added once.
func epicMutationEnvelope(before, after *core.Epic, extra map[string]any) map[string]any {
	return envelope(rowOrNull(before, newEpicRow), rowOrNull(after, newEpicRow), changedEpicFields(before, after), extra)
}

// changedEpicFields names the epic fields a mutation actually altered — the
// `changed` array of the envelope, so a caller can tell a real edit from a no-op
// without diffing two objects.
func changedEpicFields(before, after *core.Epic) []string {
	ch := []string{}
	if before == nil || after == nil {
		return ch
	}
	if before.Title != after.Title {
		ch = append(ch, "title")
	}
	if before.Goal != after.Goal {
		ch = append(ch, "goal")
	}
	if !strsEq(before.Labels, after.Labels) {
		ch = append(ch, "labels")
	}
	if !before.Meta.Equal(after.Meta) {
		ch = append(ch, "meta")
	}
	if !strsEq(before.Deps, after.Deps) {
		ch = append(ch, "deps")
	}
	if (before.Closed == nil) != (after.Closed == nil) {
		ch = append(ch, "closed")
	}
	if before.Anchor != after.Anchor {
		ch = append(ch, "anchor")
	}
	if before.Successor != after.Successor {
		ch = append(ch, "successor")
	}
	if !timeEq(before.Activated, after.Activated) {
		ch = append(ch, "activated")
	}
	if before.Lane != after.Lane {
		ch = append(ch, "lane")
	}
	return ch
}

// anchorTag marks an epic row with its day — the one date a session orienting
// on the epic needs before anything else, so it rides the `epic ls` and `brief`
// rows rather than waiting for `epic show`.
func anchorTag(e *core.Epic) string {
	if e.Anchor == "" {
		return ""
	}
	return "anchor " + e.Anchor
}

// successorTag marks an epic row with the epic that comes after it — the one
// `epic done` will name, past the closed ones — beside the day, so a session reads
// the queue off `epic ls`. A plan that leads to no work gets no tag: `epic done`
// proposes nothing there either.
func successorTag(s *app.ResolvedSuccessor) string {
	if !s.Ahead() {
		return ""
	}
	return "→ then " + s.ID
}

// anchorMoveRow is one follower's line in a move's preview and report: the
// task as a task (id, lane, title) and each date it moves before → after, the
// start first, in the board's calendar.
func anchorMoveRow(a *app.App, m app.TaskMove) string {
	var row strings.Builder
	row.WriteString(fmt.Sprintf("  %s  [%s] %s", m.ID, m.Lane, m.Title))
	for _, d := range []struct {
		word string
		move *app.DateMove
	}{{"start", m.StartMove}, {"due", m.DueMove}} {
		if d.move != nil {
			row.WriteString(fmt.Sprintf("  %s %s → %s", d.word, calendarMinute(a, d.move.From), calendarMinute(a, d.move.To)))
		}
	}
	return row.String()
}

// calendarMinute is a date as a row prints it: to the minute, in the board's
// calendar.
func calendarMinute(a *app.App, t time.Time) string {
	return t.In(a.Calendar()).Format("2006-01-02 15:04")
}

// anchorDelta renders the day change: `2026-11-21 → 2026-11-28 (+7d)`.
func anchorDelta(p *app.AnchorPlan) string {
	return fmt.Sprintf("%s → %s (%+dd)", p.From, p.To, p.Days)
}

// emitAnchorPreview renders an `epic set --anchor` move without performing it
// — the selection-preview contract: JSON is {dry_run: true, anchor_move: <plan>}
// (an OBJECT, told from the applied envelope by dry_run), human mode lists
// every follower's old → new dates, the done ones kept, and names the re-run.
func emitAnchorPreview(a *app.App, p *app.AnchorPlan, pending []string) {
	if jsonMode() {
		o := map[string]any{"dry_run": true, "anchor_move": p}
		if len(pending) > 0 {
			o["pending_flags"] = pending
		}
		emitObject(o)
		return
	}
	fmt.Fprintf(out, "would move %d follower(s) of %s: anchor %s\n", len(p.Moves), p.Epic, anchorDelta(p))
	for _, m := range p.Moves {
		fmt.Fprintln(out, anchorMoveRow(a, m))
	}
	printAnchorKept(p)
	if len(pending) > 0 {
		fmt.Fprintf(out, "also pending, applied with --yes: --%s\n", strings.Join(pending, ", --"))
	}
	fmt.Fprintln(out, "re-run with --yes to apply")
}

// printAnchorReport is the human tail of an applied `epic set --anchor` /
// `--clear-anchor`: what the day did to the followers, after the `<id>
// <title>` line. A first set and a same-day set say so in one line; a move
// lists every row it wrote (the preview's rows, now past tense); a clear
// discloses the followers left pointing at an epic with no day. JSON carries
// the same plan under the envelope's `anchor_move` key, so this prints nothing
// there.
func printAnchorReport(a *app.App, p *app.AnchorPlan) {
	if jsonMode() {
		return
	}
	switch {
	case p.To == "":
		if p.From == "" {
			fmt.Fprintln(out, "no anchor (unchanged)")
		} else {
			fmt.Fprintf(out, "anchor cleared (was %s)\n", p.From)
		}
		if n := len(p.Followers); n > 0 {
			fmt.Fprintf(errOut, "note: %d task(s) still follow %s, which now has no day — lint warns anchor-unset until they are re-pointed or cleared: furrow set -q 'follows:%s' --all-repos --clear-follows --yes\n", n, p.Epic, p.Epic)
		}
	case p.From == "":
		fmt.Fprintf(out, "anchor %s\n", p.To)
	case p.From == p.To:
		fmt.Fprintf(out, "anchor %s (unchanged)\n", p.To)
	default:
		fmt.Fprintf(out, "anchor %s: moved %d follower(s)\n", anchorDelta(p), len(p.Moves))
		for _, m := range p.Moves {
			fmt.Fprintln(out, anchorMoveRow(a, m))
		}
		printAnchorKept(p)
	}
}

// printAnchorKept names the done followers a move left alone — a write never
// narrows silently, and "kept" is a narrowing the reader must be able to see.
func printAnchorKept(p *app.AnchorPlan) {
	if n := len(p.Kept); n > 0 {
		fmt.Fprintf(out, "  %d done follower(s) keep their dates (history): %s\n", n, strings.Join(p.Kept, ", "))
	}
}
