// `brief`: the session-start read, human and JSON. The band order (due first,
// then the epic header, then next) is the contract CLAUDE.md documents —
// reorder nothing here without the doc.

package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// epicRevisitCounts is the revisit summary's four epic-level keys, labeled as
// the JSON spells them, in one order (epicCountsLine, brief's `epics:` line, is
// built from it). EVERY epic key the summary counts must appear here, or the
// line leaves out a signal the JSON counts. Two renderers carried the list, one
// without that warning (t-3tq4).
func epicRevisitCounts(sum app.RevisitSummary) []struct {
	label string
	ids   []string
} {
	return []struct {
		label string
		ids   []string
	}{
		{"epic-all-done", sum.EpicAllDone}, {"epic-stuck", sum.EpicStuck}, {"epic-stale", sum.EpicStale},
		{"epic-dep-done", sum.EpicDepDone},
	}
}

// epicCountsLine is brief's `epics: N epic-all-done, M epic-stuck` line, in the
// summary's key order and only the non-zero keys; "" when no epic signal fired.
func epicCountsLine(sum app.RevisitSummary) string {
	var parts []string
	for _, c := range epicRevisitCounts(sum) {
		if len(c.ids) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", len(c.ids), c.label))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "epics: " + strings.Join(parts, ", ")
}

// staleWaitingNote says how many stale tasks brief's `revisit:` count leaves
// out, led by sep; "" when it leaves out none. `furrow revisit` lists those
// tasks too: without the note the two counts cannot be reconciled (measured:
// `36 stale` on the line, 89 in the read).
func staleWaitingNote(sep string, sum app.RevisitSummary) string {
	if sum.StaleWaiting == 0 {
		return ""
	}
	return fmt.Sprintf("%s%d more in epics waiting their turn", sep, sum.StaleWaiting)
}

// briefView is the JSON shape for `furrow brief` — the one-shot session-orient
// read. Each section keeps the shape of the command it summarizes: next
// entries are show's taskView (task + `body`), blocked entries carry ls's
// blocked_by, revisit is sync's summary with every list there. next_total is
// the uncapped actionable count and blocked_total the all-open-lanes blocked
// count, so neither the -n cap nor the next-lane band silently hides its own
// size.
type briefView struct {
	Repo string `json:"repo"`
	// active_epics is the epic(s) in the active lane, which next scopes to ([], never
	// null); epics_declared tells the two empty cases apart (false = the board
	// has no epics and the scope discipline is off; true = empty means nothing
	// active, so next is deliberately empty). Under -e it is the epic named,
	// which next reads whatever its lane. Not `active`: that key is an
	// epic's own bool.
	Active        []epicView `json:"active_epics"`
	EpicsDeclared bool       `json:"epics_declared"`
	// successor_resolved is the plan a closed epic left when nothing is active
	// — the declared successor that can simply be activated now, the object
	// `epic show` and `epic done` carry under the same key; omitted when an epic
	// is active or no declaration resolves (app.BriefData.Successor).
	ResolvedSuccessor *successorRow `json:"successor_resolved,omitempty"`
	// due_now is what has come due — {overdue, today}, each an ls row (task +
	// actionable/blocked_by). It leads the object because it leads the printed
	// dashboard, and struct order IS key order; omitted entirely when nothing
	// is due. Not `due`: that key is a task's own date.
	Due *briefDueView `json:"due_now,omitempty"`
	// start_passed is the tasks whose start has passed with nobody having begun
	// them, longest first, each a due_now row ([], never null). A task due_now
	// holds is not here: it is reported once, for its deadline.
	StartPassed []briefDueRowView `json:"start_passed"`
	Next        []taskView        `json:"next"`
	NextTotal   int               `json:"next_total"`
	// next_hidden is what -n dropped, per lane in [lanes].order with the ids,
	// and omitted when the cap did not bite — next_total says how many, this
	// says WHAT: the lane order puts in-progress after ready, so the cap
	// structurally drops the work already in flight first, and a session must
	// see "1 in-progress hidden" to know not to start a second task; the ids
	// are what let it match a hidden row against the due band without a
	// second read (four drills in one run re-ran `next` for that, t-fsvt).
	NextHidden []hiddenLaneView `json:"next_hidden,omitempty"`
	// delegated is every task delegated to this read's repo — worked here,
	// belonging to another repo — in any open lane (blocked_total's set),
	// whatever its epic ([], never null; empty too on a read of the whole
	// board). next hands out the
	// actionable ones after the focus; this is the whole list, which neither
	// -n nor a lane hides.
	Delegated []briefDelegatedView `json:"delegated"`
	Blocked   []briefBlockedView   `json:"blocked"`
	// blocked_total is the blocked count across every OPEN lane in the same
	// scope — the next_total pattern applied to a lane filter rather than a cap,
	// so `blocked: []` can never read as "nothing on this board is stuck".
	BlockedTotal int              `json:"blocked_total"`
	Revisit      briefRevisitView `json:"revisit"`
	Drafts       int              `json:"drafts"`
	// lint mirrors sync's ride-along: omitted when clean, error counts by code
	// otherwise.
	Lint *app.LintErrorSummary `json:"lint,omitempty"`
}

// briefRevisitView is app.RevisitSummary with every list there, [] when nothing
// has the signal: sync reports only the signals that fired, while brief always
// shows the section, so a reader can index any list without a nil check (the
// rule of briefDueView). The fields are RevisitSummary's, tags apart — the
// conversion in toBriefRevisitView stops compiling when one is added there alone.
type briefRevisitView struct {
	Stale        []string `json:"stale"`
	EpicAllDone  []string `json:"epic-all-done"`
	EpicStuck    []string `json:"epic-stuck"`
	EpicStale    []string `json:"epic-stale"`
	EpicDepDone  []string `json:"epic-dep-done"`
	StaleWaiting int      `json:"-"`
}

func toBriefRevisitView(sum app.RevisitSummary) briefRevisitView {
	v := briefRevisitView(sum)
	for _, ids := range []*[]string{&v.Stale, &v.EpicAllDone, &v.EpicStuck, &v.EpicStale, &v.EpicDepDone} {
		if *ids == nil {
			*ids = []string{}
		}
	}
	return v
}

// briefDueView is brief's due section: the promises that have arrived. Both
// arrays are always present ([] never null) whenever the section is emitted at
// all, so a reader can index them without a nil check.
type briefDueView struct {
	Overdue []briefDueRowView `json:"overdue"`
	Today   []briefDueRowView `json:"today"`
}

// briefDelegatedView is one delegated row: the ls row (the task with
// actionable / blocked_by) plus epic_title, the title of the epic it is filed
// under — another repo's epic, which no other section of this read names.
// Null for an unfiled task.
type briefDelegatedView struct {
	listItemView
	EpicTitle *string `json:"epic_title"`
}

// briefDueRowView is one row of due_now or start_passed: the ls row plus outside_next — why `next`
// cannot hand this task out under the read's scope (`assignee-repo …`,
// `repo …`, `draft`, `epic …`, `unfiled`; see app.BriefData.OutsideNext) — the fact the human
// band's `outside next:` tag carried alone. Null when next can reach it.
type briefDueRowView struct {
	listItemView
	OutsideNext *string `json:"outside_next"`
}

// toBriefDueView converts the app summary, or returns nil when nothing is due —
// which is what keeps the `due` key off a dateless board's brief.
func toBriefDueView(d app.DueSummary, outside map[string]string) *briefDueView {
	if d.NoDue() {
		return nil
	}
	return &briefDueView{Overdue: briefDueRows(d.Overdue, outside), Today: briefDueRows(d.Today, outside)}
}

func briefDueRows(items []app.ListItem, outside map[string]string) []briefDueRowView {
	rows := make([]briefDueRowView, 0, len(items))
	for _, it := range items {
		rows = append(rows, briefDueRowView{listItemView: toListItemView(it), OutsideNext: orNull(outside[it.Task.ID])})
	}
	return rows
}

// hiddenLaneView is one next_hidden row: the lane, how many rows the cap
// dropped from it, and their ids in canonical order — count beside ids, the
// stats window's {created, created_ids} shape, so a consumer that only
// tallies keeps its integer and one that needs to name a row has it.
type hiddenLaneView struct {
	Lane  string   `json:"lane"`
	Count int      `json:"count"`
	IDs   []string `json:"ids"`
}

// briefBlockedView is a brief blocked entry: the task plus what is in the way.
// The row is embedded — listItemView's warning applies.
type briefBlockedView struct {
	taskRow
	BlockedBy []string `json:"blocked_by"`
}

// printBrief renders the session-orient read: JSON/NDJSON as one object (the
// single-object command convention), human mode as a compact dashboard WITHOUT
// bodies (prose is --json's payload for agents; a human runs `show`).
func printBrief(a *app.App, b *app.BriefData, scope string) {
	if jsonMode() {
		emitObject(briefJSON(b, scope))
		return
	}
	if scope != "" {
		fmt.Fprintf(out, "repo: %s\n", scope)
	}
	// Lanes pad to the longest the board declares, so every band's lane
	// column lines up and none overflows a guessed width.
	wLane := maxWidth(a.Cfg.Lanes)
	printBriefDue(a, b, wLane)
	printBriefEpics(a, b)
	// The header names what the cap dropped, by lane: "3/5" alone reads as
	// "three of the same", while "1 in-progress" below the fold is the one
	// row a session must not overlook.
	fmt.Fprintf(out, "next (%d/%d%s):\n", len(b.Next), b.NextTotal, hiddenByLane(b.NextHidden))
	if len(b.Next) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	// The band carries no date (the due band above is where those land) but it
	// does carry the repeat tag: a rule has no band of its own, and this is the
	// row a session actually closes.
	for _, it := range b.Next {
		row := fmt.Sprintf("  ★ %s  %s %s", it.Task.ID, pad(it.Task.Lane, wLane), it.Task.Title)
		fmt.Fprintln(out, withTags(row, repeatTag(&it.Task)))
	}
	// What the cap dropped, one row per lane under the picks: the ids stay
	// off the header (a board with sixty actionable tasks would push it past
	// five hundred bytes) and are never truncated (a "+N more" tail would
	// send the reader straight back to `next` for the one id it hides).
	for _, h := range b.NextHidden {
		fmt.Fprintf(out, "  … %s: %s\n", h.Lane, strings.Join(h.IDs, ", "))
	}
	printBriefDelegated(b, wLane)
	// The band names its own lanes and the all-open-lanes count beside them: a
	// bare "blocked (0)" once read as "nothing is stuck" on a board where most
	// open work was waiting on a dep outside these lanes.
	fmt.Fprintf(out, "blocked (%d in %s / %d in all open lanes):\n",
		len(b.Blocked), strings.Join(a.Cfg.NextLanes, "+"), b.BlockedTotal)
	if len(b.Blocked) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	for _, it := range b.Blocked {
		// The tag sits before the ← edge, as it does on a tree node: the arrow
		// terminates the row.
		row := withTags(fmt.Sprintf("  · %s  %s %s", it.Task.ID, pad(it.Task.Lane, wLane), it.Task.Title), repeatTag(&it.Task))
		fmt.Fprintf(out, "%s  ← %s\n", row, strings.Join(it.BlockedBy, ", "))
	}
	// The task counts on the `revisit:` line, the epic counts on their own
	// `epics:` line — what `furrow revisit --epics` lists.
	fmt.Fprintf(out, "revisit: %d stale", len(b.Revisit.Stale))
	if note := staleWaitingNote("", b.Revisit); note != "" {
		fmt.Fprintf(out, " (%s)", note)
	}
	fmt.Fprintln(out)
	if l := epicCountsLine(b.Revisit); l != "" {
		fmt.Fprintln(out, l)
	}
	fmt.Fprintf(out, "drafts: %d\n", b.Drafts)
	if b.Lint.Errors > 0 {
		fmt.Fprintln(out, lintLine(b.Lint))
	}
}

// briefJSON is brief's machine value — the same sections as the human
// dashboard, with the nil-slice rule applied where the human arm prints
// nothing.
func briefJSON(b *app.BriefData, scope string) briefView {
	plan := b.Successor
	if plan != nil && plan.Reason != "" {
		plan = nil // the key promises an epic that can be opened; revisit.epic_all_done lists this one
	}
	v := briefView{
		Repo:              scope,
		Active:            make([]epicView, 0, len(b.Active)),
		EpicsDeclared:     b.EpicsDeclared,
		ResolvedSuccessor: rowOrNull(plan, newSuccessorRow),
		Next:              make([]taskView, 0, len(b.Next)),
		NextTotal:         b.NextTotal,
		BlockedTotal:      b.BlockedTotal,
		Due:               toBriefDueView(b.Due, b.OutsideNext),
		StartPassed:       briefDueRows(b.Due.StartPassed, b.OutsideNext),
		Delegated:         make([]briefDelegatedView, 0, len(b.Delegated)),
		Blocked:           make([]briefBlockedView, 0, len(b.Blocked)),
		Revisit:           toBriefRevisitView(b.Revisit),
		Drafts:            b.Drafts,
		Lint:              lintPtr(b.Lint),
	}
	for _, it := range b.Active {
		v.Active = append(v.Active, toEpicView(it))
	}
	for _, it := range b.Next {
		v.Next = append(v.Next, taskView{taskRow: newTaskRow(it.Task), Body: it.Body})
	}
	for _, h := range b.NextHidden {
		v.NextHidden = append(v.NextHidden, hiddenLaneView{Lane: h.Lane, Count: len(h.IDs), IDs: h.IDs})
	}
	for _, it := range b.Delegated {
		v.Delegated = append(v.Delegated, briefDelegatedView{listItemView: toListItemView(it.ListItem), EpicTitle: orNull(it.EpicTitle)})
	}
	for _, it := range b.Blocked {
		blockedBy := it.BlockedBy
		if blockedBy == nil {
			blockedBy = []string{}
		}
		v.Blocked = append(v.Blocked, briefBlockedView{taskRow: newTaskRow(it.Task), BlockedBy: blockedBy})
	}
	return v
}

// printBriefDue is the date bands, the ones that lead: what is due, the one
// section that expires, then what is past its start date.
func printBriefDue(a *app.App, b *app.BriefData, wLane int) {
	// On a board with epics each band says it is not scoped to the focus the
	// next band obeys: a due-today task outside the active epic appears here
	// and not below, and a drill session read the two bands as one scope
	// (t-kvsa). A board with no epics has no focus to differ from, and under -e
	// the bands hold that epic's members alone.
	scopeNote := ""
	if b.EpicsDeclared && b.Epic == "" {
		scopeNote = ", every epic"
	}
	// Each is printed only when there is something to say — an empty band every
	// session would train the eye to skip the place the dates land.
	if !b.Due.NoDue() {
		fmt.Fprintf(out, "due (%d%s):\n", b.Due.Total(), scopeNote)
		for _, it := range b.Due.Overdue {
			row := fmt.Sprintf("  ! %s  %s %s  (overdue %s)", it.Task.ID, pad(it.Task.Lane, wLane), it.Task.Title, calendarTime(a, *it.Task.Due))
			fmt.Fprintln(out, withTags(row, repeatTag(&it.Task), outsideNextTag(b, it.Task.ID)))
		}
		for _, it := range b.Due.Today {
			row := fmt.Sprintf("  · %s  %s %s  (today %s)", it.Task.ID, pad(it.Task.Lane, wLane), it.Task.Title, calendarTime(a, *it.Task.Due))
			fmt.Fprintln(out, withTags(row, repeatTag(&it.Task), outsideNextTag(b, it.Task.ID)))
		}
	}
	if len(b.Due.StartPassed) > 0 {
		fmt.Fprintf(out, "start passed (%d%s):\n", len(b.Due.StartPassed), scopeNote)
		for _, it := range b.Due.StartPassed {
			row := fmt.Sprintf("  · %s  %s %s  (start %s)", it.Task.ID, pad(it.Task.Lane, wLane), it.Task.Title, calendarTime(a, *it.Task.Start))
			fmt.Fprintln(out, withTags(row, repeatTag(&it.Task), outsideNextTag(b, it.Task.ID)))
		}
	}
}

// printBriefDelegated is the delegated band: the tasks another repo handed
// to this checkout, in any open lane. Printed only when there is one — most checkouts
// are handed nothing, and a band that is empty every session trains the eye
// past it (the due band's rule). ★ marks a row next can hand out now, as in
// the next band; each row ends with where the task belongs, as a table row
// tags it, and the epic it is filed under in the due band's words, since both
// are another repo's.
func printBriefDelegated(b *app.BriefData, wLane int) {
	if len(b.Delegated) == 0 {
		return
	}
	fmt.Fprintf(out, "delegated (%d):\n", len(b.Delegated))
	for _, it := range b.Delegated {
		glyph := "·"
		if it.Actionable {
			glyph = "★"
		}
		belongs := ""
		if len(it.Task.Repos) > 0 {
			belongs = "(" + strings.Join(it.Task.Repos, ",") + ")"
		}
		box := "unfiled"
		if it.Task.Epic != "" {
			box = strings.TrimSpace("epic " + it.Task.Epic + " " + it.EpicTitle)
		}
		row := fmt.Sprintf("  %s %s  %s %s", glyph, it.Task.ID, pad(it.Task.Lane, wLane), it.Task.Title)
		fmt.Fprintln(out, withTags(row, belongs, box, repeatTag(&it.Task)))
	}
}

// printBriefEpics is the focus header: which epic `next` is scoped to (the one
// -e names, in any lane), or the fact that none is.
func printBriefEpics(a *app.App, b *app.BriefData) {
	// The focus header, only on a participating board: which epic `next` is
	// scoped to — or the fact that none is, which is WHY next holds no plan
	// (the tasks assigned to the repo are all it has).
	if b.EpicsDeclared {
		mistake := a.EpicLanesMistake()
		switch {
		case len(b.Active) > 0:
		case mistake != "":
			// Before the plan: the move it names is refused too.
			fmt.Fprintf(out, "epic: (unknown — %s, so furrow cannot tell which epic is active; %s)\n", mistake, fixEpicLanes)
		case b.Successor != nil:
			closed := "closed"
			if !b.SuccessorPlanned.IsZero() {
				closed += " " + calendarTime(a, b.SuccessorPlanned)
			}
			then := fmt.Sprintf(": `furrow epic move %s %s`", b.Successor.ID, core.ShellQuote(a.EpicLanes().Active))
			switch {
			case b.SuccessorWork != "":
				then += ", and " + b.SuccessorWork
			case b.Successor.Reason == app.SuccessorAllDone:
				then = ", and is finished — " + b.Successor.Finished
			}
			fmt.Fprintf(out, "epic: (none active — %s %q was declared to follow %s, %s%s)\n",
				b.Successor.ID, b.Successor.Title, b.Successor.DeclaredBy, closed, then)
		case b.Unheld != "":
			fmt.Fprintf(out, "epic: (none active — %s)\n", b.Unheld)
		default:
			fmt.Fprintf(out, "epic: (none active — next has no focus until `furrow epic move <id> %s`; pick with `furrow epic ls`)\n", core.ShellQuote(a.EpicLanes().Active))
		}
		for _, it := range b.Active {
			mark, lane := "▶ ", ""
			if !it.Epic.IsActive(a.EpicLanes()) { // -e named it
				mark, lane = "", epicLaneTag(&it.Epic)
			}
			line := fmt.Sprintf("epic: %s%s  %d/%d  %s%s", mark, it.Epic.ID, it.Progress.Done, it.Progress.Total, it.Epic.Title, lane)
			if it.Stuck {
				line += stuckMark
			}
			if len(it.OpenDeps) > 0 {
				line += "  ⏳ waits: " + strings.Join(it.OpenDeps, ", ")
			}
			if it.Waiting != nil {
				line += "  " + waitingUntil(a, it.Waiting)
			}
			fmt.Fprintln(out, withTags(line, anchorTag(&it.Epic), successorTag(it.Successor)))
		}
	}
}

// hiddenByLane renders next_hidden for the band header: "" when the cap did
// not bite, else " — N hidden by -n: 1 ready, 1 in-progress" in lane order.
// The ids are the … rows under the band, not the header's.
func hiddenByLane(hidden []app.HiddenLane) string {
	if len(hidden) == 0 {
		return ""
	}
	total := 0
	parts := make([]string, 0, len(hidden))
	for _, h := range hidden {
		total += len(h.IDs)
		parts = append(parts, fmt.Sprintf("%d %s", len(h.IDs), h.Lane))
	}
	return fmt.Sprintf(" — %d hidden by -n: %s", total, strings.Join(parts, ", "))
}

// outsideNextTag marks a due row next cannot hand out with the scope that keeps
// it out (App's outsideNext): the band ignores the epic focus and the board's
// repo scope while next obeys both, and a pick the band offered that next never
// listed read as a contradiction until the row said why (t-b8dg,
// furrow-usage-example drill 7 orient#4). Rows next can reach stay unmarked.
func outsideNextTag(b *app.BriefData, id string) string {
	if why := b.OutsideNext[id]; why != "" {
		return "outside next: " + why
	}
	return ""
}
