// The pull's conflict resolver: a rebase that stopped on board files is
// finished where the two sides do not really disagree — machine-written shards
// merge at the field grain (core.MergeShard), a path the two branches' tips
// hold alike is taken as they hold it, and an attached file both sides added
// under one name is kept twice, or taken from the side that alone wrote over
// it (movedAsset) — and continued, commit by commit; anything
// else that conflicts — meta.json, a shard both sides changed in the same
// field, a file one side deleted and the other changed — leaves the rebase to
// the abort-and-report path. The merged bytes go down through fsstore's atomic
// write; a file taken whole from one side is checked out by git. Sync's rebase
// stops on every shard both sides changed, not only where their lines touch
// (keepGitOffShards): git merges no shard by itself there.

package app

import (
	"context"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// shardKindOf classifies a repo-relative path under the board dir (spec) as a
// mergeable shard — tasks/ and epics/ *.json, in the hot store or its
// archive/ — returning its kind. meta.json is deliberately not one: its
// schema_version is the flag-day gate, and two sides disagreeing about it is
// never a field to merge. Bodies have git's union driver.
func shardKindOf(spec, path string) (core.ShardKind, bool) {
	rel, ok := underSpec(spec, path)
	if !ok {
		return 0, false
	}
	rel = strings.TrimPrefix(rel, "archive/")
	dir, file, found := strings.Cut(rel, "/")
	if !found || !strings.HasSuffix(file, ".json") || strings.Contains(file, "/") {
		return 0, false
	}
	switch dir {
	case "tasks":
		return core.ShardTask, true
	case "epics":
		return core.ShardEpic, true
	}
	return 0, false
}

// shardGlobs names for git the files shardKindOf calls a shard: its two
// directories, on the board and in archive/.
func shardGlobs(spec string) []gitrepo.FileGlob {
	var globs []gitrepo.FileGlob
	for _, dir := range []string{"tasks", "epics", "archive/tasks", "archive/epics"} {
		globs = append(globs, gitrepo.FileGlob{Dir: specJoin(spec, dir), Name: "*.json"})
	}
	return globs
}

// keepGitOffShards is the rule that makes this sync's rebase stop on every
// shard both sides wrote, at each commit it replays, so that what merges one is
// resolveShardConflicts and never git. The rule is the rebase's own, for the
// caller to close after it: a git the operator runs in this clone, before the
// sync or after it, merges as it always did (gitrepo.NoLineMerge has how, and
// why the clone keeps none of it).
//
// By itself git stops only where the two sides' LINES touch. Every write
// changes the line of `updated`, which is why most commits did stop. One whose
// stamp the other side's equals has no such line, and neither has a commit
// that follows one the resolver settled: its `updated` is then the stamp the
// commit starts from. git merged those as text, which knows no field:
//
//   - a list written at both ends became one that neither clone had written,
//     at exit 0, where core.MergeShard stops: a list is one value.
//   - so did two checklists both clones had added to. The commit after it then
//     disputed that list, a value no remedy produces, and the steps sync
//     printed ended in the same stop for good.
//   - a close met a repeat rule set upstream without the conflict
//     core.MergeShard makes of the two (repeatCloseConflict): a done task that
//     carries a rule, at exit 0.
//
// A checkout met these with two commits or more that had not been pushed,
// which a board synced after every write has whenever it was offline, and the
// first with one commit written in the second upstream's write carries
// (t-z812). With the rule a shard is merged by core.MergeShard, or the rebase
// is aborted over it.
func (s *syncRun) keepGitOffShards() (*gitrepo.NoLineMerge, error) {
	return s.r.NoLineMerge(s.ctx, s.upstream, shardGlobs(s.spec)...)
}

// shardConflict is one conflicted path the resolver could not settle: a
// non-shard, a file one side deleted (Gone says which), or a shard with Fields
// both sides changed differently (the keys, sorted; empty for the first two).
// Upstream and Local hold what each side carries in those fields
// (core.ShardFieldValues; Local is the local branch's tip, the value this
// checkout shows), nil when unread. Outdated names the keys of the layout
// before this one that upstream's side of such a shard still carries
// (outdatedKeys), nil for none.
type shardConflict struct {
	Path            string
	Fields          []string
	Upstream, Local map[string]string
	Outdated        []string
	Gone            goneSide
}

// outdatedKeys names the keys a shard carries in the spelling of the layout
// before this one (core's V13Keys, the ones `furrow upgrade` converts), nil
// for a shard in this layout's shape or one that does not decode. Upstream
// holds such a shard when an older furrow wrote to it after this checkout
// pulled for its upgrade: a field of it both sides set has no command that
// writes it here (`active` is gone), so the way on is the upgrade again, on
// top of upstream (outdatedRemedy).
func outdatedKeys(kind core.ShardKind, data []byte) []string {
	switch kind {
	case core.ShardTask:
		if t, err := core.UnmarshalTask(data); err == nil {
			return t.V13Keys()
		}
	case core.ShardEpic:
		if e, err := core.UnmarshalEpic(data); err == nil {
			return e.V13Keys()
		}
	}
	return nil
}

// inV14Shape is outdatedKeys' question the other way round: whether a shard is
// one a furrow of this layout wrote (core's V14Shape), false for one that does
// not decode.
func inV14Shape(kind core.ShardKind, data []byte) bool {
	switch kind {
	case core.ShardTask:
		t, err := core.UnmarshalTask(data)
		return err == nil && t.V14Shape()
	case core.ShardEpic:
		e, err := core.UnmarshalEpic(data)
		return err == nil && e.V14Shape()
	}
	return false
}

// goneSide is the side of a stop that has no file at a path the other side
// changed.
type goneSide int

const (
	goneNeither  goneSide = iota
	goneUpstream          // upstream removed the file, and this checkout wrote it
	goneHere              // this checkout removed the file, and upstream wrote it
)

// settlement is a conflicted path taken whole as Rev has it (gitrepo.ResolveAs):
// its file when There, no file otherwise.
type settlement struct {
	Path, Rev string
	There     bool
}

// settledWhole says how a stop on path is settled without merging anything,
// from the blob each side has there ("" for none): st, the stop's own stages;
// tip, the local branch's tip (the pre-rebase head); onto, the upstream tip the
// rebase replays onto, with known false when that one could not be read.
//
// A rebase replays the local commits ONE AT A TIME, so the commit that first
// met the other side keeps meeting it however the branch went on: the one in
// which the operator followed the remedy — removed the task upstream removed,
// set the config key to upstream's value — is never reached, and the sync
// stopped at the same commit for good (t-h455; core.SettleFromTip is this rule
// at the grain of a shard's fields). Where the branch ENDS is what counts:
//
//   - the tip holds what the rebase has built so far (stage 2), or what
//     upstream holds: the two sides ask for the same file, or both for none,
//     and that is the result. Later commits that touch the path stop here
//     again and are settled the same way.
//   - the commit deletes a file upstream changed, and the tip has the file
//     again (an archive taken back by `furrow unarchive`): the deletion is
//     passed over, and the commit that brings the file back merges with
//     upstream's as two added files do.
func settledWhole(path, tipRev string, st gitrepo.Stages, tip, onto string, known bool) (settlement, bool) {
	switch {
	case tip == st.Ours:
		return settlement{path, "HEAD", st.Ours != ""}, true
	case known && tip == onto:
		return settlement{path, tipRev, tip != ""}, true
	case st.Theirs == "" && st.Ours != "" && tip != "":
		return settlement{path, "HEAD", true}, true
	}
	return settlement{}, false
}

// ancestorShard returns the shard the two sides of a stop diverged from, for a
// path the stop shows as ADDED on both: the replayed commit's parent has no
// file there, so git names no ancestor, and the two sides still have one — the
// shard as fork, the commit the two branches share, holds it, at p or in the
// other half of the board (archive/ for a path on the board, and the reverse).
// The steps wayOut prints end in such a stop: both sides archived the task, or
// this checkout took an archiving or a removal back.
//
// core.MergeShard's base for a shard with no ancestor is the empty shard, the
// right one for a shard both sides CREATED. For these it read a field upstream
// had cleared as one upstream never wrote, so this checkout's stale value went
// back in and out to everybody, and a field upstream alone had changed as a
// dispute with a value this checkout never set.
//
// nil when fork is "" or holds no such shard. A read that failed is an error,
// not that answer: it is the one that merges against the empty shard.
func ancestorShard(ctx context.Context, r *gitrepo.Repo, fork, spec, p string) ([]byte, error) {
	at, _, err := ancestorOf(ctx, r, fork, spec, p)
	if at == "" || err != nil {
		return nil, err
	}
	data := r.FileAt(ctx, fork, at)
	if len(data) == 0 {
		return nil, core.Internalf("", "git show %s:%s: the shard both sides diverged from could not be read", fork, at)
	}
	return data, nil
}

// ancestorOf is where fork holds the board file at p, there or in the other
// half of the board, and its blob; "" for both when fork is "" or has neither.
func ancestorOf(ctx context.Context, r *gitrepo.Repo, fork, spec, p string) (at, blob string, err error) {
	rel, board := underSpec(spec, p)
	if fork == "" || !board {
		return "", "", nil
	}
	twin, archived := strings.CutPrefix(rel, "archive/")
	if !archived {
		twin = "archive/" + rel
	}
	twin = specJoin(spec, twin)
	held, err := r.BlobsAt(ctx, fork, p, twin)
	if err != nil {
		return "", "", err
	}
	for _, at := range []string{p, twin} {
		if held[at] != "" {
			return at, held[at], nil
		}
	}
	return "", "", nil
}

// movedAsset settles a stop bothAddedAsset accepted where the two files are one
// that was moved, and only one side wrote over it: that side's file is taken.
// The steps wayOut prints for a task one side archived end here. Kept as two
// attached files, the version from before the write had a name of its own, and
// the body linked that one (t-x3tx). was is ancestorOf's blob for the path.
func movedAsset(path, was string, st gitrepo.Stages) (settlement, bool) {
	switch was {
	case "":
	case st.Theirs:
		return settlement{path, "HEAD", true}, true
	case st.Ours:
		return settlement{path, "REBASE_HEAD", true}, true
	}
	return settlement{}, false
}

// resolveShardConflicts drives a rebase that RebaseUpstream left stopped on
// conflicts to completion, one stop at a time: every conflicted path must be a
// board file this file's rules settle — a shard whose two sides merge cleanly,
// a path settledWhole decides, an attached file to keep twice or one that only
// one side wrote over (movedAsset) — or the whole
// attempt is given up (the caller aborts the rebase, restoring the pre-pull
// board — a merge is all-or-nothing per sync, never a half-resolved stop left
// for a human).
//
// stop is the error the rebase stopped with: when the FIRST stop turns out not
// to be a conflict (a hook refused the very first pick), it is what the caller
// gets back, unchanged — the honest report is git's own. rule is the one the
// rebase began under (keepGitOffShards), which each step on carries.
//
// Returns the paths it merged (sorted, deduplicated across stops) and, when it
// gave up, the paths it could not merge; err is a git failure that stopped the
// rebase for a reason other than a conflict (a hook refusing the commit), or
// the cancellation of ctx — either way the caller's cue to abort. On a nil err
// with no unresolved paths the rebase has finished and the working tree is the
// rebased board.
func (a *App) resolveShardConflicts(ctx context.Context, r *gitrepo.Repo, spec string, rule *gitrepo.NoLineMerge, stop error) (merged []string, unresolved []shardConflict, err error) {
	seen := map[string]bool{}
	var twice []keptTwice
	defer func() {
		if err != nil || len(unresolved) > 0 {
			return
		}
		for _, k := range twice {
			a.note("%s", k.disclosure())
		}
	}()
	// Every git probe here fails open under a cancelled ctx (RebaseInProgress
	// reads false, so the loop would end as if the rebase had finished), which
	// would make a half-rebased board look done; name the cancellation
	// instead, before each probe, so the caller aborts.
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	// The local branch's tip and the upstream one, as the rebase recorded them
	// when it began (ORIG_HEAD is the same tip until something else writes it).
	tipRev, ontoRev := "ORIG_HEAD", ""
	if ends, ok := r.MidwayRebaseEnds(ctx); ok {
		tipRev, ontoRev = ends.Tip, ends.Onto
	}
	// The commit the two branches share (ancestorOf), read at the first stop
	// that needs it.
	fork, forkRead := "", false
	forkOnce := func() string {
		if !forkRead && ontoRev != "" {
			fork = r.MergeBase(ctx, tipRev, ontoRev)
		}
		forkRead = true
		return fork
	}
	for first := true; r.RebaseInProgress(ctx); first = false {
		if ctx.Err() != nil {
			return merged, nil, ctx.Err()
		}
		paths := r.ConflictedPaths(ctx)
		if len(paths) == 0 {
			if first {
				return merged, nil, stop
			}
			// Stopped on a later pick, but not on a conflict (a `break`/`edit`
			// instruction, an interrupted continue): not ours to finish.
			return merged, nil, core.Internalf("", "the rebase stopped without conflicted paths")
		}
		// Read with their failures: "this side has no file here" settles a
		// path, and a read that failed must not pass for it.
		stages, rerr := r.Unmerged(ctx)
		if rerr != nil {
			return merged, nil, rerr
		}
		tips, rerr := r.BlobsAt(ctx, tipRev, paths...)
		if rerr != nil {
			return merged, nil, rerr
		}
		var ontos map[string]string
		if ontoRev != "" {
			if ontos, rerr = r.BlobsAt(ctx, ontoRev, paths...); rerr != nil {
				return merged, nil, rerr
			}
		}
		type resolution struct {
			path string
			data []byte
		}
		var resolved []resolution
		var whole []settlement
		var assets []string
		for _, p := range paths {
			st, staged := stages[p]
			if _, board := underSpec(spec, p); !board || !staged {
				unresolved = append(unresolved, shardConflict{Path: p})
				continue
			}
			kind, shard := shardKindOf(spec, p)
			if !shard || st.Ours == "" || st.Theirs == "" {
				switch w, ok := settledWhole(p, tipRev, st, tips[p], ontos[p], ontoRev != ""); {
				case ok:
					whole = append(whole, w)
				case bothAddedAsset(spec, p, st):
					_, was, aerr := ancestorOf(ctx, r, forkOnce(), spec, p)
					if aerr != nil {
						return merged, nil, aerr
					}
					if w, ok := movedAsset(p, was, st); ok {
						whole = append(whole, w)
					} else {
						assets = append(assets, p)
					}
				case st.Ours == "" && st.Theirs != "":
					unresolved = append(unresolved, shardConflict{Path: p, Gone: goneUpstream})
				case st.Theirs == "" && st.Ours != "":
					unresolved = append(unresolved, shardConflict{Path: p, Gone: goneHere})
				default:
					unresolved = append(unresolved, shardConflict{Path: p})
				}
				continue
			}
			base, ours, theirs := r.IndexStages(ctx, p)
			if len(ours) == 0 || len(theirs) == 0 { // unread (or emptied): nothing to merge field by field
				unresolved = append(unresolved, shardConflict{Path: p})
				continue
			}
			merge := core.MergeShard
			if len(base) == 0 {
				if base, rerr = ancestorShard(ctx, r, forkOnce(), spec, p); rerr != nil {
					return merged, nil, rerr
				}
				merge = core.MergeAddedShard
			}
			data, fields, merr := merge(kind, base, ours, theirs)
			local := theirs
			if merr == nil && len(fields) > 0 {
				// theirs is ONE replayed local commit, not the local branch:
				// when the branch's tip (the pre-rebase head) already
				// agrees with upstream on every disputed field — the operator
				// followed the remedy and set it to the other side's value —
				// the dispute is settled in its favour and the pick merges
				// (t-kge6: without this, the aligning commit was never reached
				// and the sync wedged for good).
				if tip := r.FileAt(ctx, tipRev, p); len(tip) > 0 {
					local = tip
					if settledTheirs, settled, serr := core.SettleFromTip(ours, theirs, tip, fields); serr == nil && settled {
						data, fields, merr = merge(kind, base, ours, settledTheirs)
					}
				}
			}
			if merr != nil || len(fields) > 0 {
				c := shardConflict{Path: p, Fields: fields}
				c.Upstream, _ = core.ShardFieldValues(ours, fields)
				c.Local, _ = core.ShardFieldValues(local, fields)
				c.Outdated = outdatedKeys(kind, ours)
				unresolved = append(unresolved, c)
				continue
			}
			resolved = append(resolved, resolution{p, data})
		}
		if len(unresolved) > 0 {
			return merged, unresolved, nil
		}
		var mergedNow []string
		for _, res := range resolved {
			if err := fsstore.WriteFileIn(r.Toplevel(), res.path, res.data); err != nil {
				return merged, nil, err
			}
			mergedNow = append(mergedNow, res.path)
			if !seen[res.path] {
				seen[res.path] = true
				merged = append(merged, res.path)
			}
		}
		if err := r.Stage(ctx, mergedNow...); err != nil {
			return merged, nil, err
		}
		for _, w := range whole {
			if err := r.ResolveAs(ctx, w.Rev, w.Path, w.There); err != nil {
				return merged, nil, err
			}
		}
		// After the paths above: a body one of them settled is the one the
		// second file's link goes into.
		for _, p := range assets {
			k, kerr := keepAssetTwice(ctx, r, p, stages[p])
			if kerr != nil {
				return merged, nil, kerr
			}
			if k != nil {
				twice = append(twice, *k)
			}
		}
		var step error
		if r.IndexHasChanges(ctx) {
			step = r.ContinueRebase(ctx, rule)
		} else {
			step = r.SkipRebase(ctx, rule) // the upstream already carried every change
		}
		if step != nil {
			// The next replayed commit conflicting is the loop's normal case;
			// a stop with nothing conflicted is a failure to go on.
			if !r.RebaseInProgress(ctx) || len(r.ConflictedPaths(ctx)) == 0 {
				return merged, nil, step
			}
		}
	}
	sort.Strings(merged)
	return merged, nil, nil
}

// conflictPaths lists the unresolved conflicts' paths, sorted — the
// sync-conflict envelope's `details.paths`.
func conflictPaths(cs []shardConflict) []string {
	paths := make([]string, 0, len(cs))
	for _, c := range cs {
		paths = append(paths, c.Path)
	}
	sort.Strings(paths)
	return paths
}

// conflictFields maps each unresolved shard to the fields both sides changed
// differently — the envelope's `details.fields`, present only when some shard
// was refused for that reason (a body or a deleted shard has no field to name).
func conflictFields(cs []shardConflict) map[string][]string {
	var out map[string][]string
	for _, c := range cs {
		if len(c.Fields) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[c.Path] = c.Fields
	}
	return out
}

// conflictValues is conflictFields' companion for the error line: per shard
// and field, the value upstream carries and the value this checkout carries.
// A shard whose sides were not read is absent.
func conflictValues(cs []shardConflict) map[string]map[string][2]string {
	var out map[string]map[string][2]string
	for _, c := range cs {
		if len(c.Fields) == 0 || c.Upstream == nil || c.Local == nil {
			continue
		}
		if out == nil {
			out = map[string]map[string][2]string{}
		}
		vs := make(map[string][2]string, len(c.Fields))
		for _, f := range c.Fields {
			vs[f] = bothValues(fieldValue(c.Upstream, f), fieldValue(c.Local, f))
		}
		out[c.Path] = vs
	}
	return out
}

// fieldValue is one side's value for the error line: the compact JSON, or
// "unset" for a key the side does not carry.
func fieldValue(side map[string]string, field string) string {
	if v, ok := side[field]; ok {
		return v
	}
	return "unset"
}

// bothValues cuts the two values of a field to a length a line can carry. The
// cut is made around the first place they differ: two checklists of a task
// open alike, and cut at their start they read as one and the same value.
func bothValues(upstream, local string) [2]string {
	const limit, lead = 60, 30
	u, l := []rune(upstream), []rune(local)
	if len(u) <= limit && len(l) <= limit {
		return [2]string{upstream, local}
	}
	from := 0
	for from < len(u) && from < len(l) && u[from] == l[from] {
		from++
	}
	from = max(0, from-lead)
	cut := func(v []rune) string {
		head, tail := "", ""
		if from > 0 {
			head = "…"
		}
		if v = v[from:]; len(v) > limit {
			v, tail = v[:limit], "…"
		}
		return head + string(v) + tail
	}
	return [2]string{cut(u), cut(l)}
}
