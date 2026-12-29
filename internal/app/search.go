package app

import (
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// snippetRadius is the runes of body context a search keeps on each side of a
// match. Every other field is returned whole; a body gets a windowed excerpt.
const snippetRadius = 60

// SearchHit is one task matched by Search: the task, which field carried the
// match (core.FindText's title|checklist|refs|body), and a one-line snippet of
// the matched text in context. Matches is every match (core.FindAllText) when
// the search ran with AllMatches, nil otherwise.
type SearchHit struct {
	Task         core.Task
	MatchedField string
	Snippet      string
	Matches      []core.Match
}

// Search returns the tasks whose text holds term, in canonical order, after
// applying the query's scope filters — the same --lane/-l/-r/-n semantics as List.
// term is a case-insensitive substring, or with regex an RE2 pattern
// (core.RegexNeedle). The fields are walked by core.FindText — the walk `-q`
// free text shares — so a title, checklist-item or ref hit reports that field
// with the matched text whole (whitespace collapsed to one line) and, unless
// o.AllMatches, never reads the body; a body hit reports a windowed excerpt.
// The body scan is O(board) with no index — the same "an index is YAGNI"
// stance as Backlinks. term is required: an empty/blank term is a validation
// error, not a match-everything. A --lane naming an unknown lane fails fast
// (validateLaneFilter, symmetric with List). A zero-match result is healthy
// (exit 0), never a miss. It is one read of a SearchRun; a command that reads
// more than once for one term opens the run itself (NewSearchRun).
func (a *App) Search(o QueryOpts, term string, regex bool) ([]SearchHit, error) {
	r, err := a.NewSearchRun(term, regex)
	if err != nil {
		return nil, err
	}
	return r.Tasks(o)
}

// SearchRun answers one command's searches for one term from one snapshot of
// the board: each store's index is loaded once and each body is read once,
// however many reads the command makes. `furrow search` makes up to six — its
// own hits, then the counts its notes print — and each used to load the index
// and read the bodies again, which made the search five times slower (t-rc81).
// Each read still applies its own filters, order, -n cap and errors as a read
// on its own does; only the loads are shared, so no read can see a board
// another read of the same command did not.
//
// A run is safe for concurrent use; the App under it is not, because
// App.load keeps the first board it reads (preWrite). A run calls App.load
// only inside its once per store, -q terms included, so while a read of the
// run may be running on another goroutine, a command asks the run, never the
// App (DidYouMeanRepo). A run keeps what it read until it is dropped, so it
// lives for one command, and it never sees a write made after its first
// read of a store.
type SearchRun struct {
	snapshot
	needle core.Needle
}

// snapshot is the board as one command's run reads it (a SearchRun, a
// ReadRun): each store's index, the epics and each body are loaded by the
// first read that needs them, once.
type snapshot struct {
	a     *App
	hot   taskSource
	arc   taskSource
	epics epicSource
}

// NewSearchRun checks term and returns the run that searches for it; nothing
// is loaded until a read needs it. term is a case-insensitive substring, or
// with regex an RE2 pattern; a blank term, or a pattern that matches the
// empty string, is a validation error.
func (a *App) NewSearchRun(term string, regex bool) (*SearchRun, error) {
	needle, err := searchNeedle(term, regex)
	if err != nil {
		return nil, err
	}
	return &SearchRun{snapshot: snapshot{a: a}, needle: needle}, nil
}

// searchNeedle is the term check and needle both searches share: a blank term
// is a validation error, not a match-everything.
func searchNeedle(term string, regex bool) (core.Needle, error) {
	if strings.TrimSpace(term) == "" {
		return core.Needle{}, core.Validationf("", "search term must not be empty")
	}
	if regex {
		return core.RegexNeedle(term)
	}
	return core.SubstringNeedle(term), nil
}

// taskSource is one task store as a run reads it: the index and the cache of
// the bodies that go with it, loaded together by the first read that needs
// the store (see searchSource).
type taskSource struct {
	once   sync.Once
	idx    *core.Index
	bodies *bodyCache
	err    error
}

// taskStore loads the hot store, or the archive, once for the run.
func (r *snapshot) taskStore(archived bool) (*taskSource, error) {
	s := &r.hot
	if archived {
		s = &r.arc
	}
	s.once.Do(func() {
		var bodies bodyStore
		if s.idx, bodies, s.err = r.a.searchSource(archived); s.err == nil {
			s.bodies = newBodyCache(bodies)
		}
	})
	return s, s.err
}

// bodyStore is the bodies of one store: its LoadBody and LoadBodies.
type bodyStore interface {
	LoadBody(id string) (string, error)
	LoadBodies(ids []string) ([]string, error)
}

// searchSource returns the index to scan and the store of the bodies that go
// with it. They are returned together on purpose: `--archived` has to switch
// BOTH, and switching only the index is the bug this signature makes
// impossible — a title hit would still look right while every body hit read
// the wrong store.
func (a *App) searchSource(archived bool) (*core.Index, bodyStore, error) {
	if !archived {
		idx, err := a.load()
		return idx, a.Store, err
	}
	arc, idx, err := a.archiveLoad()
	if err != nil {
		return nil, nil, err
	}
	return idx, arc, nil
}

// bodyCache reads each body of one store once for a run, whoever asks: the -q
// compiler, the term walk and the --all-matches walk all read through it, in
// every read of the run. A failed read is kept as well, so every reader of
// that body fails the same way.
type bodyCache struct {
	store bodyStore
	mu    sync.Mutex
	byID  map[string]*cachedBody
}

type cachedBody struct {
	once sync.Once
	read atomic.Bool // text and err hold the read
	text string
	err  error
}

func newBodyCache(store bodyStore) *bodyCache {
	return &bodyCache{store: store, byID: map[string]*cachedBody{}}
}

// entry is id's place in the cache, made on the first ask.
func (c *bodyCache) entry(id string) *cachedBody {
	b := c.byID[id]
	if b == nil {
		b = &cachedBody{}
		c.byID[id] = b
	}
	return b
}

// get returns id's body, loading it on the first ask; a concurrent ask for the
// same id waits for that one load.
func (c *bodyCache) get(id string) (string, error) {
	c.mu.Lock()
	b := c.entry(id)
	c.mu.Unlock()
	b.once.Do(func() {
		b.text, b.err = c.store.LoadBody(id)
		b.read.Store(true)
	})
	return b.text, b.err
}

// readAhead is the store's LoadBodies for the run: the bodies of ids that no
// read has asked for yet are read in one call of it, and each get that
// follows answers from that read. A call that fails keeps nothing, so a get
// after it reads its own body and returns that body's own error.
func (c *bodyCache) readAhead(ids []string) {
	var (
		unread  []string
		entries []*cachedBody
	)
	c.mu.Lock()
	for _, id := range ids {
		if b := c.entry(id); !b.read.Load() {
			unread, entries = append(unread, id), append(entries, b)
		}
	}
	c.mu.Unlock()
	if len(unread) == 0 {
		return
	}
	texts, err := c.store.LoadBodies(unread)
	if err != nil {
		return
	}
	for k, b := range entries {
		b.once.Do(func() {
			b.text = texts[k]
			b.read.Store(true)
		})
	}
}

// getAll is get for each of ids, in their order, after one readAhead of them.
// The error is the one get returns for the first of ids that fails.
func (c *bodyCache) getAll(ids []string) ([]string, error) {
	c.readAhead(ids)
	out := make([]string, len(ids))
	for i, id := range ids {
		text, err := c.get(id)
		if err != nil {
			return nil, err
		}
		out[i] = text
	}
	return out, nil
}

// Tasks is Search on the run's snapshot.
func (r *SearchRun) Tasks(o QueryOpts) ([]SearchHit, error) {
	return r.tasks(o, true)
}

// Count is how many tasks Tasks(o) returns, from the same walk with the same
// errors, without a snippet or a match list for any of them: a note's count
// needs neither, and a body snippet allocates the whole body over again.
func (r *SearchRun) Count(o QueryOpts) (int, error) {
	hits, err := r.tasks(o, false)
	return len(hits), err
}

// storeIndex is the run's snapshot of a task store, nil when it cannot be
// loaded: what the -q compiler takes for the store its read does not scan.
func (r *snapshot) storeIndex(archived bool) *core.Index {
	s, err := r.taskStore(archived)
	if err != nil {
		return nil
	}
	return s.idx
}

// epicList is the run's snapshot of the epics, for the -q compiler.
func (r *snapshot) epicList() ([]core.Epic, error) {
	s, err := r.epicStore()
	if err != nil {
		return nil, err
	}
	return s.epics, nil
}

// DidYouMeanRepo is App.DidYouMeanRepo on the run's hot snapshot, the board
// it judges under --archived too. A command whose run may be loading on
// another goroutine asks the run, not the App: App.load is not safe for
// concurrent use.
func (r *snapshot) DidYouMeanRepo(label string) error {
	src, err := r.taskStore(false)
	if err != nil {
		return nil // App.DidYouMeanRepo's guard stands down on a load error too
	}
	return r.a.didYouMeanRepoIn(src.idx, label)
}

// UnmatchedIDs is App.UnmatchedIDs over the run's own snapshots.
func (r *SearchRun) UnmatchedIDs(o QueryOpts) (ids, elsewhere []string, err error) {
	return unmatchedIDs(o, func(archived bool) (*core.Index, error) { return r.storeIndex(archived), nil })
}

// tasks is the walk behind Tasks and Count; show says whether the hits carry
// their snippets and, under AllMatches, their match lists.
//
// The term walk is CPU work — a regex over every candidate's body — so it runs
// on all the cores (firsts), while the walk's results are kept in index
// order: a read's first error, and its -n cut, fall where a walk in order puts
// them. Under -n the candidates go to the walk in batches that double, so a
// capped read stops soon after its last hit instead of walking the board.
func (r *SearchRun) tasks(o QueryOpts, show bool) ([]SearchHit, error) {
	if err := r.a.validateLaneFilter(o.Lane); err != nil {
		return nil, err
	}
	src, err := r.taskStore(o.Archived)
	if err != nil {
		return nil, err
	}
	// Compile -q once; it ANDs with the term like every other filter, and is
	// evaluated before the term so a query-excluded task never pays for a body
	// read the text match would otherwise do. The compiler reads bodies
	// through the run's cache, so a body the query read (body:/free-text
	// terms) is never loaded a second time for the term walk — `ls` pins
	// one-load-per-body (TestQueryBodyLoadIsLazy) and search holds the same
	// invariant through the same cache. Its refs resolve against the run's
	// other store and epics too, so the query loads nothing the run has not.
	// The query is evaluated in index order on one goroutine: its compiler
	// keeps state that is not safe to share.
	var qc *queryCompiler
	if o.Query != "" {
		if qc, err = r.a.bindQuery(o.Query, src.idx, queryRead{
			staleDays: r.a.Cfg.RevisitStaleDays,
			loadBody:  src.bodies.get,
			archived:  o.Archived,
			loadOther: func() *core.Index { return r.storeIndex(!o.Archived) },
			loadEpics: r.epicList,
		}); err != nil {
			return nil, err
		}
	}
	var (
		out   []SearchHit
		cands []*core.Task
		qerr  error
	)
	tasks := src.idx.Tasks
	if qc != nil && o.Limit <= 0 {
		// A read with no -n asks the query about every task the filters
		// keep, so the bodies it will read are read ahead, together. Under
		// -n the walk stops where its last hit falls, and how far that is
		// only the walk knows. A body that cannot be read is left to the
		// walk, which fails at that task, after the hits before it.
		for i := range tasks {
			if o.match(&tasks[i]) {
				cands = append(cands, &tasks[i])
			}
		}
		_ = qc.readAhead(cands, src.bodies.getAll)
	}
	for i, size := 0, firstBatch(o.Limit); i < len(tasks) && qerr == nil; size *= 2 {
		cands = cands[:0]
		for ; i < len(tasks) && (o.Limit <= 0 || len(cands) < size); i++ {
			t := &tasks[i]
			if !o.match(t) {
				continue
			}
			if qc != nil {
				ok, err := qc.match(t)
				if err != nil {
					qerr = err
					break
				}
				if !ok {
					continue
				}
			}
			cands = append(cands, t)
		}
		found := r.firsts(len(cands), src.bodies, o.AllMatches, show,
			func(k int) string { return cands[k].ID },
			func(k int, body func() (string, error)) (string, string, error) {
				return core.FindText(cands[k], r.needle, body)
			})
		for k, t := range cands {
			if found[k].err != nil {
				return nil, found[k].err
			}
			if found[k].field == "" {
				continue
			}
			out = append(out, SearchHit{Task: *t, MatchedField: found[k].field, Snippet: found[k].snippet})
			if o.Limit > 0 && len(out) >= o.Limit {
				return r.allTaskMatches(src, out, o.AllMatches && show)
			}
		}
	}
	if qerr != nil {
		return nil, qerr
	}
	return r.allTaskMatches(src, out, o.AllMatches && show)
}

// firstBatch is the first batch a read capped at limit walks: enough to keep
// every core busy, and at least the cap.
func firstBatch(limit int) int {
	return max(limit, 4*runtime.GOMAXPROCS(0))
}

// firstMatch is one candidate's first match: the field that holds the needle
// ("" = none) and the hit's one-line snippet, or the error its body read
// returned.
type firstMatch struct {
	field, snippet string
	err            error
}

// errBodyAhead is the body's answer on firsts' first pass, which reads none.
var errBodyAhead = errors.New("the body is read after the shard fields")

// firsts is first for each of n candidates of one store, in their order and on
// all the cores (eachParallel): find walks candidate k, whose body is id(k)'s.
//
// The shard fields go first, for every candidate: one that holds the needle
// there is answered, and its body is never read. The bodies the walk does
// need — every candidate's under --all-matches — are then read together
// (bodyCache.readAhead), and the candidates that asked for one are walked
// again. Read one candidate after another, each body opened bodies/ again,
// which was most of the time `search` took on a board of 2,000 tasks. A body
// that cannot be read still fails its own candidate.
func (r *SearchRun) firsts(n int, bodies *bodyCache, all, show bool, id func(k int) string, find func(k int, body func() (string, error)) (string, string, error)) []firstMatch {
	found := make([]firstMatch, n)
	asked := make([]bool, n)
	walk := func(k int, read func() (string, error)) {
		found[k] = r.first(read, all, show, func(body func() (string, error)) (string, string, error) { return find(k, body) })
	}
	eachParallel(n, func(k int) {
		walk(k, func() (string, error) {
			asked[k] = true
			return "", errBodyAhead
		})
	})
	var (
		again []int
		ids   []string
	)
	for k := range n {
		if asked[k] {
			again, ids = append(again, k), append(ids, id(k))
		}
	}
	bodies.readAhead(ids)
	eachParallel(len(again), func(i int) {
		k := again[i]
		walk(k, func() (string, error) { return bodies.get(ids[i]) })
	})
	return found
}

// first walks one task's or epic's fields for the needle with find
// (core.FindText or core.FindEpicText, bound to the candidate), reading the
// body through read, and cuts the hit's snippet when show. Under
// --all-matches the body is read first even for a hit in a shard field: that
// read and the match list share it, and a body that cannot be read fails the
// read that would list its matches.
func (r *SearchRun) first(read func() (string, error), all, show bool, find func(body func() (string, error)) (string, string, error)) firstMatch {
	if all {
		if _, err := read(); err != nil {
			return firstMatch{err: err}
		}
	}
	field, text, err := find(read)
	if err != nil || field == "" {
		return firstMatch{err: err}
	}
	if !show {
		return firstMatch{field: field}
	}
	return firstMatch{field: field, snippet: hitSnippet(r.needle, field, text)}
}

// allTaskMatches fills each hit's Matches under --all-matches, from the
// bodies the walk already read.
func (r *SearchRun) allTaskMatches(src *taskSource, hits []SearchHit, all bool) ([]SearchHit, error) {
	if !all {
		return hits, nil
	}
	errs := make([]error, len(hits))
	eachParallel(len(hits), func(k int) {
		h := &hits[k]
		h.Matches, errs[k] = core.FindAllText(&h.Task, r.needle, func() (string, error) { return src.bodies.get(h.Task.ID) }, snippetRadius)
	})
	if err := firstErr(errs); err != nil {
		return nil, err
	}
	return hits, nil
}

// eachParallel runs f(k) for every k in [0, n), on up to GOMAXPROCS
// goroutines, and returns when every call has returned.
func eachParallel(n int, f func(k int)) {
	workers := min(runtime.GOMAXPROCS(0), n)
	if workers <= 1 {
		for k := range n {
			f(k)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for k := int(next.Add(1) - 1); k < n; k = int(next.Add(1) - 1) {
				f(k)
			}
		})
	}
	wg.Wait()
}

// firstErr is the first non-nil error in index order.
func firstErr(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// hitSnippet is a hit's one-line excerpt: a body hit is windowed around the
// match; any other field is shown whole, still on one line — a checklist item,
// a ref, a goal or a meta value can carry a newline the shard never refused.
func hitSnippet(n core.Needle, field, text string) string {
	if field == core.FieldBody {
		return n.Snippet(text, snippetRadius)
	}
	return strings.Join(strings.Fields(text), " ")
}

// EpicSearchOpts filters `epic search`. Lane, Label and Repo are `epic ls`'s
// filters; Epics are -e's references, each resolved as `epic show` resolves
// one.
type EpicSearchOpts struct {
	Lane       string   // epic lane filter — `epic ls --lane` semantics (comma = OR; an unknown lane is refused)
	Label      string   // tag filter — the task reads' -l semantics (comma = OR, exact match)
	Repo       string   // owner/repo filter, already resolved
	Epics      []string // read only these epics; empty reads every epic
	AllMatches bool     // list every match in each hit (EpicSearchHit.Matches)
}

// EpicSearchHit is one epic matched by EpicSearch: its `epic ls` row, which
// field carried the match (core.FindEpicText's title|goal|meta|body), and a
// one-line snippet of the matched text in context. Matches is every match
// (core.FindAllEpicText) when the search ran with AllMatches, nil otherwise.
type EpicSearchHit struct {
	Item         EpicItem
	MatchedField string
	Snippet      string
	Matches      []core.Match
}

// EpicSearch is Search for epics: the epics whose text holds term, in
// `epic ls --all` order — closed epics included, since an epic is never
// archived and a decision recorded in a closed epic is still the record. An
// unresolvable -e reference is exit 2 with the candidates, never an empty
// result. No row cap: the caller slices -n off the full result, as `epic ls`
// does, so the cap note needs no second read. It is one read of a SearchRun,
// as Search is.
func (a *App) EpicSearch(o EpicSearchOpts, term string, regex bool) ([]EpicSearchHit, error) {
	r, err := a.NewSearchRun(term, regex)
	if err != nil {
		return nil, err
	}
	return r.Epics(o)
}

// epicSource is the epics as a run reads them: the shards, and the cache of
// their bodies, loaded by the first epic read.
type epicSource struct {
	once   sync.Once
	epics  []core.Epic
	bodies *bodyCache
	err    error
}

func (r *snapshot) epicStore() (*epicSource, error) {
	s := &r.epics
	s.once.Do(func() {
		if s.epics, s.err = r.a.Store.LoadEpics(); s.err == nil {
			s.bodies = newBodyCache(r.a.Store)
		}
	})
	return s, s.err
}

// Epics is EpicSearch on the run's snapshot. Each row's roll-up reads the
// run's hot index, the one its task reads see. The walk runs on all the cores,
// with its results kept in `epic ls --all` order, as Tasks keeps its own.
func (r *SearchRun) Epics(o EpicSearchOpts) ([]EpicSearchHit, error) {
	return r.epicHits(o, true)
}

// CountEpics is how many epics Epics(o) returns, as Count is for Tasks.
func (r *SearchRun) CountEpics(o EpicSearchOpts) (int, error) {
	hits, err := r.epicHits(o, false)
	return len(hits), err
}

// CountHiddenEpics is how many hits o.Repo keeps out of Epics(o): the epics of
// other repos, and apart from them the ones none of whose tasks names a repo,
// which are in no repo's list.
func (r *SearchRun) CountHiddenEpics(o EpicSearchOpts) (outside, noRepo int, err error) {
	whole := o
	whole.Repo, whole.AllMatches = "", false
	hits, err := r.epicHits(whole, false)
	if err != nil {
		return 0, 0, err
	}
	for i := range hits {
		switch repos := hits[i].Item.Repos.Member; {
		case len(repos) == 0:
			noRepo++
		case !anyRepoMatch(repos, []string{o.Repo}): // epicListIn's test
			outside++
		}
	}
	return outside, noRepo, nil
}

// epicHits is the walk behind Epics, CountEpics and CountHiddenEpics, as tasks
// is for Tasks.
func (r *SearchRun) epicHits(o EpicSearchOpts, show bool) ([]EpicSearchHit, error) {
	if err := r.a.validateEpicLaneFilter(o.Lane); err != nil {
		return nil, err
	}
	src, err := r.epicStore()
	if err != nil {
		return nil, err
	}
	var only map[string]bool
	if len(o.Epics) > 0 {
		only = make(map[string]bool, len(o.Epics))
		for _, ref := range o.Epics {
			id, err := r.a.resolveEpicIn(ref, src.epics)
			if err != nil {
				return nil, r.a.epicRefMiss(ref, err)
			}
			only[id] = true
		}
	}
	hot, err := r.taskStore(false)
	if err != nil {
		return nil, err
	}
	var cands []EpicItem
	for _, it := range r.a.epicListIn(src.epics, r.a.membersIn(hot.idx, src.epics, r.a.Clock.Now()), EpicQueryOpts{All: true, Lane: o.Lane, Label: o.Label, Repo: o.Repo}) {
		if only == nil || only[it.Epic.ID] {
			cands = append(cands, it)
		}
	}
	found := r.firsts(len(cands), src.bodies, o.AllMatches, show,
		func(k int) string { return cands[k].Epic.ID },
		func(k int, body func() (string, error)) (string, string, error) {
			return core.FindEpicText(&cands[k].Epic, r.needle, body)
		})
	var out []EpicSearchHit
	for k := range cands {
		if found[k].err != nil {
			return nil, found[k].err
		}
		if found[k].field != "" {
			out = append(out, EpicSearchHit{Item: cands[k], MatchedField: found[k].field, Snippet: found[k].snippet})
		}
	}
	if !o.AllMatches || !show {
		return out, nil
	}
	errs := make([]error, len(out))
	eachParallel(len(out), func(k int) {
		h := &out[k]
		h.Matches, errs[k] = core.FindAllEpicText(&h.Item.Epic, r.needle, func() (string, error) { return src.bodies.get(h.Item.Epic.ID) }, snippetRadius)
	})
	if err := firstErr(errs); err != nil {
		return nil, err
	}
	return out, nil
}
