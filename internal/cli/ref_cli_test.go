package cli

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `set --add-ref/--rm-ref` is the after-the-fact edit for what `add --ref`
// sets at creation: an add appends (idempotent), a remove drops (absent =
// no-op), and the stored order is the user's, not sorted (refs are a
// sequence, unlike labels).
func TestCLISetRefsMutatesAndReportsChanged(t *testing.T) {
	initStore(t)
	id := addTask(t, "edit me", "--ref", "docs/a.md:10")

	res := setOne(t, id, "--add-ref", "internal/cli/root.go:42", "--rm-ref", "docs/a.md:10")
	if !reflect.DeepEqual(res.After.Refs, []string{"internal/cli/root.go:42"}) {
		t.Errorf("after refs = %v, want the added ref only", res.After.Refs)
	}
	if !slices.Contains(res.Changed, "refs") {
		t.Errorf("changed should include refs, got %v", res.Changed)
	}

	// Adding what is there and removing what is not change nothing, and say so.
	res = setOne(t, id, "--add-ref", "internal/cli/root.go:42", "--rm-ref", "never/there.md:1")
	if len(res.Changed) != 0 || !res.After.Updated.Equal(res.Before.Updated) {
		t.Errorf("an idempotent ref edit should report no change and leave `updated`, got %v", res.Changed)
	}

	// An add appends: the order is the one the refs were given in.
	res = setOne(t, id, "--add-ref", "z.md:1", "--add-ref", "a.md:1")
	if want := []string{"internal/cli/root.go:42", "z.md:1", "a.md:1"}; !reflect.DeepEqual(res.After.Refs, want) {
		t.Errorf("refs = %q, want %q (appended, never sorted)", res.After.Refs, want)
	}

	// Unknown id is exit 1 (a specifically requested id was not found).
	if _, code := run(t, "set", "t-9999", "--add-ref", "x.md:1"); code != int(core.CodeNotFound) {
		t.Errorf("set --add-ref on unknown id should exit 1, got %d", code)
	}
	// A blank ref is exit 2, never an empty entry.
	if _, code := run(t, "set", id, "--add-ref", " "); code != int(core.CodeValidation) {
		t.Errorf("a blank --add-ref should exit 2, got %d", code)
	}
}

// A ref is free text, so the flag layer must not CSV-parse it (t-pwrp): a URL
// with a comma in its query stayed one ref only by luck of quoting, and a bare
// `"` was a pflag parse error (exit 2). Both `add --ref` and `set
// --add-ref/--rm-ref` take each value verbatim, and --rm-ref's exact match
// sees the same bytes.
func TestCLIRefValuesAreVerbatim(t *testing.T) {
	initStore(t)
	url := "https://example.com/spec?rows=1,2"
	quoted := `docs/"quoted".md:3`
	id := addTask(t, "verbatim", "--ref", url, "--ref", quoted)

	var shown core.Task
	out, code := run(t, "--json", "show", id, "--no-body")
	if code != 0 {
		t.Fatalf("show exit = %d:\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("show --json: %v\n%s", err, out)
	}
	if want := []string{url, quoted}; !reflect.DeepEqual(shown.Refs, want) {
		t.Fatalf("add --ref refs = %q, want %q (each value verbatim, no CSV split)", shown.Refs, want)
	}

	res := setOne(t, id, "--add-ref", "a,b", "--rm-ref", url)
	if want := []string{quoted, "a,b"}; !reflect.DeepEqual(res.After.Refs, want) {
		t.Errorf("refs = %q, want %q (--rm-ref matches the comma URL exactly; --add-ref keeps a,b whole)", res.After.Refs, want)
	}
}
