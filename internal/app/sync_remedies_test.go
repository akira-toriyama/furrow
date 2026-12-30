package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// Both sides archived a task after setting one field differently. The stop
// said "set it with a furrow command on this checkout", and no furrow command
// sets a field of an archived task (not-found): a dead end (t-h455). The
// commands it prints go round by the board, and the test takes them.
func TestSyncNamesUnarchiveForAFieldDisputedOnATaskBothSidesArchived(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, true)
	for i, clone := range []string{cloneA, cloneB} {
		a := openBoard(t, clone)
		effort := i + 1
		if _, err := edit(a, id, SetOpts{Effort: &effort}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ArchiveIDs([]string{id}, false); err != nil {
			t.Fatal(err)
		}
	}
	syncGoesOn(t, git, cloneA)

	fe := syncStops(t, git, cloneB)
	for _, want := range []string{id + " is in the archive",
		"`furrow unarchive " + id + "`, `furrow set " + id + " --effort 1`, `furrow archive " + id + " --yes`"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q:\n%s", want, fe.Msg)
		}
	}
	b := openBoard(t, cloneB)
	if _, err := edit(b, id, SetOpts{Effort: new(int)}); err == nil {
		t.Fatal("a set on the archived task went through: the sentence is not needed any more")
	}
	if _, err := b.Unarchive([]string{id}); err != nil {
		t.Fatal(err)
	}
	theirs := 1
	if _, err := edit(b, id, SetOpts{Effort: &theirs}); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneB).ArchiveIDs([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneB)
}

// This checkout attached two files under one name, in two commits, and
// upstream attached one too. The pull moves the first out of upstream's way,
// to the name the second has, and the second then meets this checkout's own
// file: the note said "upstream's keeps that name" of it (t-h455).
func TestSyncSaysWhoseFileKeepsTheNameASecondAttachMeets(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	attachTo(t, cloneA, id, "shot.txt", "A's bytes\n")
	syncGoesOn(t, git, cloneA)

	if name := attachTo(t, cloneB, id, "shot.txt", "B's first\n"); name != id+"-shot.txt" {
		t.Fatalf("first attach is %s", name)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "the first attach")
	if name := attachTo(t, cloneB, id, "shot.txt", "B's second\n"); name != id+"-shot-2.txt" {
		t.Fatalf("second attach is %s", name)
	}

	b := syncGoesOn(t, git, cloneB)
	assets := ".furrow/bodies/assets/" + id
	notes := b.TakeNotes()
	var first, second string
	for _, n := range notes {
		switch {
		case strings.Contains(n, assets+"-shot-2-2.txt"):
			second = n
		case strings.Contains(n, assets+"-shot-2.txt"):
			first = n
		}
	}
	if !strings.Contains(first, "upstream's keeps that name") {
		t.Errorf("the first file met upstream's: %q (all: %q)", first, notes)
	}
	if second == "" || strings.Contains(second, "upstream's keeps") || !strings.Contains(second, "this checkout's earlier file keeps that name") {
		t.Errorf("the second file met this checkout's own, moved there by the pull: %q (all: %q)", second, notes)
	}
	for name, want := range map[string]string{"-shot.txt": "A's bytes\n", "-shot-2.txt": "B's first\n", "-shot-2-2.txt": "B's second\n"} {
		if got := readFile(t, cloneB, assets+name); got != want {
			t.Errorf("%s = %q, want %q", assets+name, got, want)
		}
	}
	noLintErrors(t, cloneB)
}

// An autocommit board in a checkout where a rebase died before it began. The
// warning said "finish or abort it", and git refuses both for such a rebase;
// doctor named `furrow sync`, which clears it (t-pfkj). With the board lock,
// the write is refused before it is made; a write that got past the lock is
// told the same as doctor tells.
func TestAutoCommitNamesSyncForARebaseThatDied(t *testing.T) {
	t.Parallel()
	_, clone, _ := deadRebaseClone(t)
	ctx := context.Background()

	a := openBoard(t, clone)
	_, err := a.LockBoard(ctx)
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBoardBusy || !strings.Contains(fe.Msg, "run furrow sync") {
		t.Fatalf("LockBoard = %v; want the write refused, and furrow sync named", err)
	}

	a = openBoard(t, clone)
	a.AutoCommit = true
	if _, err := a.Add("written past the lock", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(a.AutoCommitFlush(ctx, "add", nil, nil).Warnings, "\n")
	if !strings.Contains(warnings, "a git rebase is in progress") || !strings.Contains(warnings, "run `furrow sync`") {
		t.Errorf("the warning must name furrow sync: %s", warnings)
	}
	if strings.Contains(warnings, "finish or abort it") {
		t.Errorf("the warning names what git refuses for this rebase: %s", warnings)
	}
}

// A pull stopped on a conflict, sync aborted the rebase, and git could not
// put the uncommitted changes back: it left them in the stash. Sync brings
// them back from its own copy, and one error then said both "recover them
// with git stash pop" and "that entry is a copy to drop, not to pop" — and
// that git had been writing upstream's files, which it had not (t-v565's
// review). It says the one thing that is so, and keeps the steps for the
// conflict. The entry git left is dropped with the files back: named as one
// to drop by hand, it was `stash@{0}` in a message whose sync went on to drop
// it, and that number is then another entry's.
func TestSyncSaysOneThingOfAStashItBroughtBackAfterAnAbort(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	for i, clone := range []string{cloneA, cloneB} {
		effort := i + 1
		if _, err := edit(openBoard(t, clone), id, SetOpts{Effort: &effort}); err != nil {
			t.Fatal(err)
		}
	}
	syncGoesOn(t, git, cloneA)

	// An edit by hand, which a plain sync leaves uncommitted, and a filter
	// that fails git's first write of it once the rebase has its state: the
	// write that brings the autostash back after the abort.
	body := filepath.Join(cloneB, DirName, "bodies", id+".md")
	if err := os.WriteFile(body, []byte("# one\n\nedited by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := failOnce(t, git, cloneB)

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict || !p.Conflict {
		t.Fatalf("Sync = %+v, %v; want it stopped on the effort both sides set", p, err)
	}
	if _, serr := os.Stat(failed); serr != nil {
		t.Fatalf("the filter never failed, so git put the autostash back itself: %v", serr)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); out != "" || len(p.PendingStash) != 0 {
		t.Fatalf("git stash list = %q, pending_stash = %+v; want the autostash git could not put back dropped", out, p.PendingStash)
	}
	if d, _ := fe.Details.(map[string]any); d["pending_stash"] != nil {
		t.Errorf("details = %v; want no pending_stash", fe.Details)
	}
	if got := readFile(t, cloneB, DirName+"/bodies/"+id+".md"); !strings.Contains(got, "edited by hand") {
		t.Fatalf("the body = %q; want the edit back in the working tree", got)
	}
	for _, want := range []string{"Decide those fields", "in the working tree again, and the stash entry that held the same changes is dropped (commit "} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q:\n%s", want, fe.Msg)
		}
	}
	for _, not := range []string{"stash pop", "stash drop", "stash@{", "NOT in your working tree", "git had begun to write upstream's files"} {
		if strings.Contains(fe.Msg, not) {
			t.Errorf("the message must not say %q:\n%s", not, fe.Msg)
		}
	}
	assertNoPullRecord(t, cloneB)
}

// The same stop, where git refuses the drop of the entry it left. The message
// names the entry for the reader to drop, and the sync leaves it there: it
// tried the drop once more as it ended, and where that one went through, the
// command in the message took whichever entry had moved to the number, here
// what an operator had stashed (t-rxzd).
func TestSyncLeavesTheStashEntryItNamedForTheReaderToDrop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git that refuses is a shell script")
	}
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	for i, clone := range []string{cloneA, cloneB} {
		effort := i + 1
		if _, err := edit(openBoard(t, clone), id, SetOpts{Effort: &effort}); err != nil {
			t.Fatal(err)
		}
	}
	syncGoesOn(t, git, cloneA)
	// What an operator stashed, below the entry git is about to leave.
	writeFiles(t, cloneB, map[string]string{"notes.txt": "an operator's\n"})
	gittest.RunGit(t, git, cloneB, "stash", "push", "-q", "-u", "-m", "an operator's", "--", "notes.txt")
	body := filepath.Join(cloneB, DirName, "bodies", id+".md")
	if err := os.WriteFile(body, []byte("# one\n\nedited by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	failOnce(t, git, cloneB)

	// A git that refuses the first `stash drop` it is asked for.
	bin, refused := t.TempDir(), filepath.Join(t.TempDir(), "refused")
	script := "#!/bin/sh\ncase \" $* \" in *' stash drop '*) [ -f '" + refused + "' ] || { : > '" + refused + "'; exit 1; };; esac\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("Sync = %v; want it stopped on the effort both sides set", err)
	}
	if _, serr := os.Stat(refused); serr != nil {
		t.Fatalf("no drop was refused, so this test tested nothing: %v", serr)
	}
	drop := "`git -C " + core.ShellQuote(toplevel(t, cloneB)) + " stash drop 'stash@{0}'` removes that entry"
	if !strings.Contains(fe.Msg, "git's own copy is still in the stash (stash@{0}) — "+drop) {
		t.Fatalf("the message must name the entry and %s:\n%s", drop, fe.Msg)
	}
	if got := readFile(t, cloneB, DirName+"/bodies/"+id+".md"); !strings.Contains(got, "edited by hand") {
		t.Fatalf("the body = %q; want the edit back in the working tree", got)
	}
	gittest.RunGit(t, git, cloneB, "stash", "drop", "stash@{0}")
	if out := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "stash", "list", "--format=%gs")); out != "On main: an operator's" {
		t.Errorf("git stash list after the command the message names = %q; want what the operator stashed, alone", out)
	}
}

// failOnce has git's first write of a *.md file fail, once the rebase in
// clone has written its state: the write that puts the autostash back.
func failOnce(t *testing.T, git, clone string) (failed string) {
	t.Helper()
	gitDir := filepath.ToSlash(filepath.Join(clone, ".git"))
	smudge := filepath.Join(clone, ".git", "fail-once")
	script := "#!/bin/sh\nif [ -f '" + gitDir + "/rebase-merge/orig-head' ] && [ ! -f '" + gitDir + "/failed' ]; then : > '" + gitDir + "/failed'; exit 1; fi\nexec cat\n"
	if err := os.WriteFile(smudge, []byte(script), 0o755); err != nil { //nolint:gosec // a filter must be executable
		t.Fatal(err)
	}
	writeFiles(t, clone, map[string]string{".git/info/attributes": "*.md filter=once\n"})
	for _, kv := range [][2]string{{"filter.once.smudge", "'" + filepath.ToSlash(smudge) + "'"}, {"filter.once.clean", "cat"}, {"filter.once.required", "true"}} {
		gittest.RunGit(t, git, clone, "config", kv[0], kv[1])
	}
	return filepath.Join(clone, ".git", "failed")
}

// The pull went through and git could not put the uncommitted changes back:
// they are in the stash, and sync stops as sync-stash-stranded, naming the
// pop. Before the pop a write went through in silence, on a board without
// them, and so did a plain sync, which took the note in the stash for
// published and dropped it from the record of the bodies furrow wrote
// (t-v565). Both are refused until the entry has left the stash.
func TestNothingIsWrittenWhileTheStashHoldsWhatSyncCouldNotPutBack(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	// Upstream has something new, and no *.md file: the filter is for the
	// autostash alone.
	writeFiles(t, cloneA, map[string]string{"pulled.txt": "upstream\n"})
	gittest.RunGit(t, git, cloneA, "add", "pulled.txt")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "upstream")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	// A --pull-only sync commits nothing, so the note goes into git's
	// autostash, and the filter fails git's write of it back.
	noteOn(t, cloneB, id, "a note the stash will hold")
	failed := failOnce(t, git, cloneB)
	ctx := context.Background()

	_, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{PullOnly: true})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncStashStranded {
		t.Fatalf("Sync = %v; want it stopped as sync-stash-stranded", err)
	}
	if _, serr := os.Stat(failed); serr != nil {
		t.Fatalf("the filter never failed: %v", serr)
	}
	body := DirName + "/bodies/" + id + ".md"
	if got, _ := os.ReadFile(filepath.Join(cloneB, filepath.FromSlash(body))); strings.Contains(string(got), "a note the stash will hold") {
		t.Fatalf("the body = %q; want it without the note, which is in the stash", got)
	}

	refused := func(err error, what string) {
		t.Helper()
		fe := core.AsError(err)
		if fe == nil || fe.Kind != core.KindSyncStashStranded || fe.Retryable {
			t.Fatalf("%s = %v; want it refused as sync-stash-stranded", what, err)
		}
		for _, want := range []string{"stash pop 'stash@{0}'`", "stash drop 'stash@{0}'`", body} {
			if !strings.Contains(fe.Msg, want) {
				t.Errorf("%s: the message must carry %q:\n%s", what, want, fe.Msg)
			}
		}
	}
	w := openBoard(t, cloneB)
	_, err = w.LockBoard(ctx)
	refused(err, "a write")
	_, err = openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	refused(err, "a sync")
	if got := gittest.RunGit(t, git, cloneB, "log", "--oneline", "@{u}..HEAD"); got != "" {
		t.Errorf("the refused sync committed:\n%s", got)
	}

	gittest.RunGit(t, git, cloneB, "stash", "pop", "stash@{0}")
	w = openBoard(t, cloneB)
	unlock, err := w.LockBoard(ctx)
	if err != nil {
		t.Fatalf("a write after the pop: %v", err)
	}
	unlock()
	if _, serr := os.Stat(strandedPath(filepath.Join(cloneB, DirName))); serr == nil {
		t.Error("the record outlived the entry it names")
	}
	// The note is still one furrow wrote: the sync publishes it unasked.
	p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	if err != nil || !p.Pushed || !slices.Contains(p.CommittedBodies, id) {
		t.Fatalf("the sync after the pop = %+v, %v; want the note published", p, err)
	}
}

// The stash is the repository's: an autostash it held before the pull may be
// another worktree's, and the record names only the entry this sync left. It
// named every autostash, so a write after the pop of this sync's own was
// refused, and told to pop the other one into this checkout.
func TestTheRecordNamesOnlyTheEntryItsSyncLeft(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	writeFiles(t, cloneA, map[string]string{"pulled.txt": "upstream\n"})
	gittest.RunGit(t, git, cloneA, "add", "pulled.txt")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "upstream")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	writeFiles(t, cloneB, map[string]string{"other.txt": "another worktree's\n"})
	gittest.RunGit(t, git, cloneB, "add", "other.txt")
	other := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "stash", "create"))
	gittest.RunGit(t, git, cloneB, "stash", "store", "-m", "autostash", other)
	gittest.RunGit(t, git, cloneB, "reset", "-q", "--hard")
	noteOn(t, cloneB, id, "a note the stash will hold")
	failOnce(t, git, cloneB)
	ctx := context.Background()

	_, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{PullOnly: true})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncStashStranded {
		t.Fatalf("Sync = %v; want it stopped as sync-stash-stranded", err)
	}
	record, err := os.ReadFile(strandedPath(filepath.Join(cloneB, DirName)))
	if err != nil || strings.Contains(string(record), other) {
		t.Fatalf("record = %q, %v; want one, without the entry that was there before the pull", record, err)
	}
	gittest.RunGit(t, git, cloneB, "stash", "pop", "stash@{0}")
	unlock, err := openBoard(t, cloneB).LockBoard(ctx)
	if err != nil {
		t.Fatalf("a write after the pop of the sync's own entry = %v; want it let through", err)
	}
	unlock()
	if out := gittest.RunGit(t, git, cloneB, "stash", "list", "--format=%H"); strings.TrimSpace(out) != other {
		t.Errorf("stash = %q; want the other autostash alone, untouched", out)
	}
}

// An entry of the stash that no sync of this checkout recorded refuses
// nothing: an operator's own, or one from before there was a record.
func TestAStashNobodyRecordedRefusesNoWrite(t *testing.T) {
	t.Parallel()
	git, _, clone := setupClones(t)
	store := filepath.Join(clone, DirName)
	if err := ensureLocalDir(store); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, clone, map[string]string{DirName + "/" + localDir + "/" + strandedStashRecord: strandedHeader + "0000000000000000000000000000000000000000\n"})
	writeFiles(t, clone, map[string]string{"notes.md": "mine\n"})
	gittest.RunGit(t, git, clone, "add", "notes.md")
	gittest.RunGit(t, git, clone, "stash", "push", "-q", "-m", "autostash")

	a := openBoard(t, clone)
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatalf("LockBoard = %v; want the write let through", err)
	}
	unlock()
	if _, serr := os.Stat(strandedPath(store)); serr == nil {
		t.Error("a record that names no entry of the stash must go")
	}
}

// An autostash another worktree stores while the pull runs is not this
// sync's either: the record names the entry with the tree of the pull's
// snapshot, which is what git's autostash took. It named every entry that was
// not there when the pull began.
func TestTheRecordLeavesOutAnAutostashStoredDuringThePull(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	id := sharedTask(t, git, cloneA, cloneB, false)
	writeFiles(t, cloneA, map[string]string{"pulled.txt": "upstream\n"})
	gittest.RunGit(t, git, cloneA, "add", "pulled.txt")
	gittest.RunGit(t, git, cloneA, "commit", "-qm", "upstream")
	gittest.RunGit(t, git, cloneA, "push", "-q")
	writeFiles(t, cloneB, map[string]string{"other.txt": "another worktree's\n"})
	gittest.RunGit(t, git, cloneB, "add", "other.txt")
	other := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "stash", "create"))
	gittest.RunGit(t, git, cloneB, "reset", "-q", "--hard")
	noteOn(t, cloneB, id, "a note the stash will hold")
	failOnce(t, git, cloneB)
	// The filter stores the other entry just before it fails git's write of
	// the autostash back.
	gitDir := filepath.ToSlash(filepath.Join(cloneB, ".git"))
	script := "#!/bin/sh\nif [ -f '" + gitDir + "/rebase-merge/orig-head' ] && [ ! -f '" + gitDir + "/failed' ]; then\n" +
		"  : > '" + gitDir + "/failed'\n  unset " + strings.Join(gittest.GitLocalEnvVars, " ") + "\n" +
		"  " + strconv.Quote(git) + " -C " + strconv.Quote(cloneB) + " stash store -m autostash " + other + " >/dev/null 2>&1\n  exit 1\nfi\nexec cat\n"
	if err := os.WriteFile(filepath.Join(cloneB, ".git", "fail-once"), []byte(script), 0o755); err != nil { //nolint:gosec // a filter must be executable
		t.Fatal(err)
	}
	ctx := context.Background()

	_, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{PullOnly: true})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncStashStranded {
		t.Fatalf("Sync = %v; want it stopped as sync-stash-stranded", err)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list", "--format=%H"); !strings.Contains(out, other) {
		t.Fatalf("stash = %q; the filter did not store the other entry", out)
	}
	record, err := os.ReadFile(strandedPath(filepath.Join(cloneB, DirName)))
	if entries := strings.Fields(strings.TrimPrefix(string(record), strandedHeader)); err != nil || len(entries) != 1 || entries[0] == other {
		t.Fatalf("record = %q, %v; want the sync's own entry alone", record, err)
	}
	gittest.RunGit(t, git, cloneB, "stash", "pop", "stash@{0}")
	unlock, err := openBoard(t, cloneB).LockBoard(ctx)
	if err != nil {
		t.Fatalf("a write after the pop of the sync's own entry = %v; want it let through", err)
	}
	unlock()
}
