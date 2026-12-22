// The resolved dependency edges `show` and `epic show` print: one row shape
// for a task edge in either direction, and the epic edge's JSON value.

package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// printBlocks is `show`'s reverse-edge block: the tasks waiting on the
// subject, each ending with what the subject's close does to it (blocksNote).
// terminal is the board's parked/closed lane set and doneLane its done lane
// (named separately, as stateGlyph does: config does not force the done lane
// into [lanes].terminal), since a row in one of those moves on no close.
func printBlocks(subject string, subjectDone bool, blocks []app.TaskRef, terminal map[string]bool, doneLane string) {
	for _, b := range blocks {
		row := taskRefRow(b)
		if note := blocksNote(subject, subjectDone, b, terminal, doneLane); note != "" {
			row += "  ← " + note
		}
		fmt.Fprintln(out, row)
	}
}

// blocksNote is the trailing `← …` of one blocks row: the answer to "what
// happens to this dependent when the subject closes", read from the row's own
// BlockedBy. Empty for a parked or closed dependent — nothing moves it, and the
// lane in brackets already says so. While the subject is open: it is the row's
// last open dep ("unblocks on this close") or one of several ("N other open
// deps"). Once the subject is done the same two facts read in the past tense.
func blocksNote(subject string, subjectDone bool, b app.TaskRef, terminal map[string]bool, doneLane string) string {
	if b.Lane == doneLane || terminal[b.Lane] {
		return ""
	}
	others := 0
	for _, id := range b.BlockedBy {
		if id != subject {
			others++
		}
	}
	switch {
	case subjectDone && others == 0:
		return "unblocked"
	case subjectDone:
		return fmt.Sprintf("%d open %s", others, plural(others, "dep"))
	case others == 0:
		return "unblocks on this close"
	default:
		return fmt.Sprintf("%d other open %s", others, plural(others, "dep"))
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func printTaskRefs(refs []app.TaskRef) {
	if len(refs) == 0 {
		fmt.Fprintln(out, "  (none)")
		return
	}
	for _, r := range refs {
		fmt.Fprintln(out, taskRefRow(r))
	}
}

// taskRefRow is the one row shape every resolved task edge prints in —
// `show`'s deps block and its blocks block — so a reader learns it once. `[?]` marks a dangling ref: an id naming no task.
func taskRefRow(r app.TaskRef) string {
	st := r.Lane
	if st == "" {
		st = "?"
	}
	return fmt.Sprintf("  %s  [%s]  %s", r.ID, st, r.Title)
}

// epicRefView is one resolved epic edge (JSON shape). The third fact is `state`
// ("open" | "closed"; "" for a dangling edge), not the epic's lane: what an edge
// asks is whether it is satisfied, which any closed lane does.
type epicRefView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	State string `json:"state"`
}
