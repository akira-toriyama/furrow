package core

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// InsertBeside is body, id's body, with text as a paragraph of its own right
// before the line ref names (lineNamed), or right after it, and that line as
// the body has it. A blank line sets the paragraph off on each side.
//
// It is one insertion: no byte of body is removed, and what stood around the
// place still reads as it did. A place where it would not is refused
// (refuseCut), as is a text that leaves a fence or a comment open ahead of more
// of the body (RefuseLeftOpen), and a paragraph above the title line, which is
// the title's second home only while it comes first (TitleLine).
func InsertBeside(id, body, ref string, after bool, text string) (next, line string, err error) {
	at, line, err := lineNamed(id, body, ref)
	if err != nil {
		return "", "", err
	}
	if after {
		at = min(lineEnd(body, at)+1, len(body))
	}
	above, below := body[:at], body[at:]
	if err := refuseCut(id, above, below, text, after); err != nil {
		return "", "", err
	}
	eol := BodyEOL(body)
	var b strings.Builder
	b.WriteString(above)
	if strings.TrimSpace(above) != "" {
		b.WriteString(ParagraphBreak(above, eol))
	}
	b.WriteString(strings.TrimRight(text, "\r\n"))
	b.WriteString(eol)
	if strings.TrimSpace(below) != "" {
		if err := RefuseLeftOpen(id, text); err != nil {
			return "", "", err
		}
		if strings.TrimSpace(below[:lineEnd(below, 0)]) != "" {
			b.WriteString(eol)
		}
	}
	b.WriteString(below)
	next = b.String()
	if _, title := TitleLine(body); title != "" {
		if _, now := TitleLine(next); now != title {
			return "", "", Validationf(id, "the note would stand above the title line of %s, %q, which has to come first: nothing was written. `--prepend` puts a note right below it", id, strings.TrimRight(title, "\r"))
		}
	}
	return next, line, nil
}

// mostLines is how many lines a refusal of lineNamed lists: a short ref can be
// in every line of a long body, and a line can be a whole paragraph.
const mostLines = 10

// lineNamed is where the one line of body, id's body, that ref names starts,
// and that line without the white space at its end. ref is the whole line or
// any part of it. A line that reads exactly ref is the answer, so a line that
// others contain can be named too; when there is none, the one line that holds
// ref is. Both sides are compared in NFC, as FindSection compares a heading.
//
// Anything else is refused, with the lines in Candidates and their number in
// Details: the lines that hold ref when several do, and when none does, those
// that hold it but for case, white space and markup.
func lineNamed(id, body, ref string) (start int, line string, err error) {
	want := norm.NFC.String(strings.TrimRight(ref, " \t\r\n"))
	if strings.ContainsAny(want, "\r\n") {
		return 0, "", Validationf(id, "--before and --after take one line of the body or a part of it, and %q is several lines: nothing was written. Pass the one the note goes beside", ref)
	}
	type found struct {
		start int
		line  string
	}
	var exact, holds, near []found
	bare := lettersOf(want)
	at := 0
	for ln := range strings.SplitSeq(body, "\n") {
		f := found{at, strings.TrimRight(ln, " \t\r")}
		at += len(ln) + 1
		switch text := norm.NFC.String(f.line); {
		case text == "":
		case text == want:
			exact = append(exact, f)
		case strings.Contains(text, want):
			holds = append(holds, f)
		case bare != "" && strings.Contains(lettersOf(text), bare):
			near = append(near, f)
		}
	}
	hits := exact
	if len(hits) == 0 {
		hits = holds
	}
	if len(hits) == 1 {
		return hits[0].start, hits[0].line, nil
	}
	listed := hits
	if len(hits) == 0 {
		listed = near
	}
	var lines []string
	for _, f := range listed {
		if !slices.Contains(lines, f.line) {
			lines = append(lines, f.line)
		}
	}
	refuse := func(format string, a ...any) (int, string, error) {
		e := Validationf(id, format, a...)
		if e.Candidates = lines; len(lines) > mostLines {
			e.Candidates = lines[:mostLines]
			e.Msg += fmt.Sprintf(" (the first %d of %d)", mostLines, len(lines))
		}
		e.Details = map[string]any{"line_matches": len(hits)}
		return 0, "", e
	}
	switch {
	case len(hits) == 0 && len(lines) == 0:
		return refuse("no line of the body of %s holds %q: nothing was written. Copy the line, or a part of it, from `furrow show %s`", id, ref, id)
	case len(hits) == 0:
		return refuse("no line of the body of %s holds %q: nothing was written. The lines that differ from it only in case, white space or markup are in candidates", id, ref)
	case len(lines) == 1:
		return refuse("%d lines of the body of %s read %q, and no text tells them apart: nothing was written. Name another line beside the place, or put the text there with `furrow edit %s --replace -`, whose `old` can hold the lines around it", len(hits), id, lines[0], id)
	}
	return refuse("%d lines of the body of %s hold %q: nothing was written. Pass more of the one you mean, or all of it: a whole line names that line alone. They are in candidates", len(hits), id, ref)
}

// lettersOf is s without what a hand-typed quote of a line gets wrong: its
// letters and digits, in lower case.
func lettersOf(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, norm.NFC.String(s))
}

// refuseCut refuses a note between above and below, the two parts of id's body,
// where it would take apart what stands there: inside a code fence or an HTML
// comment it would be read as part of it, between two lines of a paragraph or
// a table it would end the first and make another of the rest, and what follows
// it in a list item would fall out of the item. The last holds for a note that
// is not indented as the item's text is; one that is becomes part of the item.
// A note that ends in a list item of its own would take in what follows it,
// where that is indented as far as the item's text.
// after says which side of the named line the place is on, for the message.
func refuseCut(id, above, below, text string, after bool) error {
	side := "before"
	if after {
		side = "after"
	}
	scan := scanText(strings.TrimSuffix(above, "\n"))
	if scan.opened > 0 {
		open, _ := scan.unclosed()
		return Validationf(id, "the place right %s that line is inside %s, opened on line %d of the body of %s, and the note would be read as part of it: nothing was written. Name a line outside it, or change what is in it with `furrow edit %s --replace -`",
			side, open, scan.opened, id, id)
	}
	if strings.TrimSpace(below) == "" {
		return nil
	}
	if scan.blocks.runsOn(below[:lineEnd(below, 0)]) {
		first, last := paragraphAround(above, below)
		e := Validationf(id, "the place right %s that line is in the middle of a paragraph or a table, which the note would cut in two: nothing was written. ", side)
		if after {
			e.Msg += "Its last line is in candidates: pass that one to --after"
			e.Candidates = []string{last}
		} else {
			e.Msg += "Its first line is in candidates: pass that one to --before"
			e.Candidates = []string{first}
		}
		return e
	}
	for ln := range strings.SplitSeq(below, "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		indent, _ := columns(ln, 0, 0)
		scan.blocks.close(indent)
		noted := scanText(above + "\n" + text)
		if noted.blocks.close(indent); noted.blocks.inner() > scan.blocks.inner() {
			return Validationf(id, "the note ends in a list item, and what follows the place right %s that line would become part of that item: nothing was written. "+
				"Indent each line of the note by %d spaces, as what follows is, or end the note with a paragraph outside its list", side, indent)
		}
		break
	}
	in := scan.blocks.inner()
	for ln := range strings.SplitSeq(text, "\n") {
		if indent, _ := columns(ln, 0, 0); strings.TrimSpace(ln) != "" && indent < in {
			return Validationf(id, "what follows the place right %s that line belongs to a list item, and the note would take it out of the item: nothing was written. "+
				"Indent each line of the note by %d spaces, which makes it part of the item, or name a line outside the item", side, in)
		}
	}
	return nil
}

// paragraphAround is the first and the last line of the paragraph that runs on
// from above to below, each without the white space at its end.
func paragraphAround(above, below string) (first, last string) {
	up := strings.Split(strings.TrimSuffix(above, "\n"), "\n")
	i := len(up) - 1
	for i > 0 && runsOnFrom(strings.Join(up[:i], "\n"), up[i]) {
		i--
	}
	down := strings.Split(below, "\n")
	j := 0
	for j+1 < len(down) && runsOnFrom(above+strings.Join(down[:j+1], "\n"), down[j+1]) {
		j++
	}
	return strings.TrimRight(up[i], " \t\r"), strings.TrimRight(down[j], " \t\r")
}

// runsOnFrom is blockScan.runsOn for the line right under text.
func runsOnFrom(text, line string) bool {
	scan := scanText(text)
	return scan.blocks.runsOn(line)
}
