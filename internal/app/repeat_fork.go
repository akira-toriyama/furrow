// The write-time half of "one live task carries a series": the guard a set
// that binds a rule asks, and the refusal it words. lint's repeat-fork
// (lintRepeatForks) is the other half, and the net under everything this one
// does not see.

package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// forkGuard is what a write that binds a rule asks about each task it binds
// onto: would the bind leave the task's series on two tasks? A close hands the
// rule to the occurrence it mints, so a series is a CHAIN of `previous:`
// back-links with the rule on one open task of it; a second holder mints its
// own next occurrence on its close and nothing joins the two again (t-08ee:
// close, reopen, `set --repeat`, close — exit 0 at every step, a clean lint).
//
// Three things are refused, each in the task's own chain only:
//   - a live carrier (liveSeries) BELOW the task — the reopened predecessor;
//   - a live carrier ABOVE it — the occurrence whose rule was dropped while
//     its predecessor took one back;
//   - another row of the SAME write above it, when neither holds the rule
//     yet: both would end holding it.
//
// The chain is read UPWARD only, one body read per link. Nothing stores where
// a rule went (handedOnTo), and the stamp that walk goes down by, `closed`, is
// cleared by a reopen — the state the fork is made from. So "below the task"
// is answered by climbing from each live carrier, and "above" by climbing from
// the task. Both climbs are bounded by `created`, which an occurrence takes
// from its predecessor's close and no write moves: a carrier is climbed while
// its links are not older than the task, the task while its links are not
// older than every other carrier (or row). The carriers' climbs are kept
// between asks and only ever extended (floor), so a write or a preview climbs
// each carrier once however many rows it holds; tasks is the index by id for
// the same reason — a scan per step made a 100-row preview cost minutes.
//
// The carriers are taken when the guard is built, before the write's first
// row: a row that closes consumes its rule into an occurrence the index does
// not hold until the flush, and a later row asking the index as that row left
// it would find no carrier.
//
// What the guard does NOT see is lint's to report, on its next run and not as
// a note on the write (the note a write prints runs the index-only rules, and
// repeat-fork reads bodies):
//   - two occurrences of one predecessor — siblings, cousins: neither is in
//     the other's chain. A close that mints is not judged here at all;
//   - a chain that passes through an archived task: a write reads the hot
//     store alone, as handedOnTo does;
//   - a link whose `created` runs behind its predecessor's (two machines'
//     clocks, a hand-edited stamp);
//   - a chain `rm --force` cut: it rewrites the removed task's links to plain
//     text, and lint cannot join what is no longer a link either.
//
// And a hand-written `previous: [[<id>]]` first line is BELIEVED, here and in
// lint: a consumed rule leaves no trace on the predecessor's shard to check
// the claim against.
type forkGuard struct {
	tasks    map[string]*core.Task // only `created` is read through it
	previous func(id string) string
	carriers []*carrierClimb
	live     map[string]*core.Task // the carriers as the write found them
	under    map[string][]string   // task -> the carriers climbed past it
	climbed  bool
	floor    time.Time // every carrier is climbed down to links this old
	rows     map[string]bool
	oldest   struct{ carrier, row oldestTwo }
}

// carrierClimb is one live carrier and how far up its chain the guard has
// read: at is the task whose link comes next, "" once the chain ran out.
type carrierClimb struct {
	task core.Task
	at   string
	seen map[string]bool
}

// oldestTwo keeps the two oldest `created` of a set of tasks, so the oldest
// member OTHER than a given one is answered without a pass per ask.
type oldestTwo struct {
	id            string
	first, second time.Time
	n             int
}

func (o *oldestTwo) add(id string, at time.Time) {
	switch {
	case o.n == 0:
		o.id, o.first = id, at
	case at.Before(o.first):
		o.id, o.first, o.second = id, at, o.first
	case o.n == 1 || at.Before(o.second):
		o.second = at
	}
	o.n++
}

func (o *oldestTwo) other(id string) (time.Time, bool) {
	switch {
	case o.n == 0, o.n == 1 && o.id == id:
		return time.Time{}, false
	case o.id == id:
		return o.second, true
	}
	return o.first, true
}

// forkGuardFor builds the guard for a set that binds a rule onto rows (ids;
// one that names no task is the caller's not-found); nil for a set that binds
// none, which clash answers with nothing.
func (a *App) forkGuardFor(idx *core.Index, o SetOpts, rows []string) *forkGuard {
	if o.Repeat == nil {
		return nil
	}
	pool := &seriesPool{idx: idx, loadBody: a.Store.LoadBody}
	g := &forkGuard{
		tasks:    make(map[string]*core.Task, len(idx.Tasks)),
		previous: pool.previousOf,
		live:     map[string]*core.Task{},
		under:    map[string][]string{},
		rows:     make(map[string]bool, len(rows)),
	}
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		g.tasks[t.ID] = t
		if liveSeries(t) {
			c := &carrierClimb{task: *t, at: t.ID}
			g.carriers = append(g.carriers, c)
			g.live[t.ID] = &c.task
			g.oldest.carrier.add(t.ID, t.Created)
		}
	}
	for _, id := range rows {
		if t := g.tasks[id]; t != nil && !g.rows[id] {
			g.rows[id] = true
			g.oldest.row.add(id, t.Created)
		}
	}
	return g
}

// seriesClash is what stands in the way of a rule on one task: the live
// carriers in its chain (above says the only one sits above it), or, with
// none, another row of the write further up the chain.
type seriesClash struct {
	carriers []string
	above    bool
	row      string
}

func (c seriesClash) any() bool { return len(c.carriers) > 0 || c.row != "" }

// clash judges one task. Only its id and `created` are read, so a listing's
// copy of the task asks as well as the index's own, and a task the write has
// already edited as well as an untouched one.
func (g *forkGuard) clash(x *core.Task) seriesClash {
	if g == nil {
		return seriesClash{}
	}
	c := seriesClash{carriers: g.downstream(x)}
	up, row := g.upstream(x)
	switch {
	case up != "":
		c.above = len(c.carriers) == 0
		c.carriers = append(c.carriers, up)
	case len(c.carriers) == 0:
		c.row = row
	}
	return c
}

// downstream returns the live carriers whose chains lead up to x, in the
// index's order.
func (g *forkGuard) downstream(x *core.Task) []string {
	g.climbTo(x.Created)
	var out []string
	for _, id := range g.under[x.ID] {
		if id != x.ID {
			out = append(out, id)
		}
	}
	return out
}

// climbTo extends every carrier's climb to the links created at or after
// bound; a bound the climbs have already reached costs nothing.
func (g *forkGuard) climbTo(bound time.Time) {
	if g.climbed && !bound.Before(g.floor) {
		return
	}
	g.climbed, g.floor = true, bound
	for _, c := range g.carriers {
		if c.task.Created.Before(bound) {
			continue
		}
		for c.at != "" {
			prev := g.previous(c.at)
			p := g.tasks[prev]
			if p == nil || prev == c.task.ID || c.seen[prev] {
				c.at = ""
				break
			}
			if p.Created.Before(bound) {
				break
			}
			if c.seen == nil {
				c.seen = map[string]bool{}
			}
			c.seen[prev] = true
			g.under[prev] = append(g.under[prev], c.task.ID)
			c.at = prev
		}
	}
}

// upstream climbs x's own chain to the first task that is a live carrier or
// another row of the write, and says which; "" for both when the chain holds
// neither as far up as either could be.
func (g *forkGuard) upstream(x *core.Task) (carrier, row string) {
	// Rows are judged against each other only when neither holds the rule
	// yet: a row that is a live carrier is the task the rule belongs on, and
	// the row above it is refused for standing above a carrier.
	asRow := g.rows[x.ID] && g.live[x.ID] == nil
	bound, ok := g.oldest.carrier.other(x.ID)
	if rb, rok := g.oldest.row.other(x.ID); rok && asRow && (!ok || rb.Before(bound)) {
		bound, ok = rb, true
	}
	if !ok || x.Created.Before(bound) {
		return "", ""
	}
	seen := map[string]bool{x.ID: true}
	for at := x.ID; ; {
		prev := g.previous(at)
		p := g.tasks[prev]
		if p == nil || seen[prev] || p.Created.Before(bound) {
			return "", ""
		}
		if g.live[prev] != nil {
			return prev, ""
		}
		if asRow && g.rows[prev] {
			return "", prev
		}
		seen[prev] = true
		at = prev
	}
}

// seriesForkErr refuses a rule (spec, as typed; the write has already bound
// it onto t, so it compiles) when t's series would run on two tasks, naming
// what stands in the way and the writes that settle it.
//
// A printed command must not be one furrow refuses in turn. The set on the
// holder is printed only when the rule can be bound from the HOLDER's due —
// asked of bindRepeat itself on a copy, so the answer is the refusal that set
// would get — and otherwise its reason is given in the command's place.
// Removing the holder is offered only when it is t's own occurrence (further
// down, the tasks between link to each other) and carries its own condition:
// whether another body links to the occurrence is not read here.
func (a *App) seriesForkErr(g *forkGuard, t *core.Task, spec string) error {
	c := g.clash(t)
	switch {
	case !c.any():
		return nil
	case c.row != "":
		return core.Validationf(t.ID, "tasks %s and %s are one series — %s is further up %s's chain of `previous:` links — and this write would leave a repeat rule on both, each minting its own next occurrence; bind the rule on one of them",
			c.row, t.ID, c.row, t.ID)
	case len(c.carriers) > 1:
		return core.Validationf(t.ID, "task %s's series already runs on %d open tasks of its chain (%s), each holding a repeat rule — a fork, and a rule here would add to it; `furrow lint --code repeat-fork` names the ways out",
			t.ID, len(c.carriers), strings.Join(c.carriers, ", "))
	}
	holder, where := c.carriers[0], "down"
	if c.above {
		where = "up"
	}
	msg := fmt.Sprintf("task %s's series already runs on %s, an open task further %s it that holds the repeat rule, so a rule here would fork the series — two tasks, each minting its own next occurrence; ", t.ID, holder, where)
	scratch := *g.live[holder]
	if err := a.bindRepeat(holder, &scratch, spec); err == nil {
		msg += fmt.Sprintf("change the rule where the series lives: `furrow set %s --repeat %s`", holder, shellWord(spec))
	} else {
		why := err.Error()
		var ce *core.Error
		if errors.As(err, &ce) {
			why = ce.Msg
		}
		msg += fmt.Sprintf("the rule changes where the series lives, on %s, and this one cannot be bound there (%s), so no command is printed for it", holder, why)
	}
	switch {
	case c.above:
		msg += fmt.Sprintf(" — or, if the series should run from %s instead, drop the rule there first: `furrow set %s --clear-repeat`", t.ID, holder)
	case g.previous(holder) == t.ID:
		msg += fmt.Sprintf(" — or, if the series should run from %s again, remove that occurrence first: `furrow rm %s --yes` (refused while another body links to %s)", t.ID, holder, holder)
	}
	return core.Validationf(t.ID, "%s", msg)
}

// SeriesClash is why a row of a `set --repeat` selection would be refused for
// its series: the task in its way — the live carrier above or below it, or
// (Row) another row of the same selection further up its chain.
type SeriesClash struct {
	With string
	Row  bool
}

// SetSeriesClashes returns, by id, the rows of a selection the apply would
// refuse with seriesForkErr, so the preview marks them instead of promising
// the write. Nil for a set that binds no rule, and for a board that cannot be
// loaded (the apply reports that).
func (a *App) SetSeriesClashes(tasks []core.Task, o SetOpts) map[string]SeriesClash {
	if o.Repeat == nil || len(tasks) == 0 {
		return nil
	}
	idx, err := a.load()
	if err != nil {
		return nil
	}
	g := a.forkGuardFor(idx, o, taskIDsOf(tasks))
	out := map[string]SeriesClash{}
	for i := range tasks {
		switch c := g.clash(&tasks[i]); {
		case c.row != "":
			out[tasks[i].ID] = SeriesClash{With: c.row, Row: true}
		case c.any():
			out[tasks[i].ID] = SeriesClash{With: c.carriers[0]}
		}
	}
	return out
}

func taskIDsOf(tasks []core.Task) []string {
	ids := make([]string, len(tasks))
	for i := range tasks {
		ids[i] = tasks[i].ID
	}
	return ids
}

// shellWord spells a value as one shell word for a command a message prints:
// bare when it is plainly one already, double-quoted otherwise.
func shellWord(s string) string {
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_,.:+", r)
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !plain(r) }) {
		return s
	}
	return strconv.Quote(s)
}
