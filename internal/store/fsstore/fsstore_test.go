package fsstore

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

var lanes = []string{"inbox", "backlog", "ready", "in-progress", "done", "icebox"}

func newStore(t *testing.T) *Store {
	t.Helper()
	return New(filepath.Join(t.TempDir(), ".furrow"), lanes, "t-", "e-", 5)
}

// mkTask builds a minimal well-formed task at a fixed time.
func mkTask(id, title, lane string, prio int) core.Task {
	now := time.Date(2026, 6, 25, 0, 0, 0, 0, time.UTC)
	return core.Task{ID: id, Title: title, Lane: lane, Priority: prio,
		Created: now, Updated: now}
}

// A fresh store (no meta.json, no tasks/) loads an empty, well-formed index so
// `furrow add` works day one.
func TestLoadFreshIsEmpty(t *testing.T) {
	s := newStore(t)
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Tasks) != 0 {
		t.Errorf("fresh store should load an empty index, got %+v", idx)
	}
	if v, err := s.BoardVersion(); err != nil || v != 0 {
		t.Errorf("a fresh store declares no version yet (0 = no meta.json), got %d, %v", v, err)
	}
}

// Save writes one shard per task under tasks/<id>.json — byte-identical to
// MarshalTask — plus a meta.json carrying the board-wide schema version, and it
// writes NO index.json (that monolith is abolished).
func TestSaveWritesShardsAndMeta(t *testing.T) {
	s := newStore(t)
	a := mkTask("t-0001", "畝", "ready", 100)
	b := mkTask("t-0002", "second", "in-progress", 110)
	if err := s.Save(&core.Index{Tasks: []core.Task{a, b}}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(s.root, "index.json")); !os.IsNotExist(err) {
		t.Errorf("index.json must not exist under the sharded store (stat err = %v)", err)
	}

	wantMeta, _ := core.MarshalMeta(&core.Meta{SchemaVersion: core.SchemaVersion})
	gotMeta, err := os.ReadFile(filepath.Join(s.root, "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	if !bytes.Equal(gotMeta, wantMeta) {
		t.Errorf("meta.json bytes\n got %s\nwant %s", gotMeta, wantMeta)
	}

	// each shard equals MarshalTask's bytes (hand-edit == furrow write).
	for _, task := range []core.Task{a, b} {
		tt := task
		want, _ := core.MarshalTask(&tt)
		got, err := os.ReadFile(filepath.Join(s.root, "tasks", task.ID+".json"))
		if err != nil {
			t.Fatalf("read shard %s: %v", task.ID, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("shard %s bytes != MarshalTask\n got %s\nwant %s", task.ID, got, want)
		}
	}
}

// Load folds every tasks/<id>.json shard back into one in-memory index.
func TestLoadFoldsShards(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{
		mkTask("t-0002", "b", "ready", 110),
		mkTask("t-0001", "a", "ready", 100),
	}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 2 || !got.Has("t-0001") || !got.Has("t-0002") {
		t.Errorf("Load did not fold both shards: %+v", got)
	}
}

// A no-op Save rewrites nothing: re-saving an untouched board leaves every shard
// (and meta.json) byte-for-byte on disk, so git sees zero churn. We prove it by
// stamping an old mtime and asserting Save left it untouched.
func TestSaveDirtyOnlyNoChurn(t *testing.T) {
	s := newStore(t)
	idx := &core.Index{Tasks: []core.Task{mkTask("t-0001", "a", "ready", 100)}}
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(s.root, "tasks", "t-0001.json")
	meta := filepath.Join(s.root, "meta.json")
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{shard, meta} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	again, _ := s.Load()
	if err := s.Save(again); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{shard, meta} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().Equal(past) {
			t.Errorf("no-op Save rewrote %s (mtime moved to %v) — that is churn", filepath.Base(p), fi.ModTime())
		}
	}
}

// A changed task rewrites only its own shard; unrelated shards are left alone.
func TestSaveRewritesOnlyChanged(t *testing.T) {
	s := newStore(t)
	idx := &core.Index{Tasks: []core.Task{
		mkTask("t-0001", "a", "ready", 100),
		mkTask("t-0002", "b", "ready", 110),
	}}
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	p1 := filepath.Join(s.root, "tasks", "t-0001.json")
	p2 := filepath.Join(s.root, "tasks", "t-0002.json")
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{p1, p2} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	next, _ := s.Load()
	tk, _ := next.Find("t-0001")
	tk.Title = "a changed"
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}

	fi1, _ := os.Stat(p1)
	fi2, _ := os.Stat(p2)
	if fi1.ModTime().Equal(past) {
		t.Error("changed shard t-0001 was NOT rewritten")
	}
	if !fi2.ModTime().Equal(past) {
		t.Error("untouched shard t-0002 was rewritten (churn)")
	}
}

// A task dropped from the index has its shard deleted on the next Save, and
// Load no longer sees it.
func TestSaveDeletesRemovedShard(t *testing.T) {
	s := newStore(t)
	idx := &core.Index{Tasks: []core.Task{
		mkTask("t-0001", "a", "ready", 100),
		mkTask("t-0002", "b", "ready", 110),
	}}
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	idx.Remove("t-0002")
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "tasks", "t-0002.json")); !os.IsNotExist(err) {
		t.Errorf("removed task's shard should be deleted (stat err = %v)", err)
	}
	got, _ := s.Load()
	if got.Has("t-0002") {
		t.Error("removed task should be gone from a re-loaded index")
	}
}

// Ten goroutines stand in for ten `furrow add` processes on one board: every
// one Loads before any Saves (the barrier), then each appends its own task and
// Saves. Every shard must survive — the sweep that deleted "shards not in my
// index" left ZERO of ten here (t-msqv) — and the run is -race clean because
// the store itself stays stateless: what an index has met rides on the index.
func TestConcurrentAddsKeepEveryShard(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-pre01", "pre", "ready", 100)}}); err != nil {
		t.Fatal(err)
	}
	const n = 10
	loaded := make(chan *core.Index, n)
	go_ := make(chan struct{})
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			idx, err := s.Load()
			if err != nil {
				errs <- err
				loaded <- nil
				return
			}
			loaded <- idx
			<-go_
			idx.Add(mkTask(fmt.Sprintf("t-par%02d", i), fmt.Sprintf("z%d", i), "ready", 110))
			errs <- s.Save(idx)
		}(i)
	}
	for i := 0; i < n; i++ {
		<-loaded
	}
	close(go_)
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	ids, err := s.ListTaskIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != n+1 {
		t.Fatalf("%d concurrent adds left %d shards, want %d: %v", n, len(ids), n+1, ids)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != n+1 {
		t.Fatalf("Load folds %d tasks, want %d", len(got.Tasks), n+1)
	}
}

// ListTaskIDs returns the id of every tasks/<id>.json, sorted, for lint.
func TestListTaskIDs(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{
		mkTask("t-0002", "b", "ready", 110),
		mkTask("t-0001", "a", "ready", 100),
	}}); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ListTaskIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "t-0001" || ids[1] != "t-0002" {
		t.Errorf("ListTaskIDs = %v, want [t-0001 t-0002]", ids)
	}
	// a fresh store (no tasks/) returns no ids, no error.
	fresh := newStore(t)
	if ids, err := fresh.ListTaskIDs(); err != nil || len(ids) != 0 {
		t.Errorf("fresh ListTaskIDs = %v, %v", ids, err)
	}
}

func TestAtomicWriteLeavesNoTemp(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-0001", "a", "ready", 100)}}); err != nil {
		t.Fatal(err)
	}
	// no ".tmp-*" leftovers in tasks/ or the root.
	for _, dir := range []string{s.root, filepath.Join(s.root, "tasks")} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if len(e.Name()) >= 4 && e.Name()[:4] == ".tmp" {
				t.Errorf("atomic write left a temp file: %s/%s", dir, e.Name())
			}
		}
	}
}

func TestBodyLazyAndExists(t *testing.T) {
	s := newStore(t)
	if got, _ := s.LoadBody("t-0001"); got != "" {
		t.Errorf("absent body should read empty, got %q", got)
	}
	if s.BodyExists("t-0001") {
		t.Error("absent body should not exist")
	}
	if err := s.SaveBody("t-0001", "# hello\n"); err != nil {
		t.Fatal(err)
	}
	if !s.BodyExists("t-0001") {
		t.Error("body should exist after save")
	}
	if got, _ := s.LoadBody("t-0001"); got != "# hello\n" {
		t.Errorf("body round-trip wrong: %q", got)
	}

	ids, err := s.ListBodyIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "t-0001" {
		t.Errorf("ListBodyIDs = %v", ids)
	}

	if err := s.DeleteBody("t-0001"); err != nil {
		t.Fatal(err)
	}
	if s.BodyExists("t-0001") {
		t.Error("body should be gone after delete")
	}
}

func TestNextIDRandom(t *testing.T) {
	// Production id shape: prefix + 5 Crockford-base32 chars, and no legacy
	// counter file. NextID is a *raw* random draw with no internal dedup, so
	// uniqueness of *persisted* ids is the app layer's job
	// (App.uniqueIDExcluding redraws on a clash with a hot or archived id — see
	// internal/app TestAddGeneratesUniqueRandomIDs /
	// TestAddManyGeneratesUniqueIDs), and the byte->alphabet mapping is pinned in
	// core.TestRandomIDSuffix. This test pins what the *store* owns.
	s := newStore(t)
	re := regexp.MustCompile(`^t-[0-9a-z]{5}$`)
	id, err := s.NextID()
	if err != nil {
		t.Fatal(err)
	}
	if !re.MatchString(id) {
		t.Fatalf("id %q does not match the random id pattern", id)
	}
	// the legacy counter file is gone: NextID must not create .furrow/seq.
	if _, err := os.Stat(filepath.Join(s.root, "seq")); !os.IsNotExist(err) {
		t.Errorf("NextID must not create .furrow/seq (stat err = %v)", err)
	}

	// NextID is high-entropy and stateless: repeated draws are independent random
	// values, not a constant or a counter. We assert this with a strict
	// no-duplicate check — but only where that assertion is honest. A *raw* batch
	// can collide by the birthday bound: at the 5-char production width the space
	// is only 32^5 ≈ 3.4e7, so 64 draws collide with p ≈ 6e-5 — the CI flake this
	// de-flakes (t-09ca). A wide suffix makes the birthday collision
	// astronomically improbable (32^24 ≈ 1.3e36, so 1000 draws collide with
	// p ≈ 4e-31), so a duplicate at this width means NextID is genuinely broken
	// (constant/low-entropy), not unlucky.
	wide := New(filepath.Join(t.TempDir(), ".furrow"), lanes, "t-", "e-", 24)
	wideRe := regexp.MustCompile(`^t-[0-9a-z]{24}$`)
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id, err := wide.NextID()
		if err != nil {
			t.Fatal(err)
		}
		if !wideRe.MatchString(id) {
			t.Fatalf("id %q does not match the random id pattern", id)
		}
		if seen[id] {
			t.Fatalf("NextID returned a duplicate within a batch: %q", id)
		}
		seen[id] = true
	}
}

func TestSaveAssetRoundTripAndDedup(t *testing.T) {
	s := newStore(t)
	assetPath := func(name string) string { return filepath.Join(s.root, "bodies", "assets", name) }
	img := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}

	name, err := s.SaveAsset("t-0001", "shot.png", img)
	if err != nil {
		t.Fatal(err)
	}
	if name != "t-0001-shot.png" {
		t.Fatalf("first asset name = %q, want t-0001-shot.png", name)
	}
	got, err := os.ReadFile(assetPath(name))
	if err != nil {
		t.Fatalf("asset not written: %v", err)
	}
	if !bytes.Equal(got, img) {
		t.Errorf("asset bytes round-trip wrong: %v", got)
	}

	// A second attach of the same source name must not overwrite: it gets a
	// numeric suffix, and the original survives.
	img2 := []byte("second")
	name2, err := s.SaveAsset("t-0001", "shot.png", img2)
	if err != nil {
		t.Fatal(err)
	}
	if name2 != "t-0001-shot-2.png" {
		t.Fatalf("second asset name = %q, want t-0001-shot-2.png", name2)
	}
	if got, _ := os.ReadFile(assetPath("t-0001-shot.png")); !bytes.Equal(got, img) {
		t.Error("first asset was clobbered by the second attach")
	}
	if got, _ := os.ReadFile(assetPath(name2)); !bytes.Equal(got, img2) {
		t.Error("second asset content wrong")
	}

	// The source name is sanitized for the on-disk file.
	spaced, err := s.SaveAsset("t-0002", "my clip.mp4", []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	if spaced != "t-0002-my-clip.mp4" {
		t.Errorf("sanitized name = %q, want t-0002-my-clip.mp4", spaced)
	}
}

func TestListAssets(t *testing.T) {
	s := newStore(t)

	// A store with no bodies/assets/ dir yet reports no assets, not an error,
	// so lint works on a fresh board.
	if got, err := s.ListAssets(); err != nil || got != nil {
		t.Fatalf("fresh store: got %+v err %v, want nil,nil", got, err)
	}

	if _, err := s.SaveAsset("t-0001", "b.png", []byte("bb")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveAsset("t-0001", "a.png", []byte("aaaa")); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListAssets()
	if err != nil {
		t.Fatal(err)
	}
	want := []core.AssetInfo{
		{Name: "t-0001-a.png", Size: 4},
		{Name: "t-0001-b.png", Size: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("ListAssets = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ListAssets[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Two shard FILES carrying the same inner id (a hand-copied shard, a merge
// landing a renamed one) used to lose a task on the next ordinary write: Save
// keyed both to one path, the last writer won, and the stale-shard sweep
// deleted the other file — all at exit 0. Save must refuse instead and leave
// every byte on disk exactly as it found it.
func TestSaveRefusesDuplicateIDs(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-orig1", "original", "inbox", 100)}}); err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(s.taskPath("t-orig1"))
	if err != nil {
		t.Fatal(err)
	}
	clone := bytes.Replace(orig, []byte("original"), []byte("CLONE"), 1)
	stray := filepath.Join(s.tasksDir(), "t-zzzzz.json")
	if err := os.WriteFile(stray, clone, 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := s.Load()
	if err != nil {
		t.Fatalf("a duplicate-id board must stay READABLE (lint/show diagnose it): %v", err)
	}
	if len(idx.Tasks) != 2 {
		t.Fatalf("loaded %d tasks, want both copies of t-orig1", len(idx.Tasks))
	}

	idx.Tasks = append(idx.Tasks, mkTask("t-newer", "another", "inbox", 110))
	saveErr := s.Save(idx)
	var fe *core.Error
	if !errors.As(saveErr, &fe) || fe.Kind != core.KindValidation || fe.Subject != "t-orig1" {
		t.Fatalf("Save = %v, want a validation refusal about t-orig1", saveErr)
	}

	for path, want := range map[string][]byte{s.taskPath("t-orig1"): orig, stray: clone} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s must survive the refused write: %v", path, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s changed across a refused write", path)
		}
	}
	if _, err := os.Stat(s.taskPath("t-newer")); !os.IsNotExist(err) {
		t.Errorf("the refused write must not have created t-newer's shard")
	}
}

// A shard with no id loads, so that lint can name it, and no Save writes while
// the index holds it. Save files a task under its id: this one went to
// tasks/.json on the next write of ANY task and its own shard was swept, which
// left its body under a name no task had — one `furrow add` of another task,
// exit 0 (t-ayx8). The refusal names the shard to repair.
func TestSaveRefusesATaskShardWithNoID(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{
		mkTask("t-keeps", "keeps its id", "inbox", 100),
		mkTask("t-loses", "loses its id", "inbox", 110),
	}}); err != nil {
		t.Fatal(err)
	}
	shard, err := os.ReadFile(s.taskPath("t-loses"))
	if err != nil {
		t.Fatal(err)
	}
	noID := bytes.Replace(shard, []byte("  \"id\": \"t-loses\",\n"), nil, 1)
	if bytes.Equal(noID, shard) {
		t.Fatalf("the shard has no id line to drop:\n%s", shard)
	}
	if err := os.WriteFile(s.taskPath("t-loses"), noID, 0o644); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(s.taskPath("t-keeps"))
	if err != nil {
		t.Fatal(err)
	}

	idx, err := s.Load()
	if err != nil {
		t.Fatalf("a board with an id-less shard must stay READABLE (lint/show diagnose it): %v", err)
	}
	if len(idx.Tasks) != 2 {
		t.Fatalf("loaded %d tasks, want both shards", len(idx.Tasks))
	}

	idx.Tasks = append(idx.Tasks, mkTask("t-newer", "another", "inbox", 120))
	saveErr := s.Save(idx)
	var fe *core.Error
	if !errors.As(saveErr, &fe) || fe.Kind != core.KindValidation || fe.Code != core.CodeValidation || fe.Subject != "t-loses" {
		t.Fatalf("Save = %v, want a validation refusal about t-loses", saveErr)
	}
	if strings.Contains(fe.Msg, "furrow lint") {
		t.Errorf("the refusal points at lint, which an older board refuses to read: %s", fe.Msg)
	}
	for _, want := range []string{"task shard with no id: tasks/t-loses.json", "nothing was written"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the refusal does not say %q: %s", want, fe.Msg)
		}
	}

	for path, want := range map[string][]byte{s.taskPath("t-keeps"): kept, s.taskPath("t-loses"): noID} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s must survive the refused write: %v", path, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s changed across a refused write", path)
		}
	}
	for _, id := range []string{"", "t-newer"} {
		if _, err := os.Stat(s.taskPath(id)); !os.IsNotExist(err) {
			t.Errorf("the refused write left %s behind", s.taskPath(id))
		}
	}
}

// A shard whose id names a path is not "repaired" under that id: Save joined
// the id into the path, so a shard holding `../escaped` was written to
// <store>/escaped.json and removed from tasks/ by the next write of any task,
// at exit 0, and no load read it again (t-ayx8).
func TestSaveRefusesATaskShardWhoseIDNamesAPath(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-odd00", "odd id", "inbox", 100)}}); err != nil {
		t.Fatal(err)
	}
	shard, err := os.ReadFile(s.taskPath("t-odd00"))
	if err != nil {
		t.Fatal(err)
	}
	odd := bytes.Replace(shard, []byte(`"id": "t-odd00"`), []byte(`"id": "../escaped"`), 1)
	if bytes.Equal(odd, shard) {
		t.Fatalf("the shard has no id to replace:\n%s", shard)
	}
	if err := os.WriteFile(s.taskPath("t-odd00"), odd, 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	idx.Tasks = append(idx.Tasks, mkTask("t-newer", "another", "inbox", 110))
	saveErr := s.Save(idx)
	var fe *core.Error
	if !errors.As(saveErr, &fe) || fe.Kind != core.KindValidation || fe.Subject != "t-odd00" ||
		!strings.Contains(fe.Msg, "tasks/t-odd00.json (id ../escaped)") || !strings.Contains(fe.Msg, "nothing was written") {
		t.Fatalf("Save = %v, want a validation refusal naming tasks/t-odd00.json and its id", saveErr)
	}
	if got, err := os.ReadFile(s.taskPath("t-odd00")); err != nil || !bytes.Equal(got, odd) {
		t.Errorf("the shard did not survive the refused write as it was (err %v)", err)
	}
	for _, path := range []string{filepath.Join(s.root, "escaped.json"), s.taskPath("t-newer")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the refused write left %s behind", path)
		}
	}
}

// The refusal's boundary: a misnamed shard whose id is UNIQUE keeps getting
// repaired — Save writes the task under its canonical tasks/<id>.json and the
// sweep drops the stray filename. shard-misnamed alone is restoration, not
// loss, and must not start failing.
func TestSaveRepairsMisnamedShardWithUniqueID(t *testing.T) {
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-alone", "alone", "inbox", 100)}}); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(s.tasksDir(), "t-stray.json")
	if err := os.Rename(s.taskPath("t-alone"), stray); err != nil {
		t.Fatal(err)
	}

	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Tasks) != 1 {
		t.Fatalf("loaded %d tasks, want 1", len(idx.Tasks))
	}
	if err := s.Save(idx); err != nil {
		t.Fatalf("a unique-id board must stay writable however its files are named: %v", err)
	}
	if _, err := os.Stat(s.taskPath("t-alone")); err != nil {
		t.Errorf("canonical shard not written: %v", err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Errorf("stray filename should be swept once the id lives under its canonical path")
	}
}

// On a case-folding filesystem (macOS's default) a shard spelled T-ALONE.json
// IS the file t-alone.json resolves to: Save must respell it, never treat the
// stem as a stale shard and unlink the only copy (an unrelated `add` then exited
// 0 and the task was gone — t-x3rt).
//
// bite-exempt: bites only on a case-folding filesystem (bitten by hand on
// macOS, recorded in t-x3rt); the Linux bite runner skips it, the macOS test
// job runs it for real.
func TestSaveRespellsCaseAliasedShardInsteadOfDeletingIt(t *testing.T) {
	s := newStore(t)
	if !caseFoldingFS(t, s.tasksDir()) {
		t.Skip("filesystem distinguishes case; a case alias cannot exist here")
	}
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-alone", "alone", "inbox", 100)}}); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(s.tasksDir(), "T-ALONE.json")
	if err := os.Rename(s.taskPath("t-alone"), alias); err != nil {
		t.Fatal(err)
	}
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Tasks) != 1 {
		t.Fatalf("loaded %d tasks, want 1", len(idx.Tasks))
	}
	if err := s.Save(idx); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(s.tasksDir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "t-alone.json" {
		t.Fatalf("tasks/ after Save = %v, want exactly [t-alone.json] (the shard respelled, not deleted)", names)
	}
	again, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Tasks) != 1 || again.Tasks[0].ID != "t-alone" {
		t.Fatalf("task lost: reloaded %+v", again.Tasks)
	}
}

// A respelling is two renames. A run that stopped between them left the shard
// under a name no read looks at (.tmp-respell-<id>): the task was gone from
// the board, and nothing said so. It stops under a shard's name now, so every
// read still finds the task and the next Save files it under its id (t-ayx8).
//
// bite-exempt: bites only on a case-folding filesystem (bitten by hand on
// macOS, recorded in t-ayx8); the Linux bite runner skips it, the macOS test
// job runs it for real.
func TestSaveStoppedInsideARespellingKeepsTheTask(t *testing.T) {
	s := newStore(t)
	if !caseFoldingFS(t, s.tasksDir()) {
		t.Skip("filesystem distinguishes case; a case alias cannot exist here")
	}
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-alone", "alone", "inbox", 100)}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(s.taskPath("t-alone"), filepath.Join(s.tasksDir(), "T-ALONE.json")); err != nil {
		t.Fatal(err)
	}
	idx, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The second file the respelling reaches is the id's own path, which the
	// second rename is about to fill.
	stopped, err := killAt(s, 2, func() error { return s.Save(idx) })
	if !stopped {
		t.Fatalf("the save did not stop between the two renames of the respelling (err %v)", err)
	}

	next, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Tasks) != 1 || next.Tasks[0].ID != "t-alone" {
		t.Fatalf("after the stop the board reads %+v, want the one task t-alone", next.Tasks)
	}
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(s.tasksDir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "t-alone.json" {
		t.Fatalf("tasks/ after the next Save = %v, want exactly [t-alone.json]", names)
	}
}

// caseFoldingFS reports whether dir's filesystem resolves two spellings of a
// name to one file (the only way a case alias of a shard can exist).
func caseFoldingFS(t *testing.T, dir string) bool {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, ".casefold-probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	lower, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	upper, err := os.Stat(filepath.Join(dir, ".CASEFOLD-PROBE"))
	return err == nil && os.SameFile(lower, upper)
}

// SaveBodies stages every body before renaming any: a body the batch cannot
// stage (here an id under a directory that does not exist, sorted last so two
// bodies are already staged) leaves the others' files exactly as they were and
// no .tmp-* behind — the all-or-nothing a `done <id>... --note` relies on.
func TestSaveBodiesStagesAllBeforeRenamingAny(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"t-aaaaa", "t-bbbbb"} {
		if err := s.SaveBody(id, "old "+id+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	err := s.SaveBodies(map[string]string{
		"t-aaaaa":       "new a\n",
		"t-bbbbb":       "new b\n",
		"missing/t-ccc": "unwritable\n",
	})
	if err == nil {
		t.Fatal("a batch with an unstageable body must fail")
	}
	for _, id := range []string{"t-aaaaa", "t-bbbbb"} {
		got, _ := s.LoadBody(id)
		if got != "old "+id+"\n" {
			t.Errorf("%s was rewritten by a batch that failed: %q", id, got)
		}
	}
	entries, _ := os.ReadDir(s.bodiesDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("staged temp left behind: %s", e.Name())
		}
	}

	if err := s.SaveBodies(map[string]string{"t-aaaaa": "new a\n", "t-bbbbb": "new b\n"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.LoadBody("t-bbbbb"); got != "new b\n" {
		t.Errorf("a clean batch must land every body, got %q", got)
	}
}

// WriteFileAtomic is the tmp+rename write for the store's sibling files
// (config.toml and friends): the content lands whole and no temp is left.
func TestWriteFileAtomicLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := WriteFileAtomic(path, []byte("mode = \"standalone\"\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "mode = \"standalone\"\n" {
		t.Errorf("content = %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("dir holds %d entries, want the file alone (no temp)", len(entries))
	}
}

// A crashed write's staging file under bodies/assets/ is not an asset: listed,
// it was lint's orphan-asset and sync's machine path — committed (t-rns9).
func TestListAssetsSkipsStagingFiles(t *testing.T) {
	s := newStore(t)
	if _, err := s.SaveAsset("t-0001", "shot.png", []byte("png")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.assetsDir(), ".tmp-crashed"), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	assets, err := s.ListAssets()
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 1 || assets[0].Name != "t-0001-shot.png" {
		t.Errorf("ListAssets = %+v, want the one real asset", assets)
	}
}

// A staged file lands 0644 (CreateTemp's 0600 used to ride the rename, so a
// board shared between users was unreadable), and a file being replaced keeps
// the mode it has.
func TestStagedFilesCarryAReadableMode(t *testing.T) {
	s := newStore(t)
	if err := s.SaveBody("t-0001", "one\n"); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.root, "bodies", "t-0001.md")
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
		t.Errorf("new body mode = %o, want 644", fi.Mode().Perm())
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBody("t-0001", "two\n"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o640 {
		t.Errorf("replaced body mode = %o, want the 640 it had", fi.Mode().Perm())
	}
}

// A path that is a symlink is written THROUGH: the link survives and its
// target carries the bytes. A rename over the link itself turned a
// home-manager-managed config.toml into a detached regular file (t-9e0x).
func TestWriteFileAtomicWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.toml")
	link := filepath.Join(dir, "link.toml")
	if err := os.WriteFile(target, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := WriteFileAtomic(link, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced by a regular file (mode %v, err %v)", fi.Mode(), err)
	}
	if got, _ := os.ReadFile(target); string(got) != "new\n" {
		t.Fatalf("target = %q, want the new bytes", got)
	}
}
