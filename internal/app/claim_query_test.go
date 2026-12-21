package app

import (
	"slices"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `has:claim` and `claim:<name>` select the tasks someone holds NOW: a claim
// that ran out and a claim on a closed task select nothing, because nobody
// holds those — the same answer every read gives.
func TestQuerySelectsByTheClaimThatHolds(t *testing.T) {
	a, clk := newAppWith()
	for _, title := range []string{"free", "held-x", "held-y", "closed-x"} {
		mustAdd(t, a, title, AddOpts{})
	}
	id := func(title string) string {
		t.Helper()
		tasks, err := a.List(QueryOpts{Query: "title:'" + title + "'"})
		if err != nil || len(tasks) != 1 {
			t.Fatalf("no single task titled %q (%v)", title, err)
		}
		return tasks[0].ID
	}
	for title, name := range map[string]string{"held-x": "X", "held-y": "Y", "closed-x": "X"} {
		if _, err := writer(a, name).Claim(id(title)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Done(id("closed-x")); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]string{
		"has:claim":    {"held-x", "held-y"},
		"no:claim":     {"closed-x", "free"},
		"claim:X":      {"held-x"},
		"claim:X,Y":    {"held-x", "held-y"},
		"-claim:X":     {"closed-x", "free", "held-y"},
		"claim:x":      {},
		"claim:nobody": {},
	} {
		if got := qTitles(t, writer(a, ""), q); !slices.Equal(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Errorf("-q %s = %v, want %v", q, got, want)
		}
	}

	clk.t = clk.t.Add(core.ClaimTTL + time.Second)
	if got := qTitles(t, writer(a, ""), "has:claim"); len(got) != 0 {
		t.Errorf("after every deadline has:claim = %v, want none", got)
	}
	if got := qTitles(t, writer(a, ""), "no:claim"); !slices.Equal(got, []string{"closed-x", "free", "held-x", "held-y"}) {
		t.Errorf("after every deadline no:claim = %v, want every task", got)
	}
}

// `claim:` is a name, not an ordered value: a comparison is refused with the
// operators it does take.
func TestQueryClaimTakesEqualityOnly(t *testing.T) {
	a := newApp()
	fe := qErr(t, a, "claim:>X")
	if fe.Kind != core.KindQueryType {
		t.Errorf("kind = %s, want %s", fe.Kind, core.KindQueryType)
	}
}
