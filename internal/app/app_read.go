// Reads: Get/GetBatch/ShowBatch, the list evaluator (List/ListItems/Next) and
// the backlink scan. Read-only — nothing here calls Store.Save.

package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/query"
)

// Get returns a task and its body. NotFound when the id is unknown.
func (a *App) Get(id string) (*core.Task, string, error) {
	idx, err := a.load()
	if err != nil {
		return nil, "", err
	}
	id = idx.ResolveID(id)
	t, i := idx.Find(id)
	if i < 0 {
		return nil, "", a.notFoundTask(id)
	}
	body, err := a.Store.LoadBody(id)
	if err != nil {
		return nil, "", err
	}
	return t, body, nil
}

// ShowItem is one result of GetBatch: a task plus its body (empty when the
// batch was read without bodies) and the derived facts a reader needs to act on
// it without a second command.
//
// Deps / Actionable / BlockedBy mirror what the epic already had: EpicDetail
// resolves an epic's dep edges so `epic show` can print what it waits on
// "without a second read", and ListItem carries actionable/blocked_by on every
// `ls`, `next`, `--tree`, `brief` and `epic show` member row. A TASK read
// through `show` was the one entity left handing back bare ids — six drill runs
// and an independent refutation agent each stopped there and retyped
// a second read (t-3acv). The raw id set still rides in Task.Deps, exactly as it
// rides in Epic.Deps beside EpicDetail.Deps.
//
// Every field here is derived from the index the task was found in, so it costs
// map lookups, not IO — with three exceptions, each filled only by the callers
// that own the extra read: EpicRef and AnchorRef (the epic store), HandedOnTo
// (one body per candidate), and for an archived task the deps that are still on
// the board (GetBatchArchived).
type ShowItem struct {
	Task core.Task
	Body string
	// Deps are Task.Deps resolved to id+title+lane, in the task's own dep
	// order. A dangling id keeps its place with an empty Title/Lane, so a
	// broken edge is reported rather than dropped (lint's dep-missing owns
	// calling it a defect).
	Deps []TaskRef
	// Blocks is the reverse edge: the tasks that name this one in THEIR deps,
	// resolved the same way and in the index's canonical order. Each row's
	// own BlockedBy says what this task's close does to it. Always non-nil.
	Blocks []TaskRef
	// EpicRef resolves Task.Epic to id+title. Nil when the task is unfiled OR
	// when the caller had no epic store to resolve against — a renderer must
	// fall back to the bare Task.Epic id, never print a blank title.
	EpicRef *EpicRef
	// AnchorRef resolves Task.Follows to the epic it names and that epic's day,
	// under the same nil rule as EpicRef: absent pointer, or no epic store to
	// resolve against, and the renderer prints the bare id.
	AnchorRef *AnchorRef
	// Actionable and BlockedBy are factsFor's answer for this task: whether
	// `next` would hand it out, and which of its deps are not done yet.
	// BlockedBy is always non-nil ([] not null).
	Actionable bool
	BlockedBy  []string
	// HandedOnTo is the occurrence this task's close handed its series on to
	// (handedOnTo owns the derivation and its limits); nil when there is none.
	// Filled only by the two reads behind `show` (ShowBatch, GetBatchArchived)
	// and only when they carry bodies: the pointer is read off a body, and a
	// body-less read is the one that opens no body file.
	HandedOnTo *TaskRef
}

// GetBatch resolves a set of ids in one index load: the found tasks come back
// in input order (duplicates collapse to their first occurrence, misses too),
// and the ids that named no task come back in missing. A miss is data, not an
// error — partial success stays representable, the caller decides what a
// non-empty missing means. err is reserved for load/IO failures. withBody
// loads each found task's body; without it the body files are never touched.
func (a *App) GetBatch(ids []string, withBody bool) ([]ShowItem, []string, error) {
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	return a.getBatchFrom(idx, a.doneSet(idx), a.Store.LoadBody, ids, withBody)
}

// getBatchFrom resolves ids in input order (duplicates collapse to their first
// occurrence, misses collected), loading each found task's body via loadBody
// when withBody. It is the shared core of the hot GetBatch and the archive
// GetBatchArchived. The ids and their edges are looked up in idx alone: asking
// for an archived id must not hand back a live task. doneIDs is the read's done
// set (readDone), one for the batch.
func (a *App) getBatchFrom(idx *core.Index, doneIDs map[string]bool, loadBody func(string) (string, error), ids []string, withBody bool) ([]ShowItem, []string, error) {
	items, missing := []ShowItem{}, []string{}
	seen := map[string]bool{}
	now := a.Clock.Now()
	for _, id := range ids {
		id = idx.ResolveID(id)
		if seen[id] {
			continue
		}
		seen[id] = true
		t, i := idx.Find(id)
		if i < 0 {
			missing = append(missing, id)
			continue
		}
		body := ""
		if withBody {
			b, err := loadBody(id)
			if err != nil {
				return nil, nil, err
			}
			body = b
		}
		items = append(items, a.showItem(idx, t, body, doneIDs, now))
	}
	return items, missing, nil
}

// showItem builds one ShowItem with its derived facts resolved against idx. The
// single constructor for the type, so the batch reads and ShowBatch's per-ref
// path cannot drift on what "resolved" means. EpicRef is left nil here: the
// epic store is a separate read the caller owns.
func (a *App) showItem(idx *core.Index, t *core.Task, body string, doneIDs map[string]bool, now time.Time) ShowItem {
	deps := make([]TaskRef, 0, len(t.Deps))
	for _, depID := range t.Deps {
		deps = append(deps, resolveTaskRef(idx, depID, doneIDs))
	}
	actionable, blockedBy := a.factsFor(idx, t, doneIDs, now)
	return ShowItem{Task: *t, Body: body, Deps: deps, Blocks: blocksOf(idx, t.ID, doneIDs), Actionable: actionable, BlockedBy: blockedBy}
}

// ShowEntry is one result of ShowBatch: exactly one of Task / Epic is set. A
// sum type rather than a widened ShowItem, because an epic is not a task wearing
// a type (core.Epic) and the two views a reader wants are genuinely different —
// a task's lane/priority dashboard vs an epic's goal + member roll-up.
type ShowEntry struct {
	Task *ShowItem
	Epic *EpicDetail
}

// ShowBatch resolves refs across BOTH entities in input order — the resolution
// behind `furrow show <id>` taking an epic id (Show calls it with the one ref
// the command takes). MEMBERSHIP routes each ref, the same
// rule RefTargetsEpic states: a ref naming a real task is that task, else a ref
// the epic store resolves is that epic, else it is missing. Duplicates collapse
// to their first occurrence, as in GetBatch.
//
// A miss stays a MISS here rather than becoming the epic resolver's exit 2: a
// batch's partial failure is data, and a resolution error would throw away the
// entries that were found. Show is where one ref's miss becomes its error.
// withBody=false drops both entities' prose, so --no-body means one thing.
//
// Two things it must NOT do, both learned the hard way:
//   - Read the epic store per ref and treat ANY failure as "not an epic".
//     core.UnmarshalEpic reports a corrupt shard as a VALIDATION error, exactly
//     like an unresolvable ref, so that shape launders store corruption into
//     "this id names nothing" — `show` would report an epic that is on disk as
//     missing while `epic show`, `note`, `edit` and `lint` all report the
//     unreadable shard. The store is therefore read ONCE, up front, and a read
//     failure is returned: "not found" and "unreadable" are different answers.
//   - Dedupe by the REF. An epic takes several refs (id, unique prefix, unique
//     title substring), so `show <id> <prefix>` would render it twice and
//     inflate the "N of M ids not found" arithmetic. Dedup is by the RESOLVED
//     id; the ref-level set only keeps a repeated MISS from being listed twice.
func (a *App) ShowBatch(refs []string, withBody bool) ([]ShowEntry, []string, error) {
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	var (
		epics       []core.Epic
		epicsLoaded bool
		epicsErr    error
	)
	// The epic store is read AT MOST ONCE per batch, whichever branch needs it
	// first: a ref that named no task (the epic lookup) or a found task that is
	// filed (its epic's title). A batch of unfiled tasks never touches it. The
	// outcome is memoised INCLUDING the failure, so a corrupt store is not
	// re-read once per ref.
	loadEpicsOnce := func() ([]core.Epic, error) {
		if !epicsLoaded {
			epics, epicsErr = a.Store.LoadEpics()
			epicsLoaded = true
		}
		return epics, epicsErr
	}
	out, missing := []ShowEntry{}, []string{}
	doneIDs, now := a.doneSet(idx), a.Clock.Now()
	// One pool for the whole batch: it memoizes the candidate bodies it reads.
	series := &seriesPool{idx: idx, loadBody: a.Store.LoadBody, doneIDs: doneIDs}
	seenRef, seenID := map[string]bool{}, map[string]bool{}
	for _, ref := range refs {
		if seenRef[ref] {
			continue
		}
		seenRef[ref] = true
		if t, i := idx.Find(idx.ResolveID(ref)); i >= 0 {
			if seenID[t.ID] {
				continue
			}
			seenID[t.ID] = true
			body := ""
			if withBody {
				if body, err = a.Store.LoadBody(t.ID); err != nil {
					return nil, nil, err
				}
			}
			item := a.showItem(idx, t, body, doneIDs, now)
			if withBody {
				// The hot store alone, as the deps are: an occurrence archived
				// ahead of its predecessor is not named, because finding it would
				// cost every read of a closed task that never repeated a parse of
				// the whole archive.
				item.HandedOnTo = a.handedOnTo(t, series)
			}
			if t.Follows != "" {
				// Same best-effort rule as the epic title below.
				if es, eerr := loadEpicsOnce(); eerr == nil {
					item.AnchorRef = anchorRefFor(es, t.Follows, a.EpicLanes())
				}
			}
			if t.Epic != "" {
				// BEST EFFORT, and the asymmetry with the branch below is the
				// point: reading a TASK never touched epics/ before this, so an
				// unreadable epic store must not turn `show <task>` (furrow's most
				// used read) into an exit 2 — measured: it did, until this
				// swallow. The title is a legibility gain, not a fact the task
				// depends on; without it the line falls back to the bare id it
				// printed for nine schema versions. `epic ls`, `epic show` and
				// `lint` are where a corrupt shard is SUPPOSED to surface, and
				// the epic-ref branch below still returns the error, because
				// there the store IS the answer. Same contract as
				// ArchivedContains: no enrichment, never a different error.
				if es, eerr := loadEpicsOnce(); eerr == nil {
					item.EpicRef = epicRefFor(es, t.Epic, a.EpicLanes())
				}
			}
			out = append(out, ShowEntry{Task: &item})
			continue
		}
		if _, err := loadEpicsOnce(); err != nil {
			return nil, nil, err
		}
		id, rerr := a.resolveEpicIn(ref, epics)
		if rerr != nil {
			// The store READ succeeded above, so this can only be "no such epic"
			// (or an ambiguous ref, which for a batch read is equally a miss).
			missing = append(missing, ref)
			continue
		}
		if seenID[id] {
			continue
		}
		seenID[id] = true
		d, err := a.epicDetailIn(idx, epics, id, withBody)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, ShowEntry{Epic: d})
	}
	return out, missing, nil
}

// Show is the read behind `furrow show <id>`: ONE ref, resolved by ShowBatch's
// rule (a real task first, else the epic that store resolves), so the entry
// carries exactly one of Task / Epic.
//
// A miss is an error here, and it is the SAME error the entity's own reader
// returns, so the two entrances to an epic cannot disagree on a failure either:
// a ref that reads as an epic (an ambiguous title, an epic-shaped id naming
// nothing) gets `epic show`'s verdict — epic-ambiguous / epic-not-found, exit
// 2, candidates — and every other miss is not-found (exit 1), carrying the
// details.archived every id-keyed command's miss on a retired task carries
// (notFoundTask).
func (a *App) Show(ref string, withBody bool) (ShowEntry, error) {
	entries, missing, err := a.ShowBatch([]string{ref}, withBody)
	if err != nil {
		return ShowEntry{}, err
	}
	if len(missing) > 0 || len(entries) == 0 {
		ce, err := a.EpicRefMiss(ref)
		if err != nil {
			return ShowEntry{}, err
		}
		if ce != nil {
			return ShowEntry{}, ce
		}
		// notFoundTask's two cases in show's own words: the ref may have been
		// meant as an epic's title, so "task not found" would say too little.
		e := core.NotFound(ref)
		if arch, unread := a.ArchivedContains([]string{ref}); len(arch) > 0 {
			e.Msg = ref + " is archived" + archivedWay(unread, fmt.Sprintf(" — read it with `furrow show %s --archived`, or restore it with `furrow unarchive %s`", ref, ref))
			e.Details = map[string]any{"archived": arch}
		} else {
			e.Msg = fmt.Sprintf("%s names no task and no epic", ref)
		}
		return ShowEntry{}, e
	}
	return entries[0], nil
}

// BacklinksBatch is Backlinks for a set of ids in ONE board pass: a single
// load plus a single body scan, regardless of how many ids are requested — so
// `show <many ids> --backlinks` stays O(board), not O(ids × board). Each entry
// equals what Backlinks would return for that id: mentioners in canonical
// order, self-mentions excluded, each mentioner counted once. Every requested
// id present in the index maps to a (possibly empty, never nil) slice; unknown
// ids are simply absent from the map (the caller has already filtered to found
// tasks, so this never needs to raise NotFound).
func (a *App) BacklinksBatch(ids []string) (map[string][]core.Task, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	out := map[string][]core.Task{}
	want := map[string]bool{}
	for _, id := range ids {
		if idx.Has(id) {
			want[id] = true
			out[id] = []core.Task{}
		}
	}
	if len(want) == 0 {
		return out, nil
	}
	re := core.LinkPattern(a.Cfg.IDPrefix)
	bodyIDs, err := a.Store.ListBodyIDs()
	if err != nil {
		return nil, err
	}
	// mentions[mentionerID] = the requested targets that body links to (deduped
	// so a body linking the same target twice still counts its author once).
	mentions := map[string][]string{}
	for _, bid := range bodyIDs {
		body, err := a.Store.LoadBody(bid)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, target := range core.ExtractLinks(body, re) {
			if target == bid || !want[target] || seen[target] {
				continue // self-mention isn't a backlink; ignore unrequested/dup
			}
			seen[target] = true
			mentions[bid] = append(mentions[bid], target)
		}
	}
	// Walk tasks in canonical order so each target's mentioners come out ordered.
	for i := range idx.Tasks {
		for _, target := range mentions[idx.Tasks[i].ID] {
			out[target] = append(out[target], idx.Tasks[i])
		}
	}
	return out, nil
}

// QueryOpts filters List/Next/Revisit. Zero values mean "no filter". Label (an
// explicit tag filter) and ScopeRepo (the board scope) are separate on
// purpose: they AND together, so filtering by a tag never widens a scoped
// board. Repo (an explicit -r) and ScopeRepo both filter on the repos field;
// Drafts selects only repo-less tasks and bypasses the scope (a draft belongs
// to no repo, so no repo scope may hide it — see match).
type QueryOpts struct {
	Lane      string
	Label     string // explicit tag filter; ANDs with ScopeRepo
	ScopeRepo string // board-scope repo (a pointer's / central board's DefaultRepo)
	Repo      string // owner/repo filter on the repos field (already resolved)
	Drafts    bool   // only tasks with repos == []; ignores ScopeRepo/Repo
	// OpenOnly drops the closed tasks (a `closed` stamp; `-q is:closed`). It is
	// `ls`'s default, which the CLI sets unless the read names closed tasks
	// (--all, or NamesClosed). Every other read leaves it off.
	OpenOnly bool
	// Since/Until filter on the Updated timestamp (inclusive bounds); nil = no
	// bound. They live on QueryOpts rather than on one command's flags so any
	// read funnelling through match can gain a date window without a second
	// predicate.
	Since *time.Time
	Until *time.Time
	// Sort re-orders List's result by one of core.SortFields (empty = canonical
	// lane->priority->id order); Reverse flips the default "most first" direction.
	Sort    string
	Reverse bool
	// Archived reads from the sibling .furrow/archive/ store instead of the hot
	// index (the `ls --archived` browse of retired tasks). The same filters/sort
	// apply; only the source index changes.
	Archived bool
	// Epic is an explicit -e filter, ALREADY resolved to an epic id; "" = none.
	// It is STRICT: unlike Next's implicit active-epic scope it has no carve-out
	// for unfiled tasks, because naming an epic means you want that epic.
	Epic string
	// AllEpics is the `--all-epics` escape hatch: ignore Next's active-epic scope
	// and read the whole board. Stepping outside the epic is allowed — it just has
	// to leave a trace in the shell history, which is what makes the scope a
	// mechanism rather than a convention. Only Next reads it (the scope itself is
	// computed inside Next — see nextScopeIn).
	AllEpics bool
	// Blocked keeps only tasks with an unsatisfied dep (a non-empty
	// blocked_by), ANDing with the lane/label/repo scope: brief's blocked
	// section reads through it. On the command line the same filter is -q
	// is:blocked. List (hence Tree) honours it; Next/Revisit ignore it.
	Blocked bool
	// Lanes is a one-shot override of the configured [next].lanes for `furrow next`
	// (the --lanes flag): when non-empty, next tests lane membership against THESE
	// lanes instead of the config's, leaving config untouched (non-destructive).
	// nil/empty = use the configured next-lanes. Only Next reads it.
	Lanes []string
	// AllMatches has Search list every match in each hit (SearchHit.Matches),
	// not only the first. Only Search reads it.
	AllMatches bool
	// Query is the raw `-q` typed-query string (empty = no query filter). It is
	// parsed (internal/query) and compiled ONCE against the loaded index
	// (queryPred, the shared match layer) into a per-task predicate that ANDs
	// with every other filter here, so a query never widens a scoped board.
	// Every filtering read honors it — List (hence Tree), Next, Revisit, Stats,
	// Search; Brief deliberately does not (a fixed session-orient read).
	Query string
	Limit int
	// ByAssignee makes the repo filters (ScopeRepo, Repo) ask which checkout
	// WORKS a task instead of where it belongs: a task that names an assignee
	// repo passes only that repo's filter, whatever its repos say, and a task
	// that names none passes as ever (any of its repos). Next sets it, and
	// brief for the bands that mirror next; no front-end does. Every other
	// read keeps asking about repos — `ls -r` is "what belongs to this repo".
	ByAssignee bool
}

// match reports whether t passes the query's filters (Limit excluded — that is
// the iteration's job). In Drafts mode only repo-less tasks pass and the board
// scope is bypassed; Lane and Label still apply. Note a repo-scoped read
// (ScopeRepo or Repo set) hides drafts — the CLI's hidden-drafts hint exists
// for exactly that — bar, under ByAssignee, a draft the read's repo works.
func (o QueryOpts) match(t *core.Task) bool {
	if o.OpenOnly && t.Closed != nil {
		return false
	}
	if !matchAnyLane(o.Lane, t.Lane) {
		return false
	}
	if !matchAnyLabel(o.Label, t.Labels) {
		return false
	}
	// The date window is a field filter like Lane/Label, so it applies even in
	// Drafts mode (before the draft short-circuit below).
	if o.Since != nil && t.Updated.Before(*o.Since) {
		return false
	}
	if o.Until != nil && t.Updated.After(*o.Until) {
		return false
	}
	// The explicit -e filter is strict membership (a task's epic is 0..1, so this
	// is equality, not set containment). It applies before the draft short-circuit:
	// a draft can be filed in an epic, and Epic beside Drafts means both.
	if o.Epic != "" && t.Epic != o.Epic {
		return false
	}
	if o.Drafts {
		return len(t.Repos) == 0
	}
	if o.ScopeRepo != "" && !o.inRepo(t, o.ScopeRepo) {
		return false
	}
	if o.Repo != "" && !o.inRepo(t, o.Repo) {
		return false
	}
	return true
}

// inRepo is the repo filters' one test. Under ByAssignee the assignee repo
// REPLACES repos for a task that names one — the task is handed to that
// checkout and leaves the next of the repos it belongs to, so two checkouts
// never pick up the same task.
func (o QueryOpts) inRepo(t *core.Task, repo string) bool {
	if o.ByAssignee && t.AssigneeRepo != "" {
		return strings.EqualFold(t.AssigneeRepo, repo)
	}
	return core.HasRepo(t.Repos, repo)
}

// here is the one repo the read is scoped to (an explicit -r, else the board
// scope), or "" for a read of the whole board.
func (o QueryOpts) here() string {
	if o.Repo != "" {
		return o.Repo
	}
	return o.ScopeRepo
}

// HidesByRepo reports whether the repo this read is scoped to keeps t out: a
// task of other repos, or a draft, which belongs to none.
func (o QueryOpts) HidesByRepo(t *core.Task) bool {
	return o.here() != "" && !core.HasRepo(t.Repos, o.here())
}

// AssignedHere reports whether the repo this read is scoped to is t's
// assignee repo — the task was handed to this checkout by name. Such a task
// is in this checkout's next whatever epic it is filed under: the hand-off is
// the instruction, and the epic may be another repo's, which is never this
// repo's focus. Without this a task handed to a repo whose focus is elsewhere
// would be in nobody's next — its own repos lose it (inRepo).
func (o QueryOpts) AssignedHere(t *core.Task) bool {
	here := o.here()
	return here != "" && strings.EqualFold(t.AssigneeRepo, here)
}

// delegatedHere narrows AssignedHere to the tasks that belong to another repo
// (core.Task.Delegated) — brief's delegated band, the work this checkout's
// own `ls` does not list.
func (o QueryOpts) delegatedHere(t *core.Task) bool {
	return o.AssignedHere(t) && t.Delegated()
}

// matchRevisit is match with the draft carve-out `revisit` needs: an open
// draft (repos == []) passes the board scope and any repo filter, so drafts
// surface (with the no-repo signal) regardless of scope. The explicit filters
// (Lane/Label) still apply — asking for one tag must not return unrelated
// drafts. A draft parked in a watched lane ([revisit].watch_lanes) passes the
// same way, carrying its wait signals rather than no-repo: a task with no repo
// is in no scope, so a scoped read is the only place it can come back at all.
func (o QueryOpts) matchRevisit(t *core.Task) bool {
	if len(t.Repos) > 0 {
		return o.match(t)
	}
	d := o
	d.ScopeRepo, d.Repo = "", ""
	return d.match(t)
}

// NamesClosed reports whether the read o describes names closed tasks, so that
// `ls`'s open-only default must not hide them: the archive (every archived
// task is closed), the done lane in --lane, a -q term on the closed state —
// is:closed, is:open, closed:, has:closed, no:closed, or lane: with the done
// lane, negated or not — or a -q id: term, which names its tasks whatever
// their state (a negated one names the rest of the board, so it does not
// count). A task is closed exactly while it sits in the done lane, so a read
// that names that lane and got no closed row would always be empty (t-vzd3).
// A query that does not parse names nothing here: the read reports it.
func (a *App) NamesClosed(o QueryOpts) bool {
	if o.Archived {
		return true
	}
	done := a.Cfg.DoneLane
	if namesLane(o.Lane, done) {
		return true
	}
	q, err := query.Parse(o.Query)
	if err != nil {
		return false
	}
	for _, term := range q {
		switch term.Kind {
		case query.State:
			if term.Field == "open" || term.Field == "closed" {
				return true
			}
		case query.Presence:
			if term.Field == "closed" {
				return true
			}
		case query.Qualifier:
			if term.Field == "closed" || (term.Field == "id" && !term.Not) {
				return true
			}
			if term.Field == "lane" && slices.ContainsFunc(term.Values, func(v query.Value) bool { return v.Text == done }) {
				return true
			}
		}
	}
	return false
}

// List returns tasks after applying the filters, in canonical
// lane->priority->id order unless o.Sort re-orders them. A --lane filter naming an
// unknown lane, or an unknown --sort field, fails fast (rather than silently
// returning [] / ignoring the flag) — `ls` is the only read carrying these, so
// this is its guard. With a sort, Limit applies AFTER ordering (the top N of the
// sorted set), so it collects all matches first; without a sort the result is
// identical to the old canonical-order-first-N.
func (a *App) List(o QueryOpts) ([]core.Task, error) {
	tasks, _, err := a.listMatched(o)
	return tasks, err
}

// listMatched is List's engine, returning the matched+sorted+limited tasks AND
// the loaded index — so ListItems (and Tree) can enrich the exact same result
// set without a second load.
func (a *App) listMatched(o QueryOpts) ([]core.Task, *core.Index, error) {
	if err := a.validateLaneFilter(o.Lane); err != nil {
		return nil, nil, err
	}
	if err := validateSortField(o.Sort); err != nil {
		return nil, nil, err
	}
	idx, err := a.listIndex(o)
	if err != nil {
		return nil, nil, err
	}
	tasks, err := a.matchIn(idx, o)
	return tasks, idx, err
}

// matchIn applies o to an already-loaded index: filter, -q, sort, limit. The
// Blocked derived-state filter applies here, BEFORE the limit, so `-n` caps
// the filtered set (not the pre-filter one); computing doneIDs is skipped
// unless it is set. Callers holding a snapshot
// (EpicShow's member list) match against it here rather than loading again.
func (a *App) matchIn(idx *core.Index, o QueryOpts) ([]core.Task, error) {
	var doneIDs map[string]bool
	if o.Blocked {
		doneIDs = a.readDone(idx, o.Archived)
	}
	// Compile -q once (against the loaded index) into a per-task predicate; a
	// parse/validation fault fails the whole read with exit 2 before any output.
	// An archived read filters the archive index, so body-matching terms must
	// resolve bodies in the archive store too — the loader rides along.
	loadBody, loadBodies := a.Store.LoadBody, a.Store.LoadBodies
	if o.Archived && o.Query != "" {
		arc, err := a.archiveStore()
		if err != nil {
			return nil, err
		}
		loadBody, loadBodies = arc.LoadBody, arc.LoadBodies
	}
	var qc *queryCompiler
	if o.Query != "" {
		var err error
		if qc, err = a.bindQuery(o.Query, idx, queryRead{staleDays: a.Cfg.RevisitStaleDays, loadBody: loadBody, archived: o.Archived}); err != nil {
			return nil, err
		}
	}
	// The rows the query is asked about. Nothing below stops the walk early
	// (the limit applies after the sort), so the bodies the query will read
	// are read ahead, together.
	var cands []*core.Task
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !o.match(t) {
			continue
		}
		if o.Blocked && len(blockedDeps(t, doneIDs)) == 0 {
			continue
		}
		cands = append(cands, t)
	}
	if qc != nil {
		if err := qc.readAhead(cands, loadBodies); err != nil {
			return nil, err
		}
	}
	var out []core.Task
	for _, t := range cands {
		if qc != nil {
			ok, err := qc.match(t)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		out = append(out, *t)
	}
	if o.Sort != "" {
		core.SortTasks(out, o.Sort, o.Reverse)
	}
	if o.Limit > 0 && len(out) > o.Limit {
		out = out[:o.Limit]
	}
	return out, nil
}

// ListItem is a task plus the derived facts `ls` exposes on every row — the same
// two the tree carries — so the flat list answers "what can I pick up / what's in
// the way" without a separate `--tree`.
type ListItem struct {
	Task       core.Task
	Actionable bool
	BlockedBy  []string
}

// ListItems is List enriched with per-row derived facts (actionable /
// blocked_by), for the flat `ls` human table (the glyph) and its --json. It
// reuses listMatched's single load and computes each fact through the SAME
// helper the tree uses (factsFor), so flat and tree never disagree.
//
// The v5 `container`/`stuck` columns are gone with the type: an epic is no longer a
// row in this list at all. Epic-level state lives on the epic, where `epic ls`
// and `ls --tree`'s groups report it.
func (a *App) ListItems(o QueryOpts) ([]ListItem, error) {
	tasks, idx, err := a.listMatched(o)
	if err != nil {
		return nil, err
	}
	return a.listItemsIn(idx, tasks, a.readDone(idx, o.Archived), a.Clock.Now()), nil
}

// listItemsIn enriches tasks with the derived facts against the snapshot they
// were matched in.
func (a *App) listItemsIn(idx *core.Index, tasks []core.Task, doneIDs map[string]bool, now time.Time) []ListItem {
	items := make([]ListItem, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		actionable, blockedBy := a.factsFor(idx, t, doneIDs, now)
		items = append(items, ListItem{Task: *t, Actionable: actionable, BlockedBy: blockedBy})
	}
	return items
}

// doneSet returns the ids in the done lane — the shared input to every readiness
// predicate (actionable, blocked_by, stuck).
func (a *App) doneSet(idx *core.Index) map[string]bool {
	done := make(map[string]bool)
	for i := range idx.Tasks {
		if idx.Tasks[i].Lane == a.Cfg.DoneLane {
			done[idx.Tasks[i].ID] = true
		}
	}
	return done
}

// validateSortField rejects an unknown --sort key with the valid fields in
// Candidates (symmetric with the unknown-lane guard) — a typo must not silently
// fall back to canonical order. Empty = no sort, always valid.
func validateSortField(field string) error {
	if field == "" || core.IsSortField(field) {
		return nil
	}
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindValidation,
		Msg:        fmt.Sprintf("unknown sort field %q (valid: %s)", field, strings.Join(core.SortFields, ", ")),
		Candidates: append([]string(nil), core.SortFields...),
	}
}

// Next returns the actionable tasks in canonical order — the work that is ready
// to pick up: lane in the configured next-lanes ([next].lanes, default
// ready+in-progress), every dependency already done AND no start date still
// ahead (heldByStart). The query's filters
// restrict the result with the same semantics as List.
//
// On a board that has declared at least one epic, the result is ALSO scoped to
// the active epic(s) for the read's repo scope, plus the unfiled pile (see
// nextScopeIn) — the mechanism that keeps a session on the declared focus. The
// active epics' tasks come first (they ARE the focus), then the tasks ASSIGNED
// to the read's repo (QueryOpts.AssignedHere — they pass the scope, since the
// hand-off names this checkout whatever epic they are filed under, and they
// come after the focus so a hand-off never outranks the plan), then the unfiled
// rescue — canonical order within each band. An engaged scope with nothing
// active matches nothing BUT the assigned band: "no epic open" must not
// silently degrade into "show me the unfiled pile". An explicit -e (o.Epic) or
// --all-epics bypasses the scope, the bands included.
//
// The repo scope asks which checkout WORKS a task (QueryOpts.ByAssignee): a
// task with an assignee repo is in that repo's next alone.
func (a *App) Next(o QueryOpts) ([]core.Task, error) {
	tasks, _, err := a.NextAndHeld(o)
	return tasks, err
}

// NextAndHeld is Next with the number of tasks it leaves out for their start
// date alone. They pass every other test of the same walk, the filters and the
// epic scope included, so each one counted is a task the read lists once its day
// comes. The limit caps the tasks and not the count.
func (a *App) NextAndHeld(o QueryOpts) (tasks []core.Task, held int, err error) {
	idx, err := a.load()
	if err != nil {
		return nil, 0, err
	}
	scope, err := a.nextScopeOn(idx, o)
	if err != nil {
		return nil, 0, err
	}
	o.ByAssignee = true
	return a.nextIn(idx, scope, o)
}

// NextWorkedElsewhere counts the tasks a Next read with o leaves out for one
// reason alone: they belong to the read's repo, and another repo works them.
// It is Next's own walk with the repo filters asking where a task belongs —
// every other filter, the lanes, the deps and the epic scope ride along — so
// the count is exactly what the assignee rule took out of this read. 0 for a
// read of the whole board, which that rule does not narrow.
func (a *App) NextWorkedElsewhere(o QueryOpts) (int, error) {
	if o.here() == "" {
		return 0, nil
	}
	idx, err := a.load()
	if err != nil {
		return 0, err
	}
	scope, err := a.nextScopeOn(idx, o)
	if err != nil {
		return 0, err
	}
	return a.workedElsewhereIn(idx, scope, o)
}

// workedElsewhereIn is NextWorkedElsewhere over a snapshot the caller holds.
func (a *App) workedElsewhereIn(idx *core.Index, scope EpicScope, o QueryOpts) (int, error) {
	if o.here() == "" {
		return 0, nil
	}
	o.ByAssignee, o.Limit = false, 0
	byRepos, _, err := a.nextIn(idx, scope, o)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range byRepos {
		if t := &byRepos[i]; t.AssigneeRepo != "" && !o.AssignedHere(t) {
			n++
		}
	}
	return n, nil
}

// RepoHidden is what the repo scope keeps out of a read of one epic: its drafts,
// and its tasks of other repos.
type RepoHidden struct{ Drafts, Outside int }

// NextHiddenByRepo counts the members of the epic a Next read names (-e) that
// the read's repo scope keeps out, as `ls -e` counts them: every open one the
// read's other filters let through, actionable or not. The caller asked for an
// epic, and an epic of other repos answered with nothing at all. A task assigned
// to the read's repo is in the read, wherever it belongs. Without -e the repo is
// what next is about, and nothing is counted.
func (a *App) NextHiddenByRepo(o QueryOpts) (RepoHidden, error) {
	if o.Epic == "" || o.here() == "" {
		return RepoHidden{}, nil
	}
	idx, err := a.load()
	if err != nil {
		return RepoHidden{}, err
	}
	return a.hiddenByRepoIn(idx, o)
}

// hiddenByRepoIn is NextHiddenByRepo over a snapshot the caller holds.
func (a *App) hiddenByRepoIn(idx *core.Index, o QueryOpts) (h RepoHidden, err error) {
	if o.Epic == "" || o.here() == "" {
		return h, nil
	}
	w := o
	w.Repo, w.ScopeRepo, w.ByAssignee, w.Limit, w.OpenOnly = "", "", false, 0, true
	w.Lane = strings.Join(o.Lanes, ",")
	members, err := a.matchIn(idx, w)
	if err != nil {
		return h, err
	}
	for i := range members {
		switch t := &members[i]; {
		case !o.HidesByRepo(t) || o.AssignedHere(t):
		case len(t.Repos) == 0:
			h.Drafts++
		default:
			h.Outside++
		}
	}
	return h, nil
}

// LaneCount is one lane and the number of tasks a read counted in it.
type LaneCount struct {
	Lane string
	N    int
}

// ReadNextLanes is the lanes of [next].lanes `next` can hand a task out of: the
// ones that are not terminal. A board may list a terminal lane there, and lint
// lets it (a task in it is parked, whatever that key says).
func (a *App) ReadNextLanes() []string {
	return slices.DeleteFunc(slices.Clone(a.Cfg.NextLanes), a.Cfg.IsTerminal)
}

// QueueLane is the lane a printed `furrow move <id> <lane>` names to make a
// task actionable, "" when no lane does (ReadNextLanes is empty). It is ONE lane
// so the command can be typed as printed:
// `ready` wherever next reads it — the queue of a default board, whatever order
// [next].lanes lists it in (the worked example's is "in-progress, ready", and
// "move it to in-progress" is not the advice) — and a board that named its lanes
// otherwise gets the first one next reads.
func (a *App) QueueLane() string {
	const queue = "ready"
	lanes := a.ReadNextLanes()
	switch {
	case slices.Contains(lanes, queue):
		return queue
	case len(lanes) == 0:
		return ""
	}
	return lanes[0]
}

// NextOutsideLanes counts, lane by lane, the tasks a Next read with o leaves
// out for their lane alone: open, every dep done, no start date ahead, inside
// the read's repo, label, query and epic scope, and sitting in a lane that is
// neither one of [next].lanes nor terminal (the default board's inbox and
// backlog). It is
// Next's own walk over those lanes, so each task counted is one that
// `furrow move <id> <QueueLane>` puts in the read — a task waiting on a dep
// is not counted, since moving it would only raise ready-blocked. Lanes come
// in board order, empty ones left out. Nothing is counted for a read that
// named its own lanes (--lanes): what it leaves out, the caller chose.
//
// startAhead is how many tasks `next --lanes <those lanes>` lists and this does
// not count: their start is still ahead, their own lane does not read it, and
// the queue lane does (heldByStartOnceQueued).
func (a *App) NextOutsideLanes(o QueryOpts) (lanes []LaneCount, startAhead int, err error) {
	if len(o.Lanes) > 0 {
		return nil, 0, nil
	}
	idx, err := a.load()
	if err != nil {
		return nil, 0, err
	}
	scope, err := a.nextScopeOn(idx, o)
	if err != nil {
		return nil, 0, err
	}
	return a.nextOutsideLanesIn(idx, scope, o)
}

// nextOutsideLanesIn is NextOutsideLanes over a snapshot the caller holds, for
// a read that did not name its lanes.
func (a *App) nextOutsideLanesIn(idx *core.Index, scope EpicScope, o QueryOpts) (lanes []LaneCount, startAhead int, err error) {
	var outside []string
	for _, l := range a.Cfg.Lanes {
		if !a.Cfg.IsNextLane(l) && !a.Cfg.IsTerminal(l) {
			outside = append(outside, l)
		}
	}
	if len(outside) == 0 {
		return nil, 0, nil
	}
	o.Lanes, o.Limit, o.ByAssignee = outside, 0, true
	tasks, _, err := a.nextIn(idx, scope, o)
	if err != nil {
		return nil, 0, err
	}
	n, now := map[string]int{}, a.Clock.Now()
	for i := range tasks {
		if a.heldByStartOnceQueued(&tasks[i], now) {
			startAhead++
			continue
		}
		n[tasks[i].Lane]++
	}
	for _, l := range outside {
		if n[l] > 0 {
			lanes = append(lanes, LaneCount{Lane: l, N: n[l]})
		}
	}
	return lanes, startAhead, nil
}

// FocusHidden is what the active-epic scope keeps out of a `next` read, by where
// the task is filed: under an epic that is not the read's focus, or under none.
type FocusHidden struct{ Other, Unfiled int }

// NextHiddenByFocus counts the actionable tasks the active-epic scope keeps out
// of a Next read with o: the same read with the scope lifted (--all-epics) minus
// the scoped one, neither capped, so -n cannot skew the difference. Every other
// filter (-r, -l, -q, --lanes) rides along, so the count is exactly what
// `furrow next --all-epics` would add.
func (a *App) NextHiddenByFocus(o QueryOpts) (FocusHidden, error) {
	idx, err := a.load()
	if err != nil {
		return FocusHidden{}, err
	}
	scope, err := a.nextScopeOn(idx, o)
	if err != nil {
		return FocusHidden{}, err
	}
	return a.hiddenByFocusIn(idx, scope, o)
}

// hiddenByFocusIn is NextHiddenByFocus over a snapshot the caller holds.
func (a *App) hiddenByFocusIn(idx *core.Index, scope EpicScope, o QueryOpts) (h FocusHidden, err error) {
	if !scope.Engaged {
		return h, nil
	}
	o.Limit, o.ByAssignee = 0, true
	in, _, err := a.nextIn(idx, scope, o)
	if err != nil {
		return h, err
	}
	all, _, err := a.nextIn(idx, EpicScope{}, o)
	if err != nil {
		return h, err
	}
	shown := make(map[string]bool, len(in))
	for i := range in {
		shown[in[i].ID] = true
	}
	for i := range all {
		switch {
		case shown[all[i].ID]:
		case all[i].Epic == "":
			h.Unfiled++
		default:
			h.Other++
		}
	}
	return h, nil
}

// nextIn is NextAndHeld over a snapshot the caller already holds (brief's one
// load).
// The caller sets o.ByAssignee: every read that asks what next lists does, and
// workedElsewhereIn reads the same walk without it.
func (a *App) nextIn(idx *core.Index, scope EpicScope, o QueryOpts) (tasks []core.Task, held int, err error) {
	doneIDs, now := a.doneSet(idx), a.Clock.Now()
	// inNextLane is normally the configured [next].lanes membership; --lanes
	// (o.Lanes) overrides it for this call ONLY — a non-destructive, in-memory
	// swap that never rewrites config. The rest of the predicate (App.readiness) is
	// unchanged and shared, so `--lanes` widens WHICH lanes count as "now", not
	// what "ready" means.
	inNextLane := a.Cfg.IsNextLane
	if len(o.Lanes) > 0 {
		// A --lanes token is an explicit CLI arg, so an unknown one fails fast with
		// the configured lanes in candidates (symmetric with `ls --lane`) rather than
		// silently matching nothing.
		override := make(map[string]bool, len(o.Lanes))
		for _, l := range o.Lanes {
			if !a.Cfg.IsLane(l) {
				return nil, 0, a.unknownLaneErr("", l)
			}
			override[l] = true
		}
		inNextLane = func(lane string) bool { return override[lane] }
	}
	// Compile -q once; it ANDs with readiness like every other filter. It is
	// evaluated LAST (after the cheap ready test) so a body-reading query never
	// loads a body for a task that was not ready anyway.
	qpred, err := a.queryPred(o.Query, idx, queryRead{staleDays: a.Cfg.RevisitStaleDays})
	if err != nil {
		return nil, 0, err
	}
	// With the scope engaged, focus (active-epic members), assigned
	// (pass-through) and rescue (unfiled) collect separately so the bands stack
	// in that order regardless of canonical interleaving; the limit therefore
	// applies AFTER the partition, so `-n1` hands you the focus, never whatever
	// assigned or unfiled task sorts first.
	var out, assigned, rescue []core.Task
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !o.match(t) {
			continue
		}
		handed := o.AssignedHere(t)
		if !handed && !scope.admits(t.Epic) {
			continue
		}
		ready, waits := a.readiness(idx, t, inNextLane, doneIDs, now)
		// Past the limit only the count reads on, so -n1 still loads no body for
		// a row it would drop.
		full := !scope.Engaged && o.Limit > 0 && len(out) >= o.Limit
		if !waits && (!ready || full) {
			continue
		}
		if qpred != nil {
			ok, err := qpred(t)
			if err != nil {
				return nil, 0, err
			}
			if !ok {
				continue
			}
		}
		switch {
		case waits:
			held++
			continue
		case scope.Engaged && handed && !scope.Active[t.Epic]:
			// Filed under this repo's own focus, an assigned task is the plan's
			// and stays in the focus band.
			assigned = append(assigned, *t)
			continue
		case scope.Engaged && t.Epic == "":
			rescue = append(rescue, *t)
			continue
		}
		out = append(out, *t)
	}
	out = slices.Concat(out, assigned, rescue)
	if o.Limit > 0 && len(out) > o.Limit {
		out = out[:o.Limit]
	}
	return out, held, nil
}
