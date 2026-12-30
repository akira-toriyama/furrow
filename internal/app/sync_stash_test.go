package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// seedTrackedFile commits a file OUTSIDE .furrow in clone A and pushes it, then
// pulls it into clone B — the setup for an autostash: a file sync will never
// commit, but git must stash to rebase over it.
func seedTrackedFile(t *testing.T, git, cloneA, cloneB, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cloneA, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "add", name)
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "seed "+name)
	gittest.RunGit(t, git, cloneA, "push", "-q")
	gittest.RunGit(t, git, cloneB, "pull", "-q", "--rebase")
}

// The defect this whole path exists for. `git rebase --autostash` re-applies the
// stash at the END of a SUCCESSFUL rebase; when that apply conflicts with what was
// just pulled, git keeps the changes in the stash, warns on stderr, and EXITS 0.
// Nothing in an exit code, and nothing in a rebase-in-progress probe, can see it —
// the operator's dirty files are simply gone from the working tree.
//
// (Note the failure is NOT on the abort path, where the tree is restored to
// exactly the state the stash was taken from and the re-apply cannot conflict.)
func TestSyncReportsStrandedAutostashOnCleanRebase(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")

	// A moves notes.md upstream.
	if err := os.WriteFile(filepath.Join(cloneA, "notes.md"), []byte("from A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-am", "A edits notes")
	gittest.RunGit(t, git, cloneA, "push", "-q")

	// B has its own uncommitted edit to the same file (sync never commits it — it
	// is outside .furrow) plus a board change to sync.
	if err := os.WriteFile(filepath.Join(cloneB, "notes.md"), []byte("from B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := openBoard(t, cloneB)
	if _, err := b.Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}

	p, err := b.Sync(context.Background(), SyncOpts{})
	if err == nil {
		t.Fatalf("sync must NOT report success while the operator's changes sit in a stash (progress %+v)", p)
	}
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncStashStranded {
		t.Fatalf("want id sync-stash-stranded, got %v", err)
	}
	if fe.Code != core.CodeInternal {
		t.Errorf("sync-stash-stranded is exit 3 (retryable once the stash is popped), got code %d", fe.Code)
	}
	if !p.Pulled {
		t.Errorf("the rebase DID succeed — progress must say so: %+v", p)
	}
	if p.Pushed {
		t.Errorf("nothing may be pushed while the working tree is missing the operator's edits: %+v", p)
	}
	if len(p.PendingStash) != 1 {
		t.Fatalf("want exactly one stranded autostash entry, got %+v", p.PendingStash)
	}
	st := p.PendingStash[0]
	if st.Commit == "" {
		t.Error("the stash commit oid is the stable handle (stash@{N} shifts) — it must be reported")
	}
	if !slices.Contains(st.Paths, "notes.md") {
		t.Errorf("the stash paths answer \"did it eat my edit?\" — want notes.md, got %v", st.Paths)
	}
	// The machine-actionable half: an agent branches on details, never on prose.
	d, ok := fe.Details.(map[string]any)
	if !ok || d["pending_stash"] == nil {
		t.Errorf("details must carry pending_stash, got %#v", fe.Details)
	}
	if out := gittest.RunGit(t, git, cloneB, "stash", "list"); !strings.Contains(out, "autostash") {
		t.Errorf("the autostash entry must still exist: %q", out)
	}

	// Where the changes are decides the way to them. git's re-apply left its
	// conflict in the working tree here, and the message said "they are in the
	// stash, NOT in your working tree" and named a `git stash pop`, which git
	// refuses over the unmerged file (t-79qd).
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "notes.md"); !strings.HasPrefix(out, "UU ") {
		t.Fatalf("notes.md = %q; want it unmerged, the state this message is for", out)
	}
	top := core.ShellQuote(strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "--show-toplevel")))
	for _, want := range []string{"which is in the working tree now (notes.md)", "`git -C " + top + " add`",
		"`git -C " + top + " stash drop 'stash@{0}'`", "then re-run `furrow sync`", "nothing was pushed"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q: %s", want, fe.Msg)
		}
	}
	for _, not := range []string{"NOT in your working tree", "Recover them with"} {
		if strings.Contains(fe.Msg, not) {
			t.Errorf("the message says %q of changes that are in the working tree: %s", not, fe.Msg)
		}
	}
	pop := exec.Command(git, "stash", "pop") //nolint:gosec // the test's own git
	pop.Dir = cloneB
	if out, err := pop.CombinedOutput(); err == nil {
		t.Fatalf("`git stash pop` went through over the unmerged file, so the message need not send its reader round it: %s", out)
	}
	// The way out it names.
	if err := os.WriteFile(filepath.Join(cloneB, "notes.md"), []byte("from A\nfrom B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "notes.md")
	gittest.RunGit(t, git, cloneB, "stash", "drop", "-q", "stash@{0}")
	p, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete {
		t.Fatalf("Sync after the way out = %+v, %v; want a whole sync", p, err)
	}
	if got := readFile(t, cloneB, "notes.md"); got != "from A\nfrom B\n" {
		t.Errorf("notes.md = %q; want the resolved text kept", got)
	}
}

// The state a stranded autostash leaves behind: git merged what it could into the
// working tree and left unmerged entries in the index. Every later git that touches
// the index now fails — with git's own opaque wording, which mentions neither the
// stash nor the fix. The next sync must not just relay that.
func TestSyncPreflightExplainsUnmergedIndex(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")

	if err := os.WriteFile(filepath.Join(cloneA, "notes.md"), []byte("from A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneA, "commit", "-q", "-am", "A edits notes")
	gittest.RunGit(t, git, cloneA, "push", "-q")

	if err := os.WriteFile(filepath.Join(cloneB, "notes.md"), []byte("from B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := openBoard(t, cloneB)
	if _, err := b.Add("from B", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	// The first sync strands the stash and leaves notes.md unmerged.
	if _, err := b.Sync(context.Background(), SyncOpts{}); err == nil {
		t.Fatal("expected the stranding sync to fail")
	}

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncUnmerged {
		t.Fatalf("the follow-up sync must name the state it is in, not relay git's \"unmerged\"; got %v", err)
	}
	if fe.Code != core.CodeValidation {
		t.Errorf("resolving the markers is an edit, not a re-run — exit 2, got code %d", fe.Code)
	}
	if len(p.PendingStash) != 1 {
		t.Errorf("the stash holding the other half must be named again, got %+v", p.PendingStash)
	}
	d, ok := fe.Details.(map[string]any)
	if !ok || d["paths"] == nil || d["pending_stash"] == nil {
		t.Errorf("details must carry both the unmerged paths and the stash, got %#v", fe.Details)
	}

	// The discard it names is one git takes: `git checkout -- <path>` is
	// refused on an unmerged path. And the stash is a copy to drop: popped, it
	// meets the same conflict again (t-79qd).
	for _, want := range []string{" checkout HEAD -- <path>` discards", "is a copy, to drop once it is resolved", " stash drop <entry>`"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q: %s", want, fe.Msg)
		}
	}
	gittest.RunGit(t, git, cloneB, "checkout", "HEAD", "--", "notes.md")
	gittest.RunGit(t, git, cloneB, "stash", "drop", "-q")
	p, err = openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Pushed || !p.Complete {
		t.Fatalf("Sync after the discard = %+v, %v; want a whole sync", p, err)
	}
	if got := readFile(t, cloneB, "notes.md"); got != "from A\n" {
		t.Errorf("notes.md = %q; want what was pulled", got)
	}
}

// The two ways the stash of a conflict could be lost on this message's word.
// git writes no markers into a binary file: it holds upstream's side alone, and
// "resolve the markers, add, drop the copy" dropped the only other one. And an
// entry that was in the stash before is no copy of this conflict (t-79qd).
func TestAStrandedConflictNamesWhatOnlyTheStashHolds(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	ctx := context.Background()
	push := func(content string) {
		t.Helper()
		writeFiles(t, cloneA, map[string]string{"pic.bin": content})
		gittest.RunGit(t, git, cloneA, "add", "-A")
		gittest.RunGit(t, git, cloneA, "commit", "-qm", "pic")
		gittest.RunGit(t, git, cloneA, "push", "-q")
	}
	push("\x00base")
	gittest.RunGit(t, git, cloneB, "pull", "-q", "--rebase")
	// An autostash of before, of a change that is nowhere else.
	writeFiles(t, cloneB, map[string]string{"pic.bin": "\x00older"})
	older := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "stash", "create"))
	gittest.RunGit(t, git, cloneB, "stash", "store", "-m", "autostash", older)
	writeFiles(t, cloneB, map[string]string{"pic.bin": "\x00from B"})
	push("\x00from A")

	_, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncStashStranded {
		t.Fatalf("Sync = %v; want sync-stash-stranded", err)
	}
	if got := readFile(t, cloneB, "pic.bin"); got != "\x00from A" {
		t.Fatalf("pic.bin = %q; want upstream's side alone, the state this message is for", got)
	}
	take := " checkout 'stash@{0}' -- <path>` takes your version whole"
	if !strings.Contains(fe.Msg, take) || !strings.Contains(fe.Msg, " stash drop 'stash@{0}'`") || strings.Contains(fe.Msg, "stash@{1}") {
		t.Errorf("the message must name this pull's entry alone, and how to take a file from it: %s", fe.Msg)
	}

	_, err = openBoard(t, cloneB).Sync(ctx, SyncOpts{})
	fe = core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncUnmerged {
		t.Fatalf("the next Sync = %v; want sync-unmerged", err)
	}
	for _, want := range []string{"the entry this conflict came from is a copy", " stash drop <entry>`", "no other entry is", " checkout <entry> -- <path>` takes your version"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the message must carry %q: %s", want, fe.Msg)
		}
	}

	// The way out they name.
	gittest.RunGit(t, git, cloneB, "checkout", "stash@{0}", "--", "pic.bin")
	gittest.RunGit(t, git, cloneB, "stash", "drop", "-q", "stash@{0}")
	if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Pushed {
		t.Fatalf("Sync after the way out = %+v, %v; want it through", p, err)
	}
	if got := readFile(t, cloneB, "pic.bin"); got != "\x00from B" {
		t.Errorf("pic.bin = %q; want this checkout's version", got)
	}
	if left := gittest.RunGit(t, git, cloneB, "stash", "list", "--format=%H"); strings.TrimSpace(left) != older {
		t.Errorf("the stash holds %q; want the older entry alone, %s", left, older)
	}
}

// A pre-existing autostash that no sync of this checkout recorded (another
// tool's, or one from a furrow before stranded.go) is reported on every sync —
// it sits there silently until someone pops it — but it does not fail a sync
// that did nothing wrong. One a sync here recorded refuses the next
// (TestNothingIsWrittenWhileTheStashHoldsWhatSyncCouldNotPutBack).
func TestSyncReportsPreExistingAutostashWithoutFailing(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")

	// Plant the leftover the way git does: store a stash entry under its own
	// "autostash" reflog subject.
	if err := os.WriteFile(filepath.Join(cloneB, "notes.md"), []byte("stranded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oid := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "stash", "create"))
	gittest.RunGit(t, git, cloneB, "checkout", "--", "notes.md")
	gittest.RunGit(t, git, cloneB, "stash", "store", "-m", "autostash", oid)

	b := openBoard(t, cloneB)
	if _, err := b.Add("unrelated work", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := b.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("a leftover from an earlier sync must not fail this one: %v (progress %+v)", err, p)
	}
	if !p.Pushed {
		t.Errorf("the sync itself was fine and must complete: %+v", p)
	}
	if len(p.PendingStash) != 1 || !slices.Contains(p.PendingStash[0].Paths, "notes.md") {
		t.Errorf("a leftover autostash must stay VISIBLE on every sync until it is popped, got %+v", p.PendingStash)
	}
}

// An operator's own `git stash` is theirs — sync must not nag about it. Only the
// entries git stored on furrow's behalf (subject "autostash") are furrow's to report.
func TestSyncIgnoresOperatorsOwnStash(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")

	if err := os.WriteFile(filepath.Join(cloneB, "notes.md"), []byte("my wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "stash", "push", "-q", "-m", "my own wip")

	b := openBoard(t, cloneB)
	if _, err := b.Add("unrelated work", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	p, err := b.Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(p.PendingStash) != 0 {
		t.Errorf("an operator's own stash is not furrow's business: %+v", p.PendingStash)
	}
}

// The prevention half: a body still carrying conflict markers is never
// auto-committed. This is the exact wreckage a stranded autostash leaves behind
// (git's failed re-apply writes the merge into the working tree), and the next sync
// used to publish it — a commit cannot be un-published.
func TestSyncRefusesToCommitBodyWithConflictMarkers(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	task, err := a.Add("a task whose body got half-merged", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	// Commit the clean body first, so the marked-up version is a MODIFIED body
	// (the --include-body path) rather than a new one.
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	body := "# a task\n\n<<<<<<< Updated upstream\n- [x] done\n=======\n- [ ] mid-sentence\n>>>>>>> Stashed changes\n"
	if err := a.Store.SaveBody(task.ID, body); err != nil {
		t.Fatal(err)
	}

	p, err := a.Sync(context.Background(), SyncOpts{Bodies: []string{task.ID}})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindBodyConflictMarker {
		t.Fatalf("want id body-conflict-marker, got %v (progress %+v)", err, p)
	}
	if fe.Code != core.CodeValidation {
		t.Errorf("the fix is an edit, not a re-run — exit 2, got code %d", fe.Code)
	}
	if p.Committed {
		t.Error("the guard runs BEFORE the commit: a refused sync must have changed nothing")
	}
	if out := gittest.RunGit(t, git, cloneA, "status", "--porcelain"); !strings.Contains(out, core.BodyPath(task.ID)) {
		t.Errorf("the marked-up body must still be uncommitted: %q", out)
	}
	d, ok := fe.Details.(map[string]any)
	if !ok || d["bodies"] == nil {
		t.Errorf("details must name the offending bodies, got %#v", fe.Details)
	}
}

// The same guard on the OTHER path a body reaches a commit: a brand-new (untracked)
// body is auto-committed without any opt-in, so it must be checked too.
func TestSyncRefusesToCommitNewBodyWithConflictMarkers(t *testing.T) {
	t.Parallel()
	_, cloneA, _ := setupClones(t)
	a := openBoard(t, cloneA)
	task, err := a.Add("never synced", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveBody(task.ID, "<<<<<<< Updated upstream\nx\n=======\ny\n>>>>>>> Stashed changes\n"); err != nil {
		t.Fatal(err)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindBodyConflictMarker {
		t.Fatalf("an untracked body is committed with no opt-in, so it must be guarded too; got %v (progress %+v)", err, p)
	}
}

// A conflict over a file one side removed has no markers, and not both
// versions to choose from. The message named two commands for every unmerged
// file, and each is refused by git for one of the two shapes: the file removed
// here is not in the stash to `git checkout <entry> -- <path>`, and the one
// upstream removed is not in HEAD to `git checkout HEAD -- <path>` (t-w2zk).
// Each shape now has the `git rm` and the `git add` that go through, and each
// is run here.
func TestAStrandedConflictOverAFileOneSideRemovedNamesWhatGoesThrough(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		here            string // "" removes notes.md in B, uncommitted
		upstream        string // "" removes it in A, pushed
		said            string // the sentence for this shape
		first, instead  string // the command it names for these files, and the other way
		refused         string // the command the message named before, which git refuses here
		afterFirst      string // notes.md after the first command, "" for no file
		afterTheInstead string
	}{
		{name: "removed here, changed upstream", upstream: "from A\n",
			said:  "You had removed notes.md, which HEAD has changed since, and the working tree holds HEAD's version, with no markers",
			first: "rm", instead: "add", refused: "stash@{0}", afterFirst: "", afterTheInstead: "from A\n"},
		{name: "changed here, removed upstream", here: "from B\n",
			said:  "You had changed notes.md, which HEAD has removed since, and the working tree holds your version, with no markers",
			first: "add", instead: "rm", refused: "HEAD", afterFirst: "from B\n", afterTheInstead: ""},
	} {
		for _, way := range []string{"the command named first", "the one named instead"} {
			t.Run(tc.name+", "+way, func(t *testing.T) {
				t.Parallel()
				git, cloneA, cloneB := setupClones(t)
				ctx := context.Background()
				seedTrackedFile(t, git, cloneA, cloneB, "notes.md", "base\n")
				seedTrackedFile(t, git, cloneA, cloneB, "both.md", "base\n")
				for clone, content := range map[string]string{cloneA: tc.upstream, cloneB: tc.here} {
					if content == "" {
						if err := os.Remove(filepath.Join(clone, "notes.md")); err != nil {
							t.Fatal(err)
						}
						continue
					}
					writeFiles(t, clone, map[string]string{"notes.md": content})
				}
				// A file both sides changed besides, which does get markers.
				writeFiles(t, cloneA, map[string]string{"both.md": "from A\n"})
				writeFiles(t, cloneB, map[string]string{"both.md": "from B\n"})
				gittest.RunGit(t, git, cloneA, "commit", "-qam", "A's side")
				gittest.RunGit(t, git, cloneA, "push", "-q")

				_, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{})
				fe := core.AsError(err)
				if fe == nil || fe.Kind != core.KindSyncStashStranded {
					t.Fatalf("Sync = %v; want sync-stash-stranded", err)
				}
				top := core.ShellQuote(strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "--show-toplevel")))
				for _, want := range []string{
					"Resolve the conflict markers in both.md and `git -C " + top + " add` each file",
					tc.said + ": `git -C " + top + " " + tc.first + " -- notes.md` ",
					"and `git -C " + top + " " + tc.instead + " -- <path>` ",
					"After that, drop the copy with `git -C " + top + " stash drop 'stash@{0}'`, then re-run `furrow sync`",
				} {
					if !strings.Contains(fe.Msg, want) {
						t.Errorf("the message must carry %q: %s", want, fe.Msg)
					}
				}
				// The next sync finds the same conflict, and names the same commands.
				_, err = openBoard(t, cloneB).Sync(ctx, SyncOpts{})
				fe = core.AsError(err)
				if fe == nil || fe.Kind != core.KindSyncUnmerged {
					t.Fatalf("the next Sync = %v; want sync-unmerged", err)
				}
				for _, want := range []string{
					"Resolve the conflict markers in both.md and `git -C " + top + " add` each file",
					tc.said + ": `git -C " + top + " " + tc.first + " -- notes.md` ",
					"and `git -C " + top + " " + tc.instead + " -- <path>` ",
				} {
					if !strings.Contains(fe.Msg, want) {
						t.Errorf("sync-unmerged must carry %q: %s", want, fe.Msg)
					}
				}
				// What the messages named for every file before.
				refused := exec.Command(git, "checkout", tc.refused, "--", "notes.md") //nolint:gosec // the test's own git
				refused.Dir = cloneB
				if out, err := refused.CombinedOutput(); err == nil || !strings.Contains(string(out), "did not match any file") {
					t.Fatalf("git checkout %s -- notes.md = %v, %s; want it refused, the state this message is for", tc.refused, err, out)
				}

				// The way out it names.
				command, want := tc.first, tc.afterFirst
				if way != "the command named first" {
					command, want = tc.instead, tc.afterTheInstead
				}
				gittest.RunGit(t, git, cloneB, command, "--", "notes.md")
				gittest.RunGit(t, git, cloneB, "checkout", "stash@{0}", "--", "both.md")
				gittest.RunGit(t, git, cloneB, "stash", "drop", "-q", "stash@{0}")
				if p, err := openBoard(t, cloneB).Sync(ctx, SyncOpts{}); err != nil || !p.Complete {
					t.Fatalf("Sync after the way out = %+v, %v; want it through", p, err)
				}
				got, err := os.ReadFile(filepath.Join(cloneB, "notes.md"))
				if (want == "") != os.IsNotExist(err) || string(got) != want {
					t.Errorf("notes.md = %q, %v; want %q", got, err, want)
				}
				if got := readFile(t, cloneB, "both.md"); got != "from B\n" {
					t.Errorf("both.md = %q; want this checkout's version", got)
				}
			})
		}
	}
}
