package app

import (
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The declared successor's read side: what `epic show` says will open after
// the epic, what `epic done` proposes from the closed epic's declaration, and
// what `brief` names when no epic is active — one resolution and one JSON
// object (`successor_resolved`) for all three. The declaration itself is
// written by EpicSet (checkSuccessor).

// The reasons a declared successor is proposed with a caveat, or not at all.
// "" (Reason omitted) is the plain proposal: open it. The CLI prints the
// human line per reason; a consumer branches on the field, never the text.
const (
	SuccessorActive   = "active"    // the epic is already active: no switch to make
	SuccessorSlotHeld = "slot-held" // another epic holds a repo slot it needs (Held)
	SuccessorNoRepo   = "no-repo"   // it names no repo, so it cannot be activated
	SuccessorClosed   = "closed"    // it (and every epic its own chain leads to) is closed
	SuccessorMissing  = "missing"   // the declared id names no epic
)

// ResolvedSuccessor is the answer an epic's declaration gives: the epic to open
// next (ID), resolved from what DeclaredBy declared (Declared) by walking past
// closed epics along their own chains (Skipped), with the one Reason it cannot
// simply be activated, the deps it would still cross (OpenDeps) and, when
// slot-held, the holders (Held: repo -> epic). Reason, OpenDeps and Held are
// judged as of the declarer's close — a declarer still open is counted as
// closed, so it is never its own successor's holder or open dep. It is display
// data, never a gate.
type ResolvedSuccessor struct {
	ID         string            `json:"id"`
	Title      string            `json:"title"`
	State      string            `json:"state"` // open | closed | missing
	Declared   string            `json:"declared"`
	DeclaredBy string            `json:"declared_by"`
	Reason     string            `json:"reason,omitempty"`
	Skipped    []string          `json:"skipped"`
	OpenDeps   []string          `json:"open_deps"`
	Held       map[string]string `json:"held,omitempty"`
}

// SuccessorSuggest resolves the declared successor of the epic id. nil when
// the epic declares none; best-effort, never an error (an unreadable epic set
// is a silent nil, as PreviousActiveSuggest treats it).
func (a *App) SuccessorSuggest(closedID string) *ResolvedSuccessor {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil
	}
	return successorSuggestIn(epics, closedID, a.EpicLanes())
}

// successorSuggestIn is SuccessorSuggest over a loaded epic set. The walk
// follows successor pointers from the declaration until an open epic or a
// dead end: a missing id, an empty pointer, or an id already visited (a cycle
// a merge landed). A dead end past the declared epic reports the DECLARED epic
// as closed — the plan as written is what the human must re-judge, and lint's
// epic-successor-closed already names it while the declarer is open.
func successorSuggestIn(epics []core.Epic, closedID string, lanes core.EpicLanes) *ResolvedSuccessor {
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
			s.proposeOpen(e, epics, lanes)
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
// close, so the epic just closed holds nothing.
func (s *ResolvedSuccessor) proposeOpen(e *core.Epic, epics []core.Epic, lanes core.EpicLanes) {
	s.ID, s.Title, s.State = e.ID, e.Title, "open"
	if deps := openEpicDeps(e, epics, lanes); len(deps) > 0 {
		s.OpenDeps = deps
	}
	switch held := heldSlots(e, epics, lanes); {
	case e.IsActive(lanes):
		s.Reason = SuccessorActive
	case len(e.Repos) == 0:
		s.Reason = SuccessorNoRepo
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

// uncoveredRepos is the subset of `repos` (the closed epic's) the proposed
// successor does not span — the freed slots the declaration says nothing
// about, which the computed previous answers for. Every repo when nothing is
// proposed.
func (s *ResolvedSuccessor) uncoveredRepos(repos []string, epics []core.Epic) []string {
	if !s.Proposed() {
		return repos
	}
	var covers []string
	if e := core.EpicsByID(epics)[s.ID]; e != nil {
		covers = e.Repos
	}
	return reposOutside(repos, covers)
}

// ReposOutside is the subset of repos (the closed epic's) the opened epic does
// not span: the freed slots --activate leaves to the move's own proposals, the
// plan and then the previous epic.
func ReposOutside(repos []string, opened *core.Epic) []string {
	return reposOutside(repos, opened.Repos)
}

func reposOutside(repos, covers []string) []string {
	var out []string
	for _, r := range repos {
		if !anyRepoMatch(covers, []string{r}) {
			out = append(out, r)
		}
	}
	return out
}

// UncoveredRepos is uncoveredRepos over the store's epic set (nil on a read
// failure, i.e. nothing to answer for — a suggestion must not fail the
// mutation it rides on).
func (a *App) UncoveredRepos(s *ResolvedSuccessor, repos []string) []string {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil
	}
	return s.uncoveredRepos(repos, epics)
}

// SuccessorSpans reports whether the epic s names spans one of repos: whether
// the plan speaks for any of those freed slots at all. A nil suggestion and a
// missing epic span none.
func (a *App) SuccessorSpans(s *ResolvedSuccessor, repos []string) bool {
	if s == nil {
		return false
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return false
	}
	e := core.EpicsByID(epics)[s.ID]
	return e != nil && anyRepoMatch(e.Repos, repos)
}

// plannedSuccessorIn is brief's "nothing active, but a plan says what opens
// next": among the closed epics in the repo scope ("" = board-wide) whose
// declaration resolves to a plain proposal serving that scope, the most
// recently closed one's successor — the latest decision wins, a same-instant
// tie to the smaller declarer id. It returns the proposal and when its
// declarer (DeclaredBy) closed; nil when no plan is open to take.
//
// "Most recently closed" reads the declarer's Closed stamp. A closed epic may
// carry none (core.Epic.Closed), and is then the oldest candidate: the zero
// instant.
func plannedSuccessorIn(epics []core.Epic, repo string, lanes core.EpicLanes) (*ResolvedSuccessor, time.Time) {
	var best *ResolvedSuccessor
	var bestAt time.Time
	for i := range epics {
		e := &epics[i]
		if e.IsOpen(lanes) || e.Successor == "" || (repo != "" && !anyRepoMatch(e.Repos, []string{repo})) {
			continue
		}
		s := successorSuggestIn(epics, e.ID, lanes)
		if s == nil || s.Reason != "" {
			continue
		}
		// The proposal must serve THIS scope: a declarer spanning two repos
		// whose successor serves only one of them left the other repo's brief
		// naming an epic that activating would not make its focus.
		if repo != "" && !anyRepoMatch(core.EpicsByID(epics)[s.ID].Repos, []string{repo}) {
			continue
		}
		var at time.Time
		if e.Closed != nil {
			at = *e.Closed
		}
		if best == nil || at.After(bestAt) || (at.Equal(bestAt) && strings.Compare(e.ID, best.DeclaredBy) < 0) {
			best, bestAt = s, at
		}
	}
	return best, bestAt
}
