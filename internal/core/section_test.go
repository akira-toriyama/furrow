package core

import (
	"slices"
	"strings"
	"testing"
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
	for _, body := range []string{"", "# only a title\n", "# a title\n\ntext\n```\n## in a fence\n```\n"} {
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
	}{
		{name: "the text", ref: "Step 2", want: "### Step 2"},
		{name: "the line", ref: "### Step 2", want: "### Step 2"},
		{name: "spaced and closed as the body may be", ref: " ##  Result   (review) ## ", want: "## Result (review)"},
		{name: "how one begins", ref: "Res", want: "## Result (review)"},
		{name: "how one of that level begins", ref: "## Res", want: "## Result (review)"},
		{name: "another level", ref: "### Result (review)", candidates: all},
		{name: "exact wins over a longer one", body: more, ref: "Plan", want: "## Plan"},
		{name: "a text that begins with #", body: more, ref: "#5", want: "## #5 later"},
		{name: "how two begin", ref: "### Step", candidates: []string{"### Step 1", "### Step 2", "### Step 1"}},
		{name: "one heading twice", ref: "Step 1", candidates: []string{"### Step 1", "### Step 1"}},
		{name: "one text at two levels", body: more, ref: "Appendix", candidates: []string{"# Appendix", "#### Appendix"}},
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
		if fe.Code != CodeValidation || fe.Kind != KindValidation || fe.Subject != "t-1" || !slices.Equal(fe.Candidates, c.candidates) {
			t.Errorf("%s: FindSection(%q) refused with %+v, want candidates %q", c.name, c.ref, fe, c.candidates)
		}
	}
	if _, err := FindSection("t-1", "# a title\n\ntext\n", "text"); err == nil || !strings.Contains(err.Error(), "has no headings") {
		t.Errorf("a body with no headings: %v", err)
	}
}
