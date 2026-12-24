package app

import (
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func TestSetBodyReplacesAndBumpsUpdated(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)))
	tk, err := a.Add("task", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	created := tk.Updated

	clk.t = clk.t.Add(48 * time.Hour)

	after, _, err := a.SetBody(tk.ID, "# rewritten\n\nnew plan\n\n\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Updated.After(created) {
		t.Errorf("SetBody must advance Updated: created=%s updated=%s", created, after.Updated)
	}
	if !after.Updated.Equal(clk.Now()) {
		t.Errorf("Updated should be the write's clock time: got %s want %s", after.Updated, clk.Now())
	}

	// The old body is GONE (replace, not append), and trailing newlines
	// normalize to exactly one.
	body, _ := a.Store.LoadBody(tk.ID)
	if want := "# rewritten\n\nnew plan\n"; body != want {
		t.Errorf("body = %q, want %q", body, want)
	}
}

func TestSetBodyValidation(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)))
	tk, _ := a.Add("task", AddOpts{})

	// An empty/whitespace replacement is exit 2 — a body is never cleared by
	// accident — and the existing body must survive the refusal.
	if _, _, err := a.SetBody(tk.ID, "  \n\t\n", nil); err == nil {
		t.Error("empty replacement should be a validation error")
	} else if fe := core.AsError(err); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("empty replacement want CodeValidation, got %v", err)
	}
	if body, _ := a.Store.LoadBody(tk.ID); body == "" {
		t.Error("a refused replacement must not have touched the body")
	}

	if _, _, err := a.SetBody("t-nope0", "x", nil); err == nil {
		t.Error("unknown id should be NotFound")
	} else if fe := core.AsError(err); fe == nil || fe.Code != core.CodeNotFound {
		t.Errorf("unknown id want CodeNotFound, got %v", err)
	}
}

func TestEpicSetBodyReplacesAndBumpsUpdated(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)))
	e, err := a.EpicAdd("epic", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	created := e.Updated

	clk.t = clk.t.Add(24 * time.Hour)

	before, after, _, err := a.EpicSetBody(e.ID, "# epic plan", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !before.Updated.Equal(created) {
		t.Errorf("before snapshot should carry the pre-write Updated, got %s", before.Updated)
	}
	if !after.Updated.Equal(clk.Now()) {
		t.Errorf("epic Updated should advance to the write's clock time: got %s want %s", after.Updated, clk.Now())
	}
	body, _ := a.Store.LoadBody(e.ID)
	if want := "# epic plan\n"; body != want {
		t.Errorf("epic body = %q, want %q", body, want)
	}

	// The empty check runs BEFORE resolution (EpicNote's order): an empty
	// body on an unknown ref is still exit 2 for emptiness.
	if _, _, _, err := a.EpicSetBody("e-nope0", " ", nil); err == nil {
		t.Error("empty replacement should fail before resolution")
	} else if fe := core.AsError(err); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("want CodeValidation, got %v", err)
	}
}

// A replacement that names the read it was written from (expectUpdated) is
// refused when the entity was written after that read, and the refusal writes
// nothing: the body is the other writer's, and so is the stamp. The stamp is
// judged inside the write, on the snapshot the write would save.
func TestSetBodyRefusesAStaleRead(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)))
	tk, err := a.Add("task", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	read := tk.Updated

	clk.t = clk.t.Add(time.Hour)
	noted, err := a.AddNote(tk.ID, "the other writer's note")
	if err != nil {
		t.Fatal(err)
	}
	withNote, _ := a.Store.LoadBody(tk.ID)

	clk.t = clk.t.Add(time.Hour)
	_, replaced, err := a.SetBody(tk.ID, "rewritten from the old read", &read)
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindStaleRead || fe.Code != core.CodeValidation || fe.Retryable || replaced {
		t.Fatalf("a stale read want stale-read / exit 2 / not retryable / not replaced, got %+v (replaced=%v)", fe, replaced)
	}
	details, _ := fe.Details.(map[string]any)
	if details["expected"] != "2026-08-10T12:00:00Z" || details["actual"] != "2026-08-10T13:00:00Z" {
		t.Errorf("details = %v, want the read's stamp and the note's", fe.Details)
	}
	if body, _ := a.Store.LoadBody(tk.ID); body != withNote {
		t.Errorf("the refused replacement touched the body: %q", body)
	}
	if now, _, _ := a.Get(tk.ID); !now.Updated.Equal(noted.Updated) {
		t.Errorf("the refused replacement moved Updated: %s", now.Updated)
	}

	// The stamp of the new read passes, in any zone's spelling.
	jst := noted.Updated.In(time.FixedZone("JST", 9*3600))
	if _, replaced, err := a.SetBody(tk.ID, "rewritten from the new read", &jst); err != nil || !replaced {
		t.Errorf("the current stamp must pass: replaced=%v err=%v", replaced, err)
	}
}

// The epic twin: the epic's own `updated` is what the stamp is compared with.
func TestEpicSetBodyRefusesAStaleRead(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)))
	e, err := a.EpicAdd("epic", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	read := e.Updated

	clk.t = clk.t.Add(time.Hour)
	if _, _, err := a.EpicNote(e.ID, "the other writer's note"); err != nil {
		t.Fatal(err)
	}
	withNote, _ := a.Store.LoadBody(e.ID)

	_, _, replaced, err := a.EpicSetBody(e.ID, "rewritten from the old read", &read)
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindStaleRead || fe.Subject != e.ID || replaced {
		t.Fatalf("a stale read of an epic want stale-read on %s, got %+v", e.ID, fe)
	}
	details, _ := fe.Details.(map[string]any)
	if details["expected"] != "2026-08-10T12:00:00Z" || details["actual"] != "2026-08-10T13:00:00Z" {
		t.Errorf("details = %v, want the read's stamp and the note's", fe.Details)
	}
	if body, _ := a.Store.LoadBody(e.ID); body != withNote {
		t.Errorf("the refused replacement touched the epic's body: %q", body)
	}
	if box, _, _ := a.Store.LoadEpic(e.ID); !box.Updated.Equal(clk.Now()) {
		t.Errorf("the refused replacement moved the epic's Updated: %s", box.Updated)
	}
	now := clk.Now()
	if _, _, replaced, err := a.EpicSetBody(e.ID, "rewritten from the new read", &now); err != nil || !replaced {
		t.Errorf("the current stamp must pass: replaced=%v err=%v", replaced, err)
	}
}

// identicalBodies are replacements equal to the seeded "# same\n" once
// normalizeBody collapses trailing newlines — what a front-end writing back an
// unchanged $EDITOR buffer sends (t-3zyn).
var identicalBodies = map[string]string{
	"byte-identical":         "# same\n",
	"extra trailing newline": "# same\n\n\n",
	"no trailing newline":    "# same",
}

// An unchanged replacement writes nothing: no body write, no journal entry, no
// `updated` stamp — the staleness clock survives. A real change afterwards
// still writes, journals and stamps.
func TestSetBodyIdenticalWritesNothing(t *testing.T) {
	for name, text := range identicalBodies {
		t.Run(name, func(t *testing.T) {
			a, st := newProseFailApp()
			tk, err := a.Add("same", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if body, _ := a.Store.LoadBody(tk.ID); body != "# same\n" {
				t.Fatalf("seed body = %q, want %q", body, "# same\n")
			}
			a.bodiesTouched, st.batchCalls = nil, 0
			was := updatedOf(t, a, tk.ID)
			advance(t, a, 48*time.Hour)

			after, replaced, err := a.SetBody(tk.ID, text, nil)
			if err != nil {
				t.Fatal(err)
			}
			if replaced {
				t.Error("an identical replacement must report replaced=false")
			}
			if !after.Updated.Equal(was) {
				t.Errorf("returned updated moved on an identical body: %s -> %s", was, after.Updated)
			}
			if got := updatedOf(t, a, tk.ID); !got.Equal(was) {
				t.Errorf("stored updated moved on an identical body: %s -> %s", was, got)
			}
			if st.batchCalls != 0 {
				t.Errorf("an identical body must not be written; SaveBodies ran %d time(s)", st.batchCalls)
			}
			if a.bodiesTouched[tk.ID] {
				t.Error("an identical body must not enter the body journal")
			}
			if body, _ := a.Store.LoadBody(tk.ID); body != "# same\n" {
				t.Errorf("body bytes changed: %q", body)
			}

			after, replaced, err = a.SetBody(tk.ID, "# same\n\nnew plan", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !replaced || st.batchCalls != 1 || !a.bodiesTouched[tk.ID] {
				t.Errorf("a real change must write and journal: replaced=%t writes=%d journaled=%t", replaced, st.batchCalls, a.bodiesTouched[tk.ID])
			}
			if !after.Updated.Equal(a.Clock.Now()) {
				t.Errorf("a real change must stamp updated: got %s want %s", after.Updated, a.Clock.Now())
			}
		})
	}
}

// The epic twin: EpicSetBody leaves an unchanged body, the journal and the
// epic's clock alone, and still stamps a real change.
func TestEpicSetBodyIdenticalWritesNothing(t *testing.T) {
	for name, text := range identicalBodies {
		t.Run(name, func(t *testing.T) {
			a, st := newProseFailApp()
			e, err := a.EpicAdd("same", EpicAddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if body, _ := a.Store.LoadBody(e.ID); body != "# same\n" {
				t.Fatalf("seed body = %q, want %q", body, "# same\n")
			}
			a.bodiesTouched, st.bodyCalls = nil, 0
			advance(t, a, 48*time.Hour)

			before, after, replaced, err := a.EpicSetBody(e.ID, text, nil)
			if err != nil {
				t.Fatal(err)
			}
			if replaced {
				t.Error("an identical replacement must report replaced=false")
			}
			if !before.Updated.Equal(e.Updated) || !after.Updated.Equal(e.Updated) {
				t.Errorf("epic updated moved on an identical body: %s -> %s", e.Updated, after.Updated)
			}
			if stored, _, _ := a.Store.LoadEpic(e.ID); !stored.Updated.Equal(e.Updated) {
				t.Errorf("stored epic updated moved on an identical body: %s -> %s", e.Updated, stored.Updated)
			}
			if st.bodyCalls != 0 {
				t.Errorf("an identical body must not be written; SaveBody ran %d time(s)", st.bodyCalls)
			}
			if a.bodiesTouched[e.ID] {
				t.Error("an identical body must not enter the body journal")
			}
			if body, _ := a.Store.LoadBody(e.ID); body != "# same\n" {
				t.Errorf("body bytes changed: %q", body)
			}

			_, after, replaced, err = a.EpicSetBody(e.ID, "# same\n\nnew plan", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !replaced || st.bodyCalls != 1 || !a.bodiesTouched[e.ID] {
				t.Errorf("a real change must write and journal: replaced=%t writes=%d journaled=%t", replaced, st.bodyCalls, a.bodiesTouched[e.ID])
			}
			if !after.Updated.Equal(a.Clock.Now()) {
				t.Errorf("a real change must stamp the epic: got %s want %s", after.Updated, a.Clock.Now())
			}
		})
	}
}
