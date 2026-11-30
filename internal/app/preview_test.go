package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// previewSeed builds one twin's board and returns the selection.
type previewSeed func(t *testing.T, a *App) []string

func plainRows(n int) previewSeed {
	return func(t *testing.T, a *App) []string {
		var ids []string
		for i := range n {
			ids = append(ids, mustAdd(t, a, "row "+string(rune('a'+i)), AddOpts{}).ID)
		}
		return ids
	}
}

func mixedDueRows(t *testing.T, a *App) []string {
	return []string{
		mustAdd(t, a, "dated", AddOpts{Due: "2026-07-01"}).ID,
		mustAdd(t, a, "undated", AddOpts{}).ID,
		mustAdd(t, a, "dated too", AddOpts{Due: "2026-07-02"}).ID,
	}
}

func repeatingRows(t *testing.T, a *App) []string {
	return []string{
		mustAdd(t, a, "water", AddOpts{Due: "2026-06-26", Repeat: "weekly"}).ID,
		mustAdd(t, a, "plain", AddOpts{}).ID,
	}
}

// busyRows puts its second row on o/glyph, then arms the session guard with
// an occupant of o/glyph that was active 30s ago — busy, so a write refuses.
func busyRows(t *testing.T, a *App) []string {
	ids := []string{
		mustAdd(t, a, "free", AddOpts{}).ID,
		mustAdd(t, a, "contested", AddOpts{Repos: []string{"o/glyph"}}).ID,
		mustAdd(t, a, "free too", AddOpts{}).ID,
	}
	armGuard(t, a, 30*time.Second)
	return ids
}

// armGuard is guardedApp's registry on an existing App: self (pid 100) and
// an older occupant of o/glyph last active `idle` ago.
func armGuard(t *testing.T, a *App, idle time.Duration) {
	t.Helper()
	now := a.Clock.Now()
	glyph := fakeCheckout(t, t.TempDir(), "glyph", "o/glyph")
	a.Sessions = fakeRegistry{sessions: []core.Session{
		{PID: 100, ID: "self", CWD: t.TempDir(), StartedAt: now.Add(-10 * time.Minute), LastActive: now},
		{PID: 1, ID: "occ", Name: "glyph-ab", CWD: glyph, StartedAt: now.Add(-time.Hour), LastActive: now.Add(-idle)},
	}}
	a.Self = SessionRef{PID: 100, ID: "self"}
}

// storeBytes is every shard and body the store holds, for "nothing moved".
func storeBytes(t *testing.T, a *App) string {
	t.Helper()
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := range idx.Tasks {
		data, err := core.MarshalTask(&idx.Tasks[i])
		if err != nil {
			t.Fatal(err)
		}
		body, _ := a.Store.LoadBody(idx.Tasks[i].ID)
		b.Write(data)
		b.WriteString(body)
	}
	return b.String()
}

// The preview runs the apply, so it must agree with it: the same two boards
// under the same clock, previewed on one and written on the other, refuse
// alike and otherwise return the same tasks, reports and respace — the
// occurrence a close mints included (seeded ids draw alike on both).
func TestPreviewWriteAgreesWithDo(t *testing.T) {
	note := "wrapped up"
	cases := []struct {
		name    string
		seed    previewSeed
		w       Write
		refuses bool
	}{
		{"set over many passes", plainRows(3), SetWrite(SetOpts{AddLabels: []string{"x"}, Status: ptr("ready")}), false},
		{"set over one passes", plainRows(2), SetWrite(SetOpts{Value: ptr(3)}), false},
		{"set refuses an undated row", mixedDueRows, SetWrite(SetOpts{DueShift: ptr("+1d")}), true},
		{"move passes with a note", plainRows(2), MoveWrite("ready", &note), false},
		{"move refuses a busy row", busyRows, MoveWrite("ready", nil), true},
		{"done mints an occurrence", repeatingRows, DoneWrite(nil), false},
		{"done refuses a busy row", busyRows, DoneWrite(&note), true},
		{"set -s done mints an occurrence", repeatingRows, SetWrite(SetOpts{Status: ptr("done")}), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pre, _ := newAppWith(seeded(), zone(jst))
			do, _ := newAppWith(seeded(), zone(jst))
			ids := c.seed(t, pre)
			if got := c.seed(t, do); !slices.Equal(got, ids) {
				t.Fatalf("twins diverged: %v vs %v", ids, got)
			}
			if c.name == "set over one passes" {
				ids = ids[:1]
			}
			before := storeBytes(t, pre)
			pv, perr := pre.PreviewWrite(c.w, ids)
			if perr != nil {
				t.Fatalf("preview: %v", perr)
			}
			if after := storeBytes(t, pre); after != before {
				t.Fatal("the preview changed the board it previewed")
			}
			res, derr := do.Do(c.w, ids)
			if (len(pv.Refusals) > 0) != (derr != nil) || (derr != nil) != c.refuses {
				t.Fatalf("preview refusals %+v, apply error %v, want refusal=%v", pv.Refusals, derr, c.refuses)
			}
			if derr != nil {
				if pv.Result != nil {
					t.Error("a refused preview carries a result")
				}
				if got, want := pv.Refusals[0].Err.Msg, core.AsError(derr).Msg; got != want {
					t.Errorf("first refusal %q, apply refused %q", got, want)
				}
				return
			}
			if pv.Result == nil {
				t.Fatal("a passing preview has no result")
			}
			sameWriteResult(t, *pv.Result, res)
			minted := false
			for _, r := range res.Reports {
				minted = minted || (r != nil && r.Created != nil)
			}
			if strings.Contains(c.name, "mints") && !minted {
				t.Fatal("the fixture minted no occurrence")
			}
		})
	}
}

func sameWriteResult(t *testing.T, got, want WriteResult) {
	t.Helper()
	if len(got.Tasks) != len(want.Tasks) {
		t.Fatalf("tasks: %d vs %d", len(got.Tasks), len(want.Tasks))
	}
	for i := range got.Tasks {
		g, _ := core.MarshalTask(got.Tasks[i])
		w, _ := core.MarshalTask(want.Tasks[i])
		if !bytes.Equal(g, w) {
			t.Errorf("task %d:\npreview %s\napply   %s", i, g, w)
		}
	}
	if !reflect.DeepEqual(got.Reports, want.Reports) {
		t.Errorf("reports: %+v vs %+v", got.Reports, want.Reports)
	}
	if !reflect.DeepEqual(got.Renumbered, want.Renumbered) {
		t.Errorf("renumbered: %+v vs %+v", got.Renumbered, want.Renumbered)
	}
}

// treeHashes is every file under roots by content, and every directory.
func treeHashes(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				out[p] = "dir"
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			out[p] = hex.EncodeToString(sum[:])
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// A preview writes nothing anywhere: not the store, not the state dir, not
// the git dir — no body for the occurrence it mints, and no warn ledger for
// the idle clash its guard meets.
func TestPreviewWriteLeavesNoTrace(t *testing.T) {
	state := t.TempDir()
	t.Setenv(EnvStateHome, state)
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Skipf("git init: %v %s", err, out)
	}
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	a := openBoard(t, root)
	a.Clock = &fixedClock{t: defaultNow}
	a.Loc = jst
	a.Sessions, a.Self = nil, SessionRef{}
	water := mustAdd(t, a, "water", AddOpts{Due: "2026-06-26", Repeat: "weekly"}).ID
	plain := mustAdd(t, a, "plain", AddOpts{}).ID
	glyph := mustAdd(t, a, "glyph", AddOpts{Repos: []string{"o/glyph"}}).ID
	armGuard(t, a, time.Hour)
	all := []string{water, plain, glyph}
	note := "closing note"

	before := treeHashes(t, root, state)
	writes := []Write{
		SetWrite(SetOpts{AddLabels: []string{"x"}}),
		MoveWrite("ready", &note),
		DoneWrite(&note),
		DoneWrite(nil),
		SetWrite(SetOpts{Status: ptr("done")}),
	}
	var minted []string
	for i, w := range writes {
		pv, err := a.PreviewWrite(w, all)
		if err != nil || pv.Result == nil {
			t.Fatalf("preview %d: %v %+v", i, err, pv)
		}
		for _, r := range pv.Result.Reports {
			if r != nil && r.Created != nil {
				minted = append(minted, *r.Created)
			}
		}
	}
	if len(minted) == 0 {
		t.Fatal("no preview minted an occurrence")
	}
	if after := treeHashes(t, root, state); !reflect.DeepEqual(after, before) {
		for p, h := range after {
			if before[p] != h {
				t.Errorf("changed or added: %s", p)
			}
		}
		for p := range before {
			if _, ok := after[p]; !ok {
				t.Errorf("removed: %s", p)
			}
		}
	}
	for _, id := range minted {
		if _, err := os.Stat(filepath.Join(a.Dir, "bodies", id+".md")); !os.IsNotExist(err) {
			t.Errorf("bodies/%s.md exists after a preview (%v)", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "furrow", warnLedgerFile)); !os.IsNotExist(err) {
		t.Errorf("a preview left the warn ledger (%v)", err)
	}
	if w := a.TakeSessionWarn(); w != nil || a.TakeNotes() != nil || a.TakeSessionNotes() != nil {
		t.Errorf("a preview queued on the caller: warn %+v", w)
	}
	// The fixture does clash: the apply records the idle occupant.
	if _, err := a.Do(DoneWrite(nil), []string{glyph}); err != nil {
		t.Fatal(err)
	}
	if a.TakeSessionWarn() == nil {
		t.Fatal("the fixture's occupant never clashed, so the ledger check proved nothing")
	}
}

// Every refused row is named: a refusal is set aside with its rows and the
// write runs again on the rest, so two rows refused for different reasons
// come back as two refusals, and one reason met one row per pass as one.
func TestPreviewWriteNamesEveryRefusedRow(t *testing.T) {
	a := newRepeatApp(defaultNow)
	ok1 := mustAdd(t, a, "ok", AddOpts{Due: "2026-07-01"}).ID
	undated := mustAdd(t, a, "undated", AddOpts{}).ID
	edge1 := mustAdd(t, a, "edge", AddOpts{Due: "9999-12-31"}).ID
	ok2 := mustAdd(t, a, "ok too", AddOpts{Due: "2026-07-02"}).ID
	edge2 := mustAdd(t, a, "edge too", AddOpts{Due: "9999-12-31"}).ID
	shift := SetWrite(SetOpts{DueShift: ptr("+30d")})

	pv, err := a.PreviewWrite(shift, []string{ok1, undated, edge1, ok2})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Result != nil || len(pv.Refusals) != 2 {
		t.Fatalf("want two refusals and no result, got %+v", pv)
	}
	if r := pv.Refusals[0]; !slices.Equal(r.IDs, []string{undated}) || !strings.Contains(r.Err.Msg, "carry no due") {
		t.Errorf("first refusal %v %q", r.IDs, r.Err.Msg)
	}
	if r := pv.Refusals[1]; !slices.Equal(r.IDs, []string{edge1}) || !strings.Contains(r.Err.Msg, "year 10000") {
		t.Errorf("second refusal %v %q", r.IDs, r.Err.Msg)
	}

	pv, err = a.PreviewWrite(shift, []string{ok1, edge1, edge2})
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Refusals) != 1 || !slices.Equal(pv.Refusals[0].IDs, []string{edge1, edge2}) {
		t.Fatalf("one reason met once per row should merge, got %+v", pv.Refusals)
	}

	// Not about a row: the error itself, on the first pass.
	if pv, err := a.PreviewWrite(SetWrite(SetOpts{Status: ptr("nope")}), []string{ok1, ok2}); err == nil {
		t.Errorf("an unknown lane names no row and must come back as the error, got %+v", pv)
	}
	if _, err := a.PreviewWrite(DoneWrite(nil), []string{ok1, "t-zzzzz"}); core.AsError(err) == nil || core.AsError(err).Code != core.CodeNotFound {
		t.Errorf("a miss is exit 1, not a refusal: %v", err)
	}
}

// The fork's fields, classified: a field added to App fails here until it is
// placed, and a zeroed one must not reach the fork.
func TestPreviewForkFieldsClassified(t *testing.T) {
	replaced := []string{"Store", "Clock", "Sessions"}
	copied := []string{"Cfg", "Dir", "Warnings", "Loc", "DefaultLabel", "DefaultRepo", "AutoFilter", "ScopeWarnings", "BoardRepos", "Source", "Self", "Session", "sleep"}
	zeroed := []string{"AutoCommit", "sessionRead", "sessionSelf", "sessionSelfOK", "sessionOthers", "sessionRepos", "sessionWarn", "sessionNotes", "notes", "bodiesTouched", "preWrite", "postWrite", "preEpics", "postEpics", "epicsWritten"}

	a := newApp()
	a.AutoCommit, a.DefaultRepo, a.BoardRepos = true, "o/r", []string{"o/r"}
	armGuard(t, a, time.Hour)
	mustAdd(t, a, "dirty the per-process state", AddOpts{Repos: []string{"o/glyph"}})
	a.note("queued")
	fork := a.previewFork()
	if _, ok := fork.Store.(*previewStore); !ok {
		t.Fatalf("fork store is %T", fork.Store)
	}

	pv, fv := reflect.ValueOf(a).Elem(), reflect.ValueOf(fork).Elem()
	for i := range pv.NumField() {
		f := pv.Type().Field(i)
		switch {
		case slices.Contains(replaced, f.Name):
		case slices.Contains(copied, f.Name):
			if f.IsExported() && !reflect.DeepEqual(pv.Field(i).Interface(), fv.Field(i).Interface()) {
				t.Errorf("%s was not copied", f.Name)
			}
		case slices.Contains(zeroed, f.Name):
			if !fv.Field(i).IsZero() {
				t.Errorf("%s reached the fork", f.Name)
			}
		default:
			t.Errorf("App.%s is not classified for the preview fork (previewFork / forkOnto)", f.Name)
		}
	}
}

// The port, classified: a method added to Store fails here until it is a
// read, an absorbed write or a refused one — and every refused one does
// refuse, as an internal error, touching nothing.
func TestPreviewStorePortClassified(t *testing.T) {
	class := map[string]string{
		"Load": "read", "BoardVersion": "read", "LoadMeta": "read", "Writable": "read",
		"LoadBody": "read", "BodyExists": "read", "ListBodyIDs": "read", "ListTaskIDs": "read",
		"ListAssets": "read", "LoadAsset": "read", "NextID": "read", "LoadRepo": "read",
		"ListRepos": "read", "LoadEpic": "read", "LoadEpics": "read", "ListEpicIDs": "read",
		"StaleEpicShards": "read", "StaleRepoShards": "read", "NextEpicID": "read", "BodyFile": "read",
		"Save": "absorbed", "SaveBody": "absorbed", "SaveBodies": "absorbed",
		"SetBoardVersion": "refused", "PruneMetaExtras": "refused", "SaveAsset": "refused",
		"SaveAssetRaw": "refused", "DeleteAsset": "refused", "SaveRepo": "refused",
		"SaveEpic": "refused", "DeleteEpic": "refused", "DeleteBody": "refused",
	}
	port := reflect.TypeFor[Store]()
	for i := range port.NumMethod() {
		if _, ok := class[port.Method(i).Name]; !ok {
			t.Errorf("Store.%s is not classified for previewStore", port.Method(i).Name)
		}
	}
	for name := range class {
		if _, ok := port.MethodByName(name); !ok {
			t.Errorf("classified %s is no longer a Store method", name)
		}
	}

	a := newApp()
	mustAdd(t, a, "kept", AddOpts{})
	before := storeBytes(t, a)
	ps := reflect.ValueOf(newPreviewStore(a.Store))
	for name, c := range class {
		if c != "refused" {
			continue
		}
		m := ps.MethodByName(name)
		args := make([]reflect.Value, m.Type().NumIn())
		for j := range args {
			in := m.Type().In(j)
			if in.Kind() == reflect.Pointer {
				args[j] = reflect.New(in.Elem())
			} else {
				args[j] = reflect.Zero(in)
			}
		}
		outs := m.Call(args)
		err, _ := outs[len(outs)-1].Interface().(error)
		if ce := core.AsError(err); ce == nil || ce.Code != core.CodeInternal {
			t.Errorf("%s: want an internal refusal, got %v", name, err)
		}
	}
	if storeBytes(t, a) != before {
		t.Error("a refused method reached the real store")
	}
}

// Save refuses what fsstore.Save refuses, through the one shared prelude.
func TestPreviewStoreSaveRefusesLikeFsstore(t *testing.T) {
	a := newFSApp(t)
	real := a.Store
	ps := newPreviewStore(real)
	dup := func() *core.Index {
		return &core.Index{Tasks: []core.Task{{ID: "t-0001", Title: "a"}, {ID: "t-0001", Title: "b"}}}
	}
	same := func(what string, got, want error) {
		t.Helper()
		g, w := core.AsError(got), core.AsError(want)
		if g == nil || w == nil || g.Code != w.Code || g.Kind != w.Kind || g.Msg != w.Msg {
			t.Errorf("%s: preview %v, fsstore %v", what, got, want)
		}
	}
	same("duplicate ids", ps.Save(dup()), real.Save(dup()))

	if err := real.SetBoardVersion(core.SchemaVersion - 1); err != nil {
		t.Fatal(err)
	}
	idx := func() *core.Index { return &core.Index{Tasks: []core.Task{{ID: "t-0002", Title: "c"}}} }
	same("read-only board: Save", ps.Save(idx()), real.Save(idx()))
	same("read-only board: SaveBody", ps.SaveBody("t-0002", "x"), real.SaveBody("t-0002", "x"))
	bodies := map[string]string{"t-0002": "x"}
	same("read-only board: SaveBodies", ps.SaveBodies(bodies), real.SaveBodies(bodies))
}

// Read-your-writes, with nothing reaching the real store: a later read in the
// same pass sees what an earlier write staged, and reset drops it.
func TestPreviewStoreReadsItsOwnWrites(t *testing.T) {
	a := newApp()
	kept := mustAdd(t, a, "kept", AddOpts{}).ID
	before := storeBytes(t, a)
	ps := newPreviewStore(a.Store)
	idx, err := ps.Load()
	if err != nil {
		t.Fatal(err)
	}
	idx.Tasks[0].Labels = []string{"b", "a", "b"}
	if err := ps.Save(idx); err != nil {
		t.Fatal(err)
	}
	if got := idx.Tasks[0].Labels; !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("Save did not canonicalize the caller's index: %v", got)
	}
	if err := ps.SaveBody(kept, "one"); err != nil {
		t.Fatal(err)
	}
	if err := ps.SaveBodies(map[string]string{"t-new": "two"}); err != nil {
		t.Fatal(err)
	}
	again, err := ps.Load()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := core.MarshalTask(&again.Tasks[0])
	if seen, ok := again.Seen(kept); !ok || !bytes.Equal(seen, data) {
		t.Error("Load after Save lost Seen")
	}
	if !slices.Equal(again.Tasks[0].Labels, []string{"a", "b"}) {
		t.Errorf("Load after Save reads %v", again.Tasks[0].Labels)
	}
	if b, _ := ps.LoadBody(kept); b != "one" || !ps.BodyExists("t-new") {
		t.Errorf("bodies not read back: %q", b)
	}
	if storeBytes(t, a) != before || a.Store.BodyExists("t-new") {
		t.Fatal("an absorbed write reached the real store")
	}
	ps.reset()
	if again, _ := ps.Load(); len(again.Tasks[0].Labels) != 0 || ps.BodyExists("t-new") {
		t.Error("reset kept the last pass's writes")
	}
}
