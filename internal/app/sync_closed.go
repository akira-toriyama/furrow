// The way out of a double close. Two sides each closed the same repeating
// task: `closed` is disputed, no furrow command can set it, and each close
// minted its own occurrence — so the remedy is not "set the field" but: take
// upstream's shard, remove what the local close minted, sync, redo the work on
// the task that carries the series upstream.
//
// Scope: a hot task that holds a `closed` stamp on BOTH sides. Every other
// refusal over `closed` (one side reopened it, or bound a rule to it) is a
// different race whose answer is not "upstream's shard", and keeps the
// field-wise sentence.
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
// out.
//
// Two limits, both the price of the link living in prose and nowhere else:
//   - the first line is BELIEVED. A task added by hand since base whose body
//     opens `previous: [[T]]` reads as minted from T, and a caller that prints
//     a removal list (closeRemedy) lists it.
//   - a chain is followed only while it is whole. `furrow rm --force` de-links
//     the survivors' first line, and a task added and removed again since base
//     is in neither tree, so what was minted beyond the cut is not found — a
//     remedy built on this leaves that fork standing.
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

// closeWrites are the shard keys a close itself writes. A difference in one of
// them between the merge base and the local tip says only "this side closed
// it"; any other key is work the checkout of upstream's shard would undo.
var closeWrites = map[string]bool{
	"status": true, "closed": true, "updated": true, "priority": true, "repeat": true, "repeat_anchor": true,
}

// closeDispute is one hot task both sides closed, read as what each side did
// with it since the two diverged. Everything below Path is set only when
// closeDisputes could read both sides.
type closeDispute struct {
	ID   string
	Path string // the conflicted shard, repo-relative

	Local    []string // lineageOf on this checkout's side: what `furrow rm` must be given
	Archived []string // those of Local sitting in archive/: `furrow rm` refuses them until restored
	Upstream []string // lineageOf on upstream's side
	Carriers []string // the open tasks of Upstream that hold the repeat rule

	// Reverts are the keys this checkout changed on the task since the merge
	// base AND holds at a value other than upstream's, closeWrites aside: the
	// ones upstream's shard really takes back (a key both sides set alike
	// stays as it is). RevertsRead is false when the shards could not be
	// compared (the answer is then "possibly some", never "none").
	Reverts     []string
	RevertsRead bool
}

// closeDisputes picks out of cs the hot tasks refused over `closed` that hold
// a stamp on BOTH sides, and reads each side's lineage for them: local = HEAD
// (the rebase has been aborted, so HEAD is the local tip again) against
// upstream = @{u}. A shard that does not decode on a side is not known to be
// closed there and is left to the field-wise sentence.
//
// read is false when the lineage would be a guess, and every field below Path
// is then left empty: no merge base, a cancelled ctx, or an upstream occurrence
// whose shard does not decode (who carries the rule is unknown). The caller
// words the remedy without ids and omits details.occurrences.
func closeDisputes(ctx context.Context, r *gitrepo.Repo, spec string, cs []shardConflict) (ds []closeDispute, read bool) {
	const local, upstream = "HEAD", "@{u}"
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
	prefix := specJoin(spec, "tasks/")
	for _, c := range cs {
		name, ok := strings.CutPrefix(c.Path, prefix)
		if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") || !slices.Contains(c.Fields, "closed") {
			continue
		}
		mine, theirs := taskAt(local, c.Path), taskAt(upstream, c.Path)
		if mine == nil || theirs == nil || mine.Closed == nil || theirs.Closed == nil {
			continue
		}
		ds = append(ds, closeDispute{ID: strings.TrimSuffix(name, ".json"), Path: c.Path})
	}
	if len(ds) == 0 {
		return nil, false
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Path < ds[j].Path })

	base := r.MergeBase(ctx, local, upstream)
	if base == "" {
		return ds, false
	}
	mintedLocal := mintedSince(ctx, r, spec, base, local)
	mintedUpstream := mintedSince(ctx, r, spec, base, upstream)
	read = true
	for i := range ds {
		d := &ds[i]
		if from := r.FileAt(ctx, base, d.Path); len(from) > 0 {
			mine := r.FileAt(ctx, local, d.Path)
			changed, cerr := core.ChangedShardFields(from, mine)
			differs, derr := core.ChangedShardFields(r.FileAt(ctx, upstream, d.Path), mine)
			if cerr == nil && derr == nil {
				d.Reverts = slices.DeleteFunc(changed, func(k string) bool {
					return closeWrites[k] || !slices.Contains(differs, k)
				})
				d.RevertsRead = true
			}
		}
		d.Local = lineageOf(mintedLocal, d.ID)
		for _, id := range d.Local {
			// Minted since the base and not hot at the tip: it was archived.
			if r.FileAt(ctx, local, specJoin(spec, core.TaskPath(id))) == nil {
				d.Archived = append(d.Archived, id)
			}
		}
		d.Upstream = lineageOf(mintedUpstream, d.ID)
		for _, id := range d.Upstream {
			t := taskAt(upstream, specJoin(spec, core.TaskPath(id)))
			if t == nil {
				t = taskAt(upstream, specJoin(spec, "archive/"+core.TaskPath(id)))
			}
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
			ds[i] = closeDispute{ID: ds[i].ID, Path: ds[i].Path}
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

// closeRemedy words the way out of ds. A backtick in its output opens a
// command and nothing else: every backticked span is printed to be run as it
// stands — the real toplevel, paths and ids, each one shell word (ShellQuote)
// — so field names and patterns are written bare. The steps are in the only
// order that works: upstream's shard first (the resolver settles a dispute
// once the local tip agrees with upstream on it, SettleFromTip), an archived
// occurrence restored before the removal that would otherwise refuse it, then
// the sync that publishes it all. With read false no id can be named, and the
// same way out is described in words that stay true without them.
func closeRemedy(top string, ds []closeDispute, read bool) string {
	ids := make([]string, len(ds))
	paths := make([]string, len(ds))
	for i, d := range ds {
		ids[i] = d.ID
		paths[i] = ShellQuote(d.Path)
	}
	named := strings.Join(ids, ", ")
	checkout := fmt.Sprintf("`git -C %s checkout @{u} -- %s`", ShellQuote(top), strings.Join(paths, " "))
	intro := "No furrow command sets the closed stamp, so settle " + named + " on upstream's side"
	if !read {
		return intro + ". Do all of this before the next sync — one run after the checkout alone publishes both " +
			"sides' occurrences as open carriers of the one series, and nothing stops it: " + checkout +
			" puts upstream's shard in place of yours, whole, so any other field this checkout changed on " + named +
			" goes back to upstream's value and has to be set again after the sync; then delete with furrow rm every " +
			"occurrence your own close minted (each task whose body opens with a previous: line naming " + named +
			", and each one minted from those in turn; one you archived has to be restored with furrow unarchive " +
			"first), which takes with it anything edited or noted on them and any change this checkout made to the " +
			"repeat rule before closing (the carrier upstream keeps its own rule: set it there if the change was " +
			"meant); then sync, and redo the work on the task " +
			"that carries the series upstream. sync could not name those tasks from the two sides' histories"
	}

	take := checkout + " puts upstream's shard in place of yours"
	for _, d := range ds {
		switch {
		case !d.RevertsRead:
			take += fmt.Sprintf(" — the whole shard, so any other field this checkout changed on %s goes back to "+
				"upstream's value and has to be set again after the sync", d.ID)
		case len(d.Reverts) > 0:
			take += fmt.Sprintf(" — the whole shard, so %s of %s, changed on this checkout, go back to upstream's "+
				"values and have to be set again after the sync", strings.Join(d.Reverts, ", "), d.ID)
		}
	}
	steps := []string{take}
	var minted, archived []string
	for _, d := range ds {
		minted = append(minted, d.Local...)
		archived = append(archived, d.Archived...)
	}
	if len(archived) > 0 {
		steps = append(steps, "`furrow unarchive "+strings.Join(archived, " ")+"` restores the ones you archived, "+
			"which the removal refuses while they are archived")
	}
	unit := ""
	if len(minted) > 0 {
		unit = "The steps are one unit: a sync run after the checkout alone publishes two open carriers of the " +
			"series, and nothing stops it. "
		steps = append(steps, "`furrow rm "+strings.Join(minted, " ")+" --yes` deletes every occurrence your own "+
			"close minted, along with anything edited or noted on them and any change this checkout made to the "+
			"repeat rule before closing (the carrier upstream keeps its own rule: set it there if the change was "+
			"meant) — work sync cannot see, which is why it "+
			"leaves this step to you")
	}
	steps = append(steps, "`furrow sync`")
	redo := make([]string, len(ds))
	for i, d := range ds {
		switch len(d.Carriers) {
		case 0:
			redo[i] = fmt.Sprintf("upstream links no occurrence to %s that still repeats, so there is no task to redo the work on", d.ID)
		case 1:
			redo[i] = fmt.Sprintf("redo the work on %s, the live task that carries %s's series upstream", d.Carriers[0], d.ID)
		default:
			redo[i] = fmt.Sprintf("redo the work on %s, the live tasks that carry %s's series upstream", strings.Join(d.Carriers, ", "), d.ID)
		}
	}
	steps = append(steps, strings.Join(redo, ", and "))
	for i := range steps {
		steps[i] = fmt.Sprintf("(%d) %s", i+1, steps[i])
	}
	return intro + ". " + unit + "In this order: " + strings.Join(steps, "; ")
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
