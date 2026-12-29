package app

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/query"
)

// qualifierVocab is the set of field qualifiers `-q` understands (the
// candidates offered on an unknown field): the enum/text fields, the ordinals,
// the five dates (three system stamps + the `start` and `due` a human sets), the direct-edge
// graph qualifiers, and their transitive twins (descendant-of/ancestor-of —
// the deps DAG walked to a fixpoint; the v5 parent hierarchy they were first
// sketched against is gone, and epic membership is the epic: qualifier).
var qualifierVocab = []string{
	"lane", "epic", "follows", "label", "repo", "assignee-repo", "id", "title", "body",
	"value", "effort", "priority", "roi",
	"created", "updated", "closed", "start", "due",
	"depends-on", "blocks", "descendant-of", "ancestor-of",
}

// presenceVocab is the field set has:/no: accept.
var presenceVocab = []string{
	"label", "repo", "assignee-repo", "epic", "value", "effort", "deps", "refs", "checklist", "closed", "body", "start", "due", "repeat", "follows",
}

// stateVocab is the is: flag set.
var stateVocab = []string{"actionable", "blocked", "stale", "open", "closed", "draft", "unfiled", "unlaned", "overdue", "delegated"}

// isDateField reports whether f is one of the date qualifiers — the three system
// timestamps plus the two a human sets rather than furrow stamping.
func isDateField(f string) bool {
	return f == "created" || f == "updated" || f == "closed" || isCalendarField(f)
}

// isCalendarField reports whether f is a date a human types in the board's
// calendar (`--start`, `--due`), where a bare day is that calendar's.
func isCalendarField(f string) bool { return f == "start" || f == "due" }

// taskPred is a compiled `-q` predicate over one task. Evaluation may load a
// body on demand (free text, body:, has:body), so it can fail with a store
// error — callers abort the whole read on a non-nil error rather than treating
// an unreadable body as a non-match.
type taskPred func(*core.Task) (bool, error)

// queryRead is what a filtering read tells the compiler about the index it
// hands over. staleDays feeds `is:stale`: normally the config's
// [revisit].stale_days; Revisit passes its effective (possibly --stale-days
// overridden) window so `revisit -q is:stale` and revisit's own stale signal
// can never disagree within one call. loadBody resolves a task's body for the
// body-matching terms — nil means the hot store's; a read filtering a
// DIFFERENT index (ls --archived) must pass that store's loader, or `body:`
// terms would silently search the wrong bodies. archived says the index IS
// that other snapshot, which decides where a ref binder looks for a task the
// snapshot does not hold (the live board, not the archive). wider is for the
// one read that unions two snapshots — stats' --since/--until window scans
// the hot index and the archive in turn — and names the OTHER one: a ref that
// snapshot knows is not refused by this pass, since the other pass answers it.
// loadOther, when set, returns the snapshot the read does not scan (nil when
// there is none), and loadEpics the epics; unset, the compiler loads each
// itself, once per compile. A SearchRun sets both to its own snapshots: its
// reads run on several goroutines, where a load of the compiler's own
// (App.load) would race. loadBodies is loadBody for many ids, for the read
// that reads its bodies ahead of the walk (matchWith).
type queryRead struct {
	staleDays  int
	loadBody   func(string) (string, error)
	loadBodies func(ids []string) ([]string, error)
	archived   bool
	wider      *core.Index
	loadOther  func() *core.Index
	loadEpics  func() ([]core.Epic, error)
}

// queryPred compiles a raw `-q` string against the loaded index, or returns
// (nil, nil) when there is no query — the one entry point every filtering read
// (ls/next/revisit/stats/search) funnels through, so `-q` means the same thing
// everywhere.
func (a *App) queryPred(raw string, idx *core.Index, r queryRead) (taskPred, error) {
	if raw == "" {
		return nil, nil
	}
	return a.compileQuery(raw, idx, r)
}

// JoinQueries ANDs the values of a repeated -q into the one string QueryOpts.Query
// takes: the grammar ANDs terms by juxtaposition, so a space joins them. Each is
// parsed alone first — a quote one leaves open would be closed by the next, and
// two queries nobody can read would pass as one that means neither. A fault's
// offset counts over the joined string, as the binder's does. A value with no
// term adds none; the CLI refuses one before it gets here (refuseEmptyFlags).
func JoinQueries(qs []string) (string, error) {
	var joined strings.Builder
	for _, q := range qs {
		sep := ""
		if joined.Len() > 0 {
			sep = " "
		}
		terms, err := query.Parse(q)
		if err != nil {
			return "", queryParseErr(err, joined.Len()+len(sep))
		}
		if len(terms) > 0 {
			joined.WriteString(sep + q)
		}
	}
	return joined.String(), nil
}

// UnmatchedIDs returns the id: values of o.Query that begin the id of no task in
// the store o reads, in the order typed, and those of them that a task in the
// other store does have (the archive under a read of the board, the board under
// --archived). An id: value that finds nothing is no fault of the query, as a
// ref that finds nothing is (resolveTaskRefs): it is a prefix. But `ls -q
// id:a,b,c` is how several tasks are read at once, and a row that is not there
// was the one sign that an id was mistyped (t-yp8r). A `-id:` value counts too:
// excluding nothing, it leaves the task it was meant to spare in the selection
// of a write.
//
// A read with a window (stats' --since/--until) covers both stores, so only what
// neither has is left out of it.
func (a *App) UnmatchedIDs(o QueryOpts) (ids, elsewhere []string, err error) {
	return a.NewReadRun().UnmatchedIDs(o)
}

// unmatchedIDs is App.UnmatchedIDs over the caller's own snapshots; index is
// asked for a store only when the query has an id: value left to find in it.
func unmatchedIDs(o QueryOpts, index func(archived bool) (*core.Index, error)) (ids, elsewhere []string, err error) {
	terms, err := query.Parse(o.Query)
	if err != nil {
		return nil, nil, queryParseErr(err, 0)
	}
	for _, term := range terms {
		if term.Kind != query.Qualifier || term.Field != "id" {
			continue
		}
		for _, v := range term.Values {
			if !slices.Contains(ids, v.Text) {
				ids = append(ids, v.Text)
			}
		}
	}
	// missing is the values idx has no task for; a nil idx has none at all.
	missing := func(vals []string, idx *core.Index) []string {
		if idx == nil {
			return vals
		}
		return slices.DeleteFunc(slices.Clone(vals), func(v string) bool {
			return slices.ContainsFunc(idx.Tasks, func(t core.Task) bool { return idPrefix(t.ID, v) })
		})
	}
	if len(ids) == 0 {
		return nil, nil, nil
	}
	idx, err := index(o.Archived)
	if err != nil {
		return nil, nil, err
	}
	if ids = missing(ids, idx); len(ids) == 0 {
		return nil, nil, nil
	}
	if idx, err = index(!o.Archived); err != nil {
		return nil, nil, err
	}
	nowhere := missing(ids, idx)
	if o.Since != nil || o.Until != nil {
		return nowhere, nil, nil
	}
	return ids, slices.DeleteFunc(slices.Clone(ids), func(v string) bool { return slices.Contains(nowhere, v) }), nil
}

// queryParseErr is a parse fault as the exit-2 envelope: term + offset are
// enough for a front-end to underline the offending token without re-lexing the
// query. base is where the parsed text starts in the query the offset counts
// over.
func queryParseErr(err error, base int) *core.Error {
	e := &core.Error{Code: core.CodeValidation, Kind: core.KindQueryParse, Msg: "invalid query: " + err.Error()}
	var pe *query.ParseError
	if errors.As(err, &pe) {
		e.Details = map[string]any{"term": pe.Term, "offset": base + pe.Offset}
	}
	return e
}

// queryCompiler carries the state a query's terms bind against: the loaded
// index and what the read said about it (queryRead), the compile-time instant
// (ONE Clock read per query, so every relative date and staleness test in a
// pass agrees), and lazily-built derived state — the done set, the body
// cache, the epic list, the dep-target set. Each is built on first use and only
// by a term that needs it, so a query with no body term never pays for a body
// read and one with no ref never loads the epics.
type queryCompiler struct {
	app         *App
	idx         *core.Index
	now         time.Time
	staleDays   int
	loadBody    func(string) (string, error)
	archived    bool
	wider       *core.Index
	loadOther   func() *core.Index
	loadEpics   func() ([]core.Epic, error)
	doneIDs     map[string]bool
	bodies      map[string]string
	bodyErr     error
	epics       []core.Epic
	epicsLoaded bool
	targets     map[string]bool
	otherIdx    *core.Index
	otherLoaded bool

	// preds are the query's terms, in the order typed (match). asking is set
	// while readAhead asks which bodies the terms want (asked), when body
	// reads none.
	preds  []func(*core.Task) bool
	asking bool
	asked  bool
}

// body returns t's body, loading it once per id. A store failure is parked in
// bodyErr — a per-term predicate cannot return an error — and surfaced by the
// compiled taskPred right after the failing term evaluates, failing the read.
func (c *queryCompiler) body(t *core.Task) string {
	if c.asking {
		c.asked = true
		return ""
	}
	if b, ok := c.bodies[t.ID]; ok {
		return b
	}
	b, err := c.loadBody(t.ID)
	if err != nil {
		if c.bodyErr == nil {
			c.bodyErr = err
		}
		return ""
	}
	if c.bodies == nil {
		c.bodies = map[string]string{}
	}
	c.bodies[t.ID] = b
	return b
}

// match is the compiled query on one task: its terms in the order typed, up
// to the first that fails.
func (c *queryCompiler) match(t *core.Task) (bool, error) {
	for _, p := range c.preds {
		ok := p(t)
		if c.bodyErr != nil {
			return false, c.bodyErr
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// readAhead reads, in one call of the store (load: its LoadBodies), the bodies
// match will ask for on tasks, for a read that evaluates the query on every
// one of them in this order. One body after another was most of the time a -q
// word took on a board of 2,000 tasks.
//
// Which bodies those are it asks the terms themselves, by running them with
// asking set. Up to its first term that asks for the body, a task's evaluation
// reads nothing and so goes the same way both times, which makes the bodies
// read here exactly the ones match would have read: a query with no term on
// the body still reads none, a word found in a title does not read that
// task's, and no body is read twice. The error is the one the walk would have
// stopped at, the first in tasks' order (LoadBodies).
func (c *queryCompiler) readAhead(tasks []*core.Task, load func(ids []string) ([]string, error)) error {
	var want []string
	c.asking = true
	for _, t := range tasks {
		c.asked = false
		for _, p := range c.preds {
			if ok := p(t); c.asked || !ok {
				break
			}
		}
		if _, have := c.bodies[t.ID]; c.asked && !have {
			want = append(want, t.ID)
		}
	}
	c.asking = false
	if len(want) == 0 {
		return nil
	}
	bodies, err := load(want)
	if err != nil {
		return err
	}
	if c.bodies == nil {
		c.bodies = make(map[string]string, len(want))
	}
	for k, id := range want {
		c.bodies[id] = bodies[k]
	}
	return nil
}

// epicList loads the board's epics once per query — only a term that resolves
// an epic ref (epic:/anchor:) pays for the read.
func (c *queryCompiler) epicList() ([]core.Epic, error) {
	if !c.epicsLoaded {
		epics, err := c.loadEpics()
		if err != nil {
			return nil, err
		}
		c.epics, c.epicsLoaded = epics, true
	}
	return c.epics, nil
}

// depTargets is the set of ids this snapshot's tasks name in Deps — its edge
// universe, built once on first use. A retired or removed far end stays in
// it: the edge is a fact of this snapshot even when the task it points at is
// not, which is what lets `depends-on:<archived id>` list the live tasks that
// still carry it.
func (c *queryCompiler) depTargets() map[string]bool {
	if c.targets == nil {
		c.targets = map[string]bool{}
		for i := range c.idx.Tasks {
			for _, d := range c.idx.Tasks[i].Deps {
				c.targets[d] = true
			}
		}
	}
	return c.targets
}

// carries reports whether any task of idx carries literal in field — its Epic
// or Anchor pointer, or (any other field) a Deps entry. It is the ref binders'
// literal fallback: a ref the resolver cannot place but this snapshot already
// points at names something real to this read, the pointer itself, and the
// match set is non-empty by construction, so accepting it can never be a
// silent 0 rows. That keeps reachable the repairs the resolver alone would
// refuse — `set -q epic:<removed epic> -e <new>` after `epic rm`, `set -q
// follows:<removed epic> --clear-follows`, `ls -q depends-on:<retired dep>` —
// and lets an --archived read name an epic only the archive still carries.
func carries(idx *core.Index, field, literal string) bool {
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		switch field {
		case "epic":
			if t.Epic == literal {
				return true
			}
		case "follows":
			if t.Follows == literal {
				return true
			}
		default:
			if slices.Contains(t.Deps, literal) {
				return true
			}
		}
	}
	return false
}

// carriers counts the tasks of idx that carry literal in field (carries, as a
// count — the ambiguity message says how many pointers stand behind the
// literal).
func carriers(idx *core.Index, field, literal string) int {
	n := 0
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		switch {
		case field == "epic" && t.Epic == literal, field == "follows" && t.Follows == literal:
			n++
		}
	}
	return n
}

// resolveEpicRef binds one epic ref against the epics and the pointers the
// snapshot carries. Unquoted, it is the SAME resolution -e uses
// (resolveEpicIn), so `-q epic:X` cannot disagree with `-e X`; quoted, it is
// exact only — the id as written, else the pointer itself, else the id in
// another case, else the whole title as -e reads it (epicsByWholeTitle) — which
// is how a pointer named in candidates is selected, even one that spells an
// epic's whole title or its id in another case (the epic has its id).
// Beyond -e: a pointer the snapshot (or a union read's other snapshot) carries
// in the field but no epic answers to resolves as that literal — the carriers,
// non-empty by construction, which keeps `set -q epic:<gone> -e <new>` and
// `set -q follows:<gone> --clear-follows` reachable after `epic rm`; and past an
// exact id, a carried pointer beside an epic the resolver found by prefix or
// title is TWO targets, so it is epic-ambiguous with both as candidates —
// each order of preference was measured wrong (a live epic whose title held
// the pointer shadowed its carriers; a corrupt pointer holding an epic's title
// hid that epic's members from epic: while -e listed them). A removed epic's id
// is one target, the carriers: the resolver reads no id against the titles. A
// miss says where else the pointer lives (the other store's tasks), with the
// read that sees it: this read does not resolve there.
func (c *queryCompiler) resolveEpicRef(field string, v query.Value, epics []core.Epic) (string, *core.Error) {
	lit := v.Text
	byID := epicsByWholeID(lit, epics)
	if slices.Contains(byID, lit) {
		// An epic id as written: the one target a carried copy of it also names.
		return lit, nil
	}
	here := carriers(c.idx, field, lit)
	total := here
	if c.wider != nil {
		total += carriers(c.wider, field, lit)
	}
	carried := total > 0
	byTitle := c.app.epicsByWholeTitle(lit, epics)
	// The pointer's own story, for the ambiguity messages: how many tasks
	// carry it (both snapshots in a union read), lint's name for the dangling
	// pointer where lint looks (the live board's own carriers), and how the
	// carriers are selected — the quoted spelling, unless the pointer is also
	// an epic's whole title (then quoting is the same two targets again: name
	// the epic by id, and the carriers by what names them) or only the other
	// store's tasks carry it (then the read that lists them).
	pointer := fmt.Sprintf("%d task(s) carry it as a pointer (no live epic answers to it", total)
	if !c.archived && here > 0 {
		pointer += fmt.Sprintf(" — lint's %s-missing", field)
	}
	pointer += ")"
	carriersBy := fmt.Sprintf("quote it (%s:'%s') for the carriers", field, lit)
	switch {
	case len(byTitle) > 0:
		// Tested first: the other store's read would meet this same arm.
		carriersBy = "the pointer is also a whole title, so it has no -q spelling of its own"
		if !c.archived {
			carriersBy += fmt.Sprintf(" — `furrow lint` names its carriers (%s-missing)", field)
		}
	case here == 0:
		side, read := "the archive's", "--archived "
		if c.archived {
			side, read = "the board's", ""
		}
		carriersBy = fmt.Sprintf("only %s tasks carry it — `furrow ls %s-q \"%s:'%s'\"` lists them", side, read, field, lit)
	}
	if v.Quoted {
		// Exact only, in the order a reader can always spell: the pointer
		// itself (an epic is still nameable by its id as written), else the id
		// in another case, else the whole title — and a pointer that IS a whole
		// title is the two targets again.
		switch {
		case carried && len(byTitle) > 0:
			return "", &core.Error{
				Code: core.CodeValidation, Kind: core.KindEpicAmbiguous,
				Msg:        fmt.Sprintf("epic %q is ambiguous: %s, and it is also the whole title of epic %s — name the epic by id; %s", lit, pointer, strings.Join(byTitle, ", "), carriersBy),
				Candidates: append([]string{lit}, byTitle...),
			}
		case carried:
			return lit, nil
		}
		whole := byTitle
		if len(byID) > 0 {
			whole = byID
		}
		switch len(whole) {
		case 1:
			return whole[0], nil
		case 0:
			return "", c.epicMiss(field, lit, epicNotFound(lit, epics, c.app.EpicLanes()))
		default:
			return "", epicAmbiguous(lit, whole)
		}
	}
	var hit string
	var rerr *core.Error
	id, err := c.app.resolveEpicIn(lit, epics)
	if err == nil {
		hit = id
	} else if !errors.As(err, &rerr) {
		return "", &core.Error{Code: core.CodeValidation, Kind: core.KindValidation, Msg: err.Error()}
	}
	switch {
	case hit != "" && !carried:
		return hit, nil
	case hit != "":
		return "", &core.Error{
			Code: core.CodeValidation, Kind: core.KindEpicAmbiguous,
			Msg:        fmt.Sprintf("epic %q is ambiguous: %s, and it also names epic %s — name the epic by id; %s", lit, pointer, hit, carriersBy),
			Candidates: []string{lit, hit},
		}
	case carried && rerr.Kind == core.KindEpicAmbiguous:
		rerr.Candidates = append([]string{lit}, rerr.Candidates...)
		rerr.Msg = fmt.Sprintf("epic %q is ambiguous: %s, and it also matches epics %s — name an epic by id; %s", lit, pointer, strings.Join(rerr.Candidates[1:], ", "), carriersBy)
		return "", rerr
	case carried:
		return lit, nil
	}
	return "", c.epicMiss(field, lit, rerr)
}

// epicMiss completes a not-found: with the word that the ref is a task's id
// (epicRefMiss), and with where else the pointer lives — the other store's tasks
// carry it — and the read that lists them; a union read has already looked there.
func (c *queryCompiler) epicMiss(field, lit string, rerr *core.Error) *core.Error {
	rerr = core.AsError(c.app.epicRefMiss(lit, rerr))
	if rerr.Kind == core.KindEpicNotFound && c.wider == nil {
		if o := c.other(); o != nil && carries(o, field, lit) {
			side, read := "the archive's", "--archived "
			if c.archived {
				side, read = "the board's", ""
			}
			rerr.Msg += fmt.Sprintf(" — %s tasks point at it: `furrow ls %s-q '%s:%s'` lists them", side, read, field, lit)
		}
	}
	return rerr
}

// resolveEpicRefs binds an OR-set of epic refs (resolveEpicRef each), stamping
// a fault with the term's position like every other binder fault; a miss
// carries the ref in details.missing. The exact-id-only, silent-on-a-miss
// form this replaces answered `follows:会場` (a unique title substring the
// sibling flags resolve) with 0 rows at exit 0, which a drill session read as
// "nothing is anchored" and started re-pointing 80 dues by hand (t-5mcm). A
// dangling pointer on a SHARD stays lint's to report (epic-missing,
// anchor-missing); the ref a QUERY names must resolve.
func (c *queryCompiler) resolveEpicRefs(term query.Term) ([]string, error) {
	epics, err := c.epicList()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(term.Values))
	for _, v := range term.Values {
		id, ce := c.resolveEpicRef(term.Field, v, epics)
		if ce == nil {
			ids = append(ids, id)
			continue
		}
		extra := map[string]any{"ref": v.Text}
		if ce.Kind == core.KindEpicNotFound {
			extra["missing"] = []string{v.Text}
			if term.Field == "follows" {
				// The likeliest slip, the one `set --follows` catches too: the
				// value is the epic's DAY, but the pointer names the epic. The
				// kind and the candidates stay — a consumer branching on
				// epic-not-found still lands here.
				if _, perr := core.ParseAnchor(v.Text); perr == nil {
					ce.Msg += fmt.Sprintf(" — follows: names the EPIC whose day a task's dates follow, not the day itself: `due:%s` selects by date, and the day lives on the epic (`furrow epic set <epic> --anchor %s`)", v.Text, v.Text)
				}
			}
		}
		return nil, termErr(ce, term, extra)
	}
	return ids, nil
}

// taskRef is one bound task ref: the id, and whether it is a task of THIS
// snapshot — the only case in which its own deps are readable here.
type taskRef struct {
	id   string
	here bool
}

func refIDs(refs []taskRef) []string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.id
	}
	return out
}

// resolveTaskRefs binds an OR-set of task refs. A ref names a task of this
// snapshot, an id this snapshot's tasks carry as a dep (depTargets: an edge
// is a fact of the snapshot even when its far end retired), or, in a union
// read, a task or dep of the other snapshot (wider). Anything else is exit 2
// validation with the misses in details.missing — the contract `set
// --add-dep` holds its arguments to (a dependency that "does not exist" is
// exit 2, nothing written) and the one `show` holds an archived id to
// under a live read — and the message says where else the id lives, with
// the read that sees it: the other store holds it (details.archived or
// details.live) or only the other store's tasks carry it
// (details.carried_elsewhere). Task ids resolve by prefix or title nowhere
// in furrow (a random suffix makes a typo a miss, not a near-miss), so a miss
// carries no candidates. Until t-5mcm an unknown id matched nothing at exit 0
// — `depends-on:t-typo` answering "nothing waits on it".
func (c *queryCompiler) resolveTaskRefs(term query.Term) ([]taskRef, error) {
	refs := make([]taskRef, 0, len(term.Values))
	var missing []string
	for _, v := range term.Values {
		// An id in any letter case (Index.ResolveID), in this snapshot or,
		// in a union read, the other one.
		id := c.idx.ResolveID(v.Text)
		if c.wider != nil && !c.idx.Has(id) {
			id = c.wider.ResolveID(id)
		}
		switch {
		case c.idx.Has(id):
			refs = append(refs, taskRef{id: id, here: true})
		case c.depTargets()[id], c.wider != nil && (c.wider.Has(id) || carries(c.wider, "deps", id)):
			refs = append(refs, taskRef{id: id})
		default:
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return refs, nil
	}
	extra := map[string]any{"missing": missing}
	msg := fmt.Sprintf("%s: %s not in this snapshot — neither a task here nor a dep a task here carries", term.Field, strings.Join(missing, ", "))
	hint := ""
	if c.wider == nil {
		hint = c.whereElse(term, missing, extra)
	}
	// The ids the other store neither holds nor carries are known nowhere —
	// said for them alone in a mixed list, and for the whole list when the
	// hint found nothing.
	var nowhere []string
	for _, id := range missing {
		if !slices.Contains(anyStrings(extra["archived"]), id) && !slices.Contains(anyStrings(extra["live"]), id) && !slices.Contains(anyStrings(extra["carried_elsewhere"]), id) {
			nowhere = append(nowhere, id)
		}
	}
	if len(nowhere) > 0 {
		hint += fmt.Sprintf("; no store knows %s — a task ref is an existing id, spelled exactly", strings.Join(nowhere, ", "))
	}
	e := &core.Error{Code: core.CodeValidation, Kind: core.KindValidation, Msg: msg + hint}
	return nil, termErr(e, term, extra)
}

// anyStrings reads a details value back as the []string it was filed as; nil
// for an absent key.
func anyStrings(v any) []string {
	ss, _ := v.([]string)
	return ss
}

// whereElse words a miss's hint from the other store — the ids it holds, and
// the ids only its tasks carry as a dep — and files them in extra
// (details.archived / details.live, details.carried_elsewhere), naming the
// read that sees them. Nothing is loaded unless there was a miss.
func (c *queryCompiler) whereElse(term query.Term, ids []string, extra map[string]any) string {
	o := c.other()
	if o == nil {
		return ""
	}
	var held, carried []string
	for _, id := range ids {
		switch {
		case o.Has(id):
			held = append(held, id)
		case carries(o, "deps", id):
			carried = append(carried, id)
		}
	}
	side, flag, key := "the archive", "--archived ", "archived"
	if c.archived {
		side, flag, key = "the board", "", "live"
	}
	msg := ""
	if len(held) > 0 {
		extra[key] = held
		msg += fmt.Sprintf("; %s holds %s — `furrow ls %s-q '%s:%s'` reads there, `furrow show %s%s` names the edges", side, strings.Join(held, ", "), flag, term.Field, strings.Join(held, ","), strings.Join(held, " "), strings.TrimSuffix(" "+flag, " "))
	}
	if len(carried) > 0 {
		extra["carried_elsewhere"] = carried
		msg += fmt.Sprintf("; only %s's tasks carry %s as a dep — `furrow ls %s-q 'depends-on:%s'` names them", side, strings.Join(carried, ", "), flag, strings.Join(carried, ","))
	}
	return msg
}

// other returns the snapshot this read is NOT scanning: the union read's other
// snapshot when the caller passed one (wider), else the archive under a live
// read or the live board under an archived one (loadOther), taken once per
// compile and only when a term needs it; nil when there is none — an in-memory
// store has no archive. A snapshot read resolves no ref there: it consults it to
// SAY where a missed ref lives (whereElse), the way `show`'s not-found hints
// at the archive, and an archived one to learn which deps are done
// (archivedDone). A union read (wider) resolves against both, findTask and
// reach reading the other snapshot's edges too, because the union promised both.
func (c *queryCompiler) other() *core.Index {
	if c.wider != nil {
		return c.wider
	}
	if !c.otherLoaded {
		c.otherLoaded = true
		c.otherIdx = c.loadOther()
	}
	return c.otherIdx
}

// idPrefix reports whether v is the id, or the start of it, in any letter
// case: an id is the same id in any case (core.Index.ResolveID), so `id:T-AB`
// reads t-abc as `show T-ABC` does.
func idPrefix(id, v string) bool {
	return len(id) >= len(v) && strings.EqualFold(id[:len(v)], v)
}

// findTask is Index.Find over the snapshot and, in a union read, the other
// snapshot too — the named task's own deps are readable wherever the union
// holds it, so `stats --since -q blocks:<live>` reaches the archived dep the
// live pass cannot match and the archive pass, reading the live task's deps
// from the other snapshot, does.
func (c *queryCompiler) findTask(id string) *core.Task {
	if t, _ := c.idx.Find(id); t != nil {
		return t
	}
	if c.wider != nil {
		if t, _ := c.wider.Find(id); t != nil {
			return t
		}
	}
	return nil
}

// edgeRefs is resolveTaskRefs for the two qualifiers that read the NAMED
// task's own deps (blocks:, ancestor-of:): every ref must be a task of this
// snapshot — or, in a union read, of the other snapshot, whose task is then
// read through findTask — because the rows and the edges of a read are its own
// snapshot's. All an archived read takes from the board is which deps are done
// (archivedDone). A ref this snapshot only carries as a
// dep is exit 2 (details.outside) saying where its edges are readable, or
// that no store holds it — on the live board, lint's dep-missing.
func (c *queryCompiler) edgeRefs(term query.Term) ([]string, error) {
	refs, err := c.resolveTaskRefs(term)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(refs))
	var outside []string
	for _, r := range refs {
		switch {
		case r.here, c.wider != nil && c.wider.Has(r.id):
			ids = append(ids, r.id)
		default:
			outside = append(outside, r.id)
		}
	}
	if len(outside) == 0 {
		return ids, nil
	}
	extra := map[string]any{"outside": outside}
	msg := fmt.Sprintf("%s: %s — not a task of this snapshot, so its own deps cannot be read here", term.Field, strings.Join(outside, ", "))
	var held, dangling []string
	o := c.other()
	for _, id := range outside {
		if o != nil && c.wider == nil && o.Has(id) {
			held = append(held, id)
		} else {
			dangling = append(dangling, id)
		}
	}
	if len(held) > 0 {
		// The hint names a read that HAS the flag: stats, next, revisit and
		// the write selectors take -q but not --archived.
		side, flag, key := "the archive", "--archived ", "archived"
		if c.archived {
			side, flag, key = "the board", "", "live"
		}
		extra[key] = held
		msg += fmt.Sprintf("; %s holds %s — `furrow ls %s-q '%s:%s'` reads its edges, `furrow show %s%s` names them", side, strings.Join(held, ", "), flag, term.Field, strings.Join(held, ","), strings.Join(held, " "), strings.TrimSuffix(" "+flag, " "))
	}
	if len(dangling) > 0 {
		lint := ""
		if !c.archived {
			lint = " (lint: dep-missing)"
		}
		msg += fmt.Sprintf("; no store holds %s — carried here as a dep only%s", strings.Join(dangling, ", "), lint)
	}
	e := &core.Error{Code: core.CodeValidation, Kind: core.KindValidation, Msg: msg}
	return nil, termErr(e, term, extra)
}

// stampTerm is termErr for a resolver that returns error: a *core.Error gets
// the term's position (and extra keys), anything else passes through.
func stampTerm(err error, term query.Term, extra map[string]any) error {
	var ce *core.Error
	if errors.As(err, &ce) {
		return termErr(ce, term, extra)
	}
	return err
}

// compileQuery parses raw -q text and binds it to a predicate over the loaded
// index. Validation faults (bad grammar, unknown field/flag, an operator on a
// non-ordered field, an unknown lane/type value, a malformed date, a ref that
// resolves to no epic/repo/task) are exit-2 errors carrying a stable kebab id
// and, where the input almost resolved, candidates. A nil predicate is
// returned only with a non-nil error; an empty query compiles to a
// match-everything predicate.
func (a *App) compileQuery(raw string, idx *core.Index, r queryRead) (taskPred, error) {
	c, err := a.bindQuery(raw, idx, r)
	if err != nil {
		return nil, err
	}
	return c.match, nil
}

// bindQuery is compileQuery for a caller that also reads the query's bodies
// ahead of the walk (queryCompiler.readAhead): the predicate is the compiler's
// match.
func (a *App) bindQuery(raw string, idx *core.Index, r queryRead) (*queryCompiler, error) {
	q, err := query.Parse(raw)
	if err != nil {
		return nil, queryParseErr(err, 0)
	}

	loadBody := r.loadBody
	if loadBody == nil {
		loadBody = a.Store.LoadBody
	}
	loadOther := r.loadOther
	if loadOther == nil {
		loadOther = func() *core.Index { return a.otherIndex(r.archived) }
	}
	loadEpics := r.loadEpics
	if loadEpics == nil {
		loadEpics = a.Store.LoadEpics
	}
	c := &queryCompiler{app: a, idx: idx, now: a.Clock.Now(), staleDays: r.staleDays, loadBody: loadBody, archived: r.archived, wider: r.wider, loadOther: loadOther, loadEpics: loadEpics}
	// Precompute shared derived state only when a term needs it.
	for _, t := range q {
		if t.Kind == query.State {
			switch t.Field {
			case "actionable", "blocked":
				if c.doneIDs == nil {
					if r.archived {
						c.doneIDs = a.archivedDone(idx, c.other())
					} else {
						c.doneIDs = a.doneSet(idx)
					}
				}
			}
		}
	}

	c.preds = make([]func(*core.Task) bool, 0, len(q))
	for i, term := range q {
		if spaced, ok := spacedOperator(q[i:]); ok {
			if err := c.missingColonErr(spaced); err != nil {
				return nil, err
			}
		}
		p, err := c.compileTerm(term)
		if err != nil {
			return nil, err
		}
		c.preds = append(c.preds, p)
	}
	return c, nil
}

// compileTerm builds one term's matcher, with Not already folded in.
func (c *queryCompiler) compileTerm(term query.Term) (func(*core.Task) bool, error) {
	a := c.app
	neg := func(base func(*core.Task) bool) func(*core.Task) bool {
		if !term.Not {
			return base
		}
		return func(t *core.Task) bool { return !base(t) }
	}

	switch term.Kind {
	case query.FreeText:
		if err := c.missingColonErr(term); err != nil {
			return nil, err
		}
		// Free text = furrow search's walk (core.FindText: title, checklist,
		// refs, body) with its default substring needle, so `-q foo` finds what
		// `furrow search foo` finds. The body is consulted only when the shard
		// fields miss. c.body records a load failure in bodyErr itself, so the
		// walk's own error is always nil here.
		needle := core.SubstringNeedle(term.Text)
		return neg(func(t *core.Task) bool {
			field, _, _ := core.FindText(t, needle, func() (string, error) { return c.body(t), nil })
			return field != ""
		}), nil

	case query.State:
		if !slices.Contains(stateVocab, term.Field) {
			return nil, termErr(unknownQueryErr(core.KindQueryUnknownFlag, "unknown is: flag "+strconv.Quote(term.Field), stateVocab), term, nil)
		}
		f := term.Field
		return neg(func(t *core.Task) bool {
			switch f {
			case "actionable":
				return a.actionable(c.idx, t, c.doneIDs, c.now)
			case "blocked":
				return len(blockedDeps(t, c.doneIDs)) > 0
			case "stale":
				return core.IsStale(*t, c.now, c.staleDays)
			case "open":
				return t.Closed == nil
			case "closed":
				return t.Closed != nil
			case "draft":
				return len(t.Repos) == 0
			case "unfiled":
				// No epic. The lint-error state, queryable so a backfill sweep is one
				// read rather than a diff of two lists.
				return t.Epic == ""
			case "unlaned":
				// lint's unknown-lane through the same predicate. lane:<lane>
				// refuses a lane outside the vocabulary, so this is the only term
				// that can name these tasks.
				return core.Unlaned(t.Lane, a.Cfg.Lanes)
			case "overdue":
				// The promised instant has passed — lint's due-overdue as a filter,
				// through the same predicate, so a query can never disagree with the
				// finding. Lane exclusions are deliberately NOT applied: `-q` filters what
				// the caller asked for (`is:overdue --lane icebox` is a legitimate audit),
				// and the lint rule is where the "which lanes nag" policy lives.
				return core.DueStateOf(t, c.now, a.loc()) == core.DueOverdue
			case "delegated":
				// Worked by a repo it does not belong to (Task.Delegated). An
				// assignee that is one of the task's own repos is a narrowing,
				// not a delegation: has:assignee-repo is the wider question.
				return t.Delegated()
			}
			return false
		}), nil

	case query.Presence:
		if !slices.Contains(presenceVocab, term.Field) {
			return nil, termErr(unknownQueryErr(core.KindQueryUnknownField, "has:/no: unknown field "+strconv.Quote(term.Field), presenceVocab), term, nil)
		}
		f := term.Field
		return neg(func(t *core.Task) bool {
			switch f {
			case "label":
				return len(t.Labels) > 0
			case "repo":
				return len(t.Repos) > 0
			case "epic":
				return t.Epic != ""
			case "value":
				return t.Value != nil
			case "effort":
				return t.Effort != nil
			case "deps":
				return len(t.Deps) > 0
			case "refs":
				return len(t.Refs) > 0
			case "checklist":
				return len(t.Checklist) > 0
			case "closed":
				return t.Closed != nil
			case "start":
				return t.Start != nil
			case "due":
				return t.Due != nil
			case "repeat":
				// The live occurrence of a series is the only task that carries
				// the rule, so has:repeat is "the recurring work on this board".
				return t.Repeat != ""
			case "follows":
				// The tasks whose dates follow an epic's day — the reschedule's
				// moving side; `has:due no:follows` and `has:start no:follows`
				// are the other side, the dates the other side or the calendar
				// fixed.
				return t.Follows != ""
			case "assignee-repo":
				// A named worker, delegated or not (is:delegated is the
				// narrower one: an assignee outside the task's own repos).
				return t.AssigneeRepo != ""
			case "body":
				// Non-whitespace body content. Note `add` seeds every body with
				// a heading, so no:body means a body someone deliberately
				// emptied, not "never written to".
				return strings.TrimSpace(c.body(t)) != ""
			}
			return false
		}), nil

	case query.Qualifier:
		return c.compileQualifier(term, neg)
	}
	return nil, &core.Error{Code: core.CodeValidation, Kind: core.KindQueryParse, Msg: "unhandled query term"}
}

// spacedOperator is the one term that the head of q spells with spaces in it:
// `value >= 3`, `value >=3`. ok is false unless the second term begins with an
// operator, which the `<` of a placeholder is not: `epic <id>` searches for that
// text. The value is left out where the third is a term of its own: a quoted
// text, or a qualifier (`due > lane:ready`; the clock in `due > 2027-01-01T09:00Z`
// makes one that names no field, and is the value).
func spacedOperator(q query.Query) (term query.Term, ok bool) {
	if len(q) < 2 || q[0].Kind != query.FreeText {
		return query.Term{}, false
	}
	op := q[1].Raw
	if !strings.ContainsRune("=<>", rune(op[0])) && !strings.HasPrefix(op, "!=") ||
		op[0] == '<' && strings.LastIndex(op, ">") > 1 {
		return query.Term{}, false
	}
	term = q[0]
	term.Raw += " " + op
	if strings.Trim(op, "!=<>") == "" && len(q) > 2 && !strings.ContainsAny(q[2].Raw, `'"`) &&
		(q[2].Kind == query.FreeText || q[2].Kind == query.Qualifier && !slices.Contains(qualifierVocab, q[2].Field)) {
		term.Raw += " " + q[2].Raw
	}
	return term, true
}

// missingColonErr refuses a bare word that spells a qualifier with `=`, `!=`, `<`
// or `>` where its colon belongs: `lane=ready`, `value>=3`. As free text it
// matched nothing at exit 0, which reads as "no task is ready". The message and
// the candidate give the same term as -q takes it, and the message the way to
// search for the text itself. nil for any other word: a quoted one, or one whose
// first half names no qualifier (`foo=bar`). A key of the board's meta counts as
// one, although no query reads it (`meta.pr:5` is refused too).
//
// The word may have spaces around its operator (spacedOperator), and stand in
// parentheses, which -q does not have and the term to write leaves out.
func (c *queryCompiler) missingColonErr(term query.Term) error {
	typed := strings.TrimLeft(term.Raw, "-")
	word, not, opened := strings.ReplaceAll(term.Raw, " ", ""), false, 0
	for ; word != "" && (word[0] == '-' || word[0] == '('); word = word[1:] {
		if word[0] == '-' {
			not = !not
		} else {
			opened++
		}
	}
	for range opened {
		word = strings.TrimSuffix(word, ")")
	}
	at := strings.IndexAny(word, "=<>")
	if at < 0 || strings.ContainsAny(word, `'"`) {
		return nil
	}
	name, value := word[:at], word[at:]
	if n, ok := strings.CutSuffix(name, "!"); ok && value[0] == '=' {
		name, not = n, !not
	} else if v, ok := strings.CutPrefix(value, "<>"); ok {
		value, not = v, !not
	}
	refuse := func(says string, candidates ...string) error {
		return termErr(unknownQueryErr(core.KindQueryParse, fmt.Sprintf("invalid query: %s (in %q)", says, term.Raw), candidates), term, nil)
	}
	name = strings.ToLower(name) // the parser folds a field's case
	for key := range c.app.Cfg.MetaKeys {
		if name == "meta."+strings.ToLower(key) {
			return refuse("no query reads meta: filter the --json rows with jq, as `furrow set --help` shows")
		}
	}
	switch {
	case isOrderedField(name):
		value = strings.TrimLeft(value, "=")
	case slices.Contains(qualifierVocab, name), name == "is", name == "has", name == "no":
		value = strings.TrimLeft(value, "=<>") // it takes no comparison
	default:
		return nil
	}
	dash := map[bool]string{true: "-"}
	says := func(fixed string) string {
		return name + " takes a colon: write " + fixed + ", or quote the word (" + dash[term.Not] + `"` + typed + `") to search for that text`
	}
	fixed := dash[not] + name + ":"
	if strings.Trim(value, "<>=") == "" {
		return refuse(says(fixed + "<value>"))
	}
	fixed += value
	return refuse(says(fixed), fixed)
}

// isOrderedField reports whether -q compares f and takes a range of it: the
// numbers and the dates.
func isOrderedField(f string) bool {
	return f == "value" || f == "effort" || f == "priority" || f == "roi" || isDateField(f)
}

func (c *queryCompiler) compileQualifier(term query.Term, neg func(func(*core.Task) bool) func(*core.Task) bool) (func(*core.Task) bool, error) {
	a := c.app
	f := term.Field
	// Validate the FIELD before the operator. Reversed, a misspelling that
	// happened to carry an operator (`updatd:>=-2w` — and the date syntax is
	// documented only with >= and .. idioms, so that is the likeliest typo)
	// fell into the ordered-field gate and was answered with `query-type` and
	// NO candidates, in a message asserting the field exists.
	if !slices.Contains(qualifierVocab, f) {
		// The colon may be the clock's: `due<2027-01-01T00:00Z`.
		if err := c.missingColonErr(term); err != nil {
			return nil, err
		}
		return nil, termErr(unknownQueryErr(core.KindQueryUnknownField, "unknown qualifier "+strconv.Quote(f), qualifierVocab), term, nil)
	}
	// Ordered fields — the ordinals and the date timestamps — take
	// comparisons/ranges; everything else is equality only. The type fault
	// carries the field's allowed operators in details (t-ehk7's unmet v1
	// acceptance line), so a front-end can offer the legal ones instead of
	// parsing them out of the message.
	if term.Op != query.Eq && !isOrderedField(f) {
		return nil, termErr(
			unknownQueryErr(core.KindQueryType, "field "+strconv.Quote(f)+" takes an equality value, not a comparison/range (only value/effort/priority/roi and created/updated/closed/start/due are ordered)", nil),
			term, map[string]any{"allowed_operators": []string{"="}})
	}

	switch f {
	case "lane":
		for _, v := range term.Values {
			if !a.Cfg.IsLane(v.Text) {
				return nil, stampTerm(a.unknownLaneErr("", v.Text), term, nil)
			}
		}
		vals := valTexts(term.Values)
		return neg(func(t *core.Task) bool { return slices.Contains(vals, t.Lane) }), nil

	case "epic":
		// An epic's members. The ref resolves as -e does (resolveEpicRefs);
		// membership is then an exact-id test.
		vals, err := c.resolveEpicRefs(term)
		if err != nil {
			return nil, err
		}
		return neg(func(t *core.Task) bool { return slices.Contains(vals, t.Epic) }), nil

	case "follows":
		// The tasks whose dates follow an epic's day. The ref resolves as -e does
		// (resolveEpicRefs) — NOT as `set --follows` does: that write also
		// demands the epic carry a day, because a date cannot follow a day never
		// declared; a read must still list the followers of an epic whose day
		// was cleared, which is exactly the `set -q 'follows:<epic>'
		// --clear-follows` the clear's own stderr note prescribes.
		vals, err := c.resolveEpicRefs(term)
		if err != nil {
			return nil, err
		}
		return neg(func(t *core.Task) bool { return slices.Contains(vals, t.Follows) }), nil

	case "label":
		// A value containing `*` is a wildcard (the v2 token reserved since v1):
		// `label:*ui*` matches any label with "ui" inside, `label:area/*` any
		// label under the prefix. `*` spans any run (including empty); matching
		// stays exact-per-label and case-sensitive, like the plain form — the
		// wildcard widens WHERE a value can match, never how letters compare.
		vals := valTexts(term.Values)
		return neg(func(t *core.Task) bool {
			for _, v := range vals {
				for _, l := range t.Labels {
					if matchWildcard(v, l) {
						return true
					}
				}
			}
			return false
		}), nil

	case "repo":
		// Resolve through the SAME strict path -r uses (resolveRepoIn over the
		// board's repo universe), so `-q repo:` cannot disagree with `-r`: an
		// ambiguous short name is exit 2 with candidates and casing folds. The
		// hand-rolled suffix match this replaces was case-SENSITIVE and had no
		// uniqueness check, so `-q repo:Furrow` answered [] where `-r Furrow`
		// resolved, and on a two-owner board a short name silently unioned across
		// both — a scoped read quietly crossing a repo boundary.
		universe := repoUniverse(c.idx, a.BoardRepos)
		resolved := make([]string, 0, len(term.Values))
		for _, v := range term.Values {
			r, err := resolveRepoIn(v.Text, "", universe)
			if err != nil {
				return nil, stampTerm(err, term, nil)
			}
			resolved = append(resolved, r)
		}
		return neg(func(t *core.Task) bool { return anyRepoMatch(t.Repos, resolved) }), nil

	case "assignee-repo":
		// The repo that works the task, resolved exactly as repo: is (and so
		// as -r and --assignee-repo are): a short name must name one known
		// repo, and the universe holds every assignee a task carries.
		universe := repoUniverse(c.idx, a.BoardRepos)
		resolved := make([]string, 0, len(term.Values))
		for _, v := range term.Values {
			r, err := resolveRepoIn(v.Text, "", universe)
			if err != nil {
				return nil, stampTerm(err, term, nil)
			}
			resolved = append(resolved, r)
		}
		return neg(func(t *core.Task) bool {
			return t.AssigneeRepo != "" && anyRepoMatch([]string{t.AssigneeRepo}, resolved)
		}), nil

	case "id":
		vals := valTexts(term.Values)
		return neg(func(t *core.Task) bool {
			for _, v := range vals {
				if idPrefix(t.ID, v) {
					return true
				}
			}
			return false
		}), nil

	case "depends-on", "blocks", "descendant-of", "ancestor-of":
		return c.compileGraphQualifier(term, neg)

	case "title":
		vals := term.Values
		return neg(func(t *core.Task) bool { return anyTextMatch(t.Title, vals, true) }), nil

	case "body":
		// The explicit opt-in to body text — loads bodies on demand (O(board)
		// reads at worst), like furrow search. Quoting does NOT flip this to
		// whole-field equality the way it does on title:: the "field" here is the
		// entire markdown document, so exact-match has no use, while quoting IS
		// how you include a space — `body:'zebra paragraph'` must stay a phrase
		// search or it has no spelling at all.
		vals := term.Values
		return neg(func(t *core.Task) bool { return anyTextMatch(c.body(t), vals, false) }), nil

	case "created", "updated", "closed", "start", "due":
		return c.compileDate(term, neg)

	case "value", "effort", "priority", "roi":
		return compileNumeric(term, neg)
	}
	// Unreachable: the vocabulary gate above already rejected an unknown field.
	// Kept as a compile-time-exhaustive backstop in case the two lists drift.
	return nil, unknownQueryErr(core.KindQueryUnknownField, "unknown qualifier "+strconv.Quote(f), qualifierVocab)
}

// compileGraphQualifier binds the four deps-edge qualifiers: depends-on and
// blocks read one edge from either side, descendant-of and ancestor-of are
// their transitive twins over the deps DAG.
func (c *queryCompiler) compileGraphQualifier(term query.Term, neg func(func(*core.Task) bool) func(*core.Task) bool) (func(*core.Task) bool, error) {
	switch term.Field {
	case "depends-on":
		// t waits on any named id (the named task blocks t) — the Deps edge
		// read from the dependent's side, Index.Dependents' membership test.
		// The ref must resolve (resolveTaskRefs); as the edge's TARGET it need
		// not be a task of this snapshot.
		refs, err := c.resolveTaskRefs(term)
		if err != nil {
			return nil, err
		}
		vals := refIDs(refs)
		return neg(func(t *core.Task) bool { return containsAny(t.Deps, vals) }), nil
	case "blocks":
		// t blocks any named id — the same edge read from the other side:
		// t ∈ X.Deps. Each named X is resolved once at compile and must be a
		// task of this snapshot, since its own deps are read (edgeRefs).
		ids, err := c.edgeRefs(term)
		if err != nil {
			return nil, err
		}
		blocked := map[string]bool{}
		for _, id := range ids {
			if x := c.findTask(id); x != nil {
				for _, d := range x.Deps {
					blocked[d] = true
				}
			}
		}
		return neg(func(t *core.Task) bool { return blocked[t.ID] }), nil
	case "descendant-of":
		// depends-on's transitive twin: t (transitively) waits on any named id —
		// X's descendants are everything DOWNSTREAM of it in the deps DAG. The
		// closure is computed once at compile (O(edges)); the root must resolve
		// and, being only pointed AT, need not be a task of this snapshot
		// (resolveTaskRefs); the named task itself is not its own descendant,
		// mirroring how depends-on:X never matches X.
		refs, err := c.resolveTaskRefs(term)
		if err != nil {
			return nil, err
		}
		set := c.reach(refIDs(refs), false)
		return neg(func(t *core.Task) bool { return set[t.ID] }), nil
	case "ancestor-of":
		// blocks' transitive twin: t is anything any named id (transitively)
		// waits on — X's ancestors are UPSTREAM, the work that must land first.
		// The root's own deps are the first hop, so it must be a task of this
		// snapshot (edgeRefs).
		ids, err := c.edgeRefs(term)
		if err != nil {
			return nil, err
		}
		set := c.reach(ids, true)
		return neg(func(t *core.Task) bool { return set[t.ID] }), nil
	}
	return nil, unknownQueryErr(core.KindQueryUnknownField, "unknown qualifier "+strconv.Quote(term.Field), qualifierVocab)
}

// compileNumeric binds an ordinal field (value/effort/priority/roi) with an
// equality, comparison, or range. An unset value/effort (and an undefined roi)
// never satisfies a comparison or range, mirroring how they sort last.
func compileNumeric(term query.Term, neg func(func(*core.Task) bool) func(*core.Task) bool) (func(*core.Task) bool, error) {
	f := term.Field
	// getVal returns the task's numeric value and whether it is defined.
	getVal := func(t *core.Task) (float64, bool) {
		switch f {
		case "value":
			if t.Value == nil {
				return 0, false
			}
			return float64(*t.Value), true
		case "effort":
			if t.Effort == nil {
				return 0, false
			}
			return float64(*t.Effort), true
		case "priority":
			return float64(t.Priority), true
		case "roi":
			if t.Value == nil || t.Effort == nil || *t.Effort <= 0 {
				return 0, false
			}
			return t.ROI(), true
		}
		return 0, false
	}

	parse := func(s string) (float64, error) {
		// ParseFloat takes "nan" and "inf" too. NaN compares false with every
		// number, so `-value:nan` would select every task.
		n, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, termErr(unknownQueryErr(core.KindQueryType, "field "+strconv.Quote(f)+" needs a number, got "+strconv.Quote(s), nil), term, nil)
		}
		return n, nil
	}

	switch term.Op {
	case query.Between:
		if err := rangeDotsErr(term); err != nil {
			return nil, err
		}
		var lo, hi float64
		haveLo, haveHi := term.Values[0].Text != "*", term.Values[1].Text != "*"
		if haveLo {
			n, err := parse(term.Values[0].Text)
			if err != nil {
				return nil, err
			}
			lo = n
		}
		if haveHi {
			n, err := parse(term.Values[1].Text)
			if err != nil {
				return nil, err
			}
			hi = n
		}
		if haveLo && haveHi && lo > hi {
			return nil, backwardRangeErr(term)
		}
		return neg(func(t *core.Task) bool {
			v, ok := getVal(t)
			if !ok {
				return false
			}
			return (!haveLo || v >= lo) && (!haveHi || v <= hi)
		}), nil
	case query.Eq:
		// Comma is OR on EVERY qualifier — the rule README and the glossary state
		// unconditionally. Parsing only Values[0] made `value:2,4` silently answer
		// with the value-2 tasks alone at exit 0, which is the one failure shape
		// this repo's read contract exists to prevent. compileDate does the same
		// loop; labels, ids and lanes always did.
		ns := make([]float64, 0, len(term.Values))
		for _, v := range term.Values {
			n, err := parse(v.Text)
			if err != nil {
				return nil, err
			}
			ns = append(ns, n)
		}
		return neg(func(t *core.Task) bool {
			v, ok := getVal(t)
			if !ok {
				return false
			}
			for _, n := range ns {
				if v == n {
					return true
				}
			}
			return false
		}), nil
	default: // Gt/Ge/Lt/Le
		n, err := parse(term.Values[0].Text)
		if err != nil {
			return nil, err
		}
		op := term.Op
		return neg(func(t *core.Task) bool {
			v, ok := getVal(t)
			if !ok {
				return false
			}
			switch op {
			case query.Gt:
				return v > n
			case query.Ge:
				return v >= n
			case query.Lt:
				return v < n
			case query.Le:
				return v <= n
			}
			return false
		}), nil
	}
}

// rangeDotsErr refuses a range written with three dots or more: it splits at the
// first two, and the rest of them would read as the end's decimal point (`2...3`
// as 2 to .3). It lives here, not in the parser, because only an ordered field
// has ranges — `title:wait...` is refused for what it is.
func rangeDotsErr(term query.Term) error {
	if end := term.Values[1]; end.Quoted || !strings.HasPrefix(end.Text, ".") {
		return nil
	}
	return termErr(unknownQueryErr(core.KindQueryType,
		"a range has two dots between its ends ("+term.Field+":A..B), and an end below 1 is written 0.5", nil), term, nil)
}

// backwardRangeErr refuses a range whose first end is past its second: it holds
// nothing on any board, and negated it holds every task. The message ends in the
// range with its ends swapped; neither a number nor a date needs the quotes it
// may have been typed with.
func backwardRangeErr(term query.Term) error {
	not := ""
	if term.Not {
		not = "-"
	}
	return termErr(unknownQueryErr(core.KindQueryType,
		"the range is backwards, so it holds nothing; write "+
			not+term.Field+":"+term.Values[1].Text+".."+term.Values[0].Text, nil), term, nil)
}

// unknownQueryErr builds an exit-2 query validation error with a stable kind
// and optional did-you-mean candidates.
func unknownQueryErr(kind, msg string, candidates []string) *core.Error {
	e := &core.Error{Code: core.CodeValidation, Kind: kind, Msg: msg}
	if len(candidates) > 0 {
		e.Candidates = append([]string(nil), candidates...)
	}
	return e
}

// termErr stamps the failing term's source position (and any extra keys) onto
// a query error's details — the binder-side half of the ParseError contract,
// so an unknown field or a type fault underlines exactly like a parse fault.
func termErr(e *core.Error, term query.Term, extra map[string]any) *core.Error {
	d := map[string]any{"term": term.Raw, "offset": term.Offset}
	for k, v := range extra {
		d[k] = v
	}
	e.Details = d
	return e
}

// withTerm stamps term onto a query error raised below the binder (a date
// scalar that did not parse), where the term was not in scope; an error that
// already carries details, or is not a query error, passes through.
func withTerm(err error, term query.Term) error {
	if ce := core.AsError(err); ce != nil && ce.Details == nil {
		return termErr(ce, term, nil)
	}
	return err
}

// valTexts projects an OR-set's texts (for the equality fields, where
// quoted-ness carries no extra meaning — quotes only protected separators).
func valTexts(vals []query.Value) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = v.Text
	}
	return out
}

// anyTextMatch matches a text field against an OR-set: a bare value is a
// case-insensitive substring (core.ContainsFold — search's matcher). With
// exactOnQuote, a quoted value ('Bug fix') means whole-field equality, still
// case-folded — quoting flips substring→exact without introducing the
// language's only case-sensitive corner. body: passes false: its "field" is a
// whole markdown document, so equality is useless there while quoting is still
// the only way to write a phrase.
func anyTextMatch(field string, vals []query.Value, exactOnQuote bool) bool {
	for _, v := range vals {
		if v.Quoted && exactOnQuote {
			if strings.EqualFold(field, v.Text) {
				return true
			}
		} else if core.ContainsFold(field, v.Text) {
			return true
		}
	}
	return false
}

// anyRepoMatch reports whether the task carries any of the ALREADY-RESOLVED
// repos. Resolution (short name -> unique owner/repo, case folding, the
// ambiguity error) happens once at compile time through resolveRepoIn, so this
// is a plain membership test and cannot drift from what -r accepts. EqualFold,
// not ==, because a hand-edited shard may carry a casing the universe entry
// does not — the same leniency resolveRepoIn applies on the way in.
func anyRepoMatch(repos, vals []string) bool {
	for _, v := range vals {
		for _, r := range repos {
			if strings.EqualFold(v, r) {
				return true
			}
		}
	}
	return false
}

// reach computes the transitive closure of the deps DAG from the named start
// ids — upstream (what they wait on, following Deps) when up, downstream (what
// waits on them, following the reversed edges) otherwise. Start ids are not in
// their own closure. A visited set makes a cycle (possible on disk; lint's
// dep-cycle owns reporting it) terminate instead of hanging the read.
func (c *queryCompiler) reach(starts []string, up bool) map[string]bool {
	// The edges are the snapshot's and, in a union read, the other snapshot's
	// too: a chain that crosses the archive (live → retired → live) is one
	// DAG to the union, and each pass then matches its own tasks.
	adj := map[string][]string{}
	edges := func(idx *core.Index) {
		for i := range idx.Tasks {
			t := &idx.Tasks[i]
			for _, d := range t.Deps {
				if up {
					adj[t.ID] = append(adj[t.ID], d)
				} else {
					adj[d] = append(adj[d], t.ID)
				}
			}
		}
	}
	edges(c.idx)
	if c.wider != nil {
		edges(c.wider)
	}
	// One closure PER start, unioned: a comma is OR, so `descendant-of:x,y`
	// is x's descendants plus y's. The single shared walk that deleted every
	// start at the end returned nothing for the commonest shape — y waiting on
	// x — because y, x's only descendant, was also a start (t-hwav). A start
	// is excluded from its OWN closure only (the named task is not its own
	// descendant, as depends-on:X never matches X); reached from another
	// start, it stays.
	// A start is walked by id, not looked up: descendant-of's root may be
	// only an edge target of this snapshot (a retired dep), and its
	// descendants are still exactly the tasks whose edges name it.
	result := map[string]bool{}
	for _, s := range starts {
		seen := map[string]bool{}
		frontier := []string{s}
		for len(frontier) > 0 {
			id := frontier[len(frontier)-1]
			frontier = frontier[:len(frontier)-1]
			for _, next := range adj[id] {
				if !seen[next] {
					seen[next] = true
					frontier = append(frontier, next)
				}
			}
		}
		delete(seen, s)
		for id := range seen {
			result[id] = true
		}
	}
	return result
}

// matchWildcard matches s against a `*`-pattern: `*` spans any run (including
// empty), everything else is literal. A pattern with no `*` is plain equality,
// so the label qualifier's exact semantics are unchanged for v1 spellings.
func matchWildcard(pattern, s string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == s
	}
	parts := strings.Split(pattern, "*")
	// Anchors: the first/last segment must sit at the string's edges.
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	if !strings.HasSuffix(s, last) {
		return false
	}
	s = s[:len(s)-len(last)]
	for _, mid := range parts[1 : len(parts)-1] {
		if mid == "" {
			continue
		}
		i := strings.Index(s, mid)
		if i < 0 {
			return false
		}
		s = s[i+len(mid):]
	}
	return true
}
