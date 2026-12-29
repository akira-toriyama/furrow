package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestContainsFold(t *testing.T) {
	cases := []struct {
		text, term string
		want       bool
	}{
		{"TeaTest boots the program", "teatest", true},
		{"lower", "LOWER", true},
		{"exact", "exact", true},
		{"nothing here", "missing", false},
		{"anything", "", false}, // an empty term never matches (needle required)
		{"", "x", false},
		{"日本語のタスク", "本語", true},
	}
	for _, c := range cases {
		if got := ContainsFold(c.text, c.term); got != c.want {
			t.Errorf("ContainsFold(%q, %q) = %v, want %v", c.text, c.term, got, c.want)
		}
	}
}

// lowered is what ContainsFold answers: the term in the text, both lowered by
// strings.ToLower.
func lowered(text, term string) bool {
	return term != "" && strings.Contains(strings.ToLower(text), strings.ToLower(term))
}

// ContainsFold walks the text and makes no lowered copy of it, and its answer
// is the lowered comparison's, rune for rune: a rune that lowers to another's
// lower form without being its upper form (the Kelvin sign and k, İ and i, ẞ
// and ß), and bytes that are not UTF-8, which lower to U+FFFD.
func TestContainsFoldAnswersAsTheLoweredTextDoes(t *testing.T) {
	texts := []string{
		"", "Headword の TUI", "HEADWORD", "head\nword", "用語集を引く", "Ｈｅａｄ", "straße STRASSE", "STRAẞE",
		"İstanbul", "ISTANBUL", "K kelvin \u212A", "aXbXc", "見出し語 Headword。", "ｋ K k", "ΟΔΟΣ οδος οδοσ", "ǅ ǆ Ǆ",
		"long ſ S s", "broken \xff byte", "broken \xe3\x81 tail", "replacement \uFFFD", "\xe3\xe3\x81\x82", "ᏣᎳᎩ ꮳꮃꭹ",
		"Ⅷ ⅷ", "ÅÅ å", "hheadword", "headwor", "ab\x00c",
	}
	terms := []string{
		"headword", "HEADWORD", "tui", "用語", "引く", "x", "X", "k", "K", "\u212A", "i", "I", "İ", "é", "É", "ß", "ẞ",
		"word。", "a b", "見出し語 head", "σ", "ς", "Σ", "ǆ", "ǅ", "s", "ſ", "\xff", "\uFFFD", "byte", "\x81", "あ",
		"ꮳ", "Ꮳ", "ⅷ", "å", "Å", "\x00", "d\nw", " ",
	}
	for _, text := range texts {
		for _, term := range terms {
			if got, want := ContainsFold(text, term), lowered(text, term); got != want {
				t.Errorf("ContainsFold(%q, %q) = %v, and the lowered text says %v", text, term, got, want)
			}
		}
	}
}

func FuzzContainsFold(f *testing.F) {
	for _, seed := range [][2]string{
		{"Headword の TUI", "headword"}, {"K kelvin \u212A", "k"}, {"STRAẞE", "ß"}, {"İstanbul", "i"},
		{"broken \xff byte", "\uFFFD"}, {"\xe3\xe3\x81\x82", "あ"}, {"ΟΔΟΣ", "ς"}, {"", ""},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, text, term string) {
		if got, want := ContainsFold(text, term), lowered(text, term); got != want {
			t.Errorf("ContainsFold(%q, %q) = %v, and the lowered text says %v", text, term, got, want)
		}
	})
}

// The term is found in the raw text, as In finds it, and only the window
// around it is collapsed to one line.
func TestNeedleSnippetSubstring(t *testing.T) {
	cases := []struct {
		name       string
		text, term string
		radius     int
		want       string
	}{
		{
			name:   "match with context both sides truncated",
			text:   "the quick brown fox jumps over the lazy dog",
			term:   "fox",
			radius: 4,
			want:   "…own fox jum…",
		},
		{
			name:   "match at start has no leading ellipsis",
			text:   "fox at the front",
			term:   "fox",
			radius: 3,
			want:   "fox at…",
		},
		{
			name:   "match at end has no trailing ellipsis",
			text:   "at the end is fox",
			term:   "fox",
			radius: 3,
			want:   "…is fox",
		},
		{
			name:   "newlines collapse to single spaces (one-line excerpt)",
			text:   "line one\n\nteatest here\n  indented",
			term:   "teatest",
			radius: 5,
			want:   "…one teatest here…",
		},
		{
			name:   "case-insensitive match preserves original case in excerpt",
			text:   "Boots the Program in a terminal",
			term:   "program",
			radius: 3,
			want:   "…he Program in…",
		},
		{
			name:   "whole text fits within radius",
			text:   "short fox",
			term:   "fox",
			radius: 50,
			want:   "short fox",
		},
		{
			name:   "term absent yields empty string",
			text:   "no needle here",
			term:   "zzz",
			radius: 3,
			want:   "",
		},
		{
			name:   "unicode context counted in runes not bytes",
			text:   "あいうえお teatest かきくけこ",
			term:   "teatest",
			radius: 2,
			want:   "…お teatest か…",
		},
		{
			name:   "a term with a run of spaces",
			text:   "one two a  b three four",
			term:   "a  b",
			radius: 4,
			want:   "…two a b thr…",
		},
		{
			name:   "a term with a tab",
			text:   "one two a\tb three four",
			term:   "a\tb",
			radius: 4,
			want:   "…two a b thr…",
		},
		{
			name:   "a term that spans lines",
			text:   "# t\n\nintro\n## Plan\n\nmore",
			term:   "\n## ",
			radius: 5,
			want:   "…intro ## Plan…",
		},
		{
			name:   "a place that reads like the term only once collapsed is no match",
			text:   "first a\nb, then a b at last",
			term:   "a b",
			radius: 5,
			want:   "…then a b at l…",
		},
		{
			name:   "a long term is shown whole, not cut to the context",
			text:   "see the quick brown fox jump",
			term:   "the quick brown fox",
			radius: 2,
			want:   "…e the quick brown fox j…",
		},
	}
	for _, c := range cases {
		if got := SubstringNeedle(c.term).Snippet(c.text, c.radius); got != c.want {
			t.Errorf("%s: SubstringNeedle(%q).Snippet(%q, %d) = %q, want %q", c.name, c.term, c.text, c.radius, got, c.want)
		}
	}
}

func TestRegexNeedle(t *testing.T) {
	n, err := RegexNeedle(`\bB\b`)
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{
		"候補 B":     true,
		"手伝いB":     true, // kana is \W to RE2, so it is a boundary
		"B社":       true,
		"BGM":      false,
		"plan b":   true, // case folds by default
		"subtotal": false,
	} {
		if got := n.In(text); got != want {
			t.Errorf("In(%q) = %v, want %v", text, got, want)
		}
	}
	if cs, _ := RegexNeedle(`(?-i)\bB\b`); cs.In("plan b") {
		t.Error("(?-i) must clear the default case folding")
	}
	ml, _ := RegexNeedle(`(?m)^- 10/10`)
	if !ml.In("intro\n- 10/10 booked") || ml.In("intro - 10/10 booked") {
		t.Error("(?m)^ must anchor at a line start of the raw text")
	}
}

func TestRegexNeedleRefusals(t *testing.T) {
	for _, p := range []string{``, `(unclosed`, `a*`, `^`, `x?`} {
		if _, err := RegexNeedle(p); AsError(err) == nil || AsError(err).Code != CodeValidation {
			t.Errorf("RegexNeedle(%q) = %v, want a validation error", p, err)
		}
	}
	// The fault is named on the caller's spelling, never the flag-prefixed one.
	_, err := RegexNeedle(`(unclosed`)
	if e := AsError(err); e == nil || strings.Contains(e.Msg, "(?i)") || !strings.Contains(e.Msg, "missing closing )") {
		t.Errorf("a syntax error must quote the caller's pattern without the (?i) prefix, got %v", err)
	}
}

// A regex snippet is located on the RAW text — so a line anchor still finds its
// line — and the window is collapsed to one line after.
func TestNeedleSnippetRegex(t *testing.T) {
	n, _ := RegexNeedle(`(?m)^- 10/10`)
	got := n.Snippet("## 前提\n\nintro line\n- 10/10 booked\n  and more", 7)
	if want := "…o line - 10/10 booked…"; got != want {
		t.Errorf("Snippet = %q, want %q", got, want)
	}
	if got := n.Snippet("no match here", 6); got != "" {
		t.Errorf("a miss must yield \"\", got %q", got)
	}
	// Context is counted in collapsed text, as the substring snippet counts it,
	// so a whitespace run neither eats the radius nor earns an ellipsis.
	body := "alpha\n\n\n\n\n\nfoo\n\n\n\n\n\nomega"
	foo, _ := RegexNeedle(`fo+`)
	if got, want := foo.Snippet(body, 4), SubstringNeedle("foo").Snippet(body, 4); got != want {
		t.Errorf("regex Snippet = %q, want the substring shape %q", got, want)
	}
	if got := foo.Snippet("\n\n\n\nfoo bar", 2); got != "foo b…" {
		t.Errorf("leading whitespace must not earn an ellipsis, got %q", got)
	}
	// A long match is cut at two context windows, so `.*` cannot return the body.
	greedy, _ := RegexNeedle(`(?s)start.*`)
	if got := []rune(greedy.Snippet("start "+strings.Repeat("x", 500), 10)); len(got) > 2*10+10+1 {
		t.Errorf("a long match must stay bounded, got %d runes", len(got))
	}
	// Radius 0 shows the match itself, as the substring snippet does.
	if got, want := foo.Snippet("a foo b", 0), SubstringNeedle("foo").Snippet("a foo b", 0); got != want {
		t.Errorf("radius 0: regex Snippet = %q, want %q", got, want)
	}
}

func TestFindTextBodyError(t *testing.T) {
	boom := Internalf("", "boom")
	task := &Task{Title: "x"}
	if _, _, err := FindText(task, SubstringNeedle("zz"), func() (string, error) { return "", boom }); err != boom {
		t.Errorf("a body load failure must surface, got %v", err)
	}
	// A shard-field hit never calls body, so a broken body cannot fail it.
	task.Refs = []string{"zz.md"}
	if f, _, err := FindText(task, SubstringNeedle("zz"), func() (string, error) { return "", boom }); err != nil || f != FieldRefs {
		t.Errorf("a ref hit must not read the body: field=%q err=%v", f, err)
	}
}

// FindEpicText's walk: title, goal, each meta entry in key order as its
// key=value line, then body — and never the labels or repos, which are what
// -l and -r filter on.
func TestFindEpicText(t *testing.T) {
	e := &Epic{
		Title:  "ship the fox",
		Goal:   "the fox and the hound are both out",
		Meta:   strMeta(map[string]string{"zeta": "hound fox", "alpha": "fox den"}),
		Labels: []string{"cub"},
	}
	body := func() (string, error) { return "# ship the fox\n\nthe hound sleeps; a cub waits\n", nil }
	regex := func(p string) Needle {
		n, err := RegexNeedle(p)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	cases := []struct {
		name        string
		n           Needle
		field, text string
	}{
		{"title first", SubstringNeedle("fox"), FieldTitle, "ship the fox"},
		{"goal before meta and body", SubstringNeedle("hound"), FieldGoal, "the fox and the hound are both out"},
		{"meta in key order, as its line", SubstringNeedle("den"), FieldMeta, "alpha=fox den"},
		{"a pattern spans the =", regex(`a=f`), FieldMeta, "alpha=fox den"},
		{"the key is read", SubstringNeedle("zeta"), FieldMeta, "zeta=hound fox"},
		{"body last", SubstringNeedle("sleeps"), FieldBody, "# ship the fox\n\nthe hound sleeps; a cub waits\n"},
		{"repos are not read", SubstringNeedle("burrow"), "", ""},
	}
	for _, c := range cases {
		field, text, err := FindEpicText(e, c.n, body)
		if err != nil || field != c.field || text != c.text {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q)", c.name, field, text, err, c.field, c.text)
		}
	}
	// Several entries hold the term: the first key in sorted order is the hit,
	// on every call — a map's own order differs from call to call.
	many := &Epic{Title: "t", Meta: MetaValues{}}
	for _, k := range []string{"hotel", "echo", "charlie", "golf", "alpha", "delta", "foxtrot", "bravo"} {
		many.Meta[k] = json.RawMessage(`"v"`)
	}
	for range 20 {
		if _, text, _ := FindEpicText(many, SubstringNeedle("=v"), body); text != "alpha=v" {
			t.Fatalf("the first key in sorted order must win, got %q", text)
		}
	}
	// A label is not read: "cub" is a hit only because the body holds it.
	if field, _, _ := FindEpicText(e, SubstringNeedle("cub"), body); field != FieldBody {
		t.Errorf("a label-only term must not hit the label, got field %q", field)
	}
	if field, _, _ := FindEpicText(e, SubstringNeedle("cub"), func() (string, error) { return "", nil }); field != "" {
		t.Errorf("a term only the labels hold must not match, got field %q", field)
	}
}

func TestFindEpicTextBodyError(t *testing.T) {
	boom := Internalf("", "boom")
	e := &Epic{Title: "x"}
	if _, _, err := FindEpicText(e, SubstringNeedle("zz"), func() (string, error) { return "", boom }); err != boom {
		t.Errorf("a body load failure must surface, got %v", err)
	}
	// A shard-field hit never calls body, so a broken body cannot fail it.
	e.Meta = strMeta(map[string]string{"k": "zz"})
	if f, _, err := FindEpicText(e, SubstringNeedle("zz"), func() (string, error) { return "", boom }); err != nil || f != FieldMeta {
		t.Errorf("a meta hit must not read the body: field=%q err=%v", f, err)
	}
}

func TestAtxHeading(t *testing.T) {
	cases := []struct {
		line  string
		level int
		text  string
	}{
		{"## Plan B", 2, "## Plan B"},
		{"##  Plan   B ##", 2, "## Plan B"},
		{"   ### three-space indent", 3, "### three-space indent"},
		{"##\tafter a tab", 2, "## after a tab"},
		{"## crlf ##\r", 2, "## crlf"},
		{"##\r", 2, "##"},
		{"##", 2, "##"},
		{"## #", 2, "##"},
		{"## C#", 2, "## C#"},
		{"# title", 1, "# title"},
		{"###### six", 6, "###### six"},
		{"####### seven", 0, ""},
		{"#5 no space", 0, ""},
		{"    ## four-space indent is code", 0, ""},
		{"prose ## not at the start", 0, ""},
	}
	for _, c := range cases {
		if level, text := atxHeading(c.line); level != c.level || text != c.text {
			t.Errorf("atxHeading(%q) = (%d, %q), want (%d, %q)", c.line, level, text, c.level, c.text)
		}
	}
}

type pathMatch struct {
	path    []string
	snippet string
}

func checkBodyMatches(t *testing.T, got []Match, want []pathMatch) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d matches, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Field != FieldBody || !slices.Equal(got[i].Headings, w.path) || got[i].Snippet != w.snippet {
			t.Errorf("match %d = %+v, want body %q under %q", i, got[i], w.snippet, w.path)
		}
	}
}

// The heading path: the title H1 (behind an occurrence's back-link) is left
// out, a heading line ends its own path, a shallower heading closes the deeper
// ones, and a `## ` line inside a ``` or ~~~ fence is no heading — while a hit
// inside the fence still counts, under the section around it.
func TestBodyMatchesHeadingPath(t *testing.T) {
	body := strings.Join([]string{
		"previous: [[t-k3m9p]]",
		"",
		"# fox title",
		"a fox before any section",
		"## Plan A",
		"### Measured",
		"the fox ran 3 km",
		"```",
		"## fox in a fence",
		"```",
		"#### deep fox",
		"~~~",
		"## also fenced",
		"fox in tilde code",
		"~~~",
		"## Plan B fox",
		"fox fox fox, one line",
		"# Appendix",
		"last fox",
	}, "\n")
	planA := []string{"## Plan A", "### Measured"}
	deep := append(slices.Clone(planA), "#### deep fox")
	checkBodyMatches(t, bodyMatches(body, SubstringNeedle("fox"), 60, ""), []pathMatch{
		{nil, "# fox title"},
		{nil, "a fox before any section"},
		{planA, "the fox ran 3 km"},
		{planA, "## fox in a fence"},
		{deep, "#### deep fox"},
		{deep, "fox in tilde code"},
		{[]string{"## Plan B fox"}, "## Plan B fox"},
		{[]string{"## Plan B fox"}, "fox fox fox, one line"},
		{[]string{"# Appendix"}, "last fox"},
	})
	// Without a title line the first H1 is a heading like any other.
	checkBodyMatches(t, bodyMatches("intro\n# Part\nfox", SubstringNeedle("fox"), 60, ""), []pathMatch{
		{[]string{"# Part"}, "fox"},
	})
}

// A match counts once, on the line its text begins: a regex match that spans
// lines on its first line, its excerpt running over every line it covers; one
// led by white space past it, so `\nfoo` sits on the foo line and `\n## A` on
// the heading it reaches, with that heading in its path; one of white space
// alone on the line it stands on.
func TestBodyMatchesAcrossLines(t *testing.T) {
	regex := func(p string) Needle {
		n, err := RegexNeedle(p)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	body := "## H\nthe end\nstart here\nend start"
	checkBodyMatches(t, bodyMatches(body, regex(`end\s+start`), 60, ""), []pathMatch{
		{[]string{"## H"}, "the end start here"},
		{[]string{"## H"}, "end start"},
	})
	checkBodyMatches(t, bodyMatches(body, regex(`\nstart`), 60, ""), []pathMatch{
		{[]string{"## H"}, "start here"},
	})
	// A substring term carrying a newline is located on the raw body too.
	checkBodyMatches(t, bodyMatches(body, SubstringNeedle("END\nSTART"), 60, ""), []pathMatch{
		{[]string{"## H"}, "the end start here"},
	})
	checkBodyMatches(t, bodyMatches(body, regex(`here\n`), 60, ""), []pathMatch{
		{[]string{"## H"}, "start here"},
	})
	checkBodyMatches(t, bodyMatches("alpha line one\nfoo two\n\nfoo three", regex(`\nfoo`), 60, ""), []pathMatch{
		{nil, "foo two"},
		{nil, "foo three"},
	})
	checkBodyMatches(t, bodyMatches("# T\nintro\n\n## A\nfox", regex(`\n## A`), 60, ""), []pathMatch{
		{[]string{"## A"}, "## A"},
	})
	checkBodyMatches(t, bodyMatches("# T\n## A\nfox\n\n\nend", regex(`(?m)^\n`), 60, ""), []pathMatch{
		{[]string{"## A"}, ""},
		{[]string{"## A"}, ""},
	})
}

// Nested and look-alike fences hide what CommonMark hides: a ``` block inside
// a ```` or ~~~ fence is code to its own end, and a line that opens with
// ```x``` is prose, so no heading inside them enters a path and none after
// them is lost.
func TestBodyMatchesNestedFences(t *testing.T) {
	want := []pathMatch{{[]string{"## Real"}, "fox one"}, {[]string{"## Real 2"}, "fox two"}}
	for _, body := range []string{
		"# T\n## Real\n````md\n```sh\n## Inside 4\n```\n````\nfox one\n## Real 2\nfox two",
		"# T\n## Real\n~~~\n```\n## Inside tilde\n~~~\nfox one\n## Real 2\nfox two",
		"# T\n## Real\n```x``` is inline code\nfox one\n## Real 2\nfox two",
	} {
		checkBodyMatches(t, bodyMatches(body, SubstringNeedle("fox"), 60, ""), want)
	}
}

// A body line's excerpt is the one Snippet draws on that line, for both
// needles: windowed, with an ellipsis at each cut end.
func TestBodyMatchesExcerptIsSnippet(t *testing.T) {
	line := strings.Repeat("a", 30) + " needle " + strings.Repeat("b", 30)
	re, _ := RegexNeedle(`need\w+`)
	for _, n := range []Needle{SubstringNeedle("NEEDLE"), re} {
		got := bodyMatches("## H\n"+line, n, 2, "")
		if want := n.Snippet(line, 2); len(got) != 1 || got[0].Snippet != want || !strings.HasPrefix(want, "…") {
			t.Errorf("excerpt = %+v, want the line's Snippet %q", got, want)
		}
	}
}

// The substring needle folds as ContainsFold does; a rune whose lowered form
// has another byte length (the Kelvin sign lowers to a one-byte k, an invalid
// byte to a three-byte U+FFFD) leaves every later offset on text's own bytes.
func TestLocateMapsFoldedOffsets(t *testing.T) {
	text := "\u212A-\xff then Fox, fox"
	var spans []string
	for _, l := range SubstringNeedle("FOX").locate(text, -1) {
		spans = append(spans, text[l[0]:l[1]])
	}
	if want := []string{"Fox", "fox"}; !slices.Equal(spans, want) {
		t.Errorf("located %q, want %q", spans, want)
	}
	if got := SubstringNeedle("k").locate(text, -1); len(got) != 1 || text[got[0][0]:got[0][1]] != "\u212A" {
		t.Errorf("k must locate the Kelvin sign, as ContainsFold matches it: %v", got)
	}
	// Matches do not overlap, as the regex needle's FindAll's do not.
	if got := SubstringNeedle("aa").locate("aaa", -1); len(got) != 1 || got[0] != [2]int{0, 2} {
		t.Errorf("located %v, want the one leftmost match [0 2]", got)
	}
}

// FindAllText lists every field FindText would try, in its order, each shard
// field whole on one line, then the body lines but the `# <title>` line, which
// only repeats the title hit; a title hit still reads the body, and a field
// without the term is skipped.
func TestFindAllText(t *testing.T) {
	task := &Task{
		Title:     "fox den",
		Checklist: []ChecklistItem{{Text: "feed the fox"}, {Text: "sweep"}, {Text: "fox\n  again"}},
		Refs:      []string{"docs/hound.md", "docs/fox.md"},
		Labels:    []string{"fox"},
	}
	body := func() (string, error) { return "# fox den\n\n## Notes\nthe fox sleeps\n", nil }
	got, err := FindAllText(task, SubstringNeedle("FOX"), body, 60)
	if err != nil {
		t.Fatal(err)
	}
	want := []Match{
		{Field: FieldTitle, Snippet: "fox den"},
		{Field: FieldChecklist, Snippet: "feed the fox"},
		{Field: FieldChecklist, Snippet: "fox again"},
		{Field: FieldRefs, Snippet: "docs/fox.md"},
		{Field: FieldBody, Headings: []string{"## Notes"}, Snippet: "the fox sleeps"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d matches, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Field != want[i].Field || got[i].Snippet != want[i].Snippet || !slices.Equal(got[i].Headings, want[i].Headings) {
			t.Errorf("match %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// FindAllEpicText: title, goal, each meta line in key order, then the body
// but its `# <title>` line; labels and repos are not read.
func TestFindAllEpicText(t *testing.T) {
	e := &Epic{
		Title:  "the fox epic",
		Goal:   "every fox is home",
		Meta:   strMeta(map[string]string{"zeta": "fox den", "alpha": "fox run", "mid": "hound"}),
		Labels: []string{"fox"},
	}
	body := func() (string, error) { return "# the fox epic\n## Log\na fox came\n", nil }
	got, err := FindAllEpicText(e, SubstringNeedle("fox"), body, 60)
	if err != nil {
		t.Fatal(err)
	}
	var fields, snippets []string
	for _, m := range got {
		fields, snippets = append(fields, m.Field), append(snippets, m.Snippet)
	}
	wantFields := []string{FieldTitle, FieldGoal, FieldMeta, FieldMeta, FieldBody}
	wantSnippets := []string{"the fox epic", "every fox is home", "alpha=fox run", "zeta=fox den", "a fox came"}
	if !slices.Equal(fields, wantFields) || !slices.Equal(snippets, wantSnippets) {
		t.Errorf("got fields %q snippets %q, want %q %q", fields, snippets, wantFields, wantSnippets)
	}
}

// Whatever the needle, FindAllText finds something exactly when FindText does,
// and its first match is FindText's field: --all-matches never drops a hit nor
// adds one, so the flag cannot change which items a search returns.
func TestFindAllTextAgreesWithFindText(t *testing.T) {
	regex := func(p string) Needle {
		n, err := RegexNeedle(p)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	needles := []Needle{
		SubstringNeedle("k"), SubstringNeedle("KELVIN"), SubstringNeedle("b\nc"), SubstringNeedle("ß"),
		SubstringNeedle("fox"), SubstringNeedle("## a"), SubstringNeedle("z"), SubstringNeedle("# z"),
		regex(`b\s+c`), regex(`\bfox\b`), regex(`(?m)^##`), regex(`\b`), regex(`\Afox`), regex(`fox\z`),
	}
	tasks := []*Task{
		{Title: "Straße"},
		{Title: "x", Refs: []string{"\u212A"}},
		{Title: "y", Checklist: []ChecklistItem{{Text: "the FOX"}}},
		{Title: "z"},
	}
	bodies := []string{"", "ab\ncd", "\u212Aelvin", "\xff fox", "# t\n```\n## a\n```\n", "fox", "# z\nfox"}
	for _, task := range tasks {
		for _, b := range bodies {
			read := func() (string, error) { return b, nil }
			for _, n := range needles {
				field, _, err := FindText(task, n, read)
				if err != nil {
					t.Fatal(err)
				}
				all, err := FindAllText(task, n, read, 60)
				if err != nil {
					t.Fatal(err)
				}
				if (field != "") != (len(all) > 0) || (field != "" && all[0].Field != field) {
					t.Errorf("task %q body %q needle %+v: FindText %q, FindAllText %+v", task.Title, b, n, field, all)
				}
			}
		}
	}
}

// The body's title H1 is the title again when it reads `# <title>` byte for
// byte but for trailing \r characters: once the title holds the term, no match
// whose text starts and ends on that line is listed, behind an occurrence's
// back-link too, and white space a match runs on over does not count. A
// heading that says something else stays listed, as do a match the title
// cannot hold and one whose text runs on past the line.
func TestFindAllTextTitleEcho(t *testing.T) {
	regex := func(p string) Needle {
		n, err := RegexNeedle(p)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, c := range []struct {
		name, title, body string
		n                 Needle
		want              []string // field|heading path|snippet
	}{
		{"the echo", "fox den", "# fox den\n## Notes\nthe fox sleeps", SubstringNeedle("fox"),
			[]string{"title||fox den", "body|## Notes|the fox sleeps"}},
		{"every match on it", "fox and fox", "# fox and fox\nend", SubstringNeedle("fox"),
			[]string{"title||fox and fox"}},
		{"behind a back-link", "fox den", "previous: [[t-k3m9p]]\n\n# fox den\nthe fox sleeps", SubstringNeedle("fox"),
			[]string{"title||fox den", "body||the fox sleeps"}},
		{"a heading of its own", "furrow: fox den", "# fox den\nthe fox sleeps", SubstringNeedle("fox"),
			[]string{"title||furrow: fox den", "body||# fox den", "body||the fox sleeps"}},
		{"a term the title cannot hold", "fox den", "# fox den\nthe fox sleeps", SubstringNeedle("# fox"),
			[]string{"body||# fox den"}},
		{"a match running past the line", "fox den", "# fox den\nthe fox sleeps", regex(`fox|den\s+the`),
			[]string{"title||fox den", "body||# fox den the fox sleeps", "body||the fox sleeps"}},
		{"a CRLF checkout", "fox den", "# fox den\r\nthe fox sleeps\r\n", SubstringNeedle("fox"),
			[]string{"title||fox den", "body||the fox sleeps"}},
		{"a title ending in \\r", "fox den\r", "# fox den\r\nfox", SubstringNeedle("fox"),
			[]string{"title||fox den", "body||fox"}},
		{"a heading ending in two \\r", "fox den", "# fox den\r\r\nthe fox", SubstringNeedle("fox"),
			[]string{"title||fox den", "body||the fox"}},
		{"white space past the line", "fox den", "# fox den\n\n## Notes\nthe den", regex(`den\s*`),
			[]string{"title||fox den", "body|## Notes|the den"}},
		{"a white-space match at its end", "fox den", "# fox den\n\nbody", regex(`fox|\n\n`),
			[]string{"title||fox den"}},
	} {
		read := func() (string, error) { return c.body, nil }
		tasks, err := FindAllText(&Task{Title: c.title}, c.n, read, 60)
		if err != nil {
			t.Fatal(err)
		}
		epics, err := FindAllEpicText(&Epic{Title: c.title}, c.n, read, 60)
		if err != nil {
			t.Fatal(err)
		}
		for what, got := range map[string][]Match{"task": tasks, "epic": epics} {
			var lines []string
			for _, m := range got {
				lines = append(lines, m.Field+"|"+strings.Join(m.Headings, " › ")+"|"+m.Snippet)
			}
			if !slices.Equal(lines, c.want) {
				t.Errorf("%s, %s: matches %q, want %q", c.name, what, lines, c.want)
			}
		}
	}
}

func TestFindAllTextBodyError(t *testing.T) {
	boom := Internalf("", "boom")
	// The body is read even when the title already matched.
	if _, err := FindAllText(&Task{Title: "zz"}, SubstringNeedle("zz"), func() (string, error) { return "", boom }, 60); err != boom {
		t.Errorf("a body load failure must surface, got %v", err)
	}
}
