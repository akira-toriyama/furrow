package app

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/query"
)

// The date qualifiers (created/updated/closed/start/due) — the -q
// generalization of stats' --since/--until. Every scalar is bound to an inclusive
// INTERVAL of instants at compile time, which is what makes a bare day and a
// comparison compose without a special case:
//
//	created:2026-07-01        — inside that whole (UTC) day
//	created:>2026-07-01       — strictly AFTER the day (not later the same day)
//	updated:>=-2w             — within the last two weeks (a relative offset)
//	closed:2026-07-01..-1d    — range, ends inclusive; * = an open end
//
// A nil closed/start/due satisfies NO comparison (existence is has:/no:'s
// job), and a negated term therefore INCLUDES the unset — `-closed:<2026-01-01`
// keeps the still-open tasks, matching how negation treats unset estimates.
//
// A bare day is a UTC day for the three machine stamps and the BOARD's calendar
// day for `start` and `due` — see parseDateScalar. That is not an inconsistency
// to tidy away: those two are the dates a human types (`--due 2026-08-04` binds
// the end of that day in the board's calendar), so a UTC day would make
// `-q due:2026-08-04` unable to find what `--due 2026-08-04` had just written.

// dateBound is one date scalar as an inclusive [lo, hi] instant interval: a
// bare YYYY-MM-DD covers its whole UTC day (hi = 23:59:59, the last whole
// second furrow ever stamps — the same convention as stats --until); an RFC3339
// instant and a relative offset are a single instant (lo == hi). rel marks a
// relative offset, which equality rejects (see compileDate).
type dateBound struct {
	lo, hi time.Time
	rel    bool
}

// parseDateScalar binds one date scalar at compile time. Three spellings:
// YYYY-MM-DD (a whole day — UTC for the machine stamps, the board's calendar day
// for `start` and `due`, see below), RFC3339 (an exact instant), and a signed
// relative offset ±N{m,h,d,w} from now — JQL's units, where m is MINUTES, not
// months ("-2w" = two weeks ago). Anything else is exit 2 (query-type).
func (c *queryCompiler) parseDateScalar(field, s string) (dateBound, error) {
	if off, ok := parseOffset(s); ok {
		if off.secs > maxQueryOffsetDays*secsPerDay || off.secs < -maxQueryOffsetDays*secsPerDay {
			return dateBound{}, unknownQueryErr(core.KindQueryType,
				fmt.Sprintf("field %q: the offset %q is past the %d days (about 292 years) an offset reaches in a query; write the date itself (YYYY-MM-DD)", field, s, maxQueryOffsetDays), nil)
		}
		i := off.from(c.now)
		return dateBound{lo: i, hi: i, rel: true}, nil
	}
	if d, err := time.Parse("2006-01-02", s); err == nil {
		// `start` and `due` are the dates a HUMAN authors, in wall clock, through
		// this same CLI (`--due 2026-08-04` = the end of that day in the board's calendar). A
		// UTC day here would mean `-q due:2026-08-04` could not find what `--due
		// 2026-08-04` had just written — the tool disagreeing with itself — so a bare
		// day for these fields is the board's calendar day. The machine stamps
		// (created/updated/closed) stay UTC days: nobody types those.
		if isCalendarField(field) {
			loc := c.app.loc()
			y, mo, dd := d.Date()
			return dateBound{
				// dayStart, not a midnight: a zone that skips its own midnight
				// resolves that construction onto the day before, and the window
				// then admits (and `<` then excludes) a task promised for it.
				lo: dayStart(y, mo, dd, loc),
				hi: dayEnd(y, mo, dd, loc),
			}, nil
		}
		return dateBound{lo: d, hi: d.Add(24*time.Hour - time.Second)}, nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		u := ts.UTC()
		return dateBound{lo: u, hi: u}, nil
	}
	return dateBound{}, unknownQueryErr(core.KindQueryType,
		"field "+strconv.Quote(field)+" needs a date (YYYY-MM-DD, RFC3339, or a relative offset like -2w), got "+strconv.Quote(s), nil)
}

const secsPerDay = 24 * 60 * 60

// maxQueryOffsetDays bounds an offset in a -q date, far past any stamp a board
// holds. It is the reach of a time.Duration, which these offsets once were.
const maxQueryOffsetDays = 106751

// maxOffsetSecs is where a relOffset stops counting: some 36 billion years, past
// every year a date can hold and short of what an int64 of seconds can add.
const maxOffsetSecs = 1 << 60

// relOffset is a signed relative offset ±N{m,h,d,w}. In whole seconds, not a
// time.Duration, whose nanoseconds end at ~292 years: a longer offset is still
// one, and the date it reaches may be one a shard can hold.
type relOffset struct {
	secs int64
	// calendar marks the d and w units, which `--due-shift` counts in calendar
	// days; every other reader takes a day as 24 hours.
	calendar bool
}

// tooFar reports an offset past maxOffsetSecs, held there: it reaches no year
// that can be named.
func (o relOffset) tooFar() bool { return o.secs >= maxOffsetSecs || o.secs <= -maxOffsetSecs }

// from is t moved by the offset, a day being 24 hours.
func (o relOffset) from(t time.Time) time.Time {
	return time.Unix(t.Unix()+o.secs, int64(t.Nanosecond())).In(t.Location())
}

// days is a calendar offset's count of days.
func (o relOffset) days() int { return int(o.secs / secsPerDay) }

// parseOffset reads the ±N{m,h,d,w} spelling. The sign is required — an unsigned
// "2w" is not a date. ok=false means "not an offset" (the caller tries the
// absolute forms next), never an error.
func parseOffset(s string) (relOffset, bool) {
	if len(s) < 3 || (s[0] != '-' && s[0] != '+') {
		return relOffset{}, false
	}
	var unit int64
	calendar := false
	switch s[len(s)-1] {
	case 'm':
		unit = 60
	case 'h':
		unit = 60 * 60
	case 'd':
		unit, calendar = secsPerDay, true
	case 'w':
		unit, calendar = 7*secsPerDay, true
	default:
		return relOffset{}, false
	}
	// Digits only between the sign and the unit: strconv.Atoi takes a sign of
	// its own, so `++7d` read as +7d and `-+7d` as -7d — a typo that silently
	// inverted the direction of a write, first seen as a bulk `--due-shift`.
	if s[1] < '0' || s[1] > '9' {
		return relOffset{}, false
	}
	// A count past int64 comes back as its maximum, which is tooFar like any
	// other the unit would carry past the limit.
	n, err := strconv.ParseInt(s[1:len(s)-1], 10, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return relOffset{}, false
	}
	secs := int64(maxOffsetSecs)
	if n < maxOffsetSecs/unit {
		secs = n * unit
	}
	if s[0] == '-' {
		secs = -secs
	}
	return relOffset{secs, calendar}, true
}

// compileDate binds a date qualifier (created/updated/closed/start/due) with an
// equality (day/instant membership, comma = OR), comparison, or range. All
// values are parsed at compile time, so a malformed date fails the read before
// a single task is matched.
func (c *queryCompiler) compileDate(term query.Term, neg func(func(*core.Task) bool) func(*core.Task) bool) (func(*core.Task) bool, error) {
	f := term.Field
	getTime := func(t *core.Task) (time.Time, bool) {
		switch f {
		case "created":
			return t.Created, true
		case "updated":
			return t.Updated, true
		case "closed":
			if t.Closed == nil {
				return time.Time{}, false
			}
			return *t.Closed, true
		case "start":
			if t.Start == nil {
				return time.Time{}, false
			}
			return *t.Start, true
		case "due":
			if t.Due == nil {
				return time.Time{}, false
			}
			return *t.Due, true
		}
		return time.Time{}, false
	}

	switch term.Op {
	case query.Between:
		// A..B inclusive: the interval spans A's start to B's end; * = open.
		if err := rangeDotsErr(term); err != nil {
			return nil, err
		}
		var lo, hi dateBound
		haveLo, haveHi := term.Values[0].Text != "*", term.Values[1].Text != "*"
		if haveLo {
			b, err := c.parseDateScalar(f, term.Values[0].Text)
			if err != nil {
				return nil, withTerm(err, term)
			}
			lo = b
		}
		if haveHi {
			b, err := c.parseDateScalar(f, term.Values[1].Text)
			if err != nil {
				return nil, withTerm(err, term)
			}
			hi = b
		}
		// Which of a date and an offset comes first changes with the day, so a
		// range of the two that holds nothing today is no mistake in the query.
		if haveLo && haveHi && lo.rel == hi.rel && lo.lo.After(hi.hi) {
			return nil, backwardRangeErr(term)
		}
		return neg(func(t *core.Task) bool {
			v, ok := getTime(t)
			if !ok {
				return false
			}
			return (!haveLo || !v.Before(lo.lo)) && (!haveHi || !v.After(hi.hi))
		}), nil

	case query.Eq:
		// Membership in any listed day/instant (comma = OR). A relative offset
		// is a bare instant, and "equals an instant to the second" is never
		// what anyone means — reject it and name the fix.
		bounds := make([]dateBound, 0, len(term.Values))
		for _, v := range term.Values {
			b, err := c.parseDateScalar(f, v.Text)
			if err != nil {
				return nil, withTerm(err, term)
			}
			if b.rel {
				return nil, termErr(unknownQueryErr(core.KindQueryType,
					"a relative date offset needs a comparison or range (e.g. "+f+":>="+v.Text+"), not a bare equality", nil), term, nil)
			}
			bounds = append(bounds, b)
		}
		return neg(func(t *core.Task) bool {
			v, ok := getTime(t)
			if !ok {
				return false
			}
			for _, b := range bounds {
				if !v.Before(b.lo) && !v.After(b.hi) {
					return true
				}
			}
			return false
		}), nil

	default: // Gt/Ge/Lt/Le — interval-aware, so a bare day behaves as a whole day.
		b, err := c.parseDateScalar(f, term.Values[0].Text)
		if err != nil {
			return nil, withTerm(err, term)
		}
		op := term.Op
		return neg(func(t *core.Task) bool {
			v, ok := getTime(t)
			if !ok {
				return false
			}
			switch op {
			case query.Gt:
				return v.After(b.hi) // strictly after the whole day/instant
			case query.Ge:
				return !v.Before(b.lo) // on/after its start
			case query.Lt:
				return v.Before(b.lo) // strictly before its start
			case query.Le:
				return !v.After(b.hi) // on/before its end
			}
			return false
		}), nil
	}
}
