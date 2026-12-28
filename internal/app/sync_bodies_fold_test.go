package app

import (
	"context"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// A line both sides wrote stands in the merged body once for each, and
// bothWrote names the copy git's merge may have left out. A line only one side
// wrote, or one the merged body holds no more often than a side does, is none.
func TestBothWroteNamesTheSecondCopyOfALineEachSideWrote(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                    string
		merged, upstream, local string
		want                    []string
	}{
		{"two notes that begin with one line",
			"# one\n\n2026-12-28\n\nfrom a\n\n2026-12-28\n\nfrom b\n", "# one\n\n2026-12-28\n\nfrom a\n", "# one\n\n2026-12-28\n\nfrom b\n",
			[]string{"2026-12-28"}},
		{"two code blocks",
			"# one\n\n```\ncode a\n```\n\n```\ncode b\n```\n", "# one\n\n```\ncode a\n```\n", "# one\n\n```\ncode b\n```\n",
			[]string{"```", "```"}},
		{"two notes with no line in common",
			"# one\n\nfrom a\n\nfrom b\n", "# one\n\nfrom a\n", "# one\n\nfrom b\n", nil},
		{"a line of the body that one side wrote once more",
			"# one\n\n- item\n\n- item\n\nfrom b\n", "# one\n\n- item\n\n- item\n", "# one\n\n- item\n\nfrom b\n", nil},
		{"one side wrote the line twice, the other once",
			"# one\n\nsame\n\nsame\n\nsame\n", "# one\n\nsame\n\nsame\n", "# one\n\nsame\n", []string{"same"}},
		{"a note both sides wrote, which the merged body holds once",
			"# one\n\nsame\n\nmore\n", "# one\n\nsame\n\nmore\n", "# one\n\nsame\n", nil},
		{"the title both sides gave",
			"# two\n\nfrom a\n\nfrom b\n", "# two\n\nfrom a\n", "# two\n\nfrom b\n", nil},
		{"CRLF line ends",
			"# one\r\n\r\nsame\r\na\r\n\r\nsame\r\nb\r\n", "# one\r\n\r\nsame\r\na\r\n", "# one\r\n\r\nsame\r\nb\r\n", []string{"same\r"}},
	} {
		if got := bothWrote(c.merged, c.upstream, c.local); !slices.Equal(got, c.want) {
			t.Errorf("%s: bothWrote = %q; want %q", c.name, got, c.want)
		}
	}
	// rewriteOf hands it to the guard, and has none for a tip that adds nothing.
	const base, upstream = "# one\n", "# one\n\n2026-12-28\n\nfrom a\n"
	if w, ok := rewriteOf(base, upstream, "# one\n\n2026-12-28\n\nfrom b\n"); !ok || !slices.Equal(w.once, []string{"2026-12-28"}) {
		t.Errorf("rewriteOf = %+v, %v; want the line both notes begin with in once", w, ok)
	}
	if w, ok := rewriteOf(base, upstream, base); !ok || len(w.once) != 0 {
		t.Errorf("rewriteOf of a tip that adds nothing = %+v, %v; want no line in once", w, ok)
	}
}

// The guard's first half, loosened for one kind of line: the second copy of a
// line both sides wrote. The sync's own pull finds the body as git merged it,
// with that line once, and the rewrite writes the copy. After another sync's
// pull the copy may have been deleted since, and no rewrite brings it back.
func TestARewriteWritesTheSecondCopyOfALineBothSidesWroteAfterItsOwnPullAlone(t *testing.T) {
	t.Parallel()
	dated := rewrite{merged: "# one\n\n2026-12-28\n\nfrom a\n\n2026-12-28\n\nfrom b\n", once: []string{"2026-12-28"}}
	fenced := rewrite{merged: "# one\n\n```\ncode a\n```\n\n```\ncode b\n```\n", once: []string{"```", "```"}}
	around := rewrite{merged: "# one\n\ndate\n\ntop a\n\ndate\n\ntop b\n\npara\n\nend a\n\nend b\n", twice: []string{"# one", "para"}, once: []string{"date"}}
	for _, c := range []struct {
		name        string
		w           rewrite
		current     string
		own, others bool // the answer for the sync's own pull, and for another sync's
	}{
		{"the line both notes begin with, once", dated, "# one\n\n2026-12-28\n\nfrom a\nfrom b\n", true, false},
		{"that line once for each note, and the notes run together", dated, "# one\n\n2026-12-28\n\nfrom a\n2026-12-28\n\nfrom b\n", true, true},
		{"that line in neither note", dated, "# one\n\nfrom a\nfrom b\n", false, false},
		{"a line one note alone holds is gone", dated, "# one\n\n2026-12-28\n\nfrom a\n", false, false},
		{"that line once, and a line written since", dated, "# one\n\n2026-12-28\n\nfrom a\nfrom b\nwritten since\n", false, false},
		{"one code block around both sides' code", fenced, "# one\n\n```\ncode a\ncode b\n```\n", true, false},
		{"a fence gone from that block", fenced, "# one\n\n```\ncode a\ncode b\n", false, false},
		{"a line written once and a paragraph written twice", around, "# one\n\ndate\n\ntop a\n\npara\n\nend a\ntop b\n\npara\n\nend b\n", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			none := func() []string { return nil }
			if got := c.w.rearranges(c.current, true, none); got != c.own {
				t.Errorf("rearranges for the sync's own pull = %v; want %v", got, c.own)
			}
			if got := c.w.rearranges(c.current, false, none); got != c.others {
				t.Errorf("rearranges for another sync's pull = %v; want %v", got, c.others)
			}
		})
	}
}

// A note both sides wrote at one place stands in the merged body once, and
// sharedLines names the copy git's merge may hold beside it. Two notes the
// merged body holds each of, and a title both sides gave, are none.
func TestSharedLinesNamesTheNoteBothSidesWroteThatTheMergedBodyHoldsOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                          string
		base, upstream, local, merged string
		want                          []string
	}{
		{"the same note at the end on both sides",
			"# one\n\np1\n", "# one\n\np1\n\nsame\n", "# one\n\np1\n\nsame\n\nmore\n", "# one\n\np1\n\nsame\n\nmore\n", []string{"same"}},
		{"a note of two lines that the other side's note begins with",
			"# one\n\np1\n", "# one\n\np1\n\nsame\nline\n", "# one\n\np1\n\nsame\nline\nmore\n", "# one\n\np1\n\nsame\nline\nmore\n", []string{"same", "line"}},
		{"two notes with no line in common",
			"# one\n\np1\n", "# one\n\np1\n\nfrom a\n", "# one\n\np1\n\nfrom b\n", "# one\n\np1\n\nfrom a\n\nfrom b\n", nil},
		{"two notes that begin with one line, each whole in the merged body",
			"# one\n", "# one\n\n2026-12-28\n\nfrom a\n", "# one\n\n2026-12-28\n\nfrom b\n", "# one\n\n2026-12-28\n\nfrom a\n\n2026-12-28\n\nfrom b\n", nil},
		{"a note that reads as a line of the body",
			"# one\n\np1\n", "# one\n\np1\n\np1\n", "# one\n\np1\n\nfrom b\n", "# one\n\np1\n\np1\n\nfrom b\n", nil},
		{"the title both sides gave",
			"# one\n", "# two\n\nfrom a\n", "# two\n\nfrom b\n", "# two\n\nfrom a\n\nfrom b\n", nil},
		{"the title one side gave, and the same note on both",
			"# one\n\np1\n", "# two\n\np1\n\nsame\n", "# one\n\np1\n\nsame\n\nmore\n", "# two\n\np1\n\nsame\n\nmore\n", []string{"same"}},
		{"CRLF line ends",
			"# one\r\n\r\np1\r\n", "# one\r\n\r\np1\r\n\r\nsame\r\n", "# one\r\n\r\np1\r\n\r\nsame\r\n\r\nmore\r\n", "# one\r\n\r\np1\r\n\r\nsame\r\n\r\nmore\r\n", []string{"same\r"}},
	} {
		if got := sharedLines(c.base, c.upstream, c.local, c.merged); !slices.Equal(got, c.want) {
			t.Errorf("%s: sharedLines = %q; want %q", c.name, got, c.want)
		}
	}
	// rewriteOf hands it to the guard: a note at the top that ends with the
	// body's first line, and the same note at the end on both sides.
	const base, upstream, local = "# one\n\np1\n", "# one\n\nthree\np1\n\np1\n\nsame\n", "# one\n\np1\n\nsame\n\nmore\n"
	const want = "# one\n\nthree\np1\n\np1\n\nsame\n\nmore\n"
	if w, ok := rewriteOf(base, upstream, local); !ok || w.merged != want || !slices.Equal(w.shared, []string{"same"}) {
		t.Errorf("rewriteOf = %+v, %v; want %q, and the note both sides wrote in shared", w, ok, want)
	}
}

// The guard's second half, loosened for one kind of line: the second copy of
// a note both sides wrote, which git's merge wrote for each side where it
// took two places for one. The sync's own pull finds that copy and the
// rewrite loses it. After another sync's pull the copy may be one somebody
// has committed since, and it stays.
func TestARewriteLosesTheSecondCopyOfANoteBothSidesWroteAfterItsOwnPullAlone(t *testing.T) {
	t.Parallel()
	w := rewrite{merged: "# one\n\nthree\np1\n\np1\n\nsame\n\nmore\n", twice: []string{"# one", "p1"}, shared: []string{"same"}}
	for _, c := range []struct {
		name, current string
		own, others   bool // the answer for the sync's own pull, and for another sync's
	}{
		{"the note once for each side, in one paragraph", "# one\n\nthree\np1\n\np1\n\nsame\nsame\n\nmore\n", true, false},
		{"the note once, and the two sides' notes in one paragraph", "# one\n\nthree\np1\n\np1\n\nsame\nmore\n", true, true},
		{"the note three times", "# one\n\nthree\np1\n\np1\n\nsame\nsame\nsame\n\nmore\n", false, false},
		{"a line one side alone wrote, twice", "# one\n\nthree\np1\n\np1\n\nsame\nmore\nmore\n", false, false},
		{"the note in neither copy", "# one\n\nthree\np1\n\np1\n\nmore\n", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			none := func() []string { return nil }
			if got := w.rearranges(c.current, true, none); got != c.own {
				t.Errorf("rearranges for the sync's own pull = %v; want %v", got, c.own)
			}
			if got := w.rearranges(c.current, false, none); got != c.others {
				t.Errorf("rearranges for another sync's pull = %v; want %v", got, c.others)
			}
		})
	}
}

// One clone writes a note at the top that ends with the body's first line,
// and both clones write the same note at the end. git's merge takes the top
// and the end for one place, and writes the note once for each clone, in one
// paragraph. The body holds it once, as it does where git's merge tells the
// two places apart, and every note is a block of its own.
func TestSyncWritesANoteBothClonesWroteOnceWhereGitWroteItForEach(t *testing.T) {
	t.Parallel()
	const want = "# one\n\nthree\np1\n\np1\n\nsame\n\nmore\n"
	_, cloneA, cloneB := setupClones(t)
	task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "# one\n\np1\n"})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	write(t, cloneA, func(a *App) error {
		if _, err := a.PrependNote(task.ID, "three\np1"); err != nil {
			return err
		}
		_, err := a.AddNote(task.ID, "same")
		return err
	})
	syncBodies(t, cloneA)
	write(t, cloneB, noteOf(task.ID, "same"))
	write(t, cloneB, noteOf(task.ID, "more"))
	if _, said := syncBodies(t, cloneB); !strings.Contains(said, "both sides had written the body of "+task.ID) {
		t.Errorf("the sync did not say it rewrote the body: %q", said)
	}
	got := bodyOf(t, cloneB, task.ID)
	if strings.Contains(got, "same\nsame\n") {
		t.Fatalf("body = %q; want no two notes in one paragraph", got)
	}
	if got != want {
		t.Fatalf("body = %q; want %q", got, want)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, task.ID); got != want {
		t.Errorf("body in the other clone = %q; want %q", got, want)
	}
}

// Two clones each write a note that begins with the same line, or ends with
// it: a date, a heading, a signature, the fences of a code block. git's merge
// writes what the two additions begin and end with once, so the two notes
// shared that line and stood as one paragraph. Each note keeps every line it
// was written with, as a block of its own, through a plain sync and through a
// pull-only one that meets the note uncommitted.
func TestSyncKeepsEachNoteWholeWhereTwoNotesBeginOrEndWithOneLine(t *testing.T) {
	t.Parallel()
	for _, shape := range []struct{ name, a, b, folded string }{
		{"a date both begin with", "2026-12-28\n\nfrom a", "2026-12-28\n\nfrom b", "2026-12-28"},
		{"a heading both begin with", "## Result\n\nok a", "## Result\n\nok b", "## Result"},
		{"a line both end with", "from a\n\n-- the same hand", "from b\n\n-- the same hand", "-- the same hand"},
		{"the fences of two code blocks", "```\ncode a\n```", "```\ncode b\n```", "```"},
	} {
		for _, pullOnly := range []bool{false, true} {
			name := shape.name + ", a plain sync"
			if pullOnly {
				name = shape.name + ", a pull-only sync and then a plain one"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				_, cloneA, cloneB := setupClones(t)
				task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "a paragraph the task had"})
				if err != nil {
					t.Fatal(err)
				}
				syncBodies(t, cloneA)
				syncBodies(t, cloneB)
				want := core.AppendParagraph(core.AppendParagraph(bodyOf(t, cloneB, task.ID), shape.a), shape.b)
				if strings.Count(want, shape.folded+"\n") < 2 {
					t.Fatalf("the body to end with = %q; want %q in it once for each note", want, shape.folded)
				}
				write(t, cloneA, noteOf(task.ID, shape.a))
				syncBodies(t, cloneA)
				write(t, cloneB, noteOf(task.ID, shape.b))

				if pullOnly {
					b := openBoard(t, cloneB)
					if p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed || p.Pushed {
						t.Fatalf("Sync --pull-only = %+v, %v; want a pull that commits and pushes nothing", p, err)
					}
					if got := bodyOf(t, cloneB, task.ID); got != want {
						t.Fatalf("body after the pull-only sync = %q; want %q", got, want)
					}
					if notes := strings.Join(b.TakeNotes(), "\n"); !strings.Contains(notes, "both sides had written the body of "+task.ID) {
						t.Errorf("notes = %q; want the rewrite disclosed", notes)
					}
				}
				p, notes := syncBodies(t, cloneB)
				if got := bodyOf(t, cloneB, task.ID); got != want {
					t.Fatalf("body = %q; want %q", got, want)
				}
				if !slices.Contains(p.CommittedBodies, task.ID) || len(p.PendingBodies) != 0 || !p.Pushed {
					t.Errorf("Sync = %+v; want the rewritten body committed and pushed", p)
				}
				if !pullOnly && !strings.Contains(notes, "both sides had written the body of "+task.ID) {
					t.Errorf("notes = %q; want the rewrite disclosed", notes)
				}
				if out := gittest.RunGit(t, gittest.GitOrSkip(t), cloneB, "status", "--porcelain"); out != "" {
					t.Errorf("git status = %q; want nothing left uncommitted", out)
				}
				syncBodies(t, cloneA)
				if got := bodyOf(t, cloneA, task.ID); got != want {
					t.Errorf("body in the other clone = %q; want %q", got, want)
				}
			})
		}
	}
}

// After a sync killed past its rebase, the next writer cannot tell a line
// git's merge wrote once for both notes from one somebody has deleted since.
// It writes no second copy: the body stays as it finds it.
func TestTheNextWriterWritesNoSecondCopyOfALineAfterAKilledSync(t *testing.T) {
	t.Parallel()
	const dated = "# one\n\n2026-12-28\n\nfrom a\n\n2026-12-28\n\nfrom b\n"
	lockOnce := func(t *testing.T, clone string) string {
		t.Helper()
		b := openBoard(t, clone)
		unlock, err := b.LockBoard(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		assertNoPullRecord(t, clone)
		return strings.Join(b.TakeNotes(), "\n")
	}
	t.Run("a line both notes begin with stays as git merged it", func(t *testing.T) {
		t.Parallel()
		_, _, cloneB, id := killedAfterRebasing(t, "# one\n", "# one\n\n2026-12-28\n\nfrom a\n", "# one\n\n2026-12-28\n\nfrom b\n")
		const asMerged = "# one\n\n2026-12-28\n\nfrom a\nfrom b\n"
		if got := bodyOf(t, cloneB, id); got != asMerged {
			t.Fatalf("body = %q; want the line once and the notes run together, as git's merge writes them", got)
		}
		notes := lockOnce(t, cloneB)
		if got := bodyOf(t, cloneB, id); got != asMerged {
			t.Errorf("body = %q; want it as git merged it, %q", got, asMerged)
		}
		if strings.Contains(notes, "both sides had written") {
			t.Errorf("notes = %q; want no rewrite", notes)
		}
	})
	// The paragraph taken out holds no line but one the other side wrote too:
	// the rewrite has that line twice, and the body once.
	t.Run("a paragraph deleted since, of a line the other side wrote too, stays out", func(t *testing.T) {
		t.Parallel()
		const base = "# one\n\np1\n\np2\n\np3\n"
		git, _, cloneB, id := killedAfterRebasing(t, base,
			"# one\n\n2026-12-28\n\np1\n\np2\n\np3\n\nfrom a\n", base+"\n2026-12-28\n\nfrom b\n")
		pulled := bodyOf(t, cloneB, id)
		edited := strings.Replace(pulled, "# one\n\n2026-12-28\n", "# one\n", 1)
		if edited == pulled || strings.Count(pulled, "2026-12-28\n") != 2 {
			t.Fatalf("body = %q; want the dated line twice, at the top and at the end", pulled)
		}
		writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + id + ".md": edited})
		gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "by hand")
		notes := lockOnce(t, cloneB)
		if got := bodyOf(t, cloneB, id); got != edited {
			t.Errorf("body = %q; want it as committed by hand, %q", got, edited)
		}
		if strings.Contains(notes, "both sides had written") {
			t.Errorf("notes = %q; want no rewrite", notes)
		}
		if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
			t.Errorf("git status = %q; want nothing written", out)
		}
	})
	// The killed sync wrote under the rule of its own pull, the second copy
	// included, and the file it left is taken for its write by that rule.
	t.Run("a sync killed between the write of the second copy and its commit", func(t *testing.T) {
		t.Parallel()
		_, cloneA, cloneB, id := killedAfterRebasing(t, "# one\n", "# one\n\n2026-12-28\n\nfrom a\n", "# one\n\n2026-12-28\n\nfrom b\n")
		writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + id + ".md": dated})
		if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, id) || len(p.PendingBodies) != 0 {
			t.Fatalf("Sync = %+v; want the body committed as furrow's own write", p)
		}
		syncBodies(t, cloneA)
		if got := bodyOf(t, cloneA, id); got != dated {
			t.Errorf("body in the other clone = %q; want %q", got, dated)
		}
	})
}

// A note can hold a line the body holds: one at the top that begins with the
// body's first line, ends with it, or has it in the middle. The body's line is
// then not the first row that reads the same, and mergeBody reads the side by
// the rows that leave the note a paragraph of its own.
func TestMergeBodyReadsANoteThatHoldsALineOfTheBody(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                  string
		base, upstream, local string
		want                  string // "" for a pair left to git's merge
	}{
		{name: "a note at the top that ends with the body's first line",
			base: "# one\n\n---\nbody text\n", upstream: "# one\n\ntop a\n---\n\n---\nbody text\n", local: "# one\n\ntop b\n\n---\nbody text\n",
			want: "# one\n\ntop a\n---\n\ntop b\n\n---\nbody text\n"},
		{name: "the same note here, and upstream's first all the same",
			base: "# one\n\n---\nbody text\n", upstream: "# one\n\ntop a\n\n---\nbody text\n", local: "# one\n\ntop b\n---\n\n---\nbody text\n",
			want: "# one\n\ntop a\n\ntop b\n---\n\n---\nbody text\n"},
		{name: "a note at the top that begins with the body's first line, and a note at the end on each side",
			base:     "# one\n\n- [ ] step\n- first list\n",
			upstream: "# one\n\n- [ ] step\n- from a\n\n- [ ] step\n- first list\n\ntail a\n",
			local:    "# one\n\ntop b\n\n- [ ] step\n- first list\n\ntail b\n",
			want:     "# one\n\n- [ ] step\n- from a\n\ntop b\n\n- [ ] step\n- first list\n\ntail a\n\ntail b\n"},
		{name: "a note at the top with the body's first line in its middle",
			base: "# one\n\nfirst\nsecond\n", upstream: "# one\n\nabove\nfirst\nbelow\n\nfirst\nsecond\n", local: "# one\n\ntop b\n\nfirst\nsecond\n",
			want: "# one\n\nabove\nfirst\nbelow\n\ntop b\n\nfirst\nsecond\n"},
		{name: "a note into a section that ends with the next heading's line",
			base:     "# one\n\n## Log\n\nentry 0\n\n---\n\ntail\n",
			upstream: "# one\n\n## Log\n\nentry 0\n\nentry a\n---\n\n---\n\ntail\n",
			local:    "# one\n\n## Log\n\nentry 0\n\nentry b\n\n---\n\ntail\n",
			want:     "# one\n\n## Log\n\nentry 0\n\nentry a\n---\n\nentry b\n\n---\n\ntail\n"},
		{name: "a note at the top of a CRLF body that ends with its first line",
			base: "# one\r\n\r\n---\r\nbody text\r\n", upstream: "# one\r\n\r\ntop a\r\n---\r\n\r\n---\r\nbody text\r\n",
			local: "# one\r\n\r\ntop b\r\n\r\n---\r\nbody text\r\n",
			want:  "# one\r\n\r\ntop a\r\n---\r\n\r\ntop b\r\n\r\n---\r\nbody text\r\n"},
		{name: "a note at the top that is the whole body over again",
			base: "# one\n\nonly\n", upstream: "# one\n\nonly\n\nonly\n", local: "# one\n\ntop b\n\nonly\n",
			want: "# one\n\ntop b\n\nonly\n\nonly\n"},

		{name: "a line of the body over again, straight above it: no paragraph in any reading",
			base: "# one\n\nfirst\nsecond\n", upstream: "# one\n\nfirst\nfirst\nsecond\n", local: "# one\n\ntop b\n\nfirst\nsecond\n"},
		{name: "a note at the top that goes on into the body's first line",
			base: "# one\n\n---\nbody text\n", upstream: "# one\n\ntop a\n---\n---\nbody text\n", local: "# one\n\ntop b\n\n---\nbody text\n"},
		{name: "a line of the body moved below its neighbour",
			base: "# one\n\nfirst\n\nsecond\n", upstream: "# one\n\nsecond\n\nfirst\n", local: "# one\n\ntop b\n\nfirst\n\nsecond\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, _, _, ok := mergeBody(c.base, c.upstream, c.local)
			if c.want == "" {
				if ok {
					t.Fatalf("mergeBody = %q; want it left to git's merge", got)
				}
				return
			}
			if !ok || got != c.want {
				t.Fatalf("mergeBody = %q, %v\nwant       %q", got, ok, c.want)
			}
		})
	}
}

// firstRows is writtenInto as it read before a note could hold a line of the
// body: each line of the body is the first row that reads the same, below the
// one before it, and that one reading is paragraphs written in or the side is
// not read.
func firstRows(lines []string, closing, side string) (w written, ok bool) {
	rows := strings.Split(side, "\n")
	at := 0
	for i, line := range lines {
		from, last := at, i == len(lines)-1
		for at < len(rows) && rows[at] != line && (!last || rows[at] != line+"\r") {
			at++
		}
		if at == len(rows) {
			return written{}, false
		}
		if run := rows[from:at]; len(run) > 0 {
			above := from == 0 || blankLine(rows[from-1]) || blankLine(run[0])
			below := blankLine(run[len(run)-1]) || blankLine(rows[at])
			if !above || !below || !slices.ContainsFunc(run, func(row string) bool { return !blankLine(row) }) {
				return written{}, false
			}
			if w.before == nil {
				w.before = map[int][]string{}
			}
			w.before[i] = run
		}
		at++
	}
	rest := side
	if at > 0 {
		if rest = rows[at-1][len(lines[len(lines)-1]):]; at < len(rows) {
			rest += "\n" + strings.Join(rows[at:], "\n")
		}
	}
	text := strings.TrimLeft(rest, "\r\n")
	gap := rest[:len(rest)-len(text)]
	switch {
	case strings.TrimSpace(text) == "":
		return w, rest == closing && len(w.before) > 0
	case len(lines) > 0 && strings.Count(gap, "\n") < 2:
		return written{}, false
	}
	w.end, w.ended = appended{gap, text}, true
	return w, true
}

// writtenInto on random bodies, against the reading it had (firstRows). Where
// the first rows are a reading, it is the one taken: no body that was read
// before is read otherwise. Every reading taken is the side, line for line,
// with what was written in as paragraphs of their own. And sides that the
// first rows do not read are read: notes that hold a line of the body.
func TestWrittenIntoTakesTheFirstReadingThatIsParagraphs(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(7, 11))
	words := []string{"alpha", "beta", "- item", "---", "", "", "## Plan", "common"}
	pick := func() string { return words[rng.IntN(len(words))] }
	body := func() (lines []string, closing string) {
		for range rng.IntN(7) {
			lines = append(lines, pick())
		}
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		return lines, []string{"\n", "\n", "", "\n\n"}[rng.IntN(4)]
	}
	// note is rows to write in: a paragraph or two, which may hold a line the
	// body holds, with a blank line on either side or, now and then, without.
	note := func() []string {
		rows := []string{""}
		for range 1 + rng.IntN(3) {
			rows = append(rows, []string{"note", pick(), pick(), ""}[rng.IntN(4)])
		}
		rows = append(rows, "")
		if rng.IntN(6) == 0 {
			rows = rows[1:]
		}
		if rng.IntN(6) == 0 {
			rows = rows[:len(rows)-1]
		}
		return rows
	}
	read, asBefore, newly := 0, 0, 0
	for n := range 20000 {
		lines, closing := body()
		rows := slices.Clone(lines)
		for range 1 + rng.IntN(2) {
			rows = slices.Insert(rows, rng.IntN(len(rows)+1), note()...)
		}
		side := strings.Join(rows, "\n") + closing
		if rng.IntN(8) == 0 && len(lines) > 0 {
			side = strings.Join(lines, "\n") + "\n\n" + strings.Join(note(), "\n") + closing
		}
		got, ok := writtenInto(lines, closing, side)
		was, wasOK := firstRows(lines, closing, side)
		if wasOK {
			asBefore++
			if !ok || !reflect.DeepEqual(got, was) {
				t.Fatalf("case %d: writtenInto = %+v, %v; want the first rows' reading, %+v\nlines %q closing %q\nside %q", n, got, ok, was, lines, closing, side)
			}
		}
		if !ok {
			continue
		}
		read++
		if !wasOK {
			newly++
		}
		// The reading, written out again, is the side.
		var out []string
		for i, line := range lines {
			run := got.before[i]
			if len(run) > 0 {
				above := len(out) == 0 || blankLine(out[len(out)-1]) || blankLine(run[0])
				below := blankLine(run[len(run)-1]) || blankLine(line)
				if !above || !below || !slices.ContainsFunc(run, func(row string) bool { return !blankLine(row) }) {
					t.Fatalf("case %d: rows %q read as written in before line %d are no paragraphs of their own\nlines %q\nside %q", n, run, i, lines, side)
				}
			}
			out = append(append(out, run...), line)
		}
		again := strings.Join(out, "\n") + closing
		if got.ended {
			again = strings.Join(out, "\n") + got.end.gap + got.end.text
		}
		if again != side {
			t.Fatalf("case %d: the reading is another text than the side\nlines %q closing %q\nside    %q\nreading %q (%+v)", n, lines, closing, side, again, got)
		}
	}
	if asBefore < 2000 || newly < 200 {
		t.Fatalf("%d sides read, %d of them as before and %d that were not read before: too few for the comparison to mean anything", read, asBefore, newly)
	}
	t.Logf("%d sides read, %d of them as before and %d that were not read before", read, asBefore, newly)
}

// The two shapes at a sync. A note at the top that ends with the body's first
// line, beside the other clone's note at the top; and one that begins with
// that line, where both clones also wrote at the end. Either was left as git
// merged it, two notes in one paragraph.
func TestSyncKeepsEachNoteWhereANoteAtTheTopHoldsTheBodysFirstLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, body  string
		topA, endA  string
		topB, endB  string
		want        string
		asGitMerged string // what git's merge alone leaves, in part
	}{
		{name: "it ends with that line", body: "# one\n\n---\nbody text\n",
			topA: "top a\n---", topB: "top b",
			want:        "# one\n\ntop a\n---\n\ntop b\n\n---\nbody text\n",
			asGitMerged: "---\ntop b\n"},
		{name: "it begins with that line, and both clones wrote at the end", body: "# one\n\n- [ ] step\n- first list\n",
			topA: "- [ ] step\n- from a", endA: "tail a", topB: "top b", endB: "tail b",
			want:        "# one\n\n- [ ] step\n- from a\n\ntop b\n\n- [ ] step\n- first list\n\ntail a\n\ntail b\n",
			asGitMerged: "tail a\ntail b\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: c.body})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			notes := func(top, end string) func(*App) error {
				return func(a *App) error {
					if _, err := a.PrependNote(task.ID, top); err != nil || end == "" {
						return err
					}
					_, err := a.AddNote(task.ID, end)
					return err
				}
			}
			write(t, cloneA, notes(c.topA, c.endA))
			syncBodies(t, cloneA)
			write(t, cloneB, notes(c.topB, c.endB))
			if _, said := syncBodies(t, cloneB); !strings.Contains(said, "both sides had written the body of "+task.ID) {
				t.Errorf("the sync did not say it rewrote the body: %q", said)
			}
			got := bodyOf(t, cloneB, task.ID)
			if strings.Contains(got, c.asGitMerged) {
				t.Fatalf("body = %q; want no two notes in one paragraph (%q)", got, c.asGitMerged)
			}
			if got != c.want {
				t.Fatalf("body = %q; want %q", got, c.want)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != c.want {
				t.Errorf("body in the other clone = %q; want %q", got, c.want)
			}
		})
	}
}

// A sync that follows a sync killed after its rebase rewrites the bodies that
// one left, as any writer does, and a plain sync publishes them with its own
// commit. Its note named the next sync for that all the same, and sent its
// reader to a sync with nothing to do. A sync is told what was rewritten, and
// nothing of a next one: the pull-only sync's count of what it left
// unpublished holds the body. Any other writer still names the next sync
// (TestTheNextWriterRewritesTheBodiesOfASyncKilledAfterItsRebase).
func TestASyncNamesNoNextSyncForTheBodiesAKilledSyncLeft(t *testing.T) {
	t.Parallel()
	const want = "# one\n\nfrom a\n\nfrom b\n"
	for _, pullOnly := range []bool{false, true} {
		name := "a plain sync"
		if pullOnly {
			name = "a pull-only sync"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, cloneA, cloneB, id := killedAfterItsRebase(t)
			b := openBoard(t, cloneB)
			p, err := b.Sync(context.Background(), SyncOpts{PullOnly: pullOnly})
			if err != nil {
				t.Fatalf("Sync = %+v, %v", p, err)
			}
			notes := strings.Join(b.TakeNotes(), "\n")
			for _, part := range []string{"an earlier furrow sync stopped after its pull", "the body of " + id, "sync rewrote it"} {
				if !strings.Contains(notes, part) {
					t.Errorf("notes = %q; want %q in them", notes, part)
				}
			}
			for _, part := range []string{"is not committed", "the next `furrow sync`"} {
				if strings.Contains(notes, part) {
					t.Errorf("notes = %q; want no %q in them", notes, part)
				}
			}
			if got := bodyOf(t, cloneB, id); got != want {
				t.Fatalf("body = %q; want %q", got, want)
			}
			if pullOnly {
				if p.Committed || p.Unpublished == nil || p.Unpublished.Files != 1 {
					t.Fatalf("Sync --pull-only = %+v; want nothing committed, and the body counted as left to publish", p)
				}
				p, _ = syncBodies(t, cloneB)
			}
			if !slices.Contains(p.CommittedBodies, id) || len(p.PendingBodies) != 0 || !p.Pushed {
				t.Fatalf("Sync = %+v; want the rewritten body committed and pushed", p)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, id); got != want {
				t.Errorf("body in the other clone = %q; want %q", got, want)
			}
		})
	}
}
