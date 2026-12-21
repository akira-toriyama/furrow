// What a pull brought IN: the task changes other machines and CI wrote,
// classified from the pre-pull..post-pull shard tree-diff. Read-only display
// data — any failure drops an entry, never the sync.

package app

import (
	"context"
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

// incomingChanges classifies what the pull brought in. base is HEAD as captured
// AFTER the auto-commit and before the pull: the rebase replays our own commits
// on top of what it pulls, so base's tree already holds everything local and
// the TREE diff base..HEAD is exactly the others' changes — never our own
// auto-commit. Best-effort display data by the publishedSwitches contract: any
// git or parse failure drops the entry (or the whole list) rather than failing
// the sync. Task shards only: an epic's inbound activation already surfaces as
// brief's epic header, and the body prose has no machine-classifiable diff.
//
// The second result is the claims the pull REPLACED: a task this checkout
// held under one name before the pull and that carries another name's claim
// after it. That is how the loser of a claim merge hears when the merge ran
// on the other machine (the winner synced second): its own sync has nothing
// to merge, only a shard to take.
func (a *App) incomingChanges(ctx context.Context, r *gitrepo.Repo, spec, base string) ([]IncomingChange, []ClaimMerge) {
	if base == "" {
		return nil, nil
	}
	head := r.Head(ctx)
	if head == "" || head == base {
		return nil, nil
	}
	prefix := specJoin(spec, "tasks/")
	archivedPath := func(name string) string { return specJoin(spec, "archive/tasks/"+name) }
	taskAt := func(rev, path string) *core.Task {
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
	var out []IncomingChange
	var replaced []ClaimMerge
	now := a.Clock.Now()
	for _, fc := range r.ChangedFiles(ctx, base, head, prefix) {
		name, ok := strings.CutPrefix(fc.Path, prefix)
		if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") {
			continue
		}
		ch := IncomingChange{ID: strings.TrimSuffix(name, ".json")}
		switch fc.Status {
		case 'A':
			t := taskAt(head, fc.Path)
			if t == nil {
				continue
			}
			ch.Kind, ch.Title = incomingCreated, t.Title
			if r.FileAt(ctx, base, archivedPath(name)) != nil {
				ch.Kind = incomingUnarchived
			}
		case 'D':
			t := taskAt(base, fc.Path)
			if t == nil {
				continue
			}
			ch.Kind, ch.Title = incomingRemoved, t.Title
			if r.FileAt(ctx, head, archivedPath(name)) != nil {
				ch.Kind = incomingArchived
			}
		case 'M':
			before, after := taskAt(base, fc.Path), taskAt(head, fc.Path)
			if before == nil || after == nil {
				continue
			}
			ch.Title = after.Title
			ch.Kind, ch.From, ch.To = classifyIncomingEdit(before, after)
			if was, is := before.Claim, after.Claim; was.Holds(now, !a.Cfg.IsTerminal(before.Lane)) && is != nil && is.By != was.By {
				replaced = append(replaced, ClaimMerge{ID: ch.ID, Claim: *is, Lost: was})
			}
		default:
			continue
		}
		out = append(out, ch)
	}
	return out, replaced
}
