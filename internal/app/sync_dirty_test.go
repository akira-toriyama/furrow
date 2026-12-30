package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// appendToBody is an edit made by hand: the text goes to the end of the body's
// file, and no furrow process hears of it.
func appendToBody(t *testing.T, clone, id, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(clone, DirName, "bodies", id+".md"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// conflictDetail is one key of a sync-conflict's details, the zero value when
// it is absent or of another type.
func conflictDetail[T any](fe *core.Error, key string) T {
	details, _ := fe.Details.(map[string]any)
	v, _ := details[key].(T)
	return v
}

// assertNothingBegun checks that a sync stopped before its rebase: the branch
// is where it was, and nothing is stashed or midway.
func assertNothingBegun(t *testing.T, git, clone, head string) {
	t.Helper()
	if got := strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "HEAD")); got != head {
		t.Errorf("HEAD = %s, want it left at %s", got, head)
	}
	if out := gittest.RunGit(t, git, clone, "stash", "list"); out != "" {
		t.Errorf("stash = %q; want nothing stashed", out)
	}
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(clone, ".git", dir)); err == nil {
			t.Errorf(".git/%s is there: a rebase is midway", dir)
		}
	}
	if out := gittest.RunGit(t, git, clone, "diff", "--name-only", "--diff-filter=U"); out != "" {
		t.Errorf("unmerged paths: %q", out)
	}
}

// An uncommitted hand edit of a body went into another file when upstream had
// removed that body: git's autostash re-applies with rename detection, and the
// removed body is much like the one its task was added again with, or like its
// own copy under archive/. The sync exited 0, and the next plain one published
// an archived body's edit unasked (t-b8c8). Sync stops before the rebase, with
// the edit where its author left it, and says how to go on.
func TestSyncStopsBeforeAnEditOfARemovedBodyGoesElsewhere(t *testing.T) {
	t.Parallel()
	const text, wip = "para one\n\npara two\n\npara three", "WIP of the first\n"
	for _, tc := range []struct {
		name string
		// upstream removes the body of id on the other clone, and returns where
		// git used to put the edit, relative to the board.
		upstream func(t *testing.T, b *App, id string) (elsewhere string)
		pullOnly bool
		archived bool
	}{
		{name: "removed, and one like it added", upstream: func(t *testing.T, b *App, id string) string {
			if _, err := b.RemoveTasks([]string{id}, RemoveOpts{Apply: true}); err != nil {
				t.Fatal(err)
			}
			twin, err := b.Add("same", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.AddNote(twin.ID, text); err != nil {
				t.Fatal(err)
			}
			return core.BodyPath(twin.ID)
		}},
		{name: "archived", upstream: func(t *testing.T, b *App, id string) string {
			if _, err := b.ArchiveIDs([]string{id}, false); err != nil {
				t.Fatal(err)
			}
			return "archive/" + core.BodyPath(id)
		}, archived: true},
		{name: "archived, met by a pull-only sync", upstream: func(t *testing.T, b *App, id string) string {
			if _, err := b.ArchiveIDs([]string{id}, false); err != nil {
				t.Fatal(err)
			}
			return "archive/" + core.BodyPath(id)
		}, archived: true, pullOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			a := openBoard(t, cloneA)
			first, err := a.Add("same", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.AddNote(first.ID, text); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Done(first.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Sync(context.Background(), SyncOpts{AllBodies: true}); err != nil {
				t.Fatal(err)
			}
			b := openBoard(t, cloneB)
			if _, err := b.Sync(context.Background(), SyncOpts{}); err != nil {
				t.Fatal(err)
			}
			elsewhere := tc.upstream(t, b, first.ID)
			if _, err := b.Sync(context.Background(), SyncOpts{AllBodies: true}); err != nil {
				t.Fatal(err)
			}

			appendToBody(t, cloneA, first.ID, wip)
			edited := readFile(t, cloneA, ".furrow/bodies/"+first.ID+".md")
			head := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD"))
			path := ".furrow/" + core.BodyPath(first.ID)

			for range 2 { // the second sync finds what the first left
				p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{PullOnly: tc.pullOnly})
				fe := core.AsError(err)
				if fe == nil || fe.Kind != core.KindSyncConflict {
					t.Fatalf("Sync = %+v, %v; want sync-conflict", p, err)
				}
				if paths := conflictDetail[[]string](fe, "paths"); !slices.Equal(paths, []string{path}) {
					t.Errorf("details.paths = %v, want [%s]", paths, path)
				}
				if !p.Conflict || p.Committed || p.Pulled || p.Pushed || len(p.PendingBodies) != 0 {
					t.Errorf("progress = %+v; want a conflict and nothing else, the body not listed as one --include-body commits", p)
				}
				for _, want := range []string{path, "checkout HEAD -- " + path, "nothing is stashed"} {
					if !strings.Contains(fe.Msg, want) {
						t.Errorf("the message must carry %q: %s", want, fe.Msg)
					}
				}
				if got := strings.Contains(fe.Msg, "`furrow unarchive "+first.ID+"`"); got != tc.archived {
					t.Errorf("the message names unarchive: %v, want %v: %s", got, tc.archived, fe.Msg)
				}
				assertNothingBegun(t, git, cloneA, head)
				if got := readFile(t, cloneA, path); got != edited {
					t.Errorf("the edited body = %q, want it as its author left it, %q", got, edited)
				}
				if _, err := os.Stat(filepath.Join(cloneA, DirName, filepath.FromSlash(elsewhere))); err == nil {
					t.Errorf("%s is there: the rebase ran", elsewhere)
				}
			}

			// The way out the message names, which drops an edit that is staged too.
			gittest.RunGit(t, git, cloneA, "add", "--", path)
			gittest.RunGit(t, git, cloneA, "checkout", "HEAD", "--", path)
			p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{PullOnly: tc.pullOnly})
			if err != nil || !p.Pulled {
				t.Fatalf("Sync after the edit was dropped = %+v, %v; want it pulled", p, err)
			}
			if got := readFile(t, cloneA, ".furrow/"+elsewhere); strings.Contains(got, wip) {
				t.Errorf("%s holds the edit of another file:\n%s", elsewhere, got)
			}
		})
	}
}

// A file this checkout deleted needs no decision when upstream removed it too:
// the stop is for an edit that would have nowhere to go.
func TestSyncPullsARemovalThisCheckoutHasUncommittedToo(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	a := openBoard(t, cloneA)
	gone, err := a.Add("gone on both sides", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	b := openBoard(t, cloneB)
	if _, err := b.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RemoveTasks([]string{gone.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).RemoveTasks([]string{gone.ID}, RemoveOpts{Apply: true}); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil || !p.Pulled || p.Unpublished != nil {
		t.Fatalf("Sync = %+v, %v; want the removal pulled and nothing left to publish", p, err)
	}
	if out := gittest.RunGit(t, git, cloneA, "status", "--porcelain"); out != "" {
		t.Errorf("status = %q; want a clean checkout", out)
	}
}

// A pull-only sync commits nothing, so this checkout's uncommitted shards went
// through the rebase in git's autostash, and came back as text. Every write
// advances `updated`: a shard both sides had written conflicted there whatever
// else they had changed, and git left its markers in the file. No command
// could read the board after that, and the `git stash pop` the error named
// failed on the unmerged index (t-b8c8). The shard now goes through the rebase
// as it does in a plain sync, and is uncommitted again afterwards.
func TestSyncPullOnlyMergesAnUncommittedShardWithUpstreams(t *testing.T) {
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
	upstream := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD"))
	shardPath := ".furrow/tasks/" + id + ".json"

	s := openBoard(t, cloneB)
	p, err := s.Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil {
		t.Fatalf("a pull-only sync must merge the two writes: %v (progress %+v)", err, p)
	}
	if p.Committed || !p.Pulled || p.Pushed || p.Conflict || len(p.PendingStash) != 0 {
		t.Errorf("progress = %+v; want pulled, and nothing committed, pushed or stashed", p)
	}
	if !slices.Equal(p.MergedShards, []string{shardPath}) {
		t.Errorf("merged_shards = %v, want [%s]", p.MergedShards, shardPath)
	}
	if u := p.Unpublished; u == nil || u.Commits != 0 || u.Files != 1 {
		t.Errorf("unpublished = %+v; want the one shard, and no commit", u)
	}
	if notes := s.TakeNotes(); len(notes) != 0 {
		t.Errorf("notes = %q; want none", notes)
	}
	// The branch has upstream's commits and no other: the write is uncommitted
	// as it was.
	if got := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")); got != upstream {
		t.Errorf("HEAD = %s, want upstream's %s and no commit of this sync", got, upstream)
	}
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != " M "+shardPath+"\n" {
		t.Errorf("status = %q; want the shard alone, changed and not staged, as the write left it", out)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" {
		t.Errorf("stash = %q; want nothing stashed", out)
	}
	tk, _, err := openBoard(t, cloneB).Get(id)
	if err != nil {
		t.Fatalf("the board must be readable after the pull: %v", err)
	}
	if tk.Lane != "done" || len(tk.Checklist) != 1 || !tk.Checklist[0].Done || !tk.Updated.Equal(t2) {
		t.Errorf("task = lane %q, checklist %+v, updated %v; want upstream's close and this checkout's tick", tk.Lane, tk.Checklist, tk.Updated)
	}

	// A plain sync then publishes what the pull-only one merged.
	if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); err != nil || !p.Complete {
		t.Fatalf("plain sync = %+v, %v; want it complete", p, err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(shardBytes(t, cloneA, id), shardBytes(t, cloneB, id)) {
		t.Errorf("the clones differ after the merge was published")
	}
}

// What a pull-only sync cannot merge it leaves as it found it: the rebase is
// aborted, the commit that carried the files is taken back, and the board
// reads as before. upstream writes on clone A, at t1; local writes on clone B,
// at t2, and is not committed.
func TestSyncPullOnlyLeavesWhatItCannotMergeAsItWas(t *testing.T) {
	t.Parallel()
	setConfig := func(key, value string) func(t *testing.T, a *App, id string) {
		return func(t *testing.T, a *App, _ string) {
			if _, err := a.ConfigSetBoard(key, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name            string
		upstream, local func(t *testing.T, a *App, id string)
		path            func(id string) string
		fields          []string
	}{
		{name: "a field both sides set", upstream: func(t *testing.T, a *App, id string) {
			if _, err := a.Move(id, "ready"); err != nil {
				t.Fatal(err)
			}
		}, local: func(t *testing.T, a *App, id string) {
			if _, err := a.Move(id, "backlog"); err != nil {
				t.Fatal(err)
			}
		}, path: func(id string) string { return ".furrow/tasks/" + id + ".json" }, fields: []string{"lane"}},
		// The move went into archive/ unasked: git paired the shard upstream
		// had archived with its copy there.
		{name: "a task upstream archived", upstream: func(t *testing.T, a *App, id string) {
			if _, err := a.Done(id); err != nil {
				t.Fatal(err)
			}
			if _, err := a.ArchiveIDs([]string{id}, false); err != nil {
				t.Fatal(err)
			}
		}, local: func(t *testing.T, a *App, id string) {
			if _, err := a.Move(id, "backlog"); err != nil {
				t.Fatal(err)
			}
		}, path: func(id string) string { return ".furrow/tasks/" + id + ".json" }},
		{name: "a config key both sides set", upstream: setConfig("revisit.stale_days", "10"), local: setConfig("revisit.stale_days", "11"),
			path: func(string) string { return ".furrow/config.toml" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			tc.upstream(t, boardAt(t, cloneA, t1), id)
			if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
				t.Fatal(err)
			}
			tc.local(t, boardAt(t, cloneB, t2), id)
			path := tc.path(id)
			written := readFile(t, cloneB, path)
			head := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"))

			s := openBoard(t, cloneB)
			p, err := s.Sync(context.Background(), SyncOpts{PullOnly: true})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindSyncConflict {
				t.Fatalf("Sync = %+v, %v; want sync-conflict", p, err)
			}
			if paths := conflictDetail[[]string](fe, "paths"); !slices.Equal(paths, []string{path}) {
				t.Errorf("details.paths = %v, want [%s]", paths, path)
			}
			if fields := conflictDetail[map[string][]string](fe, "fields"); !slices.Equal(fields[path], tc.fields) {
				t.Errorf("details.fields = %v, want %v for the path", fields, tc.fields)
			}
			if !strings.Contains(fe.Msg, "this checkout's uncommitted writes are as they were") || strings.Contains(fe.Msg, "sync commit") {
				t.Errorf("the message must say what became of the writes, and name no commit: %s", fe.Msg)
			}
			if p.Committed || p.Pulled || !p.Conflict {
				t.Errorf("progress = %+v; want a conflict, nothing committed or pulled", p)
			}
			if notes := s.TakeNotes(); len(notes) != 0 {
				t.Errorf("notes = %q; want none", notes)
			}
			assertNothingBegun(t, git, cloneB, head)
			if got := readFile(t, cloneB, path); got != written {
				t.Errorf("%s = %q, want it as it was written, %q", path, got, written)
			}
			if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != " M "+path+"\n" {
				t.Errorf("status = %q; want the one file, changed and not staged, as it was", out)
			}
			if _, _, err := openBoard(t, cloneB).Get(id); err != nil {
				t.Errorf("the board must be readable after the stop: %v", err)
			}
			if _, err := os.Stat(filepath.Join(cloneB, DirName, "archive")); err == nil {
				t.Error("archive/ is there: upstream's commit was taken in")
			}
		})
	}
}

// Machine-written files that are no shard merge as text, as they do in a plain
// sync: two config keys set on the two sides both stand.
func TestSyncPullOnlyMergesAnUncommittedConfigKeyWithUpstreams(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	if _, err := openBoard(t, cloneA).ConfigSetBoard("priority.step", "20"); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).ConfigSetBoard("revisit.stale_days", "11"); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil || !p.Pulled || p.Committed {
		t.Fatalf("Sync = %+v, %v; want it pulled and nothing committed", p, err)
	}
	config := readFile(t, cloneB, ".furrow/config.toml")
	for _, want := range []string{"\nstep = 20\n", "\nstale_days = 11\n"} {
		if !strings.Contains(config, want) {
			t.Errorf("config.toml lacks %q after the pull", want)
		}
	}
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != " M .furrow/config.toml\n" {
		t.Errorf("status = %q; want config.toml alone, changed and not staged", out)
	}
	if got, want := gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"), gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD"); got != want {
		t.Errorf("HEAD = %s, want upstream's %s and no commit of this sync", got, want)
	}
}

// The commit a pull-only sync holds its files in is gone when upstream had
// every change in it: the rebase drops such a commit, and there is none to
// take back.
func TestSyncPullOnlyWhoseWriteUpstreamAlreadyHas(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, _ := mergeClones(t)
	for _, clone := range []string{cloneA, cloneB} {
		if _, err := boardAt(t, clone, t1).Done(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	if err != nil || !p.Pulled || p.Unpublished != nil {
		t.Fatalf("Sync = %+v, %v; want it pulled with nothing left to publish", p, err)
	}
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
		t.Errorf("status = %q; want a clean checkout", out)
	}
	if got, want := gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"), gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD"); got != want {
		t.Errorf("HEAD = %s, want upstream's %s", got, want)
	}
}

// A task both clones closed and archived. This checkout's files of the archive
// are in no commit, and git tracks none of them yet: a plain sync commits them
// first, and a --pull-only sync left them to git, which begins no rebase onto
// a commit that has a file where the working tree has an untracked one. The
// sync stopped with git-failed, over files a plain one merges. They are held
// through the rebase as the tracked ones are (hold), whether the archive is
// new to this checkout or has other tasks in it already.
func TestSyncPullOnlyMergesTheArchiveOfATaskBothClonesArchived(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		tracked bool // git tracks archive/ already: an older task is in it
	}{
		{"the archive is new to this checkout", false},
		{"the archive holds another task already", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			if c.tracked {
				old, err := openBoard(t, cloneA).Add("old", AddOpts{})
				if err != nil {
					t.Fatal(err)
				}
				archiveWith(t, boardAt(t, cloneA, t1.Add(-time.Hour)), old.ID, "long closed")
				syncBodies(t, cloneA)
				syncBodies(t, cloneB)
			}
			archiveWith(t, boardAt(t, cloneA, t1), id, "closed by a")
			syncBodies(t, cloneA)
			archiveWith(t, boardAt(t, cloneB, t2), id, "closed by b")
			upstream := strings.TrimSpace(gittest.RunGit(t, git, cloneA, "rev-parse", "HEAD"))
			body, shard := DirName+"/archive/bodies/"+id+".md", DirName+"/archive/tasks/"+id+".json"
			if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall", "--", body, shard); out != "?? "+body+"\n?? "+shard+"\n" {
				t.Fatalf("status before the pull = %q; want the archived files untracked", out)
			}

			b := openBoard(t, cloneB)
			p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true})
			if err != nil || p.Committed || !p.Pulled || p.Pushed || p.Conflict {
				t.Fatalf("Sync --pull-only = %+v, %v; want a pull that commits and pushes nothing", p, err)
			}
			const want = "# shared\n\nclosed by a\n\nclosed by b\n"
			if got := readFile(t, cloneB, body); got != want {
				t.Errorf("archived body = %q; want %q", got, want)
			}
			if got := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")); got != upstream {
				t.Errorf("HEAD = %s, want upstream's %s and no commit of this sync", got, upstream)
			}
			if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall"); out != " M "+body+"\n M "+shard+"\n" {
				t.Errorf("status = %q; want the two files of the archive, changed and not staged", out)
			}
			if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" {
				t.Errorf("stash = %q; want nothing stashed", out)
			}
			assertNoPullRecord(t, cloneB)

			if p, _ := syncBodies(t, cloneB); !p.Complete {
				t.Fatalf("plain sync = %+v; want it complete", p)
			}
			syncBodies(t, cloneA)
			for _, path := range []string{body, shard} {
				if a, b := readFile(t, cloneA, path), readFile(t, cloneB, path); a != b {
					t.Errorf("%s differs between the clones: %q and %q", path, a, b)
				}
			}
			if got := readFile(t, cloneA, body); got != want {
				t.Errorf("archived body in the other clone = %q; want %q", got, want)
			}
		})
	}
}

// The same archive, where the two shards do not merge: the rebase is aborted,
// and the files are untracked again, as `furrow archive` left them.
func TestSyncPullOnlyLeavesAnArchiveItCannotMergeUntracked(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	retitle := func(a *App, title string) {
		t.Helper()
		if _, _, _, err := a.Set(id, SetOpts{Title: &title}); err != nil {
			t.Fatal(err)
		}
	}
	retitle(boardAt(t, cloneA, t1), "a's title")
	archiveWith(t, boardAt(t, cloneA, t1), id, "closed by a")
	syncBodies(t, cloneA)
	retitle(boardAt(t, cloneB, t2), "b's title")
	archiveWith(t, boardAt(t, cloneB, t2), id, "closed by b")
	head := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"))
	before := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall")
	body, shard := DirName+"/archive/bodies/"+id+".md", DirName+"/archive/tasks/"+id+".json"
	if !strings.Contains(before, "?? "+shard+"\n") {
		t.Fatalf("status before the pull = %q; want the archived shard untracked", before)
	}
	written := map[string]string{body: readFile(t, cloneB, body), shard: readFile(t, cloneB, shard)}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("Sync = %+v, %v; want sync-conflict", p, err)
	}
	if paths := conflictDetail[[]string](fe, "paths"); !slices.Equal(paths, []string{shard}) {
		t.Errorf("details.paths = %v, want [%s]", paths, shard)
	}
	if !strings.Contains(fe.Msg, "this checkout's uncommitted writes are as they were") {
		t.Errorf("the message must say what became of the writes: %s", fe.Msg)
	}
	assertNothingBegun(t, git, cloneB, head)
	if after := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall"); after != before {
		t.Errorf("status = %q; want it as before the pull, %q", after, before)
	}
	for path, text := range written {
		if got := readFile(t, cloneB, path); got != text {
			t.Errorf("%s = %q, want it as it was written, %q", path, got, text)
		}
	}
}

// archiveWith closes id with a note and archives it.
func archiveWith(t *testing.T, a *App, id, note string) {
	t.Helper()
	if _, err := a.DoneNote(id, note); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ArchiveIDs([]string{id}, false); err != nil {
		t.Fatal(err)
	}
}

// assertPlainSyncFirst fails unless msg, a pull-only sync's over untracked files
// of furrow's own, names the plain sync before the move, and no delete.
func assertPlainSyncFirst(t *testing.T, msg string) {
	t.Helper()
	plain, move := strings.Index(msg, "Run `furrow sync` without --pull-only"), strings.Index(msg, "out of the working tree")
	if plain < 0 || move < plain || strings.Contains(msg, "delete") {
		t.Errorf("the message must name the plain sync first, then the move, and no delete: %s", msg)
	}
}

// The body and the shard of a task both clones unarchived are untracked here,
// where upstream has them, and a --pull-only sync leaves them to git as it does
// an attached file. The message told the operator to move them out of the
// working tree or delete them, and the plain sync it did not name merges them.
func TestSyncPullOnlyNamesThePlainSyncOverATaskBothClonesUnarchived(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	archiveWith(t, boardAt(t, cloneA, t1), id, "done")
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	for clone, at := range map[string]time.Time{cloneA: t1, cloneB: t2} {
		if _, err := boardAt(t, clone, at.Add(time.Hour)).Unarchive([]string{id}); err != nil {
			t.Fatal(err)
		}
	}
	syncBodies(t, cloneA, id)

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, "bodies/"+id+".md") || p.Pulled {
		t.Fatalf("Sync --pull-only = %+v, %v; want git-failed that names the body", p, err)
	}
	assertPlainSyncFirst(t, fe.Msg)
	if p, _ := syncBodies(t, cloneB, id); !p.Complete {
		t.Fatalf("plain sync = %+v; want it complete", p)
	}
}

// A file that is not furrow's stays in the way of the plain sync too, so it is
// to be moved first, and the message keeps the two apart. Alone, it gets the
// words a plain sync has for it.
func TestSyncPullOnlySaysWhichUntrackedFileToMove(t *testing.T) {
	t.Parallel()
	for name, attached := range map[string]bool{"beside an attached file": true, "alone": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
			asset := ""
			if attached {
				for clone, at := range map[string]time.Time{cloneA: t1, cloneB: t2} {
					att, err := boardAt(t, clone, at).Attach(id, "shot.txt", []byte(clone))
					if err != nil {
						t.Fatal(err)
					}
					asset = DirName + "/bodies/assets/" + att.Name
				}
			}
			writeFiles(t, cloneA, map[string]string{"notes.md": "A's\n"})
			writeFiles(t, cloneB, map[string]string{"notes.md": "B's\n"})
			gittest.RunGit(t, git, cloneA, "add", "-A")
			gittest.RunGit(t, git, cloneA, "commit", "-qm", "a file and the board")
			gittest.RunGit(t, git, cloneA, "push", "-q")

			_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindGitFailed {
				t.Fatalf("Sync --pull-only = %v; want git-failed", err)
			}
			want := "Move it out of the working tree (or delete it), then re-run `furrow sync --pull-only`"
			if attached {
				want = "Move notes.md out of the working tree (or delete it), then re-run `furrow sync` without --pull-only: that commits " + asset + " before the pull"
			}
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("message = %s\nwant it to say %q", fe.Msg, want)
			}
		})
	}
}

// A file both clones attached to one task under one name is untracked here,
// where upstream has a file. The rebase keeps both, this checkout's under a
// second name, and writes that name into the link of the body its commit
// holds. A --pull-only sync holds no body of the board, so held with the
// archive's untracked files, the attached one went through with its link as
// written: the autostash merged the line into upstream's, the body named
// upstream's file alone, and this checkout's file was attached to nothing.
// The file is left to git, which begins no rebase over it, and the plain sync
// keeps both with a link each.
func TestSyncPullOnlyHoldsNoAttachedFileOfATaskOnTheBoard(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	if _, err := boardAt(t, cloneA, t1).Attach(id, "shot.txt", []byte("from a\n")); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA, id)
	att, err := boardAt(t, cloneB, t2).Attach(id, "shot.txt", []byte("from b\n"))
	if err != nil {
		t.Fatal(err)
	}
	asset := DirName + "/bodies/assets/" + att.Name
	head := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD"))
	before := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall")
	if !strings.Contains(before, "?? "+asset+"\n") {
		t.Fatalf("status before the pull = %q; want the attached file untracked", before)
	}
	body := bodyOf(t, cloneB, id)

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed || !strings.Contains(fe.Msg, asset) || p.Pulled {
		t.Fatalf("Sync --pull-only = %+v, %v; want git-failed that names %s", p, err, asset)
	}
	assertPlainSyncFirst(t, fe.Msg)
	assertNothingBegun(t, git, cloneB, head)
	assertNoPullRecord(t, cloneB)
	if after := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "-uall"); after != before {
		t.Errorf("status = %q; want it as before the pull, %q", after, before)
	}
	if got := readFile(t, cloneB, asset); got != "from b\n" {
		t.Errorf("%s = %q; want this checkout's file as it was attached", asset, got)
	}
	if got := bodyOf(t, cloneB, id); got != body {
		t.Errorf("body = %q; want it as it was written, %q", got, body)
	}

	if p, _ := syncBodies(t, cloneB, id); !p.Complete {
		t.Fatalf("plain sync = %+v; want it complete", p)
	}
	second := strings.TrimSuffix(att.Name, ".txt") + "-2.txt"
	got := bodyOf(t, cloneB, id)
	for _, name := range []string{att.Name, second} {
		if !strings.Contains(got, "(assets/"+name+")") {
			t.Errorf("body = %q; want a link to %s", got, name)
		}
	}
	if got := readFile(t, cloneB, DirName+"/bodies/assets/"+second); got != "from b\n" {
		t.Errorf("%s = %q; want this checkout's file", second, got)
	}
}
