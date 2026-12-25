package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// The tests here hold on both kinds of disk: on one that folds case (macOS)
// the old sync wedged for good, and on one that does not (CI's Linux) it
// published the two names, which wedged every clone on the first kind.

const assetDir = ".furrow/bodies/assets/"

// wantAssets checks that clone's git tree and working tree hold exactly these
// attached files (name to text), that nothing is uncommitted, and that lint
// has nothing to say about an asset.
func wantAssets(t *testing.T, git, clone string, want map[string]string) {
	t.Helper()
	if out := gittest.RunGit(t, git, clone, "status", "--porcelain"); out != "" {
		t.Errorf("status = %q; want a clean checkout", out)
	}
	tree := strings.Fields(gittest.RunGit(t, git, clone, "ls-tree", "--name-only", "HEAD", assetDir))
	entries, err := os.ReadDir(filepath.Join(clone, assetDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(tree) != len(want) || len(entries) != len(want) {
		t.Errorf("HEAD holds %v and the disk %v; want %v", tree, entries, want)
	}
	for name, text := range want {
		if got := gittest.RunGit(t, git, clone, "show", "HEAD:"+assetDir+name); strings.TrimSpace(got) != strings.TrimSpace(text) {
			t.Errorf("HEAD's %s = %q, want %q", name, got, text)
		}
		if got := readFile(t, clone, assetDir+name); got != text {
			t.Errorf("%s = %q, want %q", name, got, text)
		}
	}
	ps, err := openBoard(t, clone).Lint()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if strings.Contains(p.Code, "asset") {
			t.Errorf("lint: %s %s", p.Code, p.Msg)
		}
	}
}

func wantBody(t *testing.T, clone, id string, lines ...string) {
	t.Helper()
	body := readFile(t, clone, ".furrow/bodies/"+id+".md")
	for _, line := range lines {
		if strings.Count(body, line) != 1 {
			t.Errorf("%s: the body has %d of %q, want 1:\n%s", clone, strings.Count(body, line), line, body)
		}
	}
}

func TestSyncKeepsBothFilesAttachedUnderNamesThatDifferInCase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, theirs, ours, renamed string }{
		{"upstream's name sorts first", "Shot.png", "shot.png", "shot-2.png"},
		{"this checkout's name sorts first", "shot.png", "Shot.PNG", "Shot-2.PNG"},
		{"upstream has the next name too", "SHOT.png", "shot.png", "shot-3.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			id := sharedTask(t, git, cloneA, cloneB, false)
			other := sharedTask(t, git, cloneA, cloneB, false)
			want := map[string]string{id + "-" + tc.theirs: "A's bytes\n", id + "-" + tc.renamed: "B's\n"}
			attachTo(t, cloneA, id, tc.theirs, "A's bytes\n")
			if tc.renamed == "shot-3.png" {
				want[attachTo(t, cloneA, id, tc.theirs, "A's second\n")] = "A's second\n"
			}
			attachTo(t, cloneB, id, tc.ours, "B's\n")
			syncGoesOn(t, git, cloneA)

			b := syncGoesOn(t, git, cloneB)
			notes := strings.Join(b.TakeNotes(), "\n")
			for _, want := range []string{assetDir + id + "-" + tc.theirs, assetDir + id + "-" + tc.renamed, ".furrow/bodies/" + id + ".md"} {
				if !strings.Contains(notes, want) {
					t.Errorf("the sync's note lacks %s: %q", want, notes)
				}
			}
			// Both go on from there, writes and all.
			for _, text := range []string{"first", "second", "third"} {
				noteOn(t, cloneB, other, text)
				syncGoesOn(t, git, cloneB)
				noteOn(t, cloneA, id, text)
				syncGoesOn(t, git, cloneA)
			}
			syncGoesOn(t, git, cloneB)
			for _, clone := range []string{cloneA, cloneB} {
				wantAssets(t, git, clone, want)
				wantBody(t, clone, id,
					"!["+tc.theirs+"](assets/"+id+"-"+tc.theirs+")",
					"!["+tc.ours+"](assets/"+id+"-"+tc.renamed+")")
			}
		})
	}
}

// The file is some commits back, as when earlier syncs could not reach the
// remote: those commits are made again as one, with every message, and a body
// edited by hand that they do not hold stays uncommitted.
func TestSyncRenamesAnAttachedFileInCommitsNotPublishedYet(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	wip := sharedTask(t, git, cloneA, cloneB, false)
	attachTo(t, cloneA, id, "Shot.png", "A's bytes\n")
	syncGoesOn(t, git, cloneA)

	origin := originOf(t, git, cloneB)
	attachTo(t, cloneB, id, "shot.png", "B's\n")
	gittest.RunGit(t, git, cloneB, "remote", "set-url", "origin", origin+"-away")
	for _, m := range []string{"the first message", "the second message"} {
		if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{Message: m}); err == nil {
			t.Fatal("a sync with no remote went through")
		}
		noteOn(t, cloneB, id, "after "+m)
	}
	gittest.RunGit(t, git, cloneB, "remote", "set-url", "origin", origin)
	wipBody := filepath.Join(cloneB, ".furrow/bodies", wip+".md")
	if err := os.WriteFile(wipBody, []byte("# half a thought\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{Message: "the third message"})
	if err != nil || !p.Pushed || len(p.PendingBodies) != 1 {
		t.Fatalf("Sync = %+v, %v; want it pushed, with %s pending", p, err, wip)
	}
	log := gittest.RunGit(t, git, cloneB, "log", "--format=%B")
	for _, m := range []string{"the first message", "the second message", "the third message"} {
		if strings.Count(log, m) != 1 {
			t.Errorf("the log has %d of %q, want 1:\n%s", strings.Count(log, m), m, log)
		}
	}
	if out := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")); out != "M .furrow/bodies/"+wip+".md" {
		t.Errorf("status = %q; want only the hand edit", out)
	}
	gittest.RunGit(t, git, cloneB, "checkout", "--", ".furrow")
	syncGoesOn(t, git, cloneA)
	for _, clone := range []string{cloneA, cloneB} {
		wantAssets(t, git, clone, map[string]string{id + "-Shot.png": "A's bytes\n", id + "-shot-2.png": "B's\n"})
		wantBody(t, clone, id, "![shot.png](assets/"+id+"-shot-2.png)", "after the first message", "after the second message")
	}
}

// What sync does not make again stops it before the rebase, and the command it
// prints is the way on.
func TestSyncStopsOnAnAttachedNameInCommitsItDoesNotRemake(t *testing.T) {
	t.Parallel()
	attached := func(t *testing.T) (git, cloneA, cloneB, id string) {
		git, cloneA, cloneB = setupClones(t)
		id = sharedTask(t, git, cloneA, cloneB, false)
		attachTo(t, cloneA, id, "Shot.png", "A's bytes\n")
		syncGoesOn(t, git, cloneA)
		attachTo(t, cloneB, id, "shot.png", "B's\n")
		gittest.RunGit(t, git, cloneB, "add", "-A")
		return git, cloneA, cloneB, id
	}
	both := func(id string) map[string]string {
		return map[string]string{id + "-Shot.png": "A's bytes\n", id + "-shot-2.png": "B's\n"}
	}

	t.Run("a commit that holds code too", func(t *testing.T) {
		t.Parallel()
		git, cloneA, cloneB, id := attached(t)
		if err := os.WriteFile(filepath.Join(cloneB, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, cloneB, "add", "-A")
		gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "code and board")
		fe := syncStops(t, git, cloneB)
		const reset = " reset --soft HEAD~1"
		if !strings.Contains(fe.Msg, "main.go") || !strings.Contains(fe.Msg, reset) {
			t.Fatalf("the message names no way on:\n%s", fe.Msg)
		}
		gittest.RunGit(t, git, cloneB, strings.Fields(reset)...)
		if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil || !p.Pushed {
			t.Fatalf("Sync after the reset = %+v, %v; want it pushed", p, err)
		}
		if out := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "status", "--porcelain")); !strings.Contains(out, "main.go") {
			t.Errorf("status = %q; want the code left to commit", out)
		}
		gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "code")
		syncGoesOn(t, git, cloneB)
		syncGoesOn(t, git, cloneA)
		for _, clone := range []string{cloneA, cloneB} {
			wantAssets(t, git, clone, both(id))
			wantBody(t, clone, id, "![shot.png](assets/"+id+"-shot-2.png)")
		}
	})

	t.Run("a body edited since", func(t *testing.T) {
		t.Parallel()
		git, _, cloneB, id := attached(t)
		gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "board")
		body := filepath.Join(cloneB, ".furrow/bodies", id+".md")
		text := readFile(t, cloneB, ".furrow/bodies/"+id+".md") + "by hand\n"
		if err := os.WriteFile(body, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncConflict || !strings.Contains(fe.Msg, "`furrow sync --all-bodies`") {
			t.Fatalf("Sync = %v; want it stopped, naming --all-bodies", err)
		}
		if got := readFile(t, cloneB, ".furrow/bodies/"+id+".md"); got != text {
			t.Errorf("the stop changed the body: %q", got)
		}
		if _, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{AllBodies: true}); err != nil {
			t.Fatal(err)
		}
		wantAssets(t, git, cloneB, both(id))
		wantBody(t, cloneB, id, "by hand", "![shot.png](assets/"+id+"-shot-2.png)")
	})
}

// publishTwins has upstream hold two files that differ only in case, both
// linked from id's body, as a sync before this one left them. The commit is
// made in a clone's index alone, so no disk has a say in it.
func publishTwins(t *testing.T, git, from, id string) {
	t.Helper()
	planter := filepath.Join(t.TempDir(), "planter")
	gittest.RunGit(t, git, filepath.Dir(planter), "clone", "-q", originOf(t, git, from), planter)
	add := func(path, text string) {
		f := filepath.Join(t.TempDir(), "blob")
		if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		blob := strings.TrimSpace(gittest.RunGit(t, git, planter, "hash-object", "-w", f))
		gittest.RunGit(t, git, planter, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+path)
	}
	body, _, _ := strings.Cut(readFile(t, planter, ".furrow/bodies/"+id+".md"), "![")
	add(assetDir+id+"-Shot.png", "the first\n")
	add(assetDir+id+"-shot.png", "the second one\n")
	add(".furrow/bodies/"+id+".md", body+"![Shot.png](assets/"+id+"-Shot.png)\n![shot.png](assets/"+id+"-shot.png)\n")
	gittest.RunGit(t, git, planter, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "-m", "twins")
	gittest.RunGit(t, git, planter, "push", "-q")
}

func labelOn(t *testing.T, clone, id, name string) {
	t.Helper()
	if err := label(openBoard(t, clone), id, name); err != nil {
		t.Fatal(err)
	}
}

func twinsSettled(id string) map[string]string {
	return map[string]string{id + "-Shot.png": "the first\n", id + "-shot-2.png": "the second one\n"}
}

// Upstream holds the two names already. However this checkout meets them, one
// sync settles them for everybody.
func TestSyncSettlesNamesPublishedApartOnlyInCase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, git, cloneA, cloneB, id, other string)
	}{
		{"nothing to replay", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			publishTwins(t, git, cloneA, id)
		}},
		{"a commit that stops the rebase", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			noteOn(t, cloneA, other, "from A")
			if _, err := openBoard(t, cloneA).Move(other, "ready"); err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneA)
			publishTwins(t, git, cloneA, id)
			noteOn(t, cloneB, other, "from B")
			labelOn(t, cloneB, other, "b")
		}},
		{"an edit under way", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			publishTwins(t, git, cloneA, id)
			labelOn(t, cloneB, other, "b")
		}},
		{"git pulled them by hand", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			publishTwins(t, git, cloneA, id)
			gittest.RunGit(t, git, cloneB, "pull", "-q", "--rebase")
			labelOn(t, cloneB, other, "b")
		}},
		{"this checkout has the first, and a commit to replay", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			attachTo(t, cloneA, id, "Shot.png", "the first\n")
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)
			publishTwins(t, git, cloneA, id)
			labelOn(t, cloneB, other, "b")
		}},
		{"this checkout has the first, and nothing to replay", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			attachTo(t, cloneA, id, "Shot.png", "the first\n")
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)
			publishTwins(t, git, cloneA, id)
		}},
		{"this checkout has the second, and a commit to replay", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			attachTo(t, cloneA, id, "shot.png", "the second one\n")
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)
			publishTwins(t, git, cloneA, id)
			labelOn(t, cloneB, other, "b")
		}},
		{"the push is refused, and upstream moves on", func(t *testing.T, git, cloneA, cloneB, id, other string) {
			publishTwins(t, git, cloneA, id)
			hook := filepath.Join(cloneB, ".git/hooks/pre-push")
			if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { // #nosec G306 -- a hook has to be executable
				t.Fatal(err)
			}
			if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err == nil || p.Pushed {
				t.Fatalf("Sync = %+v, %v; want the hook to refuse the push", p, err)
			}
			if err := os.Remove(hook); err != nil {
				t.Fatal(err)
			}
			planter := filepath.Join(t.TempDir(), "planter")
			gittest.RunGit(t, git, filepath.Dir(planter), "clone", "-q", "--no-checkout", originOf(t, git, cloneA), planter)
			gittest.RunGit(t, git, planter, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "--only", "-m", "on top")
			gittest.RunGit(t, git, planter, "push", "-q")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			id := sharedTask(t, git, cloneA, cloneB, false)
			other := sharedTask(t, git, cloneA, cloneB, false)
			tc.do(t, git, cloneA, cloneB, id, other)
			syncGoesOn(t, git, cloneB)
			for _, clone := range []string{cloneA, cloneB, cloneA} {
				noteOn(t, clone, other, "goes on")
				syncGoesOn(t, git, clone)
				wantAssets(t, git, clone, twinsSettled(id))
				wantBody(t, clone, id, "![Shot.png](assets/"+id+"-Shot.png)", "![shot.png](assets/"+id+"-shot-2.png)")
			}
		})
	}
}

// Two clones settle the names at once, and do the same.
func TestTwoClonesSettleNamesPublishedApartOnlyInCaseAlike(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	publishTwins(t, git, cloneA, id)
	for _, clone := range []string{cloneA, cloneB} {
		gittest.RunGit(t, git, clone, "pull", "-q", "--rebase")
		r, err := gitrepo.Open(context.Background(), clone)
		if err != nil {
			t.Fatal(err)
		}
		s := &syncRun{a: openBoard(t, clone), ctx: context.Background(), r: r, spec: ".furrow", p: &SyncProgress{}}
		if err := s.ownAssetNames(); err != nil {
			t.Fatal(err)
		}
		if split, err := s.splitAssetTwins(false); err != nil || !split {
			t.Fatalf("splitAssetTwins = %v, %v; want the names settled", split, err)
		}
	}
	for _, clone := range []string{cloneA, cloneB, cloneA} {
		syncGoesOn(t, git, clone)
		wantAssets(t, git, clone, twinsSettled(id))
	}
}

// The rebase that brings the two names stops on a real conflict and is taken
// back: the checkout is as it was, whatever the disk made of the names.
func TestSyncTakesBackARebaseThatMetNamesApartOnlyInCase(t *testing.T) {
	t.Parallel()
	for has, text := range map[string]string{"neither": "", "Shot.png": "the first\n", "shot.png": "the second one\n"} {
		t.Run("this checkout has "+has, func(t *testing.T) {
			t.Parallel()
			takeBackARebase(t, has, text)
		})
	}
}

func takeBackARebase(t *testing.T, has, text string) {
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	other := sharedTask(t, git, cloneA, cloneB, false)
	if text != "" {
		attachTo(t, cloneA, id, has, text)
		syncGoesOn(t, git, cloneA)
		syncGoesOn(t, git, cloneB)
	}
	due := func(clone, day string) {
		if _, _, _, err := openBoard(t, clone).Set(other, SetOpts{Due: &day}); err != nil {
			t.Fatal(err)
		}
	}
	due(cloneA, "2030-01-01")
	syncGoesOn(t, git, cloneA)
	publishTwins(t, git, cloneA, id)
	due(cloneB, "2030-02-02")
	syncStops(t, git, cloneB)
	if text != "" {
		wantAssets(t, git, cloneB, map[string]string{id + "-" + has: text})
	}
	due(cloneB, "2030-01-01")
	syncGoesOn(t, git, cloneB)
	wantAssets(t, git, cloneB, twinsSettled(id))
}

// A pull-only sync makes no commit, so it says what will: after the pull that
// brings the names, and before the next one, which git would refuse.
func TestPullOnlySyncNamesTheSyncThatSettlesNamesApartOnlyInCase(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	publishTwins(t, git, cloneA, id)
	b := openBoard(t, cloneB)
	if p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || !p.Pulled {
		t.Fatalf("Sync = %+v, %v; want it pulled", p, err)
	}
	if notes := strings.Join(b.TakeNotes(), "\n"); !strings.Contains(notes, "`furrow sync`") {
		t.Errorf("notes = %q; want the plain sync named", notes)
	}
	_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	s := &syncRun{a: b}
	if folds := s.foldsCase(); folds != (err != nil) {
		t.Errorf("a second --pull-only = %v on a disk that folds case: %v", err, folds)
	}
	if err != nil {
		if fe := core.AsError(err); fe.Kind != core.KindSyncConflict || !strings.Contains(fe.Msg, "run `furrow sync`") {
			t.Errorf("the stop does not name the plain sync: %v", err)
		}
	}
	syncGoesOn(t, git, cloneB)
	wantAssets(t, git, cloneB, twinsSettled(id))
}

// With a commit of its own to replay, a pull-only sync on a disk that folds
// case cannot go through the names; it leaves the checkout as it was.
func TestPullOnlySyncWithACommitStopsAtNamesApartOnlyInCase(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	other := sharedTask(t, git, cloneA, cloneB, false)
	attachTo(t, cloneA, id, "Shot.png", "the first\n")
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)
	publishTwins(t, git, cloneA, id)
	labelOn(t, cloneB, other, "b")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "not published")

	b := openBoard(t, cloneB)
	p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true})
	if folds := (&syncRun{a: b}).foldsCase(); folds != (err != nil) || p.Pulled == folds {
		t.Fatalf("Sync = %+v, %v on a disk that folds case: %v", p, err, folds)
	}
	if err != nil {
		if fe := core.AsError(err); fe.Kind != core.KindSyncConflict || !strings.Contains(fe.Msg, "run `furrow sync`") {
			t.Errorf("the stop does not name the plain sync: %v", err)
		}
		wantAssets(t, git, cloneB, map[string]string{id + "-Shot.png": "the first\n"})
	}
	syncGoesOn(t, git, cloneB)
	wantAssets(t, git, cloneB, twinsSettled(id))
}
