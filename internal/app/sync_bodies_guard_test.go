package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// killAfterRebase leaves clone as a sync killed right after its pull's rebase
// leaves it: upstream fetched, the pull's record written with what the clone
// held uncommitted, the rebase gone through and git's autostash put back.
func killAfterRebase(t *testing.T, git, clone string) gitrepo.PullStart {
	t.Helper()
	gittest.RunGit(t, git, clone, "fetch", "-q")
	start := gitrepo.PullStart{
		Branch:   "main",
		Head:     strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "HEAD")),
		Onto:     strings.TrimSpace(gittest.RunGit(t, git, clone, "rev-parse", "@{u}")),
		Snapshot: strings.TrimSpace(gittest.RunGit(t, git, clone, "stash", "create")),
	}
	if err := writePullRecord(filepath.Join(clone, DirName), start, time.Now()); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "rebase", "-q", "--autostash", "@{u}")
	return start
}

// The guard of every rewrite, on texts alone. A rewrite rearranges the body it
// finds: it adds no line of text, and drops none but the ones git's merge
// wrote. What it may drop is less after a pull that is not the sync's own.
func TestARewriteOnlyRearrangesTheBodyItFinds(t *testing.T) {
	t.Parallel()
	notes := rewrite{merged: "# one\n\nkeep\n\nfrom a\n\nfrom b\n"}
	retitled := rewrite{merged: "# two\n\nfrom a\n", replaced: "# one"}
	between := rewrite{merged: "# one\n\ntop a\n\ntop b\n\npara\n\nend a\n\nend b\n", twice: []string{"# one", "para"}}
	upstreams := rewrite{merged: "# one\n\nfrom a\n", oneSided: true}
	for _, c := range []struct {
		name        string
		w           rewrite
		current     string
		given       []string
		own, others bool // the answer for the sync's own pull, and for another sync's
	}{
		{"two notes git ran into one paragraph", notes, "# one\n\nkeep\n\nfrom a\nfrom b\n", nil, true, true},
		{"a paragraph of the rewrite that the body no longer holds", notes, "# one\n\nfrom a\nfrom b\n", nil, false, false},
		{"a note of the rewrite that the body does not hold", notes, "# one\n\nkeep\n\nfrom a\n", nil, false, false},
		{"a line the rewrite does not hold", notes, "# one\n\nkeep\n\nfrom a\nfrom b\nwritten since\n", nil, false, false},
		{"a line the rewrite holds once and the body twice", notes, "# one\n\nkeep\n\nfrom a\nfrom b\nkeep\n", nil, false, false},
		{"the title line the rewrite replaces", retitled, "# two\n# one\n\nfrom a\n", nil, true, true},
		{"the replaced title, and the new one missing", retitled, "# one\n\nfrom a\n", nil, false, false},
		{"another title than the one replaced", retitled, "# two\n# three\n\nfrom a\n", nil, false, false},
		{"lines git wrote twice", between, "# one\n\ntop a\n\npara\n\nend a\ntop b\n\npara\n\nend b\n", nil, true, false},
		{"a line git wrote twice, three times", between, "# one\n\ntop a\n\npara\n\npara\n\nend a\ntop b\n\npara\n\nend b\n", nil, false, false},
		{"a title this checkout gave on the way", upstreams, "# one\n\nfrom a\n# two\n", []string{"# two"}, true, false},
		{"a title nobody gave on the way", upstreams, "# one\n\nfrom a\n# two\n", []string{"# three"}, false, false},
		{"the title the rewrite has, given on the way too, twice", upstreams, "# one\n\nfrom a\n# one\n", []string{"# one"}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			given := func() []string { return c.given }
			if got := c.w.rearranges(c.current, true, given); got != c.own {
				t.Errorf("rearranges for the sync's own pull = %v; want %v", got, c.own)
			}
			if got := c.w.rearranges(c.current, false, given); got != c.others {
				t.Errorf("rearranges for another sync's pull = %v; want %v", got, c.others)
			}
		})
	}
	// The titles given on the way cost git processes: they are asked only where
	// nothing else accounts for the body, and never for another sync's pull.
	asked := 0
	count := func() []string { asked++; return nil }
	notes.rearranges("# one\n\nkeep\n\nfrom a\nfrom b\n", true, count)
	notes.rearranges("# one\n\nfrom a\nfrom b\n", true, count)
	upstreams.rearranges("# one\n\nfrom a\n# two\n", false, count)
	if asked != 0 {
		t.Errorf("the titles given on the way were asked %d times; want 0", asked)
	}
	if upstreams.rearranges("# one\n\nfrom a\n# two\n", true, count); asked != 1 {
		t.Errorf("the titles given on the way were asked %d times; want 1", asked)
	}
}

// The three versions decide what the rewrite is, and whether this checkout's
// tip is a text of its own.
func TestRewriteOfTakesUpstreamsTextWhereThisCheckoutsTipAddsNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                  string
		base, upstream, local string
		want                  rewrite
		ok                    bool
	}{
		{"two notes", "# one\n", "# one\n\nfrom a\n", "# one\n\nfrom b\n", rewrite{merged: "# one\n\nfrom a\n\nfrom b\n"}, true},
		{"the tip is the shared text", "# one\n", "# one\n\nfrom a\n", "# one\n", rewrite{merged: "# one\n\nfrom a\n", oneSided: true}, true},
		{"the tip is upstream's text, with a new title", "# one\n", "# two\n", "# two\n", rewrite{merged: "# two\n", replaced: "# one", oneSided: true}, true},
		{"nobody wrote", "# one\n", "# one\n", "# one\n", rewrite{merged: "# one\n", oneSided: true}, true},
		{"both rewrote a line", "# one\n\nold\n", "# one\n\nnew a\n", "# one\n\nnew b\n", rewrite{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, ok := rewriteOf(c.base, c.upstream, c.local)
			if ok != c.ok || got.merged != c.want.merged || got.replaced != c.want.replaced || got.oneSided != c.want.oneSided {
				t.Errorf("rewriteOf = %+v, %v; want %+v, %v", got, ok, c.want, c.ok)
			}
		})
	}
}

// After a sync killed past its rebase, a body both clones wrote may have been
// edited and committed. The next writer's rewrite is computed from the texts
// the pull began with, and held the paragraph that was deleted since: it came
// back. A rewrite that would add a line is not made, and the body stays as it
// was committed, with the two notes as git merged them.
func TestTheNextWriterBringsBackNoParagraphDeletedSinceTheKilledSync(t *testing.T) {
	t.Parallel()
	git, _, cloneB, id := killedAfterRebasing(t, "# x\n\nkeep\n\ndrop me\n",
		"# x\n\nkeep\n\ndrop me\n\nfrom a\n", "# x\n\nkeep\n\ndrop me\n\nfrom b\n")
	pulled := bodyOf(t, cloneB, id)
	edited := strings.Replace(pulled, "\n\ndrop me\n", "\n", 1)
	if edited == pulled || !strings.Contains(edited, "from a\nfrom b\n") {
		t.Fatalf("body = %q; want %q in it, and the two notes as git's merge runs them together", pulled, "drop me")
	}
	writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + id + ".md": edited})
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "by hand")

	b := openBoard(t, cloneB)
	unlock, err := b.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	assertNoPullRecord(t, cloneB)
	if got := bodyOf(t, cloneB, id); got != edited {
		t.Errorf("body = %q; want it as committed by hand, %q", got, edited)
	}
	if notes := strings.Join(b.TakeNotes(), "\n"); strings.Contains(notes, "both sides had written") {
		t.Errorf("notes = %q; want no rewrite", notes)
	}
	if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
		t.Errorf("git status = %q; want nothing written", out)
	}
}

// A file that reads as the rewrite would leave it is furrow's write only where
// HEAD holds a text the sync's own pull rewrites to that. After a killed sync,
// a body may have been committed by hand, and then put back in the working
// tree, by hand again and not committed: the file then reads as the rewrite,
// and it is somebody's edit. A plain sync leaves it pending.
func TestTheNextSyncTakesNoEditByHandForTheKilledSyncsRewrite(t *testing.T) {
	t.Parallel()
	const base = "# x\n\nkeep\n\ndrop me\n"
	for _, c := range []struct {
		name            string
		upstream, local string // what each clone wrote into x; "" for nothing
		since           func(pulled string) string
	}{
		{"no clone wrote it, and a paragraph was deleted since", "", "",
			func(pulled string) string { return strings.Replace(pulled, "\n\ndrop me\n", "\n", 1) }},
		{"upstream alone wrote it, and a paragraph was deleted since", base + "\nfrom a\n", "",
			func(pulled string) string { return strings.Replace(pulled, "\n\ndrop me\n", "\n", 1) }},
		{"upstream alone wrote it, and a line was written since", base + "\nfrom a\n", "",
			func(pulled string) string { return pulled + "\nwritten since\n" }},
		{"both clones wrote it, and a paragraph was deleted since", base + "\nfrom a\n", base + "\nfrom b\n",
			func(pulled string) string { return strings.Replace(pulled, "\n\ndrop me\n", "\n", 1) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			x, err := openBoard(t, cloneA).Add("x", AddOpts{Body: base})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			path := DirName + "/bodies/" + x.ID + ".md"
			if c.upstream != "" {
				if _, _, err := openBoard(t, cloneA).SetBody(x.ID, c.upstream, nil); err != nil {
					t.Fatal(err)
				}
			}
			// A commit upstream either way, so that there is a pull.
			if _, err := openBoard(t, cloneA).Add("another", AddOpts{}); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA, x.ID)
			// The sync's own commit, its pull's record, and its rebase.
			if _, err := openBoard(t, cloneB).Add("this checkout's own", AddOpts{}); err != nil {
				t.Fatal(err)
			}
			if c.local != "" {
				writeFiles(t, cloneB, map[string]string{path: c.local})
			}
			gittest.RunGit(t, git, cloneB, "add", "-A")
			gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "the sync's own commit")
			killAfterRebase(t, git, cloneB)

			// Since: an edit of x committed by hand, and the file put back to the
			// text the sync's own rewrite would have left.
			pulled := bodyOf(t, cloneB, x.ID)
			committed := c.since(pulled)
			if committed == pulled {
				t.Fatalf("body of x = %q; want the edit to change it", pulled)
			}
			writeFiles(t, cloneB, map[string]string{path: committed})
			gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "by hand")
			back := pulled
			if c.local != "" {
				back = base + "\nfrom a\n\nfrom b\n"
			}
			writeFiles(t, cloneB, map[string]string{path: back})

			p, notes := syncBodies(t, cloneB)
			if slices.Contains(p.CommittedBodies, x.ID) || !slices.Contains(p.PendingBodies, x.ID) {
				t.Errorf("Sync = %+v; want the body of x left pending, as an edit by hand is", p)
			}
			if strings.Contains(notes, "both sides had written") {
				t.Errorf("notes = %q; want no rewrite named", notes)
			}
			if got := bodyOf(t, cloneB, x.ID); got != back {
				t.Errorf("body of x = %q; want the edit where it was, %q", got, back)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, x.ID); got != committed {
				t.Errorf("body of x in the other clone = %q; want what was committed by hand, %q", got, committed)
			}
		})
	}
}

// After a pull that is not the sync's own, a body this checkout's tip added
// nothing to is no merge of two texts: what HEAD holds beyond upstream's text
// may be a commit made since. One that only joined two paragraphs holds every
// line upstream's text holds, so the rewrite would only rearrange it, and
// would take the commit back all the same. Such a body is not rewritten.
func TestTheNextWriterLeavesTheParagraphsOfABodyNoPullMergedAsCommitted(t *testing.T) {
	t.Parallel()
	const base = "# x\n\nkeep\n\njoin me\n"
	for _, c := range []struct{ name, upstream string }{
		{"no clone wrote it", ""},
		{"upstream alone wrote it", base + "\nfrom a\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			x, err := openBoard(t, cloneA).Add("x", AddOpts{Body: base})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			if c.upstream != "" {
				if _, _, err := openBoard(t, cloneA).SetBody(x.ID, c.upstream, nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := openBoard(t, cloneA).Add("another", AddOpts{}); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA, x.ID)
			if _, err := openBoard(t, cloneB).Add("this checkout's own", AddOpts{}); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, git, cloneB, "add", "-A")
			gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "the sync's own commit")
			killAfterRebase(t, git, cloneB)

			pulled := bodyOf(t, cloneB, x.ID)
			joined := strings.Replace(pulled, "keep\n\njoin me\n", "keep\njoin me\n", 1)
			if joined == pulled {
				t.Fatalf("body of x = %q; want the two paragraphs in it", pulled)
			}
			writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + x.ID + ".md": joined})
			gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "by hand")

			b := openBoard(t, cloneB)
			unlock, err := b.LockBoard(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			unlock()
			assertNoPullRecord(t, cloneB)
			if got := bodyOf(t, cloneB, x.ID); got != joined {
				t.Errorf("body of x = %q; want it as committed by hand, %q", got, joined)
			}
			if notes := strings.Join(b.TakeNotes(), "\n"); strings.Contains(notes, "both sides had written") {
				t.Errorf("notes = %q; want no rewrite", notes)
			}
		})
	}
}
