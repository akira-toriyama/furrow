package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// copyLayout is the house layout the guard exists for: a board repo under a
// scope, one task committed, and a linked worktree of it beside the main
// checkout. It returns the board (the main worktree's .furrow), the worktree's
// root, and the task's id. No [[board]] is configured — each test declares its
// own, since that declaration is what the guard keys on.
func copyLayout(t *testing.T) (git, board, wt, id string) {
	t.Helper()
	t.Setenv(EnvBoard, "")
	t.Setenv(EnvDir, "")
	testutil.ConfigHome(t)
	git = gittest.GitOrSkip(t)
	scope := filepath.Join(t.TempDir(), "org")
	main := filepath.Join(scope, "projects")
	board = mustInitBoard(t, main)
	gittest.RunGit(t, git, main, "init", "-q", "-b", "main")
	a, err := Open(main)
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.Add("seed", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, main, "add", "-A")
	gittest.RunGit(t, git, main, "commit", "-q", "-m", "board")
	wt = filepath.Join(scope, "projects-topic")
	gittest.RunGit(t, git, main, "worktree", "add", "-q", wt, "-b", "topic")
	return git, board, wt, task.ID
}

func wantCopyRefusal(t *testing.T, what string, err error, board string) {
	t.Helper()
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindWorktreeCopy || fe.Code != core.CodeValidation {
		t.Fatalf("%s: err = %v, want kind %s at exit 2", what, err, core.KindWorktreeCopy)
	}
	if len(fe.Candidates) != 1 || canonicalPath(fe.Candidates[0]) != canonicalPath(board) {
		t.Errorf("%s: candidates = %v, want the board %s", what, fe.Candidates, board)
	}
}

// In a linked worktree of a configured board, reads answer from the copy
// behind a warning, and nothing writes it: not the store, not the archive
// store, not config.toml, not sync.
func TestWorktreeCopy_ReadsWarnAndWritesAreRefused(t *testing.T) {
	git, board, wt, id := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if canonicalPath(a.CopyOf) != canonicalPath(board) {
		t.Fatalf("CopyOf = %q, want the board %q", a.CopyOf, board)
	}
	if w := a.CopyWarning(); !strings.Contains(w, "FURROW_DIR="+a.CopyOf) || len(a.ScopeWarnings) != 0 {
		t.Errorf("the read warning must name the way to the board, apart from the scope warnings, got %q and %q", w, a.ScopeWarnings)
	}
	if _, _, err := a.Get(id); err != nil {
		t.Errorf("a read must still answer from the copy: %v", err)
	}

	_, err = a.Add("lands on the branch", AddOpts{})
	wantCopyRefusal(t, "add", err, board)
	_, err = a.AddNote(id, "prose")
	wantCopyRefusal(t, "note", err, board)
	_, err = a.ConfigSetBoard("lanes.default", "backlog")
	wantCopyRefusal(t, "config set", err, board)
	_, err = a.Sync(context.Background(), SyncOpts{})
	wantCopyRefusal(t, "sync", err, board)
	arc, err := a.archiveStore()
	if err != nil {
		t.Fatal(err)
	}
	wantCopyRefusal(t, "archive store", arc.Save(&core.Index{Tasks: []core.Task{}}), board)
	wantCopyRefusal(t, "upgrade's raise", a.Store.SetBoardVersion(core.SchemaVersion), board)

	if out := gittest.RunGit(t, git, wt, "status", "--porcelain"); out != "" {
		t.Errorf("a refused write left the copy dirty:\n%s", out)
	}
	// The schema answer is untouched: the copy is on a current layout, and
	// `furrow board` must not report the refusal as an outdated board. What
	// it reports is the copy: the board's path, and a pre-flight that says no.
	b := a.Board()
	if b.SchemaState != SchemaCurrent {
		t.Errorf("schema_state = %q, want %q", b.SchemaState, SchemaCurrent)
	}
	if canonicalPath(b.CopyOf) != canonicalPath(board) || b.Writable {
		t.Errorf("board in a copy: copy_of = %q, writable = %t; want the board %q and false", b.CopyOf, b.Writable, board)
	}
}

// A refused write reports no result. A lane change onto a held priority
// queues "placed at the lane's tail" while it edits; the copy's write gate
// then refuses the save, and the note must go with the write it described.
func TestWorktreeCopy_RefusedWriteLeavesNoResultNote(t *testing.T) {
	_, board, wt, _ := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	// The tie is written into the copy on purpose, the one way a copy takes a
	// write, so the refused move below has a placement to report.
	t.Setenv(EnvDir, filepath.Join(wt, DirName))
	seeded, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	p := 100
	if _, err := seeded.Add("holds the priority", AddOpts{Lane: "backlog", Priority: &p}); err != nil {
		t.Fatal(err)
	}
	mover, err := seeded.Add("mover", AddOpts{Lane: "ready", Priority: &p})
	if err != nil {
		t.Fatal(err)
	}
	q := p + seeded.Cfg.PriorityStep
	if _, err := seeded.Add("holds the next one in ready", AddOpts{Lane: "ready", Priority: &q}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvDir, "")

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Move(mover.ID, "backlog")
	wantCopyRefusal(t, "move onto a held priority", err, board)
	_, err = edit(a, mover.ID, SetOpts{Priority: ptr(q)})
	wantCopyRefusal(t, "reorder onto a held priority", err, board)
	if notes := a.TakeNotes(); len(notes) != 0 {
		t.Errorf("a refused write must leave stderr to its error, got notes %q", notes)
	}

	// The same move, allowed, is what the note is for.
	if _, err := seeded.Move(mover.ID, "backlog"); err != nil {
		t.Fatal(err)
	}
	if notes := seeded.TakeNotes(); len(notes) != 1 || !strings.Contains(notes[0], "placed at the lane's tail") {
		t.Errorf("the move that lands must still say where it placed the task, got %q", notes)
	}
}

// A dry run answers as the apply would: the absorbed write is refused too.
func TestWorktreeCopy_PreviewRaisesTheRefusal(t *testing.T) {
	_, board, wt, id := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	body := "SetLane-task: https://example.invalid/blob/main/.furrow/bodies/" + id + ".md done\n"
	rep, err := a.PreviewDirectives(body, "", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Outcomes) != 1 || rep.Outcomes[0].Action != "error" || rep.Outcomes[0].Code != int(core.CodeValidation) {
		t.Fatalf("outcomes = %+v, want the directive refused at exit 2", rep.Outcomes)
	}
	if !strings.Contains(rep.Outcomes[0].Error, "worktree's copy") {
		t.Errorf("the outcome must carry the refusal, got %q", rep.Outcomes[0].Error)
	}
}

// So does every preview that waits for --yes. `rm`, `epic rm`, `archive`, `tidy`
// and `epic set --anchor` listed what they would do and asked for a --yes that the
// copy then refused.
func TestWorktreeCopy_EveryPreviewRaisesTheRefusal(t *testing.T) {
	_, board, wt, live := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	t.Setenv(EnvDir, filepath.Join(wt, DirName)) // the one way a copy takes a write
	seeded, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	e, err := seeded.EpicAdd("day", EpicAddOpts{Anchor: "2027-01-10"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seeded.Add("follower", AddOpts{Due: "2027-01-05", Follows: e.ID}); err != nil {
		t.Fatal(err)
	}
	closed, err := seeded.Add("closed", AddOpts{Lane: "done"})
	if err != nil {
		t.Fatal(err)
	}
	done, err := seeded.Add("done", AddOpts{Lane: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seeded.Add("waits", AddOpts{Deps: []string{done.ID}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvDir, "")

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.RemoveTasks([]string{live}, RemoveOpts{})
	wantCopyRefusal(t, "rm", err, board)
	_, err = a.RemoveEpic(e.ID, RemoveOpts{Force: true})
	wantCopyRefusal(t, "epic rm", err, board)
	_, err = a.ArchiveIDs([]string{closed.ID}, true)
	wantCopyRefusal(t, "archive", err, board)
	_, err = a.Tidy(TidyOpts{DoneDeps: true})
	wantCopyRefusal(t, "tidy", err, board)
	_, err = a.PlanAnchor(e.ID, "2027-02-01")
	wantCopyRefusal(t, "epic set --anchor", err, board)
}

// The guard keys on the machine's own declaration. With no [[board]] naming
// the main worktree's store, the board is repo-local and carried by its
// branches, so a worktree writes its own checkout as it always has.
func TestWorktreeCopy_RepoLocalBoardIsLeftAlone(t *testing.T) {
	_, _, wt, _ := copyLayout(t)

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if a.CopyOf != "" || a.CopyWarning() != "" || len(a.ScopeWarnings) != 0 {
		t.Fatalf("no [[board]] is configured: CopyOf = %q, warnings = %q", a.CopyOf, a.ScopeWarnings)
	}
	if _, err := a.Add("rides on the branch", AddOpts{}); err != nil {
		t.Errorf("a repo-local board's worktree must stay writable: %v", err)
	}
}

// FURROW_DIR is not the walk: at the copy it writes the copy on purpose, and
// the board's own checkout was never a copy.
func TestWorktreeCopy_ExplicitDirAndMainCheckoutAreNotJudged(t *testing.T) {
	_, board, wt, _ := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	main, err := Open(filepath.Dir(board))
	if err != nil {
		t.Fatal(err)
	}
	if main.CopyOf != "" {
		t.Errorf("the board's own checkout: CopyOf = %q, want none", main.CopyOf)
	}
	if b := main.Board(); b.CopyOf != "" || !b.Writable {
		t.Errorf("the board's own checkout: copy_of = %q, writable = %t; want none and true", b.CopyOf, b.Writable)
	}

	t.Setenv(EnvDir, filepath.Join(wt, DirName))
	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if a.CopyOf != "" {
		t.Fatalf("FURROW_DIR at the copy: CopyOf = %q, want none", a.CopyOf)
	}
	if _, err := a.Add("written to the copy on purpose", AddOpts{}); err != nil {
		t.Errorf("FURROW_DIR at the copy must write it: %v", err)
	}
}

// A [[board]] that names the worktree's own store makes that checkout the
// board, whatever the main worktree holds.
func TestWorktreeCopy_ConfiguredWorktreeIsTheBoard(t *testing.T) {
	_, board, wt, _ := copyLayout(t)
	scope := filepath.Dir(filepath.Dir(board))
	testutil.UserConfig(t, testutil.BoardEntry(board, "", scope)+testutil.BoardEntry(filepath.Join(wt, DirName), "", wt))

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if a.CopyOf != "" {
		t.Errorf("CopyOf = %q, want none: a [[board]] names this store", a.CopyOf)
	}
}

// doctor names the copy for what it is, under the code the shadow already has,
// and once: the scope scan and the probe at cwd meet the same directory.
func TestWorktreeCopy_DoctorNamesItOnce(t *testing.T) {
	_, board, wt, _ := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	for _, cwd := range []string{"", wt} {
		r, err := Doctor(context.Background(), cwd, nil)
		if err != nil {
			t.Fatal(err)
		}
		var msgs []string
		for _, i := range findProblems(r, "scope-shadowed") {
			if canonicalPath(r.Problems[i].ID) == canonicalPath(wt) {
				msgs = append(msgs, r.Problems[i].Msg)
			}
		}
		if len(msgs) != 1 || !strings.Contains(msgs[0], "git worktree") || !strings.Contains(msgs[0], "FURROW_DIR="+board) {
			t.Errorf("cwd %q: findings for the worktree = %q, want the copy named once with its way out", cwd, msgs)
		}
		if cwd != wt {
			continue
		}
		// From inside the copy doctor lists the copy's store too, and answers
		// for it as `furrow board` does there: not writable. The board is.
		listed := false
		for _, b := range r.Boards {
			isCopy := canonicalPath(b.Store) == canonicalPath(filepath.Join(wt, DirName))
			listed = listed || isCopy
			if b.Writable == isCopy {
				t.Errorf("doctor in the copy: %s writable = %t, want %t", b.Store, b.Writable, !isCopy)
			}
		}
		if !listed {
			t.Errorf("doctor in the copy must list the copy's store, got %+v", r.Boards)
		}
	}
}

// A submodule's `.git` is a file too, but it has no commondir: not a copy.
func TestWorktreeCopy_GitFileWithoutCommondirIsNotACopy(t *testing.T) {
	t.Setenv(EnvBoard, "")
	t.Setenv(EnvDir, "")
	scope := filepath.Join(t.TempDir(), "org")
	board := mustInitBoard(t, filepath.Join(scope, "projects"))
	sub := filepath.Join(scope, "sub")
	store := mustInitBoard(t, sub)
	gitdir := filepath.Join(scope, "modules", "sub")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.UserConfig(t, testutil.BoardEntry(board, "", scope))
	if b, ok := worktreeCopyOf(store); ok {
		t.Errorf("worktreeCopyOf = %q, want none", b)
	}
}

// `upgrade --yes` in a copy raised the version through a store that refuses
// every write, so the run "stopped part-way" and the error told the user to
// restore from git a board nothing had touched; the preview listed the stores
// as if --yes would work. Both are the plain refusal now, before anything is
// tried. A copy with nothing to convert is a no-op, as on any current board.
func TestWorktreeCopy_UpgradeIsRefusedBeforeItStarts(t *testing.T) {
	_, board, wt, _ := copyLayout(t)
	testutil.UserConfig(t, testutil.BoardEntry(board, "", filepath.Dir(filepath.Dir(board))))

	a, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	for _, apply := range []bool{false, true} {
		rep, err := a.Upgrade(apply)
		if err != nil || rep.Pending || rep.Applied || len(rep.Stores) != 0 {
			t.Errorf("Upgrade(%v) in a current copy = %+v (%v), want a clean no-op", apply, rep, err)
		}
	}

	meta := filepath.Join(a.Dir, "meta.json")
	if err := os.WriteFile(meta, floorMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, apply := range []bool{false, true} {
		rep, err := a.Upgrade(apply)
		if rep != nil {
			t.Errorf("Upgrade(%v) in a copy returned a report: %+v", apply, rep)
		}
		wantCopyRefusal(t, "upgrade", err, board)
		if msg := err.Error(); !strings.HasPrefix(msg, "upgrade refused: ") || strings.Contains(msg, "part-way") || strings.Contains(msg, "restore") {
			t.Errorf("Upgrade(%v): want the plain refusal, got %q", apply, msg)
		}
	}
	if got, err := os.ReadFile(meta); err != nil || string(got) != string(floorMeta) {
		t.Errorf("meta.json = %q (%v), want it as it was", got, err)
	}
}
