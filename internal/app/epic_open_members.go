package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// EpicOpenMember is one member `epic done` leaves behind: a task still in a
// NON-TERMINAL lane under the epic that just closed — exactly the set
// core.EpicProblems raises `epic-closed` for, so the disclosure and the lint
// warning can never count different things.
//
// Repeat is the member's recurrence rule ("" when it does not recur) and is the
// reason this type exists rather than a bare count. A plain member's
// `epic-closed` clears the moment the task closes; a REPEATING member's does
// not — closing it mints the next occurrence, which inherits `epic` (repeat.go:
// the occurrence carries everything the close did not settle) and so re-raises
// the warn under the same closed epic every cycle. Not a defect to refuse: the
// remedy is one `furrow set <live-id> -e <open-epic>`, which every later
// occurrence inherits in turn. Disclosing it at close time is what makes that
// choice visible while the operator is still looking.
type EpicOpenMember struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Lane  string `json:"lane"`
	// Repeat carries no omitempty on purpose: "" is the ANSWER "this member does
	// not recur", and a consumer must read it rather than infer it from a key
	// that is not there.
	Repeat string `json:"repeat"`
}

// EpicOpenMembers lists the epic's members still in a non-terminal lane, in the
// canonical read order (lane, priority, id) every list read uses — it goes
// through ListItems for exactly that reason, so two views of the same members
// can never disagree about their order (`epic show --json` keeps it too; its
// text groups the rows by dep stage). Board-wide: no repo scope narrows it, because the
// epic being closed is not scoped either and a member hidden by the reader's cwd
// would be left behind in silence.
//
// It is DISPLAY data in the shape of PreviousActiveSuggest: computed AFTER the
// write, so it can never affect the mutation it rides on. It differs on one
// point — a read failure returns nil, NOT an empty slice, and the caller reports
// that it could not look. An unreadable board rendering as "nothing left open"
// would be a false all-clear, which is worse than no disclosure at all.
func (a *App) EpicOpenMembers(epicID string) []EpicOpenMember {
	items, err := a.ListItems(QueryOpts{Epic: epicID})
	if err != nil {
		return nil
	}
	out := []EpicOpenMember{}
	for i := range items {
		t := &items[i].Task
		if a.Cfg.IsTerminal(t.Lane) {
			continue // a done or parked member predating the close is not left behind
		}
		out = append(out, EpicOpenMember{ID: t.ID, Title: t.Title, Lane: t.Lane, Repeat: t.Repeat})
	}
	return out
}

// RepeatingMembers returns the subset that carries a recurrence rule — the
// members whose `epic-closed` re-raises itself every cycle instead of clearing
// when the task closes.
func RepeatingMembers(members []EpicOpenMember) []EpicOpenMember {
	out := []EpicOpenMember{}
	for _, m := range members {
		if m.Repeat != "" {
			out = append(out, m)
		}
	}
	return out
}

// ClosedEpicNotes is a line per closed epic that res, the result of a write given
// an epic (-e), files open tasks in: the tasks core.EpicProblems raises
// `epic-closed` for, so a done task filed under the finished epic it belongs to
// says nothing. Before this only that lint told anyone, and `furrow next` keeps to
// the active epics. The next occurrence that a close wrote counts too: it takes
// the epic of the task closed.
//
// Like EpicOpenMembers it is display data, read after the write: an epic that
// cannot be read is left out. The words fit a preview's result as well.
func (a *App) ClosedEpicNotes(res WriteResult) []string {
	var epics []string
	filed := map[string][]string{} // epic -> its open tasks
	file := func(t *core.Task) {
		if t.Epic == "" || a.Cfg.IsTerminal(t.Lane) {
			return
		}
		if filed[t.Epic] == nil {
			epics = append(epics, t.Epic)
		}
		filed[t.Epic] = append(filed[t.Epic], t.ID)
	}
	for _, t := range res.Tasks {
		file(t)
	}
	for _, r := range res.Reports {
		if r == nil || r.Created == nil || a.postWrite == nil { // a preview wrote no occurrence
			continue
		}
		if next, _ := a.postWrite.Find(*r.Created); next != nil {
			file(next)
		}
	}
	slices.Sort(epics)
	lanes := a.EpicLanes()
	var notes []string
	for _, id := range epics {
		e, ok, err := a.Store.LoadEpic(id)
		if err != nil || !ok || e.IsOpen(lanes) {
			continue
		}
		tasks := filed[id]
		n, more := CapNames(len(tasks))
		notes = append(notes, fmt.Sprintf("epic %s is closed, and this files %d open task(s) in it (%s%s) — file them under an open epic (`%s`), or reopen this one (`furrow epic move %s %s`)",
			id, len(tasks), strings.Join(tasks[:n], ", "), more, fileUnder(tasks, "<epic>"), id, core.ShellQuote(lanes.Default)))
	}
	return notes
}
