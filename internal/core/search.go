package core

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// ContainsFold reports whether term occurs in text as a case-insensitive
// substring. An empty term never matches — search requires a needle, so
// "matches everything" is deliberately not representable here (the app rejects
// an empty term before ever calling this).
//
// Its answer is strings.Contains(strings.ToLower(text), strings.ToLower(term))
// for every text and term, and it is computed without the lowered copy of
// text: a search of a board's bodies made one of every body, tens of megabytes
// for each term. strings.ToLower lowers rune by rune, so the lowered term is in
// the lowered text exactly where a run of text's runes lowers to the term's,
// rune for rune. The walk looks for each rune that lowers to the term's first
// (lowersTo) and compares the runes after it.
func ContainsFold(text, term string) bool {
	if term == "" {
		return false
	}
	lower := strings.ToLower(term)
	if strings.ContainsRune(lower, utf8.RuneError) {
		// A byte of text that is not UTF-8 lowers to U+FFFD too, and the walk
		// below finds a rune by its own bytes.
		return strings.Contains(strings.ToLower(text), lower)
	}
	first, width := utf8.DecodeRuneInString(lower)
	rest := lower[width:]
	if unicode.ToLower(first) == first && foldsAfter(text, string(first), rest) {
		return true
	}
	for _, r := range lowersTo()[first] {
		if foldsAfter(text, string(r), rest) {
			return true
		}
	}
	return false
}

// lowersTo maps a rune to the other runes unicode.ToLower turns into it: K and
// the Kelvin sign for k. A rune outside unicode.CaseRanges lowers to itself, so
// the ranges hold every one. Built on the first search of a process.
var lowersTo = sync.OnceValue(func() map[rune][]rune {
	m := map[rune][]rune{}
	for _, cr := range unicode.CaseRanges {
		for r := rune(cr.Lo); r <= rune(cr.Hi); r++ {
			if l := unicode.ToLower(r); l != r {
				m[l] = append(m[l], r)
			}
		}
	}
	return m
})

// foldsAfter reports whether text holds head, a rune as it is written, with
// runes after it that lower to rest's.
func foldsAfter(text, head, rest string) bool {
	for {
		i := strings.Index(text, head)
		if i < 0 {
			return false
		}
		text = text[i+len(head):]
		if lowersToPrefix(text, rest) {
			return true
		}
	}
}

// lowersToPrefix reports whether text begins with runes that lower to lower's,
// rune for rune. lower holds no U+FFFD, so a byte of text that is not UTF-8,
// which lowers to one, ends the comparison as it would in the lowered text.
func lowersToPrefix(text, lower string) bool {
	for len(lower) > 0 {
		if len(text) == 0 {
			return false
		}
		if c, l := text[0], lower[0]; c < utf8.RuneSelf && l < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != l {
				return false
			}
			text, lower = text[1:], lower[1:]
			continue
		}
		r, rw := utf8.DecodeRuneInString(text)
		l, lw := utf8.DecodeRuneInString(lower)
		if unicode.ToLower(r) != l {
			return false
		}
		text, lower = text[rw:], lower[lw:]
	}
	return true
}

// window renders runes[start:end] with at most radius runes of context on each
// side as one line: whitespace runs collapse to one space, boundary whitespace
// is trimmed, and an ellipsis marks each truncated end.
func window(runes []rune, start, end, radius int) string {
	if radius < 0 {
		radius = 0
	}
	if start > len(runes) {
		start = len(runes)
	}
	if end > len(runes) {
		end = len(runes)
	}
	lo, hi := start-radius, end+radius
	prefix, suffix := "", ""
	if lo <= 0 {
		lo = 0
	} else {
		prefix = "…"
	}
	if hi >= len(runes) {
		hi = len(runes)
	} else {
		suffix = "…"
	}
	return prefix + strings.Join(strings.Fields(string(runes[lo:hi])), " ") + suffix
}

// Needle is what a text search looks for: a case-insensitive substring (the
// default, and the only form `-q` free text takes) or an RE2 pattern
// (`search --regex`). Build one with SubstringNeedle or RegexNeedle; neither
// matches the empty string.
type Needle struct {
	term string
	re   *regexp.Regexp
}

// SubstringNeedle looks for term as a case-insensitive substring
// (ContainsFold). An empty term matches nothing.
func SubstringNeedle(term string) Needle { return Needle{term: term} }

// RegexNeedle compiles pattern as RE2, case-insensitive unless the pattern
// clears the flag itself (`(?-i)`), so --regex folds case as the substring
// default does. Matching runs on the raw field text: `.` stops at a newline and
// `(?m)` makes ^/$ line anchors. A pattern that matches the empty string is
// refused, as the empty term is: it matches every field of every task or epic.
// A pattern that merely matches almost everything (`\b`, `.`) is the caller's
// query, as a one-letter substring is.
func RegexNeedle(pattern string) (Needle, error) {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		// The parser quotes the flag-prefixed expression; the caller wrote the
		// pattern without it, so the message names the fault on their spelling.
		msg := err.Error()
		if se, ok := errors.AsType[*syntax.Error](err); ok {
			msg = fmt.Sprintf("%s: `%s`", se.Code, strings.TrimPrefix(se.Expr, "(?i)"))
		}
		return Needle{}, Validationf("", "--regex %q is not an RE2 pattern: %s", pattern, msg)
	}
	if re.MatchString("") {
		return Needle{}, Validationf("", "--regex %q matches the empty string, so it would match everything — anchor it to at least one character", pattern)
	}
	return Needle{re: re}, nil
}

// In reports whether the needle occurs in text.
func (n Needle) In(text string) bool {
	if n.re != nil {
		return n.re.MatchString(text)
	}
	return ContainsFold(text, n.term)
}

// Snippet is the one-line excerpt around the needle's first occurrence in text,
// in text's own casing. The match is located on the RAW text, as In finds it (a
// line anchor, and a term that holds a newline or a run of spaces, need the
// white space as written), and only then mapped into the whitespace-collapsed
// text, where context is counted: a regex hit and a substring hit on the same
// body read alike. A regex match longer than the two context windows is cut at
// that length so `.*` cannot turn the excerpt into the whole body (at radius 0
// the match is shown whole). "" when the needle does not occur.
func (n Needle) Snippet(text string, radius int) string {
	locs := n.locate(text, 1)
	if len(locs) == 0 {
		return ""
	}
	return excerpt(text, locs[0][0], locs[0][1], radius, n.re != nil)
}

// excerpt is the window Snippet draws around text[start:end] (byte offsets at
// rune starts): context counted in the whitespace-collapsed text and, with
// capLong, a match longer than the two context windows cut at that length.
func excerpt(text string, start, end, radius int, capLong bool) string {
	runes, at := collapseIndexed(text)
	s, e := at[start], at[end]
	if capLong && radius > 0 && e-s > 2*radius {
		e = s + 2*radius
	}
	return window(runes, s, e, radius)
}

// locate returns the [start, end) byte offsets in text of the needle's first
// limit matches (every match when limit < 0), leftmost first and
// non-overlapping, under In's own matching: the regex on the raw text, the
// substring under ContainsFold's strings.ToLower on both sides. ToLower maps
// rune for rune, so an offset found in the lowered text names the same rune of
// text even where a rune's lowered form has another byte length.
func (n Needle) locate(text string, limit int) [][2]int {
	if n.re != nil {
		locs := n.re.FindAllStringIndex(text, limit)
		out := make([][2]int, len(locs))
		for i, l := range locs {
			out[i] = [2]int{l[0], l[1]}
		}
		return out
	}
	if n.term == "" {
		return nil
	}
	lower, term := strings.ToLower(text), strings.ToLower(n.term)
	orig := make([]int, len(lower)+1) // a rune start in lower -> the same rune's start in text
	lb := 0
	for ob := range text {
		orig[lb] = ob
		_, w := utf8.DecodeRuneInString(lower[lb:])
		lb += w
	}
	orig[len(lower)] = len(text)
	var out [][2]int
	for i := 0; limit < 0 || len(out) < limit; {
		j := strings.Index(lower[i:], term)
		if j < 0 {
			break
		}
		s, e := i+j, i+j+len(term)
		out = append(out, [2]int{orig[s], orig[e]})
		i = e
	}
	return out
}

// collapseIndexed is strings.Join(strings.Fields(text), " ") as runes, plus,
// for every rune-start byte offset of text and for len(text), the index in
// those runes where that byte's content lands (a whitespace byte maps to where
// the run's single space, if any, sits).
func collapseIndexed(text string) ([]rune, []int) {
	runes := make([]rune, 0, len(text))
	at := make([]int, len(text)+1)
	gap := false
	for i, r := range text {
		if unicode.IsSpace(r) {
			at[i] = len(runes)
			gap = len(runes) > 0
			continue
		}
		if gap {
			runes = append(runes, ' ')
			gap = false
		}
		at[i] = len(runes)
		runes = append(runes, r)
	}
	at[len(text)] = len(runes)
	return runes, at
}

// The fields a text search reads, named by their shard JSON keys — the values
// search and epic search report as matched_field.
const (
	FieldTitle     = "title"
	FieldChecklist = "checklist"
	FieldRefs      = "refs"
	FieldGoal      = "goal"
	FieldMeta      = "meta"
	FieldBody      = "body"
)

// FindText returns the first field of t that holds n, in the order title, each
// checklist item, each ref, body, together with the text that matched: the
// title, the one item or ref, or the whole body. The three shard fields are
// tried first so a hit there never calls body. field "" means no match. This is
// the one walk behind both `search` and `-q` free text, so the two can never
// disagree about which tasks a term reaches.
func FindText(t *Task, n Needle, body func() (string, error)) (field, text string, err error) {
	return findFirst(taskTexts(t), n, body)
}

// FindEpicText is FindText for an epic: the first field of e that holds n, in
// the order title, goal, each meta entry, body, with the text that matched —
// the title, the goal, the one entry as its `key=value` line, or the whole
// body. Entries are tried in sorted key order (a map has none), and the line
// is what is matched, so a pattern may span the `=`. Labels and repos are not
// read: they are what -l and -r filter on, as on a task. The shard fields are
// tried first so a hit there never calls body.
func FindEpicText(e *Epic, n Needle, body func() (string, error)) (field, text string, err error) {
	return findFirst(epicTexts(e), n, body)
}

// Match is one place a needle occurs in a task's or an epic's text: one entry
// of a search's --all-matches list.
type Match struct {
	Field string
	// Headings is the ATX heading path in force at a body line, shallowest
	// first, each heading in its one-line `## text` form; empty off the body.
	Headings []string
	// Snippet is a shard field whole, or a body line windowed around its
	// first match, over every line that match covers: one line either way.
	Snippet string
}

// FindAllText is FindText listing every match rather than the first: each
// shard field that holds n, in FindText's order, then one Match per body line
// a match starts on (a regex match that spans lines counts on its first). When
// the title holds n, the body's title H1 that reads `# <title>` is the title
// again, and a match that stays on that line is not listed (bodyMatches' echo).
// The body is always read. radius is a body excerpt's context on each side.
func FindAllText(t *Task, n Needle, body func() (string, error), radius int) ([]Match, error) {
	return findAll(taskTexts(t), n, body, radius)
}

// FindAllEpicText is FindAllText for an epic, in FindEpicText's order.
func FindAllEpicText(e *Epic, n Needle, body func() (string, error), radius int) ([]Match, error) {
	return findAll(epicTexts(e), n, body, radius)
}

// taskTexts yields t's shard fields in the order both task walks read them,
// so FindText's first hit is always FindAllText's first shard match.
func taskTexts(t *Task) iter.Seq2[string, string] {
	return func(yield func(field, text string) bool) {
		if !yield(FieldTitle, t.Title) {
			return
		}
		for _, it := range t.Checklist {
			if !yield(FieldChecklist, it.Text) {
				return
			}
		}
		for _, r := range t.Refs {
			if !yield(FieldRefs, r) {
				return
			}
		}
	}
}

// epicTexts is taskTexts for an epic: title, goal, then each meta entry as its
// key=value line in sorted key order.
func epicTexts(e *Epic) iter.Seq2[string, string] {
	return func(yield func(field, text string) bool) {
		if !yield(FieldTitle, e.Title) || !yield(FieldGoal, e.Goal) {
			return
		}
		for _, k := range slices.Sorted(maps.Keys(e.Meta)) {
			if !yield(FieldMeta, k+"="+MetaText(e.Meta[k])) {
				return
			}
		}
	}
}

func findFirst(texts iter.Seq2[string, string], n Needle, body func() (string, error)) (field, text string, err error) {
	for f, s := range texts {
		if n.In(s) {
			return f, s, nil
		}
	}
	b, err := body()
	if err != nil {
		return "", "", err
	}
	if n.In(b) {
		return FieldBody, b, nil
	}
	return "", "", nil
}

func findAll(texts iter.Seq2[string, string], n Needle, body func() (string, error), radius int) ([]Match, error) {
	var (
		out  []Match
		echo string
	)
	for f, s := range texts {
		if n.In(s) {
			if f == FieldTitle {
				echo = "# " + s
			}
			out = append(out, Match{Field: f, Snippet: strings.Join(strings.Fields(s), " ")})
		}
	}
	b, err := body()
	if err != nil {
		return nil, err
	}
	return append(out, bodyMatches(b, n, radius, echo)...), nil
}

// bodyMatches is one Match per line of body that a match of n starts on, in
// line order. A match starts where its text begins (textStart), so `\nfoo`
// starts on the foo line; one that starts on a heading line carries that
// heading last in its path. The excerpt is drawn over every line the match
// covers.
//
// echo is "" or `# <title>`, the line a title Match already shows. When the
// body's title H1 is exactly echo, byte for byte as app's retitleHeading and
// renameHeading compare a heading with a title, except that trailing \r
// characters on either side are ignored as atxHeading ignores them (a CRLF
// checkout), a match whose text starts and ends on that line (textStart,
// textLast) is not listed. findAll passes echo only when the title holds n,
// so a hit keeps its first match, FindText's field. A heading that says
// something else is text of its own and stays listed, as does a match whose
// text runs on past the line: the title Match does not show what it covers
// there.
func bodyMatches(body string, n Needle, radius int, echo string) []Match {
	locs := n.locate(body, -1)
	if len(locs) == 0 {
		return nil
	}
	title, titleText := TitleLine(body)
	headings := bodyHeadings(body, title)
	skip := -1 // the line whose matches only repeat the title
	if echo != "" && strings.TrimRight(titleText, "\r") == strings.TrimRight(echo, "\r") {
		skip = title
	}
	var (
		out        []Match
		open       []bodyHeading // the path in force, shallowest first
		next       int           // headings[next] is the first not yet opened
		line, from int           // the current line's index and first byte
		last       = -1          // the line of the previous Match
	)
	to := lineEnd(body, 0) // the current line's newline byte, or len(body)
	for _, loc := range locs {
		at := textStart(body, loc)
		for at > to {
			line, from = line+1, to+1
			to = lineEnd(body, from)
		}
		if line == last || line == skip && lineEnd(body, textLast(body, loc)) == to {
			continue
		}
		last = line
		for ; next < len(headings) && headings[next].line <= line; next++ {
			h := headings[next]
			for len(open) > 0 && open[len(open)-1].level >= h.level {
				open = open[:len(open)-1]
			}
			open = append(open, h)
		}
		path := make([]string, len(open))
		for i, h := range open {
			path[i] = h.text
		}
		stop := lineEnd(body, max(at, loc[1]-1))
		snip := excerpt(body[from:stop], at-from, min(loc[1], stop)-from, radius, n.re != nil)
		out = append(out, Match{Field: FieldBody, Headings: path, Snippet: snip})
	}
	return out
}

// textStart is where match m's text begins: past the white space it opens
// with, a line break included, or m's own start when it is all white space
// (a blank line's newline starts on that blank line).
func textStart(body string, m [2]int) int {
	if t := strings.TrimLeftFunc(body[m[0]:m[1]], unicode.IsSpace); t != "" {
		return m[1] - len(t)
	}
	return m[0]
}

// textLast is textStart's other end: the last byte of match m's text, before
// the white space it closes with, or m's start when it is all white space.
func textLast(body string, m [2]int) int {
	if t := strings.TrimRightFunc(body[m[0]:m[1]], unicode.IsSpace); t != "" {
		return m[0] + len(t) - 1
	}
	return m[0]
}

func lineEnd(body string, from int) int {
	if i := strings.IndexByte(body[from:], '\n'); i >= 0 {
		return from + i
	}
	return len(body)
}

// bodyHeading is one ATX heading of a body, at its 0-based line.
type bodyHeading struct {
	line, level int
	text        string // the heading in its one-line `## text` form
}

// bodyHeadings lists body's ATX headings in line order. A line is read as
// TextParts reads it, so a `## ` line inside a code block or an HTML comment is
// not one: the page shows it as code or not at all, and `apply` does not read
// a footer there either. The title H1 (line title, -1 for none) is left out:
// every path would repeat it.
func bodyHeadings(body string, title int) []bodyHeading {
	var hs []bodyHeading
	starts := scanText(body).starts
	for i, line := range strings.Split(body, "\n") {
		if i == title || starts[i] != RegionProse {
			continue
		}
		if level, text := atxHeading(line); level > 0 {
			hs = append(hs, bodyHeading{line: i, level: level, text: text})
		}
	}
	return hs
}

// TitleLine is the 0-based line of body's title H1 and the line itself, or -1
// and "": the first line that is neither blank nor an occurrence's
// `previous: [[id]]` link (which stands above the title), when it begins "# ".
// `##` and `#foo` begin no title.
func TitleLine(body string) (int, string) {
	i := 0
	for ln := range strings.SplitSeq(body, "\n") {
		if _, prev := PreviousLink(ln); strings.TrimSpace(ln) == "" || prev {
			i++
			continue
		}
		if strings.HasPrefix(ln, "# ") {
			return i, ln
		}
		break
	}
	return -1, ""
}

// atxHeading reads line as a CommonMark ATX heading: up to three spaces of
// indent, one to six '#', then a space, a tab or the line's end. It returns the
// level and the heading in one-line form, the '#' run then the text with its
// closing '#' run and surrounding whitespace dropped (`##  Plan B ##` is
// `## Plan B`); level 0 for any other line, such as `#5`, seven '#', or four
// spaces of indent (a code line).
func atxHeading(line string) (level int, text string) {
	s := strings.TrimRight(line, "\r")
	i := 0
	for i < 3 && i < len(s) && s[i] == ' ' {
		i++
	}
	j := i
	for j < len(s) && s[j] == '#' {
		j++
	}
	if level = j - i; level == 0 || level > 6 || (j < len(s) && s[j] != ' ' && s[j] != '\t') {
		return 0, ""
	}
	content := strings.Trim(s[j:], " \t")
	if bare := strings.TrimRight(content, "#"); bare == "" {
		content = ""
	} else if bare != content && strings.TrimRight(bare, " \t") != bare {
		content = strings.TrimRight(bare, " \t")
	}
	text = s[i:j]
	if content = strings.Join(strings.Fields(content), " "); content != "" {
		text += " " + content
	}
	return level, text
}
