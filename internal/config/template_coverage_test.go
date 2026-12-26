package config

import (
	"regexp"
	"strings"
	"testing"
)

// TestTemplateCoversEveryShippedKey pins the discoverability rule: every key
// the board-config parser reads MUST appear in the template `furrow init`
// scaffolds (live or commented) — an agent reads --help and the file it was
// handed, not the README, so a key absent from the template may as well not
// exist. BoardKeys is reflection over the raw decode struct, so a key added to
// the parser fails here until the template names it.
//
// A key is looked for inside ITS table's block: `order`, `default` and `done`
// are keys of two tables, and the ones under [lanes] must not cover for
// [epic.lanes].
func TestTemplateCoversEveryShippedKey(t *testing.T) {
	for _, k := range BoardKeys() {
		// A dynamic table's key names are the operator's, so what the template
		// must show is the header.
		if k.Dynamic {
			if !headerAppears(Template, k.Section) {
				t.Errorf("template is missing sub-table [%s] (live or commented)", k.Section)
			}
			continue
		}
		lines := strings.Split(Template, "\n")
		// A named table's name is the operator's too, so the template shows
		// one of them, [section.<name>], with each of its keys.
		if k.Named {
			if !namedKeyAppears(lines, k.Section, k.Name) {
				t.Errorf("template is missing key %q (live or commented, in a [%s.<name>] table)", k.dotted(), k.Section)
			}
			continue
		}
		start, end, ok := sectionSpan(lines, k.Section)
		if !ok {
			t.Errorf("template is missing section [%s]", k.Section)
			continue
		}
		if !keyAppears(strings.Join(lines[start+1:end], "\n"), k.Name) {
			t.Errorf("template is missing key %q (live or commented, in its own table)", k.dotted())
		}
	}
}

// keyAppears reports whether the template shows `key = ...` live or commented
// (`# key = ...`), at line start — a mention in prose does not count, because
// the point is a copy-uncomment-edit affordance.
func keyAppears(template, key string) bool {
	re := regexp.MustCompile(`(?m)^(# )?` + regexp.QuoteMeta(key) + ` = `)
	return re.MatchString(template)
}

// headerAppears is keyAppears for a table header: `[dotted]` live or commented,
// at line start, so the copy-uncomment-edit affordance holds for sub-tables too.
func headerAppears(template, dotted string) bool {
	re := regexp.MustCompile(`(?m)^(# )?\[` + regexp.QuoteMeta(dotted) + `\]`)
	return re.MatchString(template)
}

// namedKeyAppears reports whether the template shows a table [section.<name>]
// (live or commented) with key in it: from its header to the next header, live
// or commented.
func namedKeyAppears(lines []string, section, key string) bool {
	header := regexp.MustCompile(`^(# )?\[` + regexp.QuoteMeta(section) + `\.[^\]]+\]`)
	anyHeader := regexp.MustCompile(`^(# )?\[`)
	for i, l := range lines {
		if !header.MatchString(l) {
			continue
		}
		end := i + 1
		for end < len(lines) && !anyHeader.MatchString(lines[end]) {
			end++
		}
		if keyAppears(strings.Join(lines[i+1:end], "\n"), key) {
			return true
		}
	}
	return false
}
