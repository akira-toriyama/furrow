// What a sync publishes OUT: the epic activations in the commits it pushes,
// read from the epic shards those commits moved, so an agent's switch is
// visible in the sync that published it. Display data on the
// publishedSwitches contract.

package app

import (
	"context"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// EpicSwitch is one published activation: the epic, its title (resolved at
// sync time so the summary is readable without a second command), and At, the
// epic's `activated` (core.Epic.Activated) — RFC3339 in --json, like every
// other instant. Why the epic was opened is prose in its body (`epic move
// --note`), and `epic show` prints it; sync reads shards only.
type EpicSwitch struct {
	Epic  string    `json:"epic"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
}

// publishedSwitches names each epic whose `activated` the unpushed commits
// (upstream..HEAD) moved: the shard the push will publish carries a stamp
// the upstream's copy does not. It is a tree diff, so several activations of
// one epic between two syncs are one switch (the last), and one activated
// and then parked again is still named — the switch happened.
//
// upstream is the commit the turn's pull rebased onto (syncRun.upstream).
// Against the tracking ref, which a fetch may have moved since, the tree diff
// would hold what that fetch brought as well, turned around.
//
// A range that also carries the layout upgrade names none: the upstream's
// shards pass the gate every other read passes (core.Meta.Readable), and a
// layout this binary does not write is not read. A conversion may write
// `activated` itself (v13's did), and each such epic would read as a switch
// made now.
//
// Best-effort display data: any read failure returns nil — a summary line
// must never fail a sync.
func (a *App) publishedSwitches(ctx context.Context, r *gitrepo.Repo, spec, upstream string) []EpicSwitch {
	prefix := specJoin(spec, "epics/")
	changed := r.ChangedFiles(ctx, upstream, "HEAD", prefix)
	if len(changed) == 0 {
		return nil
	}
	// No meta.json upstream is a board this push publishes for the first
	// time: it has no shards there to read in another layout.
	if data := r.FileAt(ctx, upstream, specJoin(spec, "meta.json")); data != nil {
		if meta, err := core.UnmarshalMeta(data); err != nil || meta.Readable() != nil {
			return nil
		}
	}
	epicAt := func(rev, path string) *core.Epic {
		data := r.FileAt(ctx, rev, path)
		if data == nil {
			return nil
		}
		e, err := core.UnmarshalEpic(data)
		if err != nil {
			return nil
		}
		return e
	}
	var out []EpicSwitch
	for _, fc := range changed {
		name, ok := strings.CutPrefix(fc.Path, prefix)
		if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") || fc.Status == 'D' {
			continue
		}
		after := epicAt("HEAD", fc.Path)
		if after == nil || after.Activated == nil {
			continue
		}
		// An added shard has no upstream copy: an epic created and activated
		// since the last push is a switch too.
		if before := epicAt(upstream, fc.Path); before != nil && before.Activated != nil && before.Activated.Equal(*after.Activated) {
			continue
		}
		out = append(out, EpicSwitch{Epic: after.ID, Title: after.Title, At: *after.Activated})
	}
	return out
}
