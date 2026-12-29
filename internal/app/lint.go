package app

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/recur"
)

// countRepeating is the number of live occurrences on the board — open tasks
// carrying a rule (a closed one has handed its rule on, or never had one).
//
// The exclusion is an assumption no longer: repeat-on-closed errors on a closed
// carrier, so a board that would silence repeat-no-timezone this way reddens on
// that code instead. Widening this to every carrier would report the same
// hand-edit twice and count an occurrence that can never fire.
func countRepeating(idx *core.Index) int {
	n := 0
	for i := range idx.Tasks {
		if liveSeries(&idx.Tasks[i]) {
			n++
		}
	}
	return n
}

// liveSeries is countRepeating's test for one task, shared with the list a
// calendar change prints (calendarChangeWarnings) so the two count the same
// tasks.
func liveSeries(t *core.Task) bool { return t.Repeat != "" && t.Closed == nil }

// LintErrorSummary counts lint ERRORS by code — the terse ride-along `furrow
// sync` prints beside its revisit summary. Warnings are deliberately excluded:
// the sync line exists so an error (a state someone must fix, e.g. a
// dep-cycle a merge produced) surfaces in the loop that always runs, and
// folding warnings in would train the reader to ignore the line.
type LintErrorSummary struct {
	Errors int            `json:"errors"`
	Codes  map[string]int `json:"codes"`
}

// LintErrorCounts runs the ordinary lint pass and reduces it to error counts by
// code. It is exactly a.Lint() plus counting — no second rule set — so the sync
// summary can never disagree with `furrow lint`.
func (a *App) LintErrorCounts() (LintErrorSummary, error) {
	ps, err := a.Lint()
	if err != nil {
		return LintErrorSummary{}, err
	}
	return lintErrorSummary(ps), nil
}

// lintErrorCountsIn is LintErrorCounts over a snapshot the caller already
// holds (brief's one load).
func (a *App) lintErrorCountsIn(idx *core.Index, epics []core.Epic) (LintErrorSummary, error) {
	ps, err := a.lintIn(idx, epics)
	if err != nil {
		return LintErrorSummary{}, err
	}
	return lintErrorSummary(ps), nil
}

func lintErrorSummary(ps []core.Problem) LintErrorSummary {
	sum := LintErrorSummary{Codes: map[string]int{}}
	for _, p := range ps {
		if p.Severity == core.SevError {
			sum.Errors++
			sum.Codes[p.Code]++
		}
	}
	return sum
}

// Lint runs the full consistency check: core's in-memory rules plus the
// filesystem-level index<->body 1:1 mapping (every task has a body file and
// vice versa). Config clamp warnings are surfaced too, so `furrow lint` is the
// one place that tells you everything that is off.
//
// The filesystem-side checks mirror how the core rules are already split — one
// named sweep per file kind, stitched here in dependency order: the store shape
// yields the live id set the body scan resolves links against.
//
// Board policy is applied HERE and nowhere later: [lint.severity] re-levels, then
// [lint].ignore_codes drops — so `furrow lint`'s exit code and the sync/brief
// ride-along count (LintErrorCounts) cannot disagree about an ignored error,
// which they did while the CLI alone applied ignore_codes.
func (a *App) Lint() ([]core.Problem, error) {
	idx, err := a.Store.Load()
	if err != nil {
		return nil, err
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	return a.lintIn(idx, epics)
}

// lintIn is Lint over a snapshot the caller already holds.
func (a *App) lintIn(idx *core.Index, epics []core.Epic) ([]core.Problem, error) {
	ps := a.lintIndex(idx, epics)
	ps = append(ps, a.idleRepoProblems(idx, epics, a.membersIn(idx, epics, a.Clock.Now()))...)
	arcPs, archived, err := a.lintArchive(idx)
	if err != nil {
		return nil, err
	}
	ps = append(ps, arcPs...)

	rps, err := a.lintRecordKeys()
	if err != nil {
		return nil, err
	}
	ps = append(ps, rps...)

	shapePs, hasTask, hasEpic, bodyIDs, err := a.lintStoreShape(idx, epics)
	if err != nil {
		return nil, err
	}
	ps = append(ps, shapePs...)

	bodyPs, links, err := a.lintBodyContent(hasTask, hasEpic, bodyIDs)
	if err != nil {
		return nil, err
	}
	ps = append(ps, bodyPs...)

	// Under a mistake in [epic.lanes] every role is furrow's default, not the
	// board's, so a standing epic may not read as one (lintIndex drops the lane
	// rules for the same reason).
	if a.EpicLanesMistake() == "" {
		ps = append(ps, core.EmptyEpicProblems(epics, a.EpicLanes(), links.linked, idx.Tasks, archived)...)
	}

	forkPs, err := a.lintRepeatForks(idx, archived, links)
	if err != nil {
		return nil, err
	}
	ps = append(ps, forkPs...)

	ps = append(ps, a.lintConfigProblems()...)
	ps = core.DropIDless(ps)

	// [lint.severity] board policy, applied BEFORE the sort so the ordering (and
	// every consumer — the exit code, LintErrorCounts' sync line, --severity)
	// sees the effective level, never the shipped one.
	ps = a.applyLintPolicy(ps)

	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Severity != ps[j].Severity {
			return ps[i].Severity < ps[j].Severity
		}
		if ps[i].ID != ps[j].ID {
			return ps[i].ID < ps[j].ID
		}
		return ps[i].Msg < ps[j].Msg
	})
	return ps, nil
}

// lintIndex is every rule Lint derives from the task shards, the epics and the
// loaded config alone — no body, record or file read, and no config clamp
// (those describe the config, not the board). It is split out so WriteFindings
// can run exactly these rules over the board before and after a write: a new
// rule over the tasks belongs here, or a write that trips it stays silent; a
// rule that reads a body or a file belongs in Lint. epic-no-active is the one
// rule both callers add themselves: its wording counts archived tasks, which is
// a second store to read (idleRepoProblems). idx is canonicalized in place.
// A record with no id has no finding but empty-id (core.DropIDless).
func (a *App) lintIndex(idx *core.Index, epics []core.Epic) []core.Problem {
	core.Canonicalize(idx, a.Cfg.Lanes)
	// An estimate a hand edit put outside the scale reads clamped; the
	// decoder noted it as the shard held it (core.EstimateProblems).
	ps := core.EstimateProblems(idx)
	ps = append(ps, core.Validate(idx, a.Cfg.Lanes, a.Cfg.IDPattern())...)
	// Dependency cycles: prevented at mutation time, but a concurrent merge of
	// two half-edges on separate shards can slip one in silently (the tasks then
	// wait on each other forever and never surface in `next`). lint is the backstop.
	ps = append(ps, core.CycleProblems(idx)...)
	// The epic rules need a SECOND store read (the epics), which is why they are
	// their own entry point rather than another Validate parameter — Validate's
	// contract is "everything derivable from the Index alone".
	ps = append(ps, core.EpicIDProblems(epics, a.Cfg.EpicIDPattern(), a.heldEpicShards)...)
	epicPs := core.EpicProblems(idx, epics, a.Cfg.Terminal, a.noSlotLanes(), a.EpicLanes(), a.Cfg.EpicMaxActivePerRepo, a.Cfg.LintEpicRequired)
	if a.EpicLanesMistake() != "" {
		// The lanes in force are furrow's defaults, not this board's: on a board
		// that renamed its lanes every epic sits in an unknown one. Those findings
		// are about the config, whose own config-clamp says what is wrong, and the
		// moves they name are refused until it is fixed.
		epicPs = core.FilterProblems(epicPs, core.ProblemFilter{ExcludeCodes: []string{"epic-unknown-lane", "epic-open-closed"}})
	}
	ps = append(ps, epicPs...)
	// The anchor pair's integrity (anchor-*): every state here is one the
	// write paths refuse, so a finding is a hand-edit or a merge — and the two
	// a move would refuse on (undated, repeating) are named here first.
	ps = append(ps, core.AnchorProblems(idx, epics, a.Cfg.DoneLane)...)
	for i := range epics {
		e := &epics[i]
		ps = append(ps, parkedKeyProblems(e.ID, "epic shard "+core.EpicShards.File(e), e.ExtraKeys(), e.V13Keys())...)
	}

	// One pass over the task shards: collect the done set and flag per-shard
	// findings on the way.
	doneIDs := map[string]bool{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Lane == a.Cfg.DoneLane {
			doneIDs[t.ID] = true
		}
		ps = append(ps, a.lintTaskShard(t)...)
	}
	ps = append(ps, a.lintRepoLabels(idx)...)
	// Reconcile gaps (warn): a task revisit reads whose done dependency closed
	// after the task was last touched, so a task whose dependency shipped never
	// silently keeps a body nobody re-read. revisit's `dep-done` waits for the
	// last dep instead (StaleDepProblems).
	// It reads the lanes revisit reads (revisitBlindLanes is the rest): a task
	// parked in a [revisit].watch_lanes lane until its dep closes is told so
	// here too.
	ps = append(ps, core.StaleDepProblems(idx, a.revisitBlindLanes(), doneIDs)...)

	// ready-blocked (ERROR): a task sitting in an actionable ([next].lanes) lane
	// with an unsatisfied dep — `furrow next` will never hand it out, so its lane
	// is lying. `brief` shows the same set as `blocked` for whoever runs brief;
	// this is the always-on twin. The lane vocabulary is the board config's, so
	// the rule follows a [next].lanes override automatically.
	ps = append(ps, core.ReadyBlockedProblems(idx, a.nextLaneSet(), a.Cfg.Terminal, doneIDs)...)

	// dep-parked (warn): a task outside those lanes, and not parked itself, that
	// waits on a parked dep.
	ps = append(ps, core.ParkedDepProblems(idx, a.nextLaneSet(), a.Cfg.Terminal, a.Cfg.EpicDroppedTaskLanes, doneIDs)...)

	// Dates that have arrived (due-overdue, due-today and start-passed, all
	// warns). Board-wide on purpose: no epic scope and no `next` lane filter,
	// because the work that carries a date is usually parked outside the focus —
	// the case this exists for sat in `waiting`, under an epic nobody had
	// activated, where `next` could never have surfaced it. `brief` leads with
	// the same set (ReadRun.Due), and both go through core.DueRaised and
	// core.StartPassed, so the session-start read and the checker cannot disagree
	// about the day boundary, the skipped lanes, or which date a task with both is
	// reported for.
	ps = append(ps, core.DueProblems(idx, a.Clock.Now(), a.loc(), a.dueSkipLanes(), a.Cfg.Terminal)...)
	ps = append(ps, core.StartProblems(idx, a.Clock.Now(), a.loc(), a.startLanes(), doneIDs)...)

	// due-inversion (warn): a dated task waiting on a dep promised for a later
	// instant — its date is broken on paper before any work is late. The same
	// skip set as the two due findings, applied to both ends of the edge.
	ps = append(ps, core.DueInversionProblems(idx, a.loc(), a.dueSkipLanes())...)
	ps = append(ps, a.lintBoardRules(idx)...)
	ps = append(ps, a.lintHygieneProblems(idx)...)
	ps = append(ps, a.lintMeta(idx, epics)...)
	return core.DropIDless(ps)
}

// lintTaskShard is the per-shard half of lintIndex: every finding judged from
// one task's fields alone (unknown keys, a control character in the title, a
// blank set entry, the done-lane and repeat-rule invariants). No cross-task
// rule belongs here — those read the index and sit in lintIndex.
func (a *App) lintTaskShard(t *core.Task) []core.Problem {
	ps := parkedKeyProblems(t.ID, "task shard "+core.TaskShards.File(t), t.ExtraKeys(), t.V13Keys())
	// A title with an interior control character (newline/tab/…) injects
	// structure into the body's "# " heading and splits table rows. Add and
	// `set --title` now normalize it, but a bulk import or a hand-edited shard can
	// still slip one in — flag it (a `furrow set --title` normalizes it away).
	if core.TitleHasControl(t.Title) {
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "control-char", ID: t.ID, Msg: "title contains a control character (newline/tab/etc.); `furrow set <id> --title` will normalize it"})
	}
	// A blank entry in a set-valued field. Every mutating flag now refuses one
	// (requireNonBlank), so a new one cannot be created — but an older binary
	// wrote them freely (`set --add-label ""`, and any CSV trailing comma), and
	// a blank sorts FIRST, so it leads every rendered label list. This is the
	// backstop for what is already on disk; `furrow set <id> --rm-label ""`
	// cannot clear it (that is now exit 2), so the message names the fix.
	for _, f := range []struct {
		field string
		vals  []string
	}{{"labels", t.Labels}, {"refs", t.Refs}, {"repos", t.Repos}, {"deps", t.Deps}} {
		if hasBlank(f.vals) {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "blank-entry", ID: t.ID, Msg: "an empty string in " + f.field + " (written before blanks were refused); remove it from the shard by hand"})
		}
	}
	if t.Lane == a.Cfg.DoneLane {
		// A done task with no closed timestamp is a zombie: `archive` skips it
		// forever and its close date is lost. New ones can't be created (Add
		// stamps, Move backfills); this catches pre-fix or hand-edited leaks.
		if t.Closed == nil {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "done-unclosed", ID: t.ID, Msg: "task is in the done lane but has no closed timestamp (a `furrow done` will backfill it)"})
		}
		// A closed task must not carry a live rule: the close CONSUMES it and
		// hands it to the occurrence, which is the whole reason re-closing is
		// idempotent. Two things break at once when one survives. planRepeat
		// fires on the TRANSITION into the done lane, so the next
		// reopen-then-close mints a SECOND occurrence and the series forks for
		// good. And countRepeating counts open carriers only, so this task stops
		// answering for repeat-no-timezone — one hand-edit turns an ERROR the
		// board already had OFF. Every write path refuses the state (Set's
		// end-state invariant, `add --lane done --repeat`, planRepeat's consume), so
		// only a shard furrow did not write can be here.
		if t.Repeat != "" {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "repeat-on-closed", ID: t.ID,
				Msg: "is in the done lane but still carries the repeat rule its close should have handed to the next occurrence, so reopening and closing it would mint a second one — drop the rule with `furrow set " + t.ID + " --clear-repeat` if the next occurrence already exists, or reopen this task (`furrow move " + t.ID + " " + core.ShellQuote(a.Cfg.DefaultLane) + "`) if it is the live occurrence"})
		}
	}
	// A rule furrow cannot expand stalls the series: every close path refuses
	// the task (no date, no anchor, or a rule the expander turns away) while the
	// shard still claims it recurs. Only a shard that bypassed the bind door can
	// carry one — a hand-edit, a merge, another furrow version (a newer one's
	// spelling, v6's uncapped INTERVAL) — which is exactly why nothing but this
	// check names it before a close does.
	if t.Repeat != "" {
		if date, field := seriesDate(t); date == nil {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "repeat-invalid", ID: t.ID,
				Msg: "carries a repeat rule with no due and no start, so a close has no occurrence to advance from — rebind with `furrow set " + t.ID + " --repeat <rule> --due <date>` (or `--start <date>`, to count from start dates) or drop it with `--clear-repeat`"})
		} else if t.RepeatAnchor == nil {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "repeat-invalid", ID: t.ID,
				Msg: "carries a repeat rule with no repeat_anchor, so the series has no first date to expand from — rebind with `furrow set " + t.ID + " --repeat <rule>` or drop it with `--clear-repeat`"})
		} else if err := recur.Valid(t.Repeat, *t.RepeatAnchor, field.edge, a.loc()); err != nil {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "repeat-invalid", ID: t.ID,
				Msg: err.Error() + " — a close refuses this task until the rule is rebound or dropped; rebind with `furrow set " + t.ID + " --repeat <rule>` or drop it with `--clear-repeat`"})
		}
	} else if t.RepeatAnchor != nil {
		// The published shard schema says the anchor is "Present iff repeat is",
		// and an external reader (ridge) is entitled to believe it. Inside furrow
		// the stray anchor is INERT — every reader short-circuits on an empty
		// rule and bindRepeat re-derives the anchor from the task's date — so this is a
		// broken promise, not a broken series: warn, not error.
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "repeat-orphan-anchor", ID: t.ID,
			Msg: "carries a repeat_anchor with no repeat rule, which the shard schema says cannot happen (the anchor is present iff the rule is) — furrow ignores it and a rebind overwrites it, so clear it with `furrow set " + t.ID + " --clear-repeat`"})
	}
	return ps
}

// lintRepoLabels is repo-as-label (warn): a label that NAMES a repo (a full
// owner/repo, or a short name the board's repo universe resolves) is the
// repos-pivot leak resurfacing: a repo is a first-class field, not a tag. The
// read-side -l did-you-mean guard deliberately never second-guesses a label
// that EXISTS — so the moment one such label lands on one task, that guard
// goes quiet for the whole board (13 leaked instances rode that silence,
// 2026-07-26). This warn is where the "no repo-named labels" invariant
// actually lives; `add`/`set` stay permissive because a colliding tag can be
// legitimate and a hard refusal on the write path would ban it outright.
func (a *App) lintRepoLabels(idx *core.Index) []core.Problem {
	var ps []core.Problem
	universe := repoUniverse(idx, a.BoardRepos)
	for _, t := range idx.Tasks {
		for _, l := range t.Labels {
			if len(core.RepoMatches(l, universe)) > 0 {
				ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "repo-as-label", ID: t.ID,
					Msg: fmt.Sprintf("label %q names a repo — repos are first-class, not tags (`furrow set %s --add-repo %s --rm-label %s`)", l, t.ID, l, l)})
			}
		}
	}
	return ps
}

// applyLintPolicy is the board's lint policy: [lint.severity] re-levels, then
// [lint].ignore_codes drops. Lint and WriteFindings both go through it, so a
// write note can never call an error what `furrow lint` does not.
func (a *App) applyLintPolicy(ps []core.Problem) []core.Problem {
	ps = core.ApplySeverity(ps, a.lintSeverityOverrides())
	return core.FilterProblems(ps, core.ProblemFilter{IgnoreCodes: a.Cfg.LintIgnoreCodes})
}

// LintFilter is `furrow lint`'s narrowing: --code (allow-list),
// --exclude-code (deny-list, wins) and --severity. Board policy
// ([lint].ignore_codes, [lint.severity]) is not a filter — Lint applies it on
// every run.
type LintFilter struct {
	Codes        []string
	ExcludeCodes []string
	Severity     string
}

// LintFiltered runs Lint and narrows the result to f. hasErrors is
// the exit-code decision, judged AFTER the filter: a problem filtered out is
// as if lint never found it, so excluding the last error exits 0 and
// --severity warn always does.
func (a *App) LintFiltered(f LintFilter) (ps []core.Problem, hasErrors bool, err error) {
	ps, err = a.Lint()
	if err != nil {
		return nil, false, err
	}
	ps = core.FilterProblems(ps, core.ProblemFilter{Codes: f.Codes, ExcludeCodes: f.ExcludeCodes, Severity: f.Severity})
	return ps, core.HasErrors(ps), nil
}

// lintRecordKeys is the unknown-key sweep over meta.json (the task shards are
// swept in Lint's task pass, the epic shards in its epic pass). The
// passthrough parks unknown keys in meta.json too, and its published schema
// had to flip to additionalProperties:true along with the task shard's —
// which removed the only thing that ever rejected a typo in it. Without this
// sweep, a fat-fingered key in meta.json would be preserved forever and
// reported by NOTHING: a detection regression hiding inside a
// data-preservation fix.
func (a *App) lintRecordKeys() ([]core.Problem, error) {
	var ps []core.Problem
	meta, err := a.Store.LoadMeta()
	if err != nil {
		return nil, err
	}
	if p, ok := unknownKeyProblem("meta", "meta.json", meta.ExtraKeys()); ok {
		ps = append(ps, p)
	}
	return ps, nil
}

// lintStoreShape checks {tasks/, epics/} <-> bodies/ 1:1 + shard filename/id
// integrity — all by directory enumeration. Sharding makes a duplicate filename
// impossible within a store; a duplicate id can only appear as two shards
// carrying the same id field, which the fold (Load) surfaces to core.Validate
// as a "duplicate id". The same id in both stores is lintArchive's.
// It returns the live task and epic id sets and the body id list so the
// body-content scan reuses them instead of re-listing.
func (a *App) lintStoreShape(idx *core.Index, epics []core.Epic) ([]core.Problem, map[string]bool, map[string]bool, []string, error) {
	var ps []core.Problem
	bodyIDs, err := a.Store.ListBodyIDs()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	hasBody := map[string]bool{}
	for _, id := range bodyIDs {
		hasBody[id] = true
	}
	// A task's identity is its id, so key the body 1:1 check on the folded task
	// ids (idx.Tasks), NOT on the raw shard filenames. A single misnamed shard
	// (filename != the id it carries) then reports exactly once — as the
	// filename-integrity error below — instead of cascading into a phantom
	// "missing body" (for the wrong filename) and a phantom "orphan body" (for
	// the real id whose shard is merely misnamed).
	hasTask := map[string]bool{}
	for _, t := range idx.Tasks {
		hasTask[t.ID] = true
		if t.ID != "" && !hasBody[t.ID] {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "missing-body", ID: t.ID, Msg: fmt.Sprintf("task has no body file (%s)", core.BodyPath(t.ID))})
		}
	}
	// Epics share bodies/ with the tasks (ids are prefix-disjoint), so the same
	// 1:1 contract holds: every epic owns a body (EpicAdd seeds one), and an
	// epic's body is nobody's orphan.
	hasEpic := map[string]bool{}
	for i := range epics {
		hasEpic[epics[i].ID] = true
		if epics[i].ID != "" && !hasBody[epics[i].ID] {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "missing-body", ID: epics[i].ID, Msg: fmt.Sprintf("epic has no body file (%s)", core.BodyPath(epics[i].ID))})
		}
	}
	for _, id := range bodyIDs {
		if !hasTask[id] && !hasEpic[id] {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "orphan-body", ID: id, Msg: fmt.Sprintf("orphan body file %s has no task or epic", core.BodyPath(id))})
		}
	}
	// Shard filename integrity: every shard file's name must equal the id it
	// carries. A folded task's id always came from some shard file, so if a
	// filename is not itself a task id, that shard is misnamed (a hand-edit
	// hazard the monolith couldn't have had, when the id was a field not a name).
	namePs, err := lintShardNames(a.Store, false, func(id string) bool { return hasTask[id] }, func(id string) bool { return hasEpic[id] })
	if err != nil {
		return nil, nil, nil, nil, err
	}
	ps = append(ps, namePs...)
	return ps, hasTask, hasEpic, bodyIDs, nil
}

// lintBodyContent scans every body ONCE for all three content findings —
// conflict markers, dangling [[id]] links, and asset references — then settles
// the asset ledger (orphan / oversized). Keep it one pass: the [[id]] link
// check and the asset-ref check deliberately share the same body read, and the
// "referenced" set the pass accumulates is what the orphan check consumes.
// links rides the same read, for lintRepeatForks. The bodies are read
// together (LoadBodies): `brief` runs this on every session start, and one
// read per body made it take 434 ms, not 346, on a board of 2,300 tasks.
func (a *App) lintBodyContent(hasTask, hasEpic map[string]bool, bodyIDs []string) (_ []core.Problem, links *bodyLinks, _ error) {
	var ps []core.Problem
	links = &bodyLinks{previous: map[string]string{}, linked: map[string]bool{}}
	// Dangling [[t-x]] / [[e-x]] links (warn): a body's [[id]] reference to an
	// id that exists in neither the hot store nor the archive is a typo or a
	// since-deleted record. It breaks nothing (hence warn), but backlinks
	// (`show --backlinks`) and agents follow these links, so a broken one should
	// surface. Known ids are the hot tasks and epics plus both archive kinds, so
	// a link to an archived task — or to an epic the v6 migration filed in the
	// archive store — is fine.
	known := make(map[string]bool, len(hasTask)+len(hasEpic))
	for id := range hasTask {
		known[id] = true
	}
	for id := range hasEpic {
		known[id] = true
	}
	arcIDs, err := a.archivedIDs()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range arcIDs {
		known[id] = true
	}
	// Asset consistency (warn): the on-disk asset set is needed up front (to spot
	// a body pointing at a missing file) and a "referenced" set is accumulated
	// during the body scan below (to spot an on-disk asset nobody points at). Every
	// asset finding is a warn, never an error: a broken/oversized/orphan asset
	// never corrupts the store, but a blob committed raw stays in git history
	// forever (history can't be un-committed), so lint is the place to catch it
	// before it lands — never a reason to fail an otherwise-clean board.
	assets, err := a.Store.ListAssets()
	if err != nil {
		return nil, nil, err
	}
	onDisk := make(map[string]bool, len(assets))
	folded := make(map[string]string, len(assets))
	for _, as := range assets {
		onDisk[as.Name] = true
		fold := core.FoldAssetName(as.Name)
		first, twin := folded[fold]
		if !twin {
			folded[fold] = as.Name
			continue
		}
		owner := assetOwnerIn(as.Name, hasTask)
		if owner == "" {
			owner = as.Name
		}
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "asset-case-clash", ID: owner,
			Msg: fmt.Sprintf("assets %s and %s differ only in case, and macOS and Windows hold them as one file, so sync stops for good in a clone there — "+
				"rename the second with `git mv`, and point its link in the body at the new name",
				core.AssetPath(first), core.AssetPath(as.Name))})
	}
	referenced := map[string]bool{}

	linkRe := core.LinkPattern(a.Cfg.IDPrefix)
	epicLinkRe := core.LinkPattern(a.Cfg.EpicIDPrefix)
	bodies, err := a.Store.LoadBodies(bodyIDs)
	if err != nil {
		return nil, nil, err
	}
	for i, bid := range bodyIDs {
		body := bodies[i]
		if prev, ok := core.PreviousLink(body); ok {
			links.previous[bid] = prev
		}
		// Conflict markers (ERROR): a body carrying git's <<<<<<< / ======= / >>>>>>>
		// is a half-merged progress record — and since the body is where furrow keeps
		// "what's done, what's next", the half that is missing is usually the half
		// someone had just written. It reaches the board when a rebase's autostash
		// re-apply conflicts: git leaves the merged mess in the working tree, exits 0,
		// and the next sync commits it. That is not "suspicious but tolerated" (warn) —
		// it is broken data sitting on the board, so it fails lint. `furrow sync`
		// refuses to commit one in the first place (guardBodyMarkers); this is the
		// backstop for the bodies that got in before the guard existed, or by hand.
		if lines := core.ConflictMarkerLines(body); len(lines) > 0 {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "conflict-marker", ID: bid,
				Msg: fmt.Sprintf("body %s carries git conflict markers on line(s) %s — a half-merged record; resolve them (the other half may still be in `git stash`)",
					core.BodyPath(bid), joinInts(lines))})
		}
		for _, ref := range core.ExtractLinks(body, linkRe) {
			if ref != bid {
				links.linked[ref] = true
			}
			if !known[ref] {
				ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "dangling-link", ID: bid, Msg: fmt.Sprintf("body links to %s via [[%s]] but no such task exists", ref, ref)})
			}
		}
		for _, ref := range core.ExtractLinks(body, epicLinkRe) {
			if ref != bid {
				links.linked[ref] = true
			}
			if !known[ref] {
				ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "dangling-link", ID: bid, Msg: fmt.Sprintf("body links to %s via [[%s]] but no such epic exists", ref, ref)})
			}
		}
		// assets/<name> refs share this one body scan with the [[id]] links. A ref
		// to an absent file dangles; either way the name counts as referenced, so
		// it is not later flagged orphan.
		for _, name := range core.ExtractAssetRefs(body) {
			referenced[name] = true
			if !onDisk[name] {
				ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "asset-missing", ID: bid, Msg: fmt.Sprintf("body references asset %s but %s is missing", core.AssetRef(name), core.AssetPath(name))})
			}
		}
	}

	// orphan (no body references it) + oversized (>= DefaultAssetWarnBytes), keyed
	// to the owning task id when the asset's "<id>-" prefix still names a live task
	// (else the asset basename, so a leftover from a deleted task stays identifiable).
	for _, as := range assets {
		owner := assetOwnerIn(as.Name, hasTask)
		if owner == "" {
			owner = as.Name
		}
		if !referenced[as.Name] {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "orphan-asset", ID: owner, Msg: fmt.Sprintf("asset %s is not referenced by any task body", core.AssetPath(as.Name))})
		}
		if as.Size >= core.DefaultAssetWarnBytes {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "oversized-asset", ID: owner, Msg: fmt.Sprintf("asset %s is %s, over the %s warning threshold — Git-LFS-track it or shrink it", core.AssetPath(as.Name), humanBytes(as.Size), humanBytes(core.DefaultAssetWarnBytes))})
		}
	}
	return ps, links, nil
}

// bodyLinks is what lintBodyContent's one pass over the hot bodies read off
// their links: previous is the id each body's first line names as its
// predecessor (core.PreviousLink), linked the ids some OTHER body links to —
// what `rm` and `epic rm` refuse a target for (References.Links).
type bodyLinks struct {
	previous map[string]string
	linked   map[string]bool
}

// lintRepeatForks is repeat-fork (ERROR): one series carried by more than one
// live occurrence (liveSeries). Each of them mints its own next occurrence on
// its close, so the series runs twice from then on and nothing joins it again.
// `set --repeat` refuses the bind that makes one in a task's own chain
// (forkGuard); this is the net under what that guard does not see — two
// occurrences of one predecessor, a chain that passes through archive/, a
// hand-edited shard or body, a merge of two closes of one task — and under
// the forks made before the guard existed. It is reported by `lint` alone,
// never as the note a write prints: that note runs the index-only rules
// (lintIndex), and this one reads bodies.
//
// A series is a LINEAGE: the tasks whose `previous:` back-links
// (core.PreviousLink) lead up to one origin, read in the hot store
// (bodyLinks.previous) and, for a link naming a task that has left it, in
// archive/. Two carriers that share an origin are a fork whether one descends
// from the other or both from a third. A link naming an id that exists nowhere
// still names an origin, so two bodies naming one missing task (a merge that
// dropped it, a shard deleted by hand) are one series. An equal rule and
// anchor is NOT the test (considered and rejected in t-e5g4) — two unrelated
// chores may share both.
//
// Two limits, both the price of the link being prose:
//   - `rm --force` on a task rewrites every `previous: [[<it>]]` naming it to
//     plain text, so the occurrences it had are no longer one lineage and a
//     fork among them is not found;
//   - a hand-written `previous: [[<id>]]` first line is believed, as it is by
//     every reader of the link: a consumed rule leaves nothing on the
//     predecessor's shard to check it against.
//
// One finding per lineage, on its first carrier by id, naming all of them
// without ranking them — which carrier is "the" series is the operator's
// knowledge, not the board's — and the exits that work: `--clear-repeat` on
// any, `rm` only on a carrier `rm` would not refuse as referenced (no other
// body links to it, no task depends on it, one of archive/'s, retired, included).
func (a *App) lintRepeatForks(idx *core.Index, retired []core.Task, links *bodyLinks) ([]core.Problem, error) {
	previous := links.previous
	var carriers []string
	for i := range idx.Tasks {
		if liveSeries(&idx.Tasks[i]) {
			carriers = append(carriers, idx.Tasks[i].ID)
		}
	}
	if len(carriers) < 2 {
		return nil, nil
	}
	// A body in archive/ is read only for an id archive/ holds a shard under:
	// the id comes off a body's first line, which anyone can write, and it
	// becomes a file path.
	archived := map[string]bool{}
	var loadArchived func(string) (string, error)
	if a.Dir != "" {
		arc, err := a.archiveStore()
		if err != nil {
			return nil, err
		}
		ids, err := arc.ListTaskIDs()
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			archived[id] = true
		}
		loadArchived = arc.LoadBody
	}
	var readErr error
	previousOf := func(id string) string {
		if prev, ok := previous[id]; ok {
			return prev
		}
		if idx.Has(id) || !archived[id] {
			return ""
		}
		body, err := loadArchived(id)
		if err != nil && readErr == nil {
			readErr = err
		}
		prev, _ := core.PreviousLink(body)
		return prev
	}
	// origin memoizes every task a walk passes, so a board's chains are each
	// read once however many carriers stand on them. A loop of links (only a
	// hand edit makes one) is its own origin, at the task the walk re-entered.
	origin := map[string]string{}
	originOf := func(id string) string {
		var path []string
		onPath := map[string]bool{}
		for {
			if o, ok := origin[id]; ok {
				id = o
				break
			}
			if onPath[id] {
				break
			}
			onPath[id] = true
			path = append(path, id)
			prev := previousOf(id)
			if prev == "" {
				break
			}
			id = prev
		}
		for _, p := range path {
			origin[p] = id
		}
		return id
	}
	lineages := map[string][]string{}
	for _, id := range carriers {
		o := originOf(id)
		lineages[o] = append(lineages[o], id)
	}
	if readErr != nil {
		return nil, readErr
	}
	depended := map[string]bool{}
	for _, t := range slices.Concat(idx.Tasks, retired) {
		for _, dep := range t.Deps {
			depended[dep] = true
		}
	}
	var ps []core.Problem
	for o, ids := range lineages {
		if len(ids) < 2 {
			continue
		}
		slices.Sort(ids)
		var removals []string
		for _, id := range ids {
			if !links.linked[id] && !depended[id] {
				removals = append(removals, "`furrow rm "+id+" --yes`")
			}
		}
		rm := "none can be removed as it stands — `rm` refuses each, since another body links to it or a task depends on it"
		if len(removals) > 0 {
			rm = "or remove one that nothing links to or depends on: " + strings.Join(removals, " or ")
		}
		ps = append(ps, core.Problem{Severity: core.SevError, Code: "repeat-fork", ID: ids[0],
			Msg: fmt.Sprintf("is one of %d open tasks carrying a repeat rule for ONE series (%s; their `previous:` back-links meet at %s), so every close mints its own next occurrence and the series runs %d times over — keep one carrier: `furrow set <id> --clear-repeat` keeps any of the others as a one-off task; %s",
				len(ids), strings.Join(ids, ", "), o, len(ids), rm)})
	}
	return ps, nil
}

// lintBoardRules collects the findings a board setting raises over the tasks:
// repeat-no-timezone, the archive-backlog nudge, and the required-label rule.
func (a *App) lintBoardRules(idx *core.Index) []core.Problem {
	var ps []core.Problem
	// repeat-no-timezone: a series is expanded in the board's [due].timezone, and
	// undeclared that is the zone of whatever process CLOSES the occurrence. On a
	// shared board that is two calendars — the operator's machine and a UTC CI
	// runner — and they disagree on which day an anchor sits in whenever the
	// operator's zone puts the anchor on a different UTC date (every bare-date
	// due west of UTC, every early-morning wall clock east of it), so BYDAY /
	// BYMONTHDAY resolve to the wrong day and the occurrence lands a day off —
	// and since a close settles the whole local DAY of a bare-date series, the
	// two zones also disagree about which day that is. A fixed due does not
	// drift (its instant is stored); only a rule expanded from it does, which
	// is why this fires on repeating tasks alone. It fires on EVERY mode: a
	// standalone board was exempt as "one zone", but the mode changes no lint
	// rule (config.Config.Mode lists what it changes), and a board's
	// series are expanded from its declared calendar, not from whichever
	// machine happens to hold it. The test is the DECLARATION
	// ([due].timezone), never the process zone the app resolved — a.Loc is
	// filled from the machine when nothing is declared, so reading it muted
	// the rule under any helper that pins a zone. An ERROR, not a warn: the
	// shipped level's consumer is a shared board's CI gate, and this is a
	// state someone must fix once — [lint.severity] re-levels it like every
	// other code.
	if a.Cfg.DueTimezone == nil {
		if n := countRepeating(idx); n > 0 {
			ps = append(ps, core.Problem{Severity: core.SevError, Code: "repeat-no-timezone", ID: "config",
				Msg: fmt.Sprintf("%d repeating task(s) with no [due].timezone — the series is expanded, and the day a close settles is chosen, in the zone of whichever machine closes it (a UTC CI runner lands weekly/monthly occurrences a day off); declare the calendar with `furrow config set due.timezone <IANA zone>` — it rewrites no task, and lists the series whose dates the declared zone moves as this machine read them (one bound from a machine in another zone it cannot tell)", n)})
		}
	}
	// archive-backlog nudge ([lint].archive_done, off by default): warn when the
	// pile of archivable done tasks (closed before the archive cutoff) reaches the
	// threshold — a prompt to run `furrow archive` so the hot board stays legible.
	// Visualization only; the pressure valve (archive) already exists.
	// No nudge while the board has no done lane: archive refuses then.
	if a.Cfg.LintArchiveDone > 0 && a.Cfg.DoneLaneMissing == "" {
		cutoff := a.Clock.Now().AddDate(0, 0, -a.Cfg.ArchiveOlderThanDays)
		if n := len(archivable(idx, a.Cfg.DoneLane, cutoff)); n >= a.Cfg.LintArchiveDone {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "archive-backlog", ID: "archive", Msg: fmt.Sprintf("%d done task(s) closed over %dd ago are ready to archive (>= [lint].archive_done=%d) — run `furrow archive --yes`", n, a.Cfg.ArchiveOlderThanDays, a.Cfg.LintArchiveDone)})
		}
	}
	return ps
}

// lintConfigProblems collects every config clamp warning: the board config,
// [lint].ignore_codes and [lint.severity] typos, and the user-level config. A
// warning of the board config is an error where config.Config.Errors says so.
func (a *App) lintConfigProblems() []core.Problem {
	var ps []core.Problem
	for _, w := range a.Warnings {
		sev := core.SevWarn
		if slices.Contains(a.Cfg.Errors, w) {
			sev = core.SevError
		}
		ps = append(ps, core.Problem{Severity: sev, Code: "config-clamp", ID: "config", Msg: w})
	}

	// [lint].ignore_codes clamp: config stays core-free, so it cannot tell a typo'd
	// ignore code from a real one — that check lands here, where the code vocabulary
	// lives. An unknown entry suppresses nothing (it matches no real code), so this
	// is the only signal that "ignore_codes = ["reconile-gap"]" is a dead no-op.
	for _, code := range a.Cfg.LintIgnoreCodes {
		if !core.IsLintCode(code) {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "config-clamp", ID: "config",
				Msg: fmt.Sprintf("lint.ignore_codes entry %q is not a known lint code; it suppresses nothing", code)})
		}
	}

	// [lint.severity] clamp, the same split: the LEVEL was validated by the
	// config loader (two literals it owns), but only this layer can tell a code
	// that exists from a typo — a dead entry overrides nothing, and this warn is
	// its only signal.
	for _, code := range slices.Sorted(maps.Keys(a.Cfg.LintSeverity)) {
		if !core.IsLintCode(code) {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "config-clamp", ID: "config",
				Msg: fmt.Sprintf("lint.severity entry %q is not a known lint code; it overrides nothing", code)})
		}
	}

	// surface user-level (home) config clamp warnings too. Discovery drops these
	// on its inert path — a half-written ~/.config/furrow/config.toml whose boards
	// all clamp away leaves no board AND no signal — so lint is where they land
	// (running it once is explicit, unlike spamming every command's stderr).
	for _, w := range GlobalConfigWarnings() {
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "config-clamp", ID: "global-config", Msg: w})
	}
	return ps
}

// updatedSkewTolerance is how far ahead of this machine's clock an `updated`
// may sit before updated-in-future fires: two writers' clocks drift by
// seconds, not hours.
const updatedSkewTolerance = time.Hour

// lintHygieneProblems collects the board-hygiene findings that came out of
// operating boards by hand (projects t-chad): states no invariant forbids but
// that a periodic tidy pass kept re-finding. All warns — hygiene is advisory —
// and the config-driven one ships OFF. stale-inbox is not a board's
// convention — the board supplies only a number of days, and the meaning
// rides on a role furrow itself defines, the default lane `add` files into —
// and is off because no number of days is right for every board. A rule whose
// WORDS are a board's own does not belong here at all (core.lintCodes).
func (a *App) lintHygieneProblems(idx *core.Index) []core.Problem {
	var ps []core.Problem

	// updated-in-future: a hand-edited `updated` ahead of the clock (a 2099
	// stamp was measured) is invisible to every reader of that clock —
	// is:stale never fires, `-q 'updated:>=…'` always does, revisit's stale never
	// nudges — and the next ordinary write silently rewinds it. A little skew
	// between two machines' clocks is not a finding; an hour is (t-awr6).
	now := a.Clock.Now()
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Updated.After(now.Add(updatedSkewTolerance)) {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "updated-in-future", ID: t.ID,
				Msg: fmt.Sprintf("updated %s is ahead of the clock (now %s) — is:stale, `-q updated:` and revisit's stale read that stamp; any write (`furrow note %s`) re-stamps it",
					t.Updated.UTC().Format(core.TimeLayout), now.UTC().Format(core.TimeLayout), t.ID)})
		}
	}

	// priority-duplicate: two open tasks in one lane with one priority have no
	// order — `ls` sorts lane, priority, then id, so the tie reads as neither
	// creation nor intent — and nothing but a hand edit produces it (add
	// appends past the lane's max, a relative placement respaces). One finding per tie,
	// on the lowest id, naming the rest; the remedy is `set --before` (t-awr6).
	for _, tie := range priorityTies(idx) {
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "priority-duplicate", ID: tie.ids[0],
			Msg: fmt.Sprintf("priority %d in lane %q is shared with %s, so their order is undefined — `furrow set %s --before <ref>` (or --after) places them",
				tie.prio, tie.lane, strings.Join(tie.ids[1:], ", "), tie.ids[0])})
	}

	// stale-inbox ([lint].stale_inbox_days, OFF by default): the DEFAULT lane
	// ([lanes].default) is where `add` files a task nobody has placed yet, so
	// it is for triage, not storage — every other lane is one somebody chose,
	// and waiting there is fine — and an open task still sitting in it past the
	// threshold gets the nudge. Only the day count is the board's; the lane's
	// role is furrow's. Keyed on `updated` (the board's one staleness clock; a
	// note resets it, which is self-healing rather than gameable), and
	// deliberately shorter than [revisit].stale_days, which is lane-blind and a
	// revisit signal.
	if a.Cfg.LintStaleInboxDays > 0 {
		cutoff := a.Clock.Now().AddDate(0, 0, -a.Cfg.LintStaleInboxDays)
		for i := range idx.Tasks {
			t := &idx.Tasks[i]
			if t.Lane != a.Cfg.DefaultLane || t.Closed != nil {
				continue
			}
			if t.Updated.Before(cutoff) {
				ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "stale-inbox", ID: t.ID,
					Msg: fmt.Sprintf("sat in the intake lane %q for over %dd without an update — triage it (`furrow set %s --lane <lane>`, value/effort, an epic) or park it",
						a.Cfg.DefaultLane, a.Cfg.LintStaleInboxDays, t.ID)})
			}
		}
	}

	// done-draft (always on, but only once the board USES the repo dimension):
	// a done-lane task with no repo is
	// invisible to every repo-scoped read and mute on "which repo was this
	// for", exactly when it has become a record. DONE lane only, deliberately
	// narrower than "terminal": an icebox draft is a normal parked idea (the
	// central board keeps several on purpose), and a waiting draft is delegated
	// work whose repo may genuinely not exist yet — only finishing makes the
	// missing attribution a defect.
	if len(repoUniverse(idx, a.BoardRepos)) > 0 {
		for i := range idx.Tasks {
			t := &idx.Tasks[i]
			if t.Lane == a.Cfg.DoneLane && len(t.Repos) == 0 {
				ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "done-draft", ID: t.ID,
					Msg: fmt.Sprintf("task is done but attached to no repo — hidden from every repo-scoped read; `furrow set %s --add-repo <owner/repo>`, or archive it if the gap is deliberate", t.ID)})
			}
		}
	}
	return ps
}

// lintSeverityOverrides returns the [lint.severity] entries that name a REAL
// lint code — the validated map core.ApplySeverity consumes. Levels were
// already validated by the config loader (an invalid one clamped away with a
// warning), so this only drops the dead codes that lintConfigProblems warns
// about.
func (a *App) lintSeverityOverrides() map[string]string {
	if len(a.Cfg.LintSeverity) == 0 {
		return nil
	}
	out := make(map[string]string, len(a.Cfg.LintSeverity))
	for code, level := range a.Cfg.LintSeverity {
		if core.IsLintCode(code) {
			out[code] = level
		}
	}
	return out
}

// archivedIDs returns the task AND epic ids in the sibling archive store
// (.furrow/archive/), or nil for a store that is not file-backed (an in-memory
// app has no archive on disk). The dangling-link check treats these as known,
// so a [[id]] pointing at an archived task — or at an epic the v6 migration
// filed in the archive store — is not flagged. Construction mirrors Archive's;
// both List*IDs read shard filenames only (no parse), and a missing dir yields
// nil.
func (a *App) archivedIDs() ([]string, error) {
	if a.Dir == "" {
		return nil, nil
	}
	arc, err := a.archiveStore()
	if err != nil {
		return nil, err
	}
	ids, err := arc.ListTaskIDs()
	if err != nil {
		return nil, err
	}
	eids, err := arc.ListEpicIDs()
	if err != nil {
		return nil, err
	}
	return append(ids, eids...), nil
}

// lintArchive judges the archive store on the one invariant it carries —
// everything in it is done — and on its parked keys. An open task there is a
// sync that crossed an archive with a reopen (git's rename detection used to
// pair the archive's delete+add with the other side's edit and apply the
// reopen onto the ARCHIVE copy — t-pmz8), and no read shows it until it is
// brought back. A finished one outside the done lane is what a rename of
// [lanes].done leaves behind (archivedUnderOldName). `closed` tells the two
// apart, and the lane does not: a reopen always clears the stamp, while the
// old name may still be in [lanes].order, half-way through the rename or as a
// lane with another meaning.
// The keys get the hot store's unknown-shard-key, file named under archive/:
// upgrade raises this store and carries its unknown keys through, so a lint
// blind to it left the one tool that prunes them unpointed (t-c6nn).
// Shard integrity gets the hot store's empty-id, id-pattern, duplicate-id and
// shard-misnamed, for its tasks and its epics alike, file named under archive/
// (the id findings' messages open "archive/: "): every move between the stores
// refuses a duplicate in either (raiseMoveRefusals), and that refusal sends the
// operator here to find the extra shard (t-paax). duplicate-id also spans the
// two stores against the hot index idx: each index alone is unique there, so no
// Save refuses it, and before the mint consulted archive/ a new task could take
// a retired id unseen (t-erd6). The message tells the two states apart, since
// their ways out differ: two tasks under one id need a hand repair, which
// archive and unarchive refuse until it is made (refuseIDClash); one task in
// both is an interrupted move, which re-running either command finishes, or
// refuses with the hand merge in the cases their help names (pickFinishedBody,
// refuseAssetClash) — the help states that rule, so this finding points at it
// rather than restating it.
//
// archived is the archive's tasks, for the one rule that counts them beside the
// board's (epic-empty): this is Lint's only read of that store.
func (a *App) lintArchive(idx *core.Index) (_ []core.Problem, archived []core.Task, _ error) {
	if a.Dir == "" {
		return nil, nil, nil
	}
	arc, arcIdx, err := a.archiveLoad()
	if err != nil {
		return nil, nil, err
	}
	var ps []core.Problem
	parked := func(id, what string, keys, v13 []string) {
		ps = append(ps, parkedKeyProblems(id, what, keys, v13)...)
	}
	hot := make(map[string]*core.Task, len(idx.Tasks))
	for i := range idx.Tasks {
		hot[idx.Tasks[i].ID] = &idx.Tasks[i]
	}
	var oldName []*core.Task // finished, and not in the done lane
	idClash := false         // ... and unarchive refuses one of them for its id
	seen := map[string]int{}
	for _, p := range core.TaskIDProblems(arcIdx, a.Cfg.IDPattern()) {
		p.Msg = "archive/: " + p.Msg
		ps = append(ps, p)
	}
	for i := range arcIdx.Tasks {
		t := &arcIdx.Tasks[i]
		seen[t.ID]++
		h := hot[t.ID]
		if h != nil && seen[t.ID] == 1 {
			ps = append(ps, crossStoreDuplicate(h, t))
		}
		parked(t.ID, "task shard archive/"+core.TaskShards.File(t), t.ExtraKeys(), t.V13Keys())
		if t.Lane == a.Cfg.DoneLane {
			continue
		}
		clash := h != nil && !core.SameTask(h, t) // unarchive refuses it until then (refuseIDClash)
		if t.Closed != nil {
			oldName = append(oldName, t)
			idClash = idClash || clash || seen[t.ID] > 1
			continue
		}
		msg := fmt.Sprintf("is in archive/ but in lane %q — an archive and a reopen crossed in a sync; `furrow unarchive %s` brings it back to the board, or `furrow unarchive %s` then `furrow done %s` if it is finished", t.Lane, t.ID, t.ID, t.ID)
		if clash {
			msg = fmt.Sprintf("is in archive/ but in lane %q, and the board holds a different task under the id — repair the duplicate-id first, then unarchive the open task under the id it keeps", t.Lane)
		}
		ps = append(ps, core.Problem{Severity: core.SevError, Code: "archived-not-done", ID: t.ID, Msg: msg})
	}
	if len(oldName) > 0 {
		ps = append(ps, archivedUnderOldName(oldName, a.Cfg.DoneLane, idClash))
	}
	epics, err := arc.LoadEpics()
	if err != nil {
		return nil, nil, inArchive(err)
	}
	held := func() []core.ShardName {
		names, _ := epicShardsHeld(arc, true)
		return names
	}
	epicIDs := map[string]bool{}
	for _, p := range core.EpicIDProblems(epics, a.Cfg.EpicIDPattern(), held) {
		p.Msg = "archive/: " + p.Msg
		ps = append(ps, p)
	}
	for i := range epics {
		epicIDs[epics[i].ID] = true
	}
	namePs, err := lintShardNames(arc, true, func(id string) bool { return seen[id] > 0 }, func(id string) bool { return epicIDs[id] })
	if err != nil {
		return nil, nil, err
	}
	ps = append(ps, namePs...)
	for i := range epics {
		parked(epics[i].ID, "epic shard archive/"+core.EpicShards.File(&epics[i]), epics[i].ExtraKeys(), epics[i].V13Keys())
	}
	meta, err := arc.LoadMeta()
	if err != nil {
		return nil, nil, err
	}
	parked("archive", "archive/meta.json", meta.ExtraKeys(), nil)
	return ps, arcIdx.Tasks, nil
}

// archivedUnderOldName is archived-not-done for the finished tasks archive/
// holds outside the done lane. An archived task keeps its lane, so a rename of
// [lanes].done leaves every one of them under the old name. They are one finding,
// since the config is the cause and not a task, and they have to come back in one
// call: unarchive refuses a task without the archived deps it has.
//
// The commands for several find the tasks by query, and so do those for one whose
// id clashes, because the repair may give it another id.
func archivedUnderOldName(tasks []*core.Task, done string, idClash bool) core.Problem {
	names := map[string]bool{}
	for _, t := range tasks {
		names[strconv.Quote(t.Lane)] = true
	}
	in := fmt.Sprintf("%s instead of the done lane %q", strings.Join(slices.Sorted(maps.Keys(names)), ", "), done)
	id := tasks[0].ID
	if len(tasks) == 1 && !idClash {
		return core.Problem{Severity: core.SevError, Code: "archived-not-done", ID: id, Msg: fmt.Sprintf("is finished and in archive/, but in lane %s — [lanes].done was renamed after it was archived; `furrow unarchive %s` brings it back to the board, `furrow done %s` puts it in the done lane, and `furrow archive %s --yes` archives it again", in, id, id, id)}
	}
	if len(tasks) > 1 {
		id = "board"
	}
	first := ""
	if idClash {
		first = "repair the duplicate-id first; then "
	}
	q := core.ShellQuote(`is:closed -lane:"` + done + `"`)
	return core.Problem{Severity: core.SevError, Code: "archived-not-done", ID: id, Msg: fmt.Sprintf("%d finished task(s) in archive/ are in lane %s — [lanes].done was renamed after they were archived; %s`furrow unarchive $(furrow ls --archived --all-repos -q %s --ndjson | jq -r .id)` brings them back to the board, `furrow done -q %s --all-repos --yes` puts them in the done lane, and `furrow archive --all-repos --yes` archives again the ones that are old enough", len(tasks), in, first, q, q)}
}

// crossStoreDuplicate is lint's duplicate-id for an id the hot store (h) and
// archive/ (arc) both hold — the first archive/ copy when archive/ holds the id
// twice, which lint reports on its own row — worded for which of the two
// states it is.
func crossStoreDuplicate(h, arc *core.Task) core.Problem {
	msg := fmt.Sprintf("duplicate id across the board and archive/: %s is %q on the board and %q in archive/, two different tasks — archive and unarchive refuse it until it is repaired: %s", h.ID, h.Title, arc.Title, reIDRepair)
	if core.SameTask(h, arc) {
		msg = fmt.Sprintf("duplicate id across the board and archive/: %s is one task in both — an archive or unarchive stopped between its two writes, or a shard copied back by hand; `furrow unarchive %s` finishes it on the board, or `furrow archive %s --yes` in archive/ (done tasks only); either refuses instead, naming the hand merge, in the cases `furrow unarchive --help` names", h.ID, h.ID, h.ID)
	}
	return core.Problem{Severity: core.SevError, Code: "duplicate-id", ID: h.ID, Msg: msg}
}

// unknownKeyProblem is the one wording for the three machine-written file kinds
// (task and epic shards, meta.json) in either store, which all
// park unknown top-level keys now (core/passthrough.go). ok=false when the
// record carried none — the normal case — so callers stay a two-line `if`.
//
// furrow PRESERVES a key it does not know rather than silently destroying it on
// the next write. But preserving is not understanding, and silence is not safety,
// so say so. Two causes, both worth seeing:
//
//   - A field a NEWER furrow wrote without bumping the layout version, so no gate
//     fired. This binary carries it faithfully and IGNORES it: the task may be
//     sorted, filtered, or closed as if the field were not there. Update furrow.
//   - A typo in a hand-edited file ("lables"). Nothing removes an extra
//     IMPLICITLY — auto-deleting a key we don't understand IS the bug the
//     passthrough fixes — so it stays until the operator prunes it (`furrow
//     tidy --unknown-keys`, the deliberate exit). CLAUDE.md says never
//     hand-edit these files; this is why.
//
// A warning, never an error: the data is intact, and a board being read by a
// slightly older binary must not red anyone's CI.
func unknownKeyProblem(id, what string, keys []string) (core.Problem, bool) {
	if len(keys) == 0 {
		return core.Problem{}, false
	}
	return core.Problem{Severity: core.SevWarn, Code: "unknown-shard-key", ID: id,
		Msg: fmt.Sprintf("%s carries %d key(s) this furrow does not know (%s) — preserved on write, but IGNORED: update furrow, or drop them (`furrow tidy --unknown-keys`)",
			what, len(keys), strings.Join(keys, ", "))}, true
}

// parkedKeyProblems is lint's answer to the keys a task or epic shard carries
// that this layout does not have (keys, the record's ExtraKeys), told apart by
// cause. v13 is the ones among them the previous layout wrote and `furrow
// upgrade` converts (the record's V13Keys): shard-outdated, an ERROR, because
// the board declares this layout and the shard is not in it, so what those
// keys say is not read. The rest are unknown-shard-key. The two never share a
// key: the advice for an unknown key is `furrow tidy --unknown-keys`, which
// would delete for good what the upgrade carries over.
func parkedKeyProblems(id, what string, keys, v13 []string) []core.Problem {
	var ps []core.Problem
	if len(v13) > 0 {
		ps = append(ps, core.Problem{Severity: core.SevError, Code: "shard-outdated", ID: id,
			Msg: fmt.Sprintf("%s is in an older schema's shape (%s) on a board that declares schema v%d: this furrow reads none of those keys — run `furrow upgrade --yes` to convert it",
				what, strings.Join(v13, ", "), core.SchemaVersion)})
	}
	var unknown []string
	for _, k := range keys {
		if !slices.Contains(v13, k) {
			unknown = append(unknown, k)
		}
	}
	if p, ok := unknownKeyProblem(id, what, unknown); ok {
		ps = append(ps, p)
	}
	return ps
}

// joinInts renders line numbers for a message: "3, 7, 11". Shared by the
// conflict-marker lint rule and sync's pre-commit guard, so the two ways an
// operator meets the same defect read the same way.
func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

// humanBytes renders a byte count as a compact IEC size (B/KiB/MiB/…) for the
// oversized-asset lint message — e.g. 5<<20 -> "5.0 MiB". Presentation only.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// hasBlank reports whether any entry is empty or whitespace-only — the shape
// requireNonBlank refuses at write time and lint flags after the fact.
func hasBlank(vals []string) bool {
	for _, v := range vals {
		if strings.TrimSpace(v) == "" {
			return true
		}
	}
	return false
}

// priorityTie is one priority-duplicate finding's group: the open tasks that
// share one priority in one lane, ids sorted (the finding is filed under ids[0]).
type priorityTie struct {
	lane string
	prio int
	ids  []string
}

// priorityTies is every priority-duplicate group, ordered by lane then priority.
func priorityTies(idx *core.Index) []priorityTie {
	type slot struct {
		lane string
		prio int
	}
	ties := map[slot][]string{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Closed != nil {
			continue
		}
		k := slot{t.Lane, t.Priority}
		ties[k] = append(ties[k], t.ID)
	}
	var out []priorityTie
	for k, ids := range ties {
		if len(ids) > 1 {
			sort.Strings(ids)
			out = append(out, priorityTie{k.lane, k.prio, ids})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].lane != out[j].lane {
			return out[i].lane < out[j].lane
		}
		return out[i].prio < out[j].prio
	})
	return out
}
