package core

import (
	"slices"
	"strings"
	"testing"
)

const besideBody = `previous: [[t-0001]]
# a long one

intro, first line
intro, second line
## Plan

- item a
  goes on
  - below a
- item b

  more of b
- item b, again

**Notes the leads added**
1. one

| a | b |
|---|---|
| 1 | 2 |

` + "```sh\nrun it\n```" + `

<!-- hidden
line -->

- twice

## Result

- twice

last
`

func TestInsertBeside(t *testing.T) {
	cases := []struct {
		name, body, ref string
		after           bool
		text, want      string // want is what the body reads in place of ref's line
		line            string
	}{
		{"a part of a line, the note set off on both sides", "x\n\n**The rule** holds\n- a\n", "The rule", false, "new\n\n- p\n\n", "x\n\nnew\n\n- p\n\n**The rule** holds\n- a\n", "**The rule** holds"},
		{"after it, where no blank line stands", "x\n\n**The rule** holds\n- a\n", "The rule", true, "new", "x\n\n**The rule** holds\n\nnew\n\n- a\n", "**The rule** holds"},
		{"the blank lines there are kept", "a\n\n\nb\n", "a", true, "new", "a\n\nnew\n\n\nb\n", "a"},
		{"between two items", "- a\n- b\n", "- b", false, "- new", "- a\n\n- new\n\n- b\n", "- b"},
		{"below a heading, first in its section", "# t\n\n## S\n\nold\n", "## S", true, "new", "# t\n\n## S\n\nnew\n\nold\n", "## S"},
		{"below the title", "# t\n\nold\n", "# t", true, "new", "# t\n\nnew\n\nold\n", "# t"},
		{"the first line of a body without a title", "a\n", "a", false, "new", "new\n\na\n", "a"},
		{"the last line", "a\n\nb\n", "b", true, "new", "a\n\nb\n\nnew\n", "b"},
		{"a last line that is not ended", "a\n\nb", "b", true, "new", "a\n\nb\n\nnew\n", "b"},
		{"a whole line that another line holds too", "## Result\n\n## Result (review)\n", "## Result", true, "new", "## Result\n\nnew\n\n## Result (review)\n", "## Result"},
		{"above a fence", "a\n```\nx\n```\nb\n", "a", true, "new", "a\n\nnew\n\n```\nx\n```\nb\n", "a"},
		{"below the line that closes a fence", "```\nx\n```  \nb\n", "b", false, "new", "```\nx\n```  \n\nnew\n\nb\n", "b"},
		{"inside an item, indented as it is", "- a\n\n  more\n- b\n", "- a", true, "  new\n\n  - p", "- a\n\n  new\n\n  - p\n\n  more\n- b\n", "- a"},
		{"an item, indented as the items below it are", "a\n\n   - b\n", "- b", false, "   - n", "a\n\n   - n\n\n   - b\n", "   - b"},
		{"a text decomposed, a ref composed", "x\n\ncafe\u0301\n", "caf\u00e9", false, "new", "x\n\nnew\n\ncafe\u0301\n", "cafe\u0301"},
		{"a fence left open with nothing after it", "a\n", "a", true, "```\nx", "a\n\n```\nx\n", "a"},
		{"a heading after a rule, a comment or a quote mark's own line", "a\n***\nb\n", "a", true, "new", "a\n\nnew\n\n***\nb\n", "a"},
		{"above a comment", "a\n<!-- c -->\nb\n", "a", true, "new", "a\n\nnew\n\n<!-- c -->\nb\n", "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			next, line, err := InsertBeside("t-1", c.body, c.ref, c.after, c.text)
			if err != nil || next != c.want || line != c.line {
				t.Errorf("InsertBeside(%q, %q, after=%v) =\n%q, line %q, %v\nwant\n%q, line %q", c.body, c.ref, c.after, next, line, err, c.want, c.line)
			}
			// The lines it adds end as the body's do.
			crlf := strings.NewReplacer("\n", "\r\n")
			next, line, err = InsertBeside("t-1", crlf.Replace(c.body), c.ref, c.after, crlf.Replace(c.text))
			if want := crlf.Replace(c.want); strings.Contains(c.body, "\n") && (err != nil || next != want || line != c.line) {
				t.Errorf("with \\r\\n: %q, line %q, %v; want %q", next, line, err, want)
			}
		})
	}
}

func TestInsertBesideRefusals(t *testing.T) {
	long := strings.Repeat("- x\n", 2) + "- x1\n- x2\n- x3\n- x4\n- x5\n- x6\n- x7\n- x8\n- x9\n- xa\n- xb\n"
	cases := []struct {
		name, body, ref string
		after           bool
		text, msg       string
		candidates      []string
		matches         any
	}{
		{"no such line", besideBody, "nowhere at all", false, "n", "no line of the body of t-1 holds", nil, 0},
		{"no such line, but for its markup and case", besideBody, "the leads ADDED:", false, "n", "only in case, white space or markup", []string{"**Notes the leads added**"}, 0},
		{"several lines", besideBody, "item b", false, "n", "2 lines of the body of t-1 hold", []string{"- item b", "- item b, again"}, 2},
		{"several lines that read the same", besideBody, "- twice", false, "n", "no text tells them apart", []string{"- twice"}, 2},
		{"more lines than are worth listing", long, "x", false, "n", "(the first 10 of 12)", []string{"- x", "- x1", "- x2", "- x3", "- x4", "- x5", "- x6", "- x7", "- x8", "- x9"}, 13},
		{"more than one line", besideBody, "item a\n  goes on", false, "n", "is several lines", nil, nil},
		{"above the title", besideBody, "# a long one", false, "n", "above the title line", nil, nil},
		{"between the back-link and the title", besideBody, "previous:", true, "n", "above the title line", nil, nil},
		{"in a fence", besideBody, "run it", false, "n", "inside a code fence, opened on line 23", nil, nil},
		{"below the line that opens a fence", besideBody, "```sh", true, "n", "inside a code fence, opened on line 23", nil, nil},
		{"in a comment", besideBody, "line -->", false, "n", "inside an HTML comment, opened on line 27", nil, nil},
		{"in a fence nothing closes", "a\n\n```\nx\n", "x", true, "n", "inside a code fence, opened on line 3", nil, nil},
		{"in a paragraph", besideBody, "intro, second", false, "n", "pass that one to --before", []string{"intro, first line"}, nil},
		{"in a paragraph, from its first line", besideBody, "intro, first", true, "n", "pass that one to --after", []string{"intro, second line"}, nil},
		{"in an item's paragraph", besideBody, "- item a", true, "n", "in the middle of a paragraph", []string{"  goes on"}, nil},
		{"in a table", besideBody, "| 1 | 2 |", false, "n", "a paragraph or a table", []string{"| a | b |"}, nil},
		{"above a line too deep to begin a list", "a\n    - b\n", "a", true, "n", "in the middle of a paragraph", []string{"    - b"}, nil},
		{"above the underline of a heading", "Title\n---\n", "Title", true, "n", "a paragraph or a table", []string{"---"}, nil},
		{"between an item and what is below it", besideBody, "  goes on", true, "- n", "by 2 spaces", nil, nil},
		{"between an item and the rest of it", besideBody, "more of b", false, "  n\n\nn", "by 2 spaces", nil, nil},
		{"an item that would take in the items below it", "14. a\n   - b\n   - c\n", "- b", true, "- n", "by 3 spaces", nil, nil},
		{"a fence left open", besideBody, "**Notes", false, "```\nn", "leaves a code fence open", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			next, _, err := InsertBeside("t-1", c.body, c.ref, c.after, c.text)
			fe := AsError(err)
			if fe == nil || next != "" {
				t.Fatalf("InsertBeside = %q, %v; want a refusal", next, err)
			}
			details, _ := fe.Details.(map[string]any)
			if fe.Code != CodeValidation || fe.Subject != "t-1" || !strings.Contains(fe.Msg, c.msg) || !strings.Contains(fe.Msg, "nothing was written") ||
				!slices.Equal(fe.Candidates, c.candidates) || details["line_matches"] != c.matches {
				t.Errorf("%+v; want exit 2 saying %q, candidates %q, matches %v", fe, c.msg, c.candidates, c.matches)
			}
		})
	}
}

// Beside every line that can be named, on either side, a note is refused or
// goes in as one piece that leaves the rest of the body reading as it did: the
// same lines, each in the region it was in, under the same headings.
func TestInsertBesideKeepsTheRestOfTheBody(t *testing.T) {
	was := scanText(besideBody).starts
	lines := strings.Split(besideBody, "\n")
	in, refused := 0, 0
	for i, ref := range lines {
		for _, after := range []bool{false, true} {
			next, _, err := InsertBeside("t-1", besideBody, ref, after, "NOTE")
			if strings.TrimSpace(ref) == "" || err != nil {
				refused++
				continue
			}
			in++
			at := i
			if after {
				at++
			}
			now := scanText(next).starts
			rows := strings.Split(next, "\n")
			first := slices.Index(rows, "NOTE")
			added := len(rows) - len(lines)
			end := at + added // the row of next that holds the line the note came before
			if first < at || first >= end || rows[first-1] != "" || rows[first+1] != "" || strings.TrimSpace(strings.Join(rows[at:end], "")) != "NOTE" {
				t.Errorf("beside %q (after=%v): the note is not a paragraph of its own:\n%s", ref, after, next)
				continue
			}
			if !slices.Equal(slices.Delete(slices.Clone(rows), at, end), lines) || !slices.Equal(slices.Delete(slices.Clone(now), at, end), was) {
				t.Errorf("beside %q (after=%v): the rest of the body changed:\n%s", ref, after, next)
			}
		}
	}
	if in < 15 || refused < 15 {
		t.Errorf("%d places took the note and %d refused it; the body is meant to have many of both", in, refused)
	}
}
