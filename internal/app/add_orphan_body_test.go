package app

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/config"
)

// A batch add whose later spec is refused writes NOTHING — not the earlier
// specs' bodies, which a per-spec saveBody used to leave behind as orphans the
// next sync published (t-t2fv). The refusal names the spec: a caller that
// tracks no line by its 1-based position.
func TestAddManyRefusedSpecWritesNoBody(t *testing.T) {
	cfg := config.Default()
	st := newStore(cfg)
	a := NewWithStore(st, cfg, &fixedClock{t: defaultNow})
	_, err := a.AddMany([]AddSpec{
		{Title: "one"},
		{Title: "two", AddOpts: AddOpts{Repeat: "daily"}}, // a repeat needs a due
	}, "--batch")
	if err == nil {
		t.Fatal("a repeat with no due must be refused")
	}
	if !strings.Contains(err.Error(), `--batch task 2 ("two"): `) {
		t.Fatalf("the refusal must name the spec: %v", err)
	}
	ids, _ := st.ListBodyIDs()
	if len(ids) != 0 {
		t.Fatalf("bodies written by a refused batch: %v", ids)
	}
	idx, _ := st.Load()
	if len(idx.Tasks) != 0 {
		t.Fatalf("tasks written by a refused batch: %d", len(idx.Tasks))
	}
}
