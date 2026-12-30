package core

import (
	"slices"
	"strings"
)

// Region says where a piece of a markdown text stands for a reader of the
// rendered page. The values are part of `furrow apply --json` (`inside`).
type Region string

const (
	// RegionProse is text the page shows as text.
	RegionProse Region = ""
	// RegionCode is a line of a fenced code block, its fences included.
	RegionCode Region = "code-block"
	// RegionComment is the text of an HTML comment, which the page does not show.
	RegionComment Region = "html-comment"
)

// TextPart is what one line of a text holds in one region. A line that a
// comment starts or ends in gives a part for the comment's text and one for
// the rest of the line, joined.
type TextPart struct {
	Line   int // 1-based
	Text   string
	Region Region
	// OpenedAt is the line that opens a region nothing closes, which then runs
	// to the end of the text; 0 for prose and for a closed region.
	OpenedAt int
}

const (
	commentOpen  = "<!--"
	commentClose = "-->"
)

// TextParts splits a markdown text into its prose, its fenced code and its
// HTML comments. Fences are fenceScan's, so code here is what ExtractLinks
// calls code. Comments are read as GitHub renders them:
//   - `<!--` at the start of a line opens a comment that runs to the next
//     `-->`, over blank lines and fences;
//   - `<!--` further along a line is a comment only when a `-->` follows in the
//     same paragraph, and is otherwise the four characters. So is one at the
//     start of a line indented four columns or more past the list item it
//     stands in, when the line continues a paragraph;
//   - `<!--` in an inline code span or a fence opens nothing, and nor does
//     one on a line of indented code: a line indented so that does not
//     continue a paragraph (blockScan).
//
// Only a fence or a comment at the start of a line can be left unclosed.
func TextParts(md string) []TextPart { return scanText(md).parts }

// textScan is TextParts' reading of a text, with what a reader of its lines
// needs besides the parts.
type textScan struct {
	parts []TextPart
	// starts[i] is the region line i (0-based) starts in: RegionCode for a
	// line of a fence, its fences included, RegionComment for a line that an
	// HTML comment opened above runs into, RegionProse for any other. Only a
	// line that starts in prose can be a heading (bodyHeadings).
	starts []Region
	// fence is the run of the fence the text ends in, "" for none; comment
	// says whether it ends in an HTML comment; opened is the 1-based line
	// that opened what it ends in, 0 when it ends in prose.
	fence   string
	comment bool
	opened  int
	// blocks is the paragraph and the list items the last line stands in.
	blocks blockScan
}

// unclosed names what the text ends in, for a message, and the line that
// closes it: the fence's run, or `-->`. Only for a scan with opened set.
func (s textScan) unclosed() (what, closer string) {
	if s.comment {
		return "an HTML comment", commentClose
	}
	return "a code fence", s.fence
}

func scanText(md string) textScan {
	var (
		parts   []TextPart
		starts  []Region
		fence   fenceScan
		blocks  blockScan
		comment bool
		opened  int // the line that opened the region the scan is in
	)
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		n := i + 1
		code, inline := false, false
		if comment {
			starts = append(starts, RegionComment)
			blocks.para = false
		} else {
			inFence := fence.open != ""
			if !fence.prose(line) {
				if !inFence {
					opened = n
					blocks.read(line)
				}
				blocks.para = false
				starts = append(starts, RegionCode)
				parts = append(parts, TextPart{Line: n, Text: line, Region: RegionCode, OpenedAt: opened})
				continue
			}
			starts = append(starts, RegionProse)
			code, inline = blocks.read(line)
		}
		var prose strings.Builder
		for rest := line; ; {
			if comment {
				end := strings.Index(rest, commentClose)
				if end < 0 {
					parts = append(parts, TextPart{Line: n, Text: rest, Region: RegionComment, OpenedAt: opened})
					break
				}
				parts = append(parts, TextPart{Line: n, Text: rest[:end], Region: RegionComment, OpenedAt: opened})
				rest, comment = rest[end+len(commentClose):], false
				continue
			}
			at := commentStart(rest)
			if at >= 0 && strings.TrimSpace(line[:len(line)-len(rest)+at]) != "" {
				inline = true
			}
			if at < 0 || code || (inline && !closesInParagraph(rest[at:], paragraphAfter(line, lines[i+1:]))) {
				prose.WriteString(rest)
				break
			}
			if !inline {
				blocks.para = false // a comment that starts a line is a block of its own
			}
			prose.WriteString(rest[:at])
			rest, comment, opened = rest[at+len(commentOpen):], true, n
			// `<!-->` and `<!--->` are whole comments: the dashes that open
			// one can be the dashes that close it.
			if strings.HasPrefix(rest, ">") || strings.HasPrefix(rest, "->") {
				rest, comment = rest[strings.Index(rest, ">")+1:], false
			}
		}
		if prose.Len() > 0 {
			parts = append(parts, TextPart{Line: n, Text: prose.String()})
		}
	}
	unclosed := fence.open != "" || comment
	for i := range parts {
		if !unclosed || parts[i].OpenedAt != opened {
			parts[i].OpenedAt = 0
		}
	}
	if !unclosed {
		opened = 0
	}
	return textScan{parts: parts, starts: starts, fence: fence.open, comment: comment, opened: opened, blocks: blocks}
}

// blockScan follows, line by line, the little of a text's blocks that tells
// a line of indented code: one indented four columns or more past the list
// item it stands in (CommonMark's list item content), that does not continue
// a paragraph. Blockquotes, and a list item's lazy lines past the first, are
// not followed.
type blockScan struct {
	items []int // the content columns of the list items open, innermost last
	para  bool  // the line before is a line of a paragraph
}

// read takes the next line, and says whether it is a line of indented code,
// and whether it is indented so and continues a paragraph, where a `<!--` at
// its start is one further along a line.
func (b *blockScan) read(line string) (code, inline bool) {
	if strings.TrimSpace(line) == "" {
		b.para = false
		return false, false
	}
	indent, _ := columns(line, 0, 0)
	if !b.para {
		b.close(indent)
	}
	deep := indent-b.inner() >= 4
	switch content, ok := listContent(line); {
	case deep && !b.para:
		return true, false
	case deep:
		return false, true
	case ok:
		b.close(indent)
		b.items = append(b.items, content)
		b.para = true
	default:
		level, _ := atxHeading(line)
		b.para = level == 0 && !thematicBreak(line)
	}
	return false, false
}

// runsOn reports whether line, right under the last one read, goes on with the
// paragraph that one is in: the next line of a wrapped text, the next row of a
// table, the underline of a heading.
func (b *blockScan) runsOn(line string) bool {
	text := strings.TrimSpace(line)
	if !b.para || text == "" {
		return false
	}
	if indent, _ := columns(line, 0, 0); indent-b.inner() >= 4 {
		return true // too deep to begin a block of its own
	}
	level, _ := atxHeading(line)
	_, item := listContent(line)
	rule := thematicBreak(line) && text[0] != '-' // a run of dashes is a heading's underline here
	return level == 0 && !item && !rule && !strings.HasPrefix(text, commentOpen) && new(fenceScan).prose(line)
}

// close ends the list items a line indented indent columns, not part of a
// paragraph above it, does not stand in.
func (b *blockScan) close(indent int) {
	for len(b.items) > 0 && b.items[len(b.items)-1] > indent {
		b.items = b.items[:len(b.items)-1]
	}
}

// inner is the content column of the innermost list item open, 0 for none.
func (b *blockScan) inner() int {
	if len(b.items) == 0 {
		return 0
	}
	return b.items[len(b.items)-1]
}

// columns is the column after the run of spaces and tabs of line from byte i
// at column col, a tab running to the next multiple of four, and the byte
// that ends the run.
func columns(line string, i, col int) (int, int) {
	for ; i < len(line); i++ {
		switch line[i] {
		case ' ':
			col++
		case '\t':
			col += 4 - col%4
		default:
			return col, i
		}
	}
	return col, i
}

// listContent is the column where the content of a list item that line
// starts would stand — after a `-`, `+` or `*`, or one to nine digits and a
// `.` or `)`, and the one to four columns of space after it — and whether line
// starts one.
func listContent(line string) (int, bool) {
	line = strings.TrimRight(line, "\r")
	indent, i := columns(line, 0, 0)
	j := i
	for j < len(line) && j-i < 9 && line[j] >= '0' && line[j] <= '9' {
		j++
	}
	switch {
	case j > i && j < len(line) && (line[j] == '.' || line[j] == ')'):
		j++
	case j == i && j < len(line) && strings.IndexByte("-+*", line[j]) >= 0 && !thematicBreak(line):
		j++
	default:
		return 0, false
	}
	marker := indent + j - i
	if j == len(line) {
		return marker + 1, true
	}
	if line[j] != ' ' && line[j] != '\t' {
		return 0, false
	}
	col, k := columns(line, j, marker)
	if k == len(line) || col-marker > 4 {
		return marker + 1, true // the content is indented code, or none
	}
	return col, true
}

// thematicBreak reports whether line is three or more `-`, `*` or `_` alone,
// spaces between them allowed.
func thematicBreak(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || strings.IndexByte("-*_", t[0]) < 0 {
		return false
	}
	n := 0
	for _, r := range t {
		switch {
		case r == rune(t[0]):
			n++
		case r != ' ' && r != '\t':
			return false
		}
	}
	return n >= 3
}

// paragraphAfter is the lines after line that its paragraph can run on to:
// none when line is a heading, which is a paragraph of one line.
func paragraphAfter(line string, after []string) []string {
	if level, _ := atxHeading(line); level > 0 {
		return nil
	}
	return after
}

// commentStart is the index of the first `<!--` of s outside an inline code
// span, or -1.
func commentStart(s string) int {
	spans := inlineCodeSpans(s)
	for from := 0; ; {
		at := strings.Index(s[from:], commentOpen)
		if at < 0 {
			return -1
		}
		at += from
		if !slices.ContainsFunc(spans, func(sp [2]int) bool { return sp[0] <= at && at < sp[1] }) {
			return at
		}
		from = at + len(commentOpen)
	}
}

// closesInParagraph reports whether the comment that s starts with closes on
// its own line or on one of the lines after it, before a blank line, a fence
// or a heading ends the paragraph.
func closesInParagraph(s string, after []string) bool {
	if strings.Contains(s[len("<!"):], commentClose) {
		return true
	}
	for _, line := range after {
		if level, _ := atxHeading(line); level > 0 || strings.TrimSpace(line) == "" || !new(fenceScan).prose(line) {
			return false
		}
		if strings.Contains(line, commentClose) {
			return true
		}
	}
	return false
}
