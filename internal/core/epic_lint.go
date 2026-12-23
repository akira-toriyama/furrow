package core

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// EpicProblems runs the consistency rules that need BOTH the task index and the
// epic set. They are separated from Validate for one reason: Validate's contract
// is "everything derivable from the Index alone", and the epic set is a second
// store read. Smuggling it in as another parameter would make every caller of
// Validate load epics whether or not it cared.
//
// Rules:
//   - epic-required   (error) an OPEN task with no epic, once the board has any
//     — only on a board that asks for it (requireEpic)
//   - epic-missing    (error) a task pointing at an epic that does not exist
//   - epic-closed     (warn)  an open task under a closed epic
//   - epic-other-repo (warn)  an open task under an open epic that shares no
//     repo with it; several under one epic fold into one finding on the epic
//   - epic-multi-active (error) two epics in the active lane using the same repo
//   - epic-no-active  (warn)  a repo with open work that no epic in the active
//     lane is using
//   - epic-unknown-lane (warn) an epic in a lane the board does not name
//   - epic-open-closed  (warn) an epic in an open lane with a closed timestamp
//   - epic-id-pattern / epic-duplicate-id (error) the id-shape backstops
//   - epic-dep-missing / epic-dep-cycle (error), epic-dep-open (warn) — the
//     epic dep graph rules (epic_deps.go)
//   - epic-successor-missing / epic-successor-dep (error),
//     epic-successor-closed / epic-successor-standing (warn) — an open epic's
//     declared successor (epic_successor.go)
//
// terminal is the configured terminal-lane set: a done or parked task predating
// the epic it would have belonged to is not a defect, so those are exempt from
// epic-required. noSlot is the task lanes whose members take no repo slot for
// their epic (DeriveEpicRepos): the two active-lane rules read which repos an
// epic is using from its tasks. lanes is the board's epic lane roles: every rule that asks
// whether an epic is open, active or standing reads them, never a lane's name.
// epicIDPattern may be nil (skip the shape check). requireEpic is the board's
// [lint].epic_required switch.
func EpicProblems(idx *Index, epics []Epic, terminal, noSlot map[string]bool, lanes EpicLanes, epicIDPattern *regexp.Regexp, requireEpic bool) []Problem {
	var out []Problem

	byID := make(map[string]*Epic, len(epics))
	seen := map[string]int{}
	for i := range epics {
		e := &epics[i]
		byID[e.ID] = e

		seen[e.ID]++
		if seen[e.ID] == 2 {
			out = append(out, Problem{SevError, "epic-duplicate-id", e.ID, fmt.Sprintf("duplicate epic id: %s", e.ID)})
		}
		if epicIDPattern != nil && !epicIDPattern.MatchString(e.ID) {
			out = append(out, Problem{SevError, "epic-id-pattern", e.ID, fmt.Sprintf("epic id %q does not match the configured epic id pattern", e.ID)})
		}
	}

	// epic-required is the board's to switch on ([lint].epic_required), because
	// nothing in furrow breaks on an unfiled task: `next` hands one out beside
	// the active epic's members, and `-q no:epic` lists them. Until v11 it fired
	// on every board with an epic, on the claim that an unfiled task is invisible
	// to next's epic scope — which the scope's own rule (EpicScope.admits in
	// internal/app) contradicts. Switched on, it still waits for the board's
	// first epic: with none there is nothing to file a task under.
	out = append(out, epicMembershipProblems(idx, byID, terminal, lanes, requireEpic && len(epics) > 0)...)
	out = append(out, activeEpicProblems(idx, epics, DeriveEpicRepos(idx.Tasks, noSlot), terminal, lanes)...)
	out = append(out, epicLaneProblems(epics, lanes)...)
	out = append(out, epicDepProblems(epics, lanes)...)
	out = append(out, epicSuccessorProblems(epics, lanes)...)

	sortProblems(out)
	return out
}

// epicMembershipProblems covers the task->epic edge: unfiled, dangling, and
// filed-under-a-closed-epic.
func epicMembershipProblems(idx *Index, byID map[string]*Epic, terminal map[string]bool, lanes EpicLanes, requireMembership bool) []Problem {
	var out []Problem
	strangers := map[string][]Problem{} // epic id -> its epic-other-repo members, in index order
	var strangerEpics []*Epic           // those epics, in first-seen order
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if terminal[t.Lane] {
			continue // a finished task predating its epic is not a defect
		}
		if t.Epic == "" {
			// An ERROR, not a warn, because the board that switched it on did so
			// to gate on it, and deliberately not enforced at `add`: capture
			// stays frictionless.
			if requireMembership {
				out = append(out, Problem{SevError, "epic-required", t.ID,
					"open task has no epic — file it with `furrow set " + t.ID + " -e <epic>`"})
			}
			continue
		}
		e, ok := byID[t.Epic]
		if !ok {
			out = append(out, Problem{SevError, "epic-missing", t.ID, fmt.Sprintf("epic %q does not exist", t.Epic)})
			continue
		}
		if !e.IsOpen(lanes) {
			// Warn, not error: closing an epic ahead of its tail is untidy, not broken,
			// and the data is intact. It clears when the task closes, moves to a
			// terminal lane, is re-filed, or the epic is reopened.
			out = append(out, Problem{SevWarn, "epic-closed", t.ID, fmt.Sprintf(
				"epic %s is closed but this task is still open — re-file it (`furrow set %s -e <epic>`) or reopen the epic (`furrow epic move %s %s`)",
				t.Epic, t.ID, t.Epic, lanes.Default)})
			continue
		}
		if msg := epicOtherRepoMsg(t, e); msg != "" {
			if len(strangers[e.ID]) == 0 {
				strangerEpics = append(strangerEpics, e)
			}
			strangers[e.ID] = append(strangers[e.ID], Problem{SevWarn, "epic-other-repo", t.ID, msg})
		}
	}
	// One member keeps the per-task line (id = the task, the fix spelled for
	// it). Several under one epic fold into ONE problem on the epic, every id in
	// the message — epic-no-active's fold, for its reason: an epic that reaches
	// into many repos while naming one (a fleet-wide change filed under its hub
	// repo) printed a line per member, 27 of them for one epic on the board that
	// asked for this rule, and a wall the reader scrolls past no longer warns.
	for _, e := range strangerEpics {
		ps := strangers[e.ID]
		if len(ps) == 1 {
			out = append(out, ps[0])
			continue
		}
		ids := make([]string, len(ps))
		for i, p := range ps {
			ids[i] = p.ID
		}
		sort.Strings(ids) // by id, not by board position: a reorder must not reword the finding
		out = append(out, Problem{SevWarn, "epic-other-repo", e.ID, fmt.Sprintf(
			"%d open member tasks share no repo with this epic (%s): %s — re-file them (`furrow set <id> -e <epic>`), or add their repos to the epic (`furrow epic set %s --add-repo <repo>`)",
			len(ps), strings.Join(e.Repos, ", "), strings.Join(ids, ", "), e.ID)})
	}
	return out
}

// EpicOtherRepoProblems is the epic-other-repo rule on its own, over tasks a
// write has just filed or re-homed: the same finding, under the same
// exemptions, that EpicProblems reports on a lint run — so the command that
// put a task in another repo's epic can say so at once, where lint says it at
// the next run. A task in a terminal lane, with no epic, or under an epic
// that is missing or closed has none (the last two are other findings). One
// problem per task, never folded: a write names the tasks it just wrote.
func EpicOtherRepoProblems(tasks []*Task, epics []Epic, terminal map[string]bool, lanes EpicLanes) []Problem {
	byID := make(map[string]*Epic, len(epics))
	for i := range epics {
		byID[epics[i].ID] = &epics[i]
	}
	var out []Problem
	for _, t := range tasks {
		if terminal[t.Lane] || t.Epic == "" {
			continue
		}
		e, ok := byID[t.Epic]
		if !ok || !e.IsOpen(lanes) {
			continue
		}
		if msg := epicOtherRepoMsg(t, e); msg != "" {
			out = append(out, Problem{SevWarn, "epic-other-repo", t.ID, msg})
		}
	}
	return out
}

// epicOtherRepoMsg is the epic-other-repo finding for t filed under e, "" when
// there is none. The two sides are the repos each names: the epic's, and the
// task's own plus its assignee repo — a task delegated to a repo of the epic
// is that repo's work, filed in that repo's epic, whichever repo it belongs
// to. A side that names no repo (a draft; an epic of no repo) has nothing to
// disagree with. Names compare case-folded, as repos do everywhere.
//
// A warn, never an error: an epic that reaches into another repo is legal, and
// only its owner knows whether the task was filed in the wrong epic or the
// epic lists repos its work does not touch. Sharing ONE repo is enough — a
// task of one repo among an epic's several is the ordinary cross-repo epic,
// and warning on "not a subset" fired on 139 of 341 open tasks of the board
// that asked for this rule, against 13 for "nothing in common".
func epicOtherRepoMsg(t *Task, e *Epic) string {
	mine := append([]string(nil), t.Repos...)
	if t.AssigneeRepo != "" && !hasRepoFold(mine, t.AssigneeRepo) {
		mine = append(mine, t.AssigneeRepo)
	}
	if len(mine) == 0 || len(e.Repos) == 0 {
		return ""
	}
	for _, r := range mine {
		if hasRepoFold(e.Repos, r) {
			return ""
		}
	}
	return fmt.Sprintf("epic %s is of %s and this task of %s — no repo in common: re-file the task (`furrow set %s -e <epic>`), or add its repo to the epic (`furrow epic set %s --add-repo <repo>`)",
		e.ID, strings.Join(e.Repos, ", "), strings.Join(mine, ", "), t.ID, e.ID)
}

// hasRepoFold reports whether repos names repo, case-folded.
func hasRepoFold(repos []string, repo string) bool {
	for _, r := range repos {
		if strings.EqualFold(r, repo) {
			return true
		}
	}
	return false
}

// activeEpicProblems covers the per-repo invariant of the active lane, in both
// directions.
//
// The constraint is per REPO, not per board: reads are repo-scoped by default, so
// forcing a switch every time you change repo would cost more than it
// buys. An epic takes a slot in EVERY repo its unfinished members name
// (EpicRepos.Slot, from repos) — a cross-repo epic really is "the current
// core" on both sides, and the arithmetic stays a count per repo rather than a
// special case. Both directions ask which epic is USING a repo, so neither
// reads EpicRepos.Member: an active epic whose work in a repo is over leaves
// that repo idle.
func activeEpicProblems(idx *Index, epics []Epic, repos map[string]EpicRepos, terminal map[string]bool, lanes EpicLanes) []Problem {
	var out []Problem

	// A repo name compares case-insensitively, as every match of one does
	// (anyRepoMatch), so both maps below are keyed by fold(r). #489 folded the
	// slot map alone and the idle lookup joined it by the task's raw spelling,
	// so an epic spelled Foo-Bar/baz covered no open work spelled the same way
	// (t-5h94). A problem names the repo in the smallest spelling the live
	// entities carry, never the fold's: the fold is a key, not a name.
	spelling := map[string]string{} // fold(r) -> the spelling to report
	fold := func(r string) string {
		k := strings.ToLower(r)
		if cur, ok := spelling[k]; !ok || r < cur {
			spelling[k] = r
		}
		return k
	}

	// fold(repo) -> the epics in the active lane taking its slot, each once.
	activeByRepo := map[string][]string{}
	for i := range epics {
		e := &epics[i]
		if !e.IsActive(lanes) {
			continue
		}
		for _, r := range repos[e.ID].Slot {
			k := fold(r)
			if ids := activeByRepo[k]; len(ids) == 0 || ids[len(ids)-1] != e.ID {
				activeByRepo[k] = append(ids, e.ID)
			}
		}
	}
	for k, ids := range activeByRepo {
		if len(ids) < 2 {
			continue
		}
		sort.Strings(ids)
		repo := spelling[k]
		// app.EpicMove refuses the move that would do this. A write to a TASK is
		// never refused, and reaches it: a member of one active epic that takes
		// on a repo another active epic is using. So does a merge.
		out = append(out, Problem{SevError, "epic-multi-active", repo, fmt.Sprintf(
			"%d epics are active for %s (%s) — move all but one out of the active lane (`furrow epic move <id>... %s`)",
			len(ids), repo, strings.Join(ids, ", "), lanes.Default)})
	}

	// The other direction: a repo carrying open work with no epic open. furrow
	// deliberately does not pick the next epic when one is closed — choosing is the
	// judgement call — so this warning is what does the nagging until a human does.
	//
	// It stays quiet on a board that has declared no epics at all: nagging a
	// board to activate one of the zero epics it has is noise, and a warning
	// that fires on every clean board is one the reader stops reading.
	if len(epics) == 0 {
		return out
	}
	openRepos := map[string]bool{}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if terminal[t.Lane] {
			continue
		}
		for _, r := range t.Repos {
			openRepos[fold(r)] = true
		}
	}
	var idle []string
	for k := range openRepos {
		if len(activeByRepo[k]) == 0 {
			idle = append(idle, spelling[k])
		}
	}
	sort.Strings(idle)
	// One idle repo keeps the targeted per-repo line (id = the repo, the fix
	// spelled for it). Several fold into ONE problem: on a board with many
	// dormant repos this warn used to print one line per repo on every
	// lint/sync/hook run, and a wall the reader scrolls past is a warn that
	// no longer warns. The fold keeps every repo NAME in the
	// message — information intact, only the line count collapses — with the
	// synthetic id "board" (the archive-backlog precedent: a finding about no
	// single entity gets a synthetic id). The code stays `epic-no-active`
	// either way, so --code / --exclude-code / ignore_codes are unaffected.
	if len(idle) == 1 {
		out = append(out, Problem{SevWarn, "epic-no-active", idle[0],
			"no active epic for " + idle[0] + " — pick one with `furrow epic ls -r " + idle[0] + "` + `furrow epic move <id> " + lanes.Active + "`"})
	} else if len(idle) > 1 {
		out = append(out, Problem{SevWarn, "epic-no-active", "board", fmt.Sprintf(
			"no active epic for %d repos with open work (%s) — pick one per repo you are working in: `furrow epic ls -r <repo>` + `furrow epic move <id> %s`",
			len(idle), strings.Join(idle, ", "), lanes.Active)})
	}
	return out
}

// epicLaneProblems covers an epic's lane against the board's [epic.lanes]. Both
// findings are warns: every read has an answer for the state (Epic.Lane), and
// an error would stop the push of a board that is half-way through renaming a
// lane.
//
//   - epic-unknown-lane: the task rule's twin (unknown-lane in Validate). The
//     lane left the config, or a hand edit wrote one that was never in it.
//   - epic-open-closed: the lane says open and `closed` says when it closed.
//     No write leaves the two apart (Epic.EnterLane); a merge can, when the
//     other side closed the epic with a furrow from before layout v14, and the
//     lane wins, so the close is lost without a word. A lane taken out of
//     epic.lanes.closed does the same to every epic in it. Not reported in an
//     unknown lane, whose own finding comes first, nor the other way round: a
//     closed lane with no timestamp is what adding a lane to
//     epic.lanes.closed leaves behind.
//
// Both fold to one finding per LANE, because the cause usually is the lane's
// and not the epic's: a renamed done lane holds every epic the board ever
// finished. One epic keeps the targeted form (id = the epic); several get the
// synthetic id "board", as in epic-no-active, and the command that takes them
// all.
func epicLaneProblems(epics []Epic, lanes EpicLanes) []Problem {
	unknown, reopened := map[string][]string{}, map[string][]string{} // lane -> its epics
	for i := range epics {
		e := &epics[i]
		switch {
		case !slices.Contains(lanes.Order, e.Lane):
			unknown[e.Lane] = append(unknown[e.Lane], e.ID)
		case e.IsOpen(lanes) && e.Closed != nil:
			reopened[e.Lane] = append(reopened[e.Lane], e.ID)
		}
	}
	var out []Problem
	for lane, ids := range unknown {
		sort.Strings(ids) // by id, not by board position: a reorder must not reword the finding
		id, subject, put := ids[0], fmt.Sprintf("lane %q", lane), "the epic"
		if len(ids) > 1 {
			id, subject, put = "board", fmt.Sprintf("%d epics are in one lane: %q", len(ids), lane), "them"
		}
		msg := fmt.Sprintf("%s is not a configured epic lane (%s) — `furrow epic move %s <lane>` puts %s in one",
			subject, strings.Join(lanes.Order, ", "), strings.Join(ids, " "), put)
		if lane != "" { // no config can name the empty lane
			msg += fmt.Sprintf(", or add %q to [epic.lanes].order in config.toml", lane)
		}
		out = append(out, Problem{SevWarn, "epic-unknown-lane", id, msg})
	}
	for lane, ids := range reopened {
		sort.Strings(ids)
		id := ids[0]
		msg := fmt.Sprintf("epic has a closed timestamp but sits in %q, an open lane, so it reads as open — `furrow epic done %s` closes it again", lane, id)
		if len(ids) > 1 {
			id = "board"
			msg = fmt.Sprintf("%d epics have a closed timestamp but sit in %q, an open lane, so they read as open — `furrow epic move %s %s` closes them again",
				len(ids), lane, strings.Join(ids, " "), lanes.Done)
		}
		if lane != lanes.Default && lane != lanes.Active && lane != lanes.Standing { // a role's lane cannot be closed
			msg += fmt.Sprintf(", or add %q to [epic.lanes].closed in config.toml", lane)
		}
		out = append(out, Problem{SevWarn, "epic-open-closed", id, msg})
	}
	return out
}

// sortProblems is THE order every Problem list leaves core in — severity
// (error before warn), then id, then message — so two runs over the same
// board print identically. One function: four rules
// carried their own copy, and due.go's had dropped the severity key, so its
// error (due-overdue) and warn (due-today) rows came back interleaved by id
// (t-2xqp).
func sortProblems(ps []Problem) {
	sort.SliceStable(ps, func(a, b int) bool {
		if ps[a].Severity != ps[b].Severity {
			return ps[a].Severity < ps[b].Severity // "error" < "warn"
		}
		if ps[a].ID != ps[b].ID {
			return ps[a].ID < ps[b].ID
		}
		return ps[a].Msg < ps[b].Msg
	})
}
