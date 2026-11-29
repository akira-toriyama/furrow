// The way out of a `closed` conflict. `closed` is the one disputed field no
// furrow command can set, and on a repeating task each side's close minted its
// own occurrence, so the remedy is not "set the field" but: take upstream's
// shard, remove what the local close minted, sync, redo the work on the task
// that carries the series upstream.
//
// Everything here READS — both sides as git has them committed, never the
// working tree or the store — and words the result. Nothing is removed for the
// operator: an unpublished occurrence may hold edits and notes no diff of
// shards shows, so deleting it stays their own `furrow rm`.

package app

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/gitrepo"
)

// mintedSince maps a task id to the occurrences minted FROM it on rev's side
// since base: the tasks rev's tree holds and base's did not, each filed under
// the id its body's first line names (core.PreviousLink), ids sorted. Pass
// gitrepo.MergeBase as base to read one side of a diverged board; lineageOf
// follows the map down a series.
//
// Hot and archived tasks both count — a side may have closed and archived an
// occurrence it minted — but a task that merely MOVED between the two stores
// since base (deleted in one, added in the other) was not minted and is left
// out. A task added and removed again since base is in neither tree, so a
// chain that ran through it is cut there.
//
// Best-effort by ChangedFiles' and FileAt's contract: a diff or body git
// cannot produce contributes nothing. A caller for whom "minted nothing" is a
// CLAIM, not a display, must rule that out itself (base resolved, ctx alive).
func mintedSince(ctx context.Context, r *gitrepo.Repo, spec, base, rev string) map[string][]string {
	bodyOf := map[string]string{} // added id -> its body's path at rev
	moved := map[string]bool{}    // ids a store lost since base
	for _, store := range []string{"", "archive/"} {
		prefix := specJoin(spec, store+"tasks/")
		for _, fc := range r.ChangedFiles(ctx, base, rev, prefix) {
			name, ok := strings.CutPrefix(fc.Path, prefix)
			if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") {
				continue
			}
			id := strings.TrimSuffix(name, ".json")
			switch fc.Status {
			case 'A':
				bodyOf[id] = specJoin(spec, store+core.BodyPath(id))
			case 'D':
				moved[id] = true
			}
		}
	}
	minted := map[string][]string{}
	for id, path := range bodyOf {
		if moved[id] {
			continue
		}
		if prev, ok := core.PreviousLink(string(r.FileAt(ctx, rev, path))); ok && prev != id {
			minted[prev] = append(minted[prev], id)
		}
	}
	for _, ids := range minted {
		sort.Strings(ids)
	}
	return minted
}

// lineageOf lists every occurrence minted from id, then from those in turn —
// each before the ones minted from it, so a series closed twice reads child,
// grandchild. It is the whole set `furrow rm` must be given at once: removing
// the child alone is refused (the grandchild's body links it), and --force
// would sever that link and leave the grandchild a second live series. A
// hand-written `previous:` loop is walked once. Never nil.
func lineageOf(minted map[string][]string, id string) []string {
	out := []string{}
	seen := map[string]bool{id: true}
	for queue := []string{id}; len(queue) > 0; queue = queue[1:] {
		for _, next := range minted[queue[0]] {
			if !seen[next] {
				seen[next] = true
				out = append(out, next)
				queue = append(queue, next)
			}
		}
	}
	return out
}

// closeDispute is one hot task refused over `closed`, read as what each side
// did with its series since the two diverged. Local, Upstream and Carriers are
// set only when closeDisputes could read both sides.
type closeDispute struct {
	ID       string
	Path     string   // the conflicted shard, repo-relative
	Others   []string // the shard's other disputed fields; upstream's shard settles them too
	Local    []string // lineageOf on this checkout's side: what `furrow rm` must be given
	Upstream []string // lineageOf on upstream's side
	Carriers []string // the open tasks holding the repeat rule upstream — ID itself, or of Upstream
}

// closeDisputes picks the `closed` conflicts on hot task shards out of cs and
// reads each side's lineage for them, local = HEAD (the rebase has been
// aborted, so HEAD is the local tip again) against upstream = @{u}.
//
// read is false when the answer would be a guess, and the lineage fields are
// then left empty: no merge base, a cancelled ctx, an upstream shard that does
// not decode (who carries the rule is unknown), or a local occurrence that is
// no longer in the hot store (`furrow rm` refuses an archived id, so the
// command could not be printed runnable). The caller words the remedy without
// ids and omits details.occurrences.
func closeDisputes(ctx context.Context, r *gitrepo.Repo, spec string, cs []shardConflict) (ds []closeDispute, read bool) {
	prefix := specJoin(spec, "tasks/")
	for _, c := range cs {
		name, ok := strings.CutPrefix(c.Path, prefix)
		if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") || !slices.Contains(c.Fields, "closed") {
			continue
		}
		d := closeDispute{ID: strings.TrimSuffix(name, ".json"), Path: c.Path}
		for _, f := range c.Fields {
			if f != "closed" {
				d.Others = append(d.Others, f)
			}
		}
		ds = append(ds, d)
	}
	if len(ds) == 0 {
		return nil, false
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Path < ds[j].Path })

	const local, upstream = "HEAD", "@{u}"
	base := r.MergeBase(ctx, local, upstream)
	if base == "" {
		return ds, false
	}
	mintedLocal := mintedSince(ctx, r, spec, base, local)
	mintedUpstream := mintedSince(ctx, r, spec, base, upstream)
	upstreamTask := func(id string) *core.Task {
		for _, store := range []string{"", "archive/"} {
			if data := r.FileAt(ctx, upstream, specJoin(spec, store+core.TaskPath(id))); data != nil {
				t, err := core.UnmarshalTask(data)
				if err != nil {
					return nil
				}
				return t
			}
		}
		return nil
	}
	read = true
	for i := range ds {
		d := &ds[i]
		d.Local = lineageOf(mintedLocal, d.ID)
		for _, id := range d.Local {
			if r.FileAt(ctx, local, specJoin(spec, core.TaskPath(id))) == nil {
				read = false
			}
		}
		d.Upstream = lineageOf(mintedUpstream, d.ID)
		for _, id := range append([]string{d.ID}, d.Upstream...) {
			t := upstreamTask(id)
			if t == nil {
				read = false
				continue
			}
			if t.Repeat != "" && t.Closed == nil {
				d.Carriers = append(d.Carriers, id)
			}
		}
	}
	if ctx.Err() != nil {
		read = false
	}
	if !read {
		for i := range ds {
			ds[i].Local, ds[i].Upstream, ds[i].Carriers = nil, nil, nil
		}
	}
	return ds, read
}

// occurrencesDetail is the sync-conflict envelope's `details.occurrences`: per
// disputed task, the ids each side minted from it since the two diverged
// (lineageOf's order; [] when a side minted none). `local` is exactly the id
// list the message's `furrow rm` carries.
func occurrencesDetail(ds []closeDispute) map[string]map[string][]string {
	out := make(map[string]map[string][]string, len(ds))
	for _, d := range ds {
		out[d.ID] = map[string][]string{"local": d.Local, "upstream": d.Upstream}
	}
	return out
}

// closeRemedy words the way out of ds. Every command in backticks is printed
// to be run as it stands — the real toplevel, paths and ids, each one shell
// word (ShellQuote) — and the steps are in the only order that works:
// upstream's shard first (the resolver settles a dispute once the local tip
// agrees with upstream on it, SettleFromTip), then the removal, then the sync
// that publishes both. With read false no id can be named, and the same way
// out is described in words that stay true without them.
func closeRemedy(top string, ds []closeDispute, read bool) string {
	ids := make([]string, len(ds))
	paths := make([]string, len(ds))
	for i, d := range ds {
		ids[i] = d.ID
		paths[i] = ShellQuote(d.Path)
	}
	checkout := fmt.Sprintf("`git -C %s checkout @{u} -- %s`", ShellQuote(top), strings.Join(paths, " "))
	intro := "No furrow command sets `closed`, so settle " + strings.Join(ids, ", ") + " on upstream's side"
	if !read {
		return intro + ": " + checkout + " puts upstream's shard in place of yours; then delete with `furrow rm` " +
			"every occurrence your own close minted (a task whose body opens `previous: [[<that id>]]`, and each one " +
			"minted from it in turn — anything edited or noted on them goes with them), re-run furrow sync, and redo " +
			"the work on the task that carries the series upstream. sync could not name those tasks from the two " +
			"sides' histories"
	}

	take := checkout + " puts upstream's shard in place of yours"
	for _, d := range ds {
		if len(d.Others) > 0 {
			take += fmt.Sprintf(", upstream's %s of %s with it", strings.Join(d.Others, ", "), d.ID)
		}
	}
	steps := []string{take}
	var minted []string
	for _, d := range ds {
		minted = append(minted, d.Local...)
	}
	if len(minted) > 0 {
		steps = append(steps, "`furrow rm "+strings.Join(minted, " ")+" --yes` deletes every occurrence your own "+
			"close minted, along with anything edited or noted on them — work sync cannot see, which is why it "+
			"leaves this step to you")
	}
	steps = append(steps, "`furrow sync`")
	redo := make([]string, len(ds))
	for i, d := range ds {
		switch {
		case len(d.Carriers) == 0:
			redo[i] = fmt.Sprintf("nothing upstream carries a series on from %s, so there is no task to redo the work on", d.ID)
		case len(d.Carriers) == 1 && d.Carriers[0] == d.ID:
			redo[i] = fmt.Sprintf("redo the work on %s itself: it still carries its series upstream", d.ID)
		case len(d.Carriers) == 1:
			redo[i] = fmt.Sprintf("redo the work on %s, the live task that carries %s's series upstream", d.Carriers[0], d.ID)
		default:
			redo[i] = fmt.Sprintf("redo the work on %s, the live tasks that carry %s's series upstream", strings.Join(d.Carriers, ", "), d.ID)
		}
	}
	steps = append(steps, strings.Join(redo, ", and "))
	for i := range steps {
		steps[i] = fmt.Sprintf("(%d) %s", i+1, steps[i])
	}
	return intro + ", in this order: " + strings.Join(steps, "; ")
}

// ShellQuote renders s as one POSIX shell word, so a command printed for the
// operator still names the same path after it is pasted (a space, a `$`, a
// leading `~`).
func ShellQuote(s string) string {
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_@%+=:,./-", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
