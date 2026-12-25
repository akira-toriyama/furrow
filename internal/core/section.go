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
	title, _ := titleLine(body)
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
// when none matches, the matching ones when several do.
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
			return Section{}, Validationf(id, "no section %q: the body of %s has no headings", ref, id)
		}
		return Section{}, sectionErr(id, secs, "no section %q in the body of %s — candidates holds its headings", ref, id)
	}
	for _, s := range found[1:] {
		if s.Heading != found[0].Heading {
			return Section{}, sectionErr(id, found, "%q matches %d headings in the body of %s — write one of the candidates in full", ref, len(found), id)
		}
	}
	return Section{}, sectionErr(id, found, "%d headings in the body of %s read %q, and no heading tells them apart — name a section that holds only one of them, or give one another heading",
		len(found), id, found[0].Heading)
}

func sectionErr(id string, secs []Section, format string, a ...any) *Error {
	e := Validationf(id, "%s", fmt.Sprintf(format, a...))
	for _, s := range secs {
		e.Candidates = append(e.Candidates, s.Heading)
	}
	return e
}
