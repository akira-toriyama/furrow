package app

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// EpicOtherRepoNotes says, of tasks a write has just filed or re-homed, what
// lint's epic-other-repo will say at its next run: one line per task whose
// repos and assignee repo share none with its open epic's, the lint line's
// own message behind the task's id. The moment a task lands in another repo's
// epic is the one moment the writer still knows which of the two it meant;
// a lint run finds it weeks later, as a row among the board's other warnings.
//
// It is lint's finding and nothing more: the same rule and exemptions
// (core.EpicOtherRepoProblems), under the board's own lint policy, so a board
// that ignores the code hears no note either. A store that cannot list its
// epics says nothing — the write has landed, and a note is not its verdict.
func (a *App) EpicOtherRepoNotes(tasks []*core.Task) []string {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil
	}
	var notes []string
	for _, p := range a.applyLintPolicy(core.EpicOtherRepoProblems(tasks, epics, a.Cfg.Terminal, a.EpicLanes())) {
		notes = append(notes, fmt.Sprintf("%s: %s (lint: %s)", p.ID, p.Msg, p.Code))
	}
	return notes
}
