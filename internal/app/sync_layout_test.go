package app

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// The layouts a sync meets on the two sides of a flag day: an upstream already
// on the next one, and a checkout whose own upgrade stopped half-way.

// raise makes rel's meta.json declare the layout after this binary's, in a
// commit of the clone.
func raise(t *testing.T, git, clone, rel string) {
	t.Helper()
	writeFiles(t, clone, map[string]string{DirName + "/" + rel: string(metaAt(core.SchemaVersion + 1))})
	gittest.RunGit(t, git, clone, "commit", "-qam", "the flag day")
}

// An older furrow synced under an upstream that had moved to the next layout,
// pushed its own shape of a shard into it, and could not read the board
// afterwards (t-p6p3's review). It stops before the rebase: the commit stays
// here, reads go on, and the sync after the way out sends it. The revert of the
// flag day stands for the newer furrow, which this test does not have.
func TestSyncStopsAtAnUpstreamOnANewerLayout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, rel     string
		pullOnly      bool
		duringThePush bool // the flag day comes between this sync's fetch and its push
	}{
		{name: "the board", rel: "meta.json"},
		{name: "the archive alone", rel: "archive/meta.json"},
		{name: "pull-only", rel: "meta.json", pullOnly: true},
		{name: "during the push", rel: "meta.json", duringThePush: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, other, clone := setupClones(t)
			ctx := context.Background()
			if tc.rel != "meta.json" {
				o := openBoard(t, other)
				retired, err := o.Add("to archive", AddOpts{})
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := o.DoneMany([]string{retired.ID}, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := o.ArchiveIDs([]string{retired.ID}, false); err != nil {
					t.Fatal(err)
				}
				if _, err := o.Sync(ctx, SyncOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			raise(t, git, other, tc.rel)
			if tc.duringThePush {
				writeHook(t, clone, "post-commit", "[ $n = 1 ] && (unset $(git rev-parse --local-env-vars); git -C '"+filepath.ToSlash(other)+"' push -q)\nexit 0\n")
			} else {
				gittest.RunGit(t, git, other, "push", "-q")
			}
			flagDay := gittest.RunGit(t, git, other, "rev-parse", "HEAD")

			b := openBoard(t, clone)
			b.sleep = func(time.Duration) {}
			mine, err := b.Add("written by the older furrow", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			p, err := b.Sync(ctx, SyncOpts{PullOnly: tc.pullOnly})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindSchemaTooNew || fe.Code != core.CodeInternal || fe.Retryable {
				t.Fatalf("sync = %v (progress %+v), want schema-too-new at exit 3", err, p)
			}
			for _, want := range []string{DirName + "/" + tc.rel + " is ahead of this furrow (board is schema v15;", "nothing was pushed", "Update furrow, then re-run " + syncAgain(tc.pullOnly) + ", which "} {
				if !strings.Contains(fe.Msg, strings.Replace(want, "v15", fmt.Sprintf("v%d", core.SchemaVersion+1), 1)) {
					t.Errorf("the message must say %q: %s", want, fe.Msg)
				}
			}
			if p.Pushed || p.Complete || p.Committed == tc.pullOnly || p.Pulled != tc.duringThePush {
				t.Errorf("progress = %+v; want a commit that stayed here", p)
			}
			origin := originOf(t, git, clone)
			if got := gittest.RunGit(t, git, origin, "rev-parse", "main"); got != flagDay {
				t.Errorf("origin's main is %s, want the flag day %s", got, flagDay)
			}
			if _, _, err := openBoard(t, clone).Get(mine.ID); err != nil {
				t.Errorf("the board must still read here: %v", err)
			}

			gittest.RunGit(t, git, other, "revert", "--no-edit", "HEAD")
			gittest.RunGit(t, git, other, "push", "-q")
			if p, err := openBoard(t, clone).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed {
				t.Fatalf("the sync after the way out = %+v, %v", p, err)
			}
			if shard := onRemote(t, git, clone, core.TaskPath(mine.ID)); !strings.Contains(shard, "written by the older furrow") {
				t.Errorf("the write did not reach the remote:\n%s", shard)
			}
		})
	}
}

// A checkout that has the newer layout already has nothing left to lose by a
// pull, and the revert of the flag day arrives there by a sync.
func TestSyncBringsTheRevertOfANewerLayout(t *testing.T) {
	t.Parallel()
	git, other, clone := setupClones(t)
	raise(t, git, other, "meta.json")
	gittest.RunGit(t, git, other, "push", "-q")
	gittest.RunGit(t, git, clone, "pull", "-q")
	if p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("sync with nothing to send = %+v, %v", p, err)
	}
	gittest.RunGit(t, git, other, "revert", "--no-edit", "HEAD")
	gittest.RunGit(t, git, other, "push", "-q")
	if p, err := openBoard(t, clone).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("the sync that brings the revert = %+v, %v", p, err)
	}
	if err := listHot(openBoard(t, clone)); err != nil {
		t.Errorf("the read after the revert: %v", err)
	}
}

// v13Clones is setupClones with the v13 board of testdata in both, and a task of
// it in the archive.
func v13Clones(t *testing.T) (git, cloneA, cloneB string) {
	t.Helper()
	git, cloneA, cloneB = setupClones(t)
	files := map[string]string{}
	for name, data := range boardFiles(t, boardV13Dir) {
		files[DirName+"/"+name] = string(data)
	}
	files[DirName+"/archive/meta.json"] = string(floorMeta)
	files[DirName+"/archive/tasks/t-frznz.json"] = strings.Replace(files[DirName+"/tasks/t-frzn1.json"], "t-frzn1", "t-frznz", 1)
	files[DirName+"/archive/bodies/t-frznz.md"] = "# archived\n"
	for name := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(cloneA, name)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, cloneA, files)
	gittest.RunGit(t, git, cloneA, "add", "-A")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "a v13 board")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	gittest.RunGit(t, git, cloneB, "pull", "-q")
	return git, cloneA, cloneB
}

// A `furrow upgrade --yes` that was killed leaves converted shards under a
// meta.json that declares the older layout, which it raises last. Sync took
// that for an ordinary older board, committed it and pushed it, and a v11 that
// pulled it said "no epics" (t-2jx4). It is refused before the commit, or
// before the push where somebody committed it by hand; the upgrade run again
// and the sync after it go through.
func TestSyncRefusesAHalfUpgradedBoard(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rel       string // the meta.json the kill left behind
		committed bool
	}{
		"the board":          {rel: "meta.json"},
		"committed by hand":  {rel: "meta.json", committed: true},
		"the archive's half": {rel: "archive/meta.json"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, clone, _ := v13Clones(t)
			ctx := context.Background()
			origin := originOf(t, git, clone)
			published := gittest.RunGit(t, git, origin, "rev-parse", "main")
			if _, err := openBoard(t, clone).Upgrade(true); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, clone, map[string]string{DirName + "/" + tc.rel: string(floorMeta)})
			if tc.committed {
				gittest.RunGit(t, git, clone, "commit", "-qam", "by hand")
			}

			p, err := openBoard(t, clone).Sync(ctx, SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindSchemaUpgradeRequired || fe.Code != core.CodeValidation {
				t.Fatalf("sync = %v (progress %+v), want schema-upgrade-required at exit 2", err, p)
			}
			want := map[string]any{"board_schema": core.UpgradeFloor, "binary_schema": core.SchemaVersion}
			if got, _ := fe.Details.(map[string]any); !maps.Equal(got, want) {
				t.Errorf("details = %v, want the board's own version: %v", fe.Details, want)
			}
			for _, want := range []string{DirName + "/" + tc.rel + " still declares", "nothing was committed, pulled or pushed", "`furrow upgrade --yes`"} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the message must say %q: %s", want, fe.Msg)
				}
			}
			if p.Committed || p.Pulled || p.Pushed {
				t.Errorf("progress = %+v; want nothing committed, pulled or pushed", p)
			}
			if got := gittest.RunGit(t, git, origin, "rev-parse", "main"); got != published {
				t.Errorf("origin's main moved from %s to %s", published, got)
			}

			if _, err := openBoard(t, clone).Upgrade(true); err != nil {
				t.Fatal(err)
			}
			if p, err := openBoard(t, clone).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed || !p.Complete {
				t.Fatalf("the sync after the upgrade = %+v, %v", p, err)
			}
			if got := onRemote(t, git, clone, tc.rel); got != string(metaAt(core.SchemaVersion)) {
				t.Errorf("%s on the remote = %q, want this layout's", tc.rel, got)
			}
		})
	}
}

// What the refusal of a half-upgraded board is not to stop: a sync that sends
// none of it. A --pull-only one, one in a clone that got the mix from upstream
// and waits for the repair, and one that sends what an older furrow wrote.
func TestSyncOfAnOlderBoardGoesOnWhereItSendsNoConvertedShard(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := v13Clones(t)
	ctx := context.Background()

	// B has an older furrow's write, which its commit takes.
	shard := DirName + "/tasks/t-frzn2.json"
	writeFiles(t, cloneB, map[string]string{shard: strings.Replace(readFile(t, cloneB, shard), `"title": "`, `"title": "renamed, `, 1)})
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Committed || !p.Pushed {
		t.Fatalf("a sync of an older furrow's write = %+v, %v", p, err)
	}

	if _, err := openBoard(t, cloneA).Upgrade(true); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, cloneA, map[string]string{DirName + "/meta.json": string(floorMeta)})
	gittest.RunGit(t, git, cloneA, "stash", "-q")
	gittest.RunGit(t, git, cloneA, "pull", "-q")
	gittest.RunGit(t, git, cloneA, "checkout", "stash@{0}", "--", DirName+"/epics", DirName+"/meta.json")
	gittest.RunGit(t, git, cloneA, "stash", "drop", "-q")
	if p, err := openBoard(t, cloneA).Sync(ctx, SyncOpts{PullOnly: true}); err != nil || !p.Pulled {
		t.Fatalf("--pull-only on the half-upgraded board = %+v, %v", p, err)
	}

	gittest.RunGit(t, git, cloneA, "commit", "-qam", "the mix, by hand")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("the sync that brings the mix = %+v, %v", p, err)
	}
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pulled {
		t.Fatalf("the sync of a clone that waits for the repair = %+v, %v", p, err)
	}
}

// Each pull of a sync is reported by itself. The turn after a refused push
// commits what a co-writer of this checkout wrote meanwhile, and that was told
// as incoming, though this sync had sent it (t-bqgq). What the other clones
// wrote is reported from both pulls, a task both of them brought once, and
// without what a co-writer here did to that task between them.
func TestSyncIncomingAcrossTwoPulls(t *testing.T) {
	t.Parallel()
	git, clone, a, ids := openPushBoard(t, 4)
	ctx := context.Background()
	other := filepath.Join(t.TempDir(), "other")
	gittest.RunGit(t, git, clone, "clone", "-q", originOf(t, git, clone), other)
	gittest.RunGit(t, git, other, "config", "user.name", "o")
	gittest.RunGit(t, git, other, "config", "user.email", "o@e")

	// The other clone's first round is there before the sync, and its second
	// is pushed during this sync's first push.
	o := openBoard(t, other)
	for _, id := range []string{ids[1], ids[3]} {
		if err := label(o, id, "first-round"); err != nil {
			t.Fatal(err)
		}
	}
	brief, err := o.Add("added and removed again", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Sync(ctx, SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Move(ids[1], "ready"); err != nil {
		t.Fatal(err)
	}
	value := 3
	if _, _, _, err := o.Set(ids[3], SetOpts{Value: &value}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.RemoveTasks([]string{brief.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	added, err := o.Add("in the second round", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, other, "add", "-A")
	gittest.RunGit(t, git, other, "commit", "-qm", "the second round")
	replay := coWrite(t, git, clone, func(b *App) error {
		if _, err := b.Move(ids[3], "in-progress"); err != nil {
			return err
		}
		return label(b, ids[2], "written-during-the-push")
	})
	pushes := writePrePush(t, clone, "if [ $n = 1 ]; then "+replay+"(unset $(git rev-parse --local-env-vars); git -C '"+filepath.ToSlash(other)+"' push -q >&2); fi\n"+dirtyBoardGate)

	if err := label(a, ids[0], "the-callers-own"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(ctx, SyncOpts{})
	if err != nil || !p.Pushed || pushes() != 2 {
		t.Fatalf("sync = %v after %d pushes (progress %+v); want the second push through", err, pushes(), p)
	}
	if shard := onRemote(t, git, clone, core.TaskPath(ids[2])); !strings.Contains(shard, "written-during-the-push") {
		t.Fatalf("the co-writer's write is not on the remote, so this proves nothing:\n%s", shard)
	}
	if shard := onRemote(t, git, clone, core.TaskPath(ids[3])); !strings.Contains(shard, `"in-progress"`) || !strings.Contains(shard, `"value": 3`) {
		t.Fatalf("the remote has not both writes of the task written on both sides, so this proves nothing:\n%s", shard)
	}
	want := []IncomingChange{
		{ID: ids[1], Title: "task 1", Kind: incomingMoved, From: "inbox", To: "ready"},
		{ID: ids[3], Title: "task 3", Kind: incomingUpdated},
		{ID: added.ID, Title: "in the second round", Kind: incomingCreated},
	}
	slices.SortFunc(want, func(a, b IncomingChange) int { return strings.Compare(a.ID, b.ID) })
	if !slices.Equal(p.Incoming, want) {
		t.Errorf("incoming = %+v\nwant       %+v", p.Incoming, want)
	}
}
