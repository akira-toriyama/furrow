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
//   - epic-multi-active (warn) more epics of the active lane using one repo than
//     the board's limit lets in
//   - epic-unknown-lane (warn) an epic in a lane the board does not name
//   - epic-open-closed  (warn) an epic in an open lane with a closed timestamp
//   - epic-dep-missing / epic-dep-cycle (error), epic-dep-open (warn) — the
//     epic dep graph rules (epic_deps.go)
//   - epic-successor-missing / epic-successor-dep (error),
//     epic-successor-closed / epic-successor-standing (warn) — an open epic's
//     declared successor (epic_successor.go)
//
// Two epic rules are not here, because they read more than the two: epic-empty
// needs the archive's tasks (EmptyEpicProblems), and epic-no-active says what
// `revisit` does of the active epics (IdleRepos; worded in internal/app).
//
// terminal is the configured terminal-lane set: a done or parked task predating
// the epic it would have belonged to is not a defect, so those are exempt from
// epic-required. noSlot is the task lanes whose members take no repo slot for
// their epic (DeriveEpicRepos): epic-multi-active reads which repos an epic is
// using from its tasks. lanes is the board's epic lane roles: every rule that asks
// whether an epic is open, active or standing reads them, never a lane's name.
// maxActive is the board's [epic].max_active_per_repo (0 = no limit).
// requireEpic is the board's [lint].epic_required switch. The ids of the epics
// are judged as a task's are, by the one rule for both kinds (EpicIDProblems).
func EpicProblems(idx *Index, epics []Epic, terminal, noSlot map[string]bool, lanes EpicLanes, maxActive int, requireEpic bool) []Problem {
	var out []Problem

	byID := make(map[string]*Epic, len(epics))
	for i := range epics {
		byID[epics[i].ID] = &epics[i]
	}

	// epic-required is the board's to switch on ([lint].epic_required), because
	// nothing in furrow breaks on an unfiled task: `next` hands one out beside
	// the active epic's members, and `-q no:epic` lists them. Until v11 it fired
	// on every board with an epic, on the claim that an unfiled task is invisible
	// to next's epic scope — which the scope's own rule (EpicScope.admits in
	// internal/app) contradicts. Switched on, it still waits for the board's
	// first epic: with none there is nothing to file a task under.
	out = append(out, epicMembershipProblems(idx, byID, terminal, lanes, requireEpic && len(epics) > 0)...)
	out = append(out, activeEpicProblems(epics, DeriveEpicRepos(idx.Tasks, noSlot), lanes, maxActive)...)
	out = append(out, epicLaneProblems(epics, lanes)...)
	out = append(out, epicDepProblems(epics, lanes)...)
	out = append(out, epicSuccessorProblems(epics, lanes)...)

	sortProblems(out)
	return out
}

// EpicIDProblems is the id findings of a store's epics (Shards.IDProblems):
// empty-id, id-pattern (epicIDPattern nil skips it) and duplicate-id, the
// codes a task's ids have. held names the store's epic shards, for the
// empty-id finding; nil names no file.
func EpicIDProblems(epics []Epic, epicIDPattern *regexp.Regexp, held func() []ShardName) []Problem {
	recs := make([]*Epic, len(epics))
	for i := range epics {
		recs[i] = &epics[i]
	}
	return EpicShards.IDProblems(recs, epicIDPattern, held)
}

// epicMembershipProblems covers the task->epic edge: unfiled, dangling, and
// filed-under-a-closed-epic.
func epicMembershipProblems(idx *Index, byID map[string]*Epic, terminal map[string]bool, lanes EpicLanes, requireMembership bool) []Problem {
	var out []Problem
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
				t.Epic, t.ID, t.Epic, ShellQuote(lanes.Default))})
		}
	}
	return out
}

// RepoEpics is one repo and the epics of the active lane that are using it, by
// id.
type RepoEpics struct {
	Repo  string
	Epics []string
}

// ActiveEpicsByRepo counts the active lane the way its limit does: per repo,
// the epics there whose Slot names it. repos is DeriveEpicRepos' answer. The
// result is sorted by repo, each named in its smallest spelling, and a repo no
// active epic uses is not in it.
func ActiveEpicsByRepo(epics []Epic, repos map[string]EpicRepos, lanes EpicLanes) []RepoEpics {
	byRepo := map[string]*RepoEpics{} // keyed by the case-folded name
	for i := range epics {
		e := &epics[i]
		if !e.IsActive(lanes) {
			continue
		}
		for _, r := range repos[e.ID].Slot {
			k := strings.ToLower(r)
			u := byRepo[k]
			if u == nil {
				u = &RepoEpics{Repo: r}
				byRepo[k] = u
			}
			u.Repo = min(u.Repo, r)
			if !slices.Contains(u.Epics, e.ID) {
				u.Epics = append(u.Epics, e.ID)
			}
		}
	}
	out := make([]RepoEpics, 0, len(byRepo))
	for _, u := range byRepo {
		slices.Sort(u.Epics)
		out = append(out, *u)
	}
	slices.SortFunc(out, func(a, b RepoEpics) int { return strings.Compare(a.Repo, b.Repo) })
	return out
}

// OverActiveLimit is the repos that more epics of the active lane use than
// limit lets in: the entries of ActiveEpicsByRepo that exceed it. A limit of 0
// is no limit, and nothing is over it.
func OverActiveLimit(byRepo []RepoEpics, limit int) []RepoEpics {
	var out []RepoEpics
	for _, u := range byRepo {
		if limit > 0 && len(u.Epics) > limit {
			out = append(out, u)
		}
	}
	return out
}

// SplitOverLimit parts the repos over limit after a write by what the write did
// there: a repo in grown has more active epics than before it, one in kept has
// as many or fewer and was over already. before and after are
// ActiveEpicsByRepo's answers. Only grown is the write's doing, so only grown
// refuses a move or is told to the writer of a task.
func SplitOverLimit(before, after []RepoEpics, limit int) (grown, kept []RepoEpics) {
	had := make(map[string]int, len(before)) // folded repo -> its active epics
	for _, u := range before {
		had[strings.ToLower(u.Repo)] = len(u.Epics)
	}
	for _, u := range OverActiveLimit(after, limit) {
		if len(u.Epics) > had[strings.ToLower(u.Repo)] {
			grown = append(grown, u)
		} else {
			kept = append(kept, u)
		}
	}
	return grown, kept
}

// OverLimitList renders repos over the limit for a message, one per repo:
// `<repo> <count> (<id>, <id>, …)`.
func OverLimitList(over []RepoEpics) string {
	parts := make([]string, 0, len(over))
	for _, u := range over {
		parts = append(parts, fmt.Sprintf("%s %d (%s)", u.Repo, len(u.Epics), strings.Join(u.Epics, ", ")))
	}
	return strings.Join(parts, ", ")
}

// activeEpicProblems is epic-multi-active: more epics of the active lane using a
// repo than the board lets in. The other direction, a repo none of them is
// using, is IdleRepos'.
//
// The limit is per REPO, not per board: reads are repo-scoped by default, so
// forcing a switch every time you change repo would cost more than it
// buys. An epic takes a slot in EVERY repo its unfinished members name
// (EpicRepos.Slot, from repos) — a cross-repo epic really is "the current
// core" on both sides, and the arithmetic stays a count per repo rather than a
// special case.
func activeEpicProblems(epics []Epic, repos map[string]EpicRepos, lanes EpicLanes, maxActive int) []Problem {
	var out []Problem

	// A warn, because no write that reaches it is refused: app.EpicMove refuses
	// the move that adds an epic past the limit, but a write to a TASK (a member
	// of an active epic takes on a repo the others fill), a lowered limit and a
	// merge all land; the first two say so in a note. As an error it would stop
	// the push of the whole board for one such task. A board that wants it red
	// raises it in [lint.severity].
	//
	// Several repos fold into one finding, as epic-no-active's do and for the
	// same reason (internal/app's idleRepoProblems).
	if over := OverActiveLimit(ActiveEpicsByRepo(epics, repos, lanes), maxActive); len(over) > 0 {
		id, most := over[0].Repo, 0
		for _, u := range over {
			most = max(most, len(u.Epics))
		}
		subject := fmt.Sprintf("%d epics are active for %s (%s), over the limit of %d",
			len(over[0].Epics), id, strings.Join(over[0].Epics, ", "), maxActive)
		if len(over) > 1 {
			id = "board"
			subject = fmt.Sprintf("%d repos have more active epics than the limit of %d: %s", len(over), maxActive, OverLimitList(over))
		}
		out = append(out, Problem{SevWarn, "epic-multi-active", id, fmt.Sprintf(
			"%s — move one or more out of the active lane (`furrow epic move <id>... %s`), or raise the limit (`furrow config set epic.max_active_per_repo %d`)",
			subject, ShellQuote(lanes.Default), most)})
	}

	return out
}

// EmptyEpicProblems is epic-empty (warn): an open epic no task is filed under.
// Nothing else says so — with no task it uses no repo, so every repo-scoped read
// leaves it out, and it can be neither all done nor stuck. stores is every task
// list to look in, the archive's among them: an epic whose work is done and
// archived is not empty.
//
// An epic in the standing lane is left out: it waits for tasks by design. So is
// one whose lane is in doubt, which another finding reports first: a lane the
// config does not name (epic-unknown-lane) may be the standing one renamed, and
// an epic with a closed timestamp in an open lane (epic-open-closed) is one
// somebody closed.
//
// linked is the ids a body links to. `epic rm` refuses an epic that a body, a
// dep, a successor or a follower names, and a plan written ahead of its tasks is
// named by most of them, so there the way out is a closed lane instead.
func EmptyEpicProblems(epics []Epic, lanes EpicLanes, linked map[string]bool, stores ...[]Task) []Problem {
	filed, named := map[string]bool{}, map[string]bool{}
	for _, tasks := range stores {
		for i := range tasks {
			filed[tasks[i].Epic] = true
			named[tasks[i].Follows] = true
		}
	}
	for i := range epics {
		named[epics[i].Successor] = true
		for _, d := range epics[i].Deps {
			named[d] = true
		}
	}
	var out []Problem
	for i := range epics {
		e := &epics[i]
		inDoubt := !slices.Contains(lanes.Order, e.Lane) || e.Closed != nil
		if filed[e.ID] || inDoubt || !e.IsOpen(lanes) || e.IsStanding(lanes) {
			continue
		}
		ways := []string{
			fmt.Sprintf("file one under it (`furrow set <id> -e %s`)", e.ID),
			fmt.Sprintf("close it (`furrow epic done %s`)", e.ID),
		}
		if !named[e.ID] && !linked[e.ID] {
			ways = append(ways, fmt.Sprintf("delete it (`furrow epic rm %s`)", e.ID))
		} else if other := lanes.OtherCloses(e.ID); len(other) > 0 {
			ways = append(ways, fmt.Sprintf("close it as work not done (%s)", strings.Join(other, " or ")))
		}
		last := len(ways) - 1
		out = append(out, Problem{SevWarn, "epic-empty", e.ID,
			"epic has no task, on the board or in the archive — " + strings.Join(ways[:last], ", ") + " or " + ways[last]})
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
				len(ids), lane, strings.Join(ids, " "), ShellQuote(lanes.Done))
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
