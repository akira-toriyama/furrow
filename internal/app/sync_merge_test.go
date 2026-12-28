package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// The t-v1fg repro, end to end against real git: the task-lane bot closes a
// task (lane / closed / updated) and, a second later, a session ticks the
// same task's checklist (checklist / updated). Every write advances `updated`,
// so the two shards conflict textually on that one line and the session's
// sync used to abort — stalling every later push from that checkout. Sync
// must merge the two at the field grain and push.

// mergeClones seeds one shared task with a checklist on A, pushed and pulled
// into B, and returns the two boards under fixed clocks one second apart.
func mergeClones(t *testing.T) (git, cloneA, cloneB, id string, t1, t2 time.Time) {
	t.Helper()
	git, cloneA, cloneB = setupClones(t)
	t1 = time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
	t2 = t1.Add(time.Second)

	a := openBoard(t, cloneA)
	shared, err := a.Add("shared", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddCheck(shared.ID, "step"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	return git, cloneA, cloneB, shared.ID, t1, t2
}

func boardAt(t *testing.T, dir string, now time.Time) *App {
	t.Helper()
	a := openBoard(t, dir)
	a.Clock = &fixedClock{t: now}
	return a
}

func shardBytes(t *testing.T, dir, id string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, DirName, "tasks", id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A conflict on a file that is no shard — config.toml edited on both sides —
// is not the resolver's to merge: sync reports sync-conflict with that path,
// and the aborted rebase leaves the local edit in place.
func TestSyncReportsANonShardConflictWithItsPath(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB := setupClones(t)
	appendConfig := func(dir, line string) {
		t.Helper()
		p := filepath.Join(dir, DirName, "config.toml")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, append(data, []byte(line)...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	appendConfig(cloneA, "\n# edited on A\n")
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	appendConfig(cloneB, "\n# edited on B\n")
	_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("a non-shard conflict must be a sync-conflict, got %v", err)
	}
	d, _ := fe.Details.(map[string]any)
	if paths, _ := d["paths"].([]string); len(paths) != 1 || paths[0] != DirName+"/config.toml" {
		t.Errorf("details.paths = %v, want the non-shard path alone", d["paths"])
	}
	if _, ok := d["fields"]; ok {
		t.Errorf("a non-shard conflict has no disputed fields to name: %v", d["fields"])
	}
	data, err := os.ReadFile(filepath.Join(cloneB, DirName, "config.toml"))
	if err != nil || !strings.Contains(string(data), "# edited on B") || strings.Contains(string(data), "<<<<<<<") {
		t.Errorf("the aborted rebase must restore B's own edit, got:\n%s (%v)", data, err)
	}
}

func TestSyncMergesShardsWrittenInDifferentFields(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id, t1, t2 := mergeClones(t)

	// The bot closes the task on A and pushes; the session ticks the checklist
	// on B one second later and syncs into the collision.
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		var details any
		if fe := core.AsError(err); fe != nil {
			details = fe.Details
		}
		t.Fatalf("disjoint shard writes must merge, not conflict: %v (details %v)", err, details)
	}
	shardPath := ".furrow/tasks/" + id + ".json"
	if !p.Pushed || p.Conflict || !p.Complete {
		t.Errorf("progress = %+v; want pushed=true conflict=false complete=true", p)
	}
	if len(p.MergedShards) != 1 || p.MergedShards[0] != shardPath {
		t.Errorf("merged_shards = %v; want [%s]", p.MergedShards, shardPath)
	}
	// The pull brought the bot's close in — the incoming report must say so.
	var closed bool
	for _, c := range p.Incoming {
		if c.ID == id && c.Kind == incomingClosed {
			closed = true
		}
	}
	if !closed {
		t.Errorf("incoming = %+v; want %s reported closed", p.Incoming, id)
	}

	tk, _, err := openBoard(t, cloneB).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Lane != "done" || tk.Closed == nil || !tk.Closed.Equal(t1) {
		t.Errorf("the bot's close was lost: lane=%q closed=%v", tk.Lane, tk.Closed)
	}
	if len(tk.Checklist) != 1 || !tk.Checklist[0].Done {
		t.Errorf("the session's tick was lost: %+v", tk.Checklist)
	}
	if !tk.Updated.Equal(t2) {
		t.Errorf("updated = %v; want the later stamp %v", tk.Updated, t2)
	}

	// What landed on disk is a canonical shard: re-marshalling it is a no-op.
	onDisk := shardBytes(t, cloneB, id)
	again, err := core.MarshalTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, again) {
		t.Errorf("merged shard is not in canonical form:\n%s", onDisk)
	}
	if bytes.Contains(onDisk, []byte("<<<<<<<")) {
		t.Errorf("merged shard carries conflict markers:\n%s", onDisk)
	}

	// A pulls the merge and the two clones agree byte for byte.
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(shardBytes(t, cloneA, id), onDisk) {
		t.Errorf("clones diverge after the merge:\nA: %s\nB: %s", shardBytes(t, cloneA, id), onDisk)
	}
}

// Several unpushed local commits touching the same shard stop the rebase once
// per commit; the resolver finishes every stop and reports the shard once.
func TestSyncMergesAcrossSeveralLocalCommits(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)

	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}

	// B: two separate commits, each advancing `updated` on the same shard.
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "tick")
	three := 3
	if _, err := edit(boardAt(t, cloneB, t2.Add(time.Second)), id, SetOpts{Value: &three}); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "value")

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("two local commits on one shard must both merge: %v", err)
	}
	if !p.Pushed || p.Committed || len(p.MergedShards) != 1 {
		t.Errorf("progress = %+v; want pushed=true committed=false and the shard merged once", p)
	}
	tk, _, err := openBoard(t, cloneB).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Lane != "done" || !tk.Checklist[0].Done || tk.Value == nil || *tk.Value != 3 {
		t.Errorf("a side was lost across the stops: %+v", tk)
	}
	if !tk.Updated.Equal(t2.Add(time.Second)) {
		t.Errorf("updated = %v; want the latest stamp", tk.Updated)
	}
	if strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")) != "" {
		t.Errorf("board must be clean after the merged rebase:\n%s", gittest.RunGit(t, git, cloneB, "status", "--porcelain"))
	}
}

// Both sides made the SAME change, the local one stamped earlier: the merge
// equals the upstream, so the replayed commit is empty and must be skipped,
// not refused by `rebase --continue`.
func TestSyncSkipsLocalCommitTheUpstreamAlreadyCarries(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	three := 3
	if _, err := edit(boardAt(t, cloneA, t2), id, SetOpts{Value: &three}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := edit(boardAt(t, cloneB, t1), id, SetOpts{Value: &three}); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("a local commit the upstream subsumes must be skipped, not fail: %v", err)
	}
	if !p.Pushed || p.Conflict {
		t.Errorf("progress = %+v; want pushed=true conflict=false", p)
	}
	tk, _, err := openBoard(t, cloneB).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if !tk.Updated.Equal(t2) {
		t.Errorf("updated = %v; want the upstream's later stamp %v", tk.Updated, t2)
	}
	// Nothing was left to publish: B sits exactly on the upstream.
	if out := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-list", "--count", "@{u}..HEAD")); out != "0" {
		t.Errorf("B is %s commit(s) ahead of upstream after the skip; want 0", out)
	}
}

// Both sides closed the task (the PR footer's apply and a session's `done`):
// the merge keeps the first close and the sync goes through.
func TestSyncMergesDoubleClose(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Done(id); err != nil {
		t.Fatal(err)
	}
	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		var details any
		if fe := core.AsError(err); fe != nil {
			details = fe.Details
		}
		t.Fatalf("a double close must merge: %v (details %v)", err, details)
	}
	if !p.Pushed || len(p.MergedShards) != 1 {
		t.Errorf("progress = %+v; want pushed with one merged shard", p)
	}
	tk, _, err := openBoard(t, cloneB).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Lane != "done" || tk.Closed == nil || !tk.Closed.Equal(t1) {
		t.Errorf("lane=%q closed=%v; want done, closed at the FIRST close %v", tk.Lane, tk.Closed, t1)
	}
}

// A task closed on both sides lands at two done numbers when another task
// closed first on one of them: a close gives a task the lane's tail where its
// number is taken there, and each side counted the tasks it had closed. Nobody
// orders the done lane, so the two closes merge, at the first close's number
// with its stamp (t-rbvq: the sync stopped on `priority`, upstream 110, yours
// 120).
func TestSyncMergesTwoClosesAtTwoDoneNumbers(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB := setupClones(t)
	ctx := context.Background()
	t1 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	a := openBoard(t, cloneA)
	add := func(title, lane string) string {
		t.Helper()
		tk, err := a.Add(title, AddOpts{Lane: lane})
		if err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}
	closedFirst := add("d", "in-progress")
	if _, err := a.Done(closedFirst); err != nil {
		t.Fatal(err)
	}
	other, id := add("m", "ready"), add("t", "in-progress")
	for _, dir := range []string{cloneA, cloneB} {
		if _, err := openBoard(t, dir).Sync(ctx, SyncOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	upstream, err := boardAt(t, cloneB, t1).Done(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	later := boardAt(t, cloneA, t1.Add(time.Second))
	if _, err := later.Done(other); err != nil {
		t.Fatal(err)
	}
	mine, err := later.Done(id)
	if err != nil {
		t.Fatal(err)
	}
	if mine.Priority == upstream.Priority {
		t.Fatalf("both closes took priority %d: the stop this test is about needs two", mine.Priority)
	}

	p, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{})
	if err != nil {
		t.Fatalf("two closes of one task must merge whatever done number each took: %v", err)
	}
	if !p.Pushed || len(p.MergedShards) != 1 {
		t.Errorf("progress = %+v; want pushed with one merged shard", p)
	}
	tk, _, err := openBoard(t, cloneA).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Priority != upstream.Priority || tk.Closed == nil || !tk.Closed.Equal(t1) {
		t.Errorf("priority %d closed %v; want the first close's, %d at %v", tk.Priority, tk.Closed, upstream.Priority, t1)
	}
}

// An older furrow's write to an epic upstream, made after this checkout
// pulled for its upgrade, is in the layout before this one: the field both
// sides set is `active`, which no command here writes, and an epic moved to
// upstream's lane still differs from it in that key. The stop names the way
// back instead — take upstream, upgrade again, sync — and those steps land
// (t-rbvq).
func TestSyncConflictOnAnOutdatedUpstreamShardNamesTheUpgradeAgain(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	ctx := context.Background()
	const id = "e-0001"
	put := func(dir, name, data string) {
		t.Helper()
		p := filepath.Join(dir, DirName, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shard := v13EpicShard(id, "one")
	put(cloneA, "meta.json", string(floorMeta))
	put(cloneA, "epics/"+id+".json", strings.Replace(shard, `"active": false`, `"active": true`, 1))
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "an active epic before the flag day")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	gittest.RunGit(t, git, cloneB, "pull", "-q")

	// This checkout pulls and upgrades; before its sync, an older furrow on
	// the other deactivates the epic and pushes.
	if _, err := openBoard(t, cloneA).Upgrade(true); err != nil {
		t.Fatal(err)
	}
	put(cloneB, "epics/"+id+".json", strings.Replace(shard, `"updated": "2026-07-16T08:36:29Z"`, `"updated": "2026-07-17T08:36:29Z"`, 1))
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-am", "an older furrow's epic deactivate")
	gittest.RunGit(t, git, cloneB, "push", "-q")

	_, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("sync = %v, want sync-conflict", err)
	}
	for _, want := range []string{"epics/" + id + ".json (active", "schema before this one", "reset --hard @{u}`", "log --oneline @{u}..`", "then `furrow upgrade --yes` and `furrow sync`", "make again any write of yours"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the conflict must say %q, got %q", want, fe.Msg)
		}
	}
	if strings.Contains(fe.Msg, "set it with a furrow command") {
		t.Errorf("no furrow command writes `active`, and the message sends the reader to one: %q", fe.Msg)
	}

	gittest.RunGit(t, git, cloneA, "reset", "-q", "--hard", "@{u}")
	if _, err := openBoard(t, cloneA).Upgrade(true); err != nil {
		t.Fatal(err)
	}
	if p, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed {
		t.Fatalf("the steps the stop names must land: %+v (%v)", p, err)
	}
	d, err := openBoard(t, cloneA).EpicShow(id)
	if err != nil {
		t.Fatal(err)
	}
	if e := d.Epic; e.Lane == "active" || len(e.V13Keys()) > 0 {
		t.Errorf("epic lane %q, v13 keys %v: want upstream's deactivate, upgraded", e.Lane, e.V13Keys())
	}
}

// A real disagreement — the same field set differently on both sides — still
// aborts, restores the board, and now names the field in details.fields; a
// mergeable shard in the same stop is NOT half-applied.
func TestSyncConflictNamesTheDisagreeingFields(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	other, err := boardAt(t, cloneA, t1).Add("other", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}

	// A: retitle `shared`, close `other`. B: retitle `shared` differently, tick
	// `other`'s... value. `shared` is a real conflict; `other` would merge.
	a := boardAt(t, cloneA, t1)
	if _, err := a.mutate(id, func(tk *core.Task) { tk.Title = "A wins" }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Done(other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	b := boardAt(t, cloneB, t2)
	if _, err := b.mutate(id, func(tk *core.Task) { tk.Title = "B wins" }); err != nil {
		t.Fatal(err)
	}
	two := 2
	if _, err := edit(b, other.ID, SetOpts{Value: &two}); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("a same-field disagreement must still fail the sync")
	}
	if !p.Conflict || p.Pulled || p.Pushed || len(p.MergedShards) != 0 || p.Complete {
		t.Errorf("progress = %+v; want conflict=true pulled=false pushed=false complete=false and no merged shards", p)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("want sync-conflict, got %+v", err)
	}
	details, _ := fe.Details.(map[string]any)
	sharedPath := ".furrow/tasks/" + id + ".json"
	if paths, _ := details["paths"].([]string); len(paths) != 1 || paths[0] != sharedPath {
		t.Errorf("details.paths = %v; want only the unmergeable %s (the mergeable shard is not a conflict)", paths, sharedPath)
	}
	fields, _ := details["fields"].(map[string][]string)
	if got := strings.Join(fields[sharedPath], ","); got != "title" {
		t.Errorf("details.fields[%s] = %v; want [title]", sharedPath, fields[sharedPath])
	}
	if !strings.Contains(fe.Msg, "title") {
		t.Errorf("the message must name the field: %s", fe.Msg)
	}

	// The abort restored BOTH shards to the local commit: nothing half-merged.
	if strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")) != "" {
		t.Errorf("board must be clean after the abort:\n%s", gittest.RunGit(t, git, cloneB, "status", "--porcelain"))
	}
	bb := openBoard(t, cloneB)
	if tk, _, err := bb.Get(id); err != nil || tk.Title != "B wins" {
		t.Errorf("local title must survive the abort: %v %v", tk, err)
	}
	if tk, _, err := bb.Get(other.ID); err != nil || tk.Lane == "done" {
		t.Errorf("the mergeable shard must not be half-applied by an aborted sync: %+v %v", tk, err)
	}

	// The remedy, followed to the letter: B takes the other side's title and
	// re-runs. The rebase replays B's FIRST commit ("B wins") on its own, so
	// without the tip-aware settling that pick conflicted forever and every
	// retry grew the unpushed stack (t-kge6). Now the dispute is settled from
	// the tip, the pick merges, and the rest of B's edits ride along.
	if _, err := boardAt(t, cloneB, t2.Add(time.Minute)).mutate(id, func(tk *core.Task) { tk.Title = "A wins" }); err != nil {
		t.Fatal(err)
	}
	p, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("following the remedy must merge and push: %v", err)
	}
	if !p.Pushed || p.Conflict {
		t.Errorf("progress after the remedy = %+v; want pushed, no conflict", p)
	}
	if strings.TrimSpace(gittest.RunGit(t, git, cloneB, "log", "--oneline", "@{u}..HEAD")) != "" {
		t.Errorf("unpushed commits remain after the remedy:\n%s", gittest.RunGit(t, git, cloneB, "log", "--oneline", "@{u}..HEAD"))
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"A": cloneA, "B": cloneB} {
		board := openBoard(t, dir)
		if tk, _, err := board.Get(id); err != nil || tk.Title != "A wins" {
			t.Errorf("%s: title = %v %v; want the value both sides agreed on", name, tk, err)
		}
		if tk, _, err := board.Get(other.ID); err != nil || tk.Lane != "done" || tk.Value == nil || *tk.Value != 2 {
			t.Errorf("%s: the mergeable shard must carry A's close AND B's value: %+v %v", name, tk, err)
		}
	}
}

// One epic moved to different lanes on two machines stops the sync on that
// epic's `lane`, with the local board as it was: which of the two decisions
// stands is not furrow's to pick. Settling it on this side lets the sync
// through.
func TestSyncEpicMovedToTwoLanesIsAConflict(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
	mustSync := func(dir string) {
		t.Helper()
		if _, err := openBoard(t, dir).Sync(context.Background(), SyncOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	box := mustEpic(t, boardAt(t, cloneA, t1.Add(-time.Hour)), "shared", EpicAddOpts{})
	mustSync(cloneA)
	mustSync(cloneB)

	mustActivate(t, boardAt(t, cloneA, t1), box)
	mustSync(cloneA)
	mustEpicDone(t, boardAt(t, cloneB, t1.Add(time.Second)), box)

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("sync = %+v, %v; want sync-conflict", p, err)
	}
	if !p.Conflict || p.Pulled || p.Pushed || len(p.MergedShards) != 0 {
		t.Errorf("progress = %+v; want a conflict with nothing pulled, pushed or merged", p)
	}
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if want := map[string][]string{DirName + "/" + core.EpicPath(box): {"lane"}}; !reflect.DeepEqual(fields, want) {
		t.Errorf("details.fields = %v, want %v", fields, want)
	}
	// The body B's close wrote is another process's edit to this sync, which
	// leaves it alone: the one file still changed.
	if status := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")); status != "M "+DirName+"/"+core.BodyPath(box) {
		t.Errorf("the board must be as it was before the sync:\n%s", status)
	}
	b := openBoard(t, cloneB)
	if got, want := epicLane(t, b, box), b.EpicLanes().Done; got != want {
		t.Errorf("after the refused sync the epic is in %q here, want its own %q", got, want)
	}

	if _, _, err := epicReopen(b, box); err != nil {
		t.Fatal(err)
	}
	mustActivate(t, b, box)
	mustSync(cloneB)
	mustSync(cloneA)
	for name, dir := range map[string]string{"A": cloneA, "B": cloneB} {
		a := openBoard(t, dir)
		if e := mustLoadEpic(t, a, box); e.Lane != a.EpicLanes().Active || e.Closed != nil {
			t.Errorf("%s: lane %q, closed %v; want the lane both sides now agree on", name, e.Lane, e.Closed)
		}
	}
}

func TestShardKindOf(t *testing.T) {
	cases := []struct {
		path string
		kind core.ShardKind
		ok   bool
	}{
		{".furrow/tasks/t-k3m9p.json", core.ShardTask, true},
		{".furrow/archive/tasks/t-k3m9p.json", core.ShardTask, true},
		{".furrow/epics/e-k3m9.json", core.ShardEpic, true},
		{".furrow/repos/akira-toriyama__furrow.json", 0, false}, // a kind v13 dropped
		{".furrow/meta.json", 0, false},
		{".furrow/archive/meta.json", 0, false},
		{".furrow/bodies/t-k3m9p.md", 0, false},
		{".furrow/tasks/t-k3m9p.md", 0, false},
		{".furrow/tasks/sub/t-k3m9p.json", 0, false},
		{"other/.furrow/tasks/t-k3m9p.json", 0, false},
		{".furrow/config.toml", 0, false},
	}
	for _, c := range cases {
		kind, ok := shardKindOf(".furrow", c.path)
		if ok != c.ok || (ok && kind != c.kind) {
			t.Errorf("shardKindOf(%q) = %v,%v; want %v,%v", c.path, kind, ok, c.kind, c.ok)
		}
	}
}

// A double close of a REPEATING task is two series (each close minted its own
// occurrence), so it must stay a conflict — review of #451 found the first cut
// merging it and pushing both occurrences.
func TestSyncDoubleCloseOfRepeatingTaskStaysAConflict(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB := setupClones(t)
	t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
	a := boardAt(t, cloneA, t1)
	chore, err := a.Add("weekly chore", AddOpts{Due: "2026-10-06", Repeat: "weekly"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneA, t1).Done(chore.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t1.Add(time.Second)).Done(chore.ID); err != nil {
		t.Fatal(err)
	}
	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err == nil || !p.Conflict || p.Pushed {
		t.Fatalf("a double close of a repeating task must conflict, got err=%v progress=%+v", err, p)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("want sync-conflict, got %+v", err)
	}
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if got := fields[".furrow/tasks/"+chore.ID+".json"]; len(got) == 0 || got[0] != "closed" {
		t.Errorf("details.fields = %v; want closed named on the repeating task", fields)
	}
}

// The first stop of the rebase is not a conflict at all (a hook refuses the
// very first pick): the report is git's own failure, not "conflicts", the
// board is restored, and conflict stays false.
func TestSyncFirstStopWithoutConflictReportsTheGitFailure(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	three := 3
	if _, err := edit(boardAt(t, cloneA, t1), id, SetOpts{Value: &three}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "tick")
	hooks := filepath.Join(cloneB, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "prepare-commit-msg"), []byte("#!/bin/sh\necho 'policy: refused' >&2\nexit 1\n"), 0o755); err != nil { //nolint:gosec // a test hook must be executable
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatal("a rebase the hook refuses must fail the sync")
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, "policy: refused") {
		t.Errorf("want git-failed carrying the hook's words, got %+v", err)
	}
	if p.Conflict || p.Pulled || p.Pushed {
		t.Errorf("progress = %+v; want conflict=false pulled=false pushed=false", p)
	}
	if strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")) != "" {
		t.Errorf("board must be clean after the abort:\n%s", gittest.RunGit(t, git, cloneB, "status", "--porcelain"))
	}
	if _, statErr := os.Stat(filepath.Join(cloneB, ".git", "rebase-merge")); statErr == nil {
		t.Error("the rebase must have been aborted")
	}
}

// An operator's commit.cleanup=verbatim must not leak git's conflict template
// into the continued commit's message.
func TestSyncContinueStripsTheCommitTemplate(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	gittest.RunGit(t, git, cloneB, "config", "commit.cleanup", "verbatim")
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	msg := gittest.RunGit(t, git, cloneB, "log", "-1", "--format=%B")
	for _, l := range strings.Split(msg, "\n") {
		if strings.HasPrefix(l, "#") {
			t.Errorf("the continued commit kept a template line: %q\n%s", l, msg)
		}
	}
	if !strings.HasPrefix(msg, DefaultSyncMessage) {
		t.Errorf("the continued commit must keep the sync subject:\n%s", msg)
	}
}

// A cancelled context must not make a half-rebased board look finished: the
// resolver names the cancellation so sync aborts the rebase.
func TestResolveShardConflictsNamesACancelledContext(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	if _, err := boardAt(t, cloneA, t1).Done(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Check(id, 0, true); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "tick")
	gittest.RunGit(t, git, cloneB, "fetch", "-q")
	cmd := exec.Command(git, "rebase", "@{u}")
	cmd.Dir = cloneB
	if err := cmd.Run(); err == nil {
		t.Fatal("the rebase must stop on the shard")
	}
	r, err := gitrepo.Open(context.Background(), cloneB)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	merged, unresolved, merr := openBoard(t, cloneB).resolveShardConflicts(ctx, r, ".furrow", nil, nil)
	if merr == nil || len(merged) != 0 || len(unresolved) != 0 {
		t.Errorf("resolver under a cancelled ctx = (%v, %v, %v); want the cancellation and nothing merged", merged, unresolved, merr)
	}
	if !r.RebaseInProgress(context.Background()) {
		t.Error("the rebase must still be in progress for the caller to abort")
	}
	if err := r.AbortRebase(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// One clone binds a repeat rule to a task the other clone closes in the same
// window. Field by field that is a done task carrying a rule — no occurrence
// minted, the series dead with only lint's repeat-on-closed to say so — so it
// must stop the sync as a `closed` conflict, exactly as a close racing an edit
// of an already repeating task does.
func TestSyncMakingATaskRepeatVersusClosingItIsAConflict(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	due, daily := "2026-10-06", "daily"
	if _, _, _, err := boardAt(t, cloneA, t1).Set(id, SetOpts{Due: &due, Repeat: &daily}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t2).Done(id); err != nil {
		t.Fatal(err)
	}
	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err == nil || !p.Conflict || p.Pushed {
		t.Fatalf("a close racing a new repeat rule must conflict, got err=%v progress=%+v", err, p)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("want sync-conflict, got %+v", err)
	}
	details, _ := fe.Details.(map[string]any)
	fields, _ := details["fields"].(map[string][]string)
	if got := fields[".furrow/tasks/"+id+".json"]; len(got) == 0 || got[0] != "closed" {
		t.Errorf("details.fields = %v; want closed named on the task", fields)
	}
	// The board is restored: B still holds its own close, unmerged.
	got, _, err := openBoard(t, cloneB).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Closed == nil || got.Repeat != "" {
		t.Errorf("after the refused sync B's task = closed %v repeat %q; want its own close kept", got.Closed, got.Repeat)
	}
}

// A clone still on the older layout, holding a commit that disputes a field
// with the upgraded upstream, got the field-wise advice — "set it with a
// furrow command on this checkout" — where this binary refuses every write.
// With the upgrade upstream and not here, the conflict names what works:
// `furrow upgrade --yes`, then `furrow sync`; kind and details are the
// conflict's own, and the sync after the upgrade is an ordinary field
// conflict with the ordinary advice. A conflict on a board whose upstream is
// on the older layout too keeps the old words: `furrow upgrade` there would
// be the flag day itself.
func TestSyncConflictBehindAnArrivedUpgradeNamesTheUpgrade(t *testing.T) {
	t.Parallel()
	setLane := func(t *testing.T, dir, id, lane string) {
		t.Helper()
		p := filepath.Join(dir, DirName, "tasks", id+".json")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		const key = `"lane": "`
		i := bytes.Index(data, []byte(key))
		if i < 0 {
			t.Fatalf("no lane in %s", data)
		}
		j := i + len(key) + bytes.IndexByte(data[i+len(key):], '"')
		out := append(append(append([]byte{}, data[:i]...), []byte(key+lane)...), data[j:]...)
		if err := os.WriteFile(p, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// floorClones is two clones of one board on the floor layout, as they
	// stood before the flag day.
	floorClones := func(t *testing.T) (git, cloneA, cloneB, id string) {
		t.Helper()
		git, cloneA, cloneB, id, _, _ = mergeClones(t)
		// No task shard had a `meta` then: one that has is a shard the upgrade
		// converted, which sync does not send from an older board.
		now := string(shardBytes(t, cloneA, id))
		then := strings.Replace(now, `,
  "meta": {}`, "", 1)
		if then == now {
			t.Fatalf("no empty meta to take out of %s", now)
		}
		writeFiles(t, cloneA, map[string]string{DirName + "/meta.json": string(floorMeta), DirName + "/" + core.TaskPath(id): then})
		gittest.RunGit(t, git, cloneA, "commit", "-q", "-am", "the board before the flag day")
		gittest.RunGit(t, git, cloneA, "push", "-q")
		gittest.RunGit(t, git, cloneB, "pull", "-q")
		return git, cloneA, cloneB, id
	}
	conflict := func(t *testing.T, dir, id string) *core.Error {
		t.Helper()
		_, err := openBoard(t, dir).Sync(context.Background(), SyncOpts{})
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindSyncConflict || fe.Code != core.CodeInternal {
			t.Fatalf("sync = %v, want sync-conflict at exit 3", err)
		}
		d, _ := fe.Details.(map[string]any)
		if paths, _ := d["paths"].([]string); len(paths) != 1 || paths[0] != ".furrow/tasks/"+id+".json" {
			t.Errorf("details.paths = %v, want the disputed shard", d["paths"])
		}
		return fe
	}

	t.Run("the upgrade is upstream", func(t *testing.T) {
		_, cloneA, cloneB, id := floorClones(t)
		a := openBoard(t, cloneA)
		if _, err := a.Upgrade(true); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Move(id, "ready"); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
			t.Fatal(err)
		}
		setLane(t, cloneB, id, "backlog") // an older furrow's write: this one refuses the board

		fe := conflict(t, cloneB, id)
		for _, want := range []string{"`furrow upgrade --yes`", "then `furrow sync` again", "tasks/" + id + ".json: lane"} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("the conflict must say %q, got %q", want, fe.Msg)
			}
		}
		if strings.Contains(fe.Msg, "set it with a furrow command") {
			t.Errorf("no furrow command writes this checkout yet, and the message sends the reader to one: %q", fe.Msg)
		}

		b := openBoard(t, cloneB)
		if _, err := b.Upgrade(true); err != nil {
			t.Fatal(err)
		}
		fe = conflict(t, cloneB, id)
		if !strings.Contains(fe.Msg, "set it with a furrow command") || strings.Contains(fe.Msg, "furrow upgrade") {
			t.Errorf("after the upgrade the conflict is an ordinary one, got %q", fe.Msg)
		}
		if _, err := b.Move(id, "ready"); err != nil {
			t.Fatal(err)
		}
		if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pushed {
			t.Errorf("with upstream's lane taken the sync must land: %+v (%v)", p, err)
		}
	})

	t.Run("upstream is on the older layout too", func(t *testing.T) {
		git, cloneA, cloneB, id := floorClones(t)
		setLane(t, cloneA, id, "ready")
		gittest.RunGit(t, git, cloneA, "commit", "-q", "-am", "an older furrow's move")
		gittest.RunGit(t, git, cloneA, "push", "-q")
		setLane(t, cloneB, id, "backlog")

		fe := conflict(t, cloneB, id)
		if strings.Contains(fe.Msg, "furrow upgrade") {
			t.Errorf("no upgrade has been published, and the conflict tells this clone to run one: %q", fe.Msg)
		}
	})
}
