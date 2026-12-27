package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The words other trackers have for a lane, folded (foldLane), by the role the
// lane has on a board: its name is the board's own.
var (
	finishedWords = []string{"done", "closed", "close", "complete", "completed", "finished", "resolved"}
	startedWords  = []string{"doing", "wip", "started", "inprogress"}
	todoWords     = []string{"todo"}
)

// laneRoles are the lanes the words above mean on one board, "" where it has
// none for them.
type laneRoles struct{ finished, started, todo string }

// taskLaneRoles reads the two working lanes off the lanes `next` reads, in the
// board's order: the first is what can be started, the last what has been. A
// board where `next` reads one lane does not say which of the two it is.
func (a *App) taskLaneRoles() laneRoles {
	var r laneRoles
	if a.Cfg.DoneLaneMissing == "" {
		r.finished = a.Cfg.DoneLane
	}
	var next []string
	for _, l := range a.Cfg.Lanes {
		if slices.Contains(a.Cfg.NextLanes, l) {
			next = append(next, l)
		}
	}
	if len(next) > 1 {
		r.todo, r.started = next[0], next[len(next)-1]
	}
	return r
}

// foldLane drops what one lane name is spelled differently by: case, and the
// space, `_` or `-` between its words.
func foldLane(s string) string {
	return strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(s))
}

// nearLanes are the lanes of order that typed can have meant: the same name
// spelled another way, else another tracker's word for one, else a slip of one
// letter.
func nearLanes(typed string, order []string, roles laneRoles) []string {
	word := foldLane(typed)
	pick := func(hit func(lane string) bool) []string {
		return slices.DeleteFunc(slices.Clone(order), func(l string) bool { return !hit(l) })
	}
	if same := pick(func(l string) bool { return foldLane(l) == word }); len(same) > 0 {
		return same
	}
	for _, w := range []struct {
		words []string
		lane  string
	}{{finishedWords, roles.finished}, {startedWords, roles.started}, {todoWords, roles.todo}} {
		if slices.Contains(w.words, word) {
			return pick(func(l string) bool { return l == w.lane })
		}
	}
	return pick(func(l string) bool { return len(word) > 2 && core.OneEditApart(word, foldLane(l)) })
}

// laneMissErr is the one shape of a lane the board does not name, a task's or
// an epic's: Candidates holds every lane there is, the near ones first.
func laneMissErr(id, noun, typed string, order, near []string) *core.Error {
	msg := fmt.Sprintf("unknown %s %q", noun, typed)
	if len(near) > 0 {
		quoted := make([]string, len(near))
		for i, l := range near {
			quoted[i] = fmt.Sprintf("%q", l)
		}
		msg += " — did you mean " + strings.Join(quoted, " or ") + "?"
	}
	rest := slices.DeleteFunc(slices.Clone(order), func(l string) bool { return slices.Contains(near, l) })
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindUnknownLane,
		Subject:    id,
		Msg:        fmt.Sprintf("%s (configured: %s)", msg, strings.Join(order, ", ")),
		Candidates: slices.Concat(near, rest),
	}
}
