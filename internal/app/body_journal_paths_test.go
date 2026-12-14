package app

import (
	"testing"
)

// The body an unarchive restores to the hot store is journaled too: a retry
// of an interrupted unarchive finds it already tracked, where an unjournaled
// write would be left pending by a plain sync (t-gqe6).
func TestUnarchiveJournalsTheRestoredBody(t *testing.T) {
	a := newFSApp(t)
	tk, err := a.Add("retired", AddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Done(tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ArchiveIDs([]string{tk.ID}, false); err != nil {
		t.Fatal(err)
	}
	a.bodiesTouched = nil
	if _, err := a.Unarchive([]string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if !a.bodiesTouched[tk.ID] {
		t.Errorf("the restored body is not journaled: %v", a.bodiesTouched)
	}
}
