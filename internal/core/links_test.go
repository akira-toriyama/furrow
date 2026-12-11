package core

import (
	"reflect"
	"slices"
	"testing"
)

func TestExtractLinks(t *testing.T) {
	re := LinkPattern("t-")
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"single ref", "see [[t-abc]] for context", []string{"t-abc"}},
		{"multiple refs in order", "[[t-9zz]] then [[t-abc]]", []string{"t-9zz", "t-abc"}},
		{"dedupes, keeps first-seen order", "[[t-abc]] and again [[t-abc]] and [[t-9zz]]", []string{"t-abc", "t-9zz"}},
		{"bare ids are not links", "t-abc is mentioned but not linked", nil},
		{"non-id bracket content ignored", "[[not-a-task]] and [[wiki page]]", nil},
		{"legacy numeric ids", "[[t-0042]]", []string{"t-0042"}},
		{"no links", "just prose", nil},
		{"inline code span is not a link", "document the notation with `[[t-x]]`", nil},
		{"double-backtick code span is not a link", "use ``[[t-abc]]`` as an example", nil},
		{"fenced block is not a link", "```\nexample: [[t-abc]]\n```", nil},
		{"real link in prose survives a nearby code span", "see [[t-9zz]] but not `[[t-x]]`", []string{"t-9zz"}},
		// A backtick run with no closer of the same length is ordinary text
		// (CommonMark), not a span reaching the end of the line — the old walker
		// hid every link after a stray backtick, and `furrow rm` deleted a task
		// its body still pointed at (t-q5fk).
		{"unclosed run before a link is literal", "a `x`` [[t-aaa]] still live?", []string{"t-aaa"}},
		{"unclosed double run before a link is literal", "a ``x` [[t-bbb]]", []string{"t-bbb"}},
		{"lone backtick before a link is literal", "stray ` then [[t-ccc]]", []string{"t-ccc"}},
		// The closer is the NEXT run of the same length, wherever it is: here the
		// first two lone backticks pair up around " then ", and the third has no
		// partner — so both links are prose.
		{"a lone run closes at the next lone run", "stray ` then `[[t-x]]` but [[t-ddd]]", []string{"t-x", "t-ddd"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractLinks(c.text, re)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("ExtractLinks(%q) = %v, want %v", c.text, got, c.want)
			}
		})
	}
}

func TestLinkPatternHonorsPrefix(t *testing.T) {
	// A non-default id prefix must drive the [[...]] shape too, so the notation
	// tracks whatever [ids].prefix the board is configured with.
	re := LinkPattern("issue-")
	got := ExtractLinks("[[issue-7]] but not [[t-abc]]", re)
	want := []string{"issue-7"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("with prefix issue-: got %v, want %v", got, want)
	}
}

// UnlinkIDs turns the named [[id]]s into bare ids outside code, leaves other
// links and every code-quoted example verbatim, and counts what it changed.
func TestUnlinkIDs(t *testing.T) {
	re := LinkPattern("t-")
	in := "see [[t-aa]] and [[t-bb]], `[[t-aa]]` stays\n```\n[[t-aa]]\n```\n[[t-aa]] again"
	got, n := UnlinkIDs(in, re, map[string]bool{"t-aa": true})
	want := "see t-aa and [[t-bb]], `[[t-aa]]` stays\n```\n[[t-aa]]\n```\nt-aa again"
	if got != want || n != 2 {
		t.Errorf("UnlinkIDs = %q (n=%d), want %q (n=2)", got, n, want)
	}
	if links := ExtractLinks(got, re); len(links) != 1 || links[0] != "t-bb" {
		t.Errorf("links after unlink = %v, want [t-bb]", links)
	}

	// The rewrite side walks spans by the same rule as the read side: a link
	// after an unclosed backtick run is live to both, so the unlink lands.
	stray := "a `x`` [[t-aa]] end"
	got, n = UnlinkIDs(stray, re, map[string]bool{"t-aa": true})
	if want := "a `x`` t-aa end"; got != want || n != 1 {
		t.Errorf("UnlinkIDs after a stray run = %q (n=%d), want %q (n=1)", got, n, want)
	}
}

// bite-exempt: characterization. The pattern moved here from internal/app
// unchanged (t-w8vh); this pins what its readers already relied on.
func TestPreviousLink(t *testing.T) {
	cases := []struct {
		name, body, id string
		ok             bool
	}{
		{"the link alone", "previous: [[t-k3m9p]]", "t-k3m9p", true},
		{"above the prose", "previous: [[t-k3m9p]]\n\n# Chore\n", "t-k3m9p", true},
		{"CRLF line ending", "previous: [[t-k3m9p]]\r\n# Chore\r\n", "t-k3m9p", true},
		{"trailing blanks", "previous: [[t-k3m9p]] \t\n", "t-k3m9p", true},
		{"a legacy numeric id", "previous: [[t-0042]]\n", "t-0042", true},
		{"below the first line", "# Chore\nprevious: [[t-k3m9p]]\n", "", false},
		{"after a blank first line", "\nprevious: [[t-k3m9p]]\n", "", false},
		{"a bare leading link is the operator's", "[[t-k3m9p]]\n", "", false},
		{"words after the link", "previous: [[t-k3m9p]] and more\n", "", false},
		{"indented", " previous: [[t-k3m9p]]\n", "", false},
		{"a BOM ahead of it", "\xef\xbb\xbfprevious: [[t-k3m9p]]\n", "", false},
		{"an empty link", "previous: [[]]\n", "", false},
		{"an empty body", "", "", false},
	}
	for _, c := range cases {
		if id, ok := PreviousLink(c.body); id != c.id || ok != c.ok {
			t.Errorf("%s: PreviousLink(%q) = %q, %v; want %q, %v", c.name, c.body, id, ok, c.id, c.ok)
		}
	}
}

// Fences close as CommonMark closes them: on the opening character, at least
// as long, with nothing after it. A ``` line inside a ```` or ~~~ fence is
// code, and a line that opens with ```x``` is an inline code span, not a fence.
func TestEachProseLineFences(t *testing.T) {
	cases := []struct {
		name, md string
		prose    []int
	}{
		{"backtick pair", "a\n```\nb\n```\nc", []int{0, 4}},
		{"tilde pair", "a\n~~~\nb\n~~~\nc", []int{0, 4}},
		{"``` inside ````", "a\n````md\n```sh\nb\n```\n````\nc", []int{0, 6}},
		{"``` inside ~~~", "a\n~~~\n```\nb\n~~~\nc", []int{0, 5}},
		{"a longer run closes", "a\n```\nb\n`````\nc", []int{0, 4}},
		{"a run with text after it does not close", "a\n```\n```go\nb\n```\nc", []int{0, 5}},
		{"```x``` opens nothing", "```x``` is code\nb", []int{0, 1}},
		{"a ~~~ info string may hold a `", "a\n~~~ `x`\nb\n~~~\nc", []int{0, 4}},
		{"a run of two opens nothing", "~~gone~~ now\nb", []int{0, 1}},
		{"an indented fence", "- item\n  ```\n  b\n  ```\nc", []int{0, 4}},
		{"an unclosed fence runs to the end", "a\n```\nb\nc", []int{0}},
	}
	for _, c := range cases {
		var got []int
		eachProseLine(c.md, func(i int, _ string) { got = append(got, i) })
		if !slices.Equal(got, c.prose) {
			t.Errorf("%s: prose lines %v, want %v", c.name, got, c.prose)
		}
	}
}
