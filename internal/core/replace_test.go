package core

import (
	"maps"
	"strings"
	"testing"
)

const replaceable = "previous: [[t-0]]\n# the title\n\nintro\n\n| port | state |\n| 80 | open |\n| 81 | open |\n\n```sh\n## a comment\nmake  test\n```\n\nNext: measure.\nThen: write.\n"

// Each replacement lands where its text is, and every other byte of the body
// stays, whatever ends its lines.
func TestReplaceText(t *testing.T) {
	for name, c := range map[string]struct {
		reps []Replacement
		want [][2]string // replaceable, with these strings replaced
	}{
		"one":                       {[]Replacement{{"intro", "the intro"}}, [][2]string{{"intro", "the intro"}}},
		"a row of a table":          {[]Replacement{{"| 81 | open |", "| 81 | closed |"}}, [][2]string{{"| 81 | open |", "| 81 | closed |"}}},
		"several lines":             {[]Replacement{{"measure.\nThen: write.", "write.\n\nMeasured:\n- twice"}}, [][2]string{{"measure.\nThen: write.", "write.\n\nMeasured:\n- twice"}}},
		"in a code fence":           {[]Replacement{{"## a comment\nmake  test", "make  check"}}, [][2]string{{"## a comment\nmake  test", "make  check"}}},
		"out":                       {[]Replacement{{"| 80 | open |\n", ""}}, [][2]string{{"| 80 | open |\n", ""}}},
		"several":                   {[]Replacement{{"80 | open", "80 | shut"}, {"intro", "a word"}}, [][2]string{{"80 | open", "80 | shut"}, {"intro", "a word"}}},
		"one place once made":       {[]Replacement{{"80 | open", "80 | shut"}, {"| open |", "| ajar |"}}, [][2]string{{"80 | open", "80 | shut"}, {"81 | open", "81 | ajar"}}},
		"in what the first wrote":   {[]Replacement{{"intro", "one two"}, {"one two", "three"}}, [][2]string{{"intro", "three"}}},
		"beside the title":          {[]Replacement{{"# the title\n\nintro", "# the title\n\nthe intro"}}, [][2]string{{"intro", "the intro"}}},
		"above the title":           {[]Replacement{{"previous: [[t-0]]\n", ""}}, [][2]string{{"previous: [[t-0]]\n", ""}}},
		"the end keeps its newline": {[]Replacement{{"\nThen: write.\n", ""}}, [][2]string{{"Then: write.\n", ""}}},
		"nothing":                   {[]Replacement{{"intro", "intro"}}, nil},
	} {
		for _, eol := range []string{"\n", "\r\n"} {
			lines := func(s string) string { return strings.ReplaceAll(s, "\n", eol) }
			var reps []Replacement
			for _, r := range c.reps {
				reps = append(reps, Replacement{lines(r.Old), lines(r.New)})
			}
			want := replaceable
			for _, w := range c.want {
				want = strings.Replace(want, w[0], w[1], 1)
			}
			if got, err := ReplaceText("t-1", lines(replaceable), "furrow set t-1 --title", reps); err != nil || got != lines(want) {
				t.Errorf("%s, lines ended %q: %q, %v; want %q", name, eol, got, err, lines(want))
			}
		}
	}
	// A last line that was open stays open, and an epic's own heading is text.
	if got, err := ReplaceText("e-1", "# plan\n\nx", "", []Replacement{{"# plan", "# the plan"}}); err != nil || got != "# the plan\n\nx" {
		t.Errorf("a heading nothing else holds: %q, %v", got, err)
	}
}

func TestReplaceTextRefuses(t *testing.T) {
	const rename = "furrow set t-1 --title"
	for name, c := range map[string]struct {
		body      string
		reps      []Replacement
		at        int // which replacement, 0 for all of them together
		olds, new int
		says      []string
	}{
		"nowhere":                    {"", []Replacement{{"intro ", "a word"}}, 1, 0, 0, []string{"replacement 1 of 1", "nowhere", "white space included", "`furrow show t-1`", "double each backslash"}},
		"nowhere, to be taken out":   {"", []Replacement{{"intro ", ""}}, 1, 0, 0, []string{"an earlier run that took it out"}},
		"the second nowhere":         {"", []Replacement{{"intro", "x"}, {"intro", "y"}}, 2, 0, 0, []string{"replacement 2 of 2", "as the replacements before it leave it"}},
		"in several places":          {"", []Replacement{{"open", "shut"}}, 1, 2, 0, []string{"2 places", "around the place you mean"}},
		"in places that overlap":     {"# t\n\n|--|--|\n", []Replacement{{"|--|", "|:-|"}}, 1, 2, 0, []string{"2 places"}},
		"made already":               {"# t\n\nthe intro\n", []Replacement{{"an intro", "the intro"}}, 1, 0, 1, []string{"`new` is there already", "an earlier run", "copy `old`"}},
		"made already, new adds":     {"# t\n\n- a\n- b\n", []Replacement{{"- a\n", "- a\n- b\n"}}, 1, 1, 1, []string{"reads `new` already", "An earlier run"}},
		"made already, new prefixes": {"# t\n\naxa b\n", []Replacement{{"a b", "axa b"}}, 1, 1, 1, []string{"reads `new` already"}},
		"line breaks of another kind": {strings.ReplaceAll(replaceable, "\n", "\r\n"), []Replacement{{"measure.\nThen", "Then"}}, 1, 0, 1,
			[]string{`ends its lines with \r\n`}},
		"the title":               {"", []Replacement{{"intro", "x"}, {"# the title", "# a title"}}, 2, 1, 0, []string{"replacement 2 of 2", `"# the title"`, "`furrow set t-1 --title \"<title>\"`"}},
		"the title, joined":       {"", []Replacement{{"title\n\nintro", "title intro"}}, 1, 1, 0, []string{"title line"}},
		"the title, taken out":    {"", []Replacement{{"# the title\n", ""}}, 1, 1, 0, []string{"title line"}},
		"the title, pushed below": {"", []Replacement{{"# the title", "text\n# the title"}}, 1, 1, 0, []string{"title line"}},
		"all of the body":         {"text\n", []Replacement{{"text", " "}}, 0, 0, 0, []string{"empty"}},
	} {
		if c.body == "" {
			c.body = replaceable
		}
		got, err := ReplaceText("t-1", c.body, rename, c.reps)
		fe := AsError(err)
		if fe == nil || got != "" || fe.Code != CodeValidation || fe.Kind != KindValidation || fe.Subject != "t-1" {
			t.Errorf("%s: %q, %+v; want a validation refusal about t-1 and no body", name, got, err)
			continue
		}
		for _, want := range append(c.says, "nothing was written") {
			if !strings.Contains(strings.ToLower(fe.Msg), strings.ToLower(want)) {
				t.Errorf("%s: %q does not say %q", name, fe.Msg, want)
			}
		}
		if c.at == 0 {
			continue
		}
		want := map[string]any{"replacement": c.at, "old_matches": c.olds, "new_matches": c.new}
		if details, _ := fe.Details.(map[string]any); !maps.Equal(details, want) {
			t.Errorf("%s: details = %v, want %v", name, fe.Details, want)
		}
	}
}
