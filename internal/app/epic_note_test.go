package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic's progress record is the SAME operation as a task's: the paragraph
// lands in the shared bodies/ file and the EPIC's shard stamps updated — the
// half a hand-edit cannot do, and the whole reason `furrow note` takes either
// entity's id instead of an `epic note` verb.
func TestEpicNoteAppendsParagraphAndBumpsUpdated(t *testing.T) {
	a, clk := newAppWith(at(time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)))
	e, err := a.EpicAdd("an epic", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	created := e.Updated

	clk.t = clk.t.Add(48 * time.Hour)

	before, after, err := a.EpicNote(e.ID, "方針: standing に寄せる。")
	if err != nil {
		t.Fatal(err)
	}
	if !before.Updated.Equal(created) {
		t.Errorf("before must be the pre-note snapshot: got %s want %s", before.Updated, created)
	}
	if !after.Updated.After(created) {
		t.Errorf("a note must advance Updated: created=%s updated=%s", created, after.Updated)
	}
	if !after.Updated.Equal(clk.Now()) {
		t.Errorf("Updated should be the note's clock time: got %s want %s", after.Updated, clk.Now())
	}

	body, _ := a.Store.LoadBody(e.ID)
	if want := "# an epic\n\n方針: standing に寄せる。\n"; body != want {
		t.Errorf("body = %q, want %q", body, want)
	}

	// A second note appends another paragraph separated by exactly one blank
	// line, and is not deduped — the AddNote contract, unchanged.
	if _, _, err := a.EpicNote(e.ID, "方針: standing に寄せる。"); err != nil {
		t.Fatal(err)
	}
	body, _ = a.Store.LoadBody(e.ID)
	if n := strings.Count(body, "standing に寄せる"); n != 2 {
		t.Errorf("a repeated note must still append (want 2 copies), got %d in:\n%s", n, body)
	}
	if strings.Contains(body, "\n\n\n") {
		t.Errorf("paragraphs must be separated by exactly one blank line:\n%q", body)
	}
}

// The activated lines and a note share one body, and neither clobbers the other:
// `epic move --note` appends through the same helper.
func TestEpicNoteCoexistsWithTheActivationLog(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)))
	e, err := a.EpicAdd("an epic", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := epicActivate(a, e.ID, "the user asked"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.EpicNote(e.ID, "止まった所: dispatch まで。"); err != nil {
		t.Fatal(err)
	}
	body, _ := a.Store.LoadBody(e.ID)
	for _, want := range []string{"someday → active — the user asked", "止まった所: dispatch まで。"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lost %q:\n%s", want, body)
		}
	}
}

// An epic reference resolves the way every other epic ref does — and that is why
// an unknown epic is exit 2 with candidates where an unknown task id is exit 1.
func TestEpicNoteResolutionAndValidation(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)))
	e, err := a.EpicAdd("an epic", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}

	if _, after, err := a.EpicNote(e.ID[:4], "by prefix"); err != nil {
		t.Errorf("id prefix should resolve: %v", err)
	} else if after.ID != e.ID {
		t.Errorf("prefix resolved to %s, want %s", after.ID, e.ID)
	}
	if _, after, err := a.EpicNote("epic", "by title"); err != nil {
		t.Errorf("title substring should resolve: %v", err)
	} else if after.ID != e.ID {
		t.Errorf("title resolved to %s, want %s", after.ID, e.ID)
	}

	// An empty note is refused BEFORE resolution, exactly as AddNote refuses it
	// before the index load: a whitespace note is never a silent no-op append.
	if _, _, err := a.EpicNote(e.ID, "   \n\t "); err == nil {
		t.Error("empty/whitespace note should be a validation error")
	} else if fe := core.AsError(err); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("empty note want CodeValidation, got %v", err)
	}

	// Unknown epic: the epic resolver's exit 2 + candidates, NOT the task path's
	// NotFound — pinned because the two entities' misses differ on purpose.
	_, _, err = a.EpicNote("e-nope0", "x")
	fe := core.AsError(err)
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("unknown epic want CodeValidation, got %v", err)
	}
	if len(fe.Candidates) == 0 {
		t.Errorf("unknown epic should carry candidates, got %+v", fe)
	}

	body, _ := a.Store.LoadBody(e.ID)
	if strings.Count(body, "\n\n") != 2 { // heading + the two accepted notes
		t.Errorf("a refused note must not touch the body:\n%q", body)
	}
}

// The routing table on an ordinary board: a real id of either entity goes to
// its own store, an epic REF resolves like every other one, and a ref naming
// nothing routes by shape — which only picks whose error the caller gets.
func TestRefTargetsEpicRoutes(t *testing.T) {
	a, _ := newAppWith(at(time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)))
	tk, err := a.Add("a task", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	e, err := a.EpicAdd("an epic", EpicAddOpts{Repos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ref  string
		want bool
		why  string
	}{
		{tk.ID, false, "a real task id"},
		{e.ID, true, "a real epic id"},
		{e.ID[:4], true, "a unique epic id prefix"},
		{"epic", true, "a unique epic title substring"},
		{"t-nope0", false, "an unknown task-shaped id: the task path's exit 1"},
		{"e-nope0", true, "an unknown epic-shaped id: the epic resolver's candidates"},
		{"nothing like this", false, "an unresolvable non-id ref"},
		{"E-K3M9", false, "ids are lowercase base32"},
		{config.Default().EpicIDPrefix, true, "a bare prefix still resolves while it is UNIQUE — the epic ref rule, not a shape rule"},
		{"", false, ""},
	} {
		got, err := a.RefTargetsEpic(tc.ref)
		if err != nil {
			t.Fatalf("RefTargetsEpic(%q): %v", tc.ref, err)
		}
		if got != tc.want {
			t.Errorf("RefTargetsEpic(%q) = %v, want %v — %s", tc.ref, got, tc.want, tc.why)
		}
	}
}

// The regression this routing exists for. [ids] accepts an epic_prefix that
// EXTENDS the task prefix (config only clamps the equal case), and ids are
// prefix + random base32 — so on such a board ~1 task id in 32 is SHAPED like
// an epic id, and ~1 epic id in 32 like a task id. A prefix guess sends those
// to the wrong store: real tasks lost `furrow note` entirely (exit 2 "unknown
// epic"), and real epics were unreachable (exit 1 "task not found"). Membership
// decides instead, so both stay reachable. The ids here are planted rather than
// minted because the collision is random.
func TestRefTargetsEpicIgnoresOverlappingPrefixes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cfg        string
		taskID     string
		epicID     string
		bothShapes string // the id that matches BOTH patterns
	}{
		{
			name: "epic prefix extends the task prefix",
			cfg:  "[ids]\nprefix = \"t-\"\nepic_prefix = \"t-e\"\n",
			// t-en4xz matches ^t-[0-9a-z]+$ AND ^t-e[0-9a-z]+$.
			taskID: "t-en4xz", epicID: "t-e3cn3", bothShapes: "t-en4xz",
		},
		{
			name:   "task prefix extends the epic prefix",
			cfg:    "[ids]\nprefix = \"e-t\"\nepic_prefix = \"e-\"\n",
			taskID: "e-tk3m9", epicID: "e-tahv1", bothShapes: "e-tahv1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := appWithConfig(t, tc.cfg)
			plantTask(t, a, tc.taskID)
			plantEpic(t, a, tc.epicID)

			if got, err := a.RefTargetsEpic(tc.taskID); err != nil || got {
				t.Errorf("task %s routed to the epic path (%v, %v)", tc.taskID, got, err)
			}
			if got, err := a.RefTargetsEpic(tc.epicID); err != nil || !got {
				t.Errorf("epic %s routed to the task path (%v, %v)", tc.epicID, got, err)
			}
			// Both are reachable, which is the point: the shape alone would have
			// lost whichever entity does not own the longer prefix.
			if _, err := a.AddNote(tc.taskID, "task progress"); err != nil {
				t.Errorf("note on task %s: %v", tc.taskID, err)
			}
			if _, _, err := a.EpicNote(tc.epicID, "epic progress"); err != nil {
				t.Errorf("note on epic %s: %v", tc.epicID, err)
			}
			if !a.isEpicIDShape(tc.bothShapes) && !a.Cfg.EpicIDPattern().MatchString(tc.bothShapes) {
				t.Fatalf("precondition: %s should match the epic shape too", tc.bothShapes)
			}
		})
	}
}

// Which refs the titles are read for. A ref shaped like a task id is an id, not a
// title word, whatever its letter case and however many epics quote it; the shape
// is the board's own [ids].prefix, and the id steps still come first. ResolveEpic
// (`-e`, the epic commands) and the reads of either entity give one answer.
func TestATaskIDShapeIsNotReadAgainstEpicTitles(t *testing.T) {
	type want struct {
		epic string // the epic ShowBatch returns, "" for a miss
		kind string // the kind of EpicRefMiss, "" for none
	}
	for _, board := range []struct {
		name, cfg string
		epics     map[string]string
		refs      map[string]want
	}{
		{
			name:  "default prefixes",
			epics: map[string]string{"e-aaaa": "what t-73qa left", "e-bbbb": "t-dup0 one", "e-cccc": "t-dup0 two, a T-shirt", "e-dddd": "after e-gone"},
			refs: map[string]want{
				"t-73qa":      {},
				"T-73QA":      {},
				"t-73":        {}, // part of an id is shaped like one
				"t-dup0":      {}, // several titles quote it
				"T-shirt":     {}, // a title word can have the shape too
				"a T-shirt":   {epic: "e-cccc"},
				"t-73qa left": {epic: "e-aaaa"},
				"73qa":        {epic: "e-aaaa"},
				"t-":          {kind: core.KindEpicAmbiguous},
				"e-gone":      {epic: "e-dddd"}, // an epic id's shape is still read against the titles
				"e-none":      {kind: core.KindEpicNotFound},
			},
		},
		{
			name:  "an upper-case prefix",
			cfg:   "[ids]\nprefix = \"F-\"\n",
			epics: map[string]string{"e-aaaa": "what F-007 left", "e-bbbb": "after t-73qa"},
			refs:  map[string]want{"F-007": {}, "f-007": {}, "t-73qa": {epic: "e-bbbb"}},
		},
		{
			name:  "epic prefix extends the task prefix",
			cfg:   "[ids]\nprefix = \"t-\"\nepic_prefix = \"t-e\"\n",
			epics: map[string]string{"t-e3cn3": "what t-e9999 left"},
			refs: map[string]want{
				"t-e3cn3": {epic: "t-e3cn3"},
				"t-e3c":   {epic: "t-e3cn3"},
				"T-E3CN3": {epic: "t-e3cn3"},
				"t-e9999": {kind: core.KindEpicNotFound}, // as the id below, which no title quotes
				"t-e8888": {kind: core.KindEpicNotFound},
			},
		},
	} {
		t.Run(board.name, func(t *testing.T) {
			a := appWithConfig(t, board.cfg)
			for id, title := range board.epics {
				saveEpics(t, a, core.Epic{ID: id, Title: title})
			}
			for ref, w := range board.refs {
				entries, missing, err := a.ShowBatch([]string{ref}, false)
				if err != nil {
					t.Fatal(err)
				}
				got := ""
				if len(entries) == 1 && entries[0].Epic != nil {
					got = entries[0].Epic.Epic.ID
				}
				if got != w.epic || (len(missing) == 1) != (w.epic == "") {
					t.Errorf("ShowBatch(%q) = %q, missing %v; want %q", ref, got, missing, w.epic)
				}
				miss, err := a.EpicRefMiss(ref)
				if err != nil {
					t.Fatal(err)
				}
				kind := ""
				if miss != nil {
					kind = miss.Kind
				}
				if kind != w.kind {
					t.Errorf("EpicRefMiss(%q) = %v; want kind %q", ref, miss, w.kind)
				}
				if toEpic, err := a.RefTargetsEpic(ref); err != nil || toEpic != (w.epic != "" || w.kind != "") {
					t.Errorf("RefTargetsEpic(%q) = %v, %v; want the side `show` reads it on", ref, toEpic, err)
				}
				id, err := a.ResolveEpic(ref)
				kind = ""
				if err != nil {
					kind = core.AsError(err).Kind
				}
				if w.epic == "" && w.kind == "" {
					w.kind = core.KindEpicNotFound // neither entity: a miss for the reader that takes only epics
				}
				if id != w.epic || kind != w.kind {
					t.Errorf("ResolveEpic(%q) = %q, %v; want epic %q, kind %q", ref, id, err, w.epic, w.kind)
				}
			}
		})
	}
}

// appWithConfig builds an App on a memstore whose id prefixes come from an
// inline config.toml — the only way to exercise a non-default [ids] block,
// since Config compiles its patterns at load time.
func appWithConfig(t *testing.T, toml string) *App {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return NewWithStore(newStore(cfg), cfg, &fixedClock{t: time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)})
}

// plantTask writes a task with a CHOSEN id straight through the store — the
// random minter cannot produce the prefix collision under test.
func plantTask(t *testing.T, a *App, id string) {
	t.Helper()
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := a.Clock.Now()
	idx.Tasks = append(idx.Tasks, core.Task{
		ID: id, Title: "planted " + id, Lane: a.Cfg.DefaultLane,
		Created: now, Updated: now,
	})
	if err := a.Store.Save(idx); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveBody(id, "# planted "+id+"\n"); err != nil {
		t.Fatal(err)
	}
}

// plantEpic is plantTask's epic twin.
func plantEpic(t *testing.T, a *App, id string) {
	t.Helper()
	now := a.Clock.Now()
	e := core.Epic{ID: id, Title: "planted " + id, Repos: []string{"o/r"},
		Created: now, Updated: now}
	if err := a.Store.SaveEpic(&e); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveBody(id, "# planted "+id+"\n"); err != nil {
		t.Fatal(err)
	}
}
