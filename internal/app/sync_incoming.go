// What a pull brought IN: the task changes other machines and CI wrote,
// classified from each pull's before..after shard tree-diff. Read-only display
// data — any failure drops an entry, never the sync.

package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// The incoming kinds, one closed vocabulary (`furrow vocab incoming-kinds`):
// a shard that appeared is unarchived when the pre-pull tree held its archive/
// copy (`furrow unarchive` moves it back, done lane and all — "created" sent
// the reader looking for a task they had already closed) and created
// otherwise; a modification is classified by the FIRST match of closed |
// reopened | moved | refiled | updated (a `done` both closes and moves;
// "closed" is the half the operator cares about); a shard that vanished is
// archived when the pulled tree holds its archive/ copy and removed when it
// holds none — `furrow archive` and `furrow rm` delete a hot shard alike, and
// calling an rm "archived" pointed the reader at an `unarchive` that has
// nothing to restore (t-k0g9).
const (
	incomingCreated    = "created"
	incomingClosed     = "closed"
	incomingReopened   = "reopened"
	incomingMoved      = "moved"
	incomingRefiled    = "refiled"
	incomingArchived   = "archived"
	incomingUnarchived = "unarchived"
	incomingRemoved    = "removed"
	incomingUpdated    = "updated"
)

// incomingKinds lists the vocabulary in the order the docs enumerate it.
var incomingKinds = []string{
	incomingCreated, incomingClosed, incomingReopened, incomingMoved,
	incomingRefiled, incomingArchived, incomingUnarchived, incomingRemoved, incomingUpdated,
}

// IncomingKindList returns the vocabulary in that order — the machine source
// behind `furrow vocab incoming-kinds` AND the group order every presentation
// layer must render. One exported door, because the alternative was a second
// hand-kept copy in internal/cli that drifted: the kind added here by #360 was
// rendered by nobody until t-31r8 (`removed` fell out of the human line).
func IncomingKindList() []string { return append([]string(nil), incomingKinds...) }

// IncomingChange is one pulled-in task change: the task, its title (resolved
// from the shard so the summary is readable without a second command), and a
// kind (the vocabulary above). From/To carry the old and new lane for moved
// and the old and new epic for refiled ("" = unfiled).
type IncomingChange struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Kind  string `json:"kind"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

// classifyIncomingEdit is the modification arm of the incoming classifier,
// pure so the kind priority is table-testable without git.
func classifyIncomingEdit(before, after *core.Task) (kind, from, to string) {
	switch {
	case before.Closed == nil && after.Closed != nil:
		return incomingClosed, "", ""
	case before.Closed != nil && after.Closed == nil:
		return incomingReopened, "", ""
	case before.Lane != after.Lane:
		return incomingMoved, before.Lane, after.Lane
	case before.Epic != after.Epic:
		return incomingRefiled, before.Epic, after.Epic
	}
	return incomingUpdated, "", ""
}

// pullRange is what one pull that went through made of HEAD: base before it,
// with this checkout's own writes committed, and head after it.
type pullRange struct{ base, head string }

// incomingChanges classifies what the pulls of one sync brought in, one entry
// a task. The rebase replays our own commits on top of what it pulls, so a
// base's tree already holds everything local and the TREE diff base..head is
// exactly the others' changes — never our own auto-commit.
//
// Each pull is looked at by itself, because what lies between two of them was
// written here: the commit of the turn after a refused push takes what
// co-writers in this checkout wrote during that push. Counted from the first
// base to the last head, a task this sync had sent was told as one it had
// received (t-bqgq). What another sync in this checkout pulled between the two
// is not told either: that sync has told it, as it had before this one began.
//
// A task two of the pulls brought is one change, from what it was before the
// first to what it is after the last. Where it was written here between the
// two, that range holds this write as well (a move made during the push was
// told as another machine's): each pull's change is then classified by itself,
// and the last that is more than an `updated` is told.
//
// Best-effort display data by the publishedSwitches contract: any git or parse
// failure drops the entry (or the whole list) rather than failing the sync.
// Task shards only: an epic's inbound activation already surfaces as brief's
// epic header, and the body prose has no machine-classifiable diff.
func (a *App) incomingChanges(ctx context.Context, r *gitrepo.Repo, spec string, pulls []pullRange) []IncomingChange {
	type change struct {
		pullRange
		status byte
	}
	seen := map[string][]change{} // oldest first; more than one only with a write of this checkout between them
	for _, p := range pulls {
		if p.base == "" || p.head == "" || p.base == p.head {
			continue
		}
		for _, fc := range r.ChangedFiles(ctx, p.base, p.head, specJoin(spec, "tasks/")) {
			c, before := change{p, fc.Status}, seen[fc.Path]
			if n := len(before); n > 0 && len(r.ChangedFiles(ctx, before[n-1].head, p.base, fc.Path)) == 0 {
				c = change{pullRange: pullRange{before[n-1].base, p.head}}
				for _, whole := range r.ChangedFiles(ctx, c.base, c.head, fc.Path) {
					c.status = whole.Status // none when the second took the first back
				}
				before = before[:n-1]
			}
			seen[fc.Path] = append(before, c)
		}
	}
	var out []IncomingChange
	for _, path := range slices.Sorted(maps.Keys(seen)) {
		var told IncomingChange
		for _, c := range seen[path] {
			ch, ok := incomingChange(ctx, r, spec, path, c.status, c.pullRange)
			switch {
			case !ok:
			case told.Kind != "" && ch.Kind == incomingUpdated:
				told.Title = ch.Title
			default:
				told = ch
			}
		}
		if told.Kind != "" {
			out = append(out, told)
		}
	}
	return out
}

// incomingChange classifies one changed file under tasks/; ok is false for one
// that is no task shard or does not read as one.
func incomingChange(ctx context.Context, r *gitrepo.Repo, spec, path string, status byte, in pullRange) (ch IncomingChange, ok bool) {
	name := strings.TrimPrefix(path, specJoin(spec, "tasks/"))
	if !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") {
		return ch, false
	}
	archived := func(rev string) bool { return r.FileAt(ctx, rev, specJoin(spec, "archive/tasks/"+name)) != nil }
	taskAt := func(rev string) *core.Task {
		data := r.FileAt(ctx, rev, path)
		if data == nil {
			return nil
		}
		t, err := core.UnmarshalTask(data)
		if err != nil {
			return nil
		}
		return t
	}
	ch.ID = strings.TrimSuffix(name, ".json")
	switch status {
	case 'A':
		t := taskAt(in.head)
		if t == nil {
			return ch, false
		}
		ch.Kind, ch.Title = incomingCreated, t.Title
		if archived(in.base) {
			ch.Kind = incomingUnarchived
		}
	case 'D':
		t := taskAt(in.base)
		if t == nil {
			return ch, false
		}
		ch.Kind, ch.Title = incomingRemoved, t.Title
		if archived(in.head) {
			ch.Kind = incomingArchived
		}
	case 'M':
		before, after := taskAt(in.base), taskAt(in.head)
		if before == nil || after == nil {
			return ch, false
		}
		ch.Title = after.Title
		ch.Kind, ch.From, ch.To = classifyIncomingEdit(before, after)
	default:
		return ch, false
	}
	return ch, true
}
