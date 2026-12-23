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
// epic-empty is the one epic rule not here: it needs the archive's tasks too
// (EmptyEpicProblems).
//
// terminal is the configured terminal-lane set: a done or parked task predating
// the epic it would have belonged to is not a defect, so those are exempt from
// epic-required. noSlot is the task lanes whose members take no repo slot for
// their epic (DeriveEpicRepos): the two active-lane rules read which repos an
// epic is using from its tasks. lanes is the board's epic lane roles: every rule that asks
// whether an epic is open, active or standing reads them, never a lane's name.
// maxActive is the board's [epic].max_active_per_repo (0 = no limit).
// epicIDPattern may be nil (skip the shape check). requireEpic is the board's
// [lint].epic_required switch.
func EpicProblems(idx *Index, epics []Epic, terminal, noSlot map[string]bool, lanes EpicLanes, maxActive int, epicIDPattern *regexp.Regexp, requireEpic bool) []Problem {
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
	out = append(out, activeEpicProblems(idx, epics, DeriveEpicRepos(idx.Tasks, noSlot), terminal, lanes, maxActive)...)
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
// as many or fewer and was over already. before and after are ActiveEpicsByRepo's answers. Only
// grown is the write's doing, so only grown refuses a move or is told to the
// writer of a task.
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

// activeEpicProblems covers the active lane per repo, in both directions: more
// epics using a repo than the board lets in, and none.
//
// The limit is per REPO, not per board: reads are repo-scoped by default, so
// forcing a switch every time you change repo would cost more than it
// buys. An epic takes a slot in EVERY repo its unfinished members name
// (EpicRepos.Slot, from repos) — a cross-repo epic really is "the current
// core" on both sides, and the arithmetic stays a count per repo rather than a
// special case. Both directions ask which epic is USING a repo, so neither
// reads EpicRepos.Member: an active epic whose work in a repo is over leaves
// that repo idle.
func activeEpicProblems(idx *Index, epics []Epic, repos map[string]EpicRepos, terminal map[string]bool, lanes EpicLanes, maxActive int) []Problem {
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

	byRepo := ActiveEpicsByRepo(epics, repos, lanes)
	taken := map[string]bool{} // fold(repo) -> an epic in the active lane is using it
	for i := range byRepo {
		taken[fold(byRepo[i].Repo)] = true
	}
	// A warn, because no write that reaches it is refused: app.EpicMove refuses
	// the move that adds an epic past the limit, but a write to a TASK (a member
	// of an active epic takes on a repo the others fill), a lowered limit and a
	// merge all land; the first two say so in a note. As an error it would stop
	// the push of the whole board for one such task. A board that wants it red
	// raises it in [lint.severity].
	//
	// Several repos fold into one finding, as epic-no-active's do below and for
	// the same reason.
	if over := OverActiveLimit(byRepo, maxActive); len(over) > 0 {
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
			subject, lanes.Default, most)})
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
		if !taken[k] {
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
func EmptyEpicProblems(epics []Epic, lanes EpicLanes, stores ...[]Task) []Problem {
	filed := map[string]bool{}
	for _, tasks := range stores {
		for i := range tasks {
			filed[tasks[i].Epic] = true
		}
	}
	var out []Problem
	for i := range epics {
		e := &epics[i]
		inDoubt := !slices.Contains(lanes.Order, e.Lane) || e.Closed != nil
		if filed[e.ID] || inDoubt || !e.IsOpen(lanes) || e.IsStanding(lanes) {
			continue
		}
		out = append(out, Problem{SevWarn, "epic-empty", e.ID, fmt.Sprintf(
			"epic has no task, on the board or in the archive — file one under it (`furrow set <id> -e %s`), close it (`furrow epic done %s`) or delete it (`furrow epic rm %s`)",
			e.ID, e.ID, e.ID)})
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
