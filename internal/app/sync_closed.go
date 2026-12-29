// The way out of a double close. Two sides each closed the same repeating
// task: `closed` is disputed, no furrow command can set it, and each close
// minted its own occurrence — so the remedy is not "set the field" but: take
// upstream's shard, remove what the local close minted, sync, redo the work on
// the task that carries the series upstream.
//
// Two stops feed the one remedy (closeRemedy), and neither words its own:
//   - seriesForks, BEFORE the rebase: both sides minted different occurrences
//     from one task. It is the only stop two closes in the SAME second get —
//     their shards agree byte for byte and the two occurrences, shards with
//     distinct random ids, rebase without a murmur.
//   - closeDisputes, after a rebase stopped on `closed`: a hot task that holds
//     a stamp on BOTH sides and did not fork (a side minted nothing). Every
//     other refusal over `closed` (one side reopened it, or bound a rule to
//     it) is a different race whose answer is not "upstream's shard", and
//     keeps the field-wise sentence.
//
// Everything here READS — upstream as git has it committed, and this checkout
// as localSide names it, never the store — and words the result. Nothing is
// removed for the operator: an unpublished occurrence may hold edits and notes
// no diff of shards shows, so deleting it stays their own `furrow rm`.

package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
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
// Best-effort by ChangedBlobs' and Blobs' contract: a diff or body git
// cannot produce contributes nothing. A caller for whom "minted nothing" is a
// CLAIM, not a display, must rule that out itself (base resolved, ctx alive).
func mintedSince(ctx context.Context, r *gitrepo.Repo, spec, base, rev string) map[string][]string {
	bodyOf := map[string]string{} // added id -> its body's path at rev
	moved := map[string]bool{}    // ids a store lost since base
	blobAt := map[string]string{} // changed path -> the blob rev holds there
	stores := []string{"", "archive/"}
	var specs []string
	for _, store := range stores {
		specs = append(specs, specJoin(spec, store+"tasks/"), specJoin(spec, store+"bodies/"))
	}
	for _, c := range r.ChangedBlobs(ctx, base, rev, specs...) {
		if c.Blob != "" {
			blobAt[c.Path] = c.Blob
		}
		for _, store := range stores {
			name, ok := strings.CutPrefix(c.Path, specJoin(spec, store+"tasks/"))
			if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") {
				continue
			}
			id := strings.TrimSuffix(name, ".json")
			switch c.Status {
			case 'A':
				bodyOf[id] = specJoin(spec, store+core.BodyPath(id))
			case 'D':
				moved[id] = true
			}
		}
	}
	// Every added task's body in ONE read, by the blob the diff already
	// named. This runs on each pull with commits on both sides, and a read
	// per task — a process each, or a tree walk each for rev:path — made the
	// sync's cost grow with what a side ADDED, repeating or not. Only a body
	// the diff does not hold (it sat at base before its shard did, or there
	// is none) is asked for by path, in the same read.
	nameOf := make(map[string]string, len(bodyOf))
	names := make([]string, 0, len(bodyOf))
	for id, path := range bodyOf {
		if moved[id] {
			continue
		}
		name, changed := blobAt[path]
		if !changed {
			name = rev + ":" + path
		}
		nameOf[id] = name
		names = append(names, name)
	}
	bodies := r.Blobs(ctx, names)
	minted := map[string][]string{}
	for id, name := range nameOf {
		if prev, ok := core.PreviousLink(string(bodies[name])); ok && prev != id {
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
	"lane": true, "closed": true, "updated": true, "priority": true, "repeat": true, "repeat_anchor": true,
}

// forkedFrom lists the tasks both sides minted DIFFERENT occurrences from:
// under one predecessor, local holds an id upstream lacks AND upstream holds
// one local lacks. An occurrence both sides hold under the same id (a
// cherry-pick) is no fork, nor is a predecessor only one side minted from.
// Sorted.
func forkedFrom(local, upstream map[string][]string) []string {
	var out []string
	for from, mine := range local {
		theirs := upstream[from]
		if slices.ContainsFunc(mine, func(id string) bool { return !slices.Contains(theirs, id) }) &&
			slices.ContainsFunc(theirs, func(id string) bool { return !slices.Contains(mine, id) }) {
			out = append(out, from)
		}
	}
	sort.Strings(out)
	return out
}

// endedUpstream lists the tasks this checkout minted an occurrence from that
// upstream closed since base and minted none from: a close that ended the
// series (`furrow set <id> --lane done --clear-repeat`), or one whose
// occurrence upstream has removed since. local is ownMints, upstream every
// mint since base. Sorted.
//
// It is no fork, and the rebase says as little: the occurrence is a shard
// upstream never held, and the two closes of the task merge — the same stamp
// from two closes in one second, core.MergeAddedShard where both sides
// archived it. Published, the occurrence carries on the series upstream ended.
//
// Only a task that carried a rule at base is listed: a series is ended where
// it was going on. One that got its rule here is a series this checkout
// began, and upstream's close of it ended nothing. A task upstream holds
// closed as base did is not listed either: upstream did nothing to it. Nor is
// one whose shard does not decode upstream (not known closed).
func endedUpstream(ctx context.Context, r *gitrepo.Repo, spec, base, upstream string, local, minted map[string][]string) []string {
	var out []string
	for from, mine := range local {
		if len(mine) == 0 || len(minted[from]) > 0 {
			continue
		}
		now, ok := taskAt(ctx, r, spec, upstream, from)
		if !ok || now == nil || now.Closed == nil {
			continue
		}
		was, ok := taskAt(ctx, r, spec, base, from)
		if !ok || was == nil || was.Repeat == "" || was.Closed != nil && was.Closed.Equal(*now.Closed) {
			continue
		}
		out = append(out, from)
	}
	sort.Strings(out)
	return out
}

// shardAt is the shard at path in the commit rev, decoded; nil when rev holds
// none and when what it holds does not decode.
func shardAt[S any](ctx context.Context, r *gitrepo.Repo, rev, path string, decode func([]byte) (*S, error)) *S {
	data := r.FileAt(ctx, rev, path)
	if data == nil {
		return nil
	}
	shard, err := decode(data)
	if err != nil {
		return nil
	}
	return shard
}

// taskShardAt returns id's shard as rev holds it — the hot one, else the
// archive's copy — and whether it is the hot one; nil when rev holds neither.
func taskShardAt(ctx context.Context, r *gitrepo.Repo, spec, rev, id string) (data []byte, hot bool) {
	if data = r.FileAt(ctx, rev, specJoin(spec, core.TaskPath(id))); data != nil {
		return data, true
	}
	return r.FileAt(ctx, rev, specJoin(spec, "archive/"+core.TaskPath(id))), false
}

// taskAt is taskShardAt's shard decoded: nil when rev holds none, and not ok
// when it holds one that does not decode.
func taskAt(ctx context.Context, r *gitrepo.Repo, spec, rev, id string) (t *core.Task, ok bool) {
	data, _ := taskShardAt(ctx, r, spec, rev, id)
	if data == nil {
		return nil, true
	}
	t, err := core.UnmarshalTask(data)
	return t, err == nil
}

// ownMints is minted without the occurrences rev's tree holds too (a
// cherry-pick, a commit both sides took from a third clone). Those are not
// this side's to remove — a `furrow rm` of one would delete it for everyone —
// and with them gone from the map lineageOf does not walk through them: what
// was minted from a shared occurrence is that occurrence's own series.
func ownMints(ctx context.Context, r *gitrepo.Repo, spec, rev string, minted map[string][]string) map[string][]string {
	own := make(map[string][]string, len(minted))
	for from, ids := range minted {
		for _, id := range ids {
			if data, _ := taskShardAt(ctx, r, spec, rev, id); data == nil {
				own[from] = append(own[from], id)
			}
		}
	}
	return own
}

// localSide names what this checkout holds, for the reads that set it against
// upstream's: HEAD, or — worktree — the board in the working tree as a tree
// object (gitrepo.WorktreeTree), which holds the writes no commit does. HEAD
// too when that tree cannot be built: the reads are then the ones a sync that
// commits makes, and miss only what is uncommitted.
func localSide(ctx context.Context, r *gitrepo.Repo, spec string, worktree bool) string {
	if worktree {
		if tree := r.WorktreeTree(ctx, spec); tree != "" {
			return tree
		}
	}
	return "HEAD"
}

// closeDispute is one task both sides closed, read as what each side did with
// it since the two diverged. ID, Path, Take, Apart and Fields are the stop's
// own finding; everything below them is set only when readDisputes could read
// both sides.
type closeDispute struct {
	ID   string
	Path string // the task's shard, repo-relative

	// Take says upstream's shard has to be taken: both sides hold it hot and
	// dispute `closed`, which no command sets. False for two closes in one
	// second — the shards agree, and a checkout would only take back the
	// other fields this checkout wrote.
	Take bool
	// Apart says a side archived or removed the task since the two diverged.
	// Its shard then meets the other side's as delete-against-change, a path
	// conflict no step printed here settles (syncRun.wayOut words that stop).
	Apart bool
	// Fields are EVERY key the two tips dispute on the shard (MergeShard's
	// verdict, sorted), set by seriesForks: the envelope's details.fields,
	// which a rebase that never ran cannot report. With a Take they ride with
	// upstream's shard; without one they are the operator's to set first —
	// the removal and the sync alone would stop again, on them.
	Fields []string
	// Ended says only this checkout's close minted: upstream closed the task
	// too and holds no occurrence from it, which is how a series ends
	// (endedUpstream). No fork, and the same stop: published, this checkout's
	// occurrence is that series going on.
	Ended bool

	Local    []string // lineageOf on this checkout's side, ownMints only: what `furrow rm` must be given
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
// a stamp on BOTH sides, and reads each side's lineage for them: local
// (localSide: the rebase has been aborted, so HEAD is the local tip again)
// against upstream, the commit the pull was made onto (syncRun.upstream). A
// shard that does not decode on a side is not known to be closed there and is
// left to the field-wise sentence.
//
// read is false when the lineage would be a guess (readDisputes), and with no
// merge base at all. The caller words the remedy without ids and omits
// details.occurrences.
func closeDisputes(ctx context.Context, r *gitrepo.Repo, spec, local, upstream string, cs []shardConflict) (ds []closeDispute, read bool) {
	prefix := specJoin(spec, "tasks/")
	for _, c := range cs {
		name, ok := strings.CutPrefix(c.Path, prefix)
		if !ok || !strings.HasSuffix(name, ".json") || strings.Contains(name, "/") || !slices.Contains(c.Fields, "closed") {
			continue
		}
		mine := shardAt(ctx, r, local, c.Path, core.UnmarshalTask)
		theirs := shardAt(ctx, r, upstream, c.Path, core.UnmarshalTask)
		if mine == nil || theirs == nil || mine.Closed == nil || theirs.Closed == nil {
			continue
		}
		ds = append(ds, closeDispute{ID: strings.TrimSuffix(name, ".json"), Path: c.Path, Take: true})
	}
	if len(ds) == 0 {
		return nil, false
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Path < ds[j].Path })

	base := r.MergeBase(ctx, "HEAD", upstream)
	if base == "" {
		return ds, false
	}
	read, _ = readDisputes(ctx, r, spec, base, local, upstream, mintedSince(ctx, r, spec, base, local), mintedSince(ctx, r, spec, base, upstream), ds)
	return ds, read
}

// seriesForks is the check between the fetch and the rebase: the tasks this
// checkout and upstream each minted a DIFFERENT occurrence from (forkedFrom)
// since the two diverged, as disputes closeRemedy words. The rebase would
// replay them into two open carriers of one series, and say nothing: the
// occurrences are separate shards, and two closes in the same second leave the
// closed task's own shard identical on both sides. With them, marked Ended,
// the tasks only this checkout minted from while upstream's close ended the
// series (endedUpstream): the rebase would publish that occurrence, and say
// as little.
//
// It only reads; nothing is written, stashed or started. And it costs one
// rev-list when either side has nothing new: a fork takes a mint on each, so
// with no commit ahead, or none behind, neither tree is read.
//
// worktree says this checkout's side is more than its commits (localSide): a
// --pull-only sync commits nothing, so a close typed there, and the occurrence
// it minted, are in the working tree alone. Read from HEAD, two such closes in
// one second were pulled together and the next sync published both carriers
// (t-b8c8). The working tree is then read whenever upstream has something new.
//
// What it does when it cannot read, case by case. An ahead/behind count or a
// merge base git cannot give returns no dispute, and the pull goes on as it
// did before the check existed (the rebase reports what is wrong in its own
// words). An upstream occurrence shard that does not decode does NOT let the
// pull through: the fork is known from the bodies and only who carries the
// rule is not, so it is a stop with read false — a remedy without ids — and
// undecoded names the shards. A cancelled ctx is err: not "no fork".
//
// What it does not see is mintedSince's limits (a chain cut by `rm --force`,
// an occurrence whose body opens with no `previous:` line) and anything a
// third clone publishes after this fetch — the next sync from any clone sees
// that one, already published.
//
// upstream is the commit the rebase is then made onto (syncRun.upstream).
func seriesForks(ctx context.Context, r *gitrepo.Repo, spec, upstream string, worktree bool) (ds []closeDispute, read bool, undecoded []string, err error) {
	ahead, behind, tracked, aerr := r.AheadBehindOf(ctx, upstream)
	if aerr != nil || !tracked || behind == 0 || ahead == 0 && !worktree {
		return nil, false, nil, nil
	}
	local := localSide(ctx, r, spec, worktree)
	if ahead == 0 && local == "HEAD" {
		return nil, false, nil, nil
	}
	base := r.MergeBase(ctx, "HEAD", upstream)
	if base == "" {
		return nil, false, nil, nil
	}
	mintedLocal := mintedSince(ctx, r, spec, base, local)
	if len(mintedLocal) == 0 {
		return nil, false, nil, nil
	}
	mintedUpstream := mintedSince(ctx, r, spec, base, upstream)
	ended := endedUpstream(ctx, r, spec, base, upstream, ownMints(ctx, r, spec, upstream, mintedLocal), mintedUpstream)
	for _, id := range slices.Concat(forkedFrom(mintedLocal, mintedUpstream), ended) {
		d := closeDispute{ID: id, Path: specJoin(spec, core.TaskPath(id)), Ended: slices.Contains(ended, id)}
		mine, mineHot := taskShardAt(ctx, r, spec, local, id)
		theirs, theirsHot := taskShardAt(ctx, r, spec, upstream, id)
		switch {
		case !mineHot || !theirsHot:
			d.Apart = true
			if mine != nil && !mineHot {
				d.Path = specJoin(spec, "archive/"+core.TaskPath(id))
			}
		default:
			// The rebase's own test, on the two tips: ours is upstream's side.
			if _, fields, merr := core.MergeShard(core.ShardTask, r.FileAt(ctx, base, d.Path), theirs, mine); merr == nil {
				d.Take, d.Fields = slices.Contains(fields, "closed"), fields
			}
		}
		ds = append(ds, d)
	}
	if len(ds) > 0 {
		read, undecoded = readDisputes(ctx, r, spec, base, local, upstream, mintedLocal, mintedUpstream, ds)
	}
	if ctx.Err() != nil {
		return nil, false, nil, ctx.Err()
	}
	return ds, read, undecoded, nil
}

// readDisputes fills in, for each dispute, what the two sides minted from the
// task since base and what taking upstream's shard would undo: local
// (localSide) against upstream.
//
// read is false when the lineage would be a guess, and every field it sets is
// then left empty: a cancelled ctx, or an upstream occurrence whose shard does
// not decode (who carries the rule is unknown) — undecoded lists those shards,
// repo-relative, for the stop to name.
func readDisputes(ctx context.Context, r *gitrepo.Repo, spec, base, local, upstream string, mintedLocal, mintedUpstream map[string][]string, ds []closeDispute) (read bool, undecoded []string) {
	mintedLocal = ownMints(ctx, r, spec, upstream, mintedLocal)
	read = true
	for i := range ds {
		d := &ds[i]
		if from := r.FileAt(ctx, base, d.Path); d.Take && len(from) > 0 {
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
			data, hot := taskShardAt(ctx, r, spec, upstream, id)
			t, err := core.UnmarshalTask(data)
			if data == nil || err != nil {
				read = false
				if data != nil {
					path := core.TaskPath(id)
					if !hot {
						path = "archive/" + path
					}
					undecoded = append(undecoded, specJoin(spec, path))
				}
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
			ds[i] = closeDispute{ID: ds[i].ID, Path: ds[i].Path, Take: ds[i].Take, Apart: ds[i].Apart, Fields: ds[i].Fields, Ended: ds[i].Ended}
		}
	}
	return read, undecoded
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

// closeRemedy words the way out of ds, for either stop (seriesForks,
// closeDisputes). A backtick in its output opens a command and nothing else:
// every backticked span is printed to be run as it stands — the real toplevel,
// paths and ids, each one shell word (core.ShellQuote) — so field names and
// patterns are written bare. The steps are in the only order that works:
// upstream's shard first, for the tasks that need it (Take: the resolver
// settles a dispute once the local tip agrees with upstream on it,
// SettleFromTip), an archived occurrence restored before the removal that
// would otherwise refuse it, then the sync that publishes it all — the sync
// that stopped, so a --pull-only one is named with its flag (pullOnly). With
// read false no id can be named, and the same way out is described in words
// that stay true without them.
func closeRemedy(top string, ds []closeDispute, read, pullOnly bool) string {
	ids := make([]string, len(ds))
	var paths, taken, apart []string
	for i, d := range ds {
		ids[i] = d.ID
		if d.Take {
			paths = append(paths, d.Path)
			taken = append(taken, d.ID)
		}
		if d.Apart {
			apart = append(apart, d.ID)
		}
	}
	named := strings.Join(ids, ", ")
	checkout := fmt.Sprintf("`git -C %s checkout @{u} -- %s`", core.ShellQuote(top), shellWords(paths))
	intro := "Settle " + named + " on upstream's side"
	if len(taken) > 0 {
		intro = "No furrow command sets the closed stamp, so settle " + named + " on upstream's side"
	}
	sync := "`furrow sync`"
	if pullOnly {
		// The plain one would publish every write this checkout holds
		// uncommitted, which the operator who passed --pull-only kept back.
		sync = "`furrow sync --pull-only`"
	}
	if len(apart) > 0 {
		sync += " — which can still stop on " + strings.Join(apart, ", ") + ": a side archived or removed it, and its " +
			"shard then conflicts as a path no step here settles; that stop's message names the command for it"
	}
	if !read {
		msg := intro + ". Do all of this before the next sync — a run in between can publish both sides' occurrences " +
			"as open carriers of the one series, which sync stops only where it can read what each side minted: "
		if len(taken) > 0 {
			msg += checkout + " puts upstream's shard in place of yours, whole, so any other field this checkout " +
				"changed on " + strings.Join(taken, ", ") + " goes back to upstream's value and has to be set again " +
				"after the sync; then "
		}
		return msg + "delete with furrow rm every " +
			"occurrence your own close minted (each task whose body opens with a previous: line naming " + named +
			", and each one minted from those in turn; one you archived has to be restored with furrow unarchive " +
			"first), which takes with it anything edited or noted on them and any change this checkout made to the " +
			"repeat rule before closing (the carrier upstream keeps its own rule: set it there if the change was " +
			"meant); then " + sync + ", and redo the work on the task " +
			"that carries the series upstream. sync could not name those tasks from the two sides' histories"
	}

	take := checkout + " puts upstream's shard in place of yours"
	forked, ended := false, false
	for _, d := range ds {
		forked = forked || len(d.Local) > 0 && len(d.Upstream) > 0
		ended = ended || d.Ended
		switch {
		case !d.Take:
		case !d.RevertsRead:
			take += fmt.Sprintf(" — the whole shard, so any other field this checkout changed on %s goes back to "+
				"upstream's value and has to be set again after the sync", d.ID)
		case len(d.Reverts) > 0:
			take += fmt.Sprintf(" — the whole shard, so %s of %s, changed on this checkout, go back to upstream's "+
				"values and have to be set again after the sync", strings.Join(d.Reverts, ", "), d.ID)
		}
	}
	var steps, minted, archived []string
	if len(taken) > 0 {
		steps = append(steps, take)
	}
	for _, d := range ds {
		minted = append(minted, d.Local...)
		archived = append(archived, d.Archived...)
	}
	if len(archived) > 0 {
		steps = append(steps, "`furrow unarchive "+strings.Join(archived, " ")+"` restores the ones you archived, "+
			"which the removal refuses while they are archived")
	}
	// What a sync between the checkout and the removal does. With an occurrence
	// minted on both sides seriesForks stops it, and so it does where it found
	// that upstream ended the series (Ended). With upstream's side minting none
	// and no such finding — the rebase's own stop — the local one is published.
	unit := ""
	switch {
	case len(taken) == 0 || len(minted) == 0:
	case forked:
		unit = "The steps are one unit, and sync holds to it: run after the checkout alone it stops again before " +
			"rebasing, on the occurrences both sides still hold, and publishes nothing. "
	case ended:
		unit = "The steps are one unit, and sync holds to it: run after the checkout alone it stops again before " +
			"rebasing, on the occurrences this checkout still holds, and publishes nothing. "
	default:
		unit = "The steps are one unit: a sync run after the checkout alone publishes the occurrences your own close " +
			"minted, still open, and nothing stops it. "
	}
	if len(minted) > 0 {
		// Where upstream ended every series here, there is no carrier to set a
		// rule on.
		carrier := " (the carrier upstream keeps its own rule: set it there if the change was meant)"
		if !slices.ContainsFunc(ds, func(d closeDispute) bool { return !d.Ended }) {
			carrier = ""
		}
		// rm reads this checkout alone and says that the series ends with the
		// occurrence, on the preview and on the apply: true of a series upstream
		// ended, and an alarm where upstream's occurrence carries it on.
		var onward []string
		for _, d := range ds {
			if len(d.Local) > 0 && len(d.Carriers) > 0 {
				onward = append(onward, strings.Join(d.Carriers, ", ")+" upstream carries on "+d.ID+"'s series")
			}
		}
		alarm := ""
		if len(onward) > 0 {
			alarm = " (rm says that this ends the series, as it sees this checkout alone: " + strings.Join(onward, ", and ") + ")"
		}
		steps = append(steps, "`furrow rm "+strings.Join(minted, " ")+" --yes` deletes every occurrence your own "+
			"close minted, along with anything edited or noted on them and any change this checkout made to the "+
			"repeat rule before closing"+carrier+" — work sync cannot see, which is why it "+
			"leaves this step to you"+alarm)
	}
	steps = append(steps, sync)
	redo := make([]string, len(ds))
	for i, d := range ds {
		switch {
		case d.Ended && len(d.Carriers) == 0:
			redo[i] = fmt.Sprintf("upstream ended %s's series, so there is no task to redo the work on: a series that is to "+
				"go on is added again after the sync, by furrow add with --repeat", d.ID)
		case len(d.Carriers) == 0:
			redo[i] = fmt.Sprintf("upstream links no occurrence to %s that still repeats, so there is no task to redo the work on", d.ID)
		case len(d.Carriers) == 1:
			redo[i] = fmt.Sprintf("redo the work on %s, the open task that carries %s's series upstream", d.Carriers[0], d.ID)
		default:
			redo[i] = fmt.Sprintf("redo the work on %s, the open tasks that carry %s's series upstream", strings.Join(d.Carriers, ", "), d.ID)
		}
	}
	steps = append(steps, strings.Join(redo, ", and "))
	for i := range steps {
		steps[i] = fmt.Sprintf("(%d) %s", i+1, steps[i])
	}
	return intro + ". " + unit + "In this order: " + strings.Join(steps, "; ")
}

// noteSeriesGoingOn says, for each task this checkout holds closed and upstream
// closed too, that upstream's close minted an occurrence this checkout has not
// had, and that the series goes on in it. start is the pull that has just gone
// through, s.fork the commit its two ends shared (beginPull).
//
// It is what is left to say of a series this checkout ENDED (`furrow set <id>
// --lane done --clear-repeat` mints nothing) while upstream closed the task
// the usual way. A stop before the rebase, as the other direction has
// (endedUpstream), could never be got past: the occurrence is upstream's and
// published, and two closes in one second leave the same shard on both sides,
// so no step would change what the next sync finds. Merged in silence, the end
// is simply gone. Closes at different seconds do stop, on `closed`
// (closeDisputes), and the sync after those steps comes here, as does the one
// after a fork's: the line then repeats their last step.
//
// Two findings, told apart by the rule at the fork:
//   - the task repeated there: its series goes on.
//   - it did not, so upstream bound a rule to it and closed it: the series is
//     upstream's own, and nothing stops either side's sync. This checkout may
//     have closed the task since the fork, or have published its close in an
//     earlier sync, in which case the task is closed at the fork already and
//     upstream's stamp is no later (a merge keeps the first close). A later one
//     is upstream's own work, a task it reopened and closed again.
//     A third clone that had pulled the first close is told as well: no history
//     says whose close it was, so the line says only that the task is closed here.
//
// Best-effort, as mintedSince is: a read git cannot make says nothing.
func (s *syncRun) noteSeriesGoingOn(start gitrepo.PullStart) {
	if s.fork == "" {
		return
	}
	minted := mintedSince(s.ctx, s.r, s.spec, s.fork, start.Onto)
	added := slices.Concat(slices.Collect(maps.Values(minted))...)
	for _, id := range slices.Sorted(maps.Keys(minted)) {
		// Not at the fork, so nothing below holds of it. A pull that catches up
		// on a long series would ask git for each of its occurrences.
		if slices.Contains(added, id) {
			continue
		}
		mine, _ := taskAt(s.ctx, s.r, s.spec, start.Head, id)
		if mine == nil || mine.Closed == nil {
			continue
		}
		theirs, _ := taskAt(s.ctx, s.r, s.spec, start.Onto, id)
		was, _ := taskAt(s.ctx, s.r, s.spec, s.fork, id)
		if theirs == nil || theirs.Closed == nil || was == nil ||
			was.Closed != nil && was.Closed.Equal(*mine.Closed) && theirs.Closed.After(*was.Closed) {
			continue
		}
		var carriers []string
		for _, next := range lineageOf(minted, id) {
			if t, _ := taskAt(s.ctx, s.r, s.spec, start.Onto, next); t == nil || t.Repeat == "" || t.Closed != nil {
				continue
			}
			if held, _ := taskShardAt(s.ctx, s.r, s.spec, start.Head, next); held == nil {
				carriers = append(carriers, next)
			}
		}
		if len(carriers) == 0 {
			continue
		}
		found := "%s was closed in this checkout and upstream, and its series goes on: upstream's close minted %s, which " +
			"still repeats, and this checkout holds no occurrence of its own. If this checkout's close was to end the series"
		if was.Repeat == "" {
			found = "%s is closed in this checkout, and a series goes on that upstream began on it: upstream's close minted " +
				"%s, which still repeats. If that series is to end too"
		}
		s.a.note(found+" (--clear-repeat), end it there: `furrow set %s --clear-repeat` takes the rule off",
			id, strings.Join(carriers, ", "), carriers[len(carriers)-1])
	}
}
