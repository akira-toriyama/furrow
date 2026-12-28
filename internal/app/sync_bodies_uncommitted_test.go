package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// write is one furrow process that writes a body and ends, with the journal
// the CLI's post-run writes (noteBody, for any write).
func write(t *testing.T, clone string, do func(*App) error) {
	t.Helper()
	a := openBoard(t, clone)
	if err := do(a); err != nil {
		t.Fatal(err)
	}
	a.JournalTouchedBodies(context.Background())
}

func noteOf(id, text string) func(*App) error {
	return func(a *App) error {
		_, err := a.AddNote(id, text)
		return err
	}
}

func titleOf(id, title string) func(*App) error {
	return func(a *App) error {
		_, _, _, err := a.Set(id, SetOpts{Title: &title})
		return err
	}
}

// cloneOf clones the remote of clone once more, with args for `git clone`.
func cloneOf(t *testing.T, git, clone string, args ...string) string {
	t.Helper()
	origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
	dir := filepath.Join(t.TempDir(), "c")
	gittest.RunGit(t, git, filepath.Dir(dir), append(append([]string{"clone", "-q"}, args...), origin, dir)...)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, dir, "config", kv[0], kv[1])
	}
	return dir
}

// A --pull-only sync commits nothing before it pulls, so a body a `note` wrote
// is not in a commit when upstream's write of it arrives: the rebase merges
// nothing, and git puts the note back over upstream's text from its autostash,
// line by line. The two met as they meet in a commit, two notes in one
// paragraph, and no rewrite looked, since the working tree was not HEAD's. The
// write is furrow's, by the journal, and the body is rewritten as a committed
// one is. It stays uncommitted, and the plain sync that follows publishes it.
func TestSyncPullOnlyRewritesABodyFurrowWroteAndNothingCommitted(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		body            string
		upstream, local func(id string) func(*App) error
		want            string
	}{
		{"a note meets a note", "",
			func(id string) func(*App) error { return noteOf(id, "from a") },
			func(id string) func(*App) error { return noteOf(id, "from b") },
			"# one\n\nfrom a\n\nfrom b\n"},
		{"a note meets a note under a paragraph", "a paragraph the task had",
			func(id string) func(*App) error { return noteOf(id, "from a") },
			func(id string) func(*App) error { return noteOf(id, "from b") },
			"a paragraph the task had\n\nfrom a\n\nfrom b\n"},
		{"a note meets a new title", "",
			func(id string) func(*App) error { return titleOf(id, "two") },
			func(id string) func(*App) error { return noteOf(id, "from b") },
			"# two\n\nfrom b\n"},
		{"a new title meets a note", "",
			func(id string) func(*App) error { return noteOf(id, "from a") },
			func(id string) func(*App) error { return titleOf(id, "two") },
			"# two\n\nfrom a\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: c.body})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			write(t, cloneA, c.upstream(task.ID))
			syncBodies(t, cloneA)
			write(t, cloneB, c.local(task.ID))

			b := openBoard(t, cloneB)
			p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true})
			if err != nil || p.Committed || p.Pushed {
				t.Fatalf("Sync --pull-only = %+v, %v; want a pull that commits and pushes nothing", p, err)
			}
			if got := bodyOf(t, cloneB, task.ID); got != c.want {
				t.Fatalf("body after the pull-only sync = %q; want %q", got, c.want)
			}
			notes := strings.Join(b.TakeNotes(), "\n")
			for _, part := range []string{"both sides had written the body of " + task.ID, "a plain `furrow sync` publishes it"} {
				if !strings.Contains(notes, part) {
					t.Errorf("notes = %q; want %q in them", notes, part)
				}
			}
			body := DirName + "/bodies/" + task.ID + ".md"
			if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain", "--", body); strings.TrimSpace(out) != "M "+body {
				t.Errorf("git status of the body = %q; want it changed and not staged", out)
			}
			assertNoPullRecord(t, cloneB)

			// The journal carries it: no --include-body.
			p, _ = syncBodies(t, cloneB)
			if !slices.Contains(p.CommittedBodies, task.ID) || len(p.PendingBodies) != 0 || !p.Pushed {
				t.Fatalf("Sync = %+v; want the rewritten body committed as furrow's own write, and pushed", p)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != c.want {
				t.Errorf("body in the other clone = %q; want %q", got, c.want)
			}
		})
	}
}

// The note nothing committed, on top of one a commit holds: this checkout's
// side of the body is the text it held when the pull began, both notes.
func TestSyncPullOnlyRewritesAnUncommittedNoteOverACommittedOne(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	task, err := openBoard(t, cloneA).Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	write(t, cloneA, noteOf(task.ID, "from a"))
	syncBodies(t, cloneA)
	write(t, cloneB, noteOf(task.ID, "committed by b"))
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "a note, committed by hand")
	write(t, cloneB, noteOf(task.ID, "not committed by b"))

	const want = "# one\n\nfrom a\n\ncommitted by b\n\nnot committed by b\n"
	if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed {
		t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed", p, err)
	}
	if got := bodyOf(t, cloneB, task.ID); got != want {
		t.Fatalf("body after the pull-only sync = %q; want %q", got, want)
	}
	if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, task.ID) || len(p.PendingBodies) != 0 {
		t.Fatalf("Sync = %+v; want the body committed as furrow's own write", p)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, task.ID); got != want {
		t.Errorf("body in the other clone = %q; want %q", got, want)
	}
}

// What the journal does not name as furrow's write, whole, stays as git put it
// back: an edit by hand, and a note with an edit by hand over it. The text is
// its author's, or partly so. A rewrite of the first would be recorded as
// furrow's write, and the next plain sync would publish text its author has
// not finished.
func TestSyncPullOnlyLeavesAnUncommittedBodySomebodyEditedAsGitMergedIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		edit func(t *testing.T, clone, id string)
	}{
		{"an edit by hand", func(t *testing.T, clone, id string) {
			writeFiles(t, clone, map[string]string{DirName + "/bodies/" + id + ".md": "# one\n\nfrom b\n"})
		}},
		{"a note, and an edit by hand over it", func(t *testing.T, clone, id string) {
			write(t, clone, noteOf(id, "from b"))
			writeFiles(t, clone, map[string]string{DirName + "/bodies/" + id + ".md": "# one\n\nfrom b\nand typed after it\n"})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			write(t, cloneA, noteOf(task.ID, "from a"))
			syncBodies(t, cloneA)
			c.edit(t, cloneB, task.ID)

			b := openBoard(t, cloneB)
			if p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed {
				t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed", p, err)
			}
			if got := bodyOf(t, cloneB, task.ID); !strings.Contains(got, "from a\nfrom b\n") {
				t.Errorf("body = %q; want the two texts as git's line-wise merge runs them together", got)
			}
			if notes := strings.Join(b.TakeNotes(), "\n"); strings.Contains(notes, "both sides had written") {
				t.Errorf("notes = %q; want no rewrite", notes)
			}
		})
	}
}

// A pull-only sync killed between its rebase and the rewrite leaves its
// record, which names the commit of what the checkout held uncommitted. The
// next writer rewrites the note in its place, by the guard of every rewrite
// after a pull that is not the sync's own: a body that no longer holds the
// note, or holds a line written since, stays as it is.
func TestTheNextWriterRewritesTheUncommittedNoteOfAPullOnlySyncKilledAfterItsRebase(t *testing.T) {
	t.Parallel()
	const merged = "# one\n\nfrom a\nfrom b\n"
	for _, c := range []struct {
		name      string
		since     func(t *testing.T, git, clone, body string)
		want      string
		rewritten bool
	}{
		{"nothing since", func(*testing.T, string, string, string) {}, "# one\n\nfrom a\n\nfrom b\n", true},
		{"the note was dropped since", func(t *testing.T, git, clone, body string) {
			gittest.RunGit(t, git, clone, "checkout", "-q", "--", body)
		}, "# one\n\nfrom a\n", false},
		{"a line was written since", func(t *testing.T, _, clone, body string) {
			writeFiles(t, clone, map[string]string{body: merged + "written since\n"})
		}, merged + "written since\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			write(t, cloneA, noteOf(task.ID, "from a"))
			syncBodies(t, cloneA, task.ID)
			body := DirName + "/bodies/" + task.ID + ".md"
			// The note alone: its shard is what a pull-only sync holds in a commit.
			writeFiles(t, cloneB, map[string]string{body: "# one\n\nfrom b\n"})
			recordBodyWrite(t, cloneB, task.ID)
			if start := killAfterRebase(t, git, cloneB); start.Snapshot == "" {
				t.Fatal("the pull's record names no snapshot; want the commit of the uncommitted note")
			}
			if got := bodyOf(t, cloneB, task.ID); got != merged {
				t.Fatalf("body = %q; want the two notes as git's autostash runs them together, %q", got, merged)
			}
			c.since(t, git, cloneB, body)

			b := openBoard(t, cloneB)
			unlock, err := b.LockBoard(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			unlock()
			assertNoPullRecord(t, cloneB)
			if got := bodyOf(t, cloneB, task.ID); got != c.want {
				t.Fatalf("body = %q; want %q", got, c.want)
			}
			notes := strings.Join(b.TakeNotes(), "\n")
			if got := strings.Contains(notes, "both sides had written the body of "+task.ID); got != c.rewritten {
				t.Errorf("notes = %q; want the rewrite disclosed: %v", notes, c.rewritten)
			}
			if !c.rewritten {
				return
			}
			if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, task.ID) || len(p.PendingBodies) != 0 {
				t.Fatalf("Sync = %+v; want the rewritten body committed as furrow's own write", p)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != c.want {
				t.Errorf("body in the other clone = %q; want %q", got, c.want)
			}
		})
	}
}

// recordBodyWrite records the body of id, as the file holds it, as a write of
// furrow's: what the journal holds after a `note` that wrote that text.
func recordBodyWrite(t *testing.T, clone, id string) {
	t.Helper()
	a := openBoard(t, clone)
	a.settleBodyTouched(id, bodyState{exists: true, content: bodyOf(t, clone, id)})
	a.JournalTouchedBodies(context.Background())
}

// A clone under core.autocrlf holds CRLF where its blobs hold LF. The three
// versions of a rewrite are blobs, so the working tree's text is read as a
// commit would hold it: read as the file has it, no line of it was a line of
// the rewrite, and the note stayed as git merged it.
func TestSyncPullOnlyRewritesAnUncommittedNoteInACloneThatConvertsLineEnds(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	task, err := openBoard(t, cloneA).Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	cloneC := cloneOf(t, git, cloneA, "-c", "core.autocrlf=true")
	if got := bodyOf(t, cloneC, task.ID); got != "# one\r\n" {
		t.Fatalf("body as checked out = %q; want CRLF line ends", got)
	}
	write(t, cloneA, noteOf(task.ID, "from a"))
	syncBodies(t, cloneA)
	write(t, cloneC, noteOf(task.ID, "from c"))

	c := openBoard(t, cloneC)
	if p, err := c.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed {
		t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed", p, err)
	}
	if notes := strings.Join(c.TakeNotes(), "\n"); !strings.Contains(notes, "both sides had written the body of "+task.ID) {
		t.Errorf("notes = %q; want the rewrite disclosed", notes)
	}
	if p, _ := syncBodies(t, cloneC); !slices.Contains(p.CommittedBodies, task.ID) || len(p.PendingBodies) != 0 {
		t.Fatalf("Sync = %+v; want the body committed as furrow's own write", p)
	}
	syncBodies(t, cloneA)
	const want = "# one\n\nfrom a\n\nfrom c\n"
	if got := bodyOf(t, cloneA, task.ID); got != want {
		t.Errorf("body in the clone that converts nothing = %q; want %q", got, want)
	}
}

// A body committed with CRLF line ends, in a clone under core.autocrlf: git
// leaves such a file alone, and `git hash-object` named the blob of its
// converted text, which no commit holds. The working tree read as changed, so
// no body both sides wrote was ever rewritten there.
func TestSyncRewritesABodyCommittedWithCRLFInACloneThatConvertsLineEnds(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	gittest.RunGit(t, git, cloneA, "config", "core.autocrlf", "false")
	task, err := openBoard(t, cloneA).Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	const windows = "# one\r\n\r\nwindows paragraph\r\n"
	writeFiles(t, cloneA, map[string]string{DirName + "/bodies/" + task.ID + ".md": windows})
	syncBodies(t, cloneA, task.ID)
	cloneC := cloneOf(t, git, cloneA, "-c", "core.autocrlf=true")
	if got := bodyOf(t, cloneC, task.ID); got != windows {
		t.Fatalf("body as checked out = %q; want %q", got, windows)
	}
	write(t, cloneA, noteOf(task.ID, "from a"))
	syncBodies(t, cloneA)
	write(t, cloneC, noteOf(task.ID, "from c"))

	p, notes := syncBodies(t, cloneC)
	const want = windows + "\r\nfrom a\r\n\r\nfrom c\r\n"
	if got := bodyOf(t, cloneC, task.ID); got != want {
		t.Fatalf("body = %q; want %q", got, want)
	}
	if !p.Pushed || !slices.Contains(p.CommittedBodies, task.ID) || !strings.Contains(notes, "both sides had written the body of "+task.ID) {
		t.Errorf("Sync = %+v, notes = %q; want the rewritten body committed, pushed and disclosed", p, notes)
	}
	if out := gittest.RunGit(t, git, cloneC, "status", "--porcelain", "--", DirName+"/bodies"); out != "" {
		t.Errorf("git status = %q; want no body left uncommitted", out)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, task.ID); got != want {
		t.Errorf("body in the other clone = %q; want %q", got, want)
	}
}

// The journal's half of the same: the record of a body furrow wrote ends when
// a commit holds that text (written), and is told by the blob. With the blob
// of the converted text in the journal, a commit made by hand never ended the
// record, and the next plain sync published what was typed into the body
// afterwards.
func TestPlainSyncLeavesAnEditPendingOverACommittedBodyWithCRLF(t *testing.T) {
	t.Parallel()
	git, cloneA, _ := setupClones(t)
	gittest.RunGit(t, git, cloneA, "config", "core.autocrlf", "false")
	task, err := openBoard(t, cloneA).Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	path := DirName + "/bodies/" + task.ID + ".md"
	writeFiles(t, cloneA, map[string]string{path: "# one\r\n\r\nwindows paragraph\r\n"})
	syncBodies(t, cloneA, task.ID)
	cloneC := cloneOf(t, git, cloneA, "-c", "core.autocrlf=true")

	write(t, cloneC, noteOf(task.ID, "from c"))
	gittest.RunGit(t, git, cloneC, "add", "-A")
	gittest.RunGit(t, git, cloneC, "commit", "-q", "-m", "furrow's note, committed by hand")
	writeFiles(t, cloneC, map[string]string{path: bodyOf(t, cloneC, task.ID) + "\r\ntyped by hand\r\n"})

	p, _ := syncBodies(t, cloneC)
	if slices.Contains(p.CommittedBodies, task.ID) || !slices.Contains(p.PendingBodies, task.ID) {
		t.Errorf("Sync = %+v; want the edit by hand left pending", p)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, task.ID); strings.Contains(got, "typed by hand") || !strings.Contains(got, "from c") {
		t.Errorf("body in the other clone = %q; want furrow's note, and not the edit by hand", got)
	}
}

// carriedNote leaves clone B as a --pull-only sync leaves it where the note
// it held uncommitted met upstream's far from it: git merged the two well, so
// nothing was rewritten, and the file holds a text that neither furrow nor
// anybody else typed. The note is at the top of a body of five paragraphs, and
// upstream's at its end.
func carriedNote(t *testing.T) (git, cloneA, cloneB, id string) {
	t.Helper()
	git, cloneA, cloneB = setupClones(t)
	task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "first\n\nsecond\n\nthird\n\nfourth\n\nfifth"})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	write(t, cloneA, noteOf(task.ID, "end by a"))
	syncBodies(t, cloneA)
	write(t, cloneB, func(a *App) error {
		_, err := a.PrependNote(task.ID, "top by b")
		return err
	})
	b := openBoard(t, cloneB)
	if p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed {
		t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed", p, err)
	}
	if notes := strings.Join(b.TakeNotes(), "\n"); strings.Contains(notes, "both sides had written") {
		t.Fatalf("notes = %q; want a pull git merged well, with nothing to rewrite", notes)
	}
	const want = "top by b\n\nfirst\n\nsecond\n\nthird\n\nfourth\n\nfifth\n\nend by a\n"
	if got := bodyOf(t, cloneB, task.ID); got != want {
		t.Fatalf("body after the pull-only sync = %q; want %q", got, want)
	}
	return git, cloneA, cloneB, task.ID
}

// The record of a body furrow wrote names the text furrow left (bodyWrite). A
// --pull-only sync that merges upstream's text into the body leaves another
// text in the file, and the record follows it. With the record left at the
// text before the pull, the next --pull-only sync took git's merge for an edit
// by hand: a note upstream then wrote beside this checkout's stayed in one
// paragraph with it.
func TestSyncPullOnlyRewritesANoteAnEarlierPullOnlySyncCarried(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id := carriedNote(t)
	write(t, cloneA, func(a *App) error {
		_, err := a.PrependNote(id, "top by a")
		return err
	})
	syncBodies(t, cloneA)

	b := openBoard(t, cloneB)
	if p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed {
		t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed", p, err)
	}
	body := bodyOf(t, cloneB, id)
	paragraphs := strings.Split(strings.TrimSpace(body), "\n\n")
	for _, note := range []string{"top by a", "top by b", "end by a"} {
		if !slices.Contains(paragraphs, note) {
			t.Errorf("body = %q; want the note %q as a paragraph of its own", body, note)
		}
	}
	if notes := strings.Join(b.TakeNotes(), "\n"); !strings.Contains(notes, "both sides had written the body of "+id) {
		t.Errorf("notes = %q; want the rewrite disclosed", notes)
	}
	if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, id) || len(p.PendingBodies) != 0 {
		t.Fatalf("Sync = %+v; want the body committed as furrow's own write", p)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, id); got != body {
		t.Errorf("body in the other clone = %q; want %q", got, body)
	}
}

// And the record ends when a commit holds the text the pull left, as it does
// for a text furrow wrote (written): an edit typed after that commit is its
// author's, and a plain sync leaves it pending.
func TestPlainSyncLeavesAnEditPendingOverACommitOfWhatAPullOnlySyncCarried(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id := carriedNote(t)
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "the pulled board, committed by hand")
	appendToBody(t, cloneB, id, "\ntyped by hand\n")

	p, _ := syncBodies(t, cloneB)
	if slices.Contains(p.CommittedBodies, id) || !slices.Contains(p.PendingBodies, id) {
		t.Errorf("Sync = %+v; want the edit by hand left pending", p)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, id); strings.Contains(got, "typed by hand") || !strings.Contains(got, "top by b") {
		t.Errorf("body in the other clone = %q; want furrow's note, and not the edit by hand", got)
	}
}
