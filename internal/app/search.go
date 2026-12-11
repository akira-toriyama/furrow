package app

import (
	"strings"

	"github.com/akira-toriyama/furrow/v10/internal/core"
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
// applying the query's scope filters — the same -s/-l/-r/-n semantics as List.
// term is a case-insensitive substring, or with regex an RE2 pattern
// (core.RegexNeedle). The fields are walked by core.FindText — the walk `-q`
// free text shares — so a title, checklist-item or ref hit reports that field
// with the matched text whole (whitespace collapsed to one line) and, unless
// o.AllMatches, never reads the body; a body hit reports a windowed excerpt.
// The body scan is O(board) with no index — the same "an index is YAGNI"
// stance as Backlinks. term is required: an empty/blank term is a validation
// error, not a match-everything. A -s naming an unknown lane fails fast
// (validateLaneFilter, symmetric with List). A zero-match result is healthy
// (exit 0), never a miss.
func (a *App) Search(o QueryOpts, term string, regex bool) ([]SearchHit, error) {
	needle, err := searchNeedle(term, regex)
	if err != nil {
		return nil, err
	}
	if err := a.validateLaneFilter(o.Status); err != nil {
		return nil, err
	}
	// The index AND the body loader must come from the same store. Searching
	// the archive index with the hot store's LoadBody would match on title and
	// then silently miss (or error on) every body hit — the failure would look
	// green in any test that only searches titles.
	idx, loadBody, err := a.searchSource(o)
	if err != nil {
		return nil, err
	}
	// Compile -q once; it ANDs with the term like every other filter, and is
	// evaluated before the term so a query-excluded task never pays for a body
	// read the text match would otherwise do. The compiler's cached body
	// reader replaces the raw loader below, so a body the query already read
	// (body:/free-text terms) is never loaded a second time for the snippet
	// scan — `ls` pins one-load-per-body (TestQueryBodyLoadIsLazy) and search
	// holds the same invariant through the same cache.
	qpred, qbody, err := a.queryPredShared(o.Query, idx, queryRead{staleDays: a.Cfg.RevisitStaleDays, loadBody: loadBody, archived: o.Archived})
	if err != nil {
		return nil, err
	}
	readBody := func(t *core.Task) (string, error) { return loadBody(t.ID) }
	if qbody != nil {
		readBody = qbody
	}
	var out []SearchHit
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if !o.match(t) {
			continue
		}
		if qpred != nil {
			ok, err := qpred(t)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		read, err := bodyOnce(func() (string, error) { return readBody(t) }, o.AllMatches)
		if err != nil {
			return nil, err
		}
		field, text, err := core.FindText(t, needle, read)
		if err != nil {
			return nil, err
		}
		if field == "" {
			continue
		}
		hit := SearchHit{Task: *t, MatchedField: field, Snippet: hitSnippet(needle, field, text)}
		if o.AllMatches {
			if hit.Matches, err = core.FindAllText(t, needle, read, snippetRadius); err != nil {
				return nil, err
			}
		}
		out = append(out, hit)
		if o.Limit > 0 && len(out) >= o.Limit {
			break
		}
	}
	return out, nil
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

// bodyOnce is the body reader a search's two walks share. Without all it is
// load itself, so a shard-field hit never reads the body. With all, the body
// is read here, once, for both walks: every candidate pays that read anyway,
// a miss in the first walk and a hit in the second.
func bodyOnce(load func() (string, error), all bool) (func() (string, error), error) {
	if !all {
		return load, nil
	}
	b, err := load()
	if err != nil {
		return nil, err
	}
	return func() (string, error) { return b, nil }, nil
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

// EpicSearchOpts filters `epic search`. Label and Repo are `epic ls`'s
// filters; Epics are -e's references, each resolved as `epic show` resolves
// one.
type EpicSearchOpts struct {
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
// archived and a decision recorded in a closed box is still the record. An
// unresolvable -e reference is exit 2 with the candidates, never an empty
// result. No row cap: the caller slices -n off the full result, as `epic ls`
// does, so the cap note needs no second read.
func (a *App) EpicSearch(o EpicSearchOpts, term string, regex bool) ([]EpicSearchHit, error) {
	needle, err := searchNeedle(term, regex)
	if err != nil {
		return nil, err
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	var only map[string]bool
	if len(o.Epics) > 0 {
		only = make(map[string]bool, len(o.Epics))
		for _, ref := range o.Epics {
			id, err := a.resolveEpicIn(ref, epics)
			if err != nil {
				return nil, err
			}
			only[id] = true
		}
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	var out []EpicSearchHit
	for _, it := range a.epicListIn(epics, idx, EpicQueryOpts{All: true, Label: o.Label, Repo: o.Repo}) {
		if only != nil && !only[it.Epic.ID] {
			continue
		}
		id := it.Epic.ID
		read, err := bodyOnce(func() (string, error) { return a.Store.LoadBody(id) }, o.AllMatches)
		if err != nil {
			return nil, err
		}
		field, text, err := core.FindEpicText(&it.Epic, needle, read)
		if err != nil {
			return nil, err
		}
		if field == "" {
			continue
		}
		hit := EpicSearchHit{Item: it, MatchedField: field, Snippet: hitSnippet(needle, field, text)}
		if o.AllMatches {
			if hit.Matches, err = core.FindAllEpicText(&it.Epic, needle, read, snippetRadius); err != nil {
				return nil, err
			}
		}
		out = append(out, hit)
	}
	return out, nil
}

// searchSource returns the index to scan and the body loader that goes with it.
// They are returned together on purpose: `--archived` has to switch BOTH, and
// switching only the index is the bug this signature makes impossible — a title
// hit would still look right while every body hit read the wrong store.
func (a *App) searchSource(o QueryOpts) (*core.Index, func(string) (string, error), error) {
	if !o.Archived {
		idx, err := a.load()
		return idx, a.Store.LoadBody, err
	}
	arc, idx, err := a.archiveLoad()
	if err != nil {
		return nil, nil, err
	}
	return idx, arc.LoadBody, nil
}
