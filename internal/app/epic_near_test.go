package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func saveEpics(t *testing.T, a *App, epics ...core.Epic) {
	t.Helper()
	for i := range epics {
		epics[i].Created, epics[i].Updated = defaultNow, defaultNow
		if err := a.Store.SaveEpic(&epics[i]); err != nil {
			t.Fatalf("save %s: %v", epics[i].ID, err)
		}
	}
}

// One slip in an epic ref printed every epic id on the board, 335 of them on
// the board it was measured on. The miss names the nearest five, nearest first,
// and the resolver and the quoted qualifier (which never calls it) give the
// same answer.
func TestEpicMissNamesTheNearestEpics(t *testing.T) {
	a := newApp()
	closed := defaultNow
	saveEpics(t, a,
		core.Epic{ID: "e-1m3x", Title: "after e-f82z lands"},
		core.Epic{ID: "e-4c5n", Title: "docs pass"},
		core.Epic{ID: "e-7wq4", Title: "release notes"},
		core.Epic{ID: "e-b6yd", Title: "lint for stale deps"},
		core.Epic{ID: "e-f82a", Title: "old daemon", Lane: "achieved", Closed: &closed},
		core.Epic{ID: "e-f82z", Title: "clean shutdown of the server"},
		core.Epic{ID: "e-h9tk", Title: "board moves"},
		core.Epic{ID: "e-k2sr", Title: "parking-lot", Lane: "dropped", Closed: &closed},
	)
	for _, c := range []struct {
		name, ref string
		first     []string // the candidates must start with these
	}{
		// All three are one edit away: the open id, the closed id, the title
		// that quotes an id.
		{"one character wrong", "e-f821", []string{"e-f82z", "e-f82a", "e-1m3x"}},
		{"two characters swapped", "e-7qw4", []string{"e-7wq4"}},
		{"one character missing", "e-7w4", []string{"e-7wq4"}},
		{"two characters swapped, in upper case", "E-7QW4", []string{"e-7wq4"}},
		{"another entity's prefix", "t-k2sr", []string{"e-k2sr"}},
		{"a slip inside a title", "clean shutdwn", []string{"e-f82z"}},
		{"a closed epic's title", "Parking lot", []string{"e-k2sr"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := a.ResolveEpic(c.ref)
			ce := core.AsError(err)
			if ce == nil || ce.Code != core.CodeValidation || ce.Kind != core.KindEpicNotFound {
				t.Fatalf("ResolveEpic(%q) = %v, want epic-not-found exit 2", c.ref, err)
			}
			if len(ce.Candidates) != 5 || !slices.Equal(ce.Candidates[:len(c.first)], c.first) {
				t.Errorf("candidates = %v, want 5 starting with %v", ce.Candidates, c.first)
			}
			if !strings.Contains(ce.Msg, "5 nearest of 8 epics") || !strings.Contains(ce.Msg, "`furrow epic ls --all-repos`") {
				t.Errorf("message %q must say the list is cut and where the rest is", ce.Msg)
			}
			if q := qErr(t, a, "epic:'"+c.ref+"'"); q.Kind != ce.Kind || q.Msg != ce.Msg || !slices.Equal(q.Candidates, ce.Candidates) {
				t.Errorf("epic:'%s' = %q %v, want the resolver's %q %v", c.ref, q.Msg, q.Candidates, ce.Msg, ce.Candidates)
			}
		})
	}
}

// A board small enough to be listed whole is, and the message claims no cut.
func TestEpicMissCutsOnlyPastTheLimit(t *testing.T) {
	a := newApp()
	for _, id := range []string{"e-aaaa", "e-bbbb", "e-cccc", "e-dddd", "e-eeee"} {
		saveEpics(t, a, core.Epic{ID: id, Title: "epic " + id})
	}
	_, err := a.ResolveEpic("e-nope0")
	if ce := core.AsError(err); ce == nil || len(ce.Candidates) != 5 || ce.Msg != `unknown epic "e-nope0"` {
		t.Errorf("on 5 epics = %+v, want all 5 and the bare message", ce)
	}
	saveEpics(t, a, core.Epic{ID: "e-ffff", Title: "epic e-ffff"})
	_, err = a.ResolveEpic("e-nope0")
	if ce := core.AsError(err); ce == nil || len(ce.Candidates) != 5 || !strings.Contains(ce.Msg, "5 nearest of 6 epics") {
		t.Errorf("on 6 epics = %+v, want 5 and the cut named", ce)
	}
}
