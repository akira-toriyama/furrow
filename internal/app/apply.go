package app

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// ApplyMode is when directives are applied: at PR open or PR merge. A
// directive's lane is applied only at merge; open at most nudges the task to
// the open lane (ApplyDirectives has the rule), so `done` closes only at merge.
type ApplyMode string

const (
	OnOpen  ApplyMode = "open"
	OnMerge ApplyMode = "merge"
)

// DefaultOpenLane is the lane a task is nudged to when a PR doing its work is
// opened. It is overridable (--open-lane) for non-default lane schemes.
const DefaultOpenLane = "in-progress"

// DirectiveKeyword is the one keyword a directive line starts with. There is
// no second spelling: a task's lane was `status` until schema v13 and the
// footer was named for it, and the old keyword is not read.
const DirectiveKeyword = "SetLane-task"

// directive is one `SetLane-task:` line parsed from PR/commit text. Link is
// the first token verbatim (a body-file URL or a bare id); ID is the task id
// pulled out of it; Lane is the optional merge-target lane (empty = annotate
// only, the GTD "just referenced" case). Unreadable marks a line that has a
// directive's shape and is not one (directiveShape); it carries Raw alone, and
// Words when its fault is more words than a task and a lane. So does a line in a
// code block or a comment, whose In says which: it is not a directive whatever it
// says.
type directive struct {
	Link       string
	ID         string
	Lane       string
	Raw        string
	Unreadable bool
	Words      []string    // what follows the colon, when it is too much
	Line       int         // 1-based
	In         core.Region // "" outside code and comments
	OpenedAt   int         // the line that opens In when nothing closes it, else 0
}

var (
	// directiveShape matches a line that reads as a directive to its author: a
	// first word that starts with `Set` and contains `-task`, then a colon
	// (tolerant of leading markdown list/quote markers, case-insensitive). It
	// captures the word, the blanks before the colon and the rest. Only the
	// word DirectiveKeyword with the colon directly after it, a task named and
	// at most a lane after that IS a directive; every other match is reported,
	// not skipped. The words after the lane used to be dropped, so
	// `SetLane-task: <id> done but not yet` closed the task. A misspelt
	// keyword used to match nothing at all, so the apply said "no directives
	// found", exited 0, and the PR merged with its task left where it was.
	directiveShape = regexp.MustCompile(`(?i)^[ \t>*-]*(Set[^\s:]*-task[^\s:]*)([ \t]*):[ \t]*(.*?)[ \t]*$`)
	// idFromLink pulls the body-file stem out of a .../bodies/<id>.md link. It is
	// prefix-agnostic (does not assume "t-") since the store owns the id format.
	idFromLink = regexp.MustCompile(`/bodies/([A-Za-z0-9_-]+)\.md`)
)

// parseDirectives extracts every directive-shaped line from arbitrary text (a
// PR body, a commit message), in the order written. The id is taken from a
// /bodies/<id>.md link, else the first token verbatim (a bare id). A line
// that does not start with `Set` is prose and is never looked at. A line is
// looked at without the HTML comments in it.
func parseDirectives(text string) []directive {
	var out []directive
	for _, part := range core.TextParts(text) {
		m := directiveShape.FindStringSubmatch(part.Text)
		if m == nil {
			continue
		}
		d := directive{Raw: strings.TrimSpace(m[0]), Line: part.Line, In: part.Region, OpenedAt: part.OpenedAt}
		if d.In != core.RegionProse {
			out = append(out, d)
			continue
		}
		fields := strings.Fields(m[3])
		if !strings.EqualFold(m[1], DirectiveKeyword) || m[2] != "" || len(fields) == 0 {
			d.Unreadable = true
			out = append(out, d)
			continue
		}
		if len(fields) > 2 {
			d.Unreadable, d.Words = true, fields
			out = append(out, d)
			continue
		}
		d.Link = fields[0]
		if len(fields) == 2 {
			d.Lane = fields[1]
		}
		if sm := idFromLink.FindStringSubmatch(fields[0]); sm != nil {
			d.ID = sm[1]
		} else {
			d.ID = fields[0]
		}
		out = append(out, d)
	}
	return out
}

// ApplyOutcome is what happened for one directive (one row of JSON output).
type ApplyOutcome struct {
	// ID is the task the directive names. A line that has a directive's shape
	// and is not one names no task: its outcome has no id, and its message
	// quotes the line.
	ID     string `json:"id,omitempty"`
	Lane   string `json:"lane,omitempty"` // the directive's merge-target lane
	Action string `json:"action"`         // moved | annotated | skipped | error
	To     string `json:"to,omitempty"`   // the task's lane after a lane-naming directive: moved to, or stayed in
	Note   string `json:"note,omitempty"` // body line appended (if any)
	// A failed directive (Action == error) is reported the way a failed
	// command is: the error's kind to branch on, its message to read, and the
	// exit code that error would have been on its own.
	Kind  string `json:"kind,omitempty"`
	Error string `json:"message,omitempty"`
	Code  int    `json:"exit,omitempty"`
	// Candidates carries the concrete alternatives when a directive's error
	// almost resolved (an unknown lane → the configured lanes), so an agent
	// triaging a batch branches on the array rather than regexing the message.
	Candidates []string `json:"candidates,omitempty"`
	// Repeat is the series report when this directive CLOSED a recurring task —
	// the same shape `done` puts on its envelope. Without it the CI that closes a
	// task on merge would create the next occurrence and say nothing, and the
	// only trace would be a task appearing out of nowhere in someone's next sync.
	Repeat *RepeatReport `json:"repeat_report,omitempty"`
	// WillRepeat is a DRY-RUN close's Repeat folded to a flag: the close the
	// fork ran minted an occurrence. A dry run never carries Repeat — the id the
	// fork drew is not the id the real apply will draw — but reporting the close
	// as a plain lane move hid that a task is coming. It is the close's own
	// answer, not "does this shard carry a rule": a bounded series' last
	// occurrence carries one and creates nothing.
	WillRepeat bool `json:"will_repeat,omitempty"`
	// WillComplete is its other half: a DRY-RUN close that ended the series
	// (Repeat.Completed). Without it a machine cannot tell the last occurrence
	// of a series from a task that never repeated, since both would carry
	// neither key.
	WillComplete bool `json:"will_complete,omitempty"`
	// Kept is why a directive naming a lane deliberately left its task where it
	// was (one of the Kept* reasons; empty = nothing was held back). Without it a
	// kept directive read as "annotated", indistinguishable from a lane-less
	// footer, and the footer's author could not tell their lane was not applied.
	Kept string `json:"kept_reason,omitempty"`
}

// Kept reasons — a closed set; ApplyDirectives has the rule each one names.
// They are expected states, not failures: an outcome carrying one is never an
// error and sets no exit code.
const (
	// KeptTaskTerminal: the task is in a terminal lane and is not reopened —
	// open does not nudge it, and merge does not move it to a non-terminal
	// target (a terminal target still applies).
	KeptTaskTerminal = "task-terminal"
	// KeptTargetBeforeOpenLane: at open, the merge target precedes the open lane
	// in [lanes].order — the PR is not the task's work.
	KeptTargetBeforeOpenLane = "target-before-open-lane"
	// KeptTargetParked: at open, the merge target is a parked lane (terminal,
	// not the done lane) — the PR is not the task's work.
	KeptTargetParked = "target-parked"
)

// ApplyResult is the full report — the JSON output of `furrow apply`. DryRun
// marks a preview (PreviewDirectives): the apply ran with its writes absorbed,
// so the outcomes are the real apply's, write-time refusals included, with
// Repeat folded to WillRepeat/WillComplete. It is omitted (not false) on a
// real apply so the report's shape is byte-identical to what it was before
// previews existed.
type ApplyResult struct {
	On       string         `json:"on"`
	Ref      string         `json:"ref,omitempty"`
	DryRun   bool           `json:"dry_run,omitempty"`
	Outcomes []ApplyOutcome `json:"outcomes"`
	// Unread is every line that has a directive's shape and stands in a closed
	// code block or HTML comment: an example, or a footer put there by
	// mistake. It is no outcome, because the example is what a PR that
	// explains the footer holds; without it, the mistake was the PR that
	// merges and closes nothing with no trace.
	Unread []UnreadLine `json:"unread"`
}

// UnreadLine is one directive-shaped line that was not read as a directive.
type UnreadLine struct {
	// Not "line": that key is a string in attach's envelope.
	Line   int         `json:"line_number"` // 1-based, in the text given
	Text   string      `json:"text"`
	Inside core.Region `json:"inside"`
}

// WorstCode returns the most severe per-directive exit code, so the CLI can exit
// non-zero when any directive failed while still having applied the valid ones.
func (r ApplyResult) WorstCode() int {
	worst := int(core.CodeOK)
	for _, o := range r.Outcomes {
		if o.Code > worst {
			worst = o.Code
		}
	}
	return worst
}

// ApplyDirectives parses SetLane-task directives from text and applies them to
// the store per mode. A directive's lane is its task's MERGE TARGET — where the
// task should be once the PR lands; no lane = annotate only:
//
//   - OnMerge moves the task to the target, except that a task in a terminal
//     lane is not reopened: a non-terminal target leaves it where it is,
//     annotated and reported Kept (KeptTaskTerminal) — the measured case is a
//     task closed by hand before its PR merged and reopened by the footer's
//     `in-progress`. A terminal target still applies, so a `done` footer closes
//     a task parked in waiting or icebox while the PR was open.
//   - OnOpen nudges a non-terminal task to openLane (default in-progress) only
//     when the target says the PR is the task's work: the done lane, or a
//     non-terminal lane at or after openLane in [lanes].order. Any other target
//     (a lane before openLane, or a parked lane) is annotated and reported Kept —
//     the measured case is a spin-off PR whose `backlog` footer started a backlog
//     task. A terminal task is never nudged. The target itself is never applied
//     at open, so `done` closes a task only at merge.
//
// Every decision reads only the board's config ([lanes].order, .terminal,
// .done and openLane); no lane name is special-cased.
//
// A line in a fenced code block or an HTML comment is not read, and is listed in
// Unread. Where nothing closes the block or the comment, the page shows the
// rest of the text as code, or not at all, and the author most likely lost a
// closing line above a real footer. Reading that line could close an example's
// task, and passing over it could leave the real one open, so it is neither:
// it is a failed directive that names the line to close.
//
// When ref is non-empty each touched task gets a one-line body annotation
// recording the ref + event, deduped by exact line so re-runs are idempotent.
// Validation (an unknown id or lane, a line that has a directive's shape and
// is not one) is per-directive and non-fatal: invalid directives are reported
// with a non-zero Code while valid ones still apply. A returned error is
// reserved for IO failures (the store layer).
func (a *App) ApplyDirectives(text, ref string, mode ApplyMode, openLane string) (ApplyResult, error) {
	return a.applyDirectives(text, ref, mode, openLane)
}

// PreviewDirectives is ApplyDirectives run on a preview fork (previewFork), so
// a write-time refusal — a refused close, a board that needs
// `furrow upgrade` — is the outcome the real apply records, never a projected
// "moved"; a second copy of the apply's rules is what let them diverge. It is
// the local gate a PR author runs BEFORE `gh pr create`, where the CI apply is
// non-blocking and a bad footer is otherwise noticed only after the merge did
// not move the lane. The verdict is as of the preview: whether a bounded rule
// repeats or completes can change before the apply.
func (a *App) PreviewDirectives(text, ref string, mode ApplyMode, openLane string) (ApplyResult, error) {
	res, err := a.previewFork().applyDirectives(text, ref, mode, openLane)
	res.DryRun = true
	for i := range res.Outcomes {
		if o := &res.Outcomes[i]; o.Repeat != nil {
			o.WillRepeat, o.WillComplete = o.Repeat.Created != nil, o.Repeat.Completed
			o.Repeat = nil
		}
	}
	return res, err
}

func (a *App) applyDirectives(text, ref string, mode ApplyMode, openLane string) (ApplyResult, error) {
	if openLane == "" {
		openLane = DefaultOpenLane
	}
	res := ApplyResult{On: string(mode), Ref: ref, Outcomes: []ApplyOutcome{}, Unread: []UnreadLine{}}

	// ONE snapshot for every directive's lookup. A per-directive load answered
	// "task not found" for ANY load failure — a board newer than this binary
	// read as six missing tasks instead of schema-too-new — and a task that
	// vanished between the existence probe and the fetch aborted the whole
	// run with the per-directive miss (t-xypx). The writes below still load
	// for themselves, as every mutator does, and applyOne puts the task it
	// moved back into the snapshot: a second directive for that task decides
	// from the lane the first one left it in, not from the one it had before.
	idx, err := a.load()
	if err != nil {
		return res, err
	}
	for _, d := range parseDirectives(text) {
		if d.In != core.RegionProse && d.OpenedAt == 0 {
			res.Unread = append(res.Unread, UnreadLine{Line: d.Line, Text: d.Raw, Inside: d.In})
			continue
		}
		d.ID = idx.ResolveID(d.ID)
		out := ApplyOutcome{ID: d.ID, Lane: d.Lane, Action: "skipped"}

		t, i := idx.Find(d.ID)
		switch {
		case d.OpenedAt != 0:
			region, closer := "code block", "closing fence"
			if d.In == core.RegionComment {
				region, closer = "HTML comment", "`-->`"
			}
			fail(&out, core.Validationf("", "line %d, %q, was not read and moved no task: it is inside the %s that starts on line %d and never ends — add the %s, or move the footer above line %d", d.Line, d.Raw, region, d.OpenedAt, closer, d.OpenedAt))
		case len(d.Words) > 0:
			fail(&out, a.extraWordsErr(d))
		case d.Unreadable:
			fail(&out, core.Validationf("", "%q is not a directive and moved no task: a directive is `%s: <body URL or id> [<lane>]`", d.Raw, DirectiveKeyword))
		case i < 0:
			// An epic's id names the epic command, as `move <epic> <lane>`
			// does (epicMovedErr): the lane a merge moves to.
			u := epicUse{}
			if mode == OnMerge && d.Lane != "" {
				u = epicUse{cmd: "move", lane: d.Lane}
			}
			fail(&out, a.notFoundTaskAs(d.ID, u))
		case d.Lane != "" && !a.Cfg.IsLane(d.Lane):
			fail(&out, a.unknownLaneErr(d.ID, d.Lane))
		default:
			if err := a.applyOne(&out, t, d, ref, mode, openLane); err != nil {
				return res, err // IO failure: abort
			}
		}
		res.Outcomes = append(res.Outcomes, out)
	}
	return res, nil
}

// extraWordsErr refuses a directive line that goes on after its lane, or whose
// lane is several words. Where the first of them is a lane, the line it would be
// without the rest is spelled out. Elsewhere the first word may name no task.
func (a *App) extraWordsErr(d directive) *core.Error {
	task, lane, rest := d.Words[0], d.Words[1], d.Words[2:]
	if a.Cfg.IsLane(lane) {
		return core.Validationf("", "%q is not a directive and moved no task: %q comes after the lane — write `%s: %s %s`, and the rest on a line of its own",
			d.Raw, strings.Join(rest, " "), DirectiveKeyword, task, lane)
	}
	return core.Validationf("", "%q is not a directive and moved no task: %q is not one word, as the lane has to be — a directive is `%s: <body URL or id> [<lane>]`, and the rest goes on a line of its own",
		d.Raw, strings.Join(d.Words[1:], " "), DirectiveKeyword)
}

// applyOne performs the lane move (if any) and body annotation for a single
// validated directive, recording the result in out. A refusal of the move —
// validation, or one the write raises (a refused close, a read-only
// board) — is recorded in out and skips the annotation; any other
// error, and any error of the annotation, is returned and aborts the run.
// There is no dry-run branch here: PreviewDirectives runs this same code on a
// fork, which is what keeps a preview from promising a move the write refuses.
//
// The move and the annotation are one write (whole). The run is not: it
// lands directive by directive, on purpose — a bad directive beside a good
// one must not hold the good one back — so a run that stops leaves the
// directives before the stop landed and the one it stopped in undone.
func (a *App) applyOne(out *ApplyOutcome, t *core.Task, d directive, ref string, mode ApplyMode, openLane string) error {
	target := ""
	switch {
	case d.Lane == "":
		// annotate only
	case mode == OnMerge:
		target = d.Lane
		if a.Cfg.IsTerminal(t.Lane) && !a.Cfg.IsTerminal(d.Lane) {
			target, out.Kept = "", KeptTaskTerminal
		}
	case a.Cfg.IsTerminal(t.Lane):
		out.Kept = KeptTaskTerminal
	case !a.Cfg.IsLane(openLane):
		fail(out, &core.Error{
			Code:       core.CodeValidation,
			Kind:       core.KindUnknownLane,
			Subject:    d.ID,
			Msg:        fmt.Sprintf("--open-lane %q is not a configured lane (configured: %s)", openLane, strings.Join(a.Cfg.Lanes, ", ")),
			Candidates: append([]string(nil), a.Cfg.Lanes...),
		})
		return nil
	default:
		if out.Kept = a.openKeeps(d.Lane, openLane); out.Kept == "" {
			target = openLane
		}
	}
	if out.Kept != "" {
		out.To = t.Lane
	}

	// res is out with what the write did: out takes it only once the write has
	// landed, so a write that was put back reports nothing of itself.
	res := *out
	var landed *core.Task // the task as the move left it
	var refused error     // the move's refusal: the directive's outcome, not the run's failure
	err := a.whole(func() error {
		switch {
		case target == "" || t.Lane == target:
			// No lane change needed. When already in the target lane, skip the move
			// so a re-run (or a no-op event) doesn't churn the `updated` stamp or the
			// tracker's git history — keeping `apply` truly idempotent.
			if target != "" {
				res.To = t.Lane
			}
		default:
			moved, err := a.moveMany(a.load, []string{d.ID}, target, nil)
			if err != nil {
				if core.ExitCode(err) < int(core.CodeInternal) {
					refused = err
				}
				return err
			}
			landed = moved.Tasks[0]
			res.Action, res.To, res.Repeat = "moved", landed.Lane, moved.Reports[0]
		}

		if ref != "" {
			// A kept merge records the lane-less line: "merged → `in-progress`" in the
			// body of a task that stayed done would claim a move that never happened.
			applied := d.Lane
			if res.Kept != "" {
				applied = ""
			}
			line := annotationLine(mode, ref, applied)
			changed, err := a.appendBodyOnce(d.ID, line)
			if err != nil {
				return err
			}
			if changed {
				res.Note = line
				if res.Action == "skipped" {
					res.Action = "annotated"
				}
			}
		}
		return nil
	})
	switch {
	case err == nil:
		*out = res
		if landed != nil {
			*t = *landed
		}
	case refused != nil:
		fail(out, refused)
	default:
		return err
	}
	return nil
}

// openKeeps is OnOpen's reading of a non-terminal task's merge target: the
// Kept reason when the target says the PR is not the task's work, or "" when
// the task is to be nudged to openLane. Both lanes are known to be configured.
func (a *App) openKeeps(target, openLane string) string {
	if target == a.Cfg.DoneLane {
		return ""
	}
	if a.Cfg.IsTerminal(target) {
		return KeptTargetParked
	}
	t, _ := a.Cfg.LaneRank(target)
	o, _ := a.Cfg.LaneRank(openLane)
	if t < o {
		return KeptTargetBeforeOpenLane
	}
	return ""
}

// fail records a per-directive error onto out, carrying any machine-actionable
// candidates (e.g. the configured lanes for an unknown-lane directive) through
// to the outcome so a batch consumer branches on the array, not the prose.
func fail(out *ApplyOutcome, err error) {
	out.Action = "error"
	out.Kind = core.KindForCode(core.Code(core.ExitCode(err)))
	if fe := core.AsError(err); fe != nil && fe.Kind != "" {
		out.Kind = fe.Kind
	}
	out.Error = err.Error()
	out.Code = core.ExitCode(err)
	if fe := core.AsError(err); fe != nil && len(fe.Candidates) > 0 {
		out.Candidates = fe.Candidates
	}
}

// annotationLine renders the one-line body note recording a PR event. It mirrors
// the existing hand-written convention (a ✅ bullet citing the merged PR).
func annotationLine(mode ApplyMode, ref, lane string) string {
	switch mode {
	case OnOpen:
		return "- 🚧 `" + ref + "` opened"
	default: // merge
		if lane != "" {
			return "- ✅ `" + ref + "` merged → `" + lane + "`"
		}
		return "- 🔗 `" + ref + "` merged"
	}
}

// appendBodyOnce appends line (plus a newline) to a task's body, unless an identical
// line is already present — so re-running `apply` for the same PR event is
// idempotent. Returns whether the body changed. The id must exist.
func (a *App) appendBodyOnce(id, line string) (bool, error) {
	idx, err := a.load()
	if err != nil {
		return false, err
	}
	return a.appendBodyLine(idx, id, line)
}

// appendBodyLine is appendBodyOnce on a snapshot the caller already holds. A line
// that lands is prose and stamps `updated` (AddNote's rule); a line already
// present changes nothing and leaves the clock alone, which is what keeps a
// re-run of the same PR event or attach a true no-op.
func (a *App) appendBodyLine(idx *core.Index, id, line string) (bool, error) {
	_, changed, err := a.mutateProse(idx, id, func(*core.Task) (string, bool, error) {
		body, err := a.Store.LoadBody(id)
		if err != nil || strings.Contains(body, line) {
			return "", false, err
		}
		var b strings.Builder
		b.WriteString(body)
		if body != "" && !strings.HasSuffix(body, "\n") {
			b.WriteString("\n")
		}
		b.WriteString(line)
		b.WriteString("\n")
		return b.String(), true, nil
	})
	return changed, err
}
