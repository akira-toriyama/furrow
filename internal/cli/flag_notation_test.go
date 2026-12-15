package cli

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestRepeatableFlagNotationFrozen pins the comma rule (t-ezv6 leg a):
//
//	a repeatable flag holding IDENTIFIERS (labels, repos, deps, lanes, lint
//	codes, ids) splits on comma; one holding FREE TEXT or a PATH-LIKE value
//	(checklist items, key=value meta, scope dirs, refs) takes each value
//	verbatim.
//
// Comma is the reserved separator for identifier sets everywhere else in the
// CLI (--lane/-l comma-OR, and names containing a comma are documented as
// unsupported), so a repeatable identifier flag that did NOT split made the
// same spelling mean different things per command — `label --add "a,b"` was
// two labels where `set --add-label "a,b"` was one (fixed in #197), and the
// epic flags re-grew the same split-brain. pflag encodes the choice in the
// value type: stringSlice splits on comma, stringArray is verbatim. This test
// freezes every repeatable string flag's type, so a new flag fails here until
// it is classified under the rule (and named in the docs' enumerations if the
// rule itself moves).
//
// The filter flags (--lane/-l, lint --code/--exclude-code, next --lanes) are
// stringArray by DESIGN and still comma-OR: they join repeats and hand the
// split to the one filter parser downstream (see joinOrFilter) — splitting at
// the flag layer too would double-split. The rule is about what a comma MEANS
// to the user, not which layer implements it.
//
// A ref is free text, not an identifier: a URL legitimately carries a comma
// (`?rows=1,2`) and a bare `"` — and pflag's CSV parse split the first into two
// refs and rejected the second outright (t-pwrp). Refs were classified as
// identifiers in the first cut of this table; that was the mistake it fixes.
func TestRepeatableFlagNotationFrozen(t *testing.T) {
	want := map[string]string{
		// identifier sets: comma splits (stringSlice)
		"add --dep":            "stringSlice",
		"add --label":          "stringSlice",
		"add --repo":           "stringSlice",
		"archive --repo":       "stringSlice",
		"epic add --label":     "stringSlice",
		"epic add --repo":      "stringSlice",
		"epic set --add-label": "stringSlice",
		"epic set --add-repo":  "stringSlice",
		"epic set --rm-label":  "stringSlice",
		"epic set --rm-repo":   "stringSlice",
		"set --add-dep":        "stringSlice",
		"set --add-label":      "stringSlice",
		"set --add-repo":       "stringSlice",
		"set --rm-dep":         "stringSlice",
		"set --rm-label":       "stringSlice",
		"set --rm-repo":        "stringSlice",
		"sync --body":          "stringSlice",

		// free text / path-like: verbatim (stringArray)
		"add --check":         "stringArray",
		"add --ref":           "stringArray",
		"check --add":         "stringArray",
		"config init --scope": "stringArray",
		"epic add --meta":     "stringArray",
		"epic set --meta":     "stringArray",
		"epic set --rm-meta":  "stringArray",
		"set --add-ref":       "stringArray",
		"set --rm-ref":        "stringArray",

		// filter flags: stringArray + downstream comma-OR split (joinOrFilter).
		// done/move/set carry -l as a write-side SELECTOR, but it is the same
		// filter (writeSelector.resolve routes through joinOrFilter+scopedQuery),
		// so it classifies with the reads.
		"brief --label":       "stringArray",
		"done --label":        "stringArray",
		"epic ls --label":     "stringArray",
		"epic search --label": "stringArray",
		"move --label":        "stringArray",
		"set --label":         "stringArray",
		"lint --code":         "stringArray",
		"lint --exclude-code": "stringArray",
		"ls --label":          "stringArray",
		"ls --lane":           "stringArray",
		"next --label":        "stringArray",
		"next --lanes":        "stringArray",
		"revisit --label":     "stringArray",
		"search --label":      "stringArray",
		"search --lane":       "stringArray",
		"stats --label":       "stringArray",
		"stats --lane":        "stringArray",

		// -q is free text (a query may carry commas and quotes), verbatim per
		// occurrence and ANDed by joinQuery; -r and -e hold ONE identifier
		// and are arrays only so that a second occurrence can be refused
		// (singleFlag) instead of silently replacing the first (t-mp2t). A
		// comma never splits them: `-r a,b` is one (unknown) repo, and the OR
		// spelling is -q 'repo:a,b'.
		"brief --repo":       "stringArray",
		"done --query":       "stringArray",
		"done --repo":        "stringArray",
		"epic ls --repo":     "stringArray",
		"epic search --repo": "stringArray",
		"ls --epic":          "stringArray",
		"ls --query":         "stringArray",
		"ls --repo":          "stringArray",
		"move --query":       "stringArray",
		"move --repo":        "stringArray",
		"next --epic":        "stringArray",
		"next --query":       "stringArray",
		"next --repo":        "stringArray",
		"revisit --epic":     "stringArray",
		"revisit --query":    "stringArray",
		"revisit --repo":     "stringArray",
		"search --epic":      "stringArray",
		"search --query":     "stringArray",
		"search --repo":      "stringArray",
		"set --query":        "stringArray",
		"set --repo":         "stringArray",
		"stats --epic":       "stringArray",
		"stats --query":      "stringArray",
		"stats --repo":       "stringArray",

		// epic search's -e repeats for real: each occurrence names one epic
		// to read, verbatim — a title substring may carry a comma. An epic's
		// dep is the same kind of reference.
		"epic search --epic": "stringArray",
		"epic set --add-dep": "stringArray",
		"epic set --rm-dep":  "stringArray",
	}

	got := map[string]string{}
	var walk func(c *cobra.Command, path string)
	walk = func(c *cobra.Command, path string) {
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			typ := f.Value.Type()
			if typ != "stringSlice" && typ != "stringArray" {
				return
			}
			got[strings.TrimSpace(path)+" --"+f.Name] = typ
		})
		for _, sub := range c.Commands() {
			walk(sub, strings.TrimSpace(path+" "+sub.Name()))
		}
	}
	root := newRootCmd()
	for _, sub := range root.Commands() {
		walk(sub, sub.Name())
	}

	var problems []string
	for k, typ := range got {
		w, ok := want[k]
		if !ok {
			problems = append(problems, fmt.Sprintf("new repeatable flag %q (%s): classify it — identifier set -> StringSliceVar, free text/path -> StringArrayVar — and add it here", k, typ))
			continue
		}
		if w != typ {
			problems = append(problems, fmt.Sprintf("%q is %s, want %s (the comma rule: identifiers split, free text doesn't)", k, typ, w))
		}
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			problems = append(problems, fmt.Sprintf("expected flag %q no longer exists; remove it from this table", k))
		}
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}
