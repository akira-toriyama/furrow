package core

import (
	"fmt"
	"strings"

	"golang.org/x/text/unicode/norm"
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
// heading is, so a `## ` line inside a code fence or an HTML comment starts no
// section, and neither does the title H1. What stands above the first heading
// is in none.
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
// how just one heading begins. Both sides are compared in NFC, so a heading a
// file holds decomposed (NFD, as some macOS tools save it) is named by the
// text typed precomposed, and the reverse.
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
	want = norm.NFC.String(want)
	secs := BodySections(body)
	var exact, begins []Section
	for _, s := range secs {
		if level > 0 && s.Level != level {
			continue
		}
		if text := norm.NFC.String(s.text()); text == want {
			exact = append(exact, s)
		} else if want != "" && strings.HasPrefix(text, want) {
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
		if norm.NFC.String(s.Heading) != norm.NFC.String(found[0].Heading) {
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

// AppendParagraph is body with text as a new last paragraph: one blank line
// between them, one line ending at the end, each as body ends its lines.
func AppendParagraph(body, text string) string {
	eol := BodyEOL(body)
	if body != "" {
		body += ParagraphBreak(body, eol)
	}
	return body + strings.TrimRight(text, "\r\n") + eol
}

// AppendNote is AppendParagraph for `furrow note`, which refuses a note whose
// heading the body would not read as one (refuseSwallowed).
func AppendNote(id, body, text string) (string, error) {
	next := AppendParagraph(body, text)
	first := strings.Count(next, "\n") - strings.Count(strings.TrimRight(text, "\r\n"), "\n") - 1
	if err := refuseSwallowed(id, body, text, next, first); err != nil {
		return "", err
	}
	return next, nil
}

// refuseSwallowed refuses a note written after before, the body up to where
// the note goes, that next, the body with the note in it from its 0-based line
// first, would not read a heading of as one: a body that ends in a code fence
// or an HTML comment nothing closes takes the note into it, and a heading
// there is out of the reach of `--outline` and every `--section`. The body is
// not closed for the caller, since that changes what it says; the refusal
// says how a note closes it. A note without a heading, or one that closes
// what is open ahead of its headings, is written as it is. Only the end of a
// body can be open: a fence or a comment open where a section ends would have
// taken the heading after it.
func refuseSwallowed(id, before, text, next string, first int) error {
	own := bodyHeadings(text, -1)
	if len(own) == 0 {
		return nil
	}
	end := scanText(before)
	if end.opened == 0 {
		return nil
	}
	read := map[int]bool{}
	for _, h := range bodyHeadings(next, -1) {
		read[h.line] = true
	}
	for _, h := range own {
		if read[first+h.line] {
			continue
		}
		open, closer := end.unclosed()
		return Validationf(id, "the body of %s ends in %s that nothing closes, opened on its line %d, so the heading %q of the note would be read as part of it, not as a heading: nothing was written. "+
			"Start the note with a line of %s alone, which closes it (the body is not closed for you: that would change what it says)",
			id, open, end.opened, h.text, closer)
	}
	return nil
}

// RefuseLeftOpen refuses text, a note written where more of id's body follows
// it (`note --prepend`, `--before`, `--after`), when text ends in a code fence
// or an HTML comment of its own that nothing in it closes: everything after
// the note would be read as part of it, and a heading there would be out of the
// reach of `--outline` and every `--section`. A note at the end of a body is
// refuseSwallowed's, since nothing follows it for it to take.
func RefuseLeftOpen(id, text string) error {
	end := scanText(strings.TrimRight(text, "\r\n"))
	if end.opened == 0 {
		return nil
	}
	open, closer := end.unclosed()
	return Validationf(id, "the note leaves %s open, opened on its line %d, which would take the rest of the body of %s into it, and a heading there out of the reach of `--outline` and every `--section`: nothing was written. "+
		"End the note with a line of %s alone, which closes it", open, end.opened, id, closer)
}

// RepeatedHeadings is the headings, in their one-line form and each once,
// that next holds at least twice and more often than body did: a note that
// does not name a section can leave the body so, and `--section` can then name
// neither of the two. Such a note is written, and said (furrow's own record
// adds a section of the same heading again and again); a write that names a
// section is refused instead (refuseDoubled).
func RepeatedHeadings(body, next string) []string {
	var headings []string
	for _, s := range doubledSections(body, BodySections(next)) {
		headings = append(headings, s.Heading)
	}
	return headings
}

// AppendToSection is body, id's body, with text as the last paragraph of the
// section ref names (FindSection's rule), and that section as the result
// holds it. The paragraph lands where the section ends — after the sections
// below it, before the next heading of its level or above — with a blank line
// on each side.
//
// It is one insertion: no byte of body is removed, and none outside the
// section moves. text is written as given, without its own closing newlines.
// A text whose heading would then not read as one (refuseSwallowed), or that
// leaves the body a heading twice (refuseDoubled), is refused.
func AppendToSection(id, body, ref, text string) (string, Section, error) {
	s, err := sectionToWrite(id, body, ref)
	if err != nil {
		return "", Section{}, err
	}
	eol := BodyEOL(body)
	var b strings.Builder
	before := body[:s.End]
	b.WriteString(before)
	b.WriteString(ParagraphBreak(body[s.Start:s.End], eol))
	at := b.Len()
	b.WriteString(strings.TrimRight(text, "\r\n"))
	b.WriteString(eol)
	next, s, secs, err := closeSection(&b, id, s, body, eol, "note")
	if err != nil {
		return "", Section{}, err
	}
	if err := refuseSwallowed(id, before, text, next, strings.Count(next[:at], "\n")); err != nil {
		return "", Section{}, err
	}
	if err := refuseDoubled(id, body, secs, "note"); err != nil {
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
// it wrote and leave the rest a second time. So is a heading the body would
// then hold once more than it did, and at least twice (refuseDoubled). The
// lines of text are otherwise written as given.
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
	if err := refuseDoubled(id, body, secs, "replacement"); err != nil {
		return "", Section{}, err
	}
	return next, s, nil
}

// refuseDoubled refuses a write to a section that leaves a heading in the body
// more often than body held it, and at least twice: after it, `--section`
// could name neither of the two, and only a rewrite of the whole body would
// tell them apart again. A heading body already holds twice is left alone,
// so a section that keeps one of them can still be written. Two headings are
// the same when their one-line forms read the same in NFC, which is when
// FindSection cannot tell them apart. The refusal has section-ambiguous's
// kind and the headings in candidates, each once. secs is the sections of
// the body the write would leave.
func refuseDoubled(id, body string, secs []Section, what string) error {
	doubled := doubledSections(body, secs)
	if len(doubled) == 0 {
		return nil
	}
	quoted := make([]string, len(doubled))
	for i, s := range doubled {
		quoted[i] = fmt.Sprintf("%q", s.Heading)
	}
	return sectionErr(id, KindSectionAmbiguous, doubled, "the %s would leave the body of %s with the heading %s a second time: nothing was written. "+
		"A section is named by its heading, and of two that read the same neither could be named — word the new heading otherwise",
		what, id, strings.Join(quoted, ", "))
}

// doubledSections is the sections of secs, the sections of a body a write
// leaves, whose heading secs holds at least twice and more often than body
// held it, one for each such heading (refuseDoubled's rule).
func doubledSections(body string, secs []Section) []Section {
	had := map[string]int{}
	for _, s := range BodySections(body) {
		had[norm.NFC.String(s.Heading)]++
	}
	has := map[string]int{}
	for _, s := range secs {
		has[norm.NFC.String(s.Heading)]++
	}
	var doubled []Section
	for _, s := range secs {
		key := norm.NFC.String(s.Heading)
		if has[key] >= 2 && has[key] > had[key] {
			doubled = append(doubled, s)
			has[key] = 0 // once
		}
	}
	return doubled
}

// closeSection ends a section rewritten into b, which holds body up to the
// section's last line: a blank line when a heading follows, then the rest of
// body as it was. It returns the new body, s with the end it now has, and the
// new body's sections.
//
// The heading that follows must still read as one. Text that leaves a code
// fence or an HTML comment open takes it, and every section after it, into
// the fence or the comment; the next write to this section would then replace
// them all.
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
		open := "a code fence"
		if scanText(next).starts[strings.Count(next[:s.End], "\n")] == RegionComment {
			open = "an HTML comment"
		}
		return "", Section{}, nil, Validationf(id, "the %s leaves %s open, which would take the sections after %q into it: nothing was written. Close it in the %s", what, open, s.Heading, what)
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
