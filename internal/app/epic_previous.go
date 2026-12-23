package app

import (
	"strings"
	"time"
)

// PreviousActive is the "return here" candidate a move out of the active lane
// (`epic move`, `epic done`) attaches to its output: among the open epics
// sharing a free repo with the epic being left, the most recently activated one
// that can open — i.e. the focus a session in that repo most likely stepped
// away from. At is that
// epic's `activated` (core.Epic.Activated), an instant like every other one
// furrow emits: RFC3339 in --json.
//
// An epic named here can be activated as far as the slot rule goes: no repo it
// would use is held by another active epic. So `epic move <id>` to the active
// lane is the command the caller prints, and a JSON consumer can run it.
type PreviousActive struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
}

// PreviousWaiting is why there is no previous epic although one was activated
// before: the candidate activated last, whose move there would be refused
// (epic-active-clash) because another active epic holds a repo it would use. Held
// names those slots (repo -> epic). It is text for the human line only; the
// JSON `previous` key stays null, as for every other "no suggestion".
type PreviousWaiting struct {
	ID    string
	Title string
	At    time.Time
	Held  map[string]string
}

// PreviousActiveSuggest computes the previous-active suggestion for leaving
// exceptID (the epic being closed or parked — the place being LEFT, so never
// a candidate itself). held is set instead when there is nothing to return
// to: every repo of the epic being left still has an active epic (the repo as
// the left epic spells it -> that epic's id).
//
// furrow keeps no "previous" pointer to go stale: the answer is computed
// fresh every time from each epic's `activated` (core.Epic.Activated, the
// instant it last entered the active lane), per the operating rule "never
// record where to return; compute it, and when it cannot be computed, ask the
// human". Until v13 the record was a line in each epic's body, read back by a
// regular expression; the body is not read any more. Consequently:
//
//   - Only epics sharing a FREE repo of the epic being left are candidates — a
//     repo no other active epic holds, folded as the slot map compares repos.
//     The answer is the focus a session in THAT repo stepped away from:
//     board-wide recency handed nearly every epic on a central board another
//     repo's focus (t-b5q5). A repo still held already has its focus, so
//     closing a parked epic beside it leaves nothing to return to (held), and
//     an epic suggested there could not enter the active lane. An epic with
//     no repo shares none, so leaving it answers unknown.
//   - An epic in the active lane is no candidate: there is nothing to return
//     to. Its slots do not keep it out by themselves, because one whose work
//     in the freed repo is over still belongs there and does not hold it.
//   - Two of the four reads below ask where an epic BELONGS, two what it is
//     USING (core.EpicRepos), and swapping either pair is silent. The left
//     epic's repos and a candidate's share of them are Member: an epic being
//     closed has every member done, so by Slot it would free nothing, and a
//     candidate's place in a repo does not end with its work there. Who holds
//     a repo, and which repos a candidate needs, are Slot: they must agree
//     with the move the caller prints, which is judged by Slot (heldSlots).
//   - A candidate may need MORE repos than the one it shares, and one of
//     those may be held. Such an epic is passed over: its move is refused,
//     so the next-newest epic that can open is the answer (until t-aerf
//     the held epic was named with a command that was refused). When nothing
//     can open, PreviousWaitingAmong names the newest epic passed over, so
//     the caller can say why instead of "no record".
//   - Only OPEN epics are candidates: a closed one is finished or dropped, not
//     a focus someone stepped away from.
//   - Best-effort, never an error: an unreadable board is a silent nil —
//     a suggestion must not fail the mutation it rides on. nil means UNKNOWN
//     (no epic there was ever activated), and the caller says so rather than
//     guessing.
//   - The answer is a suggestion only: the human confirms it by running the
//     move (furrow never activates on its own).
//
// A same-instant tie breaks to the smaller id, so the answer is deterministic
// (every stamp `furrow upgrade` carried over from a v12 body is a whole
// minute, so ties there are real).
func (r *EpicsRead) PreviousActiveSuggest(exceptID string) (prev *PreviousActive, held map[string]string) {
	return r.PreviousActiveAmong(exceptID, nil)
}

// PreviousActiveAmong is PreviousActiveSuggest over a subset of the left epic's
// repos — the freed slots a declared successor does not cover (v12), so the
// return suggestion speaks only for what the plan left unanswered. nil =
// every repo of the epic (PreviousActiveSuggest's whole answer).
func (r *EpicsRead) PreviousActiveAmong(exceptID string, only []string) (prev *PreviousActive, held map[string]string) {
	prev, held, _ = r.previousAmong(exceptID, only)
	return prev, held
}

// PreviousWaitingAmong answers for the same question as PreviousActiveAmong
// when that one found no epic: the candidate activated last, passed over
// because a slot it needs is held, or nil when there was none. It is nil
// whenever PreviousActiveAmong names an epic.
func (r *EpicsRead) PreviousWaitingAmong(exceptID string, only []string) *PreviousWaiting {
	_, _, waiting := r.previousAmong(exceptID, only)
	return waiting
}

func (r *EpicsRead) previousAmong(exceptID string, only []string) (prev *PreviousActive, held map[string]string, waiting *PreviousWaiting) {
	if !r.ok {
		return nil, nil, nil
	}
	epics, repos, lanes := r.epics, r.repos, r.lanes
	holder := map[string]string{} // folded repo -> the active epic holding its slot
	var leaving []string
	for i := range epics {
		e := &epics[i]
		switch {
		case e.ID == exceptID:
			leaving = repos[e.ID].Member
		case e.IsActive(lanes):
			for _, r := range repos[e.ID].Slot {
				holder[strings.ToLower(r)] = e.ID
			}
		}
	}
	if only != nil {
		leaving = only
	}
	var free []string
	for _, r := range leaving {
		if id, ok := holder[strings.ToLower(r)]; ok {
			if held == nil {
				held = map[string]string{}
			}
			held[r] = id
			continue
		}
		free = append(free, r)
	}
	if len(free) == 0 {
		return nil, held, nil
	}
	newer := func(at time.Time, id string, thanAt time.Time, thanID string) bool {
		return at.After(thanAt) || (at.Equal(thanAt) && id < thanID)
	}
	for i := range epics {
		e := &epics[i]
		if e.ID == exceptID || !e.IsOpen(lanes) || e.IsActive(lanes) || e.Activated == nil || !anyRepoMatch(repos[e.ID].Member, free) {
			continue
		}
		at := *e.Activated
		// The left epic holds nothing here, whether or not its write has
		// landed yet — so the local holder map, not heldSlots.
		var blocked map[string]string
		for _, r := range repos[e.ID].Slot {
			if id, ok := holder[strings.ToLower(r)]; ok {
				if blocked == nil {
					blocked = map[string]string{}
				}
				blocked[r] = id
			}
		}
		switch {
		case blocked != nil:
			if waiting == nil || newer(at, e.ID, waiting.At, waiting.ID) {
				waiting = &PreviousWaiting{ID: e.ID, Title: e.Title, At: at, Held: blocked}
			}
		case prev == nil || newer(at, e.ID, prev.At, prev.ID):
			prev = &PreviousActive{ID: e.ID, Title: e.Title, At: at}
		}
	}
	if prev != nil {
		waiting = nil
	}
	return prev, nil, waiting
}
