package core

import (
	"slices"
	"testing"
)

// Each case marks the text it expects by region: the parts' texts, in order.
func TestTextParts(t *testing.T) {
	prose := func(n int, s string) TextPart { return TextPart{Line: n, Text: s} }
	code := func(n int, s string) TextPart { return TextPart{Line: n, Text: s, Region: RegionCode} }
	comment := func(n int, s string) TextPart { return TextPart{Line: n, Text: s, Region: RegionComment} }
	openAt := func(at int, p TextPart) TextPart { p.OpenedAt = at; return p }

	cases := []struct {
		name, md string
		want     []TextPart
	}{
		{"prose alone", "a\nb", []TextPart{prose(1, "a"), prose(2, "b")}},
		{"a closed fence", "a\n~~~\nb\n~~~\nc", []TextPart{prose(1, "a"), code(2, "~~~"), code(3, "b"), code(4, "~~~"), prose(5, "c")}},
		{"an unclosed fence runs to the end", "a\n```\nb", []TextPart{prose(1, "a"), openAt(2, code(2, "```")), openAt(2, code(3, "b"))}},
		{"only the unclosed fence is marked", "```\na\n```\n```\nb", []TextPart{code(1, "```"), code(2, "a"), code(3, "```"), openAt(4, code(4, "```")), openAt(4, code(5, "b"))}},
		{"a one-line comment", "<!-- a -->", []TextPart{comment(1, " a ")}},
		{"text around a comment is one part", "a <!-- b --> c", []TextPart{comment(1, " b "), prose(1, "a  c")}},
		{"a comment over a blank line and a fence", "<!--\na\n\n```\n-->\nb", []TextPart{comment(1, ""), comment(2, "a"), comment(3, ""), comment(4, "```"), comment(5, ""), prose(6, "b")}},
		{"an indented comment", "  <!--\n  a\n  -->", []TextPart{comment(1, ""), prose(1, "  "), comment(2, "  a"), comment(3, "  ")}},
		{"an unclosed comment runs to the end", "a\n<!-- b\n\nc", []TextPart{prose(1, "a"), openAt(2, comment(2, " b")), openAt(2, comment(3, "")), openAt(2, comment(4, "c"))}},
		{"a comment in a fence is code", "```\n<!--\n```\na", []TextPart{code(1, "```"), code(2, "<!--"), code(3, "```"), prose(4, "a")}},
		{"an inline code span opens no comment", "`<!--` hides\na", []TextPart{prose(1, "`<!--` hides"), prose(2, "a")}},
		{"a comment after an inline code span", "`<!--` <!--a-->", []TextPart{comment(1, "a"), prose(1, "`<!--` ")}},
		{"mid-line, closed in the paragraph", "a <!-- b\nc --> d", []TextPart{comment(1, " b"), prose(1, "a "), comment(2, "c "), prose(2, " d")}},
		{"mid-line, unclosed, is text", "a <!-- b\nc", []TextPart{prose(1, "a <!-- b"), prose(2, "c")}},
		{"mid-line, a blank line ends the search", "a <!-- b\n\nc -->", []TextPart{prose(1, "a <!-- b"), prose(2, ""), prose(3, "c -->")}},
		{"mid-line, a fence ends the search", "a <!-- b\n```\n-->\n```", []TextPart{prose(1, "a <!-- b"), code(2, "```"), code(3, "-->"), code(4, "```")}},
		{"mid-line, a heading ends the search", "a <!-- b\n## c -->", []TextPart{prose(1, "a <!-- b"), prose(2, "## c -->")}},
		{"mid-line on a heading, its line ends the search", "## a <!-- b\nc -->", []TextPart{prose(1, "## a <!-- b"), prose(2, "c -->")}},
		{"the shortest comments", "<!-->a\n<!--->b", []TextPart{prose(1, "a"), prose(2, "b")}},
		{"CRLF", "```\r\na\r\n```\r\n<!--\r\nb\r\n-->\r\nc", []TextPart{code(1, "```\r"), code(2, "a\r"), code(3, "```\r"), comment(4, "\r"), comment(5, "b\r"), comment(6, ""), prose(6, "\r"), prose(7, "c")}},
	}
	for _, c := range cases {
		got := slices.DeleteFunc(TextParts(c.md), func(p TextPart) bool { return p.Text == "" })
		want := slices.DeleteFunc(slices.Clone(c.want), func(p TextPart) bool { return p.Text == "" })
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q\n got %+v\nwant %+v", c.name, c.md, got, want)
		}
	}
}

// A `<!--` at the start of a line indented four columns or more past the list
// item it stands in opens no comment on a line of indented code, and is a
// mid-line one on a line that continues a paragraph. Each case is as goldmark
// (a CommonMark renderer) reads it: whether the text holds a comment, and
// whether its `## H` is a heading.
func TestTextPartsIndentedComment(t *testing.T) {
	for _, c := range []struct {
		name, md         string
		comment, heading bool
	}{
		{"indented code after a paragraph", "intro\n\n    <!--\n\n## H\n", false, true},
		{"indented code at the start", "\t<!--\n\n## H\n", false, true},
		{"three spaces are not code", "   <!--\n\n## H\n", true, false},
		{"indented code goes on over a blank line", "    code\n\n    <!--\n\n## H\n", false, true},
		{"indented code after a heading", "## A\n    <!--\n\n## H\n", false, true},
		{"indented code after a fence", "```\nx\n```\n    <!--\n\n## H\n", false, true},
		{"indented code after a thematic break", "* * *\n\n    <!--\n\n## H\n", false, true},
		{"indented code after a blockquote", "> q\n\n    <!--\n\n## H\n", false, true},
		{"a line of indented code holds no comment", "    x <!-- y -->\n\n## H\n", false, true},
		{"continuing a paragraph, unclosed", "para\n    <!--\n## H\n", false, true},
		{"continuing a paragraph, closed", "para\n    <!-- x -->\n\n## H\n", true, true},
		{"in a list item", "- a\n\n    <!--\n    c\n    -->\n\n## H\n", true, true},
		{"in a list item, by a tab", "- a\n\n\t<!--\n\t-->\n\n## H\n", true, true},
		{"in an ordered list item", "1. a\n\n    <!--\n    -->\n\n## H\n", true, true},
		{"in an ordered list item, wide", "1.  a\n\n     <!--\n     -->\n\n## H\n", true, true},
		{"in a list item, after its second paragraph", "- a\n\n  more\n\n    <!--\n    -->\n\n## H\n", true, true},
		{"in a list item, its first paragraph", "- a\n    <!--\n    -->\n## H\n", true, true},
		{"in a nested list item", "- a\n  - b\n\n      <!--\n      -->\n\n## H\n", true, true},
		{"in a list item, at the nested item's column", "- a\n  - b\n\n    <!--\n    -->\n\n## H\n", true, true},
		{"indented code in a list item", "- a\n\n      <!--\n\n## H\n", false, true},
		{"after a list that ended", "- a\n\nend\n\n    <!--\n\n## H\n", false, true},
	} {
		comment := slices.ContainsFunc(TextParts(c.md), func(p TextPart) bool { return p.Region == RegionComment })
		heading := slices.ContainsFunc(bodyHeadings(c.md, -1), func(h bodyHeading) bool { return h.text == "## H" })
		if comment != c.comment || heading != c.heading {
			t.Errorf("%s: %q: comment %v, ## H a heading %v; want %v, %v", c.name, c.md, comment, heading, c.comment, c.heading)
		}
	}
}

// Without a comment in it, a text's prose lines are eachProseLine's: a fence
// hides the same lines from a footer as from a link.
func TestTextPartsReadsFencesAsEachProseLineDoes(t *testing.T) {
	for _, md := range []string{
		"a\n````md\n```sh\nb\n```\n````\nc",
		"a\n~~~\n```\nb\n~~~\nc",
		"a\n```\n```go\nb\n```\nc",
		"```x``` is code\nb",
		"- item\n  ```\n  b\n  ```\nc",
		"- ```\n  b\n  ```\nc",
		"> ```\n> b\n> ```\nc",
		"a\n```\nb\nc",
	} {
		var want, got []int
		eachProseLine(md, func(i int, _ string) { want = append(want, i+1) })
		for _, p := range TextParts(md) {
			if p.Region == RegionProse {
				got = append(got, p.Line)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: prose lines %v, eachProseLine %v", md, got, want)
		}
	}
}

// The region each line starts in, and what the text ends in: what a reader of
// headings and a note's check ask of TextParts' reading.
func TestScanTextLineStarts(t *testing.T) {
	const P, C, H = RegionProse, RegionCode, RegionComment
	cases := []struct {
		name, md string
		starts   []Region
		fence    string
		comment  bool
		opened   int
	}{
		{"prose", "a\nb", []Region{P, P}, "", false, 0},
		{"a closed fence", "a\n```\nb\n```\nc", []Region{P, C, C, C, P}, "", false, 0},
		{"an unclosed fence", "a\n````md\nb", []Region{P, C, C}, "````", false, 2},
		{"a closed comment", "<!--\n## a\n-->\n## b", []Region{P, H, H, P}, "", false, 0},
		{"an unclosed comment", "a\n<!--\n## b", []Region{P, P, H}, "", true, 2},
		{"a comment in one line", "<!-- a -->\n## b", []Region{P, P}, "", false, 0},
		{"a fence in a comment", "<!--\n```\n-->\n## b", []Region{P, H, H, P}, "", false, 0},
	}
	for _, c := range cases {
		got := scanText(c.md)
		if !slices.Equal(got.starts, c.starts) || got.fence != c.fence || got.comment != c.comment || got.opened != c.opened {
			t.Errorf("%s: %q: starts %q, fence %q, comment %v, opened %d; want %q, %q, %v, %d",
				c.name, c.md, got.starts, got.fence, got.comment, got.opened, c.starts, c.fence, c.comment, c.opened)
		}
	}
}
