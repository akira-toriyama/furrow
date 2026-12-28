package app

import "time"

// PreviousActive is the "return here" candidate a move out of the active lane
// (`epic move`, `epic done`) attaches to its output: among the open epics
// sharing a free repo with the epic being left, the most recently activated one
// that can open — i.e. the focus a session in that repo most likely stepped
// away from. At is that
// epic's `activated` (core.Epic.Activated), an instant like every other one
// furrow emits: RFC3339 in --json.
//
// An epic named here can be activated as far as the slot rule goes: every repo
// it would use has room for one more active epic. So `epic move <id>` to the active
// lane is the command the caller prints, and a JSON consumer can run it.
type PreviousActive struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
}

// PreviousPassed is why there is no previous epic although one was activated
// before: the candidate activated last, and what is against opening it. Either
// its move would be refused (epic-active-clash) because active epics fill a repo
// it would use, and Held names those slots (repo -> epics), or its members are
// all done, and Finished is what `revisit --epics` says of it. It is text for
// the human line only; the JSON `previous` key stays null, as for every other
// "no suggestion".
type PreviousPassed struct {
	ID       string
	Title    string
	At       time.Time
	Held     map[string][]string
	Finished string
}

// PreviousActiveSuggest computes the previous-active suggestion for leaving
// exceptID (the epic being closed or parked — the place being LEFT, so never
// a candidate itself). held is set instead when there is nothing to return
// to: every repo of the epic being left still has as many active epics as the
// board's limit lets in (the repo as the left epic spells it -> their ids).
//
// furrow keeps no "previous" pointer to go stale: the answer is computed
// fresh every time from each epic's `activated` (core.Epic.Activated, the
// instant it last entered the active lane), per the operating rule "never
// record where to return; compute it, and when it cannot be computed, ask the
// human". Until v13 the record was a line in each epic's body, read back by a
// regular expression; the body is not read any more. Consequently:
//
//   - Only epics sharing a FREE repo of the epic being left are candidates — a
//     repo with room for one more active epic, folded as repos compare.
//     The answer is the focus a session in THAT repo stepped away from:
//     board-wide recency handed nearly every epic on a central board another
//     repo's focus (t-b5q5). A repo still full already has its focus, so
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
//     can open, PreviousPassedAmong names the newest epic passed over, so
//     the caller can say why instead of "no record".
//   - An epic whose members are all done is passed over too: there is no work
//     in it to return to, and `revisit --epics` asks for its close.
//   - An epic the same command moved is no candidate (ReadEpics): the caller
//     just said where it goes. Renaming the active lane moves its epics to the
//     new name in one command, and each was offered a return to the old one.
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
func (r *EpicsRead) PreviousActiveSuggest(exceptID string) (prev *PreviousActive, held map[string][]string) {
	return r.PreviousActiveAmong(exceptID, nil)
}

// PreviousActiveAmong is PreviousActiveSuggest over a subset of the left epic's
// repos — the freed slots a declared successor does not cover (v12), so the
// return suggestion speaks only for what the plan left unanswered. nil =
// every repo of the epic (PreviousActiveSuggest's whole answer).
func (r *EpicsRead) PreviousActiveAmong(exceptID string, only []string) (prev *PreviousActive, held map[string][]string) {
	prev, held, _ = r.previousAmong(exceptID, only)
	return prev, held
}

// PreviousPassedAmong answers for the same question as PreviousActiveAmong
// when that one found no epic: the candidate activated last, passed over
// because it cannot open or has nothing left to do, or nil when there was none.
// It is nil whenever PreviousActiveAmong names an epic.
func (r *EpicsRead) PreviousPassedAmong(exceptID string, only []string) *PreviousPassed {
	_, _, passed := r.previousAmong(exceptID, only)
	return passed
}

func (r *EpicsRead) previousAmong(exceptID string, only []string) (prev *PreviousActive, held map[string][]string, passed *PreviousPassed) {
	if !r.ok {
		return nil, nil, nil
	}
	epics, repos, lanes := r.epics, r.members.repos, r.lanes
	// The left epic holds nothing here, whether or not its write has landed yet.
	full := fullRepos(epics, repos, lanes, r.limit, exceptID)
	leaving := repos[exceptID].Member
	if only != nil {
		leaving = only
	}
	held = heldRepos(leaving, full)
	var free []string
	for _, r := range leaving {
		if _, ok := held[r]; !ok {
			free = append(free, r)
		}
	}
	if len(free) == 0 {
		return nil, held, nil
	}
	newer := func(at time.Time, id string, thanAt time.Time, thanID string) bool {
		return at.After(thanAt) || (at.Equal(thanAt) && id < thanID)
	}
	for i := range epics {
		e := &epics[i]
		if e.ID == exceptID || r.moved[e.ID] || !e.IsOpen(lanes) || e.IsActive(lanes) || e.Activated == nil || !anyRepoMatch(repos[e.ID].Member, free) {
			continue
		}
		at := *e.Activated
		over := PreviousPassed{ID: e.ID, Title: e.Title, At: at, Held: heldRepos(repos[e.ID].Slot, full)}
		if st := r.members.stats[e.ID]; st.allDone(e, lanes) {
			over.Finished = allDoneDetail(e, st, lanes)
		}
		switch {
		case over.Held != nil || over.Finished != "":
			if passed == nil || newer(at, e.ID, passed.At, passed.ID) {
				passed = &over
			}
		case prev == nil || newer(at, e.ID, prev.At, prev.ID):
			prev = &PreviousActive{ID: e.ID, Title: e.Title, At: at}
		}
	}
	if prev != nil {
		passed = nil
	}
	return prev, nil, passed
}
