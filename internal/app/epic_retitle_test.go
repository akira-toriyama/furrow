package app

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// A rename reaches the heading `epic add` seeded — and that line only: the
// same text further down the body is prose.
func TestEpicSetTitleCarriesTheSeededHeading(t *testing.T) {
	a, clk := newAppWith()
	box := mustEpic(t, a, "old epic", EpicAddOpts{}) // body seeded "# old epic\n"
	if err := a.Store.SaveBody(box, "\n# old epic\n\nprose\n# old epic\n"); err != nil {
		t.Fatal(err)
	}
	a.bodiesTouched = nil // the seed is `epic add`'s write, not the rename's
	clk.t = clk.t.Add(time.Hour)
	title := "  new epic  "
	before, after, _, err := a.EpicSet(box, EpicSetOpts{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	if before.Title != "old epic" || after.Title != "new epic" {
		t.Errorf("title %q → %q, want old epic → new epic", before.Title, after.Title)
	}
	if body, _ := a.Store.LoadBody(box); body != "\n# new epic\n\nprose\n# old epic\n" {
		t.Errorf("heading not carried: %q", body)
	}
	if !after.Updated.Equal(clk.Now()) {
		t.Errorf("updated = %v, want %v", after.Updated, clk.Now())
	}
	// Journaled, so the commit that carries the title carries the heading: an
	// unjournaled body is left pending by a plain `furrow sync` (t-gqe6).
	if !a.bodiesTouched[box] {
		t.Errorf("the rewritten body is not journaled: %v", a.bodiesTouched)
	}
}

// A heading that no longer reads the title was written by hand; a rename moves
// the shard and leaves the body byte-for-byte. (A task's retitle would rewrite
// the first of these.)
func TestEpicSetTitleLeavesAHandWrittenBody(t *testing.T) {
	for name, body := range map[string]string{
		"a heading that is not the title": "# short name\n\nprose\n",
		"no leading heading":              "prose first\n# old epic\n",
		"an empty body":                   "",
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp()
			box := mustEpic(t, a, "old epic", EpicAddOpts{})
			if err := a.Store.SaveBody(box, body); err != nil {
				t.Fatal(err)
			}
			a.bodiesTouched = nil
			title := "new epic"
			_, after, _, err := a.EpicSet(box, EpicSetOpts{Title: &title})
			if err != nil {
				t.Fatal(err)
			}
			if after.Title != "new epic" {
				t.Errorf("title = %q", after.Title)
			}
			if got, _ := a.Store.LoadBody(box); got != body {
				t.Errorf("body rewritten: %q, want %q", got, body)
			}
			if a.bodiesTouched[box] {
				t.Error("a body the rename left alone was journaled")
			}
		})
	}
}

// An edit that renames nothing never opens the body, on an epic that still
// carries its seeded heading: the title it already holds, or another field
// alone. Opening it would make every `epic set` depend on a readable bodies/,
// and rewriting the heading with its own bytes would journal the body — so the
// next plain `furrow sync` would publish whatever uncommitted prose sits in it.
func TestEpicSetWithoutARenameNeverOpensTheBody(t *testing.T) {
	a, clk := newAppWith()
	box := mustEpic(t, a, "old epic", EpicAddOpts{}) // body seeded "# old epic\n"
	a.bodiesTouched = nil
	rec := &bodySaves{Store: refusingBodyLoad{a.Store}}
	a.Store = rec
	clk.t = clk.t.Add(time.Hour)

	title := "old epic"
	before, after, _, err := a.EpicSet(box, EpicSetOpts{Title: &title})
	if err != nil {
		t.Fatalf("the same title read the body: %v", err)
	}
	if !after.Updated.Equal(before.Updated) {
		t.Errorf("a same-title set advanced updated to %v", after.Updated)
	}
	goal := "done when it ships"
	if _, _, _, err := a.EpicSet(box, EpicSetOpts{Goal: &goal}); err != nil {
		t.Fatalf("a goal edit read the body: %v", err)
	}
	if len(rec.saved) != 0 || a.bodiesTouched[box] {
		t.Errorf("an edit that renamed nothing wrote the body: saved %q, journaled %v", rec.saved, a.bodiesTouched)
	}
}

// refusingBodyLoad is the body unreadable (a permission, an I/O error).
type refusingBodyLoad struct{ Store }

func (refusingBodyLoad) LoadBody(string) (string, error) { return "", errors.New("body unreadable") }

func (r refusingBodyLoad) LoadBodies(ids []string) ([]string, error) {
	return bodiesOneByOne(r.LoadBody, ids)
}

// bodySaves records every body write on its way to the store.
type bodySaves struct {
	Store
	saved []string
}

func (b *bodySaves) SaveBody(id, body string) error {
	b.saved = append(b.saved, body)
	return b.Store.SaveBody(id, body)
}

// refusingBodySave is the body write itself failing (a full disk, a read-only
// bodies/).
type refusingBodySave struct{ Store }

func (refusingBodySave) SaveBody(string, string) error { return errors.New("body refused") }

// A refused follower write (the anchor move riding the same call) refuses the
// rename with it, heading included.
func TestEpicSetTitleRefusedFollowerSaveLeavesTheHeading(t *testing.T) {
	a, _, epic, _, _, _, _ := anchorFixture(t)
	inner := a.Store
	a.Store = refusingIndexSave{inner}
	day, title := "2026-11-28", "新会場"
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: &day, Title: &title}); err == nil {
		t.Fatal("the refused index save must surface")
	}
	a.Store = inner
	if body, _ := a.Store.LoadBody(epic); body != "# 会場\n" {
		t.Fatalf("a refused rename moved the heading: %q", body)
	}
}

// A refused heading write refuses the rename — the title stays with the
// heading — and takes back the followers that had already landed.
func TestEpicSetTitleRefusedHeadingSaveLeavesTheBox(t *testing.T) {
	a, _, epic, follower, _, _, _ := anchorFixture(t)
	wasDue := dueOf(t, a, follower.ID)
	inner := a.Store
	a.Store = refusingBodySave{inner}
	day, title := "2026-11-28", "新会場"
	if _, _, _, err := a.EpicSet(epic, EpicSetOpts{Anchor: &day, Title: &title}); err == nil {
		t.Fatal("the refused body save must surface")
	}
	a.Store = inner
	e, _, err := a.Store.LoadEpic(epic)
	if err != nil {
		t.Fatal(err)
	}
	if e.Title != "会場" || e.Anchor != "2026-11-21" {
		t.Fatalf("epic landed (title %q, day %s) although its heading was refused", e.Title, e.Anchor)
	}
	if got := dueOf(t, a, follower.ID); !got.Equal(wasDue) {
		t.Fatalf("follower left at %s after the heading was refused (want %s back)", got, wasDue)
	}
}

// The epic save failing after the heading landed is the one window left: the
// old body is put back, so the heading does not run ahead of the title.
func TestEpicSetTitleRefusedBoxSavePutsTheHeadingBack(t *testing.T) {
	seed := newApp()
	box := mustEpic(t, seed, "old epic", EpicAddOpts{})
	// A second App on the same store: the one that made the epic has its body
	// on the books as its own write, and the rename is judged alone.
	a := NewWithStore(seed.Store, seed.Cfg, seed.Clock)
	inner := a.Store
	rec := &bodySaves{Store: inner}
	a.Store = refusingEpicSave{rec}
	title := "new epic"
	if _, _, _, err := a.EpicSet(box, EpicSetOpts{Title: &title}); err == nil {
		t.Fatal("the refused epic save must surface")
	}
	a.Store = inner
	if want := []string{"# new epic\n", "# old epic\n"}; !slices.Equal(rec.saved, want) {
		t.Fatalf("body writes = %q, want %q (the sync, then the way back)", rec.saved, want)
	}
	if body, _ := a.Store.LoadBody(box); body != "# old epic\n" {
		t.Fatalf("heading left ahead of the title: %q", body)
	}
	if a.TouchedBodies() {
		t.Errorf("a body written and put back counts as changed: %v", a.bodiesTouched)
	}
}

func TestRenameHeading(t *testing.T) {
	cases := []struct {
		name, body, from, to, want string
		changed                    bool
	}{
		{"the seeded heading", "# old\nbody\n", "old", "new", "# new\nbody\n", true},
		{"leading blank lines then the heading", "\n\n# old\ntail\n", "old", "new", "\n\n# new\ntail\n", true},
		{"only the leading line", "# old\n\n# old\n", "old", "new", "# new\n\n# old\n", true},
		{"a heading that is not the title", "# short\nbody\n", "old", "new", "# short\nbody\n", false},
		{"a heading that only starts with the title", "# old and more\n", "old", "new", "# old and more\n", false},
		{"trailing space is not the seeded line", "# old \n", "old", "new", "# old \n", false},
		{"the title below prose", "prose\n# old\n", "old", "new", "prose\n# old\n", false},
		{"h2 is not the heading", "## old\n", "old", "new", "## old\n", false},
		{"an empty body is not seeded", "", "old", "new", "", false},
		{"a whitespace body is not seeded", "  \n\n", "old", "new", "  \n\n", false},
		{"the same title is not a rewrite", "# old\nbody\n", "old", "old", "# old\nbody\n", false},
		// A task occurrence's back-link is retitleHeading's concern; an epic has none.
		{"a back-link line is prose here", "previous: [[e-abc1]]\n\n# old\n", "old", "new", "previous: [[e-abc1]]\n\n# old\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := renameHeading(c.body, c.from, c.to)
			if got != c.want || changed != c.changed {
				t.Errorf("renameHeading(%q, %q, %q) = (%q, %v), want (%q, %v)", c.body, c.from, c.to, got, changed, c.want, c.changed)
			}
		})
	}
}
