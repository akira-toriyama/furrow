package core

import (
	"fmt"
	"strings"
)

// Section is one section of a body: a heading and everything under it, up to
// the next heading of its level or above. The sections below it are inside it.
type Section struct {
	Level      int
	Heading    string // the heading in its one-line `## text` form
	Start, End int    // the section is body[Start:End]; Start is the heading's line
}

// text is the heading without its '#' run, "" for a bare `##`.
func (s Section) text() string {
	return strings.TrimPrefix(s.Heading[s.Level:], " ")
}

// BodySections lists body's sections in line order. bodyHeadings says what a
// heading is, so a `## ` line inside a code fence starts no section, and
// neither does the title H1. What stands above the first heading is in none.
func BodySections(body string) []Section {
	title, _ := TitleLine(body)
	headings := bodyHeadings(body, title)
	secs := make([]Section, 0, len(headings))
	line, at := 0, 0
	for _, h := range headings {
		for ; line < h.line; line++ {
			at = lineEnd(body, at) + 1
		}
		secs = append(secs, Section{Level: h.level, Heading: h.text, Start: at, End: len(body)})
	}
	for i := range secs {
		for _, after := range secs[i+1:] {
			if after.Level <= secs[i].Level {
				secs[i].End = after.Start
				break
			}
		}
	}
	return secs
}

// FindSection is the one section of body, id's body, that ref names. ref is a
// heading's text, or `## text`, which names a heading of that level alone. A
// heading that says exactly ref is the answer; when there is none, ref may be
// how just one heading begins.
//
// Anything else is refused, with the headings in Candidates: every heading
// under KindSectionNotFound when none matches, the matching ones under
// KindSectionAmbiguous when several do.
func FindSection(id, body, ref string) (Section, error) {
	level, want := atxHeading(strings.TrimSpace(ref))
	if level > 0 {
		want = strings.TrimPrefix(want[level:], " ")
	} else {
		want = strings.Join(strings.Fields(ref), " ") // as atxHeading spaces a heading
	}
	secs := BodySections(body)
	var exact, begins []Section
	for _, s := range secs {
		if level > 0 && s.Level != level {
			continue
		}
		if s.text() == want {
			exact = append(exact, s)
		} else if want != "" && strings.HasPrefix(s.text(), want) {
			begins = append(begins, s)
		}
	}
	found := exact
	if len(found) == 0 {
		found = begins
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		if len(secs) == 0 {
			return Section{}, sectionErr(id, KindSectionNotFound, nil, "no section %q: the body of %s has no headings", ref, id)
		}
		return Section{}, sectionErr(id, KindSectionNotFound, secs, "no section %q in the body of %s — candidates holds its headings", ref, id)
	}
	for _, s := range found[1:] {
		if s.Heading != found[0].Heading {
			return Section{}, sectionErr(id, KindSectionAmbiguous, found, "%q matches %d headings in the body of %s — write one of the candidates in full", ref, len(found), id)
		}
	}
	return Section{}, sectionErr(id, KindSectionAmbiguous, found, "%d headings in the body of %s read %q, and no heading tells them apart — name a section that holds only one of them, or give one another heading",
		len(found), id, found[0].Heading)
}

func sectionErr(id, kind string, secs []Section, format string, a ...any) *Error {
	e := Validationf(id, format, a...)
	e.Kind = kind
	for _, s := range secs {
		e.Candidates = append(e.Candidates, s.Heading)
	}
	return e
}

// sectionToWrite is FindSection for a write to the section. A write never
// makes the section it names, or a mistyped heading would file the text under
// a new one; so a miss also says how a new section goes in.
func sectionToWrite(id, body, ref string) (Section, error) {
	s, err := FindSection(id, body, ref)
	if fe := AsError(err); fe != nil && fe.Kind == KindSectionNotFound {
		miss := *fe
		miss.Msg += fmt.Sprintf(". Nothing was written: a section is not made by naming it. To add one, pass its heading and its text to `furrow note %s -`, which appends them to the body", id)
		return Section{}, &miss
	}
	return s, err
}

// BodyEOL is how body ends its lines: "\r\n" when its first line ends so. The
// lines a write adds around its text end the same way.
func BodyEOL(body string) string {
	if i := strings.IndexByte(body, '\n'); i > 0 && body[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// ParagraphBreak is what goes between text, which is not empty, and a paragraph
// written after it: what is missing of one blank line. eol is how the body
// ends its lines (BodyEOL).
func ParagraphBreak(text, eol string) string {
	end := text[len(strings.TrimRight(text, " \t\r\n")):]
	ended, missing := strings.Count(end, "\n"), ""
	if !strings.HasSuffix(text, "\n") { // the last line is still open
		missing = eol
		ended++
	}
	if ended < 2 {
		missing += eol
	}
	return missing
}

// AppendToSection is body, id's body, with text as the last paragraph of the
// section ref names (FindSection's rule), and that section as the result
// holds it. The paragraph lands where the section ends — after the sections
// below it, before the next heading of its level or above — with a blank line
// on each side.
//
// It is one insertion: no byte of body is removed, and none outside the
// section moves. text is written as given, without its own closing newlines.
func AppendToSection(id, body, ref, text string) (string, Section, error) {
	s, err := sectionToWrite(id, body, ref)
	if err != nil {
		return "", Section{}, err
	}
	eol := BodyEOL(body)
	var b strings.Builder
	b.WriteString(body[:s.End])
	b.WriteString(ParagraphBreak(body[s.Start:s.End], eol))
	b.WriteString(strings.TrimRight(text, "\r\n"))
	b.WriteString(eol)
	next, s, secs, err := closeSection(&b, id, s, body, eol, "note")
	if err != nil {
		return "", Section{}, err
	}
	s, _ = sectionAt(secs, s.Start) // a heading in text may end it before the text does
	return next, s, nil
}

// ReplaceSection is body, id's body, with the section ref names (FindSection's
// rule) replaced by text, and that section as the result holds it.
//
// text is that one section, and may open with its heading or leave it out. A
// first line that is a heading of the section's level replaces the heading
// too: what a read of the section printed goes back as it came, and a heading
// can be reworded. No section's content opens with such a line — a new
// section would start there — so the two cannot be mistaken. Any other first
// line keeps the heading and replaces what is under it, the sections below
// included.
//
// A heading at or above the section's level anywhere else in text is refused,
// as is a first line above it. The section written would end at that heading,
// short of the text: the same command run again would then replace less than
// it wrote and leave the rest a second time. The lines of text are otherwise
// written as given.
//
// Nothing outside the section changes. Inside, text loses the blank lines
// around it and is set off by one blank line from a kept heading and from the
// heading that follows the section, so the same replacement written twice
// leaves the same bytes. An empty text is refused: a section is not removed
// this way.
func ReplaceSection(id, body, ref, text string) (string, Section, error) {
	text = strings.TrimRight(text, "\r\n")
	for text != "" {
		e := lineEnd(text, 0)
		if strings.TrimSpace(text[:e]) != "" {
			break
		}
		text = text[min(e+1, len(text)):]
	}
	if strings.TrimSpace(text) == "" {
		return "", Section{}, Validationf(id, "the replacement of the section is empty; a section is never emptied or removed this way")
	}
	s, err := sectionToWrite(id, body, ref)
	if err != nil {
		return "", Section{}, err
	}
	eol, named := BodyEOL(body), s.Heading
	var b strings.Builder
	b.WriteString(body[:s.Start])
	switch level, heading := atxHeading(text[:lineEnd(text, 0)]); {
	case level == s.Level:
		s.Heading = heading
	case level > 0 && level < s.Level:
		return "", Section{}, Validationf(id, "the replacement opens with the heading %q, which is above the level of the section it replaces, %q: nothing was written. "+
			"Pass that one section, opening with its heading or with the text under it (the whole body is replaced without --section)", heading, named)
	default: // the heading line as it stands, then a blank line
		if e := lineEnd(body, s.Start); e < len(body) {
			b.WriteString(body[s.Start : e+1])
		} else {
			b.WriteString(body[s.Start:] + eol)
		}
		b.WriteString(eol)
	}
	b.WriteString(text)
	b.WriteString(eol)
	next, s, secs, err := closeSection(&b, id, s, body, eol, "replacement")
	if err != nil {
		return "", Section{}, err
	}
	if got, _ := sectionAt(secs, s.Start); got.End < s.End {
		ends, _ := sectionAt(secs, got.End)
		return "", Section{}, Validationf(id, "the replacement holds the heading %q, where the section it replaces, %q, would end: nothing was written. "+
			"A replacement is that one section, with the headings below its level — the part `furrow show %s --section %s` prints. To add a section after it, append the new one where this one ends: `furrow note %s --section %s -`",
			ends.Heading, named, id, ShellQuote(named), id, ShellQuote(named))
	}
	return next, s, nil
}

// closeSection ends a section rewritten into b, which holds body up to the
// section's last line: a blank line when a heading follows, then the rest of
// body as it was. It returns the new body, s with the end it now has, and the
// new body's sections.
//
// The heading that follows must still read as one. Text that leaves a code
// fence open takes it, and every section after it, into the fence; the next
// write to this section would then replace them all.
func closeSection(b *strings.Builder, id string, s Section, body, eol, what string) (string, Section, []Section, error) {
	rest := body[s.End:]
	if rest != "" {
		b.WriteString(eol)
	}
	s.End = b.Len()
	b.WriteString(rest)
	next := b.String()
	secs := BodySections(next)
	if _, follows := sectionAt(secs, s.End); rest != "" && !follows {
		return "", Section{}, nil, Validationf(id, "the %s leaves a code fence open, which would take the sections after %q into the fence: nothing was written. Close the fence", what, s.Heading)
	}
	return next, s, secs, nil
}

// sectionAt is the section of secs whose heading line starts at byte start.
func sectionAt(secs []Section, start int) (Section, bool) {
	for _, s := range secs {
		if s.Start == start {
			return s, true
		}
	}
	return Section{}, false
}
