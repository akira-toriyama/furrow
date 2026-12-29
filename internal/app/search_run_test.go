package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// bodyReads counts LoadBody calls per id: the probe that a run reads each body
// once, however many of its reads walk that body. A run reads bodies on
// several goroutines at once, so the map is locked.
type bodyReads struct {
	Store
	mu   sync.Mutex
	byID map[string]int
}

func (b *bodyReads) LoadBody(id string) (string, error) {
	b.mu.Lock()
	b.byID[id]++
	b.mu.Unlock()
	return b.Store.LoadBody(id)
}

func (b *bodyReads) LoadBodies(ids []string) ([]string, error) {
	return bodiesOneByOne(b.LoadBody, ids)
}

// unreadableBody fails LoadBody for the ids it holds, the way a directory
// standing where the body file was fails it; the error names the id.
type unreadableBody struct {
	Store
	ids []string
}

var errUnreadable = errors.New("body unreadable")

func (u *unreadableBody) LoadBody(id string) (string, error) {
	if slices.Contains(u.ids, id) {
		return "", fmt.Errorf("%w: %s", errUnreadable, id)
	}
	return u.Store.LoadBody(id)
}

func (u *unreadableBody) LoadBodies(ids []string) ([]string, error) {
	return bodiesOneByOne(u.LoadBody, ids)
}

// A search makes several reads for one term: its own hits, then the counts
// its notes print (t-dn3g). Each read used to load the board and read the
// bodies again, which made furrow's own scoped search go from 131 ms to 760 ms
// (t-rc81). One run answers every read from one load of the index, one load
// of the epics, and one read of each body.
func TestSearchRunReadsTheBoardOnce(t *testing.T) {
	a, spy := spyApp(t)
	mustAdd(t, a, "otter in scope", AddOpts{Repos: []string{"me/x"}, Body: "the otter swims"})
	mustAdd(t, a, "river in scope", AddOpts{Repos: []string{"me/x"}, Body: "an otter passed"})
	mustAdd(t, a, "elsewhere", AddOpts{Repos: []string{"me/y"}, Body: "an otter far away"})
	mustAdd(t, a, "a draft", AddOpts{Draft: true, Body: "otter notes"})
	mustEpic(t, a, "crate", EpicAddOpts{Body: "the otter crate"})
	reads := &bodyReads{Store: a.Store, byID: map[string]int{}}
	a.Store = reads
	spy.loads, spy.epicLoads = 0, 0

	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	// The reads of `furrow search otter --all-matches` on a board scoped to
	// me/x, in its order, then those of `furrow epic search otter --all-matches`.
	hits, err := run.Tasks(QueryOpts{ScopeRepo: "me/x", AllMatches: true})
	if err != nil || len(hits) != 2 {
		t.Fatalf("the scoped read: %v, %+v", err, hits)
	}
	for _, c := range []struct {
		o    QueryOpts
		want int
	}{
		{QueryOpts{Drafts: true}, 1},
		{QueryOpts{ScopeRepo: "me/x"}, 2},
		{QueryOpts{}, 4},
	} {
		if n, err := run.Count(c.o); err != nil || n != c.want {
			t.Errorf("Count(%+v) = %d, %v; want %d", c.o, n, err, c.want)
		}
	}
	if n, err := run.CountEpics(EpicSearchOpts{}); err != nil || n != 1 {
		t.Errorf("CountEpics = %d, %v; want 1", n, err)
	}
	if es, err := run.Epics(EpicSearchOpts{AllMatches: true}); err != nil || len(es) != 1 || len(es[0].Matches) != 1 {
		t.Errorf("Epics = %+v, %v; want the crate with its one match", es, err)
	}
	// -q's epic refs bind against the run's epics.
	for range 2 {
		if n, err := run.Count(QueryOpts{Query: "epic:crate"}); err != nil || n != 0 {
			t.Errorf("Count(-q epic:crate) = %d, %v; want 0, no task is filed there", n, err)
		}
	}
	// The -l guard a search asks when its tag found nothing.
	var guard *core.Error
	if err := run.DidYouMeanRepo("x"); !errors.As(err, &guard) || !slices.Equal(guard.Candidates, []string{"me/x"}) {
		t.Errorf("DidYouMeanRepo(x) = %v; want the guard naming me/x", err)
	}

	if spy.loads != 1 || spy.epicLoads != 1 {
		t.Errorf("the run loaded the index %d times and the epics %d times; want 1 and 1", spy.loads, spy.epicLoads)
	}
	// Five bodies: the four tasks' (the title hit's under --all-matches too)
	// and the epic's.
	if len(reads.byID) != 5 {
		t.Errorf("read %d bodies, want 5: %v", len(reads.byID), reads.byID)
	}
	for id, n := range reads.byID {
		if n != 1 {
			t.Errorf("read the body of %s %d times, want once", id, n)
		}
	}
}

// A run loads each store once, so its reads describe one board: a write made
// after a read of a store is not seen by the run's next read of that store,
// which keeps a search's counts in step with its own hits. A new run sees it.
func TestSearchRunKeepsItsSnapshot(t *testing.T) {
	a := newFSApp(t)
	retire := func(title string, days int) {
		t.Helper()
		tk := mustAdd(t, a, title, AddOpts{})
		if _, err := a.Done(tk.ID); err != nil {
			t.Fatal(err)
		}
		a.Clock = &fixedClock{t: a.Clock.Now().AddDate(0, 0, days)}
		if _, err := a.Archive(30, false); err != nil {
			t.Fatal(err)
		}
	}
	mustAdd(t, a, "zulu on the hot board", AddOpts{})
	retire("zulu retired", 60)
	mustEpic(t, a, "zulu crate", EpicAddOpts{})

	counts := func(r *SearchRun) [3]int {
		t.Helper()
		hot, err := r.Count(QueryOpts{})
		if err != nil {
			t.Fatal(err)
		}
		arc, err := r.Count(QueryOpts{Archived: true})
		if err != nil {
			t.Fatal(err)
		}
		ep, err := r.CountEpics(EpicSearchOpts{})
		if err != nil {
			t.Fatal(err)
		}
		return [3]int{hot, arc, ep}
	}
	run, err := a.NewSearchRun("zulu", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := counts(run); got != [3]int{1, 1, 1} {
		t.Fatalf("before the writes: hot, archived, epics = %v, want [1 1 1]", got)
	}

	mustAdd(t, a, "zulu added later", AddOpts{})
	retire("zulu retired later", 60)
	mustEpic(t, a, "zulu barge", EpicAddOpts{})
	if got := counts(run); got != [3]int{1, 1, 1} {
		t.Errorf("the run read the writes made after its reads: %v, want [1 1 1]", got)
	}
	fresh, err := a.NewSearchRun("zulu", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := counts(fresh); got != [3]int{2, 2, 2} {
		t.Errorf("a new run: %v, want [2 2 2]", got)
	}
}

// walkInOrder is what Tasks(o) returns when the candidates are walked one at
// a time in index order: List's population (the same filters and -q), each
// task's first match by core.FindText, cut at o.Limit. Each hit renders as
// "id field snippet".
func walkInOrder(t *testing.T, a *App, o QueryOpts, n core.Needle) []string {
	t.Helper()
	all := o
	all.Limit = 0
	tasks, err := a.List(all)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := range tasks {
		tk := &tasks[i]
		field, text, err := core.FindText(tk, n, func() (string, error) { return a.Store.LoadBody(tk.ID) })
		if err != nil {
			t.Fatal(err)
		}
		if field == "" {
			continue
		}
		out = append(out, tk.ID+" "+field+" "+hitSnippet(n, field, text))
		if o.Limit > 0 && len(out) == o.Limit {
			break
		}
	}
	return out
}

// Tasks walks its candidates on every core, and under -n in batches, yet it
// returns what a walk in index order returns: the same hits in the same order
// with the same fields and snippets, cut at the same -n, under every filter.
// Count is the length of that list, and a run that already answered other
// reads answers each the same way. The board is larger than a first batch, and
// its hits are sparse, so a capped read crosses batches.
func TestSearchRunAgreesWithAWalkInOrder(t *testing.T) {
	a := newApp()
	for i := range 300 {
		o := AddOpts{Body: fmt.Sprintf("# task %d\n\nplain prose %d\n", i, i)}
		switch i % 3 {
		case 0:
			o.Repos = []string{"me/x"}
		case 1:
			o.Repos = []string{"me/y"}
		}
		if i%4 == 0 {
			o.Lane = "ready"
		}
		if i%5 == 0 {
			o.Labels = []string{"river"}
		}
		title := fmt.Sprintf("task %d", i)
		switch {
		case i%23 == 0:
			title += " with an otter"
		case i%17 == 0:
			o.Body += "\n## Seen\nan Otter crossed\n"
		case i%29 == 0:
			o.Refs = []string{"docs/otter.md"}
		}
		mustAdd(t, a, title, o)
	}
	needle := core.SubstringNeedle("otter")
	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []QueryOpts{
		{},
		{ScopeRepo: "me/x"},
		{Repo: "me/y"},
		{Drafts: true},
		{Lane: "ready"},
		{Label: "river"},
		{Query: "is:open -label:river"},
		{Query: "body:otter"},
		{Limit: 1},
		{Limit: 3},
		{Limit: 7, ScopeRepo: "me/x"},
		{Limit: 5, AllMatches: true},
		{AllMatches: true, Lane: "ready"},
	} {
		want := walkInOrder(t, a, o, needle)
		for _, r := range []*SearchRun{run, nil} {
			hits, err := readOtters(a, r, o)
			if err != nil {
				t.Fatalf("%+v: %v", o, err)
			}
			got := make([]string, len(hits))
			for i, h := range hits {
				got[i] = h.Task.ID + " " + h.MatchedField + " " + h.Snippet
				if o.AllMatches != (h.Matches != nil) {
					t.Errorf("%+v: %s has matches %v", o, h.Task.ID, h.Matches)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%+v (shared run: %v):\n got %q\nwant %q", o, r != nil, got, want)
			}
		}
		if n, err := run.Count(o); err != nil || n != len(want) {
			t.Errorf("Count(%+v) = %d, %v; want %d", o, n, err, len(want))
		}
	}
}

// readOtters is r.Tasks(o), or with a nil r a lone read of "otter" (Search,
// which opens a run of its own).
func readOtters(a *App, r *SearchRun, o QueryOpts) ([]SearchHit, error) {
	if r == nil {
		return a.Search(o, "otter", false)
	}
	return r.Tasks(o)
}

// The walk runs in parallel and in batches, yet fails where a walk in index
// order fails: a body that cannot be read fails a read that reaches it, and
// not one whose -n cut falls before it — Count failing exactly as Tasks does.
func TestSearchRunErrorsWhereAWalkInOrderDoes(t *testing.T) {
	a := newApp()
	for i := range 200 {
		mustAdd(t, a, fmt.Sprintf("task %d", i), AddOpts{Body: "an otter in every body"})
	}
	order, err := a.List(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	a.Store = &unreadableBody{Store: a.Store, ids: []string{order[150].ID}}
	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		limit int
		fails bool
	}{
		{10, false},
		{150, false}, // the cut falls just before the unreadable body
		{151, true},
		{0, true},
	} {
		o := QueryOpts{Limit: c.limit}
		hits, err := run.Tasks(o)
		if c.fails {
			if !errors.Is(err, errUnreadable) || hits != nil {
				t.Errorf("-n %d: hits %d, err %v; want the unreadable body's error and no hits", c.limit, len(hits), err)
			}
		} else {
			if err != nil || len(hits) != c.limit {
				t.Fatalf("-n %d: %d hits, %v; want %d hits and no error", c.limit, len(hits), err, c.limit)
			}
			for i, h := range hits {
				if h.Task.ID != order[i].ID {
					t.Fatalf("-n %d: hit %d is %s, want %s", c.limit, i, h.Task.ID, order[i].ID)
				}
			}
		}
		if _, err := run.Count(o); errors.Is(err, errUnreadable) != c.fails {
			t.Errorf("-n %d: Count's error %v, want it to fail as Tasks does (%v)", c.limit, err, c.fails)
		}
	}
	// A title hit never reads its body, so the same body cannot fail a search
	// that the title answers.
	titled, err := a.NewSearchRun("task", false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := titled.Count(QueryOpts{}); err != nil || n != 200 {
		t.Errorf("a term every title holds: %d, %v; want 200 and no error", n, err)
	}
	all := QueryOpts{AllMatches: true}
	if _, err := titled.Tasks(all); !errors.Is(err, errUnreadable) {
		t.Errorf("--all-matches reads every body, the unreadable one too: got %v", err)
	}
	if _, err := titled.Count(all); !errors.Is(err, errUnreadable) {
		t.Errorf("Count under --all-matches must fail as Tasks does: got %v", err)
	}
}

// Under --all-matches every candidate's body is read before its fields are
// walked, so the first body that cannot be read, in index order, is the one a
// read reports — a title hit's included, ahead of a later body hit's.
func TestSearchRunAllMatchesReportsTheFirstUnreadableBody(t *testing.T) {
	a := newApp()
	first := mustAdd(t, a, "an otter in the title", AddOpts{Lane: "inbox"})
	second := mustAdd(t, a, "plain title", AddOpts{Lane: "ready", Body: "an otter in the body"})
	a.Store = &unreadableBody{Store: a.Store, ids: []string{first.ID, second.ID}}
	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Tasks(QueryOpts{AllMatches: true}); err == nil || !strings.Contains(err.Error(), first.ID) {
		t.Errorf("want the error of %s, the first unreadable body; got %v", first.ID, err)
	}
	if _, err := run.Tasks(QueryOpts{}); err == nil || !strings.Contains(err.Error(), second.ID) {
		t.Errorf("without --all-matches the title hit reads no body: want the error of %s, got %v", second.ID, err)
	}
}

// Epics keeps EpicSearch's answer in a run that already answered other reads,
// and CountEpics is its length.
func TestSearchRunEpicsAgreeWithALoneRead(t *testing.T) {
	a := newApp()
	for i := range 60 {
		o := EpicAddOpts{Body: fmt.Sprintf("# epic %d\n\nplain\n", i)}
		switch {
		case i%7 == 0:
			o.Body += "\n## Log\nan otter came by\n"
		case i%11 == 0:
			o.Goal = "keep the otter fed"
		}
		if i%3 == 0 {
			o.Labels = []string{"river"}
		}
		id := mustEpic(t, a, fmt.Sprintf("epic %d", i), o)
		if i%2 == 0 {
			mustMember(t, a, id, "backlog", "me/x")
		}
	}
	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Tasks(QueryOpts{}); err != nil {
		t.Fatal(err)
	}
	render := func(hs []EpicSearchHit) []string {
		out := make([]string, len(hs))
		for i, h := range hs {
			out[i] = h.Item.Epic.ID + " " + h.MatchedField + " " + h.Snippet + " " + fmt.Sprint(len(h.Matches))
		}
		return out
	}
	for _, o := range []EpicSearchOpts{
		{},
		{Repo: "me/x"},
		{Label: "river"},
		{AllMatches: true},
		{Epics: []string{"epic 14", "epic 22"}},
	} {
		lone, err := a.EpicSearch(o, "otter", false)
		if err != nil {
			t.Fatal(err)
		}
		shared, err := run.Epics(o)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := render(shared), render(lone); !slices.Equal(got, want) || len(want) == 0 {
			t.Errorf("%+v:\n run %q\nlone %q", o, got, want)
		}
		if n, err := run.CountEpics(o); err != nil || n != len(lone) {
			t.Errorf("CountEpics(%+v) = %d, %v; want %d", o, n, err, len(lone))
		}
	}
	if _, err := run.Epics(EpicSearchOpts{Epics: []string{"no such epic"}}); core.AsError(err) == nil || !strings.Contains(err.Error(), "no such epic") {
		t.Errorf("an unknown -e must fail as on a lone read, got %v", err)
	}
}

// hotLoads counts the hot store's loads. Two reads of one run may load on two
// goroutines at once, so the count is atomic.
type hotLoads struct {
	Store
	n atomic.Int32
}

func (s *hotLoads) Load() (*core.Index, error) {
	s.n.Add(1)
	return s.Store.Load()
}

// Two reads of one run may run at once, as search's notes do beside its hits.
// A -q ref that misses the read's own store is looked up in the run's other
// store, not in a load of the App's own: the hot board is loaded once, and
// under -race a second App.load beside the run's fails here.
func TestSearchRunReadsAtOnce(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	w := openBoard(t, dir)
	hot := mustAdd(t, w, "otter on the hot board", AddOpts{})
	gone := mustAdd(t, w, "otter retired", AddOpts{})
	if _, err := w.Done(gone.ID); err != nil {
		t.Fatal(err)
	}
	w.Clock = &fixedClock{t: w.Clock.Now().AddDate(0, 0, 60)}
	if _, err := w.Archive(30, false); err != nil {
		t.Fatal(err)
	}

	a := openBoard(t, dir) // nothing loaded yet, as when a command starts
	loads := &hotLoads{Store: a.Store}
	a.Store = loads
	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	q := "depends-on:" + hot.ID
	archived := make(chan error)
	go func() {
		_, err := run.Count(QueryOpts{Archived: true, Query: q})
		archived <- err
	}()
	hits, err := run.Tasks(QueryOpts{Query: q})
	if err != nil || len(hits) != 0 {
		t.Errorf("the hot read: %d hits, %v; want none and no error", len(hits), err)
	}
	var miss *core.Error
	if err := <-archived; !errors.As(err, &miss) || !slices.Equal(anyStrings(miss.Details.(map[string]any)["live"]), []string{hot.ID}) {
		t.Errorf("the archived count: %v; want the miss that names %s on the hot board", err, hot.ID)
	}
	if n := loads.n.Load(); n != 1 {
		t.Errorf("the hot board was loaded %d times, want once", n)
	}
}

// -q runs ahead of the term walk, a batch at a time, yet a read fails where a
// walk in index order does: a body the query cannot read past the -n cut
// fails nothing, and a walk error ahead of a -q error is the one reported.
func TestSearchRunQueryErrorsWhereAWalkInOrderDoes(t *testing.T) {
	a := newApp()
	first := mustAdd(t, a, "otter one", AddOpts{Lane: "inbox", Body: "zebra"})
	second := mustAdd(t, a, "plain two", AddOpts{Lane: "ready", Body: "zebra"})
	store := a.Store

	a.Store = &unreadableBody{Store: store, ids: []string{second.ID}}
	run, err := a.NewSearchRun("otter", false)
	if err != nil {
		t.Fatal(err)
	}
	cut := QueryOpts{Query: "body:zebra", Limit: 1}
	if hits, err := run.Tasks(cut); err != nil || len(hits) != 1 || hits[0].Task.ID != first.ID {
		t.Errorf("-n 1: %+v, %v; want %s alone and no error", hits, err, first.ID)
	}
	if n, err := run.Count(cut); err != nil || n != 1 {
		t.Errorf("Count at -n 1: %d, %v; want 1 and no error", n, err)
	}
	if _, err := run.Tasks(QueryOpts{Query: "body:zebra"}); !errors.Is(err, errUnreadable) || !strings.Contains(err.Error(), second.ID) {
		t.Errorf("no -n: %v; want the error of %s's body", err, second.ID)
	}

	// The query's free text "otter" passes the first task on its title, and
	// the walk for "zebra" then reads its body; only the second task's
	// query reads a body.
	a.Store = &unreadableBody{Store: store, ids: []string{first.ID, second.ID}}
	run, err = a.NewSearchRun("zebra", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []QueryOpts{{Query: "otter"}, {Query: "otter", Limit: 5}} {
		if _, err := run.Tasks(o); !errors.Is(err, errUnreadable) || !strings.Contains(err.Error(), first.ID) {
			t.Errorf("%+v: %v; want the walk's error on %s", o, err, first.ID)
		}
		if _, err := run.Count(o); !errors.Is(err, errUnreadable) || !strings.Contains(err.Error(), first.ID) {
			t.Errorf("Count(%+v): %v; want the walk's error on %s", o, err, first.ID)
		}
	}
}

// A search reads the bodies its walk needs in one call of the store: those of
// the candidates whose shard fields missed, and every candidate's under
// --all-matches. It read them one after another, each opening bodies/ again,
// which was most of the time `search` took on a board of 2,000 tasks. A -q
// term on the body is read ahead the same way when no -n ends the walk early,
// and the term walk reads none of those bodies again.
func TestSearchReadsItsBodiesTogether(t *testing.T) {
	for _, c := range []struct {
		name           string
		o              QueryOpts
		hits           int
		loads, batches int
	}{
		{"a word", QueryOpts{}, 2, 2, 1},
		{"under -n", QueryOpts{Limit: 1}, 1, 2, 1},
		{"--all-matches", QueryOpts{AllMatches: true}, 2, 3, 1},
		{"-q on the body", QueryOpts{Query: "body:needle"}, 1, 3, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newApp()
			mustAdd(t, a, "needle title", AddOpts{Body: "plain"})
			mustAdd(t, a, "other", AddOpts{Body: "a needle in prose"})
			mustAdd(t, a, "third", AddOpts{Body: "nothing"})
			cs := &countingStore{Store: a.Store}
			a.Store = cs

			hits, err := a.Search(c.o, "needle", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) != c.hits {
				t.Errorf("%d hits, want %d: %+v", len(hits), c.hits, hits)
			}
			if cs.loads != c.loads || cs.batches != c.batches {
				t.Errorf("%d bodies read in %d calls of the store, want %d in %d", cs.loads, cs.batches, c.loads, c.batches)
			}
		})
	}
}

// An epic search reads its bodies the same way.
func TestEpicSearchReadsItsBodiesTogether(t *testing.T) {
	a := newApp()
	mustEpic(t, a, "needle crate", EpicAddOpts{Body: "plain"})
	mustEpic(t, a, "other", EpicAddOpts{Body: "a needle in prose"})
	mustEpic(t, a, "third", EpicAddOpts{Body: "nothing"})
	cs := &countingStore{Store: a.Store}
	a.Store = cs

	hits, err := a.EpicSearch(EpicSearchOpts{}, "needle", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Errorf("%d hits, want 2: %+v", len(hits), hits)
	}
	if cs.loads != 2 || cs.batches != 1 {
		t.Errorf("%d bodies read in %d calls of the store, want 2 in 1", cs.loads, cs.batches)
	}
}
