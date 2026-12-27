package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

const longBody = "# a long one\n\nintro\n\n## Findings\n\n- x\n\n### Detail\n\ny\n\n\n## Result (review)\n\nok\n"

// partRead is what --section and --outline change in a `show --json` object.
type partRead struct {
	Lane    string         `json:"lane"`
	Body    *string        `json:"body"`
	Outline *[]headingView `json:"outline"`
}

func readPart(t *testing.T, args ...string) partRead {
	t.Helper()
	var p partRead
	out := mustRun(t, append([]string{"--json"}, args...)...)
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return p
}

// The text is the section alone, and `body` its bytes: as many as --outline
// counts. A task, an archived task and an epic answer alike.
func TestShowSectionAndOutline(t *testing.T) {
	initStore(t)
	task := addTask(t, "a long one", "--body", longBody)
	epic := addEpic(t, "a long one", "--body", longBody)
	retired := addTask(t, "a long one", "--body", longBody)
	mustRun(t, "done", retired)
	mustRun(t, "archive", retired, "--yes")

	outline := []headingView{{2, "## Findings", 34}, {3, "### Detail", 16}, {2, "## Result (review)", 23}}
	for _, read := range [][]string{{"show", task}, {"show", retired, "--archived"}, {"show", epic}, {"epic", "show", epic}} {
		with := func(args ...string) []string { return append(slices.Clone(read), args...) }

		if got, want := mustRun(t, with("--outline")...), "34  ## Findings\n16  ### Detail\n23  ## Result (review)\n"; got != want {
			t.Errorf("%v --outline = %q, want %q", read, got, want)
		}
		p := readPart(t, with("--outline")...)
		if p.Lane == "" || p.Body != nil || p.Outline == nil || !slices.Equal(*p.Outline, outline) {
			t.Errorf("%v --outline --json = %+v, want the metadata, no body and %+v", read, p, outline)
		}

		if got, want := mustRun(t, with("--section", "Findings")...), "## Findings\n\n- x\n\n### Detail\n\ny\n"; got != want {
			t.Errorf("%v --section Findings = %q, want %q", read, got, want)
		}
		for _, h := range outline {
			p := readPart(t, with("--section", h.Heading)...)
			if p.Lane == "" || p.Outline != nil || p.Body == nil || len(*p.Body) != h.Bytes || !strings.HasPrefix(*p.Body, h.Heading+"\n") {
				t.Errorf("%v --section %q --json = %+v, want its %d bytes as the body", read, h.Heading, p, h.Bytes)
			}
		}

		// In the order written, one blank line between two.
		two := with("--section", "### Detail", "--section", "Result")
		want := "### Detail\n\ny\n\n## Result (review)\n\nok\n"
		if got := mustRun(t, two...); got != want {
			t.Errorf("%v = %q, want %q", two, got, want)
		}
		if p := readPart(t, two...); p.Body == nil || *p.Body != want {
			t.Errorf("%v --json = %+v, want the body %q", two, p, want)
		}
	}

	bare := addTask(t, "no headings")
	if got := mustRun(t, "show", bare, "--outline"); got != "(no headings)\n" {
		t.Errorf("--outline of a body with no headings = %q", got)
	}
	if p := readPart(t, "show", bare, "--outline"); p.Outline == nil || *p.Outline == nil || len(*p.Outline) != 0 {
		t.Errorf("--outline --json of a body with no headings = %+v, want []", p)
	}
}

func TestShowSectionWithBacklinks(t *testing.T) {
	initStore(t)
	id := addTask(t, "a long one", "--body", longBody)
	from := addTask(t, "links here", "--body", "see [["+id+"]]")
	tail := "\nMentioned in:\n  " + from + "  links here\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--section", "Result"}, "## Result (review)\n\nok\n"},
		{[]string{"--outline"}, "34  ## Findings\n16  ### Detail\n23  ## Result (review)\n"},
	} {
		args := append([]string{"show", id, "--backlinks"}, c.args...)
		if got := mustRun(t, args...); got != c.want+tail {
			t.Errorf("%v = %q, want %q", args, got, c.want+tail)
		}
		if out := mustRun(t, append(args, "--json")...); !strings.Contains(out, `"mentioned_by": [`) {
			t.Errorf("%v --json has no mentioned_by:\n%s", args, out)
		}
	}
}

// One section that cannot be found prints none of them, and the refusal is the
// same through both entrances to an epic.
func TestShowSectionRefusals(t *testing.T) {
	initStore(t)
	task := addTask(t, "a long one", "--body", longBody)
	epic := addEpic(t, "a long one", "--body", longBody)
	all := []string{"## Findings", "### Detail", "## Result (review)"}
	for _, read := range [][]string{{"show", task}, {"show", epic}, {"epic", "show", epic}} {
		id := read[len(read)-1]
		for _, mode := range [][]string{nil, {"--json"}} {
			args := slices.Concat(read, []string{"--section", "Findings", "--section", "Reslt"}, mode)
			fe, stdout := runErr(t, args...)
			if fe == nil || fe.Code != 2 || fe.Kind != "section-not-found" || fe.Subject != id || stdout != "" || !slices.Equal(fe.Candidates, all) {
				t.Errorf("%v: %+v, stdout %q; want exit 2, section-not-found, with every heading in candidates", args, fe, stdout)
			}

		}
		if fe, _ := runErr(t, append(read, "--section", "")...); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "empty value") {
			t.Errorf("%v --section '': %+v, want exit 2 that says it is empty", read, fe)
		}
		if fe, stdout := runErr(t, append(read, "--section", "## ")...); fe == nil || fe.Kind != "section-not-found" || stdout != "" {
			t.Errorf("%v --section '## ': %+v, stdout %q; want section-not-found", read, fe, stdout)
		}
		for _, pair := range [][]string{{"--section", "Findings", "--no-body"}, {"--section", "Findings", "--outline"}, {"--outline", "--no-body"}} {
			if fe, stdout := runErr(t, append(read, pair...)...); fe == nil || fe.Code != 2 || stdout != "" {
				t.Errorf("%v %v: %+v, stdout %q; want exit 2", read, pair, fe, stdout)
			}
		}
	}

	// How two headings begin is another kind: the candidates are the two.
	two := addTask(t, "two results", "--body", sectioned)
	fe, stdout := runErr(t, "show", two, "--section", "Res")
	if fe == nil || fe.Code != 2 || fe.Kind != "section-ambiguous" || stdout != "" || !slices.Equal(fe.Candidates, []string{"## Result", "## Result (review)"}) {
		t.Errorf("show --section Res: %+v, stdout %q; want section-ambiguous with the two headings", fe, stdout)
	}
}

// A heading in an HTML comment is no heading, as `apply` reads no footer
// there, and a heading is named in NFC whatever form the file holds it in.
func TestShowSectionReadsCommentsAndNFC(t *testing.T) {
	initStore(t)
	body := "# t\n\n<!--\n## 結果\n-->\n\n## 結果\n\nreal\n\n" + norm.NFD.String("## ガイド") + "\n\nnfd\n"
	for _, read := range [][]string{{"show", addTask(t, "t", "--body", body)}, {"epic", "show", addEpic(t, "t", "--body", body)}} {
		with := func(args ...string) []string { return append(slices.Clone(read), args...) }
		if got, want := mustRun(t, with("--section", "結果")...), "## 結果\n\nreal\n"; got != want {
			t.Errorf("%v --section 結果 = %q, want %q", read, got, want)
		}
		if got, want := mustRun(t, with("--section", "ガイド")...), norm.NFD.String("## ガイド")+"\n\nnfd\n"; got != want {
			t.Errorf("%v --section ガイド (NFC) = %q, want %q", read, got, want)
		}
		if got := mustRun(t, with("--outline")...); strings.Count(got, "## ") != 2 {
			t.Errorf("%v --outline = %q, want the two headings outside the comment", read, got)
		}
	}
	// Indented four spaces after a paragraph, `<!--` is a line of code, which
	// opens no comment.
	for _, read := range [][]string{{"show", addTask(t, "t", "--body", "# t\n\nintro\n\n    <!--\n\n## H\n\nh\n")}, {"epic", "show", addEpic(t, "t", "--body", "# t\n\nintro\n\n    <!--\n\n## H\n\nh\n")}} {
		if got := mustRun(t, append(slices.Clone(read), "--outline")...); !strings.HasSuffix(got, "  ## H\n") {
			t.Errorf("%v --outline = %q, want ## H after the indented <!--", read, got)
		}
	}
}
