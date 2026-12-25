// The refusal of a write that would put a task in lint's ready-blocked error:
// in a lane `next` reads, with a dep that is not done.

package app

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// blockedRow is one task a refused write would have left ready-blocked, as
// details.blocked prints it: Lane is where the write would have left it.
type blockedRow struct {
	ID   string       `json:"id"`
	Lane string       `json:"lane"`
	Deps []blockedDep `json:"deps"`

	// moved: the write changes the task's own lane. adds: it gives the task one
	// of these deps. reopens: the deps it takes out of the done lane.
	moved, adds bool
	reopens     []string
}

// blockedDep is a dep that is not done. Lane is nil for an id that names no
// task on the board.
type blockedDep struct {
	ID   string  `json:"id"`
	Lane *string `json:"lane"`

	parked bool
}

// atFault is the tasks the refused write changed to get here: the blocked task
// itself, or the deps the write reopens when it leaves that task alone.
func (r blockedRow) atFault() []string {
	if !r.moved && len(r.reopens) > 0 {
		return r.reopens
	}
	return []string{r.ID}
}

// refuseReadyBlocked refuses a write of idx that would put a task in lint's
// ready-blocked error. It is asked in the one place every edit of a task passes
// before its first file is written (saveProseAndIndex), so no command has a
// check of its own, and it reads the result, so an edit that sets the lane and
// the deps in one write is judged on what it leaves.
//
// Refused is a task that was on the board before this process's first write and
// that the write moved, or put in the error. So three writes pass:
//   - a new task (`add`): a task that cannot be recorded is lost. Its writer
//     gets the note (WriteFindings).
//   - any other edit of a task that is already in the error, which is how it
//     gets out of it.
//   - every write on a board whose lint policy does not call it an error.
//
// It is an error and not the note other lint errors get, because the board's
// pre-push check then stops the push of every session on the checkout, and the
// note was missed by the callers that cut stderr or run in CI (t-jtdg).
func (a *App) refuseReadyBlocked(idx *core.Index) error {
	if a.preWrite == nil || !a.lintsAsError("ready-blocked") {
		return nil
	}
	after := a.readyBlocked(idx)
	if len(after) == 0 {
		return nil
	}
	was := map[string]bool{}
	for _, b := range a.readyBlocked(a.preWrite) {
		was[b.ID] = true
	}
	doneBefore := a.doneSet(a.preWrite)
	var rows []blockedRow
	for _, b := range after {
		t, i := a.preWrite.Find(b.ID)
		if i < 0 {
			continue
		}
		row := blockedRow{ID: b.ID, Lane: b.Lane, moved: t.Lane != b.Lane}
		if was[b.ID] && !row.moved {
			continue
		}
		for _, d := range b.Deps {
			dep := blockedDep{ID: d.ID, parked: d.Parked}
			if d.Lane != "" {
				dep.Lane = &d.Lane
			}
			row.Deps = append(row.Deps, dep)
			row.adds = row.adds || !slices.Contains(t.Deps, d.ID)
			if doneBefore[d.ID] {
				row.reopens = append(row.reopens, d.ID)
			}
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 || a.CopyOf != "" || core.CheckUniqueIDs(idx) != nil {
		return nil // the last two: the save refuses that board for any task at all
	}
	return a.readyBlockedErr(rows, idx)
}

// readyBlocked is lint's ready-blocked rule over idx, unrendered.
func (a *App) readyBlocked(idx *core.Index) []core.ReadyBlocked {
	return core.FindReadyBlocked(idx, a.nextLaneSet(), a.Cfg.Terminal, a.doneSet(idx))
}

// nextLaneSet is [next].lanes as the set core's ready-blocked rule takes.
func (a *App) nextLaneSet() map[string]bool {
	set := make(map[string]bool, len(a.Cfg.NextLanes))
	for _, l := range a.Cfg.NextLanes {
		set[l] = true
	}
	return set
}

// lintsAsError reports whether the board's lint policy leaves a code that ships
// as an error at that level.
func (a *App) lintsAsError(code string) bool {
	ps := a.applyLintPolicy([]core.Problem{{Severity: core.SevError, Code: code}})
	return len(ps) == 1 && ps[0].Severity == core.SevError
}

// readyBlockedErr is refuseReadyBlocked's error. The message prints the ways on
// for the edit that was refused. candidates holds a command only where one does
// what the caller asked for: dropping the dep is in the message alone, because
// it changes the plan, and a caller that runs a candidate as printed would start
// work that the dep was there to hold back.
//
// Subject is the blocked task when there is one, "" when there are several
// (core.Error's rule, and refusedBatchErr's).
func (a *App) readyBlockedErr(rows []blockedRow, idx *core.Index) *core.Error {
	var (
		clauses, parked   []string
		waits             []string // the deps not done, each once
		adding, reopening bool
		open              bool // a dep that waiting can settle
	)
	named, more := CapNames(len(rows))
	for i, r := range rows {
		names := make([]string, len(r.Deps))
		for j, d := range r.Deps {
			switch {
			case d.Lane == nil:
				names[j] = d.ID + " (not on this board)"
			case d.parked:
				names[j] = fmt.Sprintf("%s (parked in %s)", d.ID, *d.Lane)
				if !slices.Contains(parked, d.ID) {
					parked = append(parked, d.ID)
				}
			default:
				names[j], open = fmt.Sprintf("%s (in %s)", d.ID, *d.Lane), true
			}
			if !slices.Contains(waits, d.ID) {
				waits = append(waits, d.ID)
			}
		}
		if i < named {
			clauses = append(clauses, fmt.Sprintf("%s in %q while it waits on %s", r.ID, r.Lane, strings.Join(names, ", ")))
		}
		adding, reopening = adding || r.adds, reopening || !r.moved && len(r.reopens) > 0
	}
	err := &core.Error{
		Code: core.CodeValidation, Kind: core.KindReadyBlocked,
		Details: map[string]any{"blocked": rows},
	}
	id, dep, it, from := "<id>", "<dep>", "each of them", "its lane"
	if len(rows) == 1 {
		id, dep = rows[0].ID, strings.Join(waits, ",")
		err.Subject, it, from = id, id, fmt.Sprintf("%q", rows[0].Lane)
	}
	deps, are, them := "the dep", "is", "it"
	if len(waits) > 1 {
		deps, are, them = "the deps", "are", "them"
	}
	wait := a.waitLane(rows[0].Lane)
	drop := fmt.Sprintf("drop %s if the work no longer needs %[1]s (`furrow set %s --rm-dep %s`)", them, id, dep)
	var next string
	switch {
	case reopening:
		next = "first move " + it + " out of " + from
		if wait != "" {
			next += fmt.Sprintf(" (`furrow move %s %s`)", id, core.ShellQuote(wait))
		}
		next += ", or " + strings.Replace(drop, them, deps, 1)
	case adding:
		next = "the same write has to put " + it + " in another lane"
		if wait != "" {
			next += fmt.Sprintf(" (`--lane %s`)", core.ShellQuote(wait))
			err.Candidates = a.addDepElsewhere(rows, idx, wait)
		}
	default: // a lane move
		wayOn := fmt.Sprintf("wait until %s %s done", deps, are)
		if len(parked) > 0 {
			unpark := "unpark " + strings.Join(parked, ", ") + ", which nobody finishes there"
			if open {
				unpark += ", and " + wayOn
			}
			wayOn = unpark
		}
		next = drop
		if open || len(parked) > 0 {
			next = wayOn + ", or " + drop
		}
	}
	if !reopening && a.Cfg.Mode != config.ModeStandalone {
		next = fmt.Sprintf("if another clone has closed %s, `furrow sync` brings that in; if not, %s", deps, next)
	}
	err.Msg = fmt.Sprintf("this write would leave %s%s, so nothing was written — %s", strings.Join(clauses, ", and "), more, next)
	return err
}

// waitLane is the lane a task leaves `from` for while it waits: the nearest one
// before it that next does not read and that is not terminal (`backlog` on a
// default board), else any such lane, else one that parks. "" when the board
// has none.
func (a *App) waitLane(from string) string {
	rank, _ := a.Cfg.LaneRank(from)
	before, after := slices.Clone(a.Cfg.Lanes[:rank]), a.Cfg.Lanes[rank:]
	slices.Reverse(before)
	parked := ""
	for _, l := range append(before, after...) {
		switch {
		case l == a.Cfg.DoneLane || a.Cfg.IsNextLane(l):
		case !a.Cfg.IsTerminal(l):
			return l
		case parked == "":
			parked = l
		}
	}
	return parked
}

// addDepElsewhere is the command that adds the deps the refused write added and
// moves their tasks to lane: a candidate only when it does all the write would
// have done, so nil where the write also changed anything else.
func (a *App) addDepElsewhere(rows []blockedRow, idx *core.Index, lane string) []string {
	var ids, added []string
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		was, at := a.preWrite.Find(t.ID)
		if at < 0 {
			return nil
		}
		same, err := sameShard(*was, *t)
		if err != nil {
			return nil
		}
		if same {
			continue
		}
		// The task as it was, with nothing but this write's deps and stamp.
		only := core.CloneTask(*was)
		only.Deps, only.Updated = t.Deps, t.Updated
		if same, err = sameShard(only, *t); err != nil || !same {
			return nil
		}
		if !slices.ContainsFunc(rows, func(r blockedRow) bool { return r.ID == t.ID }) {
			return nil
		}
		deps := slices.DeleteFunc(slices.Clone(t.Deps), func(d string) bool { return slices.Contains(was.Deps, d) })
		slices.Sort(deps)
		if len(deps) != len(t.Deps)-len(was.Deps) || len(ids) > 0 && !slices.Equal(deps, added) {
			return nil // a dep was dropped too, or two tasks got different ones
		}
		ids, added = append(ids, t.ID), deps
	}
	if len(ids) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("furrow set %s --lane %s --add-dep %s", strings.Join(ids, " "), core.ShellQuote(lane), strings.Join(added, ","))}
}

// sameShard reports whether two states of a task are written as the same bytes.
func sameShard(x, y core.Task) (bool, error) {
	bx, err := core.MarshalTask(&x)
	if err != nil {
		return false, err
	}
	by, err := core.MarshalTask(&y)
	return bytes.Equal(bx, by), err
}
