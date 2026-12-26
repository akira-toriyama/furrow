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
//   - `<!--` at the start of a line, at any indent, opens a comment that runs
//     to the next `-->`, over blank lines and fences;
//   - `<!--` further along a line is a comment only when a `-->` follows in the
//     same paragraph, and is otherwise the four characters;
//   - `<!--` in an inline code span or a fence opens nothing.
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
}

func scanText(md string) textScan {
	var (
		parts   []TextPart
		starts  []Region
		fence   fenceScan
		comment bool
		opened  int // the line that opened the region the scan is in
	)
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		n := i + 1
		if comment {
			starts = append(starts, RegionComment)
		} else {
			inFence := fence.open != ""
			if !fence.prose(line) {
				if !inFence {
					opened = n
				}
				starts = append(starts, RegionCode)
				parts = append(parts, TextPart{Line: n, Text: line, Region: RegionCode, OpenedAt: opened})
				continue
			}
			starts = append(starts, RegionProse)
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
			if at < 0 || (strings.TrimSpace(line[:len(line)-len(rest)+at]) != "" && !closesInParagraph(rest[at:], paragraphAfter(line, lines[i+1:]))) {
				prose.WriteString(rest)
				break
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
	return textScan{parts: parts, starts: starts, fence: fence.open, comment: comment, opened: opened}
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
