package app

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// qTitles runs List with just a -q query and returns the matched titles,
// sorted — titles read better than random ids in a failing diff.
func qTitles(t *testing.T, a *App, q string) []string {
	t.Helper()
	tasks, err := a.List(QueryOpts{Query: q})
	if err != nil {
		t.Fatalf("List(-q %q): %v", q, err)
	}
	titles := make([]string, len(tasks))
	for i := range tasks {
		titles[i] = tasks[i].Title
	}
	slices.Sort(titles)
	return titles
}

// qErr compiles a -q query expecting a *core.Error, returning it.
func qErr(t *testing.T, a *App, q string) *core.Error {
	t.Helper()
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.compileQuery(q, idx, queryRead{staleDays: a.Cfg.RevisitStaleDays})
	if err == nil {
		t.Fatalf("compileQuery(%q) should have failed", q)
	}
	var ce *core.Error
	if !errors.As(err, &ce) {
		t.Fatalf("compileQuery(%q) error is not *core.Error: %v", q, err)
	}
	return ce
}

// dateFixtureApp builds a board whose timestamps are controlled by the fixed
// clock: "old" at T0 (2026-06-01), "mid" and the closed "closer" at T0+10d,
// "fresh" at T0+40d — which is also NOW when the queries run.
func dateFixtureApp(t *testing.T) (*App, *fixedClock) {
	t.Helper()
	a := newApp()
	clk := a.Clock.(*fixedClock)
	clk.t = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	mustAdd(t, a, "old", AddOpts{Lane: "ready"})
	clk.t = clk.t.AddDate(0, 0, 10) // 2026-06-11 12:00
	mustAdd(t, a, "mid", AddOpts{Lane: "ready"})
	closer := mustAdd(t, a, "closer", AddOpts{Lane: "ready"})
	if _, err := a.Done(closer.ID); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.AddDate(0, 0, 30) // 2026-07-11 12:00 = now
	mustAdd(t, a, "fresh", AddOpts{Lane: "ready"})
	return a, clk
}

func mustAdd(t *testing.T, a *App, title string, o AddOpts) *core.Task {
	t.Helper()
	task, err := a.Add(title, o)
	if err != nil {
		t.Fatalf("add %q: %v", title, err)
	}
	return task
}

// TestQueryDates pins the date qualifiers: a bare day is a whole-day interval,
// comparisons respect interval ends, relative offsets bind against the Clock,
// ranges are inclusive with * open ends, and a nil closed/due satisfies
// no comparison while negation includes the unset.
func TestQueryDates(t *testing.T) {
	a, _ := dateFixtureApp(t)
	cases := []struct {
		q    string
		want []string
	}{
		// Relative offsets (now = 2026-07-11 12:00). mid/closer sit EXACTLY 30d
		// back: >= includes the boundary instant, < excludes it.
		{"updated:>=-30d", []string{"closer", "fresh", "mid"}},
		{"created:<-30d", []string{"old"}},
		{"updated:>=-2w", []string{"fresh"}},
		// A bare day = the whole UTC day.
		{"created:2026-06-01", []string{"old"}},
		{"created:>2026-06-01", []string{"closer", "fresh", "mid"}}, // strictly after the DAY
		{"created:>=2026-06-01", []string{"closer", "fresh", "mid", "old"}},
		{"created:<2026-06-02", []string{"old"}},
		{"created:<=2026-06-01", []string{"old"}},
		// Comma = OR of days.
		{"created:2026-06-01,2026-06-11", []string{"closer", "mid", "old"}},
		// Ranges, ends inclusive; * = open.
		{"created:2026-06-01..2026-06-11", []string{"closer", "mid", "old"}},
		{"created:*..2026-06-01", []string{"old"}},
		{"created:2026-06-11..*", []string{"closer", "fresh", "mid"}},
		{"updated:-31d..-29d", []string{"closer", "mid"}},
		// RFC3339 instants.
		{"updated:>=2026-06-11T12:00:00Z", []string{"closer", "fresh", "mid"}},
		{"updated:>2026-06-11T12:00:00Z", []string{"fresh"}},
		// Nullable closed: nil never satisfies a comparison; negation includes it.
		{"closed:>=2026-06-01", []string{"closer"}},
		{"-closed:>=2026-06-01", []string{"fresh", "mid", "old"}},
		{"has:closed", []string{"closer"}},
	}
	for _, c := range cases {
		if got := qTitles(t, a, c.q); !slices.Equal(got, c.want) {
			t.Errorf("-q %q = %v, want %v", c.q, got, c.want)
		}
	}
}

// TestQueryIsStale pins is:stale on core.IsStale — revisit's own definition
// ([revisit].stale_days, default 30; >= at the boundary; a PURE age test that
// deliberately does not imply open, so a closed task can be stale too).
func TestQueryIsStale(t *testing.T) {
	a, _ := dateFixtureApp(t)
	// now-updated: old 40d, mid/closer exactly 30d (>= threshold), fresh 0d.
	// closer is DONE and still listed: is:stale is age, not lane — compose
	// `is:open is:stale` for revisit's view.
	if got := qTitles(t, a, "is:stale"); !slices.Equal(got, []string{"closer", "mid", "old"}) {
		t.Errorf("is:stale = %v, want [closer mid old]", got)
	}
	if got := qTitles(t, a, "-is:stale"); !slices.Equal(got, []string{"fresh"}) {
		t.Errorf("-is:stale = %v, want [fresh]", got)
	}
	if got := qTitles(t, a, "is:open is:stale"); !slices.Equal(got, []string{"mid", "old"}) {
		t.Errorf("is:open is:stale = %v, want [mid old]", got)
	}
	// The staleDays parameter is honored: 0 disables (nothing stale), 7 keeps
	// the 10d+ tasks — the path `revisit --stale-days N -q is:stale` rides.
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		days int
		want int
	}{{0, 0}, {7, 3}, {35, 1}} {
		p, err := a.compileQuery("is:stale", idx, queryRead{staleDays: tc.days})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for i := range idx.Tasks {
			ok, err := p(&idx.Tasks[i])
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				n++
			}
		}
		if n != tc.want {
			t.Errorf("is:stale with staleDays=%d matched %d tasks, want %d", tc.days, n, tc.want)
		}
	}
}

// TestQueryGraph pins the direct-edge graph qualifiers: epic: (membership),
// depends-on: and blocks: (the two directions of the Deps edge), and the ref
// contract each shares with its sibling flag (t-5mcm): an epic ref resolves as
// -e does (exact id, unique id prefix, unique case-folded title substring; a
// miss is exit 2 epic-not-found with the epic ids as candidates, an ambiguity
// epic-ambiguous with the contenders), and a task ref must exist (exit 2
// validation, the misses in details.missing). Neither answers a bad ref with
// 0 rows at exit 0 any more.
//
// parent:/child-of: are gone with the hierarchy; epic: is the grouping spelling
// that replaced them.
func TestQueryGraph(t *testing.T) {
	a := newApp()
	box := mustEpic(t, a, "alpha epic", EpicAddOpts{})
	other := mustEpic(t, a, "beta epic", EpicAddOpts{})
	mustAdd(t, a, "p", AddOpts{})
	c1 := mustAdd(t, a, "c1", AddOpts{Epic: box})
	c2 := mustAdd(t, a, "c2", AddOpts{Epic: box, Deps: []string{c1.ID}})
	mustAdd(t, a, "d3", AddOpts{Deps: []string{c1.ID, c2.ID}})

	cases := []struct {
		q    string
		want []string
	}{
		{"epic:" + box, []string{"c1", "c2"}},
		{"epic:ALPHA", []string{"c1", "c2"}},        // unique title substring, case-folded — what -e resolves
		{"epic:'alpha epic'", []string{"c1", "c2"}}, // quoting only protects the space; the value still resolves
		{"-epic:" + box, []string{"d3", "p"}},
		{"epic:" + box + "," + other, []string{"c1", "c2"}}, // comma = OR, each ref resolved
		{"depends-on:" + c1.ID, []string{"c2", "d3"}},
		{"depends-on:" + c2.ID, []string{"d3"}},
		{"depends-on:" + c1.ID + "," + c2.ID, []string{"c2", "d3"}}, // comma = OR
		{"blocks:" + c2.ID, []string{"c1"}},
	}
	for _, c := range cases {
		if got := qTitles(t, a, c.q); !slices.Equal(got, c.want) {
			t.Errorf("-q %q = %v, want %v", c.q, got, c.want)
		}
	}
	// blocks:d3 needs the id of d3 — both its deps block it.
	tasks, err := a.List(QueryOpts{Query: "title:'d3'"})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("fixture lookup: %v %v", tasks, err)
	}
	if got := qTitles(t, a, "blocks:"+tasks[0].ID); !slices.Equal(got, []string{"c1", "c2"}) {
		t.Errorf("blocks:d3 = %v, want [c1 c2]", got)
	}

	// A ref that resolves to nothing is exit 2 with the term's position, never
	// 0 rows: the sibling flag's own kind for an epic ref, validation with the
	// misses for a task ref (all-or-nothing, as `dep` refuses a whole batch).
	for _, c := range []struct{ q, kind string }{
		{"epic:e-nope0", core.KindEpicNotFound},
		{"epic:epic", core.KindEpicAmbiguous},
		{"follows:e-nope0", core.KindEpicNotFound},
		{"follows:epic", core.KindEpicAmbiguous},
		{"blocks:t-nope0", core.KindValidation},
		{"depends-on:t-nope0", core.KindValidation},
		{"descendant-of:t-nope0", core.KindValidation},
		{"ancestor-of:t-nope0", core.KindValidation},
		{"depends-on:" + c1.ID + ",t-nope0", core.KindValidation},
	} {
		ce := qErr(t, a, c.q)
		if ce.Code != core.CodeValidation || ce.Kind != c.kind {
			t.Errorf("-q %q = exit %d kind %q, want exit 2 kind %q", c.q, ce.Code, ce.Kind, c.kind)
		}
		if d, _ := ce.Details.(map[string]any); d["term"] == nil {
			t.Errorf("-q %q: no term in details: %+v", c.q, ce.Details)
		}
	}
	if ce := qErr(t, a, "epic:e-nope0"); !slices.Contains(ce.Candidates, box) || !slices.Contains(ce.Candidates, other) {
		t.Errorf("epic:e-nope0 candidates = %v, want both epics", ce.Candidates)
	}
	if ce := qErr(t, a, "epic:epic"); len(ce.Candidates) != 2 || !slices.Contains(ce.Candidates, box) || !slices.Contains(ce.Candidates, other) {
		t.Errorf("epic:epic candidates = %v, want the two contenders", ce.Candidates)
	}
	ce := qErr(t, a, "depends-on:"+c1.ID+",t-nope0")
	d, _ := ce.Details.(map[string]any)
	if missing, _ := d["missing"].([]string); !slices.Equal(missing, []string{"t-nope0"}) || len(ce.Candidates) != 0 {
		t.Errorf("task-ref miss details = %+v candidates = %v, want missing [t-nope0] and no candidates", ce.Details, ce.Candidates)
	}
}

// TestQueryFreeTextAndBody pins D1: free text is search's matcher over the
// task's text (case-insensitive substring), body: is the explicit body
// qualifier, and a QUOTED value on a text qualifier is whole-field equality
// (still case-folded) where a bare one is a substring.
func TestQueryFreeTextAndBody(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "alpha", AddOpts{Body: "# alpha\n\nthe needle paragraph\n"})
	mustAdd(t, a, "beta needle", AddOpts{Body: "# beta\n"})
	gamma := mustAdd(t, a, "gamma", AddOpts{})
	mustAdd(t, a, "Bug fix", AddOpts{})
	mustAdd(t, a, "Bug fixes", AddOpts{})

	cases := []struct {
		q    string
		want []string
	}{
		{"needle", []string{"alpha", "beta needle"}}, // title OR body, like `furrow search needle`
		{"NEEDLE", []string{"alpha", "beta needle"}}, // case-folded
		{"body:needle", []string{"alpha"}},           // body only — beta's hit is in the title
		{"-body:needle", []string{"Bug fix", "Bug fixes", "beta needle", "gamma"}},
		{`"bug fix"`, []string{"Bug fix", "Bug fixes"}}, // quoted phrase = substring
		{`title:'Bug fix'`, []string{"Bug fix"}},        // quoted qualifier = exact title
		{`title:'bug fix'`, []string{"Bug fix"}},        // …still case-insensitive
		{`title:"Bug fix"`, []string{"Bug fix"}},        // both quote styles
		{"title:fix", []string{"Bug fix", "Bug fixes"}}, // bare = substring
		{"-title:'Bug fix'", []string{"Bug fixes", "alpha", "beta needle", "gamma"}},
	}
	for _, c := range cases {
		if got := qTitles(t, a, c.q); !slices.Equal(got, c.want) {
			t.Errorf("-q %q = %v, want %v", c.q, got, c.want)
		}
	}

	// has:body / no:body — presence of non-whitespace content. Every add seeds
	// a heading, so empty a body deliberately to get a no:body hit.
	if err := a.Store.SaveBody(gamma.ID, "  \n"); err != nil {
		t.Fatal(err)
	}
	if got := qTitles(t, a, "no:body"); !slices.Equal(got, []string{"gamma"}) {
		t.Errorf("no:body = %v, want [gamma]", got)
	}
}

// countingStore counts the bodies read — the probe that a query with no
// body-reading term never pays for a body. A search reads bodies on several
// goroutines at once, so the count is locked; a test reads loads only after
// the read it counts has returned. batches counts the LoadBodies calls, the
// one read `ls -q` makes for all the bodies it asks for.
type countingStore struct {
	Store
	mu      sync.Mutex
	loads   int
	batches int
}

func (c *countingStore) LoadBody(id string) (string, error) {
	c.mu.Lock()
	c.loads++
	c.mu.Unlock()
	return c.Store.LoadBody(id)
}

func (c *countingStore) LoadBodies(ids []string) ([]string, error) {
	c.mu.Lock()
	c.loads += len(ids)
	c.batches++
	c.mu.Unlock()
	return c.Store.LoadBodies(ids)
}

// bodiesOneByOne is LoadBodies for a test store that changes LoadBody: the
// loop the port says LoadBodies answers as.
func bodiesOneByOne(load func(string) (string, error), ids []string) ([]string, error) {
	out := make([]string, len(ids))
	for i, id := range ids {
		b, err := load(id)
		if err != nil {
			return nil, err
		}
		out[i] = b
	}
	return out, nil
}

// TestQueryBodyLoadIsLazy pins the cost contract: no body-matching term = zero
// body reads; a free-text term reads bodies only for tasks whose title missed;
// and each body is read at most once per query run, all of them in one call of
// the store.
func TestQueryBodyLoadIsLazy(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "needle title", AddOpts{Lane: "ready"})
	mustAdd(t, a, "other", AddOpts{Lane: "ready"})
	mustAdd(t, a, "third", AddOpts{})
	cs := &countingStore{Store: a.Store}
	a.Store = cs

	if _, err := a.List(QueryOpts{Query: "lane:ready is:open no:value"}); err != nil {
		t.Fatal(err)
	}
	if cs.loads != 0 || cs.batches != 0 {
		t.Errorf("a query with no body term must not read bodies; read %d in %d calls", cs.loads, cs.batches)
	}

	if _, err := a.List(QueryOpts{Query: "needle"}); err != nil {
		t.Fatal(err)
	}
	// "needle title" matched by title (no body read); the other two missed and
	// paid one body read each.
	if cs.loads != 2 || cs.batches != 1 {
		t.Errorf("free text should read only the title-missed bodies once, together: %d loads in %d calls, want 2 in 1", cs.loads, cs.batches)
	}

	// A term before the one on the body drops a task without its body.
	cs.loads, cs.batches = 0, 0
	if _, err := a.List(QueryOpts{Query: "lane:ready needle"}); err != nil {
		t.Fatal(err)
	}
	if cs.loads != 1 || cs.batches != 1 {
		t.Errorf("`lane:ready needle` read %d bodies in %d calls, want the 1 of the ready task whose title missed", cs.loads, cs.batches)
	}
}

// A query that reads bodies ahead of its walk answers as the walk that read
// them one by one did: the same rows, and of several bodies that cannot be
// read, the error of the first the walk meets. A task the query drops before
// its term on the body does not fail the read with a body nobody asked for.
func TestAQueryThatReadsBodiesAheadFailsAsTheWalkDid(t *testing.T) {
	a := newApp()
	first := mustAdd(t, a, "first", AddOpts{Lane: "ready", Body: "an otter"})
	second := mustAdd(t, a, "second", AddOpts{Lane: "ready", Body: "an otter"})
	parked := mustAdd(t, a, "parked", AddOpts{Body: "an otter"})
	real := a.Store

	a.Store = &unreadableBody{Store: real, ids: []string{parked.ID}}
	got, err := a.List(QueryOpts{Query: "lane:ready otter"})
	if err != nil {
		t.Fatalf("the unreadable body of a task `lane:ready` drops failed the read: %v", err)
	}
	if ids := idsOf(got); !slices.Equal(ids, []string{first.ID, second.ID}) {
		t.Errorf("`lane:ready otter` = %v, want the two ready tasks", ids)
	}

	// The walk goes in the index's order, which is by id, and ids are random.
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	var met []string
	for _, task := range idx.Tasks {
		if task.ID != first.ID {
			met = append(met, task.ID)
		}
	}
	a.Store = &unreadableBody{Store: real, ids: []string{met[1], met[0]}}
	if _, err = a.List(QueryOpts{Query: "otter"}); !errors.Is(err, errUnreadable) || !strings.HasSuffix(err.Error(), met[0]) {
		t.Errorf("with two unreadable bodies the read failed with %v, want the error of %s, the first the walk meets", err, met[0])
	}
}

// TestQueryErrors pins the exit-2 contract for the part-2 families: bad dates,
// a bare relative equality, and the widened unknown-field candidates.
func TestQueryErrors(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "x", AddOpts{})

	cases := []struct{ q, id string }{
		{"created:notadate", "query-type"},
		{"updated:-2w", "query-type"}, // a relative offset needs a comparison/range
		{"updated:2026-13-45", "query-type"},
		{"closed:>nope", "query-type"},
		{"title:>x", "query-type"}, // text fields take no operator
		{"is:snoozed", "query-unknown-flag"},
		{"has:children", "query-unknown-field"},
	}
	for _, c := range cases {
		ce := qErr(t, a, c.q)
		if ce.Code != core.CodeValidation {
			t.Errorf("-q %q code = %v, want validation", c.q, ce.Code)
		}
		if ce.Kind != c.id {
			t.Errorf("-q %q kind = %q, want %q", c.q, ce.Kind, c.id)
		}
	}

	// The unknown-field candidates name the full vocabulary, including the v2
	// graph pair — the did-you-mean surface a front-end completes from.
	ce := qErr(t, a, "descendantof:t-1")
	for _, want := range []string{"epic", "depends-on", "blocks", "descendant-of", "ancestor-of", "created", "updated", "closed", "due", "body"} {
		if !slices.Contains(ce.Candidates, want) {
			t.Errorf("unknown-field candidates missing %q: %v", want, ce.Candidates)
		}
	}
}

// FuzzCompileQuery pins that compile (parse + bind) never panics on arbitrary
// input against a live index — errors are fine, crashes are not. The date and
// graph binders parse untrusted value text, so they get the same panic-freedom
// bar as the parser itself.
func FuzzCompileQuery(f *testing.F) {
	for _, s := range []string{
		"", "lane:ready", "is:stale", "updated:>=-2w", "created:2026-07-01..2026-07-15",
		"closed:<-30d", "due:*..-1d", "blocks:t-x", "depends-on:t-1,t-2",
		"child-of:t-y", "body:needle", "has:body", `title:'Bug fix'`, "needle",
		"value:>=4 -label:a,b", "updated:..", "created:-0d", "updated:+1w",
		"created:9999-12-31", "updated:-99999999999999999999d",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a := newApp()
		if _, err := a.Add("seed", AddOpts{Lane: "ready"}); err != nil {
			t.Skip()
		}
		idx, err := a.load()
		if err != nil {
			t.Skip()
		}
		p, err := a.compileQuery(s, idx, queryRead{staleDays: 30})
		if err != nil || p == nil {
			return
		}
		for i := range idx.Tasks {
			_, _ = p(&idx.Tasks[i]) // must not panic
		}
	})
}

// TestQueryTransitiveGraph pins the v2 graph pair (t-7th1 leg 4): a chain
// a <- b <- c (b waits on a, c waits on b) plus a bystander.
// descendant-of:X = everything transitively WAITING ON X (downstream);
// ancestor-of:X = everything X transitively WAITS ON (upstream). Start ids are
// not in their own closure, mirroring the direct pair; an unknown id has an
// empty closure (lenient, exit 0), like blocks:.
func TestQueryTransitiveGraph(t *testing.T) {
	a := newApp()
	ta := mustAdd(t, a, "base", AddOpts{})
	tb := mustAdd(t, a, "mid", AddOpts{Deps: []string{ta.ID}})
	tc := mustAdd(t, a, "top", AddOpts{Deps: []string{tb.ID}})
	mustAdd(t, a, "bystander", AddOpts{})

	ids := func(q string) []string {
		t.Helper()
		items, err := a.List(QueryOpts{Query: q})
		if err != nil {
			t.Fatalf("List(%q): %v", q, err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}

	if got := ids("descendant-of:" + ta.ID); !reflect.DeepEqual(got, []string{tb.ID, tc.ID}) {
		t.Errorf("descendant-of base = %v, want [%s %s]", got, tb.ID, tc.ID)
	}
	if got := ids("ancestor-of:" + tc.ID); !reflect.DeepEqual(got, []string{ta.ID, tb.ID}) {
		t.Errorf("ancestor-of top = %v, want [%s %s]", got, ta.ID, tb.ID)
	}
	// direct pair unchanged: depends-on: is one hop only.
	if got := ids("depends-on:" + ta.ID); !reflect.DeepEqual(got, []string{tb.ID}) {
		t.Errorf("depends-on base = %v, want [%s]", got, tb.ID)
	}
	// An unknown start is a fault, not an empty closure (t-5mcm; TestQueryGraph
	// pins the kind and details).
	if _, err := a.List(QueryOpts{Query: "descendant-of:t-nope1"}); err == nil {
		t.Errorf("descendant-of on an unknown id should fail, not answer an empty closure")
	}
	// negation composes like every other term.
	if got := ids("-descendant-of:" + ta.ID + " is:open"); len(got) != 2 {
		t.Errorf("-descendant-of = %v, want the base + bystander", got)
	}
	// A comma is OR: the closures of every start, unioned. A start reached from
	// another start stays in (t-hwav: the shared walk deleted every start at
	// the end, so descendant-of:base,mid — mid being base's only next hop —
	// returned nothing).
	if got := ids("descendant-of:" + ta.ID + "," + tb.ID); !reflect.DeepEqual(got, []string{tb.ID, tc.ID}) {
		t.Errorf("descendant-of base,mid = %v, want [%s %s]", got, tb.ID, tc.ID)
	}
	if got := ids("ancestor-of:" + tb.ID + "," + tc.ID); !reflect.DeepEqual(got, []string{ta.ID, tb.ID}) {
		t.Errorf("ancestor-of mid,top = %v, want [%s %s]", got, ta.ID, tb.ID)
	}
}

// TestQueryLabelWildcard pins the reserved `*` token (t-7th1 leg 4): a value
// containing `*` widens to a wildcard over each label; a plain value stays
// exact, so no v1 query changes meaning.
func TestQueryLabelWildcard(t *testing.T) {
	a := newApp()
	ui := mustAdd(t, a, "one", AddOpts{Labels: []string{"area/ui"}})
	dx := mustAdd(t, a, "two", AddOpts{Labels: []string{"area/dx"}})
	mustAdd(t, a, "three", AddOpts{Labels: []string{"uxarea"}})

	ids := func(q string) []string {
		t.Helper()
		items, err := a.List(QueryOpts{Query: q})
		if err != nil {
			t.Fatalf("List(%q): %v", q, err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}

	if got := ids("label:area/*"); !reflect.DeepEqual(got, []string{ui.ID, dx.ID}) {
		t.Errorf("label:area/* = %v, want [%s %s]", got, ui.ID, dx.ID)
	}
	if got := ids("label:*ui*"); !reflect.DeepEqual(got, []string{ui.ID}) {
		t.Errorf("label:*ui* = %v, want [%s] (exact per-label, case-sensitive)", got, ui.ID)
	}
	// plain values stay exact: "area" matches no label in full.
	if got := ids("label:area"); len(got) != 0 {
		t.Errorf("plain label:area must stay exact, got %v", got)
	}
	if got := ids("label:uxarea,area/dx"); len(got) != 2 {
		t.Errorf("mixed OR-set = %v, want 2 tasks", got)
	}
}

// TestQueryErrorDetailsCarryPosition pins t-7th1 leg 1: every query fault —
// parse-stage or bind-stage — carries the offending term and its byte offset
// in details, and the operator-type fault names the allowed operators. This is
// the contract a filter-bar front-end underlines tokens with.
func TestQueryErrorDetailsCarryPosition(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "x", AddOpts{})

	cases := []struct {
		q    string
		term string
		off  int
	}{
		{"lane:ready value:..", "value:..", 11}, // parse fault
		{"lane:ready :foo", ":foo", 11},         // empty field = parse fault
		{"is:open updatd:>=4", "updatd:>=4", 8}, // unknown field (bind)
		{"is:opeen", "is:opeen", 0},             // unknown flag (bind)
		{"is:open -title:>x", "-title:>x", 8},   // type fault (bind)
		// The value-type faults carried no details at all (README promised
		// "every fault"): a non-number, a bad range end, a malformed date, a
		// bare relative offset, a comparison on an equality field.
		{"is:open value:abc", "value:abc", 8},
		{"is:open roi:2..x", "roi:2..x", 8},
		{"is:open created:2026-13-01", "created:2026-13-01", 8},
		{"is:open updated:-2w", "updated:-2w", 8},
		{"is:open due:*..nope", "due:*..nope", 8},
		{"is:open lane:>x", "lane:>x", 8},
	}
	for _, tc := range cases {
		ce := qErr(t, a, tc.q)
		d, ok := ce.Details.(map[string]any)
		if !ok {
			t.Errorf("%q: details = %#v, want a map with term/offset", tc.q, ce.Details)
			continue
		}
		if d["term"] != tc.term || d["offset"] != tc.off {
			t.Errorf("%q: details term/offset = %v/%v, want %q/%d", tc.q, d["term"], d["offset"], tc.term, tc.off)
		}
	}

	ce := qErr(t, a, "title:>x")
	d, _ := ce.Details.(map[string]any)
	if d == nil || d["allowed_operators"] == nil {
		t.Errorf("a type fault should name allowed_operators, got %#v", ce.Details)
	}
}

// TestSearchQuerySharesBodyCache pins t-7th1 leg 2: `search -q <body term>`
// reads each body ONCE — the query predicate and the snippet scan share the
// compiler's per-run cache. It used to pay two loads per body (the search-side
// read bypassed the cache), breaking the one-load invariant
// TestQueryBodyLoadIsLazy pins for ls.
func TestSearchQuerySharesBodyCache(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "alpha", AddOpts{Body: "the needle paragraph"})
	mustAdd(t, a, "beta", AddOpts{Body: "nothing here"})
	cs := &countingStore{Store: a.Store}
	a.Store = cs

	hits, err := a.Search(QueryOpts{Query: "body:needle"}, "needle", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].MatchedField != "body" {
		t.Fatalf("hits = %+v, want the one body match", hits)
	}
	if cs.loads != 2 {
		t.Errorf("each body loads once (2 tasks -> 2 loads), got %d", cs.loads)
	}
}

// A ref this snapshot only POINTS AT — a dep whose far end is in no store, an
// epic pointer whose epic is gone (a hand edit, an interrupted write: lint's
// dep-missing / epic-missing / anchor-missing) — resolves as the literal, and
// the carriers are the answer: non-empty by construction, so never a silent
// 0 rows, and the repair (`set -q epic:<gone> -e <new>`) stays reachable.
// Reading the ghost's OWN edges (blocks:, ancestor-of:) is refused, since no
// store has them; a ghost nothing carries is still a miss. A pointer that
// ALSO matches a live epic by prefix or title names two targets, and neither
// may win silently (both orders were measured wrong by the refutation
// passes): epic-ambiguous with both as candidates, like two title hits.
func TestQueryRefCarriedLiteral(t *testing.T) {
	a := newApp()
	mustAdd(t, a, "bystander", AddOpts{})
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	// The suffix holds an 'o', which the id alphabet lacks, so it never
	// collides with a generated id.
	idx.Add(core.Task{ID: "t-carro", Title: "carrier", Lane: "ready", Priority: 100, Deps: []string{"t-ghost1"}, Epic: "e-ghost1", Follows: "e-ghost1"})
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"depends-on:t-ghost1", "descendant-of:t-ghost1", "epic:e-ghost1", "follows:e-ghost1"} {
		if got := qTitles(t, a, q); !slices.Equal(got, []string{"carrier"}) {
			t.Errorf("-q %q = %v, want [carrier]", q, got)
		}
	}
	for _, q := range []string{"blocks:t-ghost1", "ancestor-of:t-ghost1"} {
		ce := qErr(t, a, q)
		d, _ := ce.Details.(map[string]any)
		if ce.Code != core.CodeValidation || !strings.Contains(ce.Msg, "no store") || d["outside"] == nil {
			t.Errorf("-q %q = exit %d %q details %+v, want exit 2 naming the ghost as outside every store", q, ce.Code, ce.Msg, d)
		}
	}
	ce := qErr(t, a, "depends-on:t-ghost2")
	if d, _ := ce.Details.(map[string]any); ce.Code != core.CodeValidation || d["missing"] == nil {
		t.Errorf("an uncarried ghost is a miss: %+v", ce)
	}

	// A live epic whose title mentions the ghost id: two targets, ambiguous —
	// and the quoted spelling is the exact one that selects the carriers.
	mention := mustEpic(t, a, "follow-up to e-ghost1", EpicAddOpts{})
	ce = qErr(t, a, "epic:e-ghost1")
	if ce.Kind != core.KindEpicAmbiguous || !slices.Contains(ce.Candidates, "e-ghost1") || !slices.Contains(ce.Candidates, mention) || !strings.Contains(ce.Msg, "epic:'e-ghost1'") {
		t.Errorf("epic:<pointer that a title also matches> = %q %v %q, want epic-ambiguous naming both and the quoted spelling", ce.Kind, ce.Candidates, ce.Msg)
	}
	if got := qTitles(t, a, "epic:'e-ghost1'"); !slices.Equal(got, []string{"carrier"}) {
		t.Errorf("epic:'<pointer>' (quoted = exact) = %v, want [carrier]", got)
	}
	// Two epics the title matches AND the pointer: the pointer joins the
	// resolver's ambiguity (this branch was measured dead once: the pointer
	// silently won and a write landed on its carrier alone).
	two := mustEpic(t, a, "ghost1 stage", EpicAddOpts{})
	three := mustEpic(t, a, "ghost1 stage two", EpicAddOpts{})
	if idx, err = a.load(); err != nil {
		t.Fatal(err)
	}
	idx.Add(core.Task{ID: "t-ghosto", Title: "points at a title fragment", Lane: "ready", Priority: 120, Epic: "ghost1"})
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	// "ghost1" is a substring of the mention epic's title too: three epics.
	ce = qErr(t, a, "epic:ghost1")
	if ce.Kind != core.KindEpicAmbiguous || len(ce.Candidates) != 4 || ce.Candidates[0] != "ghost1" || !slices.Contains(ce.Candidates, two) || !slices.Contains(ce.Candidates, three) || !slices.Contains(ce.Candidates, mention) {
		t.Errorf("epic:<pointer beside three title hits> = %q %v, want epic-ambiguous [pointer, epic, epic, epic]", ce.Kind, ce.Candidates)
	}
	if got := qTitles(t, a, "epic:'ghost1'"); !slices.Equal(got, []string{"points at a title fragment"}) {
		t.Errorf("epic:'ghost1' (quoted = exact) = %v, want the carrier", got)
	}
	// The mirror image: a corrupt pointer holding an epic's TITLE must not hide
	// that epic's members from epic: while -e lists them — ambiguous too.
	box := mustEpic(t, a, "会場", EpicAddOpts{})
	mustAdd(t, a, "member", AddOpts{Epic: box})
	if idx, err = a.load(); err != nil {
		t.Fatal(err)
	}
	idx.Add(core.Task{ID: "t-corro", Title: "corrupt pointer", Lane: "ready", Priority: 110, Epic: "会場"})
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	ce = qErr(t, a, "epic:会場")
	if ce.Kind != core.KindEpicAmbiguous || !slices.Contains(ce.Candidates, "会場") || !slices.Contains(ce.Candidates, box) || strings.Contains(ce.Msg, "quote it") || !strings.Contains(ce.Msg, "lint") {
		t.Errorf("epic:<title that a pointer also holds> = %q %v %q, want epic-ambiguous naming both, pointing at lint rather than at quoting", ce.Kind, ce.Candidates, ce.Msg)
	}
	// Quoted, a pointer that IS a whole title is the same two targets — never
	// the carriers silently, never a "quote it" that loops.
	ce = qErr(t, a, "epic:'会場'")
	if ce.Kind != core.KindEpicAmbiguous || !slices.Contains(ce.Candidates, "会場") || !slices.Contains(ce.Candidates, box) || strings.Contains(ce.Msg, "quote it") {
		t.Errorf("epic:'<pointer that is also a whole title>' = %q %v %q, want epic-ambiguous naming both", ce.Kind, ce.Candidates, ce.Msg)
	}
	// A quoted whole title with no pointer behind it is the epic.
	if got := qTitles(t, a, "epic:'follow-up to e-ghost1'"); len(got) != 0 {
		t.Errorf("epic:'<whole title, no members>' = %v, want []", got)
	}
	// An exact id is one target, however it is spelled elsewhere.
	if got := qTitles(t, a, "epic:"+box); !slices.Equal(got, []string{"member"}) {
		t.Errorf("epic:<exact id> = %v, want [member]", got)
	}
	// A corrupt pointer holding an epic's id in another case: two targets, and
	// the quoted spelling selects the carriers, as for any other pointer.
	saveEpics(t, a, core.Epic{ID: "e-cased", Title: "quay"})
	if idx, err = a.load(); err != nil {
		t.Fatal(err)
	}
	idx.Add(core.Task{ID: "t-cased", Title: "cased pointer", Lane: "ready", Priority: 130, Epic: "E-CASED"})
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	ce = qErr(t, a, "epic:E-CASED")
	if ce.Kind != core.KindEpicAmbiguous || !slices.Equal(ce.Candidates, []string{"E-CASED", "e-cased"}) || !strings.Contains(ce.Msg, "epic:'E-CASED'") {
		t.Errorf("epic:<pointer that is an id in another case> = %q %v %q, want epic-ambiguous naming both and the quoted spelling", ce.Kind, ce.Candidates, ce.Msg)
	}
	if got := qTitles(t, a, "epic:'E-CASED'"); !slices.Equal(got, []string{"cased pointer"}) {
		t.Errorf("epic:'<pointer that is an id in another case>' = %v, want the carrier", got)
	}
}
