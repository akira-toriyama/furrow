package config

import (
	"slices"
	"testing"
)

// A warning about a [meta.<key>] whose name has a space or a dot had the line of
// another [meta.…] table: the key was read up to the first space (t-mw9e).
func TestAWarningHasTheLineOfItsOwnKey(t *testing.T) {
	const doc = `[meta.pr]
type = "number"

[meta."my key"]
type = "bad"

[meta."my"]
type = "worse"

[meta."a.b"]
type = "string"

[meta."x = y"]

[meta."q\"r=.s"]

[next]
lanes = ["nope"]
`
	_, warn, err := LoadBytes([]byte(doc), "c")
	if err != nil {
		t.Fatal(err)
	}
	const meta = ` cannot be written as --meta key=value (it is empty, or holds "=" or "."); ignored`
	const typ = ` is not a JSON type (string|number|boolean|array|object); the key is ignored, as if it were not defined`
	for _, want := range []string{
		`c:5: meta.my key.type "bad"` + typ,
		`c:8: meta.my.type "worse"` + typ,
		`c:10: meta key "a.b"` + meta,
		`c:13: meta key "x = y"` + meta,
		`c:15: meta key "q\"r=.s"` + meta,
		`c:18: next.lanes entry "nope" is not in lanes.order; ignored`,
	} {
		if !slices.Contains(warn, want) {
			t.Errorf("no warning reads\n%s\nin\n%q", want, warn)
		}
	}

	lines := keyLines([]byte(doc))
	for w, want := range map[string]string{
		`meta.my key.description "x"`: `c:4: meta.my key.description "x"`, // the table of a key that is not written
		"lanes.done is unset":         "lanes.done is unset",
		`nextly "x"`:                  `nextly "x"`,
	} {
		if got := located("c", lines, w); got != want {
			t.Errorf("located(%q) = %q, want %q", w, got, want)
		}
	}
}
