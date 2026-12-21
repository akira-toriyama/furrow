package app

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// TakeNotes returns and clears the disclosures queued since the last call
// (see App.notes). The CLI prints each as one `note:` stderr line. A write
// note whose write never reached the store is dropped here, unprinted.
func (a *App) TakeNotes() []string {
	n := a.notes
	a.notes, a.writeNotes = nil, nil
	return n
}

func (a *App) note(format string, args ...any) {
	a.notes = append(a.notes, fmt.Sprintf(format, args...))
}

// writeNote is a note about the result of a write that has not been saved
// yet: the message, and the index whose state it describes.
type writeNote struct {
	idx *core.Index
	msg string
}

// noteWrite queues a note that says what the edit in progress did to idx. It
// is printed only once idx is written (saveIndex): until then it describes a
// result the board does not have, and a refusal between here and the save
// (the store's write gate) must leave stderr to the error.
func (a *App) noteWrite(idx *core.Index, format string, args ...any) {
	a.writeNotes = append(a.writeNotes, writeNote{idx: idx, msg: fmt.Sprintf(format, args...)})
}

// landWriteNotes settles the write notes at a save of idx: on success the
// ones describing idx become notes, and everything else is dropped — a note
// for another index belongs to an edit that was abandoned before its save.
func (a *App) landWriteNotes(idx *core.Index, saved bool) {
	for _, n := range a.writeNotes {
		if saved && n.idx == idx {
			a.notes = append(a.notes, n.msg)
		}
	}
	a.writeNotes = nil
}
