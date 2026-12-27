package core

import (
	"fmt"
	"strings"
	"time"
)

// Revisit reason codes — the machine-readable signal an agent keys on to decide
// what to fix. Stable strings: they are part of the `furrow revisit --json`
// contract.
const (
	RevisitValueUnset  = "value-unset"  // Value estimate is unset
	RevisitEffortUnset = "effort-unset" // Effort estimate is unset
	RevisitStale       = "stale"        // not updated within the stale threshold
	RevisitDepDone     = "dep-done"     // the task has deps, and every one is in the done lane
	RevisitNoRepo      = "no-repo"      // repos is empty — the task is a draft awaiting a repo
	// The EPIC signals are about an epic, not a task: they need the member
	// index, so RevisitReasons (pure, per-task) does not compute them — the app
	// layer does (App.RevisitEpics, read as `furrow revisit --epics`). They live
	// here so the `furrow revisit --json` reason vocabulary has one home.
	RevisitEpicAllDone = "epic-all-done" // an open epic whose members are ALL in the done lane, the dropped ones left out — consider closing it
	RevisitEpicStuck   = "epic-stuck"    // an epic `next` reads that holds unfinished members and hands out none (standing and waiting epics exempt)
	// RevisitEpicStale is the ACTIVE-epic-untouched signal. It is measured in DAYS
	// (the [revisit].stale_days clock every other signal uses), not in sessions:
	// furrow has no notion of a session, and inventing a second clock so that one
	// signal could use it would put two thresholds on the same board.
	RevisitEpicStale = "epic-stale"
	// RevisitEpicDepDone is dep-done's epic-level twin (v7): a parked epic whose
	// Deps are ALL closed — every epic it waited on is done, so it is this one's
	// turn to be opened. It never fires for the active epic (already open), nor
	// for one that is all done (epic-all-done asks for the close), and stays quiet
	// while any dep is open or dangling: a broken edge is lint's epic-dep-missing,
	// and "time to open" must not be said on a broken graph.
	RevisitEpicDepDone = "epic-dep-done"
)

// RevisitCodeList returns every revisit signal code — the complete `furrow
// revisit --json` reason vocabulary, in the canonical per-task order (the
// epic signals last, since RevisitReasons cannot emit them). Like
// LintCodeList it is the single machine-readable registry the docs are checked
// against (`furrow vocab revisit-codes` → scripts/check-docs-vocab.sh): the
// 2026-07 audit found the prose copies of this list missing the container
// signals (v5's, now the epic ones) in three places. TestRevisitCodeListMatchesConstants pins this list
// to the const block above, so a new constant cannot be forgotten here.
func RevisitCodeList() []string {
	return []string{
		RevisitNoRepo,
		RevisitValueUnset,
		RevisitEffortUnset,
		RevisitStale,
		RevisitDepDone,
		RevisitEpicAllDone,
		RevisitEpicStuck,
		RevisitEpicStale,
		RevisitEpicDepDone,
	}
}

// RevisitReason is one signal that a task's metadata may need a fresh judgment.
// Code is the stable machine key; Detail is human/agent-readable context. Detail
// is deliberately factual and never names a CLI verb — keeping core decoupled
// from the cli layer (the agent maps a code to the setter to run).
type RevisitReason struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// RevisitReasons computes the re-evaluation signals for t at time now, given the
// stale threshold in days and the set of ids currently in the done lane. It is
// pure: eligibility (e.g. excluding terminal-lane tasks) is the caller's job;
// this only reports signals, and it is the OPEN task's set — a task in a parked
// lane revisit reads gets ParkedRevisitReasons instead. Reasons come back in a stable order
// (no-repo, value, effort, stale, dep-done), each code at most once, so output is
// deterministic. A staleDays <= 0 disables the stale signal, and so
// does startHolds: a start still ahead in a lane that reads it. Such a task is
// MEANT to sit untouched until its day, and that day has a finding of its own
// (start-passed). A due ahead does not hold stale back here: a deadline is no
// reason to leave open work alone.
func RevisitReasons(t Task, now time.Time, staleDays int, doneIDs map[string]bool, startHolds bool) []RevisitReason {
	rs := []RevisitReason{}
	if len(t.Repos) == 0 {
		rs = append(rs, RevisitReason{Code: RevisitNoRepo, Detail: "attached to no repo (draft)"})
	}
	if t.Value == nil {
		rs = append(rs, RevisitReason{Code: RevisitValueUnset, Detail: "value estimate missing"})
	}
	if t.Effort == nil {
		rs = append(rs, RevisitReason{Code: RevisitEffortUnset, Detail: "effort estimate missing"})
	}
	if !startHolds && IsStale(t, now, staleDays) {
		rs = append(rs, staleReason(t, now, staleDays))
	}
	return append(rs, depDoneReasons(t, doneIDs)...)
}

// ParkedRevisitReasons is RevisitReasons for a task in a parked lane the board
// asked revisit to keep watching ([revisit].watch_lanes). Such a task is not
// work to weigh, so the draft and estimate signals stay out; what remains are
// the two that say its wait may be over:
//
//   - stale, withheld while the wait has a clock of its own — a start or a due
//     still ahead (startHolds, and dueCounts: the lane is one [start] or [due]
//     reads, so the date speaks when it arrives) or a dep revisit still reads
//     (readIDs: its close may bring the dep-done below; until then the dep is
//     itself in front of the reader). A parked task with none is the one no
//     other read brings back, and elapsed time is all that is left to ask "still
//     waiting?" with;
//   - dep-done, once every dep is done, exactly as for an open task.
//
// readIDs is the tasks revisit reads: the open ones and those parked in a
// watched lane, never a done one. A dep outside both sets — frozen in a lane
// nobody watches, or a dangling edge — will never report back, so it holds
// nothing back: waiting on it is waiting on nothing the board can see. Pure
// like RevisitReasons: which lanes are read is the caller's job.
func ParkedRevisitReasons(t Task, now time.Time, staleDays int, doneIDs, readIDs map[string]bool, startHolds, dueCounts bool) []RevisitReason {
	ownClock := startHolds || dueCounts && t.Due != nil && t.Due.After(now)
	for _, dep := range t.Deps {
		if readIDs[dep] {
			ownClock = true
		}
	}
	rs := []RevisitReason{}
	if !ownClock && IsStale(t, now, staleDays) {
		rs = append(rs, staleReason(t, now, staleDays))
	}
	return append(rs, depDoneReasons(t, doneIDs)...)
}

// staleReason words the stale signal; the caller has already tested IsStale.
func staleReason(t Task, now time.Time, staleDays int) RevisitReason {
	days := int(now.Sub(t.Updated).Hours() / 24)
	return RevisitReason{Code: RevisitStale, Detail: fmt.Sprintf("no update in %dd (threshold %dd)", days, staleDays)}
}

// depDoneReasons is the one dep-done of a task whose deps are all done
// (DepsDone), and none for a task with no dep or one still to come. A dep that
// closes while another is open frees nothing: a write that then moves the task
// to a lane `next` reads is refused (ready-blocked).
func depDoneReasons(t Task, doneIDs map[string]bool) []RevisitReason {
	if len(t.Deps) == 0 || !DepsDone(&t, doneIDs) {
		return nil
	}
	detail := fmt.Sprintf("dep %s is done", t.Deps[0])
	if len(t.Deps) > 1 {
		n, more := CapNames(len(t.Deps))
		detail = fmt.Sprintf("all %d deps are done (%s%s)", len(t.Deps), strings.Join(t.Deps[:n], ", "), more)
	}
	return []RevisitReason{{Code: RevisitDepDone, Detail: detail}}
}

// CapNames is the "name a few, count the rest" rule the human lines share:
// the first maxNamed of n items are named and the remainder is a count. It
// returns how many to name and the ", +N more" suffix ("" when none). Every
// line that names ids reads it from here, so the cap is one number.
func CapNames(n int) (named int, more string) {
	const maxNamed = 3
	if n <= maxNamed {
		return n, ""
	}
	return maxNamed, fmt.Sprintf(", +%d more", n-maxNamed)
}

// IsStale reports whether t has gone without an update for at least staleDays
// (staleDays <= 0 disables staleness — nothing is ever stale). THE one
// definition of "stale": revisit's stale signal and the query's `is:stale` both
// call it, so the two can never drift. It is a pure age test — it says nothing
// about the task being open, and nothing about a parked task's wait having a
// clock of its own (ParkedRevisitReasons); callers wanting revisit's view
// compose it with their own lane eligibility (e.g. `-q 'is:open is:stale'`).
func IsStale(t Task, now time.Time, staleDays int) bool {
	return staleDays > 0 && now.Sub(t.Updated) >= time.Duration(staleDays)*24*time.Hour
}
