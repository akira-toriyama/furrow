package core

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

const sectionedBody = "# the title\n" +
	"\n" +
	"above every heading\n" +
	"\n" +
	"## Plan\n" +
	"first\n" +
	"### Step 1\n" +
	"one\n" +
	"```sh\n" +
	"## a comment in the script\n" +
	"```\n" +
	"### Step 2\n" +
	"two\n" +
	"\n" +
	"##  Result (review)  ##\n" +
	"fine\n" +
	"# Appendix\n" +
	"### Step 1\n" +
	"again"

func TestBodySections(t *testing.T) {
	type sec struct {
		level         int
		heading, text string
	}
	want := []sec{
		{2, "## Plan", "## Plan\nfirst\n### Step 1\none\n```sh\n## a comment in the script\n```\n### Step 2\ntwo\n\n"},
		{3, "### Step 1", "### Step 1\none\n```sh\n## a comment in the script\n```\n"},
		{3, "### Step 2", "### Step 2\ntwo\n\n"},
		{2, "## Result (review)", "##  Result (review)  ##\nfine\n"},
		{1, "# Appendix", "# Appendix\n### Step 1\nagain"},
		{3, "### Step 1", "### Step 1\nagain"},
	}
	for _, crlf := range []bool{false, true} {
		body, eol := sectionedBody, "\n"
		if crlf {
			eol = "\r\n"
			body = strings.ReplaceAll(body, "\n", eol)
		}
		var got []sec
		for _, s := range BodySections(body) {
			got = append(got, sec{s.Level, s.Heading, strings.ReplaceAll(body[s.Start:s.End], eol, "\n")})
		}
		if !slices.Equal(got, want) {
			t.Errorf("crlf %v: BodySections =\n%+v\nwant\n%+v", crlf, got, want)
		}
	}
	for _, body := range []string{"", "# only a title\n", "# a title\n\ntext\n```\n## in a fence\n```\n", "# a title\n\n<!--\n## in a comment\n-->\n", "<!-- ## on the comment's line -->\n"} {
		if got := BodySections(body); len(got) != 0 {
			t.Errorf("BodySections(%q) = %+v, want none", body, got)
		}
	}
}

func TestFindSection(t *testing.T) {
	all := []string{"## Plan", "### Step 1", "### Step 2", "## Result (review)", "# Appendix", "### Step 1"}
	const more = "\n## Plan B\n## #5 later\n#### Appendix\n"
	allMore := append(slices.Clone(all), "## Plan B", "## #5 later", "#### Appendix")
	cases := []struct {
		name, body, ref string
		want            string   // the heading found, "" for a refusal
		candidates      []string // of the refusal
		several         bool     // the refusal is section-ambiguous, not section-not-found
	}{
		{name: "the text", ref: "Step 2", want: "### Step 2"},
		{name: "the line", ref: "### Step 2", want: "### Step 2"},
		{name: "spaced and closed as the body may be", ref: " ##  Result   (review) ## ", want: "## Result (review)"},
		{name: "how one begins", ref: "Res", want: "## Result (review)"},
		{name: "how one of that level begins", ref: "## Res", want: "## Result (review)"},
		{name: "another level", ref: "### Result (review)", candidates: all},
		{name: "exact wins over a longer one", body: more, ref: "Plan", want: "## Plan"},
		{name: "a text that begins with #", body: more, ref: "#5", want: "## #5 later"},
		{name: "how two begin", ref: "### Step", candidates: []string{"### Step 1", "### Step 2", "### Step 1"}, several: true},
		{name: "one heading twice", ref: "Step 1", candidates: []string{"### Step 1", "### Step 1"}, several: true},
		{name: "one text at two levels", body: more, ref: "Appendix", candidates: []string{"# Appendix", "#### Appendix"}, several: true},
		{name: "one text at two levels, the level given", body: more, ref: "# Appendix", want: "# Appendix"},
		{name: "none", body: more, ref: "Findings", candidates: allMore},
		{name: "another case", ref: "plan", candidates: all},
		{name: "the title", ref: "the title", candidates: all},
		{name: "in a fence", ref: "a comment in the script", candidates: all},
		{name: "no text", ref: "##", candidates: all},
		{name: "nothing", ref: "", candidates: all},
	}
	for _, c := range cases {
		s, err := FindSection("t-1", sectionedBody+c.body, c.ref)
		if c.want != "" {
			if err != nil || s.Heading != c.want {
				t.Errorf("%s: FindSection(%q) = %q, %v; want %q", c.name, c.ref, s.Heading, err, c.want)
			}
			continue
		}
		fe := AsError(err)
		if fe == nil {
			t.Errorf("%s: FindSection(%q) = %q, want a refusal", c.name, c.ref, s.Heading)
			continue
		}
		kind := KindSectionNotFound
		if c.several {
			kind = KindSectionAmbiguous
		}
		if fe.Code != CodeValidation || fe.Kind != kind || fe.Subject != "t-1" || !slices.Equal(fe.Candidates, c.candidates) {
			t.Errorf("%s: FindSection(%q) refused with %+v, want %s and candidates %q", c.name, c.ref, fe, kind, c.candidates)
		}
	}
	// A heading is compared in NFC: a file that holds it decomposed (NFD) is
	// named by the text typed precomposed, and the reverse; the candidates are
	// the headings as the body holds them.
	nfc, nfd := "## 結果のガイド", norm.NFD.String("## 結果のガイド")
	for _, c := range []struct{ name, body, ref string }{
		{"an NFD heading, the text in NFC", nfd, "結果のガイド"},
		{"an NFD heading, the line in NFC", nfd, "## 結果のガイド"},
		{"an NFD heading, how it begins in NFC", nfd, "結果の"},
		{"an NFC heading, the text in NFD", nfc, norm.NFD.String("結果のガイド")},
	} {
		body := "# t\n\n" + c.body + "\n\nx\n"
		if s, err := FindSection("t-1", body, c.ref); err != nil || s.Heading != c.body {
			t.Errorf("%s: FindSection(%q) = %q, %v; want %q", c.name, c.ref, s.Heading, err, c.body)
		}
	}
	// Both forms of one heading: writing a candidate in full names both again.
	if _, err := FindSection("t-1", "# t\n\n"+nfc+"\n\n"+nfd+"\n", "## 結果のガイド"); AsError(err) == nil || !strings.Contains(AsError(err).Msg, "no heading tells them apart") {
		t.Errorf("a heading in NFC and in NFD: %v; want the two read as one heading", err)
	}
	// A heading in an HTML comment is no heading, as `apply` reads none there.
	commented := "# t\n\n<!--\n## 結果\n-->\n\n## 結果\n\nreal\n"
	if s, err := FindSection("t-1", commented, "結果"); err != nil || commented[s.Start:s.End] != "## 結果\n\nreal\n" {
		t.Errorf("a heading in a comment beside the real one: %q, %v", commented[s.Start:s.End], err)
	}

	_, err := FindSection("t-1", "# a title\n\ntext\n", "text")
	if fe := AsError(err); fe == nil || fe.Kind != KindSectionNotFound || fe.Candidates != nil || !strings.Contains(fe.Msg, "has no headings") {
		t.Errorf("a body with no headings: %+v", fe)
	}
}

// crlf is body as a file that ends its lines with CRLF holds it.
func crlf(body string) string { return strings.ReplaceAll(body, "\n", "\r\n") }

// outsideKept fails unless next is body with nothing changed outside the
// section body held at [start, end), and got is that section as next holds it.
func outsideKept(t *testing.T, name, body, next string, start, end int, got Section) {
	t.Helper()
	if next[:start] != body[:start] || !strings.HasSuffix(next, body[end:]) || got.Start != start || got.End != len(next)-len(body[end:]) {
		t.Errorf("%s: the bytes outside the section changed, or it is not at [%d, %d) of\n%q", name, got.Start, got.End, next)
		return
	}
	for _, s := range BodySections(next) {
		if s.Start == got.Start && s != got {
			t.Errorf("%s: the section reads %+v in the new body, returned as %+v", name, s, got)
		}
	}
}

func TestAppendToSection(t *testing.T) {
	cases := []struct{ name, body, ref, want string }{
		{"in the middle", "# t\n\n## A\n\na\n\n## B\n\nb\n", "A", "# t\n\n## A\n\na\n\nnew\n\n## B\n\nb\n"},
		{"the last one", "# t\n\n## A\n\na\n\n## B\n\nb\n", "B", "# t\n\n## A\n\na\n\n## B\n\nb\n\nnew\n"},
		{"the last one, its last line open", "## A\n\na\n\n## B\n\nb", "B", "## A\n\na\n\n## B\n\nb\n\nnew\n"},
		{"after the sections below it", "## A\n\na\n\n### A1\n\na1\n\n## B\n", "A", "## A\n\na\n\n### A1\n\na1\n\nnew\n\n## B\n"},
		{"one below", "## A\n\na\n\n### A1\n\na1\n\n### A2\n\n## B\n", "A1", "## A\n\na\n\n### A1\n\na1\n\nnew\n\n### A2\n\n## B\n"},
		{"no blank line before the next heading", "## A\na\n## B\nb\n", "A", "## A\na\n\nnew\n\n## B\nb\n"},
		{"a heading alone", "## A\n## B\n", "A", "## A\n\nnew\n\n## B\n"},
		{"a heading alone, last and open", "## A\n\na\n\n## B", "B", "## A\n\na\n\n## B\n\nnew\n"},
		{"its blank lines stay", "## A\n\na\n\n\n\n## B\n", "A", "## A\n\na\n\n\n\nnew\n\n## B\n"},
		{"a line of spaces is a blank line", "## A\n\na\n  \n## B\n", "A", "## A\n\na\n  \nnew\n\n## B\n"},
		{"a heading in a fence ends nothing", "## A\n\n```\n## B\n```\n\n## B\n\nb\n", "A", "## A\n\n```\n## B\n```\n\nnew\n\n## B\n\nb\n"},
		{"how the heading begins", "## Result (review)\n\nok\n\n## Next\n", "Res", "## Result (review)\n\nok\n\nnew\n\n## Next\n"},
	}
	for _, c := range cases {
		for _, eol := range []func(string) string{strings.Clone, crlf} {
			body, want := eol(c.body), eol(c.want)
			was, err := FindSection("t-1", body, c.ref)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			next, sec, err := AppendToSection("t-1", body, c.ref, "new\n\n")
			if err != nil || next != want {
				t.Errorf("%s: AppendToSection = %q, %v; want %q", c.name, next, err, want)
				continue
			}
			outsideKept(t, c.name, body, next, was.Start, was.End, sec)
			if !strings.HasPrefix(next, body[:was.End]) {
				t.Errorf("%s: a byte of the section is gone:\n%q", c.name, next)
			}
		}
	}

	// A fence left open would take the next heading into it, where one follows.
	const two = "## A\n\na\n\n## B\n\nb\n"
	if next, _, err := AppendToSection("t-1", two, "A", "```\nx"); next != "" || err == nil || !strings.Contains(err.Error(), "code fence open") {
		t.Errorf("a fence left open before a heading = %q, %v; want a refusal", next, err)
	}
	if next, _, err := AppendToSection("t-1", two, "B", "```\nx"); err != nil || next != two+"\n```\nx\n" {
		t.Errorf("a fence left open in the last section = %q, %v", next, err)
	}

	// The text is written as given, its own headings and line ends included.
	next, sec, err := AppendToSection("t-1", crlf("## A\n\na\n\n## B\n"), "A", "### A1\n\none\ntwo\n")
	if want := "## A\r\n\r\na\r\n\r\n### A1\n\none\ntwo\r\n\r\n## B\r\n"; err != nil || next != want || sec.Heading != "## A" {
		t.Errorf("a text of several lines = %q, %+v, %v; want %q", next, sec, err, want)
	}
	// A heading of the section's level in it starts the next section there.
	next, sec, err = AppendToSection("t-1", two, "A", "## A2\n\nx")
	if want := "## A\n\na\n\n## A2\n\nx\n\n## B\n\nb\n"; err != nil || next != want || next[sec.Start:sec.End] != "## A\n\na\n\n" {
		t.Errorf("a text that opens a section = %q, %+v, %v; want %q", next, sec, err, want)
	}
}

func TestReplaceSection(t *testing.T) {
	const body = "# t\n\nintro\n\n## A\n\na\n\n### A1\n\na1\n\n## B\n\nb\n"
	cases := []struct{ name, body, ref, text, heading, want string }{
		{"what is under the heading", body, "A", "x", "## A", "# t\n\nintro\n\n## A\n\nx\n\n## B\n\nb\n"},
		{"the heading too", body, "A", "## A\n\nx", "## A", "# t\n\nintro\n\n## A\n\nx\n\n## B\n\nb\n"},
		{"the heading reworded", body, "A", "##  A (done) ##\nx", "## A (done)", "# t\n\nintro\n\n##  A (done) ##\nx\n\n## B\n\nb\n"},
		{"a heading below it is content", body, "A", "### A0\n\nx", "## A", "# t\n\nintro\n\n## A\n\n### A0\n\nx\n\n## B\n\nb\n"},
		{"the lines after the first as given", body, "A1", "x\n#### C\n\n```\n# D\n```\n  ", "### A1", "# t\n\nintro\n\n## A\n\na\n\n### A1\n\nx\n#### C\n\n```\n# D\n```\n  \n\n## B\n\nb\n"},
		{"one below", body, "A1", "### A1\n\nx", "### A1", "# t\n\nintro\n\n## A\n\na\n\n### A1\n\nx\n\n## B\n\nb\n"},
		{"the last one", body, "B", "y", "## B", "# t\n\nintro\n\n## A\n\na\n\n### A1\n\na1\n\n## B\n\ny\n"},
		{"the blank lines around the text", body, "A", "\n \n\nx\n\n\n", "## A", "# t\n\nintro\n\n## A\n\nx\n\n## B\n\nb\n"},
		{"the first line's indent stays", body, "A", "    code\nx", "## A", "# t\n\nintro\n\n## A\n\n    code\nx\n\n## B\n\nb\n"},
		{"one blank line each side, whatever stood there", "## A\na\n\n\n\n## B\nb\n", "A", "x", "## A", "## A\n\nx\n\n## B\nb\n"},
		{"a heading alone, last and open", "## A\n\na\n\n## B", "B", "y", "## B", "## A\n\na\n\n## B\n\ny\n"},
		{"a heading in a fence ends nothing", "## A\n\n```\n## B\n```\n\n## B\n\nb\n", "A", "x", "## A", "## A\n\nx\n\n## B\n\nb\n"},
	}
	for _, c := range cases {
		for _, eol := range []func(string) string{strings.Clone, crlf} {
			body, text, want := eol(c.body), eol(c.text), eol(c.want)
			was, err := FindSection("t-1", body, c.ref)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			next, sec, err := ReplaceSection("t-1", body, c.ref, text)
			if err != nil || next != want || sec.Heading != c.heading {
				t.Errorf("%s: ReplaceSection = %q, %+v, %v; want %q under %q", c.name, next, sec, err, want, c.heading)
				continue
			}
			outsideKept(t, c.name, body, next, was.Start, was.End, sec)
			// Written again, and read and written back, it is the same body.
			for _, again := range []string{text, next[sec.Start:sec.End]} {
				if twice, _, err := ReplaceSection("t-1", next, sec.Heading, again); err != nil || twice != next {
					t.Errorf("%s: written a second time = %q, %v; want the body unchanged", c.name, twice, err)
				}
			}
		}
	}

	for _, c := range []struct{ name, ref, text, kind, says string }{
		{"no text", "A", "", KindValidation, "is empty"},
		{"blank lines", "A", "\n  \n\t\n", KindValidation, "is empty"},
		{"a heading above the section's", "A1", "## A\n\nx", KindValidation, "above the level"},
		{"the body's title", "A", "# t\n\nintro", KindValidation, "above the level"},
		{"a second section", "A1", "x\n### A2\n\ny", KindValidation, "holds the heading \"### A2\", where the section it replaces, \"### A1\", would end"},
		{"a second section, the heading reworded", "A", "## A (done)\nx\n# C", KindValidation, "`furrow note t-1 --section '## A' -`"},
		{"the whole body, as `show` without --section prints it", "A", "t-1  t\nlane: inbox\n\n" + body, KindValidation, "the part `furrow show t-1 --section '## A'` prints"},
		{"a fence left open", "A", "```\nx", KindValidation, "code fence open"},
		{"a comment left open", "A", "<!--\nx", KindValidation, "HTML comment open"},
		{"a heading the body holds, as the section's", "A", "## B\n\nx", KindSectionAmbiguous, `the heading "## B" a second time: nothing was written`},
		{"a heading the body holds, below the section's", "B", "### A1\n\nx", KindSectionAmbiguous, `the heading "### A1" a second time`},
		{"no such section", "C", "x", KindSectionNotFound, "`furrow note t-1 -`"},
		{"two sections", "## ", "x", KindSectionNotFound, "`furrow note t-1 -`"},
	} {
		next, _, err := ReplaceSection("t-1", body, c.ref, c.text)
		if fe := AsError(err); next != "" || fe == nil || fe.Code != CodeValidation || fe.Kind != c.kind || fe.Subject != "t-1" || !strings.Contains(fe.Msg, c.says) {
			t.Errorf("%s: ReplaceSection = %q, %+v; want a %s refusal that says %q", c.name, next, fe, c.kind, c.says)
		}
	}
}

// A write names one section or none: the refusals are FindSection's, and a
// miss says how a section is added, which no read needs to know.
func TestSectionWriteRefusals(t *testing.T) {
	const body = "## Plan\n\n## Plan B\n\n## Step\n\n## Step\n"
	writes := map[string]func(ref string) (string, Section, error){
		"AppendToSection": func(ref string) (string, Section, error) { return AppendToSection("t-1", body, ref, "x") },
		"ReplaceSection":  func(ref string) (string, Section, error) { return ReplaceSection("t-1", body, ref, "x") },
	}
	for name, write := range writes {
		for _, c := range []struct {
			ref, kind  string
			candidates []string
		}{
			{"Result", KindSectionNotFound, []string{"## Plan", "## Plan B", "## Step", "## Step"}},
			{"Pl", KindSectionAmbiguous, []string{"## Plan", "## Plan B"}},
			{"Step", KindSectionAmbiguous, []string{"## Step", "## Step"}},
		} {
			next, _, err := write(c.ref)
			fe := AsError(err)
			if next != "" || fe == nil || fe.Code != CodeValidation || fe.Kind != c.kind || !slices.Equal(fe.Candidates, c.candidates) {
				t.Errorf("%s(%q) = %q, %+v; want %s with candidates %q", name, c.ref, next, fe, c.kind, c.candidates)
				continue
			}
			read := AsError(func() error { _, err := FindSection("t-1", body, c.ref); return err }())
			if adds := strings.Contains(fe.Msg, "`furrow note t-1 -`"); adds != (c.kind == KindSectionNotFound) || !strings.HasPrefix(fe.Msg, read.Msg) {
				t.Errorf("%s(%q) says %q; the read says %q", name, c.ref, fe.Msg, read.Msg)
			}
		}
	}
	if _, err := FindSection("t-1", body, "Result"); strings.Contains(err.Error(), "furrow note") {
		t.Errorf("a read was told how to add a section: %v", err)
	}
}

// A note is one blank line below the body, which a body in CRLF already ends
// with as one in LF does.
func TestAppendParagraphAddsOneBlankLine(t *testing.T) {
	for body, want := range map[string]string{
		"":                        "new\n",
		"# t\n":                   "# t\n\nnew\n",
		"# t\n\npara":             "# t\n\npara\n\nnew\n",
		"# t\n\npara\n\n":         "# t\n\npara\n\nnew\n",
		"# t\r\n\r\npara\r\n":     "# t\r\n\r\npara\r\n\r\nnew\r\n",
		"# t\r\n\r\npara\r\n\r\n": "# t\r\n\r\npara\r\n\r\nnew\r\n",
	} {
		if got := AppendParagraph(body, "new\n"); got != want {
			t.Errorf("AppendParagraph(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestParagraphBreak(t *testing.T) {
	for text, want := range map[string]string{
		"x": "\n\n", "x\n": "\n", "x\n\n": "", "x\n\n\n": "", "x\n  \n": "",
		"x\n  ": "\n", "x\n\n  ": "\n", "\n": "\n", "x  ": "\n\n",
	} {
		for _, eol := range []string{"\n", "\r\n"} {
			lines := func(s string) string { return strings.ReplaceAll(s, "\n", eol) }
			if got := ParagraphBreak(lines(text), eol); got != lines(want) {
				t.Errorf("ParagraphBreak(%q) = %q, want %q", lines(text), got, lines(want))
			}
		}
	}
}

// A write to a section never leaves the body a heading twice that it held
// once or not at all: --section could name neither of the two after it. A
// heading the body already held twice is no write's doing, and stays.
func TestSectionWriteRefusesADoubledHeading(t *testing.T) {
	const body = "# t\n\n## A\n\na\n\n### x\n\n## B\n\nb\n"
	for _, c := range []struct {
		name, ref, text string
		append          bool
		candidates      []string
	}{
		{"the section's heading reworded to another's", "A", "## B\n\nr", false, []string{"## B"}},
		{"a heading below it that another section holds", "B", "### x\n\nr", false, []string{"### x"}},
		{"two at once, each named once", "B", "### x\n\n### x\n\n#### y\n\n#### y", false, []string{"### x", "#### y"}},
		{"the same words in NFD", "A", norm.NFD.String("## B") + "\n\nr", false, []string{"## B"}},
		{"a note that opens a section the body holds", "A", "## B\n\nr", true, []string{"## B"}},
		{"a note with a heading the body holds", "B", "### x\n\nr", true, []string{"### x"}},
	} {
		write := ReplaceSection
		if c.append {
			write = AppendToSection
		}
		next, _, err := write("t-1", body, c.ref, c.text)
		fe := AsError(err)
		if next != "" || fe == nil || fe.Kind != KindSectionAmbiguous || fe.Subject != "t-1" || !slices.Equal(fe.Candidates, c.candidates) || !strings.Contains(fe.Msg, "nothing was written") {
			t.Errorf("%s: = %q, %+v; want section-ambiguous with candidates %q", c.name, next, fe, c.candidates)
		}
	}

	// What the write does not double is written.
	for _, c := range []struct {
		name, body, ref, text string
		append                bool
	}{
		{"the section's own heading kept", body, "A", "## A\n\nr\n\n### x", false},
		{"another level", body, "A", "### B\n\nr", false},
		{"another case", body, "A", "## b\n\nr", false},
		{"a heading held twice before, kept", "## A\n\n### x\n\n## B\n\n### x\n", "A", "r\n\n### x\n\nr", false},
		{"a heading held twice before, a note beside it", "## A\n\n### x\n\n## B\n\n### x\n", "B", "### y\n\nr", true},
	} {
		write := ReplaceSection
		if c.append {
			write = AppendToSection
		}
		if _, _, err := write("t-1", c.body, c.ref, c.text); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// A note goes at the end of the body as it is, unless the body ends in a
// fence or a comment that would take a heading of the note into it.
func TestAppendNote(t *testing.T) {
	for _, c := range []struct{ name, body, text string }{
		{"no heading in the note", "# t\n\nx\n```\nopen\n", "more code"},
		{"a heading, the body closed", "# t\n\n```\nx\n```\n", "## C\n\nc"},
		{"a heading, the fence closed first", "# t\n\n```\nx\n", "```\n\n## C\n\nc"},
		{"a heading, the comment closed first", "# t\n\n<!--\nx\n", "-->\n\n## C\n\nc"},
		{"an empty body", "", "## C\n\nc"},
	} {
		next, err := AppendNote("t-1", c.body, c.text)
		if err != nil || next != AppendParagraph(c.body, c.text) {
			t.Errorf("%s: AppendNote = %q, %v; want the paragraph appended", c.name, next, err)
		}
	}
	for _, c := range []struct{ name, body, text, says string }{
		{"a fence", "# t\n\nx\n```\nopen\n", "## C\n\nc", "ends in a code fence that nothing closes, opened on its line 4, so the heading \"## C\""},
		{"a longer fence", "# t\n\n~~~~md\nopen", "c\n\n### C", "Start the note with a line of ~~~~ alone"},
		{"a comment", "# t\n\n<!--\nopen\n", "## C", "ends in an HTML comment that nothing closes, opened on its line 3"},
		{"a comment, how to close it", "# t\n\n<!--\nopen\n", "## C", "Start the note with a line of --> alone"},
	} {
		next, err := AppendNote("t-1", c.body, c.text)
		// The last section ends where the body does: a note to it is the same.
		if fe := AsError(func() error { _, _, err := AppendToSection("t-1", "## A\n\n"+c.body, "# t", c.text); return err }()); fe == nil || !strings.Contains(fe.Msg, "nothing closes") {
			t.Errorf("%s: AppendToSection to the last section: %+v; want the same refusal", c.name, fe)
		}
		if fe := AsError(err); next != "" || fe == nil || fe.Code != CodeValidation || fe.Subject != "t-1" || !strings.Contains(fe.Msg, c.says) || !strings.Contains(fe.Msg, "nothing was written") {
			t.Errorf("%s: AppendNote = %q, %+v; want a refusal that says %q", c.name, next, fe, c.says)
		}
	}
}

// A note that leaves a fence or a comment of its own open, written where more
// of the body follows (`note --prepend`), is refused; one that closes what it
// opens is not.
func TestRefuseLeftOpen(t *testing.T) {
	for _, text := range []string{"plain", "```\nx\n```", "<!-- x -->", "a <!-- b", "<!--\nx\n-->\n\n## C"} {
		if err := RefuseLeftOpen("t-1", text+"\n"); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, c := range []struct{ text, says string }{
		{"```\nx\n", "leaves a code fence open, opened on its line 1"},
		{"x\n\n~~~~md\ny", "End the note with a line of ~~~~ alone"},
		{"x\n<!--\ny", "leaves an HTML comment open, opened on its line 2"},
		{"<!--", "End the note with a line of --> alone"},
	} {
		fe := AsError(RefuseLeftOpen("t-1", c.text))
		if fe == nil || fe.Code != CodeValidation || fe.Subject != "t-1" || !strings.Contains(fe.Msg, c.says) || !strings.Contains(fe.Msg, "nothing was written") {
			t.Errorf("%q: %+v; want a refusal that says %q", c.text, fe, c.says)
		}
	}
}

// A note that names no section and leaves the body a heading more than once
// is written; RepeatedHeadings names each such heading once, for the note
// that says so.
func TestRepeatedHeadings(t *testing.T) {
	const body = "# t\n\n## A\n\na\n\n### x\n\n## B\n\n### x\n\n## caf\u00e9\n"
	for _, c := range []struct {
		name, note string
		want       []string
	}{
		{"no heading", "plain", nil},
		{"a new heading", "## C\n\nc", nil},
		{"a heading the body holds", "## A\n\nmore", []string{"## A"}},
		{"in NFD", norm.NFD.String("## caf\u00e9") + "\n\nr", []string{"## caf\u00e9"}},
		{"twice, named once", "## A\n\n## A", []string{"## A"}},
		{"a heading held twice already", "### x\n\nr", []string{"### x"}},
		{"another level", "### A", nil},
		{"the title", "# t", nil},
	} {
		if got := RepeatedHeadings(body, AppendParagraph(body, c.note)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q; want %q", c.name, got, c.want)
		}
	}
}
