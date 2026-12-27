package app

import (
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The declared successor's read side: what `epic show` says will open after
// the epic, what `epic done` proposes from the closed epic's declaration, and
// what `brief` names when no epic is active — one resolution and one JSON
// object (`successor_resolved`) for all three. The declaration itself is
// written by EpicSet (checkSuccessor).

// The reasons a declared successor is proposed with a caveat, or not at all.
// "" (null in --json) is the plain proposal: open it. The CLI prints the
// human line per reason; a consumer branches on the field, never the text.
const (
	SuccessorActive   = "active"    // the epic is already active: no switch to make
	SuccessorAllDone  = "all-done"  // its members are all done: it is to be closed, not opened (Finished)
	SuccessorSlotHeld = "slot-held" // active epics fill a repo it needs (Held)
	SuccessorClosed   = "closed"    // it (and every epic its own chain leads to) is closed
	SuccessorMissing  = "missing"   // the declared id names no epic
)

// ResolvedSuccessor is the answer an epic's declaration gives: the epic to open
// next (ID), resolved from what DeclaredBy declared (Declared) by walking past
// closed epics along their own chains (Skipped), with the one Reason it cannot
// simply be activated, the deps it would still cross (OpenDeps) and, when
// slot-held, the holders (Held: repo -> epics). Reason, OpenDeps and Held are
// judged as of the declarer's close — a declarer still open is counted as
// closed, so it is never its own successor's holder or open dep. Finished is
// what `revisit --epics` says of an all-done one, for the human line only. It is
// display data, never a gate.
type ResolvedSuccessor struct {
	ID         string              `json:"id"`
	Title      string              `json:"title"`
	State      string              `json:"state"` // open | closed | missing
	Declared   string              `json:"declared"`
	DeclaredBy string              `json:"declared_by"`
	Reason     string              `json:"reason"`
	Skipped    []string            `json:"skipped"`
	OpenDeps   []string            `json:"open_deps"`
	Held       map[string][]string `json:"held"`
	Finished   string              `json:"-"`
}

// SuccessorSuggest resolves the declared successor of the epic id. nil when
// the epic declares none; best-effort, never an error (an unreadable board
// is a silent nil, as PreviousActiveSuggest treats it).
func (r *EpicsRead) SuccessorSuggest(closedID string) *ResolvedSuccessor {
	if !r.ok {
		return nil
	}
	return successorSuggestIn(r.epics, closedID, r.members, r.lanes, r.limit)
}

// successorSuggestIn is SuccessorSuggest over a loaded epic set and its
// members. The walk
// follows successor pointers from the declaration until an open epic or a
// dead end: a missing id, an empty pointer, or an id already visited (a cycle
// a merge landed). A dead end past the declared epic reports the DECLARED epic
// as closed — the plan as written is what the human must re-judge, and lint's
// epic-successor-closed already names it while the declarer is open.
func successorSuggestIn(epics []core.Epic, closedID string, members epicMembers, lanes core.EpicLanes, limit int) *ResolvedSuccessor {
	byID := core.EpicsByID(epics)
	from := byID[closedID]
	if from == nil || from.Successor == "" {
		return nil
	}
	if from.IsOpen(lanes) {
		// The answer is the one the close will give: judge it on a copy of the
		// set where the declarer is already closed.
		closed := append([]core.Epic(nil), epics...)
		for i := range closed {
			if closed[i].ID == closedID {
				closed[i].EnterLane(lanes, lanes.Done, closed[i].Created)
			}
		}
		epics, byID = closed, core.EpicsByID(closed)
	}
	s := &ResolvedSuccessor{Declared: from.Successor, DeclaredBy: closedID, Skipped: []string{}, OpenDeps: []string{}}
	seen := map[string]bool{closedID: true}
	for id := from.Successor; ; {
		if seen[id] {
			return s.closedDeadEnd(byID)
		}
		seen[id] = true
		e, ok := byID[id]
		switch {
		case !ok && id == s.Declared:
			s.ID, s.State, s.Reason = id, "missing", SuccessorMissing
			return s
		case !ok:
			return s.closedDeadEnd(byID)
		case e.IsOpen(lanes):
			s.proposeOpen(e, epics, members, lanes, limit)
			return s
		}
		s.Skipped = append(s.Skipped, id)
		if id = e.Successor; id == "" {
			return s.closedDeadEnd(byID)
		}
	}
}

func (s *ResolvedSuccessor) closedDeadEnd(byID map[string]*core.Epic) *ResolvedSuccessor {
	s.ID, s.Title, s.State, s.Reason = s.Declared, byID[s.Declared].Title, "closed", SuccessorClosed
	return s
}

// proposeOpen fills the proposal for the open epic the walk reached, with the
// caveat the activation would meet: the same per-repo slot rule a move into
// the active lane enforces (heldSlots), judged on the epic set AFTER the
// close, so the epic just closed holds nothing. An epic that uses no repo
// takes no slot and is simply proposed, as the move would let it in — unless it
// is one with nothing left to do, which the walk stops at all the same: what
// its own chain leads to opens after ITS close.
func (s *ResolvedSuccessor) proposeOpen(e *core.Epic, epics []core.Epic, members epicMembers, lanes core.EpicLanes, limit int) {
	s.ID, s.Title, s.State = e.ID, e.Title, "open"
	if deps := openEpicDeps(e, epics, lanes); len(deps) > 0 {
		s.OpenDeps = deps
	}
	st := members.stats[e.ID]
	switch held := heldSlots(e, epics, members.repos, lanes, limit); {
	case e.IsActive(lanes):
		s.Reason = SuccessorActive
	case st.allDone(e, lanes):
		s.Reason, s.Finished = SuccessorAllDone, allDoneDetail(e, st, lanes)
	case len(held) > 0:
		s.Reason, s.Held = SuccessorSlotHeld, held
	}
}

// Proposed reports whether the suggestion names an epic that is, or can simply
// be made, the focus: the plain proposal and the already-active case. The
// other reasons leave the freed slot uncovered, so the computed previous
// speaks for it.
func (s *ResolvedSuccessor) Proposed() bool {
	return s != nil && (s.Reason == "" || s.Reason == SuccessorActive)
}

// Ahead reports whether the plan still leads to an epic with work in it: one to
// open, one open already, or one whose slot is held for now. The slot is judged on
// today's board, so in a chain it is held by the epic being worked, and the plan
// stands all the same. An all-done, a closed and a missing one are no plan.
func (s *ResolvedSuccessor) Ahead() bool {
	return s.Proposed() || s != nil && s.Reason == SuccessorSlotHeld
}

// uncoveredRepos is the subset of `repos` (the closed epic's) the proposed
// successor does not belong to — the freed repos the declaration says nothing
// about, which the computed previous answers for. Every repo when nothing is
// proposed. derived is every epic's repos; a plan covers the repos its epic
// BELONGS to (core.EpicRepos.Member), the set the closed epic's own repos are
// told by — or all of them while it belongs to none (followsDeclarer).
func (s *ResolvedSuccessor) uncoveredRepos(repos []string, derived map[string]core.EpicRepos) []string {
	switch {
	case !s.Proposed():
		return repos
	case s.followsDeclarer(derived):
		return nil
	}
	return ReposOutside(repos, derived[s.ID].Member)
}

// followsDeclarer reports whether the epic s names belongs to no repo yet, and
// so is taken to belong where the epic that declared it does. An epic's repos
// are its tasks', and a plan written ahead often has none: judged by its own
// repos alone, it was in no repo's `brief` or `next`, which then asked for a
// task under some epic of the reader's choice (t-ayjw).
func (s *ResolvedSuccessor) followsDeclarer(derived map[string]core.EpicRepos) bool {
	return len(derived[s.ID].Member) == 0
}

// ReposOutside is the subset of repos (the closed epic's) outside covers, the
// member repos of the epic that takes over: the freed repos --activate leaves
// to the move's own proposals, the plan and then the previous epic.
func ReposOutside(repos, covers []string) []string {
	var out []string
	for _, r := range repos {
		if !anyRepoMatch(covers, []string{r}) {
			out = append(out, r)
		}
	}
	return out
}

// UncoveredRepos is uncoveredRepos over the board as it stands (nil on a read
// failure, i.e. nothing to answer for — a suggestion must not fail the
// mutation it rides on).
func (r *EpicsRead) UncoveredRepos(s *ResolvedSuccessor, repos []string) []string {
	if !r.ok {
		return nil
	}
	return s.uncoveredRepos(repos, r.members.repos)
}

// SuccessorSpans reports whether the epic s names belongs to one of repos:
// whether the plan speaks for any of those freed repos at all. repos are the
// declarer's own, so one that belongs to none yet (followsDeclarer) spans them.
// A nil suggestion and a missing epic span none.
func (r *EpicsRead) SuccessorSpans(s *ResolvedSuccessor, repos []string) bool {
	if s == nil || !r.ok || core.EpicsByID(r.epics)[s.ID] == nil {
		return false
	}
	return s.followsDeclarer(r.members.repos) || anyRepoMatch(r.members.repos[s.ID].Member, repos)
}

// plannedSuccessor is brief's "nothing active, but a plan says what opens
// next": among the closed epics in the repo scope ("" = board-wide) whose
// declaration resolves to a plain proposal serving that scope, the most
// recently closed one's successor — the latest decision wins, a same-instant
// tie to the smaller declarer id. A successor with no repo of its own yet serves
// its declarer's (followsDeclarer). Where no plan can be taken, it is the same
// answer among those that resolve to an all-done epic (SuccessorAllDone), whose
// close is what brings the next plan out. It returns the proposal and when its
// declarer (DeclaredBy) closed; nil when there is neither.
//
// "Most recently closed" reads the declarer's Closed stamp. A closed epic may
// carry none (core.Epic.Closed), and is then the oldest candidate: the zero
// instant.
func (a *App) plannedSuccessor(epics []core.Epic, members epicMembers, repo string) (*ResolvedSuccessor, time.Time) {
	lanes := a.EpicLanes()
	serves := func(member []string) bool { return repo == "" || anyRepoMatch(member, []string{repo}) }
	// A closed epic belongs where its tasks did, and `furrow archive` takes them:
	// a plan would drop out of its repo's brief some weeks after the close. The
	// archive is a second store as large as the board, so it is read once, and
	// only for a declarer that nothing but its archived tasks can place.
	var archived map[string]core.EpicRepos
	placed := func(id string) bool {
		if serves(members.repos[id].Member) {
			return true
		}
		if archived == nil {
			archived = map[string]core.EpicRepos{}
			if arc := a.archiveIndex(); arc != nil {
				archived = core.DeriveEpicRepos(arc.Tasks, nil)
			}
		}
		return serves(archived[id].Member)
	}
	var best *ResolvedSuccessor
	var bestAt time.Time
	for i := range epics {
		e := &epics[i]
		if e.IsOpen(lanes) || e.Successor == "" {
			continue
		}
		s := successorSuggestIn(epics, e.ID, members, lanes, a.Cfg.EpicMaxActivePerRepo)
		// The proposal must serve THIS scope: a declarer spanning two repos
		// whose successor belongs to only one of them left the other repo's
		// brief naming an epic that is none of its own.
		if s == nil || s.Reason != "" && s.Reason != SuccessorAllDone {
			continue
		}
		if !s.followsDeclarer(members.repos) && !serves(members.repos[s.ID].Member) {
			continue
		}
		var at time.Time
		if e.Closed != nil {
			at = *e.Closed
		}
		if best != nil {
			newer := at.After(bestAt) || at.Equal(bestAt) && e.ID < best.DeclaredBy
			if opens := s.Reason == ""; opens != (best.Reason == "") {
				newer = opens
			}
			if !newer {
				continue
			}
		}
		// The declarer is closed, so every member is done and it USES no repo:
		// the scope is told by where it belongs (Member), as brief's own
		// header is.
		if placed(e.ID) {
			best, bestAt = s, at
		}
	}
	return best, bestAt
}
